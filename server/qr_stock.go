package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/skip2/go-qrcode"
)

// The owner is permanent, including on voided stock. The phase records
// physical progress separately so an allocated sticker can still be received.
func reserveQR(tx pgx.Tx, id string) error {
	var code string
	err := tx.QueryRow(ctx, `SELECT code FROM qr_stock WHERE oid IS NULL AND phase IN ('ready','making','new')
 ORDER BY CASE phase WHEN 'ready' THEN 0 WHEN 'making' THEN 1 ELSE 2 END,eta NULLS LAST,id
 LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&code)
	if err == pgx.ErrNoRows {
		code = token(12)
		_, err = tx.Exec(ctx, "INSERT INTO qr_stock(code,oid) VALUES($1,$2)", code, id)
	} else if err == nil {
		_, err = tx.Exec(ctx, "UPDATE qr_stock SET oid=$1,updated=now() WHERE code=$2", id, code)
	}
	if err != nil {
		return err
	}
	return tx.QueryRow(ctx, "UPDATE spaces SET code=$2 WHERE id=$1 AND code IS NULL RETURNING code", id, code).Scan(&code)
}

func qrLink(code string) string { return strings.TrimRight(public(), "/") + "/v/" + code }

func verifyQR(tx pgx.Tx, id, scan string, quality bool) bool {
	var code, phase string
	var batch int64
	if tx.QueryRow(ctx, `SELECT s.code,coalesce(q.phase,'used'),coalesce(q.batch,-1)
 FROM spaces s LEFT JOIN qr_stock q ON q.code=s.code AND q.oid=s.id WHERE s.id=$1 FOR UPDATE OF s`, id).Scan(&code, &phase, &batch) != nil || code == "" {
		return false
	}
	scan = strings.TrimSpace(scan)
	if batch < 0 {
		return phase == "used" && (quality || scan == code || scan == qrLink(code))
	}
	if scan != qrLink(code) {
		return false
	}
	if !quality {
		return phase == "used"
	}
	tag, err := tx.Exec(ctx, "UPDATE qr_stock SET phase='used',updated=now() WHERE code=$1 AND oid=$2 AND phase='ready'", code, id)
	return err == nil && tag.RowsAffected() == 1
}

func qrList(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	v := r.URL.Query()
	offset, _ := strconv.Atoi(v.Get("offset"))
	if offset < 0 || offset > 10000000 {
		fail(w, 400, "页码无效")
		return
	}
	var body json.RawMessage
	err := db.QueryRow(r.Context(), `WITH matches AS (
 SELECT id,batch,phase,location,eta,oid,note,updated FROM qr_stock
 WHERE ($1='' OR phase=$1 OR ($1='assigned' AND oid IS NOT NULL AND phase IN ('new','making','ready'))
 OR ($1='available' AND oid IS NULL AND phase='ready') OR ($1='missing' AND oid IS NOT NULL AND phase IN ('new','making')))
 AND ($2='' OR batch::text=$2)
 AND ($3='' OR strpos(lower(coalesce(oid,'')),lower($3))>0 OR strpos(lower(location),lower($3))>0
 OR 'A'||lpad(id::text,greatest(6,length(id::text)),'0')=upper($3) OR id::text=$3 OR code=$3))
 SELECT jsonb_build_object('total',(SELECT count(*) FROM matches),
 'rows',coalesce((SELECT jsonb_agg(t) FROM (SELECT * FROM matches ORDER BY batch DESC,id LIMIT 50 OFFSET $4)t),'[]'),
 'stats',(SELECT jsonb_build_object('all',count(*),'new',count(*) filter(where phase='new'),
 'making',count(*) filter(where phase='making'),'available',count(*) filter(where phase='ready' and oid is null),
 'missing',count(*) filter(where phase in ('new','making') and oid is not null),
 'assigned',count(*) filter(where oid is not null and phase in ('new','making','ready')),
 'used',count(*) filter(where phase='used'),'void',count(*) filter(where phase='void')) FROM qr_stock))`,
		v.Get("phase"), v.Get("batch"), strings.TrimSpace(v.Get("q")), offset).Scan(&body)
	if err != nil {
		fail(w, 503, "库存读取失败")
		return
	}
	send(w, body)
}

type qrInput struct {
	IDs                              []int64
	Batch, ID                        int64
	Count                            int
	Location, ETA, Note, Scan, Order string
}

func qrAction(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var b qrInput
	if !input(w, r, &b) {
		return
	}
	op := r.PathValue("op")
	b.Location, b.Note = strings.TrimSpace(b.Location), strings.TrimSpace(b.Note)
	if !validQRText(b.Location, 60) || !validQRText(b.Note, 150) {
		fail(w, 400, "请检查库位和原因")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "库存暂不可用")
		return
	}
	defer tx.Rollback(ctx)
	result := M{"ok": true}
	switch op {
	case "generate":
		if b.Count < 1 || b.Count > 1000 {
			fail(w, 400, "每批可生成 1–1000 枚")
			return
		}
		var batch int64
		codes := make([]string, b.Count)
		for i := range codes {
			codes[i] = token(12)
		}
		err = tx.QueryRow(ctx, "SELECT nextval('qr_batch_seq')").Scan(&batch)
		if err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO qr_stock(batch,code) SELECT $1,unnest($2::text[])", batch, codes)
		}
		result["batch"] = batch
	case "reserve", "replace":
		if !changeQR(tx, b, op == "replace") {
			fail(w, 409, "请核对订单、原贴片编号和新贴片。新码须为未分配的已入库实物。")
			return
		}
	case "making", "receive", "void", "export":
		if (b.Batch > 0) == (len(b.IDs) > 0) || b.Batch < 0 || len(b.IDs) > 1000 {
			fail(w, 400, "请选择贴片或指定整批")
			return
		}
		if op == "making" && b.ETA != "" {
			if _, e := time.Parse("2006-01-02", b.ETA); e != nil {
				fail(w, 400, "到货日期无效")
				return
			}
		}
		if op == "receive" && b.Location == "" || op == "void" && b.Note == "" {
			fail(w, 400, "入库请填库位，作废请填原因")
			return
		}
		rows, e := tx.Query(ctx, `SELECT id,batch,code,phase,oid IS NOT NULL FROM qr_stock
 WHERE (batch=$1 AND $1>0) OR id=ANY($2::bigint[]) ORDER BY id FOR UPDATE`, b.Batch, b.IDs)
		if e != nil {
			fail(w, 503, "库存暂不可用")
			return
		}
		items, e := pgx.CollectRows(rows, pgx.RowToStructByPos[qrItem])
		if e != nil || len(items) == 0 || (b.Batch == 0 && len(items) != len(b.IDs)) {
			fail(w, 409, "库存已变化，请刷新")
			return
		}
		ids := make([]int64, 0, len(items))
		for _, item := range items {
			valid := item.Phase == "new" || (item.Phase == "making" && op != "making")
			if op == "void" {
				valid = !item.Assigned && item.Phase != "void" && item.Phase != "used"
			}
			if !valid {
				fail(w, 409, "所选包含不适用的贴片，请按状态勾选。已分配的贴片请用补换码。")
				return
			}
			ids = append(ids, item.ID)
		}
		result["count"] = len(items)
		switch op {
		case "export":
			if tx.Commit(ctx) != nil {
				fail(w, 409, "请刷新库存")
				return
			}
			exportQR(w, r, items)
			return
		case "making":
			_, err = tx.Exec(ctx, "UPDATE qr_stock SET phase='making',eta=nullif($2,'')::date,updated=now() WHERE id=ANY($1::bigint[])", ids, b.ETA)
		case "receive":
			_, err = tx.Exec(ctx, "UPDATE qr_stock SET phase='ready',eta=NULL,location=$2,updated=now() WHERE id=ANY($1::bigint[])", ids, b.Location)
		case "void":
			_, err = tx.Exec(ctx, "UPDATE qr_stock SET phase='void',note=$2,updated=now() WHERE id=ANY($1::bigint[])", ids, b.Note)
		}
	default:
		fail(w, 404, "Not found")
		return
	}
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 409, "操作未完成，请刷新库存后重试")
		return
	}
	signal("qr-stock")
	send(w, result)
}

func validQRText(v string, n int) bool {
	return utf8.RuneCountInString(v) <= n && !strings.ContainsAny(v, "\r\n\x00")
}

// Lock orders before inventory, matching payment and the two scan checks.
func changeQR(tx pgx.Tx, b qrInput, replace bool) bool {
	var stage, code string
	var closed bool
	if tx.QueryRow(ctx, `SELECT o.stage,coalesce(s.code,''),s.deleted_at IS NOT NULL FROM orders o JOIN spaces s ON s.id=o.id
 WHERE o.id=$1 AND o.stage NOT IN ('refund_review','refunded') FOR UPDATE OF o,s`, b.Order).Scan(&stage, &code, &closed) != nil {
		return false
	}
	if !replace {
		return code == "" && reserveQR(tx, b.Order) == nil && event(tx, b.Order, "reserve-qr") == nil
	}
	if b.ID <= 0 || code == "" || b.Note == "" || (closed && (stage == "shipped" || stage == "received" || stage == "completed")) {
		return false
	}
	// The replacement must be physically scanned, including after shipment.
	scan := strings.TrimSpace(b.Scan)
	fresh, ok := strings.CutPrefix(scan, qrLink(""))
	if !ok || fresh == "" || fresh == code {
		return false
	}
	tag, err := tx.Exec(ctx, "UPDATE qr_stock SET phase='void',note=$4,updated=now() WHERE id=$1 AND oid=$2 AND code=$3 AND phase<>'void'", b.ID, b.Order, code, b.Note)
	if err != nil || tag.RowsAffected() != 1 {
		return false
	}
	phase := "ready"
	if stage == "packing" || stage == "shipped" || stage == "received" || stage == "completed" {
		phase = "used"
	}
	tag, err = tx.Exec(ctx, "UPDATE qr_stock SET oid=$1,phase=$2,updated=now() WHERE code=$3 AND phase='ready' AND oid IS NULL", b.Order, phase, fresh)
	if err != nil || tag.RowsAffected() != 1 {
		return false
	}
	_, err = tx.Exec(ctx, "UPDATE spaces SET code=$2,view_version=$3 WHERE id=$1", b.Order, fresh, token(16))
	return err == nil && event(tx, b.Order, "replace-qr") == nil
}

type qrItem struct {
	ID, Batch   int64
	Code, Phase string
	Assigned    bool
}

func exportQR(w http.ResponseWriter, r *http.Request, items []qrItem) {
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	var csv strings.Builder
	csv.WriteString("serial,batch,url\r\n")
	for _, item := range items {
		if r.Context().Err() != nil {
			return
		}
		serial := fmt.Sprintf("A%06d", item.ID)
		url := qrLink(item.Code)
		fmt.Fprintf(&csv, "%s,%d,%s\r\n", serial, item.Batch, url)
		qr, err := qrcode.New(url, qrcode.High)
		if err != nil {
			fail(w, 500, "无法生成二维码")
			return
		}
		// 19 mm including the quiet zone fits inside a 28 mm circular sticker.
		pixels := qr.Bitmap()
		f, err := z.Create(serial + ".svg")
		if err != nil {
			fail(w, 500, "打包失败")
			return
		}
		fmt.Fprintf(f, `<svg xmlns="http://www.w3.org/2000/svg" width="28mm" height="28mm" viewBox="0 0 28 28"><circle cx="14" cy="14" r="14" fill="white"/><svg x="4.5" y="4.5" width="19" height="19" viewBox="0 0 %d %d"><path d="`, len(pixels), len(pixels))
		for y, row := range pixels {
			for x := 0; x < len(row); {
				if !row[x] {
					x++
					continue
				}
				start := x
				for x < len(row) && row[x] {
					x++
				}
				fmt.Fprintf(f, "M%d %dh%dv1H%dz", start, y, x-start, start)
			}
		}
		fmt.Fprint(f, `"/></svg></svg>`)
	}
	f, err := z.Create("labels.csv")
	if err != nil {
		fail(w, 500, "打包失败")
		return
	}
	if _, err = fmt.Fprint(f, csv.String()); err != nil || z.Close() != nil {
		fail(w, 500, "打包失败")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=Print3D-QR.zip")
	w.Write(data.Bytes())
}

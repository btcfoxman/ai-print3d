package main

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type callMeter struct {
	Tokens                   *int64
	Amount                   *float64
	Currency                 string
	Round                    int
	remote                   string
	completed                bool
	seconds, output, credits int
}

func (m *callMeter) sanitize() {
	if m.Tokens != nil && (*m.Tokens < 0 || *m.Tokens > 1e9) {
		m.Tokens = nil
	}
	if m.Round < 0 || m.Round > 30 {
		m.Round = 0
	}
	switch m.Currency {
	case "USD", "CNY", "EUR", "💎":
	default:
		m.Amount = nil
	}
	if m.Amount == nil || *m.Amount < 0 || *m.Amount >= 1e7 || math.IsNaN(*m.Amount) {
		m.Amount = nil
		m.Currency = ""
	}
}
func quantity(x any) *float64 {
	var n float64
	switch a := x.(type) {
	case float64:
		n = a
	case string:
		v, e := strconv.ParseFloat(a, 64)
		if e != nil {
			return nil
		}
		n = v
	default:
		return nil
	}
	if n < 0 || n > 1e9 || math.IsNaN(n) {
		return nil
	}
	return &n
}
func intQuantity(x any) int {
	if n := quantity(x); n != nil && math.Trunc(*n) == *n {
		return int(*n)
	}
	return 0
}
func readMeter(raw []byte) callMeter {
	var m callMeter
	var v M
	if json.Unmarshal(raw, &v) != nil {
		return m
	}
	u, _ := v["usage"].(M)
	if total := intQuantity(u["total_tokens"]); total > 0 {
		n := int64(total)
		m.Tokens = &n
	} else {
		for _, keys := range [][2]string{{"input_tokens", "output_tokens"}, {"prompt_tokens", "completion_tokens"}} {
			a, b := quantity(u[keys[0]]), quantity(u[keys[1]])
			if a != nil && b != nil {
				n := int64(*a + *b)
				m.Tokens = &n
				break
			}
		}
	}
	nested, _ := v["data"].(M)
	for _, obj := range []M{u, v, nested} {
		if a := quantity(obj["cost_usd"]); a != nil {
			m.Amount = a
			m.Currency = "USD"
			break
		}
		if a := quantity(obj["cost"]); a != nil && field(obj, "currency") != "" {
			m.Amount = a
			m.Currency = field(obj, "currency")
			break
		}
	}
	id := field(v, "id")
	if id == "" {
		id = field(v, "task_id")
	}
	if id == "" {
		id = field(nested, "task_id")
	}
	if id != "" {
		m.remote = hash(id)
	}
	state := field(v, "status")
	if state == "" {
		state = field(nested, "status")
	}
	m.completed = state == "completed" || state == "succeeded" || state == "success"
	if out, ok := v["data"].([]any); ok && len(out) > 0 {
		m.output = len(out)
		m.completed = true
	}
	if out, ok := v["output"].([]any); ok && m.completed {
		for _, x := range out {
			obj, _ := x.(M)
			if field(obj, "url") != "" || field(obj, "result") != "" {
				m.output++
			}
		}
	}
	m.seconds = intQuantity(v["duration"])
	if m.seconds == 0 {
		m.seconds = intQuantity(v["seconds"])
	}
	m.credits = intQuantity(nested["result_credit_consumed"])
	if m.credits == 0 {
		m.credits = intQuantity(v["result_credit_consumed"])
	}
	m.sanitize()
	return m
}

func (a *aiRecord) observe(raw []byte, r *http.Response, request *url.URL) {
	if a.operation == "视频下载" || a.operation == reasonOperation {
		return
	}
	m := readMeter(raw)
	if cost := quantity(r.Header.Get("X-LiteLLM-Response-Cost")); cost != nil {
		m.Amount = cost
		m.Currency = "USD"
	}
	if strings.HasSuffix(a.operation, "进度") {
		marker := "/responses/"
		if a.operation == "建模进度" {
			marker = "/v3/tasks/"
		}
		if a.operation == "视频进度" {
			marker = "/videos/"
		}
		_, id, _ := strings.Cut(request.EscapedPath(), marker)
		if value, e := url.PathUnescape(id); e == nil && value != "" {
			m.remote = hash(value)
		}
	}
	if m.seconds > 86400 {
		m.seconds = 0
	}
	if a.operation == "视频" && m.seconds == 0 {
		m.seconds = a.duration
	}
	m.sanitize()
	a.meter = m
}

const operationKind = `CASE WHEN a.operation IN ('文本','正面检查') THEN 'text' WHEN a.operation='视频' THEN 'video' WHEN a.operation='建模提交' THEN 'model' ELSE 'image' END`

// One ledger entry per submit, including failed attempts. GETs can update only
// the original matching submission, even if resumed by a different job.
func (a aiRecord) account(c context.Context, id int64, host, method string, ok bool) {
	if a.jobID == 0 {
		return
	}
	m := a.meter
	var err error
	if method == "POST" && !strings.HasSuffix(a.operation, "进度") {
		if ok && m.completed && m.output == 0 {
			m.output = 1
		}
		_, err = db.Exec(c, `INSERT INTO order_usage(source,oid,step,kind,job,started,host,request_id,remote_hash,tokens,amount,currency,basis,failed,output_count,seconds,credits)
 SELECT 'api:'||a.id,j.oid,j.kind,`+operationKind+`,j.id,a.started,a.host,a.request_id,$2,$3,$4,$5,CASE WHEN $5='' THEN '' ELSE 'response' END,a.failure<>'',$6,$7,$8
 FROM ai_calls a JOIN jobs j ON j.id=a.job_id WHERE a.id=$1 AND j.oid IS NOT NULL AND a.operation IN ('图像','白模','建模提交','文本','正面检查','视频')
 ON CONFLICT DO NOTHING`, id, m.remote, m.Tokens, m.Amount, m.Currency, m.output, m.seconds, m.credits)
	} else if strings.HasSuffix(a.operation, "进度") && m.remote != "" && m.completed {
		_, err = db.Exec(c, `UPDATE order_usage SET output_count=greatest(output_count,$3,1),
 seconds=coalesce(nullif($4,0),seconds),credits=greatest(credits,$5),
 amount=CASE WHEN basis='ledger' THEN amount ELSE coalesce($6,amount) END,currency=CASE WHEN basis<>'ledger' AND $6::numeric IS NOT NULL THEN $7 ELSE currency END,
 basis=CASE WHEN basis='ledger' OR $6 IS NULL THEN basis ELSE 'response' END
 WHERE source=(SELECT source FROM order_usage WHERE host=$1 AND remote_hash=$2 AND oid=(SELECT oid FROM jobs WHERE id=$8)
 ORDER BY started DESC LIMIT 1) `, host, m.remote, m.output, m.seconds, m.credits, m.Amount, m.Currency, a.jobID)
	}
	if err != nil {
		log.Printf("usage recording failed for call %d: %v", id, err)
	}
}

func backfillUsage() error {
	_, err := db.Exec(ctx, `WITH old AS (
 SELECT a.*,row_number() OVER (PARTITION BY a.job_id,a.operation ORDER BY a.id DESC) AS last FROM ai_calls a
 WHERE method='POST' AND operation IN ('图像','白模','建模提交','文本','正面检查','视频'))
 INSERT INTO order_usage(source,oid,step,kind,job,started,host,request_id,remote_hash,failed,output_count,seconds,credits)
 SELECT 'api:'||a.id,j.oid,j.kind,`+operationKind+`,j.id,a.started,a.host,a.request_id,
 CASE WHEN a.last=1 AND j.external_id<>'' AND a.operation NOT IN ('文本','正面检查') THEN encode(sha256(convert_to(j.external_id,'UTF8')),'hex') ELSE '' END,
 a.failure<>'',CASE WHEN a.last=1 AND (j.state='done' OR j.model_ready) AND a.operation NOT IN ('文本','正面检查') THEN 1 ELSE 0 END,
 CASE WHEN a.operation='视频' THEN coalesce(substring(a.options FROM '([0-9]{1,5}) s')::integer,0) ELSE 0 END,
 CASE WHEN a.operation='建模提交' AND a.last=1 THEN j.credits ELSE 0 END
 FROM old a JOIN jobs j ON a.job_id=j.id WHERE j.oid IS NOT NULL ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT event_id,task,result,failed,extract(epoch from logged_at)::bigint FROM node_events e
 WHERE kind='ai' AND task IS NOT NULL AND NOT EXISTS(SELECT FROM order_usage WHERE source='pc:'||e.event_id)`)
	if err != nil {
		return err
	}
	var items []nodeEvent
	for rows.Next() {
		var e nodeEvent
		e.Kind = "ai"
		if err = rows.Scan(&e.ID, &e.Task, &e.Result, &e.Failed, &e.Ts); err != nil {
			rows.Close()
			return err
		}
		items = append(items, e)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, e := range items {
		if err = storeNodeUsage(tx, e, time.Unix(e.Ts, 0)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Manual reconciliation is limited to gaps. A verified provider bill takes
// precedence if it arrives later. Never write manufacturing costs here.
func settleUsage(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var b struct {
		ID, Currency string
		Amount       *float64
	}
	if !input(w, r, &b) {
		return
	}
	m := callMeter{Amount: b.Amount, Currency: b.Currency}
	m.sanitize()
	if m.Amount == nil || len(b.ID) > 64 {
		fail(w, 400, "请核对实际金额和币种")
		return
	}
	oid := r.PathValue("id")
	tag, e := db.Exec(r.Context(), `UPDATE order_usage SET currency=$3,amount=$4,basis='manual' WHERE oid=$1 AND source=$2 AND amount IS NULL`, oid, b.ID, m.Currency, m.Amount)
	if e != nil || tag.RowsAffected() != 1 {
		fail(w, 409, "账单已变化，请刷新")
		return
	}
	signal(oid)
	send(w, M{"ok": true})
}

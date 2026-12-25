package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Workshop PCs poll outbound. Only an explicit operator request can
// make a source file available to it. It never receives a dashboard token.
func pairNode(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var in struct{ Revoke bool }
	if !input(w, r, &in) {
		return
	}
	key, digest := "", ""
	if !in.Revoke {
		key = token(32)
		digest = hash(key)
	}
	if _, err := db.Exec(ctx, `INSERT INTO workshop(singleton,digest) VALUES(true,$1)
 ON CONFLICT(singleton) DO UPDATE SET digest=excluded.digest,seen=NULL,auto_base=false,external_input=false,vision=false,inspection=false`, digest); err != nil {
		fail(w, 503, "无法更新节点")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	send(w, M{"token": key})
}

func allowWork(step, stage string, s workSnapshot) bool {
	switch stage {
	case "refining", "refine_review", "slicing", "slice_review", "queued", "quality", "packing":
		return step == "refine" || step == "slice" && stage != "refining" && stage != "refine_review" && s.Refined != ""
	}
	return false
}

func requestWork(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var b struct {
		Revision    *int64
		Instruction string
		Refs        []string
		Input       string
		Continuing  bool
		Inspection  string
	}
	if !input(w, r, &b) {
		return
	}
	id, step := r.PathValue("id"), r.PathValue("step")
	checkOnly := b.Inspection == "check"
	if b.Input != "" && (step != "refine" || checkOnly || (b.Input != "model" && b.Input != "refined") || (b.Input == "model" && b.Continuing)) {
		fail(w, 400, "无效精修输入")
		return
	}
	if checkOnly && (step != "refine" || len(b.Refs) > 0 || b.Continuing) || !checkOnly && b.Inspection != "" && (b.Inspection != step || step == "cancel") {
		fail(w, 400, "无效检测模式")
		return
	}
	if (step != "refine" && (len(b.Refs) > 0 || b.Continuing)) || b.Revision == nil || utf8.RuneCountInString(b.Instruction) > 600 || strings.ContainsRune(b.Instruction, 0) {
		fail(w, 400, "请检查版本和提示词")
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "暂时无法派单")
		return
	}
	defer tx.Rollback(ctx)
	var stage, model string
	var snap workSnapshot
	if tx.QueryRow(ctx, "SELECT stage,model,snapshot FROM orders WHERE id=$1 AND work_rev=$2 FOR UPDATE", id, *b.Revision).Scan(&stage, &model, &snap) != nil {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	if step == "cancel" {
		tag, e := tx.Exec(ctx, `UPDATE node_tasks SET state='cancelled',updated=now() WHERE oid=$1 AND revision=$2 AND state IN ('queued','running')`, id, *b.Revision)
		if e != nil || tag.RowsAffected() != 1 {
			fail(w, 409, errWorkChanged.Error())
			return
		}
	} else {
		source, kind := model, "model"
		// Choosing an uploaded result does not imply the PC built its base.
		// Older clients send only Continuing for a base-preserving edit.
		if b.Continuing && (len(b.Refs) == 0 || snap.Refined == "") {
			fail(w, 409, "请确认当前精修成果与参考图")
			return
		}
		if step == "slice" || checkOnly || b.Continuing || b.Input == "refined" {
			source, kind = snap.Refined, "refine"
		}
		if !allowWork(step, stage, snap) || source == "" {
			fail(w, 409, errWorkChanged.Error())
			return
		}
		if printClaimed(tx, id) {
			fail(w, 409, "请先由现场退回打印任务")
			return
		}
		if alreadyWorking(tx, id) {
			fail(w, 409, "请先取消当前 PC 任务")
			return
		}
		refs := map[string]string{}
		for _, role := range b.Refs {
			var key string
			// Freeze only approved assets from the confirmed snapshot. No client file keys.
			if refs[role] != "" || tx.QueryRow(ctx, `SELECT m.key FROM orders o JOIN media m ON m.oid=o.id
 WHERE o.id=$1 AND o.snapshot->>'preview'=o.preview AND o.preview<>'' AND (m.backend='s3' OR m.kind='photo') AND m.kind=$2
 AND m.key=CASE $2 WHEN 'preview' THEN o.preview WHEN 'mono' THEN o.snapshot->>'white'
 WHEN 'model_grid' THEN o.snapshot->>'grid' WHEN 'photo' THEN o.snapshot->>'photo' END`, id, role).Scan(&key) != nil || !materialKey.MatchString(key) {
				fail(w, 409, "参考图未确认或尚未转存，请刷新后再试")
				return
			}
			refs[role] = key
		}
		tag, e := tx.Exec(ctx, `INSERT INTO node_tasks(oid,revision,step,source,instruction,cut,vision_refs,continue_refine,inspection,round_limit,token_limit)
  SELECT oid,$2,$3,key,$4,NULL,$7,$8,$9,p.rounds,CASE WHEN $3='refine' AND $9<>'check' THEN p.tokens ELSE 0 END FROM media CROSS JOIN refine_policy p WHERE oid=$1 AND key=$5 AND kind=$6
  AND (NOT $8 OR EXISTS(SELECT FROM node_tasks t WHERE t.oid=$1 AND t.result=$5 AND t.step='refine' AND t.state='done'))
  AND EXISTS(SELECT FROM workshop WHERE digest<>'')`, id, *b.Revision+1, step, b.Instruction, source, kind, refs, b.Continuing, b.Inspection)
		if e != nil || tag.RowsAffected() != 1 {
			fail(w, 409, "请先配置 PC 节点，并核对上一步文件")
			return
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE orders SET work_rev=work_rev+1,updated=now() WHERE id=$1", id); err != nil || event(tx, id, "node_"+step) != nil || tx.Commit(ctx) != nil {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	signal(id)
	send(w, M{"ok": true})
}

func alreadyWorking(tx pgx.Tx, id string) bool {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM node_tasks n JOIN orders o ON n.oid=o.id AND n.revision=o.work_rev WHERE n.oid=$1 AND n.state IN ('queued','running'))`, id).Scan(&busy)
	return err != nil || busy
}

func nodeAPI(w http.ResponseWriter, r *http.Request) {
	var digest string
	if db.QueryRow(ctx, "SELECT digest FROM workshop WHERE singleton").Scan(&digest) != nil || !same(hash(guard(r)), digest) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/node/prints" || strings.HasPrefix(r.URL.Path, "/node/prints/") {
		stationAPI(w, r)
		return
	}
	if r.URL.Path == "/node/logs" {
		receiveEvents(w, r)
		return
	}
	if (r.URL.Path == "/node/claim" || r.PathValue("version") != "") && nodeUpgrade(w, r) {
		return
	}
	if r.URL.Path == "/node/claim" {
		auto := r.Header.Get("X-Print3D-Auto-Base") == "1"
		inspection := r.Header.Get("X-Print3D-Inspection") == "1"
		vision := r.Header.Get("X-Print3D-Vision") == "1"
		direct := r.Header.Get("X-Print3D-External-Input") == "1"
		_, _ = db.Exec(ctx, `UPDATE workshop SET seen=now(),auto_base=$2,external_input=$3,vision=$4,inspection=$5 WHERE digest=$1 AND (seen IS NULL OR seen<now()-interval '20 seconds' OR auto_base<>$2 OR external_input<>$3 OR vision<>$4 OR inspection<>$5)`, digest, auto, direct, vision, inspection)
		if !direct || !spaceStorageReady() {
			send(w, M{})
			return
		}
		station := ""
		if r.Header.Get("X-Print3D-Studio") == "1" {
			station = stationID(r)
			if station == "" {
				fail(w, 400, "节点标识缺失")
				return
			}
		}
		var raw json.RawMessage
		err := db.QueryRow(ctx, `WITH picked AS (
  SELECT n.id,o.people,o.engraving FROM node_tasks n JOIN orders o ON o.id=n.oid AND o.work_rev=n.revision
  WHERE n.state='queued' AND ($6 OR n.token_limit=0 AND (n.vision_refs='{}' OR n.round_limit=10)) AND ($5 OR n.inspection='') AND ($3 OR n.vision_refs='{}') AND EXISTS(SELECT FROM media m WHERE m.key=n.source AND m.oid=n.oid AND m.backend='s3') AND ($1 OR n.step<>'refine' OR n.cut IS NOT NULL) ORDER BY n.id LIMIT 1 FOR UPDATE OF n SKIP LOCKED)
  UPDATE node_tasks n SET state='running',node_version=$2,updated=now(),station=CASE WHEN n.step='slice' THEN $7::text ELSE '' END,
  inspection=CASE WHEN $5 AND n.inspection='' THEN n.step ELSE n.inspection END FROM picked p WHERE p.id=n.id
  RETURNING jsonb_build_object('id',n.id,'revision',n.revision,'step',n.step,'source',n.source,
  'people',p.people,'engraving',p.engraving,'instruction',n.instruction,'cut',n.cut,
  'refs',ARRAY(SELECT jsonb_object_keys(n.vision_refs)), 'continuing', n.continue_refine,
  'roundLimit',n.round_limit,'tokenLimit',n.token_limit,'inspection',n.inspection,'directUpload',$4::boolean)`, auto, r.Header.Get("X-Print3D-Version"), vision, r.Header.Get("X-Print3D-Direct-Output") == "1", inspection, r.Header.Get("X-Print3D-Rounds") == "1", station).Scan(&raw)
		if err == pgx.ErrNoRows {
			send(w, M{})
			return
		}
		if err != nil {
			fail(w, 503, "Unavailable")
			return
		}
		send(w, raw)
		return
	}
	n, err := strconv.ParseInt(r.PathValue("task"), 10, 64)
	// A lost final response can arrive after the order revision has advanced.
	// Acknowledge the original task only, without exposing its media key.
	if r.PathValue("op") == "receipt" && r.Method == "GET" {
		revision, parseErr := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if err != nil || parseErr != nil {
			fail(w, 400, "Invalid receipt")
			return
		}
		var done bool
		if db.QueryRow(r.Context(), `SELECT EXISTS(SELECT FROM node_tasks
 WHERE id=$1 AND revision=$2 AND state='done' AND coalesce(result,'')<>'')`, n, revision).Scan(&done) != nil {
			fail(w, 503, "Unavailable")
			return
		}
		send(w, M{"done": done})
		return
	}
	if r.PathValue("op") == "inspection" && err == nil {
		receiveInspection(w, r, n)
		return
	}
	var id, step, key string
	var canUpload bool
	var rev int64
	if err != nil || db.QueryRow(ctx, `SELECT oid,step,source,revision,inspection='' OR (inspection<>'check' AND coalesce(print_report->>'blocked','true')='false') FROM node_tasks n JOIN orders o ON o.id=n.oid AND o.work_rev=n.revision
 WHERE n.id=$1 AND n.state='running' AND (n.station='' OR n.station=$2)`, n, stationID(r)).Scan(&id, &step, &key, &rev, &canUpload) != nil {
		fail(w, 409, "Expired")
		return
	}
	if op := r.PathValue("op"); !canUpload && (op == "result" || op == "part" || op == "complete") {
		fail(w, 409, "必须先通过打印适应性检查")
		return
	}
	switch r.PathValue("op") {
	case "input":
		fail(w, http.StatusGone, "请更新 PC 节点以使用 S3 外链")
	case "source", "reference":
		if r.Method != "GET" {
			fail(w, 405, "GET")
			return
		}
		if r.PathValue("op") == "reference" {
			if step != "refine" || db.QueryRow(r.Context(), `SELECT vision_refs->>($2::text) FROM node_tasks
 WHERE id=$1 AND state='running' AND revision=$3`, n, r.URL.Query().Get("role"), rev).Scan(&key) != nil || key == "" {
				fail(w, 403, "未授权的参考图")
				return
			}
			if r.URL.Query().Get("role") == "photo" {
				// A domestic original may be in private storage. Only materialize
				// an expiring reference after explicit per-task selection.
				photo := key
				key = token(20) + ".jpg"
				if err := publishSmall(id, "ai_reference", key, func(out io.Writer) error {
					b, e := referenceImage([]string{photo})
					if e != nil {
						return e
					}
					_, e = out.Write(b)
					return e
				}); err != nil {
					unavailable(w, err)
					return
				}
			}
		}
		g, err := externalGrant(id, key, 900)
		if err != nil {
			unavailable(w, err)
			return
		}
		writeGrant(w, g)
	case "part", "complete":
		nodeTransfer(w, r, n, id, step, key, rev)
	case "result":
		if r.Method != "POST" || r.URL.Query().Get("revision") != strconv.FormatInt(rev, 10) {
			fail(w, 409, "Expired")
			return
		}
		r.SetPathValue("id", id)
		r.SetPathValue("step", step)
		saveProduction(w, r, n)
	case "report":
		if r.Method != "POST" {
			fail(w, 405, "POST")
			return
		}
		var b struct {
			Failed  bool
			Message string
		}
		if !input(w, r, &b) {
			return
		}
		if utf8.RuneCountInString(b.Message) > 500 {
			fail(w, 400, "Message too long")
			return
		}
		tag, e := db.Exec(ctx, `UPDATE node_tasks SET message=$2,state=CASE WHEN $3 THEN 'failed' ELSE state END,updated=now() WHERE id=$1 AND state='running'`, n, b.Message, b.Failed)
		if e != nil || tag.RowsAffected() != 1 {
			fail(w, 409, "Expired")
			return
		}
		signal(id)
		send(w, M{"ok": true})
	default:
		fail(w, 404, "Missing")
	}
}

// The node journal survives a lost /report. Never infer failure from silence:
// slicing and mesh operations can legitimately take a long time. Match the
// terminal sequence for one attempt, after allowing time for pending reports.
func recoverFailedNodeReports() {
	rows, err := db.Query(ctx, `
 WITH failures AS (
 SELECT t.id, f.result
 FROM node_tasks t JOIN orders o ON o.id=t.oid AND o.work_rev=t.revision
 CROSS JOIN LATERAL (
  SELECT seq,kind,title,failed,received_at FROM node_events WHERE task=t.id ORDER BY seq DESC LIMIT 1
 ) terminal
 CROSS JOIN LATERAL (
  SELECT seq,result FROM node_events WHERE task=t.id AND kind='runtime' AND failed AND title='工序失败'
   AND seq<terminal.seq ORDER BY seq DESC LIMIT 1
 ) f
 WHERE t.state='running' AND t.result IS NULL
 AND terminal.kind='runtime' AND terminal.failed AND terminal.title='任务通信异常'
 AND terminal.received_at < now()-interval '1 minute' AND t.updated<=terminal.received_at
 AND EXISTS(SELECT FROM node_events WHERE task=t.id AND seq>f.seq AND seq<terminal.seq
  AND kind='request' AND title='POST /node/report' AND failed)
 )
 UPDATE node_tasks n SET state='failed',updated=now(),message=left(
 CASE WHEN failures.result LIKE 'AI %SSLEOFError%' THEN 'AI 参数请求时连接中断（SSLEOFError）'
 ELSE coalesce(nullif(failures.result,''),'节点执行失败') END,460) || ' · 失败回传中断，已根据节点日志恢复状态'
 FROM failures WHERE n.id=failures.id AND n.state='running' AND n.result IS NULL
 RETURNING n.oid`)
	if err != nil {
		log.Print("node report recovery unavailable")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var oid string
		if err := rows.Scan(&oid); err != nil {
			log.Print("node report recovery read failed")
			return
		}
		signal(oid)
	}
	if rows.Err() != nil {
		log.Print("node report recovery incomplete")
	}
}

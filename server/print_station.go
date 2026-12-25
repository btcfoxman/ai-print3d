package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Only the installation knows the raw ID. The dashboard uses a short label.
func stationID(r *http.Request) string {
	id := r.Header.Get("X-Print3D-Install")
	if !uploadID.MatchString(id) {
		return ""
	}
	return hash(id)
}

func hasPrintJob(tx pgx.Tx, id string) bool {
	var found bool
	return tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM print_jobs WHERE oid=$1)", id).Scan(&found) != nil || found
}

func printClaimed(tx pgx.Tx, id string) bool {
	var found bool
	return tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM print_jobs WHERE oid=$1 AND state='claimed')", id).Scan(&found) != nil || found
}

const stationWork = ` FROM print_jobs p JOIN orders o ON o.id=p.oid
 JOIN media m ON m.key=p.slice_key AND m.oid=o.id AND m.kind='slice' AND m.backend='s3'
 WHERE p.device=$1 AND p.slice_key=o.snapshot->>'slice'
 AND ((p.state='review' AND o.stage='slice_review') OR (p.state IN ('assigned','claimed') AND o.stage='queued'))
 AND NOT EXISTS(SELECT FROM node_tasks n WHERE n.oid=p.oid AND n.revision=o.work_rev AND n.state IN ('queued','running'))`

func stationAPI(w http.ResponseWriter, r *http.Request) {
	device := stationID(r)
	if device == "" {
		fail(w, 403, "节点标识无效")
		return
	}
	if r.URL.Path == "/node/prints" {
		_, err := db.Exec(r.Context(), `INSERT INTO print_stations(device) VALUES($1)
 ON CONFLICT(device) DO UPDATE SET seen=now() WHERE print_stations.seen<now()-interval '15 seconds'`, device)
		var jobs json.RawMessage
		if err == nil {
			err = db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object('id',o.id,'revision',o.work_rev,
 'key',p.slice_key,'state',p.state,'people',o.people,
 'task',(SELECT n.id FROM node_tasks n WHERE n.oid=o.id AND n.result=p.slice_key AND n.step='slice' AND n.state='done' ORDER BY n.id DESC LIMIT 1)) ORDER BY p.updated),'[]')`+stationWork, device).Scan(&jobs)
		}
		if err != nil {
			fail(w, 503, "暂时无法读取打印任务")
			return
		}
		send(w, M{"jobs": jobs, "station": device[:10]})
		return
	}
	if r.Method == "GET" {
		rev, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		id := r.PathValue("id")
		var key string
		if err != nil || db.QueryRow(r.Context(), "SELECT p.slice_key"+stationWork+" AND o.id=$2 AND o.work_rev=$3", device, id, rev).Scan(&key) != nil {
			fail(w, 409, "切片或派单已变更")
			return
		}
		g, err := externalGrant(id, key, 900)
		if err != nil {
			unavailable(w, err)
			return
		}
		writeGrant(w, g)
		return
	}
	updatePrint(w, r, device)
}

func assignPrint(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	updatePrint(w, r, "")
}

// The order lock serializes on-site review, assignment, rework and manual actions.
// This handler only records operator decisions. It never sends machine commands.
func updatePrint(w http.ResponseWriter, r *http.Request, device string) {
	var b struct {
		Revision           *int64
		Key, Station, Note string
		Confirmed          bool
	}
	if !input(w, r, &b) {
		return
	}
	b.Note = strings.TrimSpace(b.Note)
	if b.Revision == nil || !materialKey.MatchString(b.Key) || !b.Confirmed || strings.ContainsRune(b.Note, 0) || utf8.RuneCountInString(b.Note) > 200 {
		fail(w, 400, "请确认当前切片版本，原因限 200 字")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	id := r.PathValue("id")
	var stage, state, owner string
	err = tx.QueryRow(ctx, `SELECT o.stage,coalesce(p.state,''),coalesce(p.device,'')
 FROM orders o JOIN media m ON m.oid=o.id AND m.key=o.snapshot->>'slice' AND m.kind='slice' AND m.backend='s3'
 LEFT JOIN print_jobs p ON p.oid=o.id AND p.slice_key=m.key
 WHERE o.id=$1 AND o.work_rev=$2 AND m.key=$3 AND o.stage IN ('slice_review','queued') FOR UPDATE OF o`, id, *b.Revision, b.Key).Scan(&stage, &state, &owner)
	if err != nil || alreadyWorking(tx, id) {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	action := r.PathValue("action")
	next := stage
	if device == "" {
		// A claimed job may be recovered only after the station has gone
		// offline and the operator has explicitly confirmed the bed is idle.
		var target string
		err = tx.QueryRow(ctx, `SELECT min(device) FROM print_stations WHERE left(device,10)=$1 AND seen>now()-interval '90 seconds'
 AND ($2<>'claimed' OR NOT EXISTS(SELECT FROM print_stations WHERE device=$3 AND seen>now()-interval '90 seconds')) HAVING count(*)=1`, b.Station, state, owner).Scan(&target)
		if err != nil || state == "rejected" || (target == owner && state != "returned") {
			fail(w, 409, "请选择在线节点。已领取的任务需先现场退回，驳回的切片需重做。")
			return
		}
		device, action, state = target, "dispatch-print", "assigned"
		if stage == "slice_review" {
			state = "review"
		}
	} else {
		if owner != device {
			fail(w, 409, "打印任务不属于本机")
			return
		}
		switch {
		case action == "approve-slice" && stage == "slice_review" && state == "review":
			next, state = "queued", "claimed"
		case action == "reject-slice" && stage == "slice_review" && state == "review":
			state = "rejected"
		case action == "claim-print" && stage == "queued" && state == "assigned":
			state = "claimed"
		case action == "return-print" && stage == "queued" && (state == "claimed" || state == "assigned"):
			state = "returned"
		case action == "print" && stage == "queued" && state == "claimed":
			next, state = "printing", "printing"
		default:
			fail(w, 409, errWorkChanged.Error())
			return
		}
	}
	if state == "returned" || state == "rejected" {
		if b.Note == "" {
			fail(w, 400, "请填写原因")
			return
		}
	} else {
		b.Note = ""
		if inspectionBlocked(tx, id) {
			fail(w, 409, "当前模型未通过打印检测")
			return
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO print_jobs(oid,slice_key,device,state,note) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(oid) DO UPDATE SET slice_key=excluded.slice_key,device=excluded.device,state=excluded.state,note=excluded.note,updated=now()`, id, b.Key, device, state, b.Note)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE orders SET stage=$2,work_rev=work_rev+1,updated=now() WHERE id=$1`, id, next)
	}
	if err == nil && action == "approve-slice" {
		err = event(tx, id, action)
		action = "claim-print"
	}
	if err != nil || event(tx, id, action) != nil || tx.Commit(ctx) != nil {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	signal(id)
	send(w, M{"ok": true})
}

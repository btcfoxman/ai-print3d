package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type nodeEvent struct {
	Meter                            callMeter
	AIIDRequest                      string
	AIIDBill                         *nodeBill
	ID, Kind, Title, Request, Result string
	Task, Ts                         int64
	Status, Elapsed                  int
	Failed                           bool
}

var sensitiveEvent = regexp.MustCompile(`(?i)https?://[^\s"<>]+|(?:bearer\s+|sk-)[\w+/=_.-]+|(?:api[_-]?key|token|password|secret|authorization|x-amz-signature)[\\"' :=]+[^\s"\\,}]+`)

func eventKind(k string) bool { return k == "runtime" || k == "ai" || k == "request" || k == "poll" }

func receiveEvents(w http.ResponseWriter, r *http.Request) {
	var events []nodeEvent
	if !input(w, r, &events) {
		return
	}
	if len(events) == 0 || len(events) > 32 {
		fail(w, 400, "Invalid batch")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	clean := func(s string) string {
		s = strings.ReplaceAll(strings.ReplaceAll(s, guard(r), "[hidden]"), "\x00", "")
		return sensitiveEvent.ReplaceAllString(s, "[hidden]")
	}
	for _, e := range events {
		if !uploadID.MatchString(e.ID) || !eventKind(e.Kind) || e.Task < 0 || e.Status < 0 || e.Status > 599 || e.Elapsed < 0 || e.Elapsed > 86400000 ||
			utf8.RuneCountInString(e.Title) > 160 || utf8.RuneCountInString(e.Request) > 4200 || utf8.RuneCountInString(e.Result) > 4200 {
			fail(w, 400, "Invalid log")
			return
		}
		// Offline events can arrive after the order has advanced or the job failed.
		// Never mutate task state from the diagnostic channel.
		at := time.Unix(e.Ts, 0)
		if e.Ts < time.Now().Add(-24*time.Hour).Unix() || e.Ts > time.Now().Add(5*time.Minute).Unix() {
			continue
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO node_events(event_id,task,logged_at,kind,title,failed,status,elapsed,request,result)
    SELECT $1,NULLIF($2::bigint,0),$3,$4,$5,$6,$7,$8,$9,$10
    WHERE $2=0 OR EXISTS(SELECT FROM node_tasks WHERE id=$2)
    ON CONFLICT(event_id) DO NOTHING`, e.ID, e.Task, at, e.Kind, clean(e.Title), e.Failed, e.Status, e.Elapsed, clean(e.Request), clean(e.Result))
		if err == nil && e.Task > 0 {
			err = storeNodeUsage(tx, e, at)
		}
		if err != nil {
			fail(w, 503, "Unavailable")
			return
		}
	}
	if tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, M{"ok": true, "billing": true})
}

func nodeLogs(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind != "" && !eventKind(kind) && kind != "failed" {
		fail(w, 400, "Invalid kind")
		return
	}
	var before, task int64
	for k, p := range map[string]*int64{"before": &before, "task": &task} {
		if v := q.Get(k); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 {
				fail(w, 400, "Invalid filter")
				return
			}
			*p = n
		}
	}
	var rows json.RawMessage
	err := db.QueryRow(r.Context(), `SELECT coalesce(json_agg(x ORDER BY x.seq DESC),'[]') FROM (
 SELECT e.seq,e.task,n.oid,n.step,e.logged_at,e.received_at,e.kind,e.title,e.status,e.failed,e.elapsed,e.request,e.result
 FROM node_events e LEFT JOIN node_tasks n ON n.id=e.task
 WHERE ($1::bigint=0 OR e.seq<$1) AND ($2::bigint=0 OR e.task=$2)
 AND (($3::text='' AND (e.kind<>'poll' OR e.failed)) OR e.kind=$3 OR ($3='failed' AND e.failed))
 ORDER BY e.seq DESC LIMIT 40) x`, before, task, kind).Scan(&rows)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	send(w, rows)
}

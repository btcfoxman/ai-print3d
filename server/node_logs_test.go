package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNodeDiagnosticsArePrivateAndIdempotent(t *testing.T) {
	checkoutDatabase(t)
	id, secret := token(14), token(32)
	var task int64
	if _, err := db.Exec(ctx, `INSERT INTO orders(id,owner_hash,stage,region,currency,price) VALUES($1,'test','refining','cn','cny',11900)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO workshop(singleton,digest) VALUES(true,$1) ON CONFLICT(singleton) DO UPDATE SET digest=$1`, hash(secret)); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO node_tasks(oid,step,revision,source,instruction,state) VALUES($1,'refine',1,'abc','test','failed') RETURNING id`, id).Scan(&task); err != nil {
		t.Fatal(err)
	}
	h := routes()
	request := func(key, route string, b []nodeEvent, status int) string {
		t.Helper()
		method := "GET"
		if b != nil {
			method = "POST"
		}
		enc, _ := json.Marshal(b)
		r := httptest.NewRequest(method, route, bytes.NewReader(enc))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(route, w.Code)
		}
		return w.Body.String()
	}
	batch := []nodeEvent{
		{ID: token(16), Kind: "ai", Title: "chat", Task: task, Ts: time.Now().Unix(), Failed: true, Status: 400, Request: "test prompt " + secret, Result: "https://example.org/?sig=hiddenurl Bearer private-key AI error"},
		{ID: token(16), Kind: "poll", Title: "poll", Ts: time.Now().Unix()},
		{ID: token(16), Kind: "runtime", Title: "old", Ts: time.Now().Add(-25 * time.Hour).Unix()},
	}
	request("wrong", "/node/logs", batch, 403)
	request(secret, "/node/logs", batch, 200)
	request(secret, "/node/logs", batch, 200)
	request(secret, "/admin/node/logs", nil, 403)
	adminKey := env("ADMIN_TOKEN")
	request(adminKey, "/admin/node/logs?task=invalid", nil, 400)
	for _, q := range []string{"", "?task=" + strconv.FormatInt(task, 10), "?kind=ai", "?kind=failed"} {
		result := request(adminKey, "/admin/node/logs"+q, nil, 200)
		if strings.Contains(result, secret) || strings.Contains(result, "hiddenurl") || strings.Contains(result, "private-key") || strings.Count(result, "test prompt") != 1 || !strings.Contains(result, id) || !strings.Contains(result, "AI error") || strings.Contains(result, "poll") {
			t.Fatal("log filtering or redaction")
		}
	}
	if !strings.Contains(request(adminKey, "/admin/node/logs?kind=poll", nil, 200), "poll") {
		t.Fatal("missing idle poll")
	}
	var count int
	if err := db.QueryRow(ctx, "select count(*) from node_events").Scan(&count); err != nil || count != 2 {
		t.Fatal("events not idempotent", count, err)
	}
}

func TestRecoverLostNodeFailureOnlyAfterTerminalEvents(t *testing.T) {
	checkoutDatabase(t)
	for _, scenario := range []string{"lost", "progress", "stale", "cancelled", "done", "recent", "no-report", "continued"} {
		id := token(14)
		state, want := "running", "running"
		if scenario == "lost" {
			want = "failed"
		}
		if scenario == "cancelled" || scenario == "done" {
			state = scenario
			want = state
		}
		if _, err := db.Exec(ctx, `INSERT INTO orders(id,owner_hash,stage,region,currency,price,work_rev)
   VALUES($1,'test','refining','cn','cny',11900,1)`, id); err != nil {
			t.Fatal(err)
		}
		rev := 1
		if scenario == "stale" {
			rev = 0
		}
		var task int64
		if err := db.QueryRow(ctx, `INSERT INTO node_tasks(oid,step,revision,source,instruction,state,updated)
   VALUES($1,'refine',$2,'abc','',$3,now()-interval '1 hour') RETURNING id`, id, rev, state).Scan(&task); err != nil {
			t.Fatal(err)
		}
		event := func(kind, title string, failed bool) {
			when := time.Now().Add(-time.Minute * 2)
			if scenario == "recent" {
				when = time.Now()
			}
			if _, err := db.Exec(ctx, `INSERT INTO node_events(event_id,task,logged_at,received_at,kind,title,failed,status,elapsed,request,result)
   VALUES($1,$2,$3,$3,$4,$5,$6,0,0,'','AI 服务或参数校验失败 · SSLEOFError')`, token(16), task, when, kind, title, failed); err != nil {
				t.Fatal(err)
			}
		}
		event("runtime", "工序失败", true)
		if scenario != "no-report" {
			event("request", "POST /node/report", true)
		}
		if scenario != "progress" {
			event("runtime", "任务通信异常", true)
		}
		if scenario == "continued" {
			event("runtime", "工序进度", false)
		}
		recoverFailedNodeReports()
		recoverFailedNodeReports()
		var message string
		if err := db.QueryRow(ctx, `SELECT state,message FROM node_tasks WHERE id=$1`, task).Scan(&state, &message); err != nil || state != want || want == "failed" && !strings.Contains(message, "SSLEOFError") {
			t.Fatal(scenario, state, message, err)
		}
	}
}

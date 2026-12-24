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

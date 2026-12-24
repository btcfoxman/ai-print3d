package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUsageLedgerAndRefunds(t *testing.T) {
	checkoutDatabase(t)
	oid := token(14)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,stage,region,currency,price) VALUES($1,'x','review','cn','cny',8900)", oid); err != nil {
		t.Fatal(err)
	}
	var j int64
	if err := db.QueryRow(ctx, `INSERT INTO jobs(oid,kind,payload) VALUES($1,'preview','{}') RETURNING id`, oid).Scan(&j); err != nil {
		t.Fatal(err)
	}
	rec := aiRecord{jobID: j, operation: "图像", meter: readMeter([]byte(`{"id":"resp_test","status":"queued"}`))}
	rec.save(time.Now(), "api.aiid.edu.kg", "POST", 200, "r1", "", "", nil)
	rec.operation = "图像进度"
	rec.meter = readMeter([]byte(`{"id":"resp_test","status":"completed","output":[{"url":"https://example.com/1"}]}`))
	for range 2 {
		rec.save(time.Now(), "api.aiid.edu.kg", "GET", 200, "r2", "", "", nil)
	}
	rec.operation = "正面检查"
	rec.meter = readMeter([]byte(`{"usage":{"input_tokens":300,"output_tokens":21}}`))
	rec.save(time.Now(), "api.aiid.edu.kg", "POST", 200, "r3", "", "", nil)
	old := aiClient
	defer func() { aiClient = old }()
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/api/status":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("unnecessary credential")
			}
			send(w, M{"success": true, "data": M{"quota_per_unit": 500000, "quota_display_type": "CUSTOM", "custom_currency_symbol": "💎", "custom_currency_exchange_rate": 1}})
		case "/api/log/token":
			if r.Header.Get("Authorization") != "Bearer test" {
				t.Fatal("missing credential")
			}
			send(w, M{"success": true, "data": []gatewayLog{
				{Request: "r1", Type: 2, Quota: 40000, Other: `{"response_id":"resp_test"}`},
				{Type: 6, Quota: 10000, Other: `{"response_id":"resp_test"}`},
				{Request: "r2", Type: 2, Quota: 5000000}, {Request: "other", Type: 2, Quota: 7000000},
				{Request: "r3", Type: 2, Quota: 5000, Prompt: 300, Completion: 21},
			}})
		default:
			t.Fatal("wrong endpoint")
		}
		return w.Result(), nil
	})}
	for range 2 {
		if err := backfillUsage(); err != nil {
			t.Fatal(err)
		}
		if err := reconcileProvider("api.aiid.edu.kg", "test"); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=2 AND sum(amount)=0.07 AND sum(tokens)=321 AND sum(output_count)=1 AND bool_and(currency='💎') FROM order_usage WHERE oid=$1`, oid).Scan(&ok); err != nil || !ok {
		t.Fatal("incorrect billing", err)
	}
}
func TestRefinePolicyAndPrivateArchive(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	call := func(path, body, key string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	k := env("ADMIN_TOKEN")
	path := "/admin/node/policy"
	call(path, "", "wrong", 403)
	if !strings.Contains(call(path, "", k, 200), `"rounds":10,"tokens":0`) {
		t.Fatal("defaults")
	}
	call(path, `{"rounds":31,"tokens":0}`, k, 400)
	call(path, `{"rounds":2,"tokens":2500}`, k, 200)
	oid, secret := token(14), token(32)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,stage,region,currency,price) VALUES($1,'x','refining','cn','cny',8900)", oid); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(ctx, "INSERT INTO workshop(singleton,digest) VALUES(true,$1)", hash(secret))
	var task int64
	if err := db.QueryRow(ctx, "INSERT INTO node_tasks(oid,step,revision,source,instruction) VALUES($1,'refine',1,'src','private') RETURNING id", oid).Scan(&task); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	eid := token(16)
	const rid = "20261224111111123456789abcdefghABCDEFG1"
	b, _ := json.Marshal([]nodeEvent{
		{ID: eid, AIIDRequest: rid, Task: task, Kind: "ai", Title: "chat", Ts: now, Result: `{"model":"vision","usage":{"prompt_tokens":168,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":30,"cache_creation_tokens":10},"total_tokens":188}}`},
		{ID: token(16), Task: task, Kind: "runtime", Title: "精修轮次", Ts: now, Result: `{"round":1,"decision":"accept","vertices":30,"strokes":[{"crop":1,"feature":"nose","x":450,"y":510,"radius":2,"move":[0,0,0.2],"secret":"private"}]}`},
		{ID: token(16), Task: task, Kind: "runtime", Title: "选定精修轮次", Ts: now, Result: `{"best":1}`},
	})
	for range 2 {
		call("/node/logs", string(b), secret, 200)
	}
	call("/admin/node/samples", "", "wrong", 403)
	raw := call("/admin/node/samples", "", k, 200)
	if strings.Count(raw, "nose") != 1 || strings.Contains(raw, "private") || strings.Contains(raw, oid) || !strings.Contains(raw, `"selected": true`) {
		t.Fatal(raw)
	}
	path = "/admin/node/prices"
	call(path, "", "wrong", 403)
	call(path, `{"currency":"USD","rates":{"input":-1}}`, k, 400)
	call(path, `{"currency":"USD","rates":{"input":1,"output":5}}`, k, 200)
	route := "/admin/orders/" + oid + "/materials"
	if strings.Contains(call(route, "", k, 200), `"basis":"estimate"`) {
		t.Fatal("partial estimate")
	}
	call(path, `{"model":"vision","currency":"CNY","rates":{"input":2,"output":5,"read":1,"write":10}}`, k, 200)
	m := call(route, "", k, 200)
	if !strings.Contains(m, `"tokens":188`) || !strings.Contains(m, `"basis":"estimate"`) || !strings.Contains(m, `"amount":0.000486`) {
		t.Fatal(m)
	}
	if _, err := db.Exec(ctx, "UPDATE order_usage SET amount=0,currency='USD',basis='response'"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(call(route, "", k, 200), "estimate") {
		t.Fatal("estimate replaced receipt")
	}
	receipt := func(request string, debit, refund int64) {
		t.Helper()
		raw, _ := json.Marshal([]M{{"id": eid, "task": task, "kind": "ai", "ts": now, "aiidRequest": request,
			"aiidBill": M{"currency": "💎", "unit": 500000, "rate": 1, "debit": debit, "refund": refund, "tokens": 200}}})
		call("/node/logs", string(raw), secret, 200)
	}
	receipt(rid+"x", 7000000, 0)
	receipt(rid, 10, 11)
	receipt("20261224111111123456789abcdefghABCDEFG2", 8000000, 0)
	if strings.Contains(call(route, "", k, 200), `"basis":"ledger"`) {
		t.Fatal("accepted mismatched or malformed bill")
	}
	for range 2 {
		receipt(rid, 6666300, 7)
	}
	m = call(route, "", k, 200)
	if strings.Count(m, `"basis":"ledger"`) != 1 || !strings.Contains(m, `"amount":13.332586`) || !strings.Contains(m, `"tokens":188`) || strings.Contains(m, rid) {
		t.Fatal("expected one net bill and original token count", m)
	}
	receipt(rid, 6666300, 6666300)
	receipt(rid, 6666300, 7)
	call("/node/logs", string(b), secret, 200)
	if err := backfillUsage(); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(amount=0 AND basis='ledger' AND currency='💎' AND tokens=188) FROM order_usage WHERE oid=$1`, oid).Scan(&ok); err != nil || !ok {
		t.Fatal("replay overwrote full refund", err)
	}
}

func TestCacheSplits(t *testing.T) {
	for _, raw := range []string{
		`{"usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":5,"output_tokens":10}}`,
		`{"usage":{"input_tokens":125,"input_tokens_details":{"cached_tokens":20,"cache_creation_tokens":5},"output_tokens":10,"total_tokens":135}}`,
	} {
		m := readMeter([]byte(raw))
		if m.split == nil || m.split.Input != 100 || m.split.Read != 20 || m.split.Write != 5 || *m.Tokens != 135 {
			t.Fatal("incorrect split", raw)
		}
	}
}

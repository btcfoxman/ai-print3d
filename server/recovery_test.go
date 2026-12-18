package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManualTransfer(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("ALIPAY_APP_ID", "shop")
	t.Setenv("ALIPAY_SECRET", "example")
	t.Setenv("ALIPAY_BASE_URL", "https://gateway.example")
	t.Setenv("SALES_ENABLED", "false")
	cookie, principal := loginFixture(t)
	id, owner, adminKey := token(14), token(32), env("ADMIN_TOKEN")
	create := func(id string) {
		_, e := db.Exec(ctx, `INSERT INTO orders(id,owner_hash,region,price,currency,provider,checkout_id,shipping,checkout_until)
 VALUES($1,$2,'cn',8900,'cny','alipay',$3,'{"name":"test"}',now()+interval '2 hours')`, id, principal, "ref"+id)
		if e != nil {
			t.Fatal(e)
		}
	}
	create(id)
	h := routes()
	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		if key == owner {
			req.AddCookie(cookie)
		}
		h.ServeHTTP(w, req)
		return w
	}
	submit := func(id, key, body string) *httptest.ResponseRecorder {
		return call("POST", "/admin/orders/"+id+"/manual-payment", key, body)
	}
	old := client
	defer func() { client = old }()
	status, amount := "WAIT_PAY", "89.00"
	client = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/api/publicly/external/pay/order/query" {
			return nil, io.EOF
		}
		oid := r.URL.Query().Get("extOrderNo")
		payload, _ := json.Marshal(M{"extOrderNo": oid, "gatewayOrderNo": "ref" + oid, "tradeNo": "tx" + oid, "amount": amount, "status": status})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})}
	const note = `{"remark":"  已核实转账到账  ","amount":1,"stage":"shipped"}`
	if submit(id, owner, note).Code != 403 || submit(id, "", note).Code != 403 || submit(id, adminKey, `{"remark":" "}`).Code != 400 {
		t.Fatal("manual payment permissions or validation")
	}
	amount = "1.00"
	if submit(id, adminKey, note).Code != 409 {
		t.Fatal("gateway mismatch accepted")
	}
	amount = "89.00"
	status = "UNKNOWN"
	if submit(id, adminKey, note).Code != 503 {
		t.Fatal("unknown status accepted")
	}
	status = "WAIT_PAY"
	results := make(chan *httptest.ResponseRecorder, 5)
	for range 5 {
		go func() { results <- submit(id, adminKey, note) }()
	}
	booked := 0
	for range 5 {
		w := <-results
		if w.Code != 200 {
			t.Fatal("concurrent recovery", w.Code, w.Body.String())
		}
		switch field(decodePay(w.Body), "status") {
		case "booked":
			booked++
		case "already_paid":
		default:
			t.Fatal("incorrect response")
		}
	}
	if booked != 1 {
		t.Fatal("payment applied more than once")
	}
	w := call("GET", "/orders/"+id, owner, "")
	d := decodePay(w.Body)
	if d["manual"] != true || field(d, "stage") != "paid" || field(d, "price") != "8900" || d["remark"] != nil || call("GET", "/spaces/"+id, owner, "").Code != 200 {
		t.Fatal("order access or amount")
	}
	if submit(id, adminKey, `{"remark":"overwrite"}`).Code != 200 {
		t.Fatal("manual retry")
	}
	status = "SUCCESS"
	reconcilePending()
	reconcilePending()
	var paid, manual, duplicate, spaces int
	var original bool
	e := db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE action='paid'),count(*) FILTER(WHERE action='manual-payment:已核实转账到账'),
 count(*) FILTER(WHERE action LIKE 'duplicate-alipay:%'),(SELECT count(*) FROM spaces WHERE id=$1),
 (SELECT stage='paid' AND payment_id='manual:'||id AND shipping->>'name'='test' FROM orders WHERE id=$1) FROM events WHERE oid=$1`, id).Scan(&paid, &manual, &duplicate, &spaces, &original)
	if e != nil || paid != 1 || manual != 1 || duplicate != 1 || spaces != 1 || !original {
		t.Fatal("lost original or duplicate event", e, paid, manual, duplicate, spaces)
	}
	dashboard := call("GET", "/admin/orders", adminKey, "")
	if dashboard.Code != 200 || !strings.Contains(dashboard.Body.String(), "已核实转账到账") || !strings.Contains(dashboard.Body.String(), "alipay:tx"+id) {
		t.Fatal("missing admin receipt", dashboard.Code)
	}
	other := token(14)
	create(other)
	if w := submit(other, adminKey, note); field(decodePay(w.Body), "status") != "online" {
		t.Fatal("gateway payment must win")
	}
	if submit(other, adminKey, note).Code != 409 {
		t.Fatal("overwrote gateway payment")
	}
	expired := token(14)
	create(expired)
	expireCheckout(expired, "ref"+expired)
	status = "FAILED"
	if submit(expired, adminKey, note).Code != 409 {
		t.Fatal("restored order beyond capacity")
	}
	if _, e = db.Exec(ctx, "UPDATE orders SET created=created-interval '2 days'"); e != nil {
		t.Fatal(e)
	}
	if w := submit(expired, adminKey, note); w.Code != 200 {
		t.Fatal("closed checkout recovery", w.Body)
	}
	var left int
	if db.QueryRow(ctx, capacitySQL).Scan(&left) != nil || left != 1 {
		t.Fatal("reactivation quota", left)
	}
	path := "/orders/" + expired
	if field(decodePay(call("GET", path, owner, "").Body), "needsAddress") != "true" {
		t.Fatal("missing address not shown")
	}
	const addr = `{"delivery":{"name":"测试","state":"浙江","city":"杭州市西湖区","street":"测试地址1号","phone":"13800000000"}}`
	if call("POST", path+"/address", "other", addr).Code != 403 || call("POST", path+"/address", owner, "{}").Code != 400 || call("POST", path+"/address", owner, addr).Code != 200 || call("POST", path+"/address", owner, addr).Code != 409 {
		t.Fatal("address ownership or one-time fill")
	}
	if field(decodePay(call("GET", path, owner, "").Body), "needsAddress") != "false" {
		t.Fatal("address not stored")
	}
}

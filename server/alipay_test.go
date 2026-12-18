package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAlipaySigning(t *testing.T) {
	t.Setenv("ALIPAY_SECRET", "sample")
	body := decodePay(strings.NewReader(`{"sign":"ignored","appId":"demo","amount":89.00,"timestamp":1770000000,"extOrderNo":"abc","uid":""}`))
	if alipaySignature(body) != "7fe11770742f80c13b3abedb951feb5b2951f78c04adc39f9b13b2fee5dfbfed" {
		t.Fatal("unexpected signature")
	}
	for _, s := range []string{"89", "89.0", "89.00"} {
		if cents(s) != 8900 {
			t.Fatal("currency conversion")
		}
	}
	for _, s := range []string{"89.0001", "8.9e1", "88.99", "-89", ""} {
		if cents(s) == 8900 {
			t.Fatal("accepted wrong total")
		}
	}
	if securePayURL("javascript:alert(1)") || securePayURL("http://example.org") {
		t.Fatal("insecure cashier")
	}
}

func TestAlipayCheckout(t *testing.T) {
	checkoutDatabase(t)
	for k, v := range map[string]string{"ALIPAY_APP_ID": "demo", "ALIPAY_SECRET": "sample", "ALIPAY_BASE_URL": "https://gateway.example", "ALIPAY_CHECKOUT_URL": "", "PAYMENT_CHANNELS": "alipay"} {
		t.Setenv(k, v)
	}
	if !enabled("alipay") || enabled("us") || enabled("cn") {
		t.Fatal("wrong channels")
	}
	h := routes()
	cookie, _ := loginFixture(t)
	post := func(path, key, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		if key == "" && strings.HasPrefix(path, "/orders") {
			req.AddCookie(cookie)
		}
		h.ServeHTTP(w, req)
		return w
	}
	old := client
	defer func() { client = old }()
	var id string
	status, amount, ref := "WAIT_PAY", "89.00", "gate1"
	queries := 0
	client = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Host != "gateway.example" {
			t.Fatal("wrong gateway")
		}
		var data M
		switch r.Method + " " + r.URL.Path {
		case "POST /api/publicly/external/pay/order/create":
			m := decodePay(r.Body)
			id = field(m, "extOrderNo")
			if id == "" || field(m, "sign") != alipaySignature(m) || field(m, "amount") != "89.00" || field(m, "notifyUrl") != public()+"/api/v1/payments/webhooks/alipay" || field(m, "returnUrl") != public()+"/orders/"+id+"?from=alipay" || field(m, "uid") != id || len(m) != 11 {
				t.Fatal("invalid signed create")
			}
			data = M{"extOrderNo": id, "gatewayOrderNo": ref, "checkoutUrl": "https://cashier.example/start"}
		case "GET /api/publicly/external/pay/order/query":
			queries++
			m := M{}
			for k, v := range r.URL.Query() {
				m[k] = v[0]
			}
			if field(m, "sign") != alipaySignature(m) || field(m, "extOrderNo") != id || field(m, "gatewayOrderNo") != "gate1" {
				t.Fatal("invalid signed query")
			}
			data = M{"extOrderNo": id, "gatewayOrderNo": ref, "amount": amount, "status": status, "tradeNo": "payment1"}
		default:
			t.Fatal("unexpected request")
		}
		raw, _ := json.Marshal(M{"data": data, "code": 200})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}
	if post("/orders", "", `{"region":"cn","provider":"alipay"}`).Code != 400 {
		t.Fatal("empty shipping")
	}
	w := post("/orders", "", `{"region":"cn","provider":"alipay","price":1,"delivery":{"name":"测试","state":"浙江","city":"杭州市西湖区","street":"测试地址1号","phone":"13800000000"}}`)
	var order struct{ ID, Key, URL string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &order) != nil || order.ID != id || order.URL != "https://cashier.example/start" || order.Key != "" {
		t.Fatal("cashier missing", w.Code)
	}
	if settle(receipt{id, "wrong", "cny", "cn", 8900, nil}) {
		t.Fatal("wechat settled alipay order")
	}
	syncPath := "/orders/" + id + "/sync-payment"
	if post(syncPath, "bad", "{}").Code != 403 || !strings.Contains(post(syncPath, order.Key, "{}").Body.String(), "pending") {
		t.Fatal("return trusted without payment")
	}
	t.Setenv("SALES_ENABLED", "false")
	notify := func(signed bool, age int64) string {
		m := M{"appId": "demo", "merchantOrderNo": id, "externalOrderNo": "gate1", "amount": json.Number("89.00"), "status": "SUCCESS", "timestamp": time.Now().Unix() - age, "nonce": "nonce1"}
		if signed {
			m["sign"] = alipaySignature(m)
		}
		raw, _ := json.Marshal(m)
		return post("/payments/webhooks/alipay", "", string(raw)).Body.String()
	}
	if notify(false, 0) != "fail" || notify(true, 601) != "fail" || queries != 1 {
		t.Fatal("bad callback accepted")
	}
	status = "SUCCESS"
	amount = "88.99"
	if notify(true, 0) != "fail" {
		t.Fatal("underpayment")
	}
	amount = "89.00"
	ref = "wrong"
	if notify(true, 0) != "fail" {
		t.Fatal("wrong cashier order")
	}
	ref = "gate1"
	if notify(true, 0) != "success" || notify(true, 0) != "success" {
		t.Fatal("duplicate or paused notification failed")
	}
	var count int
	if db.QueryRow(ctx, "SELECT count(*) FROM events WHERE oid=$1 AND action='paid'", id).Scan(&count) != nil || count != 1 {
		t.Fatal("duplicate fulfillment")
	}
	if field(decodePay(post(syncPath, order.Key, "{}").Body), "stage") != "paid" {
		t.Fatal("paid order missing")
	}
}

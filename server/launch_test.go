package main

import (
	"bytes"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stripe/stripe-go/v83/webhook"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProductionGates(t *testing.T) {
	t.Setenv("IAPI_KEY", "mock")
	previous := db
	db = nil
	defer func() { db = previous }()
	t.Setenv("PAYMENT_CHANNELS", "cn,us")
	for k, v := range map[string]string{"SALES_ENABLED": "true", "TOKENHUB_KEY": "test", "PUBLIC_ORIGIN": "https://3d.kuaxixing.com", "STRIPE_SECRET": "sk_test_no", "STRIPE_WEBHOOK": "whsec_example", "SUPPORT_EMAIL": "support@example.org", "WX_KEY": "invalid"} {
		t.Setenv(k, v)
	}
	if enabled("us") || enabled("cn") || enabled("other") {
		t.Fatal("test configuration accepted in production")
	}
	t.Setenv("STRIPE_SECRET", "sk_live_example")
	if !enabled("us") {
		t.Fatal("US configuration incomplete")
	}
	t.Setenv("SALES_ENABLED", "false")
	if enabled("us") {
		t.Fatal("sales switch ignored")
	}
	a := delivery{Name: "Mia", Street: "100 Example", City: "Juneau", State: "AK", Zip: "99801"}
	if a.valid() {
		t.Fatal("non-contiguous address")
	}
}

type checkoutTransport func(*http.Request) (*http.Response, error)

func (f checkoutTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func checkoutDatabase(t *testing.T) {
	t.Setenv("IAPI_KEY", "mock")
	t.Helper()
	dsn := env("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated postgres required")
	}
	c, e := pgxpool.ParseConfig(dsn)
	if e != nil {
		t.Fatal(e)
	}
	name := "checkout_" + token(6)
	c.ConnConfig.RuntimeParams["search_path"] = name
	db, e = pgxpool.NewWithConfig(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(db.Close)
	if _, e = db.Exec(ctx, "CREATE SCHEMA "+name); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE") })
	if _, e = db.Exec(ctx, schema); e != nil {
		t.Fatal(e)
	}
	for k, v := range map[string]string{"SALES_ENABLED": "true", "TOKENHUB_KEY": "test", "PUBLIC_ORIGIN": "http://localhost", "STRIPE_SECRET": "sk_test_example", "STRIPE_WEBHOOK": "whsec_example", "SUPPORT_EMAIL": "shop@example.org", "ADMIN_TOKEN": token(16)} {
		t.Setenv(k, v)
	}
}
func TestCheckoutCapacity(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("PAYMENT_CHANNELS", "cn,us")
	old := client
	defer func() { client = old }()
	h := routes()
	cookie, _ := loginFixture(t)
	call := func(method, path, key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"region":"us","delivery":{"name":"Mia","street":"Example St","city":"Fresno","state":"CA","zip":"93701"}}`))
		req.Header.Set("Authorization", "Bearer "+key)
		if key == "" {
			req.AddCookie(cookie)
		}
		h.ServeHTTP(w, req)
		return w
	}
	if call("GET", "/admin/launch", "").Code != 403 || strings.Contains(call("GET", "/catalog", "").Body.String(), "missing") {
		t.Fatal("private readiness data exposed")
	}
	client = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) { return nil, io.EOF })}
	if call("POST", "/orders", "").Code != 502 {
		t.Fatal("expected provider failure")
	}
	client.Transport = checkoutTransport(func(r *http.Request) (*http.Response, error) {
		id := r.FormValue("client_reference_id")
		if id == "" || r.FormValue("expires_at") == "" || r.Host != "api.stripe.com" {
			return nil, io.EOF
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"cs_` + id + `","url":"https://checkout.stripe.com/test"}`))}, nil
	})
	results := make(chan *httptest.ResponseRecorder, 5)
	for range 5 {
		go func() { results <- call("POST", "/orders", "") }()
	}
	type order struct{ ID, Key string }
	var orders []order
	for range 5 {
		w := <-results
		if w.Code == 409 {
			continue
		}
		var o order
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &o) != nil || o.ID == "" || o.Key != "" {
			t.Fatal(w.Code, w.Body)
		}
		orders = append(orders, o)
	}
	if len(orders) != 2 {
		t.Fatalf("accepted %d of 5", len(orders))
	}
	a, b := orders[0], orders[1]
	if call("POST", "/orders/"+a.ID+"/close-checkout", "bad").Code != 403 || call("POST", "/orders/"+a.ID+"/close-checkout", a.Key).Code != 409 {
		t.Fatal("failed close or invalid credentials released slot")
	}
	if call("POST", "/orders", "").Code != 409 {
		t.Fatal("oversold after timeout")
	}
	notify := func(id, ref, state, status, secret string) int {
		raw, _ := json.Marshal(M{"object": "event", "type": "checkout.session." + status, "data": M{"object": M{"id": "cs_" + ref, "client_reference_id": id, "amount_total": 4999, "currency": "usd", "payment_intent": "pi_1", "payment_status": state, "status": status}}})
		signature := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: raw, Secret: secret})
		req := httptest.NewRequest("POST", "/payments/webhooks/stripe", bytes.NewReader(raw))
		req.Header.Set("Stripe-Signature", signature.Header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	secret := env("STRIPE_WEBHOOK")
	if notify(a.ID, a.ID, "paid", "completed", "bad") != 400 || notify(a.ID, b.ID, "paid", "completed", secret) != 409 {
		t.Fatal("invalid signature or session binding accepted")
	}
	for range 2 {
		if notify(a.ID, a.ID, "paid", "completed", secret) != 204 || notify(b.ID, b.ID, "unpaid", "expired", secret) != 204 {
			t.Fatal("signed repeated webhook failed")
		}
	}
	if call("POST", "/uploads/"+b.ID+"?kind=photo", b.Key).Code != 409 {
		t.Fatal("expired order allowed upload")
	}
	var nameOnOrder string
	if db.QueryRow(ctx, "SELECT shipping->>'Name' FROM orders WHERE id=$1 AND stage='paid'", a.ID).Scan(&nameOnOrder) != nil || nameOnOrder != "Mia" {
		t.Fatal("lost shipping address")
	}
	if call("POST", "/orders", "").Code != 200 || call("POST", "/orders", "").Code != 409 {
		t.Fatal("wrong inventory after expiration")
	}
	wxID, owner, buyer, manager := token(14), token(32), token(32), token(32)
	if _, e := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,wx_buyer,provider) VALUES($1,$2,'cn',8900,'cny',$3,'wechat')", wxID, hash(owner), buyer); e != nil {
		t.Fatal(e)
	}
	if !settle(receipt{wxID, token(8), "cny", "cn", 8900, nil}) {
		t.Fatal("wechat payment")
	}
	if recoverOrder(wxID, "wrong", hash("bad")) || !recoverOrder(wxID, buyer, hash("new")) || call("GET", "/spaces/"+wxID, "new").Code != 200 || call("GET", "/orders/"+wxID, owner).Code != 403 {
		t.Fatal("owner recovery")
	}
	if _, e := db.Exec(ctx, "UPDATE spaces SET manager_hash=$2 WHERE id=$1", wxID, hash(manager)); e != nil {
		t.Fatal(e)
	}
	if !recoverOrder(wxID, buyer, hash("again")) || call("GET", "/spaces/"+wxID, "again").Code != 403 || call("GET", "/spaces/"+wxID, manager).Code != 200 {
		t.Fatal("transferred manager replaced by order recovery")
	}
}

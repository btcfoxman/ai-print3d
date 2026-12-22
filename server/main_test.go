package main

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	if validText(strings.Repeat("肖", 19)) || !validText(strings.Repeat("肖", 18)) || safeFile.MatchString("../test.jpg") {
		t.Fatal("input validation")
	}
}
func TestIntegration(t *testing.T) {
	url := env("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated postgres required")
	}
	var err error
	db, err = pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(ctx, schema); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_TOKEN", token(32))
	cookie, principal := loginFixture(t)
	id, k := token(14), token(32)
	if _, err = db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency) VALUES($1,$2,'us',4999,'usd')", id, principal); err != nil {
		t.Fatal(err)
	}
	x := receipt{id, token(8), "usd", "us", 1, nil}
	if settle(x) {
		t.Fatal("wrong amount")
	}
	x.Total = 4999
	if !settle(x) || !settle(x) {
		t.Fatal("idempotency")
	}
	h := routes()
	call := func(method, path, key, body string, status int) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		if key == k {
			r.AddCookie(cookie)
		}
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d %s", method, path, w.Code, status, w.Body.String())
		}
	}
	p := "/orders/" + id
	call("GET", p, k, "", 200)
	call("GET", p, "bad", "", 403)
	call("GET", "/spaces/"+id, k, "", 200)
	call("GET", "/admin/orders", env("ADMIN_TOKEN"), "", 200)
	call(http.MethodPost, p+"/confirm", k, "{}", 409)
	db.Exec(ctx, "UPDATE orders SET stage='preview',preview='a',draws=3 WHERE id=$1", id)
	call("POST", p+"/confirm", k, `{"preview":"a"}`, 409)
	call("POST", p+"/confirm", k, `{"preview":"a","cameraConfirmed":true}`, 200)
	call("POST", p+"/confirm", k, `{"preview":"a"}`, 409)
	call("POST", p+"/approve", k, "{}", 409)
	db.Exec(ctx, "UPDATE orders SET stage='review' WHERE id=$1", id)
	for _, a := range []string{"approve", "print", "finish", "clear", "bind-qr"} {
		call("POST", p+"/"+a, env("ADMIN_TOKEN"), "{}", 200)
	}
	call("POST", p+"/ship", env("ADMIN_TOKEN"), `{"tracking":"111","code":"wrong"}`, 409)
	call("POST", p+"/receive", k, "{}", 409)
	var deliveryCode string
	if err := db.QueryRow(ctx, "SELECT code FROM spaces WHERE id=$1", id).Scan(&deliveryCode); err != nil {
		t.Fatal(err)
	}
	call("POST", p+"/ship", env("ADMIN_TOKEN"), `{"tracking":"111","code":"`+deliveryCode+`"}`, 200)
	call("POST", p+"/complete", k, "{}", 409)
	call("POST", p+"/receive", "bad", "{}", 403)
	call("POST", p+"/receive", env("ADMIN_TOKEN"), "{}", 409)
	call("POST", p+"/receive", k, "{}", 200)
	call("POST", p+"/receive", k, "{}", 409)
	call("POST", p+"/complete", k, "{}", 200)
	call("POST", p+"/complete", k, "{}", 409)
	call("POST", "/spaces/"+id+"/accept", k, `{"token":"bad"}`, 409)
}

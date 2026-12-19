package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeliveryBook(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	cookie, owner := loginFixture(t)
	other, _ := loginFixture(t)
	old := delivery{Name: "收件人", Phone: "13800000000", State: "浙江", City: "杭州市西湖区", Street: "测试地址1号"}
	id := token(14)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,shipping) VALUES($1,$2,'cn',8900,'cny',$3)", id, owner, old); err != nil {
		t.Fatal(err)
	}
	call := func(c *http.Cookie, market string, body M, want int) []addressEntry {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/account/addresses?region="+market, bytes.NewReader(data))
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		var result []addressEntry
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Body)
		}
		return result
	}
	call(nil, "cn", nil, 401)
	if len(call(other, "cn", nil, 200)) != 0 || len(call(cookie, "us", nil, 200)) != 0 {
		t.Fatal("mixed owners or markets")
	}
	first := call(cookie, "cn", nil, 200)[0]
	if first.Delivery != old {
		t.Fatal("no historical address")
	}
	call(other, "cn", M{"action": "default", "id": first.ID}, 409)
	second := old
	second.Street = "新收件地址2号"
	book := call(cookie, "cn", M{"action": "save", "delivery": second}, 200)
	if len(book) != 2 || book[0] != first {
		t.Fatal("default changed")
	}
	key := book[1].ID
	book = call(cookie, "cn", M{"action": "default", "id": key}, 200)
	if book[0].Delivery != second {
		t.Fatal("default ignored")
	}
	second.Name = "另一个人"
	book = call(cookie, "cn", M{"action": "save", "id": key, "delivery": second}, 200)
	if book[0].Delivery != second || book[0].ID != key {
		t.Fatal("edit")
	}
	call(cookie, "cn", M{"action": "delete", "id": key}, 200)
	call(cookie, "cn", M{"action": "delete", "id": first.ID}, 200)
	if len(call(cookie, "cn", nil, 200)) != 0 {
		t.Fatal("deleted address reimported")
	}
	var snapshot delivery
	if err := db.QueryRow(ctx, "SELECT shipping FROM orders WHERE id=$1", id).Scan(&snapshot); err != nil || snapshot != old {
		t.Fatal("changed shipment", err)
	}
}

func TestRetryOnlyLatest502(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	buyer, owner := loginFixture(t)
	stranger, _ := loginFixture(t)
	id := token(14)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,people,stage) VALUES($1,$2,'cn',15900,'cny',3,'paid')", id, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO media(key,oid,kind) VALUES('group.jpg',$1,'photo')", id); err != nil {
		t.Fatal(err)
	}
	var failed int64
	saved := actionInput{Style: "clay", Photos: []string{"group.jpg"}, Engraving: "LOVE", People: 3}
	if err := db.QueryRow(ctx, "INSERT INTO jobs(oid,kind,payload,state,failure) VALUES($1,'preview',$2,'failed','图像接口 HTTP 502') RETURNING id", id, saved).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	retry := func(c *http.Cookie, n int64, want int) {
		t.Helper()
		body, _ := json.Marshal(M{"retryPreview": n, "people": 1, "style": "chibi"})
		r := httptest.NewRequest("POST", "/orders/"+id+"/retry-preview", bytes.NewReader(body))
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
	}
	retry(stranger, failed, 403)
	retry(buyer, failed+1, 409)
	retry(buyer, failed, 200)
	retry(buyer, failed, 409)
	var queued actionInput
	if err := db.QueryRow(ctx, "SELECT payload FROM jobs WHERE oid=$1 AND state='queued'", id).Scan(&queued); err != nil || queued.People != 3 || queued.Style != "clay" || queued.Engraving != "LOVE" || len(queued.Photos) != 1 || queued.Photos[0] != "group.jpg" {
		t.Fatal("retry lost order data", err)
	}
}

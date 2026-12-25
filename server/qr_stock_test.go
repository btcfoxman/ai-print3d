package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStickerStockAndFulfillment(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	req := func(url string, b M, auth bool, status int) []byte {
		t.Helper()
		method := "GET"
		if b != nil {
			method = "POST"
		}
		body, _ := json.Marshal(b)
		r := httptest.NewRequest(method, url, bytes.NewReader(body))
		if auth {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(url, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	op := func(name string, b M, status int) []byte { t.Helper(); return req("/admin/qr/"+name, b, true, status) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	qr := func(i int) string {
		var value string
		if db.QueryRow(ctx, "SELECT code FROM qr_stock WHERE id=$1", i).Scan(&value) != nil {
			t.Fatal(i)
		}
		return value
	}
	req("/admin/qr", nil, false, 403)
	req("/admin/qr/generate", M{"count": 1}, false, 403)
	op("generate", M{"count": 1001}, 400)
	op("generate", M{"count": 5}, 200)
	newCode, making, ready := qr(1), qr(2), qr(3)
	if !bytes.Contains(req("/v/"+ready, nil, false, 200), []byte("inactive")) {
		t.Fatal("unassigned code visible")
	}
	pack := op("export", M{"batch": 1}, 200)
	archive, err := zip.NewReader(bytes.NewReader(pack), int64(len(pack)))
	if err != nil || len(archive.File) != 6 {
		t.Fatal(err)
	}
	for _, f := range archive.File {
		file, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		content, _ := io.ReadAll(file)
		file.Close()
		if f.Name == "labels.csv" {
			if !strings.Contains(string(content), "A000003,1,"+qrLink(ready)) || strings.Contains(string(content), "order") {
				t.Fatal("manifest")
			}
		} else if !bytes.Contains(content, []byte("28mm")) || !bytes.Contains(content, []byte("<path")) {
			t.Fatal("svg")
		}
	}
	op("making", M{"ids": []int{2}, "eta": "2030-01-01"}, 200)
	op("receive", M{"ids": []int{3}, "location": "A01"}, 200)
	op("export", M{"batch": 1}, 409)
	book := func(want string) string {
		t.Helper()
		id := token(14)
		exec("INSERT INTO orders(id,owner_hash,region,price,currency) VALUES($1,'customer','cn',8900,'cny')", id)
		x := receipt{id, token(8), "cny", "cn", 8900, nil}
		if !settle(x) || !settle(x) {
			t.Fatal("payment")
		}
		var code string
		if db.QueryRow(ctx, "SELECT code FROM spaces WHERE id=$1", id).Scan(&code) != nil || code == "" || (want != "" && code != want) {
			t.Fatal("priority", id)
		}
		return id
	}
	id := book(ready)
	second := book(making)
	book(newCode)
	op("void", M{"ids": []int{2}, "note": "test"}, 409)
	op("void", M{"ids": []int{5}, "note": "damaged"}, 200)
	list := req("/admin/qr?phase=missing", nil, true, 200)
	var data struct {
		Total int
		Stats map[string]int
	}
	if json.Unmarshal(list, &data) != nil || data.Total != 2 || data.Stats["assigned"] != 3 || bytes.Contains(list, []byte(making)) {
		t.Fatal(string(list))
	}
	exec("UPDATE orders SET stage='quality' WHERE id IN ($1,$2)", id, second)
	exec("UPDATE spaces SET view_hash='hidden' WHERE id=$1", id)
	if bytes.Contains(req("/v/"+ready, nil, false, 200), []byte("locked")) {
		t.Fatal("leaked before check")
	}
	req("/orders/"+second+"/bind-qr", M{"revision": 0, "code": qrLink(making)}, true, 409)
	op("receive", M{"ids": []int{2, 4}, "location": "A02"}, 200)
	req("/orders/"+id+"/bind-qr", M{"revision": 0, "code": qrLink(making)}, true, 409)
	req("/orders/"+id+"/bind-qr", M{"revision": 0, "code": "https://wrong.example/v/" + ready}, true, 409)
	req("/orders/"+id+"/bind-qr", M{"revision": 0, "code": qrLink(ready), "cost": 300}, true, 200)
	if !bytes.Contains(req("/v/"+ready, nil, false, 200), []byte("locked")) {
		t.Fatal("lock lost")
	}
	swap := M{"id": 3, "order": id, "scan": qrLink(making), "note": "damaged"}
	op("replace", swap, 409)
	if !bytes.Contains(req("/v/"+ready, nil, false, 200), []byte("locked")) {
		t.Fatal("failed replacement lost original")
	}
	swap["scan"] = qrLink(qr(4))
	op("replace", swap, 200)
	op("replace", swap, 409)
	if !bytes.Contains(req("/v/"+ready, nil, false, 200), []byte("retired")) || !bytes.Contains(req("/v/"+qr(4), nil, false, 200), []byte("locked")) {
		t.Fatal("replacement")
	}
	req("/orders/"+id+"/ship", M{"revision": 1, "code": qrLink(ready), "tracking": "SF1"}, true, 409)
	req("/orders/"+id+"/ship", M{"revision": 1, "code": qrLink(qr(4)), "tracking": "SF1"}, true, 200)
	fallback := book("")
	var ok bool
	if db.QueryRow(ctx, "SELECT batch=0 AND phase='new' FROM qr_stock WHERE oid=$1", fallback).Scan(&ok) != nil || !ok {
		t.Fatal("empty stock")
	}
	exec("UPDATE orders SET stage='refund_review' WHERE id=$1", fallback)
	req("/orders/"+fallback+"/refunded", M{}, true, 200)
	if db.QueryRow(ctx, "SELECT phase='void' FROM qr_stock WHERE oid=$1", fallback).Scan(&ok) != nil || !ok {
		t.Fatal("refund not voided")
	}
}

func TestConcurrentStickerReservation(t *testing.T) {
	checkoutDatabase(t)
	if _, err := db.Exec(ctx, "INSERT INTO qr_stock(code,phase) VALUES($1,'ready')", token(12)); err != nil {
		t.Fatal(err)
	}
	const count = 6
	results := make(chan bool, count)
	for i := 0; i < count; i++ {
		id := token(14)
		if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency) VALUES($1,'customer','cn',8900,'cny')", id); err != nil {
			t.Fatal(err)
		}
		go func() { results <- settle(receipt{id, token(8), "cny", "cn", 8900, nil}) }()
	}
	for i := 0; i < count; i++ {
		if !<-results {
			t.Error("payment failed")
		}
	}
	var n, ready int
	if err := db.QueryRow(ctx, "SELECT count(distinct s.code),count(*) filter(where phase='ready') FROM spaces s JOIN qr_stock q ON q.code=s.code and q.oid=s.id").Scan(&n, &ready); err != nil || n != count || ready != 1 {
		t.Fatal(n, ready, err)
	}
}

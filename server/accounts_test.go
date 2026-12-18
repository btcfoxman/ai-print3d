package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func loginFixture(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	id, key := token(16), token(32)
	if _, e := db.Exec(ctx, "INSERT INTO customers(id,login,password_hash) VALUES($1,$2,'unused')", id, id+"@example.org"); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, "INSERT INTO customer_sessions(digest,customer_id,expires) VALUES($1,$2,now()+interval '1 hour')", hash(key), id); e != nil {
		t.Fatal(e)
	}
	return &http.Cookie{Name: sessionCookie, Value: key}, "account:" + id
}

func TestAccountOwnership(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	call := func(path string, body M, c *http.Cookie, bearer string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(b))
		if c != nil {
			r.AddCookie(c)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d wanted %d", path, w.Code, status)
		}
		return w
	}
	for _, order := range []M{{"region": "us"}, {"region": "cn", "provider": "alipay", "openid": "untrusted"}} {
		call("/orders", order, nil, "", 401)
		call("/orders", order, nil, env("ADMIN_TOKEN"), 401)
	}
	var count int
	if db.QueryRow(ctx, "SELECT count(*) FROM orders").Scan(&count) != nil || count != 0 {
		t.Fatal("unauthenticated order inserted")
	}
	call("/auth/register", M{"login": "name", "password": "example1"}, nil, "", 400)
	login := M{"login": "Tester@Example.org", "password": "example1"}
	first := call("/auth/register", login, nil, "", 200).Result().Cookies()[0]
	if !first.HttpOnly || first.SameSite != http.SameSiteLaxMode {
		t.Fatal("unsafe session")
	}
	login["login"] = "tester@example.org"
	call("/auth/register", login, nil, "", 409)
	call("/auth/login", M{"login": login["login"], "password": "incorrect"}, nil, "", 401)
	second := call("/auth/login", login, nil, "", 200).Result().Cookies()[0]
	other := call("/auth/register", M{"login": "13800000000", "password": "example2"}, nil, "", 200).Result().Cookies()[0]
	call("/auth/login", M{"login": "+86 138 0000 0000", "password": "example2"}, nil, "", 200)
	for _, gift := range []bool{false, true} {
		id, old, manager := token(14), token(32), token(32)
		if !gift {
			manager = old
		}
		if _, e := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,provider) VALUES($1,$2,'cn',8900,'cny','alipay')", id, hash(old)); e != nil {
			t.Fatal(e)
		}
		if _, e := db.Exec(ctx, "INSERT INTO spaces(id,manager_hash) VALUES($1,$2)", id, hash(manager)); e != nil {
			t.Fatal(e)
		}
		claim := M{"id": id, "key": old}
		call("/orders/"+id, nil, nil, old, 403)
		call("/account/claim", claim, nil, "", 401)
		call("/account/claim", M{"id": id, "key": token(32)}, first, "", 403)
		call("/account/claim", claim, first, "", 200)
		call("/account/claim", claim, other, "", 403)
		call("/orders/"+id, nil, second, "", 200)
		call("/orders/"+id, nil, other, old, 403)
		if !strings.Contains(call("/account", nil, second, "", 200).Body.String(), id) || strings.Contains(call("/account", nil, other, "", 200).Body.String(), id) {
			t.Fatal("account order isolation")
		}
		if gift {
			call("/spaces/"+id, nil, second, "", 403)
			call("/spaces/"+id, nil, nil, manager, 200)
		} else {
			call("/spaces/"+id, nil, second, "", 200)
		}
	}
	call("/auth/logout", M{}, second, "", 200)
	if strings.Contains(call("/account", nil, second, "", 200).Body.String(), "@") {
		t.Fatal("logout failed")
	}
}

func TestWeChatRequiresServerIdentity(t *testing.T) {
	t.Setenv("WX_APPID", "wxTest")
	t.Setenv("WX_SECRET", "test")
	old := client
	defer func() { client = old }()
	client = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.weixin.qq.com" {
			t.Fatal("wrong host")
		}
		w := httptest.NewRecorder()
		if r.URL.Query().Get("js_code") == "real" {
			send(w, M{"openid": "verified"})
		} else {
			send(w, M{"errcode": 40029})
		}
		return w.Result(), nil
	})}
	if wechatLogin("") != "" || wechatLogin("fake") != "" || wechatLogin("real") != "verified" {
		t.Fatal("platform verification")
	}
}

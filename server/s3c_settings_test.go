package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestS3CSettingsDontDiscloseSecrets(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("ADMIN_TOKEN", token(40))
	t.Setenv("S3_CENTER_TOKEN", "env-token")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("S3_CENTER_API", "https://control.example")
	prior, live := slow, s3Live.Load()
	defer func() { slow = prior; s3Live.Store(live) }()
	if _, e := db.Exec(ctx, "INSERT INTO node_releases(build,bucket,manifest_sha) VALUES(1,'assets','fixture')"); e != nil {
		t.Fatal(e)
	}
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Header.Get("Authorization") == "Bearer invalid" {
			w.WriteHeader(403)
		} else {
			send(w, M{"bucket": "assets", "key": releasePrefix + "1.0.1.json", "size_bytes": 360,
				"request": M{"method": "GET", "url": "https://object.example/secret-link", "expires_at": time.Now().Add(time.Minute)}})
		}
		return w.Result(), nil
	})}
	request := func(body string, auth bool, want int) {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/admin/s3c", strings.NewReader(body))
		if auth {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "secret-link") || strings.Contains(w.Body.String(), "-token") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	request("", false, 403)
	request("", true, 200)
	request(`{"minutes":0}`, true, 400)
	request(`{"minutes":10,"token":"invalid","save":true}`, true, 422)
	request(`{"minutes":10,"token":"new-token"}`, true, 200)
	if storageSettings().token != "env-token" {
		t.Fatal("test changed live credentials")
	}
	request(`{"minutes":10,"token":"new-token","save":true}`, true, 200)
	var raw []byte
	e := db.QueryRow(ctx, "SELECT credential FROM s3_settings").Scan(&raw)
	s, err := readS3Settings()
	if e != nil || err != nil || len(raw) == 0 || bytes.Contains(raw, []byte("new-token")) || s.token != "new-token" || s.seconds != 600 {
		t.Fatal("token storage")
	}
	request(`{"minutes":15,"reset":true,"save":true}`, true, 200)
	if storageSettings().token != "env-token" {
		t.Fatal("cannot restore environment")
	}
}

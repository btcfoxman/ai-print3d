package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestMigrateModelAndIssuePrivateExternalLinks(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("S3_CENTER_API", "https://center.example")
	t.Setenv("S3_CENTER_TOKEN", "secret")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	id, key := token(14), token(20)+".glb"
	for _, stmt := range []string{`INSERT INTO orders(id,owner_hash,stage,region,currency,price,model) VALUES($1,'test','review','cn','cny',8900,$2)`, `INSERT INTO media(oid,key,kind) VALUES($1,$2,'model')`} {
		if _, err := db.Exec(ctx, stmt, id, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path(key), fixtureGLB(), 0600); err != nil {
		t.Fatal(err)
	}
	h := routes()
	read := func(suffix string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/admin/orders/"+id+"/materials/"+key+suffix, nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if err := queueCloudMigration(); err != nil {
		t.Fatal(err)
	}
	if w := read("", true); w.Code != 503 || bytes.Contains(w.Body.Bytes(), fixtureGLB()) {
		t.Fatal("served staged model")
	}
	prev := slow
	defer func() { slow = prev }()
	target := "ai-print3d/" + key
	var blob []byte
	var idem string
	var attempts, signs int
	probeOK := false
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "center.example" {
			if r.Header.Get("Authorization") != "Bearer secret" {
				t.Fatal("no S3 control auth")
			}
			switch r.URL.Path {
			case "/v1/uploads":
				attempts++
				v := decodePay(r.Body)
				if field(v, "key") != target || r.Header.Get("Idempotency-Key") == "" {
					t.Fatal("invalid destination")
				}
				if attempts == 1 {
					idem = r.Header.Get("Idempotency-Key")
					w.WriteHeader(503)
					break
				}
				if idem != r.Header.Get("Idempotency-Key") {
					t.Fatal("changed idempotency")
				}
				send(w, M{"id": "up", "declared_bytes": len(fixtureGLB()), "upload": M{"method": "PUT", "url": "https://objects.example/store", "expires_at": time.Now().Add(time.Hour)}})
			case "/v1/uploads/up/complete":
				send(w, M{"status": "committed", "logical_key": "assets/" + target, "declared_bytes": len(blob)})
			case "/v1/objects/presign":
				signs++
				send(w, M{"bucket": "assets", "key": target, "size_bytes": len(blob), "request": M{"method": "GET", "url": "https://objects.example/model?signature=fixture", "expires_at": time.Now().Add(time.Minute)}})
			default:
				t.Fatal("unexpected control operation")
			}
		} else {
			if r.URL.Host != "objects.example" || r.Header.Get("Authorization") != "" {
				t.Fatal("credentials disclosed")
			}
			if r.Method == "PUT" {
				blob, _ = io.ReadAll(r.Body)
			} else if r.Header.Get("Range") != "" {
				http.ServeContent(w, r, "file", time.Time{}, bytes.NewReader(blob))
				if !probeOK {
					w.Header().Del("Content-Range")
					w.Body.Reset()
					w.Body.WriteByte(blob[0] ^ 1)
				}
			} else {
				w.Write(blob)
			}
		}
		return w.Result(), nil
	})}
	if !syncSpaceFile() {
		t.Fatal("missing migration")
	}
	if _, err := os.Stat(path(key)); err != nil {
		t.Fatal("premature deletion")
	}
	if _, err := db.Exec(ctx, "UPDATE media SET retry_at=now()"); err != nil {
		t.Fatal(err)
	}
	if !syncSpaceFile() || !bytes.Equal(blob, fixtureGLB()) {
		t.Fatal("model transfer failed")
	}
	if verifyAndEvict(key, "assets", target) == nil {
		t.Fatal("accepted bad cloud copy")
	}
	if _, err := os.Stat(path(key)); err != nil {
		t.Fatal("lost local model")
	}
	probeOK = true
	if err := verifyAndEvict(key, "assets", target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path(key)); !os.IsNotExist(err) {
		t.Fatal("model retained")
	}
	before := signs
	if w := read("", false); w.Code != 403 || signs != before {
		t.Fatal("unauthorized link")
	}
	if w := read("", true); w.Code != 307 || w.Body.Len() != 0 || w.Header().Get("Location") == "" {
		t.Fatal("no external redirect", w.Code)
	}
	if w := read("?external=1", true); w.Code != 200 || w.Header().Get("X-Print3D-Grant") != "1" || bytes.Contains(w.Body.Bytes(), []byte("secret")) {
		t.Fatal("link metadata")
	}
	if signs != before+2 {
		t.Fatal("link not renewed")
	}
	tmp, release, err := workingFile(key)
	if err != nil {
		t.Fatal(err)
	}
	release()
	for _, file := range []string{tmp, path(key)} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("persisted temporary copy")
		}
	}
}

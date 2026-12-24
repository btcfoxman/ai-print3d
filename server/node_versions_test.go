package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNodePolicyAndDownloads(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("S3_CENTER_API", "https://center.example")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("S3_CENTER_TOKEN", "mock")
	previous := slow
	defer func() { slow = previous }()
	objects := map[string][]byte{}
	current := ""
	var length int64
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "center.example" {
			if r.Header.Get("Authorization") != "Bearer mock" {
				t.Fatal("control token")
			}
			if strings.HasSuffix(r.URL.Path, "/complete") {
				send(w, M{"status": "committed", "logical_key": "assets/" + current, "declared_bytes": length})
				return w.Result(), nil
			}
			b := decodePay(r.Body)
			current = field(b, "key")
			if !strings.HasPrefix(current, releasePrefix) {
				t.Fatal("wrong scope")
			}
			signed := func(method string) M {
				return M{"method": method, "expires_at": time.Now().Add(time.Minute), "url": "https://objects.example/" + current, "headers": http.Header{"X-Pin": {"yes"}}}
			}
			switch r.URL.Path {
			case "/v1/uploads":
				if r.Header.Get("Idempotency-Key") == "" {
					t.Fatal("missing idempotency key")
				}
				length, _ = b["size"].(json.Number).Int64()
				send(w, M{"id": "stub", "declared_bytes": length, "upload": signed("PUT")})
			case "/v1/objects/presign":
				send(w, M{"bucket": "assets", "key": current, "size_bytes": len(objects[current]), "request": signed("GET")})
			case "/v1/objects/delete":
				delete(objects, current)
				w.WriteHeader(204)
			default:
				t.Fatal("control request")
			}
		} else {
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Pin") != "yes" {
				t.Fatal("credential isolation")
			}
			path := strings.TrimPrefix(r.URL.Path, "/")
			if r.Method == "PUT" {
				objects[path], _ = io.ReadAll(r.Body)
			} else {
				http.ServeContent(w, r, "test.bin", time.Time{}, bytes.NewReader(objects[path]))
			}
		}
		return w.Result(), nil
	})}
	old := nodePublicKey
	defer func() { nodePublicKey = old }()
	public, key, _ := ed25519.GenerateKey(nil)
	nodePublicKey = public
	for i := 7; i <= 13; i++ {
		v := nodeVersion{Version: fmt.Sprintf("1.0.%d", i), Revision: strings.Repeat("a", 40), SHA: hash("test"), Size: 4}
		v.Signature = hex.EncodeToString(ed25519.Sign(key, v.message()))
		if i == 13 {
			v.SHA = hash("other")
		}
		if i == 7 {
			t.Setenv("NODE_RELEASE_CLOUD", "1")
			if _, err := nodeCatalog(); err == nil {
				t.Fatal("empty production catalog bypassed upgrade policy")
			}
			if response, err := releaseStep(v, "prepare"); err != nil || response["put"] == nil {
				t.Fatal("missing signed PUT", err)
			}
		}
		objects[v.object(".exe")] = []byte("test")
		if i == 7 {
			if response, err := releaseStep(v, "complete"); err != nil || response["get"] == nil {
				t.Fatal("missing readback", err)
			}
		}
		err := registerRelease(v)
		if (i == 13) != (err != nil) {
			t.Fatal(i, err)
		}
		if i == 12 {
			if resp, e := releaseStep(v, "prepare"); e != nil || resp["get"] == nil {
				t.Fatal("wanted existing cloud object", e)
			}
			changed := v
			changed.SHA = hash("different")
			changed.Signature = hex.EncodeToString(ed25519.Sign(key, changed.message()))
			if _, e := releaseStep(changed, "prepare"); e == nil {
				t.Fatal("published version can be overwritten")
			}
			batch, _ := json.Marshal(v)
			if err = processRelease([]string{"node-import"}, bytes.NewReader(append(batch, batch...))); err != nil {
				t.Fatal("not idempotent", err)
			}
		}
	}
	removeBatch()
	if objects[releasePrefix+"1.0.7.exe"] != nil || objects[releasePrefix+"1.0.7.json"] != nil {
		t.Fatal("expired objects retained")
	}
	versions, err := nodeCatalog()
	if err != nil || len(versions) != 5 || versions[0].Version != "1.0.12" || versions[4].Version != "1.0.8" {
		t.Fatal(versions, err)
	}
	secret := token(32)
	if _, err = db.Exec(ctx, `INSERT INTO workshop(singleton,digest) VALUES(true,$1)
 ON CONFLICT(singleton) DO UPDATE SET digest=excluded.digest,pinned_version=''`, hash(secret)); err != nil {
		t.Fatal(err)
	}
	req := func(method, path, auth, version, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("X-Print3D-Version", version)
		r.Header.Set("X-Print3D-Install", strings.Repeat("a", 32))
		w := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, "/1.0.12") {
			r.SetPathValue("version", "1.0.12")
			r.Header.Set("Range", "bytes=1-2")
		}
		if strings.HasPrefix(path, "/admin/") {
			manageVersions(w, r)
		} else {
			nodeAPI(w, r)
		}
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	api := "/admin/node/versions"
	adminKey := env("ADMIN_TOKEN")
	req("GET", api, secret, "", "", 403)
	req("POST", "/node/claim", secret, "", "", 426)
	for range 2 {
		if !strings.Contains(req("POST", "/node/claim", secret, "1.0.9", "", 200), "1.0.12") {
			t.Fatal("missing update")
		}
	}
	if req("GET", "/node/versions/1.0.12", secret, "", "", 206) != "es" {
		t.Fatal("range")
	}
	var download struct{ URL string }
	json.Unmarshal([]byte(req("GET", api+"/1.0.12?external=1", adminKey, "", "", 200)), &download)
	if !strings.HasPrefix(download.URL, "https://objects.example/") {
		t.Fatal("missing external grant")
	}
	req("POST", api, adminKey, "", `{"pin":"1.0.7"}`, 400)
	if !strings.Contains(req("POST", api, adminKey, "", `{"pin":"1.0.9"}`, 200), `"installs":1`) {
		t.Fatal("missing installation")
	}
	if strings.Contains(req("POST", "/node/claim", secret, "1.0.9", "", 200), "upgrade") {
		t.Fatal("pin ignored")
	}
	if !strings.Contains(req("POST", api, adminKey, "", `{"pin":""}`, 200), `"active":"1.0.12"`) {
		t.Fatal("automatic not restored")
	}
}

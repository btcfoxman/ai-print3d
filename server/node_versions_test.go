package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNodePolicyAndDownloads(t *testing.T) {
	checkoutDatabase(t)
	dir := t.TempDir()
	t.Setenv("NODE_RELEASES", dir)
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
		raw, _ := json.Marshal(v)
		if os.WriteFile(filepath.Join(dir, v.Version+".json"), raw, 0600) != nil || os.WriteFile(v.path(), []byte("test"), 0600) != nil {
			t.Fatal("write fixture")
		}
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
		if strings.HasSuffix(path, "/1.0.12") {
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

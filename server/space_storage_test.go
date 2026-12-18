package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSpaceStorage(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("S3_CENTER_API", "https://center.example")
	t.Setenv("S3_CENTER_TOKEN", "mock")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	id, key := token(14), token(20)+".mp4"
	html := strings.TrimSuffix(key, ".mp4") + ".html"
	for _, q := range []string{
		"INSERT INTO orders(id,owner_hash,region,price,currency) VALUES($1,'test','cn',8900,'cny')",
		"INSERT INTO spaces(id,manager_hash) VALUES($1,'test')"} {
		if _, e := db.Exec(ctx, q, id); e != nil {
			t.Fatal(e)
		}
	}
	media := []byte("synthetic movie")
	if os.WriteFile(path(key), media, 0600) != nil || !storeMedia(id, "video", key) {
		t.Fatal("stage space")
	}
	previous := slow
	defer func() { slow = previous }()
	blobs := map[string][]byte{}
	expiries := time.Now().Add(time.Minute)
	var current string
	var size int
	uploads, downloads, deletes := 0, 0, 0
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "center.example" {
			if r.Header.Get("Authorization") != "Bearer mock" {
				t.Fatal("missing control auth")
			}
			b := M{}
			if r.ContentLength != 0 {
				b = decodePay(r.Body)
			}
			switch r.URL.Path {
			case "/v1/uploads":
				current = field(b, "key")
				if !strings.HasPrefix(current, "ai-print3d/spaces/") || r.Header.Get("Idempotency-Key") == "" || field(b, "bucket") != "assets" {
					t.Fatal("bad declaration")
				}
				size, _ = strconv.Atoi(field(b, "size"))
				send(w, M{"id": "up", "status": "url_issued", "declared_bytes": size, "upload": M{"url": "https://data.example/store", "method": "PUT", "expires_at": expiries, "headers": http.Header{"X-Test": {"signed"}}}})
			case "/v1/uploads/up/complete":
				send(w, M{"status": "committed", "logical_key": "assets/" + current, "declared_bytes": len(blobs[current])})
			case "/v1/objects/presign":
				current = field(b, "key")
				send(w, M{"bucket": "assets", "key": current, "size_bytes": len(blobs[current]), "request": M{"method": "GET", "expires_at": expiries, "headers": http.Header{"X-Test": {"signed"}}, "url": "https://data.example/file"}})
			case "/v1/objects/delete":
				delete(blobs, field(b, "key"))
				deletes++
				w.WriteHeader(204)
			default:
				t.Fatal("unexpected storage control request")
			}
		} else {
			if r.URL.Host != "data.example" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Test") != "signed" {
				t.Fatal("signed headers")
			}
			if r.Method == "PUT" {
				uploads++
				blobs[current], _ = io.ReadAll(r.Body)
				if len(blobs[current]) != size || r.ContentLength != int64(size) {
					t.Fatal("byte count")
				}
			} else {
				downloads++
				w.Write(blobs[current])
			}
		}
		return w.Result(), nil
	})}
	if !syncSpaceFile() || !syncSpaceFile() || syncSpaceFile() || uploads != 2 {
		t.Fatal("upload queue")
	}
	for _, k := range []string{key, html} {
		if os.Remove(path(k)) != nil || restore(k) != nil {
			t.Fatal("restore from signed GET")
		}
		content, _ := os.ReadFile(path(k))
		if k == key && !bytes.Equal(content, media) || k == html && !bytes.Contains(content, []byte("video-"+key)) {
			t.Fatal("export content")
		}
	}
	if _, e := db.Exec(ctx, `WITH removed AS (DELETE FROM media RETURNING key,backend,bucket,object_key)
 INSERT INTO media_deletions(key,backend,bucket,object_key) SELECT * FROM removed`); e != nil {
		t.Fatal(e)
	}
	removeBatch()
	if downloads != 2 || deletes != 2 || len(blobs) > 0 {
		t.Fatal("storage lifecycle")
	}
}

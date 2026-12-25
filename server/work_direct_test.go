package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAdminDirectProduction(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("S3_CENTER_API", "https://center.example")
	t.Setenv("S3_CENTER_TOKEN", "control-only")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("REQUIRE_S3_CENTER", "1")
	t.Setenv("MEDIA_DIR", t.TempDir())
	id, preview, model := token(14), token(20)+".jpg", token(20)+".glb"
	exec := func(q string, params ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, params...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO orders(id,owner_hash,stage,region,currency,price,preview,model,snapshot,work_rev)
        VALUES($1,'test','refining','cn','cny',8900,$2,$3,$4,1)`, id, preview, model, M{"preview": preview})
	exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,'preview'),($1,$3,'model')", id, preview, model)
	data := make([]byte, 84+50*170000)
	binary.LittleEndian.PutUint32(data[80:], 170000)
	name := ""
	creates, finishes, aborts := 0, 0, 0
	old := slow
	defer func() { slow = old }()
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "objects.example" {
			if r.Method != "GET" || r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected proxy")
			}
			var start, end int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || end >= len(data) {
				t.Fatal("bad range")
			}
			if len(data) > nodePartSize && end != 83 {
				t.Fatal("expected only STL header")
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(206)
			w.Write(data[start : end+1])
			return w.Result(), nil
		}
		if r.URL.Host != "center.example" || r.Header.Get("Authorization") != "Bearer control-only" {
			t.Fatal("unexpected destination")
		}
		body := decodePay(r.Body)
		ticket := M{"url": "https://objects.example/file", "method": "PUT", "expires_at": time.Now().Add(time.Hour)}
		switch r.URL.Path {
		case "/v1/multipart":
			creates++
			name = field(body, "key")
			if !strings.HasPrefix(name, "ai-print3d/models/"+hash(id)[:32]+"/") || r.Header.Get("Idempotency-Key") == "" {
				t.Fatal("missing key")
			}
			send(w, M{"id": "up", "logical_key": "assets/" + name, "declared_bytes": len(data)})
		case "/v1/multipart/up/parts/presign":
			ticket["headers"] = M{"Content-Type": []string{"application/octet-stream"}}
			send(w, M{"request": ticket})
		case "/v1/multipart/up/complete":
			finishes++
			if len(data) > nodePartSize {
				parts, _ := json.Marshal(body["parts"])
				if string(parts) != `[{"etag":"a","part_number":1},{"etag":"b","part_number":2}]` {
					t.Fatal("part order", string(parts))
				}
			}
			send(w, M{"id": "up", "status": "committed", "logical_key": "assets/" + name, "declared_bytes": len(data)})
		case "/v1/objects/presign":
			ticket["method"] = "GET"
			send(w, M{"request": ticket, "key": name, "bucket": "assets", "size_bytes": len(data)})
		case "/v1/multipart/up/abort":
			aborts++
			w.WriteHeader(204)
		default:
			t.Fatal(r.URL.Path)
		}
		return w.Result(), nil
	})}
	h := routes()
	root := "/admin/orders/" + id + "/production/"
	step, ext, rev, upload := "refine", "stl", 1, token(16)
	post := func(op string, part int, tags []string, status int) M {
		t.Helper()
		b, _ := json.Marshal(M{"upload": upload, "ext": ext, "size": len(data), "revision": rev, "part": part, "tags": tags})
		r := httptest.NewRequest("POST", root+step+op, bytes.NewReader(b))
		if status != 403 {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "control-only") {
			t.Fatal(step, op, w.Code, status, w.Body.String())
		}
		var receipt M
		json.Unmarshal(w.Body.Bytes(), &receipt)
		return receipt
	}
	post("", 0, nil, 409)
	post("/part", 1, nil, 403)
	post("/part", 2, nil, 409)
	for range 2 {
		grant := post("/part", 1, nil, 200)
		if grant["method"] != "PUT" || grant["size"] != float64(nodePartSize) || grant["headers"] == nil {
			t.Fatal("missing grant")
		}
	}
	post("/part", 2, nil, 200)
	post("/complete", 0, []string{"a"}, 400)
	post("/complete", 0, []string{"a", "b\n"}, 400)
	output := post("/complete", 0, []string{"a", "b"}, 200)
	replay := post("/complete", 0, []string{"a", "b"}, 200)
	if creates != 1 || finishes != 1 || output["storage"] != "s3" || output["key"] != replay["key"] {
		t.Fatal("duplicate upload")
	}
	post("/abort", 0, nil, 200)
	check := func(stage string, source, key any) {
		t.Helper()
		var ok bool
		err := db.QueryRow(ctx, `SELECT m.backend='s3' AND m.evicted AND m.source_key=$2 AND o.stage=$3
            FROM media m JOIN orders o ON o.id=m.oid WHERE m.key=$1`, key, source, stage).Scan(&ok)
		if err != nil || !ok {
			t.Fatal("incorrect publication", err)
		}
	}
	check("refine_review", model, output["key"])
	exec("UPDATE orders SET stage='slicing' WHERE id=$1", id)
	step, ext, rev, upload = "slice", "gcode", 2, token(16)
	data = []byte("G1 X12 E1")
	post("/part", 1, nil, 200)
	sliced := post("/complete", 0, []string{"a"}, 200)
	check("slice_review", output["key"], sliced["key"])
	step, ext, rev, upload = "model", "glb", 3, token(16)
	data = fixtureGLB()
	post("/part", 1, nil, 200)
	data[0] = 0
	post("/complete", 0, []string{"a"}, 422)
	post("/abort", 0, nil, 200)
	upload = token(16)
	data = fixtureGLB()
	post("/part", 1, nil, 200)
	exec("UPDATE orders SET work_rev=4 WHERE id=$1", id)
	post("/complete", 0, []string{"a"}, 409)
	check("slice_review", output["key"], sliced["key"])
	rev, upload = 4, token(16)
	post("/part", 1, nil, 200)
	fresh := post("/complete", 0, []string{"a"}, 200)
	check("review", preview, fresh["key"])
	step, ext, rev, upload = "model", "glb", 5, token(16)
	post("/part", 1, nil, 200)
	post("/abort", 0, nil, 200)
	exec("UPDATE work_uploads SET updated=now()-interval '25 hours'")
	cleanWorkUploads()
	var deleted int
	if db.QueryRow(ctx, "SELECT count(*) FROM media_deletions").Scan(&deleted) != nil || deleted != 3 || aborts != 1 {
		t.Fatal("cleanup", deleted, aborts)
	}
	if files, err := os.ReadDir(env("MEDIA_DIR")); err != nil || len(files) != 0 {
		t.Fatal("local production copy")
	}
}

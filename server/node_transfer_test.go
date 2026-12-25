package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNodeDirectUpload(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("S3_CENTER_API", "https://center.example")
	t.Setenv("S3_CENTER_TOKEN", "control-only")
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("MEDIA_DIR", t.TempDir())
	id, model, secret := token(14), token(20)+".glb", token(32)
	var n int64
	if _, e := db.Exec(ctx, `INSERT INTO orders(id,stage,region,currency,price,owner_hash,snapshot,model,work_rev) VALUES($1,'refining','cn','cny',8900,'test','{}',$2,2)`, id, model); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO media(oid,key,kind,backend) VALUES($1,$2,'model','s3')`, id, model); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO workshop(singleton,digest) VALUES(true,$1)`, hash(secret)); e != nil {
		t.Fatal(e)
	}
	if e := db.QueryRow(ctx, `INSERT INTO node_tasks(oid,source,revision,state,step,instruction) VALUES($1,$2,2,'running','refine','') RETURNING id`, id, model).Scan(&n); e != nil {
		t.Fatal(e)
	}
	h := routes()
	req := func(op, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", fmt.Sprintf("/node/tasks/%d/%s", n, op), strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+secret)
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(op, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	prev := slow
	defer func() { slow = prev }()
	name := ""
	creates := 0
	blob := make([]byte, 134)
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "objects.example" {
			if r.Header.Get("Authorization") != "" || r.Method != "GET" {
				t.Fatal("unexpected proxy")
			}
			var start, end int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
				t.Fatal(err)
			}
			if len(blob) == 134 && end != 83 {
				t.Fatal("read whole model")
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(blob)))
			w.WriteHeader(206)
			w.Write(blob[start : end+1])
			return w.Result(), nil
		}
		if r.Header.Get("Authorization") != "Bearer control-only" {
			t.Fatal("wrong credential")
		}
		body := decodePay(r.Body)
		ticket := M{"url": "https://objects.example/content", "method": "PUT", "expires_at": time.Now().Add(time.Hour)}
		switch r.URL.Path {
		case "/v1/multipart":
			creates++
			name = field(body, "key")
			if !strings.HasSuffix(name, ".stl") || r.Header.Get("Idempotency-Key") == "" {
				t.Fatal("missing destination")
			}
			send(w, M{"id": "du_1", "logical_key": "assets/" + name, "declared_bytes": 134})
		case "/v1/multipart/du_1/parts/presign":
			send(w, M{"request": ticket})
		case "/v1/multipart/du_1/complete":
			send(w, M{"id": "du_1", "status": "committed", "logical_key": "assets/" + name, "declared_bytes": 134})
		case "/v1/objects/presign":
			ticket["method"] = "GET"
			send(w, M{"request": ticket, "key": name, "bucket": "assets", "size_bytes": len(blob)})
		default:
			t.Fatal(r.URL.Path)
		}
		return w.Result(), nil
	})}
	req("part", `{"size":134,"revision":1,"part":1}`, 400)
	req("part", `{"size":134,"revision":2,"part":2}`, 400)
	for range 2 {
		var ticket M
		if err := json.Unmarshal([]byte(req("part", `{"size":134,"revision":2,"part":1}`, 200)), &ticket); err != nil || ticket["method"] != "PUT" || ticket["size"] != 134.0 {
			t.Fatal(ticket, err)
		}
	}
	if creates != 1 {
		t.Fatal("duplicate reservation")
	}
	req("complete", `{"size":134,"revision":2,"tags":[]}`, 400)
	done := `{"size":134,"revision":2,"tags":["quoted"]}`
	req("complete", done, 422)
	binary.LittleEndian.PutUint32(blob[80:], 1)
	req("complete", done, 200)
	req("complete", done, 409)
	var stored bool
	if err := db.QueryRow(ctx, `SELECT m.backend='s3' AND m.evicted AND m.source_key=$2 AND o.stage='refine_review' AND t.state='done' AND m.key=o.snapshot->>'refined'
 FROM orders o JOIN node_tasks t ON t.oid=o.id JOIN media m ON m.key=t.result WHERE o.id=$1`, id, model).Scan(&stored); err != nil || !stored {
		t.Fatal(stored, err)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	file, _ := z.Create("Metadata/plate_1.gcode")
	file.Write([]byte("G1 X5"))
	z.Close()
	blob = b.Bytes()
	if err := checkNodeObject(nodeUpload{name: name, size: int64(len(blob)), bucket: "assets"}, "slice"); err != nil {
		t.Fatal(err)
	}
}

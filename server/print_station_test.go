package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestStudioReviewAndPrintHandoff(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("S3_CENTER_API", "https://storage.example")
	t.Setenv("S3_CENTER_TOKEN", "fixture")
	id, model, fine, key := token(14), token(20)+".glb", token(20)+".stl", token(20)+".3mf"
	secret, a, b := token(32), token(16), token(16)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO workshop(singleton,digest) VALUES(true,$1)", hash(secret))
	exec("INSERT INTO orders(id,owner_hash,region,currency,price,stage,model,snapshot) VALUES($1,'customer','cn','cny',8900,'slicing',$2,$3)", id, model, M{"refined": fine})
	exec("INSERT INTO media(oid,key,kind,backend,bucket,object_key) VALUES($1,$2,'refine','s3','assets',$3)", id, fine, "ai-print3d/models/"+fine)
	h := routes()
	root, desk := "/admin/orders/"+id, "/node/prints/"+id+"/"
	req := func(device, url string, body M, want int) M {
		t.Helper()
		method, auth := "GET", secret
		if body != nil {
			method = "POST"
		}
		if device == "" {
			auth = env("ADMIN_TOKEN")
		}
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, url, bytes.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("X-Print3D-Install", device)
		r.Header.Set("X-Print3D-Studio", "1")
		r.Header.Set("X-Print3D-External-Input", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: got %d want %d %s", url, w.Code, want, w.Body.String())
		}
		var result M
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("invalid response", w.Body.String())
		}
		return result
	}
	ticket := func(rev int) M { return M{"revision": rev, "key": key, "confirmed": true, "station": hash(b)[:10]} }
	jobs := func(device string) []any { return req(device, "/node/prints", nil, 200)["jobs"].([]any) }
	req("invalid", "/node/prints", nil, 403)
	req("", root+"/node/slice", M{"revision": 0}, 200)
	task := req(a, "/node/claim", M{}, 200)
	if task["step"] != "slice" {
		t.Fatal(task)
	}
	upload := nodeUpload{key: key, bucket: "assets", name: "ai-print3d/models/" + key}
	if !registerNodeOutput(upload, int64(task["id"].(float64)), id, "slice", fine, 1) {
		t.Fatal("slice not accepted")
	}
	items := jobs(a)
	if len(items) != 1 || len(jobs(b)) != 0 {
		t.Fatal(items)
	}
	job := items[0].(map[string]any)
	if job["task"] != task["id"] || job["state"] != "review" || job["key"] != key {
		t.Fatal(job)
	}
	req(b, desk+"file?revision=2", nil, 409)
	req(b, desk+"approve-slice", ticket(2), 409)
	req("", "/orders/"+id+"/approve-slice", M{"revision": 2}, 409)
	stale := ticket(2)
	stale["key"] = token(20) + ".3mf"
	req(a, desk+"approve-slice", stale, 409)
	req(a, desk+"approve-slice", ticket(2), 200)
	req(a, desk+"approve-slice", ticket(2), 409)
	req("", root+"/node/slice", M{"revision": 3}, 409)
	req("", root+"/print-station", ticket(3), 409)
	req("", "/orders/"+id+"/print", M{"revision": 3}, 409)
	req(a, desk+"return-print", ticket(3), 400)
	note := ticket(3)
	note["note"] = "设备维护"
	req(a, desk+"return-print", note, 200)
	if len(jobs(a))+len(jobs(b)) != 0 {
		t.Fatal("returned job was automatically reclaimed")
	}
	req(a, desk+"print", ticket(3), 409)
	req(a, desk+"claim-print", ticket(4), 409)
	req("", root+"/print-station", ticket(4), 200)
	if len(jobs(a)) != 0 || len(jobs(b)) != 1 {
		t.Fatal("wrong assignment")
	}
	req(b, desk+"print", ticket(5), 409)
	req(b, desk+"claim-print", ticket(5), 200)
	req(a, desk+"print", ticket(6), 409)
	req(b, desk+"print", ticket(6), 200)
	req(b, desk+"return-print", ticket(7), 409)
	if len(jobs(b)) != 0 {
		t.Fatal("printing must not be offered again")
	}

	// An existing slice with no recorded station can be dispatched for review.
	exec("DELETE FROM print_jobs WHERE oid=$1", id)
	exec("UPDATE orders SET stage='slice_review',work_rev=8 WHERE id=$1", id)
	req("", root+"/print-station", ticket(8), 200)
	reject := ticket(9)
	reject["note"] = "支撑不足"
	req(b, desk+"reject-slice", reject, 200)
	req(b, desk+"approve-slice", ticket(10), 409)
	req("", root+"/print-station", ticket(10), 409)
	req("", root+"/node/slice", M{"revision": 10}, 200)
	task = req(a, "/node/claim", M{}, 200)
	upload.key = token(20) + ".3mf"
	upload.name = "ai-print3d/models/" + upload.key
	if !registerNodeOutput(upload, int64(task["id"].(float64)), id, "slice", fine, 11) {
		t.Fatal("replacement failed")
	}
	req(a, desk+"approve-slice", ticket(12), 409)
	if len(jobs(a)) != 1 || len(jobs(b)) != 0 {
		t.Fatal("new slice needs a new review")
	}
}

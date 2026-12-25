package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestReplaceProductionOutputs(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("S3_CENTER_BUCKET", "assets")
	t.Setenv("S3_CENTER_API", "https://storage.example")
	t.Setenv("S3_CENTER_TOKEN", "fixture")
	id, preview, white, model, grid := token(14), token(20)+".jpg", token(20)+".jpg", token(20)+".glb", token(20)+".jpg"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	snap := M{"preview": preview, "white": white, "grid": grid, "views": M{}, "directions": []string{}, "model": model3D}
	exec("INSERT INTO orders(id,owner_hash,region,currency,price,stage,preview,model,snapshot) VALUES($1,'customer','cn','cny',8900,'review',$2,$3,$4)", id, preview, model, snap)
	exec("INSERT INTO spaces(id,manager_hash,code) VALUES($1,'customer','keep')", id)
	exec("INSERT INTO media(oid,kind,key) VALUES($1,'model',$2),($1,'mono',$3),($1,'model_grid',$4)", id, model, white, grid)
	exec("INSERT INTO jobs(oid,kind,state,result_key,payload) VALUES($1,'mono','done',$2,$3)", id, white, actionInput{Preview: preview})
	h := routes()
	root := "/admin/orders/" + id
	get := func() M {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", root+"/materials", nil)
		r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		h.ServeHTTP(w, r)
		var body M
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return body
	}
	post := func(url string, b []byte, admin bool, status int) M {
		t.Helper()
		r := httptest.NewRequest("POST", url, bytes.NewReader(b))
		if admin {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(url, w.Code, status, w.Body.String())
		}
		var v M
		json.Unmarshal(w.Body.Bytes(), &v)
		return v
	}
	action := func(a string, status int) {
		t.Helper()
		raw, _ := json.Marshal(M{"revision": get()["revision"]})
		url := "/orders/" + id + "/" + a
		if a == "model" || a == "model_grid" {
			url = root + "/redo/" + a
		}
		post(url, raw, true, status)
	}
	upload := func(step, ext string, raw []byte, status int) string {
		t.Helper()
		url := fmt.Sprintf("%s/production/%s?revision=%.0f&size=%d&ext=%s&offset=", root, step, get()["revision"], len(raw), ext)
		if status != 200 {
			return field(post(url+"0", raw, true, status), "key")
		}
		chunk := post(url+"0", raw[:3], true, 200)
		return field(post(url+"3&upload="+field(chunk, "upload"), raw[3:], true, status), "key")
	}
	check := func(stage string, keys ...string) {
		t.Helper()
		d := get()
		if d["stage"] != stage {
			t.Fatal("wrong stage", d["stage"], stage)
		}
		for i, k := range keys {
			if field(d, []string{"model", "refined", "slice"}[i]) != k {
				t.Fatal("wrong current output", i)
			}
		}
	}
	post(root+"/redo/model", []byte("{}"), false, 403)
	action("approve", 200)
	action("print", 409)
	upload("slice", "gcode", []byte("G1 X1"), 409)
	pair := field(post("/admin/node/pair", []byte("{}"), true, 200), "token")
	dispatch := func(step string) {
		raw, _ := json.Marshal(M{"revision": get()["revision"], "instruction": "repair"})
		post(root+"/node/"+step, raw, true, 200)
	}
	node := func(method, url string, b []byte, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/node/"+url, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+pair)
		if url == "claim" && b != nil {
			r.Header.Set("X-Print3D-Auto-Base", "1")
			r.Header.Set("X-Print3D-External-Input", "1")
			if string(b) == "inspect" {
				r.Header.Set("X-Print3D-Inspection", "1")
			}
			if string(b) == "rounds" {
				r.Header.Set("X-Print3D-Vision", "1")
				r.Header.Set("X-Print3D-Rounds", "1")
			}
			if string(b) == "vision" {
				r.Header.Set("X-Print3D-Vision", "1")
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(url, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	claimWork := func() string {
		var ticket M
		json.Unmarshal(node("POST", "claim", []byte("{}"), 200), &ticket)
		if cut, ok := ticket["cut"]; !ok || cut != nil {
			t.Fatal("expected automatic cut")
		}
		if ticket["source"] != model || ticket["step"] != "refine" {
			t.Fatal("source not pinned")
		}
		return fmt.Sprintf("tasks/%.0f/", ticket["id"])
	}
	requestInput := func(input string, status int) {
		raw, _ := json.Marshal(M{"revision": get()["revision"], "input": input})
		post(root+"/node/refine", raw, true, status)
	}
	requestInput("refined", 409)
	requestInput(model, 400)
	dispatch("refine")
	if len(bytes.TrimSpace(node("POST", "claim", nil, 200))) != 2 {
		t.Fatal("legacy worker claimed automatic refinement")
	}
	if len(bytes.TrimSpace(node("POST", "claim", []byte("{}"), 200))) != 2 {
		t.Fatal("uncommitted input claimed")
	}
	exec("UPDATE media SET backend='s3',bucket='assets',object_key='ai-print3d/models/'||key WHERE key=$1", model)
	old := claimWork()
	dispatch("cancel")
	node("GET", old+"input", nil, 409)
	dispatch("refine")
	ticket := claimWork()
	if e := os.WriteFile(path(model), fixtureGLB(), 0600); e != nil {
		t.Fatal(e)
	}
	node("GET", ticket+"input", nil, 410)
	orig := slow
	defer func() { slow = orig }()
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		body := decodePay(r.Body)
		if r.URL.Path != "/v1/objects/presign" || field(body, "key") != "ai-print3d/models/"+model || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("incorrect link request")
		}
		w := httptest.NewRecorder()
		send(w, M{"bucket": "assets", "key": field(body, "key"), "size_bytes": len(fixtureGLB()), "request": M{"method": "GET", "url": "https://cdn.example/input", "expires_at": time.Now().Add(time.Hour)}})
		return w.Result(), nil
	})}
	if !bytes.Contains(node("GET", ticket+"source", nil, 200), []byte("https://cdn.example/input")) {
		t.Fatal("missing external link")
	}
	node("GET", old+"source", nil, 409)
	upload("model", "glb", fixtureGLB(), 409)
	upload("refine", "glb", fixtureGLB(), 409)
	node("POST", ticket+"report", []byte(`{"message":"ok"}`), 200)
	rev := get()["revision"]
	receipt := fmt.Sprintf("%sreceipt?revision=%.0f", ticket, rev)
	if !bytes.Contains(node("GET", receipt, nil, 200), []byte(`"done":false`)) {
		t.Fatal("premature receipt")
	}
	result := fmt.Sprintf("%sresult?ext=glb&size=%d&revision=%.0f&offset=", ticket, len(fixtureGLB()), rev)
	var start M
	json.Unmarshal(node("POST", result+"0", fixtureGLB()[:4], 200), &start)
	session := "&upload=" + field(start, "upload")
	second := result + "4" + session
	node("POST", second, fixtureGLB()[4:8], 200)
	node("POST", second, []byte("oops"), 409)
	if !bytes.Contains(node("POST", second, fixtureGLB()[4:8], 200), []byte(`"offset":8`)) {
		t.Fatal("replayed chunk not acknowledged")
	}
	node("POST", result+"8"+session, fixtureGLB()[8:], 200)
	if !bytes.Contains(node("GET", receipt, nil, 200), []byte(`"done":true`)) {
		t.Fatal("missing final acknowledgement")
	}
	result += "0"
	node("POST", result, fixtureGLB(), 409)
	fine := field(get(), "refined")
	exec("UPDATE media SET backend='s3',bucket='assets',object_key='ai-print3d/models/'||key WHERE key IN ($1,$2)", fine, white)
	for _, blocked := range []bool{true, false} {
		raw, _ := json.Marshal(M{"revision": get()["revision"], "inspection": "check"})
		post(root+"/node/refine", raw, true, 200)
		if len(bytes.TrimSpace(node("POST", "claim", []byte("{}"), 200))) != 2 {
			t.Fatal("legacy worker claimed inspection")
		}
		var diagnostic M
		json.Unmarshal(node("POST", "claim", []byte("inspect"), 200), &diagnostic)
		if diagnostic["source"] != fine || diagnostic["inspection"] != "check" {
			t.Fatal("wrong inspection input", diagnostic)
		}
		path := fmt.Sprintf("tasks/%.0f/", diagnostic["id"])
		node("POST", path+"part", []byte("{}"), 409)
		p := M{"limit": 1, "dimensions": []int{80, 70, 120}, "watertight": true, "flat": true, "solid": true, "bodies": 1, "crossings": 0, "contact": 100, "samples": 60000, "valid": 60000, "thin": 108, "percent": .18, "minimum": .68, "markers": [][]float64{{0, 0, 24, .68}}, "blocked": false}
		report := func(code int) {
			raw, _ := json.Marshal(M{"revision": diagnostic["revision"], "report": p})
			node("POST", path+"inspection", raw, code)
		}
		state := "done"
		if blocked {
			p["nonmanifold"] = 1
			report(400)
			p["blocked"] = true
			state = "failed"
		}
		report(200)
		report(200)
		check("refine_review", model, fine)
		task := get()["tasks"].([]any)[0].(map[string]any)
		if task["state"] != state || task["source"] != fine || task["report"].(map[string]any)["percent"] != .18 {
			t.Fatal("inspection missing", task)
		}
		if blocked {
			action("approve-refine", 409)
		}
	}
	visual := func(roles []string, code int) {
		raw, _ := json.Marshal(M{"revision": get()["revision"], "refs": roles, "continuing": true})
		post(root+"/node/refine", raw, true, code)
	}
	visual([]string{"photo"}, 409)
	visual([]string{model}, 409)
	visual([]string{"mono", "mono"}, 409)
	post("/admin/node/policy", []byte(`{"rounds":3,"tokens":24000}`), true, 200)
	visual([]string{"mono"}, 200)
	post("/admin/node/policy", []byte(`{"rounds":10,"tokens":0}`), true, 200)
	if len(bytes.TrimSpace(node("POST", "claim", []byte("vision"), 200))) != 2 {
		t.Fatal("old worker claimed budgeted edit")
	}
	if len(bytes.TrimSpace(node("POST", "claim", []byte("{}"), 200))) != 2 {
		t.Fatal("old worker claimed visual edit")
	}
	var task M
	json.Unmarshal(node("POST", "claim", []byte("rounds"), 200), &task)
	if task["tokenLimit"] != float64(24000) || task["roundLimit"] != float64(3) {
		t.Fatal("lost budget snapshot", task)
	}
	if task["source"] != fine || task["continuing"] != true || fmt.Sprint(task["refs"]) != "[mono]" {
		t.Fatal("invalid visual task", task)
	}
	route := fmt.Sprintf("tasks/%.0f/", task["id"])
	node("GET", route+"reference?role=photo", nil, 403)
	node("GET", route+"reference?role=preview", nil, 403)
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		body := decodePay(r.Body)
		if field(body, "key") != "ai-print3d/models/"+white {
			t.Fatal("wrong reference")
		}
		w := httptest.NewRecorder()
		send(w, M{"bucket": "assets", "key": field(body, "key"), "size_bytes": 100, "request": M{"method": "GET", "url": "https://cdn.example/mono", "expires_at": time.Now().Add(time.Hour)}})
		return w.Result(), nil
	})}
	node("GET", route+"reference?role=mono", nil, 200)
	node("POST", route+"report", []byte(`{"failed":true,"message":"建议重新建模"}`), 200)
	node("GET", route+"reference?role=mono", nil, 409)
	check("refine_review", model, fine)
	visual([]string{"mono"}, 200)
	json.Unmarshal(node("POST", "claim", []byte("vision"), 200), &task)
	prevFine := fine
	node("POST", fmt.Sprintf("tasks/%.0f/result?ext=glb&size=%d&revision=%.0f&offset=0", task["id"], len(fixtureGLB()), task["revision"]), fixtureGLB(), 200)
	fine = field(get(), "refined")
	var parent string
	if fine == prevFine || db.QueryRow(ctx, "SELECT source_key FROM media WHERE key=$1", fine).Scan(&parent) != nil || parent != prevFine {
		t.Fatal("lost previous refinement")
	}
	// Reuse a manual GLB without assuming it has a PC-generated base.
	manualInput := upload("refine", "glb", fixtureGLB(), 200)
	exec("UPDATE media SET backend='s3',bucket='assets',object_key='ai-print3d/models/'||key WHERE key=$1", manualInput)
	if get()["refinedByNode"] != false {
		t.Fatal("manual upload misidentified as PC output")
	}
	visual([]string{"mono"}, 409)
	requestInput("refined", 200)
	var manualTask M
	json.Unmarshal(node("POST", "claim", []byte("{}"), 200), &manualTask)
	if manualTask["source"] != manualInput || manualTask["continuing"] != false {
		t.Fatal("manual input not pinned", manualTask)
	}
	check("refine_review", model, manualInput)
	taskID, taskRev := int64(manualTask["id"].(float64)), int64(manualTask["revision"].(float64))
	fine = token(20) + ".stl"
	u := nodeUpload{key: fine, bucket: "assets", name: "ai-print3d/models/" + fine}
	if registerNodeOutput(u, taskID, id, "refine", model, taskRev) || !registerNodeOutput(u, taskID, id, "refine", manualInput, taskRev) {
		t.Fatal("unexpected direct upload source")
	}
	check("refine_review", model, fine)
	if get()["refinedByNode"] != true || db.QueryRow(ctx, "SELECT source_key FROM media WHERE key=$1", fine).Scan(&parent) != nil || parent != manualInput {
		t.Fatal("missing manual input history")
	}
	post("/admin/node/pair", []byte(`{"revoke":true}`), true, 200)
	node("POST", "claim", nil, 403)
	action("approve-slice", 409)
	upload("slice", "gcode", []byte("G1 X9"), 409)
	action("approve-refine", 200)
	toolpath := upload("slice", "gcode", []byte("G1 X1 E1"), 200)
	action("print", 409)
	action("approve-slice", 200)
	stale, _ := json.Marshal(M{"revision": get()["revision"]})
	check("queued", model, fine, toolpath)
	upload("refine", "glb", []byte("short"), 422)
	check("queued", model, fine, toolpath)
	action("print", 200)
	upload("model", "glb", fixtureGLB(), 409)
	action("reprint", 409)
	cleared, _ := json.Marshal(M{"revision": get()["revision"], "bedCleared": true})
	post("/orders/"+id+"/reprint", cleared, true, 200)
	action("print", 200)
	action("model", 409)
	action("finish", 200)
	action("clear", 200)
	action("bind-qr", 200)
	action("reprint", 200)
	check("queued", model, fine, toolpath)
	post("/orders/"+id+"/print", stale, true, 409)
	newer := upload("slice", "gcode", []byte("G1 X2 E1"), 200)
	check("slice_review", model, fine, newer)
	action("approve-slice", 200)
	upload("model", "gcode", []byte("G1 X0"), 400)
	upload("model", "glb", []byte("invalid"), 422)
	check("queued", model, fine, newer)
	model = upload("model", "glb", fixtureGLB(), 200)
	check("review", model, "", "")
	action("print", 409)
	upload("refine", "glb", fixtureGLB(), 409)
	action("approve", 200)
	next := upload("refine", "glb", fixtureGLB(), 200)
	check("refine_review", model, next, "")
	action("approve-refine", 200)
	action("print", 409)
	exec("UPDATE model_settings SET directions='{}',engine='tripo-p2'")
	action("model", 200)
	action("model", 409)
	claim := func(kind string) job {
		t.Helper()
		var j job
		if e := j.claim(false); e != nil || j.Kind != kind || j.External != "" {
			t.Fatal("unexpected job", e, j.Kind)
		}
		return j
	}
	upload("model", "glb", fixtureGLB(), 409)
	j := claim("model")
	if j.Input.Engine != "tripo-p2" || !j.complete("", false) {
		t.Fatal("fresh settings or failed restoration")
	}
	check("slicing", model, next, "")
	action("model", 200)
	j = claim("model")
	replacement := token(20) + ".glb"
	exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,'model')", id, replacement)
	if !j.complete(replacement, true) {
		t.Fatal("new model")
	}
	check("review", replacement, "", "")
	action("print", 409)
	exec("UPDATE model_settings SET directions='{left,back}',engine='sd3d-3.0'")
	action("model_grid", 200)
	j = claim("model_grid")
	j.tiles = map[string]string{}
	for _, s := range gridOrder {
		j.tiles[s] = token(20) + ".jpg"
	}
	if !j.complete(token(20)+".jpg", true) {
		t.Fatal("new grid")
	}
	check("modeling", "", "", "")
	exec("UPDATE media SET backend='s3' WHERE kind='model_view'")
	n := claim("model")
	if n.Input.Views["left"] != j.tiles["left"] || len(n.Input.Views) != 2 || n.Input.Preview != preview {
		t.Fatal("stale views")
	}
	var valid bool
	if err := db.QueryRow(ctx, `SELECT code='keep' AND (SELECT count(*) FROM media WHERE oid=$1 AND kind='slice')=2 AND NOT EXISTS(SELECT FROM events WHERE oid=$1 AND action IN ('approve','print','bind-qr') AND NOT obsolete) FROM spaces WHERE id=$1`, id).Scan(&valid); err != nil || !valid {
		t.Fatal("history or QR", err)
	}
	if !n.complete("", false) {
		t.Fatal("failed build")
	}
	check("model_failed", "", "", "")
	post(root+"/production/model?ext=stl", nil, false, 403)
	stl := make([]byte, 134)
	stl[80] = 1
	manual := upload("model", "stl", stl, 200)
	check("review", manual, "", "")
	action("approve", 200)
	check("refining", manual, "", "")
	exec("UPDATE orders SET stage='shipped' WHERE id=$1", id)
	upload("model", "glb", fixtureGLB(), 409)
	action("reprint", 409)
	action("model_grid", 409)
}

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSpacePrivacy(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("COS_URL", "")
	buyer, principal := loginFixture(t)
	other, _ := loginFixture(t)
	id, code, manager, transfer := token(14), token(12), token(32), token(24)
	video, photo, portrait, intro := token(20)+".mp4", token(20)+".jpg", token(20)+".jpg", token(20)+".mp4"
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	sql("INSERT INTO orders(id,owner_hash,provider,region,stage,currency,price) VALUES($1,$2,'alipay','cn','packing','cny',8900)", id, principal)
	sql("INSERT INTO spaces(id,manager_hash,code,published,draft,transfer_hash,expires) VALUES($1,$2,$3,$4,$4,$5,now()+interval '1 hour')", id, hash(manager), code, video, hash(transfer))
	for k, kind := range map[string]string{video: "video", photo: "memory", intro: "intro", portrait: "photo"} {
		if os.WriteFile(path(k), []byte("example media"), 0600) != nil || !storeMedia(id, kind, k) {
			t.Fatal("fixture file")
		}
	}
	h := routes()
	call := func(route string, body M, c *http.Cookie, bearer string, want int) M {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		buf, _ := json.Marshal(body)
		r := httptest.NewRequest(method, strings.TrimPrefix(route, public()+"/api/v1"), bytes.NewReader(buf))
		if c != nil {
			r.AddCookie(c)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: got %d expected %d", r.URL.Path, w.Code, want)
		}
		if strings.HasSuffix(r.URL.Path, ".html") && want == 200 && (w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment")) {
			t.Fatal("HTML must download as a file")
		}
		var result M
		json.Unmarshal(w.Body.Bytes(), &result)
		return result
	}
	v, order, studio := "/v/"+code, "/orders/"+id, "/spaces/"+id
	change, del := order+"/space-password", order+"/delete-space"
	pin := M{"password": "000123"}
	confirm := M{"confirm": "DELETE"}
	old := call(v, nil, nil, "", 200)["video"].(string)
	call(old, nil, nil, "", 200)
	call(change, pin, other, "", 403)
	call(change, pin, nil, manager, 403)
	call(del, confirm, nil, manager, 403)
	call(del, confirm, nil, env("ADMIN_TOKEN"), 403)
	call(change, M{"password": "12345"}, buyer, "", 400)
	call(change, M{"password": "12345a"}, buyer, "", 400)
	call(change, M{}, buyer, "", 400)
	call(change, pin, buyer, "", 200)
	if d := call(v, nil, buyer, "", 200); d["locked"] != true || len(d) != 1 {
		t.Fatal("locked scan leaked data")
	}
	if d := call(order, nil, buyer, "", 200)["space"].(map[string]any); d["locked"] != true || d["managed"] != false {
		t.Fatal("buyer privacy")
	}
	if d := call(studio, nil, nil, manager, 200); d["buyer"] != false || d["locked"] != true {
		t.Fatal("manager rights")
	}
	call(old, nil, nil, "", 403)
	call(v+"/unlock", M{"password": "123456"}, nil, "", 403)
	unlocked := call(v+"/unlock", pin, nil, "", 200)
	url, ticket := unlocked["video"].(string), unlocked["ticket"].(string)
	call(url, nil, nil, "", 403)
	call(url, nil, nil, ticket, 200)
	list := call(studio, nil, nil, manager, 200)
	if list["downloads"] != float64(0) || len(list["files"].([]any)) != 3 {
		t.Fatal("preview counted or wrong assets")
	}
	call("/downloads/"+video, nil, nil, ticket, 403)
	call("/downloads/"+video, nil, buyer, "", 403)
	call("/downloads/"+photo, nil, nil, manager, 200)
	call("/downloads/"+video, nil, nil, env("ADMIN_TOKEN"), 200)
	html := strings.TrimSuffix(video, ".mp4") + ".html"
	call("/files/"+html, nil, nil, manager, 403)
	call("/downloads/"+html, nil, nil, manager, 200)
	call("/downloads/"+portrait, nil, nil, manager, 404)
	call("/downloads/"+intro, nil, nil, manager, 404)
	if call(studio, nil, nil, manager, 200)["downloads"] != float64(3) {
		t.Fatal("file download counter")
	}

	call(change, M{"password": "001234"}, buyer, "", 200)
	call(url, nil, nil, ticket, 403)
	sql("UPDATE spaces SET attempts=8,attempt_until=now()+interval '30 seconds' WHERE id=$1", id)
	call(v+"/unlock", pin, nil, "", 429)
	call(change, M{"disable": true}, buyer, "", 200)
	renewed := call(v, nil, nil, "", 200)["video"].(string)
	call(renewed, nil, nil, "", 200)
	call(old, nil, nil, "", 403)
	call(del, M{}, buyer, "", 400)
	audio := token(20) + ".wav"
	if os.WriteFile(path(audio), []byte("sound"), 0600) != nil {
		t.Fatal("audio fixture")
	}
	sql("INSERT INTO media(oid,key,kind) VALUES($1,$2,'audio')", id, audio)
	sql("INSERT INTO jobs(oid,kind,state,payload) VALUES($1,'video','running','{}')", id)
	call(del, confirm, buyer, "", 200)
	call(del, confirm, buyer, "", 410)
	call(change, pin, buyer, "", 410)
	call(studio, nil, nil, manager, 403)
	call(studio+"/accept", M{"token": transfer}, nil, "", 404)
	call(renewed, nil, nil, "", 404)
	call("/downloads/"+video, nil, nil, env("ADMIN_TOKEN"), 404)
	call("/files/"+portrait, nil, buyer, "", 200)
	if d := call(v, nil, nil, "", 200); len(d) != 1 || d["deleted"] != true {
		t.Fatal("deleted notice")
	}
	if d := call(order, nil, buyer, "", 200)["space"].(map[string]any); d["deleted"] != true {
		t.Fatal("deleted flag")
	}
	call(order+"/ship", M{"tracking": "example", "code": code, "revision": 0}, nil, env("ADMIN_TOKEN"), 200)
	late := token(20) + ".mp4"
	os.WriteFile(path(late), []byte("late job"), 0600)
	if storeMedia(id, "video", late) {
		t.Fatal("late job restored space")
	}
	removeBatch()
	for _, k := range []string{photo, intro, video, html, late, audio} {
		if _, e := os.Stat(path(k)); !os.IsNotExist(e) {
			t.Fatal("file left behind")
		}
	}
	var n int
	if db.QueryRow(ctx, "SELECT (SELECT count(*) FROM media_deletions)+(SELECT count(*) FROM jobs WHERE oid=$1)", id).Scan(&n) != nil || n != 0 {
		t.Fatal("pending data")
	}
}

func TestRemoteSpacePurgeRetries(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("S3_CENTER_API", "https://store.example")
	t.Setenv("S3_CENTER_BUCKET", "test")
	t.Setenv("S3_CENTER_TOKEN", "mock")
	prev := slow
	defer func() { slow = prev }()
	k := token(20) + ".jpg"
	tries := 0
	slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		tries++
		body := decodePay(r.Body)
		if r.Method != "POST" || r.URL.Path != "/v1/objects/delete" || field(body, "key") != "ai-print3d/"+k || field(body, "bucket") != "test" {
			t.Fatal("wrong object")
		}
		status := 503
		if tries == 2 {
			status = 204
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	if _, e := db.Exec(ctx, "INSERT INTO media_deletions(key,backend) VALUES($1,'s3')", k); e != nil {
		t.Fatal(e)
	}
	removeBatch()
	db.Exec(ctx, "UPDATE media_deletions SET retry_at=now()")
	removeBatch()
	var n int
	if db.QueryRow(ctx, "SELECT count(*) FROM media_deletions").Scan(&n) != nil || tries != 2 || n != 0 {
		t.Fatal("cleanup retry")
	}
}

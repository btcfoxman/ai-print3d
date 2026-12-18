package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestGenerationPipeline(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("COS_URL", "")
	t.Setenv("PUBLIC_ORIGIN", "https://shop.example.org")
	var pic bytes.Buffer
	if e := jpeg.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 320, 320)), nil); e != nil {
		t.Fatal(e)
	}
	photo := token(20) + ".jpg"
	if !normalize(pic.Bytes(), photo) {
		t.Fatal("fixture")
	}
	var video []byte
	_, fferr := exec.LookPath("ffmpeg")
	if fferr == nil {
		data, err := referenceImage([]string{photo, photo, photo})
		cfg, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || decodeErr != nil || cfg.Width != 2304 || cfg.Height != 1024 {
			t.Fatal("multiple references", err, decodeErr)
		}

		src := path("clip.mp4")
		if e := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=white:s=320x240:d=1", "-c:v", "libx264", src).Run(); e != nil {
			t.Fatal(e)
		}
		video, _ = os.ReadFile(src)
	} else {
		video = make([]byte, 600)
	}
	previous := aiClient
	defer func() { aiClient = previous }()
	var referenceURL string
	getReference := func(raw string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", strings.TrimPrefix(raw, public()+"/api/v1"), nil)
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, r)
		return w
	}
	videoCalls := 0
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "models.example.org" || r.Header.Get("Authorization") != "Bearer mock-new-key" {
			t.Fatal("unexpected endpoint or key")
		}
		w := httptest.NewRecorder()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			send(w, M{"data": []M{{"id": "gpt-5.6-terra"}, {"id": "nano-banana-3"}, {"id": "omni-flash-1.2"}}})
		case "POST /v1/chat/completions":
			if field(decodePay(r.Body), "model") != "gpt-5.6-terra" {
				t.Fatal("text model")
			}
			send(w, M{"choices": []M{{"message": M{"content": "studio lighting"}}}})
		case "POST /v1/images/edits":
			data := decodePay(r.Body)
			referenceURL = field(data, "image")
			if r.Header.Get("Content-Type") != "application/json" || len(data) != 4 || field(data, "model") != "nano-banana-3" || field(data, "resolution") != "1k" || !strings.Contains(field(data, "prompt"), "studio lighting") || !strings.HasPrefix(referenceURL, public()+"/api/v1/ai-reference/") || strings.Contains(referenceURL, photo) {
				t.Fatal("wrong image request")
			}
			resp := getReference(referenceURL)
			if resp.Code != 200 || resp.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(resp.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("reference not available")
			}
			if _, err := jpeg.Decode(resp.Body); err != nil {
				t.Fatal("invalid reference")
			}
			if getReference(referenceURL+"0").Code != 404 || getReference(strings.Split(referenceURL, "?")[0]).Code != 404 {
				t.Fatal("invalid signature accepted")
			}
			send(w, M{"data": []M{{"b64_json": base64.StdEncoding.EncodeToString(pic.Bytes())}}})
		case "POST /v1/videos":
			videoCalls++
			if field(decodePay(r.Body), "model") != "omni-flash-1.2" {
				t.Fatal("video model")
			}
			send(w, M{"id": "task-1"})
		case "GET /v1/videos/task-1":
			send(w, M{"status": "completed"})
		case "GET /v1/videos/task-1/content":
			w.Write(video)
		default:
			t.Fatal("unexpected path")
		}
		return w.Result(), nil
	})}
	adminCall := func(key string, want int) {
		r := httptest.NewRequest("POST", "/admin/ai", strings.NewReader(`{"save":true,"base":"https://models.example.org/v1/","key":"mock-new-key","text":"gpt-5.6-terra","image":"nano-banana-3","video":"omni-flash-1.2"}`))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "mock-new-key") {
			t.Fatal("admin AI authorization or secret handling", w.Code)
		}
	}
	adminCall("bad", 403)
	adminCall(env("ADMIN_TOKEN"), 200)
	id := token(14)
	if _, e := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,provider,stage) VALUES($1,'test','cn',8900,'cny','alipay','drawing')", id); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, "INSERT INTO spaces(id,manager_hash) VALUES($1,'test')", id); e != nil {
		t.Fatal(e)
	}
	j := job{Oid: id, Kind: "preview", Input: actionInput{Style: "clay", Photos: []string{photo}}}
	start := func() {
		if e := db.QueryRow(ctx, "INSERT INTO jobs(oid,kind,payload,state) VALUES($1,$2,$3,'running') RETURNING id", id, j.Kind, j.Input).Scan(&j.ID); e != nil {
			t.Fatal(e)
		}
	}
	start()
	result, e := j.process()
	if e != nil || result == "" || restore(result) != nil || !j.complete(result, true) {
		t.Fatal("preview failed", e)
	}
	if getReference(referenceURL).Code != 404 {
		t.Fatal("reference still available")
	}
	var calls int
	if e := db.QueryRow(ctx, "SELECT count(*) FROM ai_calls WHERE job_id=$1 AND failure='' AND http_status=200 AND operation IN ('文本','图像')", j.ID).Scan(&calls); e != nil || calls != 2 {
		t.Fatal("missing preview calls", calls, e)
	}
	start()
	if _, e = db.Exec(ctx, "UPDATE orders SET stage='drawing' WHERE id=$1", id); e != nil || !j.complete("", false) {
		t.Fatal("failure handling")
	}
	var ok bool
	if db.QueryRow(ctx, "SELECT stage='preview' AND preview=$2 AND draws=1 FROM orders WHERE id=$1", id, result).Scan(&ok) != nil || !ok {
		t.Fatal("failed redraw lost original or spent attempt")
	}
	j.Kind = "video"
	j.Input.AIIntro = true
	j.Input.Photos = []string{photo, photo, photo, photo, photo}
	start()
	if _, e = j.opening(); e != nil {
		t.Fatal(e)
	}
	if _, e = j.opening(); e != nil || videoCalls != 1 {
		t.Fatal("duplicate video")
	}
	if fferr == nil {
		if _, e = j.process(); e != nil {
			t.Fatal("montage", e)
		}
	}
}

func TestModelBaseAddress(t *testing.T) {
	checkoutDatabase(t)
	for _, raw := range []string{"http://models.example.org/v1", "https://127.0.0.1", "https://10.1.1.2", "https://100.100.100.200", "https://user:pwd@site.test/v1", "https://site.test/v1?x=y", "https://example.org:22"} {
		if _, e := baseURL(raw); e == nil {
			t.Fatal("unsafe model URL")
		}
	}
	r := httptest.NewRequest("POST", "/admin/ai", strings.NewReader(`{"base":"https://new.example.org/v1"}`))
	r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal("old secret reused after endpoint change")
	}
}

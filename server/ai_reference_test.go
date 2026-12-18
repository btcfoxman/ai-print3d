package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReferenceLifecycle(t *testing.T) {
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("ADMIN_TOKEN", token(16))
	t.Setenv("PUBLIC_ORIGIN", "https://shop.example.org")
	raw, remove, err := stageReference([]byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("invalid reference URL")
	}
	name := filepath.Base(u.Path)
	check := func(until time.Time, key string, want int) {
		exp := strconv.FormatInt(until.Unix(), 10)
		r := httptest.NewRequest("GET", u.Path+"?expires="+exp+"&sig="+sign(key, exp), nil)
		r.SetPathValue("key", name)
		w := httptest.NewRecorder()
		serveReference(w, r)
		if w.Code != want {
			t.Fatal("reference status", w.Code, want)
		}
	}
	check(time.Now().Add(time.Minute), name, 404)
	check(time.Now().Add(-time.Second), "ai-reference:"+name, 404)
	check(time.Now().Add(time.Hour), "ai-reference:"+name, 404)
	pruneReferences()
	check(time.Now().Add(time.Minute), "ai-reference:"+name, 200)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(referencePath(name), old, old); err != nil {
		t.Fatal(err)
	}
	pruneReferences()
	check(time.Now().Add(time.Minute), "ai-reference:"+name, 404)
}

func TestEditFailureRemovesReferenceWithoutRetry(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("PUBLIC_ORIGIN", "https://shop.example.org")
	var buf bytes.Buffer
	photo := token(20) + ".jpg"
	if jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 320, 320)), nil) != nil || !normalize(buf.Bytes(), photo) {
		t.Fatal("fixture")
	}
	old := aiClient
	defer func() { aiClient = old }()
	count := 0
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Path == "/v1/chat/completions" {
			send(w, M{"choices": []M{{"message": M{"content": "soft studio light"}}}})
		} else {
			count++
			data := decodePay(r.Body)
			w.WriteHeader(400)
			send(w, M{"error": M{"message": "Invalid input " + field(data, "image") + " " + field(data, "prompt")}})
		}
		return w.Result(), nil
	})}
	c := modelConfig{Image: "nano-banana-3", base: "https://models.example.org/v1", key: "test-key"}
	_, err := c.edit([]string{photo}, "clay")
	if err == nil || count != 1 || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatal("unexpected retry or error")
	}
	if entries, e := os.ReadDir(path("ai-references")); e != nil || len(entries) > 0 {
		t.Fatal("reference left after failure")
	}
	var row string
	if db.QueryRow(ctx, "SELECT row_to_json(a)::text FROM ai_calls a WHERE operation='图像'").Scan(&row) != nil {
		t.Fatal("missing image log")
	}
	for _, s := range []string{"sig=", "/ai-reference/", "studio light", photo, "test-key"} {
		if strings.Contains(row, s) || strings.Contains(err.Error(), s) {
			t.Fatal("sensitive data in failure")
		}
	}
}

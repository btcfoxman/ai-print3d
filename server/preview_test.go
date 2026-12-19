package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestBackgroundPreviewResumesWithoutResubmission(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	var b bytes.Buffer
	photo := token(20) + ".jpg"
	if jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 320, 320)), nil) != nil || !normalize(b.Bytes(), photo) {
		t.Fatal("fixture")
	}
	j := job{Kind: "preview", Input: actionInput{People: 6, Photos: []string{photo}, Style: "clay"}}
	if err := db.QueryRow(ctx, "INSERT INTO jobs(kind,state,payload) VALUES('preview','running','{}') RETURNING id").Scan(&j.ID); err != nil {
		t.Fatal(err)
	}
	cfg := modelConfig{Image: "nano-banana-3", Text: "text", key: "test-secret", base: "https://api.iapi.si/v1", jobID: j.ID}
	old, assets := aiClient, assetClient
	defer func() { aiClient, assetClient = old, assets }()
	submissions, prompts, polls := 0, 0, 0
	const source = "https://assets.example.org/preview.png?sig=sensitive"
	const id = "resp_example"
	assetClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != source || r.Header.Get("Authorization") != "" {
			t.Fatal("asset request")
		}
		w := httptest.NewRecorder()
		w.Write(b.Bytes())
		return w.Result(), nil
	})}
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/chat/completions":
			prompts++
			send(w, M{"choices": []M{{"message": M{"content": "studio lighting"}}}})
		case "POST /v1/responses":
			submissions++
			var req struct {
				Model          string
				ResponseFormat string `json:"response_format"`
				Background     bool
				Tools          []struct{ Type string }
				Metadata       struct {
					Resolution string
					Aspect     string `json:"aspect_ratio"`
				}
				Input []struct {
					Role    string
					Content []struct {
						Type, Text string
						Image      string `json:"image_url"`
					}
				}
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != cfg.Image || !req.Background || len(req.Tools) != 1 || req.Tools[0].Type != "image_generation" || req.Metadata.Resolution != "1k" || req.ResponseFormat != "" || len(req.Input) != 1 || req.Input[0].Role != "user" || len(req.Input[0].Content) != 2 {
				t.Fatal("bad request")
			}
			parts := req.Input[0].Content
			if req.Metadata.Aspect != "4:3" || !strings.Contains(parts[0].Text, "exactly 6 distinct people") || !strings.Contains(parts[0].Text, "staggered rows") {
				t.Fatal("group composition missing")
			}
			data, _ := os.ReadFile(path(photo))
			if parts[0].Type != "input_text" || !strings.Contains(parts[0].Text, "studio lighting") || parts[1].Type != "input_image" || parts[1].Image != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(data) {
				t.Fatal("bad inputs")
			}
			send(w, M{"id": id, "status": "queued"})
		case "GET /v1/responses/" + id:
			polls++
			var saved string
			if db.QueryRow(ctx, "SELECT external_id FROM jobs WHERE id=$1", j.ID).Scan(&saved) != nil || saved != id {
				t.Fatal("checkpoint missing before poll")
			}
			if polls == 3 {
				send(w, M{"status": "failed", "error": M{"message": "provider rejected"}})
			} else {
				send(w, M{"status": "completed", "output": []M{{"type": "message", "url": source}}})
			}
		default:
			t.Fatal("unexpected endpoint")
		}
		return w.Result(), nil
	})}
	for i := 0; i < 2; i++ {
		key, err := cfg.edit(&j)
		if err != nil || key == "" {
			t.Fatal("missing result", err)
		}
		j.Input.Photos = nil
	}
	if _, err := cfg.edit(&j); !errors.Is(err, errTaskFailed) || polls != 3 || submissions != 1 || prompts != 1 {
		t.Fatal("unexpected resubmission or poll", err)
	}
	var logged string
	if db.QueryRow(ctx, "SELECT json_agg(a)::text FROM ai_calls a WHERE job_id=$1", j.ID).Scan(&logged) != nil || !strings.Contains(logged, "/responses/{id}") || !strings.Contains(logged, "provider rejected") {
		t.Fatal("missing progress logs")
	}
	for _, v := range []string{photo, id, "studio lighting", "sensitive", "test-secret", "data:image"} {
		if strings.Contains(logged, v) {
			t.Fatal("logged private metadata")
		}
	}
}

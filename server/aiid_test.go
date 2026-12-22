package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestAIIDSwitchKeepsOldTasksAndSignsReference(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("PUBLIC_ORIGIN", "https://shop.example.org")
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("IAPI_BASE_URL", "https://api.iapi.si/v1")
	old, assets := aiClient, assetClient
	defer func() { aiClient, assetClient = old, assets }()
	id := token(14)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,stage,region,currency,price) VALUES($1,'test','drawing','cn','cny',8900)", id); err != nil {
		t.Fatal(err)
	}
	h := routes()
	var jpegData bytes.Buffer
	if jpeg.Encode(&jpegData, image.NewGray(image.Rect(0, 0, 300, 300)), nil) != nil {
		t.Fatal("image fixture")
	}
	assetClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.URL.Host != "files.example" {
			t.Fatal("download credential")
		}
		w := httptest.NewRecorder()
		w.Write(jpegData.Bytes())
		return w.Result(), nil
	})}
	// Same 445-byte length as the provider response that first exposed the
	// old limit. Include reserved characters and padding for path encoding.
	responseID := "resp_" + strings.Repeat("A", 436) + "+/=="
	submissions, polls := 0, 0
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == "api.iapi.si" {
			if r.Header.Get("Authorization") != "Bearer mock" || r.URL.Path != "/v1/responses/resp_legacy" {
				t.Fatal("old task changed account")
			}
			send(w, M{"status": "completed", "output": []M{{"url": "https://files.example/old"}}})
			return w.Result(), nil
		}
		if r.URL.Host != "api.aiid.edu.kg" || r.Header.Get("Authorization") != "Bearer mock-3d" {
			t.Fatal("wrong credentials")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			send(w, M{"data": []M{{"id": "nano-banana-3"}, {"id": "gpt-5.6-terra"}, {"id": "omni-flash-1.2"}}})
		case "POST /v1/responses":
			submissions++
			var b struct {
				Background bool
				Tools      []struct{ Ratio string }
				Input      []struct {
					Content []struct {
						URL string `json:"image_url"`
					}
				}
			}
			if json.NewDecoder(r.Body).Decode(&b) != nil || !b.Background || len(b.Tools) != 1 || b.Tools[0].Ratio != "2:3" {
				t.Fatal("AIID image request")
			}
			u := b.Input[0].Content[1].URL
			if !strings.HasPrefix(u, "https://shop.example.org/api/v1/files/") {
				t.Fatal("must send URL")
			}
			for _, signed := range []bool{false, true} {
				uri := strings.TrimPrefix(u, "https://shop.example.org/api/v1")
				if !signed {
					uri = strings.Split(uri, "?")[0]
				}
				f := httptest.NewRecorder()
				h.ServeHTTP(f, httptest.NewRequest("GET", uri, nil))
				if signed && (f.Code != 200 || !bytes.Equal(f.Body.Bytes(), jpegData.Bytes())) || !signed && f.Code != 403 {
					t.Fatal("reference signature", f.Code)
				}
			}
			send(w, M{"id": responseID, "metadata": M{"task_id": "not-the-response-id"}, "status": "queued"})
		case "GET /v1/responses/" + responseID:
			polls++
			if r.URL.EscapedPath() != "/v1/responses/"+url.PathEscape(responseID) || r.URL.RawQuery != "" {
				t.Fatal("response ID must be a single path segment")
			}
			var saved string
			if db.QueryRow(ctx, "SELECT external_id FROM jobs WHERE kind='model_grid' AND state='running'").Scan(&saved) != nil || saved != responseID {
				t.Fatal("incomplete checkpoint")
			}
			send(w, M{"id": "resp_aiid", "status": "completed", "output": []M{{"type": "message"}, {"type": "image_generation_call", "url": "https://files.example/grid"}}})
		case "POST /v1/chat/completions":
			send(w, M{"choices": []M{{"message": M{"content": "mock prompt"}}}})
		case "POST /v1/videos":
			send(w, M{"id": "vid1", "status": "queued"})
		case "GET /v1/videos/vid1":
			send(w, M{"status": "completed"})
		case "GET /v1/videos/vid1/content":
			w.Write(bytes.Repeat([]byte("x"), 1024))
		default:
			t.Fatalf("unexpected route %s", r.URL.Path)
		}
		return w.Result(), nil
	})}
	save := func(base string, want int) {
		t.Helper()
		input, _ := json.Marshal(M{"base": base, "save": true, "text": "gpt-5.6-terra", "image": "nano-banana-3", "video": "omni-flash-1.2"})
		r := httptest.NewRequest("POST", "/admin/ai?provider=aiid", bytes.NewReader(input))
		r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "mock-3d") {
			t.Fatal("save settings", w.Code)
		}
	}
	save("https://wrong.example/v1", 400)
	save(aiidBase, 200)
	cfg, err := activeModels()
	if err != nil || cfg.base != aiidBase {
		t.Fatal("active provider", err)
	}
	legacy := job{Kind: "preview", External: "resp_legacy", Input: actionInput{People: 1}}
	oldCfg, err := modelsFor(legacy.Input.AIProvider)
	if err != nil || oldCfg.base != "https://api.iapi.si/v1" {
		t.Fatal("legacy provider")
	}
	if _, err = oldCfg.edit(&legacy); err != nil {
		t.Fatal(err)
	}
	j := job{Oid: id, Kind: "model_grid", Input: actionInput{AIProvider: "aiid", People: 1}}
	if err = db.QueryRow(ctx, "INSERT INTO jobs(oid,kind,payload,state) VALUES($1,$2,$3,'running') RETURNING id", id, j.Kind, j.Input).Scan(&j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = cfg.submitPreview(&j, jpegData.Bytes(), "demo", "sheet"); err != nil || submissions != 1 {
		t.Fatal(err)
	}
	resumed := job{ID: j.ID, Oid: id, Kind: j.Kind, Input: j.Input, External: j.External}
	if _, err = cfg.edit(&resumed); err != nil || submissions != 1 || polls != 2 {
		t.Fatal("long ID resume must poll without resubmitting", err)
	}
	var logged string
	if db.QueryRow(ctx, "SELECT json_agg(a)::text FROM ai_calls a WHERE host='api.aiid.edu.kg'").Scan(&logged) != nil || !strings.Contains(logged, "/v1/responses/{id}") || strings.Contains(logged, strings.Repeat("A", 32)) {
		t.Fatal("unsafe or inaccurate endpoint log")
	}
	v := job{Oid: id, Kind: "video", Input: actionInput{AIProvider: "aiid"}}
	if err = db.QueryRow(ctx, "INSERT INTO jobs(oid,kind,payload,state) VALUES($1,$2,$3,'running') RETURNING id", id, v.Kind, v.Input).Scan(&v.ID); err != nil {
		t.Fatal(err)
	}
	dest := path("test.mp4")
	if err = cfg.intro(&v, dest); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dest); err != nil || info.Size() != 1024 {
		t.Fatal("video fetch")
	}
}

func TestValidResponseID(t *testing.T) {
	for _, id := range []string{"resp_" + strings.Repeat("x", 440), "resp_a+b/c==", "resp_regular", "legacy-id"} {
		if !validResponseID(id) {
			t.Error("valid response ID rejected")
		}
	}
	for _, id := range []string{"", "resp_../escape", "resp_/%2f", "resp_/?x=y", "resp_x#frag", "resp_x\n", "resp_x=bad", "resp_" + strings.Repeat("A", 4092)} {
		if validResponseID(id) {
			t.Error("unsafe response ID accepted")
		}
	}
}

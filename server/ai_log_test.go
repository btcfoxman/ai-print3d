package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayIDBeforeRedaction(t *testing.T) {
	id := "20260101080000123456789" + "abcd5678" + "testing1"
	response := func(s string) []byte {
		return []byte(`{"error":{"type":"new_api_error","message":"Check the request parameters and reference media. (request id: ` + s + `)"}}`)
	}
	code, msg, got := providerError(response(id), "secret", "")
	if code != "new_api_error" || msg != "Check the request parameters and reference media." || got != id {
		t.Fatal(code, msg, got)
	}
	for _, value := range []string{"sk-token", strings.Repeat("a", 40), "secret", id} {
		_, msg, got := providerError(response(value), value, "")
		if got != "" || strings.Contains(msg, value) {
			t.Fatal("sensitive request ID")
		}
	}
}

func TestAdminAICalls(t *testing.T) {
	checkoutDatabase(t)
	cookie, _ := loginFixture(t)
	var id int64
	if err := db.QueryRow(ctx, `INSERT INTO jobs(kind,payload,state,failure) VALUES('preview','{}','failed','图像接口 HTTP 400'),('preview','{}','failed','图像接口 HTTP 400') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-New-Api-Request-Id", "rid-32")
		w.WriteHeader(400)
		send(w, M{"error": M{"code": "bad_input", "param": "image", "message": "Unsupported file format test-credential https://example.org/?sig=hidden email@example.org prompt: portrait detail"}})
	}))
	defer mock.Close()
	req, _ := http.NewRequest("POST", mock.URL+"/images/edits?secret=value", strings.NewReader("secret payload"))
	req.Header.Set("Authorization", "Bearer test-credential")
	a := aiRecord{jobID: id, operation: "图像", model: "nano-banana-3", endpoint: "/images/edits"}
	err := a.run(mock.Client(), req, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || strings.Contains(err.Error(), "credential") {
		t.Fatal("unsafe or missing provider error")
	}
	h := routes()
	get := func(query, key string, want int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/admin/ai/logs?"+query, nil)
		if key == "buyer" {
			r.AddCookie(cookie)
		} else if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(query, w.Code)
		}
		return w.Body.String()
	}
	for _, key := range []string{"", "buyer", "wrong"} {
		get("", key, 403)
	}
	admin := env("ADMIN_TOKEN")
	get("job=bad", admin, 400)
	data := get(fmt.Sprintf("job=%d&failed=1&q=RID-32", id), admin, 200)
	for _, s := range []string{"Unsupported file format", "bad_input", "参数 image", "rid-32", "nano-banana-3", `"total":1`, `"http_status":400`} {
		if !strings.Contains(data, s) {
			t.Fatal("missing field", s)
		}
	}
	for _, s := range []string{"credential", "example.org", "portrait detail", "hidden", "secret", "payload", "email@"} {
		if strings.Contains(data, s) {
			t.Fatal("leaked", s)
		}
	}
	if s := get("q=400", admin, 200); !strings.Contains(s, `"total":2`) || !strings.Contains(s, `"legacy":true`) {
		t.Fatal("missing historical failure")
	}
	if _, e := db.Exec(ctx, "UPDATE ai_calls SET started=now()-interval '31 days'"); e != nil {
		t.Fatal(e)
	}
	if s := get("q=rid-32", admin, 200); !strings.Contains(s, `"total":0`) {
		t.Fatal("expired log")
	}
}

func TestAIFailureModes(t *testing.T) {
	checkoutDatabase(t)
	for _, tc := range []struct {
		code        int
		raw, expect string
		terminal    bool
	}{
		{502, "<html>secret</html>", "未提供", false},
		{400, strings.Repeat("x", 65537), "过大", false},
		{200, `{"status":"failed","error":{"message":"invalid image"}}`, "invalid image", true},
		{200, `{"error":false,"status":"completed"}`, "", false},
		{200, `{"status":"completed"}`, "", false},
		{200, "{", "格式错误", false},
	} {
		req, _ := http.NewRequest("GET", "https://example.com", nil)
		client := &http.Client{Transport: checkoutTransport(func(*http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.WriteHeader(tc.code)
			w.WriteString(tc.raw)
			return w.Result(), nil
		})}
		err := (aiRecord{operation: "建模进度"}).run(client, req, func(b []byte) error {
			if !json.Valid(b) {
				return errors.New("格式错误")
			}
			return nil
		})
		if errors.Is(err, errTaskFailed) != tc.terminal || (err == nil) != (tc.expect == "") || err != nil && !strings.Contains(err.Error(), tc.expect) {
			t.Fatal(tc.code, err)
		}
	}
}

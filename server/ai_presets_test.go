package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAISettingsAndJobHistory(t *testing.T) {
	checkoutDatabase(t)
	h := routes()
	call := func(path string, body any, authorized bool, status int) string {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/admin/ai/"+path, bytes.NewReader(raw))
		if authorized {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: status %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("presets", nil, false, 403)
	call("presets", M{}, false, 403)
	call("jobs", nil, false, 403)
	call("jobs?id=bad", nil, true, 400)
	call("presets", M{"kind": "model", "reset": true}, true, 400)
	for k, p := range defaultPresets {
		if !p.valid(k) {
			t.Fatal(k)
		}
	}
	p := defaultPresets["preview"]
	for _, bad := range []string{"{{private}}", "https://example.org/private", "Bearer secret", ""} {
		p.Prompt = bad
		call("presets", M{"kind": "preview", "preset": p}, true, 400)
	}
	p.Prompt = "Look {{style}} {{composition}}"
	example := call("presets", M{"kind": "preview", "preset": p, "preview": true, "people": 4, "style": "chibi", "individual": true}, true, 200)
	if !strings.Contains(example, "Look chibi Show exactly 4") || !strings.Contains(example, "Each panel") || strings.Contains(call("presets", nil, true, 200), "Look {{style}}") {
		t.Fatal("preview must render without saving")
	}
	p.System = "Studio light"
	p.Resolution = "2k"
	call("presets", M{"kind": "preview", "preset": p}, true, 200)
	j := job{Oid: token(14), Kind: "preview", Input: actionInput{Style: "chibi", People: 2, Photos: []string{"private.jpg"}, Token: "private-token"}}
	if _, err := db.Exec(ctx, `INSERT INTO orders(id,owner_hash,region,currency,price) VALUES($1,'test','cn','cny',11900)`, j.Oid); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO jobs(oid,kind,state,payload) VALUES($1,'preview','running',$2) RETURNING id`, j.Oid, j.Input).Scan(&j.ID); err != nil {
		t.Fatal(err)
	}
	c := modelConfig{Image: "test-image", Text: "test-text", key: "private-api-key"}
	if err := c.prepare(&j); err != nil {
		t.Fatal(err)
	}
	call("presets", M{"kind": "preview", "reset": true}, true, 200)
	c = modelConfig{Image: "other"}
	if err := c.prepare(&j); err != nil {
		t.Fatal(err)
	}
	step := c.step("preview", j.Input)
	if c.Image != "test-image" || !strings.Contains(step.instruction(), "Studio light\nLook chibi Show exactly 2") || step.Resolution != "2k" || step.Ratio != "1:1" {
		t.Fatal("lost original task settings")
	}
	if _, err := db.Exec(ctx, "INSERT INTO jobs(kind,payload,state) SELECT 'mono','{}','done' FROM generate_series(1,60)"); err != nil {
		t.Fatal(err)
	}
	if list := call("jobs?kind=preview&state=running&q=test-image", nil, true, 200); !strings.Contains(list, `"total":1`) || strings.Contains(list, "Studio light") {
		t.Fatal("unfiltered job list or prompt leakage", list)
	}
	detail := call(fmt.Sprintf("jobs?id=%d", j.ID), nil, true, 200)
	if !strings.Contains(detail, "Studio light") || strings.Contains(detail, "private") {
		t.Fatal("invalid detail", detail)
	}
	if d := call("presets", nil, true, 200); strings.Contains(d, "Studio light") {
		t.Fatal("reset failed")
	}
}

func TestPresetChatRoles(t *testing.T) {
	temp := 0.3
	p := aiPreset{System: "Review", Prompt: "Inspect", Temperature: &temp}
	body := p.chat("model", p.Prompt)
	messages := body["messages"].([]M)
	if messages[0]["role"] != "system" || messages[1]["content"] != "Inspect" || body["temperature"] != temp {
		t.Fatal("bad chat request")
	}
}

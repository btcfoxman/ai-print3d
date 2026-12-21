package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestImageReasonIsReadOnly(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("IAPI_BASE_URL", iapiBase)
	c, err := models()
	if err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `INSERT INTO jobs(kind,payload,state,external_id,failure) VALUES('mono','{}','failed','resp_example','The task failed.') RETURNING id`).Scan(&c.jobID); err != nil {
		t.Fatal(err)
	}
	old := aiClient
	defer func() { aiClient = old }()
	polls, queries := 0, 0
	source := "task_example"
	reason := "Content blocked. Revise the prompt or reference media. private-diagnostic"
	status := "FAILURE"
	direct := false
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Host != "iapi.si" || r.Header.Get("Authorization") != "Bearer mock" || r.Body != nil {
			t.Fatal("unexpected image submission or target")
		}
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/v1/responses/resp_example":
			polls++
			message := "The task failed."
			if direct {
				message = reason
			}
			send(w, M{"status": "failed", "error": M{"code": "server_error", "message": message}})
		case "/v1/tasks/task_example":
			queries++
			send(w, M{"task_id": source, "status": status, "fail_reason": reason})
		default:
			t.Fatal("unexpected request")
		}
		return w.Result(), nil
	})}
	_, err = c.waitPreview("resp_example", "白模")
	if !errors.Is(err, errTaskFailed) || !errors.Is(err, errContentBlocked) || queries != 1 || polls != 1 {
		t.Fatal(err, polls, queries)
	}
	direct = true
	if _, err = c.waitPreview("resp_example", "白模"); !errors.Is(err, errContentBlocked) || queries != 1 || polls != 2 {
		t.Fatal("explicit block must stop immediately", err)
	}
	h := routes()
	check := func(token string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/admin/ai/jobs/"+strconv.FormatInt(c.jobID, 10)+"/reason", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		var response struct{ Blocked bool }
		if w.Code != want || strings.Contains(w.Body.String(), "private-diagnostic") || want == 200 && (json.Unmarshal(w.Body.Bytes(), &response) != nil || !response.Blocked) {
			t.Fatal("reason endpoint", w.Code)
		}
	}
	check("invalid", 403)
	check(env("ADMIN_TOKEN"), 200)
	if queries != 2 {
		t.Fatal("unexpected diagnosis count", queries)
	}
	source = "task_other"
	if !errors.Is(c.checkTaskReason("resp_example"), errNoReason) {
		t.Fatal("accepted another job")
	}
	source = "task_example"
	status = "SUCCESS"
	if !errors.Is(c.checkTaskReason("resp_example"), errNoReason) {
		t.Fatal("accepted successful job")
	}
	status = "FAILURE"
	direct = false
	reason = "provider unavailable private-diagnostic"
	if _, err = c.waitPreview("resp_example", "白模"); !errors.Is(err, errTaskFailed) || errors.Is(err, errContentBlocked) || !strings.Contains(err.Error(), "The task failed.") {
		t.Fatal("misclassified unknown failure", err)
	}
	before := queries
	c.base = "https://custom.example.org/v1"
	if !errors.Is(c.checkTaskReason("resp_example"), errNoReason) || queries != before {
		t.Fatal("unrelated provider")
	}
	var logs string
	if err = db.QueryRow(ctx, "SELECT json_agg(a)::text FROM ai_calls a WHERE job_id=$1", c.jobID).Scan(&logs); err != nil || !strings.Contains(logs, "content_blocked") || !strings.Contains(logs, "/tasks/{id}") {
		t.Fatal("diagnosis missing", err)
	}
	for _, s := range []string{"private-diagnostic", "resp_example", "task_example", "Bearer mock"} {
		if strings.Contains(logs, s) {
			t.Fatal("unsafe task metadata")
		}
	}
}

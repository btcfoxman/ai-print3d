package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const reasonOperation = "任务原因"

var errContentBlocked = errors.New("content_blocked · 上游内容审核未通过，请检查提示词或参考图")
var errNoReason = errors.New("未获取到可确认的失败原因")

func isContentBlock(code, message string) bool {
	switch strings.ToLower(code) {
	case "content_blocked", "moderation_blocked", "content_policy_violation", "content_filter":
		return true
	}
	s := strings.ToLower(strings.TrimSpace(message))
	return s == "content blocked" || strings.HasPrefix(s, "content blocked.") || strings.HasPrefix(s, "content blocked by moderation")
}

// IAPI exposes a sanitized Responses error and a separate owner-scoped
// task status. Only accept a known category from the matching failed task.
func (c modelConfig) checkTaskReason(response string) error {
	if (c.base != "https://iapi.si/v1" && c.base != "https://api.iapi.si/v1") || c.key == "" || !strings.HasPrefix(response, "resp_") || !taskID.MatchString(response) || len(response) <= 5 {
		return errNoReason
	}
	id := "task_" + strings.TrimPrefix(response, "resp_")
	timeout, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(timeout, http.MethodGet, c.base+"/tasks/"+id, nil)
	if err != nil {
		return errNoReason
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	a := aiRecord{operation: reasonOperation, jobID: c.jobID, model: c.Image, endpoint: "/tasks/{id}"}
	return a.run(aiClient, req, func(raw []byte) error {
		var result struct {
			ID     string `json:"task_id"`
			Status string
			Reason string `json:"fail_reason"`
		}
		if json.Unmarshal(raw, &result) != nil || result.ID != id || !strings.EqualFold(result.Status, "failure") {
			return errNoReason
		}
		if isContentBlock("", result.Reason) {
			return errContentBlocked
		}
		return errNoReason
	})
}

// Historical jobs can be diagnosed by the operator without retrying or
// disclosing the upstream response ID to the browser.
func adminTaskReason(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	jobID, e := strconv.ParseInt(r.PathValue("job"), 10, 64)
	if e != nil || jobID <= 0 {
		fail(w, 400, "Invalid job")
		return
	}
	var provider string
	if db.QueryRow(r.Context(), `SELECT coalesce(payload->>'ai_provider','iapi') FROM jobs WHERE id=$1`, jobID).Scan(&provider) != nil {
		fail(w, 404, "No matching task")
		return
	}
	c, e := modelsFor(provider)
	if e != nil {
		fail(w, 503, "Model unavailable")
		return
	}
	base, _ := url.Parse(c.base)
	var response string
	if db.QueryRow(r.Context(), `SELECT j.external_id FROM jobs j WHERE j.id=$1 AND j.kind IN ('preview','mono','model_grid')
   AND j.state='failed' AND j.external_id<>'' AND EXISTS (
     SELECT FROM ai_calls a WHERE a.job_id=j.id AND a.host=$2 AND a.model=$3
     AND a.operation IN ('白模进度','图像进度') AND a.failure LIKE '%The task failed.%')`, jobID, base.Hostname(), c.Image).Scan(&response) != nil {
		fail(w, 404, "No matching task")
		return
	}
	c.jobID = jobID
	err := c.checkTaskReason(response)
	if errors.Is(err, errContentBlocked) {
		send(w, M{"blocked": true, "message": errContentBlocked.Error()})
		return
	}
	send(w, M{"blocked": false, "message": errNoReason.Error() + "，请按请求 ID 核对上游记录"})
}

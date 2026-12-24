package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Call logs never persist request/response bodies, authorization headers,
// photo URLs or prompts. The operation, endpoint template and options are supplied by
// the caller, never copied from a URL containing a task ID or query string.
type aiRecord struct {
	meter                               callMeter
	duration                            int
	jobID                               int64
	system, prompt                      string // Only used to remove provider echoes.
	operation, model, endpoint, options string
}

var (
	errTaskFailed = errors.New("上游任务失败")
	// IAPI appends a UTC timestamp and two eight-character IDs to the message.
	// Extract that exact shape before generic token redaction.
	gatewayIDSuffix = regexp.MustCompile(`\s*\(request id: ([0-9]{23}[a-zA-Z0-9]{16})\)\s*$`)
	safeRef         = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,100}$`)
	privateRef      = regexp.MustCompile(`(?i)^(sk-|bearer|https?:|data:|eyJ)`)
	sensitiveBody   = regexp.MustCompile(`(?i)(?:authorization|api[_ -]?key|access[_ -]?token|password|secret|signature|prompt|messages|input|cookie|image_url|b64_json|base64|请求体|提示词|密钥)["']?\s*[:=]|\bdata:(?:image|video)/|<html|<!doctype|<script`)
	redactions      = regexp.MustCompile(`(?i)https?://\S+|bearer\s+\S+|\bsk-[\w-]+|[\w.+-]+@[\w.-]+|[a-z0-9/_+=-]{35,}|\+?\d[\d -]{9,}\d`)
)

func ref(s, secret string) string {
	if !safeRef.MatchString(s) || privateRef.MatchString(s) || (secret != "" && strings.Contains(s, secret)) {
		return ""
	}
	return s
}
func cleanMessage(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "[已隐藏]")
	}
	s = strings.Join(strings.Fields(strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")), " ")
	if loc := sensitiveBody.FindStringIndex(s); loc != nil {
		s = s[:loc[0]] + "[敏感内容已隐藏]"
	}
	s = redactions.ReplaceAllString(s, "[已隐藏]")
	if r := []rune(s); len(r) > 360 {
		s = string(r[:360]) + "…"
	}
	return s
}
func providerError(raw []byte, secret, prompt string) (code, message, requestID string) {
	var v M
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	requestID = ref(field(v, "request_id"), secret)
	item := v
	if nested, ok := v["error"].(map[string]any); ok {
		item = nested
	}
	if requestID == "" {
		requestID = ref(field(item, "request_id"), secret)
	}
	for _, k := range []string{"code", "type"} {
		switch x := item[k].(type) {
		case string:
			code = ref(x, secret)
		case float64:
			code = strconv.FormatFloat(x, 'f', -1, 64)
		}
		if code != "" {
			break
		}
	}
	for _, k := range []string{"message", "msg", "detail", "error_description", "error"} {
		if s, ok := item[k].(string); ok && s != "" {
			message = s
			break
		}
	}
	if items, ok := item["detail"].([]any); ok && len(items) > 0 {
		if d, ok := items[0].(map[string]any); ok {
			message = field(d, "msg")
		}
	}
	if match := gatewayIDSuffix.FindStringSubmatch(message); match != nil {
		if requestID == "" {
			requestID = ref(match[1], secret)
		}
		message = strings.TrimSuffix(message, match[0])
	}
	if prompt != "" {
		message = strings.ReplaceAll(message, prompt, "[已隐藏]")
	}
	message = cleanMessage(message, secret)
	if p := ref(field(item, "param"), secret); p != "" {
		message = "参数 " + p + " · " + message
	}
	return
}

func (a aiRecord) save(start time.Time, host, method string, status int, requestID, code, secret string, err error) {
	if db == nil {
		return
	}
	failure := ""
	if err != nil {
		failure = cleanMessage(err.Error(), secret)
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var id int64
	e := db.QueryRow(c, `INSERT INTO ai_calls(job_id,started,operation,model,host,method,endpoint,options,http_status,elapsed_ms,request_id,error_code,failure)
  VALUES(nullif($1::bigint,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`,
		a.jobID, start, a.operation, ref(a.model, secret), host, method, a.endpoint, a.options, status, time.Since(start).Milliseconds(), requestID, code, failure).Scan(&id)
	if e == nil {
		a.account(c, id, host, method, err == nil)
	}
	if e != nil {
		log.Printf("AI call log unavailable for job %d", a.jobID)
	}
}

func (a aiRecord) run(client *http.Client, req *http.Request, decode func([]byte) error) (err error) {
	start := time.Now()
	var requestID, code string
	status := 0
	defer func() {
		if temporaryAI(a.operation, req.Method, status, err) {
			err = temporaryCall{err}
		}
	}()
	secret := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	defer func() { a.save(start, req.URL.Hostname(), req.Method, status, requestID, code, secret, err) }()
	res, e := client.Do(req)
	if e != nil {
		return errors.New(a.operation + "接口连接失败或超时")
	}
	defer res.Body.Close()
	status = res.StatusCode
	for _, name := range []string{"X-Oneapi-Request-Id", "X-New-Api-Request-Id", "X-Request-ID", "Request-Id", "CF-Ray"} {
		if requestID = ref(res.Header.Get(name), secret); requestID != "" {
			break
		}
	}
	limit := int64(2 << 20)
	imageOperation := a.operation == "图像" || a.operation == "白模"
	if imageOperation {
		limit = 32 << 20
	}
	if a.operation == reasonOperation {
		limit = 64 << 10
	}
	if a.operation == "视频下载" {
		limit = 64 << 20
	}
	failed := status < 200 || status >= 300
	if failed {
		limit = 64 << 10
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil {
		return errors.New(a.operation + "响应读取失败")
	}
	if int64(len(raw)) > limit {
		if failed {
			return fmt.Errorf("%s接口 HTTP %d，错误响应过大", a.operation, status)
		}
		return errors.New(a.operation + "响应过大")
	}
	a.observe(raw, res, req.URL)
	if a.operation == reasonOperation {
		// The task API can include internal details. Do not log arbitrary
		// failure text, even for errors returned by the gateway itself.
		if failed {
			return fmt.Errorf("任务原因查询 HTTP %d", status)
		}
		err = decode(raw)
		if errors.Is(err, errContentBlocked) {
			code = "content_blocked"
		}
		return err
	}
	terminal := false
	var envelope struct {
		Error  json.RawMessage
		Status string
	}
	if !failed && a.operation != "视频下载" && (!imageOperation || len(raw) < 65536) {
		if json.Unmarshal(raw, &envelope) == nil {
			terminal = envelope.Status == "expired" || envelope.Status == "failed" || envelope.Status == "cancelled" || envelope.Status == "canceled" || envelope.Status == "error"
			switch string(envelope.Error) {
			case "", "null", "{}", `""`, "false", "0":
				failed = terminal
			default:
				failed = true
			}
		}
	}
	if failed {
		var msg, id string
		code, msg, id = providerError(raw, secret, a.prompt)
		if a.system != "" {
			msg = strings.ReplaceAll(msg, a.system, "[已隐藏]")
		}
		if id != "" {
			requestID = id
		}
		if (imageOperation || a.operation == "白模进度" || a.operation == "图像进度") && isContentBlock(code, msg) {
			code = "content_blocked"
			if terminal {
				return fmt.Errorf("%s接口 HTTP %d · %w · %w", a.operation, status, errTaskFailed, errContentBlocked)
			}
			return fmt.Errorf("%s接口 HTTP %d · %w", a.operation, status, errContentBlocked)
		}
		if msg == "" {
			msg = "上游未提供可显示的错误说明"
			if status == 502 && imageOperation {
				msg = "网关未返回有效的生图响应，暂时无法确认是否受理。请先核对任务记录，避免重复提交"
				if code == "" {
					code = "bad_gateway"
				}
			}
		}
		if code != "" {
			msg = code + " · " + msg
		}
		if terminal {
			return fmt.Errorf("%s接口 HTTP %d · %w · %s", a.operation, status, errTaskFailed, msg)
		}
		return fmt.Errorf("%s接口 HTTP %d · %s", a.operation, status, msg)
	}
	return decode(raw)
}

func adminAILogs(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	page, _ := strconv.Atoi(q.Get("page"))
	jobID, parseErr := strconv.ParseInt(q.Get("job"), 10, 64)
	if (q.Get("job") != "" && parseErr != nil) || jobID < 0 || len(search) > 128 || page < 0 || page > 1000000 {
		fail(w, 400, "Invalid filter")
		return
	}
	var data json.RawMessage
	e := db.QueryRow(r.Context(), `WITH records AS (
 SELECT a.id,a.job_id,j.oid,j.kind,a.started,a.operation,a.model,a.host,a.method,a.endpoint,a.options,a.http_status,a.elapsed_ms,a.request_id,a.error_code,a.failure,false AS legacy
 FROM ai_calls a LEFT JOIN jobs j ON j.id=a.job_id WHERE a.started>=now()-interval '30 days'
 UNION ALL
 SELECT -j.id,j.id,j.oid,j.kind,j.updated,'历史任务','','','','','',substring(j.failure FROM 'HTTP ([0-9]{3})')::integer,NULL,'','',j.failure,true
 FROM jobs j WHERE state='failed' AND j.failure ~ '接口 HTTP [0-9]{3}$' AND j.updated>=now()-interval '30 days'
 AND NOT EXISTS(SELECT FROM ai_calls a WHERE a.job_id=j.id)
 ), matched AS (
 SELECT * FROM records WHERE ($4::bigint=0 OR job_id=$4) AND (NOT $1::boolean OR failure<>'') AND
 ($2='' OR strpos(lower(concat_ws(' ',oid,job_id,operation,model,endpoint,request_id,error_code,http_status)), $2)>0)
 ) SELECT jsonb_build_object('total',(SELECT count(*) FROM matched),
 'records',coalesce((SELECT jsonb_agg(t ORDER BY started DESC,id DESC) FROM (SELECT * FROM matched ORDER BY started DESC,id DESC LIMIT 25 OFFSET $3)t),'[]'))`,
		q.Get("failed") == "1", search, page*25, jobID).Scan(&data)
	if e != nil {
		fail(w, 503, "Logs unavailable")
		return
	}
	send(w, data)
}

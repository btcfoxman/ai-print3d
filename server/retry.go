package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var retryDelays = [...]time.Duration{time.Minute, 3 * time.Minute, 10 * time.Minute}

// Preserve the original error and structured failure markers in logs. Only
// classify retryable transport failures where repeating the request is safe.
type temporaryCall struct{ error }

func (e temporaryCall) Unwrap() error { return e.error }

func temporaryAI(operation, method string, status int, err error) bool {
	if err == nil || errors.Is(err, errContentBlocked) {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, v := range []string{"content_block", "content block", "moderation", "content_filter", "content_policy", "审核", "违规", "invalid", "bad_request", "参数错误", "unauthorized", "insufficient", "quota", "余额", "密钥", "无效", "不支持", "不合法", "safety", "policy violation"} {
		if strings.Contains(msg, v) {
			return false
		}
	}
	if status >= 400 && status < 500 && status != 429 && status != 408 {
		return false
	}
	// An explicit terminal upstream failure cannot leave a duplicate task.
	if errors.Is(err, errTaskFailed) {
		return true
	}
	if status == 429 || strings.Contains(msg, "维护中") || strings.Contains(msg, "under maintenance") {
		return true
	}
	// A timed-out generation POST may already have been accepted and billed.
	// Only repeat reads and the text preparation step automatically.
	return (method == http.MethodGet || operation == "文本" || operation == "建模进度") &&
		(status == 0 || status >= 500 || status == 408 || strings.Contains(msg, "响应读取失败"))
}

func (j *job) recordFailure(err error) {
	if j.Failure == "" {
		j.Failure = "生成失败，请检查素材和服务状态"
	}
	var transient temporaryCall
	j.retryable = errors.As(err, &transient) && !errors.Is(err, errContentBlocked)
	j.terminal = j.terminal || errors.Is(err, errTaskFailed)
	// Validation errors concern a completed output. A deliberate manual
	// regeneration must not download that same invalid file again.
	if errors.Is(err, errCount) || errors.Is(err, errAngle) {
		j.terminal = true
	}
	if j.External != "" && !j.terminal {
		switch err.Error() {
		case "等待图像任务超时，请先核对上游任务状态", "建模查询超时，保留任务编号", "视频任务等待超时",
			"无法下载生成结果", "生成结果下载失败", "GLB 文件不完整", "片头下载不完整", "保存生成结果失败":
			j.retryable = true
		}
	}
}

// Keep the logical job, provider and original inputs. A known live task is
// polled again. Only a terminal failure may discard its provider checkpoint.
func (j *job) deferRetry(tx pgx.Tx) (bool, error) {
	if !j.retryable || j.Retries >= len(retryDelays) {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE jobs q SET state='queued',retry_count=retry_count+1,
   retry_at=now()+$3::integer*interval '1 second',failure=$4,updated=now(),
   model_ready=model_ready AND NOT $5,external_id=CASE WHEN $5 THEN '' ELSE external_id END,payload=payload-'terminal'
   WHERE id=$1 AND retry_count=$2 AND retry_of IS NULL AND state='running'
   AND (NOT $6 OR updated<now()-interval '30 minutes')
   AND `+retryEligible,
		j.ID, j.Retries, int(retryDelays[j.Retries].Seconds()), j.Failure, j.terminal, j.stale)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, event(tx, j.Oid, j.Kind+"_retry_scheduled")
}

// Bound recovery after worker crashes too. Without a checkpoint there is no
// safe way to decide whether the interrupted submission was accepted.
func recoverStaleJobs() {
	rows, err := db.Query(ctx, `SELECT id,oid,kind,external_id,retry_count,payload FROM jobs
   WHERE state='running' AND updated<now()-interval '30 minutes'
     AND kind IN ('preview','mono','model_grid','model','video') ORDER BY id LIMIT 100`)
	if err != nil {
		return
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (job, error) {
		var j job
		err := row.Scan(&j.ID, &j.Oid, &j.Kind, &j.External, &j.Retries, &j.Input)
		return j, err
	})
	if err != nil {
		return
	}
	for _, j := range list {
		j.stale = true
		j.retryable = j.External != ""
		j.Failure = "任务执行超时，请核对上游受理状态"
		j.complete("", false)
	}
}

// The order list uses the same eligibility and checkpoint rules as the materials dialog.
func retryLatestModel(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var id int64
	if db.QueryRow(r.Context(), `SELECT j.id FROM manual_job_retries j JOIN orders o ON j.oid=o.id WHERE o.id=$1 AND o.stage='model_failed' AND j.kind IN ('model_grid','model') ORDER BY j.id DESC LIMIT 1`, r.PathValue("id")).Scan(&id) != nil {
		fail(w, 409, "没有可恢复的建模任务，请刷新物料")
		return
	}
	r.SetPathValue("job", strconv.FormatInt(id, 10))
	retryJob(w, r)
}

// Manual retries are single attempts with a new audit record. They never
// accept user-supplied photos, model settings, directions or provider IDs.
func retryJob(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	oid := r.PathValue("id")
	id, err := strconv.ParseInt(r.PathValue("job"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "任务编号无效")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "服务暂时不可用")
		return
	}
	defer tx.Rollback(ctx)
	var people int
	if tx.QueryRow(ctx, "SELECT people FROM orders WHERE id=$1 FOR UPDATE", oid).Scan(&people) != nil {
		fail(w, 404, "订单不存在")
		return
	}
	var kind string
	var in actionInput
	var resume bool
	if tx.QueryRow(ctx, `SELECT j.kind,j.payload,r.resume FROM jobs j JOIN manual_job_retries r ON r.id=j.id
     WHERE j.oid=$1 AND j.id=$2`, oid, id).Scan(&kind, &in, &resume) != nil {
		fail(w, 409, "任务已更新、已有后续任务或当前订单不能重试，请刷新物料")
		return
	}
	next := ""
	switch kind {
	case "preview", "video":
		mediaKind := "photo"
		valid := validPortraitCount(people, len(in.Photos)) && (in.Style == "chibi" || in.Style == "clay") && validText(in.Engraving)
		if kind == "video" {
			mediaKind = "memory"
			valid = len(in.Photos) >= 5 && len(in.Photos) <= 15
		} else {
			next = "drawing"
		}
		var available bool
		if !valid || tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM unnest($2::text[]) p WHERE NOT EXISTS(
      SELECT FROM media WHERE oid=$1 AND kind=$3 AND key=p))`, oid, in.Photos, mediaKind).Scan(&available) != nil || !available {
			fail(w, 409, "原素材不完整，请重新核对")
			return
		}
	case "model_grid", "model":
		next = "modeling"
	}
	var newID int64
	err = tx.QueryRow(ctx, `INSERT INTO jobs(oid,kind,payload,external_id,retry_of,model_ready,ai_plan)
  SELECT oid,kind,payload-'terminal',CASE WHEN $3 THEN external_id ELSE '' END,id,model_ready AND $3,ai_plan
  FROM jobs WHERE id=$1 AND oid=$2 AND state='failed' RETURNING id`, id, oid, resume).Scan(&newID)
	if err == nil && next != "" {
		_, err = tx.Exec(ctx, "UPDATE orders SET stage=$2,updated=now() WHERE id=$1", oid, next)
	}
	if err != nil || event(tx, oid, kind+"_manual_retry") != nil || tx.Commit(ctx) != nil {
		fail(w, 409, "无法创建重试任务，请刷新后核对")
		return
	}
	signal(oid)
	send(w, M{"id": newID, "resume": resume})
}

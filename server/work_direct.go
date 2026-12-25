package main

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The browser chooses a random retry ID, never a bucket, object key or S3C session.
type workRequest struct {
	Upload, Ext string
	Revision    *int64
	Size        int64
	Part        int
	Tags        []string
}

func directWorkUpload(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	id, step, op := r.PathValue("id"), r.PathValue("step"), r.PathValue("op")
	var b workRequest
	if !input(w, r, &b) {
		return
	}
	if !uploadID.MatchString(b.Upload) || b.Revision == nil || *b.Revision < 0 || !validWorkType(step, b.Ext) || b.Size < 1 || b.Size > maxGLBSize {
		fail(w, 400, "请检查文件类型、大小和生产版本")
		return
	}
	rev := *b.Revision
	if op == "abort" {
		// A lost complete response must never cancel an already published output.
		_, err := db.Exec(r.Context(), `UPDATE work_uploads SET state='cancelled',updated=now()
          WHERE id=$1 AND oid=$2 AND step=$3 AND revision=$4 AND state='pending'`, b.Upload, id, step, rev)
		if err != nil {
			unavailable(w, err)
			return
		}
		send(w, M{"ok": true})
		return
	}
	parts := orderedParts(b.Tags)
	count := int((b.Size + nodePartSize - 1) / nodePartSize)
	if !(op == "part" && b.Part >= 1 && b.Part <= count && len(b.Tags) == 0 ||
		op == "complete" && b.Part == 0 && len(parts) == count) {
		fail(w, 400, "分片数量、编号或回执无效")
		return
	}
	if !spaceStorageReady() {
		fail(w, 503, "请先配置 S3C 存储")
		return
	}
	if op == "part" && b.Part == 1 {
		if err := beginWork(id, step, b); err != nil {
			fail(w, 409, err.Error())
			return
		}
	}
	var u nodeUpload
	var source, state string
	var committed bool
	err := db.QueryRow(r.Context(), `UPDATE work_uploads SET updated=now()
        WHERE id=$1 AND oid=$2 AND step=$3 AND revision=$4 AND size=$5 AND state IN ('pending','done')
        RETURNING key,bucket,object_key,session,size,source,state,committed`,
		b.Upload, id, step, rev, b.Size).Scan(&u.key, &u.bucket, &u.name, &u.session, &u.size, &source, &state, &committed)
	if err != nil || !strings.HasSuffix(u.key, "."+b.Ext) || u.bucket != env("S3_CENTER_BUCKET") {
		fail(w, 409, "上传会话已失效，请刷新后重试")
		return
	}
	receipt := M{"key": u.key, "offset": u.size, "storage": "s3"}
	if state == "done" {
		if op == "complete" {
			send(w, receipt)
		} else {
			fail(w, 409, "文件已登记，请刷新订单步骤")
		}
		return
	}
	if u.session == "" {
		if op != "part" || b.Part != 1 {
			fail(w, 409, "请先初始化上传")
			return
		}
		u.session, err = u.reserve()
		if err != nil {
			unavailable(w, err)
			return
		}
		tag, err := db.Exec(ctx, `UPDATE work_uploads SET session=$2 WHERE id=$1 AND state='pending' AND session IN ('',$2)`, b.Upload, u.session)
		if err != nil || tag.RowsAffected() != 1 {
			unavailable(w, storageErr)
			return
		}
	}
	if op == "part" {
		if committed {
			fail(w, 409, "分片已提交，请刷新订单步骤")
			return
		}
		ticket, err := u.partGrant(b.Part)
		if err != nil {
			unavailable(w, err)
			return
		}
		send(w, ticket)
		return
	}
	if !committed {
		if err := u.complete(parts); err != nil {
			unavailable(w, err)
			return
		}
		if _, err = db.Exec(ctx, "UPDATE work_uploads SET committed=true WHERE id=$1", b.Upload); err != nil {
			unavailable(w, err)
			return
		}
	}
	// No order lock during cloud calls, and no local copy. The same format
	// checks as the legacy path read only bounded ranges of the committed object.
	g, err := cloudGrant(u.bucket, u.name, 300)
	if err != nil || g.ObjectSize != u.size {
		unavailable(w, storageErr)
		return
	}
	f := &nodeRanges{request: g.Request, size: u.size, left: (16 << 20) + 4096}
	err = checkWorkFile(f, u.size, b.Ext)
	if f.failed {
		unavailable(w, storageErr)
		return
	}
	if err != nil {
		fail(w, 422, "文件格式不匹配或不完整，3MF 必须含切片指令")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		unavailable(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if tx.QueryRow(ctx, "SELECT state FROM work_uploads WHERE id=$1 FOR UPDATE", b.Upload).Scan(&state) != nil || state == "cancelled" {
		fail(w, 409, "上传已取消")
		return
	}
	if state == "done" {
		send(w, receipt)
		return
	}
	current, err := workSource(tx, id, step, rev, 0)
	if err != nil || current != source {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	if err = publishWork(tx, id, step, source, u.key, "s3", u.bucket, u.name, rev, 0); err == nil {
		_, err = tx.Exec(ctx, "UPDATE work_uploads SET state='done',updated=now() WHERE id=$1", b.Upload)
	}
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "登记未确认，请刷新订单步骤")
		return
	}
	signal(id)
	send(w, receipt)
}

func beginWork(id, step string, b workRequest) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return storageErr
	}
	defer tx.Rollback(ctx)
	source, err := workSource(tx, id, step, *b.Revision, 0)
	if err != nil {
		return err
	}
	key := token(20) + "." + b.Ext
	name := "ai-print3d/models/" + hash(id)[:32] + "/" + step + "-" + key
	_, err = tx.Exec(ctx, `INSERT INTO work_uploads(id,oid,step,revision,source,key,bucket,object_key,size)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(id) DO NOTHING`,
		b.Upload, id, step, *b.Revision, source, key, env("S3_CENTER_BUCKET"), name, b.Size)
	if err != nil || tx.Commit(ctx) != nil {
		return storageErr
	}
	return nil
}

func cleanWorkUploads() {
	if !spaceStorageReady() {
		return
	}
	// Atomically detach abandoned uploads before asking S3C to clean them.
	// A remote commit may have succeeded just before the browser went away.
	rows, err := db.Query(ctx, `WITH expired AS (
      DELETE FROM work_uploads WHERE id IN (SELECT id FROM work_uploads
        WHERE updated<now()-interval '24 hours' OR (state='cancelled' AND updated<now()-interval '2 minutes')
        ORDER BY updated LIMIT 16 FOR UPDATE SKIP LOCKED)
      RETURNING key,bucket,object_key,session,state,committed
    ), queued AS (
      INSERT INTO media_deletions(key,backend,bucket,object_key)
      SELECT key,'s3',bucket,object_key FROM expired WHERE state<>'done' ON CONFLICT DO NOTHING
    ) SELECT session FROM expired WHERE session<>'' AND NOT committed AND state<>'done'`)
	if err != nil {
		return
	}
	sessions, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, session := range sessions {
		_, _ = control("DELETE", "/v1/multipart/"+url.PathEscape(session)+"/abort", "", nil)
	}
}

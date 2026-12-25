package main

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

const nodePartSize = 8 << 20

type nodeUpload struct {
	key, bucket, name, session string
	size                       int64
}

func (u nodeUpload) reserve() (string, error) {
	g, err := control("POST", "/v1/multipart", hash(u.bucket+"/"+u.name), M{"bucket": u.bucket, "key": u.name, "size": u.size, "content_type": "application/octet-stream"})
	if err != nil || g.ID == "" || g.Size != u.size || g.Logical != u.bucket+"/"+u.name {
		return "", storageErr
	}
	return g.ID, nil
}

func (u nodeUpload) partGrant(part int) (M, error) {
	route := "/v1/multipart/" + url.PathEscape(u.session)
	g, err := control("POST", route+"/parts/presign", "", M{"part_number": part})
	if err != nil || !validGrant(g.Request, "PUT") {
		return nil, storageErr
	}
	return M{"url": g.Request.URL, "headers": g.Request.Headers, "method": "PUT", "expires_at": g.Request.Expires,
		"size": min(int64(nodePartSize), u.size-int64(part-1)*nodePartSize)}, nil
}

func (u nodeUpload) complete(parts []M) error {
	route := "/v1/multipart/" + url.PathEscape(u.session)
	g, err := control("POST", route+"/complete", "", M{"parts": parts})
	if err != nil || g.Status != "committed" || g.ID != u.session || g.Size != u.size || g.Logical != u.bucket+"/"+u.name {
		return storageErr
	}
	return nil
}

func orderedParts(tags []string) []M {
	parts := []M{}
	for i, tag := range tags {
		if len(tag) < 1 || len(tag) > 256 || strings.ContainsAny(tag, "\r\n") {
			return nil
		}
		parts = append(parts, M{"part_number": i + 1, "etag": tag})
	}
	return parts
}

// The node supplies sizes and ordered ETags, never object names or session IDs.
// Persist the destination before reserving quota so retries share one session.
func nodeTransfer(w http.ResponseWriter, r *http.Request, n int64, id, step, source string, rev int64) {
	var b struct {
		Revision, Size int64
		Part           int
		Tags           []string
	}
	if r.Method != "POST" {
		fail(w, 405, "POST")
		return
	}
	if !input(w, r, &b) {
		return
	}
	part := r.PathValue("op") == "part"
	count := int((b.Size + nodePartSize - 1) / nodePartSize)
	if b.Revision != rev || b.Size < 84 || b.Size > maxGLBSize || (part && (b.Part < 1 || b.Part > count)) || (!part && len(b.Tags) != count) {
		fail(w, 400, "分片信息无效")
		return
	}
	parts := orderedParts(b.Tags)
	if parts == nil {
		fail(w, 400, "无效 ETag")
		return
	}
	if part && b.Part == 1 {
		ext := ".stl"
		if step == "slice" {
			ext = ".3mf"
		}
		key := token(20) + ext
		name := "ai-print3d/models/" + hash(id)[:32] + "/" + step + "-" + key
		if _, err := db.Exec(ctx, `INSERT INTO node_uploads(task,key,bucket,object_key,size)
 SELECT id,$2,$3,$4,$5 FROM node_tasks WHERE id=$1 AND state='running' ON CONFLICT (task) DO NOTHING`, n, key, env("S3_CENTER_BUCKET"), name, b.Size); err != nil {
			unavailable(w, err)
			return
		}
	}
	var u nodeUpload
	if db.QueryRow(ctx, `SELECT key,bucket,object_key,session,size FROM node_uploads WHERE task=$1`, n).Scan(&u.key, &u.bucket, &u.name, &u.session, &u.size) != nil || u.size != b.Size || u.bucket != env("S3_CENTER_BUCKET") {
		fail(w, 409, "上传信息已变更")
		return
	}
	if u.session == "" {
		var err error
		u.session, err = u.reserve()
		if err != nil {
			unavailable(w, err)
			return
		}
		if _, err = db.Exec(ctx, "UPDATE node_uploads SET session=$2 WHERE task=$1", n, u.session); err != nil {
			unavailable(w, err)
			return
		}
	}
	if part {
		grant, err := u.partGrant(b.Part)
		if err != nil {
			unavailable(w, err)
			return
		}
		send(w, grant)
		return
	}
	if err := u.complete(parts); err != nil {
		unavailable(w, err)
		return
	}
	if err := checkNodeObject(u, step); err != nil {
		if err == storageErr {
			unavailable(w, err)
		} else {
			fail(w, 422, "成品格式不正确")
		}
		return
	}
	if !registerNodeOutput(u, n, id, step, source, rev) {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	signal(id)
	send(w, M{"key": u.key, "offset": u.size})
}

// Read only the binary STL header or ZIP directory. Never proxy the work file.
type nodeRanges struct {
	request    signedRequest
	size, left int64
	failed     bool
}

func (f *nodeRanges) ReadAt(p []byte, off int64) (int, error) {
	end := off + int64(len(p)) - 1
	if off < 0 || end >= f.size || int64(len(p)) > f.left {
		return 0, io.ErrUnexpectedEOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	f.left -= int64(len(p))
	req, err := http.NewRequest("GET", f.request.URL, nil)
	if err != nil {
		f.failed = true
		return 0, storageErr
	}
	for k, v := range f.request.Headers {
		req.Header[k] = v
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	res, err := slow.Do(req)
	if err != nil {
		f.failed = true
		return 0, storageErr
	}
	defer res.Body.Close()
	if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", off, end, f.size) {
		f.failed = true
		return 0, storageErr
	}
	n, err := io.ReadFull(res.Body, p)
	if err != nil {
		f.failed = true
	}
	return n, err
}
func checkNodeObject(u nodeUpload, step string) error {
	g, err := cloudGrant(u.bucket, u.name, 300)
	if err != nil || g.ObjectSize != u.size {
		return storageErr
	}
	f := &nodeRanges{request: g.Request, size: u.size, left: 2 << 20}
	if step == "refine" {
		var h [84]byte
		if _, err = f.ReadAt(h[:], 0); err != nil {
			return storageErr
		}
		faces := int64(binary.LittleEndian.Uint32(h[80:]))
		if faces > 0 && faces*50+84 == u.size {
			return nil
		}
	} else {
		z, e := zip.NewReader(f, u.size)
		if f.failed {
			return storageErr
		}
		if e == nil {
			for _, entry := range z.File {
				if strings.HasSuffix(strings.ToLower(entry.Name), ".gcode") && entry.UncompressedSize64 > 0 {
					return nil
				}
			}
		}
	}
	return io.ErrUnexpectedEOF
}

func registerNodeOutput(u nodeUpload, n int64, id, step, source string, rev int64) bool {
	tx, err := db.Begin(ctx)
	if err != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var stage, model string
	var snap workSnapshot
	if tx.QueryRow(ctx, `SELECT stage,model,snapshot FROM orders WHERE id=$1 AND work_rev=$2 FOR UPDATE`, id, rev).Scan(&stage, &model, &snap) != nil || !allowWork(step, stage, snap) {
		return false
	}
	var continuing bool
	if tx.QueryRow(ctx, `UPDATE node_tasks SET state='done',result=$2,updated=now() WHERE id=$1 AND state='running' AND revision=$3 AND source=$4 RETURNING continue_refine`, n, u.key, rev, source).Scan(&continuing) != nil {
		return false
	}
	field, next := "refined", "refine_review"
	if step == "slice" {
		field, next = "slice", "slice_review"
	}
	if step == "slice" || continuing {
		model = snap.Refined
	}
	if source != model || source == "" {
		return false
	}
	if _, err = tx.Exec(ctx, `INSERT INTO media(oid,key,kind,source_key,backend,bucket,object_key,evicted) VALUES($1,$2,$3,$4,'s3',$5,$6,true)`, id, u.key, step, source, u.bucket, u.name); err != nil || invalidateFrom(tx, id, step) != nil {
		return false
	}
	if _, err = tx.Exec(ctx, `UPDATE orders SET snapshot=coalesce(snapshot,'{}')||jsonb_build_object($2::text,$3::text),stage=$4,work_rev=work_rev+1,updated=now() WHERE id=$1`, id, field, u.key, next); err != nil {
		return false
	}
	_, err = tx.Exec(ctx, "DELETE FROM node_uploads WHERE task=$1", n)
	return err == nil && event(tx, id, step) == nil && tx.Commit(ctx) == nil
}

// Cancelled or failed sessions may have completed remotely while the acknowledgement was lost.
func cleanNodeUploads() {
	rows, err := db.Query(ctx, `SELECT u.task,u.key,u.bucket,u.object_key,u.session FROM node_uploads u JOIN node_tasks t ON t.id=u.task
 WHERE t.state IN ('failed','cancelled') AND t.updated<now()-interval '5 minutes' LIMIT 8`)
	if err != nil {
		return
	}
	type abandoned struct {
		Task                       int64
		Key, Bucket, Name, Session string
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[abandoned])
	if err != nil {
		return
	}
	for _, j := range jobs {
		if j.Session != "" {
			_, _ = control("DELETE", "/v1/multipart/"+url.PathEscape(j.Session)+"/abort", "", nil)
		}
		_, _ = db.Exec(ctx, `WITH expired AS (DELETE FROM node_uploads WHERE task=$1 RETURNING key,bucket,object_key)
 INSERT INTO media_deletions(key,backend,bucket,object_key) SELECT key,'s3',bucket,object_key FROM expired ON CONFLICT DO NOTHING`, j.Task)
	}
}

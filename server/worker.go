package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type job struct {
	ID                  int64
	Oid, Kind, External string
	Input               actionInput
	Credits             int
	Failure             string
	terminal            bool
	Retries             int
	retryable, stale    bool
	tiles               map[string]string
}

// A refund, a deleted space or approval of a different design may arrive
// during backoff. Recheck the order before claiming delayed or manual work.
const retryEligible = `EXISTS (SELECT FROM orders o WHERE o.id=q.oid
 AND o.stage NOT IN ('pending','expired','refunded','refund_review')
 AND CASE q.kind
  WHEN 'preview' THEN o.stage='drawing'
  WHEN 'mono' THEN o.preview=q.payload->>'Preview' OR o.stage IN ('preview','drawing')
  WHEN 'video' THEN EXISTS (SELECT FROM spaces s WHERE s.id=q.oid AND s.deleted_at IS NULL)
  ELSE o.stage='modeling' AND o.preview=q.payload->>'Preview'
 END)`

func schedule() {
	for {
		_, e := db.Exec(ctx, `DELETE FROM ai_calls WHERE started<now()-interval '30 days';
 DELETE FROM node_events WHERE received_at<now()-interval '30 days';
 DELETE FROM customer_sessions WHERE expires<=now();
 WITH expired AS (DELETE FROM media WHERE kind='ai_reference' AND created<now()-interval '16 minutes' RETURNING key,backend,bucket,object_key)
 INSERT INTO media_deletions(key,backend,bucket,object_key) SELECT key,backend,bucket,object_key FROM expired ON CONFLICT DO NOTHING;
 UPDATE orders SET stage='paused' WHERE stage IN ('paid','preview') AND updated<now()-interval '72 hours';
 UPDATE orders SET stage='refund_review' WHERE stage='paused' AND updated<now()-interval '7 days';
 UPDATE jobs q SET state='superseded',retry_at=NULL,updated=now()
 WHERE q.state='queued' AND (q.retry_count>0 OR q.retry_of IS NOT NULL) AND NOT `+retryEligible)
		if e != nil {
			log.Print("scheduler error")
		}
		expireWorkParts()
		recoverStaleJobs()
		recoverFailedNodeReports()
		cleanNodeUploads()
		cleanWorkUploads()
		reconcilePending()
		time.Sleep(time.Minute)
	}
}
func (j *job) claim(previews bool) error {
	return db.QueryRow(ctx, `UPDATE jobs SET state='running',retry_at=NULL,updated=now() WHERE id=(
 SELECT q.id FROM jobs q WHERE q.state='queued'
 AND (q.retry_at IS NULL OR q.retry_at<=now())
 AND ((q.retry_count=0 AND q.retry_of IS NULL) OR `+retryEligible+`)
 AND (q.kind IN ('preview','mono'))=$1
 AND (q.kind NOT IN ('model_grid','model') OR NOT EXISTS(
     SELECT FROM jobs w WHERE w.oid=q.oid AND w.kind='mono' AND w.state IN ('queued','running')
       AND w.payload->>'Preview'=q.payload->>'Preview'))
 AND (q.kind<>'model' OR NOT EXISTS(
     SELECT FROM media m JOIN jobs j ON j.result_key=m.key AND j.oid=m.oid WHERE m.oid=q.oid AND m.kind='mono' AND m.backend='pending_s3' AND j.payload->>'Preview'=q.payload->>'Preview'))
 AND (q.kind<>'model' OR NOT EXISTS(
     SELECT FROM media m WHERE m.oid=q.oid AND m.kind='model_view' AND m.backend='pending_s3' AND (q.payload->'build'->>'grid'=m.source_key OR q.payload->'views'->>m.view_side=m.key OR m.source_key IS NULL)))
 ORDER BY q.id FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING id,oid,kind,payload,external_id,retry_count`, previews).Scan(&j.ID, &j.Oid, &j.Kind, &j.Input, &j.External, &j.Retries)
}
func runner(previews bool) {
	for {
		var j job
		e := j.claim(previews)
		if e != nil {
			if e != pgx.ErrNoRows {
				log.Print("queue unavailable")
			}
			time.Sleep(2 * time.Second)
			continue
		}
		if j.Retries > 0 {
			signal(j.Oid)
		}
		result, e := j.process()
		if e == nil && j.Kind != "model_grid" && !storeMedia(j.Oid, j.Kind, result) {
			e = errors.New("保存生成结果失败")
			j.Failure = e.Error()
		}
		if e != nil {
			j.recordFailure(e)
			log.Printf("job %d %s failed", j.ID, j.Kind)
		}
		if !j.complete(result, e == nil) {
			log.Printf("job %d update failed", j.ID)
		}
	}
}
func (j *job) complete(key string, success bool) bool {
	tx, e := db.Begin(ctx)
	if e != nil {
		return false
	}
	defer tx.Rollback(ctx)
	if j.Kind == "video" {
		var active bool
		if tx.QueryRow(ctx, "SELECT deleted_at IS NULL FROM spaces WHERE id=$1 FOR UPDATE", j.Oid).Scan(&active) != nil || !active {
			return false
		}
	}
	if !success {
		deferred, err := j.deferRetry(tx)
		if err != nil {
			return false
		}
		if deferred {
			if tx.Commit(ctx) != nil {
				return false
			}
			signal(j.Oid)
			return true
		}
	}
	state := "failed"
	if success {
		state = "done"
	}
	cmd, e := tx.Exec(ctx, "UPDATE jobs SET state=$2,credits=$3,failure=$4,payload=CASE WHEN $6 THEN payload || '{\"terminal\":true}'::jsonb ELSE payload END,result_key=CASE WHEN kind IN ('preview','mono','model','model_grid','video') AND $2='done' THEN $5::text END,updated=now() WHERE id=$1 AND state='running' AND retry_count=$7 AND (NOT $8 OR updated<now()-interval '30 minutes')", j.ID, state, j.Credits, j.Failure, key, j.terminal, j.Retries, j.stale)
	if e != nil || cmd.RowsAffected() != 1 {
		return false
	}
	switch j.Kind {
	case "preview":
		if success {
			cmd, e = tx.Exec(ctx, "UPDATE orders SET stage='preview',preview=$2,style=$3,engraving=$4,photo=$5,draws=draws+1,updated=now() WHERE id=$1 AND stage='drawing'", j.Oid, key, j.Input.Style, j.Input.Engraving, j.Input.Photos[0])
			if e != nil || cmd.RowsAffected() != 1 {
				return false
			}
			_, e = tx.Exec(ctx, `INSERT INTO jobs(oid,kind,payload) VALUES($1,'mono',$2)`, j.Oid, actionInput{Preview: key, People: max(1, j.Input.People), AIProvider: j.Input.AIProvider})
		} else {
			_, e = tx.Exec(ctx, "UPDATE orders SET stage=case when preview<>'' then 'preview' else 'paid' end WHERE id=$1 AND stage='drawing'", j.Oid)
		}
	case "model_grid", "model":
		e = j.publishBuild(tx, key, success)
	case "video":
		if success {
			_, e = tx.Exec(ctx, "UPDATE spaces SET draft=$2 WHERE id=$1 AND deleted_at IS NULL", j.Oid, key)
		}
	}
	if e != nil || event(tx, j.Oid, j.Kind+"_"+state) != nil || tx.Commit(ctx) != nil {
		return false
	}
	signal(j.Oid)
	return true
}

type output struct {
	ID, Status string
	Credits    int `json:"result_credit_consumed"`
	Data       []struct{ Type, URL string }
}

var slow = &http.Client{Timeout: 180 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (j *job) legacyModelStatus() (o output, e error) {
	const endpoint = "api/3d/query"
	body := M{"model": "hy-3d-3.6", "id": j.External}
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "https://tokenhub.tencentmaas.com/v1/"+endpoint, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+env("TOKENHUB_KEY"))
	req.Header.Set("Content-Type", "application/json")
	label := "建模进度"
	a := aiRecord{jobID: j.ID, operation: label, model: "hy-3d-3.6", endpoint: "/" + endpoint}
	e = a.run(slow, req, func(raw []byte) error {
		if json.Unmarshal(raw, &o) != nil {
			return errors.New("建模响应格式错误")
		}
		return nil
	})
	if e != nil {
		j.Failure = e.Error()
	} else {
		j.Failure = ""
	}
	return
}
func download(source, key string) error {
	u, e := url.Parse(source)
	if e != nil || u.Scheme != "https" || (!strings.HasSuffix(u.Hostname(), ".myqcloud.com") && !strings.HasSuffix(u.Hostname(), ".tencentcos.cn")) {
		return errors.New("unexpected storage host")
	}
	resp, e := slow.Get(source)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("download failed")
	}
	f, e := os.Create(path(key))
	if e != nil {
		return e
	}
	n, e := io.Copy(f, io.LimitReader(resp.Body, 256<<20))
	f.Close()
	if e != nil || n < 84 || n >= 256<<20 {
		os.Remove(path(key))
		return errors.New("invalid model")
	}
	return nil
}
func (j *job) process() (string, error) {
	invalid := errors.New("generation failed")
	switch j.Kind {
	case "preview", "mono", "model_grid":
		c, e := modelsFor(j.Input.AIProvider)
		if e != nil {
			j.Failure = e.Error()
			return "", e
		}
		if e = c.prepare(j); e != nil {
			j.Failure = e.Error()
			return "", e
		}
		key, e := c.edit(j)
		if e == nil && j.Kind == "model_grid" {
			j.tiles, e = splitGrid(key)
			if e != nil {
				j.terminal = true
				_ = os.Remove(path(key))
				key = ""
			}
		} else if e == nil {
			if j.Kind == "mono" {
				e = validateWhite(key)
				j.terminal = e != nil
			} else {
				e = c.reviewFront(key, j.Input.People)
			}
			if e != nil {
				_ = os.Remove(path(key))
				key = ""
			}
		}
		if e != nil {
			j.Failure = e.Error()
			j.terminal = j.terminal || errors.Is(e, errTaskFailed)
		}
		return key, e
	case "model":
		// Only already submitted legacy jobs may contact Tencent.
		if j.Input.Engine != "" || j.External == "" {
			c := modelConfig{base: aiidOrigin, key: env("AIID_KEY")}
			key, err := j.generateGLB(c)
			if err != nil {
				j.Failure = cleanMessage(err.Error(), c.key)
				j.terminal = errors.Is(err, errTaskFailed)
			}
			return key, err
		}
		for i := 0; i < 160; i++ {
			time.Sleep(6 * time.Second)
			out, e := j.legacyModelStatus()
			if errors.Is(e, errTaskFailed) {
				j.terminal = true
				return "", e
			}
			if e != nil {
				continue
			}
			if out.Status != "completed" {
				continue
			}
			j.Credits = out.Credits
			for _, f := range out.Data {
				if strings.EqualFold(f.Type, "stl") || strings.HasSuffix(strings.ToLower(strings.Split(f.URL, "?")[0]), ".stl") {
					key := token(20) + ".stl"
					return key, download(f.URL, key)
				}
			}
			break
		}
	case "video":
		return j.montage(j.Input.Photos)
	}
	return "", invalid
}
func (j *job) montage(keys []string) (string, error) {
	if len(keys) < 5 || len(keys) > 15 {
		return "", errors.New("need 5-15 images")
	}
	dir, e := os.MkdirTemp("", "reel")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	for i, k := range keys {
		source, release, err := workingFile(k)
		if err != nil {
			return "", errors.New("invalid key")
		}
		defer release()
		if e = os.Symlink(source, filepath.Join(dir, fmt.Sprintf("%02d.jpg", i))); e != nil {
			return "", e
		}
	}
	key := token(20) + ".mp4"
	filter := "scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2:color=0x171a19,setsar=1,fps=24,format=yuv420p,setpts=PTS-STARTPTS"
	args := []string{"-nostdin", "-loglevel", "error", "-framerate", "1/3", "-i", filepath.Join(dir, "%02d.jpg")}
	if j.Input.AIIntro {
		intro, err := j.opening()
		if err != nil {
			j.Failure = err.Error()
			return "", err
		}
		input, release, err := workingFile(intro)
		if err != nil {
			return "", errors.New("无法读取片头")
		}
		defer release()
		args = append(args, "-protocol_whitelist", "file", "-f", "mov", "-t", "5", "-i", input, "-filter_complex", "[1:v]"+filter+"[a];[0:v]"+filter+"[b];[a][b]concat=n=2:v=1:a=0[out]", "-map", "[out]")
	} else {
		args = append(args, "-vf", filter)
	}
	args = append(args, "-c:v", "libx264", "-threads", "2", "-preset", "veryfast", "-movflags", "+faststart", path(key))
	c, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := exec.CommandContext(c, "ffmpeg", args...).Run(); err != nil {
		os.Remove(path(key))
		j.Failure = "短片合成失败"
		return "", err
	}
	return key, nil
}

// Reuse a single generated opening per order, including after management transfers.
func (j *job) opening() (string, error) {
	var key string
	err := db.QueryRow(ctx, "SELECT key FROM media WHERE kind='intro' AND oid=$1 LIMIT 1", j.Oid).Scan(&key)
	if err == nil {
		return key, nil
	}
	if err != pgx.ErrNoRows {
		return "", errors.New("无法读取片头")
	}
	c, err := modelsFor(j.Input.AIProvider)
	if err != nil {
		return "", err
	}
	key = token(20) + ".mp4"
	if err = c.prepare(j); err != nil {
		return "", err
	}
	if err = c.intro(j, path(key)); err != nil {
		os.Remove(path(key))
		return "", err
	}
	if !storeMedia(j.Oid, "intro", key) {
		return "", errors.New("无法保存片头")
	}
	return key, nil
}

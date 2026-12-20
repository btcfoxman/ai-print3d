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
}

func schedule() {
	for {
		_, e := db.Exec(ctx, `DELETE FROM ai_calls WHERE started<now()-interval '30 days';
 DELETE FROM customer_sessions WHERE expires<=now();
 UPDATE orders SET stage='paused' WHERE stage IN ('paid','preview') AND updated<now()-interval '72 hours';
 UPDATE orders SET stage='refund_review' WHERE stage='paused' AND updated<now()-interval '7 days';
 UPDATE jobs SET state='queued' WHERE state='running' AND kind in ('model','video','preview','mono') AND external_id<>'' AND updated<now()-interval '30 minutes';
 WITH stale AS (UPDATE jobs SET state='failed' WHERE state='running' AND updated<now()-interval '30 minutes' RETURNING oid,kind) UPDATE orders SET stage=case when stale.kind='model' then 'model_failed' when preview<>'' then 'preview' else 'paid' end FROM stale WHERE id=oid AND stage IN ('drawing','modeling') AND stale.kind IN ('preview','model');`)
		if e != nil {
			log.Print("scheduler error")
		}
		reconcilePending()
		time.Sleep(time.Minute)
	}
}
func runner(previews bool) {
	for {
		var j job
		e := db.QueryRow(ctx, `UPDATE jobs SET state='running',updated=now() WHERE id=(SELECT id FROM jobs WHERE state='queued' AND (kind IN ('preview','mono'))=$1 ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING id,oid,kind,payload,external_id`, previews).Scan(&j.ID, &j.Oid, &j.Kind, &j.Input, &j.External)
		if e != nil {
			if e != pgx.ErrNoRows {
				log.Print("queue unavailable")
			}
			time.Sleep(2 * time.Second)
			continue
		}
		result, e := j.process()
		if e == nil && !storeMedia(j.Oid, j.Kind, result) {
			e = errors.New("保存生成结果失败")
			j.Failure = e.Error()
		}
		if e != nil {
			if j.Failure == "" {
				j.Failure = "生成失败，请检查素材和服务状态"
			}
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
	state := "failed"
	if success {
		state = "done"
	}
	cmd, e := tx.Exec(ctx, "UPDATE jobs SET state=$2,credits=$3,failure=$4,result_key=CASE WHEN kind='mono' AND $2='done' THEN $5::text END,updated=now() WHERE id=$1 AND state='running'", j.ID, state, j.Credits, j.Failure, key)
	if e != nil || cmd.RowsAffected() != 1 {
		return false
	}
	switch j.Kind {
	case "preview":
		if success {
			cmd, e = tx.Exec(ctx, "UPDATE orders SET stage='preview',preview=$2,style=$3,engraving=$4,photo=$5,draws=draws+1,updated=now() WHERE id=$1 AND stage='drawing'", j.Oid, key, j.Input.Style, j.Input.Engraving, j.Input.Photos[0])
			if e == nil && cmd.RowsAffected() == 1 {
				// A redraw owns a fresh comparison. A late result cannot replace it.
				_, e = tx.Exec(ctx, `UPDATE jobs SET state='superseded',updated=now() WHERE oid=$1 AND kind='mono' AND state IN ('queued','running')`, j.Oid)
				if e == nil {
					_, e = tx.Exec(ctx, `INSERT INTO jobs(oid,kind,payload) VALUES($1,'mono',$2)`, j.Oid, actionInput{Preview: key, People: max(1, j.Input.People)})
				}
			}
		} else {
			_, e = tx.Exec(ctx, "UPDATE orders SET stage=case when preview<>'' then 'preview' else 'paid' end WHERE id=$1 AND stage='drawing'", j.Oid)
		}
	case "model":
		st := "model_failed"
		if success {
			st = "review"
		}
		_, e = tx.Exec(ctx, "UPDATE orders SET model=$2,stage=$3,updated=now() WHERE id=$1 AND stage='modeling'", j.Oid, key, st)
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

func (j *job) tencent(endpoint string, body M) (o output, e error) {
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "https://tokenhub.tencentmaas.com/v1/"+endpoint, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+env("TOKENHUB_KEY"))
	req.Header.Set("Content-Type", "application/json")
	label := "建模提交"
	if endpoint == "api/3d/query" {
		label = "建模进度"
	}
	a := aiRecord{jobID: j.ID, operation: label, model: "hy-3d-3.6", endpoint: "/" + endpoint}
	e = a.run(slow, req, func(raw []byte) error {
		if json.Unmarshal(raw, &o) != nil {
			return errors.New("建模响应格式错误")
		}
		if endpoint == "api/3d/submit" && o.ID == "" {
			return errors.New("建模未返回任务编号")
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
	case "preview", "mono":
		c, e := models()
		if e != nil {
			j.Failure = e.Error()
			return "", e
		}
		c.jobID = j.ID
		key, e := c.edit(j)
		if e == nil {
			if j.Kind == "mono" {
				e = validateWhite(key)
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
		}
		return key, e
	case "model":
		if j.External == "" {
			var preview string
			if db.QueryRow(ctx, "SELECT preview FROM orders WHERE id=$1", j.Oid).Scan(&preview) != nil {
				return "", invalid
			}
			out, e := j.tencent("api/3d/submit", M{"model": "hy-3d-3.6", "generate_type": "Geometry", "face_count": 500000, "image_url": link(preview), "result_format": "STL"})
			if e != nil || out.ID == "" {
				return "", invalid
			}
			j.External = out.ID
			if _, e = db.Exec(ctx, "UPDATE jobs SET external_id=$2 WHERE id=$1", j.ID, j.External); e != nil {
				return "", invalid
			}
		}
		for i := 0; i < 160; i++ {
			time.Sleep(6 * time.Second)
			out, e := j.tencent("api/3d/query", M{"model": "hy-3d-3.6", "id": j.External})
			if errors.Is(e, errTaskFailed) {
				break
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
		if !safeFile.MatchString(k) || restore(k) != nil {
			return "", errors.New("invalid key")
		}
		if e = os.Symlink(path(k), filepath.Join(dir, fmt.Sprintf("%02d.jpg", i))); e != nil {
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
		args = append(args, "-protocol_whitelist", "file", "-f", "mov", "-t", "5", "-i", path(intro), "-filter_complex", "[1:v]"+filter+"[a];[0:v]"+filter+"[b];[a][b]concat=n=2:v=1:a=0[out]", "-map", "[out]")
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
	if err == nil && restore(key) == nil {
		return key, nil
	}
	if err != pgx.ErrNoRows {
		return "", errors.New("无法读取片头")
	}
	c, err := models()
	if err != nil {
		return "", err
	}
	key = token(20) + ".mp4"
	c.jobID = j.ID
	if err = c.intro(j, path(key)); err != nil {
		os.Remove(path(key))
		return "", err
	}
	if !storeMedia(j.Oid, "intro", key) {
		return "", errors.New("无法保存片头")
	}
	return key, nil
}

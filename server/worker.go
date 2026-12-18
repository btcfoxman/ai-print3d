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
}

func schedule() {
	for {
		_, e := db.Exec(ctx, `UPDATE orders SET stage='paused' WHERE stage IN ('paid','preview') AND updated<now()-interval '72 hours';
 UPDATE orders SET stage='refund_review' WHERE stage='paused' AND updated<now()-interval '7 days';
 UPDATE jobs SET state='queued' WHERE state='running' AND kind='model' AND external_id<>'' AND updated<now()-interval '30 minutes';
 WITH stale AS (UPDATE jobs SET state='failed' WHERE state='running' AND updated<now()-interval '30 minutes' RETURNING oid,kind) UPDATE orders SET stage=case when stale.kind='model' then 'model_failed' else 'paid' end FROM stale WHERE id=oid AND stage IN ('drawing','modeling') AND stale.kind<>'video';`)
		if e != nil {
			log.Print("scheduler error")
		}
		reconcilePending()
		time.Sleep(time.Minute)
	}
}
func runner() {
	for {
		var j job
		e := db.QueryRow(ctx, `UPDATE jobs SET state='running',updated=now() WHERE id=(SELECT id FROM jobs WHERE state='queued' ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING id,oid,kind,payload,external_id`).Scan(&j.ID, &j.Oid, &j.Kind, &j.Input, &j.External)
		if e != nil {
			if e != pgx.ErrNoRows {
				log.Print("queue unavailable")
			}
			time.Sleep(2 * time.Second)
			continue
		}
		result, e := j.process()
		if e == nil && !storeMedia(j.Oid, j.Kind, result) {
			e = errors.New("media index")
		}
		if e != nil {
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
	state := "failed"
	if success {
		state = "done"
	}
	cmd, e := tx.Exec(ctx, "UPDATE jobs SET state=$2,credits=$3,updated=now() WHERE id=$1 AND state='running'", j.ID, state, j.Credits)
	if e != nil || cmd.RowsAffected() != 1 {
		return false
	}
	switch j.Kind {
	case "preview":
		if success {
			_, e = tx.Exec(ctx, "UPDATE orders SET stage='preview',preview=$2,draws=draws+1,updated=now() WHERE id=$1 AND stage='drawing'", j.Oid, key)
		} else {
			_, e = tx.Exec(ctx, "UPDATE orders SET stage='paid' WHERE id=$1 AND stage='drawing'", j.Oid)
		}
	case "model":
		st := "model_failed"
		if success {
			st = "review"
		}
		_, e = tx.Exec(ctx, "UPDATE orders SET model=$2,stage=$3,updated=now() WHERE id=$1 AND stage='modeling'", j.Oid, key, st)
	case "video":
		if success {
			_, e = tx.Exec(ctx, "UPDATE spaces SET draft=$2 WHERE id=$1", j.Oid, key)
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
	Choices    []struct {
		Delta struct{ Image struct{ URL string } }
	}
	Data []struct{ Type, URL string }
}

var slow = &http.Client{Timeout: 180 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func tencent(endpoint string, body M) (o output, e error) {
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "https://tokenhub.tencentmaas.com/v1/"+endpoint, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+env("TOKENHUB_KEY"))
	req.Header.Set("Content-Type", "application/json")
	resp, e := slow.Do(req)
	if e != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		e = errors.New("provider error")
		return
	}
	e = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&o)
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
	if strings.HasSuffix(key, ".jpg") {
		b, e := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if e != nil || !normalize(b, key) {
			return errors.New("image error")
		}
		return nil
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
	case "preview":
		content := []M{{"type": "text", "text": "Create a printable full body " + j.Input.Style + " figurine of this single person in color, retain facial details, plain background, front view, sturdy connected limbs, no base or text."}}
		for _, k := range j.Input.Photos {
			content = append(content, M{"type": "image_url", "image_url": M{"url": link(k)}})
		}
		out, e := tencent("wand/hunyuan-image/v35-generation", M{"model": "hy-image-v3.5-preview", "messages": []M{{"role": "user", "content": content}}, "size": "1024x1024"})
		if e != nil || len(out.Choices) == 0 {
			return "", invalid
		}
		key := token(20) + ".jpg"
		return key, download(out.Choices[0].Delta.Image.URL, key)
	case "model":
		if j.External == "" {
			var preview string
			if db.QueryRow(ctx, "SELECT preview FROM orders WHERE id=$1", j.Oid).Scan(&preview) != nil {
				return "", invalid
			}
			out, e := tencent("api/3d/submit", M{"model": "hy-3d-3.6", "generate_type": "Geometry", "face_count": 500000, "image_url": link(preview), "result_format": "STL"})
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
			out, e := tencent("api/3d/query", M{"model": "hy-3d-3.6", "id": j.External})
			if e != nil {
				continue
			}
			if out.Status == "failed" {
				break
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
		return montage(j.Input.Photos)
	}
	return "", invalid
}
func montage(keys []string) (string, error) {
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
	c, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(c, "ffmpeg", "-nostdin", "-loglevel", "error", "-framerate", "1/3", "-i", filepath.Join(dir, "%02d.jpg"), "-vf", "scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2:color=0x171a19,setsar=1,fps=24,format=yuv420p", "-c:v", "libx264", "-threads", "2", "-preset", "veryfast", "-movflags", "+faststart", path(key))
	return key, cmd.Run()
}

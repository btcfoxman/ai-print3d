package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestRetryClassification(t *testing.T) {
	for _, tc := range []struct {
		op, method string
		status     int
		err        error
		want       bool
	}{
		{"图像进度", "GET", 200, fmt.Errorf("%w · 上游维护中，请稍后再试~", errTaskFailed), true},
		{"白模进度", "GET", 200, fmt.Errorf("%w · %w", errTaskFailed, errContentBlocked), false},
		{"图像", "POST", 400, errors.New("bad parameters"), false},
		{"图像", "POST", 502, errors.New("unknown acceptance"), false},
		{"图像", "POST", 0, errors.New("timeout"), false},
		{"视频进度", "GET", 503, errors.New("unavailable"), true},
		{"建模提交", "POST", 429, errors.New("rate limit"), true},
		{"建模进度", "GET", 200, fmt.Errorf("%w · invalid input", errTaskFailed), false},
		{"文本", "POST", 503, errors.New("unavailable"), true},
	} {
		if temporaryAI(tc.op, tc.method, tc.status, tc.err) != tc.want {
			t.Errorf("wrong retry decision for %s %d", tc.op, tc.status)
		}
	}
}

func TestRetryMaintenanceAndManualHandoff(t *testing.T) {
	checkoutDatabase(t)
	id, preview := token(14), token(20)+".jpg"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO orders(id,owner_hash,region,currency,price,stage,preview) VALUES($1,'test','cn','cny',8900,'modeling',$2)", id, preview)
	exec("INSERT INTO jobs(oid,kind,payload,external_id) VALUES($1,'model_grid',$2,'resp_first')", id, actionInput{AIProvider: "aiid", Engine: model3D, Preview: preview, People: 1})
	h := routes()
	call := func(oid string, jid int64, admin bool, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", fmt.Sprintf("/admin/orders/%s/jobs/%d/retry", oid, jid), strings.NewReader(`{"Preview":"forged"}`))
		if admin {
			req.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("manual retry %d want %d %s", w.Code, want, w.Body.String())
		}
	}
	client := &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		send(w, M{"status": "failed", "error": M{"message": "上游维护中，请稍后再试~"}})
		return w.Result(), nil
	})}
	var last int64
	for n := 0; n <= 3; n++ {
		var j job
		if err := j.claim(false); err != nil || j.Retries != n || j.Input.Preview != preview || j.Input.AIProvider != "aiid" {
			t.Fatal("claim", n, err, j)
		}
		if n > 0 && j.External != "" {
			t.Fatal("terminal ID was reused")
		}
		last = j.ID
		exec("UPDATE jobs SET external_id='resp_failed' WHERE id=$1", j.ID)
		j.External = "resp_failed"
		req, _ := http.NewRequest("GET", "https://mock.example/responses/task", nil)
		e := (aiRecord{jobID: j.ID, operation: "图像进度"}).run(client, req, func([]byte) error { return nil })
		if !errors.Is(e, errTaskFailed) {
			t.Fatal("terminal response", e)
		}
		j.Failure = e.Error()
		j.recordFailure(e)
		if !j.complete("", false) {
			t.Fatal("failed to record attempt", n)
		}
		if n == 3 {
			break
		}
		var ok bool
		if err := db.QueryRow(ctx, `SELECT j.state='queued' AND o.stage='modeling' AND o.draws=0
   AND j.external_id='' AND j.retry_count=$2 AND round(extract(epoch from j.retry_at-j.updated))=$3
   FROM jobs j JOIN orders o ON j.oid=o.id WHERE j.id=$1`, last, n+1, []int{60, 180, 600}[n]).Scan(&ok); err != nil || !ok {
			t.Fatal("backoff", err, n)
		}
		call(id, last, true, 409)
		var early job
		if !errors.Is(early.claim(false), pgx.ErrNoRows) {
			t.Fatal("claimed early")
		}
		exec("UPDATE jobs SET retry_at=now() WHERE id=$1", last)
	}
	req := httptest.NewRequest("GET", "/admin/orders/"+id+"/materials", nil)
	req.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"retryMode":"restart"`) || !strings.Contains(w.Body.String(), `"retries":3`) || !strings.Contains(w.Body.String(), `"stage":"model_failed"`) {
		t.Fatal("handoff", w.Body.String())
	}
	call(id, last, false, 403)
	call(token(14), last, true, 404)
	call(id, last, true, 200)
	call(id, last, true, 409)
	var next job
	if err := next.claim(false); err != nil || next.ID == last || next.External != "" || next.Input.Preview != preview || next.Input.Engine != model3D {
		t.Fatal("wrong manual inputs", err, next)
	}
	next.retryable = true
	if !next.complete("", false) {
		t.Fatal("manual failure")
	}
	call(id, last, true, 409)
	call(id, next.ID, true, 200)
	exec("UPDATE orders SET stage='refund_review' WHERE id=$1", id)
	var stale job
	if !errors.Is(stale.claim(false), pgx.ErrNoRows) {
		t.Fatal("claimed a stopped order")
	}
}

func TestResumeOtherJobs(t *testing.T) {
	checkoutDatabase(t)
	for _, kind := range []string{"preview", "mono", "model", "video"} {
		t.Run(kind, func(t *testing.T) {
			id, pic, preview := token(14), token(20)+".jpg", token(20)+".jpg"
			exec := func(q string, args ...any) {
				t.Helper()
				if _, e := db.Exec(ctx, q, args...); e != nil {
					t.Fatal(e)
				}
			}
			stage := map[string]string{"preview": "drawing", "model": "modeling", "mono": "preview", "video": "packing"}[kind]
			exec("INSERT INTO orders(id,owner_hash,region,currency,price,stage,preview) VALUES($1,'test','cn','cny',8900,$2,$3)", id, stage, preview)
			exec("INSERT INTO spaces(id,manager_hash) VALUES($1,'test')", id)
			in := actionInput{People: 1, Preview: preview, AIProvider: "aiid", Style: "clay", Photos: []string{pic}}
			media := "photo"
			if kind == "video" {
				in.AIIntro = true
				in.Photos = []string{pic, pic, pic, pic, pic}
				media = "memory"
			}
			if kind == "model" {
				in.Engine = model3D
				in.Views = map[string]string{"back": pic}
			}
			exec("INSERT INTO media(oid,kind,key) VALUES($1,'preview',$2),($1,$3,$4)", id, preview, media, pic)
			exec("INSERT INTO jobs(oid,kind,payload,state,external_id,updated) VALUES($1,$2,$3,'running','known',now()-interval '31 minutes')", id, kind, in)
			recoverStaleJobs()
			exec("UPDATE jobs SET retry_at=now() WHERE oid=$1", id)
			var j job
			images := kind == "preview" || kind == "mono"
			if err := j.claim(images); err != nil || j.External != "known" || j.Retries != 1 {
				t.Fatal("unsafe recovery", j, err)
			}
			j.Failure = "maintenance ended"
			if !j.complete("", false) {
				t.Fatal("failure")
			}
			req := httptest.NewRequest("POST", fmt.Sprintf("/admin/orders/%s/jobs/%d/retry", id, j.ID), nil)
			req.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
			w := httptest.NewRecorder()
			routes().ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var retry job
			if err := retry.claim(images); err != nil || retry.Oid != id || retry.External != "known" || retry.Input.AIProvider != "aiid" || retry.Input.Views["back"] != in.Views["back"] {
				t.Fatal("resume", retry, err)
			}
		})
	}
}

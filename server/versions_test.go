package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestApproveEarlierDesign(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("ADMIN_TOKEN", token(32))
	cookie, owner := loginFixture(t)
	id := token(14)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO orders(id,owner_hash,stage,region,currency,price) VALUES($1,$2,'drawing','cn','cny',8900)", id, owner)
	first, second, last := token(20)+".jpg", token(20)+".jpg", token(20)+".jpg"
	for i, key := range []string{first, second, last} {
		exec("UPDATE orders SET stage='drawing' WHERE id=$1", id)
		j := job{Oid: id, Kind: "preview", Input: actionInput{Photos: []string{"source-" + key}, Style: []string{"chibi", "clay", "clay"}[i], Engraving: []string{"最初", "第二", "最新"}[i], People: 1}}
		if err := db.QueryRow(ctx, `INSERT INTO jobs(oid,kind,state,payload) VALUES($1,'preview','running',$2) RETURNING id`, id, j.Input).Scan(&j.ID); err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,'preview')", id, key)
		if !j.complete(key, true) {
			t.Fatal("publish", i)
		}
	}
	// Simulate an earlier worker which didn't keep a result key.
	exec("UPDATE jobs SET result_key=NULL WHERE oid=$1 AND kind='preview' AND result_key=$2", id, first)
	exec(schema)
	exec(schema)
	exec("UPDATE jobs SET state='failed',failure='content_blocked' WHERE oid=$1 AND kind='mono' AND payload->>'Preview'=$2", id, second)
	exec("INSERT INTO jobs(oid,kind,state,payload) VALUES($1,'preview','failed','{}')", id)
	orphan := token(20) + ".jpg"
	exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,'preview')", id, orphan)
	h := routes()
	call := func(path string, body M, status int) []byte {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "/orders/"+id+path, bytes.NewReader(raw))
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var detail struct {
		Versions []struct {
			Preview, Engraving, MonoState string
			MonoBlocked                   bool
		}
		Preview, Stage string
		Draws          int
		Progress       orderProgress
	}
	read := func() {
		t.Helper()
		raw := call("", nil, 200)
		if bytes.Contains(raw, []byte("source-")) {
			t.Fatal("source leak")
		}
		if err := json.Unmarshal(raw, &detail); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if len(detail.Versions) != 3 || detail.Versions[0].Preview != first || detail.Versions[0].Engraving != "最初" || detail.Versions[0].MonoState != "queued" || !detail.Versions[1].MonoBlocked || detail.Preview != last || detail.Progress.Completed != 2 {
		t.Fatal(detail)
	}
	call("/confirm", M{"preview": first, "cameraConfirmed": true}, 409)
	call("/confirm", M{"preview": first, "latestPreview": second, "cameraConfirmed": true}, 409)
	call("/confirm", M{"preview": orphan, "latestPreview": last, "cameraConfirmed": true}, 409)
	call("/confirm", M{"preview": first, "latestPreview": last, "cameraConfirmed": true, "engraving": "注入", "style": "clay"}, 200)
	call("/confirm", M{"preview": last, "latestPreview": last, "cameraConfirmed": true}, 409)
	read()
	if detail.Stage != "modeling" || detail.Preview != first || len(detail.Versions) != 0 || detail.Draws != 3 || detail.Progress.Completed != 3 {
		t.Fatal(detail)
	}
	var locked bool
	if err := db.QueryRow(ctx, `SELECT snapshot->>'preview'=$2 AND snapshot->>'photo'=photo AND photo=$3 AND
  snapshot->>'style'='chibi' AND style='chibi' AND snapshot->>'engraving'='最初' AND engraving='最初'
  AND (SELECT count(*) FROM jobs WHERE oid=$1 AND kind='model_grid' AND payload->>'Preview'=$2)=1
  AND jsonb_array_length(snapshot->'directions')=5 AND snapshot->'requirements'->>'geometry_quality'='detailed' AND snapshot->'requirements'->>'texture'='false'
  FROM orders WHERE id=$1`, id, first, "source-"+first).Scan(&locked); err != nil || !locked {
		t.Fatal("wrong production snapshot", err)
	}
}

func TestProgressMilestones(t *testing.T) {
	for stage, n := range map[string]int{"pending": 0, "paid": 1, "drawing": 2, "preview": 2, "modeling": 3, "review": 3, "model_failed": 3, "queued": 4, "printing": 4, "clear_bed": 5, "quality": 5, "packing": 6, "shipped": 7, "received": 8, "completed": 9, "paused": 2, "expired": -1, "refund_review": -1, "refunded": -1} {
		p := productionProgress(stage, true, false)
		if p.Completed != n || p.Title == "" || p.English == "" {
			t.Fatalf("%s: %+v", stage, p)
		}
	}
	if !productionProgress("model_failed", true, false).Hold || productionProgress("paused", false, false).Completed != 1 || !productionProgress("paid", false, true).Hold {
		t.Fatal("exception states")
	}
}

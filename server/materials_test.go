package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAdminOrderMaterials(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	cookie, owner := loginFixture(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	id, other := token(14), token(14)
	for _, oid := range []string{id, other} {
		exec("INSERT INTO orders(id,owner_hash,region,currency,price,stage) VALUES($1,$2,'cn','cny',8900,'modeling')", oid, owner)
	}
	add := func(oid, kind, ext string) string {
		k := token(20) + "." + ext
		exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,$3)", oid, k, kind)
		if err := os.WriteFile(path(k), []byte("<script>test</script>"), 0600); err != nil {
			t.Fatal(err)
		}
		return k
	}
	photo, second, preview, mono := add(id, "photo", "jpg"), add(id, "photo", "jpg"), add(id, "preview", "jpg"), add(id, "mono", "jpg")
	front, back := add(id, "model_view", "jpg"), add(id, "model_view", "jpg")
	foreign, internal := add(other, "photo", "jpg"), add(id, "ai_reference", "jpg")
	video, html, audio := add(id, "video", "mp4"), add(id, "html", "html"), add(id, "audio", "mp3")
	exec("UPDATE orders SET preview=$2,snapshot=$3,shipping=$4 WHERE id=$1", id, preview, M{"preview": preview, "white": mono, "views": M{"front": front, "back": back}, "directions": []string{"back"}}, M{"name": "private-address"})
	exec("INSERT INTO spaces(id,manager_hash,published) VALUES($1,$2,$3)", id, owner, video)
	exec("INSERT INTO jobs(oid,kind,state,payload,result_key) VALUES($1,'preview','done',$2,$3)", id, actionInput{Photos: []string{second, foreign, photo, internal}, Token: "hidden-token", Engraving: "星光"}, preview)
	exec("INSERT INTO jobs(oid,kind,state,payload,result_key) VALUES($1,'mono','done',$2,$3)", id, actionInput{Preview: preview}, mono)
	exec("INSERT INTO jobs(oid,kind,payload) VALUES($1,'model',$2)", id, actionInput{Preview: preview, Views: map[string]string{"front": front, "back": back, "left": foreign}})
	exec("INSERT INTO jobs(oid,kind,state,payload,result_key) VALUES($1,'video','done','{}',$2)", id, video)
	exec("INSERT INTO events(oid,action) VALUES($1,'manual-payment:private-note')", id)
	h := routes()
	call := func(oid, key string, asAdmin bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		url := "/admin/orders/" + oid + "/materials"
		if key != "" {
			url += "/" + key
		}
		req := httptest.NewRequest("GET", url, nil)
		if asAdmin {
			req.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		} else {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	call(id, "", false, 403)
	call(id, photo, false, 403)
	call(token(14), "", true, 404)
	call(id, foreign, true, 404)
	call(id, internal, true, 404)
	data := call(id, "", true, 200).Body.String()
	for _, s := range []string{"hidden-token", "private-address", "private-note", foreign, internal} {
		if strings.Contains(data, s) {
			t.Fatal("private data in materials")
		}
	}
	var out struct {
		Confirmed bool
		White     string
		Files     []struct{ Key, Side string }
		Jobs      []struct {
			Photos, Views              []string
			Preview, Result, Engraving string
		}
	}
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Confirmed || out.White != mono || len(out.Jobs) != 4 || strings.Join(out.Jobs[0].Photos, ",") != second+","+photo || out.Jobs[0].Engraving != "星光" || out.Jobs[0].Result != preview || out.Jobs[1].Preview != preview || strings.Join(out.Jobs[2].Views, ",") != back || out.Jobs[3].Result != video {
		t.Fatal("wrong material links", data)
	}
	for key, typ := range map[string]string{photo: "image/jpeg", html: "text/plain", video: "video/mp4", audio: "audio/mpeg"} {
		w := call(id, key, true, 200)
		if !strings.HasPrefix(w.Header().Get("Content-Type"), typ) || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("unsafe preview", typ)
		}
	}
	var downloads int
	if err := db.QueryRow(ctx, "SELECT downloads FROM spaces WHERE id=$1", id).Scan(&downloads); err != nil || downloads != 0 {
		t.Fatal("preview counted as download")
	}
	exec("UPDATE spaces SET downloads=7,view_hash='never-show-hash' WHERE id=$1", id)
	data = call(id, "", true, 200).Body.String()
	var space struct {
		Space          string
		SpaceLocked    bool
		SpaceDownloads int
	}
	if json.Unmarshal([]byte(data), &space) != nil || space.Space != "published" || !space.SpaceLocked || space.SpaceDownloads != 7 || strings.Contains(data, "never-show-hash") {
		t.Fatal("incorrect space metadata")
	}
	exec("UPDATE spaces SET deleted_at=now(),view_hash='' WHERE id=$1", id)
	data = call(id, "", true, 200).Body.String()
	for _, key := range []string{video, html, audio} {
		if strings.Contains(data, key) {
			t.Fatal("closed space material leak")
		}
		call(id, key, true, 404)
	}
	call(id, photo, true, 200)
}

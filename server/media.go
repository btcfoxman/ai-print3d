package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

func path(key string) string { return filepath.Join(env("MEDIA_DIR"), key) }
func sign(key, expires string) string {
	h := hmac.New(sha256.New, []byte(env("ADMIN_TOKEN")))
	h.Write([]byte(key + ":" + expires))
	return hex.EncodeToString(h.Sum(nil))
}
func link(key string) string {
	expiry := strconv.FormatInt(time.Now().Add(15*time.Minute).Unix(), 10)
	return public() + "/api/v1/files/" + key + "?expires=" + expiry + "&sig=" + sign(key, expiry)
}

var safeFile = regexp.MustCompile("^[a-f0-9]{40}[.](jpg|mp4|stl|glb|html)$")

func file(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !safeFile.MatchString(key) {
		fail(w, 404, "Missing")
		return
	}
	var id, kind string
	if db.QueryRow(ctx, "SELECT oid,kind FROM media WHERE key=$1", key).Scan(&id, &kind) != nil {
		fail(w, 404, "Missing")
		return
	}
	if kind == "html" {
		fail(w, 403, "Download only")
		return
	}
	q := r.URL.Query()
	expiry := q.Get("expires")
	n, _ := strconv.ParseInt(expiry, 10, 64)
	signed := (kind == "preview" || kind == "model_view" || kind == "mono" || kind == "ai_reference") && n > time.Now().Unix() && same(q.Get("sig"), sign(key, expiry)) && env("ADMIN_TOKEN") != ""
	if kind == "video" {
		signed = canWatch(r, id, key)
	}
	if !admin(r) && !signed && (kind == "refine" || kind == "slice" || kind == "ai_reference" || kind == "model" || kind == "model_grid" || kind == "model_view" || !permit(r, id, kind == "memory" || kind == "video" || kind == "intro")) {
		fail(w, 403, "Denied")
		return
	}
	if !spaceStorageReady() && q.Get("view") != "mono" && restore(key) != nil {
		fail(w, 503, "Media temporarily unavailable")
		return
	}
	if view := q.Get("view"); view != "" {
		if kind != "preview" || (view != "color" && view != "mono") {
			fail(w, 400, "Invalid view")
			return
		}
		servePortrait(w, r, id, key, view == "mono")
		return
	}
	if spaceStorageReady() && kind != "photo" {
		externalFile(w, r, id, key)
		return
	}
	if spaceStorageReady() && restore(key) != nil {
		unavailable(w, storageErr)
		return
	}
	http.ServeFile(w, r, path(key))
}
func storeMedia(id, kind, key string) bool {
	// Serialize memory writes with closure, including results from in-flight jobs.
	tx, err := db.Begin(ctx)
	if err != nil {
		os.Remove(path(key))
		return false
	}
	defer tx.Rollback(ctx)
	if kind == "memory" || kind == "intro" || kind == "video" {
		return storeSpaceFiles(tx, id, kind, key)
	}
	if spaceStorageReady() && kind != "photo" {
		_, err := tx.Exec(ctx, `INSERT INTO media(key,oid,kind,backend,bucket,object_key) VALUES($1,$2,$3,'pending_s3',$4,$5)`, key, id, kind, env("S3_CENTER_BUCKET"), "ai-print3d/models/"+hash(id)[:32]+"/"+kind+"-"+key)
		if err == nil && tx.Commit(ctx) == nil {
			return true
		}
		os.Remove(path(key))
		return false
	}
	backend, e := persist(tx, id, key)
	if e != nil {
		os.Remove(path(key))
		return false
	}
	_, e = tx.Exec(ctx, "INSERT INTO media(key,oid,kind,backend) VALUES($1,$2,$3,$4)", key, id, kind, backend)
	if e != nil || tx.Commit(ctx) != nil {
		if e != nil {
			tx.Rollback(ctx)
			db.Exec(ctx, "INSERT INTO media_deletions(key,backend) VALUES($1,$2) ON CONFLICT DO NOTHING", key, backend)
		}
		return false
	}
	return true
}
func normalize(data []byte, key string) bool {
	cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || cfg.Width < 256 || cfg.Height < 256 || cfg.Width > 5000 || cfg.Height > 5000 || cfg.Width*cfg.Height > 18000000 {
		return false
	}
	pic, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		return false
	}
	file, e := os.OpenFile(path(key), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return false
	}
	defer file.Close()
	return jpeg.Encode(file, pic, &jpeg.Options{Quality: 90}) == nil
}
func upload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	kind := r.URL.Query().Get("kind")
	if (kind != "memory" && kind != "photo") || !permit(r, id, kind == "memory") {
		fail(w, 403, "Denied")
		return
	}
	var ok bool
	if db.QueryRow(ctx, `SELECT payment_id IS NOT NULL AND stage not in ('pending','expired','refunded','refund_review') and (select count(*) from media where oid=$1 and kind=$2)<60 FROM orders WHERE id=$1`, id, kind).Scan(&ok) != nil || !ok {
		fail(w, 409, "Upload unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	f, _, e := r.FormFile("file")
	if e != nil {
		fail(w, 400, "Select JPEG or PNG")
		return
	}
	defer f.Close()
	data, e := io.ReadAll(f)
	key := token(20) + ".jpg"
	if e != nil || len(data) > 10<<20 || !normalize(data, key) {
		fail(w, 400, "Use JPEG or PNG, 256–5000 px, up to 10 MB and 18 MP")
		return
	}
	if !storeMedia(id, kind, key) {
		fail(w, 500, "Storage failed")
		return
	}
	send(w, M{"key": key})
}

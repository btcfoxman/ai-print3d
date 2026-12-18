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

var safeFile = regexp.MustCompile("^[a-f0-9]{40}[.](jpg|mp4|stl|glb)$")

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
	q := r.URL.Query()
	expiry := q.Get("expires")
	n, _ := strconv.ParseInt(expiry, 10, 64)
	signed := n > time.Now().Unix() && same(q.Get("sig"), sign(key, expiry)) && env("ADMIN_TOKEN") != ""
	if !admin(r) && !signed && (kind == "model" || !permit(r, id, kind == "memory" || kind == "video")) {
		fail(w, 403, "Denied")
		return
	}
	if kind == "video" && signed {
		var ok bool
		if db.QueryRow(ctx, "select published=$1 from spaces where id=$2", key, id).Scan(&ok) != nil || !ok {
			fail(w, 404, "Private")
			return
		}
	}
	if restore(key) != nil {
		fail(w, 503, "Media temporarily unavailable")
		return
	}
	http.ServeFile(w, r, path(key))
}
func storeMedia(id, kind, key string) bool {
	backend, e := persist(id, key)
	if e != nil {
		os.Remove(path(key))
		return false
	}
	_, e = db.Exec(ctx, "INSERT INTO media(key,oid,kind,backend) VALUES($1,$2,$3,$4)", key, id, kind, backend)
	if e != nil {
		os.Remove(path(key))
	}
	return e == nil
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

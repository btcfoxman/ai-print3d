package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

var pinDigits = regexp.MustCompile(`^[0-9]{6}$`)

// Only the purchaser may control viewing privacy, even after a transfer.
func spacePrivacy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var b struct {
		Password, Confirm string
		Disable           bool
	}
	if !input(w, r, &b) {
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var owner string
	var wx, closed bool
	if tx.QueryRow(ctx, `SELECT owner_hash,coalesce(provider='wechat',false),s.deleted_at IS NOT NULL
 FROM orders o JOIN spaces s USING(id) WHERE id=$1 FOR UPDATE OF o,s`, id).Scan(&owner, &wx, &closed) != nil || !authorized(r, owner, wx) {
		fail(w, 403, "Denied")
		return
	}
	if closed {
		fail(w, 410, "space_deleted")
		return
	}
	action := "space_password"
	if r.Pattern == "POST /orders/{id}/delete-space" {
		if b.Confirm != "DELETE" {
			fail(w, 400, "confirmation_required")
			return
		}
		action = "space_deleted"
		// Retain just the QR-to-order binding for fulfillment and the closed notice.
		_, err = tx.Exec(ctx, `UPDATE spaces SET deleted_at=now(),manager_hash='',draft='',published='',transfer_hash=NULL,
 expires=NULL,view_hash='',view_version='',attempts=0,attempt_until=NULL WHERE id=$1`, id)
		if err == nil {
			_, err = tx.Exec(ctx, "DELETE FROM jobs WHERE oid=$1 AND kind='video'", id)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `WITH removed AS (
 DELETE FROM media WHERE oid=$1 AND kind IN ('memory','video','intro','html','audio','text') RETURNING key,backend,bucket,object_key)
 INSERT INTO media_deletions(key,backend,bucket,object_key) SELECT key,backend,bucket,object_key FROM removed`, id)
		}
	} else {
		var encoded []byte
		if b.Disable && b.Password == "" {
			action = "space_password_removed"
		} else if !b.Disable && pinDigits.MatchString(b.Password) {
			encoded, err = bcrypt.GenerateFromPassword([]byte(b.Password), bcrypt.DefaultCost)
		} else {
			fail(w, 400, "six_digits_required")
			return
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE spaces SET view_hash=$2,view_version=$3,attempts=0,attempt_until=NULL WHERE id=$1`, id, string(encoded), token(16))
		}
	}
	if err != nil || event(tx, id, action) != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	signal(id)
	send(w, M{"ok": true})
}

func view(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	var key, encoded, version string
	var deleted bool
	var phase string
	err := db.QueryRow(ctx, `SELECT coalesce(s.published,''),coalesce(s.view_hash,''),coalesce(s.view_version,''),s.deleted_at IS NOT NULL,
 coalesce(q.phase,'used') FROM (SELECT $1::text AS code) k LEFT JOIN spaces s USING(code) LEFT JOIN qr_stock q USING(code)
 WHERE s.id IS NOT NULL OR q.id IS NOT NULL`, code).Scan(&key, &encoded, &version, &deleted, &phase)
	if err != nil {
		fail(w, 404, "Not found")
		return
	}
	if deleted {
		send(w, M{"deleted": true})
		return
	}
	if phase != "used" {
		send(w, M{"inactive": true, "retired": phase == "void", "video": ""})
		return
	}
	if encoded != "" {
		if r.Method == "GET" {
			send(w, M{"locked": true})
			return
		}
		var b struct{ Password string }
		if !input(w, r, &b) {
			return
		}
		if !pinDigits.MatchString(b.Password) {
			fail(w, 400, "six_digits_required")
			return
		}
		// Reserve an attempt before hashing, so parallel requests share the same limit.
		tag, e := db.Exec(ctx, `UPDATE spaces SET
 attempts=CASE WHEN attempt_until>now() THEN attempts+1 ELSE 1 END,
 attempt_until=CASE WHEN attempt_until>now() THEN attempt_until ELSE now()+interval '5 minutes' END
 WHERE code=$1 AND deleted_at IS NULL AND view_version=$2 AND
 (attempts<8 OR attempt_until IS NULL OR attempt_until<=now())`, code, version)
		if e != nil {
			fail(w, 503, "Unavailable")
			return
		}
		if tag.RowsAffected() != 1 {
			fail(w, 429, "try_later")
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(encoded), []byte(b.Password)) != nil {
			fail(w, 403, "wrong_password")
			return
		}
		tag, e = db.Exec(ctx, "UPDATE spaces SET attempts=0,attempt_until=NULL WHERE code=$1 AND view_version=$2 AND deleted_at IS NULL", code, version)
		if e != nil || tag.RowsAffected() != 1 {
			fail(w, 409, "refresh")
			return
		}
	}
	if key == "" {
		send(w, M{"video": ""})
		return
	}
	if spaceStorageReady() {
		var id string
		if db.QueryRow(ctx, `SELECT id FROM spaces WHERE code=$1 AND view_version=$2 AND published=$3 AND deleted_at IS NULL`, code, version, key).Scan(&id) != nil {
			fail(w, 409, "refresh")
			return
		}
		g, err := externalGrant(id, key, 300)
		if err != nil {
			unavailable(w, err)
			return
		}
		u, err := bareLink(g)
		if err != nil {
			unavailable(w, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		send(w, M{"video": u})
		return
	}
	if encoded == "" {
		send(w, M{"video": videoLink(key, version)})
		return
	}
	// A protected download needs a short-lived header. The URL alone grants nothing.
	expiry := strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10)
	send(w, M{"video": public() + "/api/v1/files/" + key, "ticket": expiry + "." + sign("view:"+version+":"+key, expiry)})
}

func videoLink(key, version string) string {
	expiry := strconv.FormatInt(time.Now().Add(15*time.Minute).Unix(), 10)
	return public() + "/api/v1/files/" + key + "?expires=" + expiry + "&sig=" + sign("public:"+version+":"+key, expiry)
}
func canWatch(r *http.Request, id, key string) bool {
	if env("ADMIN_TOKEN") == "" {
		return false
	}
	var version string
	var locked bool
	if db.QueryRow(ctx, "SELECT view_version,view_hash<>'' FROM spaces WHERE id=$1 AND deleted_at IS NULL AND published=$2", id, key).Scan(&version, &locked) != nil {
		return false
	}
	expiry, sig := r.URL.Query().Get("expires"), r.URL.Query().Get("sig")
	subject := "public:" + version + ":" + key
	if locked {
		expiry, sig, _ = strings.Cut(guard(r), ".")
		subject = "view:" + version + ":" + key
	}
	n, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && n > time.Now().Unix() && same(sig, sign(subject, expiry))
}

// A durable deletion queue survives restarts and temporary storage outages.
func purgeMedia() {
	for {
		removeBatch()
		time.Sleep(10 * time.Second)
	}
}
func removeBatch() {
	rows, err := db.Query(ctx, "SELECT key,backend,bucket,object_key FROM media_deletions WHERE retry_at<=now() ORDER BY retry_at LIMIT 64")
	if err != nil {
		return
	}
	type item struct{ Key, Backend, Bucket, ObjectName string }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return
	}
	for _, v := range list {
		if erase(v.Key, v.Backend, v.Bucket, v.ObjectName) == nil {
			db.Exec(ctx, "DELETE FROM media_deletions WHERE key=$1 AND backend=$2", v.Key, v.Backend)
		} else {
			db.Exec(ctx, "UPDATE media_deletions SET retry_at=now()+interval '5 minutes' WHERE key=$1", v.Key)
		}
	}
}
func erase(key, backend, bucket, name string) error {
	if backend == "node_release" {
		return deleteRelease(bucket, name)
	}
	if !materialKey.MatchString(key) {
		return storageErr
	}
	if e := os.Remove(path(key)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	switch backend {
	case "disk":
		return nil
	case "cos":
		client, e := chinaStorage()
		if e != nil {
			return e
		}
		_, e = client.Object.Delete(ctx, "ai-print3d/"+key)
		return e
	case "s3", "pending_s3":
		if bucket == "" {
			bucket = env("S3_CENTER_BUCKET")
		}
		if name == "" {
			name = "ai-print3d/" + key
		}
		if !strings.HasPrefix(name, "ai-print3d/") {
			return storageErr
		}
		_, e := control("POST", "/v1/objects/delete", "", M{"bucket": bucket, "key": name})
		return e
	}
	return storageErr
}

// Only explicit download requests count. External reads count once at issue. Public playback tickets and
// signed preview URLs are deliberately ignored on this route.
func spaceDownload(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var id, kind string
	if !safeFile.MatchString(key) || db.QueryRow(ctx, `SELECT m.oid,m.kind FROM media m JOIN spaces s ON s.id=m.oid
 WHERE m.key=$1 AND m.kind IN ('memory','video','html') AND s.deleted_at IS NULL`, key).Scan(&id, &kind) != nil {
		fail(w, 404, "Missing")
		return
	}
	if !permit(r, id, true) {
		fail(w, 403, "Denied")
		return
	}
	if spaceStorageReady() {
		if externalFile(w, r, id, key) && r.Method == http.MethodGet {
			if _, err := db.Exec(ctx, "UPDATE spaces SET downloads=downloads+1 WHERE id=$1 AND deleted_at IS NULL", id); err == nil {
				signal(id)
			}
		}
		return
	}
	if restore(key) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	f, e := os.Open(path(key))
	if e != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() == 0 {
		fail(w, 503, "Unavailable")
		return
	}
	typ := "image/jpeg"
	if kind == "video" {
		typ = "video/mp4"
	}
	if kind == "html" {
		typ = "application/octet-stream"
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", `attachment; filename="`+kind+"-"+key+`"`)
	if r.Method == http.MethodHead {
		return
	}
	if n, e := io.Copy(w, f); e == nil && n == info.Size() && r.Context().Err() == nil {
		if _, e = db.Exec(ctx, "UPDATE spaces SET downloads=downloads+1 WHERE id=$1", id); e == nil {
			signal(id)
		}
	}
}

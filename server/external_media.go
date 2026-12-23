package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var errSyncing = errors.New("material is uploading")

func cloudGrant(bucket, name string, seconds int) (grant, error) {
	if bucket != env("S3_CENTER_BUCKET") || bucket == "" || !strings.HasPrefix(name, "ai-print3d/") {
		return grant{}, storageErr
	}
	g, err := control("POST", "/v1/objects/presign", "", M{"bucket": bucket, "key": name, "method": "GET", "expires_seconds": seconds})
	if err != nil || g.Bucket != bucket || g.Key != name || g.ObjectSize <= 0 || g.ObjectSize > maxGLBSize || !validGrant(g.Request, "GET") {
		return grant{}, storageErr
	}
	return g, nil
}

// Call only after checking access to this exact order and material.
func externalGrant(id, key string, seconds int) (grant, error) {
	var backend, bucket, name string
	if !materialKey.MatchString(key) || db.QueryRow(ctx, "SELECT backend,bucket,object_key FROM media WHERE oid=$1 AND key=$2", id, key).Scan(&backend, &bucket, &name) != nil {
		return grant{}, storageErr
	}
	if backend != "s3" {
		return grant{}, errSyncing
	}
	if bucket == "" {
		bucket = env("S3_CENTER_BUCKET")
	}
	if name == "" {
		name = "ai-print3d/" + key
	}
	return cloudGrant(bucket, name, seconds)
}

func bareLink(g grant) (string, error) {
	if len(g.Request.Headers) != 0 {
		return "", storageErr
	}
	return g.Request.URL, nil
}

func inputLink(id, key string) (string, error) {
	if !spaceStorageReady() {
		return link(key), nil
	}
	g, err := externalGrant(id, key, 900)
	if err != nil {
		return "", err
	}
	return bareLink(g)
}

func writeGrant(w http.ResponseWriter, g grant) {
	w.Header().Set("X-Print3D-Grant", "1")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	send(w, M{"url": g.Request.URL, "headers": g.Request.Headers, "method": "GET", "expires_at": g.Request.Expires, "size": g.ObjectSize})
}

func unavailable(w http.ResponseWriter, err error) {
	if errors.Is(err, errSyncing) {
		w.Header().Set("Retry-After", "3")
		fail(w, 503, "文件正在转存 S3 Center，请稍后重试")
		return
	}
	fail(w, 503, "S3 Center 暂时无法签发外链")
}

func externalFile(w http.ResponseWriter, r *http.Request, id, key string) bool {
	g, err := externalGrant(id, key, 300)
	if err != nil {
		unavailable(w, err)
		return false
	}
	if r.URL.Query().Get("external") == "1" {
		writeGrant(w, g)
		return true
	}
	target, err := bareLink(g)
	if err != nil {
		unavailable(w, err)
		return false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusTemporaryRedirect)
	return true
}

// Make an isolated working file for decoders and ffmpeg. Never cache upstream
// downloads at the permanent media path. A hard link pins in-flight local data.
func workingFile(key string) (string, func(), error) {
	if !materialKey.MatchString(key) {
		return "", nil, storageErr
	}
	tmp := path(key) + "." + token(8)
	cleanup := func() { _ = os.Remove(tmp) }
	if err := os.Link(path(key), tmp); err == nil {
		return tmp, cleanup, nil
	}
	if err := fetchStored(key, tmp); err != nil {
		cleanup()
		return "", nil, err
	}
	return tmp, cleanup, nil
}

// Only remove a local copy after checking the committed index, byte count
// and an authenticated range read. Interrupted transfers keep their input.
func verifyAndEvict(key, bucket, name string) error {
	f, err := os.Open(path(key))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if bucket == "" {
		bucket = env("S3_CENTER_BUCKET")
	}
	if name == "" {
		name = "ai-print3d/" + key
	}
	g, err := cloudGrant(bucket, name, 300)
	if err != nil || g.ObjectSize != st.Size() {
		return storageErr
	}
	req, err := http.NewRequest("GET", g.Request.URL, nil)
	if err != nil {
		return storageErr
	}
	for k, v := range g.Request.Headers {
		req.Header[k] = v
	}
	req.Header.Set("Range", "bytes=0-0")
	res, err := slow.Do(req)
	if err != nil {
		return storageErr
	}
	defer res.Body.Close()
	var a, b [1]byte
	if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-0/%d", st.Size()) {
		return storageErr
	}
	if _, err = io.ReadFull(res.Body, a[:]); err != nil {
		return storageErr
	}
	if _, err = io.ReadFull(f, b[:]); err != nil || a != b {
		return storageErr
	}
	f.Close()
	return os.Remove(path(key))
}

// Also covers files committed before this deployment. Do not scan the entire
// volume or delete files which have no verified database record.
func evictCloudFiles() {
	for {
		var key, bucket, name string
		err := db.QueryRow(ctx, `UPDATE media SET retry_at=now()+interval '5 minutes'
 WHERE key=(SELECT key FROM media WHERE backend='s3' AND NOT evicted AND retry_at<=now()
 ORDER BY retry_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING key,bucket,object_key`).Scan(&key, &bucket, &name)
		if err != nil {
			time.Sleep(5 * time.Second)
			continue
		}
		if materialKey.MatchString(key) && verifyAndEvict(key, bucket, name) == nil {
			db.Exec(ctx, "UPDATE media SET evicted=true WHERE key=$1 AND backend='s3'", key)
		}
	}
}

// A background edit or a rendered portrait needs a usable URL immediately.
// Serialize generation per immutable variant; no provider URL enters Postgres.
func publishSmall(id, kind, key string, render func(io.Writer) error) error {
	if !materialKey.MatchString(key) {
		return storageErr
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", key); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM media WHERE key=$1 AND oid=$2 AND kind=$3 AND backend='s3')", key, id, kind).Scan(&exists); err != nil || exists {
		return err
	}
	file, err := os.OpenFile(path(key), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(path(key))
	err = render(file)
	closed := file.Close()
	if err != nil || closed != nil {
		return storageErr
	}
	bucket := env("S3_CENTER_BUCKET")
	name := "ai-print3d/renders/" + hash(id)[:32] + "/" + key
	if err = s3Put(key, bucket, name, hash(bucket+"/"+name)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO media(key,oid,kind,backend,bucket,object_key,evicted) VALUES($1,$2,$3,'s3',$4,$5,true)", key, id, kind, bucket, name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The private HTML export references its matching MP4 in the same folder.
// It contains no signed URLs, passwords or links to the online space.
func videoPage(video string) string {
	return `<!doctype html><html lang="zh-CN"><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>回忆短片 · Print3D</title>
<style>body{background:#fbf8f2;color:#223b32;text-align:center;font:16px system-ui;padding:4vh 4vw}video{max-width:100%;max-height:70vh;border-radius:18px}p{font-size:14px}</style>
<main><h1>回忆短片</h1><video playsinline controls src="video-` + video + `"></video>
<p>请将本页和对应的 MP4 文件保存在同一文件夹，再打开本页播放。</p><p>Print3D · A memory for you</p></main></html>`
}

func spaceStorageReady() bool {
	return strings.HasPrefix(env("S3_CENTER_API"), "https://") && env("S3_CENTER_BUCKET") != "" && env("S3_CENTER_TOKEN") != ""
}
func storeSpaceFiles(tx pgx.Tx, id, kind, key string) (ok bool) {
	files := map[string]string{key: kind}
	defer func() {
		if !ok {
			for k := range files {
				os.Remove(path(k))
			}
		}
	}()
	var active bool
	if tx.QueryRow(ctx, "SELECT deleted_at IS NULL FROM spaces WHERE id=$1 FOR SHARE", id).Scan(&active) != nil || !active {
		return false
	}
	if kind == "video" {
		html := strings.TrimSuffix(key, ".mp4") + ".html"
		files[html] = "html"
		if os.WriteFile(path(html), []byte(videoPage(key)), 0600) != nil {
			return false
		}
	}
	for k, typ := range files {
		backend, bucket := "disk", ""
		if spaceStorageReady() {
			backend, bucket = "pending_s3", env("S3_CENTER_BUCKET")
		}
		name := "ai-print3d/spaces/" + hash(id)[:32] + "/" + k
		if _, e := tx.Exec(ctx, "INSERT INTO media(key,oid,kind,backend,bucket,object_key) VALUES($1,$2,$3,$4,$5,$6)", k, id, typ, backend, bucket, name); e != nil {
			return false
		}
	}
	return tx.Commit(ctx) == nil
}

// The database records the destination before upload. Retry the same business
// upload across restarts, rotating its idempotency key only after a confirmed abort.
func syncSpaces() {
	if !spaceStorageReady() {
		return
	}
	go evictCloudFiles()
	// Keep new previews moving while large historical models transfer.
	go func() {
		for {
			if !syncSpaceFile() {
				time.Sleep(3 * time.Second)
			}
		}
	}()
	for {
		e := queueCloudMigration()
		if e == nil {
			for syncSpaceFile() {
			}
		}
		time.Sleep(5 * time.Second)
	}
}
func queueCloudMigration() error {
	_, e := db.Exec(ctx, `UPDATE media SET backend='pending_s3',bucket=$1,object_key=coalesce(nullif(object_key,''),'ai-print3d/'||key)
 WHERE backend='disk' AND kind IN ('preview','mono','model_grid','model_view','model','refine','slice','memory','video','intro','html','audio','text','ai_reference')`, env("S3_CENTER_BUCKET"))
	return e
}
func syncSpaceFile() bool {
	var key, bucket, name, oid string
	var attempt int
	e := db.QueryRow(ctx, `UPDATE media SET retry_at=now()+interval '20 minutes'
 WHERE key=(SELECT key FROM media WHERE backend='pending_s3' AND retry_at<=now()
 ORDER BY (kind='mono') DESC,(kind='model') DESC,retry_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING key,bucket,object_key,upload_attempt,oid`).Scan(&key, &bucket, &name, &attempt, &oid)
	if e != nil {
		return false
	}
	if !materialKey.MatchString(key) {
		return false
	}
	e = s3Put(key, bucket, name, hash(bucket+"/"+name+":"+strconv.Itoa(attempt)))
	if e != nil {
		log.Printf("S3 Center upload pending: %s, attempt %d", filepath.Ext(key), attempt+1)
		inc := 0
		if errors.Is(e, abortedUpload) {
			inc = 1
		}
		db.Exec(ctx, "UPDATE media SET retry_at=now()+interval '1 minute',upload_attempt=upload_attempt+$2 WHERE key=$1", key, inc)
		return true
	}
	tag, e := db.Exec(ctx, "UPDATE media SET backend='s3',retry_at=now() WHERE key=$1 AND backend='pending_s3'", key)
	if e == nil && tag.RowsAffected() == 1 {
		signal(oid)
	}
	if e == nil && tag.RowsAffected() == 0 {
		// A deletion can commit during the upstream transfer.
		db.Exec(ctx, `INSERT INTO media_deletions(key,backend,bucket,object_key) VALUES($1,'s3',$2,$3)
 ON CONFLICT(key) DO UPDATE SET retry_at=now(),backend='s3' `, key, bucket, name)
	}
	return true
}

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// This command runs in the deployed API container via authenticated SSH.
// Only scoped, short-lived grants cross that boundary. No executable is
// written to or read from an application filesystem.
func releaseCommand(args []string) error {
	d := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10))
	for {
		var v nodeVersion
		if err := d.Decode(&v); err != nil || !v.valid() {
			return storageErr
		}
		if args[0] == "node-import" {
			if err := registerRelease(v); err != nil {
				return err
			}
			if !d.More() {
				return nil
			}
			continue
		}
		if len(args) != 2 {
			return storageErr
		}
		resp, err := releaseStep(v, args[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(resp)
	}
}

func releaseStep(v nodeVersion, action string) (M, error) {
	if !v.valid() {
		return nil, storageErr
	}
	bucket := env("S3_CENTER_BUCKET")
	name := v.object(".exe")
	if action == "publish" {
		return M{"published": v.Version}, registerRelease(v)
	}
	// Deterministic for every retry of this exact release, including a runner restart.
	if action != "prepare" && action != "complete" {
		return nil, storageErr
	}
	idem := hash(bucket + "/" + name + ":" + v.SHA)
	g, err := control("POST", "/v1/uploads", idem, M{"bucket": bucket, "key": name, "size": v.Size, "content_type": "application/octet-stream"})
	if err != nil || g.ID == "" || g.Size != v.Size {
		return nil, storageErr
	}
	if g.Status != "committed" {
		if action == "prepare" {
			if !validGrant(g.Upload, "PUT") {
				return nil, storageErr
			}
			return M{"put": g.Upload}, nil
		}
		g, err = control("POST", "/v1/uploads/"+url.PathEscape(g.ID)+"/complete", "", M{})
		if err != nil || g.Status != "committed" || g.Logical != bucket+"/"+name || g.Size != v.Size {
			return nil, storageErr
		}
	}
	grant, err := cloudGrant(bucket, name, 900)
	if err != nil || grant.ObjectSize != v.Size {
		return nil, storageErr
	}
	return M{"get": grant.Request}, nil
}

func registerRelease(v nodeVersion) error {
	if !v.valid() {
		return storageErr
	}
	b := env("S3_CENTER_BUCKET")
	g, err := cloudGrant(b, v.object(".exe"), 300)
	if err != nil || g.ObjectSize != v.Size {
		return storageErr
	}
	// Clear presentation-only fields before writing the immutable signed manifest.
	v.Published, v.Installs, v.Online, v.Tasks = 0, 0, 0, 0
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	digest := hash(string(body))
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(742822716)"); err != nil {
		return err
	}
	var prior string
	var expired bool
	if tx.QueryRow(ctx, `SELECT coalesce((SELECT manifest_sha FROM node_releases WHERE build=$1),''),
 (SELECT count(*)>=5 FROM node_releases WHERE build>$1)`, v.number()).Scan(&prior, &expired) != nil {
		return storageErr
	}
	if prior != "" && prior != digest {
		return errors.New("version already published")
	}
	if expired {
		return errors.New("release expired")
	}
	name := v.object(".json")
	if prior == "" {
		idem := hash(b + "/" + name + ":" + digest)
		if err = s3PutBody(bytes.NewReader(body), int64(len(body)), "application/json", b, name, idem); err != nil {
			return err
		}
	}
	if _, err = loadManifest(releaseIndex{build: v.number(), bucket: b, digest: digest}); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO node_releases(build,bucket,manifest_sha) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, v.number(), b, digest); err != nil {
		return err
	}
	// Retire the index and queue both cloud objects for retriable deletion atomically.
	_, err = tx.Exec(ctx, `WITH old AS (
 DELETE FROM node_releases WHERE build IN(SELECT build FROM node_releases ORDER BY build DESC OFFSET 5)
 RETURNING build,bucket)
 INSERT INTO media_deletions(key,backend,bucket,object_key)
 SELECT 'release-'||build||ext,'node_release',bucket,$1::text||'1.0.'||build||ext FROM old
 CROSS JOIN (VALUES('.json'),('.exe')) extensions(ext) ON CONFLICT DO NOTHING`, releasePrefix)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func deleteRelease(bucket, name string) error {
	v, ext, ok := strings.Cut(strings.TrimPrefix(name, releasePrefix), "1.0.")
	if !ok || v != "" || !strings.HasPrefix(name, releasePrefix) || bucket != env("S3_CENTER_BUCKET") {
		return storageErr
	}
	var n int
	var suffix string
	if _, err := fmt.Sscanf(ext, "%d.%s", &n, &suffix); err != nil || n <= 0 || (suffix != "exe" && suffix != "json") || name != fmt.Sprintf("%s1.0.%d.%s", releasePrefix, n, suffix) {
		return storageErr
	}
	_, err := control("POST", "/v1/objects/delete", "", M{"bucket": bucket, "key": name})
	return err
}

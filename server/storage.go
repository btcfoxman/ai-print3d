package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/tencentyun/cos-go-sdk-v5"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type signedRequest struct {
	Method, URL string
	Headers     http.Header
}
type grant struct {
	ID, Status      string
	Logical         string `json:"logical_key"`
	Size            int64  `json:"declared_bytes"`
	Upload, Request signedRequest
}

var storageErr = errors.New("private storage unavailable")

func control(method, route, key string, payload M) (g grant, err error) {
	root := strings.TrimSuffix(env("S3_CENTER_API"), "/")
	if !strings.HasPrefix(root, "https://") || env("S3_CENTER_TOKEN") == "" {
		return g, storageErr
	}
	var b []byte
	if payload != nil {
		b, _ = json.Marshal(payload)
	}
	r, e := http.NewRequest(method, root+route, bytes.NewReader(b))
	if e != nil {
		return g, storageErr
	}
	r.Header.Set("Authorization", "Bearer "+env("S3_CENTER_TOKEN"))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	res, e := slow.Do(r)
	if e != nil {
		return g, storageErr
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return g, storageErr
	}
	if res.StatusCode == 204 {
		return g, nil
	}
	return g, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&g)
}
func s3Put(key string) error {
	f, e := os.Open(path(key))
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() > 256<<20 {
		return storageErr
	}
	bucket := env("S3_CENTER_BUCKET")
	name := "ai-print3d/" + key
	typ := mime.TypeByExtension(filepath.Ext(key))
	if typ == "" {
		typ = "application/octet-stream"
	}
	g, e := control("POST", "/v1/uploads", hash(key), M{"bucket": bucket, "key": name, "size": info.Size(), "content_type": typ})
	if e != nil || g.ID == "" || g.Size != info.Size() {
		return storageErr
	}
	if g.Status != "committed" {
		if g.Upload.Method != "PUT" || !strings.HasPrefix(g.Upload.URL, "https://") {
			return storageErr
		}
		r, e := http.NewRequest("PUT", g.Upload.URL, f)
		if e != nil {
			return storageErr
		}
		r.ContentLength = info.Size()
		r.Header = g.Upload.Headers.Clone()
		res, e := slow.Do(r)
		if e == nil {
			res.Body.Close()
		}
		route := "/v1/uploads/" + url.PathEscape(g.ID)
		if e != nil || res.StatusCode/100 != 2 {
			control("DELETE", route, "", nil)
			return storageErr
		}
		for i := 0; i < 3; i++ {
			g, e = control("POST", route+"/complete", "", nil)
			if e == nil {
				break
			}
			time.Sleep(time.Second)
		}
	}
	if e != nil || g.Status != "committed" || g.Logical != bucket+"/"+name || g.Size != info.Size() {
		return storageErr
	}
	return nil
}
func chinaStorage() (*cos.Client, error) {
	endpoint, e := url.Parse(env("COS_URL"))
	if e != nil || endpoint.Scheme != "https" || !strings.HasSuffix(endpoint.Hostname(), ".myqcloud.com") || env("COS_SECRET_ID") == "" || env("COS_SECRET_KEY") == "" {
		return nil, storageErr
	}
	return cos.NewClient(&cos.BaseURL{BucketURL: endpoint}, &http.Client{Timeout: 3 * time.Minute, Transport: &cos.AuthorizationTransport{SecretID: env("COS_SECRET_ID"), SecretKey: env("COS_SECRET_KEY")}}), nil
}

// Local files are normalized first. The original filename is never used as a key.
func persist(id, key string) (string, error) {
	var region string
	if db.QueryRow(ctx, "SELECT region FROM orders WHERE id=$1", id).Scan(&region) != nil {
		return "", storageErr
	}
	if region == "cn" && env("COS_URL") != "" {
		c, e := chinaStorage()
		if e != nil {
			return "", e
		}
		_, e = c.Object.PutFromFile(ctx, "ai-print3d/"+key, path(key), nil)
		return "cos", e
	}
	if region == "us" && env("S3_CENTER_API") != "" {
		return "s3", s3Put(key)
	}
	return "disk", nil
}
func restore(key string) error {
	if !safeFile.MatchString(key) {
		return storageErr
	}
	if _, e := os.Stat(path(key)); e == nil {
		return nil
	}
	var backend string
	if db.QueryRow(ctx, "SELECT backend FROM media WHERE key=$1", key).Scan(&backend) != nil {
		return storageErr
	}
	temp := path(key) + "." + token(8)
	defer os.Remove(temp)
	switch backend {
	case "cos":
		c, e := chinaStorage()
		if e != nil {
			return e
		}
		if _, e = c.Object.GetToFile(ctx, "ai-print3d/"+key, temp, nil); e != nil {
			return storageErr
		}
	case "s3":
		g, e := control("POST", "/v1/objects/presign", "", M{"bucket": env("S3_CENTER_BUCKET"), "key": "ai-print3d/" + key, "method": "GET", "expires_seconds": 300})
		if e != nil || g.Request.Method != "GET" || !strings.HasPrefix(g.Request.URL, "https://") {
			return storageErr
		}
		r, e := http.NewRequest("GET", g.Request.URL, nil)
		if e != nil {
			return e
		}
		r.Header = g.Request.Headers.Clone()
		res, e := slow.Do(r)
		if e != nil {
			return storageErr
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return storageErr
		}
		f, e := os.Create(temp)
		if e != nil {
			return e
		}
		n, e := io.Copy(f, io.LimitReader(res.Body, (256<<20)+1))
		f.Close()
		if e != nil || n == 0 || n > 256<<20 {
			return storageErr
		}
	default:
		return storageErr
	}
	return os.Rename(temp, path(key))
}

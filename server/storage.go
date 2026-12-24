package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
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
	Expires     time.Time `json:"expires_at"`
}
type grant struct {
	ID, Status, Bucket, Key string
	ObjectSize              int64  `json:"size_bytes"`
	Logical                 string `json:"logical_key"`
	Size                    int64  `json:"declared_bytes"`
	Upload, Request         signedRequest
}

var storageErr = errors.New("private storage unavailable")

func control(method, route, key string, payload M) (g grant, err error) {
	return controlWith(storageSettings().token, method, route, key, payload)
}
func controlWith(credential, method, route, key string, payload M) (g grant, err error) {
	root := strings.TrimSuffix(env("S3_CENTER_API"), "/")
	if !strings.HasPrefix(root, "https://") || credential == "" {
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
	r.Header.Set("Authorization", "Bearer "+credential)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	res, e := slow.Do(r)
	if e != nil {
		return g, storageErr
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusGone && (route == "/v1/uploads" || strings.HasPrefix(route, "/v1/uploads/")) {
		return g, abortedUpload
	}
	if res.StatusCode == 404 && route == "/v1/objects/delete" {
		return g, nil
	}
	if res.StatusCode/100 != 2 {
		return g, storageErr
	}
	if res.StatusCode == 204 {
		return g, nil
	}
	return g, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&g)
}
func validGrant(s signedRequest, method string) bool {
	u, e := url.Parse(s.URL)
	return e == nil && u.Scheme == "https" && u.User == nil && u.Hostname() != "" && s.Method == method && s.Expires.After(time.Now().Add(10*time.Second))
}

var abortedUpload = errors.New("upload aborted")

func s3Put(key, bucket, name, idem string) error {
	f, e := os.Open(path(key))
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() > 256<<20 {
		return storageErr
	}
	if bucket == "" || !strings.HasPrefix(name, "ai-print3d/") {
		return storageErr
	}
	typ := mime.TypeByExtension(filepath.Ext(key))
	if typ == "" {
		typ = "application/octet-stream"
	}
	return s3PutBody(f, info.Size(), typ, bucket, name, idem)
}

func s3PutBody(f io.Reader, size int64, typ, bucket, name, idem string) error {
	g, e := control("POST", "/v1/uploads", idem, M{"bucket": bucket, "key": name, "size": size, "content_type": typ})
	if errors.Is(e, abortedUpload) {
		return e
	}
	if e != nil || g.ID == "" || g.Size != size {
		return storageErr
	}
	route := "/v1/uploads/" + url.PathEscape(g.ID)
	if g.Status == "committed" {
		g, e = control("GET", route, "", nil)
	} else {
		if !validGrant(g.Upload, "PUT") {
			return storageErr
		}
		r, e := http.NewRequest("PUT", g.Upload.URL, f)
		if e != nil {
			return storageErr
		}
		r.ContentLength = size
		r.Header = g.Upload.Headers.Clone()
		// The scheduler leases a transfer for 20 minutes. Large mesh uploads
		// can take substantially longer than a control API call.
		transfer := *slow
		transfer.Timeout = 15 * time.Minute
		res, e := transfer.Do(r)
		if e == nil {
			res.Body.Close()
		}
		if e != nil || res.StatusCode/100 != 2 {
			if _, e := control("DELETE", route, "", nil); e == nil {
				return abortedUpload
			}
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
	if e != nil || g.Status != "committed" || g.Logical != bucket+"/"+name || g.Size != size {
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
func persist(tx pgx.Tx, id, key string) (string, error) {
	var region string
	if tx.QueryRow(ctx, "SELECT region FROM orders WHERE id=$1", id).Scan(&region) != nil {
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
		return "s3", s3Put(key, env("S3_CENTER_BUCKET"), "ai-print3d/"+key, hash(key))
	}
	return "disk", nil
}
func restore(key string) error {
	if !materialKey.MatchString(key) {
		return storageErr
	}
	if _, e := os.Stat(path(key)); e == nil {
		return nil
	}
	return fetchStored(key, path(key))
}

func fetchStored(key, target string) error {
	var backend, bucket, name string
	if db.QueryRow(ctx, "SELECT backend,bucket,object_key FROM media WHERE key=$1", key).Scan(&backend, &bucket, &name) != nil {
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
		if bucket == "" {
			bucket = env("S3_CENTER_BUCKET")
		}
		if name == "" {
			name = "ai-print3d/" + key
		}
		g, e := control("POST", "/v1/objects/presign", "", M{"bucket": bucket, "key": name, "method": "GET", "expires_seconds": 300})
		if e != nil || !validGrant(g.Request, "GET") || g.Bucket != bucket || g.Key != name || g.ObjectSize <= 0 || g.ObjectSize > 256<<20 {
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
		if e != nil || n != g.ObjectSize {
			return storageErr
		}
	default:
		return storageErr
	}
	if e := os.Rename(temp, target); e != nil {
		return e
	}
	var present bool
	if e := db.QueryRow(ctx, "SELECT exists(SELECT FROM media WHERE key=$1)", key).Scan(&present); e != nil || !present {
		os.Remove(target)
		return storageErr
	}
	return nil
}

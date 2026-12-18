package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The worker and API share a private volume. Only the prepared JPEG is served,
// under a fresh name unrelated to any order or media key.
const referenceLifetime = 6 * time.Minute

var referenceName = regexp.MustCompile(`^[a-f0-9]{48}\.jpg$`)

func referencePath(name string) string {
	return filepath.Join(path("ai-references"), name)
}

func stageReference(data []byte) (string, func(), error) {
	origin := strings.TrimRight(public(), "/")
	if _, err := baseURL(origin); err != nil || len(env("ADMIN_TOKEN")) < 32 {
		return "", nil, errors.New("参考图需要配置公网 HTTPS 站点和签名密钥")
	}
	name := token(24) + ".jpg"
	file := referencePath(name)
	remove := func() { _ = os.Remove(file) }
	if os.MkdirAll(filepath.Dir(file), 0700) != nil || os.WriteFile(file, data, 0600) != nil {
		remove()
		return "", nil, errors.New("无法暂存参考图")
	}
	expires := strconv.FormatInt(time.Now().Add(referenceLifetime).Unix(), 10)
	return origin + "/api/v1/ai-reference/" + name + "?expires=" + expires + "&sig=" + sign("ai-reference:"+name, expires), remove, nil
}

func serveReference(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("key")
	q := r.URL.Query()
	expiry := q.Get("expires")
	until, err := strconv.ParseInt(expiry, 10, 64)
	now := time.Now().Unix()
	if err != nil || until <= now || until > now+int64(referenceLifetime/time.Second) || !referenceName.MatchString(name) || len(env("ADMIN_TOKEN")) < 32 || !same(q.Get("sig"), sign("ai-reference:"+name, expiry)) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, referencePath(name))
}

// Handle worker interruptions. Normal completion and failures unlink immediately.
func pruneReferences() {
	files, _ := os.ReadDir(path("ai-references"))
	for _, file := range files {
		if referenceName.MatchString(file.Name()) && file.Type().IsRegular() {
			if meta, e := file.Info(); e == nil && time.Since(meta.ModTime()) > referenceLifetime {
				_ = os.Remove(referencePath(file.Name()))
			}
		}
	}
}

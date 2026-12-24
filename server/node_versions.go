package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var nodePublicKey, _ = hex.DecodeString("14d6740ed9c5e98eae1eca0ffa1d7c8482eb38a47f3afafafbcc4ab2d2e44be7")
var nodeVersionPattern = regexp.MustCompile("^1[.]0[.][1-9][0-9]{0,8}$")

type nodeVersion struct {
	Version   string `json:"version"`
	Revision  string `json:"revision"`
	Size      int64  `json:"size"`
	SHA       string `json:"sha256"`
	Signature string `json:"signature"`
	Published int64  `json:"published"`
	Installs  int    `json:"installs"`
	Online    int    `json:"online"`
	Tasks     int    `json:"tasks"`
}

func (v nodeVersion) message() []byte {
	return []byte(fmt.Sprintf("print3d-win-x64\n%s\n%s\n%d\n%s\n", v.Version, v.Revision, v.Size, v.SHA))
}
func (v nodeVersion) number() int {
	n, _ := strconv.Atoi(strings.TrimPrefix(v.Version, "1.0."))
	return n
}

const releasePrefix = "ai-print3d/node-versions/"

func (v nodeVersion) object(ext string) string { return releasePrefix + v.Version + ext }
func (v nodeVersion) valid() bool {
	sig, err := hex.DecodeString(v.Signature)
	return err == nil && nodeVersionPattern.MatchString(v.Version) && v.Size > 0 && v.Size <= 256<<20 &&
		ed25519.Verify(nodePublicKey, v.message(), sig)
}

type releaseIndex struct {
	build          int
	bucket, digest string
	published      int64
}

func loadManifest(entry releaseIndex) (nodeVersion, error) {
	var v nodeVersion
	version := "1.0." + strconv.Itoa(entry.build)
	g, err := cloudGrant(entry.bucket, releasePrefix+version+".json", 300)
	if err != nil || g.ObjectSize > 4096 {
		return v, storageErr
	}
	req, err := http.NewRequest("GET", g.Request.URL, nil)
	if err != nil {
		return v, storageErr
	}
	req.Header = g.Request.Headers.Clone()
	res, err := slow.Do(req)
	if err != nil {
		return v, storageErr
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || res.StatusCode != 200 || int64(len(data)) != g.ObjectSize || hash(string(data)) != entry.digest ||
		json.Unmarshal(data, &v) != nil || v.Version != version || !v.valid() {
		return nodeVersion{}, storageErr
	}
	v.Published = entry.published
	return v, nil
}

// Only signed, immutable metadata is cached in memory. A new index or a
// process restart causes a fresh S3C fetch. Never persist download tickets.
var manifestCache = struct {
	sync.Mutex
	versions map[string]nodeVersion
}{}

func nodeCatalog() ([]nodeVersion, error) {
	return readCatalog(env("NODE_RELEASE_CLOUD") == "1")
}
func readCatalog(required bool) ([]nodeVersion, error) {
	rows, err := db.Query(ctx, `SELECT build,bucket,manifest_sha,extract(epoch from published)::bigint FROM node_releases ORDER BY build DESC LIMIT 5`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var index []releaseIndex
	for rows.Next() {
		var e releaseIndex
		if rows.Scan(&e.build, &e.bucket, &e.digest, &e.published) != nil {
			return nil, storageErr
		}
		index = append(index, e)
	}
	if rows.Err() != nil || len(index) == 0 && required {
		return nil, storageErr
	}
	manifestCache.Lock()
	defer manifestCache.Unlock()
	versions := make([]nodeVersion, 0, len(index))
	next := make(map[string]nodeVersion)
	for _, e := range index {
		v, ok := manifestCache.versions[e.digest]
		if !ok {
			v, err = loadManifest(e)
			if err != nil {
				return nil, err
			}
		}
		if v.number() != e.build || e.bucket != env("S3_CENTER_BUCKET") {
			return nil, storageErr
		}
		next[e.digest] = v
		versions = append(versions, v)
	}
	manifestCache.versions = next
	return versions, nil
}

func nodePolicy(versions []nodeVersion) (active, pin string, err error) {
	err = db.QueryRow(ctx, "SELECT coalesce((SELECT pinned_version FROM workshop WHERE singleton),'')").Scan(&pin)
	for _, v := range versions {
		if pin == v.Version {
			return pin, pin, err
		}
	}
	if len(versions) > 0 {
		active = versions[0].Version
	}
	return active, "", err
}

func serveNodeDownload(w http.ResponseWriter, r *http.Request, versions []nodeVersion) {
	for _, v := range versions {
		if v.Version != r.PathValue("version") {
			continue
		}
		g, err := cloudGrant(env("S3_CENTER_BUCKET"), v.object(".exe"), storageSettings().seconds)
		if err != nil || g.ObjectSize != v.Size {
			fail(w, 503, "S3C 文件暂不可用")
			return
		}
		if r.URL.Query().Get("external") == "1" {
			writeGrant(w, g)
			return
		}
		// Older signed clients explicitly reject redirects. Relay the requested
		// range, without copying the node credential or buffering to disk.
		req, err := http.NewRequestWithContext(r.Context(), "GET", g.Request.URL, nil)
		if err != nil {
			fail(w, 503, "请求失败")
			return
		}
		req.Header = g.Request.Headers.Clone()
		if req.Header == nil {
			req.Header = http.Header{}
		}
		span := r.Header.Get("Range")
		if span != "" {
			if !regexp.MustCompile("^bytes=[0-9]+-[0-9]*$").MatchString(span) {
				fail(w, 416, "Range")
				return
			}
			req.Header.Set("Range", span)
		}
		res, err := slow.Do(req)
		if err != nil {
			fail(w, 502, "下载失败")
			return
		}
		defer res.Body.Close()
		if (span == "" && res.StatusCode != 200) || (span != "" && res.StatusCode != 206) {
			fail(w, 502, "下载失败")
			return
		}
		for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
			if h := res.Header.Get(k); h != "" {
				w.Header().Set(k, h)
			}
		}
		w.Header().Set("X-Accel-Buffering", "no")
		w.Header().Set("Content-Disposition", "attachment; filename=Print3D-"+v.Version+".exe")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(res.Body, v.Size))
		return
	}
	fail(w, 404, "版本不存在")
}

func manageVersions(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	versions, err := nodeCatalog()
	if err != nil {
		fail(w, 503, "版本库暂不可用")
		return
	}
	if r.PathValue("version") != "" {
		serveNodeDownload(w, r, versions)
		return
	}
	if r.Method == "POST" {
		var b struct{ Pin *string }
		if !input(w, r, &b) {
			return
		}
		valid := b.Pin != nil && *b.Pin == ""
		for _, v := range versions {
			if b.Pin != nil && *b.Pin == v.Version {
				valid = true
			}
		}
		if !valid {
			fail(w, 400, "请选择已发布版本")
			return
		}
		if _, err = db.Exec(ctx, `INSERT INTO workshop(singleton,digest,pinned_version) VALUES(true,'',$1)
   ON CONFLICT(singleton) DO UPDATE SET pinned_version=excluded.pinned_version`, *b.Pin); err != nil {
			fail(w, 503, "版本设置失败")
			return
		}
	}
	active, pin, err := nodePolicy(versions)
	if err != nil {
		fail(w, 503, "读取版本设置失败")
		return
	}
	for i := range versions {
		v := &versions[i]
		if db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE seen>now()-interval '90 seconds'),
  (SELECT count(*) FROM node_tasks WHERE node_version=$1) FROM node_installs WHERE version=$1`, v.Version).Scan(&v.Installs, &v.Online, &v.Tasks) != nil {
			fail(w, 503, "版本统计暂不可用")
			return
		}
	}
	send(w, M{"versions": versions, "active": active, "pin": pin})
}

// Gate only new claims. Running work, reports and uploads must stay available.
func nodeUpgrade(w http.ResponseWriter, r *http.Request) bool {
	versions, err := nodeCatalog()
	if err != nil {
		fail(w, 503, "版本库暂不可用")
		return true
	}
	if r.PathValue("version") != "" {
		serveNodeDownload(w, r, versions)
		return true
	}
	if len(versions) == 0 {
		return false
	}
	version, device := r.Header.Get("X-Print3D-Version"), r.Header.Get("X-Print3D-Install")
	if !nodeVersionPattern.MatchString(version) || !uploadID.MatchString(device) {
		fail(w, 426, "请从系统配置下载并启动新版 Windows 节点")
		return true
	}
	active, _, err := nodePolicy(versions)
	if err != nil {
		fail(w, 503, "版本检查失败")
		return true
	}
	if _, err = db.Exec(r.Context(), `INSERT INTO node_installs(version,device) VALUES($1,$2)
 ON CONFLICT(version,device) DO UPDATE SET seen=now() WHERE node_installs.seen<now()-interval '20 seconds'`, version, hash(device)); err != nil {
		fail(w, 503, "登记失败")
		return true
	}
	if active != version {
		for _, v := range versions {
			if v.Version == active {
				send(w, M{"upgrade": v})
				return true
			}
		}
		fail(w, 503, "版本不可用")
		return true
	}
	return false
}

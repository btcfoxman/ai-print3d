package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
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
func (v nodeVersion) path() string { return filepath.Join(env("NODE_RELEASES"), v.Version+".exe") }

func nodeCatalog() ([]nodeVersion, error) {
	versions := []nodeVersion{}
	dir := env("NODE_RELEASES")
	if dir == "" {
		return versions, nil
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(dir, file.Name()))
		var v nodeVersion
		if e != nil || json.Unmarshal(raw, &v) != nil || !nodeVersionPattern.MatchString(v.Version) || file.Name() != v.Version+".json" {
			continue
		}
		sig, _ := hex.DecodeString(v.Signature)
		if !ed25519.Verify(nodePublicKey, v.message(), sig) {
			continue
		}
		info, e := os.Stat(v.path())
		if e != nil || !info.Mode().IsRegular() || info.Size() != v.Size {
			continue
		}
		v.Published = info.ModTime().Unix()
		versions = append(versions, v)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].number() > versions[j].number() })
	if len(versions) > 5 {
		versions = versions[:5]
	}
	if len(versions) == 0 {
		return nil, errors.New("no valid node release")
	}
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
		file, err := os.Open(v.path())
		if err != nil {
			break
		}
		defer file.Close()
		name := "Print3D-" + v.Version + ".exe"
		w.Header().Set("Content-Disposition", "attachment; filename="+name)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, time.Time{}, file)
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

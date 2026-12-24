package main

import (
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type s3Config struct {
	token    string
	override bool
	seconds  int
}

var s3Live atomic.Pointer[s3Config]

func storageSettings() s3Config {
	if v := s3Live.Load(); v != nil {
		return *v
	}
	return s3Config{token: env("S3_CENTER_TOKEN"), seconds: 900}
}

func readS3Settings() (s3Config, error) {
	var data []byte
	var ttl int
	if err := db.QueryRow(ctx, "SELECT credential,link_seconds FROM s3_settings WHERE singleton").Scan(&data, &ttl); err != nil {
		return s3Config{}, err
	}
	s := s3Config{token: env("S3_CENTER_TOKEN"), seconds: ttl}
	if len(data) > 0 {
		cipher, err := keyCipher()
		if err != nil {
			return s, err
		}
		raw, err := cipher.Open(nil, nil, data, []byte("print3d/s3c/"+env("S3_CENTER_API")))
		if err != nil {
			return s, err
		}
		s.token = string(raw)
		s.override = true
	}
	return s, nil
}

func refreshS3Settings() {
	for {
		if s, err := readS3Settings(); err == nil {
			s3Live.Store(&s)
		}
		time.Sleep(15 * time.Second)
	}
}

func testS3Settings(s s3Config) bool {
	var name string
	if db.QueryRow(ctx, `SELECT name FROM (
 SELECT 'ai-print3d/node-versions/1.0.'||build||'.json' AS name,build AS priority FROM node_releases
 UNION ALL SELECT object_key,0 FROM media WHERE backend='s3' AND bucket=$1 AND object_key LIKE 'ai-print3d/%'
 ) files ORDER BY priority DESC LIMIT 1`, env("S3_CENTER_BUCKET")).Scan(&name) != nil {
		return false
	}
	g, err := controlWith(s.token, "POST", "/v1/objects/presign", "", M{"method": "GET", "bucket": env("S3_CENTER_BUCKET"), "key": name, "expires_seconds": s.seconds})
	return err == nil && g.Bucket == env("S3_CENTER_BUCKET") && g.Key == name && g.ObjectSize > 0 && validGrant(g.Request, "GET")
}

func adminS3C(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private,no-store")
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	s, err := readS3Settings()
	if err != nil {
		fail(w, 503, "读取配置失败")
		return
	}
	checked := false
	if r.Method == "POST" {
		var in struct {
			Token       string
			Minutes     int
			Reset, Save bool
		}
		if !input(w, r, &in) {
			return
		}
		in.Token = strings.TrimSpace(in.Token)
		if in.Minutes < 1 || in.Minutes > 60 || len(in.Token) > 2048 || strings.ContainsAny(in.Token, "\r\n\t ") || in.Reset && in.Token != "" {
			fail(w, 400, "请检查令牌和链接有效期")
			return
		}
		s.seconds = in.Minutes * 60
		if in.Reset {
			s.token = env("S3_CENTER_TOKEN")
			s.override = false
		}
		if in.Token != "" {
			s.token = in.Token
			s.override = true
		}
		if !testS3Settings(s) {
			fail(w, 422, "无法签发读取链接，请检查令牌权限、对象及服务状态")
			return
		}
		checked = true
		if in.Save {
			var sealed []byte
			if s.override {
				a, err := keyCipher()
				if err != nil {
					fail(w, 503, "无法加密保存令牌")
					return
				}
				sealed = a.Seal(nil, nil, []byte(s.token), []byte("print3d/s3c/"+env("S3_CENTER_API")))
			}
			if _, err = db.Exec(ctx, "UPDATE s3_settings SET credential=$1,link_seconds=$2 WHERE singleton", sealed, s.seconds); err != nil {
				fail(w, 503, "无法保存配置")
				return
			}
			s3Live.Store(&s)
		}
	}
	var builds, objects, pending int
	if db.QueryRow(ctx, `SELECT (SELECT count(*) FROM node_releases),
 count(*) FILTER(WHERE backend='s3'),count(*) FILTER(WHERE backend='pending_s3') FROM media`).Scan(&builds, &objects, &pending) != nil {
		fail(w, 503, "统计失败")
		return
	}
	send(w, M{"endpoint": env("S3_CENTER_API"), "bucket": env("S3_CENTER_BUCKET"), "prefix": "ai-print3d/", "releases": releasePrefix,
		"configured": s.token != "", "override": s.override, "minutes": s.seconds / 60, "versions": builds, "objects": objects, "pending": pending, "checked": checked})
}

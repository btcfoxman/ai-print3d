package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const iapiBase = "https://iapi.si/v1"

type modelConfig struct {
	Text  string `json:"text"`
	Image string `json:"image"`
	Video string `json:"video"`
	key   string
}

func keyCipher() (cipher.AEAD, error) {
	if len(env("ADMIN_TOKEN")) < 32 {
		return nil, errors.New("管理令牌未配置")
	}
	digest := sha256.Sum256([]byte("print3d/iapi/v1/" + env("ADMIN_TOKEN")))
	block, err := aes.NewCipher(digest[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func models() (modelConfig, error) {
	c := modelConfig{"gpt-5.6-terra", "nano-banana-3", "omni-flash-1.2", env("IAPI_KEY")}
	var encrypted []byte
	e := db.QueryRow(ctx, "SELECT text_model,image_model,video_model,secret FROM ai_settings WHERE singleton").Scan(&c.Text, &c.Image, &c.Video, &encrypted)
	if e != nil && e != pgx.ErrNoRows {
		return c, errors.New("模型配置读取失败")
	}
	if len(encrypted) > 0 {
		g, e := keyCipher()
		if e != nil {
			return c, e
		}
		raw, e := g.Open(nil, nil, encrypted, nil)
		if e != nil {
			return c, errors.New("请重新配置 IAPI 密钥")
		}
		c.key = string(raw)
	}
	return c, nil
}
func adminAI(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	c, err := models()
	if r.Method == "POST" {
		var b struct {
			Text, Image, Video, Key string
			Save                    bool
		}
		if !input(w, r, &b) {
			return
		}
		if strings.TrimSpace(b.Key) != "" {
			c.key = strings.TrimSpace(b.Key)
			err = nil
		}
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		c.Text, c.Image, c.Video = strings.TrimSpace(b.Text), strings.TrimSpace(b.Image), strings.TrimSpace(b.Video)
		var available struct{ Data []struct{ ID string } }
		if err = c.json("模型列表", "/models", nil, &available); err != nil {
			fail(w, 502, err.Error())
			return
		}
		ids := map[string]bool{}
		for _, v := range available.Data {
			ids[v.ID] = true
		}
		for k, v := range map[string]string{"文本": c.Text, "图像": c.Image, "视频": c.Video} {
			if v == "" || !ids[v] {
				fail(w, 400, k+"模型不可用，请核对模型 ID 与密钥权限")
				return
			}
		}
		if b.Save {
			var secret []byte
			if strings.TrimSpace(b.Key) != "" {
				g, e := keyCipher()
				if e != nil {
					fail(w, 503, e.Error())
					return
				}
				secret = g.Seal(nil, nil, []byte(c.key), nil)
			}
			_, e := db.Exec(ctx, `INSERT INTO ai_settings(singleton,text_model,image_model,video_model,secret) VALUES(true,$1,$2,$3,$4)
    ON CONFLICT(singleton) DO UPDATE SET text_model=$1,image_model=$2,video_model=$3,secret=coalesce($4,ai_settings.secret)`, c.Text, c.Image, c.Video, secret)
			if e != nil {
				fail(w, 503, "保存失败")
				return
			}
		}
	}
	send(w, M{"base": iapiBase, "models": c, "configured": err == nil && c.key != "", "verified": r.Method == "POST"})
}

var aiClient = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c modelConfig) call(label, endpoint, ctype string, body io.Reader) (*http.Response, error) {
	if c.key == "" {
		return nil, errors.New("未配置 IAPI 密钥")
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequest(method, iapiBase+endpoint, body)
	if e != nil {
		return nil, errors.New("接口配置错误")
	}
	req.Header.Set("User-Agent", "Print3D/1.0 (+https://3d.kuaxixing.com)")
	req.Header.Set("Authorization", "Bearer "+c.key)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, e := aiClient.Do(req)
	if e != nil {
		return nil, errors.New(label + "接口连接失败或超时")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, fmt.Errorf("%s接口 HTTP %d", label, res.StatusCode)
	}
	return res, nil
}
func (c modelConfig) json(label, endpoint string, params M, result any) error {
	var body io.Reader
	if params != nil {
		data, _ := json.Marshal(params)
		body = bytes.NewReader(data)
	}
	res, e := c.call(label, endpoint, "application/json", body)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(result) != nil {
		return errors.New(label + "响应格式错误")
	}
	return nil
}

func (c modelConfig) prompt(task string) (string, error) {
	var result struct {
		Choices []struct{ Message struct{ Content string } }
	}
	err := c.json("文本", "/chat/completions", M{"model": c.Text, "messages": []M{{"role": "user", "content": task + " Return only an English visual prompt under 90 words."}}}, &result)
	if err != nil {
		return "", err
	}
	if len(result.Choices) == 0 {
		return "", errors.New("文本模型未返回提示词")
	}
	text := strings.TrimSpace(result.Choices[0].Message.Content)
	if text == "" || len(text) > 3000 {
		return "", errors.New("提示词为空或过长")
	}
	return text, nil
}

// Result URLs can point at provider CDNs. Never forward the API key, follow
// redirects to internal hosts or let a second DNS lookup change the address.
var assetClient = &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{
	DialContext: func(c context.Context, network, addr string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(addr)
		if e != nil || port != "443" {
			return nil, errors.New("invalid CDN port")
		}
		ips, e := net.DefaultResolver.LookupIPAddr(c, host)
		if e != nil {
			return nil, e
		}
		dialer := net.Dialer{Timeout: 10 * time.Second}
		for _, ip := range ips {
			if !ip.IP.IsGlobalUnicast() || ip.IP.IsPrivate() || ip.IP.IsLoopback() || ip.IP.IsLinkLocalUnicast() {
				continue
			}
			if conn, e := dialer.DialContext(c, network, net.JoinHostPort(ip.IP.String(), port)); e == nil {
				return conn, nil
			}
		}
		return nil, errors.New("invalid CDN host")
	},
}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 3 || r.URL.Scheme != "https" || r.URL.User != nil {
		return http.ErrUseLastResponse
	}
	return nil
}}

func aiAsset(raw string) (io.ReadCloser, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return nil, errors.New("无效的生成结果地址")
	}
	r, e := assetClient.Get(raw)
	if e != nil {
		return nil, errors.New("无法下载生成结果")
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, errors.New("生成结果下载失败")
	}
	return r.Body, nil
}

// The edit API accepts a single image. Keep every angle on one reference sheet.
func referenceImage(photos []string) ([]byte, error) {
	for _, k := range photos {
		if !safeFile.MatchString(k) || !strings.HasSuffix(k, ".jpg") || restore(k) != nil {
			return nil, errors.New("参考照片不可用")
		}
	}
	if len(photos) == 1 {
		data, e := os.ReadFile(path(photos[0]))
		if e != nil {
			return nil, errors.New("无法读取参考照片")
		}
		return data, nil
	}
	args := []string{"-nostdin", "-loglevel", "error", "-filter_complex_threads", "1"}
	var filters, inputs string
	for i, k := range photos {
		args = append(args, "-i", path(k))
		filters += fmt.Sprintf("[%d:v]scale=768:1024:force_original_aspect_ratio=decrease,pad=768:1024:(ow-iw)/2:(oh-ih)/2:white,setsar=1[ref%d];", i, i)
		inputs += fmt.Sprintf("[ref%d]", i)
	}
	args = append(args, "-filter_complex", filters+inputs+fmt.Sprintf("hstack=inputs=%d", len(photos)), "-frames:v", "1", "-q:v", "2", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
	timeout, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	data, e := exec.CommandContext(timeout, "ffmpeg", args...).Output()
	if e != nil || len(data) == 0 {
		return nil, errors.New("多角度照片合成失败")
	}
	return data, nil
}

func (c modelConfig) edit(photos []string, style string) (string, error) {
	if len(photos) < 1 || len(photos) > 3 {
		return "", errors.New("请上传 1–3 张照片")
	}
	reference, e := referenceImage(photos)
	if e != nil {
		return "", e
	}
	prompt, e := c.prompt("Describe studio lighting and composition for a single 3D printable " + style + " full-body portrait figurine. No other subjects or background objects.")
	if e != nil {
		return "", e
	}
	prompt = "Use the reference photos of ONE person. Preserve the subject's likeness, hairstyle and clothing. Create one full-body " + style + " figurine, front facing, in color. Connected sturdy limbs, plain background. No text, base, split panels or collage. " + prompt
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for k, v := range map[string]string{"model": c.Image, "prompt": prompt, "n": "1", "resolution": "1k", "response_format": "b64_json"} {
		form.WriteField(k, v)
	}
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="portrait.jpg"`}, "Content-Type": {"image/jpeg"}})
	if err != nil {
		return "", errors.New("参考照片编码失败")
	}
	part.Write(reference)
	form.Close()
	res, err := c.call("图像", "/images/edits", form.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			URL string
			B64 string `json:"b64_json"`
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&out) != nil || len(out.Data) == 0 {
		return "", errors.New("图像接口未返回预览")
	}
	var image []byte
	if out.Data[0].B64 != "" {
		b := out.Data[0].B64
		if strings.HasPrefix(b, "data:") {
			_, b, _ = strings.Cut(b, ",")
		}
		image, err = base64.StdEncoding.DecodeString(b)
	} else {
		stream, e := aiAsset(out.Data[0].URL)
		if e != nil {
			return "", e
		}
		defer stream.Close()
		image, err = io.ReadAll(io.LimitReader(stream, 24<<20))
	}
	key := token(20) + ".jpg"
	if err != nil || !normalize(image, key) {
		return "", errors.New("预览图片无法解码")
	}
	return key, nil
}

var taskID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,199}$`)

type videoTask struct {
	ID, Status, URL string
	Task            string `json:"task_id"`
	Video           string `json:"video_url"`
}

func (c modelConfig) intro(j *job, dst string) error {
	var v videoTask
	if j.External == "" {
		prompt, e := c.prompt("Compose a quiet cinematic opening shot for a personal photo album. A white porcelain flower unfolds in warm sunlight over an ivory tabletop. No people, text, logos or voices. Vertical composition.")
		if e != nil {
			return e
		}
		if e = c.json("视频", "/videos", M{"model": c.Video, "prompt": prompt, "duration": 5, "resolution": "720p"}, &v); e != nil {
			return e
		}
		if v.ID == "" {
			v.ID = v.Task
		}
		if !taskID.MatchString(v.ID) {
			return errors.New("视频接口未返回任务编号")
		}
		j.External = v.ID
		if _, e = db.Exec(ctx, "UPDATE jobs SET external_id=$2 WHERE id=$1", j.ID, j.External); e != nil {
			return errors.New("保存视频任务失败")
		}
	}
	if !taskID.MatchString(j.External) {
		return errors.New("视频任务编号错误")
	}
	endpoint := "/videos/" + url.PathEscape(j.External)
	for i := 0; i < 100; i++ {
		v = videoTask{}
		if e := c.json("视频进度", endpoint, nil, &v); e != nil {
			return e
		}
		switch v.Status {
		case "completed", "succeeded":
			var source io.ReadCloser
			u := v.Video
			if u == "" {
				u = v.URL
			}
			var err error
			if u != "" {
				source, err = aiAsset(u)
			} else {
				res, e := c.call("视频下载", endpoint+"/content", "", nil)
				if e != nil {
					return e
				}
				source = res.Body
			}
			if err != nil {
				return err
			}
			defer source.Close()
			f, e := os.Create(dst)
			if e != nil {
				return errors.New("视频暂存失败")
			}
			n, e := io.Copy(f, io.LimitReader(source, 64<<20))
			f.Close()
			if e != nil || n < 512 || n >= 64<<20 {
				return errors.New("片头下载不完整")
			}
			return nil
		case "failed", "cancelled", "canceled", "error":
			return errors.New("视频任务失败")
		}
		time.Sleep(6 * time.Second)
	}
	return errors.New("视频任务等待超时")
}

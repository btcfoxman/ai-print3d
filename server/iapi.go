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
	"image/jpeg"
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
	Text      string `json:"text"`
	Image     string `json:"image"`
	Video     string `json:"video"`
	base, key string
	engine    string
	jobID     int64
	plan      map[string]aiStep
}

func baseURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Scheme != "https" || u.User != nil || !strings.Contains(u.Hostname(), ".") || u.Port() != "" && u.Port() != "443" || strings.ContainsAny(raw, "?#%") || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "//") || strings.HasSuffix(u.Hostname(), ".local") {
		return "", errors.New("请输入公网 HTTPS 接口地址，不含凭据、参数或片段")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !publicIP(ip) {
		return "", errors.New("不能使用内网地址")
	}
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}
func publicIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	// Exclude shared address space, including cloud metadata services.
	v := ip.To4()
	return v == nil || v[0] != 100 || v[1] < 64 || v[1] >= 128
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

const aiidBase = aiidOrigin + "/v1"

func activeModels() (modelConfig, error) {
	var provider string
	if err := db.QueryRow(ctx, "SELECT provider FROM model_settings WHERE singleton").Scan(&provider); err != nil {
		return modelConfig{}, err
	}
	return modelsFor(provider)
}

func modelsFor(provider string) (modelConfig, error) {
	switch provider {
	case "", "iapi":
		return models()
	case "aiid":
		c := modelConfig{base: aiidBase, key: env("AIID_KEY")}
		err := db.QueryRow(ctx, "SELECT aiid_text,aiid_image,aiid_video FROM model_settings WHERE singleton").Scan(&c.Text, &c.Image, &c.Video)
		if err != nil {
			return c, errors.New("AIID 配置读取失败")
		}
		return c, nil
	default:
		return modelConfig{}, errors.New("未知模型服务")
	}
}

func models() (modelConfig, error) {
	c := modelConfig{Text: "gpt-5.6-terra", Image: "nano-banana-3", Video: "omni-flash-1.2", base: iapiBase, key: env("IAPI_KEY")}
	if raw := env("IAPI_BASE_URL"); raw != "" {
		c.base = raw
	}
	var encrypted []byte
	e := db.QueryRow(ctx, "SELECT text_model,image_model,video_model,base_url,secret FROM ai_settings WHERE singleton").Scan(&c.Text, &c.Image, &c.Video, &c.base, &encrypted)
	if e != nil && e != pgx.ErrNoRows {
		return c, errors.New("模型配置读取失败")
	}
	if clean, err := baseURL(c.base); err != nil {
		return c, err
	} else {
		c.base = clean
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
	var active string
	if db.QueryRow(ctx, "SELECT provider FROM model_settings WHERE singleton").Scan(&active) != nil {
		fail(w, 503, "模型配置读取失败")
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = active
	}
	if provider != "aiid" && provider != "iapi" {
		fail(w, 400, "未知模型服务")
		return
	}
	c, err := modelsFor(provider)
	if r.Method == "POST" {
		var b struct {
			Text, Image, Video, Key string
			Base                    *string
			Save                    bool
		}
		if !input(w, r, &b) {
			return
		}
		if provider == "aiid" && (b.Key != "" || b.Base != nil && *b.Base != aiidBase) {
			fail(w, 400, "AIID 仅使用服务器配置的地址和密钥")
			return
		}
		if b.Base != nil {
			clean, e := baseURL(*b.Base)
			if e != nil {
				fail(w, 400, e.Error())
				return
			}
			if clean != c.base && strings.TrimSpace(b.Key) == "" {
				fail(w, 400, "更改接口地址时请重新填写对应密钥")
				return
			}
			c.base = clean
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
			tx, e := db.Begin(ctx)
			if e != nil {
				fail(w, 503, "保存失败")
				return
			}
			defer tx.Rollback(ctx)
			if provider == "aiid" {
				if _, e = tx.Exec(ctx, "UPDATE model_settings SET provider='aiid',aiid_text=$1,aiid_image=$2,aiid_video=$3 WHERE singleton", c.Text, c.Image, c.Video); e != nil {
					fail(w, 503, "保存失败")
					return
				}
			} else {
				var secret []byte
				if strings.TrimSpace(b.Key) != "" {
					g, e := keyCipher()
					if e != nil {
						fail(w, 503, e.Error())
						return
					}
					secret = g.Seal(nil, nil, []byte(c.key), nil)
				}
				tag, e := tx.Exec(ctx, `INSERT INTO ai_settings(singleton,text_model,image_model,video_model,secret,base_url) VALUES(true,$1,$2,$3,$4,$5)
    ON CONFLICT(singleton) DO UPDATE SET text_model=$1,image_model=$2,video_model=$3,secret=coalesce($4,ai_settings.secret),base_url=$5 WHERE ai_settings.base_url=$5 OR $4 IS NOT NULL`, c.Text, c.Image, c.Video, secret, c.base)
				if e != nil || tag.RowsAffected() != 1 {
					fail(w, 503, "保存失败")
					return
				}
				if _, e = tx.Exec(ctx, "UPDATE model_settings SET provider='iapi' WHERE singleton"); e != nil {
					fail(w, 503, "保存失败")
					return
				}
			}
			if tx.Commit(ctx) != nil {
				fail(w, 503, "保存失败")
				return
			}
			active = provider
		}
	}
	send(w, M{"active": active, "provider": provider, "base": c.base, "models": c, "configured": err == nil && c.key != "", "verified": r.Method == "POST"})
}

var aiClient = &http.Client{Transport: publicTransport, Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c modelConfig) call(label, endpoint, ctype string, body io.Reader, options, prompt string, decode func([]byte) error) error {
	if _, err := baseURL(c.base); err != nil {
		return err
	}
	if c.key == "" {
		return errors.New("未配置 AI 服务密钥")
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequest(method, c.base+endpoint, body)
	if e != nil {
		return errors.New("接口配置错误")
	}
	req.Header.Set("User-Agent", "Print3D/1.0 (+https://3d.kuaxixing.com)")
	req.Header.Set("Authorization", "Bearer "+c.key)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	a := aiRecord{jobID: c.jobID, operation: label, endpoint: endpoint, options: options, prompt: prompt}
	switch label {
	case "文本", "正面检查":
		kind := "text"
		if label == "正面检查" {
			kind = "front"
		}
		a.system = c.step(kind, actionInput{}).System
		a.model = c.Text
	case "图像", "白模":
		a.model = c.Image
	case "图像进度", "白模进度":
		a.model = c.Image
		a.endpoint = "/responses/{id}"
	case "视频":
		a.model = c.Video
		p := c.step("video", actionInput{})
		a.duration = p.Duration
		a.options = fmt.Sprintf("%s · %d s · %s", p.Resolution, p.Duration, p.Ratio)
	case "视频进度":
		a.model = c.Video
		a.endpoint = "/videos/{id}"
	case "视频下载":
		a.model = c.Video
		a.endpoint = "/videos/{id}/content"
	}
	if c.base == aiidBase {
		a.endpoint = "/v1" + a.endpoint
	}
	return a.run(aiClient, req, decode)
}

type completion struct {
	Choices []struct{ Message struct{ Content string } }
}

func (c modelConfig) json(label, endpoint string, params M, result any) error {
	var body io.Reader
	if params != nil {
		data, _ := json.Marshal(params)
		body = bytes.NewReader(data)
	}
	prompt, _ := params["prompt"].(string)
	if messages, ok := params["messages"].([]M); ok && len(messages) > 0 {
		prompt, _ = messages[len(messages)-1]["content"].(string)
	}
	return c.call(label, endpoint, "application/json", body, "", prompt, func(raw []byte) error {
		if json.Unmarshal(raw, result) != nil {
			return errors.New(label + "响应格式错误")
		}
		switch v := result.(type) {
		case *completion:
			if len(v.Choices) == 0 || strings.TrimSpace(v.Choices[0].Message.Content) == "" || len(v.Choices[0].Message.Content) > 3000 {
				return errors.New("文本模型的提示词为空或过长")
			}
		case *videoTask:
			if label == "视频" && !taskID.MatchString(v.ID) && !taskID.MatchString(v.Task) {
				return errors.New("视频接口未返回任务编号")
			}
			if label == "视频进度" && v.Status == "" {
				return errors.New("视频进度未返回任务状态")
			}
		}
		return nil
	})
}

func (c modelConfig) prompt() (string, error) {
	var result completion
	p := c.step("text", actionInput{})
	err := c.json("文本", "/chat/completions", p.chat(c.Text, p.Prompt), &result)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Choices[0].Message.Content), nil
}

// Result URLs can point at provider CDNs. Never forward the API key, follow
// redirects to internal hosts or let a second DNS lookup change the address.
var publicTransport = &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true,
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
			if !publicIP(ip.IP) {
				continue
			}
			if conn, e := dialer.DialContext(c, network, net.JoinHostPort(ip.IP.String(), port)); e == nil {
				return conn, nil
			}
		}
		return nil, errors.New("invalid CDN host")
	},
}
var assetClient = &http.Client{Timeout: 3 * time.Minute, Transport: publicTransport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 3 || r.URL.Scheme != "https" || r.URL.User != nil {
		return http.ErrUseLastResponse
	}
	return nil
}}

func assetRequest(c context.Context, raw string) (*http.Request, error) {
	req, e := http.NewRequestWithContext(c, http.MethodGet, raw, nil)
	if e != nil || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Hostname() == "" {
		return nil, errors.New("无效的生成结果地址")
	}
	return req, nil
}

func aiAsset(raw string) (io.ReadCloser, error) {
	req, e := assetRequest(ctx, raw)
	if e != nil {
		return nil, e
	}
	r, e := assetClient.Do(req)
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
	paths := make([]string, 0, len(photos))
	for _, k := range photos {
		if !safeFile.MatchString(k) || !strings.HasSuffix(k, ".jpg") {
			return nil, errors.New("参考照片不可用")
		}
		file, release, err := workingFile(k)
		if err != nil {
			return nil, errors.New("参考照片不可用")
		}
		defer release()
		paths = append(paths, file)
	}
	if len(photos) == 1 {
		data, e := os.ReadFile(paths[0])
		if e != nil {
			return nil, errors.New("无法读取参考照片")
		}
		return data, nil
	}
	args := []string{"-nostdin", "-loglevel", "error", "-filter_complex_threads", "1"}
	var filters, inputs string
	for i, k := range paths {
		args = append(args, "-threads", "1", "-i", k)
		filters += fmt.Sprintf("[%d:v]scale=768:1024:force_original_aspect_ratio=decrease,pad=768:1024:(ow-iw)/2:(oh-ih)/2:white,setsar=1[ref%d];", i, i)
		inputs += fmt.Sprintf("[ref%d]", i)
	}
	layout := fmt.Sprintf("hstack=inputs=%d", len(photos))
	if len(photos) > 3 {
		cols := (len(photos) + 1) / 2
		cells := make([]string, len(photos))
		for i := range cells {
			cells[i] = fmt.Sprintf("%d_%d", 768*(i%cols), 1024*(i/cols))
		}
		layout = fmt.Sprintf("xstack=inputs=%d:layout=%s:fill=white", len(photos), strings.Join(cells, "|"))
	}
	args = append(args, "-filter_complex", filters+inputs+layout, "-frames:v", "1", "-q:v", "2", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
	timeout, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	data, e := exec.CommandContext(timeout, "ffmpeg", args...).Output()
	if e != nil || len(data) == 0 {
		return nil, errors.New("多角度照片合成失败")
	}
	return data, nil
}

func (c modelConfig) edit(j *job) (string, error) {
	u, _ := url.Parse(c.base)
	background := c.Image == "nano-banana-3" && (u.Hostname() == "api.iapi.si" || u.Hostname() == "iapi.si" || c.base == aiidBase)
	if j.External != "" {
		if !background {
			return "", errors.New("图像任务已提交，请检查任务原有的服务商配置")
		}
		return c.waitPreview(j.External, j.imageOperation())
	}
	if j.Kind == "model_grid" {
		return c.generateGrid(j, background)
	}
	if j.Kind == "mono" {
		reference, err := j.whiteReference()
		if err != nil {
			return "", err
		}
		return c.requestImage(j, background, reference, c.step("mono", j.Input).instruction(), fmt.Sprintf("%d 人 · 白模 · 含底座彩图 · 1:1", j.Input.People))
	}
	photos := j.Input.Photos
	people := j.Input.People
	if people == 0 {
		people = 1
	} // Jobs queued before group products.
	if !validPortraitCount(people, len(photos)) {
		return "", errors.New("单人款需 1–3 张照片，多人款需一张合照或每人一张单人照")
	}
	reference, e := referenceImage(photos)
	if e != nil {
		return "", e
	}
	step := c.step("preview", j.Input)
	reference, e = previewJPEG(reference, step.Edge)
	if e != nil {
		return "", e
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(reference))
	if err != nil {
		return "", errors.New("无法解析 JPEG 参考图")
	}
	prompt := step.instruction()
	details := fmt.Sprintf("%d 人 · %d 张 · image/jpeg · %d×%d · %d B", people, len(photos), cfg.Width, cfg.Height, len(reference))
	return c.requestImage(j, background, reference, prompt, details)
}

func (j *job) imageOperation() string {
	if j.Kind == "mono" {
		return "白模"
	}
	return "图像"
}

func (c modelConfig) requestImage(j *job, background bool, reference []byte, prompt, details string) (string, error) {
	p := c.step(j.Kind, j.Input)
	if p.Edge > 0 && j.Kind != "preview" {
		var err error
		reference, err = previewJPEG(reference, p.Edge)
		if err != nil {
			return "", err
		}
	}
	details += " · " + p.Resolution
	if background {
		return c.submitPreview(j, reference, prompt, details)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// IAPI's si-image parser rejects b64_json before it submits an edit.
	// Request a URL but keep uploading the private JPEG directly.
	fields := map[string]string{"model": c.Image, "prompt": prompt, "n": "1", "resolution": p.Resolution, "response_format": "url"}
	fields["aspect_ratio"] = p.Ratio
	for k, v := range fields {
		form.WriteField(k, v)
	}
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="portrait.jpg"`}, "Content-Type": {"image/jpeg"}})
	if err != nil {
		return "", errors.New("参考照片编码失败")
	}
	part.Write(reference)
	form.Close()
	options := "multipart · " + details + " · response_format=url"
	key := token(20) + ".jpg"
	err = c.call(j.imageOperation(), "/images/edits", form.FormDataContentType(), &body, options, prompt, func(raw []byte) error {
		var err error
		var out struct {
			Data []struct {
				URL string
				B64 string `json:"b64_json"`
			}
		}
		if json.Unmarshal(raw, &out) != nil || len(out.Data) == 0 {
			return errors.New("图像接口未返回预览")
		}
		var image []byte
		if out.Data[0].B64 != "" {
			b := out.Data[0].B64
			if strings.HasPrefix(b, "data:") {
				_, b, _ = strings.Cut(b, ",")
			}
			image, err = base64.StdEncoding.DecodeString(b)
		} else {
			return downloadPreview(out.Data[0].URL, key)
		}

		if err != nil || !normalize(image, key) {
			return errors.New("预览图片无法解码")
		}
		return nil
	})
	if err != nil {
		return "", err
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
		p := c.step("video", j.Input)
		prompt := p.instruction()
		if strings.Contains(prompt, "{{description}}") {
			description, e := c.prompt()
			if e != nil {
				return e
			}
			if unsafeInstruction.MatchString(description) || strings.Contains(description, c.key) {
				return errors.New("片头文案包含敏感内容")
			}
			prompt = strings.ReplaceAll(prompt, "{{description}}", description)
		}
		if c.plan != nil {
			if tag, e := db.Exec(ctx, `UPDATE jobs SET ai_plan=jsonb_set(ai_plan,'{video,rendered}',to_jsonb($2::text)) WHERE id=$1 AND state='running' AND retry_count=$3`, j.ID, prompt, j.Retries); e != nil || tag.RowsAffected() != 1 {
				return errors.New("无法记录片头文案")
			}
		}
		params := M{"model": c.Video, "prompt": prompt, "duration": p.Duration, "resolution": p.Resolution}
		if p.Ratio != "auto" {
			params["ratio"] = p.Ratio
		}
		if e := c.json("视频", "/videos", params, &v); e != nil {
			return e
		}
		if v.ID == "" {
			v.ID = v.Task
		}
		if !taskID.MatchString(v.ID) {
			return errors.New("视频接口未返回任务编号")
		}
		j.External = v.ID
		if tag, saveErr := db.Exec(ctx, "UPDATE jobs SET external_id=$2,updated=now() WHERE id=$1 AND state='running' AND external_id='' AND retry_count=$3", j.ID, j.External, j.Retries); saveErr != nil || tag.RowsAffected() != 1 {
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
				return c.call("视频下载", endpoint+"/content", "", nil, "", "", func(data []byte) error {
					if len(data) < 512 || len(data) >= 64<<20 {
						return errors.New("片头下载不完整")
					}
					if os.WriteFile(dst, data, 0600) != nil {
						return errors.New("视频暂存失败")
					}
					return nil
				})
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

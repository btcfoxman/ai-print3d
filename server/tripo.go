package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

const aiidOrigin = "https://api.aiid.edu.kg"
const model3D = "sd3d-3.0"
const modelEndpoint = "/v3/generation/image-to-model"

var sideViews = []string{"back", "left", "right", "top", "bottom"}

func validViews(views map[string]string) bool {
	seen := map[string]bool{}
	for side, key := range views {
		if !slices.Contains(sideViews, side) || seen[key] || !safeFile.MatchString(key) || !strings.HasSuffix(key, ".jpg") {
			return false
		}
		seen[key] = true
	}
	return true
}

// A model can only use a crop recorded for this exact direction on the
// approved order. Resolve short-lived URLs only at submission time.
func (j *job) modelRequest() (M, error) {
	if !validViews(j.Input.Views) {
		return nil, errors.New("建模视角无效")
	}
	front, err := j.whiteFront()
	if err != nil {
		return nil, err
	}
	body := M{"model": model3D, "input": link(front)}
	if len(j.Input.Views) == 0 {
		return body, nil
	}
	images := map[string]string{"front": link(front)}
	for side, key := range j.Input.Views {
		var bucket, name string
		err = db.QueryRow(ctx, `SELECT m.bucket,m.object_key FROM media m JOIN orders o ON o.id=m.oid
         WHERE o.id=$1 AND o.stage='modeling' AND o.preview=$2 AND m.key=$3 AND m.kind='model_view' AND m.backend='s3'
           AND o.snapshot->'views'->>($4::text)=m.key AND (o.snapshot->'directions') ? ($4::text)`,
			j.Oid, j.Input.Preview, key, side).Scan(&bucket, &name)
		if err != nil || bucket == "" || !strings.HasPrefix(name, "ai-print3d/models/") {
			return nil, errors.New("视图未存储或与订单不符")
		}
		g, e := control("POST", "/v1/objects/presign", "", M{"bucket": bucket, "key": name, "method": "GET", "expires_seconds": 900})
		if e != nil || !validGrant(g.Request, "GET") || g.Bucket != bucket || g.Key != name || g.ObjectSize <= 0 || g.ObjectSize > 24<<20 {
			return nil, errors.New("无法获取 S3 视图链接")
		}
		if len(g.Request.Headers) == 0 && g.Request.Expires.After(time.Now().Add(time.Minute)) {
			images[side] = g.Request.URL
		} else {
			// A URL-only consumer cannot supply the signed headers.
			images[side] = link(key)
		}
	}
	body["input"] = images
	return body, nil
}

type modelTask struct {
	ID      string `json:"task_id"`
	Status  string `json:"status"`
	Message string `json:"error_message"`
	Output  struct {
		URL string `json:"model_url"`
	} `json:"output"`
}

func (c modelConfig) modelCall(id string, body M, count int) (modelTask, error) {
	var task modelTask
	var content io.Reader
	rec := aiRecord{jobID: c.jobID, operation: "建模提交", model: model3D, endpoint: modelEndpoint, options: fmt.Sprintf("%d 视图 · GLB", count)}
	endpoint, method := modelEndpoint, http.MethodPost
	if id != "" {
		if !taskID.MatchString(id) {
			return task, errors.New("建模任务编号无效")
		}
		rec.operation, rec.endpoint = "建模进度", "/v3/tasks/{task_id}"
		endpoint, method = "/v3/tasks/"+id, http.MethodGet
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			return task, errors.New("建模输入无效")
		}
		content = bytes.NewReader(raw)
	}
	if c.key == "" {
		return task, errors.New("未配置建模密钥")
	}
	req, err := http.NewRequest(method, aiidOrigin+endpoint, content)
	if err != nil {
		return task, errors.New("建模接口地址错误")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if content != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	err = rec.run(aiClient, req, func(raw []byte) error {
		var response struct {
			Code *int      `json:"code"`
			Data modelTask `json:"data"`
		}
		if json.Unmarshal(raw, &response) != nil || response.Code == nil {
			return errors.New("建模响应格式错误")
		}
		task = response.Data
		if *response.Code != 0 {
			_, msg, _ := providerError(raw, c.key, "")
			if msg == "" {
				msg = cleanMessage(task.Message, c.key)
			}
			return fmt.Errorf("建模接口异常 %d · %s", *response.Code, msg)
		}
		if !taskID.MatchString(task.ID) || id != "" && task.ID != id {
			return errors.New("建模任务编号缺失或不匹配")
		}
		if id == "" {
			return nil
		}
		switch task.Status {
		case "queued", "running":
			return nil
		case "success":
			if task.Output.URL == "" {
				return errors.New("建模结果缺少 GLB 下载地址")
			}
			return nil
		case "failed", "cancelled":
			return fmt.Errorf("%w · %s · %s", errTaskFailed, task.Status, cleanMessage(task.Message, c.key))
		default:
			return errors.New("建模任务状态无效")
		}
	})
	return task, err
}

// Validate the binary container before registration. The mesh itself is
// checked on the workstation after applying the scene's transforms.
func downloadGLB(rawURL string) (string, error) {
	stream, err := aiAsset(rawURL)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	var header [20]byte
	if _, err = io.ReadFull(stream, header[:]); err != nil {
		return "", errors.New("GLB 文件不完整")
	}
	u := binary.LittleEndian.Uint32
	size := int64(u(header[8:12]))
	metaSize := int64(u(header[12:16]))
	if string(header[:4]) != "glTF" || u(header[4:8]) != 2 || size > 256<<20 || size%4 != 0 || metaSize < 4 || metaSize > 16<<20 || metaSize%4 != 0 || size < metaSize+32 || string(header[16:]) != "JSON" {
		return "", errors.New("无效的 GLB 2.0 文件或超出大小限制")
	}
	metadata := make([]byte, metaSize)
	var doc struct {
		Asset   struct{ Version string }
		Meshes  []json.RawMessage
		Buffers []struct {
			URI        string
			ByteLength int64
		}
		Images []struct{ URI string }
	}
	if _, err = io.ReadFull(stream, metadata); err != nil || json.Unmarshal(metadata, &doc) != nil || doc.Asset.Version != "2.0" || len(doc.Meshes) == 0 || len(doc.Buffers) != 1 || doc.Buffers[0].URI != "" {
		return "", errors.New("GLB 缺少内嵌模型数据")
	}
	for _, image := range doc.Images {
		if image.URI != "" && !strings.HasPrefix(image.URI, "data:image/") {
			return "", errors.New("GLB 含外部贴图")
		}
	}
	var chunk [8]byte
	remaining := size - metaSize - 28
	if _, err = io.ReadFull(stream, chunk[:]); err != nil || string(chunk[4:]) != "BIN\x00" || int64(u(chunk[:4])) != remaining || doc.Buffers[0].ByteLength <= 0 || remaining-doc.Buffers[0].ByteLength < 0 || remaining-doc.Buffers[0].ByteLength > 3 {
		return "", errors.New("GLB 二进制块无效")
	}
	key := token(20) + ".glb"
	file, err := os.OpenFile(path(key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errors.New("无法创建模型文件")
	}
	n, err := io.Copy(file, io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(metadata), bytes.NewReader(chunk[:]), io.LimitReader(stream, remaining+1)))
	if closeErr := file.Close(); err != nil || closeErr != nil || n != size {
		_ = os.Remove(path(key))
		return "", errors.New("GLB 下载不完整或长度不符")
	}
	return key, nil
}

func (j *job) generateGLB(c modelConfig) (string, error) {
	// A queued job from before the migration has no engine yet. Mark it
	// before the first submission so a restart uses the right poller.
	if j.Input.Engine == "" {
		if _, err := db.Exec(ctx, `UPDATE jobs SET payload=payload || jsonb_build_object('engine',$2::text) WHERE id=$1`, j.ID, model3D); err != nil {
			return "", errors.New("无法切换建模接口")
		}
		j.Input.Engine = model3D
	}
	if j.Input.Engine != model3D {
		return "", errors.New("未支持的建模接口")
	}
	c.jobID = j.ID
	count := 1 + len(j.Input.Views)
	if j.External == "" {
		body, err := j.modelRequest()
		if err != nil {
			return "", err
		}
		task, err := c.modelCall("", body, count)
		if err != nil {
			return "", err
		}
		j.External = task.ID
		tag, err := db.Exec(ctx, `UPDATE jobs SET external_id=$2,updated=now() WHERE id=$1 AND kind='model' AND oid=$3 AND state='running' AND external_id='' AND retry_count=$4`, j.ID, j.External, j.Oid, j.Retries)
		if err != nil || tag.RowsAffected() != 1 {
			return "", errors.New("建模已提交，任务编号保存失败，请先核实")
		}
	}
	if !taskID.MatchString(j.External) {
		return "", errors.New("建模任务编号无效")
	}
	failures := 0
	deadline := time.Now().Add(18 * time.Minute)
	for time.Now().Before(deadline) {
		task, err := c.modelCall(j.External, nil, count)
		if err != nil {
			failures++
			if failures >= 3 || errors.Is(err, errTaskFailed) {
				return "", err
			}
		} else {
			failures = 0
			if task.Status == "success" {
				return downloadGLB(task.Output.URL)
			}
		}
		time.Sleep(6 * time.Second)
	}
	return "", errors.New("建模查询超时，保留任务编号")
}

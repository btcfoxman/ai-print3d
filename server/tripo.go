package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const aiidOrigin = "https://api.aiid.edu.kg"
const model3D = "sd3d-3.0"
const modelEndpoint = "/v3/generation/image-to-model"
const multiviewEndpoint = "/v3/generation/multiview-to-model"

// During gateway rollout an unregistered API route serves the web frontend
// with status 200. Probe without any key, order or image. Never retry a real
// submission under another protocol because it may have been billed already.
func supportsModelOptions() (bool, error) {
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodPost, aiidOrigin+multiviewEndpoint, strings.NewReader("{}"))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := aiClient.Do(req)
	if err == nil {
		defer resp.Body.Close()
		kind := resp.Header.Get("Content-Type")
		if resp.StatusCode == http.StatusUnauthorized && strings.Contains(kind, "application/json") {
			return true, nil
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusOK && strings.HasPrefix(kind, "text/html") {
			return false, nil
		}
	}
	return false, temporaryCall{errors.New("暂时无法确认建模接口版本，尚未提交")}
}

func modelBody(engine string, p printRequirements, images map[string]string) M {
	body := M{"model": engine, "geometry_quality": p.Quality, "texture_quality": p.TextureQuality, "texture": p.Texture, "smoothness": p.Smoothness}
	if len(images) == 1 {
		body["input"] = images["front"]
		return body
	}
	inputs := make([]map[string]string, 0, len(images))
	for _, side := range gridOrder {
		if url := images[side]; url != "" {
			inputs = append(inputs, map[string]string{side: url})
		}
	}
	body["inputs"] = inputs
	return body
}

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
	var options printRequirements
	if err := db.QueryRow(ctx, `SELECT coalesce(snapshot->'requirements',$2::jsonb) FROM orders WHERE id=$1`, j.Oid, defaultRequirements).Scan(&options); err != nil || !options.valid() {
		return nil, errors.New("无法读取确认版建模参数")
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
	supported, err := supportsModelOptions()
	if err != nil {
		return nil, err
	}
	if !supported {
		legacy := M{"model": j.Input.Engine, "input": images["front"]}
		if len(images) > 1 {
			legacy["input"] = images
		}
		return legacy, nil
	}
	return modelBody(j.Input.Engine, options, images), nil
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
	endpoint, method := modelEndpoint, http.MethodPost
	if body["inputs"] != nil {
		endpoint = multiviewEndpoint
	}
	if c.engine == "" {
		c.engine = model3D
	}
	rec := aiRecord{jobID: c.jobID, operation: "建模提交", model: c.engine, endpoint: endpoint, options: fmt.Sprintf("%d 视图 · GLB", count)}
	if body != nil && body["geometry_quality"] == nil {
		rec.options += " · 旧版接口，仅提交模型与视图，未下发精度及纹理参数"
	} else if body != nil {
		rec.options += fmt.Sprintf(" · geometry_quality=%v · smoothness=%v · texture=%v · texture_quality=%v", body["geometry_quality"], body["smoothness"], body["texture"], body["texture_quality"])
	}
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

func (j *job) generateGLB(c modelConfig) (string, error) {
	// A queued job from before the migration has no engine yet. Mark it
	// before the first submission so a restart uses the right poller.
	if j.Input.Engine == "" {
		if _, err := db.Exec(ctx, `UPDATE jobs SET payload=payload || jsonb_build_object('engine',$2::text) WHERE id=$1`, j.ID, model3D); err != nil {
			return "", errors.New("无法切换建模接口")
		}
		j.Input.Engine = model3D
	}
	if !slices.Contains(modelChoices, j.Input.Engine) || j.Input.Engine != model3D && len(j.Input.Views) > 0 {
		return "", errors.New("未支持的建模接口")
	}
	c.engine = j.Input.Engine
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
				// Record provider success before the potentially slow CDN transfer.
				tag, err := db.Exec(ctx, `UPDATE jobs SET model_ready=true,updated=now()
 WHERE id=$1 AND oid=$2 AND kind='model' AND state='running' AND retry_count=$3 AND external_id=$4`, j.ID, j.Oid, j.Retries, j.External)
				if err != nil || tag.RowsAffected() != 1 {
					return "", errors.New("无法记录模型下载状态")
				}
				signal(j.Oid)
				return downloadGLB(j.ID, task.Output.URL, c.engine)
			}
		}
		time.Sleep(6 * time.Second)
	}
	return "", errors.New("建模查询超时，保留任务编号")
}

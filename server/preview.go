package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

func downloadPreview(source, key string) error {
	stream, err := aiAsset(source)
	if err != nil {
		return err
	}
	defer stream.Close()
	const limit = 24 << 20
	data, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil || len(data) > limit || !normalize(data, key) {
		_ = os.Remove(path(key))
		return errors.New("预览图片超出限制或无法解码")
	}
	return nil
}

// AIID wraps the upstream ID in a long, sometimes padded base64 token.
// Preserve it verbatim in the checkpoint. Only escape it at the URL boundary.
// Keep legacy short task IDs, and leave video and 3D validation unchanged.
var wrappedResponseID = regexp.MustCompile(`^resp_[A-Za-z0-9_+/-]+={0,2}$`)

func validResponseID(id string) bool {
	return len(id) <= 4096 && (taskID.MatchString(id) || wrappedResponseID.MatchString(id))
}

// A synchronous image edit can outlive the gateway's HTTP timeout, even
// when the underlying task succeeds. Submit once and checkpoint the ID.
func (c modelConfig) submitPreview(j *job, reference []byte, prompt, details string) (string, error) {
	var source string
	if c.base == aiidBase {
		// Background edits on AIID require a fetchable URL, including
		// reference sheets and the composite white-model source.
		if !strings.HasPrefix(public(), "https://") || env("ADMIN_TOKEN") == "" {
			return "", errors.New("缺少可签名的 HTTPS 图片地址")
		}
		key := token(20) + ".jpg"
		if spaceStorageReady() {
			err := publishSmall(j.Oid, "ai_reference", key, func(out io.Writer) error { _, e := out.Write(reference); return e })
			if err != nil {
				return "", errors.New("S3 参考图转存失败")
			}
			source, err = inputLink(j.Oid, key)
			if err != nil {
				return "", errors.New("S3 参考图外链暂不可用")
			}
		} else {
			if err := os.WriteFile(path(key), reference, 0600); err != nil {
				_ = os.Remove(path(key))
				return "", errors.New("参考图暂存失败")
			}
			if _, err := db.Exec(ctx, "INSERT INTO media(key,oid,kind) VALUES($1,$2,'ai_reference')", key, j.Oid); err != nil {
				_ = os.Remove(path(key))
				return "", errors.New("无法登记参考图")
			}
			source = link(key)
		}
	} else {
		source = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(reference)
	}
	input := []M{
		{"type": "input_text", "text": prompt},
		{"type": "input_image", "image_url": source},
	}
	preset := c.step(j.Kind, j.Input)
	aspect, resolution := preset.Ratio, preset.Resolution
	tool := M{"type": "image_generation"}
	bodyFields := M{"model": c.Image, "background": true, "tools": []M{tool}, "input": []M{{"role": "user", "content": input}}}
	if c.base == aiidBase {
		tool["ratio"] = aspect
		bodyFields["stream"] = false
		bodyFields["resolution"] = resolution
	} else {
		bodyFields["metadata"] = M{"resolution": resolution, "aspect_ratio": aspect}
	}
	body, err := json.Marshal(bodyFields)
	if err != nil {
		return "", errors.New("参考照片编码失败")
	}
	err = c.call(j.imageOperation(), "/responses", "application/json", bytes.NewReader(body), "background · "+details, prompt, func(raw []byte) error {
		var result struct{ ID string }
		if json.Unmarshal(raw, &result) != nil || result.ID == "" {
			return errors.New("图像接口未返回任务编号，请先按请求 ID 核对受理状态")
		}
		if !validResponseID(result.ID) {
			return fmt.Errorf("图像任务编号格式异常（%d 字节），请先按请求 ID 核对受理状态", len(result.ID))
		}
		j.External = result.ID
		tag, e := db.Exec(ctx, "UPDATE jobs SET external_id=$2,updated=now() WHERE id=$1 AND kind=$3 AND state='running' AND external_id='' AND retry_count=$4", j.ID, j.External, j.Kind, j.Retries)
		if e != nil || tag.RowsAffected() != 1 {
			return errors.New("图像已提交，但任务编号保存失败，请核实后再操作")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return c.waitPreview(j.External, j.imageOperation())
}

func (c modelConfig) waitPreview(id, operation string) (string, error) {
	if !validResponseID(id) {
		return "", errors.New("图像任务编号错误")
	}
	key := token(20) + ".jpg"
	deadline := time.Now().Add(15 * time.Minute)
	consecutiveErrors := 0
	for time.Now().Before(deadline) {
		completed := false
		err := c.call(operation+"进度", "/responses/"+url.PathEscape(id), "", nil, "", "", func(raw []byte) error {
			var result struct {
				Status string
				Output []struct{ URL string }
			}
			if json.Unmarshal(raw, &result) != nil {
				return errors.New("图像任务响应格式错误")
			}
			switch result.Status {
			case "queued", "in_progress", "pending", "running":
				return nil
			case "completed", "succeeded":
				var source string
				for _, item := range result.Output {
					if item.URL == "" {
						continue
					}
					if source != "" {
						return errors.New("图像任务返回多张图片")
					}
					source = item.URL
				}
				if source == "" {
					return errors.New("图像任务未返回成图地址")
				}
				if err := downloadPreview(source, key); err != nil {
					return err
				}
				completed = true
				return nil
			default:
				return errors.New("图像任务状态无效")
			}
		})
		if completed {
			return key, nil
		}
		if err != nil {
			consecutiveErrors++
			if errors.Is(err, errTaskFailed) && strings.Contains(err.Error(), "The task failed.") {
				// A successful progress GET can contain a generic terminal failure.
				// Fetch only the reason, never resubmit the image.
				if errors.Is(c.checkTaskReason(id), errContentBlocked) {
					return "", fmt.Errorf("%w · %w", err, errContentBlocked)
				}
			}
			if errors.Is(err, errTaskFailed) || errors.Is(err, errContentBlocked) || consecutiveErrors >= 3 {
				return "", err
			}
		} else {
			consecutiveErrors = 0
		}
		time.Sleep(6 * time.Second)
	}
	return "", errors.New("等待图像任务超时，请先核对上游任务状态")
}

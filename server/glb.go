package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const maxGLBSize = 256 << 20

// Only register a complete, self-contained GLB 2.0. Mesh quality is still
// checked on the workstation after applying the scene transforms.
func validateGLB(stream io.Reader, received int64) error {
	var header [20]byte
	if _, err := io.ReadFull(stream, header[:]); err != nil {
		return errors.New("GLB 文件不完整")
	}
	u := binary.LittleEndian.Uint32
	size := int64(u(header[8:12]))
	if size > received && size <= maxGLBSize && string(header[:4]) == "glTF" {
		return temporaryCall{errors.New("GLB 下载不完整或长度不符")}
	}
	metaSize := int64(u(header[12:16]))
	if string(header[:4]) != "glTF" || u(header[4:8]) != 2 || size != received || size > maxGLBSize || size%4 != 0 || metaSize < 4 || metaSize > 16<<20 || metaSize%4 != 0 || size < metaSize+32 || string(header[16:]) != "JSON" {
		return errors.New("无效的 GLB 2.0 文件或超出大小限制")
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
	if _, err := io.ReadFull(stream, metadata); err != nil || json.Unmarshal(metadata, &doc) != nil || doc.Asset.Version != "2.0" || len(doc.Meshes) == 0 || len(doc.Buffers) != 1 || doc.Buffers[0].URI != "" {
		return errors.New("GLB 缺少内嵌模型数据")
	}
	for _, image := range doc.Images {
		if image.URI != "" && !strings.HasPrefix(image.URI, "data:image/") {
			return errors.New("GLB 含外部贴图")
		}
	}
	var chunk [8]byte
	remaining := size - metaSize - 28
	if _, err := io.ReadFull(stream, chunk[:]); err != nil || string(chunk[4:]) != "BIN\x00" || int64(u(chunk[:4])) != remaining || doc.Buffers[0].ByteLength <= 0 || remaining-doc.Buffers[0].ByteLength < 0 || remaining-doc.Buffers[0].ByteLength > 3 {
		return errors.New("GLB 二进制块无效")
	}

	return nil
}

// The URL is a short-lived capability. Never store it, include it in logs
// or send the provider API key to the file host.
func downloadGLB(jobID int64, rawURL, engine string) (key string, err error) {
	start := time.Now()
	c, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	req, e := assetRequest(c, rawURL)
	if e != nil {
		return "", e
	}
	client := *assetClient // keep public-only DNS, TLS and redirect restrictions
	client.Timeout = 5 * time.Minute
	req.Header.Set("Accept-Encoding", "identity")
	var received, total int64
	var etag string
	var attempts, status int
	defer func() {
		if jobID == 0 {
			return
		}
		rec := aiRecord{jobID: jobID, operation: "模型下载", model: engine, endpoint: "/{model_url}",
			options: fmt.Sprintf("GLB · 已接收 %d B · 请求 %d 次", received, attempts)}
		rec.save(start, req.URL.Hostname(), http.MethodGet, status, "", "", "", err)
	}()
	name := token(20) + ".glb"
	file, e := os.OpenFile(path(name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return "", errors.New("无法创建模型文件")
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = errors.New("无法保存模型文件")
			key = ""
		}
		if err != nil {
			_ = os.Remove(path(name))
		}
	}()
	for attempts < 3 && c.Err() == nil {
		attempts++
		if received > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", received))
			req.Header.Set("If-Range", etag)
		}
		status = 0
		resp, e := client.Do(req)
		if e != nil {
			return "", temporaryCall{errors.New("模型下载连接失败或超时")}
		}
		status = resp.StatusCode
		if received == 0 {
			if status != http.StatusOK {
				resp.Body.Close()
				return "", temporaryCall{fmt.Errorf("模型下载 HTTP %d", status)}
			}
			total = resp.ContentLength
			etag = resp.Header.Get("ETag")
			if total > maxGLBSize {
				resp.Body.Close()
				return "", errors.New("GLB 超出大小限制")
			}
		} else {
			// Never concatenate two revisions or append a full response to a prefix.
			expected := fmt.Sprintf("bytes %d-%d/%d", received, total-1, total)
			if status != http.StatusPartialContent || resp.Header.Get("Content-Range") != expected ||
				resp.Header.Get("ETag") != etag || (resp.ContentLength >= 0 && resp.ContentLength != total-received) {
				resp.Body.Close()
				return "", temporaryCall{errors.New("模型续传响应不匹配，需重新获取文件")}
			}
		}
		limit := int64(maxGLBSize)
		if total >= 0 {
			limit = total
		}
		n, copyErr := io.Copy(file, io.LimitReader(resp.Body, limit-received+1))
		resp.Body.Close()
		received += n
		if received > limit {
			return "", errors.New("GLB 长度超出声明范围")
		}
		if copyErr == nil && (total < 0 || received == total) {
			if _, e = file.Seek(0, io.SeekStart); e != nil {
				return "", errors.New("无法读取下载文件")
			}
			if e = validateGLB(file, received); e != nil {
				return "", e
			}
			return name, nil
		}
		var diskErr *os.PathError
		if errors.As(copyErr, &diskErr) {
			return "", errors.New("无法写入模型文件")
		}
		if received == 0 || received >= total || len(etag) < 2 || etag[0] != '"' || etag[len(etag)-1] != '"' {
			break
		}
	}
	return "", temporaryCall{fmt.Errorf("GLB 下载中断，已接收 %d 字节，请续查原任务", received)}
}

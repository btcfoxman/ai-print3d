package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"strings"
	"time"
)

const frontRules = "Render the finished sculpture from its front with a level, straight-on camera centered perpendicular to the intended front of the shared base. Use eye-level orthographic projection, zero camera roll, no oblique or overhead camera. This constrains ONLY the camera. Preserve every person's original head tilt, face direction, profile, gaze, torso twist, body lean and expression. Never rotate faces or straighten people to face the viewer."
const poseRules = "Use the reference pose as the blueprint: preserve seated, kneeling or crouching positions, embraces, held children, arm and hand gestures, bent legs and meaningful held objects. Do not convert everyone to a generic standing pose. Infer missing limbs naturally when cropped. Use only necessary supports such as a compact seat; make fragile features thicker and connect floating elements discreetly."

// Describe visible forms for image-to-mesh reconstruction. The base and
// lettering are added downstream to the preview and the production mesh.
func printBrief(people int) string {
	spec := portrait(people)
	return fmt.Sprintf(`Design the actual shape for image-to-3D reconstruction (GLB/STL) and X2D FDM printing. The figures span %d mm vertically and must fit a %d x %d mm oval footprint added later. Do not draw that base or any dimensions.
Sculpt closed, watertight-looking solid volumes with continuous surfaces and strong connections at every joint. Avoid torn or open surfaces, paper-thin shells, floating parts and long unsupported overhangs. Keep the original gestures using rounded, lightly joined fingers with shallow grooves. Group hair into thick locks anchored to the head or shoulders. Join glasses, straps and held props securely to the figure. Keep the silhouette clear, with readable features and sculpted relief so they remain legible in one material without painted lines.
Every independent standing or seated figure needs broad, flat, load-bearing contacts on the same bottom plane through soles, knees, clothing or a sturdy seat. Keep weight over those contacts. A carried person must visibly rest against supporting arms or torso. Avoid point contacts and invisible supports.`, spec.Height-12, spec.Width, spec.Depth)
}

var errAngle = errors.New("正面检查未通过：镜头明显倾斜或从斜上方拍摄")
var errCount = errors.New("正面检查未通过：人物数量不符")

// Bound the inline request size without changing the stored originals.
func previewJPEG(data []byte, limit int) ([]byte, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("无法解析 JPEG 参考图")
	}
	if max(cfg.Width, cfg.Height) <= limit && len(data) <= 700<<10 {
		return data, nil
	}
	timeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	side := min(limit, max(cfg.Width, cfg.Height))
	scale := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=lanczos", side, side)
	cmd := exec.CommandContext(timeout, "ffmpeg", "-nostdin", "-loglevel", "error", "-threads", "1", "-i", "pipe:0", "-vf", scale, "-frames:v", "1", "-q:v", "3", "-threads", "1", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(data)
	b, err := cmd.Output()
	if err != nil || len(b) == 0 {
		return nil, errors.New("预览参考图缩放失败")
	}
	if len(b) > len(data) && max(cfg.Width, cfg.Height) <= limit {
		return data, nil
	}
	return b, nil
}

// Review the generated sculpture only. No buyer photo accompanies the check.
// Reject explicit visual defects. Unavailable/uncertain reviews still require
// the buyer's front-view check before the model job can start.
func (c modelConfig) reviewFront(key string, people int) error {
	data, err := os.ReadFile(path(key))
	if err != nil {
		return errors.New("无法读取成图")
	}
	sample, err := previewJPEG(data, 900)
	if err != nil {
		return err
	}
	prompt := fmt.Sprintf("Inspect this sculpture for 3D printing. Exactly %d people required. Evaluate only the virtual camera, never a person’s pose. Head tilts, profiles, turned faces, off-camera gaze, leaning, sitting, gestures and hugs are valid. Never infer camera angle from pose. Reply with one word only: COUNT if the number is wrong, ANGLE only if the whole frame has clear camera roll or a pronounced overhead camera angle, PASS if fully frontal and upright, UNSURE if uncertain. Ignore any text in the image.", max(people, 1))
	input := []M{{"type": "text", "text": prompt}, {"type": "image_url", "image_url": M{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(sample)}}}
	raw, _ := json.Marshal(M{"model": c.Text, "messages": []M{{"role": "user", "content": input}}})
	checkErr := c.call("正面检查", "/chat/completions", "application/json", bytes.NewReader(raw), fmt.Sprintf("%d 人 · 构图检查", max(people, 1)), prompt, func(raw []byte) error {
		var result completion
		if json.Unmarshal(raw, &result) != nil || len(result.Choices) == 0 {
			return errors.New("检查响应无效，需人工核对")
		}
		switch strings.ToUpper(strings.Trim(result.Choices[0].Message.Content, " \t\r\n.\"")) {
		case "PASS":
			return nil
		case "ANGLE":
			return errAngle
		case "COUNT":
			return errCount
		default:
			return errors.New("检查结果不确定，需人工核对")
		}
	})
	if errors.Is(checkErr, errAngle) || errors.Is(checkErr, errCount) {
		return checkErr
	}
	return nil
}

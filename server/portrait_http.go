package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"strings"
)

func whitePrompt(people int) string {
	return fmt.Sprintf(`Product photography of a collectible 3D-printed figurine. Exactly %d people are represented in this miniature. Change only the material of the entire sculpture to one uniform unpainted matte ivory-white PLA, including all garments and accessories. Preserve the original sculpted faces, expressions, head angles, clothing, poses and props. Keep the camera, framing, silhouettes, charcoal background and existing single oval base aligned with the reference for a square comparison slider. Show fine sculpted details with directional soft light from the upper right and natural contact shadows. Keep the whole piece in sharp focus. Return one square product image without lettering or additional objects.`, people)
}

func colorView(key string, people int) (*image.RGBA, error) {
	f, err := os.Open(path(key))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := jpeg.Decode(f)
	if err != nil {
		return nil, err
	}
	return portraitView(src, portrait(people)), nil
}

// Reference the approved color composition, never the buyer's original uploads.
func (j *job) whiteReference() ([]byte, error) {
	var people int
	key := j.Input.Preview
	if db.QueryRow(ctx, `SELECT o.people FROM orders o JOIN preview_versions v ON v.oid=o.id
        WHERE o.id=$1 AND v.key=$2 AND (o.preview=v.key OR o.stage IN ('preview','drawing'))
        AND o.stage NOT IN ('refund_review','refunded')`, j.Oid, key).Scan(&people) != nil || restore(key) != nil {
		return nil, errors.New("原彩图已更换或不可用")
	}
	j.Input.People = people
	pic, err := colorView(key, people)
	var buf bytes.Buffer
	if err != nil || jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 95}) != nil {
		return nil, errors.New("白模参考图编码失败")
	}
	return buf.Bytes(), nil
}

// Reject obvious failures before exposing the comparison. This is not a
// semantic check of the likeness or exact alignment.
func validateWhite(key string) error {
	f, err := os.Open(path(key))
	if err != nil {
		return errors.New("无法读取白模")
	}
	defer f.Close()
	pic, err := jpeg.Decode(f)
	if err != nil {
		return errors.New("白模格式错误")
	}
	w, h := pic.Bounds().Dx(), pic.Bounds().Dy()
	if w != h || w < 512 {
		return errors.New("白模未保持正方形构图或分辨率过低")
	}
	var samples, light, tinted int
	for y := h / 12; y < h*3/4; y += 4 {
		for x := w / 8; x < w*7/8; x += 4 {
			r, g, b, _ := pic.At(x, y).RGBA()
			samples++
			if min(r, g, b) > 145*257 {
				light++
			}
			if max(r, g, b)-min(r, g, b) > 50*257 {
				tinted++
			}
		}
	}
	if light*15 < samples || light*100 > samples*98 || tinted*40 > samples {
		return errors.New("白模缺少明暗层次或仍有明显彩色区域")
	}
	return nil
}

// Both reads are side-effect free. Only the worker can call the image model.
func servePortrait(w http.ResponseWriter, r *http.Request, id, key string, mono bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	var people int
	var text string
	if db.QueryRow(r.Context(), `SELECT o.people, coalesce(v.engraving,'') FROM orders o
        LEFT JOIN preview_versions v ON v.oid=o.id AND v.key=$2 WHERE o.id=$1`, id, key).Scan(&people, &text) != nil {
		fail(w, 404, "Missing order")
		return
	}
	// Only opt in from updated clients. Older apps still place their own label.
	if r.URL.Query().Get("art") != "1" || r.URL.Query().Has("sig") {
		text = ""
	}
	spec := portrait(people)
	if mono {
		var result string
		if db.QueryRow(r.Context(), `SELECT m.key FROM jobs j JOIN media m ON m.key=j.result_key AND m.oid=j.oid AND m.kind='mono'
            WHERE j.oid=$1 AND j.kind='mono' AND j.payload->>'Preview'=$2 AND j.state='done' ORDER BY j.id DESC LIMIT 1`, id, key).Scan(&result) != nil {
			fail(w, 404, "White preview not ready")
			return
		}
		if restore(result) != nil {
			fail(w, 503, "White preview unavailable")
			return
		}
		if strings.TrimSpace(text) == "" {
			http.ServeFile(w, r, path(result))
			return
		}
		f, err := os.Open(path(result))
		if err != nil {
			fail(w, 503, "White preview unavailable")
			return
		}
		defer f.Close()
		raw, err := jpeg.Decode(f)
		if err != nil {
			fail(w, 422, "Invalid white preview")
			return
		}
		dst := image.NewRGBA(raw.Bounds())
		draw.Draw(dst, dst.Bounds(), raw, raw.Bounds().Min, draw.Src)
		mask, _ := letterMask(text, spec, dst.Rect.Dx())
		emboss(dst, mask)
		w.Header().Set("Content-Type", "image/jpeg")
		_ = jpeg.Encode(w, dst, &jpeg.Options{Quality: 96})
		return
	}
	pic, err := colorView(key, people)
	if err != nil {
		fail(w, 422, "Invalid preview")
		return
	}
	mask, _ := letterMask(text, spec, viewSize)
	emboss(pic, mask)
	w.Header().Set("Content-Type", "image/png")
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	_ = enc.Encode(w, pic)
}

// Return a close-up of the lettering before any photos or AI jobs are submitted.
func letteringPreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !permit(r, id, false) {
		fail(w, 403, "Denied")
		return
	}
	var b struct{ Engraving string }
	if !input(w, r, &b) {
		return
	}
	if !validText(b.Engraving) {
		fail(w, 400, "Invalid engraving")
		return
	}
	var people int
	if db.QueryRow(r.Context(), "SELECT people FROM orders WHERE id=$1", id).Scan(&people) != nil {
		fail(w, 404, "Missing order")
		return
	}
	spec := portrait(people)
	mask, err := letterMask(b.Engraving, spec, viewSize)
	if err != nil || mask == nil {
		fail(w, 422, errLettering.Error())
		return
	}
	radius := standRadius(spec)
	half := min(radius-10, 310)
	detail := image.NewRGBA(image.Rect(viewSize/2-half, 848, viewSize/2+half, 931))
	drawStand(detail, radius)
	emboss(detail, mask)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = png.Encode(w, detail)
}

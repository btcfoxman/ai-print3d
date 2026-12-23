package main

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

func colorView(key string, people int) (*image.RGBA, error) {
	input, release, err := workingFile(key)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := os.Open(input)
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
        AND o.stage NOT IN ('refund_review','refunded')`, j.Oid, key).Scan(&people) != nil {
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
		key = result
		if strings.TrimSpace(text) == "" {
			if spaceStorageReady() {
				externalFile(w, r, id, key)
				return
			}
			if restore(key) != nil {
				fail(w, 503, "White preview unavailable")
				return
			}
			http.ServeFile(w, r, path(key))
			return
		}
	}
	render := func(out io.Writer) error {
		if mono {
			source, release, err := workingFile(key)
			if err != nil {
				return err
			}
			defer release()
			f, err := os.Open(source)
			if err != nil {
				return err
			}
			defer f.Close()
			raw, err := jpeg.Decode(f)
			if err != nil {
				return err
			}
			dst := image.NewRGBA(raw.Bounds())
			draw.Draw(dst, dst.Bounds(), raw, raw.Bounds().Min, draw.Src)
			mask, _ := letterMask(text, spec, dst.Rect.Dx())
			emboss(dst, mask)
			return jpeg.Encode(out, dst, &jpeg.Options{Quality: 96})
		}
		pic, err := colorView(key, people)
		if err != nil {
			return err
		}
		mask, _ := letterMask(text, spec, viewSize)
		emboss(pic, mask)
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		return enc.Encode(out, pic)
	}
	typ, ext := "image/png", ".png"
	if mono {
		typ, ext = "image/jpeg", ".jpg"
	}
	if spaceStorageReady() {
		variant := hash("portrait-v1/" + key + "/" + strconv.Itoa(people) + "/" + text)[:40] + ext
		if err := publishSmall(id, "portrait", variant, render); err != nil {
			unavailable(w, err)
			return
		}
		externalFile(w, r, id, variant)
		return
	}
	var buf bytes.Buffer
	if err := render(&buf); err != nil {
		fail(w, 422, "Invalid preview")
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Write(buf.Bytes())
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

package main

import (
	"embed"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

//go:embed fonts/*/*.ttf
var typefaces embed.FS

func loadTypeface(name string) *sfnt.Font {
	raw, err := typefaces.ReadFile(name)
	if err != nil {
		panic(err)
	}
	face, err := sfnt.Parse(raw)
	if err != nil {
		panic(err)
	}
	return face
}

var (
	brush        = loadTypeface("fonts/mashanzheng/MaShanZheng-Regular.ttf")
	scriptFace   = loadTypeface("fonts/lobstertwo/LobsterTwo-BoldItalic.ttf")
	errLettering = errors.New("刻字含未收录的字符，请改用常用汉字、英文字母或数字")
)

// Work in a common 1000-unit em, just like edge-agent/prepare.py.
// Positions use the actual ink bounds to center the strokes, including swashes.
func inscription(text string) (sfnt.Segments, error) {
	var out sfnt.Segments
	var buf sfnt.Buffer
	var x fixed.Int26_6
	var prev rune
	em := fixed.I(1000)
	for _, r := range strings.TrimSpace(text) {
		first, second := scriptFace, brush
		if r > 255 && !unicode.Is(unicode.Latin, r) {
			first, second = second, first
		}
		i, err := first.GlyphIndex(&buf, r)
		if err != nil || i == 0 {
			first = second
			i, err = first.GlyphIndex(&buf, r)
		}
		if err != nil || i == 0 {
			return nil, errLettering
		}
		if unicode.IsUpper(prev) && unicode.IsUpper(r) {
			x += fixed.I(45)
		}
		advance, err := first.GlyphAdvance(&buf, i, em, font.HintingNone)
		if err != nil {
			return nil, errLettering
		}
		segs, err := first.LoadGlyph(&buf, i, em, nil)
		if err != nil {
			return nil, errLettering
		}
		for _, s := range segs {
			for k := range s.Args {
				s.Args[k].X += x
			}
			out = append(out, s)
		}
		x += advance
		prev = r
	}
	return out, nil
}

// The physical front is 12 mm high. Keep up to 7 mm for the lettering
// and compress only particularly long inscriptions to preserve legibility.
func letterMask(text string, spec product, pixels int) (*image.Alpha, error) {
	path, err := inscription(text)
	if err != nil || len(path) == 0 {
		return nil, err
	}
	box := path.Bounds()
	if box.Empty() {
		return nil, errLettering
	}
	w, h := float64(box.Max.X-box.Min.X), float64(box.Max.Y-box.Min.Y)
	fit := math.Min(math.Min(104, float64(spec.Width)*.55)/w, 7/h)
	if fit*math.Max(w, h) < 1 {
		return nil, errLettering
	}
	radius := min(460, 370*spec.Width/(spec.Height-12))
	scale := float64(pixels) / viewSize
	sx := float32(fit * 2 * float64(radius) / float64(spec.Width) * scale)
	sy := float32(math.Max(fit, 3/h) * 70 / 12 * scale)
	mask := image.NewAlpha(image.Rect(0, 0, pixels, int(math.Round(70*scale))))
	raster := vector.NewRasterizer(mask.Rect.Dx(), mask.Rect.Dy())
	point := func(p fixed.Point26_6) (float32, float32) {
		return float32(p.X-(box.Min.X+box.Max.X)/2)*sx + float32(pixels)/2,
			float32(p.Y-(box.Min.Y+box.Max.Y)/2)*sy + float32(mask.Rect.Dy())/2
	}
	for _, seg := range path {
		x, y := point(seg.Args[0])
		switch seg.Op {
		case sfnt.SegmentOpMoveTo:
			raster.MoveTo(x, y)
		case sfnt.SegmentOpLineTo:
			raster.LineTo(x, y)
		case sfnt.SegmentOpQuadTo:
			u, v := point(seg.Args[1])
			raster.QuadTo(x, y, u, v)
		case sfnt.SegmentOpCubeTo:
			u, v := point(seg.Args[1])
			a, b := point(seg.Args[2])
			raster.CubeTo(x, y, u, v, a, b)
		}
	}
	raster.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return mask, nil
}

// Apply highlights and short contact shadows to the same unpainted PLA.
// The underlying art and the image sent for modeling stay free of lettering.
func emboss(dst draw.Image, mask *image.Alpha) {
	if mask == nil {
		return
	}
	px := float64(mask.Rect.Dx()) / viewSize
	top := int(math.Round(896*px)) - mask.Rect.Dy()/2
	layer := func(x, y float64, ink color.NRGBA) {
		pos := image.Pt(int(math.Round(x*px)), top+int(math.Round(y*px)))
		draw.DrawMask(dst, mask.Bounds().Add(pos), image.NewUniform(ink), image.Point{}, mask, image.Point{}, draw.Over)
	}
	for dx := -2; dx <= 2; dx++ {
		for dy := -2; dy <= 2; dy++ {
			layer(float64(dx-2), float64(dy+3), color.NRGBA{65, 45, 25, 10})
		}
	}
	layer(-1, 2, color.NRGBA{85, 64, 46, 200})
	layer(-1, 1, color.NRGBA{143, 119, 96, 255})
	layer(0, -1, color.NRGBA{255, 253, 246, 255})
	layer(0, 0, color.NRGBA{248, 242, 227, 255})
}

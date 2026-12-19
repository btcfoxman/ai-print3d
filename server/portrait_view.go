package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"os"
)

// Only buyer-facing views include the plinth. The original stays untouched
// for image-to-mesh conversion; prepare.py makes the measured printable part.
func servePortrait(w http.ResponseWriter, id, key string, mono bool) {
	var people int
	if db.QueryRow(ctx, "SELECT people FROM orders WHERE id=$1", id).Scan(&people) != nil {
		fail(w, 404, "Missing order")
		return
	}
	f, err := os.Open(path(key))
	if err != nil {
		fail(w, 503, "Missing preview")
		return
	}
	defer f.Close()
	src, err := jpeg.Decode(f)
	if err != nil {
		fail(w, 422, "Invalid preview")
		return
	}
	result := portraitView(src, portrait(people), mono)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-store")
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	_ = enc.Encode(w, result)
}

const viewSize = 1000

// Flood only the border-connected backdrop, preserving enclosed white details.
// Bound the work independently of the size of the provider's output.
func portraitMask(src image.Image) (*image.RGBA, []bool, image.Rectangle) {
	bounds := src.Bounds()
	scale := math.Min(1, 1000/float64(max(bounds.Dx(), bounds.Dy())))
	w, h := max(1, int(float64(bounds.Dx())*scale)), max(1, int(float64(bounds.Dy())*scale))
	pic := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			pic.Set(x, y, src.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h))
		}
	}
	background := make([]bool, w*h)
	queue := make([]int, 0, w*h)
	corners := []color.RGBA{pic.RGBAAt(0, 0), pic.RGBAAt(w-1, 0), pic.RGBAAt(0, h-1), pic.RGBAAt(w-1, h-1)}
	visit := func(x, y int) {
		idx := y*w + x
		if background[idx] {
			return
		}
		pixel := pic.RGBAAt(x, y)
		for _, bg := range corners {
			if distance(pixel, bg) <= 26 {
				background[idx] = true
				queue = append(queue, idx)
				return
			}
		}
	}
	for x := 0; x < w; x++ {
		visit(x, 0)
		visit(x, h-1)
	}
	for y := 0; y < h; y++ {
		visit(0, y)
		visit(w-1, y)
	}
	for i := 0; i < len(queue); i++ {
		x, y := queue[i]%w, queue[i]/w
		if x > 0 {
			visit(x-1, y)
		}
		if x+1 < w {
			visit(x+1, y)
		}
		if y > 0 {
			visit(x, y-1)
		}
		if y+1 < h {
			visit(x, y+1)
		}
	}
	crop := image.Rect(0, 0, w, h)
	crop.Min, crop.Max = crop.Max, crop.Min
	for idx, bg := range background {
		if bg {
			continue
		}
		x, y := idx%w, idx/w
		crop.Min.X = min(crop.Min.X, x)
		crop.Min.Y = min(crop.Min.Y, y)
		crop.Max.X = max(crop.Max.X, x+1)
		crop.Max.Y = max(crop.Max.Y, y+1)
	}
	if crop.Empty() {
		clear(background)
		crop = pic.Bounds()
	}
	return pic, background, crop
}

func distance(a, b color.RGBA) int {
	dr, dg, db := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
	return max(dr, -dr, dg, -dg, db, -db)
}

func portraitView(src image.Image, spec product, mono bool) image.Image {
	pic, bg, crop := portraitMask(src)
	dst := image.NewRGBA(image.Rect(0, 0, viewSize, viewSize))
	paper, top, front, ink := color.RGBA{242, 241, 235, 255}, color.RGBA{255, 253, 245, 255}, color.RGBA{228, 224, 209, 255}, color.RGBA{173, 170, 155, 255}
	if mono {
		whitePLA(pic, bg)
	}
	draw.Draw(dst, dst.Bounds(), image.NewUniform(paper), image.Point{}, draw.Src)
	radius := min(460, 370*spec.Width/(spec.Height-12))
	// Orthographic view of the oval base with a straight lettering face.
	for dx := -radius; dx <= radius; dx++ {
		d := int(52 * math.Sqrt(1-math.Pow(float64(dx)/float64(radius), 2)))
		back, lip := 820-d, 820+min(d, 41)
		for y := back; y <= lip+70; y++ {
			c := top
			if y > lip {
				c = front
			}
			if y < back+3 || y >= lip-1 && y <= lip+1 || y >= lip+68 || dx <= 2-radius || dx >= radius-2 {
				c = ink
			}
			dst.SetRGBA(500+dx, y, c)
		}
	}
	scale := math.Min(float64(radius*2-30)/float64(crop.Dx()), 750/float64(crop.Dy()))
	width, height := max(1, int(float64(crop.Dx())*scale)), max(1, int(float64(crop.Dy())*scale))
	for y := 0; y < height; y++ {
		sy := crop.Min.Y + y*crop.Dy()/height
		for x := 0; x < width; x++ {
			sx := crop.Min.X + x*crop.Dx()/width
			if bg[sy*pic.Rect.Dx()+sx] {
				continue
			}
			c := pic.RGBAAt(sx, sy)
			dst.SetRGBA(500-width/2+x, 824-height+y, c)
		}
	}
	return dst
}

// Compress pigment differences but retain relief, highlights and local shadows.
// A summed-area table keeps the illumination estimate independent of blur radius.
func whitePLA(pic *image.RGBA, background []bool) {
	w, h := pic.Rect.Dx(), pic.Rect.Dy()
	stride := w + 1
	sums := make([]int32, stride*(h+1))
	counts := make([]int32, len(sums))
	luma := func(x, y int) int32 {
		c := pic.RGBAAt(x, y)
		return (54*int32(c.R) + 183*int32(c.G) + 19*int32(c.B)) >> 8
	}
	for y := range h {
		var sum, n int32
		for x := range w {
			i := (y+1)*stride + x + 1
			if !background[y*w+x] {
				sum += luma(x, y)
				n++
			}
			sums[i] = sums[i-stride] + sum
			counts[i] = counts[i-stride] + n
		}
	}
	radius := max(2, max(w, h)/44)
	for y := range h {
		for x := range w {
			if background[y*w+x] {
				continue
			}
			x1, x2 := max(0, x-radius), min(w, x+radius+1)
			y1, y2 := max(0, y-radius)*stride, min(h, y+radius+1)*stride
			box := func(a []int32) int32 { return a[y2+x2] - a[y1+x2] - a[y2+x1] + a[y1+x1] }
			local := float64(box(sums)) / float64(box(counts))
			l := float64(luma(x, y))
			shade := int(202 + 45*math.Sqrt(l/255) + 50*math.Tanh((l-local)/62))
			v := uint8(max(130, min(252, shade)))
			pic.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
}

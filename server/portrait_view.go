package main

import (
	"image"
	"image/color"
	"math"
)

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

type depthEstimator func(*image.RGBA) ([]float32, error)

// Both views share the crop, silhouette, background and physical base.
func portraitView(src image.Image, spec product, estimate depthEstimator) (image.Image, error) {
	pic, bg, crop := portraitMask(src)
	if estimate != nil {
		depth, err := estimate(pic)
		if err != nil {
			return nil, err
		}
		if err = calibrateDepth(depth, bg, crop); err != nil {
			return nil, err
		}
		refineRelief(pic, bg, depth)
		pic = renderPLA(pic.Rect.Dx(), pic.Rect.Dy(), bg, depth)
	}
	dst := image.NewRGBA(image.Rect(0, 0, viewSize, viewSize))
	radius := min(460, 370*spec.Width/(spec.Height-12))
	drawStand(dst, radius)
	scale := math.Min(float64(radius*2-30)/float64(crop.Dx()), 750/float64(crop.Dy()))
	width, height := max(1, int(float64(crop.Dx())*scale)), max(1, int(float64(crop.Dy())*scale))
	// Supersample the original mask identically in both views. A white
	// background pixel must not become a halo around a dark lock of hair.
	for y := range height {
		for x := range width {
			dx, dy := 500-width/2+x, 824-height+y
			paper := dst.RGBAAt(dx, dy)
			var r, g, b int
			for j := range 3 {
				sy := crop.Min.Y + (6*y+2*j+1)*crop.Dy()/(6*height)
				for k := range 3 {
					sx := crop.Min.X + (6*x+2*k+1)*crop.Dx()/(6*width)
					c := paper
					if !bg[sy*pic.Rect.Dx()+sx] {
						c = pic.RGBAAt(sx, sy)
					}
					r += int(c.R)
					g += int(c.G)
					b += int(c.B)
				}
			}
			dst.SetRGBA(dx, dy, color.RGBA{uint8(r / 9), uint8(g / 9), uint8(b / 9), 255})
		}
	}
	return dst, nil
}

// A soft charcoal sweep gives the white silhouette contrast without a drawn outline.
func drawStand(dst *image.RGBA, radius int) {
	for y := range viewSize {
		for x := range viewSize {
			u, v := float64(x-500)/float64(radius), float64(y-904)/64
			level := 43 + .023*float64(x) + .009*float64(y) - 33*math.Exp(-1.7*(u*u+v*v))
			g := uint8(level)
			dst.SetRGBA(x, y, color.RGBA{g, g, g + 3, 255})
		}
	}
	for dx := -radius; dx <= radius; dx++ {
		u := float64(dx) / float64(radius)
		d := int(52 * math.Sqrt(1-u*u))
		back, lip := 820-d, 820+min(d, 41)
		for y := back; y <= lip+70; y++ {
			shade := 230 + 12*u - 52*math.Exp(-4*u*u-math.Pow(float64(y-817)/20, 2))
			if y > lip {
				shade = 200 + 15*u + 29*math.Pow(u, 3) - .12*float64(y-lip)
				if y < lip+5 {
					shade += float64(lip+5-y) * 7
				}
				if y > lip+65 {
					shade -= float64(y-lip-65) * 5
				}
			}
			dst.SetRGBA(500+dx, y, porcelain(shade))
		}
	}
}

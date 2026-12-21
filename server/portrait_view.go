package main

import (
	"image"
	"image/color"
	"math"
)

const viewSize = 1000

// Start with the border-connected backdrop.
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
		return pic, background, pic.Bounds()
	}
	if min(w, h) >= 256 {
		clearAirGaps(pic, background, corners[0], crop)
		crop = trimPlatform(pic, background, crop)
	}
	return pic, background, crop
}

func distance(a, b color.RGBA) int {
	dr, dg, db := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
	return max(dr, -dr, dg, -dg, db, -db)
}

// Use this exact composition as the input to the material edit.
func standRadius(spec product) int { return min(460, 370*spec.Width/(spec.Height-12)) }

func portraitView(src image.Image, spec product) *image.RGBA {
	pic, bg, crop := portraitMask(src)
	dst := image.NewRGBA(image.Rect(0, 0, viewSize, viewSize))
	radius := standRadius(spec)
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
	return dst
}

// A soft charcoal sweep gives the white silhouette contrast without a drawn outline.
func drawStand(dst *image.RGBA, radius int) {
	for y := dst.Rect.Min.Y; y < dst.Rect.Max.Y; y++ {
		for x := dst.Rect.Min.X; x < dst.Rect.Max.X; x++ {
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

func porcelain(v float64) color.RGBA {
	v = max(60, min(251, v))
	return color.RGBA{uint8(v + 4), uint8(v + 1), uint8(v - 7), 255}
}

// A closed gap (for example, between touching heads and shoulders) cannot
// be reached from the border. Only accept flat paper-white islands with a
// solid white interior. Keep small highlights and shaded white clothing.
func clearAirGaps(pic *image.RGBA, bg []bool, paper color.RGBA, crop image.Rectangle) {
	if min(paper.R, paper.G, paper.B) < 248 {
		return
	}
	w := pic.Rect.Dx()
	size := max(3, min(crop.Dx(), crop.Dy())/200)
	for y := crop.Min.Y + size; y < crop.Max.Y-size; y++ {
		for x := crop.Min.X + size; x < crop.Max.X-size; x++ {
			i := y*w + x
			if bg[i] || distance(pic.RGBAAt(x, y), paper) > 6 {
				continue
			}
			solid := true
			for dy := -size; dy <= size && solid; dy++ {
				for dx := -size; dx <= size; dx++ {
					if distance(pic.RGBAAt(x+dx, y+dy), paper) > 6 {
						solid = false
						break
					}
				}
			}
			if !solid {
				continue
			}
			queue := []int{i}
			bg[i] = true
			for k := 0; k < len(queue); k++ {
				for _, n := range []int{queue[k] - 1, queue[k] + 1, queue[k] - w, queue[k] + w} {
					if n >= 0 && n < len(bg) && !bg[n] && distance(pic.RGBAAt(n%w, n/w), paper) <= 22 {
						bg[n] = true
						queue = append(queue, n)
					}
				}
			}
		}
	}
}

// Some earlier illustrations include a thin, wide mounting disc. Identify a
// nearly uniform continuous strip across the bottom. Never trim separate feet.
func trimPlatform(pic *image.RGBA, bg []bool, crop image.Rectangle) image.Rectangle {
	w, h := crop.Dx(), crop.Dy()
	if w < 160 || h < 160 {
		return crop
	}
	start := crop.Max.Y
	for y := crop.Max.Y - 1; y >= crop.Max.Y-h/10; y-- {
		sample := pic.RGBAAt(crop.Min.X+w/2, y)
		solid, similar := 0, 0
		for x := crop.Min.X; x < crop.Max.X; x++ {
			if bg[y*pic.Rect.Dx()+x] {
				continue
			}
			solid++
			if distance(sample, pic.RGBAAt(x, y)) <= 38 {
				similar++
			}
		}
		if solid*100 >= 94*w && similar*100 >= 65*w && min(sample.R, sample.G, sample.B) >= 120 {
			start = y
		} else if start < crop.Max.Y {
			break
		}
	}
	if depth := crop.Max.Y - start; depth >= h/40 && depth < h/10 {
		// Keep the contact shadows but merge the exposed lip into the
		// white top face. Leave the original modeling file untouched.
		crop.Max.Y = start + depth/8
		surface := pic.RGBAAt(crop.Min.X+w/2, start)
		for y := max(crop.Min.Y, start-depth); y < crop.Max.Y; y++ {
			left, right := crop.Min.X, crop.Max.X-1
			for left < right && bg[y*pic.Rect.Dx()+left] {
				left++
			}
			for left < right && bg[y*pic.Rect.Dx()+right] {
				right--
			}
			if (right-left)*100 < 95*w {
				continue
			}
			for x := left; x <= right; x++ {
				c := pic.RGBAAt(x, y)
				if min(c.R, c.G, c.B) > 145 && distance(c, surface) < 45 {
					pic.SetRGBA(x, y, porcelain(float64(c.G)+9))
				}
			}
		}
	}
	return crop
}

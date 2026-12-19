package main

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"
)

func TestPortraitProducts(t *testing.T) {
	seen := map[string]bool{}
	for i, cny := range []int{8900, 11900, 15900, 19900, 23900, 27900} {
		n := i + 1
		p := portrait(n)
		if seen[p.SKU] || p.People != n || p.CNY != cny || p.USD != 4999+i*2000 {
			t.Fatal("product", p)
		}
		seen[p.SKU] = true
		for k := 0; k <= 7; k++ {
			want := k == 1 || k == n || (n == 1 && (k == 2 || k == 3))
			if validPortraitCount(n, k) != want {
				t.Fatal("photo validation", n, k)
			}
		}
	}
	if !strings.Contains(portraitComposition(6, 6), "two staggered rows") || !strings.Contains(portraitComposition(5, 1), "exactly 5") {
		t.Fatal("missing composition constraints")
	}
}

func TestPrintComparison(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 100, 100))
	fill := func(rect image.Rectangle, c color.Color) {
		draw.Draw(src, rect, image.NewUniform(c), image.Point{}, draw.Src)
	}
	white := color.RGBA{255, 255, 255, 255}

	fill(src.Bounds(), white)
	fill(image.Rect(15, 10, 85, 90), color.RGBA{144, 48, 32, 255})
	fill(image.Rect(25, 35, 75, 55), color.Black)
	fill(image.Rect(35, 40, 65, 50), white)
	for _, n := range []int{1, 6} {
		view := portraitView(src, portrait(n), true)
		full := portraitView(src, portrait(n), false)
		shades := map[uint8]bool{}
		for y := 0; y < viewSize; y++ {
			for x := 0; x < viewSize; x++ {
				c := view.At(x, y).(color.RGBA)
				if c == full.At(x, y) {
					continue
				}
				if y >= 824 || c.R != c.G || c.G != c.B || c.A != 255 {
					t.Fatal("changed base or retained pigment", x, y)
				}
				shades[c.R] = true
			}
		}
		if len(shades) < 4 || view.At(50, 100) != full.At(50, 100) || view.At(500, 700) == full.At(500, 700) || view.At(500, 890) == view.At(500, 980) {
			t.Fatal("lost relief, backdrop or shared base")
		}
	}
}

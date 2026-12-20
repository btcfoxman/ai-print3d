package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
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
	predict := func(pic *image.RGBA) ([]float32, error) {
		z := make([]float32, len(pic.Pix)/4)
		for i := range z {
			x := float32(i%100 - 50)
			z[i] = 1 - x*x/2500
		}
		return z, nil
	}
	for _, n := range []int{1, 6} {
		print, err := portraitView(src, portrait(n), predict)
		if err != nil {
			t.Fatal(err)
		}
		full, _ := portraitView(src, portrait(n), nil)
		if print.At(50, 100) != full.At(50, 100) || print.At(500, 890) != full.At(500, 890) || print.At(500, 700) == full.At(500, 700) {
			t.Fatal("changed background or plinth")
		}
		if print.At(500, 450) == print.At(650, 450) {
			t.Fatal("pigment leaked into material or lighting is flat")
		}
	}
	// Changing the source pigment of a flat region must not change its white material.
	var surface [2]color.Color
	for i, c := range []color.RGBA{{8, 10, 12, 255}, {218, 45, 88, 255}} {
		fill(image.Rect(15, 10, 85, 90), c)
		result, err := portraitView(src, portrait(1), predict)
		if err != nil {
			t.Fatal(err)
		}
		surface[i] = result.At(500, 500)
	}
	if surface[0] != surface[1] {
		t.Fatal("pigment changed the white material")
	}
	failed := errors.New("missing model")
	if _, err := portraitView(src, portrait(1), func(*image.RGBA) ([]float32, error) { return nil, failed }); err != failed {
		t.Fatal("silently substituted a filter")
	}
}

func TestOfflinePrint(t *testing.T) {
	if os.Getenv("RENDER_SAMPLE") != "1" {
		t.Skip("requires packaged depth runtime")
	}
	f, err := os.Open("testdata/figurine.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	photo, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the same dynamic model dimensions used by multi-person orders.
	for _, shape := range [][2]int{{480, 640}, {640, 480}} {
		sample := image.NewRGBA(image.Rect(0, 0, shape[0], shape[1]))
		draw.Draw(sample, sample.Bounds(), photo, image.Pt(300, 160), draw.Src)
		if _, err := estimateDepth(context.Background(), sample); err != nil {
			t.Fatal("aspect ratio", shape, err)
		}
	}
	for _, mode := range []string{"color", "white"} {
		var estimate depthEstimator
		if mode == "white" {
			estimate = func(pic *image.RGBA) ([]float32, error) { return estimateDepth(context.Background(), pic) }
		}
		view, err := portraitView(photo, portrait(1), estimate)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, view, &jpeg.Options{Quality: 92}); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("SHOW_SYNTHETIC") == "1" {
			b := base64.StdEncoding.EncodeToString(buf.Bytes())
			for len(b) > 0 {
				n := min(len(b), 3000)
				fmt.Println("DEMO_" + mode + " " + b[:n])
				b = b[n:]
			}
		}
	}
}

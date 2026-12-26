package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"os/exec"
	"testing"
)

func TestLocalMontageKeepsMixedPhotoSizesAndBlendsInOrder(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	t.Setenv("MEDIA_DIR", t.TempDir())
	var photos []string
	for i, size := range []image.Point{{640, 300}, {300, 512}, {300, 300}, {512, 300}, {301, 521}} {
		img := image.NewRGBA(image.Rectangle{Max: size})
		fill := color.RGBA{R: 240, A: 255}
		if i%2 == 1 {
			fill = color.RGBA{B: 240, A: 255}
		}
		draw.Draw(img, img.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
		key := token(20) + ".jpg"
		f, err := os.Create(path(key))
		if err != nil {
			t.Fatal(err)
		}
		err = jpeg.Encode(f, img, nil)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		photos = append(photos, key)
	}
	key, err := new(job).montage(photos)
	if err != nil {
		t.Fatal(err)
	}
	// One central pixel per frame. Check the whole timeline including the
	// midpoint of the first dissolve and the final mixed-orientation input.
	pixels, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", path(key), "-vf", "crop=16:16,scale=1:1",
		"-pix_fmt", "rgb24", "-f", "rawvideo", "-").Output()
	if err != nil || len(pixels) != 25*24*3 {
		t.Fatalf("expected 600 frames, got %d (%v)", len(pixels)/3, err)
	}
	for i := range photos {
		frame := (i*5 + 2) * 24
		if pixels[3*frame+2*(i%2)] < 180 {
			t.Fatalf("unexpected colour in shot %d", i)
		}
	}
	mid := 3 * (5*24 + 6)
	if pixels[mid] < 70 || pixels[mid+2] < 70 {
		t.Fatal("missing crossfade")
	}
}

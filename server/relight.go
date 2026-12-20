package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// The depth helper is offline. Its only inputs are dimensions and uncompressed
// pixels from the generated illustration. No file paths or tokens are passed.
func estimateDepth(ctx context.Context, pic *image.RGBA) ([]float32, error) {
	timeout, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	w, h := pic.Rect.Dx(), pic.Rect.Dy()
	cmd := exec.CommandContext(timeout, "/usr/bin/python3", "-I", "-B", "/opt/relief/depth.py", strconv.Itoa(w), strconv.Itoa(h))
	cmd.Stdin = bytes.NewReader(pic.Pix)
	cmd.Env = []string{"OMP_NUM_THREADS=1", "OPENBLAS_NUM_THREADS=1"}
	raw, err := cmd.Output()
	if err != nil || len(raw) != 4*w*h {
		return nil, errors.New("depth estimation unavailable")
	}
	depth := make([]float32, w*h)
	for i := range depth {
		depth[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return depth, nil
}

// Calibrate only on the sculpture; a distant backdrop is not part of its thickness.
func calibrateDepth(depth []float32, bg []bool, bounds image.Rectangle) error {
	samples := make([]float32, 0, len(depth)/4)
	for i, z := range depth {
		if !bg[i] && i%4 == 0 {
			samples = append(samples, z)
		}
	}
	if len(samples) < 4 {
		return errors.New("empty foreground")
	}
	slices.Sort(samples)
	lo, hi := samples[len(samples)/100], samples[len(samples)*99/100]
	if hi <= lo {
		return errors.New("no relief")
	}
	scale := float32(bounds.Dy()) * .205 / (hi - lo)
	for i, z := range depth {
		depth[i] = (z - lo) * scale
	}
	return nil
}

// Smooth quantization speckle without blending the empty background into
// the silhouette. Add only fine relief at seams, smiles and other small
// features lost at model resolution. Constant pigment offsets cancel out.
func refineRelief(pic *image.RGBA, bg []bool, z []float32) {
	w, h := pic.Rect.Dx(), pic.Rect.Dy()
	r := max(1, max(w, h)/370)
	blur := func(src []float32, k int) []float32 {
		out := make([]float32, len(src))
		for _, step := range []int{1, w} {
			for i := range src {
				if bg[i] {
					continue
				}
				pos, limit := i%w, w
				if step != 1 {
					pos, limit = i/w, h
				}
				var sum, n float32
				for j := max(-pos, -k); j <= min(limit-1-pos, k); j++ {
					at := i + j*step
					if !bg[at] {
						sum += src[at]
						n++
					}
				}
				out[i] = sum / n
			}
			src, out = out, src
		}
		return src
	}
	for range 4 {
		blur(z, r+2)
	}
	detail := make([]float32, len(z))
	for i := range detail {
		p := pic.Pix[i*4:]
		detail[i] = float32(.25*float64(p[0]) + .60*float64(p[1]) + .15*float64(p[2]))
	}
	blur(detail, r)
	coarse := blur(slices.Clone(detail), 4*r)
	for i, v := range detail {
		z[i] += float32(r) * 1.8 * float32(math.Tanh(float64(v-coarse[i])/44))
	}
}

// Diffuse key light from the upper right, broad fill and contact shadows.
// The shader receives no color values. A dark sunglass lens and a white shoe
// with the same surface orientation are made of the same material.
func renderPLA(w, h int, bg []bool, depth []float32) *image.RGBA {
	result := image.NewRGBA(image.Rect(0, 0, w, h))
	radius := max(1, max(w, h)/300)
	for y := range h {
		for x := range w {
			i := y*w + x
			if bg[i] {
				continue
			}
			z := float64(depth[i])
			offset := func(dx, dy int) float64 {
				u, v := x+dx, y+dy
				if u < 0 || v < 0 || u >= w || v >= h || bg[v*w+u] {
					return -1.4 * math.Hypot(float64(dx), float64(dy))
				}
				return float64(depth[v*w+u]) - z
			}
			normal := func(ax, ay int) float64 {
				grad := func(r int) float64 {
					a, b := offset(-r*ax, -r*ay), offset(r*ax, r*ay)
					k := 2.5 * float64(r)
					return (max(-k, min(k, a)) - max(-k, min(k, b))) / float64(2*r)
				}
				return .65*grad(radius) + .35*grad(3*radius)
			}
			nx, ny := normal(1, 0), normal(0, 1)
			nz := 1 / math.Sqrt(1+nx*nx+ny*ny)
			light := (.72*nx - .48*ny + .50) * nz
			// Measure occlusion from depth above the local tangent plane.
			occ := 0.
			for _, d := range [8][2]int{{1, 0}, {1, -1}, {0, -1}, {-1, -1}, {-1, 0}, {-1, 1}, {0, 1}, {1, 1}} {
				horizon := 0.
				for _, r := range [3]int{radius * 2, radius * 6, radius * 16} {
					dz := offset(d[0]*r, d[1]*r)
					if dz <= 0 {
						continue
					}
					horizon = max(horizon, min(1, (dz/float64(r)+.55*(nx*float64(d[0])+ny*float64(d[1])))*.62))
				}
				occ += horizon
			}
			diffuse := math.Sqrt(max(0, min(1, (light+.47)/1.47)))
			value := 129 + 118*diffuse + 13*(1-nz) - 7.5*occ
			result.SetRGBA(x, y, porcelain(value))
		}
	}
	return result
}

func porcelain(v float64) color.RGBA {
	v = max(60, min(251, v))
	return color.RGBA{uint8(v + 4), uint8(v + 1), uint8(v - 7), 255}
}

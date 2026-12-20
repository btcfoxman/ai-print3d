package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"net/http"
	"os"
	"time"
)

// The two-core API host runs at most one depth inference. Keep only a few
// finished white PNGs in memory; file() always checks access before this point.
var printSlot = make(chan struct{}, 1)

type printEntry struct {
	key     string
	expires time.Time
	png     []byte
}

var recentPrints [6]printEntry
var printIndex int

func servePortrait(w http.ResponseWriter, r *http.Request, id, key string, mono bool) {
	var people int
	if db.QueryRow(r.Context(), "SELECT people FROM orders WHERE id=$1", id).Scan(&people) != nil {
		fail(w, 404, "Missing order")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	var estimate depthEstimator
	if mono {
		select {
		case printSlot <- struct{}{}:
			defer func() { <-printSlot }()
		case <-r.Context().Done():
			return
		case <-time.After(40 * time.Second):
			fail(w, 503, "Print preview busy")
			return
		}
		for _, entry := range recentPrints {
			if entry.key == key && entry.expires.After(time.Now()) {
				w.Header().Set("Content-Type", "image/png")
				w.Write(entry.png)
				return
			}
		}
		estimate = func(pic *image.RGBA) ([]float32, error) { return estimateDepth(r.Context(), pic) }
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
	result, err := portraitView(src, portrait(people), estimate)
	if err != nil {
		if !errors.Is(r.Context().Err(), context.Canceled) {
			log.Printf("Print preview: %v", err)
		}
		fail(w, 503, "Print preview unavailable")
		return
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if enc.Encode(&buf, result) != nil {
		fail(w, 503, "Preview encoding failed")
		return
	}
	if mono {
		recentPrints[printIndex] = printEntry{key, time.Now().Add(10 * time.Minute), buf.Bytes()}
		printIndex = (printIndex + 1) % len(recentPrints)
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(buf.Bytes())
}

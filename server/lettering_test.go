package main

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArtLetteringFitsBase(t *testing.T) {
	for _, sample := range []string{"MIA", "Luna & Leo", "时光有你", "我们仨 2026", strings.Repeat("家", 18)} {
		for _, spec := range products {
			mask, err := letterMask(sample, spec, viewSize)
			if err != nil || mask == nil {
				t.Fatal(sample, err)
			}
			bounds := image.Rectangle{}
			for y := range mask.Rect.Dy() {
				for x := range mask.Rect.Dx() {
					if mask.AlphaAt(x, y).A > 15 {
						bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
					}
				}
			}
			if bounds.Empty() || bounds.Dy() > 43 || bounds.Min.Y < 11 || bounds.Max.Y > 59 || bounds.Dx() > standRadius(spec)*11/10+2 || bounds.Min.X+bounds.Max.X < 988 || bounds.Min.X+bounds.Max.X > 1012 {
				t.Fatal(sample, spec.People, bounds)
			}
		}
	}
	if m, err := letterMask("  ", portrait(1), 1000); m != nil || err != nil {
		t.Fatal("empty inscription")
	}
	if _, err := letterMask("\U0010ffff", portrait(1), 1000); err == nil {
		t.Fatal("missing glyph")
	}
}

func TestLetteringProof(t *testing.T) {
	checkoutDatabase(t)
	cookie, owner := loginFixture(t)
	id := token(14)
	if _, err := db.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,stage) VALUES($1,$2,'cn',8900,'cny','paid')", id, owner); err != nil {
		t.Fatal(err)
	}
	h := routes()
	for _, tc := range []struct {
		text     string
		status   int
		signedIn bool
	}{
		{"时光有你", 403, false}, {"时光有你", 200, true}, {"\U0010ffff", 422, true}, {strings.Repeat("A", 19), 400, true},
	} {
		req := httptest.NewRequest("POST", "/orders/"+id+"/lettering", strings.NewReader(`{"engraving":"`+tc.text+`"}`))
		if tc.signedIn {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatal(tc.text, w.Code)
		}
		if tc.status == 200 {
			pic, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
			if err != nil || pic.Bounds().Dy() != 83 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("invalid preview", err)
			}
		}
	}
	var ok bool
	if err := db.QueryRow(ctx, "SELECT engraving='' AND draws=0 AND NOT EXISTS(SELECT FROM jobs WHERE oid=$1) FROM orders WHERE id=$1", id).Scan(&ok); err != nil || !ok {
		t.Fatal("preview mutated order", err)
	}
}

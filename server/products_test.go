package main

import (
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

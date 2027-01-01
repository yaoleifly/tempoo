package ui

import (
	"math/rand"
	"testing"
)

// TestSpanPaintInIsAt checks that in, which runs and textForeground read
// glyphs in order by, says what at's search does, empty spans included.
func TestSpanPaintInIsAt(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for range 2000 {
		sp := &spanPaint{}
		end := 0
		for n := r.Intn(8); n > 0; n-- {
			end += r.Intn(4) // empty spans too
			sp.ends = append(sp.ends, end)
			sp.spans = append(sp.spans, Span{})
		}
		for c := -1; c <= end+2; c++ {
			at := sp.at(c)
			for k := -1; k < len(sp.ends); k++ {
				if got := sp.in(k, c); got != (at == k) {
					t.Fatalf("ends %v rune %d: in(%d) %v, at %d", sp.ends, c, k, got, at)
				}
			}
		}
	}
}

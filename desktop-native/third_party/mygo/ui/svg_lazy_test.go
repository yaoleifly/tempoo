package ui

import (
	"bytes"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// lazily has LazySVG wait for its first use, as outside a test's binary.
func lazily(t *testing.T) {
	t.Helper()
	old := parseLazySVGs
	parseLazySVGs = false
	t.Cleanup(func() { parseLazySVGs = old })
}

const lazyTestSVG = `<svg viewBox="0 0 24 12" fill="none" stroke="currentColor" stroke-width="2"><path d="M3 3h18v6H3z"/></svg>`

// TestLazySVGDrawsTheSame: an icon and a picture of a LazySVG show the pixels
// of MustParseSVG's, before and after the collector took its document.
func TestLazySVGDrawsTheSame(t *testing.T) {
	lazily(t)
	parses := 0
	lazy := LazySVG(func() string { parses++; return lazyTestSVG })
	if parses != 0 {
		t.Fatal("parsed before it was shown")
	}
	size := float32(24)
	shot := func(s *SVG) *Tester {
		return NewTester(func(c *Context) {
			Column(c).Fill().Background(Hex("#ffffff")).Padding(8).Gap(8).Children(func() {
				Icon(c, s).FontSize(size).TextColor(Hex("#123456"))
				Image(c, s).Size(2*size, size).TextColor(Hex("#654321"))
			})
		}, 120, 160)
	}
	a, b := shot(lazy), shot(MustParseSVG([]byte(lazyTestSVG)))
	a.Frame()
	b.Frame()
	if !bytes.Equal(a.Image().Pix, b.Image().Pix) {
		t.Fatal("not MustParseSVG's pixels")
	}
	if parses != 1 {
		t.Fatalf("parsed %d times to be shown once", parses)
	}
	for range 3 {
		runtime.GC()
	}
	size = 31
	a.Frame()
	b.Frame()
	if !bytes.Equal(a.Image().Pix, b.Image().Pix) {
		t.Fatal("not MustParseSVG's pixels at another size")
	}
	if parses != 2 {
		t.Fatalf("parsed %d times, want 2: again once the first document was collected", parses)
	}
}

func TestLazySVGManyAtOnce(t *testing.T) {
	lazily(t)
	s := LazySVG(func() string { return lazyTestSVG })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if w, h := s.Size(); w != 24 || h != 12 {
				t.Errorf("size %v×%v, want 24×12", w, h)
			}
			if !s.usesCurrentColor() || s.document() == nil {
				t.Error("not the document")
			}
		})
	}
	wg.Wait()
}

func TestLazySVGInErrorPanicsInTests(t *testing.T) {
	defer func() {
		if r := recover(); r == nil || !strings.HasPrefix(r.(string), "ui: ") {
			t.Fatalf("recovered %v, want ParseSVG's error", r)
		}
	}()
	LazySVG(func() string { return "<svg" })
}

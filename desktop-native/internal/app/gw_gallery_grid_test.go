package app

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// gwGridTester shows a Gallery of n pictures, each a tall PNG; sized says
// whether the server gives their shape, a square one so all are in view.
func gwGridTester(t *testing.T, n int, sized bool) (*App, *ui.Tester) {
	t.Helper()
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 10, 30)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(buf.Bytes())
	}))
	t.Cleanup(srv.Close)
	a := New()
	t.Cleanup(a.Close)
	a.client = api.NewClient(srv.URL)
	g := &a.gw().gal
	for i := range n {
		img := api.GwImage{ID: fmt.Sprintf("m%d-0", i), MediaType: "image/png", URL: fmt.Sprintf("%s/%d.png", srv.URL, i)}
		if sized {
			w, h := 10.0, 10.0
			img.Width, img.Height = &w, &h
		}
		g.images = append(g.images, img)
	}
	g.total = n
	gt := ui.NewTester(a.gwGalleryView, 1200, 800)
	gt.Frame()
	gt.Frame()
	return a, gt
}

// Remove pressed on any card, with the rest of the grid still to draw,
// takes that card and no other.
func TestGalleryRemoveFromCard(t *testing.T) {
	const n = 6
	for i := range n {
		a, gt := gwGridTester(t, n, true)
		g := &a.gw().gal
		cell := g.layout[i]
		// The grid starts below the header, inside the page's padding.
		gt.Move(13+cell.x+cell.w/2, wxGalHeadH+13+wxGalTopGap()+cell.y+cell.h/2)
		gt.Frame()
		gt.Advance(300 * time.Millisecond)
		if err := gt.Click("Remove from Gallery"); err != nil {
			t.Fatalf("card %d: %v", i, err)
		}
		gt.Frame()
		if len(g.images) != n-1 || len(g.layout) != n-1 {
			t.Fatalf("card %d: %d images, %d cells", i, len(g.images), len(g.layout))
		}
		for _, img := range g.images {
			if img.ID == fmt.Sprintf("m%d-0", i) {
				t.Fatalf("card %d is still there", i)
			}
		}
	}
}

// Pictures of unknown shape lay the grid out again as they load.
func TestGalleryLaysOutLoadedShapes(t *testing.T) {
	a, gt := gwGridTester(t, 6, false)
	g := &a.gw().gal
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		gt.Frame()
		tall := 0
		for _, c := range g.layout {
			if c.h > 2.9*c.w {
				tall++
			}
		}
		if tall == len(g.images) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the grid kept its guess: %+v", g.layout)
}

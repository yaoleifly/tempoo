package ui

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"testing"
	"time"
)

// TestSmallFrameKeepsNothingOfALargeOne: what a frame lists of its elements
// goes with it. The lists are used again by the next frame, and their tails,
// past a smaller frame's end, held every state of the largest frame so far:
// four thousand after a launch, nine megabytes.
func TestSmallFrameKeepsNothingOfALargeOne(t *testing.T) {
	rows := 400
	tt := NewTester(func(c *Context) {
		Column(c).Fill().Children(func() {
			for i := range rows {
				Row(c.Key(i)).Height(20).Label("row").OnClick(func() {}).Children(func() { Text(c, "row") })
			}
		})
	}, 200, 9000)
	tt.Frame()
	rt := tt.rt
	if len(rt.hits) < rows {
		t.Fatalf("%d hit elements of %d rows", len(rt.hits), rows)
	}
	rows = 3
	tt.Frame()
	tt.Frame()
	for i, h := range rt.hits[len(rt.hits):cap(rt.hits)] {
		if h != (hit{}) {
			t.Fatalf("hits[%d+%d] still holds an element of an earlier frame", len(rt.hits), i)
		}
	}
	for i, l := range rt.labels[len(rt.labels):cap(rt.labels)] {
		if l != (labelNode{}) {
			t.Fatalf("labels[%d+%d] still holds an element of an earlier frame", len(rt.labels), i)
		}
	}
}

// TestDecodeBitmapWithin: an icon kept small shows the pixels of the whole
// one, and holds a sixteenth of them.
func TestDecodeBitmapWithin(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 512, 512))
	for i := range src.Pix {
		src.Pix[i] = byte(i*7 + i/2048*31)
		if i%4 == 3 {
			src.Pix[i] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	whole, err := DecodeBitmap(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	small, err := DecodeBitmapWithin(buf.Bytes(), 128)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := small.Size(); w != 128 || h != 128 {
		t.Fatalf("%d×%d, want 128×128", w, h)
	}
	for _, px := range []int{16, 20, 32, 40, 44, 64} {
		a, b := whole.fitted(px, px), small.fitted(px, px)
		if a == nil || b == nil || !bytes.Equal(a.Pix, b.Pix) {
			t.Errorf("%d pixels: not the whole icon's", px)
		}
		if c := NewBitmapWithin(src, 128).fitted(px, px); a == nil || c == nil || !bytes.Equal(a.Pix, c.Pix) {
			t.Errorf("%d pixels: a picture kept small shows others than the whole one", px)
		}
	}
	if w, h := NewBitmapWithin(src, 300).Size(); w != 512 || h != 512 {
		t.Errorf("shown 300 wide it is %d×%d, want it whole", w, h)
	}
}

// TestTransitionAtRestIsSmall: an element that may move holds the channels
// of a move only while it moves, and goes on from the place it has when it
// is sent on again.
func TestTransitionAtRestIsSmall(t *testing.T) {
	x := float32(0)
	tt := NewTester(func(c *Context) {
		Row(c).Fill().Children(func() {
			Box(c).Key("before").Width(x).Height(20)
			Box(c).Key("it").Width(20).Height(20).
				Transition(ElementTransition{Position: true, Duration: 100 * time.Millisecond})
		})
	}, 400, 100)
	tt.Frame()
	tt.Frame()
	of := func() *transition {
		for _, r := range tt.rt.trans {
			return r
		}
		t.Fatal("no transition")
		return nil
	}
	if r := of(); r.ch != nil || r.match != nil || r.colorK != nil {
		t.Fatal("at rest from the start, and holds channels")
	}
	for _, to := range []float32{100, 300} {
		from := x
		x = to
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		if got := of().shown.x; got <= from || got >= to || of().ch == nil {
			t.Fatalf("halfway from %v to %v it shows at %v", from, to, got)
		}
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
		tt.Frame()
		if got := of().shown.x; got != to || of().ch != nil {
			t.Fatalf("there, it shows at %v of %v, channels %v", got, to, of().ch != nil)
		}
	}
}

// TestOnSoftwareDrawing: the app hears of a window drawn without a GPU, once.
func TestOnSoftwareDrawing(t *testing.T) {
	n := 0
	softwareDraw.once = sync.Once{}
	OnSoftwareDrawing(func() { n++ })
	defer OnSoftwareDrawing(nil)
	softwareDrawing()
	softwareDrawing()
	if n != 1 {
		t.Fatalf("called %d times", n)
	}
}

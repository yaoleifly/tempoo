//go:build darwin && sqreal

package darwin

// Real AppKit test of SetSquareCorners: a window with a hidden title bar
// and rounded corners goes borderless and square, keeps its frame and its
// other styles, miniaturizes from the Window menu's performMiniaturize:,
// and comes back titled and rounded.
//
//	go test -tags sqreal -count=1 -run Sq -v ./internal/darwin

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

func init() { runtime.LockOSThread() }

var sqMain = make(chan func(), 16)

func TestMain(m *testing.M) {
	load()
	registerClasses()
	app := send(class("NSApplication"), "sharedApplication")
	send(app, "setActivationPolicy:", 0)
	send(app, "finishLaunching")
	send(app, "activateIgnoringOtherApps:", 1)
	done := make(chan int, 1)
	go func() { done <- m.Run() }()
	mode := retain(nsString("kCFRunLoopDefaultMode"))
	for {
		select {
		case code := <-done:
			os.Exit(code)
		case fn := <-sqMain:
			fn()
		default:
			withPool(func() {

				ev := send(app, "nextEventMatchingMask:untilDate:inMode:dequeue:", ^uintptr(0), uintptr(send(class("NSDate"), "distantPast")), uintptr(mode), 1)
				if ev != 0 {
					send(app, "sendEvent:", uintptr(ev))
				}
			})
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func sqOn(fn func()) {
	d := make(chan struct{})
	sqMain <- func() { fn(); close(d) }
	<-d
}

type sqH struct{ platform.WindowHandler }

func (sqH) ShouldClose() bool  { return true }
func (sqH) Closed()            {}
func (sqH) Focused()           {}
func (sqH) Blurred()           {}
func (sqH) Resized()           {}
func (sqH) Moved()             {}
func (sqH) Minimized()         {}
func (sqH) Restored()          {}
func (sqH) TitleBarChanged()   {}
func (sqH) EnteredFullScreen() {}
func (sqH) LeftFullScreen()    {}

func TestSqSquareCorners(t *testing.T) {
	var w *window
	sqOn(func() {
		b := New()
		theBackend = b
		pw, err := b.NewWindow(&platform.WindowOptions{
			Width: 420, Height: 300, TitleBarStyle: "hidden", CornerRadius: 26,
			Resizable: true, Closable: true, Minimizable: true, HasShadow: true,
			TrafficLightPosition: &platform.Point{X: 12, Y: 12},
		}, sqH{})
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
		pw.Show()
		send(w.win, "makeKeyAndOrderFront:", 0)
	})
	time.Sleep(500 * time.Millisecond)
	state := func() (titled, resizable, mini bool, radius float64, frame NSRect, closeHidden bool) {
		sqOn(func() {
			titled, resizable, mini = w.hasStyle(styleTitled), w.hasStyle(styleResizable), w.hasStyle(styleMiniaturizable)
			_, _, radius, _ = TestMaterial(uintptr(w.win))
			frame = msgRect(w.win, sel("frame"))
			b := send(w.win, "standardWindowButton:", 0)
			closeHidden = b == 0 || sendBool(b, "isHidden")
		})
		return
	}
	ti, _, _, r, f0, ch := state()
	t.Logf("before: titled=%v radius=%v closeHidden=%v frame=%v", ti, r, ch, f0)
	if !ti || r != 26 || ch {
		t.Fatalf("before: titled %v radius %v closeHidden %v", ti, r, ch)
	}
	sqOn(func() { w.SetWindowButtonsHidden(true); w.SetSquareCorners(true) })
	time.Sleep(300 * time.Millisecond)
	ti, re, mi, r, f1, ch := state()
	t.Logf("square: titled=%v resizable=%v mini=%v radius=%v closeHidden=%v frame=%v", ti, re, mi, r, ch, f1)
	if ti || !re || !mi || r != 0 || f1 != f0 {
		t.Fatalf("square: titled %v resizable %v mini %v radius %v frame %v want %v", ti, re, mi, r, f1, f0)
	}
	sqOn(func() { send(w.win, "performMiniaturize:", 0) })
	time.Sleep(800 * time.Millisecond)
	var minid bool
	sqOn(func() { minid = sendBool(w.win, "isMiniaturized") })
	if !minid {
		t.Fatalf("performMiniaturize: on a square window did not miniaturize it")
	}
	sqOn(func() { send(w.win, "deminiaturize:", 0) })
	time.Sleep(800 * time.Millisecond)
	sqOn(func() { w.SetSquareCorners(false); w.SetWindowButtonsHidden(false) })
	time.Sleep(300 * time.Millisecond)
	ti, _, _, r, f2, ch := state()
	t.Logf("back: titled=%v radius=%v closeHidden=%v frame=%v", ti, r, ch, f2)
	if !ti || r != 26 || ch || f2 != f0 {
		t.Fatalf("back: titled %v radius %v closeHidden %v frame %v want %v", ti, r, ch, f2, f0)
	}
}

// SetCornerRadius rounds a rounded window anew, its shadow too; a square
// one keeps square corners and takes the new radius when rounded again.
func TestSqCornerRadius(t *testing.T) {
	var w *window
	sqOn(func() {
		b := New()
		theBackend = b
		pw, err := b.NewWindow(&platform.WindowOptions{
			Width: 420, Height: 300, TitleBarStyle: "hidden", CornerRadius: 16,
			Resizable: true, Closable: true, Minimizable: true, HasShadow: true,
		}, sqH{})
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
		pw.Show()
	})
	defer sqOn(func() { w.Close() })
	time.Sleep(300 * time.Millisecond)
	radius := func() (r float64) {
		sqOn(func() { _, _, r, _ = TestMaterial(uintptr(w.win)) })
		return
	}
	if r := radius(); r != 16 {
		t.Fatalf("created at 16: radius %v", r)
	}
	sqOn(func() { w.SetCornerRadius(26) })
	if r := radius(); r != 26 {
		t.Fatalf("SetCornerRadius(26): radius %v", r)
	}
	sqOn(func() { w.SetSquareCorners(true); w.SetCornerRadius(20) })
	if r := radius(); r != 0 {
		t.Fatalf("square, SetCornerRadius(20): radius %v, want 0", r)
	}
	sqOn(func() { w.SetSquareCorners(false) })
	if r := radius(); r != 20 {
		t.Fatalf("rounded again: radius %v, want 20", r)
	}
}

// A theme picked while the window is in full screen squares it as it
// comes out, and one put back there rounds it again (Discord: Alex): the
// call made in full screen used to be dropped, the window left round.
// Full screen needs the display awake: caffeinate -u first over ssh.
func TestSqSquareCornersPickedInFullScreen(t *testing.T) {
	var w *window
	sqOn(func() {
		b := New()
		theBackend = b
		pw, err := b.NewWindow(&platform.WindowOptions{
			Width: 420, Height: 300, TitleBarStyle: "hidden", CornerRadius: 26,
			Resizable: true, Closable: true, Minimizable: true, HasShadow: true, Fullscreenable: true,
			TrafficLightPosition: &platform.Point{X: 12, Y: 12},
		}, sqH{})
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
		pw.Show()
		send(w.win, "makeKeyAndOrderFront:", 0)
	})
	time.Sleep(500 * time.Millisecond)
	pick := func(square bool) (titled bool, radius float64) {
		full := func(v bool) {
			sqOn(func() { w.SetFullScreen(v) })
			for i := 0; i < 100; i++ {
				time.Sleep(100 * time.Millisecond)
				var fs bool
				sqOn(func() { fs = w.IsFullScreen() })
				if fs == v {
					time.Sleep(1500 * time.Millisecond) // the animation, then windowDidExitFullScreen:
					return
				}
			}
			t.Fatalf("full screen never became %v (the display asleep?)", v)
		}
		full(true)
		sqOn(func() { w.SetWindowButtonsHidden(square); w.SetSquareCorners(square) })
		full(false)
		sqOn(func() {
			titled = w.hasStyle(styleTitled)
			_, _, radius, _ = TestMaterial(uintptr(w.win))
		})
		return
	}
	if ti, r := pick(true); ti || r != 0 {
		t.Fatalf("square picked in full screen, out of it: titled %v radius %v", ti, r)
	}
	if ti, r := pick(false); !ti || r != 26 {
		t.Fatalf("round picked in full screen, out of it: titled %v radius %v", ti, r)
	}
}

// An opaque titled window's corners are AppKit's to cut: the window stays
// opaque, which its shadow is cheap for, and takes a new radius, square
// corners and a background as one that cuts its content does. A material
// needs a clear window, which cuts its own. // alma patch
func TestSqSystemRound(t *testing.T) {
	var w, vib *window
	sqOn(func() {
		b := New()
		theBackend = b
		open := func(o platform.WindowOptions) *window {
			o.Width, o.Height, o.TitleBarStyle, o.CornerRadius, o.HasShadow = 420, 300, "hidden", 26, true
			o.Resizable, o.Closable, o.Fullscreenable = true, true, true
			pw, err := b.NewWindow(&o, sqH{})
			if err != nil {
				t.Fatal(err)
			}
			pw.Show()
			return pw.(*window)
		}
		w = open(platform.WindowOptions{BackgroundColor: &platform.Color{R: 0x17, G: 0x17, B: 0x17, A: 0xff}})
		vib = open(platform.WindowOptions{})
	})
	time.Sleep(500 * time.Millisecond)
	check := func(w *window, what string, wantOpaque bool, want float64) {
		t.Helper()
		sqOn(func() {
			_, _, r, _ := TestMaterial(uintptr(w.win))
			if o := sendBool(w.win, "isOpaque"); o != wantOpaque || r != want {
				t.Errorf("%s: opaque %v radius %v, want %v %v", what, o, r, wantOpaque, want)
			}
		})
	}
	check(w, "opened", true, 26)
	sqOn(func() { w.SetCornerRadius(16) })
	check(w, "less round", true, 16)
	sqOn(func() { w.SetSquareCorners(true) })
	check(w, "square", true, 0)
	sqOn(func() { w.SetCornerRadius(26); w.SetSquareCorners(false) })
	check(w, "round again", true, 26)
	sqOn(func() {
		w.SetBackgroundColor(platform.Color{R: 0xff, A: 0xff})
		c := send(send(w.win, "backgroundColor"), "colorUsingColorSpace:", uintptr(send(class("NSColorSpace"), "sRGBColorSpace")))
		if r, a := msgFloat(c, sel("redComponent")), msgFloat(c, sel("alphaComponent")); r != 1 || a != 1 {
			t.Errorf("background: red %v alpha %v", r, a)
		}
	})
	check(w, "red", true, 26)
	check(vib, "without a material", true, 26)
	sqOn(func() { vib.SetVibrancy("sidebar") })
	check(vib, "with a material", false, 26)
	sqOn(func() {
		if !vib.systemBacking {
			t.Error("with a material: the content has no window color of its own")
		}
		vib.SetCornerRadius(16)
	})
	check(vib, "with a material, less round", false, 16)
	sqOn(func() { w.Close(); vib.Close() })
}

package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestMcCopySweepAlpha(t *testing.T) {
	// Top line starts fading in ahead of the bottom line during the cascade.
	top := mcCopySweepAlpha(100*time.Millisecond, 0, 6, false)
	bot := mcCopySweepAlpha(100*time.Millisecond, 5, 6, false)
	if top <= 0.8 || bot != 0 {
		t.Fatalf("at 100ms: top=%.3f bot=%.3f, want top>0.8 and bot==0", top, bot)
	}
	// Every band is fully lit during the calm hold window.
	holdAt := mcSweepCascade + mcSweepHold/2
	for i := range 6 {
		if a := mcCopySweepAlpha(holdAt, i, 6, false); a < 0.99 {
			t.Fatalf("hold band %d = %.3f, want 1", i, a)
		}
	}
	// Releases smoothly back to 0 at completion.
	midOut := mcCopySweepAlpha(mcSweepCascade+mcSweepHold+mcSweepOut/2, 2, 6, false)
	if midOut <= 0 || midOut >= 1 {
		t.Fatalf("mid fade-out = %.3f, want (0, 1)", midOut)
	}
	if end := mcCopySweepAlpha(mcSweepTotal, 5, 6, false); end != 0 {
		t.Fatalf("end = %.3f, want 0", end)
	}
	// Reduced motion uses a gentle uniform fade that ends by 320ms.
	r0 := mcCopySweepAlpha(0, 0, 6, true)
	r5 := mcCopySweepAlpha(0, 5, 6, true)
	if r0 != r5 || r0 <= 0 {
		t.Fatalf("reduce motion at 0ms: top=%.3f bot=%.3f", r0, r5)
	}
	if rend := mcCopySweepAlpha(320*time.Millisecond, 0, 6, true); rend != 0 {
		t.Fatalf("reduce motion end = %.3f, want 0", rend)
	}
}

func TestMcIsCountdownTick(t *testing.T) {
	cases := []struct {
		prev, cur string
		want      bool
	}{
		{"Resend in 29s", "Resend in 28s", true},
		{"Running 9s", "Running 10s", true},
		{"00:12", "00:13", true},
		{"3 秒", "2 秒", true},
		{"Start", "Verifying…", false},
		{"Pause 1 month", "Pause 2 months", false},
		{"go", "Copied", false},
		{"same", "same", false},
	}
	for _, tc := range cases {
		if got := mcIsCountdownTick(tc.prev, tc.cur); got != tc.want {
			t.Errorf("mcIsCountdownTick(%q, %q) = %v, want %v", tc.prev, tc.cur, got, tc.want)
		}
	}
}

func TestMcSegmentedPillSlidesOnFirstSwitchAndSettles(t *testing.T) {
	theme.RegisterFonts()
	p := theme.Light()
	val := "a"
	opts := []selOpt{
		{value: "a", label: "First"},
		{value: "b", label: "Second"},
		{value: "c", label: "Third"},
	}
	var pill *mcPillState
	view := func(c *ui.Context) {
		ui.Row(c).Padding(16).Gap(12).Children(func() {
			row := ui.Row(c.Key("mc-track")).Padding(2).Gap(2)
			pill = mcBeginPill(row, 5, p.Background, false)
			row.Children(func() {
				for _, o := range opts {
					b := ui.ButtonBase(c.Key(o.value)).Height(22).Padding(0, 10).Label(o.label)
					pill.item(b, o.value == val)
				}
			})
			pill.end(c, row)
			if next, ok := sSegmented(c, p, "mc-test", val, opts); ok {
				val = next
			}
		})
	}
	tt := ui.NewTester(view, 560, 100)
	tt.Frame()
	if !pill.painted {
		t.Fatal("pill did not paint on frame 1")
	}
	startX := pill.lastRel.X
	// Switch straight away without any extra idle frame in between.
	val = "c"
	tt.Frame()
	tt.Advance(48 * time.Millisecond)
	tt.Frame()
	midX := pill.lastRel.X
	for range 60 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	endX := pill.lastRel.X
	if !(startX < midX && midX < endX) {
		t.Fatalf("expected pill to glide smoothly from first click: start=%.2f mid=%.2f end=%.2f", startX, midX, endX)
	}
	if tt.FramePending() {
		t.Fatal("segmented pill still requests frames after settling")
	}
}

func TestMcIconSwapIdleOnMountAndSettles(t *testing.T) {
	p := theme.Light()
	copied := false
	view := func(c *ui.Context) {
		ic := luCopy
		if copied {
			ic = luCheck
		}
		ui.Row(c).Padding(16).Children(func() {
			mcIconSwap(c, "swap", ic, 14, p.Foreground, 0, 0, 0)
		})
	}
	tt := ui.NewTester(view, 120, 80)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("mcIconSwap scheduled a frame on initial mount")
	}
	copied = true
	tt.Frame()
	if !tt.FramePending() {
		t.Fatal("mcIconSwap did not animate when SVG changed")
	}
	for range 45 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if tt.FramePending() {
		t.Fatal("mcIconSwap still requests frames after settling")
	}
}

func TestMcCheckboxSwitchAndSourcesSettle(t *testing.T) {
	theme.RegisterFonts()
	a := New()
	defer a.Close()
	p := theme.Light()
	checked, on := false, false
	results := []srcResult{
		{Title: "Kyoto Guide", URL: "https://example.com/kyoto"},
		{Title: "Foliage Forecast", URL: "https://example.org/leaves"},
	}
	view := func(c *ui.Context) {
		ui.Column(c).Padding(16).Gap(8).Children(func() {
			if sCheckbox(c.Key("cb"), p, "Enable polish", checked, false) {
				checked = !checked
			}
			if sSwitch(c.Key("sw"), p, "Smooth switch", on) {
				on = !on
			}
			a.srcSourcesList(c, p, "t-mc", results, 0)
		})
	}
	tt := ui.NewTester(view, 420, 260)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("controls scheduled frames at rest on mount")
	}
	checked, on = true, true
	a.srcS().sources["t-mc"].open = true
	tt.Frame()
	if !tt.FramePending() {
		t.Fatal("controls did not animate after toggling")
	}
	for range 60 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("Kyoto Guide") {
		t.Fatal("expected expanded source row to be visible")
	}
	if tt.FramePending() {
		t.Fatal("controls still request frames after settling")
	}
}

func TestMcProgressRingAnimatesAndSettles(t *testing.T) {
	p := theme.Light()
	done, total := 2, 5
	view := func(c *ui.Context) {
		ui.Row(c).Padding(12).Children(func() {
			mcProgressRing(c, "ring", 16, done, total, p.Foreground.Alpha(0.14), p.Foreground, msgGreen(p))
		})
	}
	tt := ui.NewTester(view, 80, 60)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("mcProgressRing scheduled a frame on initial mount")
	}
	done = 5
	tt.Frame()
	if !tt.FramePending() {
		t.Fatal("mcProgressRing did not animate when progress advanced")
	}
	for range 60 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if tt.FramePending() {
		t.Fatal("mcProgressRing still requests frames after settling")
	}
}

// TestMcIconSwapInDisabledButtonStaysCenteredAndContinuous reproduces the
// "Restart now" -> "Restarting…" button transition: when an mgBtn becomes
// Disabled (painting into an offscreen groupLayer) while mcIconSwap morphs the
// icon with Scale+Blur into a spinning loader, the spinner must stay centered
// in its slot on every frame (never vanishing or popping in from the
// bottom-right) and keep its rotation phase across the morph settle boundary.
func TestMcIconSwapInDisabledButtonStaysCenteredAndContinuous(t *testing.T) {
	theme.RegisterFonts()
	p := theme.Light()
	const (
		winW, winH = 440, 280
		btnX, btnY = 250, 190
		scale      = 2
	)
	restarting := false
	var btnRect ui.Rect
	view := func(c *ui.Context) {
		ui.Box(c).Size(winW, winH).Background(p.Background).Children(func() {
			ui.Row(c).Absolute().Left(btnX).Top(btnY).Children(func() {
				icon, label := cvaiRotateCcw, "Restart now"
				if restarting {
					icon, label = cvaiLoaderCircle, "Restarting…"
				}
				b := mgBtn(c.Key("restart"), p, btnOpt{
					V:        btnPrimary,
					Sm:       true,
					Icon:     icon,
					Spin:     restarting,
					Label:    label,
					Disabled: restarting,
				})
				btnRect = b.LayoutBounds()
			})
		})
	}

	tt := ui.NewTester(view, winW, winH)
	tt.SetScale(scale)
	tt.Frame()
	if btnRect.W <= 0 {
		tt.Frame()
	}

	// Trigger Restart Now -> Restarting…
	restarting = true
	tt.Frame()

	// Measure icon pixel bounding-box center inside the left side of the button
	// (the 13 DIP icon sits after ~10 DIP padding, well left of the label).
	measureIcon := func() (cx, cy float64, count int) {
		img := tt.Image()
		// Button interior in device pixels; left 26 DIP covers the 13 DIP icon slot + padding.
		x0 := int(math.Floor(float64((btnRect.X + 4) * scale)))
		x1 := int(math.Ceil(float64((btnRect.X + 26) * scale)))
		y0 := int(math.Floor(float64((btnRect.Y + 2) * scale)))
		y1 := int(math.Ceil(float64((btnRect.Y + btnRect.H - 2) * scale)))
		b := img.Bounds()
		if x0 < b.Min.X {
			x0 = b.Min.X
		}
		if y0 < b.Min.Y {
			y0 = b.Min.Y
		}
		if x1 > b.Max.X {
			x1 = b.Max.X
		}
		if y1 > b.Max.Y {
			y1 = b.Max.Y
		}
		// Sample button background luminance just inside the top-left of the button.
		bgc := img.RGBAAt(x0, y0)
		bgLum := (float64(bgc.R) + float64(bgc.G) + float64(bgc.B)) / 3
		minX, maxX := x1, x0-1
		minY, maxY := y1, y0-1
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				c := img.RGBAAt(x, y)
				lum := (float64(c.R) + float64(c.G) + float64(c.B)) / 3
				if math.Abs(lum-bgLum) > 12 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
					count++
				}
			}
		}
		if count > 0 {
			cx = float64(minX+maxX) / 2
			cy = float64(minY+maxY) / 2
		}
		return cx, cy, count
	}

	// Capture frame-by-frame centers across the full 500ms morph window plus settled baseline.
	type sample struct {
		ms     int
		cx, cy float64
		count  int
	}
	var samples []sample
	for step := 1; step <= 40; step++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		cx, cy, n := measureIcon()
		samples = append(samples, sample{ms: step * 16, cx: cx, cy: cy, count: n})
	}
	// Settled reference is the last frame (640ms > mcIconMaxLife).
	ref := samples[len(samples)-1]
	if ref.count < 20 {
		t.Fatalf("settled spinner icon not visible: count=%d btnRect=%+v", ref.count, btnRect)
	}
	for _, s := range samples {
		if s.ms < 32 {
			continue
		}
		if s.count < 10 {
			t.Fatalf("t=%dms: spinner vanished from icon slot (count=%d, ref center=%.1f,%.1f)", s.ms, s.count, ref.cx, ref.cy)
		}
		// At 2x scale, 1.5 DIP = 3.0 px; LoaderCircle has a small gap so bbox center
		// wobbles by <= 1.5px as it rotates, whereas the groupLayer bug shifted it 15-80px.
		if math.Abs(s.cx-ref.cx) > 4.0 || math.Abs(s.cy-ref.cy) > 4.0 {
			t.Fatalf("t=%dms: spinner drifted to (%.1f, %.1f), want near (%.1f, %.1f) (dx=%.1f dy=%.1f)",
				s.ms, s.cx, s.cy, ref.cx, ref.cy, s.cx-ref.cx, s.cy-ref.cy)
		}
	}
}

// TestMcIconSwapSpinPhaseContinuousAcrossSettle verifies that a spinning icon
// in mcIconSwap keeps turning smoothly in rendered pixels when the spring morph
// settles instead of resetting its rotation angle back to 0° when the wrapper
// unmounts.
func TestMcIconSwapSpinPhaseContinuousAcrossSettle(t *testing.T) {
	const scale = 2
	spinning := false
	view := func(c *ui.Context) {
		ic := cvaiRotateCcw
		var dur time.Duration
		if spinning {
			ic = cvaiLoaderCircle
			dur = 900 * time.Millisecond
		}
		ui.Box(c).Size(80, 80).Background(ui.RGB(0, 0, 0)).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			mcIconSwap(c, "spin-swap", ic, 24, ui.RGB(255, 255, 255), 0, 0, dur)
		})
	}
	tt := ui.NewTester(view, 80, 80)
	tt.SetScale(scale)
	tt.Frame()

	spinning = true
	tt.Frame()

	// Find the rendered direction of the open gap in cvaiLoaderCircle by summing
	// bright ring pixels weighted by their unit vector from center; the opposite
	// direction points directly at the open gap.
	gapAngleDeg := func() float64 {
		img := tt.Image()
		cx, cy := float64(40*scale), float64(40*scale)
		var sx, sy float64
		for y := 20 * scale; y < 60*scale; y++ {
			for x := 20 * scale; x < 60*scale; x++ {
				w := float64(img.RGBAAt(x, y).R)
				if w < 30 {
					continue
				}
				dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
				r := math.Hypot(dx, dy)
				if r < 4 {
					continue
				}
				sx += (dx / r) * w
				sy += (dy / r) * w
			}
		}
		deg := math.Atan2(-sy, -sx) * 180 / math.Pi
		if deg < 0 {
			deg += 360
		}
		return deg
	}

	// Advance past the initial fade-in (150ms) and step across the morph settle
	// boundary (150ms..660ms). Every 30ms step of a 900ms turn must advance
	// clockwise by ~12° with no backward reset when curBox unmounts.
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	prev := gapAngleDeg()
	for step := 1; step <= 18; step++ {
		tt.Advance(30 * time.Millisecond)
		tt.Frame()
		cur := gapAngleDeg()
		delta := math.Mod(cur-prev+540, 360) - 180 // signed shortest delta in [-180, 180)
		if delta < 2 || delta > 25 {
			t.Fatalf("t=%dms: rendered spinner gap jumped from %.1f° to %.1f° (delta=%+.1f°, want ~+12°)",
				150+step*30, prev, cur, delta)
		}
		prev = cur
	}
}

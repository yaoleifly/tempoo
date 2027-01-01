package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func hdtHeaderTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 80, B: 140, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Remote Screen and its sibling views lift their 39px header into main's
// empty topBar on the traffic lights' line (chromeMid), matching hdcHeader,
// so no blank titlebar strip is wasted above the remote screen.
func TestHdtRemoteHeaderLiftsIntoTopBar(t *testing.T) {
	theme.RegisterFonts()
	origGOOS := gwmGOOS
	gwmGOOS = "darwin"
	defer func() { gwmGOOS = origGOOS }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	picBytes := hdtHeaderTestPNG(t, 640, 360)
	picSrc, err := ui.DecodeImage(picBytes)
	if err != nil {
		t.Fatal(err)
	}

	const (
		winW = 900
		winH = 560
	)

	assertLifted := func(t *testing.T, name string, r ui.Rect) {
		t.Helper()
		if r.Y < 0 || r.Y+r.H > 44 {
			t.Fatalf("%s at y=%.1f..%.1f, want inside lifted top strip (0..44)", name, r.Y, r.Y+r.H)
		}
		mid := r.Y + r.H/2
		if math.Abs(float64(mid-chromeMid)) > 1 {
			t.Fatalf("%s vertical middle = %.2f, want chromeMid %.2f (±1)", name, mid, chromeMid)
		}
	}

	t.Run("remote-screen-sidebar-open-and-clicks", func(t *testing.T) {
		a := New()
		defer a.Close()
		defer func() { hdtMu.Lock(); delete(hdtStates, a); hdtMu.Unlock() }()
		a.post = func(fn func()) { fn() }
		a.current, a.cv.page = "", "/agents/hq/screen"
		a.sidebarShown = true
		a.sb.width = sidebarW
		a.sb.fv.mainLeft = sidebarW + 10
		a.sb.fv.clusterX = a.sbClusterRest(true)

		backClicks, discClicks := 0, 0
		pane := &hdtPane{
			HostID:     "hq",
			HostName:   "hq",
			Remote:     true,
			Backend:    &herdr.Backend{HostID: "hq", Base: srv.URL},
			Disconnect: func() { discClicks++ },
		}
		// Seed a decoded frame so the surface lays out synchronously without network.
		st := a.hdtRemoteFor(pane)
		st.img, st.imgW, st.imgH = picSrc, 640, 360

		p := theme.Dark()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Clip().Background(p.Background).TextColor(p.Foreground).Children(func() {
				a.topBar(c, p)
				a.hdtRemoteScreen(c, p, pane, func() { backClicks++ })
			})
		}, winW, winH)
		tt.Frame()
		tt.Frame()

		titleText := i18n.T("herdr.remoteScreen.title", "Remote Screen")
		titleR, ok := tt.Find(titleText)
		if !ok {
			t.Fatalf("missing title %q; texts=%q", titleText, tt.Texts())
		}
		assertLifted(t, "title", titleR)

		discLabel := i18n.T("herdr.remoteScreen.disconnect", "Disconnect")
		discR, ok := tt.Find(discLabel)
		if !ok {
			t.Fatalf("missing Disconnect button; texts=%q", tt.Texts())
		}
		assertLifted(t, "Disconnect", discR)

		// The screen surface reclaims the wasted topBar height: its top sits well
		// above where an unlifted header (topBarH + 39 = 86) would push it.
		surfR, ok := tt.FindAll(titleText)[len(tt.FindAll(titleText))-1], len(tt.FindAll(titleText)) >= 2
		if !ok || surfR.H < 200 {
			t.Fatalf("expected remote screen surface rect, got %+v (all=%+v)", surfR, tt.FindAll(titleText))
		}
		if surfR.Y >= topBarH+39 {
			t.Fatalf("remote screen surface starts at y=%.1f, still pushed below topBarH+39 (%d)", surfR.Y, topBarH+39)
		}

		// Both buttons inside the lifted header remain clickable over topBar's DragWindow.
		if err := tt.Click(i18n.T("common.back", "Back")); err != nil {
			t.Fatalf("click Back: %v", err)
		}
		if err := tt.Click(discLabel); err != nil {
			t.Fatalf("click Disconnect: %v", err)
		}
		if backClicks != 1 || discClicks != 1 {
			t.Fatalf("clicks back=%d disconnect=%d, want 1 and 1", backClicks, discClicks)
		}
	})

	t.Run("remote-screen-sidebar-closed-clears-cluster", func(t *testing.T) {
		a := New()
		defer a.Close()
		defer func() { hdtMu.Lock(); delete(hdtStates, a); hdtMu.Unlock() }()
		a.post = func(fn func()) { fn() }
		a.current, a.cv.page = "", "/agents/hq/screen"
		a.sidebarShown = false
		a.sb.fv.mainLeft = 0
		a.sb.fv.clusterX = a.sbClusterRest(false)

		pane := &hdtPane{
			HostID:   "hq",
			HostName: "hq",
			Remote:   true,
			Backend:  &herdr.Backend{HostID: "hq", Base: srv.URL},
		}
		p := theme.Dark()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Clip().Background(p.Background).TextColor(p.Foreground).Children(func() {
				a.topBar(c, p)
				a.hdtRemoteScreen(c, p, pane, func() {})
			})
		}, winW, winH)
		tt.Frame()

		backR, ok := tt.Find(i18n.T("common.back", "Back"))
		if !ok {
			t.Fatalf("missing Back button; texts=%q", tt.Texts())
		}
		assertLifted(t, "Back", backR)
		if backR.X < a.cv.barStart-0.5 {
			t.Fatalf("Back button x=%.1f overlaps collapsed sidebar cluster (barStart=%.1f)", backR.X, a.cv.barStart)
		}
	})

	t.Run("windows-pads-for-window-controls-even-if-dock-flag-stale", func(t *testing.T) {
		gwmGOOS = "windows"
		defer func() { gwmGOOS = "darwin" }()

		a := New()
		defer a.Close()
		defer func() { hdtMu.Lock(); delete(hdtStates, a); hdtMu.Unlock() }()
		a.post = func(fn func()) { fn() }
		a.current, a.cv.page = "", "/agents/hq/screen"
		// Simulate a prior chat leaving artS().open = true while artOwner() is "".
		a.artS().open = true
		a.sidebarShown = true
		a.sb.width = sidebarW
		a.sb.fv.mainLeft = sidebarW + 10
		a.sb.fv.clusterX = a.sbClusterRest(true)

		pane := &hdtPane{
			HostID:     "hq",
			HostName:   "hq",
			Remote:     true,
			Backend:    &herdr.Backend{HostID: "hq", Base: srv.URL},
			Disconnect: func() {},
		}
		p := theme.Dark()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Clip().Background(p.Background).TextColor(p.Foreground).Children(func() {
				a.topBar(c, p)
				a.hdtRemoteScreen(c, p, pane, func() {})
			})
		}, winW, winH)
		tt.Frame()

		discR, ok := tt.Find(i18n.T("herdr.remoteScreen.disconnect", "Disconnect"))
		if !ok {
			t.Fatalf("missing Disconnect button; texts=%q", tt.Texts())
		}
		assertLifted(t, "Disconnect", discR)
		maxRight := float32(winW) - (a.gwmChromeRightPadding(p.Dark) + 18) + 1
		if discR.X+discR.W > maxRight {
			t.Fatalf("Disconnect right=%.1f runs under Windows window controls (maxRight=%.1f)", discR.X+discR.W, maxRight)
		}
	})

	t.Run("sibling-views-lift-to-chromeMid", func(t *testing.T) {
		p := theme.Dark()
		cases := []struct {
			name   string
			find   string
			render func(a *App, c *ui.Context)
		}{
			{
				name: "self-screen-note",
				find: i18n.T("herdr.remoteScreen.title", "Remote Screen"),
				render: func(a *App, c *ui.Context) {
					a.hdtRemoteScreen(c, p, &hdtPane{HostID: "local", HostName: "This Mac"}, func() {})
				},
			},
			{
				name: "screen-off",
				find: i18n.T("herdr.remoteScreen.title", "Remote Screen"),
				render: func(a *App, c *ui.Context) {
					a.hdsScreenOff(c, p, "hq", func() {})
				},
			},
			{
				name: "remote-opening",
				find: "example.com",
				render: func(a *App, c *ui.Context) {
					a.hdt().remoteOpening["hq"] = "https://example.com/page"
					a.hdtRemoteScreen(c, p, &hdtPane{HostID: "hq", HostName: "hq", Remote: true, Backend: &herdr.Backend{HostID: "hq", Base: srv.URL}}, func() {})
				},
			},
			{
				name: "remote-browser",
				find: i18n.T("herdr.remoteBrowser.title", "Remote Browser"),
				render: func(a *App, c *ui.Context) {
					a.hdt().remoteTab["hq"] = 1
					a.hdtRemoteScreen(c, p, &hdtPane{HostID: "hq", HostName: "hq", Remote: true, Backend: &herdr.Backend{HostID: "hq", Base: srv.URL}}, func() {})
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				a := New()
				defer a.Close()
				defer func() { hdtMu.Lock(); delete(hdtStates, a); hdtMu.Unlock() }()
				a.post = func(fn func()) { fn() }
				a.current, a.cv.page = "", "/agents/hq/screen"
				a.sidebarShown = true
				a.sb.width = sidebarW
				a.sb.fv.mainLeft = sidebarW + 10
				a.sb.fv.clusterX = a.sbClusterRest(true)

				tt := ui.NewTester(func(c *ui.Context) {
					ui.Column(c).Fill().Clip().Background(p.Background).TextColor(p.Foreground).Children(func() {
						a.topBar(c, p)
						tc.render(a, c)
					})
				}, winW, winH)
				tt.Frame()

				r, ok := tt.Find(tc.find)
				if !ok {
					t.Fatalf("%s: missing %q; texts=%q", tc.name, tc.find, tt.Texts())
				}
				assertLifted(t, tc.name, r)
			})
		}
	})

	t.Run("standalone-without-topBar-does-not-clip", func(t *testing.T) {
		a := New()
		defer a.Close()
		defer func() { hdtMu.Lock(); delete(hdtStates, a); hdtMu.Unlock() }()
		p := theme.Dark()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).TextColor(p.Foreground).Children(func() {
				a.hdsScreenOff(c, p, "hq", func() {})
			})
		}, winW, winH)
		tt.Frame()

		r, ok := tt.Find(i18n.T("herdr.remoteScreen.title", "Remote Screen"))
		if !ok {
			t.Fatalf("missing title; texts=%q", tt.Texts())
		}
		if r.Y < 0 {
			t.Fatalf("standalone header clipped above viewport: y=%.1f", r.Y)
		}
	})
}

package app

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestHdcPaneAgentAndMarkSupport(t *testing.T) {
	known := []string{"claude", "codex", "pi", "omp", "amp", "opencode", "grok", "hermes", "devin", "agy", "codebuddy"}
	for _, k := range known {
		if !hdsHasAgentMark(k) {
			t.Errorf("hdsHasAgentMark(%q) = false, want true", k)
		}
	}
	for _, unknown := range []string{"", "shell", "unknown"} {
		if hdsHasAgentMark(unknown) {
			t.Errorf("hdsHasAgentMark(%q) = true, want false", unknown)
		}
	}

	cases := []struct {
		name string
		pane herdr.ChatPane
		want string
	}{
		{name: "active-agy", pane: herdr.ChatPane{Agent: "agy", SessionAgent: "agy"}, want: "agy"},
		{name: "omp-over-pi-session", pane: herdr.ChatPane{Agent: "omp", SessionAgent: "pi"}, want: "omp"},
		{name: "sleeping-session-fallback", pane: herdr.ChatPane{SessionAgent: "codex", Sleeping: true}, want: "codex"},
		{name: "agent-only", pane: herdr.ChatPane{Agent: "amp"}, want: "amp"},
		{name: "disconnected-fallback", pane: herdr.ChatPane{Disconnected: &herdr.PaneDisconnected{Agent: "claude", SessionID: "s1"}}, want: "claude"},
		{name: "plain-shell", pane: herdr.ChatPane{}, want: ""},
	}
	for _, tc := range cases {
		if got := hdcPaneAgent(tc.pane); got != tc.want {
			t.Errorf("%s: hdcPaneAgent = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// hdcBoxHasInk reports whether img has at least one pixel in rect (in DIPs,
// automatically scaled to img's backing pixel grid) that differs visibly from
// bg, and also returns the maximum RGB channel spread (chroma) seen there.
func hdcBoxHasInk(img image.Image, winW, winH int, r ui.Rect, bg ui.Color) (painted bool, maxChroma int) {
	b := img.Bounds()
	sx := float32(b.Dx()) / float32(winW)
	sy := float32(b.Dy()) / float32(winH)
	x0 := max(b.Min.X, int(math.Floor(float64(r.X*sx))))
	y0 := max(b.Min.Y, int(math.Floor(float64(r.Y*sy))))
	x1 := min(b.Max.X, int(math.Ceil(float64((r.X+r.W)*sx))))
	y1 := min(b.Max.Y, int(math.Ceil(float64((r.Y+r.H)*sy))))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			dr := int(c.R) - int(bg.R)
			dg := int(c.G) - int(bg.G)
			db := int(c.B) - int(bg.B)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr+dg+db >= 36 {
				painted = true
			}
			hi := max(int(c.R), max(int(c.G), int(c.B)))
			lo := min(int(c.R), min(int(c.G), int(c.B)))
			if ch := hi - lo; ch > maxChroma {
				maxChroma = ch
			}
		}
	}
	return painted, maxChroma
}

func TestHdcHeaderRendersAgentLogoBetweenSlashAndTitle(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := newHdcHeaderTestServer(t, "main")
	defer srv.Close()

	origGOOS := gwmGOOS
	gwmGOOS = "darwin"
	defer func() { gwmGOOS = origGOOS }()

	const (
		winW = 900
		winH = 120
	)
	render := func(p *theme.Palette, pane herdr.ChatPane, board *bdBoard) (*ui.Tester, ui.Rect, ui.Rect, bool) {
		a := New()
		t.Cleanup(func() { a.Close() })
		a.post = func(fn func()) { fn() }
		a.current, a.cv.page = "", "/agents"
		a.cv.barStart = 22

		backend := herdr.NewChatBackend("local", srv.URL)
		sel := &hdcSel{HostID: "local", HostName: "HQ", Backend: backend, Pane: pane}
		hdcTestSelect = func(*App) *hdcSel { return sel }
		t.Cleanup(func() { hdcTestSelect = nil })

		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(topBarH, 0, 0, 0).Children(func() {
				_, ps := a.hdcSync(sel)
				ps.board.board = board
				a.hdcHeader(c, p, sel, ps, a.hdcRestartOf(sel), pane.OpensAsChat(), "chat", nil, "/Users/me")
			})
		}, winW, winH)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()

		slashR, hasSlash := tt.Find("/")
		allTitles := tt.FindAll(pane.ConversationTitle())
		if len(allTitles) == 0 {
			t.Fatalf("missing title %q; texts=%q", pane.ConversationTitle(), tt.Texts())
		}
		// When pane.CanRestart() is true, the outer ButtonBase also carries
		// Label(pane.ConversationTitle()); the inner text node sits furthest right.
		titleR := allTitles[0]
		for _, r := range allTitles[1:] {
			if r.X > titleR.X {
				titleR = r
			}
		}
		return tt, slashR, titleR, hasSlash
	}

	// Baseline: plain shell has no agent logo between "/" and title.
	shellPane := herdr.ChatPane{
		ID:             "p-shell",
		WorkspaceLabel: "alma",
		Title:          "zsh",
		Cwd:            "/tmp/alma",
	}
	shellTT, shellSlash, shellTitle, hasShellSlash := render(theme.Dark(), shellPane, nil)
	if !hasShellSlash {
		t.Fatalf("shell header missing '/' separator")
	}
	shellGap := shellTitle.X - (shellSlash.X + shellSlash.W)
	if shellGap > 18 {
		t.Fatalf("plain shell gap between '/' and title = %.1f, expected tight gap without empty logo slot", shellGap)
	}
	if painted, _ := hdcBoxHasInk(shellTT.Image(), winW, winH, ui.Rect{
		X: shellSlash.X + shellSlash.W + 2,
		Y: shellTitle.Y,
		W: max(1, shellGap-4),
		H: shellTitle.H,
	}, theme.Dark().Background); painted {
		t.Fatalf("plain shell painted unexpected pixels between '/' and title")
	}

	// Agents render their logo strictly between "/" and the conversation title.
	agents := []struct {
		kind      string
		chromatic bool
	}{
		{kind: "agy", chromatic: true},
		{kind: "claude", chromatic: true},
		{kind: "codex", chromatic: true},
		{kind: "pi", chromatic: true},
		{kind: "opencode", chromatic: false},
	}
	for _, pal := range []struct {
		name string
		p    *theme.Palette
	}{{"dark", theme.Dark()}, {"light", theme.Light()}} {
		for _, ag := range agents {
			t.Run(pal.name+"/"+ag.kind, func(t *testing.T) {
				pane := herdr.ChatPane{
					ID:             "p-" + ag.kind,
					WorkspaceLabel: "alma",
					Title:          "Fix video upload to chat",
					Agent:          ag.kind,
					SessionAgent:   ag.kind,
					SessionKind:    "id",
					SessionID:      "s1",
					Cwd:            "/tmp/alma",
					AgentStatus:    "working",
				}
				tt, slashR, titleR, hasSlash := render(pal.p, pane, nil)
				if !hasSlash {
					t.Fatalf("header missing '/' separator")
				}
				gap := titleR.X - (slashR.X + slashR.W)
				if gap < shellGap+14 {
					t.Fatalf("gap between '/' and title = %.1f (shell=%.1f); expected room for 14pt agent logo", gap, shellGap)
				}
				// Verify the logo pixels actually paint between "/" and title.
				logoSlot := ui.Rect{
					X: slashR.X + slashR.W + 3,
					Y: titleR.Y,
					W: gap - 6,
					H: titleR.H,
				}
				painted, chroma := hdcBoxHasInk(tt.Image(), winW, winH, logoSlot, pal.p.Background)
				if !painted {
					t.Fatalf("no logo pixels painted in slot %+v between '/' %+v and title %+v", logoSlot, slashR, titleR)
				}
				if ag.chromatic && chroma < 30 {
					t.Fatalf("expected colorful brand mark for %s (chroma >= 30), got %d", ag.kind, chroma)
				}
			})
		}
	}

	// Board breadcrumb variant: board / [logo] title.
	t.Run("board-crumb", func(t *testing.T) {
		pane := herdr.ChatPane{
			ID:             "p-board",
			WorkspaceLabel: "alma",
			Title:          "Card task chat",
			Agent:          "agy",
			SessionAgent:   "agy",
			SessionKind:    "id",
			SessionID:      "s1",
			Cwd:            "/tmp/alma",
		}
		tt, slashR, titleR, hasSlash := render(theme.Dark(), pane, &bdBoard{ID: "b1", Name: "Sprint"})
		if !hasSlash {
			t.Fatalf("board header missing '/' separator")
		}
		gap := titleR.X - (slashR.X + slashR.W)
		if gap < shellGap+14 {
			t.Fatalf("board header gap = %.1f (shell=%.1f), expected agent logo", gap, shellGap)
		}
		painted, chroma := hdcBoxHasInk(tt.Image(), winW, winH, ui.Rect{
			X: slashR.X + slashR.W + 3,
			Y: titleR.Y,
			W: gap - 6,
			H: titleR.H,
		}, theme.Dark().Background)
		if !painted || chroma < 30 {
			t.Fatalf("board header agent mark not painted in color: painted=%v chroma=%d", painted, chroma)
		}
	})

	// Secondary headers: lazy creating header and archived preview header.
	t.Run("lazy-and-archive-headers", func(t *testing.T) {
		p := theme.Dark()
		a := New()
		defer a.Close()
		a.post = func(fn func()) { fn() }
		a.cv.barStart = 22

		lazyPane := herdr.ChatPane{
			ID:             "p-lazy",
			WorkspaceLabel: "alma",
			Title:          "New Antigravity chat",
			Agent:          "agy",
		}
		cr := &hdsCreating{id: "p-lazy", agent: "agy"}
		ttLazy := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(topBarH, 0, 0, 0).Children(func() {
				a.hdsLazyHeader(c, p, hdsSel{}, cr, lazyPane)
			})
		}, winW, winH)
		ttLazy.Frame()
		sR, ok1 := ttLazy.Find("/")
		tR, ok2 := ttLazy.Find("New Antigravity chat")
		if !ok1 || !ok2 {
			t.Fatalf("lazy header missing '/' (%v) or title (%v)", ok1, ok2)
		}
		gap := tR.X - (sR.X + sR.W)
		if gap < shellGap+14 {
			t.Fatalf("lazy header gap = %.1f, expected agent logo", gap)
		}
		if painted, chroma := hdcBoxHasInk(ttLazy.Image(), winW, winH, ui.Rect{X: sR.X + sR.W + 3, Y: tR.Y, W: gap - 6, H: tR.H}, p.Background); !painted || chroma < 30 {
			t.Fatalf("lazy header agent mark not painted in color: painted=%v chroma=%d", painted, chroma)
		}

		pv := &hdsArchPreview{
			chat: herdr.ArchivedChat{
				ID:        "arch-1",
				Workspace: "alma",
				Title:     "Archived Claude chat",
				Agent:     "claude",
			},
			ps: &hdcPaneSt{key: "local:arch-1"},
		}
		ttArch := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(topBarH, 0, 0, 0).Children(func() {
				a.hdsArchivePreviewHeader(c, p, hdsSel{Host: &herdr.Host{ID: "local"}}, pv)
			})
		}, winW, winH)
		ttArch.Frame()
		asR, aok1 := ttArch.Find("/")
		atR, aok2 := ttArch.Find("Archived Claude chat")
		if !aok1 || !aok2 {
			t.Fatalf("archive header missing '/' (%v) or title (%v)", aok1, aok2)
		}
		agap := atR.X - (asR.X + asR.W)
		if agap < shellGap+14 {
			t.Fatalf("archive header gap = %.1f, expected agent logo", agap)
		}
		if painted, chroma := hdcBoxHasInk(ttArch.Image(), winW, winH, ui.Rect{X: asR.X + asR.W + 3, Y: atR.Y, W: agap - 6, H: atR.H}, p.Background); !painted || chroma < 30 {
			t.Fatalf("archive header agent mark not painted in color: painted=%v chroma=%d", painted, chroma)
		}
	})

	// Split pane secondary header renders the small agent mark before the title.
	t.Run("split-leaf-header", func(t *testing.T) {
		p := theme.Dark()
		renderSplit := func(pane herdr.ChatPane) (*ui.Tester, ui.Rect) {
			a := New()
			t.Cleanup(func() { a.Close() })
			a.post = func(fn func()) { fn() }
			id := hdcSplitID("local", pane.ID)
			sp := a.hdcSplitPaneOf(id)
			sp.sel = &hdcSel{HostID: "local", HostName: "HQ", Pane: pane}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Background(p.Background).Children(func() {
					a.hdcSplitLeaf(c, p, id, "other")
				})
			}, 420, 80)
			tt.Frame()
			r, ok := tt.Find(pane.ConversationTitle())
			if !ok {
				t.Fatalf("split header missing title %q", pane.ConversationTitle())
			}
			return tt, r
		}
		_, shellTitle := renderSplit(herdr.ChatPane{ID: "sp-shell", Title: "zsh"})
		ttAgy, agyTitle := renderSplit(herdr.ChatPane{ID: "sp-agy", Title: "Split agy chat", Agent: "agy", SessionAgent: "agy"})
		if agyTitle.X < shellTitle.X+11 {
			t.Fatalf("split header agy title X=%.1f, shell title X=%.1f; expected 11pt agent mark before title", agyTitle.X, shellTitle.X)
		}
		if painted, chroma := hdcBoxHasInk(ttAgy.Image(), 420, 80, ui.Rect{X: shellTitle.X - 1, Y: agyTitle.Y, W: agyTitle.X - shellTitle.X, H: agyTitle.H}, p.Background); !painted || chroma < 30 {
			t.Fatalf("split header agent mark not painted in color: painted=%v chroma=%d", painted, chroma)
		}
	})

	// Optional visual review dump when ALMA_HEADER_LOGO_SHOT is set.
	if outPath := os.Getenv("ALMA_HEADER_LOGO_SHOT"); outPath != "" {
		a := New()
		defer a.Close()
		a.post = func(fn func()) { fn() }
		a.current, a.cv.page = "", "/agents"
		a.cv.barStart = 0 // render each header stacked vertically without negative top-bar margin
		backend := herdr.NewChatBackend("local", srv.URL)
		rows := []struct {
			label string
			pal   *theme.Palette
			pane  herdr.ChatPane
		}{
			{"dark-agy", theme.Dark(), herdr.ChatPane{ID: "r1", WorkspaceLabel: "alma", Title: "Fix video upload to chat", Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/alma"}},
			{"dark-claude", theme.Dark(), herdr.ChatPane{ID: "r2", WorkspaceLabel: "alma", Title: "Review release notes", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s2", Cwd: "/tmp/alma"}},
			{"dark-codex", theme.Dark(), herdr.ChatPane{ID: "r3", WorkspaceLabel: "alma", Title: "Refactor parser", Agent: "codex", SessionAgent: "codex", SessionKind: "id", SessionID: "s3", Cwd: "/tmp/alma"}},
			{"dark-pi", theme.Dark(), herdr.ChatPane{ID: "r4", WorkspaceLabel: "alma", Title: "Explore build graph", Agent: "pi", SessionAgent: "pi", SessionKind: "path", SessionID: "/tmp/s", Cwd: "/tmp/alma"}},
			{"dark-opencode", theme.Dark(), herdr.ChatPane{ID: "r5", WorkspaceLabel: "alma", Title: "Run migrations", Agent: "opencode", SessionAgent: "opencode", SessionKind: "id", SessionID: "s5", Cwd: "/tmp/alma"}},
			{"dark-shell", theme.Dark(), herdr.ChatPane{ID: "r6", WorkspaceLabel: "alma", Title: "zsh", Cwd: "/tmp/alma"}},
			{"light-agy", theme.Light(), herdr.ChatPane{ID: "r7", WorkspaceLabel: "alma", Title: "Fix video upload to chat", Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: "s7", Cwd: "/tmp/alma"}},
			{"light-claude", theme.Light(), herdr.ChatPane{ID: "r8", WorkspaceLabel: "alma", Title: "Review release notes", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s8", Cwd: "/tmp/alma"}},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				for _, r := range rows {
					sel := &hdcSel{HostID: "local", HostName: "HQ", Backend: backend, Pane: r.pane}
					ps := &hdcPaneSt{key: "local:" + r.pane.ID, effects: map[string]*hdcEffect{}}
					ui.Column(c.Key(r.label)).FillWidth().Background(r.pal.Background).Children(func() {
						a.hdcHeader(c, r.pal, sel, ps, a.hdcRestartOf(sel), r.pane.OpensAsChat(), "chat", nil, "/Users/me")
					})
				}
			})
		}, 920, len(rows)*39)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		f, err := os.Create(outPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

//go:build e2e

package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestE2ESzPaEditor shoots the prompt app editor at rest and at its end
// (the field gaps), the tools card (with the MCP section, collapsed and
// open) and the effort card, light and dark, and checks that an effort
// pick and a tool pick land in the editor's state, not a thread.
func TestE2ESzPaEditor(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	qwPaSeed(t, base)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool {
		return a.connected && a.threadsReady && len(a.models) > 0 && a.defaultModel != ""
	})
	a.qwPaOpenManager()
	s := a.qwPa()
	p.until(t, "apps", 10*time.Second, tt, func() bool { return s.loaded && len(s.apps) == 2 && len(a.cmp.models) > 0 })
	s.mgrOpen = false
	// The fake model reports no capabilities; give it reasoning (and
	// tools) so both actions show, as for a reasoning model.
	// The model list can be refetched (opening the editor does), so this
	// runs again before every shot.
	caps := func() {
		for i := range a.cmp.models {
			a.cmp.models[i].Capabilities.Reasoning = true
			a.cmp.models[i].Capabilities.FunctionCalling = true
		}
	}
	caps()
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		adv := func(d time.Duration) { caps(); tt.Frame(); tt.Advance(d) }
		sh := func(name string) { shot(t, tt, scheme+"-"+name) }
		cp := s.apps[0]
		a.qwPaOpenEditor(&cp)
		tt.Move(5, 5)
		adv(900 * time.Millisecond)
		sh("e1-editor")
		r, ok := tt.Find("Tools")
		if !ok {
			t.Fatal("no Tools action")
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		szPaWaitCard(t, p, tt, "tools card opens", func() bool { caps(); return s.ed.sz.toolsP.open })
		adv(500 * time.Millisecond)
		p.until(t, "lists", 10*time.Second, tt, func() bool { return !a.cmp.listsAt.IsZero() })
		adv(400 * time.Millisecond)
		sh("s1-tools")
		if _, ok := tt.Find("MCP servers"); !ok {
			t.Errorf("%s: no MCP section in the tools card", scheme)
		}
		a.cmp.capsMCPOpen = true
		adv(500 * time.Millisecond)
		sh("s2-tools-mcp")
		// The hover cards open and close on timers that post to the app.
		tt.Move(5, 5)
		szPaWaitCard(t, p, tt, "tools card closes", func() bool { caps(); return !s.ed.sz.toolsP.open })
		adv(600 * time.Millisecond)
		// The editor's lightbulb, on the wrench's row (the main composer's
		// Reasoning action sits behind the dialog under the same label).
		var er ui.Rect
		for _, q := range tt.FindAll(i18n.T("reasoning.button", "Reasoning")) {
			if q.Y < r.Y+r.H && q.Y+q.H > r.Y && q.X > r.X {
				er = q
			}
		}
		if er.W == 0 {
			t.Fatalf("%s: no effort action beside the tools", scheme)
		}
		tt.Move(er.X+er.W/2, er.Y+er.H/2)
		szPaWaitCard(t, p, tt, "effort card opens", func() bool { caps(); return s.ed.sz.effortP.open })
		adv(500 * time.Millisecond)
		sh("s3-effort")
		hr, ok := tt.Find(cmpEffortLabel["high"])
		if !ok {
			t.Fatal("no High row")
		}
		tt.Move(hr.X+hr.W/2, hr.Y+hr.H/2)
		adv(200 * time.Millisecond)
		tt.ClickAt(hr.X+hr.W/2, hr.Y+hr.H/2)
		adv(200 * time.Millisecond)
		if s.ed.effort != "high" {
			t.Errorf("%s: effort = %q, want high", scheme, s.ed.effort)
		}
		tt.Move(5, 5)
		szPaWaitCard(t, p, tt, "effort card closes", func() bool { caps(); return !s.ed.sz.effortP.open })
		adv(600 * time.Millisecond)
		sh("s4-effort-set")
		tt.Move(640, 400)
		tt.Scroll(640, 400, 0, 5000)
		adv(400 * time.Millisecond)
		sh("e3-bottom")
		a.qwPaCloseEditor()
		adv(600 * time.Millisecond)
	}
}

// TestE2ESzPaManagerDrag shoots the manager mid-drag: the dimmed row in
// its new slot and the 75% drag image under the pointer.
func TestE2ESzPaManagerDrag(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	qwPaSeed(t, base)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && a.threadsReady })
	a.qwPaOpenManager()
	s := a.qwPa()
	p.until(t, "apps", 10*time.Second, tt, func() bool { return s.loaded && len(s.apps) == 2 })
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		adv := func(d time.Duration) { tt.Frame(); tt.Advance(d) }
		s.mgrOpen = true
		tt.Move(5, 5)
		adv(800 * time.Millisecond)
		first := s.apps[0].Name
		r, ok := tt.Find(first)
		if !ok {
			t.Fatal("no first row")
		}
		x, y := r.X+r.W/2, r.Y+r.H/2
		tt.Move(x, y)
		adv(300 * time.Millisecond)
		tt.Press(x, y)
		for i := 1; i <= 10; i++ {
			tt.Move(x+float32(i)*3, y+float32(i)*6)
			adv(16 * time.Millisecond)
		}
		adv(200 * time.Millisecond)
		shot(t, tt, scheme+"-d1-drag")
		if s.dragID == "" {
			t.Errorf("%s: no drag", scheme)
		}
		if s.dragGhost.w <= 0 {
			t.Errorf("%s: no drag image", scheme)
		}
		// Back where it came from, then drop: nothing reorders.
		tt.Move(x, y)
		adv(50 * time.Millisecond)
		tt.Release(x, y)
		adv(300 * time.Millisecond)
		if s.dragID != "" || s.dragGhost.w != 0 {
			t.Errorf("%s: drag state left after drop", scheme)
		}
		if s.apps[0].Name != first {
			t.Errorf("%s: order changed", scheme)
		}
		s.mgrOpen = false
		adv(600 * time.Millisecond)
	}
}

// TestE2ESzPaRunnerDate drives the runner's date field: empty, typed
// segment by segment, stepped with the arrows, the calendar popup and a
// pick from it; and the result image's hover, menu and lightbox.
func TestE2ESzPaRunnerDate(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	cl, _, _ := qwPaSeed(t, base)
	app, err := cl.QwPaCreate(context.Background(), map[string]any{
		"name": "Diary", "icon": "📅", "promptTemplate": "Write about {{day}}: {{topic}}", "model": "fake:fake-1", "enabled": true,
		"placeholders": []map[string]any{
			{"id": "d1", "name": "day", "type": "date", "label": "Day", "required": true},
			{"id": "d2", "name": "topic", "type": "text", "label": "Topic", "required": false, "placeholder": "What happened"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &pump{ch: make(chan func(), 4096)}
	main := New()
	main.post = p.post
	child := New()
	child.post = p.post
	r := &qwPaRunner{main: main, child: child, id: app.ID, app: app, pics: map[string]*qwPaPic{}}
	tt := ui.NewTester(r.view, qwPaRunW, qwPaRunH)
	tt.SetScale(2)
	child.Connect(base)
	defer child.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return child.connected })
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		adv := func(d time.Duration) { tt.Frame(); tt.Advance(d) }
		sh := func(name string) { shot(t, tt, scheme+"-"+name) }
		r.clear()
		r.inited = false
		adv(400 * time.Millisecond)
		*r.strs["d1"] = ""
		adv(300 * time.Millisecond)
		sh("r1-date-empty")
		mm, ok := tt.Find("mm")
		if !ok {
			t.Fatal("no mm segment")
		}
		tt.ClickAt(mm.X+mm.W/2, mm.Y+mm.H/2)
		adv(200 * time.Millisecond)
		sh("r2-date-focused")
		tt.Type("0704")
		adv(100 * time.Millisecond)
		if got := *r.strs["d1"]; got != "" {
			t.Errorf("%s: incomplete date gives %q, want empty", scheme, got)
		}
		tt.Type("2026")
		adv(200 * time.Millisecond)
		if got := *r.strs["d1"]; got != "2026-07-04" {
			t.Errorf("%s: typed date = %q", scheme, got)
		}
		tt.Key(0, ui.KeyLeft) // to the day
		tt.Key(0, ui.KeyUp)
		adv(200 * time.Millisecond)
		if got := *r.strs["d1"]; got != "2026-07-05" {
			t.Errorf("%s: stepped date = %q", scheme, got)
		}
		sh("r3-date-typed")
		ind, ok := tt.Find("Show date picker")
		if !ok {
			t.Fatal("no calendar indicator")
		}
		tt.ClickAt(ind.X+ind.W/2, ind.Y+ind.H/2)
		adv(300 * time.Millisecond)
		sh("r4-date-popup")
		d, ok := tt.Find("2026-07-20")
		if !ok {
			t.Fatal("no July 20 in the popup")
		}
		tt.ClickAt(d.X+d.W/2, d.Y+d.H/2)
		adv(300 * time.Millisecond)
		if got := *r.strs["d1"]; got != "2026-07-20" {
			t.Errorf("%s: picked date = %q", scheme, got)
		}
		if tt.HasText("Today") {
			t.Errorf("%s: popup still open after a pick", scheme)
		}
		sh("r5-date-picked")
	}

	// The result image: a fetched picture (seeded into the cache).
	img := image.NewRGBA(image.Rect(0, 0, 240, 160))
	for y := range 160 {
		for x := range 240 {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 180, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src, err := ui.DecodeImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	u := base + "/api/files/result.png"
	r.pics[u] = &qwPaPic{src: src, data: buf.Bytes()}
	m := &api.Message{}
	m.Message.Parts = []api.Part{{Type: "file", MediaType: "image/png", URL: u, Filename: "result.png"}, {Type: "file", MediaType: "application/pdf", URL: base + "/x.pdf", Filename: "notes.pdf"}}
	ti := ui.NewTester(func(c *ui.Context) {
		pal := child.palette(c)
		ui.Column(c).Fill().Padding(13).Background(pal.Background).Children(func() {
			r.szPaFileParts(c, pal, m, false)
		})
	}, 420, 240)
	ti.SetScale(2)
	for _, scheme := range []string{"light", "dark"} {
		ti.SetDark(scheme == "dark")
		ti.Move(400, 230)
		ti.Frame()
		ti.Advance(300 * time.Millisecond)
		shot(t, ti, scheme+"-i1-image")
		ir, ok := ti.Find("result.png")
		if !ok {
			t.Fatal("no result image")
		}
		ti.Move(ir.X+ir.W/2, ir.Y+ir.H/2)
		ti.Frame()
		ti.Advance(300 * time.Millisecond)
		shot(t, ti, scheme+"-i2-image-hover")
		if ti.Cursor() != ui.CursorPointer {
			t.Errorf("%s: image cursor = %v", scheme, ti.Cursor())
		}
		// The blurred custom menu (bz_pa_menu.go), not a native one.
		ti.RightClickAt(ir.X+ir.W/2, ir.Y+ir.H/2)
		ti.Frame()
		ti.Advance(200 * time.Millisecond)
		shot(t, ti, scheme+"-i3-image-menu")
		for _, want := range []string{"Copy Image", "Open Image", "Save Image"} {
			if !ti.HasText(want) {
				t.Errorf("%s: image menu lacks %q: %v", scheme, want, ti.Texts())
			}
		}
		if err := ti.Click("Open Image"); err != nil {
			t.Error(err)
		}
		ti.Frame()
		if ti.HasText("Save Image") {
			t.Errorf("%s: image menu still open after choosing", scheme)
		}
		if lb := &main.gw().lb; len(lb.images) != 1 || lb.images[0].URL != u {
			t.Errorf("%s: lightbox not opened on the image: %+v", scheme, lb.images)
		}
		main.gw().lb.images = nil
		ti.ClickAt(ir.X+ir.W/2, ir.Y+ir.H/2)
		ti.Frame()
		if lb := &main.gw().lb; len(lb.images) != 1 {
			t.Errorf("%s: click did not open the lightbox", scheme)
		}
		main.gw().lb.images = nil
	}
}

// szPaWaitCard waits for a hover card's timer (wall time) to land: it
// drains every posted update before each frame. A frame here costs ~0.7s
// in the software rasterizer (the card over the frosted dialog), so the
// pump's tick-or-post select can starve the timer's post for a while.
func szPaWaitCard(t *testing.T, p *pump, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		for drained := false; !drained; {
			select {
			case fn := <-p.ch:
				fn()
			default:
				drained = true
			}
		}
		tt.Frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

//go:build e2e

package app

// The first message of a new agent chat, frame by frame: from the new
// chat's page, through the tab and the agent being started, to its row in
// the agent's own chat (postmortem/629).

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestE2EHdFirstMessage(t *testing.T) {
	t.Run("plain", func(t *testing.T) { hdFirstMessage(t, &hdNewTabHost{delay: 100 * time.Millisecond}) })
	t.Run("worktree", func(t *testing.T) {
		h := &hdNewTabHost{delay: 100 * time.Millisecond, git: true, wtDelay: 1200 * time.Millisecond}
		h.wt.On = true
		hdFirstMessage(t, h)
	})
	// herdr's word of the new tab comes long after the tab is open.
	t.Run("late", func(t *testing.T) { hdFirstMessage(t, &hdNewTabHost{delay: 2500 * time.Millisecond}) })
}

func hdFirstMessage(t *testing.T, h *hdNewTabHost) {
	const msg = "Fix the flaky upload test"
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	h.agent, h.starts = "codex", 700*time.Millisecond
	fake := hdNewTabFake(t, h)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		a.w3Begin(pl, nil)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			a.hdE2EPage(c, pl, "hdfm-main")
			a.hdsSidebar(c, pl, 1)
			a.sbChrome(c, pl)
		})
	}
	a.sbInit()
	a.hdsConnect(fake)
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p}
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	a.hdsOpenPane(herdr.LocalHostID, "p3")
	e.wait(t, "p3's chat", func() bool { return tt.HasText("Chat of p3.") })
	e.idle(400 * time.Millisecond)
	sel := a.hdsSelected()
	a.hdsNewTab(sel, *sel.State.Snapshot.FindWorkspace("w1"), "codex")
	e.wait(t, "the new chat's page", func() bool { return a.hds.creating != nil && a.hds.creating.lazy })
	e.idle(500 * time.Millisecond)
	tt.Type(msg)
	e.idle(300 * time.Millisecond)

	type row struct {
		at    time.Duration
		x, y  float32
		n     int
		ink   float64
		where string
	}
	var rows []row
	var shots []*image.RGBA
	dir := os.Getenv("ALMA_SENDMOTION_DIR")
	t0 := time.Now()
	tt.Key(0, ui.KeyEnter)
	said, typed := false, 0
	// The person goes on typing, on the page and in the chat it turns into.
	next := []string{"then ", "run it"}
	for time.Since(t0) < h.wtDelay+h.delay+3500*time.Millisecond {
		tick := time.Now().Add(16 * time.Millisecond)
		e.drain()
		tt.Advance(16 * time.Millisecond)
		if typed == 0 && time.Since(t0) > 400*time.Millisecond || typed == 1 && said {
			tt.Type(next[typed])
			typed++
		}
		w := row{at: time.Since(t0), x: -1, y: -1, where: "page"}
		if a.cvRoute() == herdr.PaneRoute(herdr.LocalHostID, "p9") {
			w.where = "chat"
			// Its transcript a second later, as the agent writes it.
			if !said {
				said = true
				time.AfterFunc(time.Second, func() {
					h.mu.Lock()
					h.said = []any{map[string]any{"id": "u1", "kind": "user", "text": msg, "time": time.Now().UTC().Format(time.RFC3339Nano)}}
					h.mu.Unlock()
				})
			}
		}
		img := tt.Image()
		box := hsmTop(tt, "Attach files")
		for _, r := range tt.FindAll(msg) {
			if r.X < 300 || box > 0 && r.Y > box-30 || r.Y < 60 { // the sidebar's, the box's, the title's
				continue
			}
			w.n++
			w.x, w.y, w.ink = r.X, r.Y, hsmInk(img, r, 2)
		}
		rows = append(rows, w)
		if dir != "" {
			small := image.NewRGBA(image.Rect(0, 0, 500, 410))
			for y := range 410 {
				for x := range 500 {
					small.SetRGBA(x, y, img.RGBAAt(540+x*4, y*4))
				}
			}
			shots = append(shots, small)
		}
		time.Sleep(time.Until(tick))
	}

	var b strings.Builder
	last := row{}
	for i, w := range rows {
		same := w
		same.at, last.at = 0, 0
		if i == 0 || same != last {
			fmt.Fprintf(&b, "%4d %6dms %s msg %7.1f,%6.1f×%d ink %5.1f\n", i, w.at.Milliseconds(), w.where, w.x, w.y, w.n, w.ink)
		}
		last = w
	}
	t.Log("\n" + b.String())
	if dir != "" {
		sheet := func(name string, from, step, n int) {
			out := image.NewRGBA(image.Rect(0, 0, 4*510, (n+3)/4*420))
			for i := range n {
				if k := from + i*step; k >= 0 && k < len(shots) {
					draw.Draw(out, image.Rect(0, 0, 500, 410).Add(image.Pt(i%4*510, i/4*420)), shots[k], image.Point{}, draw.Src)
				}
			}
			os.MkdirAll(dir, 0o755)
			if f, err := os.Create(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "-")+"-"+name+".png")); err == nil {
				_ = png.Encode(f, out)
				f.Close()
			}
		}
		sheet("send", 0, 2, 12)
		for i := range rows {
			if i > 0 && rows[i].where != rows[i-1].where {
				sheet("handover", i-2, 2, 12)
			}
		}
		sheet("end", len(rows)-1, 1, 1)
		for i := range rows {
			if i > 0 && rows[i].where == "chat" && rows[i-1].where == "chat" && rows[i].y != rows[i-1].y {
				sheet("moves", i-2, 2, 24)
				break
			}
		}
	}

	if got := a.hdcSt().draft(herdr.LocalHostID + ":p9").text; got != "then run it" {
		t.Errorf("typed on after sending, the chat's box has %q", got)
	}

	// Up it comes, once, and it stays: never paler, gone nor in two places,
	// and no further in a frame than a glide goes.
	from := 0
	for from < len(rows) && rows[from].n == 0 {
		from++
	}
	if from > 6 {
		t.Fatalf("the message came up only %d frames after the press", from)
	}
	for i := from + 1; i < len(rows); i++ {
		w, was := rows[i], rows[i-1]
		at := fmt.Sprintf("frame %d, %d ms after the press, on the %s", i, w.at.Milliseconds(), w.where)
		if w.n != 1 {
			t.Errorf("%s: the message shows %d times", at, w.n)
			break
		}
		if d := w.y - was.y; w.where == "page" && (d < -10 || d > .6) || w.where == "chat" && (d < -.6 || d > .6) {
			t.Errorf("%s: it moved %.1f", at, d)
		}
		if d := w.x - was.x; d < -0.6 || d > 0.6 {
			t.Errorf("%s: it moved %.1f sideways", at, d)
		}
		if w.ink < was.ink-1.5 {
			t.Errorf("%s: its bubble went paler, %.1f from %.1f", at, w.ink, was.ink)
		}
	}
	if !said {
		t.Fatal("the agent's chat never opened")
	}
	if rows[from].ink >= rows[from+10].ink {
		t.Errorf("it was there at once: ink %.1f, then %.1f", rows[from].ink, rows[from+10].ink)
	}
}

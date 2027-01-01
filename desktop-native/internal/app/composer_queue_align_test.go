package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

const (
	queueShort = "你在干嘛"
	queueLong  = "When you are done with the release notes, look at the queue once more and tell me which of the waiting messages still make sense, then rewrite the ones that do not so that they fit what we have decided since, and leave the rest of them exactly as they are"
	queuePic   = "Does this look right?"
)

// queueRig is a chat with three messages queued: a short one, one of two
// lines, one with a picture.
type queueRig struct {
	t  *testing.T
	a  *App
	tt *ui.Tester
	id string
}

func newQueueRig(t *testing.T, theme, density string, generating, draw bool) *queueRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() {
		i18n.SetLanguage(prev)
		polDensity.Store("compact")
	})
	a, _ := liveApp()
	a.defaultModel = "p:m"
	expandThemes(a, theme)
	a.settingsTree["ui"] = map[string]any{"density": density}
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "Write the release notes.", 0)))
	a.handleEvent(ev("message_added", mustMsg("a1", "assistant", "On it: reading the commits since the last tag.", 1)))
	r := &queueRig{t: t, a: a, tt: ui.NewTester(a.View, 1100, 760), id: a.current}
	r.tt.SetScale(2)
	r.tt.SetDark(themeIsDark(theme))
	r.tt.SetFocused(true)
	r.tt.SetRendering(draw)
	if got := a.retroName(themeIsDark(theme)); palRetroThemes[theme] && got != theme {
		t.Fatalf("asked for %s, drawn as %q", theme, got)
	}
	r.queue(r.id)
	a.generating[r.id] = generating
	r.run(12)
	return r
}

func (r *queueRig) queue(id string) {
	pic := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			pic.SetRGBA(x, y, color.RGBA{uint8(60 + 2*x), uint8(120 + y), 170, 255})
		}
	}
	r.a.cmp.queue[id] = []*cmpQueued{
		{id: "q1", content: queueShort},
		{id: "q2", content: queueLong},
		{id: "q3", content: queuePic, atts: []*cmpAtt{{id: "i1", name: "shot.png", mediaType: "image/png", dataURL: "http://127.0.0.1:1/u/shot.png", thumb: ui.NewBitmap(pic)}}},
	}
}

func (r *queueRig) run(n int) {
	for range n {
		r.tt.Advance(16 * time.Millisecond)
		r.tt.Frame()
	}
}

// text is where the text s itself is, not the button around it.
func (r *queueRig) text(s string) ui.Rect {
	r.t.Helper()
	all := r.tt.FindAll(s)
	if len(all) == 0 {
		r.t.Fatalf("no %q in %q", s, r.tt.Texts())
	}
	best := all[0]
	for _, b := range all[1:] {
		if b.H < best.H || b.H == best.H && b.X > best.X {
			best = b
		}
	}
	return best
}

// near is the element labelled s in the row whose middle is nearest y: the
// button, not the text in it.
func (r *queueRig) near(s string, y float32) (ui.Rect, bool) {
	var best ui.Rect
	d := float32(math.MaxFloat32)
	for _, b := range r.tt.FindAll(s) {
		if v := abs32(queueMid(b) - y); v < d-.1 || v < d+.1 && b.H > best.H {
			best, d = b, v
		}
	}
	return best, d < 20
}

// ink is the middle of what is drawn inside b.
func (r *queueRig) ink(b ui.Rect) (x, y float32) {
	r.t.Helper()
	im := r.tt.Image()
	x0, y0, x1, y1 := int(b.X*2)+1, int(b.Y*2)+1, int((b.X+b.W)*2)-1, int((b.Y+b.H)*2)-1
	bg := im.RGBAAt(x0, y0)
	diff := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
	minX, minY, maxX, maxY := x1, y1, x0, y0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := im.RGBAAt(x, y)
			if d := max(diff(c.R, bg.R), diff(c.G, bg.G), diff(c.B, bg.B)); d > 20 {
				minX, minY, maxX, maxY = min(minX, x), min(minY, y), max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < minX {
		r.t.Fatalf("nothing drawn in %+v", b)
	}
	return float32(minX+maxX+1) / 4, float32(minY+maxY+1) / 4
}

func queueMid(b ui.Rect) float32 { return b.Y + b.H/2 }

// TestQueueRowOneLine: everything in a queued message's row stands on one
// middle line (grip, picture, text, Steer, delete), whatever the density
// or theme makes of the button's height; the row's edges stand under the
// header's, and a row is no taller for having Steer in it.
func TestQueueRowOneLine(t *testing.T) {
	const tol = .26 // half a device pixel at 2x
	for _, theme := range []string{"light", "dark", "win98", "winxp", "longhorn", "longhorn-dark", "qq2006"} {
		for _, density := range []string{"compact", "comfortable", "spacious"} {
			steps := map[bool][2]float32{}
			for _, generating := range []bool{false, true} {
				name := theme + "/" + density
				if generating {
					name += "/generating"
				}
				r := newQueueRig(t, theme, density, generating, false)
				// Two at a time: the list shows 130 of its rows.
				all := r.a.cmp.queue[r.id]
				r.a.cmp.queue[r.id] = all[:2]
				r.run(3)
				count := r.text("2 queued messages")
				now, ok := r.tt.Find("Send queued messages now")
				if !ok {
					t.Fatalf("%s: no send-now", name)
				}
				if d := queueMid(count) - queueMid(now); abs32(d) > tol {
					t.Errorf("%s: the count is %.2f off send-now's middle", name, d)
				}
				var mids [3]float32
				var step float32
				for i, s := range []string{queueShort, queueLong, queuePic} {
					if s == queuePic {
						r.a.cmp.queue[r.id] = all[1:]
						r.run(3)
					}
					txt := r.text(s)
					mid := queueMid(txt)
					mids[i] = mid
					if s == queuePic {
						step = mid - queueMid(r.text(queueLong))
					}
					if two := txt.H > 30; two != (s == queueLong) {
						t.Errorf("%s: row %d's text is %.1f high", name, i+1, txt.H)
					}
					parts := []string{"Drag to reorder", "Delete"}
					if generating {
						parts = append(parts, "Steer")
					}
					if s == queuePic {
						parts = append(parts, "shot.png")
					}
					for _, part := range parts {
						b, ok := r.near(part, mid)
						if !ok {
							t.Errorf("%s: row %d has no %q", name, i+1, part)
							continue
						}
						if d := queueMid(b) - mid; abs32(d) > tol {
							t.Errorf("%s: row %d: %s is %.2f off the text's middle", name, i+1, part, d)
						}
					}
					del, _ := r.near("Delete", mid)
					if d := del.X + del.W/2 - now.X - now.W/2; abs32(d) > tol {
						t.Errorf("%s: row %d: delete is %.2f to the side of send-now", name, i+1, d)
					}
					if s != queuePic {
						if d := txt.X - count.X; abs32(d) > tol {
							t.Errorf("%s: row %d: the text starts %.2f to the side of the header's", name, i+1, d)
						}
					}
					if generating {
						steer, _ := r.near("Steer", mid)
						if del.H < 22 || del.W < 22 || steer.H-del.H > 6 {
							t.Errorf("%s: row %d: delete is %.1f×%.1f beside a Steer %.1f high", name, i+1, del.W, del.H, steer.H)
						}
					}
				}
				steps[generating] = [2]float32{mids[1] - mids[0], step}
			}
			if a, b := steps[false], steps[true]; abs32(a[0]-b[0]) > tol || abs32(a[1]-b[1]) > tol {
				t.Errorf("%s/%s: the rows move when a turn starts: %v apart, then %v", theme, density, a, b)
			}
		}
	}
}

// TestQueueRowInk: the glyphs themselves, as drawn, are in the middle.
func TestQueueRowInk(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		r := newQueueRig(t, theme, "compact", true, true)
		mid := queueMid(r.text(queueShort))
		r.tt.Move(r.text(queueShort).X+200, mid) // the grip shows
		r.run(15)
		now, _ := r.tt.Find("Send queued messages now")
		nowX, _ := r.ink(now)
		for _, part := range []string{"Drag to reorder", "Delete"} {
			b, ok := r.near(part, mid)
			if !ok {
				t.Errorf("%s: no %q", theme, part)
				continue
			}
			x, y := r.ink(b)
			if abs32(y-mid) > .51 {
				t.Errorf("%s: %s is drawn %.2f off the text's middle", theme, part, y-mid)
			}
			if part == "Delete" && abs32(x-nowX) > .51 {
				t.Errorf("%s: the bin is drawn %.2f to the side of the arrow", theme, x-nowX)
			}
		}
	}
}

// TestQueueRowEditing: the field takes the text's place, with the row's
// middle where it was and the rows below unmoved.
func TestQueueRowEditing(t *testing.T) {
	for _, density := range []string{"compact", "comfortable", "spacious"} {
		for _, generating := range []bool{false, true} {
			r := newQueueRig(t, "dark", density, generating, true)
			mid, below := queueMid(r.text(queueShort)), queueMid(r.text(queueLong))
			count := r.text("3 queued messages")
			now, _ := r.tt.Find("Send queued messages now")
			r.a.cmp.editID, r.a.cmp.editText = "q1", queueShort
			r.run(10)
			if d := queueMid(r.text(queueLong)) - below; abs32(d) > .26 {
				t.Errorf("%s/%v: the row below moves %.2f", density, generating, d)
			}
			grip, ok := r.near("Drag to reorder", mid)
			if !ok || abs32(queueMid(grip)-mid) > .26 {
				t.Errorf("%s/%v: the grip is at %.2f, not %.2f", density, generating, queueMid(grip), mid)
			}
			// The field as drawn, its top edge to its bottom one.
			_, y := r.ink(ui.Rect{X: count.X + 8, Y: mid - 16, W: now.X + now.W - count.X - 16, H: 32})
			if abs32(y-mid) > .51 {
				t.Errorf("%s/%v: the field is drawn %.2f off the row's middle", density, generating, y-mid)
			}
		}
	}
}

// queueShot writes the window into $ALMA_QUEUE_SHOTS, for design review;
// without it nothing is written.
func queueShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_QUEUE_SHOTS")
	if dir == "" {
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestQueueRowShots draws the queue's states and saves them (queueShot).
func TestQueueRowShots(t *testing.T) {
	save := func(r *queueRig, name string) { queueShot(t, r.tt, name) }
	hover := func(r *queueRig, s string) {
		b, ok := r.near(s, queueMid(r.text(queueShort)))
		if !ok {
			b = r.text(queueShort)
		}
		r.tt.Move(b.X+b.W/2, queueMid(b))
		r.run(15)
	}
	for _, th := range []string{"light", "dark", "win98", "winxp", "longhorn", "longhorn-dark", "qq2006"} {
		r := newQueueRig(t, th, "compact", true, true)
		save(r, th+"-steer")
		if th != "light" && th != "dark" {
			continue
		}
		hover(r, queueShort)
		save(r, th+"-hover-row")
		hover(r, "Steer")
		save(r, th+"-hover-steer")
		hover(r, "Delete")
		save(r, th+"-hover-delete")
		r.tt.Move(5, 5)
		r.a.cmp.editID, r.a.cmp.editText = "q1", queueShort
		r.run(15)
		save(r, th+"-edit-short")
		r.a.cmp.editID, r.a.cmp.editText = "q2", queueLong
		r.run(15)
		save(r, th+"-edit-long")
		save(newQueueRig(t, th, "compact", false, true), th+"-idle")
		save(newQueueRig(t, th, "comfortable", true, true), th+"-comfortable")
		save(newQueueRig(t, th, "spacious", true, true), th+"-spacious")
		save(queueSideRig(t, th), th+"-side")
	}
}

// queueSideRig is the picture a user sent: one message queued in the Side
// chat while it answers.
func queueSideRig(t *testing.T, theme string) *queueRig {
	r := newQueueRig(t, theme, "compact", false, true)
	r.a.cmp.queue[r.id] = nil
	r.a.post = func(func()) {}
	ux34Sides = map[string]*ux34Side{"side": {Parent: r.id, Base: 2}}
	t.Cleanup(func() { ux34Sides = nil })
	side := api.Thread{ID: "side", Title: "Side chat · Hello", UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	r.a.threads = append(r.a.threads, side)
	msgs := []api.Message{
		mustMsg("s-u1", "user", "Write the release notes.", 0),
		mustMsg("s-a1", "assistant", "On it: reading the commits since the last tag.", 1),
		mustMsg("s-u2", "user", "Which tag is the last one?", 2),
		mustMsg("s-a2", "assistant", "v0.4.3214, from this morning.", 3),
	}
	for i := range msgs {
		msgs[i].ThreadID = "side"
	}
	r.a.state("side").data = &api.ThreadWithMessages{Thread: side, Messages: msgs}
	r.tt.SetSize(1400, 820)
	r.run(3)
	r.a.ux34SetActiveSide(r.id, "side")
	r.a.artOpen(artTabSideChat)
	r.a.cmp.queue["side"] = []*cmpQueued{{id: "s1", content: queueShort}}
	r.a.generating["side"] = true
	r.run(40)
	if !r.tt.HasText("1 queued message") {
		t.Fatalf("%s: no queue in the side chat: %q", theme, r.tt.Texts())
	}
	return r
}

// TestHerdrQueueHeadOneLine: the head of an agent chat's queue (clock, count,
// Send now, Edit) stands on one middle line at every density.
func TestHerdrQueueHeadOneLine(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() {
		i18n.SetLanguage(prev)
		polDensity.Store("compact")
	})
	for _, density := range []string{"compact", "comfortable", "spacious"} {
		a := New()
		t.Cleanup(a.Close)
		ps := &hdcPaneSt{key: "k", queuedSeen: true, sel: &hdcSel{HostID: "local",
			Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"),
			Pane:    herdr.ChatPane{ID: "p", Agent: "claude", AgentStatus: "working"}}}
		st := &herdr.ChatState{}
		queued := []herdr.QueuedMessage{{ID: "q1", Text: queueShort, Editable: true}, {ID: "q2", Text: queueLong, Editable: true}}
		r := &queueRig{t: t, a: a}
		r.tt = ui.NewTester(func(c *ui.Context) {
			polDensity.Store(density)
			p := a.palette(c)
			ui.Column(c).Size(700, 300).Padding(20).Background(p.Background).Children(func() {
				a.hdcQueuedStack(c, p, ps, st, queued)
			})
		}, 700, 300)
		r.tt.SetScale(2)
		r.tt.SetDark(true)
		r.tt.SetRendering(true)
		r.run(40)
		count := r.text("2 queued")
		for _, s := range []string{"Send now", "Edit"} {
			if d := queueMid(r.text(s)) - queueMid(count); abs32(d) > .26 {
				t.Errorf("%s: %s is %.2f off the count's middle", density, s, d)
			}
		}
		if _, y := r.ink(ui.Rect{X: count.X - 14, Y: count.Y, W: 12, H: count.H}); abs32(y-queueMid(count)) > .51 {
			t.Errorf("%s: the clock is %.2f off the count's middle", density, y-queueMid(count))
		}
		queueShot(t, r.tt, "herdr-"+density)
	}
}

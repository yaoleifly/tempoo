package app

import (
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// versionsInk counts the pixels of r (points, on a picture at 2x) that stand
// out from the picture just left of its top.
func versionsInk(img *image.RGBA, r ui.Rect) int {
	px := func(f float32) int { return int(f*2 + .5) }
	at := func(x, y int) [3]int {
		c := img.RGBAAt(x, y)
		return [3]int{int(c.R), int(c.G), int(c.B)}
	}
	bg, n := at(px(r.X)-4, px(r.Y)), 0
	for y := px(r.Y); y < px(r.Y+r.H); y++ {
		for x := px(r.X); x < px(r.X+r.W); x++ {
			c, d := at(x, y), 0
			for i := range c {
				d += max(c[i]-bg[i], bg[i]-c[i])
			}
			if d > 90 {
				n++
			}
		}
	}
	return n
}

func versionsMsg(t *testing.T, id, role, text string, idx, count int) api.Message {
	t.Helper()
	m := botIMMsgAt(t, id, role, time.Date(2026, 12, 29, 1, 25, 0, 0, time.UTC), map[string]any{"type": "text", "text": text})
	m.Metadata.VersionIndex, m.Metadata.VersionCount = &idx, &count
	return m
}

// TestVersionsShowWithoutHover: a reply that was regenerated and a question
// that was edited show their "‹ 2/2 ›" with the pointer nowhere near, a
// message with one version shows none, an arrow asks for the version beside
// it, and nothing is asked while a turn runs. Before, the pager came with the
// hover actions, so after Regenerate the old reply looked gone (X: @heyiwei5).
func TestVersionsShowWithoutHover(t *testing.T) {
	var asked atomic.Pointer[string]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/switch-version") {
			p := r.URL.Path
			asked.Store(&p)
			_, _ = w.Write([]byte(`{"activePath":["u1","a2"]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	for _, dark := range []bool{false, true} {
		asked.Store(nil)
		a := New()
		a.client = api.NewClient(srv.URL)
		p := theme.Light()
		if dark {
			p = theme.Dark()
		}
		ts := a.state("th")
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "th"}, Messages: []api.Message{
			versionsMsg(t, "u1", "user", "Will it rain?", 1, 3),
			versionsMsg(t, "a2", "assistant", "Sunny all week.", 1, 2),
			versionsMsg(t, "u2", "user", "And on Monday?", 0, 1),
			versionsMsg(t, "a3", "assistant", "Sunny too.", 0, 1),
		}}
		msgs := ts.data.Messages
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Grow(1).Background(p.Background).Padding(20).Children(func() {
				for i := range msgs {
					row := ui.Column(c.Key(msgs[i].ID))
					hovered := row.Hovered()
					row.Children(func() { a.msgRow(c, p, ts, msgs, i, false, hovered) })
				}
			})
		}, 760, 420)
		tt.SetScale(2)
		tt.SetDark(dark)
		botIMPump(tt)
		botIMShot(t, tt, map[bool]string{false: "versions-light.png", true: "versions-dark.png"}[dark])

		for _, n := range []string{"2/2", "2/3"} {
			r, ok := tt.Find(n)
			if !ok {
				t.Fatalf("dark=%v: no %s: %q", dark, n, tt.Texts())
			}
			if ink := versionsInk(tt.Image(), r); ink < 40 {
				t.Errorf("dark=%v: %s draws %d pixels without a hover", dark, n, ink)
			}
		}
		if tt.HasText("1/1") {
			t.Errorf("dark=%v: a message with one version has a pager", dark)
		}

		r, _ := tt.Find("2/2")
		left := func() {
			tt.ClickAt(r.X-10, r.Y+r.H/2)
			botIMPump(tt)
			for i := 0; i < 30 && asked.Load() == nil; i++ {
				time.Sleep(10 * time.Millisecond)
			}
		}
		a.generating["th"] = true
		tt.Invalidate()
		botIMPump(tt)
		left()
		if s := asked.Load(); s != nil {
			t.Errorf("dark=%v: %s asked while a turn runs", dark, *s)
		}
		delete(a.generating, "th")
		tt.Invalidate()
		botIMPump(tt)
		left()
		if s := asked.Load(); s == nil || *s != "/api/messages/a2/switch-version" {
			t.Errorf("dark=%v: the left arrow of a2 asked for %v", dark, s)
		}
		a.Close()
	}
}

// TestVersionsInABotChat: the same pager beside a bot's bubble in its DM.
func TestVersionsInABotChat(t *testing.T) {
	a, ts := botIMDMFixture(t, versionsMsg(t, "b1", "assistant", "Hey! It's past 1am.", 1, 2))
	tt := botIMTester(t, a, ts, false, false, 420)
	botIMPump(tt)
	botIMShot(t, tt, "versions-bot.png")
	r, ok := tt.Find("2/2")
	if !ok {
		t.Fatalf("no pager: %q", tt.Texts())
	}
	if ink := versionsInk(tt.Image(), r); ink < 40 {
		t.Errorf("the pager draws %d pixels without a hover", ink)
	}
}

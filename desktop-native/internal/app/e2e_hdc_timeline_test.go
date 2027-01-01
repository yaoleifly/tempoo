//go:build e2e

package app

// The conversation timeline in an agent's chat (hdc_timeline.go): the
// rail shows from the second question, a click on a marker brings that turn to
// the top, the current marker follows the scroll, and the rail keeps to
// the band above the composer as the window gets shorter.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

const hdcTlTurnsN = 14

func hdcTimelineFixture(fx *hdcFixture) {
	var items []any
	for i := 1; i <= hdcTlTurnsN; i++ {
		at := fmt.Sprintf("2026-11-02T%02d:%02d:00Z", 8+i/12, (i*5)%60)
		items = append(items,
			map[string]any{"id": fmt.Sprintf("u%d", i), "kind": "user", "text": fmt.Sprintf("Question number %d: what does step %d change?", i, i), "time": at},
			map[string]any{"id": fmt.Sprintf("a%d", i), "kind": "assistant", "time": at,
				"text": strings.TrimSpace(strings.Repeat(fmt.Sprintf("Answer %d goes on for a while, so the chat is taller than its view.\n\n", i), 10+i%4*3))})
	}
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

func hdcTimelineRun(t *testing.T, dark bool) {
	hdcE2EFixture = hdcTimelineFixture
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, dark)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	last := fmt.Sprintf("Question number %d:", hdcTlTurnsN)
	e.until(t, "p2 transcript", func() bool {
		for _, s := range tt.Texts() {
			if strings.HasPrefix(s, last) {
				return true
			}
		}
		return false
	})
	e.idle(600 * time.Millisecond)
	ps := e.a.hdcSt().panes["local:p2"]
	if ps == nil {
		t.Fatal("no pane state for p2")
	}
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	if !ps.tl.shown || len(ps.tl.turns) != hdcTlTurnsN {
		t.Fatalf("rail shown=%v with %d turns; want it shown with %d", ps.tl.shown, len(ps.tl.turns), hdcTlTurnsN)
	}
	if ps.tl.cur != hdcTlTurnsN-1 {
		t.Fatalf("at the end the current turn is %d; want the last, %d", ps.tl.cur, hdcTlTurnsN-1)
	}
	r := e.a.w5().tl.track
	if r.H <= 0 || r.Y < ps.tl.band[0]-1 || r.Y+r.H > ps.tl.band[1]+1 {
		t.Fatalf("rail %+v outside its band %v", r, ps.tl.band)
	}
	marker := func(i int) (float32, float32) { return r.X + r.W/2, r.Y + 4 + float32(i)*cvTlSpacing }

	// Hover: the card previews the turn.
	x, y := marker(4)
	tt.Move(x, y)
	e.idle(300 * time.Millisecond)
	if !tt.HasText("Question number 5: what does step 5 change?") {
		t.Fatalf("hovering marker 5 shows no card; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	shot(t, tt, "hdc-timeline-hover-"+scheme)

	// Click: that turn's message goes to the top of the view.
	x, y = marker(2)
	tt.ClickAt(x, y)
	e.idle(900 * time.Millisecond)
	q3, ok := tt.Find("Question number 3: what does step 3 change?")
	if !ok || q3.Y < 39 || q3.Y > 160 {
		t.Fatalf("after clicking marker 3, question 3 is at %+v (found %v); want it at the top", q3, ok)
	}
	if ps.tl.cur != 2 {
		t.Fatalf("after the jump the current turn is %d; want 2", ps.tl.cur)
	}
	tt.Move(r.X-300, r.Y)
	e.idle(300 * time.Millisecond)
	shot(t, tt, "hdc-timeline-jump-"+scheme)

	// Scrolling moves the current marker with the view.
	tt.Scroll(773, 420, 0, 1400)
	e.idle(900 * time.Millisecond)
	if ps.tl.cur == 2 {
		t.Fatalf("after scrolling the current turn is still 2")
	}
	t.Logf("after scrolling: current turn %d", ps.tl.cur)
	shot(t, tt, "hdc-timeline-scrolled-"+scheme)

	// Shorter: the rail stays in the band above the composer, or hides.
	for _, h := range []int{560, 380, 300} {
		tt.SetSize(1280, h)
		e.idle(600 * time.Millisecond)
		r = e.a.w5().tl.track
		if ps.tl.shown && (r.Y < ps.tl.band[0]-1 || r.Y+r.H > ps.tl.band[1]+1) {
			t.Fatalf("at height %d the rail %+v leaves its band %v", h, r, ps.tl.band)
		}
		t.Logf("height %d: shown=%v rail=%+v band=%v", h, ps.tl.shown, r, ps.tl.band)
		shot(t, tt, fmt.Sprintf("hdc-timeline-h%d-%s", h, scheme))
	}
}

func TestE2EHdcTimeline(t *testing.T)     { hdcTimelineRun(t, false) }
func TestE2EHdcTimelineDark(t *testing.T) { hdcTimelineRun(t, true) }

// Two chats in different folders each keep their own rail: switching
// from one to the other and back never shows one chat's turns, current
// marker or card on the other.
func hdcTimelineTwoFixture(fx *hdcFixture) {
	hdcTimelineFixture(fx)
	var items []any
	for i := 1; i <= 8; i++ {
		at := fmt.Sprintf("2026-11-03T10:%02d:00Z", i*4)
		items = append(items,
			map[string]any{"id": fmt.Sprintf("ou%d", i), "kind": "user", "text": fmt.Sprintf("Other repo task %d: fix the build", i), "time": at},
			map[string]any{"id": fmt.Sprintf("oa%d", i), "kind": "assistant", "time": at,
				"text": strings.TrimSpace(strings.Repeat(fmt.Sprintf("Other answer %d, about the other repository.\n\n", i), 14))})
	}
	var chat map[string]any
	json.Unmarshal(fx.Chats["p1"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	if st, ok := chat["settings"].(map[string]any); ok {
		st["cwd"], st["gitBranch"] = "/Users/me/dev/wt/alma-other", "fix-build"
	}
	fx.Chats["p1"], _ = json.Marshal(chat)
	for i := range fx.Snapshot.Panes {
		if fx.Snapshot.Panes[i].PaneID == "p1" {
			fx.Snapshot.Panes[i].Cwd = "/Users/me/dev/wt/alma-other"
		}
	}
}

func hdcTimelineSwitchRun(t *testing.T, dark bool) {
	hdcE2EFixture = hdcTimelineTwoFixture
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, dark)
	tt := e.tt
	scheme := map[bool]string{false: "light", true: "dark"}[dark]
	has := func(prefix string) bool {
		for _, s := range tt.Texts() {
			if strings.HasPrefix(s, prefix) {
				return true
			}
		}
		return false
	}
	open := func(pane, prefix string) *hdcPaneSt {
		e.cur = pane
		tt.Frame()
		e.until(t, pane+" transcript", func() bool { return has(prefix) })
		e.idle(600 * time.Millisecond)
		ps := e.a.hdcSt().panes["local:"+pane]
		if ps == nil || !ps.tl.shown {
			t.Fatalf("%s: no rail", pane)
		}
		return ps
	}
	hover := func(ps *hdcPaneSt, i int) {
		r := e.a.w5().tl.track
		tt.Move(r.X+r.W/2, r.Y+4+float32(i)*cvTlSpacing)
		e.idle(300 * time.Millisecond)
	}
	// p2 (~/alma): 14 turns; jump to turn 3.
	p2 := open("p2", fmt.Sprintf("Question number %d:", hdcTlTurnsN))
	r := e.a.w5().tl.track
	tt.ClickAt(r.X+r.W/2, r.Y+4+2*cvTlSpacing)
	e.idle(900 * time.Millisecond)
	if p2.tl.cur != 2 || len(p2.tl.turns) != hdcTlTurnsN {
		t.Fatalf("p2: current %d of %d turns; want 2 of %d", p2.tl.cur, len(p2.tl.turns), hdcTlTurnsN)
	}
	// p1 (another folder): its own 8 turns, at its end, its own card.
	p1 := open("p1", "Other repo task 8:")
	if len(p1.tl.turns) != 8 || p1.tl.cur != 7 {
		t.Fatalf("p1: current %d of %d turns; want 7 of 8", p1.tl.cur, len(p1.tl.turns))
	}
	hover(p1, 1)
	if !has("~/dev/wt/alma-other") {
		t.Fatalf("p1's footer does not show its folder; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	if !tt.HasText("Other repo task 2: fix the build") || has("Question number") {
		t.Fatalf("p1's card is not p1's; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	shot(t, tt, "hdc-timeline-switch-p1-"+scheme)
	tt.Move(300, 300)
	// Back to p2: still at turn 3, its own card.
	p2 = open("p2", "Question number 3:")
	if p2.tl.cur != 2 || len(p2.tl.turns) != hdcTlTurnsN {
		t.Fatalf("back on p2: current %d of %d turns; want 2 of %d", p2.tl.cur, len(p2.tl.turns), hdcTlTurnsN)
	}
	hover(p2, 6)
	if !tt.HasText("Question number 7: what does step 7 change?") || has("Other repo task") {
		t.Fatalf("p2's card is not p2's; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	shot(t, tt, "hdc-timeline-switch-p2-"+scheme)
}

func TestE2EHdcTimelineSwitch(t *testing.T)     { hdcTimelineSwitchRun(t, false) }
func TestE2EHdcTimelineSwitchDark(t *testing.T) { hdcTimelineSwitchRun(t, true) }

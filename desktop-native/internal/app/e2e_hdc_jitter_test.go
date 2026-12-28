//go:build e2e

package app

// While an agent works, its chat must hold still at the end. Something far
// above the view changing height (a reply reflowing, an image loading) kept
// the scroll offset where it was while the content grew, so the whole
// conversation stood that much lower until the next item came; in a long
// session that happened in frame after frame of the working bar's
// animations, a twitch at the bottom of the chat (X: @Orz_C).

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestE2EHdcWorkingHoldsStill(t *testing.T) {
	m := hdcMoSetup(t)
	m.tt.SetScale(2)
	m.tt.SetRefreshRate(120)
	m.tt.SetFocused(true)
	m.p.until(t, "the fixture", 20*time.Second, m.tt, func() bool { return len(m.state().Items) > 0 })
	items := hdcLongItems(0, 8)
	at := time.Date(2026, 11, 2, 11, 0, 0, 0, time.UTC).Format(time.RFC3339)
	items = append(items, map[string]any{"id": "uz", "kind": "user", "text": "..", "time": at})
	for i := 0; i < 4; i++ {
		id := fmt.Sprint("bz", i)
		items = append(items, map[string]any{"id": id, "kind": "tool", "time": at, "tool": map[string]any{"id": id, "name": "Bash", "summary": "ls",
			"input": map[string]any{"command": "ls"}, "result": "ok", "done": true}})
	}
	go func() { m.feed <- map[string]any{"type": "items", "items": items} }()
	m.p.until(t, "the session", 20*time.Second, m.tt, func() bool {
		its := m.state().Items
		return len(its) > 0 && its[len(its)-1].ID == "bz3"
	})

	sel := hdcTestSelect(m.a)
	working := *sel
	working.Pane.AgentStatus = "working"
	hdcTestSelect = func(a *App) *hdcSel { return &working }
	settle := func() {
		for i := 0; i < 90; i++ { // the bar rises in, the composer settles
			m.drain()
			m.tt.Advance(16 * time.Millisecond)
			m.tt.Frame()
		}
	}
	settle()
	if !m.tt.HasText("Stop") {
		t.Fatalf("the working bar does not show")
	}
	last := func() float32 {
		t.Helper()
		r, ok := m.tt.Find("..")
		if !ok {
			t.Fatalf("the last message is not shown")
		}
		return float32(math.Round(float64(r.Y)*10) / 10) // a pixel's float noise
	}

	// The working bar's frames: the end holds still.
	ys := map[float32]int{}
	shown := m.shown
	for i := 0; i < 1000; i++ {
		m.drain()
		m.tt.Advance(time.Millisecond)
		if m.shown != shown {
			shown = m.shown
			ys[last()]++
		}
	}
	if len(ys) != 1 {
		t.Errorf("the chat moved while the agent worked, the last message at %v", ys)
	}

	// A turn far above grows (its run of steps unfolds, as a reply reflows
	// or an image loads), with no new item: the end stays where it is in
	// that very frame.
	ps := m.a.hdcSt().panes["local:p1"]
	if ps == nil {
		t.Fatalf("no pane state")
	}
	y0 := last()
	n := 0
	for _, k := range hdcStepRunKeys(ps) {
		if !strings.HasPrefix(k, "steps:bz") && !ps.open[k] { // above the view, not the last run
			ps.open[k] = true
			n++
		}
	}
	if n == 0 {
		t.Fatalf("no folded run of steps to unfold: %v", ps.open)
	}
	m.tt.Frame()
	if y := last(); y != y0 {
		t.Errorf("content above the view grew: the last message moved from %v to %v", y0, y)
	}
	settle()
	if y := last(); y != y0 {
		t.Errorf("once it settled, the last message stands at %v, was %v", y, y0)
	}
}

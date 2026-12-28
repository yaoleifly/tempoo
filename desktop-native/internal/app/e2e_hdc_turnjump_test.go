//go:build e2e

package app

// ⌘⌥↑ / ⌘⌥↓ go from one message you sent to the next.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func hdcTurnsFixture(fx *hdcFixture) {
	var items []any
	for i := 1; i <= 4; i++ {
		at := fmt.Sprintf("2026-11-02T09:%02d:00Z", i*5)
		items = append(items,
			map[string]any{"id": fmt.Sprintf("u%d", i), "kind": "user", "text": fmt.Sprintf("Question number %d", i), "time": at},
			map[string]any{"id": fmt.Sprintf("a%d", i), "kind": "assistant", "time": at,
				"text": strings.TrimSpace(strings.Repeat(fmt.Sprintf("Answer %d goes on for a while, so the chat is taller than its view.\n\n", i), 12))})
	}
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

func TestE2EHdcTurnJump(t *testing.T) {
	hdcE2EFixture = hdcTurnsFixture
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, false)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "p2 transcript", func() bool { return tt.HasText("Question number 4") })
	// The suggestion bar shortens the view; jump once it is there.
	e.until(t, "suggestion", func() bool { return e.offers("Run the tests") })
	e.idle(300 * 1e6)
	y := func(s string) float32 {
		r, ok := tt.Find(s)
		if !ok {
			return -1
		}
		return r.Y
	}
	end := y("Question number 4")
	jump := func(k ui.Key) {
		tt.Key(ui.Cmd|ui.Alt, k)
		e.idle(500 * 1e6)
	}
	// The last question is in view: ⌘⌥↑ goes to the one before it.
	jump(ui.KeyUp)
	top := y("Question number 3")
	if top < 0 || top > 200 {
		t.Fatalf("⌘⌥↑: question 3 is at %v; want it at the top", top)
	}
	shot(t, tt, "hdc-turnjump-up")
	jump(ui.KeyUp)
	if got := y("Question number 2"); got < top-2 || got > top+2 {
		t.Fatalf("⌘⌥↑ again: question 2 at %v; want %v", got, top)
	}
	jump(ui.KeyDown)
	if got := y("Question number 3"); got < top-2 || got > top+2 {
		t.Fatalf("⌘⌥↓: question 3 at %v; want %v", got, top)
	}
	// Question 4 goes to the top, or as near as the chat's end lets it.
	jump(ui.KeyDown)
	d4 := y("Question number 4")
	if d4 < top-2 || d4 > end+2 {
		t.Fatalf("⌘⌥↓: question 4 at %v; want between %v and %v", d4, top, end)
	}
	// Past the last question, the end: nowhere further to go.
	jump(ui.KeyDown)
	if got := y("Question number 4"); got > d4+2 || got < d4-2 {
		t.Fatalf("⌘⌥↓ past the last: question 4 moved from %v to %v", d4, got)
	}
}

//go:build e2e

package app

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// An agent's reply keeps the same rhythm as Alma's own (TestReplyRhythm).
func TestAgentReplyRhythm(t *testing.T) {
	hdcE2EFixture = func(fx *hdcFixture) {
		var chat map[string]any
		_ = json.Unmarshal(fx.Chats["p2"], &chat)
		page, _ := chat["page"].(map[string]any)
		n := 0
		item := func(kind, text string) map[string]any {
			n++
			it := map[string]any{"id": fmt.Sprint("i", n), "kind": kind, "time": fmt.Sprintf("2026-11-02T09:%02d:00Z", n)}
			if kind == "tool" {
				it["tool"] = map[string]any{"id": it["id"], "name": "Bash", "summary": text, "done": true, "hasResult": true, "result": "ok"}
			} else {
				it["text"] = text
			}
			return it
		}
		page["items"] = []any{
			item("user", "Why?"),
			item("tool", "true"),
			item("assistant", "Alpha one.\n\nAlpha two."),
			item("tool", "false"),
			item("assistant", "| Head | Two |\n|---|---|\n| Cell | b |\n\n> Quoted\n\nAfter the quote.\n\n- Item\n\n### Next\n\nLast words."),
			item("user", "Go on."),
			item("assistant", "The end."),
		}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, false)
	e.tt.SetScale(1)
	e.tt.SetSize(1280, 1400)
	e.cur = "p2"
	e.tt.Frame()
	e.until(t, "the reply", func() bool { return e.tt.HasText("The end.") })
	e.tt.Move(900, 5)
	e.idle(time.Second)
	const cell = 21 // a table's line
	mixed := float32(chatLine/2. + chatBlock + cell/2.)
	rhythmCheck(t, e.tt, []rhythmPair{
		{above: "Ran 1 command", below: "Alpha one."},
		{above: "Alpha one.", below: "Alpha two."},
		{above: "Alpha two.", below: "Ran 1 command", nb: 1},
		{above: "Ran 1 command", na: 1, below: "Head", want: mixed},
		{above: "Cell", below: "Quoted", want: mixed},
		{above: "Quoted", below: "After the quote."},
		{above: "After the quote.", below: "Item"},
		{above: "Item", below: "Next", want: chatLine + chatBlock + chatHeadExtra},
	})
}

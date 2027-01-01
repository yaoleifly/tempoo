//go:build e2e

package app

import (
	"testing"
)

// TestE2ECcwChatWidth shoots a thread on a wide window at each Chat Width
// (ccw_chatwidth.go) and checks that the composer's edges follow the
// messages' column: no setting reads as standard, and the composer's
// box starts where a reply's text does.
func TestE2ECcwChatWidth(t *testing.T) {
	a, p, tt, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	tt.SetSize(1800, 900)
	defer polSetTree(a, "ui", "chatWidth", "full")
	var prev float32
	right := map[string]float32{}
	for _, w := range []string{"full", "wide", "standard", "narrow", ""} {
		name := w
		if w == "" {
			name = "unset"
			polSetTree(a, "ui", "chatWidth", nil)
		} else {
			polSetTree(a, "ui", "chatWidth", w)
		}
		polOpen(t, a, p, tt, "pol-tl-light", 16)
		p1Shot(t, a, p, tt, "ccw-"+name)
		r, ok := tt.Find("What about major versions?")
		if !ok {
			t.Fatalf("%s: the last user message is not shown", name)
		}
		right[name] = r.X + r.W
		if w != "full" && w != "" && prev > 0 && right[name] >= prev {
			t.Errorf("%s: the user bubble's right edge %v did not move in from %v", name, right[name], prev)
		}
		prev = right[name]
		if w == "full" {
			continue
		}
		// The + sits at the box's inner padding (~4pt), so the
		// box's left edge is the reply text's.
		reply, ok1 := tt.Find("From v2 on, the module path ends in /v2.")
		clip, ok2 := tt.Find("Add files and more")
		if !ok1 || !ok2 {
			t.Fatalf("%s: reply %v, paperclip %v", name, ok1, ok2)
		}
		if d := clip.X - reply.X; d < 2 || d > 7 {
			t.Errorf("%s: the + is %.1fpt from the reply's text edge, want the box on it (2-7)", name, d)
		}
		if name == "standard" && (reply.W < 700 || reply.W > 780) {
			t.Errorf("standard: a reply's text runs %.1fpt, want ~720-760", reply.W)
		}
	}
	if right["unset"] != right["standard"] {
		t.Errorf("no Chat Width setting: bubble edge %v, standard's %v", right["unset"], right["standard"])
	}
}

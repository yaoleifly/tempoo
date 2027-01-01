package app

import (
	"fmt"
	"slices"
	"testing"
)

// hdsDragOut presses a row in the middle of the list and drags it out, over
// where a chat would be. It returns the pane pressed: one that started no
// other (every seventh is the one before's), whose row that would take over.
func hdsDragOut(t *testing.T, l *hdsCullList) string {
	t.Helper()
	y := float32(0)
	for _, text := range l.tt.Texts() {
		var i int
		if n, _ := fmt.Sscanf(text, "Task %d", &i); n == 0 || i%7 == 0 || i%7 == 6 {
			continue
		}
		if r, ok := l.tt.Find(text); ok && r.Y > 200 && r.Y < 500 {
			y = r.Y + r.H/2
			break
		}
	}
	if y == 0 {
		t.Fatalf("no row on screen: %q", l.tt.Texts())
	}
	l.tt.Press(140, y)
	l.tt.Move(150, y+6)
	l.tt.Move(420, y+6)
	d := l.a.hds.split
	if !d.free() {
		t.Fatalf("no row dragged out: %+v", d)
	}
	_, pane := hdcSplitParts(d.id)
	return pane
}

// drop takes a pane's agent out of the snapshot, as one that ended.
func (l *hdsCullList) drop(t *testing.T, id string) {
	t.Helper()
	ps := l.raw["panes"].([]any)
	n := len(ps)
	ps = slices.DeleteFunc(ps, func(p any) bool { return p.(map[string]any)["pane_id"] == id })
	if len(ps) != n-1 {
		t.Fatalf("no pane %q", id)
	}
	l.raw["panes"] = ps
	l.changed()
}

// TestHdsDragEndsWithoutItsRow: a row dragged out of the Agents list ends
// its drag as the button is let go, also once the list no longer shows the
// row; its chip stuck to the pointer for good (Discord: xiaoyumuxi).
func TestHdsDragEndsWithoutItsRow(t *testing.T) {
	for _, c := range []struct {
		name string
		lose func(l *hdsCullList, pane string)
	}{
		{"row stays", func(l *hdsCullList, pane string) {}},
		{"agent ends", func(l *hdsCullList, pane string) { l.drop(t, pane) }},
		{"scrolled away", func(l *hdsCullList, pane string) { l.tt.Scroll(140, 400, 0, 5000); l.settle() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newHdsCullList(t, 60, hdsCullMargin)
			pane := hdsDragOut(t, l)
			c.lose(l, pane)
			l.tt.Move(430, 300)
			if !l.a.hds.split.free() {
				t.Fatal("the drag ended with the button down")
			}
			l.tt.Release(430, 300)
			if l.a.hds.split != nil || l.a.hds.drag != nil {
				t.Fatalf("still dragged after the release: %+v, %+v", l.a.hds.split, l.a.hds.drag)
			}

			// Let go over a chat's lit half, it opens there as ever.
			pane = hdsDragOut(t, l)
			c.lose(l, pane)
			id, chat := l.a.hds.split.id, hdcSplitID("local", "chat")
			l.a.hds.split.leaf, l.a.hds.split.zone = chat, "right"
			l.tt.Release(430, 300)
			// Splits are kept: the runs before this one left theirs.
			tree := cvSplitTreeOf(l.a.hdcSplit().trees, id)
			if tree == nil {
				t.Fatalf("not opened: %q in %+v, over %q", id, l.a.hdcSplit().trees, chat)
			}
			if on := cvSplitLeaves(cvSplitNode{br: tree}, nil); len(on) < 2 || on[0] != chat || on[1] != id {
				t.Fatalf("not opened beside the chat: %q", on)
			}
		})
	}
}

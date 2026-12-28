package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Settings → Chat → Tool calls sets how a rail row starts; a click then wins.
func TestUx25ToolExpand(t *testing.T) {
	a := New()
	edit := &api.Part{Type: "tool-Edit"}
	read := &api.Part{Type: "tool-Read"}
	if msgToolName(edit) != "Edit" {
		t.Skipf("tool name of %q is %q", edit.Type, msgToolName(edit))
	}
	for _, c := range []struct {
		mode       string
		edit, read bool
	}{{"", true, false}, {"auto", true, false}, {"always", true, true}, {"never", false, false}} {
		a.settingsTree = map[string]any{"ui": map[string]any{"toolCardDefaultExpand": c.mode}}
		rows := map[string]bool{}
		if a.ux25ToolOpen(rows, "e", edit) != c.edit || a.ux25ToolOpen(rows, "r", read) != c.read {
			t.Fatalf("%q: edit %v read %v", c.mode, rows["e"], rows["r"])
		}
	}
	// A row toggled by hand keeps its state though the setting says else.
	a.settingsTree = map[string]any{"ui": map[string]any{"toolCardDefaultExpand": "always"}}
	rows := map[string]bool{"r": false}
	if a.ux25ToolOpen(rows, "r", read) {
		t.Fatal("a closed row reopened")
	}
}

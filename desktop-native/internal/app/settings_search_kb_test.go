package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A shortcut found in the settings search is scrolled to and marked, as any
// other hit: the page opened at its top (X: @OipsAnthony).
func TestSettingsSearchJumpsToShortcut(t *testing.T) {
	sh := newSettingsHarness(t, "general", 420)
	sh.frames(20)
	last := ""
	for _, g := range kbSGroups {
		for _, id := range g.ids {
			last = id
		}
	}
	var name string
	for _, k := range kbSConfigs {
		if k.id == last {
			name, _ = k.name()
		}
	}
	if name == "" {
		t.Fatalf("no shortcut %q", last)
	}
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type(name)
	sh.frames(10)
	at := -1
	for i, h := range sh.a.sw.srch.hits {
		if h.id == "kb:"+last {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("%q isn't found: %v", name, sh.a.sw.srch.hits)
	}
	sh.a.settingsJump(sh.a.sw.srch.hits[at])
	sh.frames(20)
	if sh.a.sw.tab != "keybindings" || a2Anc.id != kbSAnchor(last) || sh.a.settingsAnchor != "" {
		t.Fatalf("tab %q, anchor %q (pending %q)", sh.a.sw.tab, a2Anc.id, sh.a.settingsAnchor)
	}
	seen := false
	for _, r := range sh.tt.FindAll(name) {
		if r.X > 260 && r.Y >= 0 && r.Y+r.H <= 420 {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("%q isn't in the view: %v", name, sh.tt.FindAll(name))
	}
}

// Every shortcut the search finds has a row on the page, so that its hit
// lands somewhere.
func TestSettingsSearchShortcutsHaveRows(t *testing.T) {
	rows := map[string]bool{}
	for _, g := range kbSGroups {
		for _, id := range g.ids {
			rows[id] = true
		}
	}
	for _, k := range kbSConfigs {
		if !rows[k.id] {
			t.Errorf("%s is found and has no row", k.id)
		}
	}
}

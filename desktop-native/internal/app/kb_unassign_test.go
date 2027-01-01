package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func kbConfig(t *testing.T, id string) kbSConfig {
	t.Helper()
	for _, k := range kbSConfigs {
		if k.id == id {
			return k
		}
	}
	t.Fatalf("no keybinding %q", id)
	return kbSConfig{}
}

// Every shortcut is on the page once.
func TestKeybindingGroups(t *testing.T) {
	seen := map[string]int{}
	for _, g := range kbSGroups {
		for _, id := range g.ids {
			seen[id]++
		}
	}
	for _, k := range kbSConfigs {
		if seen[k.id] != 1 {
			t.Errorf("%s is in %d groups", k.id, seen[k.id])
		}
		delete(seen, k.id)
	}
	if len(seen) > 0 {
		t.Errorf("groups name shortcuts there are none of: %v", seen)
	}
	for id := range kbSExplain {
		kbConfig(t, id)
	}
}

// Unassigning a default shortcut (T3Code #31842) keeps "" in
// settings.keybindings, distinct from a missing key (the default); the row
// reads Unassigned with its own reset, which brings the default back.
func TestKeybindingUnassignPersists(t *testing.T) {
	sh := newSettingsHarness(t, "keybindings", 4200)
	sh.frames(20)
	s := &sh.a.sw
	side := kbConfig(t, "sideChat")
	if v, custom := kbSValue(s, side); custom || v != side.def() {
		t.Fatalf("default Side Chat = %q (custom %v)", v, custom)
	}
	if sh.tt.HasText("Unassigned") {
		t.Fatal("a default row reads Unassigned")
	}

	sh.a.kbSSet(side.id, "")
	sh.frames(5)
	kb, _ := s.get("keybindings").(map[string]any)
	if x, ok := kb[side.id].(string); !ok || x != "" {
		t.Fatalf("stored = %#v, want an explicit \"\"", kb[side.id])
	}
	if v, custom := kbSValue(s, side); v != "" || !custom {
		t.Fatalf("unassigned Side Chat = %q (custom %v)", v, custom)
	}
	if !sh.tt.HasText("Unassigned") {
		t.Fatalf("no Unassigned on the row: %q", sh.tt.Texts())
	}
	if sh.a.pageAtDefaults("keybindings") {
		t.Fatal("an unassigned shortcut reads as at defaults")
	}
	r, ok := resetNear(sh, "Side chat")
	if !ok {
		t.Fatalf("no reset on the unassigned row: %q", sh.tt.Texts())
	}
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	sh.frames(5)
	if v, custom := kbSValue(s, side); custom || v != side.def() {
		t.Fatalf("after reset = %q (custom %v)", v, custom)
	}
	if sh.tt.HasText("Unassigned") {
		t.Fatal("Unassigned stayed after the reset")
	}

	// Send Message cannot be unassigned: the composer always sends with
	// something, Enter when the binding is empty.
	send := kbConfig(t, "sendMessage")
	sh.a.kbSSet(send.id, "")
	sh.frames(5)
	if v, custom := kbSValue(s, send); custom || v != send.def() {
		t.Fatalf("empty Send Message = %q (custom %v)", v, custom)
	}
}

// An unassigned shortcut fires nowhere and shows nowhere: the window
// doesn't claim its keys and no keycap hint draws it.
func TestKeybindingUnassignedDoesNotFire(t *testing.T) {
	press := func(kb map[string]any) (*App, bool) {
		a, _ := liveApp()
		a.settingsTree = map[string]any{"keybindings": kb}
		tt := ui.NewTester(a.View, 1200, 800)
		tt.Frame()
		tt.Frame()
		before := a.sidebarShown
		tt.Key(ui.Cmd, ui.KeyB)
		tt.Frame()
		return a, a.sidebarShown != before
	}
	if _, toggled := press(map[string]any{}); !toggled {
		t.Fatal("the default Toggle Sidebar binding did not fire")
	}
	a, toggled := press(map[string]any{"toggleSidebar": ""})
	if toggled {
		t.Fatal("an unassigned Toggle Sidebar still fired")
	}
	if v, ok := a.palBinding("toggleSidebar"); ok || v != "" {
		t.Fatalf("palBinding = %q, %v for an unassigned shortcut", v, ok)
	}
	if v, ok := a.palBinding("newChatThread"); !ok || v == "" {
		t.Fatalf("an untouched binding went missing: %q, %v", v, ok)
	}
	if _, toggled := press(map[string]any{"toggleSidebar": kbSFormat(ui.Cmd|ui.Shift, ui.KeyB)}); toggled {
		t.Fatal("a rebound Toggle Sidebar fired on its old keys")
	}
}

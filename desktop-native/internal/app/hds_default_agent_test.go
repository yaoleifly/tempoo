package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestHdsDefaultAgentParseAndFallback(t *testing.T) {
	if v, ok := settingsDefaults[hdsDefaultAgentPath]; !ok || v != "" {
		t.Fatalf("settingsDefaults[%q] = %#v (ok=%v), want \"\"", hdsDefaultAgentPath, v, ok)
	}
	if !slices.Contains(settingsResetPaths["general"], hdsDefaultAgentPath) {
		t.Fatalf("%q missing from settingsResetPaths[general]", hdsDefaultAgentPath)
	}

	cases := []struct {
		raw        string
		wantKind   herdr.AgentKind
		wantConfig bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"unknown-agent", "", false},
		{"claude", "claude", true},
		{" codex ", "codex", true},
		{"terminal", "", true},
	}
	for _, tc := range cases {
		k, ok := hdsParseDefaultAgent(tc.raw)
		if k != tc.wantKind || ok != tc.wantConfig {
			t.Errorf("hdsParseDefaultAgent(%q) = (%q, %v), want (%q, %v)", tc.raw, k, ok, tc.wantKind, tc.wantConfig)
		}
	}

	a, _ := liveApp()
	// Unset: prefers claude when installed, else first installed.
	if got := a.hdsFallbackAgent([]herdr.AgentKind{"codex", "claude"}); got != "claude" {
		t.Fatalf("unset fallback with claude = %q, want claude", got)
	}
	if got := a.hdsFallbackAgent([]herdr.AgentKind{"codex", "pi"}); got != "codex" {
		t.Fatalf("unset fallback without claude = %q, want codex", got)
	}

	// Configured to codex: uses codex when installed, falls back to claude if codex missing.
	a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "codex"}}
	if got := a.hdsFallbackAgent([]herdr.AgentKind{"claude", "codex"}); got != "codex" {
		t.Fatalf("configured codex fallback = %q, want codex", got)
	}
	if got := a.hdsFallbackAgent([]herdr.AgentKind{"claude"}); got != "claude" {
		t.Fatalf("configured codex not installed fallback = %q, want claude", got)
	}

	// Configured to terminal: always usable.
	a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "terminal"}}
	if got := a.hdsFallbackAgent([]herdr.AgentKind{"claude"}); got != "" {
		t.Fatalf("configured terminal fallback = %q, want \"\"", got)
	}
}

func TestHdsDefaultAgentSettingsRowAndActions(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))

	// 1. Settings → General renders the default agent row and persists selection.
	sh := newSettingsHarness(t, "general", 900)
	sh.frames(10)
	if !sh.tt.HasText("Default agent for new Herdr chats") {
		t.Fatalf("default agent row missing in Settings -> General: %v", sh.tt.Texts())
	}
	sh.a.sw.set(hdsDefaultAgentPath, "claude")
	sh.frames(4)
	if got, ok := sh.a.hdsDefaultAgent(); !ok || got != "claude" {
		t.Fatalf("hdsDefaultAgent after set = (%q, %v), want (claude, true)", got, ok)
	}

	// 2. Live Herdr sidebar: sbNewButton left-click, right-click, and ⌘N behavior.
	f := &hdsAgentsFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.serve(w, r) {
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	a, _ := liveApp()
	ch := make(chan func(), 1024)
	a.post = func(fn func()) { ch <- fn }
	a.hdsConnect(srv.URL)
	tt := ui.NewTester(a.View, 1200, 760)
	frames := func(n int) {
		for range n {
			for drained := false; !drained; {
				select {
				case fn := <-ch:
					fn()
				default:
					drained = true
				}
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(1)
	if a.hds.reg == nil {
		t.Fatal("no herdr registry")
	}
	t.Cleanup(a.hds.reg.Close)
	a.navigate(a.hdsSidePath(true))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for ctx.Err() == nil && !(a.hdsSelected().State.HerdrOnline && len(a.hdsSelected().State.Snapshot.Workspaces) > 0 && a.hdsSelected().State.Installed != nil) {
		frames(5)
		time.Sleep(10 * time.Millisecond)
	}
	if !a.hdsSelected().State.HerdrOnline {
		t.Fatal("fake herdr never came online")
	}

	// Default (""): ⌘N opens the picker modal.
	if !a.hdncNewChat() {
		t.Fatal("hdncNewChat returned false on herdr side")
	}
	if !a.hds.nc.open {
		t.Fatal("unset default: ⌘N should open agent picker")
	}
	a.hds.nc.open = false
	frames(2)

	// Set default = claude (installed on fake): ⌘N immediately starts lazy Claude Code chat.
	a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "claude"}}
	frames(2)
	if !a.hdncNewChat() {
		t.Fatal("hdncNewChat returned false with default claude")
	}
	if a.hds.nc.open {
		t.Fatal("default claude: ⌘N should not open picker modal")
	}
	if a.hds.creating == nil || a.hds.creating.agent != "claude" {
		t.Fatalf("default claude: ⌘N creating = %#v, want agent claude", a.hds.creating)
	}

	// Reset creating state; left-click New tab button directly starts Claude Code chat.
	a.hds.creating = nil
	a.navigate(herdr.PaneRoute(herdr.LocalHostID, "p1"))
	frames(4)
	tip := "New Claude Code chat in alma (right-click for menu)"
	if err := tt.Click(tip); err != nil {
		t.Fatalf("click default new tab button %q: %v (texts=%v)", tip, err, tt.Texts())
	}
	frames(3)
	if a.hds.newTabMenu {
		t.Fatal("left-click with default claude should not open newTabMenu")
	}
	if a.hds.creating == nil || a.hds.creating.agent != "claude" {
		t.Fatalf("left-click creating = %#v, want agent claude", a.hds.creating)
	}

	// Right-click New tab button still opens newTabMenu.
	a.hds.creating = nil
	a.navigate(herdr.PaneRoute(herdr.LocalHostID, "p1"))
	frames(4)
	if err := tt.RightClick(tip); err != nil {
		t.Fatalf("right-click default new tab button %q: %v", tip, err)
	}
	frames(4)
	if !a.hds.newTabMenu {
		t.Fatal("right-click on New tab button should open newTabMenu")
	}
	a.hds.newTabMenu = false
	frames(2)

	// Default = codex (NOT installed on fake, which only has ["claude"]):
	// ⌘N falls back to opening the picker, and left-click falls back to opening the menu.
	a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "codex"}}
	frames(2)
	a.hdncNewChat()
	if !a.hds.nc.open {
		t.Fatal("uninstalled default codex: ⌘N should fall back to picker")
	}
	a.hds.nc.open = false
	frames(3)
	codexTip := "New Codex chat in alma (right-click for menu)"
	if err := tt.Click(codexTip); err != nil {
		t.Fatalf("click uninstalled default button %q: %v", codexTip, err)
	}
	frames(3)
	if !a.hds.newTabMenu {
		t.Fatal("uninstalled default codex: left-click should fall back to newTabMenu")
	}
}

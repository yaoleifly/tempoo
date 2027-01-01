package app

import (
	"math"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
)

// resetNear is the ↺ on the row titled title: the reset whose middle is
// level with the title.
func resetNear(sh *settingsHarness, title string) (ui.Rect, bool) {
	t, ok := sh.tt.Find(title)
	if !ok {
		return ui.Rect{}, false
	}
	for _, r := range sh.tt.FindAll("Reset to default") {
		if math.Abs(float64((r.Y+r.H/2)-(t.Y+t.H/2))) < 24 {
			return r, true
		}
	}
	return ui.Rect{}, false
}

// A row shows ↺ only while its value differs from the default; the ↺
// puts the default back and autosaves it.
func TestSettingsRowResetShowsAndRestores(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "ui", 2400)
	sh.frames(20)
	if _, ok := resetNear(sh, "Word wrap"); ok {
		t.Fatal("Word Wrap shows a reset at its default")
	}
	if sh.a.sw.resetFor("ui.wordWrap") != nil {
		t.Fatal("resetFor gives a reset at the default")
	}
	if sh.a.sw.resetFor("ui.noSuchSetting") != nil {
		t.Fatal("a path with no known default has a reset")
	}
	sh.clickSwitch(t, "Word wrap")
	sh.waitPut(t, 1)
	sh.frames(5)
	if sh.a.sw.on("ui.wordWrap") {
		t.Fatal("the switch did not turn Word Wrap off")
	}
	r, ok := resetNear(sh, "Word wrap")
	if !ok {
		t.Fatalf("no reset on Word Wrap once changed: %q", sh.tt.Texts())
	}
	n := sh.putCount()
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	sh.waitPut(t, n+1)
	sh.frames(5)
	if !sh.a.sw.on("ui.wordWrap") {
		t.Fatal("reset did not put Word Wrap back on")
	}
	if _, ok := resetNear(sh, "Word wrap"); ok {
		t.Fatal("the reset stayed after restoring")
	}

	// A nested chat object is written whole; the theme applies at once.
	chatSetIn(&sh.a.sw, "chat.soundEffects", chatSoundFields, "volume", 0.3)
	sh.a.sw.resetPath("chat.soundEffects.volume")
	if m, _ := sh.a.sw.get("chat.soundEffects").(map[string]any); !settingsSame(m["volume"], settingsDefaults["chat.soundEffects.volume"]) || m["synthPreset"] == nil {
		t.Fatalf("chat.soundEffects after reset = %v", m)
	}
	if sh.a.isDefault("general.theme") {
		t.Fatal("light theme counts as the default")
	}
	sh.a.resetPath("general.theme")
	if sh.a.themeSetting != "system" || !sh.a.isDefault("general.theme") {
		t.Fatalf("theme after reset = %q", sh.a.themeSetting)
	}
}

// Restore defaults asks first; a no leaves the page, a yes puts every
// setting the page owns back and leaves lists alone.
func TestSettingsRestoreDefaults(t *testing.T) {
	sh := newSettingsHarness(t, "chat", 3000)
	sh.frames(20)
	s := &sh.a.sw
	if !sh.a.pageAtDefaults("chat") {
		t.Fatal("a fresh chat page is not at its defaults")
	}
	if _, ok := sh.tt.Find("Restore defaults"); ok {
		t.Fatal("Restore defaults shows on a page already at its defaults")
	}
	acts := []any{map[string]any{"label": "Explain", "prompt": "Explain this"}}
	s.set("chat.selectionActions", acts)
	s.set("chat.maxTurnMinutes", 30.0)
	s.set("chat.streamResponse", false)
	chatSetIn(s, "chat.autoCompact", chatCompactFields, "threshold", 50.0)
	sh.frames(5)
	if sh.a.pageAtDefaults("chat") {
		t.Fatal("changed page reads as at defaults")
	}
	asked := 0
	answer := false
	settingsConfirmHook = func(string) bool { asked++; return answer }
	t.Cleanup(func() { settingsConfirmHook = nil })

	// It is the active nav row's ↺, inside the sidebar, clear of the
	// window buttons over the header's right end.
	if r, ok := sh.tt.Find("Restore defaults"); !ok || r.X > swSidebarW+swGutter {
		t.Fatalf("Restore defaults not in the nav: %v %v", r, ok)
	}
	sh.click(t, "Restore defaults")
	sh.frames(5)
	if s.tab != "chat" {
		t.Fatalf("the ↺ switched the page to %q", s.tab)
	}
	if asked != 1 || s.num("chat.maxTurnMinutes") != 30 {
		t.Fatalf("a declined restore changed the page (asked %d, turn minutes %v)", asked, s.num("chat.maxTurnMinutes"))
	}
	answer = true
	sh.click(t, "Restore defaults")
	sh.frames(10)
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
	if s.num("chat.maxTurnMinutes") != 0 || !s.on("chat.streamResponse") || chatNum(s, "chat.autoCompact.threshold", 0) != 80 {
		t.Fatalf("not restored: turn minutes %v stream %v threshold %v", s.num("chat.maxTurnMinutes"), s.on("chat.streamResponse"),
			chatNum(s, "chat.autoCompact.threshold", 0))
	}
	if !sh.a.pageAtDefaults("chat") {
		t.Fatal("still not at defaults after Restore defaults")
	}
	if len(chatActions(s)) != 1 {
		t.Fatalf("Restore defaults dropped the selection actions: %v", s.get("chat.selectionActions"))
	}
	for _, tab := range []string{"general", "ui", "chat", "whisper", "keybindings"} {
		if !hasRestoreDefaults(tab) {
			t.Errorf("%s has no Restore defaults", tab)
		}
	}
	if hasRestoreDefaults("providers") {
		t.Error("a list page has Restore defaults")
	}
}

// The default shortcuts never collide; a binding set to another's keys
// is marked Custom, both rows say whom they conflict with, and the row's
// ↺ (or Restore defaults) clears it.
func TestSettingsKeybindingConflicts(t *testing.T) {
	sh := newSettingsHarness(t, "keybindings", 4200)
	sh.frames(20)
	s := &sh.a.sw
	if c := kbSConflicts(s); len(c) != 0 {
		t.Fatalf("default bindings conflict: %v", c)
	}
	if sh.tt.HasText("Custom") {
		t.Fatal("a default binding is marked Custom")
	}
	var side, toggle kbSConfig
	for _, k := range kbSConfigs {
		switch k.id {
		case "sideChat":
			side = k
		case "toggleSidebar":
			toggle = k
		}
	}
	sh.a.kbSSet(side.id, toggle.def())
	sh.frames(5)
	c := kbSConflicts(s)
	if c[side.id] != toggle.id || c[toggle.id] != side.id {
		t.Fatalf("conflicts = %v", c)
	}
	if got := kbSCustom(s); len(got) != 1 || got[0] != side.id {
		t.Fatalf("custom = %v", got)
	}
	if !sh.tt.HasText("Custom") || !sh.tt.HasText("Conflicts with Toggle sidebar") || !sh.tt.HasText("Conflicts with Side chat") {
		t.Fatalf("no Custom / conflict lines: %q", sh.tt.Texts())
	}
	r, ok := resetNear(sh, "Side chat")
	if !ok {
		t.Fatalf("no reset on the custom row: %q", sh.tt.Texts())
	}
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	sh.frames(5)
	if v, custom := kbSValue(s, side); custom || v != side.def() {
		t.Fatalf("Side Chat after reset = %q (custom %v)", v, custom)
	}
	if sh.tt.HasText("Custom") || len(kbSConflicts(s)) != 0 {
		t.Fatal("Custom or a conflict stayed after the reset")
	}

	// Restore defaults puts every binding back.
	sh.a.kbSSet("toggleTerminal", "Cmd+Alt+Shift+T")
	sh.a.kbSSet("goBack", "")
	if sh.a.pageAtDefaults("keybindings") {
		t.Fatal("custom bindings read as at defaults")
	}
	sh.a.restoreDefaults("keybindings")
	if len(kbSCustom(s)) != 0 {
		t.Fatalf("custom after Restore defaults: %v", kbSCustom(s))
	}
}

// searchCase is a query, the page and anchor it should reach, and the OS
// that shows the row when set.
type searchCase struct{ query, tab, anchor, goos string }

var movedSearchCases = []searchCase{
	{"theme", "ui", "settings-ui-theme", ""},
	{"font family", "ui", "settings-ui-font", ""},
	{"code font", "ui", "settings-ui-code-font", ""},
	{"font size", "ui", "settings-ui-font-size", ""},
	{"density", "ui", "settings-ui-density", ""},
	{"bold text color", "ui", "settings-ui-strong-color", ""},
	{"chat width", "ui", "settings-ui-chat-width", ""},
	{"sidebar mode", "ui", "settings-ui-sidebar", ""},
	{"project chat order", "ui", "settings-ui-project-thread-sort", ""},
	{"tool card", "chat", "settings-chat-tool-calls", ""},
	{"tool calls", "chat", "settings-chat-tool-calls", ""},
	{"fold thinking", "chat", "settings-chat-collapse-reasoning", ""},
	{"line numbers", "ui", "settings-ui-line-numbers", ""},
	{"word wrap", "ui", "settings-ui-word-wrap", ""},
	{"diff preview", "ui", "settings-ui-diff-preview", ""},
	{"terminal font", "ui", "settings-ui-terminal", ""},
	{"terminal font size", "ui", "settings-ui-terminal-font-size", ""},
	{"haptics", "ui", "settings-ui-haptics", "darwin"},
	{"ratchet", "ui", "settings-ui-haptics-style", "darwin"},
	{"haptics strength", "ui", "settings-ui-haptics-strength", "darwin"},
	{"sidebar width", "ui", "settings-ui-sidebar-width", ""},
	{"reset layout", "ui", "settings-ui-reset-layout", ""},
	{"minimap", "ui", "settings-ui-minimap", ""},
	{"switcher background", "ui", "settings-ui-switcher-track", ""},
	{"agents in alma's sidebar", "ui", "settings-ui-merge-agents", ""},
	{"fold a lead", "ui", "settings-ui-fold-lead", ""},
	{"recent chats per project", "ui", "settings-ui-project-recent", ""},
	{"system caret", "ui", "settings-ui-system-caret", ""},
	{"persist terminals", "ui", "settings-ui-persist-terminal", ""},
	{"cursor blink", "ui", "settings-ui-cursor-blink", ""},
	{"closing a running terminal", "ui", "settings-ui-confirm-close", ""},
	{"terminal shell", "ui", "settings-ui-terminal-shell", ""},
	{"window corners", "ui", "settings-ui-large-corners", "darwin"},
	{"streaming", "chat", "settings-chat-streaming", ""},
	{"markdown", "chat", "settings-chat-markdown", ""},
	{"token usage", "chat", "settings-chat-token-usage", ""},
	{"reasoning", "chat", "settings-chat-collapse-reasoning", ""},
	{"suggestions", "chat", "settings-chat-suggestions", ""},
	{"suggested prompts", "chat", "settings-chat-new-chat-suggestions", ""},
	{"incognito", "chat", "settings-chat-incognito-default", ""},
	{"open links", "chat", "settings-chat-open-links", ""},
	{"enter while an agent", "chat", "settings-chat-agent-follow-up", ""},
	{"tool selection", "chat", "settings-chat-tool-selection", ""},
	{"skill selection", "chat", "settings-chat-skill-selection", ""},
	{"selected text", "chat", "settings-chat-selection-actions", ""},
	{"sound effects", "chat", "settings-chat-sound-effects", ""},
	{"sound preset", "chat", "settings-chat-sound-preset", ""},
	{"volume", "chat", "settings-chat-sound-volume", ""},
	{"auto context compaction", "chat", "settings-chat-auto-compact", ""},
	{"compaction threshold", "chat", "settings-chat-compact-threshold", ""},
	{"keep recent", "chat", "settings-chat-compact-keep", ""},
	{"compaction model", "chat", "settings-chat-compact-model", ""},
	{"inactive", "chat", "settings-chat-auto-settle", ""},
	{"turn time limit", "chat", "settings-chat-max-turn-minutes", ""},
	{"turn cost limit", "chat", "settings-chat-max-turn-cost", ""},
	{"backup models", "chat", "settings-chat-fallback-models", ""},
	{"single dollar", "chat", "settings-chat-single-dollar", ""},
	{"infographic", "chat", "settings-chat-infographic", ""},
	{"companion persona", "chat", "settings-chat-companion", ""},
	{"acp agent idle timeout", "chat", "settings-chat-acp-idle-timeout", ""},
	{"idle acp agents kept", "chat", "settings-chat-acp-max-idle", ""},
	{"codex sessions in chats", "chat", "settings-chat-codex-ephemeral-chats", ""},
	{"codex sessions in scheduled", "chat", "settings-chat-codex-ephemeral-scheduled", ""},
	{"images kept in a request", "chat", "settings-chat-image-offload", ""},
	{"picture-in-picture", "chat", "settings-chat-browser-pip", ""},
	{"above other apps", "chat", "settings-chat-browser-pip-top", ""},
	{"hashline", "chat", "settings-chat-hashline-edit", ""},
	{"unpicked", "chat", "settings-chat-unpicked-skills", ""},
	{"skill picks", "chat", "settings-chat-pick-wait", ""},
	{"bilingual", "chat", "settings-chat-live-mode", ""},
	{"translate from", "chat", "settings-chat-live-lang", ""},
	{"live translation model", "chat", "settings-chat-live-model", ""},
	{"speech input", "whisper", "settings-whisper-enabled", ""},
	{"speech model", "whisper", "settings-whisper-model", ""},
	{"recognition language", "whisper", "settings-whisper-language", ""},
	{"auto-read", "whisper", "settings-tts-auto-read", ""},
	{"notifications aloud", "whisper", "settings-tts-read-notifications", ""},
	{"tts voice", "whisper", "settings-tts-provider", ""},
}

// Every row moved onto User Interface, Chat and Voice is
// found by the settings search and drawn when chosen; a row in Advanced
// opens the fold first, any other leaves it shut.
func TestSettingsMovedRowsSearchable(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	covered := map[string]bool{}
	for _, tc := range movedSearchCases {
		covered[tc.anchor] = true
	}
	for _, adv := range []map[string]bool{uiAdvancedAnchors, chatAdvancedAnchors} {
		for id := range adv {
			if !covered[id] {
				t.Errorf("Advanced row %q has no search case", id)
			}
		}
	}
	sh := newSettingsHarness(t, "ui", 740)
	s := &sh.a.sw
	// The rows that show only while their switch is on.
	s.set("whisper.enabled", true)
	chatSetIn(s, "chat.soundEffects", chatSoundFields, "enabled", true)
	s.set("ui.haptics", map[string]any{"enabled": true, "style": "edc", "strength": "strong"})
	sh.frames(20)
	adv := map[string]map[string]bool{"ui": uiAdvancedAnchors, "chat": chatAdvancedAnchors}
	for _, tc := range movedSearchCases {
		if tc.goos != "" && tc.goos != runtime.GOOS || tc.anchor == "settings-ui-large-corners" && !n1LargeCornersOffered() {
			continue
		}
		sAdvOpen = map[string]bool{}
		var hit *settingsHit
		for _, h := range sh.a.settingsSearch(tc.query) {
			if h.tab == tc.tab && h.anchor == tc.anchor {
				h := h
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Errorf("%q finds no %s hit for %s", tc.query, tc.tab, tc.anchor)
			continue
		}
		sh.a.settingsJump(*hit)
		sh.frames(3)
		if a2Anc.id != tc.anchor || a2Anc.reveal {
			t.Errorf("%q: row %s was not drawn (anchor %q, reveal %v)", tc.query, tc.anchor, a2Anc.id, a2Anc.reveal)
		}
		if got, want := sAdvOpen[tc.tab], adv[tc.tab][tc.anchor]; got != want {
			t.Errorf("%q: Advanced open = %v, want %v", tc.query, got, want)
		}
		sh.frames(300) // the highlight ends
	}
}

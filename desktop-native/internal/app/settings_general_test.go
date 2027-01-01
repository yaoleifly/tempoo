package app

import (
	"bytes"
	"image/png"
	"net/http"
	"os"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// generalSearchCases are a query for each row on General and the anchor
// the row carries; goos limits a case to the OS that shows the row.
var generalSearchCases = []struct{ query, anchor, goos string }{
	{"tool model", "settings-general-tool-model", ""},
	{"vision", "settings-general-vision-model", ""},
	{"coding agent", "settings-general-coding-agent", ""},
	{"open workspaces", "settings-general-editor", ""},
	{"language", "settings-general-language", ""},
	{"translate", "settings-general-translate-to", ""},
	{"app icon", "settings-general-app-icon", ""},
	{"auto start", "settings-general-startup", ""},
	{"start minimized", "settings-general-start-minimized", ""},
	{"minimize to", "settings-general-window", ""},
	{"close to", "settings-general-close-to-tray", ""},
	{"tray icon", "settings-general-hide-tray-icon", ""},
	{"tray icon style", "settings-general-tray-icon-style", "windows"},
	{"dock", "settings-general-hide-dock-icon", "darwin"},
	{"quit", "settings-general-confirm-quit", "darwin"},
	{"shell", "settings-general-windows-shell", "windows"},
	{"hide quick chat", "settings-general-quick-chat", ""},
	{"screen context", "settings-general-screen-context", "darwin"},
	{"ambient", "settings-general-ambient-mode", ""},
	{"title instructions", "settings-general-title-instructions", ""},
	{"tool model thinking", "settings-general-tool-thinking", ""},
	{"auto-approve", "settings-general-permissions", ""},
	{"herdr only", "settings-general-herdr", ""},
	{"features to show", hiddenFeaturesAnchor, ""},
	{"notify when", "settings-general-herdr-notifications", ""},
	{"permission mode button", "settings-general-herdr-show-perm-button", ""},
	{"default agent", hdsDefaultAgentAnchor, ""},
	{"notification sound", "settings-general-notification-sound", ""},
	{"analytics", "settings-general-analytics", ""},
	{"plugin update badge", "settings-general-plugin-badge", ""},
	{"idle agents", "settings-general-agent-sleep", ""},
	{"log folder", "settings-general-logs", ""},
}

// Every General setting is found by the settings search, and choosing it
// draws and scrolls to its row; one inside Advanced opens the fold first,
// any other leaves the fold shut.
func TestSettingsGeneralSearchReachesEveryRow(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	covered := map[string]bool{}
	for _, tc := range generalSearchCases {
		covered[tc.anchor] = true
	}
	for id := range generalAdvancedAnchors {
		if !covered[id] {
			t.Errorf("Advanced row %q has no search case", id)
		}
	}

	sh := newSettingsHarness(t, "general", 740)
	sh.frames(20)
	for _, tc := range generalSearchCases {
		if tc.goos != "" && tc.goos != runtime.GOOS {
			continue
		}
		sAdvOpen = map[string]bool{}
		var hit *settingsHit
		for _, h := range sh.a.settingsSearch(tc.query) {
			if h.tab == "general" && h.anchor == tc.anchor {
				h := h
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Errorf("%q finds no General hit for %s", tc.query, tc.anchor)
			continue
		}
		sh.a.settingsJump(*hit)
		sh.frames(3)
		if a2Anc.id != tc.anchor || a2Anc.reveal {
			t.Errorf("%q: row %s was not drawn (anchor %q, reveal %v)", tc.query, tc.anchor, a2Anc.id, a2Anc.reveal)
		}
		if got, want := sAdvOpen["general"], generalAdvancedAnchors[tc.anchor]; got != want {
			t.Errorf("%q: Advanced open = %v, want %v", tc.query, got, want)
		}
		sh.frames(300) // the highlight ends
	}
}

// Advanced starts shut and opens on a click; its rows draw only then.
func TestSettingsGeneralAdvancedFold(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "general", 2400)
	sh.frames(20)
	if sh.tt.HasText("Start minimized") || sh.tt.HasText("Title instructions") {
		t.Fatalf("Advanced rows show while it is shut: %q", sh.tt.Texts())
	}
	sh.click(t, "Advanced")
	sh.frames(30)
	for _, s := range []string{"Start minimized", "Title instructions", "App icon"} {
		if !sh.tt.HasText(s) {
			t.Errorf("no %q in the open fold: %q", s, sh.tt.Texts())
		}
	}
	if sh.putCount() != 0 {
		t.Fatalf("opening Advanced saved: %d", sh.putCount())
	}
}

// Opening the Activity Recorder page fills in its defaults without
// saving them; only an edit saves.
func TestSettingsActivityOpenNoSave(t *testing.T) {
	sh := newSettingsHarness(t, "activity", 900)
	sh.frames(60)
	if n := sh.putCount(); n != 0 {
		t.Fatalf("opening Activity Recorder sent %d saves", n)
	}
	if sh.a.sw.dirty() {
		t.Fatal("opening Activity Recorder left the window dirty")
	}
	if sh.a.activityCfg() == nil {
		t.Fatal("no activity defaults to bind to")
	}
}

// ⌘F moves to the search box even from a text field in the page.
func TestSettingsCmdFFromTextField(t *testing.T) {
	sAdvOpen = map[string]bool{"general": true}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "general", 3400)
	sh.frames(20)
	r, ok := sh.tt.Find("Resize") // the Title instructions box's grip
	if !ok {
		t.Fatalf("no Title instructions box: %q", sh.tt.Texts())
	}
	sh.tt.ClickAt(r.X-100, r.Y)
	sh.frames(3)
	sh.tt.Type("x")
	sh.frames(3)
	if got := sh.a.sw.str(ux25TitlePath); got != "x" {
		t.Fatalf("the box did not take the typing: %q", got)
	}
	sh.tt.Key(0, ui.KeySlash) // typed into the box, not a search shortcut
	sh.frames(3)
	if sh.a.sw.search != "" {
		t.Fatalf("/ in a text field went to the search: %q", sh.a.sw.search)
	}
	sh.tt.Key(ui.Cmd, ui.KeyF)
	sh.frames(3)
	sh.tt.Type("dock")
	sh.frames(3)
	if sh.a.sw.search != "dock" {
		t.Fatalf("search = %q after ⌘F and typing", sh.a.sw.search)
	}
}

// Tool model thinking lives directly inside the Tool Model block under
// Settings → General → Models (not inside the collapsed Advanced fold),
// without duplicating it in Advanced, and persists toolModel.thinking
// (Discord: tangcuyu).
func TestSettingsGeneralToolThinkingInModelsCard(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarnessWith(t, "general", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/providers":
			w.Write([]byte(`[{"id":"p1","name":"OpenAI","type":"openai","enabled":true,"apiKey":"sk-test"}]`))
			return true
		case "/api/providers/p1/models":
			w.Write([]byte(`{"models":[{"id":"gpt-5-mini","name":"GPT-5 Mini"}]}`))
			return true
		}
		return false
	})
	sh.a.settingsTree = map[string]any{
		"general":   map[string]any{"theme": "light"},
		"toolModel": map[string]any{"model": "p1:gpt-5-mini"},
	}
	sh.a.sw.begin(sh.a.settingsTree)
	sh.frames(30)

	// Visible right inside the Tool Model block while Advanced stays shut.
	toolRect, ok := sh.tt.Find("Tool model")
	if !ok {
		t.Fatalf("no Tool Model row: %q", sh.tt.Texts())
	}
	pickerRect, ok := sh.tt.Find("gpt-5-mini")
	if !ok {
		t.Fatalf("no Tool Model picker: %q", sh.tt.Texts())
	}
	thinkRect, ok := sh.tt.Find("Tool model thinking")
	if !ok {
		t.Fatalf("Tool model thinking not shown while Advanced is shut: %q", sh.tt.Texts())
	}
	visionRect, ok := sh.tt.Find("Vision model")
	if !ok {
		t.Fatalf("no Vision Model row: %q", sh.tt.Texts())
	}
	if !(toolRect.Y < pickerRect.Y && pickerRect.Y < thinkRect.Y && thinkRect.Y < visionRect.Y) {
		t.Fatalf("unexpected vertical order: tool=%.1f picker=%.1f thinking=%.1f vision=%.1f",
			toolRect.Y, pickerRect.Y, thinkRect.Y, visionRect.Y)
	}
	for _, opt := range []string{"Least", "Medium", "High", "Model default"} {
		if !sh.tt.HasText(opt) {
			t.Errorf("missing thinking option %q: %q", opt, sh.tt.Texts())
		}
	}

	// Opening Advanced must not draw a duplicate copy.
	sh.click(t, "Advanced")
	sh.frames(30)
	if n := len(sh.tt.FindAll("Tool model thinking")); n != 1 {
		t.Fatalf("Tool model thinking appeared %d times with Advanced open, want 1", n)
	}

	// Clicking an effort option saves toolModel.thinking unchanged.
	sh.click(t, "Medium")
	sh.waitPut(t, 1)
	sh.mu.Lock()
	tm, _ := sh.puts[0]["toolModel"].(map[string]any)
	sh.mu.Unlock()
	if tm["thinking"] != "medium" {
		t.Fatalf("saved toolModel = %v, want thinking=medium", tm)
	}
	sh.click(t, "Model default")
	sh.waitPut(t, 2)
	sh.mu.Lock()
	tm, _ = sh.puts[1]["toolModel"].(map[string]any)
	sh.mu.Unlock()
	if tm["thinking"] != "model" {
		t.Fatalf("saved toolModel = %v, want thinking=model", tm)
	}

	// Searching in English and Chinese jumps directly without opening Advanced.
	for _, tc := range []struct{ lang, query string }{
		{"en", "Tool model thinking effort"},
		{"zh", "工具模型思考强度"},
	} {
		i18n.SetLanguage(tc.lang)
		sAdvOpen = map[string]bool{}
		var hit *settingsHit
		for _, h := range sh.a.settingsSearch(tc.query) {
			if h.tab == "general" && h.anchor == "settings-general-tool-thinking" {
				h := h
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Errorf("lang=%s query=%q: no hit for settings-general-tool-thinking", tc.lang, tc.query)
			continue
		}
		sh.a.settingsJump(*hit)
		sh.frames(3)
		if a2Anc.id != "settings-general-tool-thinking" || a2Anc.reveal {
			t.Errorf("lang=%s query=%q: anchor not drawn (id=%q reveal=%v)", tc.lang, tc.query, a2Anc.id, a2Anc.reveal)
		}
		if sAdvOpen["general"] {
			t.Errorf("lang=%s query=%q: jump opened Advanced", tc.lang, tc.query)
		}
		sh.frames(300)
	}
}

// A profile that never touched auto-approve shows it off, with "Ask only
// for high-risk commands" under it, and turning it on is saved: the server
// approves only on a stored true (#301; X: @T_t__biu).
func TestSettingsGeneralAutoApproveNeverSet(t *testing.T) {
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "general", 1400)
	sh.frames(20)
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, sh.tt.Image())
		_ = os.WriteFile(dir+"/auto-approve.png", buf.Bytes(), 0o644)
	}
	const risk = "Ask only for high-risk commands"
	if sh.a.sw.on("security.autoApproveToolRequests") || !sh.tt.HasText(risk) {
		t.Fatalf("shown on with nothing stored: %q", sh.tt.Texts())
	}
	sh.click(t, "Auto-approve all tool requests")
	sh.frames(200)
	if !sh.a.sw.on("security.autoApproveToolRequests") || sh.tt.HasText(risk) {
		t.Fatalf("still off after a click: %q", sh.tt.Texts())
	}
	if sh.putCount() == 0 {
		t.Fatal("turning it on was not saved")
	}
}

package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A new session has no transcript yet (Codex writes none until the first
// message), so no settings: the model chip still shows wherever /model
// takes a click, and stays away where it doesn't (X: @hanyitim).
func TestHdcComposerInfoBeforeFirstMessage(t *testing.T) {
	p := theme.Light()
	render := func(st *herdr.AgentSettings, onModel func()) *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Width(600).Children(func() { hdcComposerInfo(c, p, st, onModel) })
		}, 700, 100)
		tt.Frame()
		return tt
	}
	clicked := 0
	onModel := func() { clicked++ }

	tt := render(nil, onModel)
	if !tt.HasText("Model") {
		t.Fatalf("no model chip before the first message: %q", tt.Texts())
	}
	if err := tt.Click("Model"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicked != 1 {
		t.Fatalf("the chip did not send /model: %d clicks", clicked)
	}
	if tt := render(&herdr.AgentSettings{Cwd: "/tmp"}, onModel); !tt.HasText("Model") {
		t.Fatalf("settings without a model hid the chip: %q", tt.Texts())
	}
	if tt := render(nil, nil); tt.HasText("Model") {
		t.Fatalf("a chip that can't switch anything: %q", tt.Texts())
	}
	if tt := render(&herdr.AgentSettings{Model: "gpt-5.5", Effort: "high"}, onModel); !tt.HasText("gpt-5.5") || tt.HasText("Model") {
		t.Fatalf("the transcript's model is not the label: %q", tt.Texts())
	}
	// A Claude that hasn't replied yet: the chip names what it was started
	// with (settings model "opus", effortLevel "high"), not "Model".
	started := herdr.ParseAgentSettings(map[string]any{"model": nil, "effort": nil,
		"models": map[string]any{"aliases": map[string]any{}, "configured": []any{}, "default": nil, "start": "opus", "effort": "High"}})
	if tt := render(started, onModel); !tt.HasText("Opus") || tt.HasText("Model") || !tt.HasText("high effort") {
		t.Fatalf("the start model and effort are not the label: %q", tt.Texts())
	}
	// A reply's model and /effort win over what it started with.
	started.Model, started.Effort = "claude-sonnet-5-5", "low"
	if tt := render(started, onModel); !tt.HasText("Sonnet 5.5") || !tt.HasText("low effort") || tt.HasText("high effort") {
		t.Fatalf("the transcript lost to the start settings: %q", tt.Texts())
	}
}

// Claude Code's and Codex's chips in a running chat are the new chat's
// pickers (hds_picker.go), and they name the model and effort the agent
// is on: the transcript's, else what its config starts it on (the models
// route's current), and "Model" only when nothing says.
func TestHdcModelPickersNames(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	p := theme.Light()
	opts := herdr.AgentLaunch{Models: []herdr.AgentModelOption{
		{ID: "opus", Label: "Opus"}, {ID: "sonnet", Label: "Sonnet"},
		{ID: "gpt-6-luna", Label: "GPT-6-Luna", HasEfforts: true, Efforts: []string{"medium", "high", "xhigh"}, DefaultEffort: "high"},
	}}
	render := func(agent string, st *herdr.AgentSettings, cur herdr.AgentLaunch, onModel func()) (*ui.Tester, bool) {
		pane := herdr.ChatPane{ID: "p", Agent: agent, Cwd: "/w", AgentStatus: "idle"}
		if onModel == nil {
			pane.AgentStatus = "working"
		}
		ps := &hdcPaneSt{sel: &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"), Pane: pane}}
		d := &hdcDraft{}
		cwd := "/w"
		if st != nil && st.Cwd != "" {
			cwd = st.Cwd
		}
		d.picker.opts, d.picker.askFor, d.picker.askAt = cur, "local\x00"+agent+"\x00"+cwd, time.Now()
		drew := false
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Width(600).Children(func() {
				drew = a.hdcModelPickers(c, p, ps, d, pane, st, onModel, nil, func(string) {})
			})
		}, 700, 100)
		tt.Frame()
		return tt, drew
	}
	onModel := func() {}
	texts := func(tt *ui.Tester) string { return strings.Join(tt.Texts(), " | ") }

	// The transcript's model, in full, and its /effort.
	cur := opts
	cur.CurrentModel, cur.CurrentEffort = "sonnet", "low"
	tt, _ := render("claude", &herdr.AgentSettings{Model: "claude-opus-5-5", Effort: "medium"}, cur, onModel)
	if !tt.HasText("Opus 5.5") || !tt.HasText("Medium") || tt.HasText("Sonnet") || tt.HasText("Default") {
		t.Errorf("transcript: %s", texts(tt))
	}
	// A new session, its transcript silent: what the config starts it on.
	cur.CurrentModel, cur.CurrentEffort = "opus", "high"
	if tt, _ := render("claude", nil, cur, onModel); !tt.HasText("Opus") || !tt.HasText("High") || tt.HasText("Default") || tt.HasText("Model") {
		t.Errorf("config: %s", texts(tt))
	}
	// Codex on a listed model with no level in its config: the model's own.
	cur.CurrentModel, cur.CurrentEffort = "gpt-6-luna", ""
	if tt, _ := render("codex", nil, cur, onModel); !tt.HasText("GPT-6-Luna") || !tt.HasText("High") {
		t.Errorf("codex: %s", texts(tt))
	}
	// Nothing known: "Model" while it can switch, nothing while it works.
	if tt, _ := render("claude", nil, opts, onModel); !tt.HasText("Model") {
		t.Errorf("nothing known: %s", texts(tt))
	}
	if tt, _ := render("claude", nil, opts, nil); tt.HasText("Model") || tt.HasText("Default") {
		t.Errorf("nothing known, working: %s", texts(tt))
	}
	// While it works the chips still say what it is on.
	if tt, _ := render("claude", &herdr.AgentSettings{Model: "claude-sonnet-5-5", Effort: "high"}, opts, nil); !tt.HasText("Sonnet 5.5") || !tt.HasText("High") {
		t.Errorf("working: %s", texts(tt))
	}
	// agy: each model once, its level on the effort chip (X: @liukaybee).
	agy := herdr.AgentLaunch{Efforts: herdr.AgyEfforts, Models: []herdr.AgentModelOption{
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"}, {ID: "gemini-4-neon-low", Label: "Gemini 4 Neon (Low)"},
	}}
	if tt, drew := render("agy", &herdr.AgentSettings{Model: "Gemini 4 Neon", Effort: "high", PermissionMode: "auto"}, agy, onModel); !drew || !tt.HasText("Gemini 4 Neon") || !tt.HasText("High") || tt.HasText("Gemini 4 Neon (High)") {
		t.Errorf("agy: %s", texts(tt))
	}
	// pi, omp, and grok now use the unified native model & thinking picker (Discord: Taichi94).
	piOpts := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "anthropic/claude-opus-5-5", Label: "claude-opus-5-5", Group: "anthropic"}}, Efforts: herdr.PiEfforts}
	if tt, drew := render("pi", &herdr.AgentSettings{Model: "anthropic/claude-opus-5-5", Effort: "high"}, piOpts, onModel); !drew || !tt.HasText("claude-opus-5-5") || !tt.HasText("High") {
		t.Errorf("pi picker: drew=%v texts=%s", drew, texts(tt))
	}
	if tt, drew := render("omp", &herdr.AgentSettings{Model: "anthropic/claude-opus-5-5", Effort: "medium"}, piOpts, onModel); !drew || !tt.HasText("claude-opus-5-5") || !tt.HasText("Medium") {
		t.Errorf("omp picker: drew=%v texts=%s", drew, texts(tt))
	}
	grokOpts := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "grok-4.7", Label: "Grok 4.7"}}, Efforts: herdr.GrokEfforts}
	if tt, drew := render("grok", &herdr.AgentSettings{Model: "grok-4.7", Effort: "high"}, grokOpts, onModel); !drew || !tt.HasText("Grok 4.7") || !tt.HasText("High") {
		t.Errorf("grok picker: drew=%v texts=%s", drew, texts(tt))
	}
	// OpenCode where the host can't switch it keeps hdcComposerInfo.
	oc := herdr.AgentLaunch{CurrentModel: "anthropic/claude-opus-5-5", CurrentEffort: "high", Models: []herdr.AgentModelOption{
		{ID: "anthropic/claude-opus-5-5", Label: "Opus five", Group: "anthropic", HasEfforts: true, Efforts: []string{"high", "max"}},
		{ID: "gateway/claude-opus-5-5", Label: "Opus gate", Group: "gateway", HasEfforts: true, Efforts: []string{"low", "high"}},
	}}
	if _, drew := render("opencode", &herdr.AgentSettings{Model: "claude-opus-5-5", ModelProvider: "gateway"}, oc, onModel); drew {
		t.Errorf("opencode got pickers it can't use")
	}
	oc.Switch = true
	// The session's provider says which of two models of one name it is on;
	// with no level it is on that model's default, not the config's level.
	if tt, drew := render("opencode", &herdr.AgentSettings{Model: "claude-opus-5-5", ModelProvider: "gateway"}, oc, onModel); !drew || !tt.HasText("Opus gate") || !tt.HasText("Default") || tt.HasText("High") {
		t.Errorf("opencode picker: drew=%v texts=%s", drew, texts(tt))
	}
	if tt, _ := render("opencode", &herdr.AgentSettings{Model: "claude-opus-5-5", ModelProvider: "anthropic", Effort: "max"}, oc, onModel); !tt.HasText("Opus five") || !tt.HasText("Max") {
		t.Errorf("opencode on a level: %s", texts(tt))
	}
	// Nothing in its transcript yet: what its config starts it on.
	if tt, _ := render("opencode", nil, oc, onModel); !tt.HasText("Opus five") || !tt.HasText("High") {
		t.Errorf("opencode, new: %s", texts(tt))
	}
	// A model the host doesn't list is named without its provider.
	if tt, _ := render("opencode", &herdr.AgentSettings{Model: "home-made", ModelProvider: "mine"}, oc, onModel); !tt.HasText("home-made") || tt.HasText("mine/home-made") {
		t.Errorf("opencode, unlisted: %s", texts(tt))
	}
}

// Grok and OpenCode have no "/model" in their "/" list, so no onModel: their
// chips open all the same while the agent is idle, and not while it works.
func TestHdcModelPickersOpenWithoutSlashList(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	p := theme.Light()
	for _, tc := range []struct {
		agent string
		st    *herdr.AgentSettings
		opts  herdr.AgentLaunch
	}{
		{"grok", &herdr.AgentSettings{Model: "grok-4.7"}, herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "grok-4.7", Label: "Grok 4.7"}, {ID: "grok-mini", Label: "Grok Mini"}}}},
		{"opencode", &herdr.AgentSettings{Model: "one", ModelProvider: "p"}, herdr.AgentLaunch{Switch: true, Models: []herdr.AgentModelOption{{ID: "p/one", Label: "Model One"}, {ID: "p/two", Label: "Model Two"}}}},
	} {
		for _, status := range []string{"idle", "working"} {
			pane := herdr.ChatPane{ID: "p", Agent: tc.agent, Cwd: "/w", AgentStatus: status}
			ps := &hdcPaneSt{sel: &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"), Pane: pane}}
			onModel, _ := a.hdcQuickCommands(ps, pane, herdr.BuiltinSlashCommands(tc.agent), func(string) {})
			if onModel != nil {
				t.Fatalf("%s has a /model of its own now: this test needs another agent", tc.agent)
			}
			d := &hdcDraft{}
			d.picker.opts, d.picker.askFor, d.picker.askAt = tc.opts, "local\x00"+tc.agent+"\x00/w", time.Now()
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Row(c).Width(600).Children(func() { a.hdcModelPickers(c, p, ps, d, pane, tc.st, onModel, nil, func(string) {}) })
			}, 700, 500)
			tt.Frame()
			if err := tt.Click(tc.opts.Models[0].Label); err != nil && status == "idle" {
				t.Fatalf("%s: %v", tc.agent, err)
			}
			tt.Frame()
			if got, want := d.picker.mpop.open, status == "idle"; got != want {
				t.Errorf("%s %s: picker open = %v, want %v (%v)", tc.agent, status, got, want, tt.Texts())
			}
		}
	}
}

// The Default level of a running OpenCode chat: sent as "/effort default",
// shown at once, and the empty level is the one checked.
func TestHdcPickersOpencodeDefaultLevel(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	p := theme.Light()
	pane := herdr.ChatPane{ID: "p", Agent: "opencode", Cwd: "/w", AgentStatus: "idle"}
	ps := &hdcPaneSt{sel: &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"), Pane: pane}}
	d := &hdcDraft{}
	d.picker.opts = herdr.AgentLaunch{Switch: true, Models: []herdr.AgentModelOption{{ID: "p/one", Label: "Model One", HasEfforts: true, Efforts: []string{"low", "high"}}}}
	d.picker.askFor, d.picker.askAt = "local\x00opencode\x00/w", time.Now()
	st := &herdr.AgentSettings{Model: "one", ModelProvider: "p", Effort: "high"}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(600).Children(func() { a.hdcModelPickers(c, p, ps, d, pane, st, nil, nil, func(string) {}) })
	}, 700, 500)
	tt.Frame()
	if err := tt.Click("High"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Default", "Low"} {
		if !tt.HasText(want) {
			t.Fatalf("level list without %q: %v", want, tt.Texts())
		}
	}
	d.picker.epop.open = false
	d.picker.pendingEffort, d.picker.pendingAt = hdcDefaultEffort, time.Now()
	rfFrames(tt, 60) // the list goes
	if !tt.HasText("Default") || tt.HasText("High") {
		t.Errorf("Default just picked: %v", tt.Texts())
	}
	st.Effort = "" // the transcript says so too
	tt.Frame()
	if d.picker.pendingEffort != "" || !tt.HasText("Default") {
		t.Errorf("Default confirmed: pending=%q %v", d.picker.pendingEffort, tt.Texts())
	}
}

// A host that lists what Claude Code's own /model has names an alias by the
// version it runs: it is checked for that version only, and a configured
// model it is isn't listed twice (X: @liukaybee).
func TestHdcCheckedModelByVersion(t *testing.T) {
	l := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "opus", Label: "Opus 5.6"}, {ID: "sonnet", Label: "Sonnet 5.6"}, {ID: "claude-sonnet-5-5", Label: "Sonnet 5.5"},
		{ID: "haiku", Label: "Haiku 4.5"}, {ID: "opusplan", Label: "Opus Plan Mode"}, {ID: "opus[1m]", Label: "Opus (1M context)"}}}
	st := &herdr.AgentSettings{Configured: []string{"claude-opus-5-6", "claude-opus-5-5", "kiro/claude-opus-5-6"}}
	cl := hdcClaudeModels(l, st)
	var ids []string
	for _, m := range cl.Models {
		ids = append(ids, m.ID)
	}
	if want := []string{"opus", "sonnet", "claude-sonnet-5-5", "haiku", "opusplan", "opus[1m]", "claude-opus-5-5", "kiro/claude-opus-5-6"}; !slices.Equal(ids, want) {
		t.Errorf("list %q, want %q", ids, want)
	}
	l = hdcClaudeModels(l, &herdr.AgentSettings{})
	for _, c := range []struct{ cur, want string }{
		{"claude-sonnet-5-6", "sonnet"},
		{"claude-sonnet-5-5", "claude-sonnet-5-5"},
		{"Sonnet 5.6", "sonnet"},
		{"claude-sonnet-5-6-20260901", "sonnet"},
		{"claude-haiku-4-5@20251001", "haiku"},
		{"us.anthropic.claude-haiku-4-5-20251001-v1:0", "haiku"},
		{"sonnet", "sonnet"},
		// A version the host doesn't list is itself, never another.
		{"claude-opus-5-5", "claude-opus-5-5"},
		{"claude-sonnet-4-5-20250929", "claude-sonnet-4-5-20250929"},
		{"claude-haiku-5-5", "claude-haiku-5-5"},
	} {
		if got := hdcCheckedModel(l, &herdr.AgentSettings{}, c.cur, true); got != c.want {
			t.Errorf("checked(%q) = %q, want %q", c.cur, got, c.want)
		}
	}
	// An alias pointed at a version is still the one checked.
	to := &herdr.AgentSettings{Aliases: map[string]string{"opus": "claude-sonnet-4-5"}}
	if got := hdcCheckedModel(hdcClaudeModels(l, to), to, "claude-sonnet-4-5", true); got != "opus" {
		t.Errorf("pointed alias: %q", got)
	}
}

// The running list checks the entry the model is: by its id, else the
// alias a transcript names in full, else the model itself as Custom; a
// remapped alias says where it goes.
func TestHdcCheckedModel(t *testing.T) {
	l := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "opus", Label: "Opus"}, {ID: "sonnet", Label: "Sonnet"}, {ID: "opus[1m]", Label: "Opus (1M context)"}}}
	st := &herdr.AgentSettings{Aliases: map[string]string{"sonnet": "glm-4.6"}, Configured: []string{"kimi-k3", "glm-4.6"}}
	cl := hdcClaudeModels(l, st)
	if m := cl.Model("sonnet"); m == nil || m.Label != "Sonnet → glm-4.6" {
		t.Errorf("remapped alias: %+v", m)
	}
	if cl.Model("kimi-k3") == nil || cl.Model("glm-4.6") != nil {
		t.Errorf("configured: %+v", cl.Models)
	}
	for _, c := range []struct{ cur, want string }{
		{"", ""},
		{"opus[1m]", "opus[1m]"},
		{"claude-opus-5-5", "opus"},
		{"glm-4.6", "sonnet"},
		{"kimi-k3", "kimi-k3"},
		{"claude-custom-thing", "claude-custom-thing"},
	} {
		if got := hdcCheckedModel(cl, st, c.cur, true); got != c.want {
			t.Errorf("checked(%q) = %q, want %q", c.cur, got, c.want)
		}
	}
	if got := hdcCheckedModel(l, &herdr.AgentSettings{}, "OPUS", false); got != "opus" {
		t.Errorf("codex case: %q", got)
	}
	// A host that names the alias itself isn't named over.
	named := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "sonnet", Label: "Sonnet · glm-4.6"}}}
	if m := hdcClaudeModels(named, st).Model("sonnet"); m == nil || m.Label != "Sonnet · glm-4.6" {
		t.Errorf("alias named twice: %+v", m)
	}
	// A `modelPicker` that replaces the built-in rows is the whole list; the
	// model in use is still checked, as Custom.
	only := herdr.AgentLaunch{Models: []herdr.AgentModelOption{{ID: "glm-5.2", Label: "GLM 5.2"}, {ID: "qwen-4"}}}
	if cl := hdcClaudeModels(only, st); len(cl.Models) != 2 || cl.Models[0].Label != "GLM 5.2" {
		t.Errorf("replaced list: %+v", cl.Models)
	}
	if got := hdcCheckedModel(hdcClaudeModels(only, st), st, "kimi-k3", true); got != "kimi-k3" {
		t.Errorf("checked in a replaced list: %q", got)
	}
	// With no list from the host, Claude Code's own aliases.
	if cl := hdcClaudeModels(herdr.AgentLaunch{}, &herdr.AgentSettings{}); cl.Model("opus") == nil || cl.Model("haiku") == nil {
		t.Errorf("fallback: %+v", cl.Models)
	}
}

// A new chat with no pick names what the agent will start on: the chips
// say the config's model and level, the Default row says what it is, and
// "Default" stays only where nothing is known.
func TestHdsLaunchPickerNames(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a := New()
	defer a.Close()
	p := theme.Light()
	l := &hdsLaunch{agent: "claude", loaded: true, opts: herdr.AgentLaunch{
		Models:    []herdr.AgentModelOption{{ID: "opus", Label: "Opus"}, {ID: "sonnet", Label: "Sonnet"}},
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
		ModelArgs: []string{"--model", "{model}"}, EffortArgs: []string{"--effort", "{effort}"},
		CurrentModel: "opus", CurrentEffort: "high",
	}}
	render := func() *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Width(600).Children(func() { a.hdsLaunchPickers(c, p, l, false) })
		}, 700, 100)
		tt.Frame()
		return tt
	}
	if tt := render(); !tt.HasText("Opus") || !tt.HasText("High") || tt.HasText("Default") || tt.HasText("Default model") {
		t.Errorf("no pick: %q", tt.Texts())
	}
	v := hdsPickerView{opts: l.opts, launch: true}
	if got := hdsRowName(&v, hdsLaunchRow{def: true}); got != "Default · Opus" {
		t.Errorf("Default row %q", got)
	}
	l.model, l.effort = "sonnet", "low"
	if tt := render(); !tt.HasText("Sonnet") || !tt.HasText("Low") {
		t.Errorf("picked: %q", tt.Texts())
	}
	// An older host: nothing current.
	l.model, l.effort = "", ""
	l.opts.CurrentModel, l.opts.CurrentEffort = "", ""
	if tt := render(); !tt.HasText("Default model") || !tt.HasText("Default") {
		t.Errorf("nothing known: %q", tt.Texts())
	}
	v = hdsPickerView{opts: l.opts, launch: true}
	if got := hdsRowName(&v, hdsLaunchRow{def: true}); got != "Default model" {
		t.Errorf("Default row, nothing known: %q", got)
	}
	// pi's provider/model and thinking level from settings.json, and a non-thinking default hiding effort.
	l = &hdsLaunch{agent: "pi", loaded: true, opts: herdr.AgentLaunch{
		Models: []herdr.AgentModelOption{
			{ID: "magpie/auto/gemini-4-neon", Label: "auto/gemini-4-neon", Group: "magpie"},
			{ID: "magpie/orch", Label: "orch", Group: "magpie", HasEfforts: true, Efforts: []string{}},
		},
		Efforts:   []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"},
		ModelArgs: []string{"--model", "{model}"}, EffortArgs: []string{"--thinking", "{effort}"},
		CurrentModel: "magpie/auto/gemini-4-neon", CurrentEffort: "xhigh",
	}}
	if tt := render(); !tt.HasText("auto/gemini-4-neon") || !tt.HasText("Extra high") || tt.HasText("Default") || tt.HasText("Default model") {
		t.Errorf("pi config: %q", tt.Texts())
	}
	v = hdsPickerView{opts: l.opts, launch: true}
	if got := hdsRowName(&v, hdsLaunchRow{def: true}); got != "Default · auto/gemini-4-neon" {
		t.Errorf("pi Default row %q", got)
	}
	l.opts.CurrentModel = "magpie/orch"
	if tt := render(); !tt.HasText("orch") || tt.HasText("Extra high") || tt.HasText("Default") {
		t.Errorf("pi non-thinking default: %q", tt.Texts())
	}
}

// Antigravity new chat: when the host answers fast=1 with loading=true and
// current from settings.json, the composer shows the real configured model
// and effort immediately, upgrades seamlessly to the full model list once
// `agy models` finishes, and caches it for instant frame-0 display on the
// next new chat.
func TestHdsLaunchAgyFastAndCache(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("fast") == "1" {
			select {
			case <-gate:
			default:
				_, _ = w.Write([]byte(`{"models":[],"efforts":["low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},"current":{"model":"Gemini 4 Neon","effort":"xhigh"},"loading":true}`))
				return
			}
		}
		<-gate
		_, _ = w.Write([]byte(`{"models":[{"id":"gemini-4-neon-xhigh","label":"Gemini 4 Neon (XHigh)"},{"id":"gemini-4-neon-high","label":"Gemini 4 Neon (High)"},{"id":"gemini-pro-orchestrator-neon","label":"Orchestrator (Neon)"}],"efforts":["low","medium","high","xhigh","max"],"launch":{"model":["--model","{model}"],"effort":["--effort","{effort}"]},"current":{"model":"gemini-4-neon-xhigh","effort":"xhigh"}}`))
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	p := theme.Light()
	b := herdr.NewChatBackend("local", srv.URL)
	cr := &hdsCreating{id: "~wt-1", host: "local", agent: "agy", cwd: "/w"}
	l := a.hdsLaunchOf(cr, b)
	deadline := time.Now().Add(2 * time.Second)
	for !l.loaded && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !l.loaded || !l.opts.Loading {
		t.Fatalf("expected immediate loading preview: loaded=%v opts=%+v", l.loaded, l.opts)
	}
	render := func(cur *hdsLaunch) *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Width(600).Children(func() { a.hdsLaunchPickers(c, p, cur, false) })
		}, 700, 100)
		tt.Frame()
		return tt
	}
	if tt := render(l); !tt.HasText("Gemini 4 Neon") || !tt.HasText("Extra high") {
		t.Fatalf("cold loading preview did not render real model/effort: %q", tt.Texts())
	}

	// Release full catalog: follow-up request upgrades l.opts and caches it.
	close(gate)
	deadline = time.Now().Add(2 * time.Second)
	for (l.opts.Loading || len(l.opts.Models) == 0) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if l.opts.Loading || l.opts.CurrentModel != "gemini-4-neon" || len(l.opts.Models) != 2 {
		t.Fatalf("follow-up did not upgrade catalog: %+v", l.opts)
	}
	if tt := render(l); !tt.HasText("Gemini 4 Neon") || !tt.HasText("Extra high") {
		t.Fatalf("upgraded chips: %q", tt.Texts())
	}

	// A second new agy chat gets frame-0 loaded chips immediately from launchCache.
	cr2 := &hdsCreating{id: "~wt-2", host: "local", agent: "agy", cwd: "/w"}
	l2 := a.hdsLaunchOf(cr2, nil)
	if !l2.loaded || l2.opts.CurrentModel != "gemini-4-neon" || l2.opts.CurrentEffort != "xhigh" {
		t.Fatalf("second chat not seeded from launchCache: loaded=%v opts=%+v", l2.loaded, l2.opts)
	}
}

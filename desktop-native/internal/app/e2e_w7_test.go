//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// w7E2E is a Settings-window tester (and optionally a main-window one)
// against the sandboxed server.
type w7E2E struct {
	t    *testing.T
	a    *App
	p    *pump
	tt   *ui.Tester // SettingsView
	main *ui.Tester // View, when asked for
}

func w7Start(t *testing.T, withMain bool) *w7E2E {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	a2NoAlert = true
	h := &w7E2E{t: t, p: &pump{ch: make(chan func(), 4096)}}
	h.a = New()
	h.a.post = h.p.post
	h.tt = ui.NewTester(h.a.SettingsView, 980, 740)
	if withMain {
		h.main = ui.NewTester(h.a.View, 1280, 800)
	}
	h.a.Connect(base)
	t.Cleanup(h.a.Close)
	h.p.until(t, "settings", 20*time.Second, h.tt, func() bool { return h.a.settingsTree != nil })
	return h
}

func (h *w7E2E) step() {
	for i := 0; i < 64; i++ {
		select {
		case fn := <-h.p.ch:
			fn()
			continue
		default:
		}
		break
	}
	h.tt.Advance(8 * time.Millisecond)
	h.tt.Frame()
	if h.main != nil {
		h.main.Advance(8 * time.Millisecond)
		h.main.Frame()
	}
	time.Sleep(2 * time.Millisecond)
}

func (h *w7E2E) settle(d time.Duration) {
	end := time.Now().Add(d)
	for i := time.Duration(0); i < d || time.Now().Before(end); i += 8 * time.Millisecond {
		h.step()
	}
}

func (h *w7E2E) until(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		h.step()
	}
}

func (h *w7E2E) tab(id string) {
	h.a.sw.tab = id
	h.settle(600 * time.Millisecond)
}

// theme draws the next frames light or dark.
func (h *w7E2E) theme(mode string) {
	h.a.themeSetting = mode
	h.settle(400 * time.Millisecond)
}

func w7Event(typ string, data any) api.Event {
	b, _ := json.Marshal(data)
	return api.Event{Type: typ, Data: b}
}

// TestE2EW7PluginUI: plugin confirm prompts and notifications go to the
// focused Settings window (getPluginUITargetWindow), else the main one;
// Escape there closes the prompt, not the window.
func TestE2EW7PluginUI(t *testing.T) {
	h := w7Start(t, true)
	a := h.a
	reset := func() {
		qwPlInput, qwPlPick, qwPlConfirm = qwPlInputState{}, qwPlPickState{}, qwPlConfirmState{}
		f2PlPickMany = f2PlPickManyState{}
		w7Pl = w7PlTarget{}
		w7SwToasts = w7SwToastStack{}
		w7SwFocusedHook = nil
	}
	reset()
	t.Cleanup(reset)
	a.settingsOpen = true
	focused := true
	w7SwFocusedHook = func() bool { return focused }
	ch := &brPlChannel{client: a.client, shown: map[string]bool{}}
	ctx := context.Background()
	h.tab("general")

	// 1. Settings focused: the confirm opens there only.
	a.brPlHandle(ctx, ch, w7Event("plugin_confirm_dialog_show", map[string]any{
		"requestId": "w7-c1", "title": "W7 settings confirm", "message": "Shown in the focused Settings window.",
		"confirmLabel": "Allow", "cancelLabel": "Deny"}))
	h.settle(500 * time.Millisecond)
	if _, ok := h.tt.Find("W7 settings confirm"); !ok {
		t.Errorf("confirm not in the Settings window")
	}
	if _, ok := h.main.Find("W7 settings confirm"); ok {
		t.Errorf("confirm also drawn in the main window")
	}
	// A notification while Settings has the focus: its own toaster.
	a.brPlHandle(ctx, ch, w7Event("plugin_notification_show", map[string]any{"message": "W7 settings toast", "type": "info", "duration": 0}))
	h.settle(500 * time.Millisecond)
	if _, ok := h.tt.Find("W7 settings toast"); !ok {
		t.Errorf("notification not in the Settings window")
	}
	if _, ok := h.main.Find("W7 settings toast"); ok {
		t.Errorf("notification also in the main window")
	}
	h.theme("light")
	shot(t, h.tt, "w7-plugin-settings-light")
	h.theme("dark")
	shot(t, h.tt, "w7-plugin-settings-dark")
	h.theme("light")

	// 2. Escape closes the prompt (answering cancel), not the window.
	h.tt.Key(0, ui.KeyEscape)
	h.settle(500 * time.Millisecond)
	if !a.settingsOpen {
		t.Fatalf("Escape closed the Settings window under a plugin prompt")
	}
	if qwPlConfirm.req != nil {
		t.Errorf("Escape left the confirm open")
	}

	// 3. Main window focused: the next prompt and toast go there.
	focused = false
	a.brPlHandle(ctx, ch, w7Event("plugin_confirm_dialog_show", map[string]any{
		"requestId": "w7-c2", "title": "W7 main confirm", "message": "Shown in the main window."}))
	a.brPlHandle(ctx, ch, w7Event("plugin_notification_show", map[string]any{"message": "W7 main toast", "type": "success"}))
	h.settle(500 * time.Millisecond)
	if _, ok := h.main.Find("W7 main confirm"); !ok {
		t.Errorf("confirm not in the main window")
	}
	if _, ok := h.tt.Find("W7 main confirm"); ok {
		t.Errorf("main-window confirm drawn in Settings")
	}
	if _, ok := h.main.Find("W7 main toast"); !ok {
		t.Errorf("notification not in the main window")
	}
	shot(t, h.main, "w7-plugin-main-light")

	// 4. A prompt routed to Settings falls back to the main window once
	// Settings closes.
	focused = true
	a.brPlHandle(ctx, ch, w7Event("plugin_confirm_dialog_show", map[string]any{
		"requestId": "w7-c3", "title": "W7 orphan confirm", "message": "Settings closes under it."}))
	h.settle(300 * time.Millisecond)
	if _, ok := h.tt.Find("W7 orphan confirm"); !ok {
		t.Errorf("third confirm not in Settings")
	}
	a.settingsOpen = false
	h.settle(300 * time.Millisecond)
	if _, ok := h.main.Find("W7 orphan confirm"); !ok {
		t.Errorf("confirm routed to a closed Settings window did not fall back to the main one")
	}
}

// TestE2EW7Reentry: Channels (Email + workspace bindings) and People start
// over on re-entry; the email inbox is not reloaded after a failed action.
func TestE2EW7Reentry(t *testing.T) {
	h := w7Start(t, false)
	a := h.a

	// Channels → Email.
	h.tab("channels")
	st := pageState[chState](&a.sw, "channels")
	if err := h.tt.Click("Email"); err != nil {
		t.Fatal(err)
	}
	em := &st.em
	h.until("email load", func() bool { return em.asked && !em.accLoading && !em.inboxLoading })
	em.showAdd, em.filter, em.expanded, em.itemError = true, "done", "w7-x", "stale"
	at := em.inboxAt
	h.settle(200 * time.Millisecond)

	// Re-entering Channels shows Telegram; Email then mounts afresh.
	h.tab("general")
	h.tab("channels")
	if st.tab != "telegram" {
		t.Errorf("channels re-entry tab = %q, want telegram", st.tab)
	}
	if err := h.tt.Click("Email"); err != nil {
		t.Fatal(err)
	}
	h.settle(600 * time.Millisecond)
	if em.showAdd || em.filter != "pending" || em.expanded != "" || em.itemError != "" {
		t.Errorf("email state kept on re-entry: showAdd=%v filter=%q expanded=%q err=%q", em.showAdd, em.filter, em.expanded, em.itemError)
	}
	if !em.inboxAt.After(at) {
		t.Errorf("email inbox not refetched on re-entry")
	}

	// channels#email while Email is shown refetches too.
	em.showAdd = true
	at = em.inboxAt
	a.settingsAnchor = "email"
	h.settle(600 * time.Millisecond)
	if em.showAdd || !em.inboxAt.After(at) {
		t.Errorf("channels#email deep link did not remount Email (showAdd=%v refetched=%v)", em.showAdd, em.inboxAt.After(at))
	}

	// A failed item action shows its error and leaves the inbox alone.
	at = em.inboxAt
	a.chEmailItemAction(em, "w7-missing", func() error { return errors.New("w7 failure") })
	h.settle(400 * time.Millisecond)
	if em.itemError != "w7 failure" {
		t.Errorf("itemError = %q", em.itemError)
	}
	if em.inboxAt != at {
		t.Errorf("inbox reloaded after a failed action")
	}
	h.theme("light")
	shot(t, h.tt, "w7-email-light")
	h.theme("dark")
	shot(t, h.tt, "w7-email-dark")
	h.theme("light")

	// Workspace bindings (drawn once Telegram is on; local copy only):
	// switching the sub-tab clears the inputs.
	a.sw.set("telegram.enabled", true)
	if err := h.tt.Click("Telegram"); err != nil {
		t.Fatal(err)
	}
	h.settle(400 * time.Millisecond)
	b := st.bind("telegram")
	b.input, b.workspace = "w7-chat", "w7-ws"
	if err := h.tt.Click("Discord"); err != nil {
		t.Fatal(err)
	}
	h.settle(300 * time.Millisecond)
	if err := h.tt.Click("Telegram"); err != nil {
		t.Fatal(err)
	}
	h.settle(300 * time.Millisecond)
	if b.input != "" || b.workspace != "" {
		t.Errorf("binding inputs kept: %q %q", b.input, b.workspace)
	}
	if st.wsAsked != true {
		t.Errorf("workspaces not refetched")
	}

	// People: a remount loads again and drops the search.
	h.tab("people")
	ps := pageState[peopleState](&a.sw, "people")
	h.until("people", func() bool { return ps.loaded })
	ps.search = "w7-filter"
	h.tab("general")
	h.tab("people")
	ps2 := pageState[peopleState](&a.sw, "people")
	if ps2 == ps || ps2.search != "" {
		t.Errorf("people page state survived re-entry")
	}
	h.until("people reload", func() bool { return ps2.loaded })
}

// TestE2EW7Pickers: the tool model selector resets its highlight on a
// search change and reveals the highlighted row; group headers and the
// trigger carry provider logos; the embedding combobox ranks with cmdk.
func TestE2EW7Pickers(t *testing.T) {
	h := w7Start(t, false)
	a := h.a
	h.tab("general")
	pk := a.a2PickSt()
	h.until("tool picker", func() bool { return pk.loaded })
	var models []api.Model
	add := func(pid, pname, ptype, icon string, ids ...string) {
		for _, id := range ids {
			models = append(models, api.Model{ProviderID: pid, ProviderName: pname, ProviderType: ptype, ProviderIcon: icon, ID: id})
		}
	}
	add("w7-anth", "Anthropic", "anthropic", "", "claude-haiku", "claude-opus", "claude-sonnet")
	add("w7-oai", "OpenAI", "openai", "", "gpt-a", "gpt-b", "gpt-c", "gpt-d", "gpt-e", "gpt-f", "gpt-g", "gpt-h", "gpt-i", "gpt-j")
	add("w7-cust", "My Gateway", "custom", "deepseek", "ds-chat", "ds-reasoner")
	pk.ready, pk.models = true, models
	a.sw.set("toolModel.model", "w7-anth:claude-opus")
	h.settle(300 * time.Millisecond)

	st := &a.sw.toolPick
	st.open, st.search, st.hi, st.focused = true, "", 0, false
	h.settle(500 * time.Millisecond)
	for i := 0; i < 12; i++ {
		h.tt.Key(0, ui.KeyDown)
		h.step()
	}
	h.settle(300 * time.Millisecond)
	if st.hi != 12 {
		t.Errorf("hi after 12 downs = %d", st.hi)
	}
	h.theme("light")
	shot(t, h.tt, "w7-toolpick-scrolled-light")
	// Row 12 (0-based selectable) is gpt-j behind "Use default"? It must be on screen.
	label := "gpt-i"
	if r, ok := h.tt.Find(label); !ok || r.Y > 740 {
		t.Errorf("highlighted %s not revealed: %+v %v", label, r, ok)
	}
	h.tt.Type("ds")
	h.settle(300 * time.Millisecond)
	if st.hi != 0 {
		t.Errorf("hi after a search change = %d, want 0", st.hi)
	}
	h.theme("dark")
	shot(t, h.tt, "w7-toolpick-search-dark")
	// The highlight fills its 36pt row (React's `flex h-full`), not just
	// the text line: 4pt below the row's top, the highlighted ds-chat is
	// tinted where the plain ds-reasoner shows the panel.
	if hr, ok := h.tt.Find("ds-chat"); !ok || hr.H < 30 {
		t.Errorf("ds-chat row box = %+v %v, want the 36pt row", hr, ok)
	} else if pr, ok := h.tt.Find("ds-reasoner"); ok {
		img := h.tt.Image()
		sc := float32(img.Bounds().Dx()) / 980 // the tester's width in DIPs
		x := int((hr.X + hr.W/2) * sc)
		if c0, c1 := img.RGBAAt(x, int((hr.Y+4)*sc)), img.RGBAAt(x, int((pr.Y+4)*sc)); c0 == c1 {
			t.Errorf("highlight does not reach the row's top: %v at both rows", c0)
		}
	}
	st.open = false
	h.theme("light")
	h.settle(300 * time.Millisecond)

	// Embedding: cmdk filter + sort.
	h.tab("memory")
	ms := pageState[memState](&a.sw, "memory")
	e := &ms.embed
	h.until("embedding mount", func() bool { return !e.provLoading && !e.modelsLoading })
	e.providers = []api.MemoryProvider{
		{ID: "w7-oa", Name: "OpenAI", Type: "openai", APIKey: "k", Enabled: true},
		{ID: "w7-gg", Name: "Google", Type: "google", APIKey: "k", Enabled: true},
	}
	e.provModels, e.local = map[string][]api.MemoryProviderModel{}, nil
	opts := e.options()
	first := func(search string) (string, string) {
		e.search = search
		rows, sel, _ := a.w7EmbedRows(e, opts, "w7-oa:text-embedding-3-small", "w7-oa:text-embedding-3-small", nil)
		if len(sel) == 0 {
			return "", ""
		}
		head := ""
		for _, r := range rows {
			if r.header != "" {
				head = r.header
				break
			}
		}
		r := rows[sel[0]]
		if r.clear {
			return head, "__clear__"
		}
		return head, r.opt.modelID
	}
	if g, m := first("004"); g != "Google" || m != "text-embedding-004" {
		t.Errorf(`"004" → group %q first %q, want Google / text-embedding-004`, g, m)
	}
	if _, m := first("emb3l"); m != "text-embedding-3-large" {
		t.Errorf(`fuzzy "emb3l" → %q, want text-embedding-3-large`, m)
	}
	if _, m := first("zzzz"); m != "" {
		t.Errorf(`"zzzz" matched %q`, m)
	}
	e.search = ""
	for i := 0; i < 12; i++ {
		r, ok := h.tt.Find("Embedding model")
		if ok && r.Y < 140 && r.Y > 60 {
			break
		}
		dy := float32(250)
		if ok {
			dy = r.Y - 100
		}
		h.tt.Scroll(600, 400, 0, dy)
		h.settle(150 * time.Millisecond)
	}
	if r, ok := h.tt.Find("Embedding model"); !ok || r.Y > 200 {
		t.Logf("embedding card not scrolled to: %+v %v", r, ok)
	}
	e.open, e.focused = true, false
	h.settle(400 * time.Millisecond)
	h.tt.Type("004")
	h.settle(400 * time.Millisecond)
	shot(t, h.tt, "w7-embed-search-light")
	h.theme("dark")
	shot(t, h.tt, "w7-embed-search-dark")
	h.theme("light")
	e.open = false
	h.settle(300 * time.Millisecond)
}

// TestE2EW7Small: icon picker texts, settings normalisation, the busy
// E2E switch.
func TestE2EW7Small(t *testing.T) {
	h := w7Start(t, false)
	if got := w7IconTitle("", "Default icon"); got != "Default icon" {
		t.Errorf("empty icon title %q", got)
	}
	if got := w7IconTitle("w7-unknown-brand", "Default icon"); got != "w7-unknown-brand" {
		t.Errorf("unknown icon id title %q", got)
	}
	if len(provBrandList) > 0 {
		m := provBrandList[0]
		if got := w7IconTitle(m.id, m.title); got != m.title {
			t.Errorf("known icon title %q", got)
		}
	}
	for in, want := range map[any]float64{"small": 12, "medium": 14, "large": 16, "huge": 13, 40.0: 32, 9.0: 10, 15.0: 15, true: 13} {
		tree := map[string]any{"ui": map[string]any{"fontSize": in}}
		w7NormalizeTree(tree)
		if got := tree["ui"].(map[string]any)["fontSize"]; got != want {
			t.Errorf("fontSize %v → %v, want %v", in, got, want)
		}
	}
	for in, want := range map[any]string{"bubbly": "classic", "retro": "retro", nil: "classic", "off": "off"} {
		tree := map[string]any{"chat": map[string]any{"soundEffects": map[string]any{"synthPreset": in}}}
		w7NormalizeTree(tree)
		if got := tree["chat"].(map[string]any)["soundEffects"].(map[string]any)["synthPreset"]; got != want {
			t.Errorf("synthPreset %v → %v, want %v", in, got, want)
		}
	}

	// The Chat page shows Classic for a legacy preset once loaded.
	a := h.a
	a.settingsTree["chat"] = map[string]any{"soundEffects": map[string]any{"enabled": true, "synthPreset": "bubbly"}}
	w7NormalizeTree(a.settingsTree)
	a.sw.local = nil
	h.tab("chat")
	if got := a.sw.str("chat.soundEffects.synthPreset"); got != "classic" {
		t.Errorf("chat page preset %q", got)
	}

	// UI page with a legacy font size.
	a.settingsTree["ui"] = map[string]any{"fontSize": "large"}
	w7NormalizeTree(a.settingsTree)
	a.sw.local = nil
	h.tab("ui")
	if got := a.sw.num("ui.fontSize"); got != 16 {
		t.Errorf("ui page fontSize %v", got)
	}

	// Provider icon picker trigger with an unknown stored icon.
	h.tab("providers")
	shot(t, h.tt, "w7-providers-light")

	// Mobile relay: the switch helper ignores clicks while busy.
	clicks := 0
	view := func(c *ui.Context) {
		p := a.palette(c)
		ui.Row(c).Gap(10).Padding(20).Background(p.Background).Children(func() {
			if w7DisabledSwitch(c.Key("w7-sw-busy"), p, "busy", true, true) {
				clicks++
			}
			if w7DisabledSwitch(c.Key("w7-sw-idle"), p, "idle", true, false) {
				clicks += 10
			}
		})
	}
	st := ui.NewTester(view, 200, 80)
	st.Frame()
	if err := st.Click("busy"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if clicks != 0 {
		t.Errorf("busy switch toggled")
	}
	if err := st.Click("idle"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if clicks != 10 {
		t.Errorf("idle switch clicks = %d", clicks)
	}
	st.Advance(300 * time.Millisecond)
	st.Frame()
	shot(t, st, "w7-switch-busy-light")
}

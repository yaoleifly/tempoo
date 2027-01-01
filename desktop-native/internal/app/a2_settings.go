package app

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// a2: feature-parity pass over the Settings window (origin
// src/pages/SettingsWindow.tsx and components/settings/*).
//
// The Electron window keys the active section by tab
// (`<div key={activeTab}>`), so every visit to a section remounts it: its
// local UI state starts over and its SWR data revalidates. Native page
// state (pageState) lives as long as the window, so a section that was
// visited before is "re-entered" here instead: a2Enter[tab] resets its
// UI fields and refetches. The first visit needs nothing (the page loads
// on its own).

type a2State struct {
	entered string // the tab the last frame drew
	focused bool   // the Settings window had the focus last frame
	// pendingPluginCategory is window.__almaPendingPluginCategory: a
	// one-shot filter the Providers page leaves for the Plugins page.
	pendingPluginCategory string
}

// a2Enter holds each section's re-entry hook, by tab id.
var a2Enter = map[string]func(a *App){}

// a2Leave holds each section's unmount hook, by tab id: run when the
// window goes to another section, or closes (a2LeaveWindow).
var a2Leave = map[string]func(a *App){}

// a2LeaveWindow runs the shown section's a2Leave as the window closes.
func (a *App) a2LeaveWindow() {
	st, ok := a.sw.pages["a2"].(*a2State)
	if !ok || st.entered == "" {
		return
	}
	if fn := a2Leave[st.entered]; fn != nil {
		fn(a)
	}
	st.entered = ""
}

func (a *App) a2St() *a2State { return pageState[a2State](&a.sw, "a2") }

// a2PageEnter runs from settingsTabContent each frame: until the settings
// load it draws SettingsWindow's loading state instead of the section
// (true); then it fires the section's re-entry hook when the tab changed
// and takes the tab's #anchor.
func (a *App) a2PageEnter(c *ui.Context, p *theme.Palette, tab string) bool {
	if a.swTree() == nil {
		a.a2SettingsUnavailable(c, p)
		return true
	}
	st := a.a2St()
	if st.entered != tab {
		if fn := a2Leave[st.entered]; st.entered != "" && fn != nil {
			fn(a)
		}
		if st.entered == "" {
			a.sbFetchPluginUpdates() // usePluginUpdates mounts with the window
		}
		st.entered = tab
		if fn := a2Enter[tab]; fn != nil {
			fn(a)
		}
	}
	a.a2TakeAnchor(c, tab)
	a.a2FocusRevalidate(st, tab)
	return false
}

// a2FocusRevalidate is SWR's revalidateOnFocus for the sections that keep
// it on (usePrompts): the window coming back to the front refetches.
func (a *App) a2FocusRevalidate(st *a2State, tab string) {
	if a.sw.win == nil {
		return
	}
	f := a.sw.win.IsFocused()
	if f && !st.focused && tab == "prompts" && a.a2Visited("prompts") {
		if ps := pageState[promptsState](&a.sw, "prompts"); ps.loaded {
			a.promptsLoad(ps)
		}
	}
	st.focused = f
}

// a2SettingsUnavailable draws either the Settings loading spinner or a
// recoverable error state with a Retry button whenever the settings tree has
// not loaded yet.
func (a *App) a2SettingsUnavailable(c *ui.Context, p *theme.Palette) {
	if a.client == nil {
		if a.backendErr != "" {
			a.a2SettingsLoadError(c, p, a.backendErr)
			return
		}
		if a.swClientOnly() && !a.settingsLoading { // no row: no backend will bring one
			a.a2SettingsLoadError(c, p, gd1NoRowText())
			return
		}
		a2Loading(c, p)
		return
	}
	if a.settingsLoading || a.settingsLoadActive() {
		a2Loading(c, p)
		return
	}
	if a.settingsLoadErr == "" {
		a.ensureSettingsLoaded(false)
		a2Loading(c, p)
		return
	}
	a.a2SettingsLoadError(c, p, a.settingsLoadErr)
}

// a2Loading is the h-8 w-8 border-b-2 border-primary spinner over
// settings.loadingSettings, centred in the content area.
func a2Loading(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).MinHeight(260).Justify(ui.Center).AlignItems(ui.Center).Gap(13).Children(func() {
		ic := ui.Icon(c, siLoaderCircle).Size(26, 26).TextColor(p.Primary)
		g4Spin(ic, ic)
		ui.Text(c, i18n.T("settings.loadingSettings", "Loading settings…")).FontSize(textBody).TextColor(p.MutedForeground)
	})
}

// a2SettingsLoadError is the recoverable fallback shown when Settings loading
// fails after bounded retries (or when the backend failed to start).
func (a *App) a2SettingsLoadError(c *ui.Context, p *theme.Palette, detail string) {
	ui.Column(c.Key("settings-load-error")).Grow(1).MinHeight(260).Justify(ui.Center).AlignItems(ui.Center).Gap(10).Padding(24).Children(func() {
		ui.Icon(c, a1iCircleAlert).Size(24, 24).TextColor(p.Destructive)
		ui.Text(c, i18n.T("settings.loadFailed", "Failed to load settings")).
			FontSize(textBody).FontWeight(600).TextColor(p.Foreground).TextAlign(ui.Center)
		if detail != "" {
			ui.Text(c, detail).Selectable().FontSize(textXs).LineHeight(lhXs).Font(theme.FontMono).
				TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(460)
		}
		ui.Row(c.Key("settings-load-actions")).Margin(6, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			if sButton(c.Key("settings-load-retry"), p, btnOutline, i18n.T("settings.retryLoad", "Retry"), false).Shrink(0).Clicked() {
				if a.client == nil && a.backendErr != "" {
					mygo.App.Relaunch()
				} else if a.swClientOnly() {
					a.gd1Reload() // gd1_client_settings.go
				} else {
					a.ensureSettingsLoaded(true)
				}
			}
		})
	})
}

// a2Visited reports whether a section's page state exists already.
func (a *App) a2Visited(key string) bool {
	_, ok := a.sw.pages[key]
	return ok
}

// a2GoTab switches the Settings window to tab, as the settings:navigate
// event does.
func (a *App) a2GoTab(tab string) {
	a.sw.tab, a.settingsTab = tab, tab
}

// a2Spinner is the centred Loader2 animate-spin of a loading section.
func a2Spinner(c *ui.Context, p *theme.Palette, size, padY float32) {
	ui.Row(c).Justify(ui.Center).AlignItems(ui.Center).Padding(padY, 0).Children(func() {
		ic := ui.Icon(c, siLoaderCircle).Size(size, size).TextColor(p.MutedForeground)
		g4Spin(ic, ic)
	})
}

// a2NavBadge is the Plugins nav item's update count
// (usePluginUpdates().length; the known-updates list the sidebar badge
// follows too).
func (a *App) a2NavBadge(c *ui.Context, p *theme.Palette, tab string) {
	n := a.sb.proj.pluginN
	if tab != "plugins" || n <= 0 {
		return
	}
	ui.Row(c).Height(13).MinWidth(13).Padding(0, 3.25).Radius(6.5).Background(p.Primary.Alpha(0.15)).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, strconv.Itoa(n)).FontSize(10).FontWeight(600).LineHeight(1).TextColor(p.Primary)
	})
}

// ---- MCP ----

// a2MCResourceUpdated re-reads the open resource when the server says it
// changed (useMCPResourceContent's mutate, keeping the old content).
func (a *App) a2MCResourceUpdated(st *mcState, server, uri string) {
	if !st.res.open || st.resSel == "" {
		return
	}
	for _, r := range st.resources {
		if r.ID != st.resSel || r.ServerName != server || r.URI != uri {
			continue
		}
		id := r.ID
		client, ctx := a.client, a.ctx
		go func() {
			c, err := client.MCReadResource(ctx, server, uri)
			a.update(func() {
				if st.resSel == id && err == nil {
					st.resContent, st.resErr = &c, ""
				}
			})
		}()
		return
	}
}

func init() {
	a2Enter["mcp"] = func(a *App) {
		if !a.a2Visited("mcp") {
			return
		}
		st := pageState[mcState](&a.sw, "mcp")
		st.search, st.category = "", ""
		st.inst.open, st.add.open, st.edit.open, st.del.open, st.res.open = false, false, false, false, false
		// useMCPOAuth's SWR refetches on mount: drop the cached badges.
		for k := range brOaMCBadges {
			if k.st == st {
				delete(brOaMCBadges, k)
			}
		}
		if a.client != nil {
			a.mcLoadServers(st)
			a.mcLoadMarket(st)
			a.mcLoadResources(st)
		}
	}
	// Team: useTeamPolicy / channels / people and the default-model list
	// revalidate on mount; the forms start over.
	a2Enter["team"] = func(a *App) {
		a.n1.team.asked = false
		if !a.a2Visited("team") {
			return
		}
		st := pageState[teamState](&a.sw, "team")
		if !st.policyBusy {
			st.policyLoaded = false
		}
		if !st.channelsBusy {
			st.channelsSet = false
		}
		if !st.peopleBusy {
			st.peopleLoaded = false
		}
		st.port, st.teamName, st.link, st.hostName, st.hostEmail = "", "", "", nil, nil
		st.nameDraft, st.emailDraft, st.teamDraft = sDraft{}, sDraft{}, sDraft{}
		st.invite, st.inviteName, st.details, st.copied, st.channelName, st.err = nil, "", false, "", "", ""
	}
	// Agents: the model list follows the providers.
	a2Enter["agents"] = func(a *App) {
		if a.a2Visited("agents") {
			pageState[agState](&a.sw, "agents").modelsAsked = false
		}
	}
	// About: showRestartDialog is component state, closed on a remount.
	a2Enter["about"] = func(a *App) {
		if a.a2Visited("about") {
			pageState[aboutPage](&a.sw, "about").restartOpen = false
		}
	}
	a2Enter["plugins"] = func(a *App) {
		if !a.a2Visited("plugins") {
			return
		}
		st := pageState[plState](&a.sw, "plugins")
		st.tab, st.category, st.search, st.expanded, st.mkInstErr = "installed", "all", "", "", ""
		st.inst.open, st.del.open, st.cfg.open = false, false, false
		if a.client != nil && st.loaded {
			// SWR revalidates plugins, the registry and the updates.
			a.plReloadList(st, nil)
			a.plLoadMarket(st)
			st.updatesAsked = false
		}
	}
}

// ---- TTS ----

// a2TTSSet is ReadAloudSettings' update: the whole tts object, its
// defaults merged under what is stored.
func a2TTSSet(s *settingsWindow, key string, v bool) {
	tts := map[string]any{"provider": "elevenlabs", "apiKey": "", "voiceId": ""}
	if cur, ok := s.get("tts").(map[string]any); ok {
		for k, x := range cur {
			tts[k] = x
		}
	}
	tts[key] = v
	s.set("tts", tts)
}

// a2Reconnect runs a stream until ctx ends, starting it again 3s after
// each drop, as an EventSource does.
func a2Reconnect(ctx context.Context, run func()) {
	for ctx.Err() == nil {
		run()
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

// SETTINGS_SEARCH_KEYWORDS keys a dozen sections by ids that are not
// their tab ids, so their keywords never match (a bug in the Electron
// build too). The keywords are copied under the tab ids here.
func init() {
	for from, to := range map[string]string{
		"projects": "workspace", "image-generation": "imageGen", "token-savings": "rtkSavings",
		"activity-recorder": "activity", "mcp-servers": "mcp", "speech": "whisper",
		"web-search": "websearch", "chrome-relay": "chromeRelay",
		"remote-access": "mobileRelay", "user-interface": "ui", "color-scheme": "themeConfig",
	} {
		if kw, ok := settingsSearchKeywords[from]; ok {
			if _, has := settingsSearchKeywords[to]; !has {
				settingsSearchKeywords[to] = kw
			}
		}
	}
}

// applyDefaultsAndNormalize's true defaults the General page reads with
// `!== false` (or merges in): a profile that never stored them shows on.
func init() {
	for _, k := range []string{"general.quickChatInjectScreenContext", "general.analyticsEnabled"} {
		if _, ok := settingsDefaults[k]; !ok {
			settingsDefaults[k] = true
		}
	}
	// Auto-approve is off unless stored as true: that is how the server
	// decides (toolapproval.AutoApproveOn). Shown on here, it promised what
	// nobody did, and every command still asked (#301; X: @T_t__biu).
	settingsDefaults["security.autoApproveToolRequests"] = false
	settingsDefaults[cmpPermDefaultPath] = "ask"
}

// a2AdoptConfig is CrystalCard / ThreadBriefCard's mutate() after a save:
// the draft becomes the config the server normalized (its PUT answers
// {config}), once no later save is in flight.
func a2AdoptConfig(cd *dataSCfgCard, r *api.ConfigDoc, err error) {
	if err != nil || r == nil || r.Config == nil || cd.saving > 0 || cd.doc == nil {
		return
	}
	cd.doc.Config = r.Config
}

// a2SaveFailed is handleSave's catch: alert(saveFailed + ': ' + message)
// over the Settings window; with no Settings window open (the embedded
// page) it stays the main window's toast.
func (a *App) a2SaveFailed(err error) {
	msg := i18n.T("settings.saveFailed", "Failed to save settings") + ": " + err.Error()
	if a.sw.win == nil || a2NoAlert {
		a.showToast(msg)
		return
	}
	a.dataSAlertBox(mygo.MessageError, msg)
}

// a2NoAlert keeps e2e runs off the modal message box.
var a2NoAlert bool

// a2PutTheme is ThemeContext.setTheme: updateSettings({general:
// {...settings.general, theme}}) right away, beside the window's draft.
// The saved tree takes the theme too, so the next echo keeps it.
func (a *App) a2PutTheme(value string) {
	tree := a.localTree()
	if tree == nil {
		return
	}
	g := map[string]any{}
	if cur, ok := tree["general"].(map[string]any); ok {
		for k, v := range cur {
			g[k] = v
		}
	}
	g["theme"] = value
	write := a.settingsWrite(map[string]any{"general": g})
	if write == nil {
		return
	}
	a.localTreeSet("general", g)
	if s := &a.sw; s.saved != nil { // written here, so autosave leaves it
		sg, _ := s.saved["general"].(map[string]any)
		if sg == nil {
			sg = map[string]any{}
			s.saved["general"] = sg
		}
		sg["theme"] = value
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showToast(err.Error()) })
		}
	}()
}

// a2ACPAuthOrder is ACP_AUTH_METHODS' key order.
var a2ACPAuthOrder = []string{"claude-code-acp", "agy-acp", "gemini", "codex-acp"}

// a2ACPAuthMethods is getACPAuthMethods; a custom ACP provider whose
// command is not recognized gets every method, first of each id.
func a2ACPAuthMethods(cmd string, custom bool) []provACPAuth {
	if m := provACPAuthMethods[cmd]; len(m) > 0 || !custom {
		return m
	}
	var out []provACPAuth
	seen := map[string]bool{}
	for _, k := range a2ACPAuthOrder {
		for _, m := range provACPAuthMethods[k] {
			if !seen[m.id] {
				seen[m.id] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// a2ExtractModelID is NewProvidersSettings' extractModelId: a string, a
// number, or an object's id, name or first string field.
func a2ExtractModelID(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case map[string]any:
		if s, ok := x["id"].(string); ok {
			return s
		}
		if s, ok := x["name"].(string); ok {
			return s
		}
		// Object.keys order is lost in a Go map: the smallest key goes first.
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s, ok := x[k].(string); ok {
				return s
			}
		}
	}
	return ""
}

// a2ModelIDName is one fetched `data` entry normalized to {id, name}.
func a2ModelIDName(item any) (string, string) {
	id := a2ExtractModelID(item)
	var raw any
	if m, ok := item.(map[string]any); ok {
		raw = m["name"]
	}
	if name := a2ExtractModelID(raw); name != "" {
		return id, name
	}
	return id, id
}

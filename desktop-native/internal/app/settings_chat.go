package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ChatSettings.tsx: Responses, Tools, Ask about selected text, Sound
// Effects and Context groups, with the parameters under Advanced.

func init() {
	settingsPages["chat"] = (*App).settingsChat
	// settingsApiService.ts's defaults for what a fresh profile lacks.
	for k, v := range map[string]any{
		"chat.maxTurnMinutes":                 0.0,
		"chat.maxTurnCostUsd":                 0.0,
		"chat.acpIdleTimeoutMinutes":          10.0,
		"chat.acpMaxIdleSessions":             4.0,
		"chat.codexEphemeralChats":            false,
		"chat.codexEphemeralScheduled":        false,
		"chat.streamResponse":                 true,
		"chat.showTokenUsage":                 true,
		"chat.enableMarkdown":                 true,
		"chat.singleDollarTextMath":           false,
		"chat.infographicEnabled":             true,
		"chat.companionEnabled":               true,
		"chat.autoCollapseReasoning":          false,
		"chat.defaultToolSelection":           "auto",
		"chat.defaultSkillSelection":          "auto",
		"chat.listUnpickedSkills":             true,
		"chat.autoSelectWaitSeconds":          2.0,
		"chat.soundEffects.enabled":           false,
		"chat.soundEffects.volume":            1.0,
		"chat.soundEffects.synthPreset":       "classic",
		"chat.autoCompact.enabled":            true,
		"chat.autoCompact.threshold":          80.0,
		"chat.autoCompact.keepRecentMessages": 4.0,
		"chat.autoSuggestions.enabled":        true,
		"chat.showNewChatSuggestions":         false,
		"chat.incognitoByDefault":             false,
		"chat.followUpBehavior":               "queue",
		"chat.agentFollowUpBehavior":          "agent",
		"tools.hashlineEdit":                  false,
	} {
		if _, ok := settingsDefaults[k]; !ok {
			settingsDefaults[k] = v
		}
	}
}

const (
	chatMaxSelectionActions = 3
	chatMaxActionLabel      = 24
	chatMaxActionPrompt     = 500
	chatCompactDefault      = "__conversation__"
)

// chatState is the Chat section's own state.
type chatState struct {
	labels, prompts []string // the selection-action inputs' text
}

// chatNum is safeNum: a finite number at path, or fallback.
func chatNum(s *settingsWindow, path string, fallback float64) float64 {
	switch v := s.get(path).(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v
		}
	case int:
		return float64(v)
	}
	return fallback
}

// chatSetIn is the TSX's { ...settings.chat.<obj>, [key]: v }: it writes
// the whole object at path, its missing fields from the defaults.
func chatSetIn(s *settingsWindow, path string, fields []string, key string, v any) {
	obj := map[string]any{}
	if m, ok := s.get(path).(map[string]any); ok {
		for k, e := range m {
			obj[k] = e
		}
	}
	for _, f := range fields {
		if _, ok := obj[f]; !ok {
			if d, ok := settingsDefaults[path+"."+f]; ok {
				obj[f] = d
			}
		}
	}
	obj[key] = v
	s.set(path, obj)
}

var (
	chatSoundFields   = []string{"enabled", "volume", "synthPreset"}
	chatCompactFields = []string{"enabled", "threshold", "keepRecentMessages"}
)

// chatAdvancedAnchors are the rows inside Chat's Advanced fold.
var chatAdvancedAnchors = map[string]bool{
	"settings-chat-agent-follow-up":           true,
	"settings-chat-max-turn-minutes":          true,
	"settings-chat-max-turn-cost":             true,
	"settings-chat-acp-idle-timeout":          true,
	"settings-chat-acp-max-idle":              true,
	"settings-chat-codex-ephemeral-chats":     true,
	"settings-chat-codex-ephemeral-scheduled": true,
	"settings-chat-image-offload":             true,
	"settings-chat-fallback-models":           true, // settings_fallback.go
	"settings-chat-single-dollar":             true,
	"settings-chat-infographic":               true,
	"settings-chat-companion":                 true,
	"settings-chat-browser-pip":               true,
	"settings-chat-browser-pip-top":           true,
	"settings-chat-hashline-edit":             true,
	"settings-chat-unpicked-skills":           true,
	"settings-chat-pick-wait":                 true,
	"settings-chat-live-model":                true, // lt_settings.go
}

// ChatSettings.tsx as grouped rows (after T3Code's settings): Responses,
// Tools, Ask about selected text, Sound Effects and Context, and the
// model parameters and rarely changed switches under Advanced.
func (a *App) settingsChat(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	sgStack(c, func() {
		a.chatNewChats(c, p) // settings_newchat.go
		sGroup(c.Key("responses"), p, T("settings.groups.responses", "Responses"), func() {
			chatSwitch(c, p, s, "settings-chat-streaming", "chat.streamResponse", T("settings.enableStreamingResponse", "Enable streaming response"), "", false, nil)
			chatSwitch(c, p, s, "settings-chat-markdown", "chat.enableMarkdown", T("settings.enableMarkdownRendering", "Enable Markdown rendering"), "", false, nil)
			chatSwitch(c, p, s, "settings-chat-token-usage", "chat.showTokenUsage", T("settings.chat.showTokenUsage", "Show token usage"), "", false, nil)
			chatToolCallsRow(c, p, s)
			chatSwitch(c, p, s, "settings-chat-collapse-reasoning", "chat.autoCollapseReasoning",
				T("settings.chat.autoCollapseReasoning", "Fold thinking"), "", false, nil)
			chatSwitch(c, p, s, "settings-chat-suggestions", "chat.autoSuggestions.enabled",
				T("settings.chat.autoSuggestions.enable", "Enable quick reply suggestions"), "", false, func(v bool) {
					chatSetIn(s, "chat.autoSuggestions", []string{"enabled"}, "enabled", v)
				})
			chatSwitch(c, p, s, "settings-chat-new-chat-suggestions", "chat.showNewChatSuggestions",
				T("settings.chat.showNewChatSuggestions", "Show suggested prompts on new chats"), "", false, nil)
			chatSwitch(c, p, s, "settings-chat-incognito-default", "chat.incognitoByDefault",
				T("settings.chat.incognitoByDefault", "Start new chats in incognito"), "", false, nil)
			chatSwitch(c, p, s, "settings-chat-open-links", "chat.openLinksInApp", T("settings.chat.openLinksInApp", "Open links in the built-in browser"),
				T("settings.chatShort.openLinks", "Cmd/Ctrl+click still opens the system browser"), false, nil)
			// copy_on_select.go
			chatSwitch(c, p, s, "settings-chat-copy-on-select", "chat.copyOnSelect", T("settings.chat.copyOnSelect", "Copy text as you select it"),
				T("settings.chatShort.copyOnSelect", "In chats and terminals, letting go of the mouse copies the selection"), false, nil)
			chatSwitch(c, p, s, "settings-chat-click-code", "chat.clickCodeToCopy", T("settings.chat.clickCodeToCopy", "Click inline code to copy it"),
				T("settings.chatShort.clickCodeToCopy", "Cmd/Ctrl+click opens the file or link instead"), false, nil)
			chatSelectRow(c, p, s, "chat.followUpBehavior", "settings.chat.followUpBehavior", "queue", "steer")
		})
		a.chatLiveTranslate(c.Key("live-translate"), p) // lt_settings.go
		sGroup(c.Key("tools"), p, T("settings.groups.tools", "Tools"), func() {
			chatSelectRow(c, p, s, "chat.defaultToolSelection", "settings.chat.defaultToolSelection")
			chatSelectRow(c, p, s, "chat.defaultSkillSelection", "settings.chat.defaultSkillSelection")
			a.chatSkillModel(c, p)
		})
		a.chatSelectionActions(c.Key("selection"), p)
		a.chatSound(c.Key("sound"), p)
		sGroup(c.Key("context"), p, T("settings.groups.context", "Context"), func() {
			a.chatAutoCompact(c, p)
			a.ux25AutoSettleRow(c, p) // ux25_autosettle.go
			a.autoArchiveRow(c, p)    // ux_autoarchive.go
		})
		sAdvanced(c, p, "chat", chatAdvancedAnchors, func() { a.chatAdvanced(c, p) })
	})
}

// chatToolCallsRow is whether tool calls start folded, in Alma's chats and
// the agents' alike, beside the same choice for thinking: they were on two
// pages, and neither was found (X: @elespitter).
func chatToolCallsRow(c *ui.Context, p *theme.Palette, s *settingsWindow) {
	const anchor, path = "settings-chat-tool-calls", "ui.toolCardDefaultExpand"
	T := i18n.T
	cur := s.str(path)
	if cur == "" {
		cur = "auto"
	}
	a2Mark(c, p, anchor, sRowOf(c.Key(anchor), p, sRowSpec{title: T("settings.ui.toolCardDefaultExpand", "Tool calls"), reset: s.resetFor(path), control: func() {
		if v, ok := sSegmented(c, p, path, cur, []selOpt{
			{"auto", T("settings.ui.toolCardExpandAuto", "Auto")},
			{"always", T("settings.ui.toolCardExpandAlways", "Expanded")},
			{"never", T("settings.ui.toolCardExpandNever", "Folded")},
		}); ok {
			s.set(path, v)
		}
	}}))
}

// chatSwitch is a switch row bound to path; set, when given, writes the
// value (a nested object written whole); dim is opacity-50 and disabled.
func chatSwitch(c *ui.Context, p *theme.Palette, s *settingsWindow, anchor, path, title, desc string, dim bool, set func(bool)) {
	if set == nil {
		s.toggleRow(c, p, anchor, path, title, desc, dim)
		return
	}
	var reset func()
	if !dim {
		reset = s.resetFor(path)
	}
	a2Mark(c, p, anchor, sRowOf(c.Key(path), p, sRowSpec{title: title, desc: desc, reset: reset, control: func() {
		on := s.on(path)
		box := ui.Box(c)
		if dim {
			box.Opacity(0.5)
		}
		box.Children(func() {
			if sSwitch(c, p, title, on) && !dim {
				set(!on)
			}
		})
	}}))
}

// chatSelectRow is Default Tool / Skill Selection as a row: auto / all /
// none (or vals, the first the default) in a select, the chosen one's
// hint, when it has one, under the title.
func chatSelectRow(c *ui.Context, p *theme.Palette, s *settingsWindow, path, key string, vals ...string) {
	T := i18n.T
	if len(vals) == 0 {
		vals = []string{"auto", "all", "none"}
	}
	cur := s.str(path)
	if cur == "" {
		cur = vals[0]
	}
	var opts []selOpt
	for _, v := range vals {
		opts = append(opts, selOpt{v, T(key+"."+v, v)})
	}
	desc := ""
	if i18n.Has(key + "." + cur + "Desc") {
		desc = T(key+"."+cur+"Desc", "")
	}
	id := a2ChatRadioID[path] // a2_anchor.go
	a2Mark(c, p, id, sRowOf(c.Key(path), p, sRowSpec{
		title: T(key+".title", ""), desc: desc, reset: s.resetFor(path),
		control: func() {
			if v, ok := s.rowSelect(c, p, id, cur, opts); ok {
				s.set(path, v)
			}
		}}))
}

// chatSliderRow is sSliderRow for a setting with an anchor and a reset.
func chatSliderRow(c *ui.Context, p *theme.Palette, anchor, title string, v, lo, hi, step float64, show func(float64) string, reset func(), set func(float64)) {
	a2Mark(c, p, anchor, sRowOf(c.Key(anchor), p, sRowSpec{title: title, reset: reset, control: func() {
		if nv, ok := sSlider(c, p, title, v, lo, hi, step, show); ok {
			set(nv)
		}
	}}))
}

// chatNumRow is a whole number at path as a row, unset while there is none.
func chatNumRow(c *ui.Context, p *theme.Palette, s *settingsWindow, anchor, path, title, desc, unit string, unset float64, lo, hi int) {
	a2Mark(c, p, anchor, sRowOf(c.Key(anchor), p, sRowSpec{title: title, desc: desc, reset: s.resetFor(path), control: func() {
		var v int
		var ok bool
		sNumUnit(c, p, unit, float64(hi), func() (in ui.Element) {
			in, v, ok = g2NumberField(s, c, p, path, int(chatNum(s, path, unset)), lo, hi)
			return in.Label(title)
		})
		if ok {
			s.set(path, float64(v))
		}
	}}))
}

func (a *App) chatAdvanced(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	a.chatLiveTranslateAdvanced(c, p) // lt_settings.go
	a.chatFallbackModels(c, p)        // settings_fallback.go
	// Enter in a coding agent's chat while it works (hdcInterrupts).
	chatSelectRow(c, p, s, "chat.agentFollowUpBehavior", "settings.chat.agentFollowUpBehavior", "agent", "stop")
	// No Temperature or Max Tokens rows: no turn ever read chat.temperature
	// or chat.maxTokens (the output cap is worked out per model), so the
	// two rows changed nothing (Discord: Ian).
	// Run limits (server-go turns/runlimits.go, Discord: Lifesign): 0 = none.
	mins := T("settings.cron.minutes", "minutes")
	noLimit := T("settings.chat.runLimitDesc", "0 = no limit. The turn ends after its current step.")
	chatNumRow(c, p, s, "settings-chat-max-turn-minutes", "chat.maxTurnMinutes", T("settings.chat.maxTurnMinutes", "Turn time limit"), noLimit, mins, 0, 0, 1440)
	a2Mark(c, p, "settings-chat-max-turn-cost", sRowOf(c.Key("max-turn-cost"), p, sRowSpec{
		title: T("settings.chat.maxTurnCostUsd", "Turn cost limit"), desc: noLimit, reset: s.resetFor("chat.maxTurnCostUsd"),
		control: func() {
			var v float64
			var ok bool
			sNumUnit(c, p, "USD", 10000, func() (in ui.Element) {
				in, v, ok = g2DecimalField(s, c, p, "maxTurnCostUsd", chatNum(s, "chat.maxTurnCostUsd", 0), 0, 10000)
				return in
			})
			if ok {
				s.set("chat.maxTurnCostUsd", v)
			}
		}}))
	// ACP agents' idle reaper (server-go acpsession, Discord: zkliang).
	chatNumRow(c, p, s, "settings-chat-acp-idle-timeout", "chat.acpIdleTimeoutMinutes", T("settings.chat.acpIdleTimeoutMinutes", "ACP agent idle timeout"),
		T("settings.chat.acpIdleTimeoutDesc", ""), mins, 10, 1, 1440)
	chatNumRow(c, p, s, "settings-chat-acp-max-idle", "chat.acpMaxIdleSessions", T("settings.chat.acpMaxIdleSessions", "Idle ACP agents kept"), "", "", 4, 1, 32)
	// Codex (ACP) keeps the session in memory only (server-go codexEphemeral).
	chatSwitch(c, p, s, "settings-chat-codex-ephemeral-chats", "chat.codexEphemeralChats",
		T("settings.chat.codexEphemeralChats", "Temporary Codex sessions in chats"),
		T("settings.chat.codexEphemeralDesc", "Codex (ACP) saves nothing in ~/.codex/sessions; the chat stays in Alma. Needs codex-acp 2.17 or later"), false, nil)
	chatSwitch(c, p, s, "settings-chat-codex-ephemeral-scheduled", "chat.codexEphemeralScheduled",
		T("settings.chat.codexEphemeralScheduled", "Temporary Codex sessions in scheduled tasks"), "", false, nil)
	// imageOffload.ts: at this many images the oldest half go as paths; 0 never (Discord: flydreamu2).
	chatNumRow(c, p, s, "settings-chat-image-offload", "chat.imageOffloadAt", T("settings.chat.imageOffloadAt", "Images kept in a request"),
		T("settings.chat.imageOffloadDesc", ""), "", 16, 0, 500)
	// Both need Markdown rendering: dim while it is off.
	md := !s.on("chat.enableMarkdown")
	chatSwitch(c, p, s, "settings-chat-single-dollar", "chat.singleDollarTextMath",
		T("settings.chat.singleDollarTextMath", "Render single dollar sign math"), T("settings.chatShort.singleDollar", "Inline math like $x = y$"), md, nil)
	chatSwitch(c, p, s, "settings-chat-infographic", "chat.infographicEnabled",
		T("settings.chat.infographicEnabled", "Enable infographic visualization"), T("settings.chatShort.infographic", "Encourage the AI to draw visualizations"), md, nil)
	// Off: a plain assistant, no emotion/fatigue/selfie/personality-growth
	// prompts in chats (turn-prompt.ts companionOff, Discord: flydreamu2).
	chatSwitch(c, p, s, "settings-chat-companion", "chat.companionEnabled",
		T("settings.chat.companionEnabled", "Companion persona"), T("settings.chatShort.companion", "Emotions, fatigue, selfies and personality growth in chats"), false, nil)
	// Her card at the sidebar's top, on its own switch: Companion persona
	// off is a plain assistant, not necessarily no card (Discord: flydreamu2).
	// Never set, it follows Companion persona, as it did before (persCardOff).
	a2Mark(c, p, "settings-chat-alma-card", sRowOf(c.Key("chat.sidebarAlmaCard"), p, sRowSpec{
		title: T("settings.chat.sidebarAlmaCard", "Alma card at the top of the sidebar"),
		control: func() {
			on := sidebarAlmaCardOn(s.get("chat.sidebarAlmaCard"), s.get("chat.companionEnabled"))
			ui.Box(c).Children(func() {
				if sSwitch(c, p, T("settings.chat.sidebarAlmaCard", "Alma card at the top of the sidebar"), on) {
					s.set("chat.sidebarAlmaCard", !on)
				}
			})
		}}))
	// bp_pip_level.go: follows computerUsePipEnabled when unset, so turning
	// off Picture-in-picture disables browser auto-PiP consistently (Discord: cheng).
	a2Mark(c, p, "settings-chat-browser-pip", sRowOf(c.Key("chat.browserAutoPip"), p, sRowSpec{
		title: T("settings.chat.browserAutoPip", "Show a floating browser while the AI uses it"),
		desc:  T("settings.chat.browserAutoPipDesc", "Only while the browser panel is out of view"),
		reset: s.resetFor("chat.browserAutoPip"),
		control: func() {
			on := bpBrowserAutoPipOn(s.raw("chat.browserAutoPip"), s.raw("computerUsePipEnabled"))
			ui.Box(c).Children(func() {
				if sSwitch(c, p, T("settings.chat.browserAutoPip", "Show a floating browser while the AI uses it"), on) {
					s.set("chat.browserAutoPip", !on)
					if on {
						a.bpPipRetireBrowser()
					}
				}
			})
		}}))
	// bp_pip_level.go: off, the panel stays with the main window.
	chatSwitch(c, p, s, "settings-chat-browser-pip-top", "chat.browserPipAboveApps", T("settings.chat.browserPipAboveApps", "Keep picture-in-picture above other apps"),
		"", false, nil)
	// Off: auto skill selection lists only its picks, not the other skills' names.
	chatSwitch(c, p, s, "settings-chat-unpicked-skills", "chat.listUnpickedSkills", T("settings.chat.listUnpickedSkills.title", "List unpicked skills by name"),
		T("settings.chat.listUnpickedSkills.desc", "Lets the AI load a skill auto selection missed"), s.str("chat.defaultSkillSelection") != "auto", nil)
	chatPickWait(c, p, s)
	chatSwitch(c, p, s, "settings-chat-hashline-edit", "tools.hashlineEdit", T("settings.chat.hashlineEditLabel", "Hashline edit mode (experimental)"),
		T("settings.chatShort.hashline", "Edits reference LINE#HASH tags instead of exact text"), false, nil)
}

// chatPickWait is how long a reply waits for the automatic tool and skill
// picks before it starts without them (chat.autoSelectWaitSeconds, read by
// electron/pre-turn-analysis.ts and server-go threads.HeadStartMs). 2 s was
// too short for a slow tool model or provider (Discord: jujuxia).
func chatPickWait(c *ui.Context, p *theme.Palette, s *settingsWindow) {
	T := i18n.T
	cur := chatNum(s, "chat.autoSelectWaitSeconds", 2)
	if cur <= 0 {
		cur = 2
	}
	key := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	var opts []selOpt
	seen := false
	for _, v := range []float64{2, 5, 10, 30} {
		seen = seen || v == cur
		opts = append(opts, selOpt{key(v), fmt.Sprintf(T("settings.chat.pickWait.seconds", "%s s"), key(v))})
	}
	if !seen {
		opts = append(opts, selOpt{key(cur), fmt.Sprintf(T("settings.chat.pickWait.seconds", "%s s"), key(cur))})
	}
	picks := func(path string) bool { v := s.str(path); return v != "all" && v != "none" }
	auto := picks("chat.defaultToolSelection") || picks("chat.defaultSkillSelection")
	a2Mark(c, p, "settings-chat-pick-wait", sRowOf(c.Key("pick-wait"), p, sRowSpec{
		title: T("settings.chat.pickWait.title", "Wait for automatic tool and skill selection"),
		desc:  T("settings.chat.pickWait.desc", "A reply that would wait longer starts without the picks"),
		reset: s.resetFor("chat.autoSelectWaitSeconds"),
		control: func() {
			box := ui.Box(c)
			if !auto {
				box.Opacity(0.5)
			}
			box.Children(func() {
				if v, ok := s.rowSelect(c, p, "settings-chat-pick-wait", key(cur), opts); ok && auto {
					if f, err := strconv.ParseFloat(v, 64); err == nil {
						s.set("chat.autoSelectWaitSeconds", f)
					}
				}
			})
		}}))
}

// chatActions reads chat.selectionActions verbatim (blank rows included).
func chatActions(s *settingsWindow) []map[string]any {
	var out []map[string]any
	if list, ok := s.get("chat.selectionActions").([]any); ok {
		for _, e := range list {
			m, _ := e.(map[string]any)
			if m == nil {
				m = map[string]any{}
			}
			out = append(out, m)
		}
	}
	return out
}

func chatSetActions(s *settingsWindow, acts []map[string]any) {
	list := make([]any, len(acts))
	for i, m := range acts {
		list[i] = m
	}
	s.set("chat.selectionActions", list)
}

func (a *App) chatSelectionActions(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[chatState](s, "chat")
	T := i18n.T
	acts := chatActions(s)
	// The inputs edit their own strings, which follow the settings.
	if len(st.labels) != len(acts) {
		st.labels, st.prompts = make([]string, len(acts)), make([]string, len(acts))
	}
	for i, m := range acts {
		l, _ := m["label"].(string)
		pr, _ := m["prompt"].(string)
		st.labels[i], st.prompts[i] = l, pr
	}
	a2Mark(c, p, "settings-chat-selection-actions", sGroupActs(c, p, T("settings.chat.selectionActions.title", "Ask about selected text"), "", func() {
		if len(acts) < chatMaxSelectionActions && sActText(c.Key("add"), p, btnGhost, artXIPlus, T("settings.chat.selectionActions.add", "Add button"), false) {
			chatSetActions(s, append(acts, map[string]any{"label": "", "prompt": ""}))
		}
	}, func() {
		if len(acts) == 0 {
			sEmptyRow(c.Key("empty"), p, T("settings.chat.selectionActions.empty", "No buttons yet"), T("settings.chat.selectionActions.description", ""))
			return
		}
		remove := -1
		for i := range acts {
			sItemRow(c, p, fmt.Sprint("action-", i), sItem{body: func() {
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					ui.Box(c).Width(143).Shrink(0).Children(func() {
						l := st.labels[i]
						if g2Input(c.Key("label"), p, &l, T("settings.chat.selectionActions.labelPlaceholder", ""), chatMaxActionLabel).FillWidth().Changed() {
							acts[i] = chatWith(acts[i], "label", l)
							chatSetActions(s, acts)
						}
					})
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						pr := st.prompts[i]
						if g2Input(c.Key("prompt"), p, &pr, T("settings.chat.selectionActions.promptPlaceholder", ""), chatMaxActionPrompt).FillWidth().Changed() {
							acts[i] = chatWith(acts[i], "prompt", pr)
							chatSetActions(s, acts)
						}
					})
				})
			}, acts: func(op float32) {
				if sItemDel(c.Key("remove"), p, luTrash2, T("common.delete", "Delete"), op) {
					remove = i
				}
			}})
		}
		if remove >= 0 {
			chatSetActions(s, append(acts[:remove:remove], acts[remove+1:]...))
		}
	}))
}

func chatWith(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	for kk, e := range m {
		out[kk] = e
	}
	out[k] = v
	return out
}

// chatSynthPresets is SYNTH_PRESETS without 'off', in order.
var chatSynthPresets = []struct{ key, name string }{
	{"classic", "Classic"}, {"ethereal", "Ethereal"}, {"digital", "Digital"}, {"retro", "Retro"},
}

// chatSound is the Sound Effects group: the switch (the ryOS credit under
// it) and, while on, the preset with its Preview and the volume.
func (a *App) chatSound(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	enabled := s.on("chat.soundEffects.enabled")
	volume := chatNum(s, "chat.soundEffects.volume", 1)
	preset := s.str("chat.soundEffects.synthPreset")
	if preset == "" {
		preset = "classic"
	}
	sGroup(c, p, T("settings.soundEffects", "Sound effects"), func() {
		title := T("settings.chatUi.enableStreamingSoundEffects", "Enable streaming sound effects")
		a2Mark(c, p, "settings-chat-sound-effects", sRowOf(c.Key("sound-enabled"), p, sRowSpec{
			title: title, reset: s.resetFor("chat.soundEffects.enabled"),
			control: func() {
				if sSwitch(c, p, title, enabled) {
					chatSetIn(s, "chat.soundEffects", chatSoundFields, "enabled", !enabled)
				}
			},
			below: func() {
				chatCredit(c, p, T("settings.soundEffectsCredit", "Inspired by <author>Ryo Lu</author>'s <project>ryOS</project>, thanks!"))
			}}))
		if !enabled {
			return
		}
		var opts []selOpt
		for _, pr := range chatSynthPresets {
			opts = append(opts, selOpt{pr.key, pr.name})
		}
		preview := T("settings.preview", "Preview")
		a2Mark(c, p, "settings-chat-sound-preset", sRowOf(c.Key("sound-preset"), p, sRowSpec{
			title: T("settings.chatUi.soundPreset", "Sound preset"),
			desc:  T("settings.chatUi.preset"+strings.ToUpper(preset[:1])+preset[1:]+"Desc", ""),
			reset: s.resetFor("chat.soundEffects.synthPreset"),
			control: func() {
				if sAct(c.Key("preview"), p, siChatPlay, preview) {
					chatPlayDemo(preset, volume)
				}
				if v, ok := s.rowSelect(c, p, "sound-preset", preset, opts); ok {
					chatSetIn(s, "chat.soundEffects", chatSoundFields, "synthPreset", v)
					chatPlayDemo(v, volume)
				}
			}}))
		chatSliderRow(c, p, "settings-chat-sound-volume", T("settings.chatUi.volume", "Volume"), volume, 0, 1, 0.05, sPercent, s.resetFor("chat.soundEffects.volume"),
			func(v float64) { chatSetIn(s, "chat.soundEffects", chatSoundFields, "volume", v) })
	})
}

// chatCredit is the Trans credit line: text-xs muted, its <author> and
// <project> parts underlined links (hover:text-foreground).
func chatCredit(c *ui.Context, p *theme.Palette, msg string) {
	links := map[string]string{"author": "https://x.com/ryolu_", "project": "https://github.com/ryokun6/ryos"}
	// A text's edge spaces take no room in a row, so they are drawn as gaps.
	words := func(t string) {
		if strings.HasPrefix(t, " ") {
			ui.Box(c).Width(sgStep4).Shrink(0)
		}
		if w := strings.TrimSpace(t); w != "" {
			sDesc(c, p, w, 0).NoWrap().Shrink(0)
			if strings.HasSuffix(t, " ") {
				ui.Box(c).Width(sgStep4).Shrink(0)
			}
		}
	}
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		rest := msg
		for rest != "" {
			i := strings.Index(rest, "<")
			if i < 0 {
				words(rest)
				break
			}
			if i > 0 {
				words(rest[:i])
			}
			rest = rest[i+1:]
			j := strings.Index(rest, ">")
			if j < 0 {
				break
			}
			tag := rest[:j]
			rest = rest[j+1:]
			end := strings.Index(rest, "</"+tag+">")
			if end < 0 {
				continue
			}
			inner := rest[:end]
			rest = rest[end+len(tag)+3:]
			url := links[tag]
			b := ui.ButtonBase(c.Key("credit-" + tag)).Label(inner)
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			b.Children(func() {
				ui.Text(c, inner).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Underline().NoWrap()
			})
			if b.Clicked() && url != "" {
				openExternal(url)
			}
		}
	})
}

// chatAutoCompact is the Context group's Auto Compact rows: the switch
// and, while on, the threshold, the turns kept whole and the model that
// summarizes.
func (a *App) chatAutoCompact(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	enabled := s.on("chat.autoCompact.enabled")
	chatSwitch(c, p, s, "settings-chat-auto-compact", "chat.autoCompact.enabled", T("settings.chat.autoCompact.enable", "Enable auto compact"),
		T("settings.chatShort.autoCompact", "Summarize older turns as the context window fills"), false, func(v bool) {
			chatSetIn(s, "chat.autoCompact", chatCompactFields, "enabled", v)
		})
	if !enabled {
		return
	}
	th := chatNum(s, "chat.autoCompact.threshold", 80)
	chatSliderRow(c, p, "settings-chat-compact-threshold", T("settings.chat.autoCompact.threshold", "Compaction threshold"), th, 5, 95, 5,
		func(v float64) string { return g2Num(v) + "%" }, s.resetFor("chat.autoCompact.threshold"),
		func(v float64) { chatSetIn(s, "chat.autoCompact", chatCompactFields, "threshold", v) })
	a2Mark(c, p, "settings-chat-compact-keep", sRowOf(c.Key("compact-keep"), p, sRowSpec{
		title: T("settings.chat.autoCompact.keepRecentMessages", "Keep recent turns"),
		desc:  T("settings.chatShort.keepRecent", "Kept word for word, 2–20"),
		reset: s.resetFor("chat.autoCompact.keepRecentMessages"),
		control: func() {
			var v int
			var ok bool
			sNumUnit(c, p, "", 20, func() (in ui.Element) {
				in, v, ok = g2NumberField(s, c, p, "keepRecent", int(chatNum(s, "chat.autoCompact.keepRecentMessages", 4)), 2, 20)
				return in
			})
			if ok {
				chatSetIn(s, "chat.autoCompact", chatCompactFields, "keepRecentMessages", float64(v))
			}
		}}))
	cur := s.str("chat.autoCompact.summaryModel")
	if cur == "" {
		cur = chatCompactDefault
	}
	opts := []selOpt{{chatCompactDefault, T("settings.chat.autoCompact.summaryModelDefault", "Same as conversation model (recommended)")}}
	for _, m := range a.models {
		label := m.Name
		if label == "" {
			label = m.ID
		}
		opts = append(opts, selOpt{m.Key(), label})
	}
	a2Mark(c, p, "settings-chat-compact-model", sRowOf(c.Key("compact-model"), p, sRowSpec{
		title: T("settings.chat.autoCompact.summaryModel", "Compaction model"), reset: s.resetFor("chat.autoCompact.summaryModel"),
		control: func() {
			ui.Column(c).Width(240).Children(func() {
				if v, ok := s.sSelect(c, p, "compact-model", cur, opts); ok {
					if v == chatCompactDefault {
						v = ""
					}
					chatSetIn(s, "chat.autoCompact", chatCompactFields, "summaryModel", v)
				}
			})
		}}))
}

// chatSkillModel picks the model that chooses a turn's skills (chat.skillModel);
// empty uses the tool model. Shown while skills are picked automatically.
func (a *App) chatSkillModel(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	if s.str("chat.defaultSkillSelection") != "auto" {
		return
	}
	T := i18n.T
	st := &s.skillPick
	st.path = "chat.skillModel"
	st.placeholder = T("settings.toolModel.useDefault", "Use default tool model")
	a2Mark(c, p, "settings-chat-skill-model", sRowOf(c.Key("skill-model"), p, sRowSpec{
		title: T("settings.chat.skillModel.title", "Skill model"),
		desc:  T("settings.chat.skillModel.desc", "Picks the skills for each message"),
		reset: a.modelReset(st.path),
		below: func() { a.modelSelector(c, p, st, false) },
	}))
}

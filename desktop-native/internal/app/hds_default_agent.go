package app

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → General → Default agent for new Herdr chats
// (general.herdrDefaultAgent, X: @DesperateGuts): empty asks every time
// (menu on New tab click, picker on ⌘N); a named agent or "terminal" starts
// directly on left-click / ⌘N while right-click on New tab still opens the
// full menu.
const (
	hdsDefaultAgentPath     = "general.herdrDefaultAgent"
	hdsDefaultAgentAnchor   = "settings-general-herdr-default-agent"
	hdsDefaultAgentAsk      = ""
	hdsDefaultAgentTerminal = "terminal"
)

// hdsParseDefaultAgent decodes general.herdrDefaultAgent: configured is false
// when empty or unrecognized (ask every time), true with kind == "" for
// Terminal, or true with the matched AgentKind.
func hdsParseDefaultAgent(raw string) (kind herdr.AgentKind, configured bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", false
	}
	if v == hdsDefaultAgentTerminal {
		return "", true
	}
	for _, k := range herdr.AgentKinds {
		if string(k.Kind) == v {
			return k.Kind, true
		}
	}
	return "", false
}

// hdsDefaultAgent returns the configured default agent for new Herdr chats.
func (a *App) hdsDefaultAgent() (kind herdr.AgentKind, configured bool) {
	v, _ := a.rcRoot().settingAt(hdsDefaultAgentPath).(string)
	return hdsParseDefaultAgent(v)
}

// hdsAgentUsable reports whether kind can be started on a host reporting
// installed. Terminal ("") is always usable, and an unknown/empty installed
// list assumes every known kind is usable.
func hdsAgentUsable(installed []herdr.AgentKind, kind herdr.AgentKind) bool {
	if kind == "" || len(installed) == 0 {
		return true
	}
	return slices.Contains(installed, kind)
}

// hdsDefaultAgentTitle is kind's display title ("Terminal" for empty kind).
func hdsDefaultAgentTitle(kind herdr.AgentKind) string {
	if kind == "" {
		return i18n.T("herdr.newTab.terminal", "Terminal")
	}
	return hdsAgentTitle(kind)
}

// hdsFallbackAgent is the agent a dialog has picked as it opens (New
// workspace), and the one an existing worktree opens with: the configured
// default agent when usable, else Claude Code when installed, else the
// first installed agent. A plain new chat asks instead (hdncNewChatIn).
func (a *App) hdsFallbackAgent(installed []herdr.AgentKind) herdr.AgentKind {
	if kind, ok := a.hdsDefaultAgent(); ok && hdsAgentUsable(installed, kind) {
		return kind
	}
	kinds := herdr.InstalledKinds(installed)
	if slices.ContainsFunc(kinds, func(k herdr.AgentKindInfo) bool { return k.Kind == "claude" }) {
		return "claude"
	}
	if len(kinds) > 0 {
		return kinds[0].Kind
	}
	return "claude"
}

// hdsDefaultAgentOptions builds the selector options for Settings → General.
func (a *App) hdsDefaultAgentOptions(installed []herdr.AgentKind, cur string) []selOpt {
	kinds := herdr.InstalledKinds(installed)
	opts := make([]selOpt, 0, len(kinds)+3)
	opts = append(opts, selOpt{hdsDefaultAgentAsk, i18n.T("settings.general.herdrDefaultAgentAsk", "Ask every time")})
	seen := map[string]bool{hdsDefaultAgentAsk: true, hdsDefaultAgentTerminal: true}
	for _, k := range kinds {
		v := string(k.Kind)
		opts = append(opts, selOpt{v, k.Title})
		seen[v] = true
	}
	// Preserve a saved known agent even if not currently detected on this machine.
	if kind, ok := hdsParseDefaultAgent(cur); ok && kind != "" && !seen[string(kind)] {
		opts = append(opts, selOpt{string(kind), hdsAgentTitle(kind)})
	}
	opts = append(opts, selOpt{hdsDefaultAgentTerminal, i18n.T("herdr.newTab.terminal", "Terminal")})
	return opts
}

// hdsDefaultAgentRow renders the default Herdr new-chat agent setting under
// Settings → General → Behavior.
func (a *App) hdsDefaultAgentRow(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	var installed []herdr.AgentKind
	if a.hds.reg != nil && !a.rcRemote() {
		if st := a.hds.reg.Running(herdr.LocalHostID); st != nil {
			installed = st.State().Installed
		}
	}
	raw := s.str(hdsDefaultAgentPath)
	cur := hdsDefaultAgentAsk
	if kind, ok := hdsParseDefaultAgent(raw); ok {
		if kind == "" {
			cur = hdsDefaultAgentTerminal
		} else {
			cur = string(kind)
		}
	}
	opts := a.hdsDefaultAgentOptions(installed, cur)
	a2Mark(c, p, hdsDefaultAgentAnchor, sRowOf(c.Key("herdr-default-agent"), p, sRowSpec{
		title: i18n.T("settings.general.herdrDefaultAgent", "Default agent for new Herdr chats"),
		desc:  i18n.T("settings.generalShort.herdrDefaultAgent", "Click New tab or press ⌘N to start directly with this agent (right-click New tab to pick another)"),
		reset: s.resetFor(hdsDefaultAgentPath),
		control: func() {
			if v, ok := s.rowSelect(c, p, "herdr-default-agent", cur, opts); ok {
				s.set(hdsDefaultAgentPath, v)
			}
		},
	}))
}

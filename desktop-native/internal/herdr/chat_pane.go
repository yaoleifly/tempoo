package herdr

// ChatPane mirrors what the chat needs of H1's HerdrPane (types.go) plus the
// snapshot lookups around it (its tab and workspace), with the pane helpers
// of models.ts the chat uses. The integrator can fill it from H1's Pane, or
// replace it with that type.

import (
	"strings"
	"unicode"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ChatPane is one pane as the chat sees it.
type ChatPane struct {
	ID              string
	WorkspaceID     string
	TabID           string
	Cwd             string
	Agent           string // "" for a shell
	Title           string // terminal_title_stripped
	TurnTitle       string // what the latest turn was about
	Label           string // the name someone gave the pane in herdr
	AgentStatus     string // blocked | working | done | idle | unknown
	SessionAgent    string
	SessionKind     string
	SessionID       string
	BlockedKind     string
	UsageLimit      *PaneUsageLimit
	Disconnected    *PaneDisconnected
	ScheduledResume *PaneScheduledResume
	ScheduledSend   *PaneScheduledSend
	Sleeping        bool
	PermissionMode  string       // "ask" | "auto" | "bypass" | ""
	Account         AgentAccount // the login its agent runs on
	// From the snapshot: the tab's label and number, the workspace's label.
	TabLabel       string
	TabNumber      int
	HasTab         bool
	WorkspaceLabel string
}

// IsSnoozed reports whether p currently has an active future snooze / scheduled resume.
func (p ChatPane) IsSnoozed(nowMs int64) bool {
	return p.ScheduledResume != nil && p.ScheduledResume.SendAt > nowMs
}

// HasChat is paneHasChat.
func (p ChatPane) HasChat() bool {
	return ((p.SessionAgent == "claude" || p.SessionAgent == "codex" || p.SessionAgent == "agy" || p.SessionAgent == "opencode" || p.SessionAgent == "grok" || p.SessionAgent == "codebuddy") && p.SessionKind == "id") || (p.SessionAgent == "pi" && p.SessionKind != "")
}

// OpensAsChat is paneOpensAsChat.
func (p ChatPane) OpensAsChat() bool {
	return p.HasChat() || p.Disconnected != nil || (p.SessionID == "" && AgentHasChat(p.Agent))
}

// CanRestart is paneCanRestart. omp's session reopens with
// `omp --resume <file>`, agy's with `agy --resume <id>`.
func (p ChatPane) CanRestart() bool {
	if p.Disconnected != nil && p.Disconnected.SessionID != "" {
		a := p.Disconnected.Agent
		return a == "claude" || a == "codex" || a == "pi" || a == "omp" || a == "agy"
	}
	return p.HasChat() && p.Agent != "" && p.Agent != "opencode" && p.Agent != "grok"
}

// CanSetPermission reports whether the chat supports switching ask/bypass mode.
func (p ChatPane) CanSetPermission() bool {
	if SupportsPermissionMode(p.Agent) {
		return true
	}
	return p.Disconnected != nil && SupportsPermissionMode(p.Disconnected.Agent)
}

// EffectivePermissionMode returns "ask", "auto", or "bypass" for supported agent panes.
func (p ChatPane) EffectivePermissionMode() string {
	if !p.CanSetPermission() {
		return ""
	}
	if p.PermissionMode == PermissionModeBypass {
		return PermissionModeBypass
	}
	if p.PermissionMode == PermissionModeAuto {
		return PermissionModeAuto
	}
	return PermissionModeAsk
}

func chatCapitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// AgentName is paneAgentName: the agent's name in a sentence.
func (p ChatPane) AgentName() string {
	a := p.SessionAgent
	// omp's session goes out as pi's.
	if a == "" || p.Agent == "omp" {
		a = p.Agent
	}
	switch a {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "pi":
		return "pi"
	case "omp":
		return "omp"
	case "agy":
		return "Antigravity"
	case "opencode":
		return "OpenCode"
	case "grok":
		return "Grok"
	case "codebuddy":
		return "CodeBuddy"
	case "devin":
		return "Devin"
	case "hermes":
		return "Hermes"
	case "amp":
		return "Amp"
	case "gemini":
		return "Gemini"
	case "":
		return "the agent"
	}
	return chatCapitalize(a)
}

// DisplayName is paneDisplayName.
func (p ChatPane) DisplayName() string {
	if p.Title != "" {
		return p.Title
	}
	if p.Agent != "" {
		return chatCapitalize(p.Agent)
	}
	if p.Cwd != "" {
		parts := strings.FieldsFunc(p.Cwd, func(r rune) bool { return r == '/' })
		if len(parts) > 0 {
			return parts[len(parts)-1]
		}
		return p.Cwd
	}
	return p.ID
}

// ConversationTitle is conversationTitle.
func (p ChatPane) ConversationTitle() string {
	return conversationTitle(p.TabLabel, p.TabNumber, p.HasTab, p.Label, p.Title, p.TurnTitle, p.DisplayName())
}

var (
	reShowsOnScreen = lazyre.New(`(?i)^/[a-z][\w:.-]*(\s|$)`)
	// pi's commands its chat follows (CommandOpensScreen).
	rePiSkill      = lazyre.New(`^/skill:\S`)
	rePiModel      = lazyre.New(`^/model(\s|$)`)
	reOmpSwitch    = lazyre.New(`^/switch(\s|$)`)
	rePiThinking   = lazyre.New(`^/thinking(\s|$)`)
	reOmpEffort    = lazyre.New(`^/effort(\s|$)`)
	reGrokModel    = lazyre.New(`^/(?:model|effort)(\s|$)`)
	reOpencodePick = lazyre.New(`^/(?:model|effort)\s+\S+\s*$`)
	reLocalCommand = lazyre.New(`(?i)^/([a-z][\w:.-]*)(?:\s|$)`)
	// /new and /reset are Claude Code's names for /clear, which the new
	// session's transcript records as /clear.
	claudeRecorded = map[string]bool{"compact": true, "clear": true, "new": true, "reset": true, "init": true, "review": true, "security-review": true, "pr-comments": true, "exit": true, "quit": true}
)

// CommandShowsOnScreen is commandShowsOnScreen.
func (p ChatPane) CommandShowsOnScreen(message string) bool {
	// Whose agent it is, as the "/" list reads it: herdr may not name the
	// process (Windows), while the session still says codex (Discord: sukkk).
	switch SlashAgent(p.Agent, p.SessionAgent) {
	case "pi", "omp", "codex", "agy", "opencode", "grok":
		return reShowsOnScreen.MatchString(strings.TrimLeftFunc(message, unicode.IsSpace))
	}
	return false
}

// CommandOpensScreen is commandOpensScreen: whether sending a command takes
// the person to the terminal, one the chat can't follow but not one pi's
// chat shows itself. A skill (`/skill:<name>`, omp's too) goes into the
// session as the user's message, and pi's `/model` switches at once or opens
// its list, which the chat shows as a question. The chat flipped to the
// terminal for them (X: @Oxidane1). omp's `/switch` is pi's `/model` there:
// its sheet of models is read as a question too (X: @Orz_C); omp's own
// `/model` is a full-screen hub, which stays on the terminal.
func (p ChatPane) CommandOpensScreen(message string) bool {
	if !p.CommandShowsOnScreen(message) {
		return false
	}
	m := strings.TrimLeftFunc(message, unicode.IsSpace)
	switch SlashAgent(p.Agent, p.SessionAgent) {
	case "pi":
		return !rePiSkill.MatchString(m) && !rePiModel.MatchString(m) && !rePiThinking.MatchString(m)
	case "omp":
		return !rePiSkill.MatchString(m) && !reOmpSwitch.MatchString(m) && !reOmpEffort.MatchString(m)
	case "grok":
		return !reGrokModel.MatchString(m)
	case "opencode": // a pick of the chat's pickers; the host switches it
		return !reOpencodePick.MatchString(m)
	}
	return true
}

// ClaudeLocalCommand is claudeLocalCommand; "" when it isn't one.
func (p ChatPane) ClaudeLocalCommand(message string) string {
	if SlashAgent(p.Agent, p.SessionAgent) != "claude" {
		return ""
	}
	m := reLocalCommand.FindStringSubmatch(strings.TrimSpace(message))
	if m == nil {
		return ""
	}
	name := strings.ToLower(m[1])
	if claudeRecorded[name] {
		return ""
	}
	return name
}

// ChatShortCwd is shortCwd: the home folder as ~ on macOS or Linux hosts.
func ChatShortCwd(cwd string) string {
	if cwd == "" {
		return ""
	}
	if m := reHomeCwd.FindStringSubmatch(cwd); m != nil {
		return "~" + m[1]
	}
	if cwd == "/root" || strings.HasPrefix(cwd, "/root/") {
		return "~" + cwd[len("/root"):]
	}
	return cwd
}

var reHomeCwd = lazyre.New(`^/(?:Users|home)/[^/]+(/.*)?$`)

// ChatPaneOf is p as the chat sees it, with its tab and workspace looked up
// in snap.
func ChatPaneOf(snap Snapshot, p Pane) ChatPane {
	cp := ChatPane{
		ID:              p.ID,
		WorkspaceID:     p.WorkspaceID,
		TabID:           p.TabID,
		Cwd:             p.Cwd,
		Agent:           p.Agent,
		Title:           p.Title,
		TurnTitle:       p.TurnTitle,
		Label:           p.Label,
		AgentStatus:     string(p.AgentStatus),
		SessionAgent:    p.SessionAgent,
		SessionKind:     p.SessionKind,
		SessionID:       p.SessionID,
		BlockedKind:     p.BlockedKind,
		UsageLimit:      p.UsageLimit,
		Disconnected:    p.Disconnected,
		ScheduledResume: p.ScheduledResume,
		ScheduledSend:   p.ScheduledSend,
		Sleeping:        p.Sleeping,
		PermissionMode:  p.PermissionMode,
		Account:         p.Account,
	}
	if t := snap.FindTab(p.TabID); t != nil {
		cp.HasTab = true
		cp.TabLabel = t.Label
		cp.TabNumber = t.Number
	}
	if ws := snap.FindWorkspace(p.WorkspaceID); ws != nil {
		cp.WorkspaceLabel = ws.Title()
	}
	return cp
}

// Package herdr is the native client of herdr, the terminal multiplexer that
// runs coding agents on a computer: its snapshot over /ws/herdr, actions over
// /api/herdr/rpc. A port of origin src/lib/herdr/*.ts (models.ts snapshot
// half here; the chat half is models.go).
package herdr

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// AgentStatus is what an agent is doing: blocked, working, done, idle or
// unknown.
type AgentStatus string

// The statuses herdr reports.
const (
	StatusBlocked AgentStatus = "blocked"
	StatusWorking AgentStatus = "working"
	StatusDone    AgentStatus = "done"
	StatusIdle    AgentStatus = "idle"
	StatusUnknown AgentStatus = "unknown"
)

var statusRank = map[AgentStatus]int{StatusBlocked: 0, StatusDone: 1, StatusWorking: 2, StatusIdle: 3, StatusUnknown: 4}

// ParseStatus maps any JSON value to a status, unknown when it is none.
func ParseStatus(v any) AgentStatus {
	if s, ok := v.(string); ok {
		if _, ok := statusRank[AgentStatus(s)]; ok {
			return AgentStatus(s)
		}
	}
	return StatusUnknown
}

// CompareStatus orders what needs the user first (lower sorts first).
func CompareStatus(a, b AgentStatus) int { return rank(a) - rank(b) }

func rank(s AgentStatus) int {
	if r, ok := statusRank[s]; ok {
		return r
	}
	return 4
}

// StatusNeedsYou is blocked or done.
func StatusNeedsYou(s AgentStatus) bool { return s == StatusBlocked || s == StatusDone }

// Workspace is a herdr workspace (a "space" in the sidebar).
type Workspace struct {
	ID    string
	Label string
	// Folder: the workspace's configured root directory from herdr
	// (space.folder / worktree root); "" from older servers or spaces without one.
	Folder   string
	TabCount int
	// Also: the other workspaces of this name folded into this one
	// (foldSpaces), whose tabs show under it.
	Also []string
	// ExtraDirs: the folders the workspace spans besides its own, which
	// the computer's Alma keeps and hands every agent started in it
	// (--add-dir; electron/herdr/workspace-dirs.ts).
	ExtraDirs []string
	// GitRepo: its folder is in a git repository, so its new chats may
	// each get a worktree of their own (electron/herdr/worktree.ts).
	GitRepo bool
	// Worktree is what the workspace remembers for its new chats.
	Worktree WorktreeSetting
	// WorktreeOf: the main folder of the repository its folder is a
	// worktree of, "" when it's in none.
	WorktreeOf string
	// Nested: listed under that repository's own workspace (NestWorktrees).
	Nested bool
	// Machine: the other machine (`hc machine`) the workspace runs on;
	// "" for this computer's.
	Machine string
}

// Title is the workspace's name as the lists show it: with the machine it
// runs on when that's another one, as "app · mac2", so a project there is
// told from this computer's of the same name (Discord: yuan2514).
func (w Workspace) Title() string {
	if w.Machine == "" {
		return w.Label
	}
	return w.Label + " · " + w.Machine
}

// WorktreeSetting is whether a workspace's new chats get a worktree, and
// the branch they start from ("": the remote's default branch, "HEAD":
// the branch checked out).
type WorktreeSetting struct {
	On   bool
	Base string
}

// Has: the tab of workspace id shows under w.
func (w Workspace) Has(id string) bool {
	return id == w.ID || contains(w.Also, id)
}

// Tab is a tab of a workspace: one conversation in the sidebar.
type Tab struct {
	ID          string
	WorkspaceID string
	Number      int
	Label       string
	AgentStatus AgentStatus
}

// Pane is a terminal of a tab and the agent in it. Empty strings stand for
// the TS nulls.
type Pane struct {
	ID          string
	WorkspaceID string
	TabID       string
	Cwd         string
	Agent       string
	// Title is terminal_title_stripped.
	Title string
	// TurnTitle is what the session's latest turn was about.
	TurnTitle string
	// Label is the name someone gave the pane (Herdr.app's pane rename,
	// the old herdr's `pane rename`); "" when nobody did.
	Label       string
	AgentStatus AgentStatus
	// SessionAgent, SessionKind and SessionID are agent_session.{agent,kind,value}.
	SessionAgent string
	SessionKind  string
	SessionID    string
	// Scrollback is scroll.max_offset_from_bottom, -1 when not reported.
	Scrollback int
	// LastActive is when the pane last did something, in ms since the
	// epoch (floored to the minute); 0 from a server that doesn't say.
	LastActive int64
	// Sleeping: Alma quit the idle agent and keeps the tab (the server's
	// herdr/sleep.ts); the first message wakes it on the same session.
	Sleeping bool
	// Parent is the pane of the agent that started this one (parent_pane_id:
	// Herdr Core's `hc run --bg` helpers), "" for one a person opened.
	Parent string
	// BlockedKind narrows StatusBlocked: "ask", "approve", "usage_limit", or "disconnected".
	BlockedKind string
	// UsageLimit is set when the agent hit a provider/plan quota limit.
	UsageLimit *PaneUsageLimit
	// Disconnected is set when the agent exited to a bare shell with a resume hint.
	Disconnected *PaneDisconnected
	// ScheduledResume is set when an auto-resume "Continue" send is armed on the server.
	ScheduledResume *PaneScheduledResume
	// ScheduledSend is the message the server sends by itself at a time
	// (scheduled_send, sched_send.go); nil when none is set.
	ScheduledSend *PaneScheduledSend
	// PermissionMode is the per-pane permission tier ("ask" or "bypass") for
	// supported coding agent panes; "" for other panes or older servers.
	PermissionMode string
	// Account is the login its agent runs on; empty on the default one.
	Account AgentAccount
}

// PaneUsageLimit mirrors the server's usage_limit pane field.
type PaneUsageLimit struct {
	Message    string
	ResetText  string
	ResetAt    int64  // Unix ms; 0 when unknown
	WindowKind string // "5h" | "session" | "daily" | "weekly" | "monthly" | ""
}

// PaneDisconnected mirrors the server's disconnected pane field.
type PaneDisconnected struct {
	Agent     string
	SessionID string
	Command   string
	Reason    string
}

// PaneScheduledResume mirrors the server's scheduled_resume pane field.
type PaneScheduledResume struct {
	SendAt     int64  // Unix ms
	Text       string // "" for manual snooze without prompt
	Auto       bool   // true when auto-armed on usage_limit
	Reason     string // "usage_limit" | "manual"
	SnoozedAt  int64  // Unix ms
	WindowKind string // "5h" | "session" | "daily" | "weekly" | "monthly" | ""
}

// PaneScheduledSend mirrors the server's scheduled_send pane field: text
// goes to the agent at At, or once it is idle after that.
type PaneScheduledSend struct {
	Text      string
	At        int64 // Unix ms
	CreatedAt int64 // Unix ms
}

// Time is when it goes out.
func (s *PaneScheduledSend) Time() time.Time { return time.UnixMilli(s.At) }

// ParseScheduledSend reads a scheduled_send object; nil for none, no time
// or no text.
func ParseScheduledSend(v any) *PaneScheduledSend {
	m := jobj(v)
	if m == nil {
		return nil
	}
	at, text := jms(m, "at"), jstr(m, "text")
	if at <= 0 || text == "" {
		return nil
	}
	return &PaneScheduledSend{Text: text, At: at, CreatedAt: jms(m, "created_at")}
}

// IsSnoozed reports whether p currently has an active future snooze / scheduled resume.
func (p Pane) IsSnoozed(nowMs int64) bool {
	return p.ScheduledResume != nil && p.ScheduledResume.SendAt > nowMs
}

// Snapshot is herdr's whole view of a computer. A Snapshot is never mutated
// once published: every change builds new slices.
type Snapshot struct {
	Version    string
	Workspaces []Workspace
	Tabs       []Tab
	Panes      []Pane
}

func jstr(m map[string]any, k string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

func jnum(m map[string]any, k string) (int, bool) {
	if f, ok := m[k].(float64); ok {
		return int(f), true
	}
	return 0, false
}

func jms(m map[string]any, k string) int64 {
	if f, ok := m[k].(float64); ok && f > 0 {
		return int64(f)
	}
	return 0
}

func jobj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// jsonArr is v as a JSON array, nil when it is not one.
func jsonArr(v any) []any {
	a, _ := v.([]any)
	return a
}

func jlist(v any) []map[string]any {
	l, _ := v.([]any)
	out := make([]map[string]any, 0, len(l))
	for _, x := range l {
		if m := jobj(x); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// ParseSnapshotJSON parses the snapshot object of a {"type":"snapshot"} frame.
func ParseSnapshotJSON(raw []byte) Snapshot {
	var v any
	_ = json.Unmarshal(raw, &v)
	return ParseSnapshot(v)
}

// ParseSnapshot parses a decoded snapshot, dropping entries without ids.
func ParseSnapshot(v any) Snapshot {
	j := jobj(v)
	s := Snapshot{Version: jstr(j, "version")}
	for _, w := range jlist(j["workspaces"]) {
		id := jstr(w, "workspace_id")
		if id == "" {
			continue
		}
		label := id
		if l, ok := w["label"].(string); ok {
			label = l
		}
		n, _ := jnum(w, "tab_count")
		var dirs []string
		for _, d := range jsonArr(w["extra_dirs"]) {
			if d, ok := d.(string); ok && d != "" {
				dirs = append(dirs, d)
			}
		}
		git, _ := w["git_repo"].(bool)
		wt := jobj(w["worktree_setting"])
		on, _ := wt["on"].(bool)
		base, _ := wt["base"].(string)
		machine, _ := w["machine"].(string)
		folder := jstr(w, "folder")
		if folder == "" {
			if wto := jobj(w["worktree"]); wto != nil {
				folder = jstr(wto, "checkout_path")
				if folder == "" {
					folder = jstr(wto, "repo_root")
				}
			}
		}
		s.Workspaces = append(s.Workspaces, Workspace{ID: id, Label: label, Folder: folder, TabCount: n, ExtraDirs: dirs, GitRepo: git, Worktree: WorktreeSetting{On: on, Base: base}, WorktreeOf: jstr(w, "worktree_of"), Machine: machine})
	}
	s.Workspaces = foldSpaces(s.Workspaces)
	for _, t := range jlist(j["tabs"]) {
		id, ws := jstr(t, "tab_id"), jstr(t, "workspace_id")
		if id == "" || ws == "" {
			continue
		}
		n, _ := jnum(t, "number")
		s.Tabs = append(s.Tabs, Tab{ID: id, WorkspaceID: ws, Number: n, Label: jstr(t, "label"), AgentStatus: ParseStatus(t["agent_status"])})
	}
	for _, p := range jlist(j["panes"]) {
		id, ws, tab := jstr(p, "pane_id"), jstr(p, "workspace_id"), jstr(p, "tab_id")
		if id == "" || ws == "" || tab == "" {
			continue
		}
		sess := jobj(p["agent_session"])
		sb := -1
		if n, ok := jnum(jobj(p["scroll"]), "max_offset_from_bottom"); ok {
			sb = n
		}
		var usageLimit *PaneUsageLimit
		if ul := jobj(p["usage_limit"]); ul != nil {
			if msg := jstr(ul, "message"); msg != "" {
				usageLimit = &PaneUsageLimit{
					Message:    msg,
					ResetText:  jstr(ul, "reset_text"),
					ResetAt:    jms(ul, "reset_at"),
					WindowKind: jstr(ul, "window_kind"),
				}
			}
		}
		var disc *PaneDisconnected
		if dc := jobj(p["disconnected"]); dc != nil {
			if ag := jstr(dc, "agent"); ag != "" {
				disc = &PaneDisconnected{
					Agent:     ag,
					SessionID: jstr(dc, "session_id"),
					Command:   jstr(dc, "command"),
					Reason:    jstr(dc, "reason"),
				}
			}
		}
		var schedResume *PaneScheduledResume
		if sr := jobj(p["scheduled_resume"]); sr != nil {
			if at := jms(sr, "send_at"); at > 0 {
				reason := jstr(sr, "reason")
				if reason == "" {
					reason = "usage_limit"
				}
				schedResume = &PaneScheduledResume{
					SendAt:     at,
					Text:       jstr(sr, "text"),
					Auto:       sr["auto"] == true,
					Reason:     reason,
					SnoozedAt:  jms(sr, "snoozed_at"),
					WindowKind: jstr(sr, "window_kind"),
				}
			}
		}
		s.Panes = append(s.Panes, Pane{
			ID: id, WorkspaceID: ws, TabID: tab,
			Cwd: jstr(p, "cwd"), Agent: jstr(p, "agent"), Title: notPastePlaceholder(jstr(p, "terminal_title_stripped")),
			TurnTitle: notPastePlaceholder(jstr(p, "turn_title")), Label: strings.TrimSpace(jstr(p, "label")), AgentStatus: ParseStatus(p["agent_status"]),
			SessionAgent: jstr(sess, "agent"), SessionKind: jstr(sess, "kind"), SessionID: jstr(sess, "value"),
			Scrollback: sb, LastActive: jms(p, "last_active"), Sleeping: p["sleeping"] == true,
			Parent:      jstr(p, "parent_pane_id"),
			BlockedKind: jstr(p, "blocked_kind"), UsageLimit: usageLimit, Disconnected: disc, ScheduledResume: schedResume,
			ScheduledSend:  ParseScheduledSend(p["scheduled_send"]),
			PermissionMode: jstr(p, "permission_mode"),
			Account:        parseAccount(p["account"]),
		})
	}
	return s
}

// pastePlaceholder is a title that only stands in for pasted text: the
// `<pasted_content id="…">` tag a long task sent with `alma herdr new` came
// wrapped in (a server that named the turn after its first line sent it as
// `<pasted content id="bb30"`), or Claude Code's `[Pasted text #1 +20 lines]`.
var pastePlaceholder = lazyre.New(`(?i)^(?:</?\\?pasted[_ -]?content\b[^>]*>?|\[pasted text #[0-9]+(?: \+[0-9]+ lines?)?\])$`)

// IsPastePlaceholder is whether a title is nothing but a stand-in for
// pasted text, which says nothing about the conversation.
func IsPastePlaceholder(title string) bool {
	return pastePlaceholder.MatchString(strings.TrimSpace(title))
}

// notPastePlaceholder is title, or "" when it is only a paste placeholder:
// the title falls through to the next one as if it were never set.
func notPastePlaceholder(title string) string {
	if IsPastePlaceholder(title) {
		return ""
	}
	return title
}

// HeadlineTitle is a chat card's headline: the tab's name when someone gave
// it one (`alma herdr new --title`), else the pane's, else what the latest
// turn was about, else the topic in the terminal title; "" when there is
// none of these, for the caller to name the agent instead.
func HeadlineTitle(s Snapshot, p Pane) string {
	if t := s.FindTab(p.TabID); t != nil {
		if l := strings.TrimSpace(t.Label); l != "" && !genericLabel.MatchString(l) && !IsPastePlaceholder(l) {
			return l
		}
	}
	if l := strings.TrimSpace(p.Label); l != "" && !IsPastePlaceholder(l) {
		return l
	}
	if turn := strings.TrimSpace(p.TurnTitle); turn != "" && !IsPastePlaceholder(turn) {
		return turn
	}
	if title := stripTitleLead(p.Title); title != "" && !genericTitle.MatchString(title) && !IsPastePlaceholder(title) {
		return title
	}
	return ""
}

// TabDisplayName is the tab's label, else "Tab N".
func TabDisplayName(t Tab) string {
	if t.Label != "" {
		return t.Label
	}
	return "Tab " + strconv.Itoa(t.Number)
}

// PaneHasChat is whether the pane can be shown as a chat rather than a screen.
func PaneHasChat(p Pane) bool {
	return ((p.SessionAgent == "claude" || p.SessionAgent == "codex" || p.SessionAgent == "agy" || p.SessionAgent == "opencode" || p.SessionAgent == "grok" || p.SessionAgent == "codebuddy") && p.SessionKind == "id") ||
		(p.SessionAgent == "pi" && p.SessionKind != "")
}

// PaneOpensAsChat is a pane with a transcript, or an agent that will have one.
func PaneOpensAsChat(p Pane) bool {
	if PaneHasChat(p) || p.Disconnected != nil {
		return true
	}
	if p.SessionID != "" {
		return false
	}
	return AgentHasChat(p.Agent)
}

// AgentHasChat is whether Alma reads this agent's transcript into a chat;
// agy's is the one it writes under ~/.gemini/antigravity-cli/brain, the
// conversation named by the lock its process holds (electron/herdr/agy-session.ts);
// OpenCode's is in its own database (electron/herdr/opencode-history.ts),
// where a new tab has no session until its first message, so it opened as
// a terminal and stayed one (Discord: treeMan); Grok Build's is its
// chat_history.jsonl (electron/herdr/grok-history.ts, Discord: KazeM);
// CodeBuddy Code's is under ~/.codebuddy/projects (X: @0xKafki).
func AgentHasChat(agent string) bool {
	return agent == "claude" || agent == "codex" || agent == "pi" || agent == "omp" || agent == "agy" || agent == "opencode" || agent == "grok" || agent == "codebuddy"
}

// PaneCanRestart is whether the computer can quit the agent and reopen its
// session (OpenCode and Grok Build can't yet).
func PaneCanRestart(p Pane) bool {
	if p.Disconnected != nil && p.Disconnected.SessionID != "" {
		a := p.Disconnected.Agent
		return a == "claude" || a == "codex" || a == "pi" || a == "omp" || a == "agy"
	}
	return PaneHasChat(p) && p.Agent != "" && p.Agent != "opencode" && p.Agent != "grok"
}

// Per-pane permission tiers for interactive coding agents.
// PermissionModeAuto is an observed tier for Claude Code's classifier-based
// auto mode (never sent as a requested switch target).
const (
	PermissionModeAsk    = "ask"
	PermissionModeAuto   = "auto"
	PermissionModeBypass = "bypass"
)

// SupportsPermissionMode reports whether agent has an ask/bypass permission tier.
func SupportsPermissionMode(agent string) bool {
	switch agent {
	case "claude", "codex", "agy", "pi", "omp", "opencode", "gemini", "grok", "devin", "amp", "codebuddy":
		return true
	default:
		return false
	}
}

// PaneCanSetPermission reports whether p's permission tier can be inspected and switched.
func PaneCanSetPermission(p Pane) bool {
	if SupportsPermissionMode(p.Agent) {
		return true
	}
	if p.Disconnected != nil && SupportsPermissionMode(p.Disconnected.Agent) {
		return true
	}
	return false
}

// PanePermissionMode returns "ask", "auto", or "bypass" for a supported agent
// pane, or "" for other panes.
func PanePermissionMode(p Pane) string {
	if !PaneCanSetPermission(p) {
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

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// PaneAgentName is the agent's name in a sentence ("Restart Claude").
func PaneAgentName(p Pane) string {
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
	case "":
		return "the agent"
	}
	return capitalize(a)
}

// PaneAgentLabel is the agent's short label, "" for a shell.
func PaneAgentLabel(p Pane) string {
	if p.Agent == "" {
		return ""
	}
	return PaneAgentName(p)
}

// PaneDisplayName is the pane's title, agent, folder or id.
func PaneDisplayName(p Pane) string {
	if p.Title != "" {
		return p.Title
	}
	if p.Agent != "" {
		return capitalize(p.Agent)
	}
	if p.Cwd != "" {
		parts := strings.Split(p.Cwd, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if parts[i] != "" {
				return parts[i]
			}
		}
		return p.Cwd
	}
	return p.ID
}

// ShortCwd is the folder with the home folder as ~ ("" stays "").
func ShortCwd(cwd string) string {
	if cwd == "" {
		return ""
	}
	// Plain code: the Agents list asks for every row it builds.
	for _, homes := range [...]string{"/Users/", "/home/"} {
		if rest, ok := strings.CutPrefix(cwd, homes); ok {
			if i := strings.IndexByte(rest, '/'); i > 0 {
				return "~" + rest[i:]
			} else if i < 0 && rest != "" {
				return "~"
			}
		}
	}
	if cwd == "/root" || strings.HasPrefix(cwd, "/root/") {
		return "~" + cwd[len("/root"):]
	}
	return cwd
}

func normFoldFolder(folder string) string {
	s := strings.ReplaceAll(strings.TrimSpace(folder), `\`, "/")
	if s == "" || s == "/" {
		return s
	}
	if len(s) >= 2 && s[1] == ':' {
		drive := strings.ToLower(s[:1])
		rest := strings.TrimRight(s[2:], "/")
		if rest == "" {
			return drive + ":/"
		}
		return drive + ":" + rest
	}
	return strings.TrimRight(s, "/")
}

// foldSpaces makes the old herdr's workspace and Herdr Core's of the same
// name one, while its chats move from one to the other: the user sees one
// project, not two. A name Herdr Core holds more than once (an early move
// made a new workspace each time) folds too, unless they point to distinct
// folders (e.g. /work/api vs /personal/api, Discord: rocdeng). The one
// standing for them is Herdr Core's with the most tabs, in the place of the
// first of them.
func foldSpaces(in []Workspace) []Workspace {
	// Only on one machine: another machine's project of the same name is
	// another project. When workspaces with the same (machine, label) report
	// multiple distinct non-empty folders, fold by folder too so unrelated
	// projects never mix sessions.
	baseKey := func(w Workspace) string { return w.Machine + "\x00" + w.Label }
	folders := map[string]map[string]bool{}
	for _, w := range in {
		f := normFoldFolder(w.Folder)
		if f == "" {
			continue
		}
		b := baseKey(w)
		if folders[b] == nil {
			folders[b] = map[string]bool{}
		}
		folders[b][f] = true
	}
	key := func(w Workspace) string {
		b := baseKey(w)
		if len(folders[b]) > 1 {
			return b + "\x00" + normFoldFolder(w.Folder)
		}
		return b
	}
	core := map[string]bool{}
	for _, w := range in {
		if strings.HasPrefix(w.ID, "hc:") {
			core[key(w)] = true
		}
	}
	lead := map[string]int{}
	for i, w := range in {
		if !core[key(w)] {
			continue
		}
		j, ok := lead[key(w)]
		if !ok || strings.HasPrefix(w.ID, "hc:") && (!strings.HasPrefix(in[j].ID, "hc:") || w.TabCount > in[j].TabCount) {
			lead[key(w)] = i
		}
	}
	out := make([]Workspace, 0, len(in))
	at := map[string]int{}
	for _, w := range in {
		j, ok := lead[key(w)]
		if !ok {
			out = append(out, w)
			continue
		}
		k, seen := at[key(w)]
		if !seen {
			k = len(out)
			at[key(w)] = k
			out = append(out, in[j])
			out[k].Also, out[k].TabCount = nil, 0
		}
		out[k].TabCount += w.TabCount
		if out[k].Folder == "" && w.Folder != "" {
			out[k].Folder = w.Folder
		}
		if w.ID != out[k].ID {
			out[k].Also = append(out[k].Also, w.ID)
		}
	}
	return out
}

// SpaceOf is the workspace the tabs of workspace id show under, or nil.
func (s Snapshot) SpaceOf(id string) *Workspace {
	for i := range s.Workspaces {
		if s.Workspaces[i].Has(id) {
			return &s.Workspaces[i]
		}
	}
	return nil
}

// SpaceTabs is the tabs that show under ws: its own, then those of the
// workspaces folded into it.
func (s Snapshot) SpaceTabs(ws Workspace) []Tab {
	out := s.TabsOf(ws.ID)
	for _, id := range ws.Also {
		out = append(out, s.TabsOf(id)...)
	}
	return out
}

// WorkspaceFolder is ws's configured root directory, falling back to its
// first tab's first pane cwd only when the server didn't report one
// (Discord: humorce).
func (s Snapshot) WorkspaceFolder(ws Workspace) string {
	if ws.Folder != "" {
		return ws.Folder
	}
	if w := s.FindWorkspace(ws.ID); w != nil && w.Folder != "" {
		return w.Folder
	}
	if tabs := s.SpaceTabs(ws); len(tabs) > 0 {
		if panes := s.PanesOf(tabs[0].ID); len(panes) > 0 && panes[0].Cwd != "" {
			return panes[0].Cwd
		}
	}
	for _, p := range s.Panes {
		if ws.Has(p.WorkspaceID) && p.Cwd != "" {
			return p.Cwd
		}
	}
	return ""
}

// TabsOf is the workspace's tabs in herdr's order.
func (s Snapshot) TabsOf(workspaceID string) []Tab {
	var out []Tab
	for _, t := range s.Tabs {
		if t.WorkspaceID == workspaceID {
			out = append(out, t)
		}
	}
	return out
}

// PanesOf is the tab's panes.
func (s Snapshot) PanesOf(tabID string) []Pane {
	var out []Pane
	for _, p := range s.Panes {
		if p.TabID == tabID {
			out = append(out, p)
		}
	}
	return out
}

// FindPane returns the pane with id, or nil.
func (s Snapshot) FindPane(id string) *Pane {
	for i := range s.Panes {
		if s.Panes[i].ID == id {
			return &s.Panes[i]
		}
	}
	return nil
}

// FindTab returns the tab with id, or nil.
func (s Snapshot) FindTab(id string) *Tab {
	for i := range s.Tabs {
		if s.Tabs[i].ID == id {
			return &s.Tabs[i]
		}
	}
	return nil
}

// FindWorkspace returns the workspace with id, or the one it folded
// into, or nil.
func (s Snapshot) FindWorkspace(id string) *Workspace {
	return s.SpaceOf(id)
}

// PaneName is what to call a pane: its tab's name.
func PaneName(s Snapshot, p Pane) string {
	if t := s.FindTab(p.TabID); t != nil {
		return TabDisplayName(*t)
	}
	return PaneDisplayName(p)
}

var (
	genericLabel = lazyre.New(`(?i)^(\d+|tab \d+)$`)
	// A title that names only the agent, the shell or a path. On Windows a
	// pi run from PowerShell leaves the shell's own title up: the path to
	// powershell.exe, or a bare "powershell".
	genericTitle = lazyre.New(`(?i)^(lead mode is (on|off) for this conversation.*|<?lead-report>.*|claude( code)?|codex|pi|omp|agy|antigravity|opencode|amp|devin|hermes|codebuddy( code)?|π( - .*)?|zsh|bash|fish|sh|pwsh|powershell|cmd|~.*|/.*|[a-z]:\\.*|.*\.exe( .*)?)$`)
)

// ConversationTitle is the tab's name when someone gave it one, else the
// pane's, else the topic in the terminal title, else what the latest turn was about, else
// the tab's number. A tab nobody named has a number for a label ("3"):
// shown alone, it reads as nothing to do with the conversation.
func ConversationTitle(s Snapshot, p Pane) string {
	t := s.FindTab(p.TabID)
	if t == nil {
		return conversationTitle("", 0, false, p.Label, p.Title, p.TurnTitle, PaneDisplayName(p))
	}
	return conversationTitle(t.Label, t.Number, true, p.Label, p.Title, p.TurnTitle, PaneDisplayName(p))
}

// stripTitleLead removes leading whitespace and Claude Code's spinner/status
// glyphs (Braille frames, dingbat stars, bullets) while keeping emojis and
// punctuation that real omp/agy session titles start with (X: @Orz_C).
func isTitleLeadGlyph(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	if r >= 0x2800 && r <= 0x28FF {
		return true
	}
	switch r {
	case '✳', '✽', '✻', '✶', '✢', '✴', '✵', '✸', '✹', '✷', '∗', '✦', '✧',
		'·', '•', '●', '○', '◐', '◑', '◒', '◓', '★', '☆',
		'▪', '▫', '▸', '▹', '▶', '▷', '◆', '◇', '❖', '⏳', '⌛':
		return true
	}
	return false
}

func stripTitleLead(s string) string {
	return strings.TrimSpace(strings.TrimLeftFunc(s, isTitleLeadGlyph))
}

func conversationTitle(label string, number int, hasTab bool, paneLabel, title, turn, fallback string) string {
	label = strings.TrimSpace(label)
	if label != "" && !genericLabel.MatchString(label) && !IsPastePlaceholder(label) {
		return label
	}
	// The name someone gave the pane in herdr (X: @Orz_C).
	if paneLabel = strings.TrimSpace(paneLabel); paneLabel != "" && !IsPastePlaceholder(paneLabel) {
		return paneLabel
	}
	// Claude Code leads its title with a spinner glyph.
	title = stripTitleLead(title)
	if title != "" && !genericTitle.MatchString(title) && !IsPastePlaceholder(title) {
		return title
	}
	if turn = strings.TrimSpace(turn); turn != "" && !IsPastePlaceholder(turn) {
		return turn
	}
	if hasTab {
		return "Tab " + strconv.Itoa(number)
	}
	return fallback
}

var sessionTitleOnlyAgent = lazyre.New(`^π( - .*)?$`)

// SessionTitles is what the tab's agents named their sessions and latest
// turns, the lead pane first, without the tab's own label or a title that
// only names the agent or the shell: the names the rename dialog offers in
// a click.
func SessionTitles(s Snapshot, t Tab) []string {
	panes := s.PanesOf(t.ID)
	if lead := PrimaryPane(s, t); lead != nil {
		panes = append([]Pane{*lead}, panes...)
	}
	label := strings.TrimSpace(t.Label)
	seen := map[string]bool{}
	var out []string
	add := func(title string) {
		if title == "" || title == label || seen[title] || IsPastePlaceholder(title) || genericTitle.MatchString(title) || sessionTitleOnlyAgent.MatchString(title) {
			return
		}
		seen[title] = true
		out = append(out, title)
	}
	for _, p := range panes {
		// Claude Code leads its title with a spinner glyph.
		title := stripTitleLead(p.Title)
		add(title)
		add(strings.TrimSpace(p.TurnTitle))
	}
	return out
}

// LatestTask is the latest turn's topic when it says more than title.
func LatestTask(p Pane, title string) string {
	turn := strings.TrimSpace(p.TurnTitle)
	if turn != "" && turn != title {
		return turn
	}
	return ""
}

// NeedsYou is the agents waiting on the user, most urgent first.
func NeedsYou(s Snapshot) []Pane {
	nowMs := time.Now().UnixMilli()
	var out []Pane
	for _, p := range s.Panes {
		if p.Agent != "" && StatusNeedsYou(p.AgentStatus) && !p.IsSnoozed(nowMs) {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return CompareStatus(out[i].AgentStatus, out[j].AgentStatus) < 0 })
	return out
}

// PrimaryPane is the pane a tab shows: a root agent pane in the tab (not a
// child of another pane in the same tab, preferring one that is itself a
// parent), else a parent pane in the tab, else any agent pane, else the first.
func PrimaryPane(s Snapshot, t Tab) *Pane {
	var panes []*Pane
	for i := range s.Panes {
		if s.Panes[i].TabID == t.ID {
			panes = append(panes, &s.Panes[i])
		}
	}
	return primaryOf(panes)
}

// primaryOf is PrimaryPane's choice among a tab's panes, in the snapshot's
// order; nil for none.
func primaryOf(panes []*Pane) *Pane {
	if len(panes) == 0 {
		return nil
	}
	inTab := make(map[string]bool, len(panes))
	for _, p := range panes {
		inTab[p.ID] = true
	}
	var isParent map[string]bool
	for _, p := range panes {
		if p.Parent != "" && inTab[p.Parent] {
			if isParent == nil {
				isParent = map[string]bool{}
			}
			isParent[p.Parent] = true
		}
	}
	var rootAgent, parentPane, anyAgent *Pane
	for _, p := range panes {
		if p.Agent != "" && !inTab[p.Parent] {
			if isParent[p.ID] {
				return p
			}
			if rootAgent == nil {
				rootAgent = p
			}
		}
		if isParent[p.ID] && parentPane == nil {
			parentPane = p
		}
		if p.Agent != "" && anyAgent == nil {
			anyAgent = p
		}
	}
	if rootAgent != nil {
		return rootAgent
	}
	if parentPane != nil {
		return parentPane
	}
	if anyAgent != nil {
		return anyAgent
	}
	return panes[0]
}

// tabsPanes is the panes of each of s.Tabs (index for index), in the
// snapshot's order: one pass over the panes for every tab, where asking
// PrimaryPane tab by tab passes over them all for each (a herdr of 480
// agents spent most of an idle desktop's frames there).
func tabsPanes(s Snapshot) [][]*Pane {
	byTab := make(map[string][]*Pane, len(s.Tabs))
	for i := range s.Panes {
		p := &s.Panes[i]
		byTab[p.TabID] = append(byTab[p.TabID], p)
	}
	out := make([][]*Pane, len(s.Tabs))
	for i := range s.Tabs {
		out[i] = byTab[s.Tabs[i].ID]
	}
	return out
}

// Leads is PrimaryPane of each of s.Tabs (index for index), in one pass.
func Leads(s Snapshot) []*Pane {
	out := make([]*Pane, len(s.Tabs))
	for i, panes := range tabsPanes(s) {
		out[i] = primaryOf(panes)
	}
	return out
}

// Moving returns ids with moved put at offset among those inGroup, the rest
// left where they are. offset counts as tab.move does: before the item is
// taken out.
func Moving[T any](moved string, offset int, items []T, id func(T) string, inGroup func(T) bool) []T {
	var group []T
	from := -1
	for _, t := range items {
		if inGroup(t) {
			if id(t) == moved {
				from = len(group)
			}
			group = append(group, t)
		}
	}
	if from < 0 {
		return items
	}
	item := group[from]
	group = append(group[:from:from], group[from+1:]...)
	at := offset
	if offset > from {
		at = offset - 1
	}
	at = min(max(at, 0), len(group))
	group = append(group[:at:at], append([]T{item}, group[at:]...)...)
	out := make([]T, len(items))
	i := 0
	for k, t := range items {
		if inGroup(t) {
			out[k] = group[i]
			i++
		} else {
			out[k] = t
		}
	}
	return out
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

// TabMoveOffset is where tab.move should put moved so it lands as in order
// (the order shown). all is every tab of the space in herdr's order. ok is
// false when the order shown is the one it already has.
func TabMoveOffset(all []string, moved string, order []string) (int, bool) {
	at, from := indexOf(order, moved), indexOf(all, moved)
	if at < 0 || from < 0 {
		return 0, false
	}
	var before []string
	for _, id := range all {
		if indexOf(order, id) >= 0 {
			before = append(before, id)
		}
	}
	same := true
	for i, id := range before {
		if i >= len(order) || order[i] != id {
			same = false
			break
		}
	}
	if same {
		return 0, false
	}
	off := -1
	if at+1 < len(order) {
		off = indexOf(all, order[at+1])
	} else if at > 0 {
		off = indexOf(all, order[at-1]) + 1
	}
	if off < 0 {
		return 0, false
	}
	return off, true
}

// AgentKind is an agent a new tab can start; the value is its command.
type AgentKind string

// AgentKindInfo names an AgentKind.
type AgentKindInfo struct {
	Kind  AgentKind
	Title string
}

// AgentKinds is the agents a new tab can start, in menu order. omp
// (oh-my-pi) keeps pi's session files, so its chat is read as pi's.
var AgentKinds = []AgentKindInfo{{"claude", "Claude Code"}, {"codex", "Codex"}, {"pi", "pi"}, {"omp", "omp"}, {"amp", "Amp"}, {"opencode", "OpenCode"}, {"devin", "Devin"}, {"hermes", "Hermes"}, {"agy", "Antigravity"}, {"grok", "Grok Build"}, {"codebuddy", "CodeBuddy Code"}}

// InstalledKinds is AgentKinds narrowed to the ones installed (State.Installed);
// every kind when installed is nil (unknown) or names none of them.
func InstalledKinds(installed []AgentKind) []AgentKindInfo {
	if installed == nil {
		return AgentKinds
	}
	out := make([]AgentKindInfo, 0, len(AgentKinds))
	for _, k := range AgentKinds {
		if slices.Contains(installed, k.Kind) {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return AgentKinds
	}
	return out
}

// RestartErrorMessage words a restart-agent error.
func RestartErrorMessage(code, detail, name string) string {
	switch code {
	case "quit_timeout":
		return "Timed out waiting for " + name + " to exit. Check the terminal before retrying."
	case "start_failed":
		if detail != "" {
			return name + " quit but didn't open again: " + detail
		}
		return name + " quit but didn't open again."
	case "no_agent_session":
		return name + " has no session to open again yet."
	case "unsupported_agent":
		return name + " can't be restarted from here."
	case "pane_not_found":
		return "This pane is no longer open."
	}
	if detail != "" {
		return detail
	}
	return "The restart didn't work."
}

// FirstString is the first string under key anywhere in a decoded value.
func FirstString(key string, v any) string {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s := FirstString(key, e); s != "" {
				return s
			}
		}
	case map[string]any:
		if s, ok := x[key].(string); ok {
			return s
		}
		// Object.values order is insertion order; Go maps have none, so
		// visit keys sorted for a stable answer.
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s := FirstString(key, x[k]); s != "" {
				return s
			}
		}
	}
	return ""
}

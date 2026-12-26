package acpsession

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-compact-guard.ts. The Context Window a user sets on a Claude Code
// model reaches the agent as CLAUDE_CODE_AUTO_COMPACT_WINDOW and in its
// session's settings (ClaudeCodeSessionMeta), and Claude Code compacts there
// itself, within a turn too. A thread with 200K set still grew to 305,922
// tokens without compacting (Discord: xiaoyumuxi), so Alma holds the line
// as well: once the agent's context has reached the set window, the next
// prompt is preceded by /compact.
//
// Other agents (Antigravity, Codex, DeepSeek Harness…) get no such
// variable, and a window set on their model was never held: a thread read
// 362,688 of a 256,000 window (Discord: xiaoyumuxi). Their window comes as
// SessionConfig.CompactWindow, and past it the agent's own compact command
// goes first when it advertises one (/compact, Gemini's /compress), else
// the session is dropped and not resumed, so the next turn starts afresh
// and replays the thread within the replay budget.

// CompactAt is the share of the set window at which Alma compacts first.
const CompactAt = 0.9

// UsedOf is acpUsedOf: usage_update.used, 0 included.
func UsedOf(update map[string]any) (int, bool) {
	if update == nil || update["sessionUpdate"] != "usage_update" {
		return 0, false
	}
	f, ok := update["used"].(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	return int(math.Floor(f)), true
}

var compactWindowRe = lazyre.New(`^(\d+(?:\.\d+)?)\s*([kKmM]?)$`)

// CompactWindowOf is acpCompactWindowOf: CLAUDE_CODE_AUTO_COMPACT_WINDOW in
// the agent's env, with k/M suffixes.
func CompactWindowOf(env map[string]*string) (int, bool) {
	v, ok := env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]
	if !ok || v == nil {
		return 0, false
	}
	m := compactWindowRe.FindStringSubmatch(strings.ReplaceAll(jsTrim(*v), "_", ""))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	switch m[2] {
	case "k", "K":
		n *= 1000
	case "m", "M":
		n *= 1000000
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 1000 || n > ImplausibleWindow {
		return 0, false
	}
	return int(math.Floor(n)), true
}

// CompactDue is acpCompactDue.
func CompactDue(used int, window int) bool {
	return window > 0 && float64(used) >= float64(window)*CompactAt
}

// noteContextUsed keeps the agent's last usage_update.used.
func (s *Session) noteContextUsed(update map[string]any) {
	if used, ok := UsedOf(update); ok {
		s.mu.Lock()
		s.ctxUsed, s.ctxUsedOK = used, true
		s.mu.Unlock()
	}
}

// CompactWindowFor is acpCompactWindowFor: the window set on the model,
// for any agent; else the Claude Code variable.
func CompactWindowFor(cfg SessionConfig) (int, bool) {
	if w := cfg.CompactWindow; w >= 1000 && w <= ImplausibleWindow {
		return w, true
	}
	return CompactWindowOf(cfg.APIProviderEnv)
}

// CompactCommand is acpCompactCommand: /compact for Claude Code and any
// agent that advertises it, /compress for one that advertises that, ""
// when the agent has neither.
func CompactCommand(isClaudeCode bool, commands []AvailableCommand) string {
	if isClaudeCode {
		return "/compact"
	}
	has := map[string]bool{}
	for _, c := range commands {
		has[strings.ToLower(jsTrim(strings.TrimPrefix(c.Name, "/")))] = true
	}
	switch {
	case has["compact"]:
		return "/compact"
	case has["compress"]:
		return "/compress"
	}
	return ""
}

// compactDueFor: the session's agent holds more than the window set in cfg.
func (s *Session) compactDueFor(cfg SessionConfig) bool {
	window, ok := CompactWindowFor(cfg)
	if !ok {
		return false
	}
	s.mu.Lock()
	used, have := s.ctxUsed, s.ctxUsedOK
	s.mu.Unlock()
	return have && CompactDue(used, window)
}

func (s *Session) compactCmd() string {
	return CompactCommand(IsClaudeCodeAcp(s.Config.Command, s.Config.Args), s.AvailableCommands())
}

// compactCommand is the command to send before the next prompt ("" when
// none is due or the agent has none).
func (s *Session) compactCommand() string {
	if !s.compactDueFor(s.Config) {
		return ""
	}
	return s.compactCmd()
}

// needsFresh: past the window set in cfg with no compact command, so only
// a fresh session shrinks the agent's context.
func (s *Session) needsFresh(cfg SessionConfig) bool {
	return s.compactDueFor(cfg) && s.compactCmd() == ""
}

// compactFirst sends cmd (/compact) as a guarded prompt of its own; false
// when the turn was stopped meanwhile, so its prompt is not sent.
func (m *Manager) compactFirst(ctx context.Context, s *Session, send func(sid, text string) (*jsjson.Object, error), sid, cmd string) bool {
	m.d.Log("[ACP] Context passed the window set on the model; %s before the prompt (%s)", cmd, s.Key)
	if _, err := m.Prompt(ctx, s, sid, func() (any, error) { return send(sid, cmd) }); err != nil {
		m.d.Log("[ACP] %s before the prompt failed: %v", cmd, err)
	}
	return ctx.Err() == nil
}

package herdr

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// agyPrompted are the agyCommands that are no panel of agy's: they go to the
// model as the person's message, or end the session.
var agyPrompted = map[string]bool{
	"goal": true, "compact": true, "schedule": true, "browser": true, "plan": true, "grill-me": true,
	"teamwork": true, "learn": true, "boost": true, "clear": true, "exit": true, "logout": true,
}

// AgyLocalCommand is the name of the command of agy's own that message
// types, "" when it isn't one: /skills, /usage, /context… only draw on
// agy's screen, and its transcript has nothing of them, so the chat stayed
// as it was, as if nothing had been sent (X: @_Orion0o).
func (p ChatPane) AgyLocalCommand(message string) string {
	if SlashAgent(p.Agent, p.SessionAgent) != "agy" {
		return ""
	}
	m := reLocalCommand.FindStringSubmatch(strings.TrimSpace(message))
	if m == nil {
		return ""
	}
	name := strings.ToLower(m[1])
	if agyPrompted[name] {
		return ""
	}
	for _, c := range agyCommands {
		if c.Name == name {
			return name
		}
	}
	return ""
}

// LocalCommand is the name of a command the agent runs itself and keeps out
// of its transcript, "" when message isn't one: the chat shows it instead.
func (p ChatPane) LocalCommand(message string) string {
	if name := p.ClaudeLocalCommand(message); name != "" {
		return name
	}
	return p.AgyLocalCommand(message)
}

var (
	// A row of agy's panel of tasks, subagents, and swarm status at work:
	// "● Agent(self: S5 Shell Runner)  Blocked · Bash · 6s", "↓ 1 more".
	reAgyWorkRow = lazyre.New(`^(?:[●○◉◌•]\s|[↑↓]\s+\d+\s+more\b)`)
	// agy's status at the right edge of its last row, nothing left of it:
	// "accept-edits · Gemini Neon · xhigh".
	reAgyStatusRow = lazyre.New(`^\s{20,}\S.*\s·\s`)
)

// AgyPanel is what agy shows under its input box for a command of its own,
// "" when nothing is there:
//
//	────────────────────
//	>
//	────────────────────
//	Skills
//	29 skills
//
//	Create new skills
//	  Workspace: ~/…/.agents/skills/{skill_name}/SKILL.md
//
// Its footer, its status row and its list of running tasks are no panel, and
// a dialog that asks (the quota limit's, /model's list) is a question the
// chat shows as one.
func AgyPanel(screen string) string {
	lines := blankHcNotes(strings.Split(strings.ReplaceAll(PromptStripAnsi(screen), "\r", ""), "\n"))
	bottom := agyInputBox(lines)
	if bottom < 0 {
		return ""
	}
	rest := lines[bottom+1:]
	// The tasks at work are between the box and the next rule.
	for i, l := range rest {
		if !isRule(trimFrame(l)) {
			continue
		}
		if agyWorkRows(rest[:i]) {
			rest = rest[i+1:]
		}
		break
	}
	var out []string
	for _, l := range rest {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if l == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && (out[len(out)-1] == "" || agyFootRow(out[len(out)-1])) {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	if ScreenDialog(screen) && ParsePrompt(PromptStripAnsi(screen)) != nil {
		return ""
	}
	return strings.Join(out, "\n")
}

// agyFootRow: l is under a panel, not of it: agy's footer, its status, or
// the keys the panel takes, which the chat can't press.
func agyFootRow(l string) bool {
	t := trimFrame(l)
	return reAgyFooter.MatchString(t) || reAgyKeys.MatchString(t) || reAgyStatusRow.MatchString(l) ||
		rePromptHint.MatchString(reParen.ReplaceAllString(t, ""))
}

// agyInputBox is the row of the bottom edge of agy's input box, -1 without
// one: the lowest prompt row between two rules of one width, its draft's
// further rows set in under it. A message sent earlier has a rule above it
// too, but the reply that follows starts at the edge.
func agyInputBox(lines []string) int {
	for b := len(lines) - 1; b > 0; b-- {
		edge := trimFrame(lines[b])
		if !isRule(edge) {
			continue
		}
		for t := b - 1; t >= 0 && b-t <= 12; t-- {
			top := trimFrame(lines[t])
			if !isRule(top) {
				continue
			}
			if utf8.RuneCountInString(top) == utf8.RuneCountInString(edge) && agyDraftRows(lines[t+1:b]) {
				return b
			}
			break
		}
	}
	return -1
}

// agyDraftRows: rows are an input box's, a prompt and what is typed after it.
func agyDraftRows(rows []string) bool {
	if len(rows) == 0 || !isPromptRow(trimFrame(rows[0])) {
		return false
	}
	for _, r := range rows[1:] {
		if strings.TrimSpace(r) != "" && !strings.HasPrefix(r, " ") {
			return false
		}
	}
	return true
}

// agyWorkRows: every row with something on it is a task or a subagent at work.
func agyWorkRows(rows []string) bool {
	n := 0
	for _, r := range rows {
		t := trimFrame(r)
		if t == "" {
			continue
		}
		if !reAgyWorkRow.MatchString(t) {
			return false
		}
		n++
	}
	return n > 0
}

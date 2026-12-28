package herdr

import (
	"fmt"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// What a push says a blocked agent waits for (prompt.ts alertAsk), and
// Codex's yes/no list as one the phone can answer (numberedPrompt).

// askS is jsS inside a class of its own.
var askS = jsS[1 : len(jsS)-1]

var (
	askCursorRe   = lazyre.New(`^` + jsS + `*│?` + jsS + `*[❯›]` + jsS + `*\d+\.` + jsS)
	askFirstYesRe = lazyre.New(`^` + jsS + `*│?` + jsS + `*(?:[❯›]` + jsS + `*)?1\.` + jsS + `+Yes\b`)
	askYesRe      = lazyre.New(`^Yes\b`)
	askNoRe       = lazyre.New(`^No\b`)
	askLeaveRe    = lazyre.New(`^(?:Yes|Approve)\b`)
	askRefuseRe   = lazyre.New(`^(?:No|Deny)\b`)
	askCodexNoRe  = lazyre.New(`\bNo, and tell Codex\b`)
	askCodexRe    = lazyre.New(`^` + jsS + `*Would you like to\b`)
	askDestRe     = lazyre.New(`^Destination:` + jsS + `*(` + jsDot + `*)$`)
	askSkipRe     = lazyre.New(`^(?:Environment|Description): `)
	askAgyCallRe  = lazyre.New(`^` + jsS + `*┃` + jsS + `*●` + jsS + `+([^` + askS + `]` + jsDot + `*)$`)
	askOtherRe    = lazyre.New(`^(?:Chat about this|Skip|Write-in)\b`)
	askBestRe     = lazyre.New(`^\(Recommended\)` + jsS + `*`)
	askOneOfOneRe = lazyre.New(`^Question 1/1: `)
	askDangerRe   = lazyre.New(`^(?:Dangerous|Critical)\b`)
	askShellRe    = lazyre.New(`(?i)\b(?:command|bash|shell|powershell)\b`)
	askPanelRe    = lazyre.New(`(?i)^(?:Bash|PowerShell|Shell)\b` + jsDot + `*\bcommand\b`)
	askLeaveForRe = lazyre.New(`^Requesting permission for:?$`)
	askCommandRe  = lazyre.New(`\bcommand\b`)
	// askBlindRe: a question that doesn't say what it is about.
	askBlindRe = lazyre.New(`(?i)\bproceed\?|\bthis (?:command|content|file|tool|action|operation|request|connection)\b|^Allow tool\b`)

	askLoginRe = lazyre.New(`://[^/:@` + askS + `]+:[^/@` + askS + `]+@`)
	askKeyRe   = lazyre.New(`\b(?:[spr]k[-_]|gh[opsu]_|github_pat_|glpat-|xox[abprs]-|AKIA|AIza)[-_A-Za-z0-9]{12,}`)
	askTokenRe = lazyre.New(`(?i)(\bbearer` + jsS + `+|(?:token|api[_-]?key|secret|password|passwd)["']?[=:]` + jsS + `*|` + jsS + `--?[\w-]*(?:token|key|secret|password|passwd)` + jsS + `+)(["']?)[^"'$` + askS + `][^"'` + askS + `]{7,}`)
)

const (
	// Characters of the command, of what it is for, and of the whole line.
	askWhat = 90
	askWhy  = 60
	askAll  = 160
)

// numberedPrompt is ParsePermissionPrompt's question where the rows above
// don't read it: Codex's `›` list, with blank rows between the command and
// the choices and a choice that takes two rows, and Claude Code's in a
// narrow pane. agy's `>` list has none: nobody has tried moving its cursor
// and pressing Enter in one go, and a lost key there would turn Deny into
// Allow.
func numberedPrompt(lines []string, p *pendingPrompt) *PermissionPrompt {
	if len(p.options) == 0 || p.options[0].number != "1" || !askYesRe.MatchString(p.options[0].label) || !hasOption(p, askNoRe) {
		return nil
	}
	cursor, one := false, -1
	for i, l := range lines {
		cursor = cursor || askCursorRe.MatchString(l)
		if askFirstYesRe.MatchString(l) {
			one = i
		}
	}
	if !cursor || one < 1 {
		return nil
	}
	fits := func(k int) bool { return len(strings.Join(lines[k:], "\n")) <= permissionScreenMax }
	from := max(0, one-20)
	for from < one-1 && !fits(from) {
		from++
	}
	if !fits(from) {
		return nil
	}
	screen := strings.Join(lines[from:], "\n")
	again := parsePrompt(screen)
	if again == nil || again.question == nil || *again.question != *p.question || len(again.options) != len(p.options) {
		return nil
	}
	for i, o := range again.options {
		if o.number != p.options[i].number || o.label != p.options[i].label {
			return nil
		}
	}
	return &PermissionPrompt{Question: *p.question, Screen: screen}
}

func hasOption(p *pendingPrompt, re *lazyre.Regexp) bool {
	for _, o := range p.options {
		if re.MatchString(o.label) {
			return true
		}
	}
	return false
}

func askFlat(s string) string { return strings.Join(strings.FieldsFunc(s, jsonx.IsJSSpace), " ") }

func askCut(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return strings.TrimRightFunc(string(rs[:n-1]), jsonx.IsJSSpace) + "…"
}

// hideSecrets takes the keys and passwords out of s, which a lock screen
// shows to whoever stands there.
func hideSecrets(s string) string {
	s = askLoginRe.ReplaceAllString(s, "://•••@")
	s = askKeyRe.ReplaceAllString(s, "•••")
	return askTokenRe.ReplaceAllString(s, "${1}${2}•••")
}

// askOf is "Run: rm -rf build (Dangerous rm operation …)"; of a command
// whose start is off the screen (clipped), the end.
func askOf(verb, what, why string, clipped bool) string {
	w := hideSecrets(askFlat(what))
	if clipped {
		rs := []rune(w)
		w = "…" + strings.TrimLeftFunc(string(rs[max(0, len(rs)-askWhat+1):]), jsonx.IsJSSpace)
	} else {
		w = askCut(w, askWhat)
	}
	if y := askCut(hideSecrets(askFlat(why)), askWhy); y != "" {
		return verb + ": " + w + " (" + y + ")"
	}
	return verb + ": " + w
}

// askRows puts one command's rows together: a row the terminal ended at a
// "/" goes on in the next without a space.
func askRows(rows []string) string {
	s := ""
	for _, r := range rows {
		if s != "" && !strings.HasSuffix(s, "/") {
			s += " "
		}
		s += r
	}
	return s
}

func askWith(question, what string) string {
	if w := askCut(hideSecrets(askFlat(what)), askWhat); w != "" {
		return question + " (" + w + ")"
	}
	return question
}

// codexAsk reads Codex's "Would you like to run the following command?":
// what it runs or which files it changes, and the reason it gives. "" for
// another agent's screen.
func codexAsk(lines []string) string {
	one := -1
	for i, l := range lines {
		if askFirstYesRe.MatchString(l) {
			one = i
		}
	}
	if one < 1 || !askCodexNoRe.MatchString(askFlat(strings.Join(lines[one:], " "))) {
		return ""
	}
	head := -1
	for i := one - 1; i >= max(0, one-60); i-- {
		if askCodexRe.MatchString(lines[i]) {
			head = i
			break
		}
	}
	if head < 0 {
		// Taller than the pane: the end of what it asks about.
		end := one
		for end > 0 && jsTrim(lines[end-1]) == "" {
			end--
		}
		from := end
		for from > 0 && jsTrim(lines[from-1]) != "" {
			from--
		}
		var rows []string
		for _, l := range lines[from:end] {
			t := jsTrim(l)
			if strings.HasPrefix(t, "Destination:") {
				return ""
			}
			rows = append(rows, t)
		}
		if len(rows) == 0 {
			return ""
		}
		return askOf("Run", askRows(rows), "", true)
	}
	i := head
	var question, why, command, files []string
	for ; i < one && jsTrim(lines[i]) != ""; i++ {
		question = append(question, lines[i])
	}
	part := ""
	for ; i < one; i++ {
		t := jsTrim(lines[i])
		to := askDestRe.FindStringSubmatch(t)
		switch {
		case part == "command":
			if t != "" {
				command = append(command, t)
			}
		case strings.HasPrefix(t, "$ "):
			part = "command"
			command = append(command, jsTrim(t[2:]))
		case strings.HasPrefix(t, "Reason: "):
			part = "why"
			why = append(why, t[len("Reason: "):])
		case to != nil:
			part = "file"
			files = append(files, to[1])
		case t == "" || askSkipRe.MatchString(t):
			part = ""
		case part == "why":
			why = append(why, t)
		case part == "file":
			files[len(files)-1] += t
		}
	}
	reason := strings.Join(why, " ")
	if len(command) > 0 {
		return askOf("Run", askRows(command), reason, false)
	}
	if len(files) > 0 {
		var names []string
		for _, f := range files {
			if n := f[strings.LastIndexAny(f, `/\`)+1:]; n != "" {
				names = append(names, n)
			}
		}
		more := ""
		if len(names) > 3 {
			more = fmt.Sprintf(" and %d more", len(names)-3)
			names = names[:3]
		}
		return askOf("Edit", strings.Join(names, ", ")+more, reason, false)
	}
	return askWith(askFlat(strings.Join(question, " ")), reason)
}

func askNotTip(ss []string) string {
	for _, s := range ss {
		if !strings.HasPrefix(s, "Tip:") {
			return s
		}
	}
	return ""
}

// AlertAsk is what a blocked agent waits for, in the one line a
// notification has: the command and what it is for ("Run: git push --force
// (Publish the fix)"), the files, or the question with its choices. "Do you
// want to proceed?" alone could only be answered by opening the terminal
// (X: @keyse_as). "" when the screen asks nothing this can read.
func AlertAsk(screen string) string {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, jsonx.IsJSSpace)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if h := AgyApprovalRow(lines); h >= 0 {
		// A subagent's: "┃ self needs approval for Bash", "┃ ● Bash(touch a)".
		for i := h - 1; i >= max(0, h-12); i-- {
			if m := askAgyCallRe.FindStringSubmatch(lines[i]); m != nil {
				return askOf("Allow", m[1], "", false)
			}
		}
		return ""
	}
	if s := codexAsk(lines); s != "" {
		return s
	}
	p := parsePrompt(strings.Join(lines, "\n"))
	if p == nil || p.question == nil {
		return ""
	}
	question := askFlat(*p.question)
	if question == "" {
		return ""
	}
	if !hasOption(p, askLeaveRe) || !hasOption(p, askRefuseRe) {
		var choices []string
		for i, o := range p.options {
			if !isFreeText(p, i) && !askOtherRe.MatchString(o.label) {
				choices = append(choices, askCut(askFlat(askBestRe.ReplaceAllString(o.label, "")), 30))
			}
		}
		q := askCut(askOneOfOneRe.ReplaceAllString(question, ""), askAll-40)
		return askCut(jsTrim(q+" "+strings.Join(choices, " / ")), askAll)
	}
	c := p.context
	if c == nil || !askBlindRe.MatchString(question) {
		return askCut(question, askAll)
	}
	about := askNotTip(c.detail)
	why := about
	for _, n := range c.notes {
		if askDangerRe.MatchString(n) {
			why = n
			break
		}
	}
	if c.command != nil && jsTrim(*c.command) != "" {
		verb := "Run"
		if c.title != "" && !askShellRe.MatchString(c.title) {
			verb = c.title
		}
		return askOf(verb, *c.command, why, c.clipped)
	}
	var rows, shown []string
	if c.raw != nil {
		for _, r := range strings.Split(*c.raw, "\n") {
			if r = askFlat(r); strings.HasPrefix(r, "Tip:") {
				continue
			}
			rows = append(rows, r)
			if r != "" && r != "Command:" {
				shown = append(shown, r)
			}
		}
	}
	for i, r := range rows {
		if !askLeaveForRe.MatchString(r) || !askCommandRe.MatchString(question) {
			continue
		}
		var what []string
		reason, over := "", false
		for _, r := range rows[i+1:] {
			said := strings.HasPrefix(r, "Reason:")
			if said && reason == "" {
				reason = r[len("Reason:"):]
			}
			if over = over || said || r == ""; !over {
				what = append(what, r)
			}
		}
		if len(what) > 0 {
			return askOf("Run", strings.Join(what, " "), reason, false)
		}
		break
	}
	if len(shown) > 1 && askPanelRe.MatchString(shown[0]) {
		// The panel without its rules (Windows): the command, then what it is for.
		what, said := shown[1:], ""
		if len(what) > 1 {
			what, said = what[:len(what)-1], what[len(what)-1]
		}
		return askOf("Run", strings.Join(what, " "), said, false)
	}
	if c.clipped {
		return askCut(question, askAll)
	}
	if about == "" {
		about = c.title
	}
	if about == "" && len(shown) > 0 {
		about = shown[0]
	}
	return askWith(askCut(question, askAll), about)
}

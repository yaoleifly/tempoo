package herdr

// The new shell's screen in electron/herdr/prompt.ts (shellQuestion,
// commandNotFound, looksLikeShellPrompt) and core-source.ts's shellQuote,
// for agent.start. JavaScript's /i folds ASCII letters only here (the
// patterns are ASCII), so lines are matched lowercased instead of with
// Go's (?i), which would let K (Kelvin) be a k and ſ an s.

import (
	"regexp"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	lineBreak          = lazyre.New(`\r?\n`)
	shellAsksRe        = lazyre.New(`(\[(y/n|yes/no)\]|\((y/n|yes/no)\))` + jsS + `*[:?]?$`)
	shellPromptEnd     = lazyre.New(`[%$#>❯➜λ»→✗)\]]$`)
	shellPromptHead    = lazyre.New(`^[➜❯→λ]` + jsS)
	shellPromptBox     = lazyre.New(`^[╰└┕┗][─━-]{1,4}$`)
	shellPlainWord     = lazyre.New(`^[\w@%+=:,./-]+$`)
	trailingPromptEnd  = lazyre.New(`[%$#>❯➜λ»→✗]$`)
	trailingWinPrompt  = lazyre.New(`^(?:PS )?[A-Za-z]:\\.*>$`)
	boxPromptBottom    = lazyre.New(`^[╰└┕┗]`)
	boxPromptMid       = lazyre.New(`^[│┃├┝┠┣]`)
	boxPromptTop       = lazyre.New(`^[╭┌┍┏]`)
	barePromptSymbol   = lazyre.New(`^[❯➜λ»→$%#>]$`)
	startErrorLineRe   = lazyre.New(`^(?:(?:fatal` + jsS + `+)?error|fatal|panic|uncaught(?:` + jsS + `+\w+)?|[a-z_][a-z0-9_]*(?:error|exception)|dyld\[\d+\])(?:` + jsS + `*\[[^\]]+\])?:` + jsS + `+\S`)
	runtimeFooterRe    = lazyre.New(`^(?:bun|node\.js)` + jsS + `+v\d+\.\d+`)
	stackFrameRe       = lazyre.New(`^at` + jsS + `+\S.*:\d+(?::\d+)?\)?$`)
	caretLineRe        = lazyre.New(`^[\^~]+$`)
	boxRuleRe          = lazyre.New(`^(?:[─━═┄┅┈┉╭╮╰╯┌┐└┘├┤┬┴┼│┃]|` + jsS + `)+$`)
	jsSpaceSplitRe     = lazyre.New(jsS + `+`)
)

// lastLine is the bottom line a screen shows: where a shell's cursor is
// when it waits.
func lastLine(screen string) string {
	rows := lineBreak.Split(screen, -1)
	for i, l := range rows {
		rows[i] = strings.TrimRightFunc(l, jsonx.IsJSSpace)
	}
	for len(rows) > 0 && jsTrim(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		return ""
	}
	return rows[len(rows)-1]
}

// ShellQuestion is shellQuestion: a yes/no question a shell's startup waits
// on ("[oh-my-zsh] Would you like to update? [Y/n]"). It reads one key, so
// a command typed at it loses its first letter ("laude: command not
// found"). The question; "" for none.
func ShellQuestion(screen string) string {
	line := jsTrim(lastLine(screen))
	if shellAsksRe.MatchString(asciiLower(line)) {
		return line
	}
	return ""
}

// CommandNotFound is commandNotFound: the lines where the shell says it has
// no command ("zsh: command not found: pi", "pi: command not found",
// fish's "Unknown command", PowerShell's and cmd's "is not recognized").
func CommandNotFound(screen, command string) []string {
	esc := regexp.QuoteMeta(asciiLower(command))
	said := []*regexp.Regexp{
		regexp.MustCompile(`command not found:` + jsS + `*` + esc + `\b`),
		regexp.MustCompile(`\b` + esc + `:` + jsS + `*(command )?not found\b`),
		regexp.MustCompile(`unknown command:?` + jsS + `*['"]?` + esc + `\b`),
		regexp.MustCompile(`['"]` + esc + `['"] is not recognized`),
		regexp.MustCompile(`\b` + esc + `\b` + jsDot + `*\bis not recognized as (the name|an internal)`),
	}
	out := []string{}
	for _, l := range lineBreak.Split(screen, -1) {
		r := jsTrim(l)
		if r == "" {
			continue
		}
		low := asciiLower(r)
		for _, re := range said {
			if re.MatchString(low) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

var argConflictRE = lazyre.New(`^error:` + jsS + `+the argument` + jsS + `+.+\bcannot be used with\b`)

// ArgConflict returns lines where a CLI (such as codex via clap) rejected
// mutually exclusive launch flags, joining the immediately following non-empty
// line when an 80-column PTY wraps after "with".
func ArgConflict(screen string) []string {
	lines := lineBreak.Split(screen, -1)
	out := []string{}
	for i := 0; i < len(lines); i++ {
		r := jsTrim(lines[i])
		if r == "" {
			continue
		}
		low := asciiLower(r)
		if !argConflictRE.MatchString(low) {
			continue
		}
		if strings.HasSuffix(low, "with") {
			for j := i + 1; j < len(lines); j++ {
				if next := jsTrim(lines[j]); next != "" {
					r += " " + next
					break
				}
			}
		}
		out = append(out, r)
	}
	return out
}

// LooksLikeShellPrompt is looksLikeShellPrompt: whether the bottom line
// ends like a shell's prompt (`%`, `$`, `❯`, `➜ dir`, `╰─`…).
func LooksLikeShellPrompt(screen string) bool {
	line := jsTrim(lastLine(screen))
	return shellPromptEnd.MatchString(line) || shellPromptHead.MatchString(line) || shellPromptBox.MatchString(line)
}

func nonEmptyTrimmedLines(screen string) []string {
	out := []string{}
	for _, l := range lineBreak.Split(screen, -1) {
		if r := jsTrim(l); r != "" {
			out = append(out, r)
		}
	}
	return out
}

func isTrailingPrompt(line, beforeLast string) bool {
	if line == "" {
		return false
	}
	if beforeLast != "" && line == beforeLast {
		return true
	}
	if trailingWinPrompt.MatchString(line) {
		return true
	}
	if shellPromptBox.MatchString(line) || shellPromptHead.MatchString(line) {
		return true
	}
	if trailingPromptEnd.MatchString(line) {
		return !(strings.HasSuffix(line, ">") && strings.Contains(line, "<"))
	}
	return false
}

func containsCommandWord(tail, kind string) bool {
	if kind == "" {
		return false
	}
	for _, tok := range jsSpaceSplitRe.Split(tail, -1) {
		if tok == kind {
			return true
		}
	}
	return false
}

func isEchoedCommand(line, beforeLast, kind string, requireKind bool) bool {
	if beforeLast == "" || !strings.HasPrefix(line, beforeLast) {
		return false
	}
	rawTail := line[len(beforeLast):]
	tail := jsTrim(rawTail)
	if tail == "" {
		return false
	}
	hasSep := rawTail != tail
	if requireKind {
		return containsCommandWord(tail, kind)
	}
	return hasSep || containsCommandWord(tail, kind)
}

func isStartErrorLine(line string) bool {
	return startErrorLineRe.MatchString(asciiLower(line))
}

func isStartNoiseLine(line string) bool {
	low := asciiLower(line)
	return runtimeFooterRe.MatchString(low) || stackFrameRe.MatchString(line) || caretLineRe.MatchString(line) || boxRuleRe.MatchString(line)
}

type startOutput struct {
	lines            []string
	returnedToPrompt bool
	unchanged        bool
	lastRaw          string
}

func extractStartOutput(before, after, kind string) startOutput {
	all := nonEmptyTrimmedLines(after)
	if len(all) == 0 {
		return startOutput{}
	}
	lastRaw := all[len(all)-1]
	beforeLines := nonEmptyTrimmedLines(before)
	beforeLast := ""
	if len(beforeLines) > 0 {
		beforeLast = beforeLines[len(beforeLines)-1]
	}

	k := 0
	for k < len(beforeLines) && k < len(all) && beforeLines[k] == all[k] {
		k++
	}
	if k == len(all) {
		return startOutput{unchanged: true, lastRaw: lastRaw}
	}

	start := k
	if k > 0 {
		if isEchoedCommand(all[start], beforeLast, kind, false) {
			start++
		}
	} else if beforeLast != "" {
		for i := len(all) - 1; i >= 0; i-- {
			if isEchoedCommand(all[i], beforeLast, kind, true) {
				start = i + 1
				break
			}
		}
	}

	output := append([]string(nil), all[start:]...)
	returnedToPrompt := false
	if len(output) > 0 && isTrailingPrompt(output[len(output)-1], beforeLast) {
		popped := output[len(output)-1]
		output = output[:len(output)-1]
		returnedToPrompt = true
		if boxPromptBottom.MatchString(popped) {
			for len(output) > 0 && boxPromptMid.MatchString(output[len(output)-1]) {
				output = output[:len(output)-1]
			}
			if len(output) > 0 && boxPromptTop.MatchString(output[len(output)-1]) {
				output = output[:len(output)-1]
			}
		} else if len(beforeLines) >= 2 && barePromptSymbol.MatchString(popped) {
			prevBefore := beforeLines[len(beforeLines)-2]
			if len(output) > 0 {
				top := output[len(output)-1]
				if !isStartErrorLine(top) && (top == prevBefore || strings.HasPrefix(top, prevBefore+" ")) {
					output = output[:len(output)-1]
				}
			}
		}
	}
	return startOutput{lines: output, returnedToPrompt: returnedToPrompt, lastRaw: lastRaw}
}

// StartReturnedToShell is startReturnedToShell: whether a typed agent command
// has already printed output and returned to a shell prompt.
func StartReturnedToShell(before, after, kind string) bool {
	out := extractStartOutput(before, after, kind)
	return !out.unchanged && out.returnedToPrompt && len(out.lines) > 0
}

// StartFailureDetail is startFailureDetail: best single-line summary of why
// kind failed to start, skipping the trailing shell prompt, stack frames, and
// runtime version footers, and preferring an explicit error headline.
func StartFailureDetail(before, after, kind string) string {
	out := extractStartOutput(before, after, kind)
	if out.unchanged {
		return out.lastRaw
	}
	if len(out.lines) == 0 {
		return ""
	}
	for i := len(out.lines) - 1; i >= 0; i-- {
		if isStartErrorLine(out.lines[i]) {
			return out.lines[i]
		}
	}
	for i := len(out.lines) - 1; i >= 0; i-- {
		if !isStartNoiseLine(out.lines[i]) {
			return out.lines[i]
		}
	}
	return out.lines[len(out.lines)-1]
}

// shellQuote is core-source.ts shellQuote: a word as a POSIX shell reads it.
func shellQuote(s string) string {
	if shellPlainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

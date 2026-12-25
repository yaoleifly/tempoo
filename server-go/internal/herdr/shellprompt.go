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
	lineBreak       = lazyre.New(`\r?\n`)
	shellAsksRe     = lazyre.New(`(\[(y/n|yes/no)\]|\((y/n|yes/no)\))` + jsS + `*[:?]?$`)
	shellPromptEnd  = lazyre.New(`[%$#>❯➜λ»→✗)\]]$`)
	shellPromptHead = lazyre.New(`^[➜❯→λ]` + jsS)
	shellPlainWord  = lazyre.New(`^[\w@%+=:,./-]+$`)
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
// ends like a shell's prompt (`%`, `$`, `❯`, `➜ dir`…).
func LooksLikeShellPrompt(screen string) bool {
	line := jsTrim(lastLine(screen))
	return shellPromptEnd.MatchString(line) || shellPromptHead.MatchString(line)
}

// shellQuote is core-source.ts shellQuote: a word as a POSIX shell reads it.
func shellQuote(s string) string {
	if shellPlainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

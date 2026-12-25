package herdr

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Claude Code, Codex, pi and omp read a message that begins with "!" as a
// shell command: the whole of it, every line, runs in bash. omp does the same
// for code with "$ ". A person who sends "!766" with a few lines of text under
// it means none of that (Discord: 8ugMak1r).
//
// PlainPrompt is text as it goes into an agent's box. A one-line "!git status"
// is a command on purpose and goes as it is; anything else that would be run
// goes with an invisible character in front, which keeps it a message in all
// of them. The transcript's reader takes that character off again.
func PlainPrompt(text string) string {
	t := strings.TrimLeftFunc(text, jsonx.IsJSSpace)
	if t == "" || !runsAsCommand(t) {
		return text
	}
	return string(herdrtranscript.PlainMark) + t
}

func runsAsCommand(t string) bool {
	oneLine := !strings.ContainsAny(strings.TrimRightFunc(t, jsonx.IsJSSpace), "\r\n")
	switch t[0] {
	case '!':
		rest := strings.TrimPrefix(t[1:], "!")
		return !oneLine || !beginsCommand(strings.TrimLeft(rest, " \t"))
	case '$':
		// omp's code cell: "$ …" or "$$ …". On one line it is meant.
		rest := strings.TrimPrefix(t[1:], "$")
		return !oneLine && (rest == "" || strings.ContainsRune(" \t\r\n", rune(rest[0])))
	}
	return false
}

// beginsCommand reports whether a shell command can begin like s: a name, a
// path, a variable, a quote or a group. "766" and "重要" cannot.
func beginsCommand(s string) bool {
	if s == "" {
		return false
	}
	c := s[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.IndexByte("_./~$({[\"'`\\", c) >= 0
}

package server

import (
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threads"
)

// G365: a send the idle driver gives back to Node woke it as "given back:
// builder", since idleBuild's why can quote a model, a tool or an error.
// idleWhyKind names the kind instead, a fixed phrase from this table only.

// idleWhyFamilies are whys that start with a fixed phrase and go on with
// something that may come from the user (a model, a tool, an error).
var idleWhyFamilies = []struct{ prefix, kind string }{
	{"the send has ", "send shape"},
	{"lead thread", "lead thread"},
	{"retry target", "retry target"},
	{"model ", "model id"},
	{"prompt ", "prompt"},
	{"tools", "tools"},
	{"QuickChat", "quick chat"},
	{idleNoWorkspace, "no workspace path"},
	{idleAutoWorktree, "auto worktree"},
	{"analyses", "analyses"},
	{"head: ", "head"},
	{"acp: ", "acp"},
}

// idleWhyHeads are whole whys, or the part before ":", " (" or ",", that
// are fixed phrases of the code.
var idleWhyHeads = map[string]bool{
	"off": true, "request build off": true, "no turn_tools frame in Go": true, "no analyses in Go": true,
	"no local bridge": true, "no threads service or turn runner": true, "no database": true,
	"no entered send": true, "stopped during prepare": true, "no request build": true,
	"a remote workspace": true, "ephemeralContext": true, "frame not an object": true, "no data": true,
	"source": true, "Node owns the MCP connections": true, "frame": true, "messages": true,
	"settings": true, "thread row": true, "row": true, "row message": true, "thread metadata": true,
	"workspace row": true, "thread tools": true,
}

func idleWhyKind(why string) string {
	if rest, ok := strings.CutPrefix(why, "turn_run: "); ok {
		return turnRunKind(rest)
	}
	if rest, ok := strings.CutPrefix(why, "prompt "); ok {
		return promptKind(rest)
	}
	if strings.HasPrefix(why, "tools") { // G417
		return toolsKind(why)
	}
	for _, f := range idleWhyFamilies {
		if strings.HasPrefix(why, f.prefix) {
			return f.kind
		}
	}
	head := why
	for _, sep := range []string{":", " (", ","} {
		if i := strings.Index(head, sep); i >= 0 {
			head = head[:i]
		}
	}
	if idleWhyHeads[head] {
		return head
	}
	return ""
}

// turnRunKey is a turn_run key as the composer names it (a field name of
// the code); anything else is left out.
var turnRunKey = lazyre.New(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)

// turnRunKind is G373's "turn run" kind with the keys the composer could
// not fill ("<key> (<why>)" joined by "; "): the why after each key may
// quote anything, the key itself is a field name, so the wake says which
// keys without the rest.
func turnRunKind(gaps string) string {
	if gaps == "no turn id" || gaps == "a remote workspace" {
		return "turn run: " + gaps
	}
	var keys []string
	for _, g := range strings.Split(gaps, "; ") {
		k, _, _ := strings.Cut(g, " (")
		if !turnRunKey.MatchString(k) {
			continue
		}
		if len(keys) == 4 {
			keys = append(keys, "more")
			break
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return "turn run"
	}
	return "turn run: " + strings.Join(keys, ", ")
}

// promptKind is the "prompt" kind with the turn_prompt section that was
// not answered in Go (G413): "<key>: <why>" or "<key> not answered in Go",
// the key a section name of the code (promptBodyKeys, TurnPromptSections);
// of the why after it only a fixed phrase is kept (G423, promptWhyHead).
func promptKind(rest string) string {
	k, tail, _ := strings.Cut(rest, " ")
	k, colon := strings.CutSuffix(k, ":")
	if i := strings.IndexByte(k, ':'); i >= 0 {
		k, colon = k[:i], false
	}
	if !slices.Contains(promptBodyKeys, k) && !slices.Contains(threads.TurnPromptSections, k) {
		return "prompt"
	}
	switch { // G423: the fixed phrase after the section
	case colon:
		if h := promptWhyHead(tail); h != "" {
			return "prompt " + k + ": " + h
		}
	case tail == "not answered in Go":
		return "prompt " + k + " " + tail
	}
	return "prompt " + k
}

package herdrtranscript

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Codex writes the thread it shows into its terminal's title, as
// "<thread> | <project>", a spinner before it while it works and either half
// cut with "..." when long. A thread that was never named leaves the
// project's name alone there.
//
// It is the one sign of a thread opened from Codex's own list of sessions
// (`codex agents`, or the left arrow in an empty composer): that list holds
// every folder's, so the thread may belong to another project than the folder
// Codex was started in, while the process still has that folder, no `resume`
// among its arguments, and no rollout open, its daemon holding it instead.
type codexTitle struct{ thread, project string }

// codexTitleSettleMs is how long a Codex has been up before its terminal's
// title is taken for its own, not one left by what ran there before.
const codexTitleSettleMs = 5_000

func parseCodexTitle(title string) (codexTitle, bool) {
	title = strings.TrimSpace(strings.TrimLeftFunc(title, func(r rune) bool {
		return unicode.IsSpace(r) || r >= 0x2800 && r <= 0x28FF // the spinner's dots
	}))
	i := strings.LastIndex(title, " | ")
	if i < 0 {
		return codexTitle{}, false
	}
	t := codexTitle{thread: oneLine(title[:i]), project: strings.TrimSpace(title[i+3:])}
	return t, t.thread != "" && t.project != ""
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// cutTo says shown is whole, or whole cut short with dots.
func cutTo(shown, whole string) bool {
	if whole == "" {
		return false
	}
	if shown == whole {
		return true
	}
	for _, dots := range []string{"...", "…"} {
		head, ok := strings.CutSuffix(shown, dots)
		// A few letters and dots would fit many a thread.
		if head = strings.TrimRight(head, " "); ok && utf8.RuneCountInString(head) >= 8 && strings.HasPrefix(whole, head) {
			return true
		}
	}
	return false
}

// shows says the title is this thread's: its name, and the name of its
// folder or of one above it, Codex naming a project by its root.
func (t codexTitle) shows(th CodexThread) bool {
	if !cutTo(t.thread, oneLine(th.Title)) {
		return false
	}
	for dir := strings.TrimRight(strings.ReplaceAll(th.Cwd, `\`, "/"), "/"); ; {
		name := path.Base(dir)
		if name == "." || name == "/" {
			return false
		}
		if cutTo(t.project, name) {
			return true
		}
		up := path.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// titled is the one thread the pane's terminal title names. Of several with
// the same name and project, the one written since the pane's Codex began;
// none when that doesn't tell them apart.
func (f *CodexSessionFinder) titled(p CodexPane, start float64, registry []CodexThread, t float64) *CodexThread {
	title, ok := parseCodexTitle(p.Title)
	if !ok || t-start < codexTitleSettleMs {
		return nil
	}
	var all, since []CodexThread
	for _, th := range registry {
		if th.Side || th.Archived || !title.shows(th) {
			continue
		}
		all = append(all, th)
		if th.Updated >= start {
			since = append(since, th)
		}
	}
	switch {
	case len(all) == 1:
		return &all[0]
	case len(since) == 1:
		return &since[0]
	}
	return nil
}

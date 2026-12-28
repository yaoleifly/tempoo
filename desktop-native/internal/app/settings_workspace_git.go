package app

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func (s *settingsWindow) wsGitRows(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	s.wsGitField(c, p, "settings-workspace-default-remote", "git.defaultRemote",
		T("settings.git.defaultRemote", "Default Git remote"),
		T("settings.git.defaultRemoteDesc", "Alma chooses a remote if you leave this blank or the repository lacks this remote."), "origin")
	s.wsGitField(c, p, "settings-workspace-default-base-branch", "git.defaultBaseBranch",
		T("settings.git.defaultBaseBranch", "Default base branch"),
		T("settings.git.defaultBaseBranchDesc", "A project's base branch takes priority. Use HEAD for its current checkout."), "main")
	s.wsGitField(c, p, "settings-workspace-branch-prefix", "git.branchPrefix",
		T("settings.git.branchPrefix", "Branch prefix"),
		T("settings.git.branchPrefixDesc", "Only applies to branch names Alma generates."), "team/")
	s.toggleRow(c, p, "settings-workspace-push-after-commit", "git.pushAfterCommit",
		T("settings.git.pushAfterCommit", "Push after commit"),
		T("settings.git.pushAfterCommitDesc", "Automatically push the current branch after a commit in the desktop or web Git panel. Never force push."), false)
	s.wsGitField(c, p, "settings-workspace-commit-instructions", "git.commitInstructions",
		T("settings.git.commitInstructions", "Commit message instructions"),
		T("settings.git.commitInstructionsDesc", "Extra instructions for AI-generated commit messages. Up to 4,000 characters."), "")
}

// Keep the text being edited separate from the autosaved value. A slash in
// release/v2 is temporarily invalid, and a space may start the next word.
// While it is invalid what the backend has stays, not the part of the new
// value that was valid on the way.
func (s *settingsWindow) wsGitField(c *ui.Context, p *theme.Palette, anchor, path, title, desc, placeholder string) {
	draft := netSState(s).draft(path)
	// Match String.trim() in both servers, including BOM but not U+0085.
	trimmed := func() string {
		return strings.TrimFunc(*draft, func(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) })
	}
	row := sRowSpec{title: title, desc: desc, alert: wsGitWarning(path, trimmed())}
	edit := func(in ui.Element) {
		in.Label(title)
		if in.Changed() {
			if value := trimmed(); wsGitWarning(path, value) != "" {
				s.revert("git", strings.TrimPrefix(path, "git."))
			} else if value != s.str(path) {
				s.set(path, value)
			}
		} else if !in.Focused() && row.alert == "" {
			*draft = s.str(path)
		}
	}
	if path == "git.commitInstructions" {
		row.below = func() { edit(provTextarea(c.Key(path), p, draft, placeholder, 3, 8, false)) }
	} else {
		row.control = func() {
			edit(netSInputStyle(ui.TextInputBase(c.Key(path), draft).Placeholder(placeholder).Width(180), p))
		}
	}
	a2Mark(c, p, anchor, sRowOf(c.Key(anchor), p, row))
}

// Match server-go/internal/gitprefs: names count bytes, instructions count
// runes, and a prefix has to leave room for the generated name.
func wsGitWarning(path, value string) string {
	if value == "" {
		return ""
	}
	switch path {
	case "git.commitInstructions":
		if utf8.RuneCountInString(value) > 4000 {
			return i18n.T("settings.git.instructionsTooLong", "Not saved. Shorten the instructions to 4,000 characters.")
		}
	case "git.branchPrefix":
		if !wsGitName(value + "x") {
			return i18n.T("settings.git.invalidPrefix", "Not saved. Use a valid branch prefix of at most 99 bytes.")
		}
	default:
		if !wsGitName(value) {
			return i18n.T("settings.git.invalidName", "Not saved. Use a valid Git name of at most 100 bytes.")
		}
	}
	return ""
}

func wsGitName(s string) bool {
	if len(s) > 100 || s == "@" || strings.HasPrefix(s, "-") || strings.HasSuffix(s, ".") ||
		strings.Contains(s, "..") || strings.Contains(s, "@{") || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == ' ' || unicode.IsControl(r) || strings.ContainsRune(`~^:?*[\`, r) {
			return false
		}
	}
	for part := range strings.SplitSeq(s, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

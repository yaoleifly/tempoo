// Package gitprefs reads and validates global Git workflow settings.
// Workspaces and herdr resolve the preferred remote and base in each repository.
package gitprefs

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The settings, under git.
const (
	KeyRemote             = "defaultRemote"
	KeyBaseBranch         = "defaultBaseBranch"
	KeyBranchPrefix       = "branchPrefix"
	KeyPushAfterCommit    = "pushAfterCommit"
	KeyCommitInstructions = "commitInstructions"
)

const (
	// MaxName counts bytes. A prefix must leave at least one byte for a name.
	MaxName = 100
	// MaxCommitInstructions counts Unicode code points.
	MaxCommitInstructions = 4000
)

// Prefs are the settings as they are used: trimmed, and "" (or false) for
// one that is unset or that git would not take.
type Prefs struct {
	Remote string
	// BaseBranch is a branch, tag or commit, or "HEAD" (in any case, as the
	// project's own base branch takes it): the project's checkout as it is.
	BaseBranch         string
	BranchPrefix       string
	PushAfterCommit    bool
	CommitInstructions string
}

// From reads the settings object.
func From(settings *jsonx.Object) Prefs {
	if settings == nil {
		return Prefs{}
	}
	g, _ := jsonx.AsObject(settings.Val("git"))
	return of(g)
}

func of(g *jsonx.Object) Prefs {
	var p Prefs
	if g == nil {
		return p
	}
	str := func(key string) string {
		s, _ := g.Val(key).(string)
		return jsonx.TrimJS(s)
	}
	if s := str(KeyRemote); ValidName(s) {
		p.Remote = s
	}
	if s := str(KeyBaseBranch); strings.EqualFold(s, "HEAD") {
		p.BaseBranch = "HEAD"
	} else if ValidName(s) {
		p.BaseBranch = s
	}
	if s := str(KeyBranchPrefix); ValidPrefix(s) {
		p.BranchPrefix = s
	}
	p.PushAfterCommit, _ = g.Val(KeyPushAfterCommit).(bool)
	if s := str(KeyCommitInstructions); utf8.RuneCountInString(s) <= MaxCommitInstructions {
		p.CommitInstructions = s
	} else {
		p.CommitInstructions = string([]rune(s)[:MaxCommitInstructions])
	}
	return p
}

// Stored is From the settings row (the zero Prefs with none, or on any
// error). Read only the git section of the settings row.
func Stored(ctx context.Context, db *sql.DB) Prefs {
	if db == nil {
		return Prefs{}
	}
	var raw sql.NullString
	if db.QueryRowContext(ctx, `SELECT CASE WHEN json_valid(settings_data) THEN settings_data -> '$.git' END FROM app_settings WHERE id = 'default'`).Scan(&raw) != nil || !raw.Valid {
		return Prefs{}
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return Prefs{}
	}
	g, _ := jsonx.AsObject(v)
	return of(g)
}

// Branch is a branch name Alma made up, with the prefix before it; one that
// already starts with the prefix stays as it is. Never for a name someone
// typed.
func (p Prefs) Branch(name string) string {
	if strings.HasPrefix(name, p.BranchPrefix) {
		return name
	}
	return p.BranchPrefix + name
}

// PrefixFolders are the names a branch can't have where the prefix is used:
// git keeps branches as files, so a branch "team" leaves no room for
// "team/x".
func (p Prefs) PrefixFolders() []string {
	var out []string
	for i, r := range p.BranchPrefix {
		if r == '/' {
			out = append(out, p.BranchPrefix[:i])
		}
	}
	return out
}

// ValidName reports whether s can be a remote's or a branch's name: git
// check-ref-format's rules for refs/heads/<s>, and no leading "-", which git
// would read as an option.
func ValidName(s string) bool {
	if s == "" || len(s) > MaxName || s == "@" || s[0] == '-' || strings.HasSuffix(s, ".") ||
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

// ValidPrefix reports whether a branch name can start with s.
func ValidPrefix(s string) bool {
	return s != "" && len(s) < MaxName && ValidName(s+"x")
}

// Violation is why a settings update can't be stored ("" when it can): the
// message for a git setting git would not take. An empty one unsets it.
func Violation(incoming *jsonx.Object) string {
	if incoming == nil || !incoming.Has("git") {
		return ""
	}
	g, _ := jsonx.AsObject(incoming.Val("git"))
	if g == nil {
		return "git must be an object"
	}
	for _, f := range []struct {
		key, what string
		valid     func(string) bool
	}{
		{KeyRemote, "a remote name", ValidName},
		{KeyBaseBranch, "a branch name", ValidName},
		{KeyBranchPrefix, "the start of a branch name", ValidPrefix},
	} {
		s, ok := g.Val(f.key).(string)
		if g.Has(f.key) && !ok {
			return "git." + f.key + " must be a string"
		}
		if value := jsonx.TrimJS(s); value != "" && !f.valid(value) {
			return "git." + f.key + " is not " + f.what + " git accepts: " + s
		}
	}
	if _, ok := g.Val(KeyPushAfterCommit).(bool); g.Has(KeyPushAfterCommit) && !ok {
		return "git." + KeyPushAfterCommit + " must be a boolean"
	}
	s, ok := g.Val(KeyCommitInstructions).(string)
	if g.Has(KeyCommitInstructions) && !ok {
		return "git." + KeyCommitInstructions + " must be a string"
	}
	if utf8.RuneCountInString(jsonx.TrimJS(s)) > MaxCommitInstructions {
		return "git." + KeyCommitInstructions + " is longer than " + strconv.Itoa(MaxCommitInstructions) + " characters"
	}
	return ""
}

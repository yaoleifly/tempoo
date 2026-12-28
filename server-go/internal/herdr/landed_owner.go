package herdr

// landed.ts's landedOwn, landedTimes and landsByContent: what GET
// /api/herdr/landed says of one chat, not only of its folder.
//
// Uncommitted changes are a folder's, and many chats can share a folder
// (a project's main checkout): every chat in it wore the folder's orange
// "not merged" mark for changes another chat, or the user, left there
// long after or before it ran. A change counts on a chat only when it was
// last written while that chat was about: from its session's start to a
// little after it last moved.
//
// A branch merged by squash or rebase whose files main has changed since
// fails merge-tree's test (mergesToNothing), and it read as not merged.
// landsByContent asks whether every line the branch added or removed is
// so in the default branch, or was there and has been changed since.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// landedPane is a pane with its folder and its chat's time, in ms since the
// epoch: since is when its session began, active when it last moved; 0
// when not known.
type landedPane struct {
	pane, cwd     string
	since, active int64
}

// landedOwnSlack is how far outside a chat's time a change may have been
// written and still be its: last_active is floored to the minute.
const landedOwnSlack = 2 * 60_000

// landedOwn is the folder's state l as the chat p has it: only the changes
// written within p's time count (times, from landedTimes; 0 for one whose
// time isn't known, which counts on every chat).
func landedOwn(l *herdrLanded, times []int64, p landedPane) *herdrLanded {
	if l == nil || l.state != "dirty" || (p.since <= 0 && p.active <= 0) || len(times) != l.changes {
		return l
	}
	own := 0
	for _, t := range times {
		if t <= 0 || ((p.since <= 0 || t >= p.since-landedOwnSlack) && (p.active <= 0 || t <= p.active+landedOwnSlack)) {
			own++
		}
	}
	if own == l.changes {
		return l
	}
	out := *l
	out.changes = own
	switch {
	case own > 0:
		out.state = "dirty"
	case l.ahead > 0:
		out.state = "ahead"
	default:
		out.state = "landed"
	}
	return &out
}

// landedMaxStat is how many changes landedTimes looks at; the rest count on
// every chat.
const landedMaxStat = 1000

// landedTimes is when each change git status --porcelain listed was last
// written (ms), from top, the work tree's top folder: a deleted file's
// folder's time. 0 when it can't tell.
func landedTimes(top string, lines []string) []int64 {
	out := make([]int64, len(lines))
	for i, l := range lines {
		if i >= landedMaxStat || len(l) < 4 {
			continue
		}
		p := l[3:]
		if l[0] == 'R' || l[0] == 'C' {
			if _, after, ok := strings.Cut(p, " -> "); ok {
				p = after
			}
		}
		p = gitUnquote(p)
		if p == "" {
			continue
		}
		at := filepath.Join(top, filepath.FromSlash(strings.TrimSuffix(p, "/")))
		for {
			if fi, err := os.Lstat(at); err == nil {
				out[i] = fi.ModTime().UnixMilli()
				break
			}
			up := filepath.Dir(at)
			if up == at || len(up) < len(top) {
				break
			}
			at = up
		}
	}
	return out
}

// gitUnquote is a path as git quotes one with unusual characters in it:
// "a\tb" and octal bytes ("\303\251").
func gitUnquote(p string) string {
	if len(p) < 2 || p[0] != '"' || p[len(p)-1] != '"' {
		return p
	}
	if s, err := strconv.Unquote(p); err == nil {
		return s
	}
	return ""
}

// landedContentMax is the most lines changed on a branch that
// landsByContent reads; a bigger branch keeps merge-tree's answer.
const landedContentMax = 50_000

// landedPathspecMax is the most bytes of file names one git command is given:
// Windows takes 32 KB in all.
const landedPathspecMax = 24_000

// literalPath makes a pathspec of a file as a patch names it: from the top of
// the repository, whichever folder of it git runs in, and no pattern.
const literalPath = ":(top,literal)"

// gitLines is landedGitLines, or a test's.
type gitLines func(ctx context.Context, args []string, cwd string, each func(line []byte) bool) error

// landsByContent is whether every line HEAD added or removed since it left
// base is so in base too, or was so there once (base changed it again
// after a squash or rebase). A handful of lines out of a thousand may
// differ: main took the change and reworded a line of it.
//
// Only the branch's own lines are kept. How base differs from it, and what
// base did since, is as big as all the work of everyone else.
func landsByContent(ctx context.Context, lines gitLines, cwd, base, head, mb string) bool {
	diff := []string{"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "-U0"}
	ours, files := map[diffLine]bool{}, map[string]bool{}
	read := patchReader{each: func(path string, sign byte, text []byte) bool {
		if k := (diffLine{path, sign, string(text)}); !ours[k] {
			ours[k], files[path] = true, true
		}
		return true
	}}
	if lines(ctx, append(append([]string{"diff"}, diff...), mb, head), cwd, read.line) != nil {
		return false
	}
	if len(ours) == 0 {
		return false
	}

	missing, paths := map[diffLine]bool{}, map[string]bool{}
	read = patchReader{only: files, each: func(path string, sign byte, text []byte) bool {
		if ours[diffLine{path, sign, string(text)}] {
			missing[diffLine{path, sign, string(text)}], paths[path] = true, true
		}
		return true
	}}
	args := append(append([]string{"diff"}, diff...), base, head)
	if of := literalPaths(files); of != nil {
		args = append(append(args, "--"), of...)
	}
	if lines(ctx, args, cwd, read.line) != nil {
		return false
	}
	// Few enough for the branch to count as landed.
	few := func() bool { return len(missing) == 0 || (len(missing) <= 3 && len(missing)*1000 <= len(ours)) }
	if len(missing) == 0 {
		return true
	}
	if len(paths) > 200 {
		return false
	}

	args = append(append([]string{"log"}, diff...), "-p", "--format=", mb+".."+base, "--")
	for p := range paths {
		args = append(args, literalPath+p)
	}
	read = patchReader{only: paths, each: func(path string, sign byte, text []byte) bool {
		if !missing[diffLine{path, sign, string(text)}] {
			return true
		}
		delete(missing, diffLine{path, sign, string(text)})
		return !few() // the rest of the log can't change the answer
	}}
	if lines(ctx, args, cwd, read.line) != nil {
		return false
	}
	return few()
}

// literalPaths are pathspecs for files, nil when they are too many for one
// command: git is asked for every file then.
func literalPaths(files map[string]bool) []string {
	if len(files) > 200 {
		return nil
	}
	out, n := make([]string, 0, len(files)), 0
	for p := range files {
		out = append(out, literalPath+p)
		n += len(literalPath) + len(p) + 1
	}
	if n > landedPathspecMax {
		return nil
	}
	return out
}

// shortstatLines is the insertions and deletions git diff --shortstat
// counts.
func shortstatLines(s string) int {
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		f := strings.Fields(part)
		if len(f) >= 2 && (strings.HasPrefix(f[1], "insertion") || strings.HasPrefix(f[1], "deletion")) {
			v, _ := strconv.Atoi(f[0])
			n += v
		}
	}
	return n
}

// diffLine is a line a diff adds (+) or removes (-) in a file, trimmed.
type diffLine struct {
	path string
	sign byte
	text string
}

// patchReader reads a -U0 patch (git diff or git log -p) a line at a time and
// hands each the lines it adds and removes, trimmed, leaving out those too
// short to tell one change from another (fewer than four characters besides
// spaces). text is only for the call; each says false to stop.
type patchReader struct {
	only map[string]bool // the files that matter; nil is all
	each func(path string, sign byte, text []byte) bool

	path, minus string
	header      bool
}

func (p *patchReader) line(l []byte) bool {
	switch {
	case bytes.HasPrefix(l, []byte("diff --git ")):
		p.header, p.path, p.minus = true, "", ""
		return true
	case p.header && bytes.HasPrefix(l, []byte("--- ")):
		p.minus = diffPath(jsonx.DecodeUTF8(l[4:]), "a/")
		return true
	case p.header && bytes.HasPrefix(l, []byte("+++ ")):
		if p.path = diffPath(jsonx.DecodeUTF8(l[4:]), "b/"); p.path == "" {
			p.path = p.minus
		}
		if p.only != nil && !p.only[p.path] {
			p.path = ""
		}
		return true
	case bytes.HasPrefix(l, []byte("@@")):
		p.header = false
		return true
	}
	if p.header || p.path == "" || len(l) == 0 || (l[0] != '+' && l[0] != '-') {
		return true
	}
	text := l[1:]
	if !utf8.Valid(text) {
		text = []byte(jsonx.DecodeUTF8(text))
	}
	text = bytes.TrimSpace(text)
	n := 0
	for i := 0; i < len(text) && n < 4; {
		r, w := utf8.DecodeRune(text[i:])
		if i += w; !unicode.IsSpace(r) {
			n++
		}
	}
	return n < 4 || p.each(p.path, l[0], text)
}

// diffPath is a ---/+++ line's path without its a/ or b/; "" for /dev/null.
func diffPath(s, prefix string) string {
	s = gitUnquote(strings.TrimRight(s, "\t"))
	if s == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(s, prefix)
}

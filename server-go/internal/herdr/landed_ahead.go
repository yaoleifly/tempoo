package herdr

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Whether a branch has landed takes a merge of it into the base and a diff
// against it: 4 s of CPU for a branch that left the base twelve thousand
// commits ago, and every push to main moves the base of every worktree. Both
// answers follow from two commits alone, so they are kept by commit, on disk
// too. When only the base moved on, a branch that hadn't landed still hasn't
// as long as what kept it out is untouched by the push (landedKept.stands).

// landedKept is what git said of one commit against one base.
type landedKept struct {
	Common string `json:"common"` // the git dir its refs live in
	Head   string `json:"head"`
	Extra  string `json:"extra,omitempty"` // gitCommits.extra
	Base   string `json:"base"`
	Ahead  int    `json:"ahead"`
	Used   int64  `json:"used"` // ms

	// Why it hasn't landed: files both sides changed so that they conflict.
	// While one of them reads the same in base, the merge fails as before.
	Conflicts []string `json:"conflicts,omitempty"`
	// Over landedContentMax lines since From, where it left the base:
	// landsByContent doesn't read it. Otherwise Paths are all it changed.
	Big   bool     `json:"big,omitempty"`
	From  string   `json:"from,omitempty"`
	Paths []string `json:"paths,omitempty"`
}

const (
	landedKeptMax = 256
	landedKeptFor = 30 * 24 * time.Hour
	// landedConflictsMax is how many conflicts are kept: a push seldom
	// touches every one. landedConflictsTried is how many files are merged
	// to find them.
	landedConflictsMax   = 4
	landedConflictsTried = 16
	landedPathsMax       = 500
	// landedSaveAfter gathers the answers of one round into one write.
	landedSaveAfter = 5 * time.Second
)

// landedAheads keeps landedKept by commit.
type landedAheads struct {
	mu   sync.Mutex
	m    map[string]*landedKept
	file string // "" keeps them in memory only
	read bool
	save *time.Timer
}

func (l *landedAheads) loadLocked() {
	if l.read {
		return
	}
	l.read, l.m = true, map[string]*landedKept{}
	if l.file == "" {
		return
	}
	b, err := os.ReadFile(l.file)
	if err != nil {
		return
	}
	var f landedFile
	if json.Unmarshal(b, &f) != nil || f.V != landedFileV {
		return
	}
	for _, k := range f.Heads {
		if k != nil && isCommitID(k.Head) && isCommitID(k.Base) && k.Ahead >= 0 {
			l.m[k.key()] = k
		}
	}
}

const landedFileV = 1

type landedFile struct {
	V     int           `json:"v"`
	Heads []*landedKept `json:"heads"`
}

func (k *landedKept) key() string { return k.Common + "\x00" + k.Head + "\x00" + k.Extra }

func (l *landedAheads) get(c gitCommits, now int64) *landedKept {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	k := l.m[(&landedKept{Common: c.common, Head: c.head, Extra: c.extra}).key()]
	if k == nil {
		return nil
	}
	k.Used = now
	was := *k
	return &was
}

func (l *landedAheads) put(k landedKept) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	l.m[k.key()] = &k
	for id, e := range l.m {
		if k.Used-e.Used > landedKeptFor.Milliseconds() {
			delete(l.m, id)
		}
	}
	for len(l.m) > landedKeptMax {
		oldest := ""
		for id, e := range l.m {
			if oldest == "" || e.Used < l.m[oldest].Used {
				oldest = id
			}
		}
		delete(l.m, oldest)
	}
	if l.file != "" && l.save == nil {
		l.save = time.AfterFunc(landedSaveAfter, l.write)
	}
}

func (l *landedAheads) write() {
	l.mu.Lock()
	l.save = nil
	f := landedFile{V: landedFileV}
	for _, k := range l.m {
		f.Heads = append(f.Heads, k)
	}
	slices.SortFunc(f.Heads, func(a, b *landedKept) int { return strings.Compare(a.key(), b.key()) })
	b, err := json.Marshal(f)
	file := l.file
	l.mu.Unlock()
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*.tmp")
	if err != nil {
		return
	}
	_, err = tmp.Write(b)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
}

// landedFile is where the answers are kept, "" without a data folder.
func (s *Service) landedFile() string {
	if s.DataDir == "" {
		return ""
	}
	return filepath.Join(s.dir(), "landed-commits.json")
}

// keepIn names the file the answers are kept in, before the first is asked.
func (c *landedCache) keepIn(file string) {
	c.aheads.mu.Lock()
	if !c.aheads.read {
		c.aheads.file = file
	}
	c.aheads.mu.Unlock()
}

// ahead is landedAhead of the commits at, from what was kept when that still
// tells.
func (c *landedCache) ahead(ctx context.Context, cwd, base string, at gitCommits) int {
	if at.names == "" || at.head == "" || at.base == "" {
		n, _ := landedAhead(ctx, c.run, cwd, base, "HEAD", nil)
		return n
	}
	now := c.nowMS()
	was := c.aheads.get(at, now)
	switch {
	case was == nil:
	case was.Base == at.base:
		return was.Ahead
	case !c.bases.holds(ctx, c.run, cwd, at.common, was.Base, at.base):
	case was.Ahead == 0 || c.stands(ctx, cwd, was, at):
		was.Base, was.Used = at.base, now // was.Conflicts are what stands left
		c.aheads.put(*was)
		return was.Ahead
	}
	n, k := landedAhead(ctx, c.run, cwd, at.base, at.head, was)
	if ctx.Err() == nil && k != nil {
		k.Common, k.Head, k.Extra, k.Base, k.Ahead, k.Used = at.common, at.head, at.extra, at.base, n, now
		c.aheads.put(*k)
	}
	return n
}

// stands is whether was, a branch that hadn't landed, still hasn't now that
// its base has moved on to at.base.
//
// The merge has three sides: where the branch left the base, the base and the
// branch. The first is the same while the push brought none of the branch's
// own commits; then a file all three have, and that conflicted, conflicts
// again unless the push changed it. (Renames don't come into it: a file on
// both sides is no rename's source, and one that was there before is no
// rename's target.) landsByContent reads the files the branch changed, in the
// base and in its commits since: none touched, the same answer.
func (c *landedCache) stands(ctx context.Context, cwd string, was *landedKept, at gitCommits) bool {
	if len(was.Conflicts) == 0 || (!was.Big && len(was.Paths) == 0) {
		return false
	}
	push := c.bases.touched(ctx, c.run, cwd, at.common, was.Base, at.base)
	if push == nil || push.paths[".gitattributes"] {
		return false
	}
	touched := func(p string) bool { return push.paths[p] }
	if !was.Big && slices.ContainsFunc(was.Paths, touched) {
		return false
	}
	// Those it touched may be settled now: the next push is held against
	// the others only.
	left := slices.DeleteFunc(slices.Clone(was.Conflicts), touched)
	if len(left) == 0 {
		return false
	}
	out, err := c.run(ctx, []string{"rev-list", "--count", at.base, "--not", was.Base, at.head}, cwd)
	n, bad := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || bad != nil || n != push.commits {
		return false
	}
	was.Conflicts = left
	return true
}

// landedAhead is how many commits head has that base lacks: 0 when what they
// change is in base some other way. With it, why it hasn't landed, nil when
// git didn't say; was is what is known of head from another base.
func landedAhead(ctx context.Context, run gitRun, cwd, base, head string, was *landedKept) (int, *landedKept) {
	out, err := run(ctx, []string{"rev-list", "--count", base + ".." + head}, cwd)
	if err != nil {
		return 0, nil
	}
	ahead, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, nil
	}
	k := &landedKept{}
	if ahead == 0 {
		return 0, k
	}
	out, err = run(ctx, []string{"merge-base", "--all", base, head}, cwd)
	from := strings.Fields(out)
	if err != nil || len(from) == 0 {
		if mergesToNothing(ctx, run, cwd, base, head) {
			return 0, k
		}
		return ahead, nil
	}
	k.From = from[0]
	var ours map[string]rawChange
	if len(from) == 1 {
		if ours = rawChanges(ctx, run, cwd, k.From, head, nil); len(ours) > 0 {
			k.Conflicts = conflictsBetween(ctx, run, cwd, rawChanges(ctx, run, cwd, k.From, base, ours), ours)
		}
	}
	if len(k.Conflicts) == 0 && mergesToNothing(ctx, run, cwd, base, head) {
		return 0, k
	}
	if k.Big = was != nil && was.Big && was.From == k.From; !k.Big {
		stat, err := run(ctx, []string{"diff", "--shortstat", k.From, head}, cwd)
		if err != nil {
			return ahead, nil
		}
		k.Big = shortstatLines(stat) > landedContentMax
	}
	if !k.Big {
		if landsByContent(ctx, landedGitLines, cwd, base, head, k.From) {
			return 0, &landedKept{}
		}
		if len(k.Conflicts) > 0 && len(ours) <= landedPathsMax {
			k.Paths = slices.Sorted(maps.Keys(ours))
		}
	}
	k.own()
	return ahead, k
}

// own gives k names of its own. Those from rawChanges are cut from git's whole
// answer, megabytes when the branch left the base long ago, and one of them
// keeps all of it for as long as k is kept (postmortem 680).
func (k *landedKept) own() {
	for _, names := range [][]string{k.Conflicts, k.Paths} {
		for i, p := range names {
			names[i] = strings.Clone(p)
		}
	}
}

// rawChange is a file that differs between two commits.
type rawChange struct {
	regular  bool // a file on both sides, no link or submodule
	was, now string
}

// rawChanges are the files that differ between two commits, nil when git
// didn't say; with only, those of them it has. Every string in it is a piece
// of git's answer: clone what is to be kept.
func rawChanges(ctx context.Context, run gitRun, cwd, from, to string, only map[string]rawChange) map[string]rawChange {
	out, err := run(ctx, []string{"diff-tree", "-r", "-z", "--raw", "--no-abbrev", "--no-renames", from, to}, cwd)
	if err != nil {
		return nil
	}
	m := map[string]rawChange{}
	for {
		info, rest, ok := strings.Cut(out, "\x00")
		if !ok {
			return m
		}
		var path string
		path, out, _ = strings.Cut(rest, "\x00")
		if only != nil {
			if _, ok := only[path]; !ok {
				continue
			}
		}
		f := strings.Fields(info) // :100644 100644 <was> <now> M
		if len(f) != 5 {
			return nil
		}
		m[path] = rawChange{strings.HasPrefix(f[0], ":100") && strings.HasPrefix(f[1], "100"), f[2], f[3]}
	}
}

// conflictsBetween are files both sides changed so that a merge conflicts, up
// to landedConflictsMax of them. Git merges them one by one and writes
// nothing: merge-tree leaves every conflicted file and folder in the
// repository as an object, each time.
func conflictsBetween(ctx context.Context, run gitRun, cwd string, theirs, ours map[string]rawChange) []string {
	var both []string
	for p, t := range theirs {
		if o, ok := ours[p]; ok && t.regular && o.regular && t.was == o.was && t.now != o.now {
			both = append(both, p)
		}
	}
	if len(both) == 0 || len(both) > landedPathsMax {
		return nil
	}
	slices.Sort(both)
	// A merge driver (merge=union) may see it otherwise.
	out, err := run(ctx, append([]string{"check-attr", "-z", "merge", "--"}, both...), cwd)
	if err != nil {
		return nil
	}
	plain := map[string]bool{}
	for f := strings.Split(out, "\x00"); len(f) >= 3; f = f[3:] {
		plain[f[0]] = f[2] == "unspecified"
	}
	both = slices.DeleteFunc(both, func(p string) bool { return !plain[p] })
	var got []string
	for i := range min(len(both), landedConflictsTried) {
		p := both[i]
		if len(both) > landedConflictsTried {
			p = both[i*len(both)/landedConflictsTried]
		}
		_, err := run(ctx, []string{"merge-file", "-p", "-q", "--diff-algorithm=histogram", "--object-id", theirs[p].now, theirs[p].was, ours[p].now}, cwd)
		if err == nil {
			continue
		}
		e, ok := err.(*runError)
		if !ok || e.exit == 0 || e.exit == 129 { // a git before 2.44
			return got
		}
		if e.exit < 128 { // how many conflicts
			if got = append(got, p); len(got) == landedConflictsMax {
				break
			}
		}
	}
	return got
}

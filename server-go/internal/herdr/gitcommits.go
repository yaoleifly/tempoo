package herdr

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// gitCommits is where a folder's HEAD and its remote's default branch stand,
// read from their files (no git). names says what they are called: while it
// and extra stand, git calls the folder's branch and base what it did
// before. names is "" when the files don't tell.
type gitCommits struct {
	common string // the git dir its refs live in
	names  string
	head   string // HEAD's commit
	base   string // the base's
	extra  string // what makes git read commits otherwise: replace refs, grafts, a shallow clone
}

// readGitCommits is cwd's gitCommits, none when it can't tell: no origin
// branch, a branch git's short names would confuse with a tag, reftable refs.
func readGitCommits(cwd string) gitCommits {
	gitDir, common, ok := findGitDir(cwd)
	if !ok {
		return gitCommits{}
	}
	if _, err := os.Lstat(filepath.Join(common, "reftable")); err == nil {
		return gitCommits{}
	}
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil || len(b) > 4096 {
		return gitCommits{}
	}
	head, branch := strings.TrimSpace(string(b)), ""
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		if branch, ok = strings.CutPrefix(ref, "refs/heads/"); !ok || !plainRef(ref) {
			return gitCommits{}
		}
		head = ""
	} else if !isCommitID(head) {
		return gitCommits{}
	}

	base := ""
	if b, err := os.ReadFile(filepath.Join(common, "refs", "remotes", "origin", "HEAD")); err == nil {
		ref, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: ")
		if !ok || !strings.HasPrefix(ref, "refs/remotes/origin/") || !plainRef(ref) {
			return gitCommits{}
		}
		base = strings.TrimPrefix(ref, "refs/remotes/")
	} else if !os.IsNotExist(err) {
		return gitCommits{}
	}
	bases := []string{base}
	if base == "" {
		bases = []string{"origin/main", "origin/master"}
	}
	// Every ref looked for, and those that would make a short name mean
	// another: the packed ones are read once.
	var want []string
	if branch != "" {
		want = append(want, "refs/heads/"+branch, "refs/"+branch, "refs/tags/"+branch, "refs/remotes/"+branch, "refs/remotes/"+branch+"/HEAD")
	}
	for _, b := range bases {
		want = append(want, "refs/remotes/"+b, "refs/"+b, "refs/tags/"+b, "refs/heads/"+b, "refs/remotes/"+b+"/HEAD")
	}
	at, ok := readRefs(common, want)
	if !ok {
		return gitCommits{}
	}
	if branch != "" {
		if head = at["refs/heads/"+branch]; head == "" || confused(at, branch, "refs/heads/") {
			return gitCommits{}
		}
	}
	out := gitCommits{common: common, head: head}
	for _, b := range bases {
		if out.base = at["refs/remotes/"+b]; out.base != "" {
			if confused(at, b, "refs/remotes/") {
				return gitCommits{}
			}
			out.names = branch + " " + b + " " + strconv.FormatBool(base != "")
			break
		}
	}
	if out.names == "" {
		return gitCommits{}
	}
	for _, p := range []string{"refs/replace", "shallow", "info/grafts"} {
		if fi, err := os.Lstat(filepath.Join(common, filepath.FromSlash(p))); err == nil {
			out.extra += p + " " + strconv.FormatInt(fi.ModTime().UnixNano(), 36) + " " + strconv.FormatInt(fi.Size(), 36) + "|"
		}
	}
	return out
}

// on is whether base is the branch c.base was read from.
func (c gitCommits) on(base string) bool {
	f := strings.Split(c.names, " ")
	return len(f) == 3 && f[1] == base
}

// confused is whether another ref than the one under dir answers to name.
func confused(at map[string]string, name, dir string) bool {
	for _, d := range []string{"refs/", "refs/tags/", "refs/heads/", "refs/remotes/"} {
		if d != dir && at[d+name] != "" {
			return true
		}
	}
	return at["refs/remotes/"+name+"/HEAD"] != ""
}

func plainRef(ref string) bool {
	return !strings.Contains(ref, "..") && !strings.ContainsAny(ref, " \t\n\\")
}

func isCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// readRefs is the commit (or tag) each of refs names, those that exist: a
// file of its own, else a line of packed-refs. A ref naming another ref
// counts as "ref". false when one can't be read.
func readRefs(common string, refs []string) (map[string]string, bool) {
	at := make(map[string]string, len(refs))
	var packed []string
	for _, ref := range refs {
		b, err := os.ReadFile(filepath.Join(common, filepath.FromSlash(ref)))
		if err != nil { // none, or a folder of refs
			packed = append(packed, ref)
			continue
		}
		s := strings.TrimSpace(string(b))
		switch {
		case isCommitID(s):
			at[ref] = s
		case strings.HasPrefix(s, "ref: "):
			at[ref] = "ref"
		default:
			return nil, false
		}
	}
	return at, packedRefs.read(common, packed, at)
}

// packedRefs remembers, by repository, the packed refs asked for: the file
// may hold tens of thousands, and every worktree of a repository asks for
// the same few.
var packedRefs = &packedMemo{m: map[string]*packedFile{}}

type packedMemo struct {
	mu sync.Mutex
	m  map[string]*packedFile
}

type packedFile struct {
	mtime, size int64
	at          map[string]string // "" for a ref it lacks
}

const (
	maxPackedFiles = 64
	maxPackedAsked = 4096
)

// read sets those of refs that common's packed-refs names.
func (p *packedMemo) read(common string, refs []string, at map[string]string) bool {
	if len(refs) == 0 {
		return true
	}
	path := filepath.Join(common, "packed-refs")
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	mtime, size := fi.ModTime().UnixNano(), fi.Size()
	f := p.m[common]
	if f == nil || f.mtime != mtime || f.size != size || len(f.at) > maxPackedAsked || refsNow().Sub(fi.ModTime()) < refsRacy {
		if f == nil && len(p.m) >= maxPackedFiles {
			clear(p.m)
		}
		f = &packedFile{mtime: mtime, size: size, at: map[string]string{}}
		p.m[common] = f
	}
	missing := map[string]bool{}
	for _, ref := range refs {
		if _, ok := f.at[ref]; !ok {
			missing[ref] = true
		}
	}
	if len(missing) > 0 {
		found, ok := scanPackedRefs(path, missing)
		if !ok {
			return false
		}
		for ref := range missing {
			f.at[ref] = found[ref]
		}
	}
	for _, ref := range refs {
		if id := f.at[ref]; id != "" {
			at[ref] = id
		}
	}
	return true
}

func scanPackedRefs(path string, want map[string]bool) (map[string]string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	found := map[string]string{}
	r := bufio.NewReaderSize(file, 64<<10)
	for {
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			return nil, false
		}
		n := 40
		if len(line) > 64 && line[64] == ' ' {
			n = 64
		}
		if len(line) > n+1 && line[n] == ' ' && line[0] != '#' {
			ref := line[n+1:]
			if ref[len(ref)-1] == '\n' {
				ref = ref[:len(ref)-1]
			}
			if want[string(ref)] {
				id := string(line[:n])
				if !isCommitID(id) {
					return nil, false
				}
				found[string(ref)] = id
			}
		}
		if err != nil {
			return found, err == io.EOF
		}
	}
}

// baseMoves remembers whether a repository's base only went forward from one
// commit to another. After a push to main every worktree wants to know.
type baseMoves struct {
	mu sync.Mutex
	m  map[string]*baseMove
}

type baseMove struct {
	done chan struct{}
	yes  bool

	once sync.Once
	push *basePush
}

// basePush is what came into a base between two of its commits.
type basePush struct {
	commits int
	paths   map[string]bool // every file they touched
}

const maxBaseMoves = 128

// holds is whether the commit now holds was: all that was in the base still
// is.
func (b *baseMoves) holds(ctx context.Context, run gitRun, cwd, common, was, now string) bool {
	if was == "" || now == "" {
		return false
	}
	key := common + "\x00" + was + "\x00" + now
	b.mu.Lock()
	if e := b.m[key]; e != nil {
		b.mu.Unlock()
		<-e.done
		return e.yes
	}
	if b.m == nil || len(b.m) >= maxBaseMoves {
		b.m = map[string]*baseMove{}
	}
	e := &baseMove{done: make(chan struct{})}
	b.m[key] = e
	b.mu.Unlock()
	_, err := run(ctx, []string{"merge-base", "--is-ancestor", was, now}, cwd)
	e.yes = err == nil
	close(e.done)
	if err != nil && ctx.Err() != nil {
		b.mu.Lock()
		if b.m[key] == e {
			delete(b.m, key)
		}
		b.mu.Unlock()
	}
	return e.yes
}

// maxPushPaths is how many files a push may touch and still be compared.
const maxPushPaths = 50_000

// touched is what came into the base from was to now, asked once for all the
// worktrees of a repository; nil when holds isn't so or git didn't say.
func (b *baseMoves) touched(ctx context.Context, run gitRun, cwd, common, was, now string) *basePush {
	if !b.holds(ctx, run, cwd, common, was, now) {
		return nil
	}
	b.mu.Lock()
	e := b.m[common+"\x00"+was+"\x00"+now]
	b.mu.Unlock()
	if e == nil {
		return nil
	}
	e.once.Do(func() {
		out, err := run(ctx, []string{"rev-list", "--count", now, "--not", was}, cwd)
		if err != nil {
			return
		}
		p := &basePush{paths: map[string]bool{}}
		if p.commits, err = strconv.Atoi(strings.TrimSpace(out)); err != nil {
			return
		}
		// What each commit touched, and what the whole did: a merge's own
		// changes are in the second only.
		for _, args := range [][]string{
			{"log", "-z", "--format=", "--name-only", "--no-renames", was + ".." + now},
			{"diff-tree", "-r", "-z", "--name-only", "--no-renames", was, now},
		} {
			if out, err = run(ctx, args, cwd); err != nil {
				return
			}
			// A file is named once per commit: its own copy, not the answer.
			for f := range strings.SplitSeq(out, "\x00") {
				if f != "" && !p.paths[f] {
					p.paths[strings.Clone(f)] = true
				}
			}
			if len(p.paths) > maxPushPaths {
				return
			}
		}
		e.push = p
	})
	return e.push
}

// branchTouched is when the folder's branch last moved, here or on a remote
// (ms): the newest of the files of its refs, 0 when it can't tell.
func branchTouched(cwd, branch string) int64 {
	_, common, ok := findGitDir(cwd)
	if !ok || !plainRef(branch) {
		return 0
	}
	paths := []string{filepath.Join(common, "refs", "heads", filepath.FromSlash(branch))}
	remotes := filepath.Join(common, "refs", "remotes")
	list, err := os.ReadDir(remotes)
	if err != nil && !os.IsNotExist(err) {
		return 0
	}
	for _, e := range list {
		paths = append(paths, filepath.Join(remotes, e.Name(), filepath.FromSlash(branch)))
	}
	var newest int64
	for _, p := range paths {
		if fi, err := os.Lstat(p); err == nil {
			newest = max(newest, fi.ModTime().UnixMilli())
		}
	}
	if newest == 0 { // packed away
		if fi, err := os.Lstat(filepath.Join(common, "packed-refs")); err == nil {
			newest = fi.ModTime().UnixMilli()
		}
	}
	return newest
}

// noRepository is whether git finds none from the folder up, told from its
// files: no .git, and nothing that could be a bare repository.
func noRepository(cwd string) bool {
	for _, v := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE"} {
		if os.Getenv(v) != "" {
			return false
		}
	}
	dir, err := filepath.EvalSymlinks(cwd) // git goes up from the real folder
	if err != nil || !filepath.IsAbs(dir) {
		return false
	}
	for {
		for _, name := range []string{".git", "HEAD"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				return false
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return true
		}
		dir = up
	}
}

// noBase is whether the folder has no remote default branch (landedBase),
// told from its files: it isn't in a repository, or in one without origin's.
func noBase(cwd string) bool {
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return false
	}
	_, common, ok := findGitDir(dir)
	if !ok {
		return noRepository(cwd)
	}
	if _, err := os.Lstat(filepath.Join(common, "reftable")); !os.IsNotExist(err) {
		return false
	}
	want := []string{"refs/remotes/origin/HEAD"}
	for _, b := range []string{"origin/main", "origin/master"} {
		want = append(want, "refs/"+b, "refs/tags/"+b, "refs/heads/"+b, "refs/remotes/"+b, "refs/remotes/"+b+"/HEAD")
	}
	at, ok := readRefs(common, want)
	return ok && len(at) == 0
}

package herdr

// GET /api/herdr/landed (electron/herdr/landed.ts, HerdrLandedCache, and its
// route in electron/herdr/index.ts): whether each agent's folder has landed
// in the remote's default branch, or still holds uncommitted changes or
// commits the default branch lacks. The desktop marks each chat's sidebar
// row with it.
//
// Go runs the git calls and their cache; Node's herdr service only says
// which panes are on this computer and their folders (the b88 bridge's
// local-panes op, as for GET /api/herdr/prs). ALMA_NODE_HERDR_PRS=1 keeps
// this route in Node too.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/gitargs"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) registerLanded(r *router.Registry) {
	if !PRsEnabled() {
		return
	}
	r.Handle(http.MethodGet, "/api/herdr/landed", Group, false, s.getLanded)
}

// herdrLanded is HerdrLanded.
type herdrLanded struct {
	state   string // dirty, ahead or landed
	branch  string
	base    string
	ahead   int
	changes int
}

func (l *herdrLanded) object() *jsonx.Object {
	o := jsonx.NewRecord(5)
	o.Set("state", l.state)
	o.Set("branch", l.branch)
	o.Set("base", l.base)
	o.Set("ahead", float64(l.ahead))
	o.Set("changes", float64(l.changes))
	return o
}

// gitRun runs git in a folder: its stdout, or an error on a non-zero exit.
type gitRun func(ctx context.Context, args []string, cwd string) (string, error)

// landedGit is landed.ts's defaultRun: no optional locks, so a status never
// holds the index lock an agent's commit wants.
func landedGit(ctx context.Context, args []string, cwd string) (string, error) {
	if len(args) > 0 && args[0] == "status" {
		args = gitargs.Index(cwd, args...)
	}
	return execRunMax(ctx, "git", append([]string{"--no-optional-locks"}, args...), cwd, landedMaxBuffer)
}

// landedMaxBuffer is the most of one git answer landedGit keeps. The 4 MB of
// defaultRun held nothing back until postmortem 750, and a folder with tens
// of thousands of new files has a status longer than that: it keeps its
// answer. What can be far longer goes through landedGitLines.
const landedMaxBuffer = 64 * 1024 * 1024

// landedGitLines runs git as landedGit does and hands each its answer line by
// line, without the newline and only for the call; each says false to stop
// git there. Nothing of the answer is kept: a diff with a branch left long
// ago was 52 MB (postmortem 750).
func landedGitLines(ctx context.Context, args []string, cwd string, each func(line []byte) bool) error {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	c := execCommand(ctx, "git", append([]string{"--no-optional-locks"}, args...), cwd)
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	stopped, rerr := scanLines(out, each)
	if stopped {
		cancel()
		c.Wait()
		return nil
	}
	if err := c.Wait(); err != nil {
		return err
	}
	return rerr
}

// lineBufs are scanLines's: git is asked for every branch, over and over.
var lineBufs = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, 64<<10) }}

// scanLines hands each the lines of r without their newline, the last one too
// when nothing ends it; stopped is whether each said false.
func scanLines(r io.Reader, each func(line []byte) bool) (stopped bool, err error) {
	b := lineBufs.Get().(*bufio.Reader)
	b.Reset(r)
	defer func() {
		b.Reset(nil)
		lineBufs.Put(b)
	}()
	var long []byte // a line's start, while it is longer than the buffer
	for {
		l, err := b.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long, l...)
			continue
		}
		if err != nil && err != io.EOF {
			return false, err
		}
		if len(long) > 0 {
			long = append(long, l...)
			l = long
		}
		if len(l) > 0 && !each(bytes.TrimSuffix(l, []byte{'\n'})) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		long = nil
	}
}

// landedBase is baseOf: "origin/main" and the like, "" when there is none.
func landedBase(ctx context.Context, run gitRun, cwd string) string {
	if out, err := run(ctx, []string{"symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"}, cwd); err == nil {
		if h := strings.TrimSpace(out); strings.HasPrefix(h, "origin/") {
			return h
		}
	}
	for _, ref := range []string{"origin/main", "origin/master"} {
		if _, err := run(ctx, []string{"rev-parse", "--verify", "-q", ref + "^{commit}"}, cwd); err == nil {
			return ref
		}
	}
	return ""
}

// landedOf is landedOf: nil when cwd isn't a repository with a remote
// default branch.
func landedOf(ctx context.Context, run gitRun, cwd string) *herdrLanded {
	l, _, _ := landedRead(ctx, run, cwd, landedChanges, func(ctx context.Context, cwd, base string) int {
		n, _ := landedAhead(ctx, run, cwd, base, "HEAD", nil)
		return n
	})
	return l
}

// landedRead is landedOf, with what it read from refs and when each change
// was last written (landedTimes).
func landedRead(ctx context.Context, run gitRun, cwd string, changesOf landedChangesOf, aheadOf func(ctx context.Context, cwd, base string) int) (*herdrLanded, landedRefs, []int64) {
	// The top folder comes on the same run: git status names paths from it.
	out, err := run(ctx, []string{"rev-parse", "--abbrev-ref", "HEAD", "--show-toplevel"}, cwd)
	if err != nil {
		return nil, landedRefs{}, nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	branch := strings.TrimSpace(lines[0])
	if branch == "HEAD" {
		branch = ""
	}
	top := ""
	if len(lines) > 1 {
		top = strings.TrimSpace(lines[1])
	}
	base := landedBase(ctx, run, cwd)
	if base == "" {
		return nil, landedRefs{}, nil
	}
	changes, times, ok := changesOf(ctx, run, cwd, top)
	if !ok {
		return nil, landedRefs{}, nil
	}
	r := landedRefs{branch: branch, base: base, ahead: aheadOf(ctx, cwd, base), top: top}
	return landedFrom(r, changes), r, times
}

// landedChangesOf is landedChanges, or landedQuiet's of.
type landedChangesOf func(ctx context.Context, run gitRun, cwd, top string) (int, []int64, bool)

// landedChanges is how many changes git status lists in cwd, and when each
// was last written (landedTimes; nil without the top folder).
func landedChanges(ctx context.Context, run gitRun, cwd, top string) (int, []int64, bool) {
	status, err := run(ctx, []string{"status", "--porcelain"}, cwd)
	if err != nil {
		return 0, nil, false
	}
	var paths []string
	for _, l := range strings.Split(status, "\n") {
		if strings.TrimSpace(l) != "" {
			paths = append(paths, l)
		}
	}
	if top == "" {
		return len(paths), nil, true
	}
	return len(paths), landedTimes(top, paths), true
}

// landedRefs is what landedOf reads from refs: all but the changes.
type landedRefs struct {
	branch, base string
	ahead        int
	top          string // the work tree's top folder, "" when git didn't say
	from         gitCommits
}

func landedFrom(r landedRefs, changes int) *herdrLanded {
	l := &herdrLanded{state: "landed", branch: r.branch, base: r.base, ahead: r.ahead, changes: changes}
	switch {
	case changes > 0:
		l.state = "dirty"
	case r.ahead > 0:
		l.state = "ahead"
	}
	return l
}

// lookup is landedOf, with what it read from refs kept while they stand
// (gitRefsStamp): then only git status runs, and not even that while the
// work tree is still (landedQuiet).
func (c *landedCache) lookup(ctx context.Context, cwd string) *herdrLanded {
	l, _ := c.lookupTimes(ctx, cwd)
	return l
}

// lookupTimes is lookup, with when each change was last written.
func (c *landedCache) lookupTimes(ctx context.Context, cwd string) (*herdrLanded, []int64) {
	gitDir, stamp, ok := gitRefsStamp(cwd, refsNow())
	if !ok {
		if noBase(cwd) {
			return nil, nil
		}
		l, _, times := landedRead(ctx, c.run, cwd, c.quiet.of, func(ctx context.Context, cwd, base string) int {
			return c.ahead(ctx, cwd, base, gitCommits{})
		})
		return l, times
	}
	at := c.nowMS()
	kept, found := c.refs.get(cwd, gitDir, stamp, at)
	var from gitCommits
	if found != refsStand {
		if noBase(cwd) {
			c.refs.forget(cwd)
			return nil, nil
		}
		// Before git looks: what moves meanwhile is seen the next time.
		from = readGitCommits(cwd)
	}
	if found == refsMoved {
		if r, ok := c.moved(ctx, cwd, kept, from); ok {
			c.refs.move(cwd, gitDir, stamp, r)
			kept, found = r, refsStand
		}
	}
	if found == refsStand {
		changes, times, ok := c.quiet.of(ctx, c.run, cwd, kept.top)
		if !ok {
			return nil, nil
		}
		return landedFrom(kept, changes), times
	}
	own := c.refs.verified(cwd, gitDir)
	if !own {
		out, err := c.run(ctx, []string{"rev-parse", "--absolute-git-dir"}, cwd)
		own = err == nil && gitDirIs(out, gitDir)
	}
	l, r, times := landedRead(ctx, c.run, cwd, c.quiet.of, func(ctx context.Context, cwd, base string) int {
		if !own || !from.on(base) {
			return c.ahead(ctx, cwd, base, gitCommits{})
		}
		return c.ahead(ctx, cwd, base, from)
	})
	if l == nil {
		c.refs.forget(cwd)
		return nil, nil
	}
	if !own {
		return l, times // git looks elsewhere than findGitDir: ask it each time
	}
	r.from = from
	c.refs.put(cwd, gitDir, stamp, at, r)
	return l, times
}

// moved is was, a folder's refs before some ref file changed, brought up to
// date from the commits they name now (landedCache.ahead). false when git has
// to be asked for everything.
func (c *landedCache) moved(ctx context.Context, cwd string, was landedRefs, now gitCommits) (landedRefs, bool) {
	if now.names == "" || was.from.names != now.names || was.from.extra != now.extra {
		return landedRefs{}, false
	}
	r := was
	r.from = now
	if was.from.head != now.head || was.from.base != now.base {
		r.ahead = c.ahead(ctx, cwd, r.base, now)
	}
	return r, ctx.Err() == nil
}

// mergesToNothing is mergesToNothing: merging head into base leaves base's
// tree as it is (squashed, rebased or cherry-picked there). An older git
// without merge-tree --write-tree, or a conflict, says no.
func mergesToNothing(ctx context.Context, run gitRun, cwd, base, head string) bool {
	out, err := run(ctx, []string{"merge-tree", "--write-tree", base, head}, cwd)
	if err != nil {
		return false
	}
	merged := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	tree, err := run(ctx, []string{"rev-parse", base + "^{tree}"}, cwd)
	return err == nil && merged != "" && merged == strings.TrimSpace(tree)
}

const (
	landedTTL      = 15_000 // ms
	maxLandedCache = 256
)

type landedEntry struct {
	at    int64
	value *herdrLanded
	times []int64       // when each of value's changes was last written (landedTimes)
	done  chan struct{} // set while a lookup runs
}

// landedCache is HerdrLandedCache: answers by folder, one lookup at a time
// per folder, at most four at once.
type landedCache struct {
	once  sync.Once
	mu    sync.Mutex
	cache map[string]*landedEntry
	slots chan struct{}

	refs  refsMemo[landedRefs]
	quiet landedQuiet
	bases baseMoves
	// aheads outlives a restart: the first round after one asked git 4 s of
	// each branch far from its base.
	aheads landedAheads

	run   gitRun       // tests
	nowMS func() int64 // tests
}

func (c *landedCache) init() {
	c.once.Do(func() {
		c.cache = map[string]*landedEntry{}
		if c.run == nil {
			c.run = landedGit
		}
		if c.nowMS == nil {
			c.nowMS = func() int64 { return time.Now().UnixMilli() }
		}
		c.slots = make(chan struct{}, 4)
	})
}

func (c *landedCache) forFolder(ctx context.Context, cwd string) *herdrLanded {
	v, _ := c.forFolderTimes(ctx, cwd)
	return v
}

// forFolderTimes is forFolder, with when each change was last written.
func (c *landedCache) forFolderTimes(ctx context.Context, cwd string) (*herdrLanded, []int64) {
	c.init()
	c.mu.Lock()
	hit := c.cache[cwd]
	if hit != nil && hit.done != nil {
		done := hit.done
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		got := c.cache[cwd]
		c.mu.Unlock()
		return got.value, got.times
	}
	if hit != nil && c.nowMS()-hit.at < landedTTL {
		c.mu.Unlock()
		return hit.value, hit.times
	}
	e := &landedEntry{done: make(chan struct{})}
	if hit != nil {
		e.at, e.value, e.times = hit.at, hit.value, hit.times
	}
	c.cache[cwd] = e
	c.mu.Unlock()

	c.slots <- struct{}{}
	v, times := c.lookupTimes(ctx, cwd)
	<-c.slots
	c.mu.Lock()
	now := c.nowMS()
	c.cache[cwd] = &landedEntry{at: now, value: v, times: times}
	c.trimLocked(now)
	c.mu.Unlock()
	close(e.done)
	return v, times
}

func (c *landedCache) trimLocked(now int64) {
	if len(c.cache) <= maxLandedCache {
		return
	}
	for k, e := range c.cache {
		if e.done == nil && now-e.at >= landedTTL {
			delete(c.cache, k)
		}
	}
	for len(c.cache) > maxLandedCache {
		var oldestKey string
		var oldestAt int64
		found := false
		for k, e := range c.cache {
			if e.done != nil {
				continue
			}
			if !found || e.at < oldestAt {
				oldestKey, oldestAt, found = k, e.at, true
			}
		}
		if !found {
			break
		}
		delete(c.cache, oldestKey)
	}
}

// forPanes is forPanes: each pane's folder's state, by pane id.
func (c *landedCache) forPanes(ctx context.Context, panes []paneCwd) *jsonx.Object {
	list := make([]landedPane, len(panes))
	for i, p := range panes {
		list[i] = landedPane{pane: p.pane, cwd: p.cwd}
	}
	return c.forLandedPanes(ctx, list)
}

// forLandedPanes is forPanes with each chat's time (landedPane): a folder's
// uncommitted changes count only on the chats that could have made them
// (landedOwn).
func (c *landedCache) forLandedPanes(ctx context.Context, panes []landedPane) *jsonx.Object {
	var order []string
	byCwd := map[string][]landedPane{}
	for _, p := range panes {
		if p.cwd == "" {
			continue
		}
		if _, ok := byCwd[p.cwd]; !ok {
			order = append(order, p.cwd)
		}
		byCwd[p.cwd] = append(byCwd[p.cwd], p)
	}
	found := make([]*herdrLanded, len(order))
	times := make([][]int64, len(order))
	var wg sync.WaitGroup
	for i, cwd := range order {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i], times[i] = c.forFolderTimes(ctx, cwd)
		}()
	}
	wg.Wait()
	out := jsonx.NewObject()
	for i, cwd := range order {
		if found[i] == nil {
			continue
		}
		for _, p := range byCwd[cwd] {
			out.Set(p.pane, landedOwn(found[i], times[i], p).object())
		}
	}
	return out
}

func (s *Service) getLanded(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	h := s.session(r)
	o, err := h.op("local-panes", nil, false)
	if err != nil {
		return httpx.ErrDefer
	}
	list, _ := o.Val("panes").([]any)
	panes := make([]landedPane, 0, len(list))
	for _, v := range list {
		p, ok := jsonx.AsObject(v)
		if !ok {
			return httpx.ErrDefer
		}
		pane, ok1 := p.Val("pane").(string)
		cwd, ok2 := p.Val("cwd").(string)
		if !ok1 || !ok2 {
			return httpx.ErrDefer
		}
		// since and active come from an Alma that knows them (localPaneCwds).
		since, _ := p.Val("since").(float64)
		active, _ := p.Val("active").(float64)
		panes = append(panes, landedPane{pane: pane, cwd: cwd, since: int64(since), active: int64(active)})
	}
	res := jsonx.NewObject()
	s.landed.keepIn(s.landedFile())
	res.Set("landed", s.landed.forLandedPanes(h.ctx, panes))
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

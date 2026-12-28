package herdr

// GET /api/herdr/prs and POST /api/herdr/pr/merge (electron/herdr/prs.ts,
// HerdrPRs, and its two routes in electron/herdr/index.ts): the pull request
// each agent's folder is on, from git and gh, and Merge.
//
// Go runs the lookups, their cache, the gh-down pause, the limit of four at a
// time and the merge; Node's herdr service only says which panes are on this
// computer and their folders (the b88 bridge's local-panes and local-cwd ops,
// svc.localPaneCwds and svc.localCwdOf). Go defers before Node registered the
// herdr routes, when the bridge fails, and for a merge body express.json or
// a lone surrogate would read differently.
//
// ALMA_NODE_HERDR_PRS=1 keeps both routes in Node (with their own cache).

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// PRsEnabled is false under ALMA_NODE_HERDR_PRS=1.
func PRsEnabled() bool { return os.Getenv("ALMA_NODE_HERDR_PRS") != "1" }

func (s *Service) registerPRs(r *router.Registry) {
	if !PRsEnabled() {
		return
	}
	r.Handle(http.MethodGet, "/api/herdr/prs", Group, false, s.getPRs)
	r.Handle(http.MethodPost, "/api/herdr/pr/merge", Group, true, s.mergePR)
}

// herdrPR is HerdrPR. number is a JS number (gh's, as JSON.parse read it).
type herdrPR struct {
	number    float64
	url       string
	title     string
	state     string // OPEN, MERGED or CLOSED
	draft     bool
	branch    string
	base      string
	checks    string // "" for null
	mergeable string
	review    string // "" for null
	head      string // headRefOid: the commit the branch stood at on GitHub; not sent
}

func (p *herdrPR) object() *jsonx.Object {
	o := jsonx.NewRecord(10)
	o.Set("number", p.number)
	o.Set("url", p.url)
	o.Set("title", p.title)
	o.Set("state", p.state)
	o.Set("draft", p.draft)
	o.Set("branch", p.branch)
	o.Set("base", p.base)
	o.Set("checks", nullable(p.checks))
	o.Set("mergeable", p.mergeable)
	o.Set("review", nullable(p.review))
	return o
}

const prFields = "number,url,title,state,isDraft,headRefName,headRefOid,baseRefName,isCrossRepository,mergeable,reviewDecision,statusCheckRollup"

// checkState is checkState: a check run's or status context's state.
func checkState(c *jsonx.Object) string {
	state, isStr := c.Val("state").(string)
	if isStr && !jsonx.Truthy(c.Val("status")) {
		switch state {
		case "SUCCESS":
			return "success"
		case "PENDING", "EXPECTED":
			return "pending"
		}
		return "failure"
	}
	if c.Val("status") != "COMPLETED" {
		return "pending"
	}
	switch c.Val("conclusion") {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return "success"
	}
	return "failure"
}

// rollUpChecks is rollUpChecks; "" for null.
func rollUpChecks(rollup any) string {
	list, ok := rollup.([]any)
	if !ok || len(list) == 0 {
		return ""
	}
	n := 0
	failure, pending := false, false
	for _, c := range list {
		var st string
		switch x := c.(type) {
		case *jsonx.Object:
			if x == nil {
				continue
			}
			st = checkState(x)
		case []any:
			st = "pending" // an array has neither state nor status
		default:
			continue
		}
		n++
		failure = failure || st == "failure"
		pending = pending || st == "pending"
	}
	switch {
	case n == 0:
		return ""
	case failure:
		return "failure"
	case pending:
		return "pending"
	}
	return "success"
}

// parsePR is parsePR: gh pr view's JSON for branch, nil when it isn't this
// repository's PR for branch.
func parsePR(text, branch string) *herdrPR {
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil
	}
	d, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	num, ok := d.Val("number").(float64)
	if !ok {
		return nil
	}
	u, ok := d.Val("url").(string)
	if !ok {
		return nil
	}
	if d.Val("isCrossRepository") == true || d.Val("headRefName") != branch {
		return nil
	}
	p := &herdrPR{number: num, url: u, state: "OPEN", branch: branch, mergeable: "UNKNOWN"}
	if st := d.Val("state"); st == "MERGED" || st == "CLOSED" {
		p.state = st.(string)
	}
	p.title, _ = d.Val("title").(string)
	p.draft = d.Val("isDraft") == true
	p.base, _ = d.Val("baseRefName").(string)
	p.checks = rollUpChecks(d.Val("statusCheckRollup"))
	if m, ok := d.Val("mergeable").(string); ok {
		p.mergeable = m
	}
	p.review, _ = d.Val("reviewDecision").(string)
	p.head, _ = d.Val("headRefOid").(string)
	return p
}

// prTTL is ttlOf, in ms.
func prTTL(p *herdrPR) int64 {
	switch {
	case p == nil:
		return 120_000
	case p.state == "MERGED":
		return 60 * 60_000 // for good, but for its title
	case p.state != "OPEN":
		return 600_000
	case p.checks == "pending":
		return 30_000
	}
	return 60_000
}

const (
	// prNoneTTL is prTTL of no PR for a branch nobody has committed to or
	// pushed in prNoneAfter: with forty chats on forty old branches gh ran
	// forty times every two minutes to hear that none has one.
	prNoneTTL   = 15 * 60_000 // ms
	prNoneAfter = 60 * 60_000 // ms
)

// ttlFor is prTTL, longer for a branch at rest without a PR.
func (c *prCache) ttlFor(p *herdrPR, cwd, branch string, now int64) int64 {
	if p == nil {
		if at := branchTouched(cwd, branch); at > 0 && now-at >= prNoneAfter {
			return prNoneTTL
		}
	}
	return prTTL(p)
}

// runError is execFile's error as prs.ts reads it.
type runError struct {
	enoent  bool   // e.code === 'ENOENT'
	message string // e.message
	stderr  string // e.stderr
	exit    int    // the exit code, 0 when it didn't exit by itself
}

func (e *runError) Error() string { return e.message }

// prRun runs a command in a folder: its stdout, or a *runError (prs.ts's Run).
type prRun func(ctx context.Context, cmd string, args []string, cwd string) (string, error)

// prMaxBuffer is defaultRun's maxBuffer, per stream.
const prMaxBuffer = 4 * 1024 * 1024

// cappedBuf keeps a stream's first max bytes and stops the command when more
// comes. Its buffer has a name on purpose: embedded, its ReadFrom would show,
// and os/exec copies with that and never calls Write (postmortem 750).
type cappedBuf struct {
	buf    bytes.Buffer
	max    int
	over   bool
	cancel context.CancelFunc
}

func (b *cappedBuf) Write(p []byte) (int, error) {
	if b.over {
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.max {
		b.buf.Write(p[:b.max-b.buf.Len()])
		b.over = true
		b.cancel()
		return len(p), nil
	}
	return b.buf.Write(p)
}

// execTimeout is how long a command may take.
const execTimeout = 15 * time.Second

// execCommand is a command in a folder with gh's and git's prompts off.
func execCommand(ctx context.Context, cmd string, args []string, cwd string) *exec.Cmd {
	c := exec.CommandContext(ctx, cmd, args...)
	c.Dir = cwd
	c.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0")
	return c
}

// execRun is defaultRun: execFile with a 15 s timeout, a 4 MB maxBuffer and
// gh's and git's prompts off, with execFile's error messages.
func execRun(ctx context.Context, cmd string, args []string, cwd string) (string, error) {
	return execRunMax(ctx, cmd, args, cwd, prMaxBuffer)
}

// execRunMax is execRun with a maxBuffer of its own.
func execRunMax(ctx context.Context, cmd string, args []string, cwd string, most int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	c := execCommand(ctx, cmd, args, cwd)
	stdout := &cappedBuf{max: most, cancel: cancel}
	stderr := &cappedBuf{max: most, cancel: cancel}
	c.Stdout, c.Stderr = stdout, stderr
	err := c.Run()
	if err == nil && !stdout.over && !stderr.over {
		return jsonx.DecodeUTF8(stdout.buf.Bytes()), nil
	}
	var pe *fs.PathError
	if errors.Is(err, exec.ErrNotFound) || (errors.As(err, &pe) && pe.Op == "chdir") {
		// spawn fails with ENOENT for a missing program and a missing cwd alike
		return "", &runError{enoent: true, message: "spawn " + cmd + " ENOENT"}
	}
	e := &runError{stderr: jsonx.DecodeUTF8(stderr.buf.Bytes())}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() > 0 {
		e.exit = ee.ExitCode()
	}
	switch {
	case stdout.over:
		e.message = "stdout maxBuffer length exceeded"
	case stderr.over:
		e.message = "stderr maxBuffer length exceeded"
	default:
		e.message = "Command failed: " + cmd + " " + strings.Join(args, " ") + "\n" + e.stderr
	}
	return "", e
}

type prEntry struct {
	at     int64
	pr     *herdrPR
	flight *prFlight
}

type prFlight struct {
	done chan struct{}
	pr   *herdrPR
}

const maxPRCache = 256

// prCache is HerdrPRs: answers by folder and branch, one lookup at a time
// per key, at most four at once.
type prCache struct {
	once        sync.Once
	mu          sync.Mutex
	cache       map[string]*prEntry
	ghDownUntil int64
	slots       chan struct{}
	branches    refsMemo[prBranch]

	run   prRun        // tests
	nowMS func() int64 // tests
	limit int          // tests
}

func (c *prCache) init() {
	c.once.Do(func() {
		c.cache = map[string]*prEntry{}
		if c.run == nil {
			c.run = execRun
		}
		if c.nowMS == nil {
			c.nowMS = func() int64 { return time.Now().UnixMilli() }
		}
		if c.limit <= 0 {
			c.limit = 4
		}
		c.slots = make(chan struct{}, c.limit)
	})
}

// prBranch is branchOf's answer, and what the refs were called then.
type prBranch struct{ branch, names string }

type paneCwd struct{ pane, cwd string }

// forPanes is forPanes: the PR each pane's folder is on, by pane id.
func (c *prCache) forPanes(ctx context.Context, panes []paneCwd) *jsonx.Object {
	c.init()
	var order []string
	byCwd := map[string][]string{}
	for _, p := range panes {
		if p.cwd == "" {
			continue
		}
		if _, ok := byCwd[p.cwd]; !ok {
			order = append(order, p.cwd)
		}
		byCwd[p.cwd] = append(byCwd[p.cwd], p.pane)
	}
	found := make([]*herdrPR, len(order))
	var wg sync.WaitGroup
	for i, cwd := range order {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i] = c.forFolder(ctx, cwd)
		}()
	}
	wg.Wait()
	// Node adds them as the lookups finish; here, in the panes' order.
	out := jsonx.NewObject()
	for i, cwd := range order {
		if found[i] == nil {
			continue
		}
		for _, id := range byCwd[cwd] {
			out.Set(id, found[i].object())
		}
	}
	return out
}

// forget is forget: drops what is known of cwd.
func (c *prCache) forget(cwd string) {
	c.init()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.cache {
		if strings.HasPrefix(k, cwd+"\x00") {
			delete(c.cache, k)
		}
	}
}

func (c *prCache) forFolder(ctx context.Context, cwd string) *herdrPR {
	pr := c.lookupFolder(ctx, cwd)
	if pr == nil || !c.stillOn(ctx, cwd, pr) {
		return nil
	}
	return pr
}

// stillOn is stillOn: a merged or closed PR belongs to the folder only while
// it still stands at the PR's last commit. A long-lived branch goes on after
// its PR is merged (a main checkout kept on it): every agent in that folder
// wore the old PR's number for weeks.
func (c *prCache) stillOn(ctx context.Context, cwd string, pr *herdrPR) bool {
	if pr.state == "OPEN" || pr.head == "" {
		return true
	}
	if gitDir, _, ok := findGitDir(cwd); ok && c.branches.verified(cwd, gitDir) {
		if g := readGitCommits(cwd); g.head != "" {
			return g.head == pr.head
		}
	}
	out, err := c.run(ctx, "git", []string{"rev-parse", "HEAD"}, cwd)
	if err != nil {
		return true
	}
	at := jsonx.TrimJS(out)
	return at == "" || at == pr.head
}

func (c *prCache) lookupFolder(ctx context.Context, cwd string) *herdrPR {
	c.init()
	branch := c.branchOf(ctx, cwd)
	if branch == "" {
		return nil
	}
	key := cwd + "\x00" + branch
	c.mu.Lock()
	hit := c.cache[key]
	if hit != nil && hit.flight != nil {
		f := hit.flight
		c.mu.Unlock()
		<-f.done
		return f.pr
	}
	now := c.nowMS()
	if hit != nil && (now-hit.at < prTTL(hit.pr) || now-hit.at < c.ttlFor(hit.pr, cwd, branch, now)) {
		c.mu.Unlock()
		return hit.pr
	}
	var last *herdrPR
	var lastAt int64
	if hit != nil {
		last, lastAt = hit.pr, hit.at
	}
	if now < c.ghDownUntil {
		c.mu.Unlock()
		return last
	}
	f := &prFlight{done: make(chan struct{})}
	c.cache[key] = &prEntry{at: lastAt, pr: last, flight: f}
	c.mu.Unlock()

	c.slots <- struct{}{}
	pr, err := c.lookup(ctx, cwd, branch)
	<-c.slots
	if err != nil {
		pr = last // keep the last answer through a passing failure
	}
	c.mu.Lock()
	doneAt := c.nowMS()
	c.cache[key] = &prEntry{at: doneAt, pr: pr}
	c.trimLocked(doneAt, key)
	c.mu.Unlock()
	f.pr = pr
	close(f.done)
	return pr
}

func (c *prCache) trimLocked(now int64, keep string) {
	if len(c.cache) <= maxPRCache {
		return
	}
	for k, e := range c.cache {
		if k == keep || e == nil || e.flight != nil {
			continue
		}
		if now-e.at >= prTTL(e.pr) {
			delete(c.cache, k)
		}
	}
	for len(c.cache) > maxPRCache {
		var oldest string
		var oldestAt int64
		first := true
		for k, e := range c.cache {
			if k == keep || (e != nil && e.flight != nil) {
				continue
			}
			var at int64
			if e != nil {
				at = e.at
			}
			if first || at < oldestAt {
				oldest, oldestAt, first = k, at, false
			}
		}
		if first {
			break
		}
		delete(c.cache, oldest)
	}
}

// branchOf is branchOf: "" when detached, not a repository, or the default
// branch. It is kept while the folder's refs stand (gitRefsStamp).
func (c *prCache) branchOf(ctx context.Context, cwd string) string {
	gitDir, stamp, ok := gitRefsStamp(cwd, refsNow())
	if !ok {
		if noRepository(cwd) {
			return ""
		}
		branch, _ := c.branchOfGit(ctx, cwd)
		return branch
	}
	at := c.nowMS()
	kept, found := c.branches.get(cwd, gitDir, stamp, at)
	if found == refsStand {
		return kept.branch
	}
	names := readGitCommits(cwd).names
	if found == refsMoved && names != "" && names == kept.names {
		c.branches.move(cwd, gitDir, stamp, kept) // a commit or a push: the branch is the one it was
		return kept.branch
	}
	branch, repo := c.branchOfGit(ctx, cwd)
	if !repo {
		c.branches.forget(cwd)
		return branch
	}
	if !c.branches.verified(cwd, gitDir) {
		out, err := c.run(ctx, "git", []string{"rev-parse", "--absolute-git-dir"}, cwd)
		if err != nil || !gitDirIs(out, gitDir) {
			return branch
		}
	}
	c.branches.put(cwd, gitDir, stamp, at, prBranch{branch, names})
	return branch
}

// branchOfGit is branchOf, asking git; repo is whether git found one.
func (c *prCache) branchOfGit(ctx context.Context, cwd string) (branch string, repo bool) {
	out, err := c.run(ctx, "git", []string{"rev-parse", "--abbrev-ref", "HEAD"}, cwd)
	if err != nil {
		return "", false
	}
	branch = jsonx.TrimJS(out)
	if branch == "" || branch == "HEAD" {
		return "", true
	}
	head := ""
	if out, err := c.run(ctx, "git", []string{"symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"}, cwd); err == nil {
		head = jsonx.TrimJS(out)
	}
	main := strings.TrimPrefix(head, "origin/")
	if main == head {
		main = ""
	}
	if branch == main || (main == "" && (branch == "main" || branch == "master")) {
		return "", true
	}
	return branch, true
}

var (
	ghAuthRe  = lazyre.New(`(?i)gh auth login|not logged in|authentication`)
	ghPlainRe = lazyre.New(`(?i)no pull requests found|could not determine|not a git repository|none of the git remotes|no git remotes`)
	errOddRun = errors.New("herdr: unexpected run error")
)

func (c *prCache) lookup(ctx context.Context, cwd, branch string) (*herdrPR, error) {
	out, err := c.run(ctx, "gh", []string{"pr", "view", branch, "--json", prFields}, cwd)
	if err == nil {
		return parsePR(out, branch), nil
	}
	var e *runError
	if !errors.As(err, &e) {
		return nil, errOddRun
	}
	said := e.stderr + " " + e.message
	if e.enoent || ghAuthRe.MatchString(said) {
		c.mu.Lock()
		c.ghDownUntil = c.nowMS() + 300_000
		c.mu.Unlock()
		return nil, nil
	}
	if ghPlainRe.MatchString(said) {
		return nil, nil
	}
	return nil, err
}

// merge is merge: {ok:true} or {ok:false, error}.
func (c *prCache) merge(ctx context.Context, cwd string, number float64) *jsonx.Object {
	c.init()
	out := jsonx.NewObject()
	fail := func(msg string) *jsonx.Object {
		out.Set("ok", false)
		out.Set("error", msg)
		return out
	}
	n := jsonx.FormatNumber(number)
	c.forget(cwd)
	pr := c.forFolder(ctx, cwd)
	if pr == nil || pr.number != number {
		return fail("This folder is no longer on PR #" + n + ".")
	}
	if pr.state != "OPEN" {
		return fail("PR #" + n + " is already " + strings.ToLower(pr.state) + ".")
	}
	method := "--squash"
	if text, err := c.run(ctx, "gh", []string{"repo", "view", "--json", "squashMergeAllowed,mergeCommitAllowed,rebaseMergeAllowed"}, cwd); err == nil {
		if v, err := jsonx.Parse([]byte(text)); err == nil {
			if repo, ok := jsonx.AsObject(v); ok && repo.Val("squashMergeAllowed") == false {
				method = "--merge"
				if repo.Val("mergeCommitAllowed") == false {
					method = "--rebase"
				}
			}
		}
	}
	_, err := c.run(ctx, "gh", []string{"pr", "merge", n, method}, cwd)
	c.forget(cwd)
	if err != nil {
		msg := "gh pr merge failed"
		var e *runError
		if errors.As(err, &e) {
			if e.stderr != "" {
				msg = e.stderr
			} else if e.message != "" {
				msg = e.message
			}
		}
		lines := strings.Split(jsonx.TrimJS(msg), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		return fail(strings.Join(lines, "\n"))
	}
	out.Set("ok", true)
	return out
}

func (s *Service) getPRs(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	h := s.session(r)
	o, err := h.op("local-panes", nil, false)
	if err != nil {
		return httpx.ErrDefer
	}
	list, _ := o.Val("panes").([]any)
	panes := make([]paneCwd, 0, len(list))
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
		panes = append(panes, paneCwd{pane, cwd})
	}
	res := jsonx.NewObject()
	res.Set("prs", s.prs.forPanes(h.ctx, panes))
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (s *Service) mergePR(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o := jsonx.NewObject()
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		var ok bool
		if o, ok = httpx.JSONBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	pane, ok := o.Val("pane").(string)
	num, isNum := o.Val("number").(float64)
	// Number.isInteger(number) && number > 0
	if !ok || !isNum || math.IsInf(num, 0) || num != math.Trunc(num) || num <= 0 {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "pane and number are required")
		return nil
	}
	h := s.session(r)
	a := jsonx.NewObject()
	a.Set("pane", pane)
	c, err := h.op("local-cwd", a, false)
	if err != nil {
		return httpx.ErrDefer
	}
	cwd, _ := c.Val("cwd").(string)
	if cwd == "" {
		rpcError(w, r, http.StatusNotFound, "not_found", "no folder for this pane")
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, s.prs.merge(h.ctx, cwd, num))
	return nil
}

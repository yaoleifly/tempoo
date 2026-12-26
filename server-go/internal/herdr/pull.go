package herdr

// pull.go: one pull request by its address, for the lead that follows what
// its threads open (internal/lead/pull.go). GET prs knows a pull request by
// the folder that is on its branch; a thread that opened one from another
// work tree, or went back to main after, is on none.

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// PullInfo is a pull request with what following it takes.
type PullInfo struct {
	PR         *jsonx.Object // as GET prs has it
	Number     float64
	URL        string
	Title      string
	State      string // OPEN, MERGED or CLOSED
	Draft      bool
	AutoMerge  bool   // GitHub merges it once its checks pass
	Checks     string // failure, pending, success; "" for none
	ChecksOver bool   // no check is still to finish
	Failed     []string
	FailedAt   int64 // when the last failed check finished, ms; 0 when not known
	Head       string
	Created    int64 // ms
}

const (
	pullFields = "number,url,title,state,isDraft,headRefName,headRefOid,baseRefName,mergeable,reviewDecision,statusCheckRollup,createdAt"
	pullTTL    = 20_000 // ms; a look a caller asked for since is not answered from before
	pullFailed = 5      // names kept
	pullsKept  = 256
)

type pullEntry struct {
	at int64
	p  *PullInfo
}

// pullCache is what is known of pull requests by address.
type pullCache struct {
	mu      sync.Mutex
	byURL   map[string]pullEntry
	noMerge bool // this gh has no autoMergeRequest
}

var (
	ghFieldRe = lazyre.New(`(?i)unknown json field`)
	ghGoneRe  = lazyre.New(`(?i)could not resolve to a (pullrequest|repository)|no pull requests found|HTTP 404`)
)

// Pull is the pull request at url as GitHub has it at since (ms) or later.
// ok is false when gh couldn't be asked; nil with ok when there is no such
// pull request.
func (s *Service) Pull(ctx context.Context, url string, since int64) (p *PullInfo, ok bool) {
	c := &s.prs
	c.init()
	k := &s.pulls
	k.mu.Lock()
	e, hit := k.byURL[url]
	noMerge := k.noMerge
	k.mu.Unlock()
	now := c.nowMS()
	if hit && (now-e.at < pullTTL && e.at >= since || e.p != nil && e.p.State == "MERGED") {
		return e.p, true
	}
	c.mu.Lock()
	down := now < c.ghDownUntil
	c.mu.Unlock()
	if down {
		return nil, false
	}
	// No folder is needed: the address names the repository.
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = os.TempDir()
	}
	view := func(fields string) (string, error) {
		c.slots <- struct{}{}
		defer func() { <-c.slots }()
		return c.run(ctx, "gh", []string{"pr", "view", url, "--json", fields}, dir)
	}
	fields := pullFields
	if !noMerge {
		fields += ",autoMergeRequest"
	}
	out, err := view(fields)
	var re *runError
	if err != nil && !noMerge && errors.As(err, &re) && ghFieldRe.MatchString(re.stderr+" "+re.message) {
		k.mu.Lock()
		k.noMerge = true
		k.mu.Unlock()
		out, err = view(pullFields)
	}
	if err != nil {
		if !errors.As(err, &re) {
			return nil, false
		}
		said := re.stderr + " " + re.message
		switch {
		case re.enoent || ghAuthRe.MatchString(said):
			c.mu.Lock()
			c.ghDownUntil = c.nowMS() + 300_000
			c.mu.Unlock()
			return nil, false
		case ghGoneRe.MatchString(said):
		default:
			return nil, false
		}
	} else if p = parsePull(out); p == nil {
		return nil, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.byURL == nil || len(k.byURL) >= pullsKept {
		k.byURL = map[string]pullEntry{}
	}
	k.byURL[url] = pullEntry{at: now, p: p}
	return p, true
}

// parsePull reads gh pr view's JSON; nil when it isn't one.
func parsePull(text string) *PullInfo {
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil
	}
	d, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	branch, _ := d.Val("headRefName").(string) // whatever it is: it was asked for by address
	checks := latestChecks(d.Val("statusCheckRollup"))
	d.Set("statusCheckRollup", checks)
	pr := parsePR(jsonx.MarshalString(d), branch)
	if pr == nil {
		return nil
	}
	p := &PullInfo{PR: pr.object(), Number: pr.number, URL: pr.url, Title: pr.title, State: pr.state, Draft: pr.draft, Checks: pr.checks,
		ChecksOver: true, Head: pr.head, Created: ghTime(d.Val("createdAt"))}
	if o, ok := jsonx.AsObject(d.Val("autoMergeRequest")); ok && o != nil {
		p.AutoMerge = true
	}
	for _, x := range checks {
		c, ok := jsonx.AsObject(x)
		if !ok {
			continue
		}
		switch checkState(c) {
		case "pending":
			p.ChecksOver = false
		case "failure":
			if name := checkName(c); name != "" && len(p.Failed) < pullFailed {
				p.Failed = append(p.Failed, name)
			}
			at := ghTime(c.Val("completedAt"))
			if at == 0 {
				at = ghTime(c.Val("startedAt"))
			}
			p.FailedAt = max(p.FailedAt, at)
		}
	}
	return p
}

func checkName(c *jsonx.Object) string {
	if n, _ := c.Val("name").(string); n != "" {
		return n
	}
	n, _ := c.Val("context").(string)
	return n
}

// latestChecks is the rollup with the last run of each check: GitHub keeps
// one that failed beside the one that passed after it on the same commit.
func latestChecks(rollup any) []any {
	list, _ := rollup.([]any)
	out := make([]any, 0, len(list))
	at := map[string]int{}
	for _, x := range list {
		c, ok := jsonx.AsObject(x)
		if !ok || c == nil {
			continue
		}
		flow, _ := c.Val("workflowName").(string)
		key := flow + "\x00" + checkName(c)
		i, seen := at[key]
		if !seen {
			at[key] = len(out)
			out = append(out, c)
			continue
		}
		was, _ := jsonx.AsObject(out[i])
		if ghTime(c.Val("startedAt")) >= ghTime(was.Val("startedAt")) {
			out[i] = c
		}
	}
	return out
}

// ghTime is a time as gh writes it in ms; 0 for none ("0001-01-01…" is gh's
// for a check that hasn't finished).
func ghTime(v any) int64 {
	s, _ := v.(string)
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.Year() < 2000 {
		return 0
	}
	return t.UnixMilli()
}

// CommitsLanded is whether the commits named in shas that were made at since
// (ms) or later are all in the default branch of cwd's remote. False when
// none was, and when it can't be told.
func (s *Service) CommitsLanded(ctx context.Context, cwd string, shas []string, since int64) bool {
	return commitsLanded(ctx, landedGit, cwd, shas, since)
}

func commitsLanded(ctx context.Context, run gitRun, cwd string, shas []string, since int64) bool {
	if cwd == "" || len(shas) == 0 {
		return false
	}
	base := landedBase(ctx, run, cwd)
	if base == "" {
		return false
	}
	own := false
	for _, sha := range shas {
		// No such commit here: the word was something else.
		out, err := run(ctx, []string{"show", "-s", "--format=%cI", sha + "^{commit}", "--"}, cwd)
		if err != nil || ghTime(strings.TrimSpace(out)) < since {
			continue
		}
		if _, err := run(ctx, []string{"merge-base", "--is-ancestor", sha, base}, cwd); err != nil {
			return false
		}
		own = true
	}
	return own
}

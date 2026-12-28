package lead

// pull.go: the pull requests a lead's threads open. A stopped thread says
// where its work stands (in review, merging, settled) by its pull request,
// or by its commits when it opened none; and one whose CI fails is sent back
// to fix it, a few times, before the user hears of it.

import (
	"context"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Pull is a pull request as GitHub has it.
type Pull struct {
	PR         *jsonx.Object // as GET /api/herdr/prs has it
	Number     float64
	URL        string
	Title      string
	State      string // OPEN, MERGED or CLOSED
	Draft      bool
	AutoMerge  bool   // GitHub merges it once its checks pass
	Checks     string // failure, pending, success; "" for none
	ChecksOver bool   // no check is still to finish
	Failed     []string
	FailedAt   int64 // ms; 0 when not known
	Head       string
	Created    int64 // ms
}

// PullHost is an optional Host extension: what following a thread's pull
// requests takes. Its calls may take seconds (gh, git).
type PullHost interface {
	ChildPRer
	// Pull is the pull request at url, as of since (ms) or later; ok is
	// false when it couldn't be looked up, nil with ok when there is none.
	Pull(ctx context.Context, url string, since int64) (p *Pull, ok bool)
	// CommitsLanded is whether the commits of shas made at since (ms) or
	// later are all in the default branch of the thread's repository; false
	// when none was.
	CommitsLanded(ctx context.Context, p *Ref, shas []string, since int64) bool
	// FixCI is Settings → Git's switch: failing CI goes back to the thread.
	FixCI(ctx context.Context) bool
}

// Where a stopped thread's work stands; "" when it isn't known.
const (
	phaseReview   = "review"    // its pull request is open
	phaseMerging  = "merging"   // and GitHub merges it once it can
	phaseSettled  = "settled"   // merged or closed; or its commits are in the default branch
	phaseCIFailed = "ci_failed" // CI fails and the thread couldn't fix it
)

const (
	pullsMax     = 4 // kept per thread
	pullsSaidMax = 5 // looked up per stop
	shasSaidMax  = 12
	pullReadMax  = 40 // messages read for them
	pullJobsMax  = 12 // threads per round

	pullSeenGapMs   = 20_000 // while someone looks at the lead
	pullLiveGapMs   = 60_000 // while the lead is in use
	pullIdleGapMs   = 5 * 60_000
	pullSeenMs      = 45_000
	pullLookTimeout = 90 * time.Second

	fixTriesMax  = 3
	fixRecentMs  = 24 * 60 * 60_000 // an older failure is left alone
	fixPendingMs = 30 * 60_000      // checks that hang don't hold it for good
	fixRetryMs   = 60_000
	fixQuietMs   = 45_000
	fixAfterMs   = 10 * 60_000 // the lead hears of the stop first, but for this long
)

// pullRec is a pull request that is a thread's own.
type pullRec struct {
	URL    string
	Folder bool // the thread's folder was on its branch
	State  string
	// Past: it was settled before the thread's latest turn, whose work is
	// something else.
	Past   bool
	Tries  int    // times the thread was sent back for its CI
	Head   string // the commit the last one was about
	SentAt int64
	GaveUp bool
	Told   bool // the lead was, that it was given up
}

func (r *pullRec) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("url", r.URL)
	o.Set("state", r.State)
	for _, f := range []struct {
		k  string
		on bool
	}{{"folder", r.Folder}, {"past", r.Past}, {"gaveUp", r.GaveUp}, {"told", r.Told}} {
		if f.on {
			o.Set(f.k, true)
		}
	}
	if r.Tries > 0 {
		o.Set("tries", r.Tries)
		o.Set("head", r.Head)
		o.Set("sentAt", r.SentAt)
	}
	return o
}

func pullRecsFrom(v any) []*pullRec {
	list, _ := v.([]any)
	var out []*pullRec
	for _, x := range list {
		o, ok := x.(*jsonx.Object)
		if !ok || str(o.Val("url")) == "" {
			continue
		}
		out = append(out, &pullRec{URL: str(o.Val("url")), State: str(o.Val("state")), Folder: o.Val("folder") == true, Past: o.Val("past") == true,
			GaveUp: o.Val("gaveUp") == true, Told: o.Val("told") == true, Tries: int(num(o.Val("tries"))), Head: str(o.Val("head")), SentAt: int64(num(o.Val("sentAt")))})
	}
	return out
}

// pullWatch is what is known of a thread's pull requests this run.
type pullWatch struct {
	at     int64 // when the last look began
	readAt int64 // the stop whose words were read (liveRec.Updated); 0 for none
	shas   []string
	landed bool
	pulls  map[string]*Pull
	holdTo int64 // a send failed: not before then
}

// stopOf is when a stopped thread stopped, as far as this run knows. One
// that had before it began has no live entry. s.mu held.
func (s *Service) stopOf(c *childRec) int64 {
	if lv := s.live[c.Ref]; lv != nil {
		return lv.Updated
	}
	return s.startedAt
}

// atRest is whether a thread stopped of its own. s.mu held.
func (s *Service) atRest(c *childRec) bool {
	switch s.stateOr(c, "") {
	case "done", "idle", "stopped", "missing":
		return true
	}
	return false
}

// ── What a thread said ───────────────────────────────────────────────

var (
	pullURLRe = lazyre.New(`https?://([A-Za-z0-9.-]+)/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/(\d+)`)
	shaRe     = lazyre.New(`\b[0-9a-f]{7,40}\b`)
)

// pullsSaid is the pull requests msgs name, latest first, the folder's too
// when they name it by its number alone. A host is one gh knows: GitHub's
// own, or the folder's.
func pullsSaid(msgs []string, folder *jsonx.Object) []string {
	host, folderURL, short := "", "", (*regexp.Regexp)(nil)
	if folder != nil {
		folderURL = str(folder.Val("url"))
		if m := pullURLRe.FindStringSubmatch(folderURL); m != nil {
			host = strings.ToLower(m[1])
			short = regexp.MustCompile(`#` + m[4] + `\b`)
		}
	}
	var out []string
	seen := map[string]bool{}
	add := func(u string) {
		if !seen[u] && len(out) < pullsSaidMax {
			seen[u] = true
			out = append(out, u)
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		all := pullURLRe.FindAllStringSubmatch(msgs[i], -1)
		for j := len(all) - 1; j >= 0; j-- {
			m := all[j]
			if h := strings.ToLower(m[1]); h == "github.com" || h == "www.github.com" || h == host {
				add("https://" + strings.TrimPrefix(h, "www.") + "/" + m[2] + "/" + m[3] + "/pull/" + m[4])
			}
		}
		if short != nil && short.MatchString(msgs[i]) {
			add(folderURL)
		}
	}
	return out
}

// shasSaid is the commit ids in text. One of only digits, or only letters,
// is more likely a number or a word.
func shasSaid(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range shaRe.FindAllString(text, -1) {
		if !strings.ContainsAny(m, "0123456789") || !strings.ContainsAny(m, "abcdef") || seen[m] || len(out) == shasSaidMax {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// ── Where the work stands ────────────────────────────────────────────

// pullShown is the pull request that speaks for a thread, nil for none:
// an open one first, and of those the one that needs something.
func pullShown(recs []*pullRec, pulls map[string]*Pull) (*pullRec, *Pull) {
	rank := func(r *pullRec, p *Pull) int {
		switch {
		case p.State == "MERGED":
			return 4
		case p.State != "OPEN":
			return 5
		case r.GaveUp:
			return 0
		case p.Checks == "failure":
			return 1
		case p.Checks == "pending":
			return 2
		}
		return 3
	}
	var br *pullRec
	var bp *Pull
	for _, r := range recs {
		p := pulls[r.URL]
		if p == nil || r.Past {
			continue
		}
		if bp == nil || rank(r, p) < rank(br, bp) {
			br, bp = r, p
		}
	}
	return br, bp
}

func pullPhase(r *pullRec, p *Pull, landed bool) string {
	switch {
	case p == nil:
		if landed {
			return phaseSettled
		}
		return ""
	case p.State != "OPEN":
		return phaseSettled
	case r.GaveUp:
		return phaseCIFailed
	case p.AutoMerge:
		return phaseMerging
	case p.Draft:
		return ""
	}
	return phaseReview
}

// phaseNow is a thread's phase as shown: only a stopped one has any.
// s.mu held.
func (s *Service) phaseNow(c *childRec) string {
	if s.atRest(c) {
		return c.Phase
	}
	return ""
}

// pullNow is the thread's own pull request as shown; nil for none, or not
// looked up yet. The service's mutex held.
func (c *childRec) pullNow() *Pull {
	if c.watch == nil {
		return nil
	}
	_, p := pullShown(c.Pulls, c.watch.pulls)
	return p
}

// seenLead notes that someone looks at a lead. s.mu held.
func (s *Service) seenLead(ref string) { s.seenAt[ref] = s.now() }

// backToWork: what was settled is not what the thread works on now. The
// service's mutex held.
func (c *childRec) backToWork() {
	c.Phase = ""
	for _, r := range c.Pulls {
		if r.State == "MERGED" || r.State == "CLOSED" {
			r.Past = true
		}
	}
}

// ── Looks ────────────────────────────────────────────────────────────

type pullJob struct {
	lead, child string
	p           *Ref
	origin      string
	created     int64
	stop        int64 // the stop it is about
	last        int64 // when it was looked at last
	read        bool
	report      string
	claimed     []string
}

// followPulls looks at the pull requests that are due, off the sweep: gh
// takes its time.
func (s *Service) followPulls() {
	h, ok := s.host().(PullHost)
	if !ok {
		return
	}
	s.lock()
	defer s.mu.Unlock()
	if s.pullsBusy {
		return
	}
	now := s.now()
	var jobs []*pullJob
	for _, k := range s.order {
		l := s.leads[k]
		used := now-l.Updated < settledLeadWindowMs
		seen := now-s.seenAt[l.Ref] < pullSeenMs
		for _, c := range l.Children {
			p := ParseRef(c.Ref)
			if c.Archived || p == nil || !s.atRest(c) {
				continue
			}
			stop, w := s.stopOf(c), c.watch
			if w == nil {
				w = &pullWatch{}
			}
			var claimed []string
			open := false
			for _, r := range c.Pulls {
				if !r.Past {
					claimed = append(claimed, r.URL)
					open = open || r.State == "OPEN" || r.State == ""
				}
			}
			read := w.readAt != stop
			gap := int64(-1)
			switch {
			case !read && !open && (len(claimed) > 0 || w.landed || len(w.shas) == 0):
				// Settled, or it named nothing: until it stops again.
			case seen:
				gap = pullSeenGapMs
			case used:
				gap = pullLiveGapMs
			case open:
				gap = pullIdleGapMs
			}
			// A stop is looked at at once.
			if gap < 0 || w.at >= stop && now-w.at < gap {
				continue
			}
			j := &pullJob{lead: l.Ref, child: c.Ref, p: p, origin: c.Origin, created: c.Created, stop: stop, last: w.at, read: read, claimed: claimed}
			if lv := s.live[c.Ref]; lv != nil && lv.Report != nil {
				j.report = *lv.Report
			}
			jobs = append(jobs, j)
		}
	}
	if len(jobs) == 0 {
		return
	}
	stableSort(jobs, func(a, b *pullJob) bool { return a.last < b.last })
	if len(jobs) > pullJobsMax {
		jobs = jobs[:pullJobsMax]
	}
	s.pullsBusy = true
	s.pullsWG.Add(1)
	go func() {
		defer s.pullsWG.Done()
		defer func() {
			s.lock()
			s.pullsBusy = false
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), pullLookTimeout)
		defer cancel()
		slots := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, j := range jobs {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				s.lookPulls(ctx, h, j)
			}()
		}
		wg.Wait()
	}()
}

// lookPulls is one thread's look.
func (s *Service) lookPulls(ctx context.Context, h PullHost, j *pullJob) {
	at := s.now()
	got := map[string]*Pull{}
	gone := map[string]bool{}
	sure := true // everything it named was looked up
	look := func(u string, since int64) *Pull {
		p, ok := h.Pull(ctx, u, since)
		if ok && p == nil {
			gone[u] = true
		}
		sure = sure && ok
		if p != nil {
			got[u] = p
		}
		return p
	}
	for _, u := range j.claimed {
		look(u, j.stop)
	}
	type claim struct {
		url    string
		folder bool
	}
	var claims []claim
	var shas []string
	if j.read {
		conv, err := s.conversationOf(ctx, j.p, pullReadMax)
		var said []string
		if err == nil && conv != nil {
			for _, m := range conv.messages {
				if m.Role == "assistant" {
					said = append(said, m.Text)
				}
			}
		} else if j.p.ComputerID != "" {
			sure = false
		}
		if len(said) == 0 && j.report != "" {
			said = []string{j.report}
		}
		if len(said) > 0 {
			shas = shasSaid(said[len(said)-1])
			var folder *jsonx.Object
			if strings.Contains(strings.Join(said, "\n"), "#") || len(pullsSaid(said, nil)) > 0 {
				folder = h.ChildPR(ctx, j.p)
			}
			for _, u := range pullsSaid(said, folder) {
				inFolder := folder != nil && str(folder.Val("url")) == u
				p := got[u]
				if p == nil {
					p = look(u, 0)
				}
				// One that was there before the thread is somebody else's work
				// that it speaks of, unless the thread came with its work.
				if p != nil && p.Created > 0 && (p.Created >= j.created || inFolder && j.origin != "spawn") {
					claims = append(claims, claim{u, inFolder})
				}
			}
		}
	}

	s.lock()
	defer s.mu.Unlock()
	l := s.leads[j.lead]
	if l == nil {
		return
	}
	c, err := s.childOf(l, j.child)
	if err != nil {
		return
	}
	w := c.watch
	if w == nil {
		w = &pullWatch{pulls: map[string]*Pull{}}
		c.watch = w
	}
	was, wasPull := s.phaseNow(c), prKey(c.pullNow())
	w.at = at
	for u, p := range got {
		w.pulls[u] = p
	}
	dirty := false
	for i := len(claims) - 1; i >= 0; i-- { // the latest one last
		dirty = s.claimPull(c, claims[i].url, claims[i].folder) || dirty
	}
	kept := c.Pulls[:0:0]
	for _, r := range c.Pulls {
		if gone[r.URL] {
			dirty = true
			continue
		}
		if p := got[r.URL]; p != nil && r.State != p.State {
			r.State, dirty = p.State, true
		}
		kept = append(kept, r)
	}
	c.Pulls = kept
	if !s.atRest(c) || s.stopOf(c) != j.stop {
		// It went on meanwhile: that stop is over.
		if dirty {
			s.save()
		}
		return
	}
	if j.read {
		w.shas, w.landed = shas, false
		if sure {
			w.readAt = j.stop
		}
	}
	if !w.landed && len(w.shas) > 0 && j.p.ComputerID == "" && s.noPulls(c) {
		shas := w.shas
		s.mu.Unlock()
		landed := h.CommitsLanded(ctx, j.p, shas, j.created)
		s.lock()
		if !s.atRest(c) || s.stopOf(c) != j.stop {
			return
		}
		w.landed = landed
	}
	r, p := pullShown(c.Pulls, w.pulls)
	// Not looked up (gh is down): what was known stands.
	if ph := pullPhase(r, p, w.landed); p != nil || s.noPulls(c) {
		if c.Phase != ph {
			c.Phase, dirty = ph, true
		}
	}
	if dirty {
		s.save()
	}
	if s.phaseNow(c) != was || prKey(p) != wasPull {
		s.changed(l.Ref, c.Ref)
	}
}

func (s *Service) noPulls(c *childRec) bool {
	for _, r := range c.Pulls {
		if !r.Past {
			return false
		}
	}
	return true
}

func prKey(p *Pull) string {
	if p == nil {
		return ""
	}
	return jsonx.MarshalString(p.PR)
}

// claimPull makes a pull request c's own, whether that is new. Of two
// threads that name one it is the one whose folder is on its branch, else
// the first. s.mu held.
func (s *Service) claimPull(c *childRec, url string, folder bool) bool {
	for _, k := range s.order {
		for _, o := range s.leads[k].Children {
			if o.Ref == c.Ref {
				continue
			}
			for i, r := range o.Pulls {
				if r.URL != url {
					continue
				}
				if r.Folder || !folder {
					return false
				}
				o.Pulls = append(o.Pulls[:i:i], o.Pulls[i+1:]...)
				o.Phase = ""
				break
			}
		}
	}
	for _, r := range c.Pulls {
		if r.URL != url {
			continue
		}
		// Named again in a later turn: its folder may be on it by now.
		if folder && !r.Folder {
			r.Folder = true
			return true
		}
		return false
	}
	c.Pulls = append(c.Pulls, &pullRec{URL: url, Folder: folder, State: "OPEN"})
	if len(c.Pulls) > pullsMax {
		c.Pulls = c.Pulls[len(c.Pulls)-pullsMax:]
	}
	return true
}

// ── Failing CI ───────────────────────────────────────────────────────

type fixAct int

const (
	fixNone fixAct = iota
	fixReset
	fixSend
	fixGiveUp
)

// fixStep is what a thread's pull request calls for; stopped is how long it
// had been when that was looked up.
func fixStep(r *pullRec, p *Pull, now, stopped int64) fixAct {
	if p.State != "OPEN" || r.Past {
		return fixNone
	}
	if p.Checks == "success" && (r.Tries > 0 || r.GaveUp) {
		return fixReset
	}
	if p.Checks != "failure" || r.GaveUp {
		return fixNone
	}
	at := p.FailedAt
	if at == 0 {
		at = p.Created
	}
	if !p.ChecksOver && now-at < fixPendingMs {
		return fixNone
	}
	if r.Tries == 0 {
		if now-at > fixRecentMs {
			return fixNone
		}
		return fixSend
	}
	// The thread was sent back and stopped, and nothing ran since: it could
	// do nothing about it.
	if p.Head == r.Head && p.FailedAt <= r.SentAt {
		if stopped < fixQuietMs {
			return fixNone // a run it began may not show yet
		}
		return fixGiveUp
	}
	if r.Tries >= fixTriesMax {
		return fixGiveUp
	}
	return fixSend
}

func fixPrompt(p *Pull) string {
	n := jsonx.FormatNumber(p.Number)
	return "The CI checks are failing on PR #" + n + " (" + p.URL + "). Find the failed run with `gh pr checks " + n + "` and read its log with `gh run view <run-id> --log-failed`, fix what broke, then commit and push to its branch. If the failure is not from your change (an outage, billing, a flaky test), say which and stop."
}

func gaveUpText(n int, title string, tries int, p *Pull, gone bool) string {
	pr := "PR #" + jsonx.FormatNumber(p.Number)
	if p.Title != "" {
		pr += " \"" + p.Title + "\""
	}
	why := "after it was sent back " + times(tries) + " to fix it"
	if gone {
		why = "and its chat was closed"
	}
	failed := ""
	if len(p.Failed) > 0 {
		failed = " Failing: " + strings.Join(p.Failed, ", ") + "."
	}
	return "<lead-report> The CI of " + pr + " (" + p.URL + ") still fails, " + why + ". The pull request is thread #" + itoa(n) + "'s (\"" + title + "\")." + failed + "\n\n" +
		"Alma does not send it back again. Read what the thread found (`alma lead read " + itoa(n) + "`), then send it on if you see a way, or tell the user what fails and what they can do about it. </lead-report>"
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return itoa(n) + " times"
}

// fixPulls sends the threads whose CI fails back to it, and tells the lead
// of one that couldn't fix it.
func (s *Service) fixPulls(ctx context.Context) {
	h, ok := s.host().(PullHost)
	if !ok {
		return
	}
	type job struct {
		l    *leadRec
		c    *childRec
		r    *pullRec
		p    *Pull
		act  fixAct
		gone bool
	}
	var jobs []job
	s.lock()
	now := s.now()
	owned := map[string]bool{}
	for _, k := range s.order {
		l := s.leads[k]
		for _, c := range l.Children {
			w, stop, state := c.watch, s.stopOf(c), s.stateOr(c, "")
			took := false
			if pend := s.pending[l.Ref]; pend != nil && pend.has(c.Ref) && now-pend.since < fixAfterMs {
				took = true
			}
			for _, r := range c.Pulls {
				if r.Past || owned[r.URL] {
					continue // the same thread under another lead
				}
				owned[r.URL] = true
				if took || !l.Active || l.Held || c.Archived || w == nil || w.at < stop || now < w.holdTo || now-l.Updated > settledLeadWindowMs {
					continue
				}
				p := w.pulls[r.URL]
				if p == nil {
					continue
				}
				gone := state == "missing"
				if !gone && state != "done" && state != "idle" {
					continue
				}
				act := fixStep(r, p, now, w.at-stop)
				if act == fixSend && gone {
					act = fixGiveUp
				}
				if act != fixNone || r.GaveUp && !r.Told {
					jobs = append(jobs, job{l, c, r, p, act, gone})
					took = true
				}
			}
		}
	}
	s.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	on := h.FixCI(ctx)
	for _, j := range jobs {
		switch j.act {
		case fixReset:
			s.lock()
			j.r.Tries, j.r.Head, j.r.SentAt, j.r.GaveUp, j.r.Told = 0, "", 0, false, false
			s.rephase(j.l, j.c)
			s.mu.Unlock()
		case fixSend:
			if !on {
				continue
			}
			// Written down first: twice is worse than not at all.
			s.lock()
			was := *j.r
			j.r.Tries, j.r.Head, j.r.SentAt = j.r.Tries+1, j.p.Head, s.now()
			s.save()
			title := j.l.Title
			b := jsonx.NewObject()
			b.Set("lead", j.l.Ref)
			b.Set("child", j.c.Ref)
			b.Set("text", fixPrompt(j.p))
			s.mu.Unlock()
			if _, err := s.send(ctx, b, false); err != nil {
				log.Printf("[lead] %s: CI of %s: %v", title, j.r.URL, err)
				s.lock()
				*j.r = was
				j.c.watch.holdTo = s.now() + fixRetryMs
				s.save()
				s.mu.Unlock()
			}
			continue
		case fixGiveUp:
			if !on {
				continue
			}
			s.lock()
			j.r.GaveUp, j.r.Told = true, false
			s.rephase(j.l, j.c)
			s.mu.Unlock()
		}
		s.lock()
		tell := j.r.GaveUp && !j.r.Told
		title := s.followTitle(ctx, j.c.Ref, j.c.Title)
		leadRef, n, tries := j.l.Ref, j.c.N, j.r.Tries
		s.mu.Unlock()
		if tell && s.tellLead(ctx, leadRef, gaveUpText(n, title, tries, j.p, j.gone)) {
			s.lock()
			j.r.Told = true
			s.save()
			s.mu.Unlock()
		}
	}
}

// rephase takes the phase from what is known, and says so. s.mu held.
func (s *Service) rephase(l *leadRec, c *childRec) {
	r, p := pullShown(c.Pulls, c.watch.pulls)
	c.Phase = pullPhase(r, p, c.watch.landed)
	s.save()
	s.changed(l.Ref, c.Ref)
}

// ── What the lead reads ──────────────────────────────────────────────

// pullWords is a pull request in a few words: "PR #12 open, CI failing".
func pullWords(p *Pull) string {
	w := "PR #" + jsonx.FormatNumber(p.Number) + " "
	switch {
	case p.State == "MERGED":
		return w + "merged"
	case p.State != "OPEN":
		return w + "closed"
	case p.Draft:
		w += "draft"
	default:
		w += "open"
	}
	switch p.Checks {
	case "failure":
		w += ", CI failing"
	case "pending":
		w += ", CI running"
	case "success":
		w += ", CI passed"
	}
	if p.AutoMerge {
		w += ", merges by itself"
	}
	return w
}

// pullReport is the line a stopped thread's report has about its pull
// request; "" for none, or none looked up since it stopped. s.mu held.
func (s *Service) pullReport(c *childRec) string {
	w := c.watch
	if w == nil || w.at < s.stopOf(c) {
		return ""
	}
	r, p := pullShown(c.Pulls, w.pulls)
	if p == nil {
		return ""
	}
	out := pullWords(p) + " (" + p.URL + ")."
	if r.Tries > 0 && p.State == "OPEN" {
		out += " Alma had sent the thread back to fix its CI (" + times(r.Tries) + " so far)."
	}
	return out
}

// pullsComing is whether a thread about to be reported named a pull request
// that is still being looked up. s.mu held.
func (s *Service) pullsComing(l *leadRec, pend *pendRec) bool {
	if _, ok := s.host().(PullHost); !ok {
		return false
	}
	for _, c := range l.Children {
		lv := s.live[c.Ref]
		if pend.has(c.Ref) && !c.Archived && s.atRest(c) && lv != nil && lv.Report != nil && pullURLRe.MatchString(*lv.Report) &&
			(c.watch == nil || c.watch.at < lv.Updated) {
			return true
		}
	}
	return false
}

// pullRule is what the lead's standing instructions say of it; "" when Alma
// doesn't do it.
func (s *Service) pullRule(ctx context.Context) string {
	h, ok := s.host().(PullHost)
	if !ok || !h.FixCI(ctx) {
		return ""
	}
	return "Alma follows the pull requests your threads open: one whose CI fails goes back to its thread by itself, up to " + itoa(fixTriesMax) + " times, and you hear of it when that doesn't help. Don't start a thread, or keep one waiting, to watch CI.\n"
}

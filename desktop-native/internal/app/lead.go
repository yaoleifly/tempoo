package app

// Lead (docs/lead.md): a conversation that directs threads — Alma chats
// and herdr agents. This file keeps what the client knows about each
// conversation on screen (GET /api/lead/links, polled while it shows) and
// the pure reading of it: the dots, the counts, the banners' text. The
// views are lead_ui.go; the Hand off dialog is lead_handoff.go.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// leadRef is one conversation's lead links and its panel (UI thread).
type leadRef struct {
	ref    string
	links  *api.LeadLinks // the last full answer, nil until one came
	want   uint64         // the frame that last showed it
	wantAt time.Time
	poll   *leadPoll

	// The panel.
	open         bool
	pres         presence
	goalEdit     bool
	goalDraft    string
	goalBusy     bool
	modeBusy     bool
	showArchived bool
	menu         string // the child whose menu is up
	menuX, menuY float32
	menuShown    string
	menuPres     presence
	del          api.LeadChild // the thread its Delete asks about
	delOpen      bool
	delPres      presence
	det          leadDetailSt // the thread open in it (lead_detail.go)
	pageShown    string       // the page last drawn: det.ref, "" for the list
	pageDrawn    bool
}

type leadPoll struct {
	cancel context.CancelFunc
	kick   chan struct{}
	// nudge: a lead_changed or legion_changed came; asked again now, with
	// the etag.
	nudge chan struct{}
}

// leadQuietPoll is how often links that hold nothing (no lead, none
// leading it, no handoff: most conversations) are asked again. What
// starts one is broadcast (lead_changed, which nudges the poll), so the
// 2 s poll only kept asking the same empty answer; this is the fallback
// for a broadcast missed while the socket was down.
var leadQuietPoll = 20 * time.Second

// leadLinksEmpty: l links ref to nothing.
func leadLinksEmpty(l *api.LeadLinks) bool {
	return l != nil && l.Lead == nil && l.LedBy == nil && l.HandoffFrom == nil && len(l.HandoffTo) == 0 && len(l.Children) == 0
}

// leadNudgeAll asks every polled conversation's links again (a lead
// changed somewhere).
func (a *App) leadNudgeAll() {
	for _, r := range a.leadHub().refs {
		if r.poll != nil && r.poll.nudge != nil {
			select {
			case r.poll.nudge <- struct{}{}:
			default:
			}
		}
	}
}

// leadHub is the App's lead state (UI thread).
type leadHub struct {
	frame uint64
	refs  map[string]*leadRef
	// all is GET /api/lead/all by ref: the sidebar's marks, Lead mode's
	// check in the chat's menu.
	all       map[string]api.LeadSummary
	legionOps map[string]api.LegionOp // newest Legion op by commander ref (GET /api/legion/ops)
	allVer    int                     // counts the answers, for the sidebar's nesting (lead_nest.go)
	allAt     time.Time
	allBusy   bool
	allDirty  bool                 // lead_changed arrived while a LeadAll fetch was in flight
	goneAsked map[string]time.Time // chats the server was asked about, zero once it has them (legion_gone.go)

	// childThreads: every Alma chat a lead has started, the ones put away or
	// handed over too, which all leaves out (lead_unread.go).
	childThreads []string

	// unsupported: the server has no /api/lead (an older Alma); asked
	// again after a while.
	unsupportedAt time.Time
	noDetail      *api.Client // this one's Alma has no /api/lead/detail

	// The panel: the ref whose strip opened it, the one drawn while it
	// leaves.
	panelRef       string
	panelShown     *leadRef
	panelPres      presence
	panelCurW      float32
	panelTargetW   float32
	panelAnimating bool
	panelRoute     string
	// panelBack: the panel's conversation while it is off the screen; the
	// panel opens again when it comes back (leadHub.panelFollow).
	panelBack string

	nest leadNest // the sidebar's lead threads under their lead (lead_nest.go)

	handoff leadHandoff
	newMenu struct {
		open bool
		x, y float32
		pres presence
	}
	sortLoaded bool
	sort       leadThreadSort
	sortMenu   struct {
		open bool
		x, y float32
		pres presence
	}
}

var (
	leadHubsMu sync.Mutex
	leadHubs   = map[*App]*leadHub{}
)

func (a *App) leadHub() *leadHub {
	leadHubsMu.Lock()
	defer leadHubsMu.Unlock()
	h := leadHubs[a]
	if h == nil {
		h = &leadHub{refs: map[string]*leadRef{}, all: map[string]api.LeadSummary{}, legionOps: map[string]api.LegionOp{}}
		leadHubs[a] = h
	}
	return h
}

func (a *App) leadHubPeek() *leadHub {
	leadHubsMu.Lock()
	defer leadHubsMu.Unlock()
	return leadHubs[a]
}

// leadRefHasWorkingChild reports whether a lead ref ("alma:<id>" or
// "herdr:<pane>" / "herdr:<host>/<pane>") currently has at least one
// non-archived child thread/pane actively working or starting.
func leadRefHasWorkingChild(h *leadHub, ref string) bool {
	if h == nil || ref == "" {
		return false
	}
	if r := h.refs[ref]; r != nil && r.links != nil {
		for _, ch := range r.links.Children {
			if !ch.Archived && (ch.State == "working" || ch.State == "starting") {
				return true
			}
		}
		return false
	}
	if s, ok := h.all[ref]; ok {
		return s.Counts.Working > 0
	}
	return false
}

// leadHasWorkingChildren reports whether an Alma chat thread is a Lead with at
// least one actively working/starting child thread or pane.
func (a *App) leadHasWorkingChildren(threadID string) bool {
	if threadID == "" {
		return false
	}
	return leadRefHasWorkingChild(a.leadHubPeek(), "alma:"+threadID)
}

// leadHasAnyWorkingAlmaLead reports whether any Alma chat thread is currently
// leading at least one working/starting child.
func (a *App) leadHasAnyWorkingAlmaLead() bool {
	h := a.leadHubPeek()
	if h == nil {
		return false
	}
	seen := map[string]bool{}
	for ref := range h.refs {
		if strings.HasPrefix(ref, "alma:") {
			seen[ref] = true
			if leadRefHasWorkingChild(h, ref) {
				return true
			}
		}
	}
	for ref := range h.all {
		if strings.HasPrefix(ref, "alma:") && !seen[ref] {
			if leadRefHasWorkingChild(h, ref) {
				return true
			}
		}
	}
	return false
}

// hdsLeadHasWorkingChild reports whether Herdr pane paneID on hostID is a Lead
// with at least one working/starting child thread or pane.
func (a *App) hdsLeadHasWorkingChild(hostID, paneID string) bool {
	if paneID == "" {
		return false
	}
	h := a.leadHubPeek()
	if h == nil {
		return false
	}
	remote := hostID != "" && hostID != herdr.LocalHostID
	return leadRefHasWorkingChild(h, leadHerdrRef(hostID, remote, paneID))
}

// hdsActiveHerdrLeads returns the set of Herdr pane IDs on hostID that are
// currently leading at least one working/starting child thread or pane.
func (a *App) hdsActiveHerdrLeads(hostID string) map[string]bool {
	h := a.leadHubPeek()
	if h == nil {
		return nil
	}
	remote := hostID != "" && hostID != herdr.LocalHostID
	matchPane := func(ref string) (string, bool) {
		rest, ok := strings.CutPrefix(ref, "herdr:")
		if !ok || rest == "" {
			return "", false
		}
		if remote {
			pane, ok := strings.CutPrefix(rest, hostID+"/")
			return pane, ok && pane != ""
		}
		if strings.Contains(rest, "/") {
			return "", false
		}
		return rest, true
	}
	out := map[string]bool{}
	checked := map[string]bool{}
	for ref := range h.refs {
		if pane, ok := matchPane(ref); ok {
			checked[ref] = true
			if leadRefHasWorkingChild(h, ref) {
				out[pane] = true
			}
		}
	}
	for ref := range h.all {
		if checked[ref] {
			continue
		}
		if pane, ok := matchPane(ref); ok && leadRefHasWorkingChild(h, ref) {
			out[pane] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---- Refs ----

// leadAlmaRef is an Alma chat's ref.
func leadAlmaRef(threadID string) string {
	if threadID == "" {
		return ""
	}
	return "alma:" + threadID
}

// leadHerdrRef is a herdr chat's ref: herdr:<pane> on this computer,
// herdr:<computerId>/<pane> on another.
func leadHerdrRef(hostID string, remote bool, pane string) string {
	if pane == "" {
		return ""
	}
	if remote && hostID != "" && hostID != herdr.LocalHostID {
		return "herdr:" + hostID + "/" + pane
	}
	return "herdr:" + pane
}

// leadModeRef reports whether ref can have lead mode: an Alma chat, or a
// herdr chat on this computer (one on another is switched by that one's Alma).
func leadModeRef(ref string) bool {
	if strings.HasPrefix(ref, "alma:") {
		return true
	}
	rest, ok := strings.CutPrefix(ref, "herdr:")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// leadSelRef is the herdr chat view's ref.
func leadSelRef(sel *hdcSel) string {
	if sel == nil {
		return ""
	}
	return leadHerdrRef(sel.HostID, sel.Remote, sel.Pane.ID)
}

// leadOpenTarget is where Open goes: an Alma thread, or a herdr pane on a
// host (this computer's when the answer names none).
func leadOpenTarget(o api.LeadOpen) (threadID, hostID, pane string) {
	if o.ThreadID != "" {
		return o.ThreadID, "", ""
	}
	if o.Pane == "" {
		return "", "", ""
	}
	hostID = herdr.LocalHostID
	if o.Computer != nil && o.Computer.ID != "" {
		hostID = o.Computer.ID
	}
	return "", hostID, o.Pane
}

// leadOpen opens what o names.
func (a *App) leadOpen(o api.LeadOpen) {
	tid, host, pane := leadOpenTarget(o)
	switch {
	case tid != "":
		a.hdsHoldCurrentSideForCrossOpen(false)
		a.navigate(tid)
	case pane != "":
		if a.rcRemote() && o.Computer == nil {
			host = a.rcHostID()
		}
		a.hdsHoldCurrentSideForCrossOpen(true)
		a.rcRoot().hdsOpenPane(host, pane)
	}
}

// ---- Polling ----

// leadWant marks ref as on screen this frame and keeps its links coming:
// every 2 s, with the etag, while it shows (leadFrame stops what no longer
// does).
func (a *App) leadWant(ref string) *leadRef {
	if ref == "" {
		return nil
	}
	h := a.leadHub()
	r := h.refs[ref]
	if r == nil {
		r = &leadRef{ref: ref}
		h.refs[ref] = r
	}
	r.want, r.wantAt = h.frame, time.Now()
	if r.poll == nil && a.client != nil && !h.unsupported() {
		a.leadPollStart(r)
	}
	return r
}

// leadPeek is ref's state when it has one, without asking for it.
func (a *App) leadPeek(ref string) *leadRef {
	if ref == "" {
		return nil
	}
	return a.leadHub().refs[ref]
}

func (h *leadHub) unsupported() bool {
	return !h.unsupportedAt.IsZero() && time.Since(h.unsupportedAt) < time.Minute
}

// leadFrame runs once a frame (view.go): it stops polling what has not
// shown for a while, and keeps the sidebar's list of leads fresh.
func (a *App) leadFrame() {
	h := a.leadHub()
	h.frame++
	for _, r := range h.refs {
		if r.poll != nil && r.want+1 < h.frame && time.Since(r.wantAt) > 3*time.Second {
			r.poll.cancel()
			r.poll = nil
		}
		if r.det.poll != nil && r.det.want+1 < h.frame && time.Since(r.det.wantAt) > 3*time.Second {
			r.det.poll.cancel()
			r.det.poll = nil
		}
	}
	if a.client != nil && !h.allBusy && !h.unsupported() && time.Since(h.allAt) > 20*time.Second {
		a.leadFetchAll()
	}
}

func (a *App) leadPollStart(r *leadRef) {
	ctx, cancel := context.WithCancel(a.ctx)
	pl := &leadPoll{cancel: cancel, kick: make(chan struct{}, 1), nudge: make(chan struct{}, 1)}
	r.poll = pl
	c, ref := a.client, r.ref
	go func() {
		etag := ""
		empty := false // the last full answer linked to nothing
		for ctx.Err() == nil {
			if !a.leadWindowShown(ctx) {
				// Hidden: stop, quietly (no redraw); the next frame that
				// shows the chat starts again.
				a.onUI(func() {
					if r.poll == pl {
						r.poll = nil
					}
				})
				cancel()
				return
			}
			l, err := c.LeadLinks(ctx, ref, etag)
			if ctx.Err() != nil {
				return
			}
			wait := 2 * time.Second
			var ae *api.Error
			switch {
			case errors.As(err, &ae) && ae.Status == http.StatusNotFound && !strings.Contains(ae.Message, "lead"):
				// No such route: an Alma without leads.
				a.update(func() { a.leadHub().unsupportedAt = time.Now() })
				wait = time.Minute
			case err != nil:
				wait = 10 * time.Second
			case l.Unchanged:
				if empty {
					wait = leadQuietPoll
				}
			default:
				etag = l.Etag
				if empty = leadLinksEmpty(l); empty {
					wait = leadQuietPoll
				}
				a.update(func() {
					if r.poll == pl || r.poll == nil {
						r.links = l
						a.leadHub().allVer++
					}
				})
			}
			select {
			case <-ctx.Done():
				return
			case <-pl.kick:
				etag = ""
			case <-pl.nudge:
			case <-time.After(wait):
			}
		}
	}()
}

// leadRefresh asks for ref's links now.
func (a *App) leadRefresh(ref string) {
	if r := a.leadPeek(ref); r != nil && r.poll != nil {
		select {
		case r.poll.kick <- struct{}{}:
		default:
		}
	}
}

// leadWindowShown reports whether the main window shows (no window: a
// test, shown).
func (a *App) leadWindowShown(ctx context.Context) bool {
	if a.win == nil {
		return true
	}
	ch := make(chan bool, 1)
	a.onUI(func() { ch <- a.win.IsVisible() && !a.win.IsMinimized() })
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		return false
	case <-time.After(3 * time.Second):
		return true
	}
}

func (a *App) leadFetchAll() {
	h := a.leadHub()
	h.allBusy = true
	c := a.client
	go func() {
		leads, kids, err := c.LeadAll(a.ctx)
		var ops []api.LegionOp
		var opsOK bool
		if err == nil {
			if got, oerr := c.LegionOps(a.ctx, ""); oerr == nil {
				ops, opsOK = got, true
			}
		}
		a.update(func() {
			dirty := h.allDirty
			h.allDirty = false
			h.allBusy = false
			if dirty {
				h.allAt = time.Time{}
			} else {
				h.allAt = time.Now()
			}
			var ae *api.Error
			if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
				h.unsupportedAt = time.Now()
				return
			}
			if err == nil {
				h.all = map[string]api.LeadSummary{}
				for _, l := range leads {
					h.all[l.Ref] = l
				}
				h.childThreads = kids
				if opsOK {
					h.legionOps = lgIndexOpsByLead(ops)
				}
				h.allVer++
				a.pruneLeadChildUnread()
				a.sbTouch()
			}
			if dirty && a.client != nil && !h.unsupported() {
				a.leadFetchAll()
			}
		})
	}()
}

// leadRefreshAll fetches the list of leads on the next frame (or right after
// the in-flight fetch finishes when one is already running).
func (a *App) leadRefreshAll() {
	h := a.leadHub()
	h.allAt = time.Time{}
	if h.allBusy {
		h.allDirty = true
	}
}

// leadSummary is ref in the list of leads.
func (a *App) leadSummary(ref string) (api.LeadSummary, bool) {
	s, ok := a.leadHub().all[ref]
	return s, ok
}

// leadActive reports whether ref is in lead mode: from its own links when
// they came, else from the list of leads.
func (a *App) leadActive(ref string) bool {
	if r := a.leadPeek(ref); r != nil && r.links != nil {
		return r.links.Lead != nil && r.links.Lead.Active
	}
	s, ok := a.leadSummary(ref)
	return ok && s.Active
}

// leadSetInfo keeps an answer's LeadInfo for ref at once, before the next
// poll brings it.
func (a *App) leadSetInfo(ref string, li *api.LeadInfo) {
	if li == nil {
		return
	}
	h := a.leadHub()
	r := h.refs[ref]
	if r == nil {
		r = &leadRef{ref: ref}
		h.refs[ref] = r
	}
	if r.links == nil {
		r.links = &api.LeadLinks{Ref: ref}
	}
	l := *r.links
	l.Lead = li
	r.links = &l
	s := h.all[ref]
	s.Ref, s.Title, s.Goal, s.Active, s.Open = li.Ref, li.Title, li.Goal, li.Active, li.Open
	h.all[ref] = s
	h.allVer++
	a.sbTouch()
	a.leadRefresh(ref)
	a.leadRefreshAll()
}

// ---- Actions ----

// leadSetMode turns lead mode on or off for an Alma chat or a herdr chat here.
func (a *App) leadSetMode(ref string, on bool) {
	c := a.client
	if c == nil || ref == "" {
		return
	}
	r := a.leadWant(ref)
	r.modeBusy = true
	go func() {
		var li *api.LeadInfo
		var err error
		if on {
			li, err = c.LeadStart(a.ctx, ref, "", "")
		} else {
			li, err = c.LeadStop(a.ctx, ref)
		}
		a.update(func() {
			r.modeBusy = false
			if err != nil {
				a.showError(leadErrText(err))
				return
			}
			a.leadSetInfo(ref, li)
		})
	}()
}

// leadSaveGoal sets a lead's goal.
func (a *App) leadSaveGoal(r *leadRef, goal string) {
	c := a.client
	if c == nil {
		return
	}
	r.goalBusy = true
	ref := r.ref
	go func() {
		li, err := c.LeadGoal(a.ctx, ref, strings.TrimSpace(goal))
		a.update(func() {
			r.goalBusy = false
			if err != nil {
				a.showError(leadErrText(err))
				return
			}
			r.goalEdit = false
			a.leadSetInfo(ref, li)
		})
	}()
}

// leadArchive hides (or shows again) a lead's thread.
func (a *App) leadArchive(r *leadRef, child string, archived bool) {
	c := a.client
	if c == nil {
		return
	}
	// At once on screen; the next poll confirms.
	if r.links != nil {
		l := *r.links
		l.Children = append([]api.LeadChild(nil), l.Children...)
		for i := range l.Children {
			if l.Children[i].Ref == child {
				l.Children[i].Archived = archived
			}
		}
		r.links = &l
		a.leadHub().allVer++
	}
	ref := r.ref
	go func() {
		_, err := c.LeadArchive(a.ctx, ref, child, archived)
		a.update(func() {
			if err != nil {
				a.showError(leadErrText(err))
			}
			a.leadRefresh(ref)
		})
	}()
}

// leadDelete deletes a lead's thread and its chat.
func (a *App) leadDelete(r *leadRef, child string) {
	c := a.client
	if c == nil {
		return
	}
	a.uxCommitHaptic()
	// Off the list at once; the refresh brings it back if it stayed.
	if r.links != nil {
		l := *r.links
		l.Children = slices.DeleteFunc(slices.Clone(l.Children), func(x api.LeadChild) bool { return x.Ref == child })
		r.links = &l
		a.leadHub().allVer++
	}
	if r.det.ref == child {
		r.det.ref = ""
	}
	ref := r.ref
	go func() {
		err := c.LeadDelete(a.ctx, ref, child)
		a.update(func() {
			if err != nil {
				a.showToast(i18n.T("herdr.delete.failed", "Couldn't delete it: {{error}}", "error", leadErrText(err)))
			}
			a.leadRefresh(ref)
		})
	}()
}

// leadNewLead is New lead: a new Alma chat in lead mode, opened.
func (a *App) leadNewLead() {
	c := a.client
	if c == nil {
		a.showToast("Not connected to the Alma server yet")
		return
	}
	scope := a.ux39Active()
	if a.sidebarMode == "project" {
		if proj := a.ux53OpenProject(); proj != "" {
			scope = proj
		}
	}
	model := a.pickModelFor("")
	go func() {
		body := map[string]any{"title": api.NewThreadTitle}
		if scope != "" {
			body["workspaceId"] = scope
		}
		if model != "" {
			body["model"] = model
		}
		t, err := c.CreateThread(a.ctx, body)
		var li *api.LeadInfo
		if err == nil {
			li, err = c.LeadStart(a.ctx, leadAlmaRef(t.ID), "", "")
		}
		a.update(func() {
			if t == nil {
				a.showError(leadErrText(err))
				return
			}
			a.mergeThreadMeta(*t)
			a.sbTouch()
			ts := a.state(t.ID)
			if ts.data == nil {
				ts.data = &api.ThreadWithMessages{Thread: *t}
			}
			a.pushNav(t.ID)
			a.current = t.ID
			ts.entryFence = nowMs()
			if err != nil {
				a.showError(leadErrText(err))
				return
			}
			a.leadSetInfo(leadAlmaRef(t.ID), li)
		})
	}()
}

// leadErrText is an error as the person reads it: the server's own words.
func leadErrText(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Status == 404 && ae.Message == "Route not found" {
		// A server from before Lead.
		return i18n.T("lead.unsupported", "The Alma on this computer doesn't have Lead yet. Update it, then try again.")
	}
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// ---- Reading the links (pure) ----

// leadKids splits a lead's threads into those shown and those archived,
// in the server's order.
func leadKids(l *api.LeadLinks) (live, archived []api.LeadChild) {
	if l == nil {
		return nil, nil
	}
	for _, ch := range l.Children {
		if ch.Archived {
			archived = append(archived, ch)
		} else {
			live = append(live, ch)
		}
	}
	return live, archived
}

// ---- Thread sort (Discord: CHENTUOYAN) ----

// leadThreadSort controls how a lead's threads are ordered in the strip and
// right-hand panel, matching iOS/Android LeadThreadSort.
type leadThreadSort string

const (
	leadSortRunning leadThreadSort = "running"
	leadSortNewest  leadThreadSort = "newest"
	leadSortOldest  leadThreadSort = "oldest"
	leadSortRecent  leadThreadSort = "recent"

	leadSortPrefKey = "lead.threadSort"
)

var leadSortModes = []leadThreadSort{
	leadSortRunning,
	leadSortNewest,
	leadSortOldest,
	leadSortRecent,
}

func parseLeadSort(raw string) leadThreadSort {
	switch leadThreadSort(raw) {
	case leadSortRunning, leadSortNewest, leadSortOldest, leadSortRecent:
		return leadThreadSort(raw)
	default:
		return leadSortRunning
	}
}

func leadSortTitle(mode leadThreadSort) string {
	switch mode {
	case leadSortNewest:
		return i18n.T("lead.sort.newest", "Newest First")
	case leadSortOldest:
		return i18n.T("lead.sort.oldest", "Oldest First")
	case leadSortRecent:
		return i18n.T("lead.sort.recent", "Recently Active")
	default:
		return i18n.T("lead.sort.running", "Running First")
	}
}

// leadSortStatusRank orders the states: what waits for the user, what runs,
// what is to be looked at, and last what takes care of itself.
func leadSortStatusRank(state string) int {
	switch state {
	case "needs_you":
		return 0
	case "working", "starting":
		return 1
	case "error":
		return 2
	case "review":
		return 3
	case "merging":
		return 5
	case "settled":
		return 6
	default:
		return 4
	}
}

// leadStands is a thread's state as shown: a stopped one says where its
// work stands (review, merging, settled) when the server knows, and one
// whose pull request's CI it couldn't fix needs the user.
func leadStands(ch *api.LeadChild) string {
	if leadAtRest(ch.State) {
		switch ch.Phase {
		case "review", "merging", "settled":
			return ch.Phase
		}
	}
	return leadNeeds(ch.State, ch.Phase)
}

// leadNeeds is state, or needs_you for a stopped thread whose pull
// request's CI still fails.
func leadNeeds(state, phase string) string {
	if leadAtRest(state) && phase == "ci_failed" {
		return "needs_you"
	}
	return state
}

func leadAtRest(state string) bool { return state == "done" || state == "idle" }

func leadSortCmp(a, b api.LeadChild, mode leadThreadSort) int {
	switch mode {
	case leadSortNewest:
		if a.N != b.N {
			if a.N > b.N {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Ref, b.Ref)
	case leadSortOldest:
		if a.N != b.N {
			if a.N < b.N {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt < b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Ref, b.Ref)
	case leadSortRecent:
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		if a.N != b.N {
			if a.N > b.N {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Ref, b.Ref)
	default: // leadSortRunning
		ra, rb := leadSortStatusRank(leadStands(&a)), leadSortStatusRank(leadStands(&b))
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.N != b.N {
			if a.N > b.N {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Ref, b.Ref)
	}
}

func leadSortInPlace(kids []api.LeadChild, mode leadThreadSort) {
	if len(kids) <= 1 {
		return
	}
	slices.SortStableFunc(kids, func(a, b api.LeadChild) int {
		return leadSortCmp(a, b, mode)
	})
}

// leadKidsSorted splits a lead's threads into live and archived and sorts each
// group according to mode.
func leadKidsSorted(l *api.LeadLinks, mode leadThreadSort) (live, archived []api.LeadChild) {
	live, archived = leadKids(l)
	leadSortInPlace(live, mode)
	leadSortInPlace(archived, mode)
	return live, archived
}

func (h *leadHub) threadSort() leadThreadSort {
	if !h.sortLoaded {
		var raw string
		artPrefGet(leadSortPrefKey, &raw)
		h.sort = parseLeadSort(raw)
		h.sortLoaded = true
	}
	return h.sort
}

func (h *leadHub) setThreadSort(mode leadThreadSort) {
	mode = parseLeadSort(string(mode))
	h.sort = mode
	h.sortLoaded = true
	artPrefSet(leadSortPrefKey, string(mode))
}

// leadStripShown: the strip shows over a chat that leads a thread not
// archived, or that is in lead mode: switching it from a menu must leave
// something on screen.
func leadStripShown(l *api.LeadLinks) bool {
	live, _ := leadKids(l)
	return l != nil && l.Lead != nil && (len(live) > 0 || l.Lead.Active)
}

// leadCounts are the threads shown, by what they are doing.
type leadCounts struct{ total, working, needsYou, review, done, stopped int }

func leadCount(kids []api.LeadChild) leadCounts {
	var n leadCounts
	for _, ch := range kids {
		n.total++
		switch leadStands(&ch) {
		case "working", "starting":
			n.working++
		case "needs_you":
			n.needsYou++
		case "review":
			n.review++
		case "done", "merging", "settled":
			n.done++
		case "error", "stopped", "missing":
			n.stopped++
		}
	}
	return n
}

// leadStripText is the strip's summary — "3 threads · 2 working" — and,
// apart (it is drawn in the primary color), "1 needs you".
func leadStripText(n leadCounts) (summary, needs string) {
	if n.total == 0 {
		// Lead mode on, no thread started yet.
		return i18n.T("lead.mode", "Lead mode"), ""
	}
	parts := []string{hdcPlural("lead.threads", "{{count}} thread", "{{count}} threads", n.total)}
	switch {
	case n.working > 0:
		parts = append(parts, i18n.T("lead.nWorking", "{{count}} working", "count", strconv.Itoa(n.working)))
	case n.review > 0:
		parts = append(parts, i18n.T("lead.nReview", "{{count}} in review", "count", strconv.Itoa(n.review)))
	case n.done == n.total && n.total > 0:
		parts = append(parts, i18n.T("lead.allDone", "all done"))
	case n.done > 0:
		parts = append(parts, i18n.T("lead.nDone", "{{count}} done", "count", strconv.Itoa(n.done)))
	}
	if n.needsYou > 0 {
		needs = i18n.T("lead.nNeedsYou", "{{count}} needs you", "count", strconv.Itoa(n.needsYou))
	}
	return strings.Join(parts, " · "), needs
}

// leadDot is how a thread's state draws: its color's role, whether it
// breathes, a check for done, a ring for a thread that went wrong. In
// review it is done's color without the check; settled, the check without
// the color.
type leadDot struct {
	role    string // working | starting | primary | done | merging | error | muted | faint
	breathe bool
	check   bool
	ring    bool
}

func leadDotFor(state string) leadDot {
	switch state {
	case "working":
		return leadDot{role: "working", breathe: true}
	case "starting":
		return leadDot{role: "starting", breathe: true}
	case "needs_you":
		return leadDot{role: "primary"}
	case "done":
		return leadDot{role: "done", check: true}
	case "review":
		return leadDot{role: "done"}
	case "merging":
		return leadDot{role: "merging"}
	case "settled":
		return leadDot{role: "faint", check: true}
	case "error":
		return leadDot{role: "error", ring: true}
	case "stopped", "missing":
		return leadDot{role: "faint"}
	}
	return leadDot{role: "muted"} // idle
}

// Quiet, desaturated status signals for Lead threads (matching Alma's restrained
// monochrome surface language: color only as a small desaturated status cue;
// Discord: zkydoit).
func leadWorkingColor(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#82a3c4")
	}
	return ui.Hex("#476a8c")
}

func leadNeedsColor(p *theme.Palette) ui.Color {
	if p.Dark {
		return hdsOrange500
	}
	return ui.Hex("#a36b4f")
}

func leadDoneColor(p *theme.Palette) ui.Color {
	if p.Dark {
		return hdsEmerald500
	}
	return ui.Hex("#4d7c66")
}

func leadErrorColor(p *theme.Palette) ui.Color {
	if p.Dark {
		return hdsRed500
	}
	return ui.Hex("#a35c56")
}

func leadStateActive(state string) bool {
	return state == "working" || state == "starting" || state == "needs_you" || state == "error"
}

func leadDotColor(p *theme.Palette, role string) ui.Color {
	switch role {
	case "working":
		return leadWorkingColor(p)
	case "starting":
		return leadWorkingColor(p).Alpha(.68)
	case "primary":
		return leadNeedsColor(p)
	case "done":
		return leadDoneColor(p)
	case "merging":
		return hdsPRMerged(p)
	case "error":
		return leadErrorColor(p)
	case "faint":
		return p.MutedForeground.Alpha(.35)
	}
	return p.MutedForeground.Alpha(.7)
}

// leadStateLabel is a state in words.
func leadStateLabel(state string) string {
	switch state {
	case "starting":
		return i18n.T("lead.state.starting", "Starting")
	case "working":
		return i18n.T("lead.state.working", "Working")
	case "needs_you":
		return i18n.T("lead.state.needsYou", "Needs you")
	case "done":
		return i18n.T("lead.state.done", "Done")
	case "review":
		return i18n.T("lead.state.review", "In review")
	case "merging":
		return i18n.T("lead.state.merging", "Merging")
	case "settled":
		return i18n.T("lead.state.settled", "Settled")
	case "idle":
		return i18n.T("lead.state.idle", "Idle")
	case "error":
		return i18n.T("lead.state.error", "Error")
	case "stopped":
		return i18n.T("lead.state.stopped", "Stopped")
	case "missing":
		return i18n.T("lead.state.missing", "Gone")
	}
	return state
}

// leadAgentLabel is an agent's name.
func leadAgentLabel(agent string) string {
	switch agent {
	case "alma":
		return "Alma"
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "pi":
		return "pi"
	case "omp":
		return "omp"
	case "amp":
		return "Amp"
	case "opencode":
		return "OpenCode"
	case "devin":
		return "Devin"
	case "hermes":
		return "Hermes"
	case "agy":
		return "Antigravity"
	case "grok":
		return "Grok Build"
	case "codebuddy":
		return "CodeBuddy Code"
	}
	return agent
}

// leadCoding reports whether agent works in a folder (a coding agent).
func leadCoding(agent string) bool { return agent != "" && agent != "alma" }

// leadAgo is a short relative time: now, 3m, 2h, 5d.
func leadAgo(now time.Time, ms int64) string {
	if ms <= 0 {
		return ""
	}
	d := now.Sub(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return i18n.T("lead.ago.now", "now")
	case d < time.Hour:
		return i18n.T("lead.ago.m", "{{count}}m", "count", strconv.Itoa(int(d/time.Minute)))
	case d < 24*time.Hour:
		return i18n.T("lead.ago.h", "{{count}}h", "count", strconv.Itoa(int(d/time.Hour)))
	}
	return i18n.T("lead.ago.d", "{{count}}d", "count", strconv.Itoa(int(d/(24*time.Hour))))
}

// leadMeta is a card's second line: agent · computer · state · 3m (no
// computer for this one). The state is returned apart too, so it can take
// its own color.
func leadMeta(ch api.LeadChild, now time.Time) (before, state, after string) {
	var b []string
	b = append(b, leadAgentLabel(ch.Agent))
	if ch.Computer != nil && ch.Computer.Label != "" {
		b = append(b, ch.Computer.Label)
	}
	before = strings.Join(b, " · ") + " · "
	state = leadStateLabel(leadStands(&ch))
	if t := leadAgo(now, ch.UpdatedAt); t != "" {
		after = " · " + t
	}
	return before, state, after
}

// leadTitle is a title, or Untitled.
func leadTitle(s string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return i18n.T("lead.untitled", "Untitled")
}

// leadBanner is one line at the top of a conversation.
type leadBanner struct {
	key  string
	kind string // ledBy | from | to
	text string
	open api.LeadOpen
}

// leadBanners are the conversation's banners: who leads it, where it was
// continued from, where it was continued in.
func leadBanners(l *api.LeadLinks) []leadBanner {
	if l == nil {
		return nil
	}
	var out []leadBanner
	if l.LedBy != nil && l.LedBy.Ref != l.Ref {
		out = append(out, leadBanner{key: "led", kind: "ledBy", open: l.LedBy.Open,
			text: i18n.T("lead.banner.ledBy", "Led by {{title}}", "title", leadTitle(l.LedBy.Title))})
	}
	if f := l.HandoffFrom; f != nil {
		out = append(out, leadBanner{key: "from", kind: "from", open: f.Open,
			text: i18n.T("lead.banner.from", "Continued from {{title}}", "title", leadTitle(f.Title))})
	}
	for i, t := range l.HandoffTo {
		out = append(out, leadBanner{key: "to" + strconv.Itoa(i), kind: "to", open: t.Open, text: leadContinuedIn(t)})
	}
	return out
}

// leadContinuedIn is "Continued in <title> · Claude Code on Mac mini" (no
// computer for this one).
func leadContinuedIn(t api.LeadLinkRef) string {
	where := leadAgentLabel(t.Agent)
	if t.Computer != nil && t.Computer.Label != "" {
		where = i18n.T("lead.banner.agentOn", "{{agent}} on {{computer}}", "agent", where, "computer", t.Computer.Label)
	}
	return i18n.T("lead.banner.to", "Continued in {{title}}", "title", leadTitle(t.Title)) + " · " + where
}

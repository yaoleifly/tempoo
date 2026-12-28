package app

// Where an agent's side chat runs. A side chat about a session on another
// computer ran on this computer's Alma: the other one sent it an excerpt of
// the session and the model here answered out of that, with no way to open the
// session's file, the project or a shell. Where the other computer has an Alma
// of its own, the side chat is now that Alma's: a thread on it, answered by its
// models, about a session and a folder that are its own. It is the same side
// chat that computer and a phone connected to it show.
//
// A machine reached through Herdr's hc has no Alma, and an Alma from before
// side chats were kept on the server (GET /api/side-chats) can't list them:
// there everything stays as it was.
//
// The thread, its live answer, its composer and its models are another
// server's, so they are drawn by an App of their own, as the remote chat's are
// (rc_host.go): the dock App, one a computer, made when its Side chat tab is
// first used. It has no window, page or thread list. What it opens beside the
// chat, and the herdr page it stands on, are its parent's (artHost).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	// ux34HomePatience is how long the tab waits for a computer to say
	// whether it keeps side chats, before this one's Alma does it as before.
	ux34HomePatience = 4 * time.Second
	// ux34DockPatience is how long it waits for that computer's models and
	// settings the first time, for a question to go to the right one.
	ux34DockPatience = 8 * time.Second
	// ux34HomeRetry and ux34HomeOld are when one that did not answer, and
	// one that is too old, is asked again.
	ux34HomeRetry = 10 * time.Second
	ux34HomeOld   = 5 * time.Minute
)

// ux34Home is what is known of a computer's own side chats.
type ux34Home struct {
	yes, no bool
	asking  bool
	since   time.Time // when it was first asked
	asked   time.Time // and last
	then    []func()  // what was opened before it answered
}

// artHost is the App whose dock and herdr page a stands on: a dock App's
// parent, else a itself.
func (a *App) artHost() *App {
	if a.rc.dock {
		return a.rc.parent
	}
	return a
}

// ux34Remote reports a session on a remembered computer, whose Alma it is
// reached through. A machine's (hc) has none to run a side chat on.
func (a *App) ux34Remote(ref *ux34Agent) bool {
	return !a.rcRemote() && ref != nil && ref.remote && !ref.machine && ref.Host != herdr.LocalHostID
}

// ux34AskHome finds out whether ref's computer keeps side chats itself.
func (a *App) ux34AskHome(ref *ux34Agent) *ux34Home {
	st := a.ux34S()
	h := st.homes[ref.Host]
	if h == nil {
		if st.homes == nil {
			st.homes = map[string]*ux34Home{}
		}
		h = &ux34Home{}
		st.homes[ref.Host] = h
	}
	wait := ux34HomeRetry
	switch {
	case h.no:
		wait = ux34HomeOld
	case h.waiting():
		wait = time.Second // a tunnel just coming up
	}
	if h.yes || h.asking || !h.asked.IsZero() && time.Since(h.asked) < wait {
		return h
	}
	base := bdRemoteBase(ref.Host)
	if base == "" {
		return h
	}
	h.asking, h.asked = true, time.Now()
	if h.since.IsZero() {
		h.since = h.asked
		time.AfterFunc(ux34HomePatience, func() { a.update(func() {}) }) // ux34DocksFrame looks
	}
	c := api.NewClient(base)
	c.Remote = true
	parent := (&ux34Agent{Host: herdr.LocalHostID, Session: ref.Session}).parent()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		_, err := c.SideChats(ctx, parent)
		a.update(func() {
			h.asking = false
			var he *api.Error
			switch {
			case err == nil:
				h.yes, h.no = true, false
			case errors.As(err, &he) && he.Status == 404:
				h.no = true
			}
		})
	}()
	return h
}

// waiting reports that the tab still holds for the computer's answer.
func (h *ux34Home) waiting() bool {
	return !h.yes && !h.no && !h.since.IsZero() && time.Since(h.since) < ux34HomePatience
}

// ux34HomesDrain does what was asked for while its computer was not ready.
func (a *App) ux34HomesDrain() {
	for host, h := range a.ux34S().homes {
		if len(h.then) == 0 || h.waiting() {
			continue
		}
		if d := a.rc.docks[host]; h.yes && d != nil && !d.ux34DockReady() {
			continue
		}
		then := h.then
		h.then = nil
		for _, fn := range then {
			fn()
		}
	}
}

// ux34HomeOf is the App parentID's side chats run in, and what they belong to
// there: a itself, or the dock App of the session's computer. wait is set
// while that computer has not said yet, or its models are still coming.
func (a *App) ux34HomeOf(parentID string) (owner *App, parent string, wait *ux34Home) {
	ref := a.ux34Ref(parentID)
	if !a.ux34Remote(ref) {
		return a, parentID, nil
	}
	h := a.ux34AskHome(ref)
	if !h.yes {
		if h.waiting() {
			return a, parentID, h
		}
		return a, parentID, nil
	}
	d := a.ux34Dock(ref.Host)
	if d == nil {
		return a, parentID, nil
	}
	if !d.ux34DockReady() {
		return a, parentID, h
	}
	return d, a.ux34Settle(d, ref), nil
}

// ux34Routed runs fn on the App parentID's side chats are in, now or once its
// computer has answered. False when that is a itself, whose own code goes on.
func (a *App) ux34Routed(parentID string, fn func(owner *App, parent string)) bool {
	owner, parent, wait := a.ux34HomeOf(parentID)
	switch {
	case wait != nil:
		if a.ux34Parent() == parentID {
			a.artOpen(artTabSideChat)
		}
		wait.then = append(wait.then, func() {
			o, p, _ := a.ux34HomeOf(parentID)
			fn(o, p)
		})
		return true
	case owner != a:
		fn(owner, parent)
		return true
	}
	return false
}

// ---- the dock App ----

// ux34Dock is the dock App of the remembered computer id, made (and
// connected) the first time; nil when it can't be reached.
func (a *App) ux34Dock(id string) *App {
	r := a.rcRoot()
	if d := r.rc.docks[id]; d != nil {
		return d
	}
	base := bdRemoteBase(id)
	if base == "" {
		return nil
	}
	d := r.rcMake(id)
	d.rc.dock, d.rc.pendingAt = true, time.Now()
	d.threadsReady = true // it lists none
	if r.rc.docks == nil {
		r.rc.docks = map[string]*App{}
	}
	r.rc.docks[id] = d
	d.rcConnect(base)
	time.AfterFunc(ux34DockPatience, func() { r.update(func() {}) })
	return d
}

// ux34DockReady reports that a dock App can ask: it has its computer's models
// and settings, or has waited long enough for them.
func (a *App) ux34DockReady() bool {
	if !a.rc.dockReady {
		a.rc.dockReady = a.connected && a.modelsLoaded && a.rc.hostSelKnown || time.Since(a.rc.pendingAt) >= ux34DockPatience
	}
	return a.rc.dockReady
}

// ux34DockConnected is refreshAll for a dock App.
func (a *App) ux34DockConnected() {
	for id, ts := range a.states {
		ts.readTries = 0
		a.refetchLive(id)
	}
	a.ux34ShareOld(a.client)
}

// ux34DockWants reports an event of a dock App's own side chats: the other
// chats of its computer are the remote chat's (rcKid).
func (a *App) ux34DockWants(ev api.Event) bool {
	if ev.Type == "generating_snapshot" {
		return true
	}
	id := ev.ThreadID()
	if id == "" || a.states[id] == nil && ux34Of(id) == nil {
		var d struct {
			Context struct {
				ThreadID string `json:"threadId"`
			} `json:"context"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.Context.ThreadID == "" {
			return false
		}
		id = d.Context.ThreadID
	}
	return a.states[id] != nil || ux34Of(id) != nil
}

// ux34DocksFrame is what View does each frame for the chats it shows, for the
// dock Apps, whose own View never runs. It comes before the shortcuts, which
// ask which composer has the keyboard.
func (a *App) ux34DocksFrame(c *ui.Context) {
	a.ux34HomesDrain()
	shown := a.ux34DockShown()
	for _, d := range a.rc.docks {
		if d != shown {
			// An answer coming in out of sight asks for no frame (sf_frames.go).
			if d.sf.drawn == nil {
				d.sf.drawn = map[string]bool{}
			}
			clear(d.sf.drawn)
		}
		d.rcSync()
		d.picFrame.Add(1)
		d.msgTrimIdlePics()
		d.mpFrame(c)
		d.ltFrame()
		d.ux34OpeningFrame()
	}
}

// ux34DockShown is the dock App whose side chat is on screen, nil with none.
func (a *App) ux34DockShown() *App {
	if a.rcRemote() || len(a.rc.docks) == 0 || !a.artHdMode() {
		return nil
	}
	if s := a.artS(); !s.open || s.tab != artTabSideChat {
		return nil
	}
	sel := a.hdcSelection()
	if sel == nil {
		return nil
	}
	ref := a.ux34AgentOf(sel)
	if !a.ux34Remote(ref) {
		return nil
	}
	d := a.rc.docks[ref.Host]
	if d == nil || d.ux34S().old[ux34HomeParent(ref)] {
		return nil
	}
	return d
}

// ux34DockOverlays draws what a side chat in a dock App opens over the window.
func (a *App) ux34DockOverlays(c *ui.Context, p *theme.Palette) {
	if d := a.ux34DockShown(); d != nil {
		d.srcOverlays(c, p)
		d.polOverlays(c, p)
		d.azIgOverlay(c, p)
		d.qwPlOverlays(c, p)
		d.qwPaOverlays(c, p)
	}
}

// ux34DockEscape is Escape in a side chat of a dock App: what its composer
// has open. A turn is not stopped from here, as on the herdr page.
func (a *App) ux34DockEscape() bool {
	d := a.ux34DockShown()
	switch {
	case d == nil:
	case d.cmp.editID != "":
		d.cmp.editID, d.cmp.editText = "", ""
		return true
	case d.cmpExpandEscape(), d.n3aReplyEscape():
		return true
	}
	return false
}

// ux34DocksComposer forgets which composer has the keyboard, for the ones
// built next to say again.
func (a *App) ux34DocksComposer() {
	for _, d := range a.rc.docks {
		d.cmp.expand.focus, d.cmp.hdcEdit = "", nil
	}
}

// ux34DockNavHook is ux34DockNavigate, set in init: navigate can't name it (it
// makes Apps, whose events navigate).
var ux34DockNavHook func(*App, string)

// ux34DockNavigate is navigate for a dock App, which has no pages: a thread it
// links to is opened in that computer's Alma.
func (a *App) ux34DockNavigate(id string) {
	r, host := a.rc.parent, a.rc.host
	if herdr.IsAgentsPath(id) {
		r.navigate(id)
		return
	}
	if k := r.rcKid(host); k != nil {
		r.rcCommit(host)
		k.navigate(id)
	}
}

// ---- side chats made here before ----

// ux34HomeParent is what ref's side chats belong to on its own computer.
func ux34HomeParent(ref *ux34Agent) string {
	return (&ux34Agent{Host: herdr.LocalHostID, Session: ref.Session}).parent()
}

// ux34Older is where a dock App's parentID had its side chats before its
// computer kept them: this computer's Alma. They stay beside the new ones, and
// run where they are.
func (a *App) ux34Older(parentID string) (owner *App, parent string) {
	if !a.rc.dock || !ux34IsAgentParent(parentID) {
		return nil, ""
	}
	session, ok := strings.CutPrefix(parentID, ux34AgentPrefix+herdr.LocalHostID+":")
	if !ok {
		return nil, ""
	}
	return a.rc.parent, (&ux34Agent{Host: a.rc.host, Session: session}).parent()
}

// ux34OlderTabs is the open ones of those.
func (a *App) ux34OlderTabs(parentID string) []string {
	o, op := a.ux34Older(parentID)
	if o == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(o.ux34OpenTabs(op)), o.ux34Untouched)
}

// ux34OlderClosed is the closed ones.
func (a *App) ux34OlderClosed(parentID string) []string {
	o, op := a.ux34Older(parentID)
	if o == nil {
		return nil
	}
	return o.ux34Closed(op)
}

// ux34AllClosed is parentID's closed side chats, wherever they run, the latest
// first.
func (a *App) ux34AllClosed(parentID string) []string {
	out := a.ux34Closed(parentID)
	old := a.ux34OlderClosed(parentID)
	if len(old) == 0 {
		return out
	}
	out = append(out, old...)
	at := func(id string) int64 {
		if sd := ux34Of(id); sd != nil {
			return sd.At
		}
		return 0
	}
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]) > at(out[j]) })
	return out
}

// ux34For is the App the side chat at key runs in, and its parent there. a is
// the App whose strip shows it.
func (a *App) ux34For(parentID, key string) (*App, string) {
	if o, op := a.ux34Older(parentID); o != nil {
		p, draft := ux34DraftParent(key)
		if sd := ux34Of(key); draft && p == op || sd != nil && sd.Parent == op {
			return o, op
		}
	}
	return a, parentID
}

// ux34ShowOlder says which of the two is on screen in a dock App's tab.
func (a *App) ux34ShowOlder(parentID string, on bool) {
	if !a.rc.dock {
		return
	}
	st := a.ux34S()
	if st.old == nil {
		st.old = map[string]bool{}
	}
	st.old[parentID] = on
}

// ux34OnScreen is the side chat in the tab: a's own active one, or one from
// before.
func (a *App) ux34OnScreen(parentID string) (owner *App, parent, key string) {
	if a.ux34S().old[parentID] {
		o, op := a.ux34Older(parentID)
		if tabs := a.ux34OlderTabs(parentID); o != nil && len(tabs) > 0 {
			if k := o.ux34ActiveKey(op); slices.Contains(tabs, k) {
				return o, op, k
			}
			return o, op, tabs[len(tabs)-1]
		}
		a.ux34ShowOlder(parentID, false)
	}
	return a, parentID, a.ux34ActiveKey(parentID)
}

// ux34NoteShown remembers that a side chat a runs was on screen, for ux34Settle.
func (a *App) ux34NoteShown(parentID string) {
	st := a.ux34S()
	if st.shown == nil {
		st.shown = map[string]bool{}
	}
	st.shown[parentID] = true
}

// ux34Settle has d know the session of ref, and the first time takes along
// what was typed about it here and not sent.
func (a *App) ux34Settle(d *App, ref *ux34Agent) string {
	mine := *ref
	mine.Host, mine.Away, mine.remote = herdr.LocalHostID, false, false
	key := mine.parent()
	st := d.ux34S()
	if old := st.agents[key]; old == nil || *old != mine {
		if st.agents == nil {
			st.last, st.agents = map[string]*ux34Agent{}, map[string]*ux34Agent{}
		}
		st.agents[key] = &mine
	}
	if st.settled[key] {
		return key
	}
	if st.settled == nil {
		st.settled = map[string]bool{}
	}
	st.settled[key] = true
	from := ref.parent()
	mineSt := a.ux34S()
	if mineSt.shown[from] {
		// Asked here while its computer had not answered: it stays on screen.
		d.ux34ShowOlder(key, true)
	}
	for _, k := range slices.Clone(a.ux34OpenTabs(from)) {
		if !ux34IsDraftKey(k) || ux34Busy[k] || len(a.cmp.atts[k]) > 0 {
			continue // a file is this computer's: its side chat stays here
		}
		text := a.draft[k]
		if text == "" {
			text = a.uxDrafts().all[k].Text
		}
		cite := a.n3aS().pending[k]
		if strings.TrimSpace(text) == "" && cite == nil {
			continue
		}
		typing := a.n3aS().focusKey == k // it has the keyboard
		d.ux34SetActiveSide(key, "")
		to := d.ux34ActiveKey(key)
		d.uxDraftTake(to, text)
		if cite != nil {
			d.n3aS().pending[to] = cite
		}
		if run, ok := mineSt.run[k]; ok {
			d.ux34SetCanRun(to, run)
		}
		a.ux34CloseTab(from, k)
		if typing {
			d.ux34ShowOlder(key, false)
			d.ux34Ask(to, "")
		}
	}
	return key
}

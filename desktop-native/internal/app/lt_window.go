package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A long thread opens with its latest page. A conversation of 10,000
// messages used to come over whole before it showed (tens of MB, past the
// HTTP timeout on a slow link: "0 messages" and a spinner, then an error).
// The entry fetch asks for the last ltTail messages of the active path
// (GET /api/threads/:id?tail=N); reaching the top of the list asks for the
// ltPage before the first one held (?before=<id>&limit=N), which come in
// above it with the list kept where it was.
//
// The ledger's rules hold: a windowed snapshot is merge-only for what it
// does not cover. ltStitch puts the held messages before the window back
// in front of it, so a tail fetch never reads as the server removing them.

const (
	ltTail = 300
	ltPage = 200
)

type ltWindow struct {
	earlier int       // active-path messages before the first one held
	loading bool      // a page of earlier messages is on its way
	retryAt time.Time // a failed page waits until then

	// Every message the user sent on the path (GET /api/threads/:id/turns),
	// while some of it is not held: the message rail (chatview_list.go)
	// built from the held messages alone left out every earlier prompt and
	// numbered the rest from there. nil: not known (an older server, or not
	// asked yet); the held messages are the rail, as before.
	turns      []api.ThreadTurn
	turnsKey   string    // what turns answers: the last prompt held
	turnsAsk   string    // the key a request is on its way for
	turnsVer   int       // bumped when turns changes
	turnsRetry time.Time // a failed request waits until then
}

// ltStitch is the snapshot a windowed fetch stands for: the held messages
// before its window, then the window. A whole read (an older server) is
// itself the whole path.
func (a *App) ltStitch(ts *threadState, snap *api.ThreadWithMessages) *api.ThreadWithMessages {
	if snap == nil || snap.MessagesOffset == nil {
		ts.lt.earlier = 0
		return snap
	}
	off := *snap.MessagesOffset
	var prefix []api.Message
	if off > 0 && ts.data != nil && ts.data.ID == snap.ID {
		in := make(map[string]bool, len(snap.Messages))
		for i := range snap.Messages {
			in[snap.Messages[i].ID] = true
		}
		// The held messages before the first one the window has. None in
		// common (more than a window came while away): the held ones are
		// all older, and the list starts again from the window.
		for i := range ts.data.Messages {
			m := &ts.data.Messages[i]
			if in[m.ID] {
				prefix = ts.data.Messages[:i]
				break
			}
		}
	}
	var pathSet map[string]bool
	if len(snap.Metadata) > 0 {
		var meta struct {
			ActivePath []string `json:"activePath"`
		}
		if json.Unmarshal(snap.Metadata, &meta) == nil && len(meta.ActivePath) > 0 {
			pathSet = make(map[string]bool, len(meta.ActivePath))
			for _, id := range meta.ActivePath {
				pathSet[id] = true
			}
		}
	}
	keep := make([]api.Message, 0, len(prefix)+len(snap.Messages))
	for _, m := range prefix {
		if ts.ledger.IsTombstoned(m.ID) {
			continue
		}
		if pathSet != nil && !pathSet[m.ID] {
			continue
		}
		keep = append(keep, m)
	}
	ts.lt.earlier = max(0, off-len(keep))
	out := *snap
	out.Messages = append(keep, snap.Messages...)
	o := ts.lt.earlier
	out.MessagesOffset = &o
	return &out
}

// ltLoadEarlier asks for the page before the first message held once the
// top of the list is in view.
func (a *App) ltLoadEarlier(c *ui.Context, ts *threadState, msgs []api.Message) {
	if ts.lt.loading || len(msgs) == 0 || !a.ltMayPage(ts) {
		return
	}
	if first, last := ts.list.Visible(); last < first || first > 3 {
		return
	}
	if wait := time.Until(ts.lt.retryAt); wait > 0 {
		c.After(wait)
		return
	}
	a.ltFetchEarlier(ts, msgs[0].ID)
}

// ltMayPage says there are earlier messages to ask for. Side chats carry
// the parent thread's history silently before side.Base: never load
// earlier pages that belong only to the parent history.
func (a *App) ltMayPage(ts *threadState) bool {
	if ts.lt.earlier <= 0 || a.client == nil {
		return false
	}
	side := ux34Of(ts.id)
	return side == nil || side.Base <= 0 || ts.lt.earlier > side.Base
}

// ltFetchEarlier asks for the page before anchor (the first message held):
// the top of the list reached, or a jump to a message further back
// (td_today.go, ux12_find.go).
func (a *App) ltFetchEarlier(ts *threadState, anchor string) {
	id, cl := ts.id, a.client
	ts.lt.loading = true
	go func() {
		page, err := cl.ThreadWindow(a.ctx, id, 0, anchor, ltPage)
		a.update(func() {
			ts := a.states[id]
			if ts == nil {
				return
			}
			ts.lt.loading = false
			if err != nil {
				ts.lt.retryAt = time.Now().Add(3 * time.Second)
				if e, ok := err.(*api.Error); ok && e.Status == 409 {
					// The anchor left the path (a retry or an edit): the
					// tail again, which says how much is earlier now.
					a.fetchThread(id)
				}
				return
			}
			a.ltPrepend(ts, anchor, page)
		})
	}()
}

// ltPrepend puts a page of earlier messages above the held ones. Adding
// only, so it is merge-only by construction; a list that changed under
// the request (its first message is no longer the anchor) asks again.
func (a *App) ltPrepend(ts *threadState, anchor string, page *api.ThreadWithMessages) {
	if ts.data == nil || len(ts.data.Messages) == 0 || ts.data.Messages[0].ID != anchor || page.MessagesOffset == nil {
		return
	}
	held := make(map[string]bool, len(ts.data.Messages))
	for i := range ts.data.Messages {
		held[ts.data.Messages[i].ID] = true
	}
	add := make([]api.Message, 0, len(page.Messages)+len(ts.data.Messages))
	for _, m := range page.Messages {
		if !held[m.ID] && !ts.ledger.IsTombstoned(m.ID) {
			add = append(add, m)
		}
	}
	next := *ts.data
	next.Messages = append(add, ts.data.Messages...)
	ts.lt.earlier = *page.MessagesOffset
	a.setMessages(ts, &next, "earlier")
}

// ltSpinner is the small spinner at the top while a page is on its way.
func (a *App) ltSpinner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if !ts.lt.loading {
		return
	}
	ui.Row(c.Key("lt-spinner")).Absolute().Left(0).Right(0).Top(52).Justify(ui.Center).PassThrough().Children(func() {
		ui.Spinner(c).FontSize(textBody).TextColor(p.MutedForeground)
	})
}

// ltLastPrompt is the id of the last message the user sent among msgs.
func ltLastPrompt(msgs []api.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role() == "user" {
			return msgs[i].ID
		}
	}
	return ""
}

// ltTurnsFetch asks for the thread's list of prompts in the background
// while part of it is not held: on entering it, and again when a new
// prompt comes in.
func (a *App) ltTurnsFetch(ts *threadState) {
	if ts.lt.earlier <= 0 || ts.data == nil || a.client == nil {
		return
	}
	key := ltLastPrompt(ts.data.Messages)
	if key == ts.lt.turnsKey || key == ts.lt.turnsAsk || time.Now().Before(ts.lt.turnsRetry) {
		return
	}
	ts.lt.turnsAsk = key
	id, cl := ts.id, a.client
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		turns, err := cl.ThreadTurns(ctx, id)
		a.update(func() {
			ts := a.states[id]
			if ts == nil || ts.lt.turnsAsk != key {
				return // asked again since
			}
			ts.lt.turnsAsk = ""
			if err != nil {
				if e, ok := err.(*api.Error); !ok || e.Status != 404 {
					ts.lt.turnsRetry = time.Now().Add(10 * time.Second)
					return // the list from before stands
				}
				turns = nil // a server without the list
			}
			ts.lt.turns, ts.lt.turnsKey = turns, key
			ts.lt.turnsVer++
		})
	}()
}

package app

// The shell gaps (w8): thread activation (Chat.tsx), the persisted unread
// marks (UnreadThreadsContext.tsx), the prompt app runner's "not found"
// and Quick Chat's Cmd/Ctrl+Shift+Space.

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w8UnreadKey is UnreadThreadsContext's localStorage key.
const w8UnreadKey = "alma.unreadThreadIds"

// w8Tick is the main view's per-frame w8 work: the palette for the drag
// cues, the unread marks' load / save / focus rule, the thread
// activation and a project reorder's end.
func (a *App) w8Tick(c *ui.Context, p *theme.Palette) {
	st := a.w8()
	st.pal = p
	st.chipLive = false // w8ChipDrag sets it while a chip drags
	a.w8ProjDragTick(c)
	a.z9DragTick(c)      // z9_threadorder.go
	a.botsDragTick(c)    // bots_order.go
	ux37Flush(c)         // ux37_copy_thread.go
	if a.qwQuickChat() { // Quick Chat keeps no unread marks and opens no Chat page
		return
	}
	a.w8Unread(c, st)
	a.w8Activate(st)
}

// ---- unread ----

// w8Unread loads the persisted marks once, saves them when they change,
// and clears the open thread's mark when the window gets the focus back.
func (a *App) w8Unread(c *ui.Context, st *w8State) {
	if !st.unreadLoaded {
		st.unreadLoaded = true
		if raw, ok := cvLocalGet(w8UnreadKey); ok {
			var ids []string
			if json.Unmarshal([]byte(raw), &ids) == nil {
				for _, id := range ids {
					if id != "" {
						if a.unread == nil {
							a.unread = map[string]bool{}
						}
						a.unread[id] = true
					}
				}
			}
		}
		if a.threadsReady {
			a.rsApplyReadAt(a.threads) // rs_readsync.go
		}
		a.pruneLeadChildUnread()
		st.unreadSaved = w8UnreadSig(a.unread)
	}
	if a.threadsReady {
		showLead := a.showLeadChildrenInUnread()
		if !st.leadUnreadSeen || (st.leadUnreadShow && !showLead) {
			st.leadUnreadSeen = true
			if !showLead {
				a.pruneLeadChildUnread()
			}
		}
		st.leadUnreadShow = showLead
	}
	focused := c.WindowFocused()
	if focused && st.focusSeen && !st.focused && a.current != "" && a.current != ux36Held {
		a.rsRead(a.current) // window focus → markRead(active), on every device
	}
	st.focused, st.focusSeen = focused, true
	if sig := w8UnreadSig(a.unread); sig != st.unreadSaved {
		st.unreadSaved = sig
		ids := make([]string, 0, len(a.unread))
		for id, on := range a.unread {
			if on {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		if b, err := json.Marshal(ids); err == nil {
			cvLocalSet(w8UnreadKey, string(b))
		}
	}
}

// w8UnreadSig is a cheap fingerprint of the marks (no allocation): their
// count and an order-free sum of their ids' FNV hashes.
func w8UnreadSig(m map[string]bool) [2]uint64 {
	var n, sum uint64
	for id, on := range m {
		if !on {
			continue
		}
		n++
		h := uint64(14695981039346656037)
		for i := 0; i < len(id); i++ {
			h ^= uint64(id[i])
			h *= 1099511628211
		}
		sum += h
	}
	return [2]uint64{n, sum}
}

// w8OnCompleted is generation_completed's unread rule: a reply that
// finished anywhere but in front of the user (its thread open AND the
// window focused) is marked; a quiet completion never is.
func (a *App) w8OnCompleted(ev api.Event) {
	var d struct {
		ThreadID string `json:"threadId"`
		Quiet    bool   `json:"quiet"`
	}
	if json.Unmarshal(ev.Data, &d) != nil || d.ThreadID == "" || d.Quiet {
		return
	}
	st := a.w8()
	if d.ThreadID == a.current && st.focused {
		return
	}
	if !a.showLeadChildrenInUnread() && a.isLeadChildThread(d.ThreadID) {
		return
	}
	a.unread[d.ThreadID] = true
}

// ---- activate ----

// w8Activate is Chat.tsx's activateThread effect: every conversation that
// opens (the routed one and each split pane beside it) tells the server,
// which loads its plugins; failures are only logged there.
func (a *App) w8Activate(st *w8State) {
	cl := a.client
	if a.current == "" {
		st.actCur, st.actIDs = "", nil
		return
	}
	if cl == nil || (a.current == st.actCur && a.cvs.ver == st.actVer) {
		return
	}
	prev := map[string]bool{}
	for _, id := range st.actIDs {
		prev[id] = true
	}
	ids := []string{a.current}
	if t := cvSplitTreeOf(a.cvs.trees, a.current); t != nil {
		ids = cvSplitLeaves(cvSplitNode{br: t}, nil)
	}
	routedChanged := a.current != st.actCur
	st.actCur, st.actVer, st.actIDs = a.current, a.cvs.ver, ids
	send := w8ActivationOrder(ids, prev, a.current, routedChanged)
	if len(send) == 0 {
		return
	}
	go func() {
		for _, id := range send {
			_ = cl.ActivateThread(context.WithoutCancel(a.ctx), id)
		}
	}()
}

// w8ActivationOrder is which conversations to activate, in order: the
// panes not activated before, then the routed one last, also when it was
// open already (a pane opened beside it, or routing moved to it). A plugin
// takes the thread it last heard thread.activated for as the current one,
// and its status bar item, shown in the routed composer only, has that
// thread's numbers (Discord: tangcuyu). Sent one after another, so the
// routed one is the last a plugin hears.
func w8ActivationOrder(ids []string, prev map[string]bool, routed string, routedChanged bool) []string {
	var out []string
	for _, id := range ids {
		if prev[id] || id == "" || id == routed {
			continue
		}
		out = append(out, id)
	}
	if routed != "" && (routedChanged || !prev[routed] || len(out) > 0) {
		out = append(out, routed)
	}
	return out
}

// ---- the prompt app runner ----

// w8PaErr is the last prompt app load failure's message for its window:
// "Prompt app not found" for a missing app (getPromptApp() → null),
// "Failed to load prompt app" otherwise.
var w8PaErr = map[*App]string{}

// w8PaErrNote notes why the runner's load failed, before its error
// window opens.
func (a *App) w8PaErrNote(err error) {
	msg := "Failed to load prompt app"
	var ae *api.Error
	if errors.As(err, &ae) && (ae.Status == 404 || strings.Contains(strings.ToLower(ae.Message), "not found")) {
		msg = "Prompt app not found"
	}
	w8PaErr[a] = msg
}

func (a *App) w8PaErrText() string {
	if s := w8PaErr[a]; s != "" {
		return s
	}
	return "Failed to load prompt app"
}

// ---- Quick Chat ----

// w8QcKeys is QuickChat.tsx's keydown: Shift with Ctrl or Cmd and Space
// closes the panel. It follows the quickChat binding: a changed one closes
// with its own keys, an unassigned one with none.
func (a *App) w8QcKeys(c *ui.Context) {
	v, ok := a.palBinding("quickChat") // palette_keys.go
	if !ok {
		return
	}
	if def := (kbSConfig{mac: "Cmd+Shift+Space", other: "Ctrl+Shift+Space"}); !kbSSameKeys(v, def.def()) {
		if mods, key, ok := kbSParse(v); ok && c.Shortcut(mods, key) {
			a.qwQcClose()
		}
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeySpace) || c.Shortcut(ui.Ctrl|ui.Shift, ui.KeySpace) {
		a.qwQcClose()
	}
}

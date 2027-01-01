package app

// SelectionReferenceToolbar in the dock's @ page (MentionInspector's
// data-selection-source="mentions"): text selected there gets the same
// pill as a message's:
//   - a thread's turns (MentionThreadView) carry their message and thread
//     (data-selection-message-id / data-selection-thread-id), so "Mention
//     selection" saves the snippet against that thread and message;
//   - the rest of the page (summary, body) carries neither: the snippet
//     belongs to the thread in view, with no message;
//   - either way the mention goes into the composer of the thread in view,
//     as do "Add as reference" and the quick actions.
//
// Translate is offered for a turn's text (w1_selection.go renders the
// translation in place there).

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

type w5SelState struct {
	// srcs is each selectable root of the @ page by element id.
	srcs map[uint64]w5SelSrc
	// snip is the @-page selection the pill was last opened for, so the
	// snippet dialog can save it against its own thread.
	snip w5SelSrc
	text string
}

type w5SelSrc struct {
	threadID, msgID string
}

// w5SelSource registers el, a Selectable root, as @-page text from message
// msgID of thread threadID (either may be empty).
func (a *App) w5SelSource(el ui.Element, threadID, msgID string) ui.Element {
	st := &a.w5().sel
	if st.srcs == nil || len(st.srcs) > 256 {
		st.srcs = map[uint64]w5SelSrc{}
	}
	st.srcs[el.ID()] = w5SelSrc{threadID, msgID}
	return el
}

// w5SelBox is a Selectable column registered as @-page text with no
// message, holding body.
func (a *App) w5SelBox(c *ui.Context, body func()) {
	a.w5SelSource(ui.Column(c).FillWidth().Selectable(), "", "").Children(body)
}

// w5SelEvaluate is msgSelEvaluate's hook: a selection in the @ page opens
// the pill for its source. It reports whether the selection was the @
// page's.
func (a *App) w5SelEvaluate(st *msgSelToolbar, sel ui.TextSelection, sig string, ts *threadState) bool {
	ws := &a.w5().sel
	src, ok := ws.srcs[sel.Scope]
	if !ok {
		return false
	}
	text := strings.TrimSpace(strings.Join(msgSelLines(sel.Parts), "\n"))
	if n := len([]rune(text)); n < msgSelMin || n > msgSelMax {
		return true
	}
	ws.snip, ws.text = src, text
	ax, ay := msgSelAnchor(sel)
	*st = msgSelToolbar{open: true, sig: sig, evaluated: sig + "@" + ts.id, text: text, msgID: src.msgID, threadID: ts.id, rect: sel.Rect,
		ax: ax, ay: ay, free: true, parts: append([]ui.SelectedText(nil), sel.Parts...), w: st.w, h: st.h, lists: st.lists,
		translatable: src.msgID != "" && msgOffersTranslation(text, a.msgTranslateTarget()),
		busy:         st.busy, busyX: st.busyX, busyY: st.busyY, busyW: st.busyW}
	return true
}

// w5SnipSource is the thread a snippet of text from message msgID is saved
// against: the @-page source's (sourceThreadId ?? threadId), else threadID.
func (a *App) w5SnipSource(text, msgID, threadID string) string {
	ws := &a.w5().sel
	if ws.text == text && ws.snip.msgID == msgID && ws.snip.threadID != "" {
		return ws.snip.threadID
	}
	return threadID
}

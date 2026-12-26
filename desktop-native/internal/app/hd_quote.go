package app

import (
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The file preview's Quote popup (tk_quote.go) in a herdr chat's dock. The
// herdr page has no Alma thread (a.current is ""), and Alma's quote card
// and references belong to its own composer, which is not on screen: so a
// popup that worked on them did nothing at all there. In a herdr chat each
// action lands in the pane's own composer instead:
//
//   - Quote selection puts the passage over the composer as Alma's quote
//     card (tkQuoteCardOf); it goes to the agent as a Markdown quote with
//     where it is from (hdQuoteSend).
//   - Add as reference attaches path:lines, a file tile beside the
//     composer's other attachments: the agent works in that folder and
//     reads the lines itself.
//   - A selection action (chat.selectionActions) is sent to the agent, or
//     put under a draft already typed, as Alma's chat does.
//   - The dock's terminal and browser too: Alma's composer sinks
//     (tkSetQuote, msgQuickSend, msgScratchText, bpScratch) each come here
//     first when a herdr chat's dock is on screen, so no path from that
//     page reaches an Alma thread. Herdr has no scratch references: text
//     becomes a quote, a page, image or video a link tile.

// hdQuoteDraft is the composer of the herdr pane whose dock is on screen;
// nil off the herdr page.
func (a *App) hdQuoteDraft() *hdcDraft {
	if !a.artHdMode() || a.sideHd != "" { // a side chat has its own composer
		return nil
	}
	owner := a.artOwner()
	if !artIsHd(owner) {
		return nil
	}
	return a.hdcSt().draft(strings.TrimPrefix(owner, "hd:")) // artHdOwnerOf: "hd:" + the draft's host:pane
}

// hdQuoteShowChat brings the chat back beside a dock that fills the
// window, so the composer the action went to is on screen.
func (a *App) hdQuoteShowChat() {
	if a.bpFocusActive() {
		a.bpSetFocus(false)
	}
}

// hdQuoteFile is Quote selection: q over the composer, the caret after
// what is typed.
func (a *App) hdQuoteFile(d *hdcDraft, q *tkQuote) {
	d.quote = q
	d.caret, d.focus = utf8.RuneCountInString(d.text), true
	a.hdQuoteShowChat()
}

// hdQuoteRefName is a reference tile's name: the file and its lines.
func hdQuoteRefName(path string, start, end int) string {
	n := filepath.Base(path)
	if start > 0 {
		n += " L" + strconv.Itoa(start)
		if end > 0 && end != start {
			n += "-" + strconv.Itoa(end)
		}
	}
	return n
}

// hdQuoteRef is Add as reference: path:lines as an attachment, sent in
// front of the message as the composer's files are.
func (a *App) hdQuoteRef(d *hdcDraft, path string, start, end int) {
	a.hdQuoteAttach(d, tkQuoteWhere(path, start, end), hdQuoteRefName(path, start, end))
}

// hdQuoteScratch is a browser reference (bpScratch) in a herdr chat:
// selected text is quoted with its page; a page, image or video goes as
// its link.
func (a *App) hdQuoteScratch(d *hdcDraft, in api.BpScratchInput) {
	str := func(k string) string { v, _ := in.Payload[k].(string); return strings.TrimSpace(v) }
	u, title := str("url"), str("title")
	if in.Kind == "text" {
		src := u
		if title != "" && u != "" {
			src = title + " — " + u
		}
		if t := str("text"); t != "" {
			a.hdQuoteFile(d, &tkQuote{filePath: src, content: t})
		}
		return
	}
	if u == "" {
		return
	}
	name := title
	if name == "" {
		name = in.Label
	}
	if name == "" {
		name = path.Base(strings.TrimRight(strings.SplitN(u, "?", 2)[0], "/"))
	}
	a.hdQuoteAttach(d, u, name)
}

// hdQuoteAttach puts where (path:lines, or a link) beside the composer's
// attachments, once.
func (a *App) hdQuoteAttach(d *hdcDraft, where, name string) {
	if where == "" {
		return
	}
	d.caret, d.focus = utf8.RuneCountInString(d.text), true
	a.hdQuoteShowChat()
	for _, x := range d.atts {
		if x.path == where {
			return // there already: the composer takes the focus
		}
	}
	if len(d.atts) >= hdcMaxAtts {
		a.showError(i18n.T("herdr.quote.refFull", "This message already has {{count}} attachments", "count", strconv.Itoa(hdcMaxAtts)))
		return
	}
	d.atts = append(d.atts, &hdcAtt{id: "ref:" + where, name: name, path: where})
	a.showSuccess(i18n.T("herdr.quote.refAdded", "Added to the message as a reference"), where)
}

// hdQuoteAsk is a selection action: sent as is when nothing is typed,
// else put under the draft (msgQuickSend's pendingComposerSend).
func (a *App) hdQuoteAsk(d *hdcDraft, msg string) {
	if strings.TrimSpace(d.text) != "" || len(d.atts) > 0 || d.quote != nil || len(d.cites) > 0 {
		d.text = strings.TrimRight(d.text, " \t\r\n")
		if d.text != "" {
			d.text += "\n"
		}
		d.text += msg
		d.caret, d.focus = utf8.RuneCountInString(d.text), true
		a.hdQuoteShowChat()
		return
	}
	if !a.artHdSend(a.artOwner(), msg) { // it said so; the text is not lost
		d.text = msg
		d.caret, d.focus = utf8.RuneCountInString(d.text), true
	}
	a.hdQuoteShowChat()
}

// hdQuoteSend is the message for text with q quoted: the passage as a
// Markdown quote, ending with where it is from, then a blank line and the
// text. Every agent reads it; the chat shows its quote as the cite card.
func hdQuoteSend(q *tkQuote, text string) string {
	body := strings.Trim(strings.ReplaceAll(q.content, "\r\n", "\n"), "\n")
	var b strings.Builder
	for _, l := range strings.Split(body, "\n") {
		b.WriteString(strings.TrimRight("> "+l, " \t"))
		b.WriteByte('\n')
	}
	if where := tkQuoteWhere(q.filePath, q.start, q.end); where != "" {
		b.WriteString(">\n> — " + where + "\n")
	}
	msg := strings.TrimRight(b.String(), "\n")
	if t := strings.TrimSpace(text); t != "" {
		msg += "\n\n" + t
	}
	return msg
}

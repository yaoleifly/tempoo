package app

// The message box under the chat (origin herdr/Composer.tsx): text and
// attachments kept per pane while the window lasts (the text across
// restarts too), the agent's "/" commands, Claude Code's suggestion as a
// chip over the box, uploads to the agent's computer, and the key strip.

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdcMaxAtts = 6
	hdcMaxFile = 30_000_000
)

// hdcAtt is an attachment: path is "" while it uploads.
type hdcAtt struct {
	id    string
	thumb ui.ImageSource
	data  []byte // an image's bytes, for marking it up
	name  string // "" for a pasted image
	path  string
}

// hdcDraft is what's typed and attached but not sent, and the composer's
// own state, per host:pane.
type hdcDraft struct {
	text  string
	saved string
	atts  []*hdcAtt

	sending bool
	err     string
	// askErr: the err that says the agent waits on the person
	// (hdcBlockedError), and the pane's status when it was said; clearAsk
	// takes it away once the agent has its answer.
	askErr, askStatus string
	// interrupt: ⌘Enter while the agent works — stop it, then send,
	// rather than queue behind the running turn.
	interrupt bool

	// The "/" list: the agent's own commands (asked for once per agent),
	// the row picked, and the text Esc closed it at.
	own    []herdr.SlashCommand
	ownFor string
	ownAt  time.Time // when ownFor's list was asked for (SWR's 60s dedupe)
	// The mention list ("$" codex's skills, "@" Claude Code's subagents), asked for as own is.
	mentions    []herdr.SlashCommand
	mentionsFor string
	mentionsAt  time.Time
	// picker: the model and thinking pickers (hdc_picker.go).
	picker   hdcPicker
	sel      int
	hov      int
	scroll   bool
	closed   bool
	closedAt string
	pop      cmpHover

	marks cmpMarks // links and commands drawn as one piece (cmp_marks.go)
	caret int      // set the caret here next frame; -1: leave it
	focus bool

	// cites: the passages Quote or Reply put over the text, in order
	// (hdc_cite.go); citesShown, the last of them, while they fold away.
	cites, citesShown []*hdcCite
	// quote: lines of a file the dock's preview quoted (hd_quote.go),
	// over the text as Alma's quote card.
	quote *tkQuote

	// edit: the sent message Edit put in the box (hdc_resend.go), "" for
	// none; editSaved and editAtts, what was in it before, back once the
	// edit is sent or cancelled.
	edit      string
	editSaved string
	editAtts  []*hdcAtt
	editCites []*hdcCite
	editQuote *tkQuote
}

var hdcAttSeq int

// The send arrow and the remove ×, at strokeWidth 2.5.
var (
	hdciArrowUpBold = lucideStroke(`<path d="m5 12 7-7 7 7"></path><path d="M12 19V5"></path>`, "2.5")
	hdciXBold       = lucideStroke(`<path d="M18 6 6 18"></path><path d="m6 6 12 12"></path>`, "2.5")
)

func hdcDraftKey(key string) string { return "herdr.composer.draft:" + key }

func (s *hdcState) draft(key string) *hdcDraft {
	d := s.drafts[key]
	if d == nil {
		d = &hdcDraft{caret: -1, hov: -1}
		var text string
		if artPrefGet(hdcDraftKey(key), &text) {
			d.text, d.saved = text, text
		}
		s.drafts[key] = d
		if s.draftProbe != nil {
			delete(s.draftProbe, key)
		}
	}
	return d
}

// hasDraft reports whether key ("hostID:paneID") currently holds an unsent
// Herdr composer draft without hitting prefs on every sidebar frame.
func (s *hdcState) hasDraft(key string) bool {
	if d := s.drafts[key]; d != nil {
		return strings.TrimSpace(d.text) != "" || len(d.atts) > 0 || d.quote != nil
	}
	if s.draftProbe == nil {
		s.draftProbe = map[string]bool{}
	}
	if has, ok := s.draftProbe[key]; ok {
		return has
	}
	var text string
	has := artPrefGet(hdcDraftKey(key), &text) && strings.TrimSpace(text) != ""
	s.draftProbe[key] = has
	return has
}

// hdcFile is a file to attach: read from disk, or pasted.
type hdcFile struct {
	name string
	data []byte
	mime string
	size int64
	path string // read when attached
}

// hdcAttach is attach: a pasted image goes up unnamed, anything else under
// its own name, which the agent sees.
func (a *App) hdcAttach(ps *hdcPaneSt, d *hdcDraft, files []hdcFile) {
	d.err = ""
	room := hdcMaxAtts - len(d.atts)
	if len(files) > room {
		files = files[:max(0, room)]
	}
	for _, f := range files {
		if f.path != "" {
			st, err := os.Stat(f.path)
			switch {
			case err == nil && st.IsDir(), err == nil && st.Size() == 0:
				// Nothing to send, and a dropped folder looks the same.
				d.err = i18n.T("herdr.composer.empty", "{{name}} is empty.", "name", f.name)
				continue
			case err != nil:
				d.err = err.Error()
				continue
			case st.Size() > hdcMaxFile:
				d.err = i18n.T("herdr.composer.tooBig", "{{name}} is over 30 MB.", "name", f.name)
				continue
			}
			f.size = st.Size()
		} else {
			if f.size > hdcMaxFile {
				d.err = i18n.T("herdr.composer.tooBig", "{{name}} is over 30 MB.", "name", f.name)
				continue
			}
			if f.size == 0 {
				d.err = i18n.T("herdr.composer.empty", "{{name}} is empty.", "name", f.name)
				continue
			}
		}
		if f.mime == "" {
			f.mime = cmpMediaType(f.name)
		}
		image := strings.HasPrefix(f.mime, "image/")
		name := f.name
		if image && (f.name == "" || f.name == "image.png") && f.path == "" {
			name = ""
		}
		a.hdcUpload(ps, d, f, name, image, "")
	}
}

// hdcUpload is upload: the attachment shows at once (in place of replace,
// if set) and fills in its path when the computer has it.
func (a *App) hdcUpload(ps *hdcPaneSt, d *hdcDraft, f hdcFile, name string, image bool, replace string) {
	hdcAttSeq++
	att := &hdcAtt{id: "att-" + strconv.Itoa(hdcAttSeq), name: name}
	if image && f.data != nil {
		att.thumb, _ = ui.DecodeImage(f.data)
		releaseBitmapPixels(att.thumb)
		att.data = f.data
	}
	placed := false
	if replace != "" {
		for i, x := range d.atts {
			if x.id == replace {
				d.atts[i], placed = att, true
				break
			}
		}
	}
	if !placed {
		if len(d.atts) >= hdcMaxAtts {
			return
		}
		d.atts = append(d.atts, att)
	}
	b := ps.sel.Backend
	machine := ps.sel.Machine
	go func() {
		data := f.data
		var err error
		if data == nil {
			data, err = os.ReadFile(f.path)
		}
		var thumb ui.ImageSource
		if err == nil && image && att.thumb == nil {
			thumb, _ = ui.DecodeImage(data)
			releaseBitmapPixels(thumb)
		}
		path := ""
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			path, err = b.UploadTo(ctx, data, f.mime, name, machine)
			cancel()
		}
		a.update(func() {
			if err != nil {
				d.atts = hdcDropAtt(d.atts, att.id)
				d.err = err.Error()
				return
			}
			if thumb != nil {
				att.thumb, att.data = thumb, data
			}
			att.path = path
		})
	}()
}

func hdcDropAtt(list []*hdcAtt, id string) []*hdcAtt {
	out := list[:0:0]
	for _, x := range list {
		if x.id != id {
			out = append(out, x)
		}
	}
	return out
}

func (a *App) hdcAttachPaths(ps *hdcPaneSt, d *hdcDraft, paths []string) {
	files := make([]hdcFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, hdcFile{name: filepath.Base(p), path: p, mime: cmpMediaType(p)})
	}
	a.hdcAttach(ps, d, files)
}

// hdcClipFiles is the clipboard's files; tests replace it, as c3ClipRead.
var hdcClipFiles = func() ([]string, error) { return mygo.Clipboard.ReadFiles() }

// hdcPaste takes files, or an image, off the clipboard: Composer's onPaste
// attaches clipboardData.files whenever there are any, text or not.
func (a *App) hdcPaste(ps *hdcPaneSt, d *hdcDraft, text string) bool {
	if files, err := hdcClipFiles(); err == nil && len(files) > 0 {
		a.hdcAttachPaths(ps, d, files)
		return true
	}
	f, ok := c3HdcClipImage() // c3_herdr.go: PNG, else any other image/*
	if !ok {
		return false
	}
	a.hdcAttach(ps, d, []hdcFile{f})
	return true
}

// hdcSend is send: the message shows in the chat and the box empties at
// once; on success the chat hears of it, on failure the message leaves
// the chat and goes back in the box.
func (a *App) hdcSend(ps *hdcPaneSt, d *hdcDraft, message string, onSent func(string)) {
	ps.newID = "" // read: you answer it (hdc_newline.go)
	if message == "" {
		return
	}
	if d.sending {
		// Return again before the last send has gone: kept in the box.
		a.showToast(i18n.T("herdr.dock.stillSending", "The last message is still being sent. Send this one when it's through."))
		return
	}
	d.sending, d.err, d.askErr = true, "", ""
	a.poCancel("herdr:"+ps.key, true)
	interrupt := d.interrupt
	d.interrupt = false
	text, atts := d.text, d.atts
	d.text, d.atts, d.caret = "", nil, 0
	a.hdcPrompt(ps, message, interrupt, func(err error) {
		d.sending = false
		if err != nil {
			d.err = err.Error()
			if herdr.AgentBlocked(err) {
				d.askErr, d.askStatus = d.err, ps.sel.Pane.AgentStatus
			}
			d.putBack(text, atts)
			return
		}
		onSent(message)
	})
}

// putBack puts a message that didn't go back in the box, ahead of what was
// typed since: it was gone for good when there was any (Discord: 8ugMak1r).
func (d *hdcDraft) putBack(text string, atts []*hdcAtt) {
	switch {
	case d.text == "":
		d.text, d.caret = text, utf8.RuneCountInString(text)
	case text != "":
		d.text = text + "\n\n" + d.text
		d.caret += utf8.RuneCountInString(text) + 2
	}
	d.atts = append(append([]*hdcAtt(nil), atts...), d.atts...)
}

// hdcPrompt sends message to the pane's agent: shown in the chat at once
// (taken back if it fails), done on the UI thread with the result. It
// leaves the composer alone, so a send that comes from elsewhere (the
// dock's Create PR, Fix with AI) keeps what is being typed.
func (a *App) hdcPrompt(ps *hdcPaneSt, message string, interrupt bool, done func(error)) {
	a.hdcPromptBy(ps, message, interrupt, (*herdr.ChatBackend).Prompt, done)
}

// hdcPromptBy is hdcPrompt with the send itself given: PromptWhenReady
// for an agent just reopened (hdc_resend.go).
func (a *App) hdcPromptBy(ps *hdcPaneSt, message string, interrupt bool, prompt func(*herdr.ChatBackend, context.Context, string, string) error, done func(error)) {
	// Shown the moment it's sent (chat_sending.go), even in a new chat
	// whose agent has written no transcript yet. A slash command isn't:
	// it shows as its echo or on the terminal.
	store, pending := a.hdcStoreOf(ps), ""
	if store != nil && !strings.HasPrefix(strings.TrimSpace(message), "/") {
		pending = store.Send(message)
		ps.following, ps.wheelLeft = true, false
	}
	a.hdcPromptShown(ps, store, pending, message, interrupt, prompt, done)
}

// hdcStoreOf is the chat on screen when it is the pane's, else nil.
func (a *App) hdcStoreOf(ps *hdcPaneSt) *herdr.ChatStore {
	if st := a.hdcSt().store; st != nil && st.Backend == ps.sel.Backend && st.PaneID == ps.sel.Pane.ID {
		return st
	}
	return nil
}

// hdcPromptShown is hdcPromptBy for a message store shows as pending already
// ("" for none).
func (a *App) hdcPromptShown(ps *hdcPaneSt, store *herdr.ChatStore, pending, message string, interrupt bool, prompt func(*herdr.ChatBackend, context.Context, string, string) error, done func(error)) {
	b, pane := ps.sel.Backend, ps.sel.Pane.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if interrupt {
			// The Stop button's Esc, and the message once the turn has ended.
			if err := b.StopForSend(ctx, pane); err != nil {
				cancel()
				a.update(func() {
					if pending != "" {
						store.Unsend(pending)
					}
					done(err)
				})
				return
			}
		}
		err := prompt(b, ctx, pane, message)
		cancel()
		a.update(func() {
			if herdr.AgentBlocked(err) {
				err = a.hdcBlockedError(ps, err)
			}
			if pending != "" {
				if err != nil {
					store.Unsend(pending)
				} else {
					store.Sent(pending)
				}
			}
			done(err)
		})
	}()
}

// hdcBlockedError: the agent waits on the person, so herdr refused the
// message. Its words ("t13 is blocked (permission)") say nothing to the
// user: the line says who waits and where to answer, and the question
// comes up over the composer even while the screen reads as finished
// (X: @_Orion0o).
func (a *App) hdcBlockedError(ps *hdcPaneSt, err error) error {
	ps.refused = true
	ae := &herdr.ChatAgentError{Code: "agent_blocked"}
	ae.Msg = i18n.T("herdr.composer.blocked", "{{name}} is waiting for you to confirm an action. Answer it above first.", "name", ps.sel.Pane.AgentName())
	return ae
}

// clearAsk drops "… is waiting for you to confirm an action" once the
// agent no longer is: it stayed in red over the box until the next send,
// long after the question was answered (Discord: xiaoyumuxi). The pane may
// read as blocked only a moment after herdr refused the message, so the
// line goes on a change away from the status it was said at.
func (d *hdcDraft) clearAsk(status string) {
	switch {
	case d.askErr == "" || status == d.askStatus:
	case status == "blocked":
		d.askStatus = status
	default:
		if d.err == d.askErr { // else another error has taken its place
			d.err = ""
		}
		d.askErr = ""
	}
}

// hdcCanSend: nothing still uploading, and something to send.
func (d *hdcDraft) canSend() bool {
	if d.sending {
		return false
	}
	for _, x := range d.atts {
		if x.path == "" {
			return false
		}
	}
	return strings.TrimSpace(d.text) != "" || len(d.atts) > 0 || d.quote != nil
}

// hdcJoinMessage combines uploaded attachment paths (quoting ones with spaces)
// and trimmed composer text into the prompt sent to an agent.
func hdcJoinMessage(atts []*hdcAtt, text string) string {
	var parts []string
	for _, x := range atts {
		if x.path == "" {
			continue
		}
		if strings.Contains(x.path, " ") {
			parts = append(parts, `"`+x.path+`"`)
		} else {
			parts = append(parts, x.path)
		}
	}
	if t := strings.TrimSpace(text); t != "" {
		parts = append(parts, t)
	}
	return strings.Join(parts, " ")
}

// hdcSubmit quotes a path with a space in it, so it stays one path.
func (a *App) hdcSubmit(ps *hdcPaneSt, d *hdcDraft, onSent func(string)) {
	if herdr.IsRewindCommand(d.text) && len(d.atts) == 0 && hdcRewindable(ps.sel) {
		// Alma's own /rewind (hdc_rewind.go), not the agent's terminal one.
		d.text, d.caret, d.interrupt = "", 0, false
		a.hdcOpenRewind(a.hdcSt(), ps, "")
		return
	}
	if len(d.atts) == 0 && a.ux34AgentTurn(ps, d) {
		return // `/side question`: a side chat about the session (ux34_side_agent.go)
	}
	if d.sending && strings.TrimSpace(d.text) != "" {
		// Return again before the last send has gone: kept in the box.
		a.showToast(i18n.T("herdr.dock.stillSending", "The last message is still being sent. Send this one when it's through."))
		d.interrupt = false
		return
	}
	if !d.canSend() {
		d.interrupt = false
		return
	}
	typed, box := d.text, ps.key
	cites, quote := d.cites, d.quote
	sent := onSent
	onSent = func(msg string) {
		hdcHistory.Add(box, typed) // Up brings it back (composer_history.go)
		for _, cs := range cites {
			d.dropCite(cs)
		}
		if quote != nil && d.quote == quote {
			d.quote = nil
		}
		sent(msg)
	}
	msg := hdcJoinMessage(d.atts, d.text)
	if len(cites) > 0 { // hdc_cite.go: the passages as Markdown quotes in front
		msg = hdcCitesSend(cites, msg)
		for _, cs := range cites {
			hdcCiteSent(ps, cs)
		}
	}
	if quote != nil { // hd_quote.go: the file's lines, quoted in front
		msg = hdQuoteSend(quote, msg)
	}
	if d.edit != "" { // hdc_resend.go: an edited message replaces the one sent
		a.hdcSendEdit(ps, d, msg, onSent)
		return
	}
	// Sending a message to a disconnected agent automatically resumes the
	// session and delivers the message once ready (Discord: Taichi94).
	if ps.sel != nil && ps.sel.Pane.Disconnected != nil && ps.sel.Pane.CanRestart() {
		d.text, d.atts, d.cites, d.quote, d.caret, d.interrupt = "", nil, nil, nil, 0, false
		artPrefDel(hdcDraftKey(ps.key))
		a.hdcRestartAgent(ps.sel, msg)
		return
	}
	a.hdcSend(ps, d, msg, onSent)
}

func (a *App) hdcComposer(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt, st herdr.ChatState) {
	sel := ps.sel
	pane := sel.Pane
	d := s.draft(ps.key)
	dark := p.Dark
	onSent := func(msg string) {
		a.hdcEchoIfUnrecorded(s, ps, msg)
		ps.suggestion, ps.replies = "", nil
		ps.sent++
		ps.following, ps.wheelLeft = true, false
	}
	suggestion := ps.suggestion
	busy := pane.AgentStatus == "working" || pane.AgentStatus == "blocked"
	if busy {
		suggestion = ""
	}

	// The "/" list, while the message is just a command name.
	agent := herdr.SlashAgent(pane.Agent, pane.SessionAgent)
	builtins := herdr.BuiltinSlashCommands(agent)
	query, asked := "", false
	if len(d.atts) == 0 {
		query, asked = herdr.SlashQuery(d.text)
	}
	if asked && agent != "" && len(builtins) > 0 && (d.ownFor != agent || time.Since(d.ownAt) >= time.Minute) {
		d.ownFor, d.ownAt = agent, time.Now()
		b, paneID := sel.Backend, pane.ID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			own := b.Commands(ctx, paneID, agent)
			cancel()
			a.update(func() {
				if d.ownFor == agent {
					d.own = own
				}
			})
		}()
	}
	var matches []herdr.SlashCommand
	if asked {
		matches = herdr.MatchSlashCommands(herdr.MergeSlashCommands(a.ux34SlashCommands(sel, builtins), d.own), query)
	}
	// The "$" list: codex's skills, while a "$name" is typed at the end, as
	// codex's own composer lists them (Discord: xsw); the "@" list: Claude
	// Code's subagents, as its own lists them (X: @Michael25651150).
	mSigil := herdr.MentionSigil(agent)
	mQuery, mAt, mAsked := "", 0, false
	if !asked && mSigil != "" {
		mQuery, mAt, mAsked = herdr.MentionQueryOf(mSigil, d.text)
	}
	if mAsked && (d.mentionsFor != agent || time.Since(d.mentionsAt) >= time.Minute) {
		d.mentionsFor, d.mentionsAt = agent, time.Now()
		b, paneID := sel.Backend, pane.ID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			list := b.Mentions(ctx, paneID, agent)
			cancel()
			a.update(func() {
				if d.mentionsFor == agent {
					d.mentions = list
				}
			})
		}()
	}
	sigil := "/"
	if mAsked {
		sigil, matches = mSigil, herdr.MatchMentions(mSigil, d.mentions, mQuery)
	}
	if d.closed && d.closedAt != d.text {
		d.closed = false
	}
	commandsOpen := len(matches) > 0 && !d.closed
	if d.sel >= len(matches) {
		d.sel = 0
	}
	pick := func(cmd herdr.SlashCommand) {
		if mAsked {
			d.text = d.text[:mAt] + herdr.MentionText(mSigil, cmd.Name) + " "
		} else {
			d.text = "/" + cmd.Name + " "
		}
		d.caret, d.focus = utf8.RuneCountInString(d.text), true
	}

	if ps.focusComposer {
		ps.focusComposer, d.focus = false, true
	}
	a.hdcRedirect(c, ps, d) // hdc_typefocus.go: typing in the messages goes here

	col := ui.Column(c.Key("hdc-composer")).FillWidth().Gap(6.5)
	dragging := col.FileDragOver()
	if files := col.DroppedFiles(); len(files) > 0 {
		a.hdcAttachPaths(ps, d, files)
	}
	if dd, ok := ui.Drop[bdTextDrag](col); ok && dd.text != "" { // bd_dock.go: a board card → its text
		d.text = bdJoinText(d.text, dd.text)
		d.caret, d.focus = utf8.RuneCountInString(d.text), true
	} else if _, ok := ui.DragOver[bdTextDrag](col); ok {
		dragging = true
	}
	col.Children(func() {
		// AnimatePresence: a chip going away fades out over LEAVE.
		// Claude Code's own suggestion, then the replies the turn suggests
		// (hdc_replies.go), as one row that wraps.
		var sugs []string
		// None while a message is on its way: they answer the turn before
		// it, and the box, empty the moment it goes, brought them back
		// under it for as long as the send took.
		if d.text == "" && len(d.atts) == 0 && len(d.cites) == 0 && d.quote == nil && !busy && !d.sending && len(st.Sending) == 0 {
			sugs = herdr.ReplyChips(suggestion, ps.replies)
		}
		ghost := hdcGhost(d, sugs)
		if ghost != "" {
			sugs = sugs[1:] // the box shows it (X: @eiyuuzaki2333)
		}
		kept := hdcKeepOn(c, col, sugs, func(s string) string { return s }, hdcLeaveD)
		// The row takes and gives back its room smoothly, the gap under it
		// included: the chat above stands on it.
		hdcRevealGap(c, "sugs-room", len(sugs) > 0, 6.5, func() {
			if len(kept) == 0 {
				return
			}
			fill := len(kept) == 1
			ui.Row(c.Key("sugs")).FillWidth().Wrap().Gap(6.5).Children(func() {
				for _, k := range kept {
					r := hdcRise(c, "sug-"+k.Key, 6, hdcEnterD, true, func() {
						a.hdcSuggestion(c, p, ps, d, k.V, fill, onSent)
					})
					if fill {
						r.FillWidth()
					} else {
						r.Shrink(1).MinWidth(0)
					}
					if o := r.AnimateWith(hdcExitKey{}, 1-boolf(k.Leaving), hdcLeaveD, hdcEaseOut); o < 1 {
						r.Opacity(o).IgnoreInput(true)
					}
				}
			})
		})
		d.clearAsk(ps.sel.Pane.AgentStatus)
		if d.err != "" {
			ui.Text(c.Key("err"), d.err).FontSize(12).TextColor(p.Destructive).Padding(0, 3.25).TextAlign(ui.Start).FillWidth()
		}
		if q := d.quote; q != nil { // hd_quote.go: the preview's quote, as Alma's composer shows it
			a.tkQuoteCardOf(c, p, q, 0, func() { d.quote, d.focus = nil, true })
		}
		a.hdcSsBanner(c, p, ps, d) // hdc_sched_send.go: Sends “继续” at 15:00 · Send now
		a.hdcEditBanner(c, p, d)   // hdc_resend.go
		card := ui.Column(c.Key("card")).FillWidth()
		cardR := n1ConcentricRadius(c, card.Bounds(), 14) // concentric with the window's corner
		card.Radius(cardR)
		focused := card.FocusWithin() || d.focus
		bg := p.Background
		if dark {
			bg = p.Foreground.Alpha(.04)
		}
		ring := float32(.5)
		lift := float32(.04)
		if focused {
			ring, lift = 1, .06
		}
		card.Background(bg).Shadow(0, 0, 0, ring, p.Border).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, lift))
		w3Composer(card) // w3_retro.go: under a retro theme the field is the well, as Alma's composer
		if dragging {
			card.Border(1, p.Foreground.Alpha(.4)).BorderStyle(ui.BorderDashed)
		}
		card.Children(func() {
			// gl_composer_glow.go: the accent arc runs round the field while the
			// agent works, unless the working bar right above already says so:
			// two lights moving a hand apart were one too many.
			glEdgeOverlay(c, p, cardR, pane.AgentStatus == "working" && ps.barShown != "working" && !dragging)
			// hdc_xmas.go: snow piling on the card's top edge, as on Alma's composer.
			ui.Box(c.Key("hdc-snow")).Absolute().Top(-14).Left(-4).Right(-4).Height(42).PassThrough().Children(func() {
				a.cvSnowAccumulation(c, p, "hdc-composer", cvSnowPilingRounded, cardR, 1, true)
			})
			anchor := ui.Box(c.Key("slash-anchor")).Absolute().Top(0).Left(0).Size(0, 0).PassThrough()
			a.hdcSlashPicker(c, p, d, anchor, matches, commandsOpen, sigil, pick)
			if len(d.cites) > 0 {
				d.citesShown = d.cites
			}
			hdcReveal(c, "cite", len(d.cites) > 0, func() { // hdc_cite.go
				list := ui.Column(c.Key("cites")).FillWidth()
				cur := d.cites
				if len(cur) == 0 {
					cur = d.citesShown // folding away whole
				}
				kept := hdcKeepOn(c, list, cur, func(cs *hdcCite) string { return "c" + strconv.Itoa(cs.id) }, hdcLeaveD)
				list.Children(func() {
					for _, k := range kept {
						// One of several taken off folds away; the others close up.
						hdcReveal(c, k.Key, !k.Leaving || len(d.cites) == 0, func() {
							a.hdcCitePending(c, p, ps, d, k.V)
						})
					}
				})
			})
			hdcReveal(c, "atts", len(d.atts) > 0, func() {
				ui.ScrollHorizontal(c.Key("atts-scroll")).FillWidth().Children(func() {
					row := ui.Row(c.Key("atts-row")).Gap(6.5).Padding(9.75, 9.75, 0, 9.75)
					// popLayout: a removed tile fades and shrinks out (LEAVE)
					// as the ones after it slide over on SPRING.
					kept := hdcKeepOn(c, row, d.atts, func(x *hdcAtt) string { return x.id }, hdcLeaveD)
					keys := make([]string, 0, len(kept))
					for _, k := range kept {
						if !k.Leaving {
							keys = append(keys, k.Key)
						}
					}
					flip := hdcFlipOn(c, row, keys, false)
					row.Children(func() {
						for _, k := range kept {
							a.hdcAttTile(c.Key(k.Key), p, ps, d, k.V, k.Leaving, row, flip)
						}
					})
					flip.Done()
				})
			})
			ph := a.leadHerdrPlaceholder(i18n.T("herdr.composer.placeholder", "Message {{name}}", "name", pane.AgentName()), sel) // lead_ui.go
			shown := ph
			if ghost != "" {
				shown = ghost + "   Tab ⇥" // as in Alma's composer (ux_sg_ghost.go)
			}
			// composer_expand.go: opened, Enter breaks the line
			exp := cmpExpandHdc(ps.key)
			expanded := a.cmpExpanded(exp)
			submit := func() {
				can := d.canSend()
				a.hdcSubmit(ps, d, onSent)
				if can && d.text == "" { // it went
					a.cmpSetExpanded(exp, false)
				}
			}
			var ta ui.Element
			taBox := ui.Box(c.Key("ta-box")).FillWidth()
			taBox.Children(func() { ta = ui.TextAreaBase(c.Key("ta"), &d.text) })
			ta.Lines(1, 9).MinHeight(44).FillWidth().
				Placeholder(shown).Label(ph).
				PlaceholderColor(p.MutedForeground.Alpha(.6)).TextColor(p.Foreground).FontSize(textBody).LineHeight(1.5). // Alma's message size; Font Size zooms both
				Padding(9.75, cmpExpandPad, 3.25, 13).Background(ui.Transparent).BorderWidth(0).
				OnPaste(func(t string) bool { return a.hdcPaste(ps, d, t) }).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Composing() {
						return false
					}
					st, en := k.Selection()
					if a.ux1HerdrPromptKey(ps, k.Key, k.Mods, k.Text()) { // 1–9 / Esc answer the agent's question (ux1_keys.go)
						return true
					}
					if s, ok := hdcHistory.Step(ps.key, k.Key, k.Mods, k.Text(), st, en); ok { // composer_history.go
						k.SetText(s)
						d.text, d.caret = s, utf8.RuneCountInString(s)
						return true
					}
					if commandsOpen {
						n := len(matches)
						switch {
						// PromptsPicker: Ctrl+N / Ctrl+P move too, and Enter
						// picks whatever the modifiers.
						case k.Key == ui.KeyDown || k.Key == ui.KeyTab && k.Mods&ui.Shift == 0 || k.Key == ui.KeyN && k.Mods == ui.Ctrl:
							d.sel, d.scroll = (d.sel+1)%n, true
							return true
						case k.Key == ui.KeyUp || k.Key == ui.KeyTab || k.Key == ui.KeyP && k.Mods == ui.Ctrl:
							d.sel, d.scroll = (d.sel-1+n)%n, true
							return true
						case k.Key == ui.KeyEnter:
							pick(matches[d.sel])
							k.SetText(d.text)
							return true
						case k.Key == ui.KeyEscape:
							d.closed, d.closedAt = true, k.Text()
							return true
						}
					}
					if ghost != "" && k.Key == ui.KeyTab && k.Mods == 0 && k.Text() == "" {
						k.SetText(ghost)
						d.text, d.caret = ghost, utf8.RuneCountInString(ghost)
						return true
					}
					if k.Key == ui.KeyEscape && k.Mods == 0 && d.edit != "" && !d.sending { // hdc_resend.go: Esc leaves the edit
						hdcCancelEdit(d)
						k.SetText(d.text)
						return true
					}
					if expanded && k.Key == ui.KeyEscape && k.Mods == 0 {
						a.update(func() { a.cmpSetExpanded(exp, false) })
						return true
					}
					if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 && (!expanded || k.Mods&ui.Cmd != 0) {
						d.text = k.Text()
						d.interrupt = a.hdcInterrupts(!expanded && k.Mods&ui.Cmd != 0, pane.AgentStatus == "working")
						submit()
						return true
					}
					if k.Key == ui.KeyEnter && (k.Mods == ui.Shift || expanded && k.Mods == 0) {
						st, en := k.Selection()
						if s, at, ok := cmpMarkdownListEnter(k.Text(), st, en); ok { // composer_mdlist.go (X: @JonahFu)
							k.SetText(s)
							d.text, d.caret = s, at
							return true
						}
					}
					return false
				})
			w3Field(ta) // w3_retro.go: the sunken field, as Alma's composer
			if d.caret >= 0 {
				ta.SetTextSelection(d.caret, d.caret)
				d.caret = -1
			}
			d.hdcMarks(c, ta, p, builtins, mSigil) // cmp_marks.go
			if ta.Focused() && d.edit != "" {
				a.cmp.hdcEdit = d // Esc leaves the edit (hdcEditEscape)
			}
			a.cmpExpandHeight(c, ta, exp, 44, false)
			hdcSentShrink(taBox, ta, d, 44)
			taBox.Children(func() { a.cmpExpandButton(c, p, taBox, card, ta, exp, 6.5) })
			if d.focus {
				ta.Focus()
				d.focus = false
			}
			ui.Row(c.Key("tools")).FillWidth().AlignItems(ui.Center).Gap(3.25).Padding(0, 6.5, 6.5, 6.5).Children(func() {
				attach := ghostIcon{w: 22.75, radius: 11.375, icon: 13, fg: p.Foreground, disabled: len(d.atts) >= hdcMaxAtts}.
					build(c.Key("attach"), p, hdciPaperclip, i18n.T("herdr.composer.attach", "Attach files"))
				if attach.Clicked() && len(d.atts) < hdcMaxAtts && a.win != nil {
					win := a.win
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Multiple: true})
						if err != nil {
							log.Printf("herdr attach files: %v", err)
							a.update(func() { d.err = err.Error() })
							return
						}
						if len(paths) == 0 {
							return
						}
						a.update(func() { a.hdcAttachPaths(ps, d, paths) })
					}()
				}
				a.hdcOngoingButton(c, p, ps.sel, ps) // hd_ongoing.go: set a goal or a loop
				a.hdcSsButton(c, p, ps, d)           // hdc_sched_send.go: schedule a send
				onModel, onCompact := a.hdcQuickCommands(ps, pane, builtins, onSent)
				// hdc_picker.go: the same model and thinking pickers as a new
				// chat's; hdc_sessioninfo.go: model · effort for an agent that
				// can't switch them from here.
				if !a.hdcModelPickers(c, p, ps, d, pane, st.Settings, onModel, onCompact, onSent) {
					hdcComposerInfo(c, p, st.Settings, onModel)
				}
				suppressAuto := a.hdcPermChip(c, p, ps, a.hdcRestartOf(sel), st.Settings)
				hdcModeChip(c, p, st.Settings, suppressAuto) // other Claude sub-modes (plan, acceptEdits)
				hdcAccountName(c, p, pane.Account)           // hds_accounts.go
				ui.Box(c.Key("spacer")).Grow(1)
				hdcContextMeter(c, p, st.Settings, onCompact)
				a.hdcPromptOptAction(c, p, ps.key, d)
				a.hdcSendButton(c, p, d, pane.AgentStatus == "working", expanded, func() {
					d.interrupt = a.hdcInterrupts(false, pane.AgentStatus == "working")
					submit()
				})
			})
		})
	})

	a.ssDialogFor(c, p, ps) // ss_scheduled_send.go, for this chat

	if d.text != d.saved {
		d.saved = d.text
		if d.text != "" {
			artPrefSet(hdcDraftKey(ps.key), d.text)
		} else {
			artPrefDel(hdcDraftKey(ps.key))
		}
	}
}

// hdcGhost is the suggestion the empty box offers as its placeholder, Tab
// putting it in, as in Alma's own chats (ux_sg_ghost.go, X: @eiyuuzaki2333):
// the first, the others being the chips over the box.
func hdcGhost(d *hdcDraft, sugs []string) string {
	if len(sugs) == 0 || d.text != "" || d.edit != "" {
		return ""
	}
	return strings.Join(strings.Fields(sugs[0]), " ")
}

// hdcInterrupts is whether a send stops the working agent first. Enter and
// the button hand the message to the agent, which takes it in as it works
// (Claude Code and Codex read it at the next step); ⌘Enter stops the turn
// and then sends. Settings → Chat → Advanced swaps the two. Follow-up
// messages' Steer picked it before, though it means the other thing in
// Alma's chats: there the reply goes on with the message, here every Enter
// threw the turn away (yetone/alma#393).
func (a *App) hdcInterrupts(cmdEnter, working bool) bool {
	return working && cmdEnter != a.hdcStopDefault()
}

// hdcStopDefault is whether Enter stops a working agent before it sends.
func (a *App) hdcStopDefault() bool {
	v, _ := a.settingAt("chat.agentFollowUpBehavior").(string)
	return v == "stop"
}

// hdcSendButton: a 28px dark circle with the arrow, a spinner while it
// sends; faint when there's nothing to send. While the agent works its
// tooltip tells of ⌘Enter, which stops the turn before sending (unless
// Enter and the button already do, hdcStopDefault).
// An opened composer's names the chord that sends (composer_expand.go).
func (a *App) hdcSendButton(c *ui.Context, p *theme.Palette, d *hdcDraft, working, expanded bool, submit func()) {
	can := d.canSend()
	b := ui.ButtonBase(c.Key("send")).Size(22.75, 22.75).Radius(9999).Justify(ui.Center).AlignItems(ui.Center).
		Label(i18n.T("herdr.composer.send", "Send"))
	if expanded {
		b.Tooltip(i18n.T("herdr.composer.send", "Send") + " (" + kbLabel(cmpExpandSendKey("Enter")) + ")")
	} else if working && !a.hdcStopDefault() {
		b.Tooltip(i18n.T("herdr.composer.interruptHint", "{{keys}} stops the agent and sends", "keys", kbLabel("Cmd+Enter")))
	}
	// disabled:opacity-100: its own faint look, not Disabled's half
	// opacity (mygo's ownAlpha); clicks check can.
	if !can {
		b.Cursor(ui.CursorDefault)
	}
	bg, fg := p.Foreground, p.Background
	switch {
	case !can:
		bg, fg = p.Foreground.Alpha(.08), p.MutedForeground
	case b.Hovered():
		bg = p.Foreground.Alpha(.85)
	}
	b.Background(bg).Transition(colorFade(150 * time.Millisecond))
	sc := b.AnimateWith(dimKey{}, 1-.1*boolf(can && b.Pressed()), 150*time.Millisecond, hdcEaseOut)
	if sc != 1 {
		b.Scale(sc, sc)
	}
	b.Children(func() {
		// The arrow gives way to the spinner in place, and back.
		v := b.AnimateWith(hdcSpinKey{}, boolf(d.sending), hdcLeaveD, hdcEaseOut)
		if v < 1 {
			ui.Icon(c.Key("arrow"), hdciArrowUpBold).Size(11.375, 11.375).TextColor(fg).Opacity(1-v).Scale(1-.1*v, 1-.1*v)
		}
		if v > 0 {
			ui.Box(c.Key("spin")).Absolute().Left(5.6875).Top(5.6875).Opacity(v).Children(func() { hdcSpin(c, 11.375, fg) })
		}
	})
	if b.Clicked() && can {
		submit()
	}
}

// hdcSuggestion is a suggestion chip: a click sends it, the context menu
// sends it or puts it in the box to edit first. fill: the only one, as
// wide as the box; several sit side by side, each as wide as its words.
func (a *App) hdcSuggestion(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, d *hdcDraft, suggestion string, fill bool, onSent func(string)) {
	b := ui.ButtonBase(c.Key("chip")).AlignItems(ui.Center).Gap(6.5).Radius(12).Padding(6.5, 11.375).
		Tooltip(i18n.T("herdr.composer.suggestionHint", "Click to send. Right-click to edit first.")).Label(suggestion) // a plain <button disabled>: no dimming; clicks check sending
	bg := p.Background
	if p.Dark {
		bg = p.Foreground.Alpha(.04)
	}
	b.Background(bg).Shadow(0, 0, 0, .5, p.Border)
	if fill {
		b.FillWidth()
	} else {
		b.Shrink(1).MinWidth(0)
	}
	fg := p.Foreground.Alpha(.8)
	if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
	sc := b.AnimateWith(dimKey{}, 1-.01*boolf(b.Pressed()), 150*time.Millisecond, hdcEaseOut)
	if sc != 1 {
		b.Scale(sc, sc)
	}
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("herdr.composer.send", "Send")).Chosen() {
			a.hdcSend(ps, d, suggestion, onSent)
		}
		if m.Item(i18n.T("herdr.composer.edit", "Edit")).Chosen() {
			d.text = suggestion
			d.caret, d.focus = utf8.RuneCountInString(suggestion), true
		}
	})
	b.Children(func() {
		ui.Icon(c, hdciSparkles).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
		t := ui.Text(c, suggestion).FontSize(13).LineHeight(1.4).TextColor(fg).Ellipsis("…").Shrink(1).MinWidth(0).TextAlign(ui.Start)
		if fill {
			t.MaxLines(2).Grow(1)
		} else {
			t.MaxLines(1)
		}
		ui.Box(c.Key("go")).Size(13, 13).Radius(9999).Background(p.Foreground.Alpha(.07)).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Children(func() {
				ui.Icon(c, hdciArrowUpBold).Size(9.75, 9.75).TextColor(p.MutedForeground)
			})
	})
	if b.Clicked() && !d.sending {
		a.hdcSend(ps, d, suggestion, onSent)
	}
}

// hdcAttTile is one attachment: an image's thumbnail (a click marks it
// up) or a file's name, a spinner while it uploads, × on hover.
func (a *App) hdcAttTile(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, d *hdcDraft, x *hdcAtt, leaving bool, row ui.Element, flip *hdcFlip) {
	tile := ui.Box(c).Shrink(0)
	hdcMoPlay(tile, hdcMoTile, leaving, flip.Held(x.id), true)
	// popLayout: a leaving tile is out of the flow at once, over where it
	// stood; the others slide over (layout="position", SPRING).
	if leaving {
		hdcPopOut(tile, row, true)
	} else {
		flip.Item(tile, x.id, true, 6.5)
	}
	hovered := tile.Hovered()
	tile.Children(func() {
		if x.thumb != nil {
			b := ui.ButtonBase(c.Key("thumb")).Size(45.5, 45.5).Radius(radiusXl).Border(1, p.Border.Alpha(.6)).Clip().
				Label(i18n.T("herdr.annotate.action", "Annotate")).Disabled(x.path == "")
			szTitleTip(c, p, b, i18n.T("herdr.annotate.action", "Annotate")) // z6: title=, the system tooltip
			if x.path != "" {
				b.Cursor(ui.CursorPointer)
			}
			b.Children(func() {
				ui.Image(c, x.thumb).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
			})
			if b.Clicked() && x.path != "" {
				a.e1AnnotateAtt(ps, x) // e1_annotate.go: AnnotateDialog
			}
		} else {
			name := x.name
			if name == "" {
				name = i18n.T("herdr.composer.file", "File")
			}
			ui.Column(c.Key("file")).Size(84, 45.5).Radius(radiusXl).Background(p.Muted.Alpha(.6)).Padding(0, 4.875).Gap(3.25).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, hdciFileText).Size(13, 13).TextColor(p.MutedForeground)
				ui.Text(c, name).FontSize(10.5).TextColor(p.Foreground).SingleLine().Ellipsis("…").FillWidth().TextAlign(ui.Center)
			})
		}
		if x.path == "" {
			ui.Box(c.Key("busy")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(radiusXl).Background(p.Background.Alpha(.5)).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				hdcSpin(c, 13, p.Foreground)
			})
		}
		rm := ui.ButtonBase(c.Key("rm")).Absolute().Top(-4.875).Right(-4.875).Size(18, 18).Radius(9999).
			Background(p.Foreground.Alpha(.75)).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("herdr.composer.remove", "Remove"))
		o := rm.AnimateWith(dimKey{}, boolf(hovered), hoverDuration, twDefault)
		rm.Opacity(o)
		if o <= 0 {
			rm.PassThrough()
		}
		rm.Children(func() {
			ui.Icon(c, hdciXBold).Size(9.75, 9.75).TextColor(p.Background)
		})
		if rm.Clicked() {
			d.atts = hdcDropAtt(d.atts, x.id)
		}
	})
}

// hdcAnnotateAtt marks up an attached image in the lightbox; the result
// takes the attachment's place.
func (a *App) hdcAnnotateAtt(ps *hdcPaneSt, x *hdcAtt) {
	u := hdcImageURLFor(ps.sel, x.path)
	if x.data != nil && x.thumb != nil {
		// The bytes are here already: the lightbox needn't fetch them.
		if s := a.gw(); s.full[u] == nil || s.full[u].failed {
			w, h := ui.ImageSize(x.thumb)
			s.full[u] = &gwPic{src: x.thumb, data: x.data, w: w, h: h}
		}
	}
	hdcLbChats[u] = ps.key
	hdcLbReplace[u] = x.id
	a.gwOpenLightboxAnnotate([]api.GwImage{{ID: u, MediaType: "image/png", URL: u}}, 0)
}

// hdcSlashPicker is the PromptsPicker of the agent's commands, over the box.
// sigil is what the names are typed after: "/" for commands, "$" for
// codex's skills, "@" for Claude Code's subagents.
func (a *App) hdcSlashPicker(c *ui.Context, p *theme.Palette, d *hdcDraft, anchor ui.Element, matches []herdr.SlashCommand, open bool,
	sigil string, pick func(herdr.SlashCommand)) {
	if !open && !d.pop.open && !d.pop.pres.leaving {
		d.pop.pres.shown(false)
		return
	}
	d.pop.top = true
	if open && !d.pop.pres.was {
		d.sel, d.scroll = 0, true
	}
	d.pop.open = open
	a.cmpCard(c, p, anchor, &d.pop, 320, 8, func(panel ui.Element) {
		panel.KeepFocus()
		ui.Column(c).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Children(func() {
			title := i18n.T("chat.commands", "Commands")
			switch sigil {
			case "$":
				title = i18n.T("chat.skills.title", "Skills")
			case "@":
				title = i18n.T("herdr.composer.subagents", "Subagents")
			}
			ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Padding(4.875, 6.5)
			ui.Scroll(c).MaxHeight(240).Padding(3.25).Children(func() {
				hov := -1
				for i, cmd := range matches {
					it := cmpSlashItem{kind: cmpSlashACP, id: cmd.Name, name: cmd.Name, label: sigil + cmd.Name,
						desc: strings.Join(strings.Fields(cmd.Description), " "), hint: strings.TrimSuffix(strings.TrimPrefix(cmd.Hint, "<"), ">")}
					row := ui.ButtonBase(c.Key("c-"+cmd.Name)).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(it.label)
					if row.Hovered() {
						hov = i
					}
					switch {
					case i == d.sel:
						row.Background(p.Foreground.Alpha(0.1))
					case row.Hovered():
						row.Background(p.Foreground.Alpha(0.05))
					}
					row.Transition(colorFade(150 * time.Millisecond)).Children(func() {
						icon := luTerminal
						if sigil == "@" {
							icon = luAtSign
						}
						ui.Icon(c, icon).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
						ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							a.tkSlashLabel(c, p, it)
							ui.Text(c, it.desc).FontSize(textXs).LineHeight(lhXs).TextColor(cmpGray500).MaxLines(1).Ellipsis("…").Margin(1.625, 0, 0, 0)
						})
					})
					if i == d.sel && d.scroll {
						row.ScrollIntoView()
						d.scroll = false
					}
					if row.Clicked() {
						pick(cmd)
					}
				}
				if hov != d.hov {
					if hov >= 0 {
						d.sel = hov
					}
					d.hov = hov
				}
			})
		})
	})
	if open && !d.pop.open {
		// Escape or a press outside closed it.
		d.closed, d.closedAt = true, d.text
	}
}

// hdcPaneBusy is whether the agent is on a turn or a question, when it
// takes no command. One stopped at its usage limit does.
func hdcPaneBusy(pane herdr.ChatPane) bool {
	return pane.AgentStatus == "working" || (pane.AgentStatus == "blocked" && pane.BlockedKind != "usage_limit")
}

// hdcQuickCommands are the tool row's shortcuts to the agent's own /model
// and /compact, when its "/" list has them and it isn't busy with a turn
// or a question; nil for one it hasn't. They send the command as typing
// it would (Discord: -。-).
func (a *App) hdcQuickCommands(ps *hdcPaneSt, pane herdr.ChatPane, builtins []herdr.SlashCommand, onSent func(string)) (onModel, onCompact func()) {
	if ps.sel == nil || ps.sel.Backend == nil || hdcPaneBusy(pane) {
		return nil, nil
	}
	send := func(cmd string) func() {
		return func() {
			a.hdcPrompt(ps, cmd, false, func(err error) {
				if err != nil {
					a.showError(err.Error())
					return
				}
				onSent(cmd)
			})
		}
	}
	for _, b := range builtins {
		switch b.Name {
		case "model":
			if herdr.SlashAgent(pane.Agent, pane.SessionAgent) != "omp" {
				onModel = send("/model")
			}
		case "switch":
			if herdr.SlashAgent(pane.Agent, pane.SessionAgent) == "omp" {
				onModel = send("/switch")
			}
		case "compact":
			onCompact = send("/compact")
		}
	}
	return onModel, onCompact
}

type hdcShrinkKey struct{}

// hdcShrinkSt is the message field as last built.
type hdcShrinkSt struct {
	filled bool
	from   float32
}

// hdcSentShrink closes the field over the lines of a message that went,
// from the height it had, rather than at once: box holds ta, one line of it
// is base tall. Lines taken out by hand go at once, as in any field.
func hdcSentShrink(box, ta ui.Element, d *hdcDraft, base float32) {
	st := ui.Local(box, hdcShrinkKey{}, func() hdcShrinkSt { return hdcShrinkSt{} })
	was := st.filled
	st.filled = d.text != ""
	if was && !st.filled && d.sending {
		if h := ta.LayoutBounds().H; h > base+1 {
			st.from = h
			box.Jump(hdcShrinkKey{}, 0)
		}
	}
	if st.from == 0 {
		return
	}
	v := box.AnimateWith(hdcShrinkKey{}, 1, 240*time.Millisecond, hdcEaseOut)
	if v >= 1 || st.filled {
		st.from = 0
		return
	}
	box.MinHeight(base + (st.from-base)*(1-v))
}

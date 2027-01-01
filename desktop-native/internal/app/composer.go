package app

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type (
	cmpIncogFg struct{}
	cmpDropKey struct{}
)

// composer is ChatComposer: the queued messages over PromptInput, a
// rounded form (a file drop target) with the attachments, the textarea
// and the toolbar. home is the hero's narrow muted variant.
func (a *App) composer(c *ui.Context, p *theme.Palette, home bool) {
	if a.backendErr != "" {
		return
	}
	a.cmpInit()
	a.cmpLoadModels()
	if sl := a.cmp.slash; sl != nil && sl.match && !sl.dismissed {
		a.cmpLoadLists() // the slash menu lists the skills and prompts
	} else {
		a.cmpLoadListsWithin(cmpListsIdle)
	}
	key := a.current
	a.cmpEnter(key)
	text := a.n1NewChatDraftLoad(key, a.draft[key])
	sideDock := a.ux34DockBuilding()
	streaming := key != "" && a.generating[key]
	submitting := a.cmp.submitting
	if ux34IsDraftKey(key) && ux34Busy[key] {
		submitting = true
	}
	busy := streaming || submitting
	cur := a.pickModel()
	m := a.cmpModel(cur)
	noModel := cur == "" || (a.qwQuickChat() && len(a.models) == 0) // QuickChat.tsx: disabled={!selectedModel || models.length === 0}

	if !home && !ux34IsDraftKey(key) {
		a.cmpQueuePanel(c, p, key)
	}
	if !a.qwQuickChat() {
		a.cmpStashBar(c, p, key, &text) // composer_stash.go: Cmd+S puts a message aside
	}
	if !sideDock {
		a.ux13Redirect(c, key, &text, noModel) // ux13_typefocus.go: typing in the messages goes here
	}
	// F6 (ux19_focus.go)
	if a.f6.cmpReq {
		a.f6.cmpReq = false
		a.ux13Focus(key, text)
	}

	if !sideDock {
		a.cvGoalLoop(c, p, home) // chatview_indicators.go
		if !home {
			a.tkQuoteCard(c, p) // QuoteDisplay (tk_quote.go): Chat.tsx mounts it, Main.tsx (home) does not (x1)
		}
	}
	a.tkRemoteDialog(c, p) // RemoteFolderPicker (tk_remote.go)
	// Home has the setup card (chatview_home.go), a second pane has none.
	if noModel && (!home || a.routed != "") {
		a.cmpNoModelHint(c, p)
	}
	form := ui.Column(c).Border(1, p.Border)
	// Concentric with the window's corner (n1_wincorners.go); the hero
	// sits mid-page and keeps the chat composer's radius.
	fb := form.Bounds()
	if home || !a.qwQuickChat() {
		fb = ui.Rect{} // in the messages' column (mainpane.go): clear of the window's corner
	}
	formR := n1ConcentricRadius(c, fb, 18.875)
	form.Radius(formR)
	if !sideDock {
		a.asNoteForm(form) // the Appshot fly's drop target (as_service.go)
		// Where the PiP panel rests above (bz_pip.go).
		a.bzNoteComposer(form.Bounds())
	}
	dragOver := form.FileDragOver() || (!home && !sideDock && a.cmp.paneDrop)
	if files := form.DroppedFiles(); len(files) > 0 && !noModel {
		k := key
		go func() {
			for _, f := range files {
				a.cmpAddPath(k, f)
			}
		}()
	}
	switch {
	case dragOver:
		form.Border(1, p.Primary).BorderStyle(ui.BorderDashed).Background(p.Primary.Alpha(0.05))
	case home:
		form.Background(p.ComposerBg)
	default:
		form.Background(p.Background)
	}
	a.bdComposerDrop(p, form, key, dragOver, &text)       // bd_dock.go: a board card → its text
	a.w8ComposerDrop(p, form, key, home, dragOver, &text) // w8_dnd.go: a dragged reference → @ mention
	// No shadow: its hairline border parts it from the chat (a grey
	// smudge under it read as dirt on a light window).
	form.Transition(colorFade(150 * time.Millisecond))
	w3Composer(form)                   // w3_retro.go: the textarea is the retro field
	z6rComposerDrag(form, p, dragOver) // z6: keep the drop tint (z6r_chrome.go)
	// gl_composer_glow.go: an accent arc runs round the edge while the reply comes
	glComposerEdge(c, form, p, formR, streaming && !home && !dragOver)
	// The empty composer says what it takes, @ and / among it; the field
	// keeps "Type a message..." as its name (cmpFieldName).
	placeholder := i18n.T("chat.askAnything", "Ask anything — @ for files, / for commands")
	if a.qwQuickChat() {
		placeholder = i18n.T("chat.typing", "Type a message...") // Quick Chat keeps its own
	}
	if home {
		placeholder = i18n.T("main.inputPlaceholder", "Type something. Anything.")
	}
	fa7RetroHeroForm(form, p, home) // fa7_retro.go: after w3Composer

	placeholder = a.hbPlaceholder(placeholder) // hb_chip.go
	placeholder = a.ux30Placeholder(placeholder, home)
	// lead_ui.go: a lead chat asks for the goal
	placeholder = a.leadPlaceholder(placeholder, key, home)
	placeholder = a.sgPlaceholder(placeholder, key) // ux_sg_ghost.go: the first suggestion
	if !a.cmpExpanded(key) {
		placeholder = a.ux64Placeholder(placeholder, key) // ux64_enter_continue.go
	}
	if sideDock {
		placeholder = i18n.T("chat.sideChat.inputPlaceholder", "Ask a side question…")
	}
	submit := func(s string) bool {
		if a.ux64EnterContinue(key, s) {
			return true
		}
		if !a.cmpCanSubmit(key, s) {
			return false
		}
		if key != "" && key == a.current && a.msgResendEdit(s) { // messages_edit.go
			a.cmpSetExpanded(key, false)
			return true
		}
		// Up brings it back (composer_history.go) with its @-references as
		// chips, in their link form: cmpSubmit forgets the draft's table
		// (after T3Code #31314).
		hist := a.cmpRefMaterialize(key, s)
		// Key-aware: a split pane (chatview_split.go) sends to its own thread.
		if !a.cmpSubmit(key, s) {
			return false
		}
		a.poCancel("chat:"+key, true)
		cmpHistory.Add(key, hist)
		a.cmpSetExpanded(key, false) // composer_expand.go: sent, it closes
		return true
	}
	submitKey, _ := a.settingAt("keybindings.sendMessage").(string)
	if submitKey == "" {
		submitKey = "Enter"
	}
	expanded := a.cmpExpanded(key) // composer_expand.go: a page to write in, where Enter breaks the line
	keyTip := func(s string) string { return s }
	if expanded {
		submitKey = cmpExpandSendKey(submitKey)
		keyTip = func(s string) string { return s + " (" + kbLabel(submitKey) + ")" }
	}
	form.Children(func() {
		if !home && !a.qwQuickChat() {
			// Chat.tsx's composerOverlay: snow piling on the card's top edge
			// (top -14, inset-x -4, 42 tall), drawn only while it snows.
			ui.Box(c.Key("cmp-snow")).Absolute().Top(-14).Left(-4).Right(-4).Height(42).PassThrough().Children(func() {
				a.cvSnowAccumulation(c, p, "composer", cvSnowPilingRounded, 12, 1, true)
			})
		}
		if !home {
			a.n3aReplyBar(c, p, key) // n3a_reply.go: ComposerReplyBar
		}
		a.cmpAttachments(c, p, key)
		// pk_stage.go: staged element picks
		a.pkChips(c, p, key)
		w4Grip := !expanded && a.w4ComposerGrip(c, p, key, form, formR) // w4_grip.go: the h-1.5 resize handle
		var ta ui.Element
		cmpSvc := c.Services() // the paste's clipboard (z5)
		taBox := ui.Box(c.Key("cmp-ta")).FillWidth()
		taPadR := float32(cmpExpandPad) // the expand button's room
		if a.qwQuickChat() {
			taPadR = 9.8
		}
		taBox.Children(func() { ta = ui.TextAreaBase(c, &text) })
		ta.Lines(2, 10).Placeholder(placeholder).Label(cmpFieldName(home)).AutoFocus().TextColor(p.Foreground).
			Margin(4.875, 0, 0, 0).Padding(9.75, taPadR, 9.75, 9.8).FontSize(textSm).LineHeight(lhSm). // textarea top = form top + 5.875 with the 1px border (h-1.5 grip); p1: py 9.75 (was 4.9 / 9.7)
			Background(ui.Transparent).BorderWidth(0).Disabled(noModel).
			OnPaste(func(s string) bool { return a.cmpPaste(cmpSvc, key, s) }).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Composing() {
					return false
				}
				if a.spTextKey(k) { // toggleWhisper over the editor's paste (speech.go)
					return true
				}
				if a.stashListKey(k, key) { // the open stash list (composer_stash.go)
					return true
				}
				if a.palTextKey(k, "workspacePicker") { // ⌘⇧X over the editor's cut (ux15_keys.go)
					a.ux17ToggleWorkspace()
					return true
				}
				if a.ux27UndoKey(key, k, k.Text()) { // a removed attachment back (ux27_attundo.go)
					return true
				}
				if a.ux15QueueKey(key, k) { // ⌥↑ edits, ⌘⇧↩ steers a queued message (ux15_keys.go)
					return true
				}
				if a.sgTabKey(key, k) { // the placeholder's suggestion (ux_sg_ghost.go)
					return true
				}
				st, en := k.Selection()
				if s, ok := cmpHistory.Step(key, k.Key, k.Mods, k.Text(), st, en); ok { // composer_history.go
					k.SetText(s)
					a.draft[key] = s
					a.cmp.caret, a.cmp.caretKey = utf8.RuneCountInString(s), key
					a.update(func() {})
					return true
				}
				if a.ux1QuestionKey(key, k.Key, k.Mods, k.Text()) { // 1–9 and Enter answer a question (ux1_keys.go)
					return true
				}
				if a.cmpSlashKey(key, k, submit) {
					return true
				}
				if a.cmpRefKey(key, k) {
					return true
				}
				if a.n3aReplyEsc(key, k) { // n3a_reply.go
					return true
				}
				if expanded && k.Key == ui.KeyEscape && k.Mods == 0 { // composer_expand.go
					a.update(func() { a.cmpSetExpanded(key, false) })
					return true
				}
				if a.ux15BackgroundKey(k, submitKey) { // ⌘⌥↩ sends and stays clear of the thread (ux15_keys.go)
					if a.ux15BackgroundSubmit(key, submit, k.Text()) {
						k.SetText("")
						a.draft[key] = ""
					}
					return true
				}
				if a.ux15SteerKey(key, k, submitKey) { // ⌘↩ does the other follow-up while the model answers (ux15_keys.go)
					if a.ux15SteerSubmit(submit, k.Text()) {
						k.SetText("")
						a.draft[key] = ""
					}
					return true
				}
				if kbSFormat(k.Mods, k.Key) == submitKey {
					s := k.Text()
					if a.mxToastEnter(s) { // mx_toast.go
						return true
					}
					if submit(s) {
						k.SetText("")
						a.draft[key] = ""
					}
					return true
				}
				if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Shift) {
					st, en := k.Selection()
					if s, at, ok := cmpMarkdownListEnter(k.Text(), st, en); ok { // composer_mdlist.go (X: @JonahFu)
						k.SetText(s)
						a.draft[key] = s
						a.cmp.caret, a.cmp.caretKey = at, key
						a.update(func() {})
						return true
					}
				}
				if (k.Key == ui.KeyBackspace || k.Key == ui.KeyDelete) && k.Mods&(ui.Super|ui.Ctrl|ui.Alt) == 0 {
					st, en := k.Selection()
					if st == en {
						if s, at, ok := a.cmpRefDelete(key, k.Text(), st, k.Key == ui.KeyBackspace); ok {
							k.SetText(s)
							a.draft[key] = s
							a.cmp.caret, a.cmp.caretKey = at, key
							a.update(func() {})
							return true
						}
						if s, at, ok := a.cmpTokenDelete(k.Text(), st, k.Key == ui.KeyBackspace); ok {
							// The draft too: the next frame binds the box to it,
							// and without it the chip came back while the caret
							// went to where it began (composer_skillchip_test.go).
							k.SetText(s)
							a.draft[key] = s
							a.cmp.caret, a.cmp.caretKey = at, key
							a.update(func() {})
							return true
						}
					}
				}
				return false
			})
		if a.qwQuickChat() {
			ta.Lines(1, 3).MinHeight(39).Margin(0) // QuickChat: min-h-[3rem] max-h-[4rem]
		}
		if w4Grip {
			ta.Margin(0) // the grip above takes the h-1.5
		}
		a.sxEditHeight(c, ta, key) // Edit's adjustToContent / resetHeight (sx_composer.go)
		w3Field(ta)                // w3_retro.go
		// x1_composer.go: max-h-[6lh] without a custom height
		a.x1ComposerHeight(ta, key)
		a.cmpExpandHeight(c, ta, key, sxRestH, home) // composer_expand.go
		if !a.qwQuickChat() && !noModel {
			top := float32(4.9)
			if !w4Grip {
				top += 4.875 // the text area's own margin
			}
			taBox.Children(func() { a.cmpExpandButton(c, p, taBox, form, ta, key, top) })
		}
		if f := a.cmp.refFocus; f != nil && *f == key {
			ta.Focus() // insertReferenceTokens' focus (cmpRefInsertExternal)
			a.cmp.refFocus = nil
		}
		if !sideDock {
			a.f6.inCmp = ta.Focused() // ux19_focus.go
		}
		if !home && key == a.current {
			a.ux30Track(key, text, ta.Focused()) // ux30_redirect.go: the typing guard
		}
		if a.cmp.caret >= 0 && a.cmp.caretKey == key {
			ta.SetTextSelection(a.cmp.caret, max(a.cmp.caret, a.cmp.caretEnd))
			a.cmp.caret, a.cmp.caretEnd = -1, 0
		}
		if r := a.cmpTokenRanges(text, p); len(r) > 0 {
			ta.TextRanges(r...)
		}
		if r := a.cmpRefRanges(key, text, p); len(r) > 0 {
			ta.TextRanges(r...)
		}
		if b := a.tkChipBoxes(key, text, p); len(b) > 0 {
			ta.TextBoxes(b...) // skill and reference chips (tk_chips.go)
		}
		var cmds func(string) [][2]int
		if strings.HasPrefix(text, "/") {
			cmds = a.tkSlashToken(key)
		}
		a.cmp.marks.apply(c, ta, text, p, textSm, key+"\x00"+itoa(a.tk.slashGen)+"\x00"+itoa(len(a.tk.plugins)), cmds) // links and a leading command (cmp_marks.go)
		if !home && a.tkQuoteFocus() {
			ta.Focus() // a new file quote focuses the textarea (tk_quote.go)
		}
		if a.asTakeFocus() {
			ta.Focus() // a landed Appshot focuses the textarea (as_composer.go)
		}
		if a.pkTakeFocus() {
			ta.Focus() // staged element picks (pk_stage.go)
		}
		if a.n3aTakeFocus(key) {
			ta.Focus() // Reply puts the caret here (n3a_reply.go)
		}
		a.n3aComposerFocus(key, ta.Focused()) // n3a_reply.go: Escape cancels the reply
		if a.qwQcTakeFocus() {
			ta.Focus().SetTextSelection(0, len(text)) // Quick Chat shown: focus + select (qw_a3.go)
		}
		// PromptInputTextarea's custom caret (cz_caret.go)
		a.czCaret(c, p, ta, key, text, textSm)
		// p1: prompt-toolbar is 35.75 (p-1 around 29.25); 3.4 / 2.95 left the form
		// 0.175 short, the scroller 0.15 tall and bottom-anchored chats 1px low.
		bar := ui.Row(c.Key("cmp-toolbar")).Height(29.3).Margin(3.225, 0, 3.225, 0).Padding(0, 4.9, 0, a.cgToolbarPadL(3.3)).Gap(3.2).AlignItems(ui.Center) // cg_align.go
		// @container/toolbar: the model's label shows from @xl up, told by
		// the toolbar's width in the frame before (0 on the first frame).
		barW := bar.Bounds().W
		showLabel := barW == 0 || barW >= cmpToolbarLabelMin
		bar.Children(func() {
			qc := a.qwQuickChat() // QuickChat's toolbar: attach, tools, model
			// PromptInputTools: min-w-0 overflow-hidden, so a narrow composer
			// gives up the tools' room and keeps the buttons on the right.
			ui.Row(c.Key("cmp-tools")).MinWidth(0).Clip().Padding(cmpRingRoom).Margin(-cmpRingRoom).Gap(3.2).AlignItems(ui.Center).Children(func() {
				attDisabled := noModel || busy
				tools := (m != nil || cur != "") && a.cmpSupportsTools(m) // m2: no model, no tools (ChatComposer supportsTools)
				// The row reads left to right: + with all that can be added
				// or set (composer_more.go: files, goal, Tools & Skills, …),
				// the project and whether tools ask, then the model, how hard
				// it thinks and how full the context is. (X: @LockUrLep: the
				// paperclip and … were two buttons, and the project and the
				// permission mode were rows of the menu.)
				var more ui.Element
				if qc {
					clip := ghostIcon{w: 29.3, radius: radiusMd, icon: iconSize, fg: p.MutedForeground, disabled: attDisabled}.build(c, p, luPaperclip, i18n.T("chat.attachFiles", "Attach files"))
					if clip.Clicked() && !attDisabled {
						a.cmpPickFiles(key)
					}
				} else {
					more = a.cmpMore(c, p, key, cmpMoreFor{home: home, tools: tools, noFiles: attDisabled, disabled: busy})
					if tools && !sideDock {
						a.cmpWorkspace(c, p, key, busy)
					}
					a.cmpGoalAction(c, p, key, cur, false, more) // held by the server until the turn ends
					if tools {
						a.cmpPermAction(c, p, key) // composer_perm.go
					}
				}
				if tools && qc {
					a.qwQcTools(c, p, key, busy) // ToolSelectorAction (qw_qc_compact.go)
				} else if tools {
					a.cmpCaps(c, p, key, busy, more)
				}
				a.cmpModelChip(c, p, key, cur, showLabel)
				// Like the model chip, it stays open while a reply streams:
				// a level picked then is the next turn's (Discord: jym).
				if m != nil && a.cmpSupportsReasoning(m) && !qc {
					a.cmpReasoning(c, p, key, m, false)
				}
				if m != nil && m.Capabilities.ImageOutput && !qc {
					a.cmpImageAspect(c, p, key, m, busy)
				}
				if !home && !qc {
					a.contextGauge(c, p) // a side chat has it too (Discord: Kayphoon)
				}
				if !home && !qc && !sideDock {
					a.qwPlStatusBar(c, p) // PluginStatusBarInline (qw_pl_statusbar.go)
				}
			})
			ui.Spacer(c)
			if !qc {
				if cvDbg.visible {
					a.cvDebugToggle(c, p, home) // chatview_debug.go: to close it again; opened from More
				}
				if a.cmpIncognito(key) {
					a.cmpIncognitoAction(c, p, key, busy) // on: the eye-off says so, and turns it off
				}
			}
			a.poAction(c, p, key, cur, &text, busy) // PromptOptimizeAction (prompt_optimize.go)
			a.spAction(c, p, key, busy)             // SpeechInputAction (speech.go)
			// QuickChat stops like the main window (its one steer-only button
			// drew the stop square but was dead with an empty composer —
			// Discord: foam); typed text still steers (cmpFollowUpSteers).
			if streaming {
				if a.ux1Stopping(key) {
					a.cmpSubmitButton(c, p, "submitted", true, i18n.T("chat.stopping", "Stopping…"), func() {})
				} else {
					tip := i18n.T("chat.stopGeneration", "Stop generation")
					if !qc && !expanded { // Quick Chat's Esc closes the window (qw_qc.go), an opened composer's the composer
						tip += " (Esc)"
					}
					a.cmpSubmitButton(c, p, "streaming", false, i18n.T("chat.stopGeneration", "Stop generation"), func() { a.ux1Stop(key) }, tip)
				}
				if a.cmpCanSubmit(key, text) {
					label, tip := i18n.T("chat.queueMessage", "Queue message"), i18n.T("chat.queueMessageHint", "Queue message")
					if qc || a.followUpSteerDefault() { // chat.followUpBehavior (composer_state.go); QuickChat always steers
						label, tip = i18n.T("chat.steer", "Steer"), i18n.T("chat.steerGeneration", "Send now — steers the current response")
					}
					a.cmpSubmitButton(c, p, "ready", false, label, func() {
						if submit(text) {
							text = ""
						}
					}, keyTip(tip))
				}
			} else {
				status := "ready"
				if submitting {
					status = "submitted"
				}
				// A failed reply no longer turns Send into an ×: Send still
				// sends, and the error card above offers Retry (a1_main.go).
				status = a.fa5QcSubmitStatus(status) // fa5_qc.go: Quick Chat's 'error'
				label := i18n.T("chat.sendMessage", "Send message")
				var tip []string
				if a.cmpCompacting(key) {
					label = i18n.T("chat.queueMessage", "Queue message")
					tip = []string{keyTip(i18n.T("chat.queueMessageHint", "Queue message"))}
				} else if expanded {
					tip = []string{keyTip(label)}
				}
				a.cmpSubmitButton(c, p, status, !a.cmpCanSubmit(key, text) || a.ux1Guard(key) || a.ux1PointerGuard(key), label, func() {
					if submit(text) {
						text = ""
					}
				}, tip...)
			}
		})
		a.cmpSlashPicker(c, p, key, ta, &text, submit)
		a.cmpRefPicker(c, p, key, ta, &text)
		if dragOver {
			ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Background(p.Primary.Alpha(0.05)).
				Radius(max(formR-1, 0)).BackdropBlur(1). // m1: backdrop-blur-[1px], in the form's overflow-hidden padding box
				Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Icon(c, luPaperclip).Size(26, 26).TextColor(p.Primary)
				ui.Text(c, i18n.T("chat.dropFilesHere", "Drop files here")).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Primary)
			})
		}
	})
	if text != a.draft[key] {
		// A digit typed into the empty composer while the agent asks picks
		// that option instead (ux1_keys.go): digits never reach OnTextKey.
		if a.draft[key] == "" && a.ux1QuestionDigit(key, text) {
			text = ""
		} else {
			a.ux1TypedAt = ux1Now()
		}
	}
	a.draft[key] = text
	a.n1NewChatDraftSave(key, text)
}

// cmpSkillNames is the enabled skills' names, the tokens that render as
// badges.
func (a *App) cmpSkillNames() map[string]bool {
	out := make(map[string]bool, len(a.cmp.skillList))
	for _, sk := range a.cmp.skillList {
		if sk.Enabled {
			out[sk.Name] = true
		}
	}
	return out
}

// cmpTokenRanges styles each <skill> token (the badge overlay's text):
// found again only when the text changes.
func (a *App) cmpTokenRanges(text string, p *theme.Palette) []ui.TextRange {
	if !strings.Contains(text, "<") {
		return nil
	}
	if text == a.cmp.tokText && a.tk.tokPal == p {
		return a.cmp.tokRanges
	}
	a.cmp.tokText, a.tk.tokPal = text, p
	a.cmp.tokRanges = a.cmp.tokRanges[:0]
	names := a.cmpSkillNames()
	for _, ix := range cmpSkillToken.FindAllStringSubmatchIndex(text, -1) {
		if !names[strings.TrimSpace(text[ix[2]:ix[3]])] {
			continue
		}
		st := utf8.RuneCountInString(text[:ix[0]])
		en := st + utf8.RuneCountInString(text[ix[0]:ix[1]])
		a.cmp.tokRanges = tkSkillChipRanges(a.cmp.tokRanges, st, en, p) // tk_chips.go
	}
	return a.cmp.tokRanges
}

// cmpTokenDelete is the atomic skill-token delete: Backspace right after
// a token (and the one space the slash picker put after it), or Delete
// right before one, removes it whole. caret is in runes.
func (a *App) cmpTokenDelete(text string, caret int, back bool) (string, int, bool) {
	rs := []rune(text)
	if caret < 0 || caret > len(rs) {
		return "", 0, false
	}
	before, after := string(rs[:caret]), string(rs[caret:])
	names := a.cmpSkillNames()
	if back {
		b := strings.TrimSuffix(before, " ")
		if !strings.HasSuffix(b, ">") {
			return "", 0, false
		}
		i := strings.LastIndexByte(b, '<')
		if i < 0 || strings.ContainsAny(b[i:], "\n") || !names[strings.TrimSpace(b[i+1:len(b)-1])] {
			return "", 0, false
		}
		return b[:i] + after, utf8.RuneCountInString(b[:i]), true
	}
	if !strings.HasPrefix(after, "<") {
		return "", 0, false
	}
	j := strings.IndexByte(after, '>')
	if j < 0 || strings.ContainsAny(after[:j], "\n") || !names[strings.TrimSpace(after[1:j])] {
		return "", 0, false
	}
	return before + after[j+1:], caret, true
}

// cmpIncognitoAction is IncognitoAction: Eye, or EyeOff in foreground/85
// while on.
func (a *App) cmpIncognitoAction(c *ui.Context, p *theme.Palette, key string, disabled bool) {
	on := a.cmpIncognito(key)
	tip := i18n.T("chat.incognito.disabled", "Incognito mode off")
	fg := p.MutedForeground
	icon := luEye
	if on {
		tip = i18n.T("chat.incognito.enabled", "Incognito mode on")
		fg = p.Foreground.Alpha(0.85)
		icon = cmpEyeOff
	}
	b := cmpAction(c, p, i18n.T("chat.incognito.button", "Incognito"), disabled).Width(29.3)
	a.mrTooltip(c, p, b, "incog|"+key, mrTop, 0, !disabled, func() { mrTipText(c, p, tip) }) // mr_tips.go
	if b.Hovered() && !disabled {
		fg = p.Foreground
	}
	fg = fadeColor(b, cmpIncogFg{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(fg) })
	if b.Clicked() && !disabled {
		a.cmpSetIncognito(key, !on)
	}
}

// cmpSubmitButton is PromptInputSubmit: a primary disc when ready, a mute
// one when disabled, a destructive tint with the stop square while
// streaming, a spinner while submitted.
// tip, when given, is the tooltip where it differs from the aria label.
func (a *App) cmpSubmitButton(c *ui.Context, p *theme.Palette, status string, disabled bool, label string, fn func(), tip ...string) {
	b := ui.ButtonBase(c).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).Label(label).Disabled(disabled)
	// m3: PromptInputSubmit has no disabled:opacity-50; bg-muted + /60 icon is the whole look
	b.M3DisabledUndimmed()
	if len(tip) > 0 { // mr_tips.go: only stop and queue have a Tooltip
		a.mrTooltip(c, p, b, "submit|"+status+"|"+label, mrTop, 0, !disabled, func() { mrTipText(c, p, tip[0]) })
	}
	hovered := b.Hovered() && !disabled
	bg, fg := p.Primary, colorWhite
	switch {
	case status == "error": // fa5_qc.go
		bg, fg = fa5SubmitErrColors(p, hovered, disabled)
	case status == "streaming":
		bg, fg = p.Destructive.Alpha(0.1), p.Destructive
		if hovered {
			bg = p.Destructive.Alpha(0.2)
		}
	case disabled:
		bg, fg = p.Muted, p.MutedForeground.Alpha(0.6)
	case hovered:
		bg = p.Primary.Alpha(0.85)
	}
	bg, fg = fa7RetroSubmit(b, status, disabled, hovered, bg, fg) // fa7_retro.go
	mgPress(b, .9, b.Pressed() && !disabled)
	b.Background(bg).Transition(colorFade(150 * time.Millisecond)).Children(func() {
		icon, sz, dx, dy, spin := luSend, float32(iconSize), float32(-1), float32(1), time.Duration(0)
		switch status {
		case "streaming":
			icon, sz, dx, dy = cmpSquareFill, 11.4, 0, 0
		case "error": // fa5_qc.go: XIcon size-4
			icon, sz, dx, dy = luX, iconSize, 0, 0
		case "submitted":
			icon, sz, dx, dy, spin = cmpLoader2, iconSize, 0, 0, time.Second
		}
		mcIconSwap(c, "submit-ic", icon, sz, fg, dx, dy, spin)
	})
	if b.Clicked() && !disabled {
		fn()
	}
}

// cmpNoModelHint is the line beside a composer disabled for lack of a
// usable model: why it is disabled and the way to fix it.
func (a *App) cmpNoModelHint(c *ui.Context, p *theme.Palette) {
	if a.client == nil || !a.cvNoModel() {
		return
	}
	a.cvProvCheck()
	reason := i18n.T("chat.noModel", "No model is available")
	action := i18n.T("chat.openSettings", "Open Settings")
	if a.cv.provKnown {
		if a.cv.provNone {
			reason = i18n.T("main.quickSetup.title", "Connect a model to start chatting")
		} else {
			reason = i18n.T("main.quickSetup.noEnabledTitle", "No models are enabled")
			action = i18n.T("main.quickSetup.enableModels", "Enable models in Settings")
		}
	}
	ui.Row(c.Key("cmp-no-model")).Margin(0, 0, 6.5, 0).Gap(6.5).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, reason).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		b := ui.ButtonBase(c.Key("cmp-no-model-action")).Label(action).Shrink(0)
		col := p.Primary
		if b.Hovered() {
			col = p.Primary.Alpha(0.8)
		}
		b.Children(func() {
			t := ui.Text(c, action).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(col)
			if b.Hovered() {
				t.Underline()
			}
		})
		if b.Clicked() {
			a.showSettings("providers", "")
		}
	})
}

// cmpToolbarLabelMin is Tailwind's @xl container size (36rem at the
// compact 13px root): the narrowest toolbar that shows the model's label.
const cmpToolbarLabelMin = 36 * 13

// cmpChipLogoColor is a model chip's provider logo colour: a custom
// provider's (its brand's icon, or blocks, with the "*") dimmed as
// ProviderLogo's fallback is, Magpie's and the built-in ones' full.
func cmpChipLogoColor(p *theme.Palette, ptype, picon string) ui.Color {
	if ptype == "custom" && picon != provMagpieIconID && picon != provMonkIconID {
		return p.Foreground.Alpha(0.4)
	}
	return p.Foreground
}

// cmpModelChip is PromptInputModelCombobox's trigger: the provider logo,
// the model's label and a chevron.
func (a *App) cmpModelChip(c *ui.Context, p *theme.Palette, key, cur string, showLabel bool) {
	label := ""
	ptype, picon, modelID := "", "", ""
	for i := range a.cmp.models {
		if m := &a.cmp.models[i]; m.Key() == cur {
			label, ptype, picon, modelID = cmpModelLabel(m), m.ProviderType, cmpIcon(m), m.ID
		}
	}
	if label == "" {
		for _, m := range a.models {
			if m.Key() == cur {
				label = m.DisplayName()
			}
		}
	}
	if label == "" && cur != "" {
		if i := strings.IndexByte(cur, ':'); i >= 0 {
			label = cur[i+1:]
		}
	}
	if label == "" {
		label = "Select model..." // m2: the combobox's untranslated default placeholder, as the reference
		// fa5_qc.go: quickChat.selectModel in Quick Chat
		label = a.fa5ModelPlaceholder(label)
	}
	// ButtonBase does not shrink by itself; this one gives up room (its label
	// truncates) when the toolbar is narrow.
	b := ui.ButtonBase(c).Height(29.3).Radius(radiusMd).PaddingStart(9.7).PaddingEnd(9.8).AlignItems(ui.Center).Label("Model: " + label).MinWidth(0).Shrink(1)
	fg := p.Foreground.Alpha(0.8)
	open := a.cmp.modelOpen && a.cmp.modelFor == key
	if b.Hovered() || open {
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	mgPress(b, .97, b.Pressed())
	b.Transition(colorFade(150 * time.Millisecond)).Children(func() {
		if ptype == "" {
			// m2: ProviderLogo draws nothing without a provider type.
		} else {
			provLogo(c, p, ptype, picon, iconSize, monkChipLogoColor(p, ptype, picon, modelID))
		}
		// hidden @xl/toolbar:inline, the label and the chevron (kept without
		// a logo, which would leave the button empty). Shown, the label is
		// what gives up room in a narrow toolbar (truncate): it ends in an
		// ellipsis instead of being cut off at the toolbar's edge.
		if showLabel || ptype == "" {
			lbl := ui.Text(c.Key("lbl"), label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).MarginStart(m2If(ptype != "", float32(5), 0)).MaxLines(1).Ellipsis("…").MaxWidth(200).MinWidth(0)
			mcBlurSettle(c, lbl, label, false)
			monkChipProBadge(c, p, picon, modelID)
		}
		if showLabel {
			ch := ui.Icon(c.Key("chev"), luChevronDown).Size(iconSize, iconSize).TextColor(p.Foreground).Opacity(0.4).MarginStart(4.9).Shrink(0)
			mcChevron(c, ch, open)
		}
	})
	if b.Clicked() {
		a.cmp.modelOpen = !a.cmp.modelOpen || a.cmp.modelFor != key
		a.cmp.modelFor = key
		if a.cmp.modelOpen {
			a.cmp.modelQ, a.cmp.modelHi = "", 0
		}
	}
	a.cmpModelMenu(c, p, b, key, cur)
}

// contextGauge is ContextGauge: a 14px ring and the used percentage.
// cmpRingRoom is the room the tools row keeps inside its clip, given back
// by as much margin: a focus ring sits 3px outside its control, and the
// clip cut a toolbar button's ring short, a different piece on each
// (Discord DM: Been).
const cmpRingRoom = 4

// cmpFieldName is the composer field's accessible name, whatever its
// placeholder says at the moment.
func cmpFieldName(home bool) string {
	if home {
		return i18n.T("main.inputPlaceholder", "Type something. Anything.")
	}
	return i18n.T("chat.typing", "Type a message...")
}

// cmpGaugeShowPct is where the gauge's percentage shows beside its ring.
const cmpGaugeShowPct = 70

func (a *App) contextGauge(c *ui.Context, p *theme.Palette) {
	ts := a.states[a.current]
	if ts == nil || ts.data == nil || len(ts.data.Messages) == 0 {
		return
	}
	model := a.pickModel()
	// Electron's SWR key is (thread, model, has messages): one fetch, then
	// context_usage_update broadcasts keep it current.
	key := a.current + "|" + model
	if key != a.ctxKey {
		a.ctxKey = key
		a.fetchContextUsage(a.current, model)
	}
	u := a.ctxUsage[a.current]
	if u == nil {
		return
	}
	pct := u.UsagePercent
	col := cvGaugeTier(p, pct) // tierClass, with the dark -500 shades
	// Math.round: half up, where %.0f rounds half to even.
	shown := int(math.Floor(pct + 0.5))
	tip := fmt.Sprintf("Context: %s / %s tokens (%d%%)", fmtTokens(u.TotalTokens), fmtTokens(u.ContextWindow), shown)
	b := ui.ButtonBase(c).Height(17.3).Radius(radiusXs).PaddingX(4.9).Gap(3.2).AlignItems(ui.Center).Label(tip)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	b.Children(func() {
		targetDeg := float32(math.Min(max(pct, 0), 100)) * 3.6
		gauge := ui.Box(c.Key("ctx-ring")).Size(14, 14)
		deg := targetDeg
		if c.Preferences().ReduceMotion || w3On() {
			deg = gauge.Jump(mcCtxGaugeKey{}, targetDeg)
		} else {
			deg = gauge.Spring(mcCtxGaugeKey{}, targetDeg, mcSpringSoft)
		}
		gauge.Draw(func(pt *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			ring(pt, cx, cy, 5, 0, 360, cvGaugeTrack(col))
			if deg > 0.5 {
				ring(pt, cx, cy, 5, 0, min(deg, 360), col)
			}
		})
		// The ring alone says how full it is; the figure joins it only as
		// the window nears its end, and the card on hover has the rest.
		if shown >= cmpGaugeShowPct {
			mgRoll(c, "ctx-pct", fmt.Sprintf("%d%%", shown), textXs, lhXs, col)
		}
	})
	a.cvGauge(c, p, b, u) // chatview_gauge.go: hover tone, popover
}

// ring strokes an arc of radius r from the top, clockwise, deg degrees.
// Its centre is put on a corner of the screen's pixels: a ring this small
// about a point between them, as layout leaves it (768.9, 868.7 in the
// composer at 100%), smears each side of its 2px stroke over 3 pixels and
// shows soft (X: @enocxzlw).
func ring(pt *ui.Painter, cx, cy, r, from, deg float32, col ui.Color) {
	if s := pt.Scale(); s > 0 {
		cx = float32(math.Round(float64(cx*s))) / s
		cy = float32(math.Round(float64(cy*s))) / s
	}
	n := int(deg/6) + 2
	pts := make([][2]float32, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float64(from+deg*float32(i)/float32(n)-90) * math.Pi / 180
		pts = append(pts, [2]float32{cx + r*float32(math.Cos(t)), cy + r*float32(math.Sin(t))})
	}
	pt.StrokePolyline(pts, 2, col)
}

func fmtTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func (a *App) fetchContextUsage(threadID, model string) {
	cl := a.client
	if cl == nil {
		return
	}
	if a.ctxSeq == nil {
		a.ctxSeq = map[string]uint64{}
	}
	a.ctxSeq[threadID]++
	seq := a.ctxSeq[threadID]
	go func() {
		u, err := cl.ContextUsage(a.ctx, threadID, model)
		if err != nil {
			return
		}
		a.update(func() {
			// A newer fetch or live context_usage_update landed while this request was in flight.
			if a.ctxSeq[threadID] != seq {
				return
			}
			if a.ctxUsage == nil {
				a.ctxUsage = map[string]*api.ContextUsage{}
			}
			a.ctxUsage[threadID] = u
			if threadID == a.current && u != nil && u.ContextWindow > 0 {
				reserve := u.OutputReserve
				if reserve <= 0 {
					reserve = 32_000
				}
				if u.TotalTokens <= u.ContextWindow-reserve {
					a.cv.overflowPending = false
				}
			}
		})
	}()
}

var _ = api.Model{}

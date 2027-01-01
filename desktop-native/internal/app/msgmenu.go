package app

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The assistant message's "more" menu is ChatMessageCard's own portal, not
// a Radix menu: .message-menu, fixed 8px under (or over) the button,
// min-w-[200px] rounded-xl border bg-popover/95 shadow-md text-ui-sm,
// rows px-3 h-8 gap-2 with 14px icons. It pops in with messageMenuReveal
// and unmounts at once on close.

const (
	msgMenuGap      = 8 // the positioning gap, in CSS px
	msgMenuMinW     = 200
	msgMenuRow      = 26 // h-8
	msgMenuFont     = 11.2667
	msgMenuPop      = 320 * time.Millisecond // --message-menu-pop-duration
	msgMenuOffset   = 12                     // --message-menu-offset
	msgMenuFallback = 180                    // menuRef's offsetHeight before it is laid out
	msgFlash        = 800 * time.Millisecond // the success state before it closes
)

// --message-menu-pop-curve, applied to each keyframe interval as CSS does.
var msgMenuCurve = ui.CubicBezier(.22, 1, .36, 1)

type msgMenuKey struct{}

// messageMenuReveal: from (offset, scale .94, blur 6, transparent) to
// (-offset/4, scale 1.03, opaque) at 65%, then to rest; u is the linear
// time fraction.
func messageMenuReveal(u, offset float32) (op, y, sc, blur float32) {
	if u < .65 {
		e := msgMenuCurve(u / .65)
		return e, offset + (-.25*offset-offset)*e, .94 + (1.03-.94)*e, 6 * (1 - e)
	}
	e := msgMenuCurve(min((u-.65)/.35, 1))
	return 1, -.25 * offset * (1 - e), 1.03 - .03*e, 0
}

// messageMarkdown is markdownText: text, files as images, reasoning
// quoted, joined by blank lines.
func messageMarkdown(m *api.Message) string {
	var out []string
	for _, pt := range m.Message.Parts {
		var s string
		switch pt.Type {
		case "text":
			s = pt.Text
		case "file":
			s = "![file](" + pt.URL + ")"
		case "reasoning":
			s = "> " + pt.Text
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

var plainRules = []struct {
	re  *lazyre.Regexp
	rep string
}{
	{lazyre.New("`([^`]+)`"), "$1"},
	{lazyre.New(`!\[[^\]]*\]\([^)]*\)`), ""},
	{lazyre.New(`\[([^\]]+)\]\(([^)]+)\)`), "$1"},
	{lazyre.New(`(?m)^>\s?`), ""},
	{lazyre.New(`(?m)^#{1,6}\s*`), ""},
	{lazyre.New(`[*_]{1,3}([^*_]+)[*_]{1,3}`), "$1"},
	{lazyre.New(`(?m)^-\s+`), "• "},
	{lazyre.New(`(?m)^(\d+)\.\s+`), "$1) "},
}

var fenceRe = lazyre.New("(?s)```.*?```")

// markdownToPlain is the menu's markdownToPlain, rule for rule.
func markdownToPlain(md string) string {
	md = fenceRe.ReplaceAllStringFunc(md, func(s string) string { return strings.ReplaceAll(s, "```", "") })
	for _, r := range plainRules {
		md = r.re.ReplaceAllString(md, r.rep)
	}
	return strings.TrimSpace(strings.ReplaceAll(md, "\r", ""))
}

// metaList is the length of a metadata array.
func metaList(m *api.Message, key string) int {
	var v []json.RawMessage
	if raw, ok := m.Metadata.Extra[key]; ok && json.Unmarshal(raw, &v) == nil {
		return len(v)
	}
	return 0
}

func metaString(m *api.Message, key string) string {
	var s string
	if raw, ok := m.Metadata.Extra[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// turnEndColor maps a provider finish reason to its indicator dot.
func turnEndColor(p *theme.Palette, r string) ui.Color {
	switch r {
	case "stop", "end_turn", "STOP", "stop_sequence":
		return ui.Hex("#7ba791") // emerald-500
	case "length", "max_tokens", "MAX_TOKENS":
		return ui.Hex("#c8a986") // amber-500
	case "tool_calls", "tool_use", "function_call":
		return ui.Hex("#779eb8") // sky-500
	case "content_filter", "SAFETY", "RECITATION":
		return ui.Hex("#bf927c") // orange-500
	case "error":
		return p.Destructive
	}
	return p.MutedForeground.Alpha(.5)
}

type msgRowKey struct{}

// msgMenuRow is one px-3 h-8 gap-2 row, hover:bg-muted/50 with
// transition-all duration-200 (hoverBg false for the destructive row,
// whose hover is bg-destructive/10 without a transition).
func (a *App) msgMenuItem(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, fg ui.Color, hoverBg ui.Color, fade bool, trailing func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(msgMenuRow).PaddingStart(9.75).PaddingEnd(9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).Label(label)
	if fade {
		b.Transition(colorFade(rowDuration))
		fg = fadeColor(b, fgKey{}, fg, rowDuration)
	}
	if b.Hovered() {
		b.Background(hoverBg)
	}
	return b.Children(func() {
		ui.Icon(c, icon).Size(11.375, 11.375).Shrink(0).TextColor(fg)
		t := ui.Text(c, label).FontSize(msgMenuFont).LineHeight(msgMenuRow / msgMenuFont).TextColor(fg).MaxLines(1)
		if trailing != nil {
			t.Grow(1).TextAlign(ui.Start)
			trailing()
		}
	})
}

func (a *App) messageMenu(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, anchor ui.Element) {
	if a.msgMenu != m.ID {
		if a.msgMenuLast == m.ID {
			a.msgMenuLast = ""
		}
		return
	}
	entering := a.msgMenuLast != m.ID
	if entering {
		a.msgMenuLast, a.msgFlash, a.msgMenuH = m.ID, "", 0
	}
	// The panel's size is known only once it has been laid out, a frame
	// after it is built. Its first frame is drawn unseen and the reveal
	// starts on the second, placed by the measured height: placed by the
	// fallback, a tall menu (ten rows, near the composer) showed for a
	// frame at the wrong height, or under the button, and then jumped to
	// its place mid-animation (Discord: Been, on Windows).
	measured := !entering
	now := c.Now()
	flash := ""
	if a.msgFlash != "" {
		if left := a.msgFlashUntil.Sub(now); left > 0 {
			flash = a.msgFlash
			c.After(left)
		} else {
			// The success state's timeout closes the menu.
			a.msgFlash, a.msgMenu = "", ""
			return
		}
	}
	ww, wh := c.Size()
	ab := anchor.Bounds()
	// place puts the panel by its height h, as the menu's positioning
	// effect does: under the button, or over it when it fits better there.
	place := func(h float32) (top, left, offset float32, up bool) {
		if h <= 0 {
			h = msgMenuFallback
		}
		below, above := wh-(ab.Y+ab.H), ab.Y
		up = below < h && above > below
		top = ab.Y + ab.H + msgMenuGap
		offset = float32(msgMenuOffset)
		if up {
			top, offset = ab.Y-h-msgMenuGap, -msgMenuOffset
		}
		top = min(max(top, msgMenuGap), max(msgMenuGap, wh-h-msgMenuGap))
		left = max(msgMenuGap, ab.X)
		left = a.a1MenuClampX(left, ww) // a1_main.go: Radix avoidCollisions
		// Chrome puts the positioned popup on whole device pixels.
		dpr := c.DeviceScale()
		top = float32(math.Round(float64(top*dpr))) / dpr
		left = float32(math.Round(float64(left*dpr))) / dpr
		return
	}

	usedMem, tools, skills := metaList(m, "usedMemories"), metaList(m, "autoSelectedTools"), metaList(m, "autoSelectedSkills")
	counts := a1CountLabels(usedMem, tools, skills) // a1_main.go
	picks := len(msgAutoSelectionRows(m)) > 0       // how the tool / skill picks went
	hasUsage := len(msgUsageRows(m)) > 0            // w4: no item without usage rows
	turnEnd := metaString(m, "turnEndReason")
	green := ui.Hex("#709476")
	if p.Dark {
		green = ui.Hex("#9ac3a4")
	}
	hover := p.Muted.Alpha(.5)
	close := func() { a.msgMenu = "" }
	flashThen := func(kind string) {
		a.msgFlash, a.msgFlashUntil = kind, c.Now().Add(msgFlash)
		c.After(msgFlash)
	}

	ui.Overlay(c, func() {
		panel := ui.Scroll(c.Key("message-menu"))
		// Bounds is the frame before's layout: another message's menu on
		// the frame this one opens, so it is read only after that.
		if b := panel.Bounds(); measured && b.H > 0 {
			if a.msgMenuH == 0 {
				panel.Jump(msgMenuKey{}, 0) // the reveal starts now, in place
			}
			a.msgMenuH, a.a1().menuW = b.H, b.W // a1_main.go
		} else {
			measured = false
		}
		mh := a.msgMenuH
		if wh > 0 && mh > 0 {
			mh = min(mh, max(1, wh-2*msgMenuGap))
		}
		top, left, offset, up := place(mh)
		popShadow(panel.Absolute().Left(left).Top(top).MinWidth(msgMenuMinW).
			Radius(radiusXl).Border(1, p.Border).Background(p.Popover.Alpha(.95)).Clip(), p)
		if wh > 0 {
			panel.MaxHeight(max(1, wh-2*msgMenuGap)).ScrollbarInsets(mrCtxPad, 1, mrCtxPad, 0)
		}
		// messageMenuReveal, 320ms, its curve per keyframe interval.
		if !measured {
			panel.Jump(msgMenuKey{}, 0)
		}
		u := panel.AnimateWith(msgMenuKey{}, 1, msgMenuPop, func(t float32) float32 { return t })
		op, y, sc, blur := messageMenuReveal(u, offset)
		if !measured {
			op = 0 // laid out unseen, to be measured
			// and out of the pointer's way: placed by the fallback height
			// but laid out at its own, a menu opening upward covered the
			// button for that frame, the button lost the hover, and its
			// tip, hidden by the press, came back under the menu as the
			// menu moved up (Discord: Been).
			panel.PassThrough().IgnoreInput(true)
		}
		oy := float32(0)
		if up {
			oy = 1
		}
		panel.TransformOrigin(.5, oy).Opacity(op).Scale(sc, sc).Translate(0, y)
		if blur > 0.05 {
			panel.Blur(blur)
		}
		panel.BackdropBlur(24) // supports-[backdrop-filter]:backdrop-blur-xl
		panel.Children(func() {
			muted := p.MutedForeground
			if len(counts) > 0 || picks || hasUsage || turnEnd != "" {
				if len(counts) > 0 || picks {
					ctx := a.msgMenuItem(c, p, "context", icContextInject, i18n.T("chat.messageMenu.context", "Context"), muted, hover, true, func() {
						ui.Text(c, strings.Join(counts, " · ")).FontSize(10).LineHeight(msgMenuRow / 10.0).
							FontFeatures("tnum").TextColor(muted.Alpha(.7))
					})
					a.msgMenuDetail(c, p, m, "context", ctx) // messages_chrome_ext.go
				}
				if hasUsage {
					a.msgMenuDetail(c, p, m, "usage", a.msgMenuItem(c, p, "usage", luInfo, i18n.T("chat.messageMenu.usage", "Usage"), muted, hover, true, nil))
				}
				if turnEnd != "" {
					ui.Row(c).Height(msgMenuRow).Padding(0, 9.75).Gap(6.5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(6.5, 6.5).Shrink(0).Radius(3.25).Background(turnEndColor(p, turnEnd))
						ui.Text(c, i18n.T("chat.messageMenu.turnEndReason", "Turn end reason")).FontSize(msgMenuFont).LineHeight(msgMenuRow / msgMenuFont).TextColor(muted.Alpha(.7))
						ui.Text(c, turnEnd).Font(theme.FontMono).FontSize(textXs).LineHeight(float32(msgMenuRow) / textXs).
							TextColor(p.Foreground).Grow(1).TextAlign(ui.End)
					})
				}
				ui.Box(c).Height(1).Margin(3.25, 0).Background(p.Border)
			}
			fg := p.PopoverForeground
			pick := func(kind string, icon *ui.SVG) (ui.Color, *ui.SVG) {
				if flash == kind {
					return green, luCheck
				}
				return fg, icon
			}
			if col, icon := pick("md", luCopy); a.msgMenuItem(c, p, "copy-md", icon, i18n.T("chat.messageMenu.copyAsMarkdown", "Copy as Markdown"), col, hover, true, nil).Clicked() {
				c.WriteClipboard(messageMarkdown(m))
				flashThen("md")
			}
			if col, icon := pick("plain", luCopy); a.msgMenuItem(c, p, "copy-plain", icon, i18n.T("chat.messageMenu.copyAsPlainText", "Copy as Plain Text"), col, hover, true, nil).Clicked() {
				c.WriteClipboard(markdownToPlain(messageMarkdown(m)))
				flashThen("plain")
			}
			if a.msgMenuItem(c, p, "mention", luAtSign, i18n.T("references.actions.referenceMessage", "Mention this message"), fg, hover, true, nil).Clicked() {
				a.mentionMessage(m)
				close()
			}
			a.a1MsgRefsItem(c, p, ts, m, fg, hover, close)  // a1_main.go
			a.botIMRegenItem(c, p, ts, m, fg, hover, close) // bots_im_actions.go: a bot's DM
			branchLabel, branchFg, branchIcon := i18n.T("chat.messageMenu.createBranch", "Create Branch"), fg, luGitBranch
			switch {
			case flash == "branch":
				branchLabel, branchFg, branchIcon = i18n.T("chat.messageMenu.branchCreated", "Branch Created"), green, luCheck
			case a.msgBranching:
				branchLabel = i18n.T("chat.messageMenu.creatingBranch", "Creating Branch…")
			}
			br := a.msgMenuItem(c, p, "branch", branchIcon, branchLabel, branchFg, hover, true, nil)
			if a.msgBranching {
				br.Opacity(.7)
			}
			if br.Clicked() && !a.msgBranching {
				a.branchFrom(ts.id, m.ID)
			}
			a.msgMenuTraceRollback(c, p, ts, m, fg, hover, close) // messages_trace.go
			ui.Box(c).Height(1).Margin(3.25, 0).Background(p.Border)
			// Not in a bot room: there several replies to one message are
			// several bots' answers.
			if m.Role() == "assistant" && !a.generating[ts.id] && a.botRoomFor(ts.id) == nil {
				if a.msgMenuItem(c, p, "dedupe-replies", luLayers, i18n.T("chat.dedupeReplies.menu", "Remove duplicate replies"), fg, hover, true, nil).Clicked() {
					a.dedupeReplies(ts.id, m.ID)
					close()
				}
			}
			if a.msgMenuItem(c, p, "delete", luTrash2, i18n.T("chat.messageMenu.deleteMessage", "Delete Message"), p.Destructive, p.Destructive.Alpha(.1), false, nil).Clicked() {
				if a.generating[ts.id] && a.w4InLiveTurn(ts, m.ID) { // w4_text.go: only the running turn
					a.stop(ts.id)
				}
				a.deleteMessage(ts.id, m.ID)
				close()
			}
		})
		// A mousedown outside closes it, the "more" button included.
		if panel.PressedOutside() {
			close()
		}
	})
}

// branchFrom is onBranchRequest: copy the thread up to the message, show
// "Branch Created" for 800ms, then open the branch.
func (a *App) branchFrom(threadID, messageID string) {
	a.msgBranching = true
	c := a.client
	go func() {
		tw, err := c.BranchThread(a.ctx, threadID, messageID)
		a.update(func() {
			a.msgBranching = false
			if err != nil {
				a.pushToast(toastError, i18n.T("chat.branchFailed", "Couldn't create the branch"), err.Error())
				return
			}
			a.msgFlash, a.msgFlashUntil = "branch", time.Now().Add(msgFlash)
			a.fetchThreads()
			a.navigate(tw.ID)
		})
	}()
}

var refLabelSpace = lazyre.New(`\s+`)

// mentionMessage is handleReferenceMessage: an @[label](alma://thread/…/
// message/…) reference to the message, labelled with its first line, put
// in the composer.
func (a *App) mentionMessage(m *api.Message) {
	first := ""
	for _, line := range strings.Split(w4RefLabelSource(m), "\n") { // w4_text.go
		if line = strings.TrimSpace(line); line != "" {
			first = line
			break
		}
	}
	if first == "" {
		first = m.Role() + " message"
	}
	if r := []rune(first); len(r) > 40 {
		first = string(r[:40])
	}
	label := strings.NewReplacer("[", " ", "]", " ", "(", " ", ")", " ", "\r", " ", "\n", " ", "\t", " ").Replace(first)
	label = strings.TrimSpace(refLabelSpace.ReplaceAllString(label, " "))
	if label == "" {
		label = "untitled"
	}
	slot := m.Metadata.SlotID
	if m.SlotID != nil && *m.SlotID != "" {
		slot = *m.SlotID
	}
	if slot == "" {
		slot = m.ID
	}
	esc := func(s string) string {
		s = url.PathEscape(s)
		return strings.NewReplacer("(", "%28", ")", "%29", "!", "%21", "'", "%27", "*", "%2A").Replace(s)
	}
	a.cmpRefInsertExternal(m.ThreadID, label, "alma://thread/"+esc(m.ThreadID)+"/message/"+esc(slot), true)
}

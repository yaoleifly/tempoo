package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The second lines under a thread row: the split partners
// (ThreadSplitPartnerLine) and the pending approvals and questions; and
// the split rows' ungroup button (ThreadRowEndButton). The split panes
// and the pending requests live elsewhere: the sidebar reads them through
// these hooks, which stay nil (no line, no button) until they are wired.
var (
	// sbSplitPartners is (*App).cvSplitPartners: the titles of the other
	// threads in the thread's split, " · "-joined, and whether it sits in
	// a column (Rows2) rather than a row (Columns2).
	sbSplitPartners func(a *App, threadID string) (title string, column, ok bool)
	// sbSplitUngroupLabel is (*App).cvSplitUngroupLabel: "Ungroup split",
	// or "Leave split group" past two panes; ok when the thread is in one.
	sbSplitUngroupLabel func(a *App, threadID string) (string, bool)
	// sbSplitClose is (*App).cvSplitClose: take the thread out of its split.
	sbSplitClose func(a *App, threadID string)
	// sbWaitingCounts is how many tool approvals and ask-user questions
	// wait on the thread (pendingToolApprovalsByThread and
	// pendingUserQuestionsByThread).
	sbWaitingCounts func(a *App, threadID string) (approvals, questions int)

	// The chat chrome's own drawings, used in place of the sidebar's when
	// wired: (*App).cvSplitPartnerLine, (*App).cvSplitUngroupButton and
	// (*App).cvUpdateBadgeButton.
	sbSplitPartnerLine   func(a *App, c *ui.Context, p *theme.Palette, threadID string)
	sbSplitUngroupButton func(a *App, c *ui.Context, p *theme.Palette, threadID string, rowHovered bool, iconSize float32) bool
	sbUpdateBadgeButton  func(a *App, c *ui.Context, p *theme.Palette)
)

var (
	sbIColumns2L = lucideStroke(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M12 3v18"/>`, "1.75")
	sbIRows2L    = lucideStroke(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 12h18"/>`, "1.75")
	sbIUngroupL  = lucideStroke(`<rect width="8" height="6" x="5" y="4" rx="1"/><rect width="8" height="6" x="11" y="14" rx="1"/>`, "1.75")
)

// sbExtra is what a row shows under its title.
type sbExtra struct {
	partner              string
	column               bool
	approvals, questions int
}

func (x sbExtra) any() bool { return x.partner != "" || x.approvals > 0 || x.questions > 0 }

func (a *App) sbExtraOf(id string) sbExtra {
	var x sbExtra
	if sbSplitPartners != nil {
		if title, column, ok := sbSplitPartners(a, id); ok && title != "" {
			x.partner, x.column = title, column
		}
	}
	if sbWaitingCounts != nil {
		x.approvals, x.questions = sbWaitingCounts(a, id)
	}
	return x
}

// simpleRowH is the chat list row's height with these lines: py 5.2, the
// 16.25 title, the partner line (mt-px) and the waiting lines (mt-0.5),
// each 14.29 tall.
func (x sbExtra) simpleRowH() float32 {
	const line = 10 * 1.4286
	_, _, py, _ := p1DenRow() // p1: ui.density
	h := py*2 + 16.25
	if x.partner != "" {
		h += 1 + line
	}
	if x.approvals > 0 {
		h += 1.625 + line
	}
	if x.questions > 0 {
		h += 1.625 + line
	}
	return h
}

// projRowH is the project row's height: the 1px border and py 5.2, the
// title, the sub line, partner and waiting lines (mt-px each), at least
// the 43.9 minimum.
func (x sbExtra) projRowH(sub bool) float32 {
	const line = 1 + 10*1.4286
	if w3On() { // the retro trees keep the two-line row
		h := float32(2*(1+5.2) + 16.25)
		if sub {
			h += line
		}
		if x.partner != "" {
			h += line
		}
		if x.approvals > 0 {
			h += line
		}
		if x.questions > 0 {
			h += line
		}
		return max(h, 43.9)
	}
	// Magpie's .nav-sub: one line, the time at its end.
	h := float32(mgNavSubH)
	if x.partner != "" {
		h += line
	}
	if x.approvals > 0 {
		h += line
	}
	if x.questions > 0 {
		h += line
	}
	return h
}

// sbPartnerLine is ThreadSplitPartnerLine: mt-px, text-[10px]
// muted-foreground/60, the Columns2/Rows2 icon (size-4 = 13 inside the
// row's Button, its own 10 outside one) and the partners, with the
// "Opens in a split with" tooltip.
func (a *App) sbPartnerLine(c *ui.Context, p *theme.Palette, id string, x sbExtra, iconSize float32) {
	if x.partner == "" {
		return
	}
	if sbSplitPartnerLine != nil && iconSize == 10 { // inside a row Button, size-4 wins (sx)
		sbSplitPartnerLine(a, c, p, id)
		return
	}
	icon := sbIColumns2L
	if x.column {
		icon = sbIRows2L
	}
	fg := p.MutedForeground.Alpha(0.6)
	ui.Row(c.Key("sbPartner")).Margin(1, 0, 0, 0).Gap(3.25).AlignItems(ui.Center).MinWidth(0).
		Tooltip(i18n.T("chat.splitPane.pairedWith", "Opens in a split with “{{title}}”", "title", x.partner)).Children(func() {
		ui.Icon(c, icon).Size(iconSize, iconSize).Shrink(0).TextColor(fg)
		ui.Text(c, x.partner).Grow(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
			FontSize(10).LineHeight(1.4286).TextColor(fg)
	})
}

// sbWaitingLines are the "Permission request pending" and "Waiting for
// your answer" lines: text-[10px] text-primary/70 (dark /75), mt above
// them (mt-0.5 in the chat list, mt-px in the project list, with
// tracking-[0.01em] = track on its thread rows).
func sbWaitingLines(c *ui.Context, p *theme.Palette, x sbExtra, mt, track float32) {
	col := p.Primary.Alpha(0.7)
	if p.Dark {
		col = p.Primary.Alpha(0.75)
	}
	line := func(key, s string) {
		ui.Text(c.Key(key), s).Margin(mt, 0, 0, 0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
			FontSize(10).LineHeight(1.4286).LetterSpacing(track).TextColor(col)
	}
	if x.approvals > 0 {
		s := i18n.T("sidebar.permissionPending", "Permission request pending")
		if x.approvals > 1 {
			s = i18n.T("sidebar.permissionsPending", "{{count}} permission requests pending", "count", x.approvals)
		}
		line("sbWaitA", s)
	}
	if x.questions > 0 {
		line("sbWaitQ", i18n.T("askUserQuestion.sidebarWaiting", "Waiting for your answer"))
	}
}

// sbUngroupButton is ThreadRowEndButton's split branch, absolute at
// right-1.5 and centred: iconSize+8 tall, px-1, rounded-md,
// muted-foreground/40 → foreground/75 on hover, opacity 0 until the row
// is hovered (200ms). ok is false for a thread in no split (the row shows
// its delete button); clicked reports a click.
func (a *App) sbUngroupButton(c *ui.Context, p *theme.Palette, id string, rowHovered bool, iconSize float32) (ok, clicked bool) {
	if sbSplitUngroupLabel == nil {
		return false, false
	}
	label, ok := sbSplitUngroupLabel(a, id)
	if !ok {
		return false, false
	}
	if sbSplitUngroupButton != nil {
		ui.Row(c).Absolute().Right(4.875).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
			sbSplitUngroupButton(a, c, p, id, rowHovered, iconSize)
		})
		// A click takes the thread out of its split there and then.
		return true, !a.sbInSplit(id)
	}
	ui.Row(c).Absolute().Right(4.875).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("sbUngroup")).Height(iconSize + 8).PaddingX(3.25).Radius(radiusMd).
			Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
		fg := p.MutedForeground.Alpha(0.4)
		if b.Hovered() {
			fg = p.Foreground.Alpha(0.75)
		}
		o := float32(0)
		if rowHovered {
			o = 1
		}
		b.Transition(colorFade(rowDuration))
		fg = fadeColor(b, fgKey{}, fg, rowDuration)
		b.Opacity(fadeValue(b, sbHoverKey{}, o, rowDuration))
		b.Children(func() {
			ui.Icon(c, sbIUngroupL).Size(iconSize, iconSize).TextColor(fg)
		})
		if b.Clicked() {
			clicked = true
			if sbSplitClose != nil {
				sbSplitClose(a, id)
			}
		}
	})
	return true, clicked
}

// sbInSplit reports whether the thread opens in a split.
func (a *App) sbInSplit(id string) bool {
	if sbSplitUngroupLabel == nil {
		return false
	}
	_, ok := sbSplitUngroupLabel(a, id)
	return ok
}

// sbTimeDetails is the project row's time tooltip: Created, First
// conversation (active-path coverage), Last conversation and Last
// activity, each as Date.toLocaleString in the app's language.
func sbTimeDetails(t *api.Thread, ch *sbChronology) string {
	var b strings.Builder
	add := func(key, en, at string) {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(i18n.T(key, en))
		b.WriteString(": ")
		b.WriteString(sbLocaleString(sbParseTime(at)))
	}
	add("conversationTime.created", "Created", t.CreatedAt)
	if ch.Chronology.Coverage == "active-path" && ch.Chronology.FirstUserMessageAt != "" {
		add("conversationTime.firstConversation", "First conversation", ch.Chronology.FirstUserMessageAt)
	}
	if ch.Chronology.LastUserMessageAt != "" {
		add("conversationTime.lastConversation", "Last conversation", ch.Chronology.LastUserMessageAt)
	}
	add("conversationTime.lastActivity", "Last activity", t.UpdatedAt)
	return b.String()
}

// sbLocaleString is Date.toLocaleString: en-US "11/2/2026, 3:04:05 PM";
// zh-CN and ja "2026/11/2 15:04:05". A missing time is "Invalid Date".
func sbLocaleString(t time.Time) string {
	if t.IsZero() {
		return "Invalid Date"
	}
	t = t.Local()
	switch lang := i18n.Language(); {
	case strings.HasPrefix(lang, "zh"), strings.HasPrefix(lang, "ja"):
		return t.Format("2006/1/2 15:04:05")
	case strings.HasPrefix(lang, "ko"):
		return czDateTime(t)
	}
	return t.Format("1/2/2006, 3:04:05 PM")
}

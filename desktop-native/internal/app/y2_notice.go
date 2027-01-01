package app

// PersonalNoticeActions.tsx (origin 6e14bf08): the approval notice says in
// one line what is held; the whole call (metadata.personal.action) opens
// from a folded "Details" above the buttons or the decided status.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type y2NoticeOpen struct{ open bool }

type (
	y2NoticeOpenKey struct{}
	y2NoticeChevKey struct{}
)

// y2NoticePreMaxH is max-h-60 (15rem at the 13px rem).
const y2NoticePreMaxH = 15 * 13

// y2NoticeDetails renders the Details toggle and, open, the held call.
func (a *App) y2NoticeDetails(c *ui.Context, p *theme.Palette, approvalID, action string) {
	if action == "" {
		return
	}
	col := ui.Column(c.Key("y2-notice-details-"+approvalID)).AlignItems(ui.Start)
	st := ui.Local(col, y2NoticeOpenKey{}, func() y2NoticeOpen { return y2NoticeOpen{} })
	col.Children(func() {
		label := i18n.T("personal.notice.details", "Details")
		b := ui.ButtonBase(c.Key("y2-notice-toggle")).Gap(3.25).AlignItems(ui.Center).Label(label)
		if b.Clicked() {
			st.open = !st.open
		}
		// aria-expanded: mygo surfaces the expanded state on disclosures.
		b.Role(ui.RoleDisclosure).Expanded(st.open)

		fg := p.MutedForeground // hover:text-foreground, no transition
		if b.Hovered() {
			fg = p.Foreground
		}
		b.Children(func() {
			ch := ui.Icon(c, msgIcChevronRight).Size(9.75, 9.75).TextColor(fg).Shrink(0)
			// transition-transform (150ms) to rotate-90
			if r := ch.AnimateWith(y2NoticeChevKey{}, 90*boolf(st.open), 150*time.Millisecond, twDefault); r != 0 {
				ch.TransformOrigin(0.5, 0.5).Rotate(r)
			}
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
		if !st.open {
			return
		}
		// pre: mt-1.5 max-h-60 overflow-auto rounded-md bg-muted px-3 py-2
		// font-mono text-xs break-all whitespace-pre-wrap
		ui.Scroll(c.Key("y2-notice-action")).FillWidth().MaxHeight(y2NoticePreMaxH).Margin(4.875, 0, 0, 0).
			Radius(radiusMd).Background(p.Muted).Children(func() {
			ui.Text(c, action).Selectable().Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).
				TextColor(p.Foreground).Padding(6.5, 9.75)
		})
	})
}

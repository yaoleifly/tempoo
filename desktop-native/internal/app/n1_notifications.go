package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// 4dfa54ed + bd88d114: the denser notification toast. The title, where it
// is from and a status dot share one row, then up to five lines (three
// with actions); a 26px (size-8) icon; Alma's own card colour at 96%
// instead of a translucent tint; the CTA is a hover hint in the status's
// place.

// n1NtStatus is AlmaNotificationStatus: what happened, as a small dot and
// word at the right of the title row.
type n1NtStatus struct {
	Label string
	Tone  string // "attention" (waiting on the user), "done" (finished), "" (currentColor)
}

const (
	n1NtIconSize   = 26 // size-8
	n1NtIconInset  = n1NtIconSize * 50 / 512
	n1NtIconShape  = n1NtIconSize * 412 / 512
	n1NtIconRadius = n1NtIconShape * 0.225
	n1NtRowLH      = 13 // leading-4
)

type n1NtStatusKey struct{}
type n1NtCtaKey struct{}

// n1NtIcon is NotificationIcon at size-8, mt-px, with the squircle's
// drop shadow.
func n1NtIcon(c *ui.Context) {
	ui.Box(c).Size(n1NtIconSize, n1NtIconSize).Shrink(0).Margin(1, 0, 0, 0).Children(func() {
		ui.Box(c).Absolute().Left(n1NtIconInset).Top(n1NtIconInset).Size(n1NtIconShape, n1NtIconShape).
			Radius(n1NtIconRadius).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.18)).PassThrough()
		ui.Image(c, theme.AlmaIcon()).Size(n1NtIconSize, n1NtIconSize).Absolute().Left(0).Top(0)
	})
}

// n1NtCard is NotificationCard (replaces qwNtCard).
func (a *App) n1NtCard(c *ui.Context, p *theme.Palette, it *qwNtItem, m *qwNtManager) {
	_ = m
	if a.qq2006NotificationCard(c, p, it) {
		return
	}
	card := ui.Column(c.Key("card")).Width(qwNtCardW).Radius(qwNtCardRadius).Background(p.Card.Alpha(0.96))
	qwNtShadows(card, p.Dark)
	hasActions := len(it.n.Actions) > 0
	card.Children(func() {
		// px-3 py-[9px], gap-1.5
		inner := ui.Column(c).Width(qwNtCardW).Padding(9, 9.75).Gap(4.875).Radius(qwNtCardRadius).Clip()
		inner.Children(func() {
			body := ui.Row(c.Key("body")).AlignItems(ui.Start).Gap(8.125).Cursor(ui.CursorGrab)
			if body.Clicked() && !it.exiting && it.dragRaw == 0 {
				if it.n.OnClick != nil {
					it.n.OnClick()
				}
				a.qwNtDismiss(it, 0)
			}
			a.qwNtDragFrom(body, it) // the body takes its presses, so it drags the frame too
			body.Children(func() {
				n1NtIcon(c)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).MinWidth(0).AlignItems(ui.Baseline).Gap(4.875).Children(func() {
						ui.Text(c, it.n.Title).FontSize(13).FontWeight(600).LineHeight(n1NtRowLH / 13).
							LetterSpacing(-0.025 * 13).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).TextAlign(ui.Start)
						if it.n.Subtitle != "" {
							ui.Text(c, it.n.Subtitle).FontSize(11).LetterSpacing(-0.065).LineHeight(n1NtRowLH / 11.0).TextColor(p.Foreground.Alpha(0.5)).
								MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start)
						} else {
							ui.Box(c).Grow(1) // the status's ml-auto
						}
						n1NtStatusView(c, p, it.n.Status, it.n.CTA, it.hovered)
					})
					if it.n.Message != "" {
						lines := 5
						if hasActions {
							lines = 3
						}
						// m2: the card's -0.005em letter-spacing, inherited as px
						ui.Text(c, it.n.Message).FontSize(11.5).LineHeight(15 / 11.5).LetterSpacing(-0.065).
							TextColor(p.Foreground.Alpha(0.82)).MaxLines(lines).Ellipsis("…").EllipsisWords().TextAlign(ui.Start) // p3: line-clamp cuts at a word
					}
				})
			})
			if hasActions {
				ui.Row(c).Justify(ui.End).Gap(4.875).Padding(0, 0, 0, 42).Children(func() {
					for _, act := range it.n.Actions {
						a.qwNtActionButton(c.Key(act.ID), p, it, act)
					}
				})
			}
		})
		// ProgressBar: a 2px stripe draining along the bottom edge.
		if it.life > 0 {
			frac := float32(it.left) / float32(it.life)
			a2 := float32(0.55)
			if p.Dark {
				a2 = 0.45
			}
			// m2: clipped by the whole card's rounded shape, as the reference
			// (a 2px box cannot carry the 18px corners).
			ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(qwNtCardW).
				Radius(qwNtCardRadius).Clip().PassThrough().Children(func() {
				ui.Box(c).Absolute().Left(0).Bottom(0).Height(2).Width(qwNtCardW * frac).Background(p.Primary.Alpha(a2))
			})
		}
	})
}

// n1NtStatusView is NotificationStatus: ml-auto, the status (opacity 60)
// and the CTA (opacity 70 while hovered) stacked in one grid cell.
func n1NtStatusView(c *ui.Context, p *theme.Palette, st *n1NtStatus, cta string, hovered bool) {
	if st == nil && cta == "" {
		return
	}
	showCta := hovered && cta != ""
	cell := ui.Box(c.Key("n1-nt-status")).Shrink(0)
	if st != nil && cta != "" {
		// The grid cell is as wide as its wider child: keep the overlaid CTA whole.
		cw, _ := c.MeasureText(0, ui.Span{Text: cta, Size: 11, Weight: 500})
		cell.MinWidth(cw + 1)
	}
	cell.Children(func() {
		if st != nil {
			op := float32(0.6)
			if showCta {
				op = 0
			}
			op = fadeValue(cell, n1NtStatusKey{}, op, hoverDuration)
			dot := p.Foreground
			switch st.Tone {
			case "done":
				dot = ui.Hex("#7ca182")
			case "attention":
				dot = ui.Hex("#c6a986")
			}
			ui.Row(c).AlignItems(ui.Center).Gap(3.25).Opacity(op).Children(func() {
				ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(dot)
				ui.Text(c, st.Label).FontSize(11).LetterSpacing(-0.065).FontWeight(500).LineHeight(n1NtRowLH / 11.0).TextColor(p.Foreground).MaxLines(1)
			})
		}
		if cta != "" {
			op := float32(0)
			if showCta {
				op = 0.7
			}
			op = fadeValue(cell, n1NtCtaKey{}, op, hoverDuration)
			t := ui.Text(c, cta).FontSize(11).LetterSpacing(-0.065).FontWeight(500).LineHeight(n1NtRowLH / 11.0).TextColor(p.Foreground).MaxLines(1).Opacity(op)
			if st != nil {
				t.Absolute().Right(0).Top(0) // col-start-1 row-start-1 over the status
			}
		}
	})
}

package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	msgMemW     = 292 * .8125 // w-[292px]
	msgMemMaxH  = 320 * .8125 // max-h-[320px]
	msgMemGap   = 12 * .8125
	msgMemIn    = 160 * time.Millisecond
	msgMemOut   = 150 * time.Millisecond
	msgMemDelay = 80 * time.Millisecond
)

// msgMemEase is the popover's cubic-bezier(0.22, 1, 0.36, 1).
var msgMemEase = ui.CubicBezier(.22, 1, .36, 1)

type msgMemKey struct{}

func msgHasMemories(m *api.Message) bool {
	return metaList(m, "usedMemories") > 0 || metaList(m, "createdMemories") > 0 || metaList(m, "deletedMemories") > 0
}

// msgMemoryButtonBuild is the ghost size="icon" Brain button, muted,
// hover:bg-muted hover:text-foreground, with no tooltip: its popover is
// the hover's answer.
func (a *App) msgMemoryButtonBuild(c *ui.Context, p *theme.Palette, m *api.Message, g ghostIcon) {
	st := a.msgChrome()
	label := i18n.T("chat.messageMenu.memory", "Memory")
	b := ui.ButtonBase(c.Key("msg-memory")).Size(g.w, g.w).Radius(g.radius).Label(label).Justify(ui.Center).AlignItems(ui.Center)
	open := st.memMsg == m.ID
	hot := b.Hovered() || b.FocusVisible() || open
	fg := g.fg
	if hot {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, msgIcBrain).Size(g.icon, g.icon).TextColor(fg) })
	now := c.Now()
	if b.Hovered() || b.FocusVisible() {
		if st.memMsg != m.ID {
			st.memH = 0
		}
		st.memMsg, st.memHideAt = m.ID, time.Time{}
		open = true
	}
	pres := st.memPres[m.ID]
	if pres == nil {
		pres = &msgChromePres{}
		st.memPres[m.ID] = pres
	}
	if !pres.shown(open) {
		delete(st.memPres, m.ID)
		return
	}
	panelHovered := a.msgMemoryPopover(c, p, m, b.Bounds(), open, pres)
	if !open {
		return
	}
	if b.Hovered() || b.FocusVisible() || panelHovered {
		st.memHideAt = time.Time{}
		return
	}
	// scheduleHideMemoryDetail: 80ms, then the closing animation.
	if st.memHideAt.IsZero() {
		st.memHideAt = now.Add(msgMemDelay)
	}
	if left := st.memHideAt.Sub(now); left > 0 {
		c.After(left)
		return
	}
	st.memMsg, st.memHideAt = "", time.Time{}
	c.Invalidate()
}

// msgMemoryPopover is the memory popover beside the button: the used,
// created and deleted memories, each a section, fading and growing from
// 98% in over 160ms and out over 150ms. It reports whether it is hovered.
func (a *App) msgMemoryPopover(c *ui.Context, p *theme.Palette, m *api.Message, r ui.Rect, open bool, pres *msgChromePres) bool {
	st := a.msgChrome()
	ww, wh := c.Size()
	w := min(float32(msgMemW), ww-2*msgMemGap)
	canRight := r.X+r.W+msgMemGap+w <= ww-msgMemGap
	canLeft := r.X-msgMemGap-w >= msgMemGap
	right := m.Role() != "user"
	switch {
	case right && !canRight && canLeft:
		right = false
	case !right && !canLeft && canRight:
		right = true
	}
	if !canRight && !canLeft {
		right = true
	}
	left := r.X - msgMemGap - w
	if right {
		left = r.X + r.W + msgMemGap
	}
	left = min(max(left, msgMemGap), max(msgMemGap, ww-w-msgMemGap))
	mid := min(max(r.Y+r.H/2, msgMemGap), wh-msgMemGap)
	h := st.memH
	used, created, deleted := msgMemories(m, "usedMemories"), msgMemories(m, "createdMemories"), msgMemories(m, "deletedMemories")
	hovered := false
	ui.Overlay(c, func() {
		panel := popShadow(ui.Column(c.Key("msg-memory-pop-"+m.ID)).Absolute().Left(left).Top(mid-h/2).Width(w).MaxHeight(msgMemMaxH).
			Radius(radiusXl).Border(1, p.Border.Alpha(.8)).Background(p.Popover).Clip(), p)
		if b := panel.LayoutBounds(); b.H > 0 {
			st.memH = b.H
		} else {
			c.Invalidate()
		}
		if pres.entering {
			panel.Jump(msgMemKey{}, 0)
		}
		target, d := float32(0), msgMemOut
		if open {
			target, d = 1, msgMemIn
		}
		v := panel.AnimateWith(msgMemKey{}, target, d, msgMemEase)
		if !open && (panel.Settled(msgMemKey{}) || v <= .001) {
			pres.leaving = false
		}
		sc := .98 + .02*v
		panel.TransformOrigin(0, .5).Opacity(v).Scale(sc, sc)
		if h == 0 {
			panel.Opacity(0)
		}
		if !open {
			panel.PassThrough()
		}
		hovered = panel.Hovered()
		panel.Children(func() {
			ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(func() {
				first := true
				emerald, red := ui.Hex("#648c79"), ui.Hex("#a16e67")
				if p.Dark {
					emerald, red = ui.Hex("#8fbca5"), ui.Hex("#c2918e")
				}
				section := func(icon *ui.SVG, title string, fg ui.Color, items []msgMemoryItem, dot ui.Color, struck bool) {
					if len(items) == 0 {
						return
					}
					sec := ui.Column(c).Padding(9.75, 11.375)
					if !first {
						sec.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.7))
					}
					first = false
					sec.Children(func() {
						ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icon).Size(11, 11).Shrink(0).TextColor(fg)
							mgLabelText(c, p, title).TextColor(fg).Role(ui.RoleHeading).Level(3)
						})
						ui.Column(c).Margin(6.5, 0, 0, 0).Gap(6.5).Children(func() {
							for _, it := range items {
								ui.Box(c).PaddingStart(8.125).Children(func() {
									ui.Box(c).Absolute().Left(0).Top(.45*13).Size(2.4375, 2.4375).Radius(2).Background(dot)
									if struck {
										ui.RichText(c, ui.Span{Text: it.Content, Color: p.MutedForeground, Strikethrough: true,
											DecorationColor: ui.Hex("#b17d78").Alpha(.3)}).FontSize(textXs).LineHeight(1.5)
									} else {
										ui.Text(c, it.Content).FontSize(textXs).LineHeight(1.5).TextColor(p.Foreground.Alpha(.75))
									}
								})
							}
						})
					})
				}
				section(msgIcBrain, i18n.T("chat.messageMenu.usedMemories", "Used Memories"), p.MutedForeground, used, p.MutedForeground.Alpha(.4), false)
				section(msgIcWand2, i18n.T("chat.messageMenu.createdMemories", "Created Memories"), emerald, created, ui.Hex("#7ba791").Alpha(.5), false)
				section(luTrash2, i18n.T("chat.messageMenu.deletedMemories", "Deleted Memories"), red, deleted, ui.Hex("#b17d78").Alpha(.5), true)
			})
		})
	})
	return hovered
}

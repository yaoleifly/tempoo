package app

import (
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PromptAppsManager.tsx: the list of prompt apps with drag reorder,
// History / Edit / Delete on hover and the enabled Switch.

const qwPaMgrW = 468 // max-w-xl (36rem)

type qwPaRowFadeKey struct{}

func qwPaIcon(icon *string) string {
	if icon != nil && *icon != "" {
		return *icon
	}
	return "📝"
}

func qwPaStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *App) qwPaManager(c *ui.Context, p *theme.Palette, s *qwPaState) {
	T := i18n.T
	close := func() { s.mgrOpen = false }
	qwPaDialog(c, p, "qw-pa-manager", &s.mgrPres, s.mgrOpen, qwPaMgrW, 0.8, close, func() {
		fg := ui.Hex("#364153")
		if p.Dark {
			fg = ui.Hex("#e5e7eb")
		}
		// DialogHeader px-5 pt-5 pb-3; DialogTitle flex justify-between.
		ui.Row(c).Padding(16.25, 16.25, 9.75, 16.25).AlignItems(ui.Center).Justify(ui.SpaceBetween).Shrink(0).Children(func() {
			ui.Text(c, T("promptApps.title", "Prompt Apps")).FontSize(13).FontWeight(500).LineHeight(1).LetterSpacing(-0.325).TextColor(fg)
			b := g5Button(c.Key("new"), p, g5Btn{v: g5Primary, sm: true, icon: qwPaPlus, iconSize: 16}, T("promptApps.create", "New App"))
			b.Gap(3.25)
			if b.Clicked() {
				s.mgrOpen = false
				a.qwPaOpenEditor(nil)
			}
		})
		ui.Scroll(c.Key("body")).Shrink(1).MinHeight(0).Padding(0, 16.25, 16.25, 16.25).Children(func() {
			switch {
			case !s.loaded:
				ui.Row(c).Padding(26, 0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Text(c, T("common.loading", "Loading…")).FontSize(13).LineHeight(1.5).TextColor(p.MutedForeground)
				})
			case len(s.apps) == 0:
				ui.Column(c).Padding(39, 0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, T("promptApps.empty", "No prompt apps yet")).FontSize(14.625).LineHeight(1.556).TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
					ui.Text(c, T("promptApps.emptyHint", "Create a prompt app to get started")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
			default:
				a.qwPaRows(c, p, s)
			}
		})
	})
}

func (a *App) qwPaRows(c *ui.Context, p *theme.Palette, s *qwPaState) {
	T := i18n.T
	pressedAny := false
	moveFrom, moveTo := -1, -1 // applied after the rows are built
	ui.Column(c).Children(func() {
		for i := range s.apps {
			app := s.apps[i]
			idx := i
			if i > 0 {
				ui.Box(c.Key("div-" + app.ID)).Height(1).Background(p.Border.Alpha(0.5)).Shrink(0)
			}
			row := ui.Row(c.Key(app.ID)).Gap(9.75).Padding(9.75, 0).AlignItems(ui.Center).Radius(radiusMd).Label(app.Name)
			dragged := s.dragID == app.ID
			if row.Hovered() || dragged {
				row.Background(rowHover(p))
			}
			if dragged {
				row.Opacity(0.5)
			}
			row.Transition(colorFade(hoverDuration))
			// draggable: the whole row; a move past 3px starts the drag.
			if dx, dy, ok := row.Dragged(); ok {
				pressedAny = pressedAny || dragged || s.dragID == ""
				if s.dragID == "" && !s.dragSeen {
					s.dragSeen = true
					s.dragStart, s.dragDY = idx, 0
					s.dragGhost.begin(row)
				}
				if s.dragSeen && (s.dragID == "" || dragged) {
					s.dragDY += dy
					s.dragGhost.dx += dx
					if s.dragID == "" && math.Abs(float64(s.dragDY)) > 3 {
						s.dragID = app.ID
						s.dragOrig = qwPaIDs(s.apps)
					}
					if s.dragID == app.ID {
						pressedAny = true
						h := row.Bounds().H + 1
						if h > 1 {
							to := s.dragStart + int(math.Round(float64(s.dragDY/h)))
							to = max(0, min(len(s.apps)-1, to))
							if to != idx {
								moveFrom, moveTo = idx, to
							}
						}
					}
				}
			}
			hovered := row.Hovered() && s.dragID == ""
			row.Children(func() {
				gfg := p.MutedForeground.Alpha(0.4)
				grip := ui.Box(c.Key("grip")).Cursor(ui.CursorGrab).Shrink(0)
				if grip.Hovered() || dragged {
					gfg = p.MutedForeground
				}
				gfg = fadeColor(grip, fgKey{}, gfg, hoverDuration)
				grip.Children(func() { ui.Icon(c, qwPaGripVertical).Size(16, 16).TextColor(gfg) })
				ui.Box(c).Size(22.75, 22.75).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					polTwemoji(c, qwPaIcon(app.Icon), 16.25) // Twemoji (pol_twemoji.go)
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, app.Name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
					if d := qwPaStr(app.Description); d != "" {
						ui.Text(c, d).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
					}
				})
				acts := ui.Row(c.Key("acts")).Gap(1.625).AlignItems(ui.Center).Shrink(0)
				op := float32(0)
				if hovered {
					op = 1
				}
				op = fadeValue(acts, qwPaRowFadeKey{}, op, hoverDuration)
				acts.Opacity(op)
				acts.Children(func() {
					if qwPaGhost(c.Key("hist"), p, qwPaHistory, 14, 22.75, T("promptApps.history.title", "History"), p.Foreground, false).Clicked() {
						a.qwPaOpenHistory(app)
					}
					if qwPaGhost(c.Key("edit"), p, qwPaPencil, 14, 22.75, T("common.edit", "Edit"), p.Foreground, false).Clicked() {
						s.mgrOpen = false
						cp := app
						a.qwPaOpenEditor(&cp)
					}
					if qwPaGhost(c.Key("del"), p, qwPaTrash2, 14, 22.75, T("common.delete", "Delete"), p.Destructive, false).Clicked() {
						a.qwPaDelete(app)
					}
				})
				if sSwitch(c.Key("sw"), p, app.Name, app.Enabled) {
					a.qwPaToggle(app.ID, !app.Enabled)
				}
			})
		}
	})
	if moveFrom >= 0 {
		s.apps = qwPaMove(s.apps, moveFrom, moveTo)
	}
	if !pressedAny && (s.dragSeen || s.dragID != "") {
		// The press ended: onDrop / onDragEnd.
		if s.dragID != "" {
			ids := qwPaIDs(s.apps)
			changed := len(ids) != len(s.dragOrig)
			for i := range ids {
				if !changed && ids[i] != s.dragOrig[i] {
					changed = true
				}
			}
			if changed {
				a.qwPaReorder(ids)
			}
		}
		s.dragID, s.dragSeen, s.dragOrig, s.dragDY = "", false, nil, 0
		s.dragGhost = szPaGhost{}
	}
	a.szPaDragGhost(c, p, s)
}

func qwPaIDs(apps []api.QwPaApp) []string {
	out := make([]string, len(apps))
	for i, x := range apps {
		out[i] = x.ID
	}
	return out
}

func qwPaMove(apps []api.QwPaApp, from, to int) []api.QwPaApp {
	out := append([]api.QwPaApp(nil), apps...)
	it := out[from]
	out = append(out[:from], out[from+1:]...)
	out = append(out[:to], append([]api.QwPaApp{it}, out[to:]...)...)
	return out
}

func (a *App) qwPaReorder(ids []string) {
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		err := cl.QwPaReorder(a.ctx, ids)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
			}
			a.qwPaRefresh()
		})
	}()
}

func (a *App) qwPaToggle(id string, on bool) {
	s := a.qwPa()
	for i := range s.apps {
		if s.apps[i].ID == id {
			s.apps[i].Enabled = on // optimistic, as the SWR mutate
		}
	}
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		_, err := cl.QwPaUpdate(a.ctx, id, map[string]any{"enabled": on})
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
			}
			a.qwPaRefresh()
		})
	}()
}

func (a *App) qwPaDelete(app api.QwPaApp) {
	msg := i18n.T("promptApps.deleteConfirm", "Are you sure you want to delete \"{{name}}\"?", "name", app.Name)
	qwPaConfirm(a, a.win, msg, func() {
		cl := a.client
		if cl == nil {
			return
		}
		go func() {
			err := cl.QwPaDelete(a.ctx, app.ID)
			a.update(func() {
				if err != nil {
					a.showError(err.Error())
				}
				a.qwPaRefresh()
			})
		}()
	})
}

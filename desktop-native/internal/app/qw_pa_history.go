package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ExecutionHistory.tsx: one prompt app's past runs.

type qwPaHist struct {
	appID, name, icon string
	execs             []api.QwPaExecution
	loaded            bool
	loading           bool
	open              map[string]bool // <details> expanded
	order             []string        // m2: placeholder names, the runner's key order
}

func (a *App) qwPaOpenHistory(app api.QwPaApp) {
	s := a.qwPa()
	s.hist = &qwPaHist{appID: app.ID, name: app.Name, icon: qwPaIcon(app.Icon), open: map[string]bool{}, order: m2PaOrder(app)}
	s.histOpen = true
	a.qwPaLoadHistory(s.hist)
}

func (a *App) qwPaLoadHistory(h *qwPaHist) {
	cl := a.client
	if cl == nil || h.loading {
		return
	}
	h.loading = true
	go func() {
		ex, err := cl.QwPaExecutions(a.ctx, h.appID, 0)
		a.update(func() {
			h.loading = false
			h.loaded = true
			if err == nil {
				h.execs = ex
			}
		})
	}()
}

// qwPaFormatDate is toLocaleString({year numeric, month short, day
// numeric, hour 2-digit, minute 2-digit}) in en: "Nov 2, 2026, 09:05 AM".
func qwPaFormatDate(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return fxSysDayHM(t.Local(), true) // system locale (fx_sysdates.go)
}

// qwPaFormatInputs is formatInputValues: non-empty "key: value" pairs,
// booleans as Yes/No, values past 30 characters cut with "...". Object
// key order is insertion order in JS; Go maps have none, so keys sort.
// m2: keys named in order (the app's placeholders, the order the runner
// sends them in) come first, as the reference shows them.
func qwPaFormatInputs(v map[string]any, order ...string) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	keys = m2PaOrderKeys(keys, order)
	var parts []string
	for _, k := range keys {
		val := v[k]
		var d string
		switch x := val.(type) {
		case nil:
			continue
		case string:
			if x == "" {
				continue
			}
			d = x
		case bool:
			d = "No"
			if x {
				d = "Yes"
			}
		case float64:
			d = fmt.Sprint(x)
		default:
			b, _ := json.Marshal(x)
			d = string(b)
		}
		if r := []rune(d); len(r) > 30 {
			d = string(r[:30]) + "..."
		}
		parts = append(parts, k+": "+d)
	}
	return strings.Join(parts, ", ")
}

// qwPaHistoryDialog draws the dialog. openThread opens a run's chat;
// rerun (nil outside the runner) refills the form.
func qwPaHistoryDialog(c *ui.Context, p *theme.Palette, a *App, h *qwPaHist, pres *presence, open bool, onClose func(), openThread func(string), rerun func(map[string]any)) {
	T := i18n.T
	qwPaDialog(c, p, "qw-pa-history", pres, open, qwPaMgrW, 0.8, onClose, func() {
		fg := ui.Hex("#364153")
		if p.Dark {
			fg = ui.Hex("#e5e7eb")
		}
		ui.Row(c).Padding(16.25, 16.25, 9.75, 16.25).Gap(6.5).AlignItems(ui.Center).Shrink(0).Children(func() {
			// m2: text-xl Twemoji, its 1.21em advance and 1.4 line, as the manager's.
			ui.Row(c).Size(19.7, 22.75).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				polTwemoji(c, h.icon, 16.25)
			})
			ui.Text(c, h.name+" - "+T("promptApps.history.title", "History")).FontSize(13).FontWeight(500).LineHeight(1).LetterSpacing(-0.325).TextColor(fg).MaxLines(1).Ellipsis("…")
		})
		ui.Scroll(c.Key("body")).Shrink(1).MinHeight(0).Children(func() {
			switch {
			case !h.loaded:
				ui.Row(c).Padding(26, 0).Justify(ui.Center).Children(func() {
					ui.Text(c, T("common.loading", "Loading...")).FontSize(13).LineHeight(1.5).TextColor(p.MutedForeground)
				})
			case len(h.execs) == 0:
				ui.Column(c).Padding(39, 0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, T("promptApps.history.empty", "No execution history yet")).FontSize(13).LineHeight(1.5).TextColor(p.MutedForeground)
					ui.Text(c, T("promptApps.history.emptyHint", "Run this app to create history")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
				})
			default:
				ui.Column(c).Gap(9.75).Padding(3.25).Children(func() {
					for _, ex := range h.execs {
						qwPaHistCard(c.Key(ex.ID), p, a, h, ex, openThread, rerun)
					}
				})
			}
		})
	})
}

func qwPaHistCard(c *ui.Context, p *theme.Palette, a *App, h *qwPaHist, ex api.QwPaExecution, openThread func(string), rerun func(map[string]any)) {
	T := i18n.T
	card := ui.Column(c).Border(1, p.Border).Radius(qwPaRadiusLg).Padding(9.75).Gap(6.5)
	if card.Hovered() {
		card.Background(rowHover(p))
	}
	card.Transition(colorFade(hoverDuration))
	card.Children(func() {
		ui.Row(c).AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(6.5).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, qwPaFormatDate(ex.CreatedAt)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if s := qwPaFormatInputs(ex.InputValues, h.order...); s != "" {
					ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
				}
				if ex.AttachmentCount > 0 {
					ui.Row(c).Gap(3.25).AlignItems(ui.Center).Margin(3.25, 0, 0, 0).Children(func() {
						ui.Icon(c, qwPaPaperclip).Size(12, 12).TextColor(p.MutedForeground)
						ui.Text(c, i18n.Counted(strconv.Itoa(ex.AttachmentCount), T("promptApps.history.attachments", "attachments"))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
			})
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Shrink(0).Children(func() {
				tid := qwPaStr(ex.ThreadID)
				label := T("promptApps.history.openChat", "Open Chat")
				if tid == "" {
					label = T("promptApps.history.threadDeleted", "Thread deleted")
				}
				if qwPaSmBtn(c.Key("open"), p, qwPaExternalLink, label, p.Foreground, tid == "").Clicked() && tid != "" {
					openThread(tid)
				}
				if rerun != nil {
					if qwPaSmBtn(c.Key("rerun"), p, qwPaRotateCcw, T("promptApps.history.rerun", "Re-run with these values"), p.Foreground, false).Clicked() {
						rerun(ex.InputValues)
					}
				}
				if qwPaSmBtn(c.Key("del"), p, qwPaTrash2, T("common.delete", "Delete"), p.Destructive, false).Clicked() {
					id := ex.ID
					win := a.win
					qwPaConfirm(a, win, T("promptApps.history.deleteConfirm", "Delete this execution record?"), func() {
						cl := a.client
						if cl == nil {
							return
						}
						go func() {
							err := cl.QwPaDeleteExecution(a.ctx, id)
							a.update(func() {
								if err != nil {
									a.showError(err.Error())
									return
								}
								for i := range h.execs {
									if h.execs[i].ID == id {
										h.execs = append(h.execs[:i:i], h.execs[i+1:]...)
										break
									}
								}
							})
						}()
					})
				}
			})
		})
		// <details><summary>Show generated prompt</summary>…</details>
		sum := ui.ButtonBase(c.Key("sum")).AlignSelf(ui.Start).Gap(3.25).AlignItems(ui.Center).Label(T("promptApps.history.showPrompt", "Show generated prompt"))
		col := p.MutedForeground
		if sum.Hovered() {
			col = p.Foreground
		}
		col = fadeColor(sum, fgKey{}, col, hoverDuration)
		isOpen := h.open[ex.ID]
		sum.Children(func() {
			// The disclosure triangle.
			tri := "▶"
			if isOpen {
				tri = "▼"
			}
			ui.Text(c, tri).FontSize(7).LineHeight(1).TextColor(col)
			ui.Text(c, T("promptApps.history.showPrompt", "Show generated prompt")).FontSize(textXs).LineHeight(lhXs).TextColor(col)
		})
		if sum.Clicked() {
			h.open[ex.ID] = !isOpen
		}
		if isOpen {
			ui.Scroll(c.Key("prompt")).MaxHeight(100).Margin(6.5, 0, 0, 0).Padding(6.5).Radius(radiusSm).Background(p.Muted.Alpha(0.5)).Children(func() {
				ui.Text(c, ex.GeneratedPrompt).FontSize(textXs).LineHeight(lhXs).Font(theme.FontMono).TextColor(p.Foreground).Selectable()
			})
		}
	})
}

// qwPaSmBtn is Button variant="ghost" size="sm" holding a 14px icon
// (h-8 → 26, has-[>svg]:px-2.5).
func qwPaSmBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, title string, fg ui.Color, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).Padding(0, 8.45).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
		Label(title).Tooltip(title).Disabled(disabled).Shrink(0)
	polDenBtn(b, 26, false) // ui.density, size sm (cz)
	if b.Hovered() && !disabled {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		ic := ui.Icon(c, icon).Size(13, 13).TextColor(fg) // m2: Button's [&_svg]:size-4 beats size={14}
		if disabled {
			ic.Opacity(0.3 * 0.5)
		}
	})
}

// qwPaRadiusLg is rounded-lg: var(--radius).
const qwPaRadiusLg = 8.125

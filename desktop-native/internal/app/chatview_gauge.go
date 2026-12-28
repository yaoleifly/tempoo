package app

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ContextGauge's popover: usage, the auto-compact threshold and
// "Compact now". The ring trigger itself is composer.go's contextGauge;
// it calls cvGauge once built.

const cvGaugeW = 234 // w-72

type (
	cvBarKey struct{}
)

// cvGaugeTier is tierClass: red, orange and yellow -600 (-500 in dark)
// past 90, 75 and 50 percent, else muted-foreground. It was
// muted-foreground/60, and with the track a fifth of that the ring under
// half full went unseen beside the composer (Discord: xiaoyumuxi).
func cvGaugeTier(p *theme.Palette, pct float64) ui.Color {
	switch {
	case pct >= 90 && p.Dark:
		return ui.Hex("#b17d78")
	case pct >= 90:
		return ui.Hex("#a16e67")
	case pct >= 75 && p.Dark:
		return ui.Hex("#bf927c")
	case pct >= 75:
		return ui.Hex("#b18270")
	case pct >= 50 && p.Dark:
		return ui.Hex("#c7b48b")
	case pct >= 50:
		return ui.Hex("#ac9371")
	}
	return p.MutedForeground
}

// cvGaugeTrack is the ring's unfilled track: the tier colour, faint but there.
func cvGaugeTrack(col ui.Color) ui.Color {
	return col.Alpha(float32(col.A) / 255 * 0.3)
}

// cvGaugeThreshold is the auto-compact threshold, -1 when off. Absent
// fields take AUTO_COMPACT_DEFAULTS (enabled, 80%), as the renderer's
// settingsApiService defaults do; a stored enabled:false is kept.
func (a *App) cvGaugeThreshold() int {
	m, _ := a.settingAt("chat.autoCompact").(map[string]any)
	if en, ok := m["enabled"]; ok && !truthy(en) {
		return -1
	}
	t, _ := m["threshold"].(float64)
	if t == 0 {
		t = 80
	}
	return int(max(5, min(100, t)))
}

// cvGaugeTrigger is the percent auto-compaction really fires at: the
// threshold, or lower when the window minus the server's output reserve
// is under it (prepareStep fires at the lower of the two). A 116k window
// with a 32k reserve compacts at 72%, not the 80% the gauge used to say
// (Discord: Lifesign, 上下文没到80% 为啥触发自动压缩了).
//
// A Claude Code agent that compacts on its own before that (its
// autoCompactWindow, set by hand or by a tool such as Magpie) moves the
// line there, even with Alma's auto-compact off (Discord: xiaoyumuxi).
func cvGaugeTrigger(th int, u *api.ContextUsage) int {
	if u == nil || u.ContextWindow <= 0 {
		return th
	}
	if th >= 0 && u.OutputReserve > 0 {
		room := float64(u.ContextWindow-u.OutputReserve) / float64(u.ContextWindow) * 100
		th = max(1, min(th, int(math.Floor(room))))
	}
	if u.CompactWindow > 0 && u.CompactWindow < u.ContextWindow {
		agent := max(1, int(math.Floor(float64(u.CompactWindow)/float64(u.ContextWindow)*100)))
		if th < 0 || agent < th {
			th = agent
		}
	}
	return th
}

// cvGauge finishes the trigger b (no tooltip, hover:bg-muted/60,
// animate-pulse while compacting) and builds the popover over it.
func (a *App) cvGauge(c *ui.Context, p *theme.Palette, b ui.Element, u *api.ContextUsage) {
	b.Tooltip("").Label(i18n.T("chat.contextUsage.title", "Context Usage"))
	if b.Hovered() || a.cv.gaugeOpen {
		b.Background(p.Muted.Alpha(0.6))
	}
	b.Transition(colorFade(hoverDuration))
	a.cvGaugeSync()
	busy := a.cv.gaugeBusy || a.cv.compacting
	if busy {
		// animate-pulse: opacity 1 -> .5 -> 1 over 2s, cubic-bezier(.4,0,.6,1).
		ph := float64(c.Now().UnixMilli()%2000) / 2000
		b.Opacity(float32(0.75 + 0.25*math.Cos(ph*2*math.Pi)))
		c.LoopFrame() // endless while it compacts: on the 30 fps grid of the window's loops
	}
	if b.Clicked() {
		a.cv.gaugeOpen = !a.cv.gaugeOpen
		a.cv.gaugeErr = ""
		if a.cv.gaugeOpen {
			a.cvImgsFetch()
			a.cv.win.stale = true
		}
	}
	if a.cv.gaugeOpen && a.cv.imgsThread != a.current {
		a.cvImgsFetch()
	}
	open := a.cv.gaugeOpen
	shown := a.cv.gaugePres.shown(open)
	if !shown {
		a.cv.gaugeShown = false
		return
	}
	pct := u.UsagePercent
	col := cvGaugeTier(p, pct)
	th := cvGaugeTrigger(a.cvGaugeThreshold(), u)
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 4, 0)
		a.cv.gaugePres.radix(panel, open, 0, slide, 0, 1)
		popShadow(panel.Width(cvGaugeW).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			ui.Column(c).Padding(9.75, 11.375, 4.875, 11.375).Children(func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Children(func() {
					ui.Text(c, i18n.T("chat.contextUsage.title", "Context Usage")).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.PopoverForeground)
					ui.Text(c, fmt.Sprintf("%d%%", int(math.Floor(pct+0.5)))).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(col).Margin(2.05, 0, 0, 0)
				})
				bar := ui.Box(c).Height(3.25).Margin(6.5, 0, 0, 0).Radius(1.625).Background(p.Muted)
				bar.Children(func() {
					w := bar.Bounds().W
					fill := float32(max(0, min(100, pct))) / 100 * w
					f := ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Radius(1.625).Background(col)
					// transition-[width] duration-500: the bar mounts at its
					// width and only later changes animate.
					if !a.cv.gaugeShown || w == 0 {
						f.Width(f.Jump(cvBarKey{}, fill))
					} else {
						f.Width(f.AnimateWith(cvBarKey{}, fill, 500*time.Millisecond, twEaseOut))
					}
					a.cv.gaugeShown = w > 0
					if th >= 0 {
						ui.Box(c).Absolute().Left(float32(th) / 100 * w).Top(-1.625).Bottom(-1.625).Width(1).Background(p.Foreground.Alpha(0.4)).
							Tooltip(i18n.T("chat.contextUsage.autoCompactAt", "Auto-compacts at {{percent}}%", "percent", strconv.Itoa(th)))
					}
				})
				ui.Text(c, i18n.T("chat.contextUsage.tokens", "{{used}} / {{total}} tokens", "used", cvGroup(u.TotalTokens), "total", cvGroup(u.ContextWindow))).
					FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).Margin(4.875, 0, 0, 0)
			})
			ui.Column(c).Padding(0, 11.375, 6.5, 11.375).Gap(3.25).Children(func() {
				a.cvWinRow(c, p)
				s := i18n.T("chat.contextUsage.autoCompactOff", "Auto-compact is off")
				if th >= 0 {
					s = i18n.T("chat.contextUsage.autoCompactAt", "Auto-compacts at {{percent}}%", "percent", strconv.Itoa(th))
				}
				ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				// The gauge shows only measured usage, as Codex does; the
				// estimate of a step's tool results only decides compaction
				// and is not shown (Discord: tangcuyu).
				if a.cv.overflowPending || pct >= 100 {
					ui.Text(c, i18n.T("chat.contextUsage.overflowNotice", "Context is over the limit — it will be compacted before the next message.")).
						FontSize(textXs).LineHeight(lhXs).TextColor(cvGaugeTier(p, 75))
				}
				if a.cv.gaugeErr != "" {
					fg := p.Destructive
					if a.cv.gaugeNotice {
						fg = p.MutedForeground
					}
					ui.Text(c, a.cv.gaugeErr).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
				}
			})
			a.cvGaugeImages(c, p)
			ui.Column(c).Padding(6.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
				label := i18n.T("chat.contextUsage.compactNow", "Compact now")
				if busy {
					label = i18n.T("chat.autoCompact.compacting", "Compacting context...")
				}
				cb := ui.ButtonBase(c).Height(26).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).Gap(4.875).Label(label).Disabled(busy)
				polDenBtn(cb, 26, false) // ui.density, size sm (cz)
				if cb.Hovered() && !busy {
					cb.Background(rowHover(p))
				}
				cb.Transition(colorFade(hoverDuration))
				cb.Children(func() {
					if busy {
						ui.Spinner(c).FontSize(11.375).TextColor(p.PopoverForeground)
					} else {
						ui.Icon(c, cviFoldVertical).Size(11.375, 11.375).TextColor(p.PopoverForeground)
					}
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.PopoverForeground)
				})
				if cb.Clicked() && !busy {
					a.cvCompactNow()
				}
			})
		})
	})
	if open && !shown {
		a.cv.gaugeOpen = false
	}
}

// cvGaugeSync resets the per-thread flags when the thread changes, as
// Chat.tsx's thread-switch reset does; a compaction still running on
// the thread switched to comes back from compactingIDs.
func (a *App) cvGaugeSync() {
	if a.cvPane != nil { // events reach the routed chat's state only
		a.cv.compacting = a.cvRouted().compactingIDs[a.current]
	}
	if a.cv.gaugeThread != a.current {
		a.cv.gaugeThread = a.current
		a.cv.compacting = a.current != "" && a.cvRouted().compactingIDs[a.current]
		a.cv.overflowPending = false
	}
}

// cvSetCompacting records a compaction starting or ending on any thread.
func (a *App) cvSetCompacting(id string, on bool) {
	if id == "" {
		return
	}
	if on {
		if a.cv.compactingIDs == nil {
			a.cv.compactingIDs = map[string]bool{}
		}
		a.cv.compactingIDs[id] = true
	} else {
		delete(a.cv.compactingIDs, id)
	}
}

// sbBusy is what puts the spinner on a sidebar row: a running turn, an active
// subagent/Lead child, or a compaction (auto or /compact) still in flight there.
func (a *App) sbBusy(id string) bool {
	return a.generating[id] || a.sbHasActiveSubagent(id) || a.cv.compactingIDs[id] || a.cmp.compacting[id]
}

// cvOnEvent tracks Chat.tsx's isCompacting and overflowPending from the
// context_compaction_started / context_compacted /
// context_overflow_detected broadcasts for the open thread.
func (a *App) cvOnEvent(ev api.Event) {
	a.cvIndOnEvent(ev)
	switch ev.Type {
	case "context_compaction_started", "context_compacted", "context_overflow_detected":
	default:
		return
	}
	switch ev.Type {
	case "context_compaction_started":
		a.cvSetCompacting(ev.ThreadID(), true)
	case "context_compacted":
		a.cvSetCompacting(ev.ThreadID(), false)
		a.cvPanesAsk(ev.ThreadID())
		a.cmpTurnFinished(ev.ThreadID())
	}
	a.cvGaugeSync()
	if ev.ThreadID() != a.current || a.current == "" {
		return
	}
	switch ev.Type {
	case "context_compaction_started":
		a.cv.compacting = true
	case "context_overflow_detected":
		a.cv.overflowPending = true
	case "context_compacted":
		var d struct {
			Success               bool `json:"success"`
			CompactedMessageCount int  `json:"compactedMessageCount"`
			DuringMultiTurn       bool `json:"duringMultiTurn"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		a.cv.compacting = false
		if d.Success && d.CompactedMessageCount > 0 {
			a.cv.overflowPending = false
			// Mid-turn, the context_usage_update right after this carries the
			// compacted size; GET context-usage would answer from the last
			// saved reply (before this turn) and overwrite it.
			if !d.DuringMultiTurn {
				a.fetchContextUsage(a.current, a.pickModel())
			}
		}
	}
}

// cvCompactNow is handleCompactNow: POST /compact; "nothing to compact"
// is a calm notice, anything else an error; success closes the popover
// and refetches the usage.
func (a *App) cvCompactNow() {
	cl := a.client
	id := a.current
	if cl == nil || id == "" {
		return
	}
	model := a.pickModel()
	if a.cmp.compacting == nil {
		a.cmp.compacting = map[string]bool{}
	}
	a.cmp.compacting[id] = true
	a.cv.gaugeBusy, a.cv.gaugeErr = true, ""
	here := a.cvHere()
	go func() {
		res, err := cl.CVCompact(a.ctx, id, model)
		a.update(func() {
			delete(a.cmp.compacting, id)
			here(func() {
				a.cv.gaugeBusy = false
				switch {
				case err != nil:
					a.cv.gaugeErr, a.cv.gaugeNotice = err.Error(), false
				case !res.Success && res.Code == "nothing_to_compact":
					a.cv.gaugeErr, a.cv.gaugeNotice = i18n.T("chat.contextUsage.nothingToCompact", "Nothing left to compact"), true
				case !res.Success:
					msg := res.Error
					if msg == "" {
						msg = i18n.T("chat.contextUsage.compactFailed", "Compaction failed")
					}
					a.cv.gaugeErr, a.cv.gaugeNotice = msg, false
				default:
					a.cv.gaugeOpen = false
					a.fetchContextUsage(id, model)
				}
			})
			a.cmpTurnFinished(id)
		})
	}()
}

// cvGroup is toLocaleString for an integer: 128000 -> "128,000".
func cvGroup(n int) string {
	s := strconv.Itoa(n)
	neg := n < 0
	if neg {
		s = s[1:]
	}
	out := make([]byte, 0, len(s)+len(s)/3)
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

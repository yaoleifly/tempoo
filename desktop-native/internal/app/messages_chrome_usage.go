package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	msgDetailW        = 240 * .8125 // w-[240px]
	msgDetailGap      = 10 * .8125  // computeUsagePopoverPosition's gap
	msgInlineUsageGap = 6.5         // gap between inline usage label and its popover
	msgDetailEdge     = 12 * .8125  // its window margin
	msgDetailHide     = 80 * time.Millisecond
	msgDetailTitle    = 11 * .8125 // text-[11px]
)

// msgUsageStats is metadata.usage.
type msgUsageStats struct {
	InputTokens           *float64 `json:"inputTokens"`
	OutputTokens          *float64 `json:"outputTokens"`
	CachedInputTokens     *float64 `json:"cachedInputTokens"`
	CacheWriteInputTokens *float64 `json:"cacheWriteInputTokens"`
	TotalTokens           *float64 `json:"totalTokens"`
	TimeToFirstTokenMs    *float64 `json:"timeToFirstTokenMs"`
	StreamingDurationMs   *float64 `json:"streamingDurationMs"`
	TokensPerSecond       *float64 `json:"tokensPerSecond"`
	PeakTokensPerSecond   *float64 `json:"peakTokensPerSecond"`
}

type msgDetailRow struct{ label, value string }

func msgUsageValidNonNeg(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0
}

// msgUsageTotalMs derives the turn's total elapsed duration in ms:
// timeToFirstTokenMs + streamingDurationMs when both are valid (>= 0),
// otherwise streamingDurationMs if valid, otherwise timeToFirstTokenMs if
// valid. Returns ok=false when no positive duration is available.
func msgUsageTotalMs(u msgUsageStats) (float64, bool) {
	hasTTFT := msgUsageValidNonNeg(u.TimeToFirstTokenMs)
	hasStream := msgUsageValidNonNeg(u.StreamingDurationMs)
	var total float64
	switch {
	case hasTTFT && hasStream:
		total = *u.TimeToFirstTokenMs + *u.StreamingDurationMs
	case hasStream:
		total = *u.StreamingDurationMs
	case hasTTFT:
		total = *u.TimeToFirstTokenMs
	default:
		return 0, false
	}
	if math.IsNaN(total) || math.IsInf(total, 0) || math.Round(total) <= 0 {
		return 0, false
	}
	return total, true
}

func msgFormatTPSNumber(v float64) string {
	if v >= 10 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

// msgUsageSummaryFromStats formats the compact inline footer summary
// ("16 秒 · 129.9 tok/s" / "16 s · 129.9 tok/s"), falling back to a single
// metric when only duration or speed is present, or compact total tokens
// for legacy messages that only carry token counts.
func msgUsageSummaryFromStats(u msgUsageStats) string {
	var parts []string
	if totalMs, ok := msgUsageTotalMs(u); ok {
		parts = append(parts, msgFormatDuration(totalMs))
	}
	hasAvg := false
	if v := u.TokensPerSecond; v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v > 0 {
		hasAvg = true
		parts = append(parts, i18n.T("chat.messageMenu.tokensPerSecondShort", "{{value}} tok/s", "value", msgFormatTPSNumber(*v)))
	}
	if v := u.PeakTokensPerSecond; v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v > 0 {
		if hasAvg {
			parts = append(parts, i18n.T("chat.messageMenu.peakTokensPerSecondInline", "peak {{value}}", "value", msgFormatTPSNumber(*v)))
		} else {
			parts = append(parts, i18n.T("chat.messageMenu.peakTokensPerSecondShort", "peak {{value}} tok/s", "value", msgFormatTPSNumber(*v)))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	var totalTokens int
	if msgUsageValidNonNeg(u.TotalTokens) {
		totalTokens = int(math.Round(*u.TotalTokens))
	}
	if totalTokens <= 0 {
		var sum float64
		if msgUsageValidNonNeg(u.InputTokens) {
			sum += *u.InputTokens
		}
		if msgUsageValidNonNeg(u.OutputTokens) {
			sum += *u.OutputTokens
		}
		totalTokens = int(math.Round(sum))
	}
	if totalTokens > 0 {
		return i18n.T("chat.messageMenu.inlineTokens", "{{count}} tokens", "count", msgThousands(totalTokens))
	}
	return ""
}

// msgUsageSummary returns the compact inline usage summary for m, or "".
func msgUsageSummary(m *api.Message) string {
	if m == nil {
		return ""
	}
	var u msgUsageStats
	if !msgMeta(m, "usage", &u) {
		return ""
	}
	s := msgUsageSummaryFromStats(u)
	if name := msgFallbackModel(m); name != "" && s != "" {
		return name + " · " + s
	}
	return s
}

// msgFallbackModel names the backup model that wrote m (chat.fallbackModels),
// "" for the conversation's own.
func msgFallbackModel(m *api.Message) string {
	var id string
	if !msgMeta(m, "fallbackModel", &id) {
		return ""
	}
	_, name, ok := strings.Cut(id, ":")
	if !ok {
		return id
	}
	return name
}

// msgUsageRows is usageRows: the rows that have a value.
func msgUsageRows(m *api.Message) []msgDetailRow {
	var u msgUsageStats
	if !msgMeta(m, "usage", &u) {
		return nil
	}
	ok := msgUsageValidNonNeg
	tokens := func(v *float64) string {
		if !ok(v) {
			return ""
		}
		return msgThousands(int(*v))
	}
	var rows []msgDetailRow
	add := func(key, fallback, v string) {
		if v != "" {
			rows = append(rows, msgDetailRow{i18n.T("chat.messageMenu."+key, fallback), v})
		}
	}
	add("inputTokens", "Input tokens", tokens(u.InputTokens))
	add("outputTokens", "Output tokens", tokens(u.OutputTokens))
	add("cacheRead", "Cache read", tokens(u.CachedInputTokens))
	if ok(u.CachedInputTokens) && ok(u.InputTokens) && *u.InputTokens > 0 {
		add("cacheHitRate", "Cache hit rate", fmt.Sprintf("%.1f%%", *u.CachedInputTokens / *u.InputTokens * 100))
	}
	add("cacheWrite", "Cache write", tokens(u.CacheWriteInputTokens))
	add("totalTokens", "Total tokens", tokens(u.TotalTokens))
	if ok(u.TimeToFirstTokenMs) {
		add("timeToFirstToken", "Time to first token", msgFormatDuration(math.Round(*u.TimeToFirstTokenMs)))
	}
	if totalMs, hasTotal := msgUsageTotalMs(u); hasTotal {
		add("totalDuration", "Total duration", msgFormatDuration(totalMs))
	}
	if v := u.TokensPerSecond; v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v > 0 {
		add("tokensPerSecond", "Tokens / second", msgFormatTPSNumber(*v))
	}
	if v := u.PeakTokensPerSecond; v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v > 0 {
		add("peakTokensPerSecond", "Peak tokens / second", msgFormatTPSNumber(*v))
	}
	return rows
}

// msgFormatDuration formats a millisecond duration cleanly in the current
// locale: <1s in ms, 1s..<10s with one decimal, 10s..<60s in whole seconds,
// 1m..<60m in minutes/seconds, and >=1h in hours/minutes.
func msgFormatDuration(ms float64) string {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 0 {
		ms = 0
	}
	ms = math.Round(ms)
	if ms < 1000 {
		return i18n.T("chat.messageMenu.durationMs", "{{value}} ms", "value", strconv.Itoa(int(ms)))
	}
	tenths := int(math.Round(ms / 100))
	if tenths < 100 {
		return i18n.T("chat.messageMenu.durationSec", "{{value}} s", "value", fmt.Sprintf("%.1f", float64(tenths)/10))
	}
	sec := int(math.Round(ms / 1000))
	if sec < 60 {
		return i18n.T("chat.messageMenu.durationSec", "{{value}} s", "value", strconv.Itoa(sec))
	}
	if sec < 3600 {
		m, s := sec/60, sec%60
		if s == 0 {
			return i18n.T("chat.messageMenu.durationMin", "{{minutes}}m", "minutes", strconv.Itoa(m))
		}
		return i18n.T("chat.messageMenu.durationMinSec", "{{minutes}}m {{seconds}}s", "minutes", strconv.Itoa(m), "seconds", strconv.Itoa(s))
	}
	h, m := sec/3600, (sec%3600)/60
	if m == 0 {
		return i18n.T("chat.messageMenu.durationHour", "{{hours}}h", "hours", strconv.Itoa(h))
	}
	return i18n.T("chat.messageMenu.durationHourMin", "{{hours}}h {{minutes}}m", "hours", strconv.Itoa(h), "minutes", strconv.Itoa(m))
}

// msgInlineUsageState tracks the inline usage summary popover (opened on
// hover with grace delay, or pinned open on click).
type msgInlineUsageState struct {
	msgID           string
	threadID        string
	pinned          bool
	hoverDismissMsg string // suppresses immediate hover re-open after explicit dismiss while cursor stays over label
	hideAt          time.Time
	popH            float32
	anchorY         float32
	haveAnchorY     bool
	listOff         float64
	haveListOff     bool
	seen            bool
}

func (s *msgInlineUsageState) clear() {
	*s = msgInlineUsageState{}
}

func (a *App) msgShowTokenUsage() bool {
	return truthy(a.settingAt("chat.showTokenUsage"))
}

// msgInlineUsagePos anchors the inline usage popover cleanly to the inline
// usage label: preferring above (left-aligned), then below if above would
// clip, then beside (right/left) in short viewports, always clamped inside
// the window bounds.
func msgInlineUsagePos(anchor ui.Rect, ww, wh, w, h float32) (left, top float32) {
	edge := float32(msgDetailEdge)
	gap := float32(msgInlineUsageGap)
	maxLeft := max(edge, ww-w-edge)
	maxTop := max(edge, wh-h-edge)

	left = min(max(anchor.X, edge), maxLeft)
	availAbove := anchor.Y - edge - gap
	availBelow := wh - edge - (anchor.Y + anchor.H + gap)

	switch {
	case h <= availAbove:
		top = anchor.Y - gap - h
	case h <= availBelow:
		top = anchor.Y + anchor.H + gap
	default:
		if right := anchor.X + anchor.W + msgDetailGap; right+w <= ww-edge {
			left = right
			top = min(max(anchor.Y+anchor.H/2-h/2, edge), maxTop)
		} else if l := anchor.X - msgDetailGap - w; l >= edge {
			left = l
			top = min(max(anchor.Y+anchor.H/2-h/2, edge), maxTop)
		} else if availAbove >= availBelow {
			top = edge
		} else {
			top = maxTop
		}
	}
	top = min(max(top, edge), maxTop)
	left = min(max(left, edge), maxLeft)
	return left, top
}

// msgInlineUsage renders the compact inline usage summary at the bottom of
// a finished assistant message when chat.showTokenUsage is enabled. Hovering
// reveals the full Usage popover with a grace delay; clicking pins/toggles
// it open until clicked again, clicked outside, escaped, or scrolled.
func (a *App) msgInlineUsage(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message) {
	if m == nil || m.Role() != "assistant" {
		return
	}
	st := &a.msgChrome().inlineUsage
	if !a.msgShowTokenUsage() {
		if st.msgID == m.ID {
			st.clear()
		}
		return
	}
	summary := msgUsageSummary(m)
	if summary == "" {
		if st.msgID == m.ID {
			st.clear()
		}
		return
	}
	rows := msgUsageRows(m)
	if len(rows) == 0 {
		if st.msgID == m.ID {
			st.clear()
		}
		return
	}

	now := c.Now()
	threadID := ""
	if ts != nil {
		threadID = ts.id
	}
	open := st.msgID == m.ID
	if open {
		st.seen = true
	}

	label := i18n.T("chat.messageMenu.usage", "Usage") + ": " + summary
	b := ui.ButtonBase(c.Key("msg-inline-usage")).Height(iconBtn).Padding(0, 6.5).Radius(radiusXl).
		AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer).Label(label)
	hov := b.Hovered()
	hot := hov || b.FocusVisible() || open
	fg := p.MutedForeground.Alpha(.75)
	if hot {
		b.Background(p.Muted.Alpha(.5))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Text(c, summary).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").
			TextColor(fg).NoWrap().Unselectable()
	})

	if st.hoverDismissMsg == m.ID && !hov {
		st.hoverDismissMsg = ""
	}

	r := b.Bounds()
	var listOff float64
	haveListOff := false
	if ts != nil {
		if ls := a.chatListState(ts); ls != nil {
			listOff = ls.Offset()
			haveListOff = true
		}
	}

	openFor := func(pin bool) {
		if st.msgID != m.ID {
			st.popH = 0
		}
		st.msgID = m.ID
		st.threadID = threadID
		st.pinned = pin
		st.hideAt = time.Time{}
		st.hoverDismissMsg = ""
		st.seen = true
		st.anchorY, st.haveAnchorY = r.Y, r.H > 0
		st.listOff, st.haveListOff = listOff, haveListOff
		a.msgMenu = ""
	}
	closePop := func(suppressHover bool) {
		st.clear()
		if suppressHover && hov {
			st.hoverDismissMsg = m.ID
		}
		c.Invalidate()
	}

	// Keep out of the way while a message menu is open.
	if a.msgMenu != "" || a.n3aS().menu != nil {
		if open {
			st.clear()
		}
		return
	}

	clicked := b.Clicked()
	if clicked {
		if open && st.pinned {
			closePop(true)
			return
		}
		openFor(true)
		open = true
	} else if hov && st.hoverDismissMsg != m.ID {
		if !open && (!st.pinned || st.msgID == "") {
			openFor(false)
			open = true
		} else if open {
			st.hideAt = time.Time{}
		}
	}

	if !open || st.msgID != m.ID {
		return
	}

	// Dismiss when the list scrolls or the anchor shifts vertically.
	if st.haveListOff && haveListOff && math.Abs(listOff-st.listOff) >= 0.5 {
		closePop(true)
		return
	}
	if st.haveAnchorY && r.H > 0 && math.Abs(float64(r.Y-st.anchorY)) >= 0.5 {
		closePop(true)
		return
	}
	if !st.haveAnchorY && r.H > 0 {
		st.anchorY, st.haveAnchorY = r.Y, true
	}

	ww, wh := c.Size()
	w := min(float32(msgDetailW), max(0, ww-2*msgDetailEdge))
	popHovered := false
	dismissed := false
	dismissSuppress := false
	ui.Overlay(c, func() {
		box := ui.Column(c.Key("msg-inline-usage-pop-" + m.ID))
		if lb := box.LayoutBounds(); lb.H > 0 {
			st.popH = lb.H
		}
		h := st.popH
		left, top := msgInlineUsagePos(r, ww, wh, w, h)
		if dpr := c.DeviceScale(); dpr > 0 {
			left = float32(math.Round(float64(left*dpr))) / dpr
			top = float32(math.Round(float64(top*dpr))) / dpr
		}
		popShadow(box.Absolute().Left(left).Top(top).Width(w).MaxHeight(max(0, wh-2*msgDetailEdge)).
			Radius(radiusXl).Border(1, p.Border).Background(p.Popover).Clip(), p)
		if h == 0 {
			box.Opacity(0).PassThrough() // measure once before showing in place
			c.Invalidate()
		}
		_ = box.Clicked() // consume presses inside the popover
		popHovered = box.Hovered()
		box.Children(func() {
			ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(func() {
				a.msgUsageBody(c, p, rows)
			})
		})
		if box.OverlayShortcut(0, ui.KeyEscape) {
			dismissed, dismissSuppress = true, true
		} else if !b.Pressed() && !clicked && box.PressedOutside() {
			dismissed = true
		}
	})
	if dismissed {
		closePop(dismissSuppress)
		return
	}
	if st.pinned {
		st.hideAt = time.Time{}
		return
	}
	if hov || popHovered {
		st.hideAt = time.Time{}
		return
	}
	if st.hideAt.IsZero() {
		st.hideAt = now.Add(msgDetailHide)
	}
	if rem := st.hideAt.Sub(now); rem > 0 {
		c.After(rem)
		return
	}
	st.clear()
	c.Invalidate()
}

// msgMemoryItem is a memory in the message's metadata.
type msgMemoryItem struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

func msgMemories(m *api.Message, key string) []msgMemoryItem {
	var v []msgMemoryItem
	msgMeta(m, key, &v)
	out := v[:0]
	for _, it := range v {
		if strings.TrimSpace(it.Content) != "" {
			out = append(out, it)
		}
	}
	return out
}

func msgStrings(m *api.Message, key string) []string {
	var v []string
	msgMeta(m, key, &v)
	return v
}

// msgMenuDetailBuild is the Usage / Context row's hover: the popover
// shows while the row or the popover is under the pointer, and hides
// 80ms after both are left.
func (a *App) msgMenuDetailBuild(c *ui.Context, p *theme.Palette, m *api.Message, kind string, item ui.Element) {
	st := a.msgChrome()
	now := c.Now()
	if item.Hovered() {
		if st.detailKind != kind || st.detailMsg != m.ID {
			st.detailH = 0
		}
		st.detailKind, st.detailMsg, st.detailHideAt = kind, m.ID, time.Time{}
	}
	if st.detailKind != kind || st.detailMsg != m.ID {
		return
	}
	var rows []msgDetailRow
	if kind == "usage" {
		if rows = msgUsageRows(m); len(rows) == 0 {
			return
		}
	}
	ww, wh := c.Size()
	r := item.Bounds()
	w := min(float32(msgDetailW), ww-2*msgDetailEdge)
	// The assistant's popover goes right of the menu, else left.
	left := r.X + r.W + msgDetailGap
	if m.Role() == "user" || left+w > ww-msgDetailEdge {
		if l := r.X - msgDetailGap - w; l >= msgDetailEdge || m.Role() == "user" {
			left = l
		}
	}
	left = min(max(left, msgDetailEdge), max(msgDetailEdge, ww-w-msgDetailEdge))
	h := st.detailH
	top := r.Y + r.H/2 - h/2
	top = min(max(top, msgDetailEdge), max(msgDetailEdge, wh-h-msgDetailEdge))
	hovered := false
	ui.Overlay(c, func() {
		box := popShadow(ui.Column(c.Key("msg-detail-"+kind)).Absolute().Left(left).Top(top).Width(w).MaxHeight(wh-24*.8125).
			Radius(radiusXl).Border(1, p.Border).Background(p.Popover.Alpha(.95)).Clip(), p)
		if h == 0 {
			box.Opacity(0) // measured first, as the DOM measures before it paints
			c.Invalidate()
		}
		if b := box.LayoutBounds(); b.H > 0 {
			st.detailH = b.H
		}
		hovered = box.Hovered()
		box.Children(func() {
			ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(func() {
				if kind == "usage" {
					a.msgUsageBody(c, p, rows)
				} else {
					a.msgContextBody(c, p, m)
				}
			})
		})
	})
	if item.Hovered() || hovered {
		st.detailHideAt = time.Time{}
		return
	}
	if st.detailHideAt.IsZero() {
		st.detailHideAt = now.Add(msgDetailHide)
	}
	if left := st.detailHideAt.Sub(now); left > 0 {
		c.After(left)
		return
	}
	st.detailKind, st.detailMsg, st.detailHideAt = "", "", time.Time{}
	c.Invalidate()
}

// msgDetailHeading is the popovers' text-[11px] font-semibold uppercase
// tracking-wide muted title.
func msgDetailHeading(c *ui.Context, p *theme.Palette, s string) {
	ui.Text(c, strings.ToUpper(s)).FontSize(msgDetailTitle).LineHeight(1.5).FontWeight(600).
		LetterSpacing(.025 * msgDetailTitle).TextColor(p.MutedForeground)
}

// msgUsageBody is the usage popover: px-4 py-3, the title, then mt-2 a
// gap-2 column of text-sm rows, a muted label and a mono value.
func (a *App) msgUsageBody(c *ui.Context, p *theme.Palette, rows []msgDetailRow) {
	ui.Column(c).Padding(9.75, 13).Children(func() {
		msgDetailHeading(c, p, i18n.T("chat.messageMenu.usage", "Usage"))
		ui.Column(c).Margin(6.5, 0, 0, 0).Gap(6.5).Children(func() {
			for _, r := range rows {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(9.75).Children(func() {
					ui.Text(c, r.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1)
					ui.Text(c, r.value).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Shrink(0)
				})
			}
		})
	})
}

// msgContextBody is the context popover: the retrieved memories, the
// selected tools and skills, each a px-4 py-3 section, divide-border/70.
func (a *App) msgContextBody(c *ui.Context, p *theme.Palette, m *api.Message) {
	mems := msgMemories(m, "usedMemories")
	tools := msgStrings(m, "autoSelectedTools")
	skills := msgStrings(m, "autoSelectedSkillNames")
	if len(skills) == 0 {
		skills = msgStrings(m, "autoSelectedSkills")
	}
	first := true
	section := func(title string, fn func()) {
		sec := ui.Column(c).Padding(9.75, 13)
		if !first {
			sec.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.7))
		}
		first = false
		sec.Children(func() {
			msgDetailHeading(c, p, title)
			fn()
		})
	}
	item := func(s string, lines int) {
		ui.Text(c, s).FontSize(textXs).LineHeight(1.5).TextColor(p.Foreground.Alpha(.75)).MaxLines(lines)
	}
	if len(mems) > 0 {
		section(i18n.T("chat.memory.retrievedCount", "{{count}} memories", "count", len(mems)), func() {
			ui.Column(c).Margin(6.5, 0, 0, 0).Gap(4.875).Children(func() {
				for _, it := range mems {
					item(it.Content, 2)
				}
			})
		})
	}
	if len(tools) > 0 {
		section(i18n.T("chat.tools.selectedCount", "{{count}} tools", "count", len(tools)), func() {
			ui.Column(c).Margin(6.5, 0, 0, 0).Gap(3.25).Children(func() {
				for _, tool := range tools {
					item(i18n.T("chat.tools.items."+tool+".label", tool), 1)
				}
			})
		})
	}
	if len(skills) > 0 {
		section(i18n.T("chat.skills.selectedCount", "{{count}} skills", "count", len(skills)), func() {
			ui.Column(c).Margin(6.5, 0, 0, 0).Gap(3.25).Children(func() {
				for _, s := range skills {
					item(s, 1)
				}
			})
		})
	}
	if rows := msgAutoSelectionRows(m); len(rows) > 0 {
		section(i18n.T("chat.autoSelection.title", "Auto selection"), func() {
			ui.Column(c).Margin(6.5, 0, 0, 0).Gap(3.25).Children(func() {
				for _, r := range rows {
					ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(9.75).Children(func() {
						ui.Text(c, r.label).FontSize(textXs).LineHeight(1.5).TextColor(p.MutedForeground).MaxLines(1).Shrink(0)
						ui.Text(c, r.value).FontSize(textXs).LineHeight(1.5).FontFeatures("tnum").TextColor(p.Foreground.Alpha(.75)).MaxLines(1).Shrink(1)
					})
				}
			})
		})
	}
}

// msgAutoPick is one section of metadata.autoSelection: how the turn's
// tool or skill pick went (electron/auto-selection-stats.ts).
type msgAutoPick struct {
	Model   string  `json:"model"`
	Ms      float64 `json:"ms"`
	WaitMs  float64 `json:"waitMs"`
	Outcome string  `json:"outcome"`
}

// msgAutoSelectionRows is the Context popover's Auto selection section: per
// pick the model that picked and how long the reply waited, or that it went
// on without the pick (Discord: jujuxia).
func msgAutoSelectionRows(m *api.Message) []msgDetailRow {
	var v struct {
		Tools  *msgAutoPick `json:"tools"`
		Skills *msgAutoPick `json:"skills"`
	}
	msgMeta(m, "autoSelection", &v)
	secs := func(ms float64) string {
		s := strconv.FormatFloat(ms/1000, 'f', 1, 64)
		return strings.TrimSuffix(s, ".0")
	}
	var out []msgDetailRow
	add := func(label string, pk *msgAutoPick) {
		if pk == nil {
			return
		}
		var how string
		switch pk.Outcome {
		case "timeout":
			how = i18n.T("chat.autoSelection.timedOut", "No answer in {{s}}s", "s", secs(max(pk.WaitMs, pk.Ms)))
		case "failed":
			how = i18n.T("chat.autoSelection.failed", "Failed")
		default:
			how = i18n.T("chat.autoSelection.seconds", "{{s}}s", "s", secs(pk.Ms))
		}
		if _, id, ok := strings.Cut(pk.Model, ":"); ok && id != "" {
			how = id + " · " + how
		} else if pk.Model != "" {
			how = pk.Model + " · " + how
		}
		out = append(out, msgDetailRow{label: label, value: how})
	}
	add(i18n.T("chat.autoSelection.tools", "Tools"), v.Tools)
	add(i18n.T("chat.autoSelection.skills", "Skills"), v.Skills)
	return out
}

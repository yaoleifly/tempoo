package app

// The browser page's own overlays (PreviewContainer.tsx): the guest
// context menu Alma draws in place of the web view's, the selection strip
// (GuestSelectionStrip) and the "Translating…" status pill, and the
// in-page translation they start.

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bzGuestSel is BrowserTabView's GuestSelection.
type bzGuestSel struct {
	Text string `json:"text"`
	Rect struct {
		X      float32 `json:"x"`
		Y      float32 `json:"y"`
		Width  float32 `json:"width"`
		Height float32 `json:"height"`
	} `json:"rect"`
	Viewport struct {
		Width  float32 `json:"width"`
		Height float32 `json:"height"`
	} `json:"viewport"`
}

type bzBrowserState struct {
	menu    bzMenu
	menuTab string

	page    ui.Rect // the active tab's page in the window, last frame
	pageTab string

	sel      *bzGuestSel
	selTab   string
	selKey   string // the page's report "id:seq" last read
	polling  bool
	stripW   float32
	stripH   float32
	stripWas bool

	translating bool
	trTab       string
	trX, trY    float32 // in the page

	reveal bzReveal // bz_focus.go

	hiKey   string // bz_inspect.go: what the picked-elements card lights
	hiOwner uint64 // the card that lit it

	pip      bzPipState // bz_pip.go
	composer ui.Rect    // the composer form's window rect (bz_pip.go)

	subPres presence // bz_tabs.go: the tab menu's submenu
}

var (
	bzStatesMu sync.Mutex
	bzStates   = map[*App]*bzBrowserState{}
)

func (a *App) bzS() *bzBrowserState {
	bzStatesMu.Lock()
	defer bzStatesMu.Unlock()
	z := bzStates[a]
	if z == nil {
		z = &bzBrowserState{}
		bzStates[a] = z
	}
	return z
}

// bzNotePage records where the tab's page is (bp_view.go bpPage).
func (a *App) bzNotePage(t *bpTab, page ui.Element) {
	z := a.bzS()
	z.page, z.pageTab = page.Bounds(), t.id
}

// bzBrowserOverlays draws the page's overlays and keeps the selection
// reporter polled (bp_view.go bpBrowserTab).
func (a *App) bzBrowserOverlays(c *ui.Context, p *theme.Palette, w *bpWs, t *bpTab) {
	z := a.bzS()
	if t == nil || t.url == "" {
		z.menu.close()
		z.sel = nil
		return
	}
	// The strip belongs to the active tab's page: leaving the tab takes
	// it, and the menu, away.
	if z.menuTab != t.id {
		z.menu.close()
	}
	if z.selTab != t.id {
		z.sel, z.selKey, z.selTab = nil, "", t.id
	}
	if t.view != nil && !z.polling {
		z.polling = true
		a.bzSelPoll()
	}
	area := z.page
	if z.pageTab != t.id {
		area = ui.Rect{}
	}
	z.menu.area = area
	z.menu.draw(c, p, "bz-guest-menu")
	b := a.bpS()
	showStrip := z.sel != nil && !z.menu.open && !(z.translating && z.trTab == t.id) && !b.inspecting && area.W > 0
	if showStrip {
		a.bzStrip(c, p, t, area)
	}
	z.stripWas = showStrip
	if z.translating && z.trTab == t.id && area.W > 0 {
		bzTranslatingPill(c, p, area, z.trX, z.trY)
	}
}

// ---- guest context menu ----

// bzGuestMenu replaces the web view's menu with Alma's, opened where the
// pointer is. A text field keeps the web view's (its editing items).
func (a *App) bzGuestMenu(w *bpWs, t *bpTab, e *mygo.ContextMenuEvent) bool {
	if e.Editable || a.win == nil {
		return false
	}
	pt := mygo.Screen.CursorScreenPoint()
	cb := a.win.ContentBounds()
	x, y := float32(pt.X-cb.X), float32(pt.Y-cb.Y)
	sel, img, media := e.SelectionText, e.ImageURL, e.MediaURL
	e.PreventDefault()
	a.update(func() {
		if w.active != t.id {
			return
		}
		a.bzOpenGuestMenu(t, x, y, sel, img, media)
	})
	return true
}

// bzOpenGuestMenu opens the guest menu at x, y (window coordinates).
func (a *App) bzOpenGuestMenu(t *bpTab, x, y float32, sel, img, media string) {
	z := a.bzS()
	u, title := t.url, t.title
	var items []bzMenuItem
	if strings.TrimSpace(sel) != "" {
		items = append(items, bzMenuItem{bzIFileText, i18n.T("references.scratch.addSelection", "Add selection as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "text", Payload: bzPayload("text", sel, "url", u, "title", title)})
		}})
		if msgOffersTranslation(sel, a.msgTranslateTarget()) {
			px, py := x-z.page.X, y-z.page.Y
			items = append(items, bzMenuItem{bzILanguages, i18n.T("translate.action", "Translate"), func() { a.bzTranslate(t, px, py) }})
		}
	}
	if img != "" {
		items = append(items, bzMenuItem{bzIImage, i18n.T("references.scratch.addImage", "Add image as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "image", Payload: map[string]any{"url": img}})
		}})
	}
	if media != "" {
		mt := "video/*"
		if l := strings.ToLower(media); strings.HasSuffix(l, ".mp3") || strings.HasSuffix(l, ".wav") || strings.HasSuffix(l, ".m4a") || strings.HasSuffix(l, ".ogg") || strings.HasSuffix(l, ".flac") || strings.HasSuffix(l, ".aac") {
			mt = "audio/*"
		}
		items = append(items, bzMenuItem{bzIFilm, i18n.T("references.scratch.addMedia", "Add media as a reference"), func() {
			a.bpScratch(api.BpScratchInput{Kind: "media", Payload: map[string]any{"url": media, "mediaType": mt}})
		}})
	}
	items = append(items, bzMenuItem{bzIPaperclip, i18n.T("references.scratch.addPage", "Add the whole page as a reference"), func() { a.bpAddPage(t) }})
	if v := t.view; v != nil {
		items = append(items, bzMenuItem{bpIInspect, i18n.T("browser.inspect", "Inspect"), func() { go v.Page().OpenDevTools() }})
	}
	z.menu.show(bzMenuGuest, x, y, z.page, items)
	z.menuTab = t.id
	z.sel = nil // the menu takes the strip's place
}

// bzPayload is a payload of the non-empty pairs (undefined drops out of
// Electron's JSON).
func bzPayload(kv ...string) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			m[kv[i]] = kv[i+1]
		}
	}
	return m
}

// ---- selection strip ----

// bzSelPoll reads the page's selection reports while the browser shows.
// A page without a reporter (loaded before the view had it) gets one. Only
// a selection that changed redraws: through update and bpEval each look
// built the main window twice, some thirteen times a second for as long as
// a page was open, read or not (postmortem 761).
func (a *App) bzSelPoll() {
	z := a.bzS()
	s := a.artS()
	if !s.open || s.tab != artTabPreview {
		z.polling, z.sel = false, nil
		return
	}
	t := a.bpWorkspace(s.wsID).activeTab()
	if t == nil || t.view == nil || t.view.IsDestroyed() {
		z.polling = false
		return
	}
	if z.selTab != t.id {
		z.sel, z.selKey, z.selTab = nil, "", t.id
	}
	a.bpEvalQuiet(t, bzSelPollJS(z.selKey), func(r any, err error) {
		next := 150 * time.Millisecond
		if z.selTab == t.id && err == nil {
			switch v := r.(type) {
			case string:
				a.bpEvalQuiet(t, bzSelPreload, func(any, error) {})
			case map[string]any:
				a.bzSelTake(v)
			}
		}
		if z.sel != nil {
			next = 50 * time.Millisecond // scrolling moves it: follow closely
		}
		time.AfterFunc(next, func() { a.onUI(a.bzSelPoll) })
	})
}

// bzSelTake takes a report of the page's selection, and redraws when there
// is one now or was one before.
func (a *App) bzSelTake(v map[string]any) {
	z := a.bzS()
	had := z.sel != nil
	z.selKey, _ = v["key"].(string)
	z.sel = nil
	if raw, err := json.Marshal(v["v"]); err == nil && string(raw) != "null" {
		var sel bzGuestSel
		if json.Unmarshal(raw, &sel) == nil && strings.TrimSpace(sel.Text) != "" && !a.bpS().inspecting {
			z.sel = &sel
		}
	}
	if had || z.sel != nil {
		a.redrawAll()
	}
}

// bzStrip is GuestSelectionStrip: above the selection's first line,
// centred on it, below it at the top of the pane, kept in the pane.
func (a *App) bzStrip(c *ui.Context, p *theme.Palette, t *bpTab, area ui.Rect) {
	z := a.bzS()
	sel := z.sel
	actions := a.msgSelectionActions()
	translatable := msgOffersTranslation(sel.Text, a.msgTranslateTarget())
	r := sel.Rect
	const gap = 8
	h := z.stripH
	if h <= 0 {
		h = 28
	}
	above := r.Y - gap - h
	below := r.Y + min(r.Height, 24) + gap
	top := above
	if above < 4 {
		top = min(below, max(4, area.H-h-4))
	}
	left := min(max(8, r.X+r.Width/2-z.stripW/2), max(8, area.W-z.stripW-8))
	ui.Overlay(c, func() {
		pill := tipShadow(ui.Row(c.Key("bz-strip")).Absolute().Left(area.X+left).Top(area.Y+top).AlignItems(ui.Stretch).
			Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Role(ui.RoleToolbar), p)
		if lb := pill.LayoutBounds(); lb.W > 0 {
			z.stripW, z.stripH = lb.W, lb.H
		} else {
			pill.Opacity(0) // visibility: hidden until measured
			c.Invalidate()
		}
		// animate-in fade-in zoom-in-95 duration-150, as it mounts.
		if !z.stripWas {
			pill.Jump("bz-in", 0)
		}
		v := pill.AnimateWith("bz-in", 1, radixDuration, cssEase)
		if lb := pill.LayoutBounds(); lb.W > 0 {
			sc := .95 + .05*v
			pill.TransformOrigin(.5, .5).Scale(sc, sc).Opacity(v)
		}
		first := true
		button := func(key string, icon *ui.SVG, label string) bool {
			b := ui.ButtonBase(c.Key(key)).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(label).Transition(colorFade(hoverDuration))
			if !first {
				b.BorderWidth(0, 0, 0, 1).BorderColor(p.Border)
			}
			first = false
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				ui.Icon(c, icon).Size(msgSelIcon, msgSelIcon).Shrink(0).TextColor(p.PopoverForeground)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground).NoWrap()
			})
			return b.Clicked()
		}
		pill.Children(func() {
			if button("scratch", bzIPaperclip, i18n.T("references.scratch.add", "Add as reference")) {
				z.sel = nil
				a.bpScratch(api.BpScratchInput{Kind: "text", Payload: bzPayload("text", sel.Text, "url", t.url, "title", t.title)})
			}
			if translatable && button("translate", bzILanguages, i18n.T("translate.action", "Translate")) {
				z.sel = nil
				a.bzTranslate(t, r.X, r.Y)
			}
			for i, act := range actions {
				if button(fmt.Sprintf("act-%d", i), bzIMessageSquareQuote, act.label) {
					z.sel = nil
					text := msgQuickAsk(act.prompt, sel.Text)
					if src := bzSelSource(t); src != "" {
						text += "\n\n— " + src
					}
					a.msgQuickSend(a.current, text)
				}
			}
		})
	})
}

// bzSelSource is selectionSource: "title — url", or the url.
func bzSelSource(t *bpTab) string {
	if t.url == "" {
		return ""
	}
	if title := strings.TrimSpace(t.title); title != "" {
		return title + " — " + t.url
	}
	return t.url
}

// ---- translation ----

// bzTranslate is translateGuestSelection: the page's translator stages
// the selection, the server translates its segments, and the page writes
// them where the text stood. x, y is where the status pill goes.
func (a *App) bzTranslate(t *bpTab, x, y float32) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	z := a.bzS()
	a.bpEval(t, bzTranslatePrepareJS(), func(r any, err error) {
		m, ok := r.(map[string]any)
		if err != nil || !ok {
			return
		}
		jobID, _ := m["jobId"].(string)
		var segs []string
		if raw, ok := m["segments"].([]any); ok {
			for _, s := range raw {
				str, _ := s.(string)
				segs = append(segs, str)
			}
		}
		if jobID == "" || len(segs) == 0 {
			return
		}
		z.translating, z.trTab, z.trX, z.trY = true, t.id, x, y
		target := msgTargetLanguageName(a.msgTranslateTarget())
		go func() {
			out, err := client.MsgTranslateSegments(ctx, segs, target)
			a.update(func() {
				if err == nil && len(out) != len(segs) {
					err = fmt.Errorf("%s", i18n.T("translate.failed", "Could not translate — try again."))
				}
				if err != nil {
					a.bpEval(t, bzTranslateCancelJS(jobID), func(any, error) {})
					z.translating = false
					msg := msgErrText(err)
					if msg == "" {
						msg = i18n.T("translate.failed", "Could not translate — try again.")
					}
					a.showError(msg)
					return
				}
				a.bpEval(t, bzTranslateApplyJS(jobID, out), func(any, error) { z.translating = false })
			})
		}()
	})
}

// bzTranslatingPill is the role="status" pill: flex items-center gap-1.5
// rounded-md border bg-popover px-2 py-1 text-xs text-muted-foreground
// shadow-md, a spinning Loader2 size-3, at min(x, W-120), min(y, H-32).
func bzTranslatingPill(c *ui.Context, p *theme.Palette, area ui.Rect, x, y float32) {
	left := min(x, max(0, area.W-120))
	top := min(y, max(0, area.H-32))
	ui.Overlay(c, func() {
		tipShadow(ui.Row(c.Key("bz-translating")).Absolute().Left(area.X+left).Top(area.Y+top).AlignItems(ui.Center).Gap(4.875).
			Padding(3.25, 6.5).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Role(ui.RoleStatus), p).Children(func() {
			ic := ui.Icon(c.Key("spin"), bzILoader2).Size(9.75, 9.75).TextColor(p.MutedForeground)
			ic.TransformOrigin(.5, .5).Spinning("spin", time.Second)
			ui.Text(c, i18n.T("translate.busy", "Translating…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
		})
	})
}

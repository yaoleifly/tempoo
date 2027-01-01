package app

// The legacy artifact panel (ArtifactPanel.tsx with ArtifactPanelContext,
// ArtifactTabs and ArtifactContent): inline artifacts parsed out of
// assistant messages open here, to the left of the workspace dock. Its
// width is settings.ui.artifactPanelWidth, shared with the dock.

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	apMinWidth     = 300 // ARTIFACT_PANEL_DEFAULTS.minWidth
	apDefaultWidth = 420 // ARTIFACT_PANEL_DEFAULTS.defaultWidth
	apWidthDur     = 200 * time.Millisecond
	apCopiedFor    = 1500 * time.Millisecond
)

// apArtifact is Artifact.
type apArtifact struct {
	id, typ, title, lang, content, msgID string
	streaming                            bool
	plain                                bool // ZipPreview's shiki block: no gutter, p-2
}

// apState is ArtifactPanelContext plus the panel's own state.
type apState struct {
	arts     []*apArtifact
	byID     map[string]*apArtifact
	active   string
	open     bool
	mode     string // "preview" | "code"
	shown    bool   // hasShownPreview
	width    float32
	widthSet bool
	widthAt  time.Time // the last local width change (the settings-sync guard)
	resizing bool
	rStartW  float32
	rDX      float32
	full     bool
	back     *apBack // what a chat's diagram opened full screen over
	copiedAt time.Time
	thread    string
	wasShown  bool
	rendered  float32
	target    float32
	animating bool

	code    map[string]*apCodeCache
	webs    map[string]*apWeb
	views   map[string]*apViewState
	script  map[string]*apScriptRun
	pv      *apPrev // the Files tab's open preview (ap_preview.go)
	pvDrawn bool    // a frame built it (apPrevSweep)
	vids    map[string]*cvVid // the chat's inline videos (cv_video.go)

	fullWeb  *apWeb // a video page full screen over the window (cv_vidfull.go)
	fullKept bool   // the window was full screen before it
}

// apBack is what the panel showed before a chat's diagram opened full
// screen over it: leaving it goes back there, not to the side panel.
type apBack struct {
	open         bool
	active, mode string
	added        string // the diagram's artifact, when the panel did not have it
}

// apViewState is a renderer's zoom and pan.
type apViewState struct {
	zoom, panX, panY float32
	svgZoom          float32
}

var (
	apStatesMu sync.Mutex
	apStates   = map[*App]*apState{}
)

func (a *App) apS() *apState {
	a = a.artHost() // a side chat's own App shares its page's panel
	apStatesMu.Lock()
	defer apStatesMu.Unlock()
	s := apStates[a]
	if s == nil {
		s = &apState{mode: "preview", width: apDefaultWidth, byID: map[string]*apArtifact{},
			code: map[string]*apCodeCache{}, webs: map[string]*apWeb{}, views: map[string]*apViewState{},
			script: map[string]*apScriptRun{}}
		apStates[a] = s
	}
	return s
}

func (s *apState) view(id string) *apViewState {
	v := s.views[id]
	if v == nil {
		v = &apViewState{zoom: 1, svgZoom: 1}
		s.views[id] = v
	}
	return v
}

// apPanelW is the panel's width in the window's row: 0 while it is closed
// or fullscreen (artPanelW).
func (a *App) apPanelW() float32 {
	s := a.apS()
	if !s.open || len(s.arts) == 0 || s.full {
		return 0
	}
	return s.rendered
}

// apPanelAnimating reports whether the Artifact panel's width is mid-slide.
func (a *App) apPanelAnimating() bool {
	apStatesMu.Lock()
	s := apStates[a]
	apStatesMu.Unlock()
	return s != nil && s.animating
}

// apUpsert is addArtifact: replace by id, else append.
func (s *apState) upsert(art apArtifact) *apArtifact {
	if cur := s.byID[art.id]; cur != nil {
		if cur.content != art.content || cur.title != art.title || cur.streaming != art.streaming || cur.typ != art.typ || cur.lang != art.lang {
			*cur = art
		}
		return cur
	}
	n := art
	s.arts = append(s.arts, &n)
	s.byID[n.id] = &n
	return &n
}

// apAddArtifacts is addArtifacts: the message card registers what it
// parsed, which updates an open artifact while it streams.
func (a *App) apAddArtifacts(arts []msgArtifact, streamID, msgID string) {
	if len(arts) == 0 {
		return
	}
	s := a.apS()
	a.apThreadSync(s)
	for i := range arts {
		m := &arts[i]
		s.upsert(apArtifact{id: m.id, typ: m.typ, title: m.title, lang: m.lang, content: m.content, msgID: msgID, streaming: m.id == streamID})
	}
}

// apOpenArtifact is openArtifact: add, activate, open, code view.
func (a *App) apOpenArtifact(art apArtifact) {
	s := a.apS()
	a.apThreadSync(s)
	s.upsert(art)
	s.active = art.id
	s.open = true
	s.mode = "code"
	s.back = nil
}

// apOpenMsgArtifact opens an inline indicator's artifact.
func (a *App) apOpenMsgArtifact(m *msgArtifact) {
	s := a.apS()
	art := apArtifact{id: m.id, typ: m.typ, title: m.title, lang: m.lang, content: m.content}
	if cur := s.byID[m.id]; cur != nil {
		art.msgID, art.streaming = cur.msgID, cur.streaming
	}
	a.apOpenArtifact(art)
}

// apExpandMermaid opens a chat's diagram full screen, in one step
// (X: @4swYgvF1v935664). MermaidBlock's handleExpand opened it in the side
// panel, where it was no larger than in the chat.
func (a *App) apExpandMermaid(code string) {
	s := a.apS()
	a.apThreadSync(s)
	id := "mermaid-inline-" + apHashCode(code)
	back := &apBack{open: s.open, active: s.active, mode: s.mode}
	if s.byID[id] == nil {
		back.added = id
	}
	a.apOpenArtifact(apArtifact{id: id, typ: "mermaid", title: i18n.T("artifact.types.mermaid", "Mermaid Diagram"), lang: "mermaid", content: code})
	*s.view(id) = apViewState{zoom: 1, svgZoom: 1}
	s.mode, s.full, s.back = "preview", true, back
}

// apLeaveFull leaves the full screen view, for Escape and Close, and
// reports whether there was one.
func (a *App) apLeaveFull() bool {
	s := a.apS()
	if !s.full || !s.open || len(s.arts) == 0 {
		return false
	}
	back := s.back
	s.full, s.back = false, nil
	if back != nil {
		if back.added != "" {
			a.apRemove(back.added)
		}
		s.open, s.active, s.mode = back.open, back.active, back.mode
	}
	return true
}

// apHashCode is mermaid-block's djb2-xor hash in base 36.
func apHashCode(s string) string {
	var h int32 = 5381
	for _, r := range s {
		// charCodeAt walks UTF-16 units.
		if r >= 0x10000 {
			r -= 0x10000
			h = (h * 33) ^ int32(0xD800+(r>>10))
			h = (h * 33) ^ int32(0xDC00+(r&0x3FF))
			continue
		}
		h = (h * 33) ^ int32(r)
	}
	u := uint32(h)
	if u == 0 {
		return "0"
	}
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	var b []byte
	for u > 0 {
		b = append([]byte{digits[u%36]}, b...)
		u /= 36
	}
	return string(b)
}

// apRemove is removeArtifact.
func (a *App) apRemove(id string) {
	s := a.apS()
	for i, art := range s.arts {
		if art.id == id {
			s.arts = append(s.arts[:i:i], s.arts[i+1:]...)
			break
		}
	}
	delete(s.byID, id)
	delete(s.views, id)
	delete(s.code, id)
	if s.active == id {
		s.active = ""
	}
	a.apDropRuntime(s, id)
}

// apClear is clearArtifacts: switching threads closes the panel.
func (a *App) apClear(s *apState) {
	for id := range s.byID {
		a.apDropRuntime(s, id)
	}
	s.arts, s.byID = nil, map[string]*apArtifact{}
	s.active, s.open, s.shown, s.full, s.back = "", false, false, false, nil
	s.views, s.code = map[string]*apViewState{}, map[string]*apCodeCache{}
}

// apDropRuntime tears down an artifact's web views and running script.
func (a *App) apDropRuntime(s *apState, id string) {
	for k, w := range s.webs {
		if strings.HasPrefix(k, id+"|") {
			w.destroy()
			delete(s.webs, k)
		}
	}
	if r := s.script[id]; r != nil {
		r.stop(a)
		delete(s.script, id)
	}
	delete(s.code, id)
	delete(apSvgCaches, id)
	delete(apMermaidCaches, id)
}

func (a *App) apThreadSync(s *apState) {
	a = a.artHost() // apS: a side chat's thread is not the page's
	if s.thread != a.current {
		if s.thread != "" || len(s.arts) > 0 {
			a.apClear(s)
		}
		s.thread = a.current
	}
}

func (s *apState) activeArt() *apArtifact {
	if a := s.byID[s.active]; a != nil {
		return a
	}
	if len(s.arts) > 0 {
		s.active = s.arts[0].id
		return s.arts[0]
	}
	return nil
}

// apSyncWidth follows settings.ui.artifactPanelWidth, except while
// resizing or within 500ms of a local change.
func (a *App) apSyncWidth(s *apState) {
	if a.settingsTree == nil || s.resizing || time.Since(s.widthAt) < 500*time.Millisecond {
		return
	}
	if u, ok := a.settingsTree["ui"].(map[string]any); ok {
		if w, ok := u["artifactPanelWidth"].(float64); ok && w > 0 && (float32(w)-s.width > 1 || s.width-float32(w) > 1) {
			s.width = float32(w)
		}
	}
}

func (a *App) apSaveWidth(w float32) {
	s := a.apS()
	s.widthAt = time.Now()
	if a.settingsTree != nil {
		u, _ := a.settingsTree["ui"].(map[string]any)
		if u != nil {
			if cur, ok := u["artifactPanelWidth"].(float64); ok && float32(cur) == w {
				return
			}
			u["artifactPanelWidth"] = float64(w)
		}
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(artCtx(a), map[string]any{"ui": map[string]any{"artifactPanelWidth": w}}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// apMaxWidth is maxDockWidth.
func (a *App) apMaxWidth(winW float32) float32 {
	side := float32(0)
	if a.sidebarShown {
		side = a.sbLaidW()
	}
	return max(320, winW-side)
}

type (
	apWidthKey struct{}
	apTipKey   struct{}
)

// apPanel is the panel in the window's row, before the dock. Fullscreen,
// it is drawn by apFullscreen over the whole window instead.
func (a *App) apPanel(c *ui.Context, p *theme.Palette) {
	s := a.apS()
	wasAnimating := s.animating
	a.apThreadSync(s)
	a.apSyncWidth(s)
	shown := s.open && len(s.arts) > 0
	if !shown || s.full {
		s.rendered, s.target, s.animating = 0, 0, false
		s.wasShown = shown
		if wasAnimating {
			c.Invalidate()
		}
		return
	}
	winW, _ := c.Size()
	maxW := a.apMaxWidth(winW)
	if s.width > maxW && !s.resizing {
		s.width = maxW // the width-clamp effect
	}
	target := min(max(s.width, apMinWidth), maxW)
	box := ui.Column(c.Key("ap-panel"))
	var w float32
	if s.resizing || !s.wasShown {
		w = box.Jump(apWidthKey{}, target)
	} else {
		w = box.AnimateWith(apWidthKey{}, target, apWidthDur, twDefault)
	}
	s.wasShown = true
	s.rendered = w
	s.target = target
	s.animating = !s.resizing && !box.Settled(apWidthKey{})
	if wasAnimating && !s.animating {
		c.Invalidate()
	}
	if qq2006On() {
		box.Width(w).FillHeight().Shrink(0).Clip().Background(ui.Transparent).BorderWidth(0)
	} else {
		box.Width(w).FillHeight().Shrink(0).Clip().Background(p.Background).BorderWidth(0, 0, 0, 1).BorderColor(p.Border.Alpha(0.5))
	}
	box.Children(func() {
		if qq2006On() {
			title := i18n.T("artifactsUi.title", "Artifact")
			if art := s.activeArt(); art != nil && art.title != "" {
				title = art.title
			}
			a.qq2006SideWindow(c, p, "qq-ap", title, false, nil, func() { s.open = false }, func() {
				qq2006BevelWell(ui.Column(c.Key("qq-ap-well")).Grow(1).FillWidth().MinHeight(0).Margin(4).Clip(), qqC.white).Children(func() {
					a.apBody(c, p, s, false)
				})
			})
		} else {
			a.apBody(c, p, s, false)
		}
		a.apResize(c, p, s, maxW)
	})
}

// apFullscreen is the fixed inset-0 z-[110] panel, over the sidebar and
// the dock, under the toasts and the window controls.
func (a *App) apFullscreen(c *ui.Context, p *theme.Palette) {
	s := a.apS()
	if !s.full || !s.open || len(s.arts) == 0 {
		return
	}
	ui.Column(c.Key("ap-full")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Background).Children(func() {
		a.apBody(c, p, s, true)
	})
}

func (a *App) apBody(c *ui.Context, p *theme.Palette, s *apState, full bool) {
	art := s.activeArt()
	a.apHeader(c, p, s, art, full)
	if len(s.arts) > 1 && s.back == nil {
		a.apTabs(c, p, s)
	}
	ui.Column(c.Key("ap-content")).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
		if art != nil {
			a.apContent(c, p, s, art)
		}
	})
}

// apResize is the w-1 strip at the left edge.
func (a *App) apResize(c *ui.Context, p *theme.Palette, s *apState, maxW float32) {
	h := ui.Box(c.Key("ap-resize")).Absolute().Left(0).Top(0).Bottom(0).Width(3.25).Cursor(ui.CursorResizeColumn)
	bg := ui.Color{}
	if h.Hovered() || s.resizing {
		bg = p.Primary.Alpha(0.2)
	}
	h.Background(fadeColor(h, "bg", bg, hoverDuration))
	if dx, _, ok := h.Dragged(); ok {
		if !s.resizing {
			s.resizing = true
			s.rStartW, s.rDX = min(max(s.width, apMinWidth), maxW), 0
		}
		s.rDX += dx
		s.width = min(maxW, max(apMinWidth, s.rStartW-s.rDX))
		s.widthAt = time.Now()
	}
	if _, _, ended := h.DragEnded(); ended && s.resizing {
		s.resizing = false
		a.apSaveWidth(s.width)
	}
}

// apHeader is the min-h-12 header: title, the preview/code toggle, copy,
// download, fullscreen and close.
func (a *App) apHeader(c *ui.Context, p *theme.Palette, s *apState, art *apArtifact, full bool) {
	mac := runtime.GOOS == "darwin"
	row := ui.Row(c.Key("ap-head")).MinHeight(39).Padding(6.5, 9.75).Gap(9.75).AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Shrink(0).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5))
	if !gwmBareCorner() {
		row.PaddingEnd(84.5) // windowChromeRightPadding: 6.5rem for the window controls
	}
	if full {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Row(c).Gap(9.75).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(52).Clip().Children(func() {
			if full && mac {
				// The traffic lights sit here (WindowControls pl-2): 58.5,
				// further on macOS 26 where they are larger (tl_balls.go).
				ui.Box(c).Width(float32(tlGeometry().end())).Height(13).Shrink(0)
			}
			title := i18n.T("artifact.panel.title", "Artifact")
			if art != nil && art.title != "" {
				title = art.title
			}
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).
				NoWrap().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Shrink(0).Children(func() {
			modeRow := ui.Row(c.Key("ap-mode")).AlignItems(ui.Center).Border(1, p.Border).Radius(radiusMd).Padding(1.625).Margin(0, 6.5, 0, 0)
			modePill := mcBeginPill(modeRow, radiusMd-1, p.Secondary, false)
			modeRow.Children(func() {
				glide := glideOn()
				prevOn := s.mode == "preview"
				prevFg := ui.Color{}
				if prevOn && glide {
					prevFg = p.SecondaryFg
				}
				pb := a.apIconBtn(c.Key("ap-m-prev"), p, apIEye, i18n.T("artifact.viewMode.preview", "Preview"), prevOn && !glide, prevFg)
				if prevOn && glide {
					pb.Background(ui.Transparent)
				}
				modePill.item(pb, prevOn)
				if pb.Clicked() {
					s.mode = "preview"
				}
				codeOn := s.mode == "code"
				codeFg := ui.Color{}
				if codeOn && glide {
					codeFg = p.SecondaryFg
				}
				cb := a.apIconBtn(c.Key("ap-m-code"), p, apICode2, i18n.T("artifact.viewMode.code", "Code"), codeOn && !glide, codeFg)
				if codeOn && glide {
					cb.Background(ui.Transparent)
				}
				modePill.item(cb, codeOn)
				if cb.Clicked() {
					s.mode = "code"
				}
			})
			modePill.end(c, modeRow)
			copied := !s.copiedAt.IsZero() && c.Now().Sub(s.copiedAt) < apCopiedFor
			if copied {
				c.After(apCopiedFor - c.Now().Sub(s.copiedAt))
			}
			icon, fg := apICopy, ui.Color{}
			if copied {
				icon, fg = apICheck, ui.Hex("#709476")
				if p.Dark {
					fg = ui.Hex("#9ac3a4")
				}
			}
			if a.apIconBtn(c.Key("ap-copy"), p, icon, i18n.T("artifact.actions.copy", "Copy"), false, fg).Clicked() && art != nil {
				c.WriteClipboard(art.content)
				s.copiedAt = c.Now()
			}
			if a.apIconBtn(c.Key("ap-dl"), p, apIDownload, i18n.T("artifact.actions.download", "Download"), false, ui.Color{}).Clicked() && art != nil {
				a.apDownload(art)
			}
			fsIcon, fsLabel := apIMaximize2, i18n.T("artifact.actions.fullscreen", "Fullscreen")
			if s.full {
				fsIcon, fsLabel = apIMinimize2, i18n.T("artifact.actions.exitFullscreen", "Exit fullscreen")
			}
			if a.apIconBtn(c.Key("ap-fs"), p, fsIcon, fsLabel, false, ui.Color{}).Clicked() {
				s.full, s.back = !s.full, nil
			}
			if a.apIconBtn(c.Key("ap-close"), p, gwmPanelCloseIcon(!gwmBareCorner(), apIX), i18n.T("common.close", "Close"), false, ui.Color{}).Clicked() {
				if s.back == nil || !a.apLeaveFull() {
					s.open, s.full = false, false
				}
			}
			if !gwmBareCorner() {
				gwmCtlDivider(c, p) // apart from the window's own close
			}
		})
	})
}

// apIconBtn is Button size="icon-xs", ghost (hover:bg-muted/50) or, when
// on, secondary, with a size-3.5 icon and a tooltip.
func (a *App) apIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, on bool, fg ui.Color) ui.Element {
	b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	hov := b.Hovered()
	var bg ui.Color
	switch {
	case on && hov:
		bg = p.Secondary.Alpha(0.8)
	case on:
		bg = p.Secondary
	case hov:
		bg = p.Muted.Alpha(0.5)
	}
	if fg == (ui.Color{}) {
		fg = p.Foreground
		if on {
			fg = p.SecondaryFg
		}
	}
	mgPress(b, .9, b.Pressed())
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	b.Children(func() { mcIconSwap(c, "ap-ic", icon, 11.375, fg, 0, 0, 0) })
	apTip(c, p, b, label) // every frame, so its exit plays (mr_tips.go)
	return b
}

var apTipShown = map[string]time.Time{}

// apTip is TooltipContent (side top, sideOffset 6): bg-popover, border,
// px-3 py-1.5 text-xs, fading and zooming in from 95% over 150ms.
func apTip(c *ui.Context, p *theme.Palette, anchor ui.Element, label string) {
	mrTipBase(c, anchor, "ap:"+label, 0.5, 1, 0, slide, func(tip ui.Element) { // mr_tips.go: enter and exit
		tipShadow(tip.AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		tip.Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
		})
	})
}

var apFileSafe = lazyre.New(`[^a-zA-Z0-9]`)

// apDownload is handleDownload: a save dialog for title.ext.
func (a *App) apDownload(art *apArtifact) {
	ext := map[string]string{"html": "html", "react": "tsx", "svg": "svg", "mermaid": "mmd", "markdown": "md"}[art.typ]
	if art.typ == "code" {
		ext = art.lang
		if ext == "" {
			ext = "txt"
		}
	}
	if ext == "" {
		ext = "txt"
	}
	name := strings.ToLower(apFileSafe.ReplaceAllString(art.title, "_")) + "." + ext
	data := []byte(art.content)
	win := a.win
	if win == nil {
		return
	}
	go func() {
		dir, _ := os.UserHomeDir()
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, DefaultPath: filepath.Join(dir, "Downloads", name)})
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// apTabs is ArtifactTabs.
func (a *App) apTabs(c *ui.Context, p *theme.Palette, s *apState) {
	ui.ScrollHorizontal(c.Key("ap-tabs")).Scrollbars(false).Shrink(0).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		ui.Row(c).Gap(1.625).Padding(3.25, 6.5).AlignItems(ui.Center).Children(func() {
			for _, art := range s.arts {
				art := art
				kc := c.Key("tab:" + art.id)
				active := art.id == s.active
				t := ui.Row(kc).Gap(4.875).Padding(3.25, 6.5).Radius(radiusMd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				hov := t.Hovered()
				var bg ui.Color
				switch {
				case active:
					bg = p.Muted
				case hov:
					bg = p.Muted.Alpha(0.5)
				}
				t.Background(fadeColor(t, "bg", bg, hoverDuration))
				closed := false
				t.Children(func() {
					ui.Icon(kc, msgArtIcon(art.typ)).Size(9.75, 9.75).Shrink(0).TextColor(p.MutedForeground)
					ui.Text(kc, art.title).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).NoWrap().Ellipsis("…").MaxWidth(81.25)
					x := ui.ButtonBase(kc.Key("x")).Size(13, 13).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
						Label(i18n.T("common.close", "Close"))
					op := float32(0)
					switch {
					case hov:
						op = 1
					case active:
						op = 0.5
					}
					x.Opacity(fadeValue(x, "op", op, hoverDuration))
					if x.Hovered() {
						x.Background(p.MutedForeground.Alpha(0.2))
					}
					x.Children(func() { ui.Icon(kc, apIX).Size(8.125, 8.125).TextColor(p.Foreground) })
					if x.Clicked() {
						closed = true
					}
				})
				if closed {
					// handleCloseTab
					last := len(s.arts) <= 1
					a.apRemove(art.id)
					if last {
						s.open = false
					}
					return
				}
				if t.Clicked() {
					s.active = art.id
				}
			}
		})
	})
}

// apContent is ArtifactContent: the code view always built, the preview
// built once it has been shown and kept (hidden) after.
func (a *App) apContent(c *ui.Context, p *theme.Palette, s *apState, art *apArtifact) {
	if s.mode == "preview" {
		s.shown = true
	}
	host := ui.Column(c.Key("ap-body")).Grow(1).FillWidth().MinHeight(0)
	if s.mode == "code" || (art.typ != "html" && art.typ != "react") {
		mcContentSwap(c, host, art.id+":"+s.mode)
	}
	host.Children(func() {
		if s.mode == "code" {
			a.apCodeRenderer(c.Key("ap-code:"+art.id), p, s, art)
			return
		}
		ui.Column(c.Key("ap-prev:" + art.id)).Grow(1).FillWidth().MinHeight(0).Children(func() {
			switch art.typ {
			case "html", "react":
				a.apWebRenderer(c, p, s, art)
			case "mermaid":
				a.apMermaidRenderer(c, p, s, art)
			case "svg":
				a.apSvgRenderer(c, p, s, art)
			case "script":
				a.apScriptRenderer(c, p, s, art)
			default:
				a.apCodeRenderer(c.Key("ap-code-prev:"+art.id), p, s, art)
			}
		})
	})
}

// apLoading is LoadingFallback: a size-6 spinner in the middle.
func apLoading(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ic := ui.Icon(c.Key("ap-spin"), apILoader2).Size(19.5, 19.5).TextColor(p.MutedForeground)
		ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
	})
}

// apErrorState is the renderers' size-8 AlertCircle over the message.
func apErrorState(c *ui.Context, p *theme.Palette, msg string) {
	ui.Column(c).Grow(1).FillWidth().Padding(13).Gap(6.5).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Icon(c, apIAlertCircle).Size(26, 26).TextColor(p.Destructive)
		ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).TextAlign(ui.Center).MaxWidth(364)
	})
}

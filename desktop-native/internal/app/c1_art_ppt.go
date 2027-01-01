package app

// The pptx preview's live parts (PptxPreview.tsx): the deck refreshes when
// the agent checkpoints a slide (keeping the pages on screen and
// re-rendering only the changed one), the "N pages ready" pill, the layers
// list of the structured model, and design mode, which picks an element or
// a region of the slide and sends the change to Alma.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// c1ArtPptRegionDrag is REGION_DRAG_THRESHOLD_PX.
const c1ArtPptRegionDrag = 4

// c1ArtPptRegion is a slide region, in inches.
type c1ArtPptRegion struct{ x, y, w, h float64 }

type c1ArtPptState struct {
	// ovFrame is the frame the design overlay was last drawn in.
	ovFrame uint64
	// revision is selectFile's and the checkpoints' bump (c1_art_stream.go).
	revision int

	pv       *apPrev // the preview these belong to
	session  string  // previewSessionId
	seenRev  int
	seenSeq  int
	rseq     int // the refresh in flight
	model    *api.C1PresentationModel
	stageW   float32
	lastCur  int
	design   bool
	layers   bool
	layPres  presence
	formPres presence
	sel      string // the selected element's id
	region   *c1ArtPptRegion
	note     string
	focus    bool

	refreshing bool

	// the marquee drag, in the overlay's DIPs
	dragOn, dragMoved bool
	dragX, dragY      float32
	dragRegion        *c1ArtPptRegion
}

func (a *App) c1ArtPpt() *c1ArtPptState { return &a.c1Art().ppt }

// c1ArtPptSync runs at the top of apPptView: a new preview fetches its
// model; a checkpoint or a watcher reload refreshes the deck in place.
func (a *App) c1ArtPptSync(pv *apPrev) {
	st := a.c1ArtPpt()
	a.e1PptSeen() // e1_ppt.go: the preview is mounted
	s := a.artS()
	if st.pv != pv {
		*st = c1ArtPptState{revision: st.revision, pv: pv, seenRev: st.revision, seenSeq: s.files.view.seq,
			session: "c1ppt-" + strconv.FormatInt(time.Now().UnixNano(), 36)}
		a.c1ArtPptFetchModel(pv, s.wsID)
		return
	}
	if pv.loading || (st.seenRev == st.revision && st.seenSeq == s.files.view.seq) {
		return
	}
	st.seenRev, st.seenSeq = st.revision, s.files.view.seq
	pp := pv.ppt
	if pp == nil || len(pp.slides) == 0 {
		// The text fallback has nothing to keep: load the deck again.
		a.apS().pv = nil
		return
	}
	st.rseq++
	st.refreshing = true
	slideID := ""
	if pr := a.c1ArtPptProgress(pv); pr != nil {
		slideID = pr.slideID
	}
	go a.c1ArtPptRefresh(s.cl(a), pv, s.wsID, st.rseq, st.session, slideID)
}

// c1ArtPptProgress is the presentation progress for this deck, if any.
func (a *App) c1ArtPptProgress(pv *apPrev) *c1ArtPresProgress {
	pr := a.c1Art().stream.progress
	if pr == nil || pr.outputPath == "" {
		return nil
	}
	if a.c1ArtStreamPath(a.artS(), pr.outputPath) != pv.path {
		return nil
	}
	return pr
}

func (a *App) c1ArtPptGenerating() bool {
	return a.current != "" && a.generating[a.current]
}

func (a *App) c1ArtPptFetchModel(pv *apPrev, ws string) {
	cl := a.artCl() // a remote herdr pane's deck is on its computer
	if cl == nil || ws == "" {
		return
	}
	presID := ""
	if pr := a.c1ArtPptProgress(pv); pr != nil {
		presID = pr.presentationID
	}
	path, ext := pv.path, c1ArtIsAbs(pv.path)
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		m, err := cl.C1PresentationModel(ctx, ws, path, ext, presID)
		if err != nil {
			return // the model is optional: no layers, no design mode
		}
		a.update(func() {
			if st := a.c1ArtPpt(); st.pv == pv {
				st.model = m
			}
		})
	}()
}

// c1ArtPptRefresh re-renders the deck while its pages stay on screen: only
// the checkpoint's slide when the model knows it, else every page.
// cl is the deck's computer's client: a remote herdr pane's, else this one's.
func (a *App) c1ArtPptRefresh(cl *api.Client, pv *apPrev, ws string, rseq int, session, slideID string) {
	if cl == nil {
		return
	}
	ctx, cancel := context.WithTimeout(artCtx(a), 160*time.Second)
	defer cancel()
	path, ext := pv.path, c1ArtIsAbs(pv.path)
	presID := ""
	if pr := a.c1ArtPptProgress(pv); pr != nil {
		presID = pr.presentationID
	}
	var model *api.C1PresentationModel
	target := -1
	if slideID != "" {
		model, _ = cl.C1PresentationModel(ctx, ws, path, ext, presID)
		if model != nil {
			for i := range model.Slides {
				if model.Slides[i].ID == slideID {
					target = i
					break
				}
			}
		}
	}
	done := func(fn func(st *c1ArtPptState, pp *apPpt)) {
		a.update(func() {
			st := a.c1ArtPpt()
			if st.pv != pv || st.rseq != rseq || pv.ppt == nil {
				return
			}
			fn(st, pv.ppt)
		})
	}
	res, err := cl.C1PresentationPreview(ctx, ws, path, ext, target, session)
	if err != nil {
		// Keep the previous preview after a failed refresh.
		done(func(st *c1ArtPptState, _ *apPpt) { st.refreshing = false })
		return
	}
	imgs := make([]ui.ImageSource, len(res.ImagePaths))
	for i, ip := range res.ImagePaths {
		b, err := cl.ArtFetchBytes(ctx, cl.ArtExternalBinaryURL(ip), 64<<20)
		if err != nil {
			continue
		}
		if img, err := ui.DecodeImage(b); err == nil {
			releaseBitmapPixels(img)
			imgs[i] = img
		}
	}
	if model == nil {
		model, _ = cl.C1PresentationModel(ctx, ws, path, ext, presID)
	}
	done(func(st *c1ArtPptState, pp *apPpt) {
		st.refreshing = false
		if model != nil {
			st.model = model
		}
		if target >= 0 && len(imgs) > 0 {
			n := max(res.SlideCount, target+1)
			slides := make([]ui.ImageSource, n)
			copy(slides, pp.slides)
			if imgs[0] != nil {
				slides[target] = imgs[0]
			}
			pp.slides, pp.n = slides, n
		} else if len(imgs) > 0 {
			for i := range imgs {
				if imgs[i] == nil && i < len(pp.slides) {
					imgs[i] = pp.slides[i]
				}
			}
			pp.slides, pp.n = imgs, len(imgs)
		}
		changed := target
		if changed < 0 && slideID != "" && model != nil {
			for i := range model.Slides {
				if model.Slides[i].ID == slideID {
					changed = i
				}
			}
		}
		if changed >= 0 && changed < pp.n {
			pp.cur = changed
		} else {
			pp.cur = min(pp.cur, max(0, pp.n-1))
		}
	})
}

// c1ArtPptSlide is presentationModel.slides[currentSlide].
func (st *c1ArtPptState) slide(cur int) *api.C1PresentationSlide {
	if st.model == nil || cur < 0 || cur >= len(st.model.Slides) {
		return nil
	}
	return &st.model.Slides[cur]
}

func (st *c1ArtPptState) slideW() float64 {
	if st.model != nil && st.model.Layout == "standard" {
		return 10
	}
	return 13.333
}

func (st *c1ArtPptState) clearPick() {
	st.sel, st.region, st.note = "", nil, ""
}

func (st *c1ArtPptState) element(cur int, id string) *api.C1PresentationElement {
	sl := st.slide(cur)
	if sl == nil || id == "" {
		return nil
	}
	for i := range sl.Elements {
		if sl.Elements[i].ID == id {
			return &sl.Elements[i]
		}
	}
	return nil
}

// ---- the head's pill ----

// c1ArtPptPill is the head's "N pages ready" / "Updating page N" pill.
func (a *App) c1ArtPptPill(c *ui.Context, p *theme.Palette, pv *apPrev, total int) {
	st := a.c1ArtPpt()
	if st.pv != pv || (!a.c1ArtPptGenerating() && !st.refreshing) {
		return
	}
	cur := 0
	if pv.ppt != nil {
		cur = pv.ppt.cur
	}
	var label string
	if st.refreshing {
		label = "Updating page " + strconv.Itoa(cur+1)
	} else {
		n := total
		if pr := a.c1ArtPptProgress(pv); pr != nil && pr.slideCount > 0 {
			n = pr.slideCount
		}
		label = strconv.Itoa(n) + " pages ready"
	}
	ui.Row(c.Key("c1-ppt-pill")).Shrink(0).AlignItems(ui.Center).Gap(4.875).Padding(3.25, 6.5).Radius(999).
		Background(p.Primary.Alpha(0.1)).Children(func() {
		dot := ui.Box(c.Key("dot")).Size(4.875, 4.875).Radius(999).Background(p.Primary)
		artPaintPulse(dot) // animate-pulse: 1 to 0.5 and back over 2s
		ui.Text(c, label).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(p.Primary).NoWrap()
	})
}

// ---- the sub row: status, layers, design mode ----

// c1ArtPptSub is the sub row's content: the status on the left, the layers
// and "Freeform select" buttons on the right.
func (a *App) c1ArtPptSub(c *ui.Context, p *theme.Palette, pv *apPrev, total int) {
	st := a.c1ArtPpt()
	word := "pages"
	if total == 1 {
		word = "page"
	}
	text := strconv.Itoa(total) + " " + word
	if a.c1ArtPptGenerating() {
		text = "Generating · " + text + " ready"
	}
	ui.Row(c.Key("c1-st")).Grow(1).MinWidth(0).Gap(4.875).AlignItems(ui.Center).Children(func() {
		if st.refreshing && st.pv == pv {
			ic := ui.Icon(c, c1ArtILoader2).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", 1e9)
		}
		ui.Text(c, text).FontSize(10).LineHeight(1.5).TextColor(p.MutedForeground).SingleLine().MinWidth(0)
	})
	if st.pv != pv || st.model == nil || pv.ppt == nil {
		return
	}
	cur := pv.ppt.cur
	sl := st.slide(cur)
	ui.Row(c.Key("c1-acts")).Shrink(0).Gap(3.25).AlignItems(ui.Center).Children(func() {
		if sl != nil {
			a.c1ArtPptLayersButton(c, p, st, sl, cur)
		}
		b := ui.ButtonBase(c.Key("c1-design")).Height(22.75).Padding(0, 6.5).Gap(3.25).Radius(radiusMd).
			AlignItems(ui.Center).Border(1, p.Border.Alpha(0.7)).Background(p.Background).
			Tooltip("Click an element or drag any area, then ask Alma to change it").Label(i18n.T("artifactsUi.freeformSelect", "Freeform select"))
		fg := p.MutedForeground
		switch {
		case st.design:
			fg = p.PrimaryForeground
			b.Background(p.Primary).BorderColor(p.Primary.Alpha(0.5))
		case b.Hovered():
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, apIMousePointer2).Size(9.75, 9.75).TextColor(fg)
			ui.Text(c, i18n.T("artifactsUi.freeformSelect", "Freeform select")).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(fg).NoWrap()
		})
		if b.Clicked() {
			st.design = !st.design
			st.layers = false
			st.clearPick()
		}
	})
}

func (a *App) c1ArtPptLayersButton(c *ui.Context, p *theme.Palette, st *c1ArtPptState, sl *api.C1PresentationSlide, cur int) {
	b := ui.ButtonBase(c.Key("c1-layers")).Height(22.75).Padding(0, 6.5).Gap(3.25).Radius(radiusMd).
		AlignItems(ui.Center).Border(1, p.Border.Alpha(0.7)).Background(p.Background).
		Tooltip("Choose any element, including layers hidden behind other elements").Label("Layers")
	fg := p.MutedForeground
	if b.Hovered() || st.layers {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, c1ArtILayers3).Size(9.75, 9.75).TextColor(fg)
		ui.Text(c, strconv.Itoa(len(sl.Elements))).FontSize(10).LineHeight(1.5).TextColor(fg).NoWrap()
	})
	if b.Clicked() {
		st.layers = !st.layers
	}
	open := st.layers
	shown := st.layPres.shown(open)
	if !shown {
		return
	}
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		// absolute right-2 top-9, fade-in slide-in-from-top-1 duration-150
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(3.25, 0, 0, 0)
		v := st.layPres.progress(panel, open, radixDuration, cssEase)
		panel.Opacity(v)
		if v < 1 {
			panel.Translate(0, -3.25*(1-v))
		}
		panel.Width(208).MaxHeight(234).Padding(4.875).Radius(radiusXl).Background(p.Background.Alpha(0.95)).
			Border(1, p.Border).Shadow(0, 20, 25, -5, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 8, 10, -6, ui.RGBA(0, 0, 0, 0.1))
		els := make([]*api.C1PresentationElement, len(sl.Elements))
		for i := range sl.Elements {
			els[i] = &sl.Elements[i]
		}
		sort.SliceStable(els, func(i, j int) bool { return els[i].ZIndex > els[j].ZIndex })
		panel.Children(func() {
			ui.Scroll(c.Key("c1-lay-sc")).FillWidth().MaxHeight(224).Children(func() {
				ui.Column(c.Key("c1-lay")).FillWidth().Children(func() {
					mgLabelText(c, p, "Slide "+strconv.Itoa(cur+1)+" layers").Padding(4.875, 6.5)
					for _, el := range els {
						a.c1ArtPptLayerRow(c, p, st, el, open)
					}
				})
			})
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.layers = false
		}
	})
}

func (a *App) c1ArtPptLayerRow(c *ui.Context, p *theme.Palette, st *c1ArtPptState, el *api.C1PresentationElement, open bool) {
	label := el.Label
	if label == "" {
		label = el.ID
	}
	row := ui.ButtonBase(c.Key("c1-lr-"+el.ID)).FillWidth().Padding(4.875, 6.5).Gap(6.5).Radius(apRadiusLg).
		AlignItems(ui.Center).Label(el.Type + " " + label).Tooltip(el.Label)
	fg := p.Foreground
	switch {
	case st.sel == el.ID:
		fg = p.Primary
		row.Background(p.Primary.Alpha(0.1))
	case row.Hovered():
		row.Background(p.Muted)
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		ui.Text(c, el.Type).Font(theme.FontMono).FontSize(10).LineHeight(1.5).TextColor(fg).
			Padding(1.625, 4.875).Radius(radiusSm).Background(p.Muted).Shrink(0).NoWrap()
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Grow(1).MinWidth(0).
			TextAlign(ui.Start).SingleLine()
	})
	if row.Clicked() && open {
		st.design = true
		st.sel, st.region, st.note = el.ID, nil, ""
		st.layers = false
		st.focus = true
	}
}

// ---- design mode over the slide ----

// c1ArtPptOverlay is design mode's layer over the slide (sw × sh DIPs):
// the elements to click, the region marquee to drag, the selection.
func (a *App) c1ArtPptOverlay(c *ui.Context, p *theme.Palette, pv *apPrev, pp *apPpt, sw, sh float32) {
	st := a.c1ArtPpt()
	if st.pv != pv {
		return
	}
	a.e1PptHiJump(st, pp) // e1_ppt.go: a hovered card row's slide
	if st.lastCur != pp.cur {
		st.lastCur = pp.cur
		st.clearPick()
		st.layers = false
	}
	sl := st.slide(pp.cur)
	if !st.design || sl == nil || sw <= 0 || sh <= 0 {
		return
	}
	slW, slH := st.slideW(), 7.5
	fx := func(v float64) float32 { return float32(v/slW) * sw }
	fy := func(v float64) float32 { return float32(v/slH) * sh }
	// the elements in paint order: chart points over everything
	els := make([]*api.C1PresentationElement, len(sl.Elements))
	for i := range sl.Elements {
		els[i] = &sl.Elements[i]
	}
	z := func(e *api.C1PresentationElement) float64 {
		if e.ChartPoint != nil {
			return 10000 + math.Trunc(e.ZIndex)
		}
		return math.Trunc(e.ZIndex) + 1
	}
	sort.SliceStable(els, func(i, j int) bool { return z(els[i]) < z(els[j]) })
	hit := func(x, y float32) *api.C1PresentationElement {
		for i := len(els) - 1; i >= 0; i-- {
			e := els[i]
			if x >= fx(e.X) && x < fx(e.X+e.W) && y >= fy(e.Y) && y < fy(e.Y+e.H) {
				return e
			}
		}
		return nil
	}
	region := func(x0, y0, x1, y1 float32) *c1ArtPptRegion {
		nx := func(v float32) float64 { return float64(min(1, max(0, v/max(1, sw)))) * slW }
		ny := func(v float32) float64 { return float64(min(1, max(0, v/max(1, sh)))) * slH }
		ax, bx, ay, by := nx(x0), nx(x1), ny(y0), ny(y1)
		return &c1ArtPptRegion{x: math.Min(ax, bx), y: math.Min(ay, by), w: math.Abs(bx - ax), h: math.Abs(by - ay)}
	}
	ov := ui.Box(c.Key("c1-ppt-ov")).Absolute().Top(0).Left(0).Size(sw, sh).Cursor(ui.CursorCrosshair).
		Label(fmt.Sprintf("Editable elements and regions on slide %d", pp.cur+1))
	ov.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			st.dragOn, st.dragMoved, st.dragX, st.dragY, st.dragRegion = true, false, ev.X, ev.Y, nil
			return true
		case ui.InputPointerMove:
			if !st.dragOn {
				return false
			}
			if !st.dragMoved && math.Hypot(float64(ev.X-st.dragX), float64(ev.Y-st.dragY)) < c1ArtPptRegionDrag {
				return true
			}
			if !st.dragMoved {
				st.dragMoved = true
				st.clearPick()
				st.layers = false
			}
			st.dragRegion = region(st.dragX, st.dragY, ev.X, ev.Y)
			return true
		case ui.InputPointerUp:
			if !st.dragOn {
				return false
			}
			st.dragOn = false
			if st.dragMoved {
				if r := st.dragRegion; r != nil && r.w > 0.02 && r.h > 0.02 {
					st.sel, st.region, st.note, st.focus = "", r, "", true
				}
			} else if e := hit(ev.X, ev.Y); e != nil {
				st.sel, st.region, st.note, st.focus = e.ID, nil, "", true
			}
			st.dragRegion = nil
			return true
		}
		return false
	})
	hx, hy, over := ov.PointerPosition()
	var hov *api.C1PresentationElement
	if over && !st.dragMoved {
		hov = hit(hx, hy)
	}
	if hov != nil {
		ov.Tooltip(hov.Type + ": " + hov.Label)
	}
	ring := p.Background.Alpha(0.8)
	ov.Children(func() {
		for _, e := range els {
			b := ui.Box(c.Key("c1-el-"+e.ID)).Absolute().Left(fx(e.X)).Top(fy(e.Y)).Size(fx(e.W), fy(e.H)).
				PassThrough().BorderWidth(2).Transition(colorFade(hoverDuration))
			if e.ChartPoint != nil {
				b.Radius(radiusSm)
			}
			switch {
			case st.sel == e.ID || a.e1PptHiEl(st, sl, e.ID):
				b.BorderColor(p.Primary).Background(p.Primary.Alpha(0.1)).Shadow(0, 0, 0, 2, ring)
			case hov == e:
				b.BorderColor(p.Primary.Alpha(0.7)).Background(p.Primary.Alpha(0.1))
			default:
				b.BorderColor(p.Primary.Alpha(0)).Background(p.Primary.Alpha(0))
			}
		}
		if r := a.e1PptHiRegion(st, sl); r != nil {
			ui.Box(c.Key("c1-region")).Absolute().Left(fx(r.x)).Top(fy(r.y)).Size(fx(r.w), fy(r.h)).PassThrough().
				Border(2, p.Primary).Background(p.Primary.Alpha(0.15)).Shadow(0, 0, 0, 2, ring)
		}
		if r := st.dragRegion; r != nil && st.dragOn {
			ui.Box(c.Key("c1-marquee")).Absolute().Left(fx(r.x)).Top(fy(r.y)).Size(fx(r.w), fy(r.h)).PassThrough().
				Border(2, p.Primary).Background(p.Primary.Alpha(0.15)).Shadow(0, 0, 0, 1, p.Background.Alpha(0.65))
		}
	})
	st.ovFrame = a.c1Art().frame
}

// c1ArtPptEscape is PptxPreview's Escape: it leaves design mode, outside
// text fields, while the deck's canvas is drawn. The window's Escape
// (view.go) asks it before stopping a generation.
func (a *App) c1ArtPptEscape(c *ui.Context) bool {
	st := a.c1ArtPpt()
	if s := a.artS(); !st.design || !s.open || s.tab != artTabFiles || c.TextFocused() || !a.e1PptMounted() {
		return false
	}
	st.design = false
	st.clearPick()
	return true
}

// c1ArtPptForm is the edit form at the stage's bottom, for the element or
// region picked; w is the stage's width.
func (a *App) c1ArtPptForm(c *ui.Context, p *theme.Palette, pv *apPrev, w float32) {
	st := a.c1ArtPpt()
	if st.pv != pv {
		return
	}
	st.stageW = w
	pp := pv.ppt
	var sl *api.C1PresentationSlide
	var el *api.C1PresentationElement
	cur := 0
	if pp != nil {
		cur = pp.cur
		sl = st.slide(cur)
		el = st.element(cur, st.sel)
	}
	open := st.design && sl != nil && (el != nil || st.region != nil)
	if !st.formPres.shown(open) {
		return
	}
	fw := min(357.5, w-19.5)
	if fw <= 0 {
		return
	}
	form := ui.Column(c.Key("c1-ppt-form")).Absolute().Bottom(9.75).Left((w-fw)/2).Width(fw).Padding(8.125).
		Radius(radiusXl).Background(p.Background.Alpha(0.95)).Border(1, p.Border).
		Shadow(0, 20, 25, -5, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 8, 10, -6, ui.RGBA(0, 0, 0, 0.1))
	// animate-in fade-in slide-in-from-bottom-2 duration-200
	v := st.formPres.progress(form, open, 200*time.Millisecond, cssEase)
	form.Opacity(v)
	if v < 1 {
		form.Translate(0, slide*(1-v))
	}
	if !open {
		form.PassThrough()
		return
	}
	var title string
	switch {
	case el != nil && el.ChartPoint != nil:
		title = fmt.Sprintf("Slide %d · %s · %s", cur+1, el.ChartPoint.SeriesName, el.ChartPoint.Category)
	case el != nil:
		title = fmt.Sprintf("Slide %d · %s#%s", cur+1, el.Type, el.ID)
	default:
		title = fmt.Sprintf("Slide %d · region %.1f×%.1f in", cur+1, st.region.w, st.region.h)
	}
	submit := func() {
		note := strings.TrimSpace(st.note)
		if note == "" || st.model == nil {
			return
		}
		a.e1PptSubmit(st, c1ArtPptMessage(st.model, sl, cur, el, st.region, note), note) // e1_ppt.go
	}
	form.Children(func() {
		ui.Row(c.Key("h")).FillWidth().Gap(6.5).AlignItems(ui.Center).Padding(0, 1.625).Margin(0, 0, 6.5, 0).Children(func() {
			ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).
				Grow(1).MinWidth(0).TextAlign(ui.Start).SingleLine()
			x := ui.ButtonBase(c.Key("x")).Padding(3.25).Radius(radiusMd).Label("Cancel presentation edit")
			xfg := p.MutedForeground
			if x.Hovered() {
				xfg = p.Foreground
				x.Background(p.Muted)
			}
			x.Transition(colorFade(hoverDuration))
			x.Children(func() { ui.Icon(c, apIX).Size(11.375, 11.375).TextColor(fadeColor(x, fgKey{}, xfg, hoverDuration)) })
			if x.Clicked() {
				st.clearPick()
			}
		})
		ui.Row(c.Key("b")).FillWidth().Gap(6.5).AlignItems(ui.End).Children(func() {
			ph := "Describe what to change…"
			if el == nil {
				ph = "Describe what to change in this area…"
			}
			ta := ui.TextAreaBase(c.Key("c1-ppt-note"), &st.note).Lines(2, 6).MinHeight(52).Grow(1).MinWidth(0).
				Placeholder(ph).PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
				Padding(6.5, 8.125).Radius(apRadiusLg).Border(1, p.Input).Transition(colorFade(hoverDuration)).Label(ph)
			if ta.Focused() {
				ta.BorderColor(p.Primary)
			}
			if st.focus {
				st.focus = false
				ta.Focus()
			}
			ta.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && (k.Mods&ui.Cmd != 0 || k.Mods&ui.Ctrl != 0) {
					st.note = k.Text()
					submit()
					return true
				}
				return false
			})
			empty := strings.TrimSpace(st.note) == ""
			send := ui.ButtonBase(c.Key("send")).Size(29.25, 29.25).Radius(apRadiusLg).Background(p.Primary).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Disabled(empty).Label("Send presentation edit to Alma")
			op := float32(1)
			if empty {
				op = 0.35
			}
			send.Opacity(fadeValue(send, "op", op, hoverDuration))
			send.Children(func() { ui.Icon(c, apISend).Size(13, 13).TextColor(p.PrimaryForeground) })
			if send.Clicked() {
				submit()
			}
		})
	})
}

// c1ArtPptHint is the workbench's hint footer (@md/ppt-workbench: wide).
func (a *App) c1ArtPptHint(c *ui.Context, p *theme.Palette, pv *apPrev) {
	st := a.c1ArtPpt()
	if st.pv != pv || st.stageW+104 < 364 {
		return
	}
	ui.Row(c.Key("c1-ppt-hint")).Shrink(0).FillWidth().Height(29.25).Padding(0, 9.75).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Background(p.Background.Alpha(0.6)).Children(func() {
		ui.Text(c, i18n.T("artifactsUi.slideEditHint", "Click the canvas to select an element, or drag any area to ask Alma for a precise change.")).
			FontSize(10).LineHeight(1.5).TextColor(p.MutedForeground).SingleLine().MinWidth(0)
	})
}

// c1ArtPptNum is JavaScript's number-to-string for the message's revision.
func c1ArtPptNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// c1ArtPptMessage is buildElementPickMessage for one presentation pick.
func c1ArtPptMessage(m *api.C1PresentationModel, sl *api.C1PresentationSlide, cur int, el *api.C1PresentationElement, r *c1ArtPptRegion, note string) string {
	var intro string
	if el == nil {
		intro = "The user drew a freeform region in Alma's structured PowerPoint preview and described what should change there. Use the durable presentation state, exact slide coordinates, and intersecting element IDs below. Preserve everything outside the selected region and every unrelated slide."
	} else {
		intro = "The user selected one editable element in Alma's structured PowerPoint preview and described what should change. Use the durable presentation state plus the stable slide and element IDs below to make a surgical edit. Preserve every unrelated slide and element."
	}
	lines := []string{intro, "", fmt.Sprintf(`requested change: "%s"`, note),
		"- presentation id: " + m.ID,
		"- durable state: " + m.StatePath,
		"- revision: " + c1ArtPptNum(m.Revision),
		fmt.Sprintf("- slide: %d (id: %s)", cur+1, sl.ID),
	}
	type cardP struct {
		PresentationID string `json:"presentationId"`
		SlideID        string `json:"slideId"`
		ElementID      string `json:"elementId,omitempty"`
		Region         any    `json:"region,omitempty"`
	}
	type card struct {
		L   string `json:"l"`
		T   string `json:"t"`
		N   string `json:"n,omitempty"`
		B   string `json:"b,omitempty"`
		Sel string `json:"sel,omitempty"`
		P   cardP  `json:"p"`
	}
	cd := card{N: note, P: cardP{PresentationID: m.ID, SlideID: sl.ID}}
	round := func(v float64) int { return int(math.Round(v)) }
	switch {
	case el != nil && el.ChartPoint != nil:
		cp := el.ChartPoint
		sc, pc := "theme accent (inherited)", "none (inherits series color)"
		if cp.SeriesColor != nil {
			sc = *cp.SeriesColor
		}
		if cp.PointColor != nil {
			pc = *cp.PointColor
		}
		lines = append(lines,
			fmt.Sprintf("- chart element: chart (id: %s)", cp.ChartElementID),
			fmt.Sprintf(`- exact data point: series[%d] "%s", point[%d] category "%s", value %s`, cp.SeriesIndex, cp.SeriesName, cp.PointIndex, cp.Category, c1ArtPptNum(cp.Value)),
			"- current series color: "+sc,
			"- current point color override: "+pc,
			fmt.Sprintf("- slide box: %.2f×%.2f at (%.2f, %.2f) inches", el.W, el.H, el.X, el.Y),
			fmt.Sprintf("- edit rule: change only this data point. For point styling, set series[%d].pointColors[%d] and keep every other pointColors entry unchanged or null; never change series.color unless the user explicitly asks for the whole series. Preserve all values, categories, other elements, and slides, then checkpoint with PresentationUpsertSlide", cp.SeriesIndex, cp.PointIndex))
		cd.L, cd.T = cp.SeriesName+" · "+cp.Category, el.Type
		cd.B = fmt.Sprintf("%d×%d", round(el.W), round(el.H))
		cd.Sel = "presentation://" + m.ID + "/" + sl.ID + "/" + el.ID
		cd.P.ElementID = el.ID
	case el != nil:
		lines = append(lines,
			fmt.Sprintf(`- element: %s (id: %s, label: "%s")`, el.Type, el.ID, el.Label),
			fmt.Sprintf("- slide box: %.2f×%.2f at (%.2f, %.2f) inches", el.W, el.H, el.X, el.Y),
			"- edit rule: read the durable state, change only this target, preserve every unrelated slide and element, then checkpoint with PresentationUpsertSlide")
		cd.L, cd.T = el.Type+"#"+el.ID, el.Type
		cd.B = fmt.Sprintf("%d×%d", round(el.W), round(el.H))
		cd.Sel = "presentation://" + m.ID + "/" + sl.ID + "/" + el.ID
		cd.P.ElementID = el.ID
	default:
		lines = append(lines, fmt.Sprintf("- selected slide region: %.2f×%.2f at (%.2f, %.2f) inches", r.w, r.h, r.x, r.y))
		var hits []string
		for _, e := range sl.Elements {
			if e.ChartPoint != nil {
				continue
			}
			if e.X < r.x+r.w && e.X+e.W > r.x && e.Y < r.y+r.h && e.Y+e.H > r.y {
				hits = append(hits, fmt.Sprintf(`  %d. %s#%s — "%s"`, len(hits)+1, e.Type, e.ID, e.Label))
			}
		}
		if len(hits) > 0 {
			lines = append(lines, "- elements intersecting the selected region:")
			lines = append(lines, hits...)
		} else {
			lines = append(lines, "- elements intersecting the selected region: none (the request may add a new element here)")
		}
		lines = append(lines, "- edit rule: read the durable state, apply the request inside this region (editing intersecting elements or adding elements as needed), preserve content outside the region and every unrelated slide, then checkpoint with PresentationUpsertSlide")
		cd.L, cd.T = fmt.Sprintf("slide region %.1f×%.1f", r.w, r.h), "region"
		cd.B = fmt.Sprintf("%d×%d", round(r.w), round(r.h))
		cd.Sel = "presentation://" + m.ID + "/" + sl.ID + "/region"
		cd.P.Region = map[string]float64{"x": r.x, "y": r.y, "width": r.w, "height": r.h}
	}
	block := "<picked-element>\n" + strings.Join(lines, "\n") + "\n</picked-element>"
	cj, _ := json.Marshal(map[string]any{"els": []card{cd}})
	return block + "\n\n<system-reminder>alma-picked-elements:" + string(cj) + "</system-reminder>"
}

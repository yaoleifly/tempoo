package app

import (
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Gallery window (src/pages/GalleryWindow.tsx): every image of the
// assistant's messages, newest first, as a masonry of 220px columns that
// loads 30 more as the scroll nears the end. A click opens the Lightbox.

type gwGal struct {
	win     *mygo.Window
	opening bool

	images      []api.GwImage
	total       int
	hasMore     bool
	loading     bool // the first page
	loadingMore bool
	busy        bool // isLoadingRef
	err         string
	gen         int // a new window starts a new list

	clearOpen bool // the Clear All confirmation
	clearPres presence

	sc ui.ScrollState
	// The masonry's layout, kept while the width and the list stay.
	layW   float32
	layN   int
	layout []gwCell
	layH   float32

	tl     gwTl // the timeline at the right edge (gw_timeline.go)
	allGen int  // the generation whose whole index was asked for
}

type gwCell struct{ x, y, w, h float32 }

const (
	gwColW   = 220 // columnWidth
	gwGutter = 12  // columnGutter
)

// gwOpenGallery is gallery-window-open: focuses the window when open.
func (a *App) gwOpenGallery() {
	g := &a.gw().gal
	if g.win != nil {
		g.win.Focus()
		return
	}
	if a.win == nil || g.opening {
		return
	}
	g.opening = true
	go a.win.Update(func() {
		g.opening = false
		*g = gwGal{loading: true, hasMore: true, gen: g.gen + 1}
		w := mygo.NewWindow(wxRoundedGw(gwWindowOpts("Gallery", 1200, 800, 800, 600, "light-dark(#ffffff, #282c34)", a.gwGalleryView)))
		g.win = w
		w.OnClosed(func() {
			a.update(func() {
				if g.win == w {
					g.win = nil
					g.images = nil
					g.layout = nil
				}
			})
		})
		a.gwGalleryFetch(0, false)
	})
}

// gwCloseGallery is galleryWindow.close.
func (a *App) gwCloseGallery() {
	if g := &a.gw().gal; g.win != nil {
		g.win.Close()
	}
}

// gwGalleryFetch is fetchImages: a page at offset, appended or replacing.
func (a *App) gwGalleryFetch(offset int, appendPage bool) {
	g := &a.gw().gal
	if g.busy {
		return
	}
	client := a.client
	if client == nil {
		g.loading = false
		g.err = "API server not available"
		return
	}
	g.busy = true
	g.err = ""
	if appendPage {
		g.loadingMore = true
	} else {
		g.loading = true
	}
	gen := g.gen
	go func() {
		page, err := client.GwGalleryImages(a.ctx, gwPageSize, offset)
		a.update(func() {
			if g.gen != gen {
				return
			}
			g.busy, g.loading, g.loadingMore = false, false, false
			if err != nil {
				g.err = "Failed to fetch gallery images"
				return
			}
			if appendPage {
				g.images = append(g.images, page.Images...)
			} else {
				g.images = page.Images
			}
			g.hasMore = page.HasMore
			g.total = page.Total
			// A lightbox opened from here pages with the gallery.
			a.gwLightboxSyncFromGallery()
			if g.hasMore && g.total > gwTlMin && g.allGen != g.gen {
				a.gwGalleryFetchAll()
			}
		})
	}()
}

// gwGalleryFetchAll reads the whole index once the first page shows, for
// the timeline to place every month: some hundred bytes a picture, its
// pixels still loaded only as cards come into view.
func (a *App) gwGalleryFetchAll() {
	g := &a.gw().gal
	client := a.client
	if client == nil || g.busy {
		return
	}
	g.allGen = g.gen
	g.busy, g.loadingMore = true, true
	gen, want := g.gen, g.total+gwPageSize
	go func() {
		page, err := client.GwGalleryImages(a.ctx, want, 0)
		a.update(func() {
			if g.gen != gen {
				return
			}
			g.busy, g.loadingMore = false, false
			if err != nil || len(page.Images) < len(g.images) {
				return // paging on as before
			}
			g.images, g.hasMore, g.total = page.Images, page.HasMore, page.Total
			g.layout = nil
			a.gwLightboxSyncFromGallery()
		})
	}()
}

func (a *App) gwGalleryLoadMore() {
	g := &a.gw().gal
	if g.hasMore && !g.busy && !g.loading {
		a.gwGalleryFetch(len(g.images), true)
	}
}

// gwGalleryRemove takes one image out of the Gallery (its conversation
// keeps it): gone from the grid at once, back with the list if the server
// refuses.
func (a *App) gwGalleryRemove(id string) {
	g := &a.gw().gal
	for i := range g.images {
		if g.images[i].ID == id {
			g.images = append(g.images[:i:i], g.images[i+1:]...)
			g.total = max(0, g.total-1)
			g.layout = nil
			break
		}
	}
	a.gwGalleryWrite(func(c *api.Client) error { return c.GwGalleryRemove(a.ctx, id) })
}

// gwGalleryClear empties the Gallery after its confirmation.
func (a *App) gwGalleryClear() {
	g := &a.gw().gal
	g.gen++ // a page in flight lists what was cleared
	g.busy, g.loading, g.loadingMore = false, false, false
	g.images, g.total, g.hasMore, g.layout = nil, 0, false, nil
	a.gwGalleryWrite(func(c *api.Client) error { return c.GwGalleryClear(a.ctx) })
}

// gwGalleryWrite runs a removal; a failure says so and reloads the list.
func (a *App) gwGalleryWrite(fn func(*api.Client) error) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		err := fn(client)
		if err == nil {
			return
		}
		a.update(func() {
			a.showError(i18n.T("gallery.removeFailed", "Couldn't remove from the Gallery") + ": " + err.Error())
			if g := &a.gw().gal; g.win != nil {
				g.gen++
				g.busy = false
				a.gwGalleryFetch(0, false)
			}
		})
	}()
}

// gwAspect is the card's height over its width: width/height, else
// aspectRatio, else square; the thumbnail's own size once it is known.
func gwAspect(img *api.GwImage, pic *gwPic) float32 {
	if img.Width != nil && img.Height != nil && *img.Width > 0 && *img.Height > 0 {
		return float32(*img.Height / *img.Width)
	}
	if img.AspectRatio != nil && *img.AspectRatio > 0 {
		return float32(1 / *img.AspectRatio)
	}
	if pic != nil && pic.w > 0 && pic.h > 0 {
		return pic.h / pic.w
	}
	return 1
}

// gwSized reports whether the index gives the image's shape.
func gwSized(img *api.GwImage) bool {
	return img.Width != nil && img.Height != nil && *img.Width > 0 && *img.Height > 0 ||
		img.AspectRatio != nil && *img.AspectRatio > 0
}

// gwMasonry lays the cards into columns, each into the shortest, as
// masonic's useMasonry does.
func (a *App) gwMasonry(width float32) {
	g := &a.gw().gal
	n := len(g.images)
	if width == g.layW && n == g.layN && g.layout != nil {
		return
	}
	g.layW, g.layN = width, n
	cols := max(1, int((width+gwGutter)/(gwColW+gwGutter)))
	colW := float32(int((width - gwGutter*float32(cols-1)) / float32(cols)))
	heights := make([]float32, cols)
	g.layout = g.layout[:0]
	s := a.gw()
	for i := range g.images {
		img := &g.images[i]
		col := 0
		for j := 1; j < cols; j++ {
			if heights[j] < heights[col] {
				col = j
			}
		}
		var pic *gwPic
		if u := img.URL; u != "" {
			pic = s.thumbs[u]
		}
		asp := gwAspect(img, pic)
		if r, ok := s.aspects[img.ID]; ok && !gwSized(img) {
			asp = r
		}
		h := colW * asp
		g.layout = append(g.layout, gwCell{x: float32(col) * (colW + gwGutter), y: heights[col], w: colW, h: h})
		heights[col] += h + gwGutter
	}
	g.layH = 0
	for _, h := range heights {
		g.layH = max(g.layH, h-gwGutter)
	}
	g.tl.marks = gwTlMarks(g.images, g.layout)
}

func (a *App) gwGalleryView(c *ui.Context) {
	p := canvasPalette(a.palette(c)) // Magpie: content on white, grey only for the side nav
	g := &a.gw().gal
	mac := gwMac()
	ui.Column(c).Fill().Background(p.Background).Children(func() {
		a.gwGalleryHeader(c, p, mac)
		switch {
		case g.loading && len(g.images) == 0:
			gwCenter(c, func() {
				ui.Column(c).AlignItems(ui.Center).Children(func() {
					gwBorderSpinner(c, 26, p.Primary)
					ui.Text(c, i18n.T("common.loading", "Loading...")).Selectable().FontSize(13).LineHeight(19.5/13).TextColor(p.MutedForeground).Margin(13, 0, 0, 0) // c3: setupContextMenu(galleryWin)
				})
			})
		case g.err != "": // GalleryWindow: an error (a failed load-more too) replaces the grid
			gwCenter(c, func() {
				ui.Text(c, g.err).Selectable().FontSize(13).LineHeight(19.5 / 13).TextColor(p.Destructive) // c3: setupContextMenu(galleryWin)
			})
		case len(g.images) == 0:
			gwCenter(c, func() {
				ui.Column(c).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, gwiImage).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 13, 0)
					ui.Text(c, i18n.T("gallery.empty", "No images yet")).Selectable().FontSize(13).LineHeight(19.5 / 13).TextColor(p.MutedForeground) // c3: setupContextMenu(galleryWin)
				})
			})
		default:
			a.gwGalleryGrid(c, p)
		}
	})
	if !mac {
		ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Border(1, p.Border).PassThrough()
	}
	g3AlertDialog(c, p, "gw-gal-clear-dlg", &g.clearPres, g.clearOpen, func() { g.clearOpen = false },
		i18n.T("gallery.clearAllTitle", "Clear the Gallery?"),
		i18n.T("gallery.clearAllDesc", "All {{count}} images leave the Gallery. They stay in their conversations.", "count", g.total),
		func() {
			if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() {
				g.clearOpen = false
			}
			if g3AlertButton(c.Key("clear"), p, true, i18n.T("gallery.clear", "Clear")).Clicked() && g.clearOpen {
				g.clearOpen = false
				a.gwGalleryClear()
			}
		})
}

func gwCenter(c *ui.Context, fn func()) {
	ui.Box(c).Grow(1).FillWidth().MinHeight(0).Margin(wxGalTopGap(), 0, 0, 0).Justify(ui.Center).AlignItems(ui.Center).Children(fn)
}

// gwBorderSpinner is "animate-spin rounded-full border-b-2": a ring of
// which only the bottom quarter shows, turning once a second.
func gwBorderSpinner(c *ui.Context, size float32, col ui.Color) {
	b := ui.Box(c).Size(size, size).Shrink(0)
	spin := b.PaintSpin("spin", 1e9) // read as it paints: the ring alone paints again
	b.Draw(func(pt *ui.Painter, r ui.Rect) {
		deg := float64(spin(pt))
		var path ui.Path
		cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, r.W/2-1
		gwArc(&path, cx, cy, rad, deg+45, deg+135)
		pt.StrokePath(&path, 2, col)
	})
}

func (a *App) gwGalleryHeader(c *ui.Context, p *theme.Palette, mac bool) {
	g := &a.gw().gal
	head := ui.Row(c.Key("gw-gal-head")).Padding(13, 19.5).AlignItems(ui.Center).Shrink(0).FillWidth().
		Background(p.Background).Border(1, p.Border).BorderWidth(0, 0, 1, 0).DragWindow().Children(func() {
		ui.Row(c).Gap(9.75).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, gwiImage).Size(16.25, 16.25).TextColor(p.MutedForeground)
			ui.Text(c, i18n.T("gallery.title", "Gallery")).FontSize(14.625).FontWeight(600).LineHeight(22.75 / 14.625).TextColor(p.Foreground)
			if !g.loading && g.total > 0 {
				ui.Text(c, "("+strconv.Itoa(g.total)+")").FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
		})
		ui.Spacer(c)
		if !g.loading && g.total > 0 {
			if gwTextGhost(c.Key("gw-gal-clear"), p, i18n.T("gallery.clearAll", "Clear All")).Clicked() {
				g.clearOpen = true
			}
		}
		if mac {
			if gwGhost(c.Key("gw-gal-close"), p, gwiX, i18n.T("common.close", "Close")).Clicked() {
				a.gwCloseGallery()
			}
		} else {
			a.gwControls(c, p, g.win, false)
		}
	})
	wxGalHeadH = head.LayoutBounds().H
}

// gwTextGhost is a ghost text button in the header's muted tone.
func gwTextGhost(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c).Height(iconBtn).Padding(0, 9.75).Margin(0, 6.5, 0, 0).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	fg := p.MutedForeground
	bg := ui.Color{}
	if b.Hovered() {
		fg, bg = p.Foreground, p.Muted
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	return b.Children(func() {
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(fg).MaxLines(1)
	})
}

// gwGhost is Button variant="ghost" size="icon" with
// text-muted-foreground hover:text-foreground.
func gwGhost(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Size(iconBtn, iconBtn).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	fg := p.MutedForeground
	bg := ui.Color{}
	if b.Hovered() {
		fg, bg = p.Foreground, p.Muted
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	return b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
}

func (a *App) gwGalleryGrid(c *ui.Context, p *theme.Palette) {
	g := &a.gw().gal
	// A long Gallery gives its right edge to the timeline, which also
	// stands for the scroll bar.
	rail := g.total > gwTlMin
	inset := float32(26)
	if rail {
		inset += gwTlW - 13
	}
	ui.Column(c.Key("gw-gal-body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		a.gwGalleryScroll(c, p, inset, rail)
		if rail {
			a.gwTimeline(c, p)
			if g.tl.moved {
				c.Invalidate() // the grid shows the new place next frame
			}
		}
	})
}

func (a *App) gwGalleryScroll(c *ui.Context, p *theme.Palette, inset float32, rail bool) {
	g := &a.gw().gal
	sc := ui.Scroll(c.Key("gw-gal-scroll")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&g.sc)
	if rail {
		sc.Scrollbars(false)
	}
	vb := sc.LayoutBounds()
	width := vb.W - inset
	if width <= 0 {
		ww, _ := c.Size()
		width = float32(ww) - inset
	}
	a.gwMasonry(width)
	// Within 300px of the end (or a page that does not fill the window).
	if g.hasMore && !g.busy && vb.H > 0 && g.sc.MaxY-g.sc.Y < 300 {
		a.gwGalleryLoadMore()
	}
	top, bottom := g.sc.Y-vb.H, g.sc.Y+2*vb.H
	if vb.H <= 0 {
		bottom = 4000
	}
	// The cards are drawn from the list and layout this frame began with; what
	// a card asks to change is done once all of them are drawn.
	remove, relayout := "", false
	sc.Children(func() {
		ui.Column(c).Padding(13+wxGalTopGap(), 13, 13, 13).FillWidth().Children(func() {
			ui.Box(c).Width(width).Height(g.layH).Children(func() {
				for i := range g.layout {
					cell := g.layout[i]
					if cell.y+cell.h+13 < top || cell.y+13 > bottom {
						continue
					}
					rm, stale := a.gwCard(c.Key(g.images[i].ID), p, i, cell)
					if rm {
						remove = g.images[i].ID
					}
					relayout = relayout || stale
				}
			})
			if g.loadingMore {
				ui.Row(c).FillWidth().Justify(ui.Center).Padding(19.5, 0).Children(func() {
					ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
						g5Spinner(c, 16.25, p.MutedForeground)
						ui.Text(c, i18n.T("common.loading", "Loading...")).Selectable().FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground) // c3: setupContextMenu(galleryWin)
					})
				})
			}
		})
	})
	if relayout {
		g.layout = nil
	}
	if remove != "" {
		a.gwGalleryRemove(remove)
	}
	if relayout || remove != "" {
		c.Invalidate()
	}
}

// gwCard is GalleryCard: rounded-lg bg-muted/30, hover:ring-2
// ring-primary/50, a from-black/60 gradient and the thread's title on
// hover, all over 200ms; a pulsing square while the picture loads. It runs
// while the grid walks g.layout, so it only reports: removed, its Remove was
// pressed; stale, its picture's shape is not the one laid out.
func (a *App) gwCard(c *ui.Context, p *theme.Palette, i int, cell gwCell) (removed, stale bool) {
	g := &a.gw().gal
	img := &g.images[i]
	u := a.gwImageURL(img)
	var pic *gwPic
	if u != "" {
		pic = a.gwThumb(u)
		if pic.src != nil && pic.w > 0 && !gwSized(img) && g.layN == len(g.images) {
			// The picture told its shape: keep it, and lay out again.
			a.gw().aspects[img.ID] = pic.h / pic.w
			if want := cell.w * pic.h / pic.w; want-cell.h > 0.5 || cell.h-want > 0.5 {
				stale = true
			}
		}
	}
	card := ui.ButtonBase(c).Absolute().Left(cell.x).Top(cell.y).Width(cell.w).Height(cell.h).Radius(8.125).Clip().
		Background(p.Muted.Alpha(0.3)).Cursor(ui.CursorPointer).Label(img.ThreadTitle)
	hover := card.Hovered()
	ring := fadeValue(card, "ring", gwB(hover), 200_000_000)
	if ring > 0.001 {
		card.Shadow(0, 0, 0, 2, p.Primary.Alpha(0.5*ring))
	}
	card.Children(func() {
		switch {
		case pic != nil && pic.src != nil:
			ui.Image(c, pic.src).Size(cell.w, cell.h).Fit(ui.Cover)
		default: // fa5: LazyImage's placeholder also stands for a failed or missing URL (!imageUrl || hasError)
			ph := ui.Box(c).Size(cell.w, cell.w).Radius(8.125)
			g5PaintBgPulse(ph, p.Muted, 0.5)
		}
		if ring > 0.001 {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().Opacity(ring).Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.FillGradient(r, ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0.6), To: ui.RGBA(0, 0, 0, 0), Angle: 0, End: 0.5}, 0)
			})
			if img.ThreadTitle != "" {
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Padding(6.5).PassThrough().Opacity(ring).Children(func() {
					ui.Text(c, img.ThreadTitle).FontSize(textXs).LineHeight(lhXs).TextColor(ui.RGB(255, 255, 255)).MaxLines(1).FillWidth().TextAlign(ui.Start)
				})
			}
			removed = gwCardRemove(c, ring)
		}
	})
	if !removed && card.Clicked() {
		a.gwOpenLightboxFull(g.images, i, g.total, g.hasMore, false)
		a.gw().lb.fromGallery = true
	}
	return removed, stale
}

// gwCardRemove is the hovered card's Remove from Gallery: a small trash
// button in its top-right corner, on a black/50 disc like the title's
// gradient, fading in with the hover.
func gwCardRemove(c *ui.Context, ring float32) bool {
	label := i18n.T("gallery.remove", "Remove from Gallery")
	b := ui.ButtonBase(c.Key("gw-gal-rm")).Absolute().Top(6.5).Right(6.5).Size(iconBtn, iconBtn).Radius(radiusMd).
		Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label).Opacity(ring)
	bg := ui.RGBA(0, 0, 0, 0.5)
	if b.Hovered() {
		bg = ui.RGBA(0, 0, 0, 0.7)
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	b.Children(func() { ui.Icon(c, gwiTrash2).Size(13, 13).TextColor(ui.RGB(255, 255, 255)) })
	return b.Clicked()
}

func gwB(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

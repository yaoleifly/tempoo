package app

import (
	"bytes"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Lightbox window (src/pages/LightboxWindow.tsx): one image of a list
// on black, i / N, its thread, copy / save, prev / next with the arrows,
// wheel / pinch zoom, drag to pan, a double click to zoom 2× and back,
// and Annotate & Edit (gw_annotate.go).

type gwLb struct {
	win     *mygo.Window
	opening bool

	images         []api.GwImage
	idx            int
	total          int
	hasMore        bool
	busy           bool
	loadingMore    bool
	pendingAdvance bool
	gen            int

	scale, x, y float32
	panning     bool
	// panMoved: the press on the image area moved it, so letting go is
	// no click on the backdrop. imgW, imgH: the picture's size as drawn
	// last frame, at scale 1, to tell the backdrop from the picture.
	panMoved   bool
	imgW, imgH float32

	copied  bool
	copyGen int
	svc     ui.Services

	annotate bool
	anno     *gwAnno
	// annoDirect: opened straight into Annotate & Edit, so Esc there
	// closes the viewer rather than leaving a lightbox never asked for.
	annoDirect bool

	// fromGallery: opened from the Gallery window, so it pages with it.
	fromGallery bool

	// slideDir (-1 prev, +1 next) & slideGen drive the smooth micro-slide
	// between images when stepping with arrows or the filename pill bar.
	slideDir int
	slideGen int
}

// gwOpenLightbox opens the Lightbox window on images at index, for any
// caller with a list of images (the chat's own lightbox, a mermaid
// diagram, an artifact): the window shows it, or takes the new list when
// it is open already.
func (a *App) gwOpenLightbox(images []api.GwImage, index int) {
	a.gwOpenLightboxFull(images, index, len(images), false, false)
}

// gwOpenLightboxAnnotate opens it straight in Annotate & Edit (the
// in-thread "Annotate & Edit" button: LightboxParams.annotate).
func (a *App) gwOpenLightboxAnnotate(images []api.GwImage, index int) {
	a.gwOpenLightboxFull(images, index, len(images), false, true)
}

// gwOpenLightboxFull is lightbox-window-open with all of LightboxParams.
func (a *App) gwOpenLightboxFull(images []api.GwImage, index, total int, hasMore, annotate bool) {
	if len(images) == 0 {
		return
	}
	lb := &a.gw().lb
	lb.gen++
	lb.fromGallery = false
	lb.images = append([]api.GwImage(nil), images...)
	lb.total = max(total, len(images))
	lb.hasMore = hasMore
	lb.busy, lb.loadingMore, lb.pendingAdvance = false, false, false
	a.gwLbGo(min(max(index, 0), len(images)-1))
	lb.annotate = annotate
	lb.annoDirect = annotate
	if annotate {
		lb.anno = nil
	}
	if lb.win != nil {
		lb.win.Focus()
		lb.win.Invalidate()
		return
	}
	if a.win == nil || lb.opening {
		return
	}
	lb.opening = true
	go a.win.Update(func() {
		lb.opening = false
		opts := wxRoundedGw(gwWindowOpts("Image Viewer", 1000, 700, 600, 400, "#0a0a0c", a.gwLightboxView))
		w := mygo.NewWindow(opts)
		lb.win = w
		w.OnClosed(func() {
			a.update(func() {
				if lb.win == w {
					lb.win = nil
					lb.images = nil
					lb.anno = nil
					lb.annotate = false
					a.gwKeepFull()
				}
			})
		})
	})
}

// gwLbClose closes the viewer from its own controls (×, the backdrop,
// Esc): a test, with no window, counts the calls instead.
var gwLbClose = (*App).gwCloseLightbox

func (a *App) gwCloseLightbox() {
	if lb := &a.gw().lb; lb.win != nil {
		lb.win.Close()
	}
}

// gwLbGo shows image i: zoom resets; annotate mode ends (but for the first
// open with annotate).
func (a *App) gwLbGo(i int) {
	lb := &a.gw().lb
	if i != lb.idx {
		if i > lb.idx {
			lb.slideDir = 1
		} else {
			lb.slideDir = -1
		}
		lb.slideGen++
		lb.annotate = false
		lb.annoDirect = false
		lb.anno = nil
	}
	lb.idx = i
	lb.scale, lb.x, lb.y = 1, 0, 0
	// Keep the shown picture and its neighbours.
	var keep []string
	for _, j := range []int{i - 1, i, i + 1} {
		if j >= 0 && j < len(lb.images) {
			if u := a.gwImageURL(&lb.images[j]); u != "" {
				keep = append(keep, u)
			}
		}
	}
	a.gwKeepFull(keep...)
	if lb.hasMore && i >= len(lb.images)-5 {
		a.gwLbLoadMore()
	}
}

// gwLbLoadMore is loadMoreImages: the gallery's next page.
func (a *App) gwLbLoadMore() {
	lb := &a.gw().lb
	client := a.client
	if !lb.hasMore || lb.busy || client == nil {
		return
	}
	lb.busy, lb.loadingMore = true, true
	gen, offset := lb.gen, len(lb.images)
	go func() {
		page, err := client.GwGalleryImages(a.ctx, gwPageSize, offset)
		a.update(func() {
			if lb.gen != gen {
				return
			}
			lb.busy, lb.loadingMore = false, false
			if err != nil {
				return
			}
			if len(page.Images) == 0 {
				lb.hasMore = false
				return
			}
			prev := len(lb.images)
			lb.images = append(lb.images, page.Images...)
			lb.hasMore = page.HasMore
			if page.Total > 0 {
				lb.total = page.Total
			}
			if lb.pendingAdvance {
				lb.pendingAdvance = false
				a.gwLbGo(prev)
			}
		})
	}()
}

func (a *App) gwLbPrev() {
	lb := &a.gw().lb
	target := lb.idx - 1
	if lb.idx == 0 {
		target = len(lb.images) - 1
	}
	a.gwLbGo(target)
	lb.slideDir = -1
}

func (a *App) gwLbNext() {
	lb := &a.gw().lb
	if lb.idx == len(lb.images)-1 {
		if lb.hasMore {
			lb.pendingAdvance = true
			a.gwLbLoadMore()
			return
		}
		a.gwLbGo(0)
		lb.slideDir = 1
		return
	}
	a.gwLbGo(lb.idx + 1)
	lb.slideDir = 1
}

// gwLbToThread is handleNavigateToThread: the main window enters the
// thread and the lightbox closes. The Gallery stays open where it was, to
// go back to after reading the conversation.
func (a *App) gwLbToThread(threadID string) {
	if threadID == "" {
		return
	}
	a.navigate(threadID)
	a.menusShowWindow() // restore a minimized window, show, focus
	a.gwCloseLightbox()
}

func (a *App) gwLightboxView(c *ui.Context) {
	lb := &a.gw().lb
	lb.svc = c.Services()
	p := a.palette(c)
	mac := gwMac()
	white := ui.RGB(255, 255, 255)
	backdrop := ui.RGB(10, 10, 12)
	root := ui.Column(c.Key("gw-lb")).Fill().Background(backdrop)
	if len(lb.images) == 0 {
		gwLbEmpty(c, root) // gw_a3.go: "-" and a spinner, as LightboxWindow
		return
	}
	cur := &lb.images[lb.idx]
	u := a.gwImageURL(cur)
	var pic *gwPic
	if u != "" {
		pic = a.gwFull(u)
	}
	missing := a.gwURLMissing(cur)
	loadErr := ""
	switch {
	case missing:
		loadErr = "Image not found"
	case pic != nil && pic.failed:
		loadErr = "Failed to load image"
	}
	canAnnotate := (cur.ThreadID != "" || a.hdcLbChat(cur)) && pic != nil && pic.src != nil && loadErr == ""
	if lb.annotate && canAnnotate {
		if lb.anno == nil || lb.anno.url != u {
			lb.anno = gwNewAnno(u, pic)
		}
		root.Children(func() { a.gwAnnotateView(c, p, lb, cur) })
		return
	}
	if root.OverlayShortcut(0, ui.KeyEscape) {
		gwLbClose(a)
	}
	if root.OverlayShortcut(0, ui.KeyLeft) {
		a.gwLbPrev()
	}
	if root.OverlayShortcut(0, ui.KeyRight) {
		a.gwLbNext()
	}
	if root.OverlayShortcut(0, ui.KeyEqual) || root.OverlayShortcut(ui.Cmd, ui.KeyEqual) {
		lb.scale = min(lb.scale*1.25, 5)
	}
	if root.OverlayShortcut(0, ui.KeyMinus) || root.OverlayShortcut(ui.Cmd, ui.KeyMinus) {
		lb.scale = max(lb.scale*0.8, 0.5)
	}
	if root.OverlayShortcut(0, ui.Key0) || root.OverlayShortcut(ui.Cmd, ui.Key0) {
		lb.scale, lb.x, lb.y = 1, 0, 0
	}
	root.Children(func() {
		// Header: frosted top strip with filename, counter, thread link and actions.
		ui.Row(c.Key("gw-lb-head")).Padding(10, 16).Background(ui.RGBA(0, 0, 0, 0.24)).
			BorderWidth(0, 0, 1, 0).BorderColor(white.Alpha(0.06)).AlignItems(ui.Center).Shrink(0).FillWidth().DragWindow().Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
				if fn := gwLbDisplayName(cur); fn != "" {
					ui.Text(c, fn).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(white.Alpha(0.92)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				}
				n := strconv.Itoa(lb.idx+1) + " / " + strconv.Itoa(max(lb.total, len(lb.images)))
				if lb.loadingMore {
					n += " ..."
				}
				ui.Text(c, n).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(white.Alpha(0.55)).NoWrap().Shrink(0)
				if cur.ThreadTitle != "" {
					b := ui.ButtonBase(c.Key("gw-lb-thread")).Gap(3.25).AlignItems(ui.Center).Label(cur.ThreadTitle).Shrink(1).MinWidth(0)
					fg := white.Alpha(0.6)
					if b.Hovered() {
						fg = white
					}
					fg = fadeColor(b, fgKey{}, fg, hoverDuration)
					if b.Clicked() {
						a.gwLbToThread(cur.ThreadID)
					}
					b.Children(func() {
						ui.Icon(c, gwiExternalLink).Size(11.375, 11.375).TextColor(fg).Shrink(0)
						ui.Text(c, cur.ThreadTitle).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…")
					})
				}
			})
			ui.Spacer(c)
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Shrink(0).Children(func() {
				annoLabel, annoTitle := gwLbAnnoLabels(a.hdcLbChat(cur))
				if canAnnotate && gwLbTextButton(c.Key("gw-lb-anno"), gwiWand2, annoLabel, annoTitle) {
					lb.annotate = true
					lb.annoDirect = false
					lb.anno = nil
				}
				icon := gwiCopy
				if lb.copied {
					icon = gwiCheck
				}
				if gwLbIcon(c.Key("gw-lb-copy"), i18n.T("chat.imageMenu.copyImage", "Copy Image"), icon, 29.25, 13) && pic != nil && pic.data != nil {
					a.gwLbCopy(pic.data)
				}
				if gwLbIcon(c.Key("gw-lb-dl"), i18n.T("chat.imageMenu.saveImage", "Save Image"), gwiDownload, 29.25, 13) && pic != nil && pic.data != nil {
					a.gwLbDownload(cur, pic.data)
				}
				// A close button where the window has no controls of its own:
				// on a Mac (the traffic lights are hidden), in a browser tab
				// (the web UI, where the viewer fills the page) and under a
				// tiling window manager (Discord: yuancjun).
				if mac || gwmHideWindowControls() {
					if gwLbIcon(c.Key("gw-lb-close"), i18n.T("common.closeEsc", "Close (Esc)"), gwiX, 29.25, 13) {
						gwLbClose(a)
					}
				} else {
					a.gwControls(c, p, lb.win, true)
				}
			})
		})
		a.gwLbArea(c, pic, loadErr)
		a.gwLbFooter(c, lb, cur)
	})
	a.mxLbToaster(c, p)
}

type gwLbSlideKey struct{}

// gwLbDisplayName returns a clean filename for an image (ignoring raw data URLs).
func gwLbDisplayName(cur *api.GwImage) string {
	if cur == nil {
		return ""
	}
	if fn := strings.TrimSpace(cur.Filename); fn != "" {
		return filepath.Base(fn)
	}
	if u := strings.TrimSpace(cur.URL); u != "" && !strings.HasPrefix(u, "data:") {
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		if b := filepath.Base(u); b != "" && b != "." && b != "/" && len(b) <= 80 && strings.Contains(b, ".") {
			return b
		}
	}
	return ""
}

// gwLbPillName returns the short label for pill index i.
func gwLbPillName(img *api.GwImage, i int) string {
	if fn := gwLbDisplayName(img); fn != "" {
		return fn
	}
	return "#" + strconv.Itoa(i+1)
}

// gwLbFooter renders the centered bottom filename pill switcher (when multiple
// images exist) and subtle keyboard hint line.
func (a *App) gwLbFooter(c *ui.Context, lb *gwLb, cur *api.GwImage) {
	white := ui.RGB(255, 255, 255)
	ui.Column(c.Key("gw-lb-foot")).Padding(4, 16, 12, 16).Gap(6).AlignItems(ui.Center).Shrink(0).FillWidth().Children(func() {
		if len(lb.images) > 1 {
			ui.ScrollHorizontal(c.Key("gw-lb-pills-scroll")).Scrollbars(false).MaxWidthPercent(92).Shrink(0).Children(func() {
				ui.Row(c.Key("gw-lb-pills")).Padding(3, 4).Gap(2).Radius(999).AlignItems(ui.Center).
					Background(white.Alpha(0.07)).Border(1, white.Alpha(0.11)).Children(func() {
					for i := range lb.images {
						active := i == lb.idx
						name := gwLbPillName(&lb.images[i], i)
						pill := ui.ButtonBase(c.Key("gw-lb-pill-"+strconv.Itoa(i))).Height(22).Padding(0, 10).Radius(999).
							MaxWidth(170).AlignItems(ui.Center).Justify(ui.Center).Label(name).Shrink(0)
						fg := white.Alpha(0.55)
						switch {
						case active:
							pill.Background(white.Alpha(0.18))
							fg = white
						case pill.Hovered():
							pill.Background(white.Alpha(0.09))
							fg = white.Alpha(0.88)
						}
						pill.Transition(colorFade(hoverDuration))
						if pill.Clicked() && !active {
							a.gwLbGo(i)
						}
						if active {
							pill.ScrollIntoView()
						}
						pill.Children(func() {
							t := ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…")
							if active {
								t.FontWeight(500)
							}
						})
					}
				})
			})
		}
		ui.Row(c.Key("gw-lb-hints")).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			hint := i18n.T("lightbox.hintSingle", "Scroll to zoom · Esc to close")
			if len(lb.images) > 1 {
				hint = i18n.T("lightbox.hintMulti", "← → to browse · Scroll to zoom · Esc to close")
			}
			ui.Text(c, hint).FontSize(11).LineHeight(1.3).TextColor(white.Alpha(0.42))
			if cur != nil && cur.CreatedAt != "" {
				ui.Text(c, "·").FontSize(11).LineHeight(1.3).TextColor(white.Alpha(0.28))
				ui.Text(c, gwLocaleTime(cur.CreatedAt)).FontSize(11).LineHeight(1.3).TextColor(white.Alpha(0.42))
			}
		})
	})
}

// gwLbNavCircle is a frosted circular navigation button for prev/next stepping.
func gwLbNavCircle(c *ui.Context, label string, icon *ui.SVG) bool {
	white := ui.RGB(255, 255, 255)
	b := ui.ButtonBase(c).Size(36, 36).Radius(999).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	bg := white.Alpha(0.08)
	edge := white.Alpha(0.14)
	fg := white.Alpha(0.78)
	if b.Hovered() {
		bg = white.Alpha(0.18)
		edge = white.Alpha(0.28)
		fg = white
	}
	b.Background(bg).Border(1, edge).Transition(colorFade(hoverDuration))
	mgPress(b, .94, b.Pressed())
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, icon).Size(18, 18).TextColor(fg) })
	return b.Clicked()
}

// gwLbArea is the image with its zoom, pan and prev / next.
func (a *App) gwLbArea(c *ui.Context, pic *gwPic, loadErr string) {
	lb := &a.gw().lb
	white := ui.RGB(255, 255, 255)
	area := ui.Box(c.Key("gw-lb-area")).Grow(1).MinHeight(0).FillWidth().Padding(13).Justify(ui.Center).AlignItems(ui.Center).Clip()
	ab := area.LayoutBounds()
	a.mxGwLbEnter(c, area, ab)
	area.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputScroll:
			// handleWheel: ×0.9 down, ×1.1 up, within 0.5–5.
			if ev.DY == 0 {
				return false
			}
			k := float32(1.1)
			if ev.DY > 0 {
				k = 0.9
			}
			lb.scale = min(max(lb.scale*k, 0.5), 5)
			return true
		case ui.InputZoom:
			// A pinch zooms about where it is, as the touch handlers do.
			ns := min(max(lb.scale*ev.Scale, 0.5), 5)
			r := ns / lb.scale
			px, py := ev.X-ab.W/2, ev.Y-ab.H/2
			lb.x = px*(1-r) + lb.x*r
			lb.y = py*(1-r) + lb.y*r
			lb.scale = ns
			return true
		}
		return false
	})
	dx, dy, pressed := area.Dragged()
	if pressed {
		if !lb.panning {
			lb.panMoved = false
		}
		lb.panning = true
		lb.x += dx
		lb.y += dy
		if dx != 0 || dy != 0 {
			lb.panMoved = true
		}
	} else {
		lb.panning = false
	}
	// A click (a tap) on the dark around the picture closes the viewer,
	// as a lightbox's backdrop does: on a phone's browser there is no Esc
	// (Discord: yuancjun). One on the picture, or one that ended a pan,
	// does not.
	px, py, over := area.PointerPosition()
	if area.Clicked() && !lb.panMoved && over && !gwLbOnPicture(ab, lb, px, py) {
		gwLbClose(a)
	}
	if area.DoubleClicked() {
		if lb.scale > 1 {
			lb.scale, lb.x, lb.y = 1, 0, 0
		} else {
			lb.scale = 2
		}
	}
	lb.imgW, lb.imgH = 0, 0
	area.Children(func() {
		switch {
		case loadErr != "":
			ui.Text(c, loadErr).FontSize(textSm).LineHeight(lhSm).TextColor(white.Alpha(0.6))
		case pic == nil || pic.src == nil:
			gwBorderSpinner(c, 26, white)
		default:
			// max-w calc(100% - 120px), max-h full, object-contain.
			maxW, maxH := ab.W-26-120, ab.H-26
			if pic.w > 0 && pic.h > 0 && maxW > 0 && maxH > 0 {
				s := min(1, maxW/pic.w, maxH/pic.h)
				lb.imgW, lb.imgH = pic.w*s, pic.h*s
				stage := ui.Box(c.Key("gw-lb-stage")).Radius(10).Clip().TransformOrigin(0.5, 0.5)
				if lb.scale <= 1.01 {
					stage.Shadow(0, 12, 36, 0, ui.RGBA(0, 0, 0, 0.45))
				}
				slideX := float32(0)
				if lb.slideGen > 0 {
					lastGen := ui.Local(stage, gwLbSlideKey{}, func() int { return lb.slideGen })
					if *lastGen != lb.slideGen {
						*lastGen = lb.slideGen
						stage.Jump("slide", float32(lb.slideDir)*28)
						stage.Jump("sop", 0.35)
					}
					slideX = stage.AnimateWith("slide", 0, 180*time.Millisecond, twEaseOut)
					if sop := stage.AnimateWith("sop", 1, 180*time.Millisecond, twEaseOut); sop < 1 {
						stage.Opacity(sop)
					}
				}
				sc, x, y := lb.scale, lb.x, lb.y
				// transition: transform 0.2s ease-out only at scale 1.
				d, ease := time.Duration(0), ui.Linear
				if sc == 1 && !lb.panning {
					d, ease = 200*time.Millisecond, ui.CubicBezier(0, 0, .58, 1)
				}
				sc = stage.AnimateWith("sc", sc, d, ease)
				x = stage.AnimateWith("x", x, d, ease)
				y = stage.AnimateWith("y", y, d, ease)
				if sc != 1 || x != 0 || y != 0 || slideX != 0 {
					stage.Translate(x+slideX, y).Scale(sc, sc)
				}
				stage.Children(func() {
					img := movingImage(c, pic.src, pic.play).Size(pic.w*s, pic.h*s).Fit(ui.Contain).Radius(10)
					cur := ui.CursorGrab
					if lb.panning {
						cur = ui.CursorGrabbing
					}
					img.Cursor(cur)
				})
			}
		}
		if len(lb.images) > 1 {
			ui.Box(c).Absolute().Left(16).Top(0).Bottom(0).Justify(ui.Center).Children(func() {
				if gwLbNavCircle(c.Key("gw-lb-prev"), "Previous", gwiChevronLeft) {
					a.gwLbPrev()
				}
			})
			ui.Box(c).Absolute().Right(16).Top(0).Bottom(0).Justify(ui.Center).Children(func() {
				if gwLbNavCircle(c.Key("gw-lb-next"), "Next", gwiChevronRight) {
					a.gwLbNext()
				}
			})
		}
	})
}

// gwLbOnPicture tells whether (x, y), in the image area's box ab, falls
// on the picture as it is drawn: centred, moved by the pan and grown by
// the zoom. With no picture drawn (loading, failed) all of it is
// backdrop.
func gwLbOnPicture(ab ui.Rect, lb *gwLb, x, y float32) bool {
	if lb.imgW <= 0 || lb.imgH <= 0 {
		return false
	}
	hw, hh := lb.imgW*lb.scale/2, lb.imgH*lb.scale/2
	cx, cy := ab.W/2+lb.x, ab.H/2+lb.y
	return x >= cx-hw && x <= cx+hw && y >= cy-hh && y <= cy+hh
}

// gwLbIcon is Button size="icon" variant="ghost" text-white/70
// hover:text-white hover:bg-white/10.
func gwLbIcon(c *ui.Context, label string, icon *ui.SVG, size, iconPx float32) bool {
	return cvTeamLbButton(c, label, icon, size, iconPx)
}

// gwLbTextButton is mgBtn ghost Sm's geometry in white on the lightbox's
// dark scrim (the palette's ghost would be dark-on-dark in light mode):
// an icon and a label (Annotate & Edit).
func gwLbTextButton(c *ui.Context, icon *ui.SVG, label, title string) bool {
	white := ui.RGB(255, 255, 255)
	b := ui.ButtonBase(c).Height(26).Padding(0, sgButtonSmX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(title).Shrink(0)
	polDenBtn(b, 26, false) // ui.density, size sm (cz)
	fg := white.Alpha(0.8)
	if b.Hovered() {
		fg = white
		b.Background(white.Alpha(0.1))
	}
	b.Transition(colorFade(hoverDuration))
	mgPress(b, .96, b.Pressed())
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(fg)
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg)
	})
	return b.Clicked()
}

// gwLbCopy is copyImageFromUrlToClipboard: the image as a PNG, then a
// check for 1.5s.
func (a *App) gwLbCopy(data []byte) {
	lb := &a.gw().lb
	svc := lb.svc
	go func() {
		b := data
		if !bytes.HasPrefix(b, []byte("\x89PNG")) {
			img, _, err := ui.DecodeUpright(data)
			if err != nil {
				a.update(func() { a.mxGwLbFailed(true) })
				return
			}
			var out bytes.Buffer
			if png.Encode(&out, img) != nil {
				a.update(func() { a.mxGwLbFailed(true) })
				return
			}
			b = out.Bytes()
		}
		a.update(func() {
			svc.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b))))
			lb.copied = true
			lb.copyGen++
			gen := lb.copyGen
			time.AfterFunc(1500*time.Millisecond, func() {
				a.update(func() {
					if lb.copyGen == gen {
						lb.copied = false
					}
				})
			})
		})
	}()
}

// gwLbDownload is handleDownload: the filename, else image-<ms>.<ext>.
func (a *App) gwLbDownload(img *api.GwImage, data []byte) {
	name := img.Filename
	if name == "" {
		ext := "png"
		mt := img.MediaType
		if mt == "" {
			mt = http.DetectContentType(data)
		}
		if _, sub, ok := strings.Cut(mt, "/"); ok {
			ext, _, _ = strings.Cut(sub, "+")
		}
		name = "image-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + ext
	}
	win := a.gw().lb.win
	go func() {
		dir, _ := os.UserHomeDir()
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, DefaultPath: filepath.Join(dir, "Downloads", name)})
		if err != nil || path == "" {
			return
		}
		if os.WriteFile(path, data, 0o644) != nil {
			a.update(func() { a.mxGwLbFailed(false) })
		}
	}()
}

// gwLocaleTime is new Date(createdAt).toLocaleString() in en-US.
func gwLocaleTime(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		if ms, err2 := strconv.ParseInt(s, 10, 64); err2 == nil {
			t = time.UnixMilli(ms)
		} else {
			return s
		}
	}
	return fxSysDateTime(t.Local()) // system locale (fx_sysdates.go)
}

// gwLightboxSyncFromGallery keeps a lightbox opened from the Gallery in
// step with the Gallery's later pages: the count and whether more exist.
func (a *App) gwLightboxSyncFromGallery() {
	st := a.gw()
	lb, g := &st.lb, &st.gal
	if lb.win == nil || !lb.fromGallery || lb.busy {
		return
	}
	if len(g.images) > len(lb.images) {
		lb.images = append(lb.images, g.images[len(lb.images):]...)
	}
	lb.total = max(g.total, len(lb.images))
	lb.hasMore = g.hasMore && len(lb.images) >= len(g.images)
}

// gwControls is the window's own minimize / maximize / close on Windows
// and Linux (WindowControls.tsx); dark is the lightbox's white-on-black.
func (a *App) gwControls(c *ui.Context, p *theme.Palette, w *mygo.Window, dark bool) {
	if gwmHideWindowControls() {
		return
	}
	if dark {
		q := *p
		q.MutedForeground = ui.RGB(255, 255, 255).Alpha(0.7)
		q.Muted = ui.RGB(255, 255, 255).Alpha(0.1)
		p = &q
	}
	gwmWindowControls(c, p, w)
}

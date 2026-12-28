package app

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The context's images in the gauge popover (Discord: flydreamu2): every
// image the next request carries — attachments and tools' screenshots —
// as a thumbnail; a click takes one out of the context or puts it back,
// and "Keep latest" takes out all but the newest few. Taking one out
// changes only what the model is sent; the conversation still shows it.

const (
	cvImgSide    = 48.0
	cvImgGap     = 4.875
	cvImgMaxRows = 3
)

// cvImgsFetch loads the open thread's images.
func (a *App) cvImgsFetch() {
	cl, id := a.client, a.current
	if cl == nil || id == "" {
		return
	}
	a.cv.imgsSeq++
	seq := a.cv.imgsSeq
	if a.cv.imgsThread != id {
		a.cv.imgs, a.cv.imgsThread = nil, id
	}
	update := a.cvUpdate()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		res, err := cl.ContextImages(ctx, id)
		update(func() {
			if a.client != cl || seq != a.cv.imgsSeq || a.cv.imgsThread != id || err != nil {
				return
			}
			a.cv.imgs = res
		})
	}()
}

// cvImgsPut stores the exclusion set (keep < 0) or keeps the newest keep
// images. The local list changes at once and rolls back immediately if the
// request fails, so offline clicks never leave stale checkmarks.
func (a *App) cvImgsPut(excluded []string, keep int) {
	cl, id := a.client, a.cv.imgsThread
	if cl == nil || id == "" || a.cv.imgs == nil {
		return
	}
	prev := make([]bool, len(a.cv.imgs.Images))
	for i := range a.cv.imgs.Images {
		prev[i] = a.cv.imgs.Images[i].Excluded
	}
	if keep >= 0 {
		n := len(a.cv.imgs.Images)
		for i := range a.cv.imgs.Images {
			a.cv.imgs.Images[i].Excluded = i < n-keep
		}
	} else {
		exSet := make(map[string]bool, len(excluded))
		for _, k := range excluded {
			exSet[k] = true
		}
		for i := range a.cv.imgs.Images {
			a.cv.imgs.Images[i].Excluded = exSet[a.cv.imgs.Images[i].Key]
		}
	}
	a.cv.imgsSeq++
	seq := a.cv.imgsSeq
	a.cv.gaugeErr = ""
	update := a.cvUpdate()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		res, err := cl.SetContextImages(ctx, id, excluded, keep)
		update(func() {
			if a.client != cl || seq != a.cv.imgsSeq || a.cv.imgsThread != id {
				return
			}
			if err != nil {
				if a.cv.imgs != nil && len(a.cv.imgs.Images) == len(prev) {
					for i, was := range prev {
						a.cv.imgs.Images[i].Excluded = was
					}
				}
				headline, _ := uxSplitError(err.Error())
				a.cv.gaugeErr, a.cv.gaugeNotice = headline, false
				return
			}
			a.cv.imgs = res
			if model := a.pickModel(); model != "" {
				a.fetchContextUsage(id, model)
			}
		})
	}()
}

// cvImgsToggle takes one image out of the context, or puts it back.
func (a *App) cvImgsToggle(key string) {
	if a.cv.imgs == nil {
		return
	}
	excluded := []string{}
	for _, g := range a.cv.imgs.Images {
		next := g.Excluded
		if g.Key == key {
			next = !next
		}
		if next {
			excluded = append(excluded, g.Key)
		}
	}
	a.cvImgsPut(excluded, -1)
}

// cvGaugeImages draws the section; nothing when the context has no images.
func (a *App) cvGaugeImages(c *ui.Context, p *theme.Palette) {
	im := a.cv.imgs
	if im == nil || a.cv.imgsThread != a.current || len(im.Images) == 0 {
		return
	}
	in, out := 0, 0
	for _, g := range im.Images {
		if g.Excluded {
			out++
		} else {
			in++
		}
	}
	ui.Column(c).Padding(6.5, 11.375, 6.5, 11.375).Gap(6.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("chat.contextUsage.images", "Images in context")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground)
			ui.Text(c, fmt.Sprintf("%d / %d", in, len(im.Images))).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
		})
		grid := func() {
			ui.Row(c).Wrap().Gap(cvImgGap).Children(func() {
				// Newest first: the ones a "keep latest" keeps lead.
				for i := len(im.Images) - 1; i >= 0; i-- {
					col := (len(im.Images) - 1 - i) % 4
					a.cvGaugeImage(c, p, im.Images[i].Key, im.Images[i].URL, im.Images[i].ToolName, im.Images[i].Excluded, col)
				}
			})
		}
		if rows := (len(im.Images) + 3) / 4; rows > cvImgMaxRows {
			ui.Scroll(c.Key("cv-ctx-imgs")).FillWidth().MaxHeight(cvImgMaxRows*cvImgSide + (cvImgMaxRows-1)*cvImgGap + cvImgSide/3).Children(grid)
		} else {
			grid()
		}
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(1.625).Children(func() {
				ui.Text(c, i18n.T("chat.contextUsage.keepLatest", "Keep latest")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 3.25, 0, 0)
				for _, n := range []int{1, 3, 5} {
					if n >= len(im.Images) && n != 1 {
						break
					}
					on := a.cvImgsNewestKept(n)
					b := ui.ButtonBase(c.Key("cv-keep-"+strconv.Itoa(n))).Height(19.5).Padding(0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
						Label(i18n.T("chat.contextUsage.keepLatest", "Keep latest") + " " + strconv.Itoa(n))
					fg := p.MutedForeground
					if on {
						b.Background(p.Muted)
						fg = p.PopoverForeground
					} else if b.Hovered() {
						b.Background(rowHover(p))
						fg = p.PopoverForeground
					}
					b.Transition(colorFade(hoverDuration))
					b.Children(func() {
						ui.Text(c, strconv.Itoa(n)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").FontWeight(500).TextColor(fg)
					})
					if b.Clicked() && !on {
						a.cvImgsPut(nil, n)
					}
				}
			})
			if out > 0 {
				b := ui.ButtonBase(c.Key("cv-restore-imgs")).Height(19.5).Padding(0, 6.5).Radius(radiusMd).AlignItems(ui.Center).
					Label(i18n.T("chat.contextUsage.restoreAll", "Put all back"))
				fg := p.MutedForeground
				if b.Hovered() {
					b.Background(rowHover(p))
					fg = p.PopoverForeground
				}
				b.Transition(colorFade(hoverDuration))
				b.Children(func() {
					ui.Text(c, i18n.T("chat.contextUsage.restoreAll", "Put all back")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
				})
				if b.Clicked() {
					a.cvImgsPut([]string{}, -1)
					for i := range im.Images {
						im.Images[i].Excluded = false
					}
				}
			}
		})
	})
}

// cvImgsNewestKept reports whether exactly the newest n images are in.
func (a *App) cvImgsNewestKept(n int) bool {
	imgs := a.cv.imgs.Images
	for i, g := range imgs {
		if g.Excluded != (i < len(imgs)-n) {
			return false
		}
	}
	return true
}

// cvGaugeImage is one thumbnail: dimmed with an eye-off mark when it is
// out of the context.
func (a *App) cvGaugeImage(c *ui.Context, p *theme.Palette, key, url, tool string, excluded bool, col int) {
	tip := i18n.T("chat.contextUsage.imageRemove", "Click to take it out of the context")
	if excluded {
		tip = i18n.T("chat.contextUsage.imageRestore", "Out of the context — click to put it back")
	}
	if tool != "" {
		tip = tool + " · " + tip
	}
	b := ui.ButtonBase(c.Key("cv-img-"+key)).Size(cvImgSide, cvImgSide).Radius(radiusMd).Clip().Shrink(0).
		Background(p.Muted).Border(1, p.Border.Alpha(0.6)).Label(tip).Description(tip)
	if b.Hovered() {
		b.BorderColor(p.Foreground.Alpha(0.35))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		var pic *gwPic
		if url != "" {
			pic = a.gwThumbFit(url, int(cvImgSide*2), int(cvImgSide*2))
		}
		img := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if excluded {
			img.Opacity(0.3)
		}
		img.Children(func() {
			if pic != nil && pic.src != nil {
				ui.Image(c, pic.src).Size(cvImgSide, cvImgSide).Fit(ui.Cover)
			}
		})
		if excluded {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, cviEyeOff).Size(14.625, 14.625).TextColor(p.PopoverForeground)
			})
		}
	})
	// Place the tooltip below the thumbnail (aligned to popover edges on outer
	// columns) so it never overlaps the "Images in context" header above it
	// or protrudes past the popover edge (Discord: tangcuyu).
	at, self, ox := ui.AnchorBottom, ui.AnchorTop, float32(0.5)
	switch col {
	case 0:
		at, self, ox = ui.AnchorBottomStart, ui.AnchorTopStart, 0
	case 3:
		at, self, ox = ui.AnchorBottomEnd, ui.AnchorTopEnd, 1
	}
	mrTipBase(c, b, "cv-img-tip:"+key, ox, 0, 0, -slide, func(t ui.Element) {
		tipShadow(t.AttachTo(b, at, self).Margin(6, 0, 0, 0).MaxWidth(220).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		t.Children(func() {
			ui.Text(c, tip).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
		})
	})
	if b.Clicked() {
		a.cvImgsToggle(key)
	}
}

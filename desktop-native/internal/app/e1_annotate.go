package app

// e1_annotate.go: AnnotateDialog (components/herdr/AnnotateDialog.tsx), the
// agent chat's dialog for marking up an image: draw numbered regions, say
// what each one is about, and the marked image plus those words go into
// the chat's composer. The composer opens it from an attachment's
// thumbnail (the result replaces that attachment) and from a chat image's
// "Annotate" pill. The marks, their chips and the flattening are the
// lightbox annotator's (gw_annotate.go).

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type e1Anno struct {
	open    bool
	pres    presence
	key     string // the chat (pane key) the result goes to
	src     string
	replace string // the attachment the result replaces ("" = a new one)
	an      *gwAnno
	tool    string
	color   string
	note    string
	busy    bool
	seq     int
}

var e1Annos = map[*App]*e1Anno{}

func (a *App) e1AnnoS() *e1Anno {
	s := e1Annos[a]
	if s == nil {
		s = &e1Anno{}
		e1Annos[a] = s
	}
	return s
}

// e1AnnoOpen is setAnnotating({src, replace}).
func (a *App) e1AnnoOpen(ps *hdcPaneSt, src, replace string) {
	s := a.e1AnnoS()
	s.seq++
	*s = e1Anno{open: true, pres: s.pres, key: ps.key, src: src, replace: replace, tool: "brush", color: gwAnnoColors[0], seq: s.seq}
}

// e1AnnotateAtt opens the dialog on an attached image, handing the
// lightbox cache the bytes already here.
func (a *App) e1AnnotateAtt(ps *hdcPaneSt, x *hdcAtt) {
	u := hdcImageURLFor(ps.sel, x.path)
	if x.data != nil && x.thumb != nil {
		if s := a.gw(); s.full[u] == nil || s.full[u].failed {
			w, h := ui.ImageSize(x.thumb)
			s.full[u] = &gwPic{src: x.thumb, data: x.data, w: w, h: h}
		}
	}
	a.e1AnnoOpen(ps, u, x.id)
}

func (s *e1Anno) close() { s.open, s.busy = false, false }

// e1AnnoDialog draws the dialog for the pane it was opened for.
func (a *App) e1AnnoDialog(c *ui.Context, p *theme.Palette, hs *hdcState, ps *hdcPaneSt) {
	s := a.e1AnnoS()
	if s.key != ps.key {
		return
	}
	ww, wh := c.Size()
	w := min(1100, ww*0.94)
	hdcDialog(c, p, "e1-anno", &s.pres, s.open, s.close, w, .92, i18n.T("herdr.annotate.title", "Annotate image"), func() {
		if s.src == "" {
			return
		}
		pic := a.gwFull(s.src)
		if s.an == nil && pic != nil && pic.src != nil {
			s.an = gwNewAnno(s.src, pic)
			s.an.herdr = true
		}
		an := s.an
		if an != nil {
			an.tool, an.color = s.tool, s.color
		}
		nRegions := 0
		if an != nil {
			nRegions = len(an.regions)
		}
		canApply := !s.busy && an != nil && (nRegions > 0 || strings.TrimSpace(s.note) != "")
		apply := func() {
			if canApply {
				a.e1AnnoApply(hs, s, pic)
			}
		}
		// px-6 pb-5, gap-3
		ui.Column(c.Key("e1-anno-body")).FillWidth().Gap(9.75).Padding(0, 19.5, 16.25, 19.5).Children(func() {
			ui.Row(c.Key("bar")).FillWidth().Wrap().Gap(4.875).AlignItems(ui.Center).Children(func() {
				tools := []struct {
					tool, label string
					icon        *ui.SVG
				}{
					{"select", i18n.T("chat.imageAnnotate.tool.select", "Select"), gwiMousePointer2},
					{"rect", i18n.T("chat.imageAnnotate.tool.rect", "Box"), gwiSquare},
					{"ellipse", i18n.T("chat.imageAnnotate.tool.ellipse", "Circle"), gwiCircle},
					{"brush", i18n.T("chat.imageAnnotate.tool.brush", "Draw"), gwiPencil},
					{"arrow", i18n.T("chat.imageAnnotate.tool.arrow", "Arrow"), gwiArrowUpRight},
				}
				for _, t := range tools {
					if e1AnnoIconBtn(c.Key("t-"+t.tool), p, t.icon, t.label, s.tool == t.tool, false) {
						s.tool = t.tool
						if an != nil && t.tool != "select" {
							an.sel = 0
						}
					}
				}
				e1AnnoSep(c, p)
				for _, col := range gwAnnoColors {
					b := ui.ButtonBase(c.Key("c-"+col)).Size(19.5, 19.5).Radius(9.75).Background(ui.Hex(col)).
						Label(i18n.T("chat.imageAnnotate.color", "Color")).Shrink(0).TransformOrigin(0.5, 0.5)
					sc, bc := float32(1), p.Border
					switch {
					case s.color == col:
						sc, bc = 1.1, p.Foreground
					case b.Hovered():
						sc = 1.05
					}
					b.Border(2, bc).Scale(fadeValue(b, dimKey{}, sc, hoverDuration), fadeValue(b, dimKey{}, sc, hoverDuration))
					if b.Clicked() {
						s.color = col
						if an != nil && an.sel != 0 {
							for _, r := range an.regions {
								if r.id == an.sel {
									r.color = col
								}
							}
						}
					}
				}
				e1AnnoSep(c, p)
				if e1AnnoIconBtn(c.Key("undo"), p, gwiUndo2, i18n.T("chat.imageAnnotate.undo", "Undo"), false, an == nil || len(an.regions) == 0) {
					an.undo()
				}
				if e1AnnoIconBtn(c.Key("redo"), p, gwiRedo2, i18n.T("chat.imageAnnotate.redo", "Redo"), false, an == nil || len(an.redo) == 0) {
					an.redoOne()
				}
				if e1AnnoIconBtn(c.Key("clear"), p, gwiTrash2, i18n.T("chat.imageAnnotate.clearAll", "Clear all"), false, nRegions == 0) {
					an.clear()
				}
			})
			// relative flex min-h-[240px] flex-1 items-center justify-center
			// rounded-lg bg-black/85 p-3; the canvas max-h-[62vh] max-w-full.
			area := ui.Box(c.Key("area")).FillWidth().MinHeight(240).Radius(8.125).Background(ui.RGBA(0, 0, 0, 0.85)).
				Padding(9.75).Justify(ui.Center).AlignItems(ui.Center).Clip()
			if an != nil && an.sel != 0 && !c.TextFocused() && (area.OverlayShortcut(0, ui.KeyBackspace) || area.OverlayShortcut(0, ui.KeyDelete)) {
				an.remove(an.sel)
			}
			aw := area.LayoutBounds().W - 19.5
			if aw <= 0 {
				aw = w - 39 - 19.5
			}
			area.Children(func() {
				switch {
				case an != nil:
					k := min(1, aw/an.cw, wh*0.62/an.ch)
					dw, dh := an.cw*k, an.ch*k
					cv := ui.Box(c.Key("canvas")).Size(dw, dh).Shrink(0).Focusable()
					if an.blur {
						an.blur = false
						cv.Focus()
					}
					if an.tool == "select" {
						cv.Cursor(ui.CursorDefault)
					} else {
						cv.Cursor(ui.CursorCrosshair)
					}
					cv.HandleInput(func(ev ui.InputEvent) bool { return an.pointer(ev, dw, dh) })
					white := ui.RGB(255, 255, 255)
					cv.Draw(func(pt *ui.Painter, r ui.Rect) {
						pt.Image(pic.src, r, ui.Contain)
						kk := r.W / an.cw
						for _, rg := range an.regions {
							gwPaintRegion(pt, r, an, rg, kk, true)
						}
						if an.drawing != nil {
							gwPaintRegion(pt, r, an, an.drawing, kk, false)
						}
						for _, rg := range an.regions {
							if rg.id != an.sel {
								continue
							}
							x0, y0, x1, y1 := rg.bbox()
							bw := max(2, an.badge()*0.18) * kk
							pad := max(6, an.badge()*0.5) * kk
							pt.StrokeDashed(ui.Rect{X: r.X + x0*r.W - pad, Y: r.Y + y0*r.H - pad, W: (x1-x0)*r.W + 2*pad, H: (y1-y0)*r.H + 2*pad}, white.Alpha(0.95), 0, bw)
						}
					})
					cv.Children(func() {
						for _, rg := range an.regions {
							a.gwAnnoChip(c, an, rg, dw, dh)
						}
					})
				case pic != nil && pic.failed:
					ui.Text(c, i18n.T("herdr.annotate.loadFailed", "Couldn't load the image.")).FontSize(13).TextColor(ui.RGBA(255, 255, 255, 0.6))
				default:
					ic := ui.Icon(c.Key("spin"), gwiLoader2).Size(16.25, 16.25).TextColor(ui.RGBA(255, 255, 255, 0.6))
					ic.TransformOrigin(0.5, 0.5).Spinning("spin", 1e9)
				}
				if an != nil && nRegions == 0 && an.drawing == nil {
					ui.Box(c.Key("hint")).Absolute().Left(0).Right(0).Bottom(9.75).AlignItems(ui.Center).PassThrough().Children(func() {
						ui.Box(c).Radius(999).Background(ui.RGBA(0, 0, 0, 0.55)).BackdropBlur(4).Padding(4.875, 11.375).Children(func() {
							ui.Text(c, i18n.T("herdr.annotate.hint", "Draw on the image where you mean, then say what each spot is about")).
								FontSize(textXs).LineHeight(lhXs).TextColor(ui.RGBA(255, 255, 255, 0.7))
						})
					})
				}
			})
			ui.Row(c.Key("act")).FillWidth().Gap(9.75).AlignItems(ui.Center).Children(func() {
				in := ui.TextInputBase(c.Key("note"), &s.note).Grow(1).MinWidth(0).Height(29.25).Radius(8.125).
					Border(1, p.Border).Padding(0, 9.75).FontSize(13).TextColor(p.Foreground).TextAlign(ui.Start).
					Placeholder(i18n.T("herdr.annotate.notePlaceholder", "Anything else to say (optional)")).
					PlaceholderColor(p.MutedForeground.Alpha(0.6))
				if in.Focused() {
					in.BorderColor(p.Foreground.Alpha(0.3))
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && !k.Composing() {
						apply()
						return true
					}
					return false
				})
				if brOaBtn(c.Key("cancel"), p, btnGhost, nil, false, i18n.T("common.cancel", "Cancel"), false, 29.25, false).Clicked() {
					s.close()
				}
				var icon *ui.SVG
				if s.busy {
					icon = gwiLoader2
				}
				if brOaBtn(c.Key("add"), p, btnPrimary, icon, s.busy, i18n.T("herdr.annotate.add", "Add to message"), !canApply, 29.25, false).Clicked() {
					apply()
				}
			})
		})
	})
}

func e1AnnoSep(c *ui.Context, p *theme.Palette) {
	ui.Box(c).Size(1, 16.25).Margin(0, 3.25).Background(p.Border).Shrink(0)
}

// e1AnnoIconBtn is the dialog's iconButton: size-8 rounded-md, muted,
// hover bg-muted; pressed bg-foreground text-background; disabled
// opacity-30.
func e1AnnoIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, active, disabled bool) bool {
	b := ui.ButtonBase(c).Size(26, 26).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label).Shrink(0).Disabled(disabled)
	fg := p.MutedForeground
	switch {
	case active:
		b.Background(p.Foreground)
		fg = p.Background
	case disabled:
		b.Opacity(0.3)
	case b.Hovered():
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
	return b.Clicked() && !disabled
}

// e1AnnoApply is apply + the composer's annotated(): flatten, close, the
// image uploaded in the attachment's place (or as a new one) and the
// words appended to the text, the field focused.
func (a *App) e1AnnoApply(hs *hdcState, s *e1Anno, pic *gwPic) {
	an := s.an
	if an == nil || pic == nil || pic.data == nil || s.busy {
		return
	}
	s.busy = true
	regions := make([]gwRegion, len(an.regions))
	for i, r := range an.regions {
		regions[i] = *r
		regions[i].pts = append([][2]float32(nil), r.pts...)
	}
	snap := *an
	note, key, replace, seq := s.note, s.key, s.replace, s.seq
	data := pic.data
	go func() {
		out, err := gwFlatten(data, &snap, regions)
		a.update(func() {
			if s.seq != seq {
				return
			}
			s.busy = false
			if err != nil {
				return
			}
			s.close()
			ps := hs.panes[key]
			if ps == nil || ps.sel == nil {
				return
			}
			d := hs.draft(key)
			d.err = ""
			a.hdcUpload(ps, d, hdcFile{data: out, mime: "image/png", size: int64(len(out))}, "", true, replace)
			if draft := hdcAnnotationDraft(i18n.T("herdr.annotate.header", "Marks on the image (numbers match the regions):"), regions, note); draft != "" {
				if strings.TrimSpace(d.text) != "" {
					d.text = strings.TrimRight(d.text, " \t\r\n") + "\n\n" + draft
				} else {
					d.text = draft
				}
			}
			d.caret, d.focus = len([]rune(d.text)), true
		})
	}()
}

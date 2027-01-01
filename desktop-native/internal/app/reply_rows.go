package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// What a chat shows between its words has one look, a row: one line, on a
// surface of its own or together with the others of its kind. The herdr chats
// a reply handed work to (n3a_herdrcards.go), the files it made and the pages
// it names (w5_resources.go, hdc_filecards.go), an agent's background jobs,
// its subagents and the messages of its teammates (hdc_items.go,
// hdc_subagents.go). A row says what the thing is on the left and how it
// stands on the right (Working, 3:08 PM, 1.2 MB). With the pointer on it the
// right says what a click does; a row that opens in place has a chevron.

const (
	replyRowH   = 44 // a row of one line
	replyRowPad = 14
	replyRowGap = 12
	replyMark   = 16                                    // the agent's mark or the file's icon, bare
	replyRowIn  = replyRowPad + replyMark + replyRowGap // where titles start
	replyLineH  = 20
	replySub    = 12.0 // the size of all but the title
	replyAct    = 24   // a row's own button
)

// replySurface is what the rows sit on: the card colour alone in dark
// themes, with a hairline around it in light ones.
func replySurface(c *ui.Context, p *theme.Palette) ui.Element {
	e := ui.Column(c).FillWidth().Radius(chatBubbleR).Background(p.Card).Clip()
	if !p.Dark {
		e.Shadow(0, 0, 0, 1, ui.RGBA(0, 0, 0, .05))
	}
	return e
}

// replyRows is a surface of n rows, a hairline from the names on between
// two of them.
func replyRows(c *ui.Context, p *theme.Palette, n int, row func(i int)) {
	replySurface(c, p).Children(func() {
		for i := range n {
			if i > 0 {
				ui.Box(c.Key("rule:"+strconv.Itoa(i))).Height(1).Shrink(0).AlignSelf(ui.Stretch).
					Margin(0, 0, 0, replyRowIn).Background(p.Border.Alpha(.75))
			}
			row(i)
		}
	})
}

// replyItem is one row.
type replyItem struct {
	mark    func() // replyMark square
	title   string
	tip     func(title ui.Element) // the title's tooltip
	fault   string                 // what went wrong, after the title, in red
	place   string                 // where it is or what kind, after that; both give way first
	caption string                 // what was said it is, in full under the title
	label   string                 // the row's name to assistive technology
	about   string                 // and what else it says, read after the name
	state   func()                 // how it stands, nil when that is not known
	closed  bool                   // it is gone: nothing to open
	still   bool                   // it is all there is: nothing to open either, but not gone
	folds   bool                   // a click opens it in place, where open is whether it is
	open    bool                   // and its title shows in full
	act     *replyAction           // a button of its own, where the row's click does something else
	menu    func(m *ui.Menu)
}

type replyAction struct {
	icon  *ui.SVG
	label string
	run   func()
}

// replyRowView draws it and reports a click on the row, not on its button.
func replyRowView(c *ui.Context, p *theme.Palette, it replyItem) bool {
	b := ui.ButtonBase(c).FillWidth().MinWidth(0).MinHeight(replyRowH).Padding((replyRowH-replyLineH)/2, replyRowPad).Gap(replyRowGap).
		AlignItems(ui.Start).Justify(ui.Start).Label(it.label).Disabled(it.closed)
	if it.about != "" {
		b.Description(it.about)
	}
	if it.menu != nil {
		b.ContextMenu(it.menu)
	}
	if it.folds {
		b.Expanded(it.open)
	}
	// Or the keyboard is on it, or on its button.
	on := !it.closed && !it.still && (b.Hovered() || b.FocusVisible() || b.FocusWithin() && !b.Focused())
	bg := p.Foreground.Alpha(0)
	switch {
	case it.closed:
		b.Opacity(.5).M3DisabledUndimmed()
	case it.still:
		b.Cursor(ui.CursorDefault)
	case b.Pressed():
		bg = p.Foreground.Alpha(.06)
	case b.Hovered():
		bg = p.Foreground.Alpha(.035)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	// Inside the row, which the surface clips.
	b.FocusRing(false).DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if b.FocusVisible() {
			const rad = chatBubbleR - 7
			pt.FocusRing(ui.Rect{X: r.X + 4, Y: r.Y + 4, W: r.W - 8, H: r.H - 8}, [4]float32{rad, rad, rad, rad})
		}
	})
	acted := false
	b.Children(func() {
		ui.Box(c).Size(replyMark, replyMark).Shrink(0).Margin((replyLineH-replyMark)/2, 0, 0, 0).Children(it.mark)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			line := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline)
			if !it.open {
				line.Height(replyLineH) // two sizes on one baseline are a point higher
			}
			line.Children(func() {
				t := ui.Text(c, it.title).FontSize(13.5).LineHeight(replyLineH / 13.5).FontWeight(500).TextColor(p.Foreground).
					Shrink(1).MinWidth(0).TextAlign(ui.Start)
				if !it.open {
					t.MaxLines(1).Ellipsis("…")
				}
				if it.tip != nil {
					it.tip(t)
				}
				if it.fault != "" || it.place != "" {
					pl := ui.Box(c.Key("place")).Shrink(1e7).MinWidth(0).Clip() // all of it before the title loses a letter
					if r := pl.Bounds(); r.H > 0 && r.W < 20 {
						pl.Opacity(0) // room for the "…" alone
					}
					pl.Children(func() {
						fg, text := p.MutedForeground, it.place
						if it.fault != "" {
							fg, text = msgRed(p), it.fault
							if it.place != "" {
								text += " · " + it.place
							}
						}
						ui.Text(c, text).FontSize(replySub).LineHeight(replyLineH / replySub).TextColor(fg).
							SingleLine().Ellipsis("…").MinWidth(0).TextAlign(ui.Start)
					})
				}
			})
			if it.caption != "" {
				ui.Text(c, it.caption).FontSize(replySub).LineHeight(18/replySub).TextColor(p.MutedForeground).Margin(2, 0, 0, 0).TextAlign(ui.Start)
			}
		})
		switch {
		case it.folds || it.still:
			ui.Row(c.Key("end")).Height(replyLineH).Shrink(0).Gap(10).AlignItems(ui.Center).Children(func() {
				if it.state != nil {
					ui.Row(c.Key("state")).Gap(6).AlignItems(ui.Center).Children(it.state)
				}
				if it.folds {
					fg := p.Foreground.Alpha(.4)
					if on {
						fg = p.Foreground.Alpha(.8)
					}
					hdcChevron(c, "chev", it.open, 12, fadeColor(b, "chev", fg, hoverDuration))
				}
			})
		case !it.closed || it.state != nil:
			acted = replyRowEnd(c, p, b, it, on)
		}
	})
	return b.Clicked() && !acted && !it.closed && !it.still
}

// replyFold is what a row that opens in place has under it, from the title's
// edge on.
func replyFold(c *ui.Context, p *theme.Palette, open bool, body func()) {
	hdcReveal(c, "reveal", open, func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Box(c).Height(1).AlignSelf(ui.Stretch).Margin(0, 0, 0, replyRowIn).Background(p.Border.Alpha(.75))
			ui.Column(c).FillWidth().Padding(12, replyRowPad, replyRowPad, replyRowIn).Children(body)
		})
	})
}

// replyRowEnd is the row's right side: how the thing stands, giving way to
// what a click does while the row is on. Both are laid out all the time, one
// over the other, so the title keeps its room when they change places.
func replyRowEnd(c *ui.Context, p *theme.Palette, b ui.Element, it replyItem, on bool) (acted bool) {
	ui.Column(c.Key("end")).Shrink(0).AlignItems(ui.End).Children(func() {
		show := float32(0)
		if on {
			show = 1
		}
		show = fadeValue(b, "end", show, hoverDuration)
		if it.state != nil {
			ui.Row(c.Key("state")).Height(replyLineH).Gap(6).AlignItems(ui.Center).Opacity(1 - show).Children(it.state)
		} else {
			ui.Box(c.Key("state")).Height(replyLineH)
		}
		if it.closed {
			return
		}
		rest := float32(0)
		if it.state == nil {
			rest = .5 // nothing else on this side says it opens
		}
		fg := p.Foreground.Alpha(.8)
		if it.act == nil {
			ui.Row(c.Key("open")).Height(replyLineH).Margin(-replyLineH, 0, 0, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("chat.endResource.open", "Open")).FontSize(replySub).LineHeight(16 / replySub).TextColor(fg).NoWrap().Opacity(show)
				ui.Icon(c, msgIcArrowUpRight).Size(12, 12).Shrink(0).TextColor(fg).Opacity(rest + (1-rest)*show)
			})
			return
		}
		const out = (replyAct - replyLineH) / 2 // its box past the line's, its icon level with the other rows' ends
		ar := ui.ButtonBase(c.Key("act")).Size(replyAct, replyAct).Margin(-replyLineH-out, -out-4, -out, 0).Radius(radiusMd).
			Justify(ui.Center).AlignItems(ui.Center).Label(it.act.label).Tooltip(it.act.label)
		abg := p.Foreground.Alpha(0)
		if ar.Hovered() {
			fg, abg = p.Foreground, p.Foreground.Alpha(.08)
		}
		ar.Background(abg).Transition(colorFade(hoverDuration)).Opacity(rest + (1-rest)*show)
		if ar.Clicked() {
			acted = true
			it.act.run()
		}
		ar.Children(func() {
			ui.Icon(c, it.act.icon).Size(13, 13).TextColor(fadeColor(ar, "icon", fg, hoverDuration))
		})
	})
	return acted
}

// replyWord is a word of the row's right side.
func replyWord(c *ui.Context, s string, col ui.Color) {
	ui.Text(c, s).FontSize(replySub).LineHeight(16 / replySub).TextColor(col).NoWrap().Shrink(0)
}

// replyFilePlace is what a file's row says after its name: what kind of file
// it is ("Document", with "· PDF" when the name doesn't end in it), else the
// folder it is in. home, "" for another computer's file, is written ~.
func replyFilePlace(path, title, home string) string {
	ext := strings.ToUpper(msgExt(path))
	kind := ""
	if ext != "" {
		switch msgFileKind(path) {
		case "artifactDocument", "document", "pdf":
			kind = i18n.T("chat.endResource.documentFileType", "Document · {{extension}}", "extension", ext)
		case "spreadsheet":
			kind = i18n.T("chat.endResource.spreadsheetFileType", "Spreadsheet · {{extension}}", "extension", ext)
		case "presentation":
			kind = i18n.T("chat.endResource.presentationFileType", "Slides · {{extension}}", "extension", ext)
		case "image":
			kind = i18n.T("chat.endResource.imageFileType", "Image · {{extension}}", "extension", ext)
		case "folder":
			kind = i18n.T("chat.endResource.archiveFileType", "Archive · {{extension}}", "extension", ext)
		}
		if strings.HasSuffix(strings.ToUpper(title), "."+ext) {
			kind = strings.TrimSuffix(kind, " · "+ext)
		}
	}
	if kind != "" {
		return kind
	}
	dir := hdcDirName(path)
	switch {
	case dir == ".":
		return ""
	case home != "" && (dir == home || strings.HasPrefix(dir, home+string(filepath.Separator))):
		return "~" + dir[len(home):]
	}
	return dir
}

// replyFileLoc is replyFilePlace with a word for a file in a temporary or a
// settings folder.
func replyFileLoc(path, title, home string) string {
	place, loc := replyFilePlace(path, title, home), ""
	switch msgLocation(path) {
	case "temp":
		loc = i18n.T("chat.endResource.locationTemp", "Temp")
	case "global":
		loc = i18n.T("chat.endResource.locationGlobal", "Global")
	}
	if place != "" && loc != "" {
		return place + " · " + loc
	}
	return place + loc
}

// replyFileSize is the size of a file of this computer as a row's right
// side, nil when it is not known.
func replyFileSize(c *ui.Context, p *theme.Palette, path string) func() {
	n, ok := hdcFileSize(path)
	if !ok {
		return nil
	}
	return func() { replyWord(c, w1FormatBytes(n), p.MutedForeground) }
}

package app

// The Outputs panel's full view of one file, in the panel itself: a
// document rendered, a picture fitted to the panel, plain text as it is;
// a page opens in the dock's browser. Reading what an agent made should not
// mean opening an editor every time (Discord: xiaoyumuxi).

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	outViewNone = iota
	outViewMarkdown
	outViewText
	outViewImage
	outViewPage
)

// outViewKind is how the panel shows a file in full; outViewNone for one it
// leaves to the editor (a PDF, a spreadsheet, an archive, code).
func outViewKind(name string) int {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
	case "md", "markdown", "mdx":
		return outViewMarkdown
	case "txt", "rst", "csv", "tsv", "log", "json", "jsonl", "yaml", "yml", "toml", "xml":
		return outViewText
	case "png", "jpg", "jpeg", "gif", "webp":
		return outViewImage
	case "html", "htm":
		return outViewPage
	}
	return outViewNone
}

// outViewOpen shows f, a file of this computer, in full: in the panel, or a
// page in the dock's browser. False when it cannot be shown here.
func (a *App) outViewOpen(st *outPanelSt, f outFile) bool {
	if f.abs == "" {
		return false
	}
	kind := outViewKind(f.abs)
	switch kind {
	case outViewNone:
		return false
	case outViewPage:
		if a.artOpenAbsHTML(f.abs) {
			return true
		}
		kind = outViewText // no browser here: its source
	}
	st.show(f, kind)
	return true
}

// show opens f in the panel.
func (st *outPanelSt) show(f outFile, kind int) {
	st.view, st.viewFile, st.viewKind, st.viewLine = f.id(), f, kind, f.line
	st.viewFar, st.viewAll = nil, false
	st.viewScroll = ui.ScrollState{}
}

// id is what the panel knows f by.
func (f *outFile) id() string {
	if f.key != "" {
		return f.key
	}
	return f.path
}

// place is where f is, on whichever computer; "" for one that is gone.
func (f *outFile) place() string {
	if f.abs != "" {
		return f.abs
	}
	return f.far
}

func outIndex(files []outFile, id string) int {
	return slices.IndexFunc(files, func(f outFile) bool { return f.id() == id })
}

// outIsHere is whether abs is still a file on this computer: hdcIsFile
// keeps the yes it once gave, and an agent's worktree goes when it is done.
var outIsHere = func(abs string) bool {
	if abs == "" {
		return false
	}
	fi, err := os.Stat(abs)
	return err == nil && !fi.IsDir()
}

const outFullMax = 2 << 20

type outFull struct {
	text string
	err  bool
	done bool
}

var (
	outFullsMu sync.Mutex
	outFulls   = map[string]*outFull{}
)

// outFullText is a local text file, read in the background (the first
// 2 MB); done is false until it is, ok false for one that isn't text.
func (a *App) outFullText(abs string) (text string, done, ok bool) {
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		return "", true, false
	}
	key := abs + "\x00" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	outFullsMu.Lock()
	defer outFullsMu.Unlock()
	e := outFulls[key]
	if e == nil {
		e = &outFull{}
		outFulls[key] = e
		go func() {
			var r outFull
			f, err := os.Open(abs)
			if err == nil {
				b, _ := io.ReadAll(io.LimitReader(f, outFullMax))
				f.Close()
				for k := 0; k < 3 && len(b) == outFullMax && !utf8.Valid(b); k++ {
					b = b[:len(b)-1] // a rune cut where the read stopped
				}
				r.text, r.err = string(b), !utf8.Valid(b)
			} else {
				r.err = true
			}
			r.done = true
			outFullsMu.Lock()
			*e = r
			outFullsMu.Unlock()
			a.update(func() {})
		}()
	}
	return e.text, e.done, e.done && !e.err
}

// outMdOptions is the markdown look of the Files tab's preview, without
// what needs the dock's workspace (its links and pictures).
func (a *App) outMdOptions(p *theme.Palette, st *outPanelSt) *markdown.Options {
	codeFont := a.uiCodeFont()
	if st.mdSet && st.mdDark == p.Dark && st.mdBg == p.Background && st.md.Theme != nil && st.md.Theme.CodeFont == codeFont {
		return &st.md
	}
	st.mdSet, st.mdDark, st.mdBg = true, p.Dark, p.Background
	th := markdown.DefaultTheme(p.UI())
	th.FontSize = textBody
	th.CodeFont = codeFont
	th.LineHeight = 1.4
	th.CodeLineHeight = 16.25 / textSm
	th.Text, th.Muted, th.Link, th.Strong = p.Foreground, p.MutedForeground, p.Primary, p.Foreground
	th.StrongWeight = 600
	th.CodeSize = textSm / textBody
	th.BlockSpacing = 1
	th.ItemSpacing = 0
	th.InsideMarkers = true
	th.Marker = p.Foreground
	th.ListPadding = 0.5
	th.ListItemPadding = 0.25
	th.Headings[0] = markdown.HeadingStyle{Size: 1.5, Weight: 600, Top: 0, Bottom: 0.5}
	th.Headings[1] = markdown.HeadingStyle{Size: 1.3, Weight: 600, Top: 1.25, Bottom: 0.5}
	th.Headings[2] = markdown.HeadingStyle{Size: 1.15, Weight: 600, Top: 1, Bottom: 0.5}
	fb1StreamdownMd(th, p) // fb1_markdown.go
	st.md = markdown.Options{Theme: th}
	return &st.md
}

// outViewer is the panel while a file is open in it: a bar (back, the
// name, the editor, Finder) over the file, or over what the chat wrote to
// one that is gone.
func (a *App) outViewer(c *ui.Context, p *theme.Palette, st *outPanelSt, ops outOps) {
	f := st.viewFile
	abs := f.abs
	here := f.far == "" && outIsHere(abs)
	ui.Column(c.Key("out-view")).Grow(1).FillWidth().FillHeight().MinHeight(0).Children(func() {
		ui.Row(c.Key("bar")).FillWidth().Height(35).Shrink(0).Padding(0, 6.5).Gap(3.25).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
			ghost := ghostIcon{w: 26, radius: 7, icon: 14, fg: p.MutedForeground, hoverFg: p.Foreground}
			if ghost.build(c.Key("back"), p, luChevronLeft, i18n.T("common.back", "Back")).Clicked() {
				st.view = ""
			}
			ui.Text(c, rcBase(f.path)).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).FontWeight(600).
				TextColor(p.Foreground).SingleLine().Ellipsis("…").TextAlign(ui.Start)
			ghost.icon = 13
			switch {
			case webFileUI:
				if ops.download != nil && f.place() != "" && ghost.build(c.Key("download"), p, apIDownload, webDownloadLabel()).Clicked() {
					ops.download(f)
				}
			case here:
				if ghost.build(c.Key("editor"), p, artFICode, i18n.T("herdr.chat.openInEditor", "Open in editor")).Clicked() {
					a.outEditor(f)
				}
				if ops.reveal != nil {
					if ghost.build(c.Key("reveal"), p, artFIFolderOpen, artRevealLabel()).Clicked() {
						ops.reveal(f)
					}
				}
			}
		})
		switch {
		case f.far != "":
			a.outFarView(c, p, st, ops)
		case !here:
			a.outRecord(c, p, st, i18n.T("outputs.goneNote", "This file isn't there anymore. Below is what this chat wrote."))
		case st.viewKind == outViewImage:
			outPicture(c, p, abs, a.outImage(abs), false)
		default:
			text, done, ok := a.outFullText(abs)
			switch {
			case !done:
				outWait(c, p)
			case !ok:
				outEmpty(c, p, i18n.T("artifactsUi.previewUnavailable", "Preview not available"))
			default:
				a.outText(c, p, st, text, "")
			}
		}
	})
}

// outText is a file's text over the rest of the panel, a document rendered;
// note, when set, is a quiet line above it.
func (a *App) outText(c *ui.Context, p *theme.Palette, st *outPanelSt, text, note string) {
	ui.Scroll(c.Key("doc")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.viewScroll).Children(func() {
		ui.Column(c).FillWidth().Padding(11.375, 13).Gap(11.375).Children(func() {
			outNote(c, p, note)
			if st.viewKind == outViewMarkdown {
				markdown.View(c, text, a.outMdOptions(p, st))
				return
			}
			ui.Text(c.Key("text"), text).Selectable().Font(theme.FontMono).FontSize(11).LineHeight(1.5).TextColor(p.Foreground).TextAlign(ui.Start)
		})
	})
}

func outNote(c *ui.Context, p *theme.Palette, note string) {
	if note != "" {
		ui.Text(c.Key("note"), note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start)
	}
}

// outPicture is a picture fitted to the panel; nil is one still being read,
// or, once done, one that can't be shown.
func outPicture(c *ui.Context, p *theme.Palette, key string, img ui.ImageSource, done bool) {
	if img == nil && done {
		outEmpty(c, p, i18n.T("artifactsUi.previewUnavailable", "Preview not available"))
		return
	}
	ui.Box(c.Key("pic")).Grow(1).FillWidth().MinHeight(0).Padding(9.75).Clip().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		if img == nil {
			outViewSpin(c, p)
			return
		}
		ui.Image(c.Key(key), img).FillWidth().FillHeight().Fit(ui.Contain)
	})
}

func outWait(c *ui.Context, p *theme.Palette) {
	ui.Box(c.Key("wait")).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Children(func() { outViewSpin(c, p) })
}

func outViewSpin(c *ui.Context, p *theme.Palette) {
	ic := ui.Icon(c, artFILoader2).Size(16, 16).TextColor(p.MutedForeground)
	ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
}

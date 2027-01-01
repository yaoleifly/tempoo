package app

// The dock's Files for a herdr chat whose pane runs on another of hc's
// machines (`hc machine add`): that machine's folder, listed and read
// there through the server (GET /api/herdr/machine/list and /read, which
// go through hc's machine.exec). Its folder is not on this computer, and
// the same path here is another computer's files, so the workspace dock
// can't open it; this one only reads (Discord: yuan2514).

import (
	"context"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	// hdMachImageMax matches artifacts_files.go's 64 MiB image preview ceiling.
	hdMachImageMax = 64 << 20
	// hdMachTextMax caps in-memory text/markdown previews from an hc machine.
	hdMachTextMax = 16 << 20
)

func hdMachHasBinaryPreview(kind string) bool {
	switch kind {
	case artKindVideo, artKindAudio, artKindPDF, artKindDocx, artKindExcel, artKindZip:
		return true
	}
	return false
}

func hdMachFileURL(c *api.Client, machine, p string) string {
	if c == nil || c.Base == "" || machine == "" || p == "" {
		return ""
	}
	q := url.Values{"machine": {machine}, "path": {p}}
	return c.Base + "/api/herdr/machine/read?" + q.Encode()
}

type hdMachDir struct {
	entries []api.HerdrMachineEntry
	loading bool
	err     string
}

type hdMachView struct {
	path    string
	seq     int
	loading bool
	kind    int    // outView*: markdown, text, image
	artKind string // artKind*: video, audio, pdf, docx, excel, zip (streamed via apBinaryPreview)
	text    string
	img     ui.ImageSource
	imgPlay *ui.VideoPlayer
	msg     string // shown in place of the file: too large, not text, an error
}

// hdMachSt is the dock bound to a pane on another machine.
type hdMachSt struct {
	owner   string // the dock owner "hd:<host>:<pane>"
	machine string
	root    string
	cl      *api.Client // the pane's host's; nil for this computer's (a.client)
	dirs    map[string]*hdMachDir
	open    map[string]bool
	view    hdMachView
	tree    ui.ScrollState
	doc     ui.ScrollState
	md      outPanelSt
}

// hdMachBind binds the dock to sel's folder on its machine.
func (a *App) hdMachBind(s *artState, owner string, sel *hdcSel, cl *api.Client) {
	if m := s.hdMach; m != nil && m.owner == owner && m.machine == sel.Machine && m.root == sel.Pane.Cwd {
		return
	}
	s.hdMach = &hdMachSt{owner: owner, machine: sel.Machine, root: sel.Pane.Cwd, cl: cl,
		dirs: map[string]*hdMachDir{}, open: map[string]bool{}}
	a.hdMachLoad(s.hdMach, s.hdMach.root)
}

func (a *App) hdMachClient(m *hdMachSt) *api.Client {
	if m.cl != nil {
		return m.cl
	}
	return a.client
}

// hdMachLoad lists dir on the machine.
func (a *App) hdMachLoad(m *hdMachSt, dir string) {
	c := a.hdMachClient(m)
	d := m.dirs[dir]
	if d == nil {
		d = &hdMachDir{}
		m.dirs[dir] = d
	}
	if c == nil || d.loading {
		return
	}
	d.loading, d.err = true, ""
	machine := m.machine
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		list, err := c.HerdrMachineList(ctx, machine, dir)
		a.update(func() {
			d.loading = false
			if err != nil {
				d.err = hdMachErr(err)
				return
			}
			d.entries = list
		})
	}()
}

// hdMachOpen reads the file p and shows it.
func (a *App) hdMachOpen(m *hdMachSt, p string) {
	c := a.hdMachClient(m)
	if c == nil {
		return
	}
	v := &m.view
	v.seq++
	seq, machine := v.seq, m.machine
	m.doc = ui.ScrollState{}
	artKind := artPreviewKind(p)
	if hdMachHasBinaryPreview(artKind) {
		// Video, audio, PDF, DOCX stream via apServer (/api/herdr/machine/read
		// with Range/206) without buffering the whole file in memory; Excel and
		// ZIP load via apBinaryPreview up to 256 MiB.
		*v = hdMachView{path: p, seq: seq, artKind: artKind}
		return
	}
	if artKind == artKindUnsupported || artKind == artKindPptx {
		*v = hdMachView{path: p, seq: seq, msg: i18n.T("artifactsUi.previewUnavailable", "Preview not available")}
		return
	}
	*v = hdMachView{path: p, seq: seq, loading: true}
	limit := int64(hdMachTextMax)
	limitLabel := "16 MB+"
	if artKind == artKindImage {
		limit = hdMachImageMax
		limitLabel = "64 MB+"
	}
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 90*time.Second)
		defer cancel()
		b, err := c.HerdrMachineRead(ctx, machine, p, limit+1)
		var img ui.ImageSource
		var play *ui.VideoPlayer
		kind := outViewKind(p)
		if err == nil && kind == outViewImage {
			img, err = ui.DecodeImage(b)
			if err == nil {
				releaseBitmapPixels(img)
				play = gifPlayer(b)
			}
		}
		a.update(func() {
			if v.seq != seq {
				return
			}
			v.loading = false
			var he *api.Error
			switch {
			case errors.As(err, &he) && he.Status == 413:
				v.msg = i18n.T("artifactsUi.fileTooLargePreview", "File too large to preview ({{size}})", "size", "512 MB+")
			case err == nil && int64(len(b)) > limit:
				v.msg = i18n.T("artifactsUi.fileTooLargePreview", "File too large to preview ({{size}})", "size", limitLabel)
			case err != nil:
				v.msg = hdMachErr(err)
			case kind == outViewImage:
				v.kind, v.img, v.imgPlay = kind, img, play
			case !utf8.Valid(b):
				v.msg = i18n.T("artifactsUi.previewUnavailable", "Preview not available")
			case kind == outViewMarkdown:
				v.kind, v.text = kind, string(b)
			default:
				v.kind, v.text = outViewText, string(b)
			}
		})
	}()
}

func hdMachErr(err error) string {
	var he *api.Error
	if errors.As(err, &he) && he.Status == 404 {
		return i18n.T("artifactsUi.hdMachineGone", "It's not there on that machine anymore.")
	}
	if artIsDirErr(err) {
		return i18n.T("artifactsUi.folderCannotPreview", "Folders can't be previewed here")
	}
	return err.Error()
}

// hdMachRow is one row of the tree.
type hdMachRow struct {
	path  string
	name  string
	dir   bool
	level int
}

// hdMachFiles is the dock's body for a pane on another machine: its
// folder's tree beside the file picked, on the Files tab; the other tabs
// need this computer's workspace and say so.
func (a *App) hdMachFiles(c *ui.Context, p *theme.Palette, s *artState) {
	m := s.hdMach
	if s.tab != artTabFiles {
		a.artHdUnavailable(c, p, i18n.T("artifactsUi.hdMachineFilesOnly", "For a chat on {{machine}}, only its files can be shown here.", "machine", m.machine))
		return
	}
	if s.files.pending != "" {
		raw := s.files.pending
		s.files.pending = ""
		a.hdMachOpen(m, raw)
	}
	ui.Row(c.Key("hdm-files")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		w := s.explorerW
		if w < artExplorerMin {
			w = artExplorerMin
		}
		ui.Column(c.Key("hdm-explorer")).Width(w).Shrink(0).MinHeight(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Children(func() {
			a.hdMachExplorer(c, p, m)
		})
		ui.Column(c.Key("hdm-preview")).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Clip().Children(func() {
			a.hdMachPreview(c, p, m)
		})
	})
}

func (a *App) hdMachExplorer(c *ui.Context, p *theme.Palette, m *hdMachSt) {
	ui.Row(c.Key("hdm-head")).Height(26).Shrink(0).FillWidth().Padding(0, 6.5).Gap(3.25).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Text(c, m.machine+" · "+path.Base(m.root)).Grow(1).Shrink(1).MinWidth(0).FontSize(textXs).FontWeight(500).
			LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Unselectable()
		r := artFIBtn{size: 19.5, radius: radiusMd, icon: 9.75, fg: p.Foreground}
		r.spin = m.dirs[m.root] != nil && m.dirs[m.root].loading
		if r.build(c.Key("hdm-refresh"), p, artFIRefreshCw, i18n.T("common.refresh", "Refresh")).Clicked() {
			for dir := range m.dirs {
				if dir == m.root || m.open[dir] {
					a.hdMachLoad(m, dir)
				}
			}
		}
	})
	var rows []hdMachRow
	var walk func(dir string, lvl int)
	walk = func(dir string, lvl int) {
		d := m.dirs[dir]
		if d == nil {
			return
		}
		for _, e := range d.entries {
			full := path.Join(dir, e.Name)
			rows = append(rows, hdMachRow{full, e.Name, e.Dir, lvl})
			if e.Dir && m.open[full] {
				walk(full, lvl+1)
			}
		}
	}
	walk(m.root, 0)
	top := m.dirs[m.root]
	ui.Scroll(c.Key("hdm-tree")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&m.tree).Children(func() {
		ui.Column(c).FillWidth().Padding(3.25, 0).Children(func() {
			switch {
			case top == nil || (top.loading && len(top.entries) == 0):
				ui.Box(c.Key("wait")).FillWidth().Padding(26, 13).Justify(ui.Center).AlignItems(ui.Center).Children(func() { outViewSpin(c, p) })
			case top.err != "":
				ui.Text(c, top.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Padding(26, 13).TextAlign(ui.Center).FillWidth()
			}
			for _, r := range rows {
				a.hdMachTreeRow(c, p, m, r)
			}
		})
	})
}

func (a *App) hdMachTreeRow(c *ui.Context, p *theme.Palette, m *hdMachSt, r hdMachRow) {
	open := r.dir && m.open[r.path]
	selected := !r.dir && m.view.path == r.path
	row := ui.Row(c.Key("row:" + r.path)).FillWidth().Height(artTreeRowH).PaddingStart(float32(r.level)*12 + 8).PaddingEnd(6.5).
		Gap(3.25).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(r.name)
	fg := p.Foreground
	switch hovered := row.Hovered(); {
	case selected && hovered:
		row.Background(p.Primary.Alpha(0.2))
		fg = p.Primary
	case selected:
		row.Background(p.Primary.Alpha(0.15))
		fg = p.Primary
	case hovered:
		row.Background(p.Muted.Alpha(0.6))
	}
	if row.Clicked() {
		switch {
		case r.dir && open:
			delete(m.open, r.path)
		case r.dir:
			m.open[r.path] = true
			if d := m.dirs[r.path]; d == nil || d.err != "" {
				a.hdMachLoad(m, r.path)
			}
		default:
			a.hdMachOpen(m, r.path)
		}
	}
	d := m.dirs[r.path]
	row.Children(func() {
		if r.dir {
			ui.Box(c).Size(13, 13).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ic := artFIChevronRight
				if open {
					ic = artFIChevronDown
				}
				ui.Icon(c, ic).Size(9.75, 9.75).TextColor(p.MutedForeground)
			})
			ic := artFIFolder
			if open {
				ic = artFIFolderOpen
			}
			ui.Icon(c, ic).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		} else {
			ui.Box(c).Size(13, 13).Shrink(0)
			ui.Icon(c, artFileIcon(r.name)).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		}
		ui.Text(c, r.name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(fg).
			MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Unselectable()
		if open && d != nil && d.loading {
			outViewSpin(c, p)
		}
	})
	if open && d != nil && d.err != "" {
		ui.Text(c.Key("err:"+r.path), d.err).FillWidth().PaddingStart(float32(r.level+1)*12 + 8 + 16.25).PaddingEnd(6.5).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start)
	}
}

func (a *App) hdMachPreview(c *ui.Context, p *theme.Palette, m *hdMachSt) {
	v := &m.view
	if v.path == "" {
		outEmpty(c, p, i18n.T("artifactsUi.selectFileToPreview", "Select a file to preview"))
		return
	}
	ui.Row(c.Key("hdm-bar")).FillWidth().Height(26).Shrink(0).Padding(0, 9.75).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		rel := strings.TrimPrefix(strings.TrimPrefix(v.path, m.root), "/")
		ui.Text(c, rel).Grow(1).Shrink(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
	})
	switch {
	case v.artKind != "":
		cl := a.hdMachClient(m)
		ws := "hdm:" + m.owner + ":" + m.machine
		a.apBinaryPreview(c, p, cl, ws, ws+"\x00"+v.path, v.path, v.artKind, v.seq, hdMachFileURL(cl, m.machine, v.path))
	case v.loading:
		ui.Box(c.Key("wait")).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Children(func() { outViewSpin(c, p) })
	case v.msg != "":
		outEmpty(c, p, v.msg)
	case v.kind == outViewImage:
		ui.Box(c.Key("pic")).Grow(1).FillWidth().MinHeight(0).Padding(9.75).Clip().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			if v.imgPlay != nil {
				ui.Video(c.Key(v.path), v.imgPlay).FillWidth().FillHeight().Fit(ui.Contain)
				return
			}
			ui.Image(c.Key(v.path), v.img).FillWidth().FillHeight().Fit(ui.Contain)
		})
	default:
		ui.Scroll(c.Key("doc:" + v.path)).Grow(1).FillWidth().MinHeight(0).TrackScroll(&m.doc).Children(func() {
			ui.Column(c).FillWidth().Padding(11.375, 13).Children(func() {
				if v.kind == outViewMarkdown {
					markdown.View(c, v.text, a.outMdOptions(p, &m.md))
					return
				}
				ui.Text(c, v.text).Selectable().Font(theme.FontMono).FontSize(11).LineHeight(1.5).TextColor(p.Foreground).TextAlign(ui.Start)
			})
		})
	}
}

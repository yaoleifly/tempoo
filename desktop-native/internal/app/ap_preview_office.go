package app

// The native previews: ExcelPreview (a sheet as a table), ZipPreview (the
// archive's tree, and a file in it) and PptxPreview (the server-rendered
// slides, or their text when the server cannot render them).

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// --- XLSX

type apSheet struct {
	name string
	rows [][]string
	cols int
	// column widths, measured once
	widths []float32
	numW   float32
	scroll ui.ScrollState
	az     *azXlGeom // auto table layout, wrapped rows (az_xlsx.go)
	colW   ux24ColW  // widths dragged by hand (ux24_xlcols.go)
}

type apXlsx struct {
	sheets []*apSheet
	active int
}

func apZipFile(zr *zip.Reader, name string) ([]byte, error) {
	name = strings.TrimPrefix(name, "/")
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, 256<<20))
		}
	}
	return nil, fmt.Errorf("%s not found", name)
}

// apXMLText is the text of every <t> under the current element.
func apXMLText(d *xml.Decoder, end string) string {
	var b strings.Builder
	inT := false
	for {
		tok, err := d.Token()
		if err != nil {
			return b.String()
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inT = true
			} else if t.Name.Local == "rPh" {
				_ = d.Skip() // phonetic runs are not shown
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == end {
				return b.String()
			}
		case xml.CharData:
			if inT {
				b.Write(t)
			}
		}
	}
}

// apCellRef is "BC12" → column 54, row 11 (zero-based).
func apCellRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	r, err := strconv.Atoi(ref[i:])
	if err != nil || r < 1 {
		return 0, 0, false
	}
	return col - 1, r - 1, true
}

// apParseXlsx reads what XLSX.read + sheet_to_json({header: 1, defval:
// null}) give ExcelPreview: every sheet's rows over its used range.
func apParseXlsx(b []byte) (*apXlsx, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("unsupported file format")
	}
	wb, err := apZipFile(zr, "xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	rels := map[string]string{}
	if rb, err := apZipFile(zr, "xl/_rels/workbook.xml.rels"); err == nil {
		var r struct {
			Rel []struct {
				ID     string `xml:"Id,attr"`
				Target string `xml:"Target,attr"`
			} `xml:"Relationship"`
		}
		_ = xml.Unmarshal(rb, &r)
		for _, x := range r.Rel {
			t := x.Target
			if strings.HasPrefix(t, "/") {
				t = strings.TrimPrefix(t, "/")
			} else {
				t = path.Join("xl", t)
			}
			rels[x.ID] = t
		}
	}
	var shared []string
	if sb, err := apZipFile(zr, "xl/sharedStrings.xml"); err == nil {
		d := xml.NewDecoder(bytes.NewReader(sb))
		for {
			tok, err := d.Token()
			if err != nil {
				break
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "si" {
				shared = append(shared, apXMLText(d, "si"))
			}
		}
	}
	var w struct {
		Sheets []struct {
			Name string     `xml:"name,attr"`
			Attr []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(wb, &w); err != nil {
		return nil, err
	}
	out := &apXlsx{}
	for i, sh := range w.Sheets {
		target := ""
		for _, at := range sh.Attr {
			if at.Name.Local == "id" {
				target = rels[at.Value]
			}
		}
		if target == "" {
			target = "xl/worksheets/sheet" + strconv.Itoa(i+1) + ".xml"
		}
		s := &apSheet{name: sh.Name}
		if sb, err := apZipFile(zr, target); err == nil {
			s.rows, s.cols = apParseSheet(sb, shared)
		}
		out.sheets = append(out.sheets, s)
	}
	return out, nil
}

func apParseSheet(b []byte, shared []string) ([][]string, int) {
	type cell struct {
		r, c int
		v    string
	}
	var cells []cell
	minR, minC, maxR, maxC := math.MaxInt, math.MaxInt, -1, -1
	dimSet := false
	d := xml.NewDecoder(bytes.NewReader(b))
	rowIdx, colIdx := -1, -1
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "dimension":
			for _, at := range se.Attr {
				if at.Name.Local != "ref" {
					continue
				}
				a, z, _ := strings.Cut(at.Value, ":")
				if z == "" {
					z = a
				}
				c0, r0, ok0 := apCellRef(a)
				c1, r1, ok1 := apCellRef(z)
				if ok0 && ok1 {
					minR, minC, maxR, maxC, dimSet = r0, c0, r1, c1, true
				}
			}
		case "row":
			rowIdx++
			colIdx = -1
			for _, at := range se.Attr {
				if at.Name.Local == "r" {
					if n, err := strconv.Atoi(at.Value); err == nil {
						rowIdx = n - 1
					}
				}
			}
		case "c":
			colIdx++
			typ, ref := "", ""
			for _, at := range se.Attr {
				switch at.Name.Local {
				case "t":
					typ = at.Value
				case "r":
					ref = at.Value
				}
			}
			c, r := colIdx, rowIdx
			if cc, rr, ok := apCellRef(ref); ok {
				c, r = cc, rr
				colIdx = cc
			}
			var v, is string
			hasV := false
			for {
				t, err := d.Token()
				if err != nil {
					break
				}
				if e, ok := t.(xml.EndElement); ok && e.Name.Local == "c" {
					break
				}
				if s, ok := t.(xml.StartElement); ok {
					switch s.Name.Local {
					case "v":
						var x string
						_ = d.DecodeElement(&x, &s)
						v, hasV = x, true
					case "is":
						is, hasV = apXMLText(d, "is"), true
					default:
						_ = d.Skip()
					}
				}
			}
			if !hasV {
				continue
			}
			switch typ {
			case "s":
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 && n < len(shared) {
					v = shared[n]
				}
			case "inlineStr":
				v = is
			case "b":
				if strings.TrimSpace(v) == "1" {
					v = "true"
				} else {
					v = "false"
				}
			case "str", "e":
			default:
				if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					v = strconv.FormatFloat(f, 'f', -1, 64)
				}
			}
			cells = append(cells, cell{r, c, v})
			if !dimSet {
				minR, minC, maxR, maxC = min(minR, r), min(minC, c), max(maxR, r), max(maxC, c)
			}
		}
	}
	if len(cells) == 0 || maxR < minR || maxC < minC {
		return nil, 0
	}
	if dimSet {
		// A dimension narrower than its cells is a stale one: widen it.
		for _, c := range cells {
			minR, minC, maxR, maxC = min(minR, c.r), min(minC, c.c), max(maxR, c.r), max(maxC, c.c)
		}
	}
	nr, nc := maxR-minR+1, maxC-minC+1
	if nr > 200000 || nc > 2000 {
		nr, nc = min(nr, 200000), min(nc, 2000)
	}
	rows := make([][]string, nr)
	flat := make([]string, nr*nc)
	for i := range rows {
		rows[i] = flat[i*nc : (i+1)*nc : (i+1)*nc]
	}
	for _, c := range cells {
		r, k := c.r-minR, c.c-minC
		if r < nr && k < nc {
			rows[r][k] = c.v
		}
	}
	return rows, nc
}

const (
	apXlCellPadX = 6.5
	apXlRowH     = 3.25*2 + 16.25 + 2 // a 23.75 pitch: each row shares one border
	apXlMaxColW  = 320
)

// measure sizes the columns to their widest cell in the first rows.
func (s *apSheet) measure() {
	if s.widths != nil {
		return
	}
	f := ui.Font{Size: textSm, LineHeight: lhSm}
	fb := ui.Font{Size: textSm, LineHeight: lhSm, Weight: 500}
	s.widths = make([]float32, s.cols)
	for i := range s.widths {
		s.widths[i] = 2*apXlCellPadX + 1
	}
	for r := 0; r < min(len(s.rows), 200); r++ {
		ff := f
		if r == 0 {
			ff = fb
		}
		for k, v := range s.rows[r] {
			if v == "" {
				continue
			}
			tw, _ := ui.ShapeText(v, ff, 0).Size()
			w := tw + 2*apXlCellPadX + 1
			s.widths[k] = min(max(s.widths[k], w), apXlMaxColW)
		}
	}
	nw, _ := ui.ShapeText(strconv.Itoa(len(s.rows)), f, 0).Size()
	nw += 2*apXlCellPadX + 1
	s.numW = max(40, nw)
}

func (a *App) apXlsxView(c *ui.Context, p *theme.Palette, pv *apPrev) {
	if pv.loading {
		apCenterSpin(c, p, 26)
		return
	}
	if pv.err != "" || pv.xl == nil {
		apCenterErr(c, p, w1ErrMsg(i18n.T("artifactsUi.failedLoadSpreadsheet", "Failed to load spreadsheet"), pv.err)) // w1_pptx.go
		return
	}
	xl := pv.xl
	border, headBg := ui.Hex("#e0e0e0"), ui.Hex("#f5f5f5")
	if p.Dark {
		border, headBg = ui.Hex("#404040"), ui.Hex("#2a2a2a")
	}
	if len(xl.sheets) > 1 {
		// flex items-center gap-1 p-2 border-b border-border/50 overflow-x-auto
		ui.ScrollHorizontal(c.Key("ap-xl-tabs")).Shrink(0).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
			ui.Row(c.Key("row")).Padding(6.5).Gap(3.25).AlignItems(ui.Center).Children(func() {
				for i, sh := range xl.sheets {
					on := i == xl.active
					b := ui.ButtonBase(c.Key(i)).Padding(3.25, 9.75).Radius(radiusMd).Shrink(0).Label(sh.name)
					bg, fg := p.Muted, p.MutedForeground
					if on {
						bg, fg = p.Primary, p.PrimaryForeground
					} else if b.Hovered() {
						bg = p.Muted.Alpha(0.8)
					}
					b.Background(fadeColor(b, "bg", bg, hoverDuration))
					b.Children(func() {
						ui.Text(c, sh.name).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
					})
					if b.Clicked() {
						xl.active = i
					}
				}
			})
		})
	}
	if xl.active >= len(xl.sheets) {
		xl.active = 0
	}
	if len(xl.sheets) == 0 {
		apXlEmpty(c, p)
		return
	}
	sh := xl.sheets[xl.active]
	if len(sh.rows) == 0 {
		apXlEmpty(c, p)
		return
	}
	g := azXlSheetGeom(sh)
	n := len(sh.rows)
	sc := ui.ScrollBoth(c.Key("ap-xl:" + strconv.Itoa(xl.active))).Grow(1).FillWidth().MinHeight(0).TrackScroll(&sh.scroll)
	vp := sc.Bounds()
	viewH := vp.H
	if viewH <= 0 {
		viewH = 900
	}
	// w-full auto layout: columns grow into the panel or shrink and wrap.
	g.layout(sh, vp.W-26)
	if g.fa3XlReach(sh, sh.scroll.Y, viewH) { // fa3_xlsx.go: rows past the first 2000 wrap too
		c.Invalidate()
	}
	numW, xs := g.numColW(), g.xs
	tableW := xs[len(xs)-1] + 1
	tableH := g.tableH(n)
	y := min(sh.scroll.Y, max(sh.scroll.MaxY, tableH))
	first := max(0, g.rowAt(y-13)-4)
	last := min(n, g.rowAt(y+viewH)+5)
	// The first visible column, so a wide sheet builds only what shows.
	firstCol, lastCol := 0, len(xs)-1
	for firstCol < len(xs)-1 && xs[firstCol+1]+13 < sh.scroll.X {
		firstCol++
	}
	for lastCol > firstCol && xs[lastCol-1]+13 > sh.scroll.X+max(vp.W, 600) {
		lastCol--
	}
	sc.Children(func() {
		ui.Box(c.Key("pad")).Padding(13).Children(func() {
			ui.Box(c.Key("table")).Width(tableW).Height(tableH).Children(func() {
				for r := first; r < last; r++ {
					top, rh := g.top(r), g.height(r)
					// vertical-align: middle
					mid := func(th float32) float32 { return (rh - 2 - th) / 2 }
					ui.Text(c.Key(-(r+1)), strconv.Itoa(r+1)).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground.Alpha(0.6)).
						TextAlign(ui.End).Absolute().Top(top).Left(0).Width(numW+1).Height(rh).Padding(mid(16.25), apXlCellPadX).
						Background(headBg).BorderWidth(1).BorderColor(border).Unselectable()
					row := sh.rows[r]
					for k := firstCol; k < lastCol; k++ {
						cell := ui.Text(c.Key(r*4096+k), row[k]).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
							Absolute().Top(top).Left(xs[k]).Width(xs[k+1]-xs[k]+1).Height(rh).Padding(mid(g.cellTextH(r, k)), apXlCellPadX).
							BorderWidth(1).BorderColor(border).Selectable()
						if r >= g.mrows {
							cell.SingleLine()
						}
						if r == 0 {
							cell.FontWeight(500).Background(headBg)
						}
					}
				}
				if first == 0 {
					a.ux24ColHandles(c, p, sh, xs, firstCol, lastCol, g.height(0), tableH) // ux24_xlcols.go
				}
			})
		})
	})
}

func apXlEmpty(c *ui.Context, p *theme.Palette) {
	ui.Column(c.Key("ap-xl-empty")).Grow(1).FillWidth().Padding(13).Children(func() {
		ui.Text(c, i18n.T("artifactsUi.sheetEmpty", "This sheet is empty")).FontSize(13).LineHeight(1.5).
			TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth().Padding(26, 0)
	})
}

// --- ZIP

type apZipNode struct {
	name, full string
	dir        bool
	size       int64
	kids       []*apZipNode
	byName     map[string]*apZipNode
	open       bool
	sorted     bool
}

type apZip struct {
	r       *zip.Reader
	root    *apZipNode
	files   int
	folders int
	total   int64
	scroll  ui.ScrollState

	sel     string
	selErr  string
	selImg  ui.ImageSource
	selImgW float32
	selImgH float32
	selArt  *apArtifact
}

func apParseZip(b []byte) (*apZip, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	z := &apZip{r: zr, root: &apZipNode{dir: true, byName: map[string]*apZipNode{}}}
	for _, f := range zr.File {
		dir := strings.HasSuffix(f.Name, "/")
		if dir {
			z.folders++
		} else {
			z.files++
			z.total += int64(f.UncompressedSize64)
		}
		parts := strings.FieldsFunc(f.Name, func(r rune) bool { return r == '/' })
		cur := z.root
		for i, part := range parts {
			last := i == len(parts)-1
			nd := cur.byName[part]
			if nd == nil {
				nd = &apZipNode{name: part, full: strings.Join(parts[:i+1], "/"), dir: !last || dir, byName: map[string]*apZipNode{}}
				if last {
					nd.size = int64(f.UncompressedSize64)
				}
				nd.open = i < 1
				cur.byName[part] = nd
				cur.kids = append(cur.kids, nd)
			}
			cur = nd
		}
	}
	return z, nil
}

func (n *apZipNode) children() []*apZipNode {
	if !n.sorted {
		sort.SliceStable(n.kids, func(i, j int) bool {
			if n.kids[i].dir != n.kids[j].dir {
				return n.kids[i].dir
			}
			return strings.ToLower(n.kids[i].name) < strings.ToLower(n.kids[j].name)
		})
		n.sorted = true
	}
	return n.kids
}

// apZipSize is ZipPreview's formatSize.
func apZipSize(n int64) string {
	switch {
	case n == 0:
		return "—"
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

var apZipImageExt = map[string]bool{"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "svg": true, "ico": true, "bmp": true, "avif": true}

// apZipOpen extracts one entry for the file view.
func (z *apZip) open(name string) {
	z.sel, z.selErr, z.selImg, z.selArt = name, "", nil, nil
	var f *zip.File
	for _, x := range z.r.File {
		if x.Name == name {
			f = x
			break
		}
	}
	if f == nil {
		z.selErr = "File not found in archive"
		return
	}
	ext := artExt(name)
	read := func() ([]byte, error) {
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, 64<<20))
	}
	if apZipImageExt[ext] {
		b, err := read()
		if err == nil {
			z.selImg, err = ui.DecodeImage(b)
			if err == nil {
				releaseBitmapPixels(z.selImg)
			}
		}
		if err != nil {
			z.selErr = err.Error()
			return
		}
		z.selImgW, z.selImgH = ui.ImageSize(z.selImg)
		return
	}
	if artPreviewKind(name) != artKindText {
		z.selErr = i18n.T("artifactsUi.binaryFileInArchive", "Binary file ({{type}}) — preview not supported inside archives", "type", strings.ToUpper(ext))
		return
	}
	if f.UncompressedSize64 > 5<<20 {
		z.selErr = i18n.T("artifactsUi.fileTooLargePreview", "File too large to preview ({{size}})", "size", apZipSize(int64(f.UncompressedSize64)))
		return
	}
	b, err := read()
	if err != nil {
		z.selErr = err.Error()
		return
	}
	text := string(b)
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "�")
	}
	lang := ""
	if l := editor.LanguageFor(name); l != nil {
		lang = l.Name
	}
	// shiki drops the final newline's empty line.
	z.selArt = &apArtifact{id: "zip|" + name, typ: "code", lang: lang, content: strings.TrimSuffix(text, "\n"), plain: true}
}

func (a *App) apZipView(c *ui.Context, p *theme.Palette, ps *apState, pv *apPrev) {
	if pv.loading {
		apCenterSpin(c, p, 26)
		return
	}
	if pv.err != "" || pv.zip == nil {
		apCenterErr(c, p, w1ErrMsg(i18n.T("artifactsUi.failedLoadArchive", "Failed to load archive"), pv.err)) // w1_pptx.go
		return
	}
	z := pv.zip
	if z.sel != "" {
		a.apZipFileView(c, p, ps, z)
		return
	}
	muted := p.MutedForeground
	// flex items-center gap-3 px-4 py-2 border-b border-border/50 text-xs text-muted-foreground
	ui.Row(c.Key("ap-zip-sum")).Shrink(0).FillWidth().Padding(6.5, 13).Gap(9.75).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		item := func(k string, icon *ui.SVG, label string) {
			ui.Row(c.Key(k)).Gap(4.875).AlignItems(ui.Center).Children(func() {
				if icon != nil {
					ui.Icon(c, icon).Size(11.375, 11.375).TextColor(muted)
				}
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(muted).NoWrap()
			})
		}
		item("f", apIFileArchive, i18n.T("artifactsUi.filesCount", "{{n}} files", "n", z.files))
		if z.folders > 0 {
			item("d", apIFolder, i18n.T("artifactsUi.foldersCount", "{{n}} folders", "n", z.folders))
		}
		item("s", nil, i18n.T("artifactsUi.totalSize", "Total: {{size}}", "size", apZipSize(z.total)))
	})
	ui.Scroll(c.Key("ap-zip-tree")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&z.scroll).Children(func() {
		ui.Column(c.Key("py")).FillWidth().Padding(6.5, 0).Children(func() {
			var walk func(n *apZipNode, depth int)
			walk = func(n *apZipNode, depth int) {
				for _, k := range n.children() {
					a.apZipRow(c.Key(k.full), p, z, k, depth)
					if k.dir && k.open {
						walk(k, depth+1)
					}
				}
			}
			walk(z.root, 0)
		})
	})
}

func (a *App) apZipRow(c *ui.Context, p *theme.Palette, z *apZip, n *apZipNode, depth int) {
	b := ui.ButtonBase(c).FillWidth().Padding(1.625, 6.5).PaddingStart(float32(depth)*20 + 8).Gap(4.875).AlignItems(ui.Center).
		Radius(radiusSm).Label(n.name)
	bg := ui.Color{}
	if b.Hovered() {
		bg = p.Muted.Alpha(0.5)
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	b.Children(func() {
		if n.dir {
			ch := apIChevronRight
			if n.open {
				ch = apIChevronDown
			}
			ui.Icon(c, ch).Size(11.375, 11.375).TextColor(p.MutedForeground)
			ui.Icon(c, apIFolder).Size(11.375, 11.375).TextColor(ui.Hex("#728aaf"))
		} else {
			ui.Icon(c, apIFile).Size(11.375, 11.375).TextColor(p.MutedForeground)
		}
		ui.Text(c, n.name).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
			Grow(1).MinWidth(0).SingleLine().TextAlign(ui.Start)
		meta := apZipSize(n.size)
		if n.dir {
			meta = i18n.T("artifactsUi.itemsCount", "{{n}} items", "n", len(n.kids))
		}
		ui.Text(c, meta).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0).NoWrap()
	})
	if b.Clicked() {
		if n.dir {
			n.open = !n.open
		} else {
			z.open(n.full)
		}
	}
}

func (a *App) apZipFileView(c *ui.Context, p *theme.Palette, ps *apState, z *apZip) {
	// flex items-center gap-2 px-3 py-1.5 border-b border-border/50 text-xs
	ui.Row(c.Key("ap-zip-fh")).Shrink(0).FillWidth().Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		b := ui.ButtonBase(c.Key("back")).Gap(3.25).AlignItems(ui.Center).Label(i18n.T("common.back", "Back")).Shrink(0)
		fg := p.MutedForeground
		if b.Hovered() {
			fg = p.Foreground
		}
		fg = fadeColor(b, "fg", fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, apIArrowLeft).Size(11.375, 11.375).TextColor(fg)
			ui.Text(c, i18n.T("common.back", "Back")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
		if b.Clicked() {
			if z.selArt != nil {
				delete(ps.code, z.selArt.id)
			}
			z.sel, z.selErr, z.selImg, z.selArt = "", "", nil, nil
		}
		ui.Text(c, "/").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.5))
		ui.Text(c, z.sel).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			Grow(1).MinWidth(0).SingleLine()
	})
	ui.Column(c.Key("ap-zip-fb")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		switch {
		case z.selErr != "":
			ui.Column(c.Key("err")).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(6.5).Padding(13).Children(func() {
				ui.Icon(c, apIFileQuestion).Size(32.5, 32.5).TextColor(p.MutedForeground).Opacity(0.5)
				ui.Text(c, z.selErr).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
			})
		case z.selImg != nil:
			ui.Column(c.Key("img")).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Center).Justify(ui.Center).Padding(13).Children(func() {
				ui.Image(c, z.selImg).MaxWidth(z.selImgW).MaxHeight(z.selImgH).AspectRatio(z.selImgW / max(1, z.selImgH)).
					Fit(ui.Contain).Shrink(1).MinWidth(0).MinHeight(0)
			})
		case z.selArt != nil:
			a.apCodeRenderer(c.Key("code"), p, ps, z.selArt)
		}
	})
}

// --- PPTX

type apSlideText struct {
	title bool
	paras []apSlidePara
}

type apSlidePara struct {
	text   string
	bullet bool
	level  int
	bold   bool
	size   float32 // pt; 0 is the default
	align  string
}

type apPpt struct {
	slides  []ui.ImageSource // the rendered pages (nil while loading)
	texts   [][]apSlideText  // the fallback's text
	w1      []w1PptSlide     // w1_pptx.go: the fallback's runs and pictures
	n       int
	cur     int
	zoom    float32
	thumbs  ui.ScrollState
	partial bool
}

// apPptLoad asks the server to render the slides (presentations/preview),
// then fetches the pages; it parses the slides' text when the server
// cannot render them (422).
func (a *App) apPptLoad(ctx context.Context, cl *api.Client, ws string, pv *apPrev, seq int) {
	done := func(fn func(pp *apPpt)) {
		a.update(func() {
			if pv.seq != seq {
				return
			}
			if pv.ppt == nil {
				pv.ppt = &apPpt{zoom: 1}
			}
			fn(pv.ppt)
		})
	}
	fail := func(err error) {
		a.update(func() {
			if pv.seq == seq {
				// The server's message, as workspaceApiClient throws it.
				msg := err.Error()
				var ae *api.Error
				if errors.As(err, &ae) && ae.Message != "" {
					msg = ae.Message
				}
				pv.loading, pv.err = false, msg
			}
		})
	}
	res, err := cl.ApPresentationPreview(ctx, ws, pv.path, c1ArtIsAbs(pv.path))
	var ae *api.Error
	if err != nil && errors.As(err, &ae) && ae.Status == 422 {
		slides, texts, err := a.w1PptFallback(ctx, cl, c1ArtBinaryURL(cl, ws, pv.path)) // w1_pptx.go: bounded
		if err != nil {
			fail(err)
			return
		}
		done(func(pp *apPpt) {
			pv.loading = false
			pp.texts, pp.n, pp.w1 = texts, len(texts), slides
		})
		return
	}
	if err != nil {
		fail(err)
		return
	}
	n := len(res.ImagePaths)
	done(func(pp *apPpt) {
		pp.n, pp.slides, pp.partial = n, make([]ui.ImageSource, n), true
		pv.loading = n == 0
		if n == 0 {
			pv.err = "the presentation has no slides"
		}
	})
	for i, ip := range res.ImagePaths {
		b, err := cl.ArtFetchBytes(ctx, cl.ArtExternalBinaryURL(ip), 64<<20)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		img, err := ui.DecodeImage(b)
		if err != nil {
			continue
		}
		releaseBitmapPixels(img)
		done(func(pp *apPpt) {
			if i < len(pp.slides) {
				pp.slides[i] = img
			}
		})
	}
	done(func(pp *apPpt) { pp.partial = false })
}

// apParsePptText is parsePptx's text: each slide's shapes and paragraphs.
func apParsePptText(b []byte) ([][]apSlideText, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("unsupported file format")
	}
	type sl struct {
		n int
		f *zip.File
	}
	var files []sl
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "ppt/slides/slide") || !strings.HasSuffix(f.Name, ".xml") || strings.Contains(f.Name[len("ppt/slides/"):], "/") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f.Name, "ppt/slides/slide"), ".xml"))
		if err != nil {
			continue
		}
		files = append(files, sl{n, f})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].n < files[j].n })
	out := make([][]apSlideText, 0, len(files))
	for _, s := range files {
		rc, err := s.f.Open()
		if err != nil {
			out = append(out, nil)
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 32<<20))
		rc.Close()
		out = append(out, apParseSlideXML(data))
	}
	return out, nil
}

func apParseSlideXML(b []byte) []apSlideText {
	var shapes []apSlideText
	d := xml.NewDecoder(bytes.NewReader(b))
	var cur *apSlideText
	var para *apSlidePara
	var hasRun, inT, buNone, buChar bool
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sp":
				shapes = append(shapes, apSlideText{})
				cur = &shapes[len(shapes)-1]
			case "ph":
				if cur != nil {
					for _, at := range t.Attr {
						if at.Name.Local == "type" && (at.Value == "title" || at.Value == "ctrTitle") {
							cur.title = true
						}
					}
				}
			case "p":
				if t.Name.Space != "" && !strings.Contains(t.Name.Space, "drawingml") {
					break
				}
				para = &apSlidePara{}
				hasRun, buNone, buChar = false, false, false
			case "pPr":
				if para != nil {
					for _, at := range t.Attr {
						switch at.Name.Local {
						case "algn":
							para.align = at.Value
						case "lvl":
							para.level, _ = strconv.Atoi(at.Value)
						}
					}
				}
			case "buChar", "buAutoNum":
				buChar = true
			case "buNone":
				buNone = true
			case "rPr":
				if para != nil && !hasRun {
					for _, at := range t.Attr {
						switch at.Name.Local {
						case "b":
							para.bold = at.Value == "1"
						case "sz":
							if n, err := strconv.Atoi(at.Value); err == nil {
								para.size = float32(n) / 100
							}
						}
					}
				}
			case "t":
				inT = para != nil
			}
		case xml.CharData:
			if inT && para != nil {
				para.text += string(t)
				hasRun = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				if para != nil && hasRun && cur != nil {
					para.bullet = buChar || (para.level > 0 && !buNone)
					cur.paras = append(cur.paras, *para)
				}
				para = nil
			}
		}
	}
	out := shapes[:0]
	for _, s := range shapes {
		if len(s.paras) > 0 {
			out = append(out, s)
		}
	}
	return out
}

const (
	apPptVW, apPptVH = 960, 540
)

func (a *App) apPptView(c *ui.Context, p *theme.Palette, pv *apPrev) {
	pp := pv.ppt
	name := path.Base(pv.path)
	total := 0
	if pp != nil {
		total = pp.n
		pp.cur = min(max(0, pp.cur), max(0, total-1))
		apA3PptKeys(c, pp, total) // ap_a3.go: the arrow keys page
	}
	a.c1ArtPptSync(pv) // c1_art_ppt.go: checkpoint refresh, the model
	ui.Column(c.Key("ap-ppt")).Grow(1).FillWidth().MinHeight(0).Background(p.Background).Children(func() {
		// flex h-10 items-center gap-2 border-b border-border/70 px-3
		ui.Row(c.Key("head")).Shrink(0).FillWidth().Height(32.5).Padding(0, 9.75).Gap(6.5).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.7)).Children(func() {
			ui.Box(c.Key("badge")).Size(19.5, 19.5).Radius(radiusMd).Background(ui.Hex("#bf927c").Alpha(0.15)).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, apIFileText).Size(11.375, 11.375).TextColor(ui.Hex("#bf927c"))
			})
			ui.Text(c, name).FontSize(textXs).FontWeight(600).LineHeight(lhXs).TextColor(p.Foreground).
				Grow(1).MinWidth(0).SingleLine()
			a.c1ArtPptPill(c, p, pv, total)
		})
		ui.Row(c.Key("body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.apPptRail(c, p, pp, total)
			ui.Column(c.Key("main")).Grow(1).MinWidth(0).FillHeight().Children(func() {
				ui.Row(c.Key("sub")).Shrink(0).FillWidth().Height(32.5).Padding(0, 6.5).AlignItems(ui.Center).
					Background(p.Background.Alpha(0.5)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
					a.c1ArtPptSub(c, p, pv, total) // c1_art_ppt.go: status, layers, Freeform select
				})
				a.apPptStage(c, p, pv, pp)
				a.c1ArtPptHint(c, p, pv)
			})
		})
		a.apPptFooter(c, p, pv, pp, total)
	})
}

func (a *App) apPptRail(c *ui.Context, p *theme.Palette, pp *apPpt, total int) {
	ui.Column(c.Key("rail")).Width(104).Shrink(0).FillHeight().Background(p.Muted.Alpha(0.1)).
		BorderWidth(0, 1, 0, 0).BorderColor(p.Border.Alpha(0.7)).Children(func() {
		ui.Row(c.Key("rh")).Shrink(0).FillWidth().Height(32.5).Padding(0, 6.5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("artifactsUi.slides", "Slides")).FontSize(10).FontWeight(500).LineHeight(1.5).TextColor(p.MutedForeground).Grow(1)
			ui.Text(c, strconv.Itoa(total)).Font(theme.FontMono).FontSize(9).LineHeight(1.5).TextColor(p.MutedForeground).
				Padding(1.625, 4.875).Radius(radiusSm).Background(p.Muted)
		})
		if pp == nil {
			return
		}
		ui.Scroll(c.Key("rs")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&pp.thumbs).Children(func() {
			ui.Column(c.Key("list")).FillWidth().Padding(0, 6.5, 6.5, 6.5).Children(func() {
				for i := 0; i < total; i++ {
					b := ui.ButtonBase(c.Key(i)).FillWidth().Margin(0, 0, 6.5, 0).Gap(4.875).AlignItems(ui.Start).
						Label("Open slide " + strconv.Itoa(i+1))
					on := i == pp.cur
					b.Children(func() {
						ui.Text(c, strconv.Itoa(i+1)).Font(theme.FontMono).FontSize(9).LineHeight(1.5).TextColor(p.MutedForeground).
							Width(9.75).TextAlign(ui.End).Padding(3.25, 0, 0, 0).Shrink(0)
						bc := p.Border.Alpha(0.8)
						if on {
							bc = p.Primary
						} else if b.Hovered() {
							bc = p.Primary.Alpha(0.6)
						}
						th := ui.Box(c.Key("t")).Grow(1).MinWidth(0).AspectRatio(16.0/9.0).Radius(4).Clip().
							Background(ui.Hex("#ffffff")).BorderWidth(1).BorderColor(fadeColor(b, "bc", bc, hoverDuration)).
							Shadow(0, 1, 2, 0, ui.Hex("#000000").Alpha(0.05))
						if on {
							th.Shadow(0, 0, 0, 1, p.Primary)
						}
						th.Children(func() {
							if i < len(pp.slides) && pp.slides[i] != nil {
								ui.Image(c, pp.slides[i]).Grow(1).FillWidth().FillHeight().Fit(ui.Cover)
							} else {
								label := w1PptLabel(pp, i) // w1_pptx.go: all the slide's runs
								ui.Column(c.Key("fb")).Grow(1).FillWidth().FillHeight().Padding(0, 3.25).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
									ui.Text(c, label).FontSize(7).LineHeight(1.25).TextColor(ui.Hex("#52525b")).TextAlign(ui.Center).MaxLines(4)
								})
							}
							a.e1PptRefreshBar(c, p, on) // e1_ppt.go
						})
					})
					if b.Clicked() {
						pp.cur = i
					}
				}
			})
		})
	})
}

func (a *App) apPptStage(c *ui.Context, p *theme.Palette, pv *apPrev, pp *apPpt) {
	st := ui.Column(c.Key("stage")).Grow(1).FillWidth().MinHeight(0).Clip().AlignItems(ui.Center).Justify(ui.Center).
		Background(p.Muted.Alpha(0.2))
	bd := st.Bounds()
	if bd.W-32 > 0 && bd.H-32 > 0 {
		pv.pptFit = min((bd.W-32)/apPptVW, (bd.H-32)/apPptVH, 2)
	}
	st.Children(func() {
		switch {
		case pv.err != "":
			ui.Text(c, i18n.T("artifactsUi.failedLoadPresentation", "Failed to load presentation: {{error}}", "error", pv.err)).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).
				TextAlign(ui.Center).MaxWidth(312).Padding(9.75, 13).Radius(apRadiusLg).
				Background(p.Destructive.Alpha(0.05)).BorderWidth(1).BorderColor(p.Destructive.Alpha(0.3))
		case pv.loading || pp == nil:
			ui.Column(c.Key("ld")).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ic := ui.Icon(c, apILoader2).Size(19.5, 19.5).TextColor(p.MutedForeground)
				ic.TransformOrigin(0.5, 0.5).Spinning("spin", 1e9)
				ui.Text(c, i18n.T("artifactsUi.preparingPresentation", "Preparing presentation…")).FontSize(11).LineHeight(1.5).TextColor(p.MutedForeground)
			})
		default:
			scale := min(pv.pptFit*pp.zoom, 2.5)
			sw, sh := apPptVW*scale, apPptVH*scale
			bg := ui.Hex("#ffffff")
			if p.Dark {
				bg = ui.Hex("#1e1e1e")
			}
			slide := ui.Box(c.Key("slide")) // e1_ppt.go: opacity-90 while refreshing
			slide.Size(sw, sh).Shrink(0).Radius(apRadiusLg).Clip().Background(bg).Opacity(a.e1PptSlideOpacity(slide)).
				BorderWidth(1).BorderColor(p.Border.Alpha(0.5)).
				Shadow(0, 10, 15, -3, ui.Hex("#000000").Alpha(0.1)).Shadow(0, 4, 6, -4, ui.Hex("#000000").Alpha(0.1)).
				Children(func() {
					if pp.cur < len(pp.slides) {
						if img := pp.slides[pp.cur]; img != nil {
							ui.Image(c.Key(pp.cur), img).Size(sw, sh).Fit(ui.Contain).Background(ui.Hex("#ffffff"))
							a.c1ArtPptOverlay(c, p, pv, pp, sw, sh) // c1_art_ppt.go: design mode
						} else {
							ui.Column(c.Key("w")).Grow(1).FillWidth().FillHeight().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								apCenterSpin(c, p, 19.5)
							})
						}
						return
					}
					if pp.cur < len(pp.texts) {
						a.w1PptTextSlide(c, p, pp, scale) // w1_pptx.go: runs, order, pictures
						a.c1ArtPptOverlay(c, p, pv, pp, sw, sh)
					}
				})
		}
		a.c1ArtPptForm(c, p, pv, bd.W) // c1_art_ppt.go: the design edit form
	})
}

// apPptTextSlide is the fallback's slide: its text at the virtual size.
func apPptTextSlide(c *ui.Context, p *theme.Palette, shapes []apSlideText, scale float32) {
	fg := ui.Hex("#18181b")
	if p.Dark {
		fg = ui.Hex("#e5e5e5")
	}
	ui.Column(c.Key("txt")).Grow(1).FillWidth().FillHeight().Padding(32.5 * scale).Clip().Children(func() {
		for si, s := range shapes {
			gap := float32(9.75)
			if s.title {
				gap = 16.25
			}
			ui.Column(c.Key(si)).FillWidth().Margin(0, 0, gap*scale, 0).Children(func() {
				for pi, pr := range s.paras {
					size := float32(18)
					if s.title {
						size = 32
					}
					if pr.size > 0 {
						size = min(pr.size, 48)
					}
					size = size * 4 / 3 * scale // pt → px
					al := ui.Start
					switch pr.align {
					case "ctr":
						al = ui.Center
					case "r":
						al = ui.End
					}
					text := pr.text
					if pr.bullet {
						text = "•  " + text
					}
					tx := ui.Text(c.Key(pi), text).FontSize(size).LineHeight(1.4).TextColor(fg).TextAlign(al).FillWidth().
						PaddingStart(float32(pr.level) * 19.5 * scale)
					if pr.bold || s.title {
						tx.FontWeight(700)
					}
				}
			})
		}
	})
}

func (a *App) apPptFooter(c *ui.Context, p *theme.Palette, pv *apPrev, pp *apPpt, total int) {
	cur := 0
	zoom := float32(1)
	if pp != nil {
		cur, zoom = pp.cur, pp.zoom
	}
	// zoomPercent: the slide's real scale, fit × zoom, at least 1%.
	pct := max(1, int(math.Round(float64(min(pv.pptFit*zoom, 2.5)*100))))
	btn := func(k string, icon *ui.SVG, iconSize float32, label string, disabled bool) bool {
		b := ui.ButtonBase(c.Key(k)).Size(19.5, 19.5).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
			Label(label).Disabled(disabled).Shrink(0)
		bg, fg := ui.Color{}, p.MutedForeground
		if b.Hovered() && !disabled {
			bg, fg = p.Muted, p.Foreground
		}
		b.Background(fadeColor(b, "bg", bg, hoverDuration))
		if disabled {
			b.Opacity(0.3)
		}
		b.Children(func() { ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(fg) })
		return b.Clicked() && !disabled && pp != nil
	}
	// flex h-8 items-center border-t border-border/70 bg-background px-2 text-[10px]
	ui.Row(c.Key("foot")).Shrink(0).FillWidth().Height(26).Padding(0, 6.5).AlignItems(ui.Center).
		Background(p.Background).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.7)).Children(func() {
		ui.Text(c, i18n.T("artifactsUi.pageOf", "Page {{page}} / {{total}}", "page", strconv.Itoa(min(cur+1, max(total, 1))), "total", strconv.Itoa(max(total, 1)))).Font(theme.FontMono).
			FontSize(10).LineHeight(1.5).TextColor(p.MutedForeground).Grow(1).NoWrap()
		ui.Row(c.Key("ctl")).Gap(1.625).AlignItems(ui.Center).Children(func() {
			if btn("fit", apIMaximize2, 9.75, "Fit slide to workspace", false) {
				pp.zoom = 1
			}
			if btn("zo", apIZoomOut, 9.75, "Zoom out", zoom <= 0.6+1e-3) {
				pp.zoom = apRound2(max(0.6, pp.zoom-0.1))
			}
			ui.Text(c, strconv.Itoa(pct)+"%").Font(theme.FontMono).FontSize(10).LineHeight(1.5).
				TextColor(p.MutedForeground).Width(29.25).TextAlign(ui.Center).Unselectable()
			if btn("zi", apIZoomIn, 9.75, "Zoom in", zoom >= 1.8-1e-3) {
				pp.zoom = apRound2(min(1.8, pp.zoom+0.1))
			}
			ui.Box(c.Key("gap")).Width(1.625)
			if btn("prev", apIChevronLeft, 11.375, "Previous slide", cur <= 0) {
				pp.cur--
			}
			if btn("next", apIChevronRight, 11.375, "Next slide", cur >= total-1) {
				pp.cur++
			}
		})
	})
}

func apRound2(v float32) float32 { return float32(math.Round(float64(v)*100) / 100) }

// apRadiusLg is rounded-lg (var(--radius)).
const apRadiusLg = 8.125

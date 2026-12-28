package app

// Images in the terminal: what a program on the Mac shows as Sixel
// (DCS q), as iTerm2's inline files (OSC 1337 File=, MultipartFile=,
// FilePart=, FileEnd) or as Kitty graphics (APC G, sent direct), as
// iTerm2, Kitty and the phones' terminals (SwiftTerm, Termux) show them.
// An image takes the cells it covers: each holds its id and its place in
// it, so it scrolls, goes to the scrollback and is erased with them, and
// text written over it erases its part, as xterm's do.

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	"io"
	"strconv"
	"strings"
)

// vtImage is an image the cells show. Its picture shows at w×h of disp,
// which is in pixels of cells cw×ch (its own when it was placed: the font
// changing scales it with the cells).
type vtImage struct {
	id           uint32
	img          image.Image
	dispW, dispH float32
	cw, ch       float32
	bytes        int

	// offX and offY are where the picture starts in its cells: a virtual
	// placement fits it in the middle of a box (artifacts_term_place.go).
	offX, offY float32
	// kitty is the id its program gave it, 0 for none.
	kitty int
}

const (
	vtImageBytes     = 256 << 20 // pixels the images keep, all told
	vtImageMaxPixels = 1 << 24   // one image's
	vtImageMaxData   = 64 << 20  // one image's data as it comes
	vtSixelColors    = 1024
	vtSixelMaxSide   = 1 << 14
)

// cellPx is a cell's size in the screen's pixels, which Sixel and Kitty
// images are in; iTerm2's are in points, as iTerm2 shows them.
func (t *vtTerm) cellPx() (cw, ch float32) {
	cw, ch = t.cellW, t.cellH
	if cw <= 0 || ch <= 0 {
		cw, ch = 8, 16
	}
	s := t.pxScale
	if s <= 0 {
		s = 1
	}
	return cw * s, ch * s
}

func (t *vtTerm) cellPt() (cw, ch float32) {
	if t.cellW <= 0 || t.cellH <= 0 {
		return 8, 16
	}
	return t.cellW, t.cellH
}

// SetCellSize tells the emulator the cell's size in points and the
// screen's pixels to a point, for the images and the size reports.
func (t *vtTerm) SetCellSize(cw, ch, scale float32) {
	t.cellW, t.cellH, t.pxScale = cw, ch, scale
}

// Image returns the image the cells of id show.
func (t *vtTerm) Image(id uint32) *vtImage { return t.imgs[id] }

// addImage keeps an image, dropping the ones no cell shows once they take
// too much, and the oldest if that is not enough.
func (t *vtTerm) addImage(img image.Image, dispW, dispH, cw, ch float32) *vtImage {
	if t.imgs == nil {
		t.imgs = map[uint32]*vtImage{}
	}
	t.imgSeq++
	b := img.Bounds()
	im := &vtImage{id: t.imgSeq, img: img, dispW: dispW, dispH: dispH, cw: cw, ch: ch, bytes: b.Dx() * b.Dy() * 4}
	t.imgs[im.id] = im
	t.imgOrder = append(t.imgOrder, im.id)
	t.imgBytes += im.bytes
	if t.imgBytes > vtImageBytes {
		t.sweepImages(im.id)
	}
	return im
}

func (t *vtTerm) dropImage(id uint32) {
	if im := t.imgs[id]; im != nil {
		t.imgBytes -= im.bytes
		delete(t.imgs, id)
	}
}

func (t *vtTerm) sweepImages(keep uint32) {
	used := map[uint32]bool{keep: true}
	for _, id := range t.kittyIDs {
		used[id] = true
	}
	for _, id := range t.kittyVirt {
		used[id] = true
	}
	mark := func(ls []*vtLine) {
		for _, l := range ls {
			for i := range l.Cells {
				if id := l.Cells[i].Img; id != 0 {
					used[id] = true
				}
			}
		}
	}
	mark(t.sb)
	mark(t.main.lines)
	mark(t.alt.lines)
	order := t.imgOrder[:0]
	for _, id := range t.imgOrder {
		if t.imgs[id] == nil {
			continue
		}
		if !used[id] {
			t.dropImage(id)
			continue
		}
		order = append(order, id)
	}
	// Still too much: the oldest go, shown or not.
	for len(order) > 1 && t.imgBytes > vtImageBytes && order[0] != keep {
		t.dropImage(order[0])
		order = order[1:]
	}
	t.imgOrder = order
}

// placeImage puts an image in the cells from the cursor. scroll: its rows
// go down as text does, scrolling at the bottom, and the cursor ends on
// its last row (after it when right is set, in its first column else); a
// placement that does not move the cursor (Kitty's C=1) takes the rows
// the screen has below it, and leaves the cursor.
func (t *vtTerm) placeImage(im *vtImage, scroll, right bool) {
	b := t.buf
	cols := max(int(ceilDiv(im.dispW, im.cw)), 1)
	rows := max(int(ceilDiv(im.dispH, im.ch)), 1)
	b.wrap = false
	x0, y0 := b.cx, b.cy
	for r := 0; r < rows; r++ {
		y := y0 + r
		if scroll {
			if r > 0 {
				t.lineFeed()
			}
			y = b.cy
		} else if y >= t.rows {
			break
		}
		l := b.lines[y]
		for c := 0; c < cols && x0+c < t.cols; c++ {
			t.clearWide(l, x0+c)
			l.Cells[x0+c] = vtCell{W: 1, Img: im.id, IX: uint16(c), IY: uint16(r)}
		}
		l.touch()
	}
	if !scroll {
		return
	}
	if right {
		b.cx = x0 + cols
		if b.cx >= t.cols {
			b.cx = t.cols - 1
			b.wrap = t.autowrap
		}
	} else {
		b.cx = x0
	}
}

func ceilDiv(a, b float32) float32 {
	if b <= 0 {
		return 1
	}
	n := a / b
	if f := float32(int(n)); f < n-0.001 {
		return f + 1
	} else {
		return max(f, 1)
	}
}

// Sixel.

// vtSixel decodes a Sixel image's data a byte at a time into RGBA pixels;
// pixels no sixel sets stay clear, the cells' background showing.
type vtSixel struct {
	pix        []byte // RGBA, stride w*4
	w, h       int
	maxX, maxY int
	rasterW    int
	rasterH    int
	x, band    int
	color      int
	repeat     int
	palette    [vtSixelColors][4]byte
	cmd        byte
	params     [5]int
	nparams    int
	failed     bool
}

// The VT340's default colour registers, in percent.
var vt340Colors = [16][3]int{
	{0, 0, 0}, {20, 20, 80}, {80, 13, 13}, {20, 80, 20},
	{80, 20, 80}, {20, 80, 80}, {80, 80, 20}, {53, 53, 53},
	{26, 26, 26}, {33, 33, 60}, {60, 26, 26}, {33, 60, 33},
	{60, 33, 60}, {33, 60, 60}, {60, 60, 33}, {80, 80, 80},
}

func newVTSixel() *vtSixel {
	s := &vtSixel{}
	for i, c := range vt340Colors {
		s.palette[i] = [4]byte{sixelPct(c[0]), sixelPct(c[1]), sixelPct(c[2]), 255}
	}
	for i := 16; i < vtSixelColors; i++ {
		s.palette[i] = [4]byte{0, 0, 0, 255}
	}
	return s
}

func sixelPct(v int) byte { return byte(min(max(v, 0), 100) * 255 / 100) }

func (s *vtSixel) put(b byte) {
	if s.cmd != 0 {
		switch {
		case b >= '0' && b <= '9':
			if s.nparams == 0 {
				s.nparams = 1
			}
			if v := &s.params[s.nparams-1]; *v < 1<<20 {
				*v = *v*10 + int(b-'0')
			}
			return
		case b == ';':
			if s.nparams == 0 {
				s.nparams = 1
			}
			if s.nparams < len(s.params) {
				s.params[s.nparams] = 0
				s.nparams++
			}
			return
		}
		s.command()
	}
	switch {
	case b == '#' || b == '!' || b == '"':
		s.cmd = b
		s.params = [5]int{}
		s.nparams = 0
	case b == '$':
		s.x = 0
	case b == '-':
		s.x = 0
		s.band++
	case b >= '?' && b <= '~':
		n := max(s.repeat, 1)
		s.repeat = 0
		s.draw(b-'?', n)
		s.x = min(s.x+n, vtSixelMaxSide)
	}
}

func (s *vtSixel) command() {
	p, n := s.params, s.nparams
	switch s.cmd {
	case '!':
		s.repeat = min(p[0], vtSixelMaxSide)
	case '"':
		// Pan;Pad;Ph;Pv: the aspect ratio, which square pixels leave
		// alone, and the size.
		if n >= 4 && p[2] > 0 && p[3] > 0 {
			s.rasterW, s.rasterH = min(p[2], vtSixelMaxSide), min(p[3], vtSixelMaxSide)
			s.grow(s.rasterW, s.rasterH)
		}
	case '#':
		c := min(p[0], vtSixelColors-1)
		if n >= 5 {
			switch p[1] {
			case 1:
				s.palette[c] = sixelHLS(p[2], p[3], p[4])
			case 2:
				s.palette[c] = [4]byte{sixelPct(p[2]), sixelPct(p[3]), sixelPct(p[4]), 255}
			}
		}
		s.color = c
	}
	s.cmd = 0
}

// sixelHLS is a colour of DEC's HLS, blue at 0°, red at 120°, green at
// 240°.
func sixelHLS(h, l, sat int) [4]byte {
	hue := float64((h+240)%360) / 360
	lf, sf := float64(min(l, 100))/100, float64(min(sat, 100))/100
	if sf == 0 {
		v := byte(lf * 255)
		return [4]byte{v, v, v, 255}
	}
	q := lf * (1 + sf)
	if lf >= 0.5 {
		q = lf + sf - lf*sf
	}
	p := 2*lf - q
	f := func(t float64) byte {
		switch {
		case t < 0:
			t++
		case t > 1:
			t--
		}
		var v float64
		switch {
		case t < 1.0/6:
			v = p + (q-p)*6*t
		case t < 0.5:
			v = q
		case t < 2.0/3:
			v = p + (q-p)*(2.0/3-t)*6
		default:
			v = p
		}
		return byte(min(max(v, 0), 1)*255 + 0.5)
	}
	return [4]byte{f(hue + 1.0/3), f(hue), f(hue - 1.0/3), 255}
}

func (s *vtSixel) draw(bits byte, n int) {
	if bits == 0 || s.failed {
		return
	}
	y0 := s.band * 6
	right := min(s.x+n, vtSixelMaxSide)
	if right <= s.x || y0+6 > vtSixelMaxSide || !s.grow(right, y0+6) {
		return
	}
	c := s.palette[s.color]
	for i := range 6 {
		if bits&(1<<i) == 0 {
			continue
		}
		y := y0 + i
		row := s.pix[y*s.w*4:]
		for x := s.x; x < right; x++ {
			copy(row[x*4:x*4+4], c[:])
		}
		s.maxY = max(s.maxY, y+1)
	}
	s.maxX = max(s.maxX, right)
}

// grow makes the canvas at least w×h, reporting whether it is.
func (s *vtSixel) grow(w, h int) bool {
	if w <= s.w && h <= s.h {
		return true
	}
	nw, nh := max(s.w, w), max(s.h, h)
	// Room to grow into, so that an image drawn band by band does not copy
	// its pixels at every band.
	if nh > s.h && s.rasterH == 0 {
		nh = min(max(nh, s.h*2), vtSixelMaxSide)
	}
	if nw > s.w && s.rasterW == 0 {
		nw = min(max(nw, s.w*2), vtSixelMaxSide)
	}
	if nw*nh > vtImageMaxPixels {
		s.failed = true
		return false
	}
	pix := make([]byte, nw*nh*4)
	for y := range s.h {
		copy(pix[y*nw*4:], s.pix[y*s.w*4:(y+1)*s.w*4])
	}
	s.pix, s.w, s.h = pix, nw, nh
	return true
}

// image is the picture the data drew, nil when it drew none or did not
// fit.
func (s *vtSixel) image() *image.NRGBA {
	if s.cmd != 0 {
		s.command()
	}
	if s.failed || s.maxX == 0 {
		return nil
	}
	w, h := max(s.maxX, s.rasterW), max(s.maxY, s.rasterH)
	if !s.grow(w, h) {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		copy(img.Pix[y*w*4:(y+1)*w*4], s.pix[y*s.w*4:])
	}
	return img
}

func (t *vtTerm) endSixel() {
	s := t.six
	t.six = nil
	if s == nil {
		return
	}
	img := s.image()
	if img == nil {
		return
	}
	cw, ch := t.cellPx()
	b := img.Bounds()
	t.placeImage(t.addImage(img, float32(b.Dx()), float32(b.Dy()), cw, ch), true, false)
}

// iTerm2.

// vtITermFile is an OSC 1337 file's arguments.
type vtITermFile struct {
	inline        bool
	width, height string
	keepAspect    bool
	data          []byte
}

func parseITermArgs(s string) *vtITermFile {
	f := &vtITermFile{keepAspect: true}
	for _, kv := range strings.Split(s, ";") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "inline":
			f.inline = v == "1"
		case "width":
			f.width = v
		case "height":
			f.height = v
		case "preserveAspectRatio":
			f.keepAspect = v != "0"
		}
	}
	return f
}

// osc1337 takes iTerm2's files, reporting whether s was one.
func (t *vtTerm) osc1337(s string) bool {
	rest, ok := strings.CutPrefix(s, "1337;")
	if !ok {
		return false
	}
	switch {
	case strings.HasPrefix(rest, "File="):
		args, data, ok := strings.Cut(rest[len("File="):], ":")
		if ok {
			f := parseITermArgs(args)
			f.data = []byte(data)
			t.showITermFile(f)
		}
	case strings.HasPrefix(rest, "MultipartFile="):
		t.itermPart = parseITermArgs(rest[len("MultipartFile="):])
	case strings.HasPrefix(rest, "FilePart="):
		if f := t.itermPart; f != nil {
			if len(f.data)+len(rest) > vtImageMaxData {
				t.itermPart = nil
			} else {
				f.data = append(f.data, rest[len("FilePart="):]...)
			}
		}
	case rest == "FileEnd":
		if f := t.itermPart; f != nil {
			t.itermPart = nil
			t.showITermFile(f)
		}
	default:
		return false
	}
	return true
}

// showITermFile shows an inline file; one not inline, a download, is
// dropped.
func (t *vtTerm) showITermFile(f *vtITermFile) {
	if !f.inline {
		return
	}
	raw, ok := vtBase64(f.data)
	if !ok {
		return
	}
	img := vtDecodeImage(raw)
	if img == nil {
		return
	}
	cw, ch := t.cellPt()
	b := img.Bounds()
	w, h := itermSize(f, b.Dx(), b.Dy(), cw, ch, t.cols, t.rows)
	if w <= 0 || h <= 0 {
		return
	}
	t.placeImage(t.addImage(img, w, h, cw, ch), true, true)
}

// itermSize is the size, in points, an iTerm2 image shows at: what its
// width and height ask (N cells, Npx, N% of the screen, or auto), the
// other from its aspect ratio when it keeps it, and its own size, fit to
// the screen's width, when it asks none.
func itermSize(f *vtITermFile, iw, ih int, cw, ch float32, cols, rows int) (w, h float32) {
	sw, sh := float32(cols)*cw, float32(rows)*ch
	dim := func(v string, cell, screen float32) float32 {
		v = strings.TrimSpace(v)
		switch {
		case v == "" || v == "auto":
			return 0
		case strings.HasSuffix(v, "px"):
			n, _ := strconv.Atoi(strings.TrimSuffix(v, "px"))
			return float32(n)
		case strings.HasSuffix(v, "%"):
			n, _ := strconv.Atoi(strings.TrimSuffix(v, "%"))
			return screen * float32(n) / 100
		}
		n, _ := strconv.Atoi(v)
		return float32(n) * cell
	}
	fw, fh := float32(iw), float32(ih)
	w, h = dim(f.width, cw, sw), dim(f.height, ch, sh)
	switch {
	case w > 0 && h > 0:
		if f.keepAspect {
			if w*fh > h*fw {
				w = fw * h / fh
			} else {
				h = fh * w / fw
			}
		}
	case w > 0:
		h = fh * w / fw
	case h > 0:
		w = fw * h / fh
	default:
		w, h = fw, fh
		if sw > 0 && w > sw {
			w, h = sw, fh*sw/fw
		}
	}
	return min(w, vtSixelMaxSide), min(h, vtSixelMaxSide)
}

func vtBase64(data []byte) ([]byte, bool) {
	s := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' {
			return -1
		}
		return r
	}, string(data))
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, true
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	return raw, err == nil
}

// vtDecodeImage decodes a PNG, JPEG, GIF (its first frame), WebP or BMP
// file not too big to keep.
func vtDecodeImage(raw []byte) image.Image {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > vtImageMaxPixels {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return img
}

// Kitty.

// vtKittyCmd is a Kitty graphics command: its keys, and its data as far
// as its chunks have come.
type vtKittyCmd struct {
	keys map[string]string
	data []byte
}

func (k *vtKittyCmd) str(key, def string) string {
	if v, ok := k.keys[key]; ok {
		return v
	}
	return def
}

func (k *vtKittyCmd) num(key string) int {
	n, _ := strconv.Atoi(k.keys[key])
	return n
}

// apcDone takes an APC: a Kitty graphics command, which may come in
// chunks (m=1 but the last).
func (t *vtTerm) apcDone() {
	s := t.apc
	if len(s) == 0 || s[0] != 'G' {
		return
	}
	ctl, payload, _ := bytes.Cut(s[1:], []byte{';'})
	keys := map[string]string{}
	for _, kv := range strings.Split(string(ctl), ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			keys[k] = v
		}
	}
	if p := t.kittyPend; p != nil {
		if len(p.data)+len(payload) > vtImageMaxData*4/3 {
			t.kittyPend = nil
			return
		}
		p.data = append(p.data, payload...)
		if keys["m"] != "1" {
			t.kittyPend = nil
			t.kitty(p)
		}
		return
	}
	cmd := &vtKittyCmd{keys: keys, data: append([]byte(nil), payload...)}
	if keys["m"] == "1" {
		t.kittyPend = cmd
		return
	}
	t.kitty(cmd)
}

func (t *vtTerm) kitty(k *vtKittyCmd) {
	switch k.str("a", "t") {
	case "q":
		if med := k.str("t", "d"); med != "d" {
			t.kittyReply(k, "ENOTSUPPORTED:only direct transmission")
			return
		}
		if _, err := k.decode(); err != "" {
			t.kittyReply(k, err)
			return
		}
		t.kittyReply(k, "OK")
	case "t", "T":
		if med := k.str("t", "d"); med != "d" {
			t.kittyReply(k, "ENOTSUPPORTED:only direct transmission")
			return
		}
		img, err := k.decode()
		if err != "" {
			t.kittyReply(k, err)
			return
		}
		cw, ch := t.cellPx()
		b := img.Bounds()
		w, h := float32(b.Dx()), float32(b.Dy())
		if c, r := k.num("c"), k.num("r"); c > 0 || r > 0 {
			w, h = kittyBox(w, h, c, r, cw, ch)
		}
		im := t.addImage(img, w, h, cw, ch)
		if id := k.num("i"); id > 0 {
			if t.kittyIDs == nil {
				t.kittyIDs = map[int]uint32{}
			}
			t.kittyIDs[id] = im.id
			im.kitty = id
		}
		if k.str("a", "t") == "T" {
			if k.keys["U"] == "1" {
				t.kittyVirtual(k.num("i"), im, k.num("c"), k.num("r"))
			} else {
				t.placeImage(im, k.str("C", "0") != "1", true)
			}
		}
		t.kittyReply(k, "OK")
	case "p":
		im := t.imgs[t.kittyIDs[k.num("i")]]
		if im == nil {
			t.kittyReply(k, "ENOENT:no such image")
			return
		}
		if k.keys["U"] == "1" {
			t.kittyVirtual(k.num("i"), im, k.num("c"), k.num("r"))
			t.kittyReply(k, "OK")
			return
		}
		if c, r := k.num("c"), k.num("r"); c > 0 || r > 0 {
			b := im.img.Bounds()
			w, h := kittyBox(float32(b.Dx()), float32(b.Dy()), c, r, im.cw, im.ch)
			im = t.addImage(im.img, w, h, im.cw, im.ch)
			im.kitty = k.num("i")
		}
		t.placeImage(im, k.str("C", "0") != "1", true)
		t.kittyReply(k, "OK")
	case "d":
		t.kittyDelete(k)
	}
}

// kittyBox is the size of an image shown in c columns and r rows: the box
// it is stretched to, the other side from its aspect ratio when one is 0.
func kittyBox(w, h float32, c, r int, cw, ch float32) (float32, float32) {
	switch {
	case c > 0 && r > 0:
		return float32(c) * cw, float32(r) * ch
	case c > 0:
		return float32(c) * cw, h * float32(c) * cw / w
	default:
		return w * float32(r) * ch / h, float32(r) * ch
	}
}

// decode is the command's picture: PNG (f=100), RGB (24) or RGBA (32),
// zlib-compressed with o=z.
func (k *vtKittyCmd) decode() (image.Image, string) {
	raw, ok := vtBase64(k.data)
	if !ok {
		return nil, "EINVAL:bad base64"
	}
	if k.keys["o"] == "z" {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, "EINVAL:bad zlib"
		}
		raw, err = io.ReadAll(io.LimitReader(zr, vtImageMaxPixels*4+1))
		if err != nil {
			return nil, "EINVAL:bad zlib"
		}
	}
	switch f := k.str("f", "32"); f {
	case "100":
		img := vtDecodeImage(raw)
		if img == nil {
			return nil, "EBADPNG:cannot decode"
		}
		return img, ""
	case "24", "32":
		w, h := k.num("s"), k.num("v")
		bpp := 4
		if f == "24" {
			bpp = 3
		}
		if w <= 0 || h <= 0 || w*h > vtImageMaxPixels || len(raw) < w*h*bpp {
			return nil, "ENODATA:size and data do not match"
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if bpp == 4 {
			copy(img.Pix, raw)
		} else {
			for i := range w * h {
				copy(img.Pix[i*4:i*4+3], raw[i*3:i*3+3])
				img.Pix[i*4+3] = 255
			}
		}
		return img, ""
	}
	return nil, "EINVAL:unknown format"
}

// kittyDelete takes all of the screen's images away (d=a, A, the default)
// or those of an id (d=i, I). Only the second takes a virtual placement:
// its placeholders are text, which goes as text does.
func (t *vtTerm) kittyDelete(k *vtKittyCmd) {
	var match func(uint32) bool
	switch d := k.str("d", "a"); d {
	case "a", "A":
		match = func(uint32) bool { return true }
	case "i", "I":
		n := k.num("i")
		if n == 0 {
			return
		}
		match = func(c uint32) bool { im := t.imgs[c]; return im != nil && im.kitty == n }
		if v := t.kittyVirt[n]; v != 0 {
			t.dropImage(v)
			delete(t.kittyVirt, n)
			t.touchPlaceholders()
		}
		if d == "I" {
			delete(t.kittyIDs, n)
		}
	default:
		return
	}
	for _, l := range t.buf.lines {
		hit := false
		for i := range l.Cells {
			if c := &l.Cells[i]; c.Img != 0 && match(c.Img) {
				*c = vtCell{W: 1}
				hit = true
			}
		}
		if hit {
			l.touch()
		}
	}
}

// kittyReply answers a command that had an id, unless q quiets it: q=1
// the OKs, q=2 all.
func (t *vtTerm) kittyReply(k *vtKittyCmd, msg string) {
	id := k.keys["i"]
	if id == "" {
		return
	}
	switch k.keys["q"] {
	case "2":
		return
	case "1":
		if msg == "OK" {
			return
		}
	}
	t.reply = append(t.reply, "\x1b_Gi="+id+";"+msg+"\x1b\\"...)
}

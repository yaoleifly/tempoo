package herdr

// The grid RenderRepaintScreen plays a redraw onto. A terminal somebody
// watches is drawn at every change of it, so the grid is kept from one
// screen to the next: a cell is eight bytes (its colors a number in a
// table) and a screen allocates its text and nothing else. A cell of two
// strings took 400 KB and thousands of allocations a screen
// (postmortem 649).

import (
	"math"
	"strings"
	"sync"
	"unicode/utf8"
)

// drawCell is one cell: ch is its character, 0 for the second half of a
// wide one, and -1-n for joined[n] (a character with marks on it). sgr is
// the cell's colors, a place in sgrs.
type drawCell struct {
	ch  rune
	sgr uint32
}

type sgrStep struct {
	from   uint32
	params string
}

// drawMain is the main screen while a full-screen app has the alternate
// one. A redraw paints the main screen first (a shell's old prompts, say),
// then `CSI ? 1049 h` and the app's screen: drawn onto one grid, the app's
// rows came out with the prompts showing through past their ends.
type drawMain struct {
	grid         [][]drawCell
	r, c, screen int
}

type repainter struct {
	grid  [][]drawCell
	spare [][]drawCell // the other screen's rows, for the next one
	out   []byte

	joined []string
	sgrs   []string // sgrs[0] is no colors
	sgrIDs map[string]uint32
	steps  map[sgrStep]uint32 // nextSgr's answers

	r, c, width int
	tall        int // the screen's rows, 0: no history above it
	screenTop   int // the grid row the screen's first row is (rows above it: history)
	sgr         uint32
	pendingWrap bool // a character in the last column leaves the cursor there until the next one wraps
}

// repaintKeepRows is the most rows a grid is kept with: a read of the
// history can have thousands.
const repaintKeepRows = 1000

var repainters = sync.Pool{New: func() any { return &repainter{} }}

func (p *repainter) begin() {
	p.grid, p.spare = p.grid[:0], p.spare[:0]
	clear(p.joined)
	p.joined = p.joined[:0]
	if p.sgrIDs == nil || len(p.sgrs) > 2048 || len(p.steps) > 8192 {
		p.sgrs = append(p.sgrs[:0], "")
		p.sgrIDs = map[string]uint32{"": 0}
		p.steps = map[sgrStep]uint32{}
	}
	p.r, p.c, p.screenTop, p.sgr, p.pendingWrap = 0, 0, 0, 0, false
}

// row is the grid row n, made as needed. A row above the grid is Node's
// undefined, which throws where a cell of it is used (line).
func (p *repainter) row(n int) int {
	for len(p.grid) <= n {
		if k := len(p.grid); k < cap(p.grid) {
			p.grid = p.grid[:k+1]
			p.grid[k] = p.grid[k][:0]
		} else {
			p.grid = append(p.grid, nil)
		}
	}
	return n
}

func (p *repainter) line(ln int) []drawCell {
	if ln < 0 {
		panic(repaintThrow{})
	}
	return p.grid[ln]
}

// down goes n rows down; past the screen's bottom the top row scrolls into
// history.
func (p *repainter) down(n int) {
	p.r += n
	if p.tall > 0 && p.r-p.screenTop >= p.tall {
		p.screenTop = p.r - p.tall + 1
	}
}

func (p *repainter) put(ch rune, w int) {
	if w == 0 {
		// Joins the character before it.
		line := p.line(p.row(p.r))
		k := max(0, p.c-1)
		for k > 0 && k < len(line) && line[k].ch == 0 {
			k--
		}
		if k < len(line) {
			p.joined = append(p.joined, p.text(line[k].ch)+string(ch))
			line[k].ch = -rune(len(p.joined))
		}
		return
	}
	if p.pendingWrap || p.c+w > p.width {
		p.down(1)
		p.c = 0
		p.pendingWrap = false
	}
	ln := p.row(p.r)
	line := p.line(ln)
	if line == nil {
		line = make([]drawCell, 0, min(p.width, 1000))
	}
	for len(line) < p.c {
		line = append(line, drawCell{ch: ' '})
	}
	set := func(k int, cell drawCell) {
		if k == len(line) {
			line = append(line, cell)
		} else {
			line[k] = cell
		}
	}
	set(p.c, drawCell{ch, p.sgr})
	if w == 2 {
		set(p.c+1, drawCell{0, p.sgr})
	}
	p.grid[ln] = line
	p.c += w
	if p.c >= p.width {
		p.c = p.width - 1
		p.pendingWrap = true
	}
}

// text is a cell's character.
func (p *repainter) text(ch rune) string {
	switch {
	case ch == 0:
		return ""
	case ch < 0:
		return p.joined[-1-int(ch)]
	}
	return string(ch)
}

func (p *repainter) erase(ln, from, to int) {
	line := p.line(ln)
	for k := max(from, 0); k < min(to, len(line)); k++ {
		line[k] = drawCell{' ', p.sgr}
	}
	if to >= len(line) && p.sgr == 0 {
		p.grid[ln] = line[:max(0, min(len(line), from))]
	}
}

// color applies an SGR's parameters.
func (p *repainter) color(params string) {
	if params == "" || params == "0" {
		p.sgr = 0
		return
	}
	if id, ok := p.steps[sgrStep{p.sgr, params}]; ok {
		p.sgr = id
		return
	}
	next := nextSgr(p.sgrs[p.sgr], params)
	id, ok := p.sgrIDs[next]
	if !ok {
		next = strings.Clone(next)
		id = uint32(len(p.sgrs))
		p.sgrs = append(p.sgrs, next)
		p.sgrIDs[next] = id
	}
	p.steps[sgrStep{p.sgr, strings.Clone(params)}] = id
	p.sgr = id
}

// skipUnits is where data goes on after n more UTF-16 units from i, which
// Node counts in; half: in the middle of a character of two.
func skipUnits(data string, i, n int) (at int, half bool) {
	for n > 0 && i < len(data) {
		cp, size := utf8.DecodeRuneInString(data[i:])
		i += size
		n--
		if cp > 0xffff {
			if n == 0 {
				return i, true
			}
			n--
		}
	}
	return i, false
}

func (p *repainter) screen(data string, cols, rows, height int) (res RepaintScreen, err error) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(repaintThrow); !ok {
				panic(r)
			}
			res, err = RepaintScreen{}, ErrRepaint
		}
		if cap(p.grid) > repaintKeepRows || cap(p.spare) > repaintKeepRows {
			p.grid, p.spare, p.out = nil, nil, nil
		}
	}()
	p.begin()
	p.width, p.tall = max(1, cols), max(0, height)
	p.row(0)
	tracking := ""
	sgrMouse := false
	// A repaint opens with a soft reset (`CSI ! p`), which shows the cursor; `CSI ? 25 l` hides it.
	visible := true
	savedR, savedC, saved := 0, 0, false
	var main *drawMain
	var mainAt drawMain
	lastCh, lastW := rune(0), 0
	at := func(j int) int {
		if j < len(data) {
			return int(data[j])
		}
		return -1
	}
	const inf = math.MaxInt

	i := 0
	for i < len(data) {
		code := data[i]
		if code == 0x1b {
			next := at(i + 1)
			if next == '[' {
				j := i + 2
				// plain: digits and `;` alone, as nearly all are.
				plain, middle := true, false
				for j < len(data) && (data[j] < 0x40 || data[j] > 0x7e) {
					b := data[j]
					if (b < '0' || b > '9') && b != ';' {
						plain = false
						middle = middle || b >= ' ' && b <= '/'
					}
					j++
				}
				body := data[i+2 : j]
				final := at(j)
				i = j + 1
				if final == 'm' && plain {
					p.color(body)
					continue
				}
				if body == "!" && final == 'p' {
					visible = true
					continue
				}
				if body != "" && body[0] == '?' && (final == 'h' || final == 'l') {
					on := final == 'h'
					for mode := range strings.SplitSeq(body[1:], ";") {
						switch mode {
						case "25":
							visible = on
						case "1006":
							sgrMouse = on
						case "1049", "1047", "47":
							if on && main == nil {
								// A blank screen of its own, with no history above it.
								mainAt = drawMain{p.grid, p.r, p.c, p.screenTop}
								main = &mainAt
								p.grid, p.spare = p.spare[:0], nil
								p.row(0)
								// The cursor keeps its place on the screen.
								p.r -= p.screenTop
								p.screenTop = 0
							} else if !on && main != nil {
								p.grid, p.spare = main.grid, p.grid[:0]
								p.screenTop = main.screen
								if mode == "1049" {
									p.r, p.c = main.r, main.c
								} else {
									p.r += p.screenTop
								}
								main = nil
							}
							p.pendingWrap = false
						default:
							if kind := mouseModes[mode]; kind != "" {
								if on {
									tracking = kind
								} else if tracking == kind {
									tracking = ""
								}
							}
						}
					}
					continue
				}
				if body == "" && (final == 's' || final == 'u') {
					if final == 's' {
						savedR, savedC, saved = p.r, p.c, true
					} else if saved {
						p.r, p.c = savedR, savedC
						p.pendingWrap = false
					}
					continue
				}
				if middle || body != "" && strings.IndexByte("<=>?!", body[0]) >= 0 {
					continue
				}
				n0, ok0 := csiNumber(body, 0)
				n1 := 1
				if ok0 && n0 > 0 {
					n1 = n0
				}
				switch final {
				case 'm':
					p.color(body)
				case 'H', 'f':
					p.r = p.screenTop + n1 - 1
					col := 1
					if v, ok := csiNumber(body, 1); ok && v > 0 {
						col = v
					}
					p.c = min(p.width-1, col-1)
					p.pendingWrap = false
				case 'G', '`':
					p.c = min(p.width-1, n1-1)
					p.pendingWrap = false
				case 'd':
					p.r = p.screenTop + n1 - 1
					p.pendingWrap = false
				case 'A':
					p.r = max(p.screenTop, p.r-n1)
					p.pendingWrap = false
				case 'B', 'e', 'E':
					if p.tall > 0 {
						p.r = min(p.screenTop+p.tall-1, p.r+n1)
					} else {
						p.r += n1
					}
					if final == 'E' {
						p.c = 0
					}
					p.pendingWrap = false
				case 'C', 'a':
					p.c = min(p.width-1, p.c+n1)
					p.pendingWrap = false
				case 'D':
					p.c = max(0, p.c-n1)
					p.pendingWrap = false
				case 'F':
					p.r = max(p.screenTop, p.r-n1)
					p.c = 0
					p.pendingWrap = false
				case 'K':
					ln := p.row(p.r)
					mode := 0
					if ok0 {
						mode = n0
					}
					switch mode {
					case 0:
						p.erase(ln, p.c, inf)
					case 1:
						p.erase(ln, 0, p.c+1)
					default:
						p.erase(ln, 0, inf)
					}
				case 'X':
					p.erase(p.row(p.r), p.c, p.c+n1)
				case 'J':
					mode := 0
					if ok0 {
						mode = n0
					}
					switch mode {
					case 2, 3:
						// The screen, not the history above it: the redraw clears first.
						p.grid = p.grid[:min(len(p.grid), p.screenTop)]
						p.row(p.screenTop)
					case 0:
						p.erase(p.row(p.r), p.c, inf)
						p.grid = p.grid[:min(len(p.grid), p.r+1)]
					default:
						for k := p.screenTop; k < p.r; k++ {
							p.row(k)
							p.grid[k] = p.grid[k][:0]
						}
						p.erase(p.row(p.r), 0, p.c+1)
					}
				case 'b':
					if lastW > 0 {
						for range min(n1, p.width*2) {
							p.put(lastCh, lastW)
						}
					}
				}
				continue
			}
			if next == ']' || next == 'P' || next == '_' || next == '^' || next == 'X' {
				// A string sequence, to BEL or ST.
				j := i + 2
				for j < len(data) && data[j] != 0x07 && !(data[j] == 0x1b && at(j+1) == '\\') {
					j++
				}
				if at(j) == 0x07 {
					i = j + 1
				} else {
					i = j + 2
				}
				continue
			}
			if next == '7' {
				savedR, savedC, saved = p.r, p.c, true
			} else if next == '8' && saved {
				p.r, p.c = savedR, savedC
				p.pendingWrap = false
			}
			// A charset choice takes one more character; anything else is two.
			units := 2
			switch next {
			case '(', ')', '*', '+', '#', '%':
				units = 3
			}
			var half bool
			if i, half = skipUnits(data, i, units); half {
				lastCh, lastW = utf8.RuneError, ScreenCellWidth(0xdc00)
				p.put(lastCh, lastW)
			}
			continue
		}
		if code < 0x20 || code == 0x7f {
			switch code {
			case '\r':
				p.c = 0
				p.pendingWrap = false
			case '\n':
				p.down(1)
				p.pendingWrap = false
				p.row(p.r)
			case '\t':
				p.c = min(p.width-1, (p.c/8+1)*8)
			case '\b':
				p.c = max(0, p.c-1)
				p.pendingWrap = false
			}
			i++
			continue
		}
		cp, n := rune(code), 1
		if code >= utf8.RuneSelf {
			cp, n = utf8.DecodeRuneInString(data[i:])
		}
		w := ScreenCellWidth(cp)
		p.put(cp, w)
		if w > 0 {
			lastCh, lastW = cp, w
		}
		i += n
	}

	top := 0
	if rows != 0 && len(p.grid) > rows {
		top = len(p.grid) - rows
	}
	b := p.out[:0]
	for k, line := range p.grid[min(top, len(p.grid)):] {
		if k > 0 {
			b = append(b, '\n')
		}
		b = p.appendLine(b, line)
	}
	p.out = b
	res.Text = string(b)
	if cursorRow := p.r - top; cursorRow >= 0 && (rows == 0 || cursorRow < rows) {
		res.Cursor = &RepaintCursor{Row: cursorRow, Col: min(p.c, p.width-1), Visible: visible}
	}
	if tracking != "" {
		res.Mouse = &RepaintMouse{Tracking: tracking, SGR: sgrMouse}
	}
	res.Alt = main != nil
	if main != nil {
		p.spare = main.grid
	}
	return res, nil
}

// appendLine writes a row out, its colors as SGR.
func (p *repainter) appendLine(b []byte, line []drawCell) []byte {
	// Plain blanks at the end of a row are not part of it.
	end := len(line)
	for end > 0 && line[end-1] == (drawCell{ch: ' '}) {
		end--
	}
	cur := uint32(0)
	for _, cell := range line[:end] {
		if cell.ch == 0 {
			continue
		}
		if cell.sgr != cur {
			if cell.sgr != 0 {
				b = append(b, "\x1b[0;"...)
				b = append(b, p.sgrs[cell.sgr]...)
				b = append(b, 'm')
			} else {
				b = append(b, "\x1b[0m"...)
			}
			cur = cell.sgr
		}
		if cell.ch < 0 {
			b = append(b, p.joined[-1-int(cell.ch)]...)
		} else {
			b = utf8.AppendRune(b, cell.ch)
		}
	}
	if cur != 0 {
		b = append(b, "\x1b[0m"...)
	}
	return b
}

// csiNumber is the k-th of a sequence's numbers (Number.parseInt of each
// part between `;`); ok is false for none.
func csiNumber(body string, k int) (int, bool) {
	for ; k > 0; k-- {
		semi := strings.IndexByte(body, ';')
		if semi < 0 {
			return 0, false
		}
		body = body[semi+1:]
	}
	if semi := strings.IndexByte(body, ';'); semi >= 0 {
		body = body[:semi]
	}
	if len(body) > 0 && len(body) <= 9 {
		n, digits := 0, true
		for i := 0; i < len(body); i++ {
			if body[i] < '0' || body[i] > '9' {
				digits = false
				break
			}
			n = n*10 + int(body[i]-'0')
		}
		if digits {
			return n, true
		}
	}
	f, ok := parseInt10(body)
	return screenInt(f), ok && !math.IsInf(f, 0)
}

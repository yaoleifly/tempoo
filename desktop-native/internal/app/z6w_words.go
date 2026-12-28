package app

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"runtime"
	"slices"
	"sort"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Chromium's double-click word on the terminal screen (origin's
// TerminalText is web text, one div per row), measured in Chromium 151 on
// macOS, Linux and Windows (z6-out/words/probe, testdata/z6w_words_*.json):
//
//   - Text is cut into ICU word segments: x3_termword.go's rules for
//     Latin text, symbols and white space; Han, hiragana and katakana runs
//     cut by ICU's CJ dictionary (cjdict, CjkBreakEngine's least-cost
//     path, z6wCJBreaks); an emoji with its modifiers, ZWJ parts and
//     variation selectors, or a flag's pair, is one segment.
//   - The click is a caret: before the character under the pointer when
//     on its left half, after it on the right half (inside an emoji
//     cluster, the cluster's start or end). Inside a segment, that
//     segment is taken; on a boundary, the segment after it.
//   - When the segment after the caret starts with a character outside
//     the BMP (an emoji, 𠮷), Blink takes the segment before the caret
//     with it: "hi🙂" on the 🙂 is hi🙂, " 🙂" on a lone emoji, and at
//     a row's start the last segment of the nearest row above with text.
//   - On a row's end the line break is taken (empty rows skipped above);
//     at the last row's end, its last segment.
//   - Windows adds the white space after the word, unless the word is
//     white space or the line break.

// z6wDict is cjdict decoded: words sorted by UTF-8 bytes, back to back
// in text, word k at text[off[k]:off[k+1]] with its cost.
type z6wDict struct {
	text []byte
	off  []uint32
	cost []byte
}

var (
	z6wDictOnce sync.Once
	z6wDictData *z6wDict
)

// z6wLoadDict returns the dictionary, decoded on first use; nil while the
// web's is on its way (bigfiles_js.go).
func z6wLoadDict() *z6wDict {
	gz := z6wCJDictGz()
	if gz == nil {
		return nil
	}
	z6wDictOnce.Do(func() {
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			log.Printf("[z6w] cjdict: %v", err)
			return
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			log.Printf("[z6w] cjdict: %v", err)
			return
		}
		d := &z6wDict{text: make([]byte, 0, 3<<20), off: make([]uint32, 0, 316001), cost: make([]byte, 0, 316000)}
		var prev []byte
		for i := 0; i+2 <= len(raw); {
			shared, n := int(raw[i]), int(raw[i+1])
			i += 2
			if i+n+1 > len(raw) || shared > len(prev) {
				break
			}
			start := len(d.text)
			d.off = append(d.off, uint32(start))
			d.text = append(d.text, prev[:shared]...)
			d.text = append(d.text, raw[i:i+n]...)
			d.cost = append(d.cost, raw[i+n])
			i += n + 1
			prev = d.text[start:]
		}
		d.off = append(d.off, uint32(len(d.text)))
		z6wDictData = d
	})
	return z6wDictData
}

func (d *z6wDict) word(k int) []byte { return d.text[d.off[k]:d.off[k+1]] }

// matches is UCharsDictionaryMatcher::matches: the dictionary words that
// begin run[i:], at most 20 UTF-16 units long, as rune lengths and costs.
func (d *z6wDict) matches(run []rune, i int, lens []int, costs []int) ([]int, []int) {
	lens, costs = lens[:0], costs[:0]
	lo, hi := 0, len(d.cost)
	var key []byte
	units := 0
	for j := i; j < len(run); j++ {
		key = utf8.AppendRune(key, run[j])
		// narrow [lo, hi) to the words with key as prefix
		lo = lo + sort.Search(hi-lo, func(k int) bool { return bytes.Compare(d.word(lo+k), key) >= 0 })
		hi = lo + sort.Search(hi-lo, func(k int) bool {
			w := d.word(lo + k)
			return !bytes.HasPrefix(w, key)
		})
		if lo >= hi {
			break
		}
		if bytes.Equal(d.word(lo), key) {
			lens = append(lens, j-i+1)
			costs = append(costs, int(d.cost[lo]))
		}
		units++
		if run[j] > 0xFFFF {
			units++
		}
		if units >= 20 {
			break
		}
	}
	return lens, costs
}

// z6wIsKatakana is dictbe.cpp's isKatakana.
func z6wIsKatakana(r rune) bool {
	return r >= 0x30A1 && r <= 0x30FE && r != 0x30FB || r >= 0xFF66 && r <= 0xFF9F
}

func z6wKatakanaCost(n int) int {
	if n > 8 {
		return 8192
	}
	return [9]int{8192, 984, 408, 240, 204, 252, 300, 372, 480}[n]
}

// z6wCJBreaks is CjkBreakEngine::divideUpDictionaryRange (not phrase
// breaking): the least-cost cut of a Han/kana run by cjdict, each
// unknown character a word of cost 255, each katakana run under 20 a
// word costed by its length. It returns the inner break offsets.
//
// As in ICU, the run is cut in its NFKC form (halfwidth katakana, a
// voiced mark joined to its kana, Kangxi radicals, compatibility
// ideographs): normalized chunk by chunk, each chunk running up to the
// next character with a normalization boundary before it, every
// character of a chunk's normal form standing for the chunk's start, so
// a break inside a chunk falls on its start.
func z6wCJBreaks(run []rune) []int {
	if norm.NFKC.IsNormalString(string(run)) {
		return z6wCJBreaksNorm(run)
	}
	var nrun []rune
	var at []int // at[k]: the run offset normalized rune k stands for
	for i := 0; i < len(run); {
		j := i + 1
		for j < len(run) && !norm.NFKC.PropertiesString(string(run[j])).BoundaryBefore() {
			j++
		}
		for _, r := range norm.NFKC.String(string(run[i:j])) {
			nrun = append(nrun, r)
			at = append(at, i)
		}
		i = j
	}
	at = append(at, len(run))
	var out []int
	for _, b := range z6wCJBreaksNorm(nrun) {
		if o := at[b]; o > 0 && o < len(run) && (len(out) == 0 || o > out[len(out)-1]) {
			out = append(out, o)
		}
	}
	return out
}

// z6wCJBreaksNorm is z6wCJBreaks on NFKC text.
func z6wCJBreaksNorm(run []rune) []int {
	n := len(run)
	if n <= 1 {
		return nil
	}
	d := z6wLoadDict()
	const inf = int(^uint32(0) >> 1)
	best := make([]int, n+1)
	prev := make([]int, n+1)
	for i := range best {
		best[i], prev[i] = inf, -1
	}
	best[0] = 0
	var lens, costs []int
	prevKata := false
	for i := 0; i < n; i++ {
		if best[i] == inf {
			continue
		}
		if d != nil {
			lens, costs = d.matches(run, i, lens, costs)
		} else {
			lens, costs = lens[:0], costs[:0]
		}
		if len(lens) == 0 || lens[0] != 1 {
			lens = append(lens, 1)
			costs = append(costs, 255)
		}
		for j := range lens {
			if s := best[i] + costs[j]; s < best[i+lens[j]] {
				best[i+lens[j]], prev[i+lens[j]] = s, i
			}
		}
		kata := z6wIsKatakana(run[i])
		if !prevKata && kata {
			k := 1
			for i+k < n && k < 20 && z6wIsKatakana(run[i+k]) {
				k++
			}
			if k < 20 {
				if s := best[i] + z6wKatakanaCost(k); s < best[i+k] {
					best[i+k], prev[i+k] = s, i
				}
			}
		}
		prevKata = kata
	}
	var out []int
	for i := prev[n]; i > 0; i = prev[i] {
		out = append(out, i)
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

// z6wIsCJ is a character ICU hands to the CJ dictionary ($KanaKanji).
func z6wIsCJ(r rune) bool {
	switch {
	case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
		return true
	case r == 0x30FC, r == 0xFF70, r == 0x30A0, r >= 0x3031 && r <= 0x3035, r == 0x309B, r == 0x309C:
		return true
	case r == 0xFF9E, r == 0xFF9F: // halfwidth (semi-)voiced marks, ICU's $Katakana
		return true
	}
	return false
}

func z6wIsRI(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// z6wIsExFm is WB Extend / Format / ZWJ: what attaches to the character
// before it.
func z6wIsExFm(r rune) bool {
	switch {
	case unicode.IsMark(r), unicode.Is(unicode.Cf, r):
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF: // skin tones
		return true
	case r == 0xFF9E, r == 0xFF9F: // Grapheme_Extend: ﾃﾞ is one character
		return true
	}
	return false
}

// z6wClusterEnd is the end of the cluster that starts at i: the
// character, its Extend/Format/ZWJ followers, ZWJ-joined pictographs and
// a regional indicator's partner.
func z6wClusterEnd(t []rune, i int) int {
	j := i + 1
	if z6wIsRI(t[i]) && j < len(t) && z6wIsRI(t[j]) {
		j++
	}
	for j < len(t) {
		switch {
		case t[j-1] == 0x200D && unicode.Is(z6wExtPict, t[j]):
			j++
		case z6wIsExFm(t[j]):
			j++
		default:
			return j
		}
	}
	return j
}

// z6wClusters is the cluster starts of t, and len(t).
func z6wClusters(t []rune) []int {
	cs := make([]int, 0, len(t)+1)
	for i := 0; i < len(t); i = z6wClusterEnd(t, i) {
		cs = append(cs, i)
	}
	return append(cs, len(t))
}

// z6wSegments is the word segment boundaries of t: 0, ..., len(t).
func z6wSegments(t []rune) []int {
	cs := z6wClusters(t)
	b := []int{0}
	k := 0
	for k < len(cs)-1 {
		i := cs[k]
		r := t[i]
		next := k + 1
		switch c := x3WordClassOf(r); {
		case z6wIsCJ(r):
			for next < len(cs)-1 && z6wIsCJ(t[cs[next]]) {
				next++
			}
			for _, o := range z6wCJBreaks(t[i:cs[next]]) {
				if _, ok := slices.BinarySearch(cs, i+o); ok { // never inside a cluster
					b = append(b, i+o)
				}
			}
		case c == x3WcSpace:
			for next < len(cs)-1 && t[cs[next]] == r {
				next++
			}
		case c == x3WcHangul:
			for next < len(cs)-1 && x3WordClassOf(t[cs[next]]) == x3WcHangul {
				next++
			}
		case c == x3WcWord:
			for next < len(cs)-1 {
				nr := t[cs[next]]
				if nc := x3WordClassOf(nr); nc == x3WcWord && !z6wIsCJ(nr) {
					next++
				} else if nc == x3WcOther && cs[next+1] == cs[next]+1 && x3WordJoin(t, cs[next]) {
					next++
				} else {
					break
				}
			}
		}
		b = append(b, cs[next])
		k = next
	}
	return b
}

// z6wWordSpan is the selection a double click takes on row row of rows,
// on rune i, on its right half when after; trailing adds the white space
// after it (Windows). It returns [row, rune] ends.
func z6wWordSpan(rows [][]rune, row, i int, after, trailing bool) (from, to [2]int) {
	if row < 0 || row >= len(rows) {
		return [2]int{row, i}, [2]int{row, i}
	}
	t := rows[row]
	n := len(t)
	at := func(r, k int) [2]int { return [2]int{r, k} }
	// the caret
	p := n
	if i < n {
		cs := z6wClusters(t)
		k := sort.SearchInts(cs, i+1) - 1 // cluster holding i
		p = cs[k]
		if after {
			p = cs[k+1]
		}
	}
	b := z6wSegments(t)
	if p >= n {
		if row == len(rows)-1 {
			if n == 0 {
				return at(row, 0), at(row, 0)
			}
			return at(row, b[len(b)-2]), at(row, n)
		}
		return at(row, n), at(row+1, 0) // the line break
	}
	k := sort.SearchInts(b, p+1) - 1 // segment holding p
	from, to = at(row, b[k]), at(row, b[k+1])
	if b[k] == p && t[p] > 0xFFFF {
		// Blink takes the segment before an astral one with it
		if p > 0 {
			from = at(row, b[k-1])
		} else {
			for r := row - 1; r >= 0; r-- {
				if len(rows[r]) > 0 {
					pb := z6wSegments(rows[r])
					from = at(r, pb[len(pb)-2])
					break
				}
			}
		}
	}
	if trailing && x3WordClassOf(t[b[k]]) != x3WcSpace {
		e := to[1]
		for e < n && x3WordClassOf(t[e]) == x3WcSpace {
			e++
		}
		to[1] = e
	}
	return from, to
}

// z6wDoubleClick is the screen's double-click selection at x, y
// (hdtScreenState.selectAt).
func (st *hdtScreenState) z6wDoubleClick(x, y float32) (from, to [2]int) {
	at := st.under(x, y)
	if at[0] < 0 || at[0] >= len(st.rows) {
		return at, at
	}
	rw := st.rows[at[0]]
	px := x + st.scrollX - hdtPadX
	after := false
	if i := at[1]; i < len(rw.text) && i+1 < len(rw.xs) {
		after = px >= (rw.xs[i]+rw.xs[i+1])/2
	}
	rows := make([][]rune, len(st.rows))
	for k := range st.rows {
		rows[k] = st.rows[k].text
	}
	return z6wWordSpan(rows, at[0], at[1], after, runtime.GOOS == "windows")
}

// z6wWordAt is the word a click on the left half of rune i of the one
// row t takes (hdtWordAt; word-wise drags).
func z6wWordAt(t []rune, i int) (from, to int) {
	f, e := z6wWordSpan([][]rune{t}, 0, i, false, runtime.GOOS == "windows")
	if e[0] != 0 {
		return f[1], len(t)
	}
	return f[1], e[1]
}

// z6SelText is the text Chromium copies from rows r0..r1, rune c0 of r0
// to rune c1 of r1 (selText).
func z6SelText(rows []*hdtRow, r0, c0, r1, c1 int) string {
	var b []rune
	for i := r0; i <= r1 && i < len(rows); i++ {
		t := rows[i].text
		if i > r0 && (len(b) == 0 || b[len(b)-1] != '\n') {
			b = append(b, '\n')
		}
		from, to := 0, len(t)
		if i == r0 {
			from = min(c0, to)
		}
		if i == r1 {
			to = min(c1, to)
		}
		if to > from {
			b = append(b, t[from:to]...)
		}
	}
	return string(b)
}

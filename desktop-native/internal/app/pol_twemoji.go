package app

// Twemoji, as Electron draws emoji: twemoji.parse turns each emoji into
// the Twemoji SVG of its code points (img.twemoji: 1em square, 0.15em
// below the baseline). TwemojiIcon.tsx's places use polTwemoji: the proxy
// test's country flag in Settings > Network, the prompt apps' icons and
// the message reactions. Message text, which Electron's MessageContent
// parses once a reply has streamed, draws its emoji as inline objects of
// the Markdown (msgInlineEmoji), here while it streams too, so that the
// end of a reply changes nothing.
//
// The SVGs are bundled (pol_twemoji/twemoji.bin, all of jdecked/twemoji
// v17.0.3's assets/svg, built by scripts/gen_twemoji.py) instead of the
// CDN Electron loads them from: an index read on the first emoji, and
// blocks of about 64 KiB decoded as their emoji are first drawn. Twemoji's
// code is MIT (pol_twemoji/LICENSE); its graphics are CC-BY 4.0
// (pol_twemoji/LICENSE-GRAPHICS), Copyright 2014–2021 Twitter and other
// contributors, Copyright 2022–present Jason Sofonia & Justine De Caires,
// which THIRD_PARTY_NOTICES.md credits.

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// polTwLoc is where an SVG is: its block, and its bytes in the block
// decoded.
type polTwLoc struct {
	block, off, n int
}

var (
	polTwOnce   sync.Once
	polTwIndex  map[string]polTwLoc // "1f1fa-1f1f8" (no fe0f) → its SVG
	polTwBlocks [][]byte            // compressed
	polTwMu     sync.Mutex
	polTwSVGs   = map[string]*ui.SVG{} // parsed, nil when missing
	polTwCache  [4]polTwBlock          // the blocks decoded last
	polTwTick   int
)

type polTwBlock struct {
	i, used int
	data    []byte
}

func polTwLoad(b []byte) {
	polTwIndex = map[string]polTwLoc{}
	if !bytes.HasPrefix(b, []byte("TWB1")) {
		return
	}
	b = b[4:]
	next := func() int {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			b = nil
			return 0
		}
		b = b[n:]
		return int(v)
	}
	idxLen, nb := next(), next()
	sizes := make([]int, nb)
	for i := range sizes {
		sizes[i] = next()
	}
	if idxLen > len(b) {
		return
	}
	idx, err := io.ReadAll(flate.NewReader(bytes.NewReader(b[:idxLen])))
	if err != nil {
		return
	}
	b = b[idxLen:]
	blocks := make([][]byte, nb)
	for i, n := range sizes {
		if n > len(b) {
			return
		}
		blocks[i], b = b[:n], b[n:]
	}
	sc := bufio.NewScanner(bytes.NewReader(idx))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 4 {
			continue
		}
		bl, _ := strconv.Atoi(f[1])
		off, _ := strconv.Atoi(f[2])
		n, _ := strconv.Atoi(f[3])
		if bl < nb {
			polTwIndex[f[0]] = polTwLoc{bl, off, n}
		}
	}
	polTwBlocks = blocks
}

// polTwBlockData returns block i decoded, from the few decoded last when
// it is one of them. polTwMu is held.
func polTwBlockData(i int) []byte {
	polTwTick++
	lru := 0
	for k := range polTwCache {
		c := &polTwCache[k]
		if c.data != nil && c.i == i {
			c.used = polTwTick
			return c.data
		}
		if c.used < polTwCache[lru].used {
			lru = k
		}
	}
	data, err := io.ReadAll(flate.NewReader(bytes.NewReader(polTwBlocks[i])))
	if err != nil {
		return nil
	}
	polTwCache[lru] = polTwBlock{i: i, used: polTwTick, data: data}
	return data
}

// polTwCode is twemoji's grabTheRightIcon: the code points in lower hex
// joined by '-', without U+FE0F unless a ZWJ sequence needs it.
func polTwCode(emoji string) string {
	keepFE0F := strings.ContainsRune(emoji, 0x200d)
	var b strings.Builder
	for _, r := range emoji {
		if r == 0xfe0f && !keepFE0F {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteString(strconv.FormatInt(int64(r), 16))
	}
	return b.String()
}

// polTwKey is the key of emoji's SVG in the index: its code points in
// lower hex joined by '-', all U+FE0F left out (the files of a ZWJ
// sequence keep theirs, not always each one the text has).
func polTwKey(emoji string) string {
	var buf [64]byte
	b := buf[:0]
	for _, r := range emoji {
		if r == 0xfe0f {
			continue
		}
		if len(b) > 0 {
			b = append(b, '-')
		}
		b = strconv.AppendInt(b, int64(r), 16)
	}
	return string(b)
}

// polTwSVG returns the Twemoji SVG of emoji, a sequence whole, or nil
// when Twemoji has none.
func polTwSVG(emoji string) *ui.SVG {
	if emoji == "" {
		return nil
	}
	return polTwSVGKey(polTwKey(emoji))
}

func polTwSVGKey(key string) *ui.SVG {
	polTwMu.Lock()
	defer polTwMu.Unlock()
	if s, ok := polTwSVGs[key]; ok {
		return s
	}
	archive := polTwArchive()
	if archive == nil {
		return nil // the web's is on its way (bigfiles_js.go)
	}
	polTwOnce.Do(func() { polTwLoad(archive) })
	var s *ui.SVG
	if l, ok := polTwIndex[key]; ok {
		if data := polTwBlockData(l.block); l.off+l.n <= len(data) {
			s, _ = ui.ParseSVG(data[l.off : l.off+l.n])
		}
	}
	polTwSVGs[key] = s
	return s
}

// polTwemoji shows emoji as a size×size Twemoji (img.twemoji: 1em
// square), or as text in the system's emoji font when Twemoji lacks it.
func polTwemoji(c *ui.Context, emoji string, size float32) ui.Element {
	if s := polTwSVG(emoji); s != nil {
		return ui.Image(c, s).Size(size, size).Shrink(0)
	}
	return ui.Text(c, emoji).FontSize(size).LineHeight(1).MaxLines(1)
}

// polTwStart reports whether r may start a Twemoji sequence (but for a
// keycap's ASCII): CJK text and the rest of the BMP's scripts are out at
// a compare or two.
func polTwStart(r rune) bool {
	if r < 0xa9 || r >= 0x3300 && r < 0x1f000 || r > 0x1faff {
		return false
	}
	return unicode.Is(polTwStarts, r)
}

// polTwMod reports whether r extends the emoji before it: a variation
// selector, a skin tone, a tag (of a subdivision's flag) or a keycap.
func polTwMod(r rune) bool {
	return r == 0xfe0f || r >= 0x1f3fb && r <= 0x1f3ff || r >= 0xe0020 && r <= 0xe007f || r == 0x20e3
}

func polTwRI(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// polTwFind returns the first emoji of s that Twemoji draws, as
// twemoji.parse finds them: its bytes [start, end) and SVG. Text of ASCII
// alone costs a pass over its bytes; other text a compare or two a rune.
// An emoji Twemoji lacks, or one asked for as text (U+FE0E), stays text.
func polTwFind(s string) (start, end int, svg *ui.SVG, ok bool) {
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x80 {
			// A keycap: [#*0-9] U+FE0F? U+20E3.
			if (c >= '0' && c <= '9' || c == '#' || c == '*') && i+1 < len(s) && (s[i+1] == 0xe2 || s[i+1] == 0xef) {
				j := i + 1
				if strings.HasPrefix(s[j:], "\uFE0F") {
					j += 3
				}
				if strings.HasPrefix(s[j:], "\u20E3") {
					if sv := polTwSVGKey(strconv.FormatInt(int64(c), 16) + "-20e3"); sv != nil {
						return i, j + 3, sv, true
					}
				}
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if !polTwStart(r) {
			i += w
			continue
		}
		if z, sv := polTwSeq(s, i); sv != nil {
			return i, z, sv, true
		} else if z > i {
			i = z
		} else {
			i += w
		}
	}
	return 0, 0, nil, false
}

// polTwSeq reads the emoji sequence at s[i:], whose first rune may start
// one, and returns its end and SVG: the longest of its ZWJ prefixes
// Twemoji has. A sequence it has none of returns no SVG, and the end of
// what to leave as text (past a U+FE0E), or i.
func polTwSeq(s string, i int) (int, *ui.SVG) {
	r, w := utf8.DecodeRuneInString(s[i:])
	j := i + w
	if polTwRI(r) {
		// A flag is a pair of regional indicators; one alone has a letter.
		if r2, w2 := utf8.DecodeRuneInString(s[j:]); polTwRI(r2) {
			if sv := polTwSVG(s[i : j+w2]); sv != nil {
				return j + w2, sv
			}
		}
		return j, polTwSVG(s[i:j])
	}
	next, nw := utf8.DecodeRuneInString(s[j:])
	switch {
	case next == 0xfe0e:
		return j + nw, nil // text presentation
	case (r == 0xa9 || r == 0xae || r == 0x2122 || r == 0x265f) && next != 0xfe0f:
		// ©, ®, ™ and ♟ are text unless asked for as emoji, as twemoji's
		// expression has them.
		return i, nil
	}
	var ends [8]int
	n := 0
	for {
		for j < len(s) {
			r, w := utf8.DecodeRuneInString(s[j:])
			if !polTwMod(r) {
				break
			}
			j += w
		}
		if n < len(ends) {
			ends[n] = j
			n++
		}
		if !strings.HasPrefix(s[j:], "\u200D") {
			break
		}
		r, w := utf8.DecodeRuneInString(s[j+3:])
		if !polTwStart(r) {
			break
		}
		j += 3 + w
	}
	for k := n - 1; k >= 0; k-- {
		if sv := polTwSVG(s[i:ends[k]]); sv != nil {
			return ends[k], sv
		}
	}
	// A tone or keycap on an emoji that has none: the emoji alone, its
	// U+FE0F with it, and the rest after it on its own.
	base := i + w
	if next == 0xfe0f {
		base += nw
	}
	if base < ends[0] {
		if sv := polTwSVG(s[i:base]); sv != nil {
			return base, sv
		}
	}
	return i, nil
}

// msgInlineEmoji is markdown.Options.InlineEmoji: the first emoji of text
// Twemoji draws, as img.twemoji: 1em square, 0.15em below the baseline.
func msgInlineEmoji(text string, size float32) (start, end int, o markdown.InlineObject, ok bool) {
	start, end, svg, ok := polTwFind(text)
	if !ok {
		return 0, 0, o, false
	}
	return start, end, markdown.InlineObject{Width: size, Height: size * .85, Depth: size * .15,
		Draw: func(p *ui.Painter, r ui.Rect) { p.Image(svg, r, ui.Contain) }}, true
}

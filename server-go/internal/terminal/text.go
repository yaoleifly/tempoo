package terminal

import (
	"bytes"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// utf8Stream decodes PTY output the way node-pty's socket does
// (setEncoding('utf8'), a StringDecoder): a multi-byte character split
// across reads is held until it completes, ill-formed bytes become U+FFFD
// (WHATWG), and an empty result is no chunk at all.
type utf8Stream struct{ pending []byte }

// Decode returns the text of b (with whatever was held before it).
func (d *utf8Stream) Decode(b []byte) string {
	if len(d.pending) > 0 {
		b = append(append([]byte(nil), d.pending...), b...)
		d.pending = nil
	}
	if n := incompleteTail(b); n > 0 {
		d.pending = append([]byte(nil), b[len(b)-n:]...)
		b = b[:len(b)-n]
	}
	return jsonx.DecodeUTF8(b)
}

// End is decoder.end(): a held, never-completed character is one U+FFFD.
func (d *utf8Stream) End() string {
	if len(d.pending) == 0 {
		return ""
	}
	d.pending = nil
	return "�"
}

// incompleteTail is the length of a well-formed but unfinished UTF-8
// sequence at the end of b (0 when there is none).
func incompleteTail(b []byte) int {
	for k := 1; k <= 3 && k <= len(b); k++ {
		c := b[len(b)-k]
		if c >= 0x80 && c <= 0xBF {
			continue // a continuation byte: look further back for its lead
		}
		var need int
		lo, hi := byte(0x80), byte(0xBF)
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c == 0xE0:
			need, lo = 2, 0xA0
		case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
			need = 2
		case c == 0xED:
			need, hi = 2, 0x9F
		case c == 0xF0:
			need, lo = 3, 0x90
		case c >= 0xF1 && c <= 0xF3:
			need = 3
		case c == 0xF4:
			need, hi = 3, 0x8F
		default:
			return 0
		}
		if k-1 >= need {
			return 0 // complete: nothing to hold
		}
		for _, x := range b[len(b)-k+1:] {
			if x < lo || x > hi {
				return 0 // ill-formed: decoded (as U+FFFD) now
			}
			lo, hi = 0x80, 0xBF
		}
		return k
	}
	return 0
}

// scrollbackMax is SCROLLBACK_BUFFER_MAX_SIZE, in UTF-16 code units.
const scrollbackMax = 100_000

// scrollback is a session's replay buffer: JavaScript's
// `buf += data; if (buf.length > max) buf = buf.slice(-max)`. It is UTF-8
// plus, when a cut fell inside a surrogate pair, the pair's lone low half
// at the front in WTF-8 (ED B0..BF xx), which wtf8String writes as the
// "\udcxx" escape JSON.stringify gives a lone surrogate.
type scrollback struct {
	s     string
	units int // s.length in JavaScript

	marks []sizeMark // the grids it was written at, oldest first
}

// sizeMark says that the output from at (in UTF-16 units) on was written on
// a screen of that grid. A program that addresses rows by number, as ConPTY
// does for everything, can only be replayed on the screen it wrote to.
type sizeMark struct {
	at   int
	grid grid
}

// maxSizeMarks bounds the marks: dragging a window's edge makes one a step.
const maxSizeMarks = 64

// sized notes that what is appended from here on is written at g.
func (b *scrollback) sized(g grid) {
	if n := len(b.marks); n > 0 && b.marks[n-1].at == b.units {
		b.marks = b.marks[:n-1]
	}
	if n := len(b.marks); n > 0 && b.marks[n-1].grid == g {
		return
	}
	b.marks = append(b.marks, sizeMark{b.units, g})
	if n := len(b.marks) - maxSizeMarks; n > 0 {
		at := b.marks[0].at
		b.marks = append(b.marks[:0:0], b.marks[n:]...)
		b.marks[0].at = at
	}
}

// sizedPart is a stretch of the scrollback written at one grid.
type sizedPart struct {
	s    string
	grid grid
}

// parts cuts the scrollback where its grid changed. The stretches joined
// are b.s.
func (b *scrollback) parts() []sizedPart {
	var out []sizedPart
	rest, at := b.s, 0
	for i, m := range b.marks {
		cut := ""
		if i+1 < len(b.marks) {
			cut = sliceUnits(rest, b.marks[i+1].at-at)
			at = b.marks[i+1].at
		}
		if p := rest[:len(rest)-len(cut)]; p != "" {
			out = append(out, sizedPart{p, m.grid})
		}
		rest = cut
	}
	return out
}

func (b *scrollback) append(data string) {
	b.s += data
	b.units += utf16Len(data)
	if b.units > scrollbackMax {
		drop := b.units - scrollbackMax
		b.s, b.units = sliceUnits(b.s, drop), scrollbackMax
		first := 0
		for i := range b.marks {
			b.marks[i].at = max(b.marks[i].at-drop, 0)
			if b.marks[i].at == 0 {
				first = i
			}
		}
		b.marks = b.marks[first:]
	}
}

// isSurrogate reports a WTF-8 surrogate at s[i:].
func isSurrogate(s string, i int) bool {
	return i+2 < len(s) && s[i] == 0xED && s[i+1] >= 0xA0 && s[i+1] <= 0xBF && s[i+2] >= 0x80 && s[i+2] <= 0xBF
}

// utf16Len is a string's length in UTF-16 code units.
func utf16Len(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if isSurrogate(s, i) {
			n++
			i += 3
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
		i += size
	}
	return n
}

// sliceUnits drops the first drop UTF-16 code units of s.
func sliceUnits(s string, drop int) string {
	i := 0
	for drop > 0 && i < len(s) {
		if isSurrogate(s, i) {
			drop--
			i += 3
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r >= 0x10000 {
			if drop == 1 { // the cut splits the pair: its low half stays
				low := 0xDC00 + ((r - 0x10000) & 0x3FF)
				return string([]byte{0xE0 | byte(low>>12), 0x80 | byte((low>>6)&0x3F), 0x80 | byte(low&0x3F)}) + s[i+size:]
			}
			drop -= 2
		} else {
			drop--
		}
		i += size
	}
	return s[i:]
}

// wtf8String is a string that may hold WTF-8 surrogates (see scrollback);
// it marshals like JSON.stringify of the JavaScript string.
type wtf8String string

func (w wtf8String) MarshalJSON() ([]byte, error) {
	s := string(w)
	var b bytes.Buffer
	b.WriteByte('"')
	start := 0
	flush := func(end int) {
		if end > start {
			q := jsonx.Marshal(s[start:end])
			b.Write(q[1 : len(q)-1])
		}
	}
	for i := 0; i < len(s); {
		if isSurrogate(s, i) {
			flush(i)
			cp := rune(s[i]&0x0F)<<12 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F)
			const hex = "0123456789abcdef"
			b.WriteString(`\u`)
			b.WriteByte(hex[cp>>12&0xF])
			b.WriteByte(hex[cp>>8&0xF])
			b.WriteByte(hex[cp>>4&0xF])
			b.WriteByte(hex[cp&0xF])
			i += 3
			start = i
			continue
		}
		i++
	}
	flush(len(s))
	b.WriteByte('"')
	return b.Bytes(), nil
}

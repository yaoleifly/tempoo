package jsonx

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"strconv"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

var (
	ErrTrailing = errors.New("jsonx: unexpected data after the JSON value")
	// ErrMaxDepth is returned when a value nests deeper than maxDepth
	// (the same 10,000-container limit as encoding/json). Unchecked nesting
	// can overflow the goroutine stack, which is a fatal runtime error.
	ErrMaxDepth = errors.New("jsonx: maximum nesting depth exceeded")
)

var errSyntax = errors.New("jsonx: invalid JSON")

// maxDepth matches encoding/json's maxNestingDepth.
const maxDepth = 10000

// Parse decodes one JSON value (JSON.parse). It accepts what encoding/json
// accepts (including its 10,000-container nesting limit) and decodes strings
// as it does (invalid UTF-8 and unpaired surrogate escapes become U+FFFD),
// in one pass over data. Nesting past maxDepth returns ErrMaxDepth instead
// of recursing until the process's stack limit kills it.
//
// Nothing in the result points into data.
func Parse(data []byte) (any, error) {
	p := parser{s: data}
	defer p.done()
	p.ws()
	v, err := p.value(0)
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.i != len(p.s) {
		return nil, ErrTrailing
	}
	return v, nil
}

// ParseString is Parse of s, without the copy that []byte(s) makes.
func ParseString(s string) (any, error) {
	return Parse(unsafe.Slice(unsafe.StringData(s), len(s))) // only read
}

type parser struct {
	s []byte
	i int
	// Scratch stacks: an array's elements and an object's entries collect
	// here and are copied out at their exact size, instead of each slice
	// growing by doubling. Nested values push above their parent's.
	vals []any
	kvs  []kv
	esc  *[]byte // see str
}

func (p *parser) ws() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *parser) value(depth int) (any, error) {
	if p.i >= len(p.s) {
		return nil, errSyntax
	}
	switch c := p.s[p.i]; {
	case c == '{':
		if depth >= maxDepth {
			return nil, ErrMaxDepth
		}
		p.i++
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == '}' {
			p.i++
			return NewObject(), nil
		}
		base := len(p.kvs)
		for {
			if p.i >= len(p.s) || p.s[p.i] != '"' {
				return nil, errSyntax
			}
			k, err := p.str()
			if err != nil {
				return nil, err
			}
			p.ws()
			if p.i >= len(p.s) || p.s[p.i] != ':' {
				return nil, errSyntax
			}
			p.i++
			p.ws()
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			p.kvs = append(p.kvs, kv{k, v})
			p.ws()
			if p.i >= len(p.s) {
				return nil, errSyntax
			}
			switch p.s[p.i] {
			case ',':
				p.i++
				p.ws()
			case '}':
				p.i++
				o := newObjectFrom(p.kvs[base:])
				clear(p.kvs[base:])
				p.kvs = p.kvs[:base]
				return o, nil
			default:
				return nil, errSyntax
			}
		}
	case c == '[':
		if depth >= maxDepth {
			return nil, ErrMaxDepth
		}
		p.i++
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == ']' {
			p.i++
			return []any{}, nil
		}
		base := len(p.vals)
		for {
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			p.vals = append(p.vals, v)
			p.ws()
			if p.i >= len(p.s) {
				return nil, errSyntax
			}
			switch p.s[p.i] {
			case ',':
				p.i++
				p.ws()
			case ']':
				p.i++
				a := append([]any(nil), p.vals[base:]...)
				clear(p.vals[base:])
				p.vals = p.vals[:base]
				return a, nil
			default:
				return nil, errSyntax
			}
		}
	case c == '"':
		return p.str()
	case c == 't':
		return true, p.lit("true")
	case c == 'f':
		return false, p.lit("false")
	case c == 'n':
		return nil, p.lit("null")
	case c == '-' || '0' <= c && c <= '9':
		return p.num()
	}
	return nil, errSyntax
}

func (p *parser) lit(w string) error {
	if len(p.s)-p.i < len(w) || string(p.s[p.i:p.i+len(w)]) != w {
		return errSyntax
	}
	p.i += len(w)
	return nil
}

func digit(c byte) bool { return '0' <= c && c <= '9' }

func (p *parser) num() (any, error) {
	start := p.i
	s := p.s
	if s[p.i] == '-' {
		p.i++
	}
	switch {
	case p.i < len(s) && s[p.i] == '0':
		p.i++
	case p.i < len(s) && '1' <= s[p.i] && s[p.i] <= '9':
		for p.i < len(s) && digit(s[p.i]) {
			p.i++
		}
	default:
		return nil, errSyntax
	}
	if p.i < len(s) && s[p.i] == '.' {
		p.i++
		if p.i >= len(s) || !digit(s[p.i]) {
			return nil, errSyntax
		}
		for p.i < len(s) && digit(s[p.i]) {
			p.i++
		}
	}
	if p.i < len(s) && (s[p.i] == 'e' || s[p.i] == 'E') {
		p.i++
		if p.i < len(s) && (s[p.i] == '+' || s[p.i] == '-') {
			p.i++
		}
		if p.i >= len(s) || !digit(s[p.i]) {
			return nil, errSyntax
		}
		for p.i < len(s) && digit(s[p.i]) {
			p.i++
		}
	}
	f, err := strconv.ParseFloat(string(s[start:p.i]), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return nil, err
	}
	return f, nil // ErrRange: ±Inf or 0, as JS
}

// str reads the string at p.i (its opening quote), unquoted as
// encoding/json unquotes.
func (p *parser) str() (string, error) {
	s := p.s
	start := p.i + 1
	i, ascii := plain(s, start)
	if i >= len(s) {
		return "", errSyntax
	}
	if s[i] == '"' && (ascii || utf8.Valid(s[start:i])) {
		p.i = i + 1
		return string(s[start:i]), nil
	}
	// An escape, or bytes to replace: the text is put together in the
	// parser's scratch, then copied out at its size.
	if p.esc == nil {
		p.esc = escPool.Get().(*[]byte)
	}
	b := appendText((*p.esc)[:0], s[start:i], ascii)
	for {
		switch c := s[i]; {
		case c == '"':
			*p.esc = b
			p.i = i + 1
			return string(b), nil
		case c != '\\': // below 0x20
			return "", errSyntax
		}
		i++
		if i >= len(s) {
			return "", errSyntax
		}
		e := s[i]
		i++
		switch e {
		case '"', '\\', '/':
			b = append(b, e)
		case 'b':
			b = append(b, '\b')
		case 'f':
			b = append(b, '\f')
		case 'n':
			b = append(b, '\n')
		case 'r':
			b = append(b, '\r')
		case 't':
			b = append(b, '\t')
		case 'u':
			r, ok := hex4(s, i)
			if !ok {
				return "", errSyntax
			}
			i += 4
			if utf16.IsSurrogate(r) {
				// encoding/json: a following \uXXXX that pairs with
				// it is consumed; otherwise U+FFFD and the next
				// escape is read on its own.
				d := rune(unicode.ReplacementChar)
				if i+1 < len(s) && s[i] == '\\' && s[i+1] == 'u' {
					if r2, ok := hex4(s, i+2); ok {
						d = utf16.DecodeRune(r, r2)
					}
				}
				if d != unicode.ReplacementChar {
					i += 6
				}
				r = d
			}
			b = utf8.AppendRune(b, r)
		default:
			return "", errSyntax
		}
		if i < len(s) && s[i] == '\\' {
			continue // escapes often come in rows: "\n\t\t"
		}
		run := i
		if i, ascii = plain(s, i); i >= len(s) {
			return "", errSyntax
		}
		b = appendText(b, s[run:i], ascii)
	}
}

// escPool keeps the scratch strings with escapes are put together in.
var escPool = sync.Pool{New: func() any { return new([]byte) }}

// escKeep is the largest scratch kept for the next text.
const escKeep = 1 << 20

// done gives the scratch back.
func (p *parser) done() {
	if p.esc != nil && cap(*p.esc) <= escKeep {
		escPool.Put(p.esc)
	}
	p.esc = nil
}

// plain is where the run of ordinary bytes from s[i] ends: at a quote, a
// backslash, a byte below 0x20 or the end of s. ascii: all of it is ASCII.
func plain(s []byte, i int) (end int, ascii bool) {
	ascii = true
	for ; i+8 <= len(s); i += 8 {
		x := binary.LittleEndian.Uint64(s[i:])
		if m := specials(x); m != 0 {
			// The lowest mark is exact; a borrow only reaches bytes above it.
			at := bits.TrailingZeros64(m) &^ 7
			return i + at/8, ascii && x&swarHi&(1<<at-1) == 0
		}
		ascii = ascii && x&swarHi == 0
	}
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"', c == '\\', c < 0x20:
			return i, ascii
		case c >= utf8.RuneSelf:
			ascii = false
		}
	}
	return i, ascii
}

// appendText appends run, a U+FFFD for each byte of it that isn't UTF-8.
func appendText(b, run []byte, ascii bool) []byte {
	if ascii || utf8.Valid(run) {
		return append(b, run...)
	}
	for len(run) > 0 {
		r, size := utf8.DecodeRune(run)
		b = utf8.AppendRune(b, r)
		run = run[size:]
	}
	return b
}

func hex4(s []byte, i int) (rune, bool) {
	if i+4 > len(s) {
		return 0, false
	}
	var r rune
	for _, c := range s[i : i+4] {
		switch {
		case '0' <= c && c <= '9':
			c -= '0'
		case 'a' <= c && c <= 'f':
			c = c - 'a' + 10
		case 'A' <= c && c <= 'F':
			c = c - 'A' + 10
		default:
			return 0, false
		}
		r = r*16 + rune(c)
	}
	return r, true
}

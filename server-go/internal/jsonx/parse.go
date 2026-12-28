package jsonx

import (
	"errors"
	"strconv"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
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
func Parse(data []byte) (any, error) {
	p := parser{s: data}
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

type parser struct {
	s []byte
	i int
	// Scratch stacks: an array's elements and an object's entries collect
	// here and are copied out at their exact size, instead of each slice
	// growing by doubling. Nested values push above their parent's.
	vals []any
	kvs  []kv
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
	p.i++
	start := p.i
	s := p.s
	// Fast path: no escapes, valid UTF-8.
	ascii := true
	for p.i < len(s) {
		c := s[p.i]
		if c == '"' {
			seg := s[start:p.i]
			if ascii || utf8.Valid(seg) {
				p.i++
				return string(seg), nil
			}
			break
		}
		if c == '\\' {
			break
		}
		if c < 0x20 {
			return "", errSyntax
		}
		if c >= utf8.RuneSelf {
			ascii = false
		}
		p.i++
	}
	if p.i >= len(s) {
		return "", errSyntax
	}
	// Slow path, from the start of the string.
	b := make([]byte, 0, p.i-start+16)
	b = append(b, s[start:p.i]...)
	if !utf8.Valid(b) {
		b = b[:0]
		p.i = start
	}
	for p.i < len(s) {
		c := s[p.i]
		switch {
		case c == '"':
			p.i++
			return string(b), nil
		case c < 0x20:
			return "", errSyntax
		case c == '\\':
			p.i++
			if p.i >= len(s) {
				return "", errSyntax
			}
			e := s[p.i]
			p.i++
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
				r, ok := hex4(s, p.i)
				if !ok {
					return "", errSyntax
				}
				p.i += 4
				if utf16.IsSurrogate(r) {
					// encoding/json: a following \uXXXX that pairs with
					// it is consumed; otherwise U+FFFD and the next
					// escape is read on its own.
					if p.i+1 < len(s) && s[p.i] == '\\' && s[p.i+1] == 'u' {
						if r2, ok := hex4(s, p.i+2); ok {
							if d := utf16.DecodeRune(r, r2); d != unicode.ReplacementChar {
								p.i += 6
								b = utf8.AppendRune(b, d)
								continue
							}
						}
					}
					r = unicode.ReplacementChar
				}
				b = utf8.AppendRune(b, r)
			default:
				return "", errSyntax
			}
		case c < utf8.RuneSelf:
			b = append(b, c)
			p.i++
		default:
			r, size := utf8.DecodeRune(s[p.i:])
			if r == utf8.RuneError && size == 1 {
				b = utf8.AppendRune(b, unicode.ReplacementChar)
			} else {
				b = append(b, s[p.i:p.i+size]...)
			}
			p.i += size
		}
	}
	return "", errSyntax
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

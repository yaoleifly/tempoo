package hermes

// JS-semantics helpers shared by the policy / prototype-key port: a translator
// from the JS regex dialect the parser uses (non-unicode, optionally /i) to
// RE2, JS whitespace trimming, WTF-8 surrogate handling, value polIdentity for
// the JS `seen` sets, and JSON.stringify edge cases.

import (
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// polJsWSClassInner is JS's \s (WhiteSpace + LineTerminator) as RE2 class body.
const polJsWSClassInner = `\t\n\x0B\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

// polJsRegexp compiles a JS regex source (no lookarounds, no backreferences)
// into an equivalent RE2 regexp:
//   - \s / \S become JS's whitespace set (RE2's \s lacks \v and Unicode spaces);
//   - `.` excludes \n \r U+2028 U+2029 as in JS;
//   - with ignoreCase, ASCII letters outside classes become [xX] (RE2's (?i)
//     would also fold ſ and the Kelvin sign, which JS /i without u does not).
//     Classes are copied as written, so every class in a /i pattern must
//     already list both cases.
//
// RE2 picks the same leftmost-first match a backtracking engine does, so
// test / exec / match(/g) results agree for these patterns.
func polJsRegexp(src string, ignoreCase bool) *lazyre.Regexp {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\\' && i+1 < len(src) {
			n := src[i+1]
			i++
			switch {
			case n == 's' && inClass:
				b.WriteString(polJsWSClassInner)
			case n == 's':
				b.WriteString("[" + polJsWSClassInner + "]")
			case n == 'S' && !inClass:
				b.WriteString("[^" + polJsWSClassInner + "]")
			default:
				b.WriteByte('\\')
				b.WriteByte(n)
			}
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			b.WriteByte(c)
			continue
		}
		switch {
		case c == '[':
			inClass = true
			b.WriteByte(c)
			if i+1 < len(src) && src[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
		case c == '.':
			b.WriteString(`[^\n\r\x{2028}\x{2029}]`)
		case ignoreCase && c >= 'a' && c <= 'z':
			b.WriteString("[" + string(c) + string(c-32) + "]")
		case ignoreCase && c >= 'A' && c <= 'Z':
			b.WriteString("[" + string(c+32) + string(c) + "]")
		default:
			b.WriteByte(c)
		}
	}
	return lazyre.New(b.String())
}

// polJsEscapeRegExpCI is `escapeRegExp(value)` placed in a /i JS regex, written
// out for polJsRegexp: ASCII letters as [xX], other ASCII quoted, non-ASCII as
// its simple case-fold orbit (or literally when the orbit reaches ASCII, as
// JS /i never maps a non-ASCII char onto an ASCII one).
func polJsEscapeRegExpCI(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteString("[" + string(r) + string(r-32) + "]")
		case r >= 'A' && r <= 'Z':
			b.WriteString("[" + string(r+32) + string(r) + "]")
		case r < utf8.RuneSelf:
			b.WriteString(regexp.QuoteMeta(string(r)))
		default:
			orbit := []rune{r}
			ascii := false
			for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
				if f < utf8.RuneSelf {
					ascii = true
				}
				orbit = append(orbit, f)
			}
			if ascii || len(orbit) == 1 {
				b.WriteString(regexp.QuoteMeta(string(r)))
				continue
			}
			b.WriteByte('[')
			for _, o := range orbit {
				if strings.ContainsRune(`\]^-[`, o) {
					b.WriteByte('\\')
				}
				b.WriteRune(o)
			}
			b.WriteByte(']')
		}
	}
	return b.String()
}

// polIsJSSpaceAt reports whether the character starting at byte i is JS \s.
func polIsJSSpaceAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	if c < utf8.RuneSelf {
		return c == ' ' || (c >= '\t' && c <= '\r')
	}
	r, w := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && w == 1 {
		return false
	}
	return isJSSpace(r)
}

// polIsJSSpaceBefore reports whether the character ending just before byte i is
// JS \s, and its width.
func polIsJSSpaceBefore(s string, i int) (bool, int) {
	if i <= 0 || i > len(s) {
		return false, 0
	}
	r, w := utf8.DecodeLastRuneInString(s[:i])
	if r == utf8.RuneError && w == 1 {
		return false, 1
	}
	return isJSSpace(r), w
}

// polJsTrimStart is String.prototype.trimStart.
func polJsTrimStart(s string) string {
	i := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && w == 1) || !isJSSpace(r) {
			break
		}
		i += w
	}
	return s[i:]
}

// polJsTrimEnd is String.prototype.trimEnd.
func polJsTrimEnd(s string) string {
	j := len(s)
	for j > 0 {
		r, w := utf8.DecodeLastRuneInString(s[:j])
		if (r == utf8.RuneError && w == 1) || !isJSSpace(r) {
			break
		}
		j -= w
	}
	return s[:j]
}

// polJsTrim is String.prototype.trim.
func polJsTrim(s string) string { return polJsTrimEnd(polJsTrimStart(s)) }

// polCharAt is String.prototype.polCharAt over bytes ("" out of range).
func polCharAt(s string, i int) string {
	if i < 0 || i >= len(s) {
		return ""
	}
	return s[i : i+1]
}

// polByteAt is s[i] with 0 for out of range (JS undefined never equals an ASCII
// delimiter, and none of the scanners look for NUL).
func polByteAt(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

// polJsIndexOf is String.prototype.indexOf(sub, from).
func polJsIndexOf(s, sub string, from int) int {
	if from < 0 {
		from = 0
	}
	if from > len(s) {
		if sub == "" {
			return len(s)
		}
		return -1
	}
	i := strings.Index(s[from:], sub)
	if i < 0 {
		return -1
	}
	return from + i
}

// polJsLastIndexOf is String.prototype.lastIndexOf(sub, from).
func polJsLastIndexOf(s, sub string, from int) int {
	if from < 0 {
		from = 0
	}
	end := from + len(sub)
	if end > len(s) {
		end = len(s)
	}
	return strings.LastIndex(s[:end], sub)
}

// ---- WTF-8: JS strings may hold lone surrogates ----

// polAppendCodeUnit appends a UTF-16 code unit (or a code point) to b; lone
// surrogates are written as their 3-byte generalized-UTF-8 form, which no
// regex class used here matches except negated ones (as in JS).
func polAppendCodeUnit(b []byte, cp rune) []byte {
	if cp >= 0xD800 && cp <= 0xDFFF {
		return append(b, 0xED, byte(0x80|(cp>>6)&0x3F), byte(0x80|cp&0x3F))
	}
	return utf8.AppendRune(b, cp)
}

// polJoinSurrogates merges adjacent high+low WTF-8 surrogates into the UTF-8
// form of the code point, as JS does when such halves end up adjacent.
func polJoinSurrogates(s string) string {
	if !strings.Contains(s, "\xED") {
		return s
	}
	var out []byte
	last := 0
	for i := 0; i+5 < len(s); i++ {
		if s[i] == 0xED && s[i+1] >= 0xA0 && s[i+1] <= 0xAF && s[i+3] == 0xED && s[i+4] >= 0xB0 && s[i+4] <= 0xBF {
			hi := 0xD000 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F)
			lo := 0xD000 | rune(s[i+4]&0x3F)<<6 | rune(s[i+5]&0x3F)
			out = append(out, s[last:i]...)
			out = utf8.AppendRune(out, 0x10000+(hi-0xD800)<<10+(lo-0xDC00))
			i += 5
			last = i + 1
		}
	}
	if out == nil {
		return s
	}
	return string(append(out, s[last:]...))
}

// ---- values ----

func polIsRecord(v any) bool {
	o, ok := v.(*jsjson.Object)
	return ok && o != nil
}

func polAsRecord(v any) *jsjson.Object {
	o, _ := v.(*jsjson.Object)
	return o
}

func polAsArray(v any) ([]any, bool) {
	a, ok := v.([]any)
	return a, ok
}

// polProp is `record[key]` (undefined when absent / not a record).
func polProp(v any, key string) any {
	o := polAsRecord(v)
	if o == nil {
		return jsjson.Undefined
	}
	if x, ok := o.Get(key); ok {
		return x
	}
	return jsjson.Undefined
}

// polHasOwn is Object.polHasOwn(v, key) for records.
func polHasOwn(v any, key string) bool {
	o := polAsRecord(v)
	return o != nil && o.Has(key)
}

func polIsFalse(v any) bool { b, ok := v.(bool); return ok && !b }
func polIsTrue(v any) bool  { b, ok := v.(bool); return ok && b }

// polIdentity is the key for JS reference polIdentity in `seen` sets. Objects are
// pointers; non-empty arrays their backing array + length. Empty arrays and
// primitives have no polIdentity (nil): they are never put in a seen set, which
// only differs from JS when one empty array instance is shared.
func polIdentity(v any) any {
	switch t := v.(type) {
	case *jsjson.Object:
		if t != nil {
			return t
		}
	case []any:
		if len(t) > 0 {
			return polArrayIdentity{unsafe.SliceData(t), len(t)}
		}
	}
	return nil
}

type polArrayIdentity struct {
	p *any
	n int
}

type polSeenSet map[any]bool

func (s polSeenSet) has(v any) bool {
	id := polIdentity(v)
	return id != nil && s[id]
}

func (s polSeenSet) add(v any) {
	if id := polIdentity(v); id != nil {
		s[id] = true
	}
}

func (s polSeenSet) del(v any) {
	if id := polIdentity(v); id != nil {
		delete(s, id)
	}
}

func (s polSeenSet) clone() polSeenSet {
	c := make(polSeenSet, len(s))
	for k := range s {
		c[k] = true
	}
	return c
}

// polJsStringify is JSON.stringify(v); ok is false when JS returns undefined.
// -0 becomes 0 and non-finite numbers null, as in JS.
func polJsStringify(v any) (string, bool) {
	if jsjson.IsUndefined(v) {
		return "", false
	}
	return jsjson.MarshalString(polJsStringifyPrep(v)), true
}

func polJsStringifyPrep(v any) any {
	switch t := v.(type) {
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			return nil
		}
		if t == 0 {
			return 0.0
		}
	case []any:
		var out []any
		for i, x := range t {
			y := polJsStringifyPrep(x)
			if out == nil && !polSameShallow(x, y) {
				out = append(make([]any, 0, len(t)), t[:i]...)
			}
			if out != nil {
				out = append(out, y)
			}
		}
		if out != nil {
			return out
		}
	case *jsjson.Object:
		if t == nil {
			return nil
		}
		var out *jsjson.Object
		for _, k := range t.Keys() {
			x, _ := t.Get(k)
			y := polJsStringifyPrep(x)
			if out == nil && !polSameShallow(x, y) {
				out = t.Clone()
			}
			if out != nil {
				out.Set(k, y)
			}
		}
		if out != nil {
			return out
		}
	}
	return v
}

func polSameShallow(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && math.Float64bits(x) == math.Float64bits(y)
	case []any:
		y, ok := b.([]any)
		return ok && len(x) == len(y) && (len(x) == 0 || unsafe.SliceData(x) == unsafe.SliceData(y))
	case *jsjson.Object:
		y, ok := b.(*jsjson.Object)
		return ok && x == y
	}
	return true
}

// polLiteralJSONEqual is `JSON.stringify(a) === JSON.stringify(b)`.
func polLiteralJSONEqual(a, b any) bool {
	sa, oka := polJsStringify(a)
	sb, okb := polJsStringify(b)
	return oka == okb && sa == sb
}

// polUtf16Len is a JS string's .length.
func polUtf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

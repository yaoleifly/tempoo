package plan

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// indent2 is JSON.stringify(v, null, 2).
func indent2(v any) []byte {
	var b bytes.Buffer
	writeIndent(&b, v, "")
	return b.Bytes()
}

func writeIndent(b *bytes.Buffer, v any, cur string) {
	const step = "  "
	switch t := v.(type) {
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range t {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(cur + step)
			writeIndent(b, e, cur+step)
		}
		b.WriteString("\n" + cur + "]")
	case *jsonx.Object:
		keys := t.Keys()
		if len(keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(cur + step)
			b.Write(jsonx.Marshal(k))
			b.WriteString(": ")
			writeIndent(b, t.Val(k), cur+step)
		}
		b.WriteString("\n" + cur + "}")
	default:
		b.Write(jsonx.Marshal(v))
	}
}

// loneSurrogate finds a \uD800-\uDFFF escape. jsonx (Go strings) cannot
// keep a lone surrogate the way JSON.parse + JSON.stringify do, so a
// document with one is left to Node (paired escapes are rare enough to
// defer too).
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// decodeUTF8 is Node's fs.readFileSync(p, 'utf-8') text: a BOM is kept
// and each maximal invalid subsequence becomes one U+FFFD (WHATWG).
func decodeUTF8(p []byte) string {
	if utf8.Valid(p) {
		return string(p)
	}
	var b strings.Builder
	for i := 0; i < len(p); {
		r, n := utf8.DecodeRune(p[i:])
		if r != utf8.RuneError || n > 1 {
			b.WriteRune(r)
			i += n
			continue
		}
		// Invalid: consume the maximal subpart of a well-formed sequence.
		i += maximalSubpart(p[i:])
		b.WriteRune(utf8.RuneError)
	}
	return b.String()
}

// maximalSubpart is the length (≥1) of the longest prefix of p that is a
// prefix of some well-formed UTF-8 sequence (Unicode §3.9, D93b).
func maximalSubpart(p []byte) int {
	c := p[0]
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
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(p); k++ {
		x := p[n]
		if k > 0 {
			lo, hi = 0x80, 0xBF
		}
		if x < lo || x > hi {
			break
		}
		n++
	}
	return n
}

// jsLen is String.prototype.length (UTF-16 code units).
func jsLen(s string) int {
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

// jsSlice is s.slice(0, n) in UTF-16 units. A cut through a surrogate
// pair leaves a lone surrogate in JS; Go has no such string, so the half
// becomes U+FFFD (the JSON Node sends would carry "\ud83d").
func jsSlice(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

package jsonx

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Raw is JSON text that Marshal writes as it is. It holds only text for
// which Canonical is true, so writing it is writing Parse's value: a row's
// JSON column that goes straight into a response skips the parse and the
// re-encode (most of a message list's CPU).
type Raw string

// RawOf is s as a Raw when it is canonical, else Parse(s).
func RawOf(s string) (any, error) {
	if Canonical(s) {
		return Raw(s), nil
	}
	return Parse([]byte(s))
}

// Canonical reports whether s is exactly Marshal(Parse(s)): one JSON value
// with no whitespace, strings escaped only where JSON.stringify escapes,
// numbers in Number#toString form, and objects with no repeated key whose
// array-index keys come first, ascending (JS property order). It does not
// allocate for the text JSON.stringify writes; anything else is false and
// the caller parses.
func Canonical(s string) bool {
	c := canon{s: s}
	return c.value(0) && c.i == len(s)
}

type canon struct {
	s string
	i int
	// keys holds the raw key spans of the objects being read, nested ones
	// above their parent's, to find a repeated key.
	keys [][2]int
}

const (
	canonMaxDepth = 512
	canonMaxKeys  = 64 // a bigger object is checked by parsing it
)

func (c *canon) value(depth int) bool {
	if c.i >= len(c.s) || depth > canonMaxDepth {
		return false
	}
	switch b := c.s[c.i]; {
	case b == '{':
		return c.object(depth)
	case b == '[':
		c.i++
		if c.i < len(c.s) && c.s[c.i] == ']' {
			c.i++
			return true
		}
		for {
			if !c.value(depth + 1) {
				return false
			}
			if c.i >= len(c.s) {
				return false
			}
			switch c.s[c.i] {
			case ',':
				c.i++
			case ']':
				c.i++
				return true
			default:
				return false
			}
		}
	case b == '"':
		return c.str()
	case b == 't':
		return c.lit("true")
	case b == 'f':
		return c.lit("false")
	case b == 'n':
		return c.lit("null")
	case b == '-' || '0' <= b && b <= '9':
		return c.num()
	}
	return false
}

func (c *canon) object(depth int) bool {
	c.i++
	if c.i < len(c.s) && c.s[c.i] == '}' {
		c.i++
		return true
	}
	base := len(c.keys)
	defer func() { c.keys = c.keys[:base] }()
	named := false         // a non-index key was seen
	lastIndex := int64(-1) // the last array-index key
	for {
		if c.i >= len(c.s) || c.s[c.i] != '"' {
			return false
		}
		start := c.i
		if !c.str() {
			return false
		}
		k := c.s[start:c.i]
		if n, ok := arrayIndexKey(k); ok {
			if named || n <= lastIndex {
				return false // Parse would move it ahead or merge it
			}
			lastIndex = n
		} else {
			named = true
			// Canonical keys are equal exactly when their text is.
			for _, p := range c.keys[base:] {
				if c.s[p[0]:p[1]] == k {
					return false
				}
			}
			if len(c.keys)-base >= canonMaxKeys {
				return false
			}
			c.keys = append(c.keys, [2]int{start, c.i})
		}
		if c.i >= len(c.s) || c.s[c.i] != ':' {
			return false
		}
		c.i++
		if !c.value(depth + 1) {
			return false
		}
		if c.i >= len(c.s) {
			return false
		}
		switch c.s[c.i] {
		case ',':
			c.i++
		case '}':
			c.i++
			return true
		default:
			return false
		}
	}
}

// arrayIndexKey reports whether the quoted key k (no escapes: a canonical
// index key has none) names an array index, which a JS object orders
// first, ascending: "0" or a digit string without a leading zero below
// 2^32-1.
func arrayIndexKey(k string) (int64, bool) {
	d := k[1 : len(k)-1]
	if d == "" || len(d) > 10 || (len(d) > 1 && d[0] == '0') {
		return 0, false
	}
	var n int64
	for i := 0; i < len(d); i++ {
		if d[i] < '0' || d[i] > '9' {
			return 0, false
		}
		n = n*10 + int64(d[i]-'0')
	}
	return n, n < 1<<32-1
}

func (c *canon) lit(w string) bool {
	if len(c.s)-c.i < len(w) || c.s[c.i:c.i+len(w)] != w {
		return false
	}
	c.i += len(w)
	return true
}

// str reads a string whose escapes are exactly writeString's: \" \\ \b \f
// \n \r \t, and \u00xx (lowercase) for the other control characters; the
// rest is valid UTF-8 written as is.
func (c *canon) str() bool {
	c.i++
	s := c.s
	ascii := true
	start := c.i
	for c.i < len(s) {
		// Eight bytes at a time while none is '"', '\\' or a control
		// character; only a flagged word goes through the switch.
		for c.i+8 <= len(s) {
			x := uint64(s[c.i]) | uint64(s[c.i+1])<<8 | uint64(s[c.i+2])<<16 | uint64(s[c.i+3])<<24 |
				uint64(s[c.i+4])<<32 | uint64(s[c.i+5])<<40 | uint64(s[c.i+6])<<48 | uint64(s[c.i+7])<<56
			if special(x) {
				break
			}
			if x&swarHi != 0 {
				ascii = false
			}
			c.i += 8
		}
		if c.i >= len(s) {
			break
		}
		b := s[c.i]
		switch {
		case b == '"':
			if !ascii && !utf8.ValidString(s[start:c.i]) {
				return false
			}
			c.i++
			return true
		case b < 0x20:
			return false
		case b == '\\':
			if c.i+1 >= len(s) {
				return false
			}
			switch s[c.i+1] {
			case '"', '\\', 'b', 'f', 'n', 'r', 't':
				c.i += 2
			case 'u':
				if c.i+6 > len(s) || s[c.i+2] != '0' || s[c.i+3] != '0' {
					return false
				}
				h, l := s[c.i+4], s[c.i+5]
				if h != '0' && h != '1' {
					return false
				}
				v, ok := lowerHex(l)
				if !ok {
					return false
				}
				if h == '0' {
					switch v {
					case '\b', '\t', '\n', '\f', '\r':
						return false // written as \b \t \n \f \r
					}
				}
				c.i += 6
			default:
				return false // \/ and anything else
			}
		default:
			if b >= utf8.RuneSelf {
				ascii = false
			}
			c.i++
		}
	}
	return false
}

const (
	swarLo = 0x0101010101010101
	swarHi = 0x8080808080808080
)

// special reports whether a byte of x may be '"', '\\' or below 0x20
// (never a miss; a borrow can flag a byte that is none of them).
func special(x uint64) bool { return specials(x) != 0 }

// specials has the top bit set of each byte special means; the lowest one set
// is always such a byte, as a borrow only reaches the bytes above it.
func specials(x uint64) uint64 {
	q := x ^ (swarLo * '"')
	b := x ^ (swarLo * '\\')
	return ((x-swarLo*0x20)&^x | (q-swarLo)&^q | (b-swarLo)&^b) & swarHi
}

func lowerHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'a' <= b && b <= 'f':
		return b - 'a' + 10, true
	}
	return 0, false
}

// num reads a number that FormatNumber writes the same way: a plain
// integer of at most 15 digits is (exact in a float64, written in full);
// anything else is formatted and compared.
func (c *canon) num() bool {
	start := c.i
	s := c.s
	if s[c.i] == '-' {
		c.i++
	}
	digits := c.i
	for c.i < len(s) && '0' <= s[c.i] && s[c.i] <= '9' {
		c.i++
	}
	n := c.i - digits
	if n == 0 || (n > 1 && s[digits] == '0') {
		return false
	}
	simple := true
	if c.i < len(s) && s[c.i] == '.' {
		simple = false
		c.i++
		f := c.i
		for c.i < len(s) && '0' <= s[c.i] && s[c.i] <= '9' {
			c.i++
		}
		if c.i == f {
			return false
		}
	}
	if c.i < len(s) && (s[c.i] == 'e' || s[c.i] == 'E') {
		simple = false
		c.i++
		if c.i < len(s) && (s[c.i] == '+' || s[c.i] == '-') {
			c.i++
		}
		f := c.i
		for c.i < len(s) && '0' <= s[c.i] && s[c.i] <= '9' {
			c.i++
		}
		if c.i == f {
			return false
		}
	}
	text := s[start:c.i]
	if simple && n <= 15 {
		return text != "-0"
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return false
	}
	return FormatNumber(f) == text
}

// RawField is the top-level key k of the canonical object r, parsed (nil,
// false when r is not an object or has no k).
func RawField(r Raw, k string) (any, bool) {
	s := string(r)
	if len(s) < 2 || s[0] != '{' {
		return nil, false
	}
	want := MarshalString(k)
	// A canonical key is written as want and followed by ':'; text with no
	// such run has no such key at any depth, so skip the walk (most lookups
	// miss, and the walk reads the whole object).
	if !strings.Contains(s, want+":") {
		return nil, false
	}
	c := canon{s: s, i: 1}
	if s[1] == '}' {
		return nil, false
	}
	for {
		start := c.i
		if !c.str() {
			return nil, false
		}
		key := s[start:c.i]
		c.i++ // ':'
		vs := c.i
		if !c.skip() {
			return nil, false
		}
		if key == want {
			v, err := Parse([]byte(s[vs:c.i]))
			return v, err == nil
		}
		if c.i >= len(s) || s[c.i] != ',' {
			return nil, false
		}
		c.i++
	}
}

// skip moves past the canonical value at c.i.
func (c *canon) skip() bool {
	depth := 0
	for c.i < len(c.s) {
		switch c.s[c.i] {
		case '"':
			if !c.str() {
				return false
			}
		case '{', '[':
			depth++
			c.i++
		case '}', ']':
			depth--
			c.i++
		default:
			c.i++
		}
		if depth == 0 && c.i < len(c.s) && (c.s[c.i] == ',' || c.s[c.i] == '}' || c.s[c.i] == ']') {
			return true
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0
}

package turns

// G30: BashOutput's filter in Go. Node's "filter" bash op compiles
// `new RegExp(filter, 'i')` and keeps the lines of each text it tests true
// on; a Node-less turn asking for it woke Node. bashFilterGo does it when the
// pattern translates to an RE2 regexp matching the same lines: a JS regex
// without the u flag, so ASCII letters fold by case (non-ASCII ones do too,
// hence a pattern with them is Node's), `.` and the classes count UTF-16 code
// units (a text with astral characters is Node's when the pattern can match
// one), and Annex B's lenient syntax. Anything else (lookarounds, named
// groups, backreferences, legacy octal, \u, \c, a pattern RE2 refuses, a JS
// syntax error) is left to Node, which also words the error. Kill switch
// ALMA_NODE_BASH_FILTER=1.

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// filterWS is JS's \s (WhiteSpace + LineTerminator), as code point ranges.
var filterWS = [][2]rune{{0x09, 0x0D}, {0x20, 0x20}, {0xA0, 0xA0}, {0x1680, 0x1680}, {0x2000, 0x200A},
	{0x2028, 0x2029}, {0x202F, 0x202F}, {0x205F, 0x205F}, {0x3000, 0x3000}, {0xFEFF, 0xFEFF}}

// filterWSClass and filterNotWSClass are \s and \S as RE2 class bodies.
var filterWSClass, filterNotWSClass = func() (string, string) {
	var in, out strings.Builder
	next := rune(0)
	for _, r := range filterWS {
		in.WriteString(classRange(r[0], r[1]))
		if r[0] > next {
			out.WriteString(classRange(next, r[0]-1))
		}
		next = r[1] + 1
	}
	out.WriteString(classRange(next, utf8.MaxRune))
	return in.String(), out.String()
}()

func classRange(lo, hi rune) string {
	if lo == hi {
		return fmt.Sprintf(`\x{%X}`, lo)
	}
	return fmt.Sprintf(`\x{%X}-\x{%X}`, lo, hi)
}

// jsDot is JS's `.`: anything but a line terminator.
const jsDot = `[^\n\r\x{2028}\x{2029}]`

// bashFilterGo is Node's filter op on texts; ok=false leaves it to Node.
func bashFilterGo(filter string, texts ...string) (out []string, ok bool) {
	if os.Getenv("ALMA_NODE_BASH_FILTER") == "1" {
		return nil, false
	}
	re, wide, ok := jsFilterRegexp(filter)
	if !ok {
		return nil, false
	}
	out = make([]string, len(texts))
	for i, text := range texts {
		if !utf8.ValidString(text) {
			return nil, false // Node gets U+FFFDs in its place
		}
		if wide && strings.IndexFunc(text, func(r rune) bool { return r > 0xFFFF }) >= 0 {
			return nil, false // two code units to JS
		}
		lines := strings.Split(text, "\n")
		kept := lines[:0]
		for _, l := range lines {
			if re.MatchString(l) {
				kept = append(kept, l)
			}
		}
		out[i] = strings.Join(kept, "\n")
	}
	return out, true
}

// jsFilterRegexp translates the JS source (flags 'i', no 'u') to RE2. wide:
// the pattern can match a non-ASCII character (`.`, a negated class, \S \W
// \D), whose count differs for an astral one. ok=false: Node's.
func jsFilterRegexp(src string) (re *regexp.Regexp, wide, ok bool) {
	var b strings.Builder
	canRepeat := false // an atom precedes: a quantifier may follow
	for i := 0; i < len(src); {
		c := src[i]
		if c >= utf8.RuneSelf {
			return nil, false, false
		}
		switch c {
		case '\\':
			if i+1 >= len(src) {
				return nil, false, false
			}
			n := src[i+1]
			i += 2
			switch n {
			case 'b', 'B':
				b.WriteByte('\\')
				b.WriteByte(n)
				canRepeat = false
				continue
			case 'd', 'w':
				b.WriteByte('\\')
				b.WriteByte(n)
			case 'D', 'W':
				b.WriteByte('\\')
				b.WriteByte(n)
				wide = true
			case 's':
				b.WriteString("[" + filterWSClass + "]")
			case 'S':
				b.WriteString("[" + filterNotWSClass + "]")
				wide = true
			default:
				ch, used, ok := jsCharEscape(src[i:], n)
				if !ok {
					return nil, false, false
				}
				i += used
				writeFolded(&b, ch)
			}
			canRepeat = true
		case '.':
			b.WriteString(jsDot)
			wide = true
			canRepeat = true
			i++
		case '[':
			cls, used, w, ok := jsClass(src[i:])
			if !ok {
				return nil, false, false
			}
			b.WriteString(cls)
			wide = wide || w
			canRepeat = true
			i += used
		case '(':
			if strings.HasPrefix(src[i:], "(?") {
				if !strings.HasPrefix(src[i:], "(?:") {
					return nil, false, false
				}
				b.WriteString("(?:")
				i += 3
			} else {
				b.WriteByte('(')
				i++
			}
			canRepeat = false
		case ')':
			b.WriteByte(')')
			canRepeat = true
			i++
		case '|', '^', '$':
			b.WriteByte(c)
			canRepeat = false
			i++
		case '*', '+', '?':
			if !canRepeat {
				return nil, false, false
			}
			b.WriteByte(c)
			i++
			if i < len(src) && src[i] == '?' {
				b.WriteByte('?')
				i++
			}
			canRepeat = false
		case '{':
			if q := jsBraceQuant(src[i:]); q != "" {
				if !canRepeat {
					return nil, false, false
				}
				b.WriteString(q)
				i += len(q)
				if i < len(src) && src[i] == '?' {
					b.WriteByte('?')
					i++
				}
				canRepeat = false
				continue
			}
			b.WriteString(`\{`)
			canRepeat = true
			i++
		default:
			writeFolded(&b, c)
			canRepeat = true
			i++
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, false, false
	}
	return re, wide, true
}

// jsBraceQuant is the {n}, {n,} or {n,m} quantifier src opens with, "" if
// the brace is a literal (Annex B). Counts past RE2's 1000 are Node's.
var braceQuantRe = lazyre.New(`^\{([0-9]+)(,([0-9]*))?\}`)

func jsBraceQuant(src string) string {
	m := braceQuantRe.FindStringSubmatch(src)
	if m == nil {
		return ""
	}
	return m[0]
}

// jsCharEscape reads the character escape \n (n the byte after the
// backslash; rest what follows it): its character and the bytes of rest it
// used. ok=false for what Go does not take on: \u, \c, \k, backreferences
// and legacy octal, \x past ASCII (its /i folding is not ASCII's).
func jsCharEscape(rest string, n byte) (ch byte, used int, ok bool) {
	switch n {
	case 't':
		return '\t', 0, true
	case 'n':
		return '\n', 0, true
	case 'r':
		return '\r', 0, true
	case 'f':
		return '\f', 0, true
	case 'v':
		return '\v', 0, true
	case '0':
		if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return 0, 0, false
		}
		return 0, 0, true
	case 'x':
		if len(rest) < 2 || !isHex(rest[0]) || !isHex(rest[1]) {
			return 0, 0, false
		}
		v := hexVal(rest[0])<<4 | hexVal(rest[1])
		if v >= utf8.RuneSelf {
			return 0, 0, false
		}
		return v, 2, true
	case 'u', 'c', 'k':
		return 0, 0, false
	}
	if n >= '1' && n <= '9' || n >= utf8.RuneSelf {
		return 0, 0, false
	}
	return n, 0, true // an identity escape: the character itself
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// otherCase is an ASCII letter's other case, 0 for anything else.
func otherCase(c byte) byte {
	switch {
	case c >= 'a' && c <= 'z':
		return c - 32
	case c >= 'A' && c <= 'Z':
		return c + 32
	}
	return 0
}

// writeFolded writes the ASCII character c as RE2, both cases of a letter.
func writeFolded(b *strings.Builder, c byte) {
	if o := otherCase(c); o != 0 {
		b.WriteString("[" + string(c) + string(o) + "]")
		return
	}
	fmt.Fprintf(b, `\x{%X}`, c)
}

// jsClass translates the class src opens with: its RE2 form, the bytes it
// used, and whether it can match a non-ASCII character. Letters get both
// cases; [] matches nothing and [^] anything, as in JS.
func jsClass(src string) (cls string, used int, wide, ok bool) {
	i := 1
	neg := false
	if i < len(src) && src[i] == '^' {
		neg = true
		i++
	}
	var set [utf8.RuneSelf]bool
	var extra strings.Builder // \d \w \s and their negations
	// atom reads one class atom: a character (isChar) or a class escape.
	atom := func() (ch byte, isChar, good bool) {
		c := src[i]
		if c >= utf8.RuneSelf {
			return 0, false, false
		}
		if c != '\\' {
			i++
			return c, true, true
		}
		if i+1 >= len(src) {
			return 0, false, false
		}
		n := src[i+1]
		i += 2
		switch n {
		case 'd', 'w':
			extra.WriteString(`\` + string(n))
			return 0, false, true
		case 'D', 'W':
			extra.WriteString(`\` + string(n))
			wide = true
			return 0, false, true
		case 's':
			extra.WriteString(filterWSClass)
			return 0, false, true
		case 'S':
			extra.WriteString(filterNotWSClass)
			wide = true
			return 0, false, true
		case 'b':
			return '\b', true, true
		case '-':
			return '-', true, true
		}
		ch, u, good := jsCharEscape(src[i:], n)
		i += u
		return ch, good, good
	}
	for {
		if i >= len(src) {
			return "", 0, false, false // unterminated
		}
		if src[i] == ']' {
			i++
			break
		}
		lo, loChar, good := atom()
		if !good {
			return "", 0, false, false
		}
		if loChar && i+1 < len(src) && src[i] == '-' && src[i+1] != ']' {
			i++
			hi, hiChar, good := atom()
			if !good || !hiChar || hi < lo {
				return "", 0, false, false // Annex B's literal '-' after an escape, or a SyntaxError
			}
			for c := int(lo); c <= int(hi); c++ {
				set[c] = true
			}
			continue
		}
		if !loChar && i+1 < len(src) && src[i] == '-' && src[i+1] != ']' {
			return "", 0, false, false
		}
		if loChar {
			set[lo] = true
		}
	}
	var body strings.Builder
	for c := 0; c < utf8.RuneSelf; c++ {
		if set[c] {
			if o := otherCase(byte(c)); o != 0 {
				set[o] = true
			}
		}
	}
	for c := 0; c < utf8.RuneSelf; c++ {
		if set[c] {
			fmt.Fprintf(&body, `\x{%X}`, c)
		}
	}
	body.WriteString(extra.String())
	all := `\x{0}-\x{10FFFF}`
	switch {
	case body.Len() == 0 && neg:
		return "[" + all + "]", i, true, true
	case body.Len() == 0:
		return "[^" + all + "]", i, false, true
	case neg:
		return "[^" + body.String() + "]", i, true, true
	}
	return "[" + body.String() + "]", i, wide, true
}

package app

// TeX math laid out natively, as KaTeX lays it out in the Electron reply
// (Streamdown: remark-math + rehype-katex, .katex at 1.21em): KaTeX's own
// fonts and per-character metrics (messages_md_mathdata_gen.go), its
// spacing between atoms and its rules for fractions, scripts, radicals,
// delimiters, large operators, accents and arrays. Math it cannot read,
// an unknown command or unbalanced braces, shows as its TeX in the code
// font, as math does without a renderer.

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var (
	//go:embed messages_md_fonts/KaTeX_Main-Regular.ttf
	katexMainRegular []byte
	//go:embed messages_md_fonts/KaTeX_Main-Bold.ttf
	katexMainBold []byte
	//go:embed messages_md_fonts/KaTeX_Main-Italic.ttf
	katexMainItalic []byte
	//go:embed messages_md_fonts/KaTeX_Math-Italic.ttf
	katexMathItalic []byte
	//go:embed messages_md_fonts/KaTeX_AMS-Regular.ttf
	katexAMS []byte
	//go:embed messages_md_fonts/KaTeX_Caligraphic-Regular.ttf
	katexCal []byte
	//go:embed messages_md_fonts/KaTeX_Fraktur-Regular.ttf
	katexFrak []byte
	//go:embed messages_md_fonts/KaTeX_Size1-Regular.ttf
	katexSize1 []byte
	//go:embed messages_md_fonts/KaTeX_Size2-Regular.ttf
	katexSize2 []byte
	//go:embed messages_md_fonts/KaTeX_Size3-Regular.ttf
	katexSize3 []byte
	//go:embed messages_md_fonts/KaTeX_Size4-Regular.ttf
	katexSize4 []byte

	mathFontsOnce sync.Once
)

// mathFamily is the family a KaTeX font registers as.
func mathFamily(font string) string { return "KaTeX " + font }

func mathRegisterFonts() {
	mathFontsOnce.Do(func() {
		for name, data := range map[string][]byte{
			"Main-Regular": katexMainRegular, "Main-Bold": katexMainBold, "Main-Italic": katexMainItalic,
			"Math-Italic": katexMathItalic, "AMS-Regular": katexAMS, "Caligraphic-Regular": katexCal, "Fraktur-Regular": katexFrak,
			"Size1-Regular": katexSize1, "Size2-Regular": katexSize2, "Size3-Regular": katexSize3, "Size4-Regular": katexSize4,
		} {
			_ = ui.RegisterFont(data, mathFamily(name))
		}
	})
}

// mathSym is a KaTeX symbol: its font (main or ams), group and character.
type mathSym struct {
	font, group string
	ch          rune
}

// KaTeX's sigma values (fontMetrics.js, textstyle), in em.
const (
	mxHeight    = 0.431
	mAxis       = 0.25
	mRule       = 0.04
	mNum1       = 0.677
	mNum2       = 0.394
	mNum3       = 0.444
	mDenom1     = 0.686
	mDenom2     = 0.345
	mSup1       = 0.413
	mSup2       = 0.363
	mSub1       = 0.15
	mSub2       = 0.247
	mSupDrop    = 0.386
	mSubDrop    = 0.05
	mDelim1     = 2.39
	mDelim2     = 1.01
	mBigOp1     = 0.111
	mBigOp2     = 0.167
	mBigOp3     = 0.2
	mBigOp4     = 0.6
	mBigOp5     = 0.1
	mNullDelim  = 0.12
	mScriptSp   = 0.05
	mArraySkip  = 1.2
	mMu         = 1.0 / 18
	mKaTeXScale = 1.21 // .katex { font-size: 1.21em }
)

// ---- parsing ----

type mKind int

const (
	mkSym mKind = iota
	mkGroup
	mkFrac
	mkSupSub
	mkSqrt
	mkLeftRight
	mkAccent
	mkOverline
	mkUnderline
	mkOp
	mkText
	mkSpace
	mkArray
	mkStyle
	mkColor
	mkBig
	mkMiddle  // \middle's delimiter, as tall as its \left and \right
	mkBoxed   // \boxed: base in a frame
	mkPhantom // \phantom: base's room, nothing drawn; text "h" or "v" keeps one direction
	mkStack   // \overset, \underset, \stackrel: a over base, b under it
	mkBrace   // \overbrace, \underbrace (bar tells over); scripts go above or below
	mkXArrow  // \xrightarrow and kin: text the arrow; a above, b below
	mkCancel  // \cancel and kin (text): base struck through
)

func init() {
	mathMetrics["Fraktur-Regular"] = mathFrakturMetrics
}

// mNode is a node of parsed math.
type mNode struct {
	kind    mKind
	ch      rune
	font    string // a sym's or a text's KaTeX font
	class   string // ord, op, bin, rel, open, close, punct, inner
	text    string // a named operator's or a text's characters; an accent's name
	kids    []*mNode
	a, b    *mNode // frac num, den; supsub sup, sub; sqrt index
	base    *mNode
	limits  int // an op's: -1 \nolimits, 1 \limits, 0 its default
	dlim    bool
	bar     bool
	l, r    rune
	size    float32 // a space's, in em; a \big delimiter's height in em
	style   int     // a \displaystyle switch's, or a fraction's forced style; -1 none
	rows    [][][]*mNode
	align   string
	colsep  float32
	jot     float32
	stretch float32 // an array's \arraystretch; 0 is 1
	color   ui.Color
}

type mParser struct {
	toks []string
	i    int
	err  bool
	font string // \mathrm and the like: rm bf it bb cal sf tt
}

func mathIsLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func mathIsSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// mathTokens cuts TeX into tokens: control words (the spaces after them
// dropped), control symbols, runs of spaces as one " ", and characters.
func mathTokens(s string) []string {
	var t []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			j := i + 1
			for j < len(s) && mathIsLetter(s[j]) {
				j++
			}
			word := j > i+1
			if !word && j < len(s) {
				_, n := utf8.DecodeRuneInString(s[j:])
				j += n
			}
			t = append(t, s[i:j])
			if word {
				for j < len(s) && mathIsSpace(s[j]) {
					j++
				}
			}
			i = j
		case mathIsSpace(c):
			for i < len(s) && mathIsSpace(s[i]) {
				i++
			}
			t = append(t, " ")
		case c == '%' && !strings.Contains(s[i:], "\n"):
			// A comment that runs to the end of the formula is, as a model
			// writes it, a percent sign it forgot to escape ($50%$, or
			// $p = 5% \times n$): taken for a comment it ate the rest of
			// the formula, which then could not be read at all (T3Code
			// #29511). Only a % with a line after it comments.
			t = append(t, `\%`)
			i++
		case c == '%': // a comment, to the end of its line
			for i < len(s) && s[i] != '\n' {
				i++
			}
		default:
			_, n := utf8.DecodeRuneInString(s[i:])
			t = append(t, s[i:i+n])
			i += n
		}
	}
	return t
}

// mathParse parses TeX, reporting false for what it cannot read.
func mathParse(tex string) (*mNode, bool) {
	p := &mParser{toks: mathTokens(tex)}
	rows := p.rows(func(t string) bool { return false })
	if p.err || p.i < len(p.toks) {
		return nil, false
	}
	if len(rows) > 1 { // \\ outside an environment breaks lines, centered
		return &mNode{kind: mkArray, rows: rows, align: "c", style: 0, jot: 0}, true
	}
	if len(rows) == 0 || len(rows[0]) == 0 {
		return &mNode{kind: mkGroup}, true
	}
	if len(rows[0]) > 1 { // & outside an environment
		return nil, false
	}
	return &mNode{kind: mkGroup, kids: rows[0][0]}, true
}

func (p *mParser) peek() string {
	for p.i < len(p.toks) && p.toks[p.i] == " " {
		p.i++
	}
	if p.i >= len(p.toks) {
		return ""
	}
	return p.toks[p.i]
}

func (p *mParser) expect(t string) {
	if p.peek() != t {
		p.err = true
		return
	}
	p.i++
}

// rows parses rows of cells, split at \\ and &, to a stop.
func (p *mParser) rows(stop func(string) bool) [][][]*mNode {
	var rows [][][]*mNode
	var row [][]*mNode
	for !p.err {
		cell := p.list(func(t string) bool { return t == "&" || t == `\\` || t == `\cr` || stop(t) })
		row = append(row, cell)
		t := p.peek()
		switch t {
		case "&":
			p.i++
			continue
		case `\\`, `\cr`:
			p.i++
			if p.peek() == "[" { // \\[4pt]
				for p.i < len(p.toks) && p.toks[p.i] != "]" {
					p.i++
				}
				p.i++
			}
			rows = append(rows, row)
			row = nil
			if s := p.peek(); s == "" || stop(s) {
				return rows
			}
			continue
		}
		break
	}
	if len(row) > 0 && !(len(row) == 1 && len(row[0]) == 0 && len(rows) > 0) {
		rows = append(rows, row)
	}
	return rows
}

// list parses atoms to a stop, which it leaves.
func (p *mParser) list(stop func(string) bool) []*mNode {
	var out []*mNode
	for !p.err && p.i < len(p.toks) {
		t := p.toks[p.i]
		if t == " " {
			p.i++
			continue
		}
		if t == "}" || stop(t) {
			break
		}
		switch t {
		case "^", "_", "'":
			p.i++
			var base *mNode
			if n := len(out); n > 0 && out[n-1].kind != mkStyle && out[n-1].kind != mkSpace {
				base = out[n-1]
				out = out[:n-1]
			} else {
				base = &mNode{kind: mkGroup}
			}
			ss := base
			if base.kind != mkSupSub {
				ss = &mNode{kind: mkSupSub, base: base}
			}
			var arg *mNode
			if t == "'" {
				arg = &mNode{kind: mkSym, ch: 0x2032, font: "Main-Regular", class: "ord"}
				for p.i < len(p.toks) && p.toks[p.i] == "'" {
					p.i++
					arg = &mNode{kind: mkGroup, kids: []*mNode{arg, {kind: mkSym, ch: 0x2032, font: "Main-Regular", class: "ord"}}}
				}
			} else {
				arg = p.arg()
			}
			if t == "_" {
				if ss.b != nil {
					p.err = true
				}
				ss.b = arg
			} else if ss.a != nil {
				ss.a = &mNode{kind: mkGroup, kids: []*mNode{ss.a, arg}}
			} else {
				ss.a = arg
			}
			out = append(out, ss)
			continue
		case `\limits`, `\nolimits`:
			p.i++
			if n := len(out); n > 0 && out[n-1].kind == mkOp {
				out[n-1].limits = map[bool]int{true: 1, false: -1}[t == `\limits`]
			}
			continue
		case `\hline`, `\hdashline`, `\nonumber`, `\notag`, `\allowbreak`, `\nobreak`, `\relax`:
			// Rules between an array's rows are left out; the rest
			// draw nothing.
			p.i++
			continue
		case `\over`, `\choose`, `\atop`, `\brack`, `\brace`:
			// Infix: what came before over what comes after, to the
			// group's end.
			p.i++
			num := &mNode{kind: mkGroup, kids: out}
			den := &mNode{kind: mkGroup, kids: p.list(stop)}
			f := &mNode{kind: mkFrac, a: num, b: den, bar: t == `\over`, style: -1}
			switch t {
			case `\choose`:
				f.l, f.r = '(', ')'
			case `\brack`:
				f.l, f.r = '[', ']'
			case `\brace`:
				f.l, f.r = '{', '}'
			}
			return []*mNode{f}
		}
		if n := p.atom(); n != nil {
			out = append(out, n)
		}
	}
	return out
}

// arg parses a command's argument: a group or one token.
func (p *mParser) arg() *mNode {
	t := p.peek()
	switch t {
	case "":
		p.err = true
		return &mNode{kind: mkGroup}
	case "{":
		p.i++
		kids := p.list(func(string) bool { return false })
		p.expect("}")
		return &mNode{kind: mkGroup, kids: kids}
	}
	n := p.atom()
	if n == nil {
		return &mNode{kind: mkGroup}
	}
	return n
}

// rawArg reads a braced argument's text as written, for \text and names.
func (p *mParser) rawArg() string {
	if p.peek() != "{" {
		if t := p.peek(); t != "" {
			p.i++
			return t
		}
		p.err = true
		return ""
	}
	p.i++
	var b strings.Builder
	depth := 0
	for p.i < len(p.toks) {
		t := p.toks[p.i]
		p.i++
		switch {
		case t == "{":
			depth++
		case t == "}":
			if depth == 0 {
				return b.String()
			}
			depth--
		case len(t) == 2 && t[0] == '\\' && strings.ContainsAny(t[1:], "{}$%&#_ "):
			b.WriteString(t[1:])
		case t == `\\`:
			b.WriteByte(' ')
		case len(t) > 1 && t[0] == '\\':
			if s, ok := mathSymbols[t]; ok {
				b.WriteRune(s.ch)
			} else {
				b.WriteString(t)
			}
		case t == "~":
			b.WriteRune(0xa0)
		default:
			b.WriteString(t)
		}
	}
	p.err = true
	return b.String()
}

// optArg reads an optional [argument], as \sqrt's index.
func (p *mParser) optArg() *mNode {
	if p.peek() != "[" {
		return nil
	}
	p.i++
	kids := p.list(func(t string) bool { return t == "]" })
	p.expect("]")
	return &mNode{kind: mkGroup, kids: kids}
}

func (p *mParser) atom() *mNode {
	t := p.peek()
	if t == "" {
		return nil
	}
	p.i++
	switch {
	case t == "{":
		kids := p.list(func(string) bool { return false })
		p.expect("}")
		return &mNode{kind: mkGroup, kids: kids}
	case t == "&" || t == "#":
		p.err = true
		return nil
	case t == "~":
		return &mNode{kind: mkSpace, size: 0.333}
	case len(t) > 1 && t[0] == '\\':
		return p.command(t)
	}
	r, _ := utf8.DecodeRuneInString(t)
	return p.char(r)
}

// char is a character of math in the current font.
func (p *mParser) char(r rune) *mNode {
	n := &mNode{kind: mkSym, ch: r, font: "Main-Regular", class: "ord"}
	letter := r < 128 && mathIsLetter(byte(r))
	if s, ok := mathSymbols[string(r)]; ok && !letter {
		n.ch, n.class = s.ch, mathClass(s.group)
		if s.font == "ams" {
			n.font = "AMS-Regular"
		} else if s.group == "mathord" {
			n.font = "Math-Italic"
		}
		if n.class == "op" {
			return &mNode{kind: mkOp, ch: n.ch, dlim: !mathIntegral(n.ch)}
		}
	} else if letter {
		n.font = "Math-Italic"
	} else if r >= 0x3b1 && r <= 0x3c9 {
		n.font = "Math-Italic"
	}
	p.applyFont(n, letter)
	return n
}

// applyFont sets sym n's font to the \mathxx in force.
func (p *mParser) applyFont(n *mNode, letter bool) {
	digit := n.ch >= '0' && n.ch <= '9'
	upper := n.ch >= 'A' && n.ch <= 'Z'
	switch p.font {
	case "rm", "sf", "tt", "op":
		if letter || n.font == "Math-Italic" {
			n.font = "Main-Regular"
		}
	case "bf":
		if letter || digit || n.font == "Math-Italic" || n.font == "Main-Regular" {
			n.font = "Main-Bold"
		}
	case "it":
		if letter || digit {
			n.font = "Main-Italic"
		}
	case "bb":
		if upper {
			n.font = "AMS-Regular"
		} else if letter {
			n.font = "Main-Regular"
		}
	case "cal":
		if upper {
			n.font = "Caligraphic-Regular"
		}
	case "frak":
		if letter || digit {
			n.font = "Fraktur-Regular"
		}
	}
}

func mathClass(group string) string {
	switch group {
	case "bin", "rel", "open", "close", "punct", "inner", "op":
		return group
	}
	return "ord"
}

func mathIntegral(r rune) bool {
	return r >= 0x222b && r <= 0x2233 || r == 0x2a0c
}

// mathAliases are KaTeX's macros of symbols, by what they expand to.
var mathAliases = map[string]string{
	`\dots`: `\ldots`, `\dotsc`: `\ldots`, `\dotso`: `\ldots`, `\dotsb`: `\@cdots`, `\dotsm`: `\@cdots`, `\dotsi`: `\@cdots`,
	`\cdots`: `\@cdots`, `\vdots`: `\varvdots`, `\lang`: `\langle`, `\rang`: `\rangle`,
	`\ne`: "≠", `\neq`: "≠", `\lt`: "<", `\gt`: ">", `\colon`: ":",
	`\lbrace`: `\{`, `\rbrace`: `\}`, `\lparen`: "(", `\rparen`: ")",
	`\varnothing`: `\emptyset`, `\iff`: `\Longleftrightarrow`, `\implies`: `\Longrightarrow`, `\impliedby`: `\Longleftarrow`,
	`\Reals`: `\R`, `\reals`: `\R`, `\Complex`: `\C`, `\natnums`: `\N`,
	`\land`: `\wedge`, `\lor`: `\vee`, `\lnot`: `\neg`, `\gets`: `\leftarrow`,
}

// mathNamedOps are the operators that show as their names; true ones take
// limits in display style.
var mathNamedOps = map[string]bool{
	"arcsin": false, "arccos": false, "arctan": false, "arg": false, "cos": false, "cosh": false, "cot": false, "coth": false,
	"csc": false, "deg": false, "dim": false, "exp": false, "hom": false, "ker": false, "lg": false, "ln": false, "log": false,
	"sec": false, "sin": false, "sinh": false, "tan": false, "tanh": false, "sh": false, "ch": false, "tg": false, "ctg": false,
	"det": true, "gcd": true, "inf": true, "lim": true, "liminf": true, "limsup": true, "max": true, "min": true, "Pr": true, "sup": true,
	"argmax": true, "argmin": true,
}

var mathAccents = map[string]rune{
	`\hat`: 0x2c6, `\tilde`: 0x2dc, `\dot`: 0x2d9, `\ddot`: 0xa8, `\breve`: 0x2d8, `\check`: 0x2c7,
	`\acute`: 0x2ca, `\grave`: 0x2cb, `\bar`: 0x2c9, `\mathring`: 0x2da,
}

var mathBigs = map[string]float32{
	`\big`: 1.2, `\Big`: 1.8, `\bigg`: 2.4, `\Bigg`: 3.0,
}

var mathNamedColors = map[string]string{
	"red": "#ff0000", "blue": "#0000ff", "green": "#008000", "black": "#000000", "white": "#ffffff", "gray": "#808080",
	"grey": "#808080", "orange": "#ffa500", "purple": "#800080", "yellow": "#ffff00", "cyan": "#00ffff", "magenta": "#ff00ff",
	"brown": "#a52a2a", "pink": "#ffc0cb", "teal": "#008080", "olive": "#808000", "navy": "#000080", "maroon": "#800000",
	"lime": "#00ff00", "violet": "#ee82ee", "darkgreen": "#006400", "darkblue": "#00008b", "darkred": "#8b0000",
}

func mathColor(s string) (ui.Color, bool) {
	s = strings.TrimSpace(s)
	if h, ok := mathNamedColors[strings.ToLower(s)]; ok {
		s = h
	}
	if !strings.HasPrefix(s, "#") {
		if len(s) == 6 || len(s) == 3 {
			s = "#" + s
		} else {
			return ui.Color{}, false
		}
	}
	return ui.Hex(s), true
}

// command parses control sequence t, after it.
func (p *mParser) command(t string) *mNode {
	if a, ok := mathAliases[t]; ok {
		if !strings.HasPrefix(a, `\`) {
			r, _ := utf8.DecodeRuneInString(a)
			return p.char(r)
		}
		t = a
	}
	switch t {
	case `\notin`: // KaTeX's macro: \in struck through, as \not\in
		in := mathSymbols[`\in`]
		return &mNode{kind: mkGroup, class: "rel", text: "not", kids: []*mNode{{kind: mkSpace, size: 0}, {kind: mkSym, ch: in.ch, font: "Main-Regular", class: "rel"}}}
	case `\coloneqq`, `\coloneq`, `\eqqcolon`, `\eqcolon`, `\Coloneqq`:
		colon := &mNode{kind: mkSym, ch: ':', font: "Main-Regular", class: "ord"}
		eq := &mNode{kind: mkSym, ch: '=', font: "Main-Regular", class: "ord"}
		kids := []*mNode{colon, {kind: mkSpace, size: -0.07}, eq}
		if t == `\eqqcolon` || t == `\eqcolon` {
			kids = []*mNode{eq, {kind: mkSpace, size: -0.07}, colon}
		}
		return &mNode{kind: mkGroup, class: "rel", kids: kids}
	case `\label`:
		p.rawArg()
		return nil
	case `\imath`, `\jmath`:
		return &mNode{kind: mkSym, ch: map[string]rune{`\imath`: 0x131, `\jmath`: 0x237}[t], font: "Main-Italic", class: "ord"}
	case `\Alpha`, `\Beta`, `\Epsilon`, `\Zeta`, `\Eta`, `\Iota`, `\Kappa`, `\Mu`, `\Nu`, `\Omicron`, `\Rho`, `\Tau`, `\Chi`:
		// Capital Greek letters that look Latin, upright as \Gamma.
		r := map[string]rune{`\Alpha`: 'A', `\Beta`: 'B', `\Epsilon`: 'E', `\Zeta`: 'Z', `\Eta`: 'H', `\Iota`: 'I', `\Kappa`: 'K',
			`\Mu`: 'M', `\Nu`: 'N', `\Omicron`: 'O', `\Rho`: 'P', `\Tau`: 'T', `\Chi`: 'X'}[t]
		n := &mNode{kind: mkSym, ch: r, font: "Main-Regular", class: "ord"}
		p.applyFont(n, false)
		return n
	case `\Bbbk`:
		return &mNode{kind: mkSym, ch: 'k', font: "AMS-Regular", class: "ord"}
	case `\slash`:
		return &mNode{kind: mkSym, ch: '/', font: "Main-Regular", class: "ord"}
	case `\enspace`, `\enskip`:
		return &mNode{kind: mkSpace, size: 0.5}
	case `\negmedspace`:
		return &mNode{kind: mkSpace, size: -4 * mMu}
	case `\negthickspace`:
		return &mNode{kind: mkSpace, size: -5 * mMu}
	case `\mathstrut`, `\strut`:
		return &mNode{kind: mkPhantom, text: "v", base: &mNode{kind: mkSym, ch: '(', font: "Main-Regular", class: "ord"}}
	case `\cancel`, `\bcancel`, `\xcancel`, `\sout`:
		return &mNode{kind: mkCancel, text: t, base: p.arg()}
	case `\tag`, `\tag*`:
		star := t == `\tag*`
		if p.peek() == "*" {
			p.i++
			star = true
		}
		s := p.rawArg()
		if !star {
			s = "(" + s + ")"
		}
		return &mNode{kind: mkGroup, kids: []*mNode{{kind: mkSpace, size: 2}, {kind: mkText, text: s, font: "Main-Regular", class: "ord"}}}
	case `\bmod`:
		return &mNode{kind: mkText, text: "mod", font: "Main-Regular", class: "bin"}
	case `\mod`, `\pmod`, `\pod`:
		kids := []*mNode{{kind: mkSpace, size: 18 * mMu}}
		if t == `\mod` {
			return &mNode{kind: mkGroup, kids: append(kids, &mNode{kind: mkText, text: "mod", font: "Main-Regular", class: "ord"}, &mNode{kind: mkSpace, size: 6 * mMu})}
		}
		kids = append(kids, &mNode{kind: mkSym, ch: '(', font: "Main-Regular", class: "open"})
		if t == `\pmod` {
			kids = append(kids, &mNode{kind: mkText, text: "mod", font: "Main-Regular", class: "ord"}, &mNode{kind: mkSpace, size: 6 * mMu})
		}
		kids = append(kids, p.arg(), &mNode{kind: mkSym, ch: ')', font: "Main-Regular", class: "close"})
		return &mNode{kind: mkGroup, kids: kids}
	case `\boxed`, `\fbox`:
		if t == `\fbox` {
			return &mNode{kind: mkBoxed, base: &mNode{kind: mkText, text: p.rawArg(), font: "Main-Regular", class: "ord"}}
		}
		return &mNode{kind: mkBoxed, base: p.arg()}
	case `\phantom`, `\hphantom`, `\vphantom`:
		n := &mNode{kind: mkPhantom, base: p.arg()}
		if t != `\phantom` {
			n.text = t[1:2]
		}
		return n
	case `\smash`, `\mathclap`, `\clap`, `\mathllap`, `\mathrlap`, `\llap`, `\rlap`:
		if t == `\smash` {
			p.optArg()
		}
		return p.arg()
	case `\hspace`, `\hspace*`, `\kern`, `\mkern`, `\hskip`, `\mskip`, `\mspace`:
		if p.peek() == "*" {
			p.i++
		}
		em, ok := p.dimen()
		if !ok {
			p.err = true
			return nil
		}
		return &mNode{kind: mkSpace, size: em}
	case `\substack`:
		p.expect("{")
		rows := p.rows(func(s string) bool { return s == "}" })
		p.expect("}")
		return &mNode{kind: mkArray, rows: rows, align: "c", style: 1, stretch: 0.5}
	case `\middle`:
		return &mNode{kind: mkMiddle, l: p.delim(), class: "rel"}
	case `\overset`, `\underset`, `\stackrel`:
		over, base := p.arg(), p.arg()
		n := &mNode{kind: mkStack, base: base, a: over}
		if t == `\underset` {
			n.a, n.b = nil, over
		}
		n.class = "ord"
		if t == `\stackrel` {
			n.class = "rel"
		} else if base.kind == mkSym && (base.class == "rel" || base.class == "bin") {
			n.class = base.class
		} else if base.kind == mkGroup && base.class != "" {
			n.class = base.class
		}
		return n
	case `\overbrace`, `\underbrace`:
		return &mNode{kind: mkBrace, base: p.arg(), bar: t == `\overbrace`}
	case `\xrightarrow`, `\xleftarrow`, `\xRightarrow`, `\xLeftarrow`, `\xleftrightarrow`, `\xLeftrightarrow`, `\xmapsto`, `\xlongequal`, `\xhookrightarrow`, `\xhookleftarrow`:
		below := p.optArg()
		return &mNode{kind: mkXArrow, text: t, a: p.arg(), b: below, class: "rel"}
	case `\R`, `\N`, `\Z`, `\Q`, `\C`:
		return &mNode{kind: mkSym, ch: rune(t[1]), font: "AMS-Regular", class: "ord"}
	case `\,`, `\thinspace`:
		return &mNode{kind: mkSpace, size: 3 * mMu}
	case `\:`, `\>`, `\medspace`:
		return &mNode{kind: mkSpace, size: 4 * mMu}
	case `\;`, `\thickspace`:
		return &mNode{kind: mkSpace, size: 5 * mMu}
	case `\!`, `\negthinspace`:
		return &mNode{kind: mkSpace, size: -3 * mMu}
	case `\ `, `\space`, `\nobreakspace`:
		return &mNode{kind: mkSpace, size: 0.333}
	case `\quad`:
		return &mNode{kind: mkSpace, size: 1}
	case `\qquad`:
		return &mNode{kind: mkSpace, size: 2}
	case `\displaystyle`, `\textstyle`, `\scriptstyle`, `\scriptscriptstyle`:
		return &mNode{kind: mkStyle, style: map[string]int{`\displaystyle`: 0, `\textstyle`: 1, `\scriptstyle`: 2, `\scriptscriptstyle`: 3}[t]}
	case `\frac`, `\dfrac`, `\tfrac`, `\cfrac`, `\binom`, `\dbinom`, `\tbinom`:
		num, den := p.arg(), p.arg()
		n := &mNode{kind: mkFrac, a: num, b: den, bar: !strings.HasSuffix(t, "binom"), style: -1}
		switch t {
		case `\dfrac`, `\cfrac`, `\dbinom`:
			n.style = 0
		case `\tfrac`, `\tbinom`:
			n.style = 1
		}
		if !n.bar {
			n.l, n.r = '(', ')'
		}
		return n
	case `\sqrt`:
		idx := p.optArg()
		return &mNode{kind: mkSqrt, base: p.arg(), a: idx}
	case `\left`:
		l := p.delim()
		body := p.list(func(s string) bool { return s == `\right` })
		if p.peek() != `\right` {
			p.err = true
			return nil
		}
		p.i++
		r := p.delim()
		return &mNode{kind: mkLeftRight, kids: body, l: l, r: r}
	case `\right`, `\end`:
		p.err = true
		return nil
	case `\text`, `\textrm`, `\textnormal`, `\mbox`, `\textsf`, `\texttt`, `\textup`, `\hbox`:
		return &mNode{kind: mkText, text: p.rawArg(), font: "Main-Regular", class: "ord"}
	case `\textbf`:
		return &mNode{kind: mkText, text: p.rawArg(), font: "Main-Bold", class: "ord"}
	case `\textit`, `\emph`:
		return &mNode{kind: mkText, text: p.rawArg(), font: "Main-Italic", class: "ord"}
	case `\mathrm`, `\mathbf`, `\mathit`, `\mathbb`, `\mathcal`, `\mathsf`, `\mathtt`, `\boldsymbol`, `\bm`, `\mathnormal`, `\rm`, `\bf`, `\it`, `\Bbb`, `\mathscr`, `\mathfrak`, `\frak`:
		save := p.font
		p.font = map[string]string{`\mathrm`: "rm", `\rm`: "rm", `\mathbf`: "bf", `\bf`: "bf", `\boldsymbol`: "bf", `\bm`: "bf",
			`\mathit`: "it", `\it`: "it", `\mathbb`: "bb", `\Bbb`: "bb", `\mathcal`: "cal", `\mathscr`: "cal", `\mathsf`: "sf", `\mathtt`: "tt", `\mathfrak`: "frak", `\frak`: "frak"}[t]
		var n *mNode
		if t == `\rm` || t == `\bf` || t == `\it` || t == `\frak` { // to the end of the group
			n = &mNode{kind: mkGroup, kids: p.list(func(string) bool { return false })}
		} else {
			n = p.arg()
		}
		p.font = save
		return n
	case `\operatorname`, `\operatorname*`, `\mathop`:
		star := false
		if p.peek() == "*" {
			p.i++
			star = true
		}
		name := p.rawArg()
		// Spaces within a name, as arg\,max, are a space of the text.
		name = strings.NewReplacer(`\,`, " ", `\:`, " ", `\;`, " ", `\>`, " ", `\!`, "").Replace(name)
		if strings.ContainsAny(name, `\{}`) {
			p.err = true
		}
		return &mNode{kind: mkOp, text: name, dlim: star || t == `\mathop`}
	case `\color`:
		c, ok := mathColor(p.rawArg())
		if !ok {
			p.err = true
		}
		return &mNode{kind: mkColor, color: c, kids: p.list(func(string) bool { return false })}
	case `\textcolor`, `\colorbox`:
		c, ok := mathColor(p.rawArg())
		if !ok || t == `\colorbox` {
			p.err = true
		}
		return &mNode{kind: mkColor, color: c, kids: []*mNode{p.arg()}}
	case `\overline`, `\underline`:
		k := mkOverline
		if t == `\underline` {
			k = mkUnderline
		}
		return &mNode{kind: k, base: p.arg()}
	case `\underbar`:
		return &mNode{kind: mkUnderline, base: p.arg()}
	case `\vec`, `\widehat`, `\widetilde`, `\overrightarrow`, `\overleftarrow`, `\overleftrightarrow`, `\widecheck`,
		`\underrightarrow`, `\underleftarrow`, `\underleftrightarrow`:
		return &mNode{kind: mkAccent, text: t, base: p.arg()}
	case `\begin`:
		return p.env(p.rawArg())
	case `\mathbin`, `\mathrel`, `\mathord`, `\mathopen`, `\mathclose`, `\mathpunct`, `\mathinner`:
		n := &mNode{kind: mkGroup, kids: []*mNode{p.arg()}}
		n.class = map[string]string{`\mathbin`: "bin", `\mathrel`: "rel", `\mathord`: "ord", `\mathopen`: "open", `\mathclose`: "close", `\mathpunct`: "punct", `\mathinner`: "inner"}[t]
		return n
	case `\not`:
		n := p.atom()
		if n == nil || n.kind != mkSym {
			p.err = true
			return nil
		}
		return &mNode{kind: mkGroup, class: n.class, kids: []*mNode{{kind: mkSpace, size: 0}, n}, text: "not"}
	}
	if r, ok := mathAccents[t]; ok {
		return &mNode{kind: mkAccent, ch: r, text: t, base: p.arg()}
	}
	if h, ok := mathBigs[strings.TrimRight(t, "lrm")]; ok {
		cls := map[byte]string{'l': "open", 'r': "close", 'm': "rel"}[t[len(t)-1]]
		if cls == "" {
			cls = "ord"
		}
		return &mNode{kind: mkBig, l: p.delim(), size: h, class: cls}
	}
	if strings.HasPrefix(t, `\var`) { // \varGamma: an upright capital Greek letter, slanted
		if s, ok := mathSymbols[`\`+t[4:]]; ok && s.ch >= 0x391 && s.ch <= 0x3a9 {
			n := &mNode{kind: mkSym, ch: s.ch, font: "Math-Italic", class: "ord"}
			p.applyFont(n, false)
			return n
		}
	}
	if lim, ok := mathNamedOps[t[1:]]; ok {
		return &mNode{kind: mkOp, text: t[1:], dlim: lim}
	}
	if s, ok := mathSymbols[t]; ok {
		if s.group == "spacing" || s.group == "accent" {
			p.err = true
			return nil
		}
		n := &mNode{kind: mkSym, ch: s.ch, font: "Main-Regular", class: mathClass(s.group)}
		if s.font == "ams" {
			n.font = "AMS-Regular"
		} else if s.group == "mathord" {
			n.font = "Math-Italic"
		}
		if n.class == "op" {
			return &mNode{kind: mkOp, ch: s.ch, dlim: !mathIntegral(s.ch)}
		}
		p.applyFont(n, false)
		return n
	}
	p.err = true // unknown: the whole formula shows as TeX
	return nil
}

// dimen reads a length, braced or not (1em, -3mu, 2pt), in em.
func (p *mParser) dimen() (float32, bool) {
	var s string
	if p.peek() == "{" {
		s = strings.ReplaceAll(p.rawArg(), " ", "")
	} else {
		var b strings.Builder
		for p.peek() != "" {
			t := p.toks[p.i]
			if len(t) == 1 && (t[0] >= '0' && t[0] <= '9' || t[0] == '.' || t[0] == '-' || t[0] == '+') {
				b.WriteString(t)
				p.i++
				continue
			}
			break
		}
		for k := 0; k < 2 && p.i < len(p.toks) && len(p.toks[p.i]) == 1 && mathIsLetter(p.toks[p.i][0]); k++ {
			b.WriteString(p.toks[p.i])
			p.i++
		}
		s = b.String()
	}
	if len(s) < 3 {
		return 0, false
	}
	num, unit := s[:len(s)-2], s[len(s)-2:]
	v, err := strconv.ParseFloat(num, 32)
	if err != nil {
		return 0, false
	}
	per, ok := map[string]float32{"em": 1, "ex": mxHeight, "mu": mMu, "pt": 0.1, "bp": 0.1004, "px": 0.1, "pc": 1.2,
		"mm": 0.2845, "cm": 2.845, "in": 7.227, "dd": 0.107, "cc": 1.284, "sp": 0.1 / 65536}[unit]
	if !ok {
		return 0, false
	}
	return float32(v) * per, true
}

// delim reads a delimiter after \left, \right or \big: 0 for ".".
func (p *mParser) delim() rune {
	t := p.peek()
	if t == "" {
		p.err = true
		return 0
	}
	p.i++
	switch t {
	case ".":
		return 0
	case `\{`, `\lbrace`:
		return '{'
	case `\}`, `\rbrace`:
		return '}'
	case `\|`, `\Vert`, `\lVert`, `\rVert`:
		return 0x2016
	case "|", `\vert`, `\lvert`, `\rvert`, `\mid`:
		return '|'
	case `\langle`, `\lang`:
		return 0x27e8
	case `\rangle`, `\rang`:
		return 0x27e9
	case `\lfloor`:
		return 0x230a
	case `\rfloor`:
		return 0x230b
	case `\lceil`:
		return 0x2308
	case `\rceil`:
		return 0x2309
	case `\lbrack`:
		return '['
	case `\rbrack`:
		return ']'
	case "/", "(", ")", "[", "]", "<", ">":
		switch t {
		case "<":
			return 0x27e8
		case ">":
			return 0x27e9
		}
		return rune(t[0])
	case `\uparrow`, `\downarrow`, `\Uparrow`, `\Downarrow`, `\updownarrow`, `\backslash`:
		return mathSymbols[t].ch
	}
	p.err = true
	return 0
}

// env parses an environment's body, to its \end.
func (p *mParser) env(name string) *mNode {
	n := &mNode{kind: mkArray, style: 1, colsep: 1, align: "c"}
	switch name {
	case "matrix", "pmatrix", "bmatrix", "Bmatrix", "vmatrix", "Vmatrix", "smallmatrix":
		n.l, n.r = map[string][2]rune{"pmatrix": {'(', ')'}, "bmatrix": {'[', ']'}, "Bmatrix": {'{', '}'},
			"vmatrix": {'|', '|'}, "Vmatrix": {0x2016, 0x2016}}[name][0], map[string][2]rune{"pmatrix": {'(', ')'}, "bmatrix": {'[', ']'}, "Bmatrix": {'{', '}'},
			"vmatrix": {'|', '|'}, "Vmatrix": {0x2016, 0x2016}}[name][1]
		if name == "smallmatrix" {
			n.style, n.colsep = 2, 0.556
		}
	case "cases", "dcases", "rcases":
		n.align, n.colsep = "ll", 1
		n.l = '{'
		if name == "rcases" {
			n.l, n.r = 0, '}'
		}
		if name == "dcases" {
			n.style = 0
		}
	case "aligned", "align", "align*", "split", "alignat", "alignat*", "alignedat", "eqnarray", "eqnarray*":
		n.align, n.style, n.colsep, n.jot = "rl", 0, 0, 0.3
		if strings.HasPrefix(name, "alignat") || name == "alignedat" {
			p.rawArg()
		}
	case "gathered", "gather", "gather*", "equation", "equation*":
		n.align, n.style, n.jot = "c", 0, 0.3
	case "array", "darray":
		spec := p.rawArg()
		n.align = ""
		for _, r := range spec {
			if r == 'l' || r == 'c' || r == 'r' {
				n.align += string(r)
			}
		}
		if n.align == "" {
			n.align = "c"
		}
		if name == "darray" {
			n.style = 0
		}
	default:
		p.err = true
		return nil
	}
	n.rows = p.rows(func(t string) bool { return t == `\end` })
	if p.peek() != `\end` {
		p.err = true
		return nil
	}
	p.i++
	if p.rawArg() != name {
		p.err = true
	}
	if n.l != 0 || n.r != 0 {
		return &mNode{kind: mkLeftRight, kids: []*mNode{n}, l: n.l, r: n.r}
	}
	return n
}

// ---- layout ----

// mItem is a thing a box draws, at its offset from the box's origin on
// its baseline (y down).
type mItem struct {
	x, y  float32
	color ui.Color
	draw  func(p *ui.Painter, x, y float32, c ui.Color)
}

// mBox is laid out math: w wide, h above its baseline, d below.
type mBox struct {
	w, h, d float32
	ic      float32 // italic correction
	skew    float32
	class   string
	char    bool
	items   []mItem
}

func (b *mBox) add(c *mBox, x, y float32) {
	for _, it := range c.items {
		it.x += x
		it.y += y
		b.items = append(b.items, it)
	}
}

// paint draws the box with its origin's baseline at (x, y).
func (b *mBox) paint(p *ui.Painter, x, y float32, fg ui.Color) {
	for _, it := range b.items {
		c := fg
		if it.color.A > 0 {
			c = it.color
		}
		it.draw(p, x+it.x, y+it.y, c)
	}
}

func mRuleItem(x, y, w, h float32) mItem {
	return mItem{x: x, y: y, draw: func(p *ui.Painter, x, y float32, c ui.Color) {
		p.Fill(ui.Rect{X: x, Y: y, W: w, H: h}, c, 0)
	}}
}

// mStyleScale is the size of math of style s (D, T, S, SS) to text's.
func mStyleScale(s int) float32 { return [...]float32{1, 1, 0.7, 0.5}[s] }

func mSupStyle(s int) int { return [...]int{2, 2, 3, 3}[s] }

func mFracStyle(s int) int { return [...]int{1, 2, 3, 3}[s] }

type mLayout struct {
	base float32 // the em of text style, in DIPs
	midH float32 // the height of a \middle in the \left … \right being laid out
}

func (l *mLayout) em(st int) float32 { return l.base * mStyleScale(st) }

// glyphBox is character r of KaTeX font font at style st.
func (l *mLayout) glyphBox(r rune, font string, em float32, class string) *mBox {
	g := ui.Shape(string(r), ui.Font{Family: mathFamily(font), Size: em})
	m, ok := mathMetrics[font][r]
	b := &mBox{class: class, char: true}
	if ok {
		b.w, b.h, b.d, b.ic, b.skew = m[4]*em, m[1]*em, m[0]*em, m[2]*em, m[3]*em
	} else {
		if n := len(g); n > 0 {
			b.w = g[n-1].X + g[n-1].Advance
		}
		b.h, b.d = 0.75*em, 0.25*em
	}
	b.items = []mItem{{draw: func(p *ui.Painter, x, y float32, c ui.Color) { p.Glyphs(g, x, y, c) }}}
	return b
}

// textBox is text in a KaTeX text font, as \text shows it.
func (l *mLayout) textBox(s, font string, em float32) *mBox {
	s = strings.ReplaceAll(s, " ", " ")
	g := ui.Shape(s, ui.Font{Family: mathFamily(font), Size: em})
	b := &mBox{class: "ord"}
	if n := len(g); n > 0 {
		b.w = g[n-1].X + g[n-1].Advance
	}
	for _, r := range s {
		if m, ok := mathMetrics[font][r]; ok {
			b.h, b.d = max(b.h, m[1]*em), max(b.d, m[0]*em)
		} else if r != ' ' {
			b.h, b.d = max(b.h, 0.75*em), max(b.d, 0.25*em)
		}
	}
	b.items = []mItem{{draw: func(p *ui.Painter, x, y float32, c ui.Color) { p.Glyphs(g, x, y, c) }}}
	return b
}

// mSpacing is TeX's glue between atoms of two classes, in mu: negative
// for the glue only display and text style take.
var mSpacing = map[[2]string]int{
	{"ord", "op"}: 3, {"ord", "bin"}: -4, {"ord", "rel"}: -5, {"ord", "inner"}: -3,
	{"op", "ord"}: 3, {"op", "op"}: 3, {"op", "rel"}: -5, {"op", "inner"}: -3,
	{"bin", "ord"}: -4, {"bin", "op"}: -4, {"bin", "open"}: -4, {"bin", "inner"}: -4,
	{"rel", "ord"}: -5, {"rel", "op"}: -5, {"rel", "open"}: -5, {"rel", "inner"}: -5,
	{"close", "op"}: 3, {"close", "bin"}: -4, {"close", "rel"}: -5, {"close", "inner"}: -3,
	{"punct", "ord"}: -3, {"punct", "op"}: -3, {"punct", "rel"}: -3, {"punct", "open"}: -3,
	{"punct", "close"}: -3, {"punct", "punct"}: -3, {"punct", "inner"}: -3,
	{"inner", "ord"}: -3, {"inner", "op"}: 3, {"inner", "bin"}: -4, {"inner", "rel"}: -5,
	{"inner", "open"}: -3, {"inner", "punct"}: -3, {"inner", "inner"}: -3,
}

// hlist lays out a list of atoms side by side, with TeX's glue.
func (l *mLayout) hlist(nodes []*mNode, st int) *mBox {
	type part struct {
		b     *mBox
		space bool
	}
	var parts []part
	for _, n := range nodes {
		switch n.kind {
		case mkStyle:
			st = n.style
			continue
		case mkSpace:
			parts = append(parts, part{b: &mBox{w: n.size * l.em(st)}, space: true})
			continue
		}
		parts = append(parts, part{b: l.node(n, st)})
	}
	// A bin with nothing to bind is an ord.
	prev := ""
	for i := range parts {
		if parts[i].space {
			continue
		}
		b := parts[i].b
		if b.class == "bin" {
			switch prev {
			case "", "bin", "op", "rel", "open", "punct":
				b.class = "ord"
			}
		}
		if (b.class == "rel" || b.class == "close" || b.class == "punct") && prev == "bin" {
			for j := i - 1; j >= 0; j-- {
				if !parts[j].space {
					parts[j].b.class = "ord"
					break
				}
			}
		}
		prev = b.class
	}
	for j := len(parts) - 1; j >= 0; j-- {
		if !parts[j].space {
			if parts[j].b.class == "bin" {
				parts[j].b.class = "ord"
			}
			break
		}
	}
	out := &mBox{class: "ord"}
	x := float32(0)
	prevClass := ""
	mu := l.em(st) * mMu
	first := true
	for _, pt := range parts {
		b := pt.b
		if !pt.space {
			if prevClass != "" {
				if g := mSpacing[[2]string{prevClass, b.class}]; g > 0 || g < 0 && st <= 1 {
					if g < 0 {
						g = -g
					}
					x += float32(g) * mu
				}
			}
			prevClass = b.class
			if first {
				out.class, out.char = b.class, b.char && len(parts) == 1
				out.skew = b.skew
				first = false
			}
			out.ic = b.ic
		}
		out.add(b, x, 0)
		x += b.w
		out.h, out.d = max(out.h, b.h), max(out.d, b.d)
	}
	out.w = x
	if len(parts) != 1 {
		out.char = false
	}
	return out
}

func (l *mLayout) node(n *mNode, st int) *mBox {
	em := l.em(st)
	switch n.kind {
	case mkSym:
		return l.glyphBox(n.ch, n.font, em, n.class)
	case mkGroup:
		b := l.hlist(n.kids, st)
		if n.class != "" {
			b.class = n.class
		}
		if n.text == "not" && len(b.items) > 0 { // a slash through the symbol
			w := b.w
			slash := l.glyphBox('/', "Main-Regular", em, "rel")
			b.add(slash, (w-slash.w)/2, 0)
		}
		return b
	case mkColor:
		b := l.hlist(n.kids, st)
		for i := range b.items {
			if b.items[i].color.A == 0 {
				b.items[i].color = n.color
			}
		}
		return b
	case mkText:
		b := l.textBox(n.text, n.font, em)
		if n.class != "" {
			b.class = n.class
		}
		return b
	case mkSpace:
		return &mBox{w: n.size * em}
	case mkStyle:
		return &mBox{}
	case mkFrac:
		return l.frac(n, st)
	case mkSupSub:
		return l.supsub(n, st)
	case mkSqrt:
		return l.sqrt(n, st)
	case mkLeftRight:
		body := l.hlist(n.kids, st)
		if mathHasMiddle(n.kids) { // a \middle is as tall as the pair
			save := l.midH
			l.midH = l.delimHeight(body, st)
			body = l.hlist(n.kids, st)
			l.midH = save
		}
		return l.wrapDelims(body, n.l, n.r, st)
	case mkMiddle:
		h := l.midH
		if h == 0 {
			h = em
		}
		b := l.delimOfHeight(n.l, h, em, st)
		b.class = "rel"
		return b
	case mkBoxed:
		body := l.node(n.base, st)
		pad, th := 0.3*em, mRule*em
		b := &mBox{class: "ord", w: body.w + 2*pad + 2*th, h: body.h + pad + th, d: body.d + pad + th}
		b.add(body, pad+th, 0)
		b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
			top, bot := y-b.h, y+b.d
			p.Fill(ui.Rect{X: x, Y: top, W: b.w, H: th}, c, 0)
			p.Fill(ui.Rect{X: x, Y: bot - th, W: b.w, H: th}, c, 0)
			p.Fill(ui.Rect{X: x, Y: top, W: th, H: bot - top}, c, 0)
			p.Fill(ui.Rect{X: x + b.w - th, Y: top, W: th, H: bot - top}, c, 0)
		}})
		return b
	case mkPhantom:
		body := l.node(n.base, st)
		b := &mBox{class: "ord", w: body.w, h: body.h, d: body.d}
		switch n.text {
		case "h":
			b.h, b.d = 0, 0
		case "v":
			b.w = 0
		}
		return b
	case mkStack:
		base := l.node(n.base, st)
		base.ic = 0
		b := l.limits(base, n, st)
		b.class = n.class
		return b
	case mkBrace:
		return l.brace(n, st)
	case mkXArrow:
		return l.xarrow(n, st)
	case mkCancel:
		body := l.node(n.base, st)
		b := &mBox{class: body.class, w: body.w, h: body.h, d: body.d}
		b.add(body, 0, 0)
		th := mRule * em
		pad := 0.1 * em
		kind := n.text
		b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
			top, bot := y-body.h-pad*0.5, y+body.d+pad*0.5
			l, r := x-pad*0.5, x+body.w+pad*0.5
			switch kind {
			case `\sout`:
				p.Line(x, y-mAxis*em, x+body.w, y-mAxis*em, th, c)
				return
			case `\cancel`:
				p.Line(l, bot, r, top, th, c)
			case `\bcancel`:
				p.Line(l, top, r, bot, th, c)
			default:
				p.Line(l, bot, r, top, th, c)
				p.Line(l, top, r, bot, th, c)
			}
		}})
		return b
	case mkBig:
		b := l.delimOfHeight(n.l, n.size*em, em, st)
		b.class = n.class
		return b
	case mkAccent:
		return l.accent(n, st)
	case mkOverline, mkUnderline:
		body := l.node(n.base, st)
		th := mRule * em
		b := &mBox{w: body.w, h: body.h, d: body.d, class: "ord"}
		b.add(body, 0, 0)
		if n.kind == mkOverline {
			top := body.h + 3*th
			b.items = append(b.items, mRuleItem(0, -top-th, body.w, th))
			b.h = top + 2*th
		} else {
			y := body.d + 3*th
			b.items = append(b.items, mRuleItem(0, y, body.w, th))
			b.d = y + 2*th
		}
		return b
	case mkOp:
		return l.op(n, st)
	case mkArray:
		return l.array(n, st)
	}
	return &mBox{}
}

// op is a large operator or a named one, as \sum or \lim.
func (l *mLayout) op(n *mNode, st int) *mBox {
	em := l.em(st)
	if n.text != "" {
		b := l.textBox(n.text, "Main-Regular", em)
		b.class = "op"
		return b
	}
	font := "Size1-Regular"
	if st == 0 {
		font = "Size2-Regular"
	}
	if _, ok := mathMetrics[font][n.ch]; !ok {
		font = "Main-Regular"
	}
	b := l.glyphBox(n.ch, font, em, "op")
	// Centered on the axis.
	shift := (b.h-b.d)/2 - mAxis*em
	for i := range b.items {
		b.items[i].y += shift
	}
	b.h, b.d = b.h-shift, b.d+shift
	b.char = false
	return b
}

func (l *mLayout) frac(n *mNode, st int) *mBox {
	if n.style >= 0 {
		st = n.style
	}
	em := l.em(st)
	ns := mFracStyle(st)
	num, den := l.node(n.a, ns), l.node(n.b, ns)
	th := mRule * em
	if !n.bar {
		th = 0
	}
	var up, down float32
	if st == 0 {
		up, down = mNum1*em, mDenom1*em
	} else {
		up, down = mNum2*em, mDenom2*em
		if !n.bar {
			up = mNum3 * em
		}
	}
	axis := mAxis * em
	if n.bar {
		clr := th
		if st == 0 {
			clr = 3 * th
		}
		if c := (up - num.d) - (axis + th/2); c < clr {
			up += clr - c
		}
		if c := (axis - th/2) - (den.h - down); c < clr {
			down += clr - c
		}
	} else {
		clr := 3 * mRule * em
		if st == 0 {
			clr = 7 * mRule * em
		}
		if c := (up - num.d) - (den.h - down); c < clr {
			up += (clr - c) / 2
			down += (clr - c) / 2
		}
	}
	w := max(num.w, den.w)
	pad := mNullDelim * em
	b := &mBox{class: "ord", w: w + 2*pad}
	b.add(num, pad+(w-num.w)/2, -up)
	b.add(den, pad+(w-den.w)/2, down)
	if n.bar {
		b.items = append(b.items, mRuleItem(pad, -axis-th/2, w, th))
	}
	b.h, b.d = up+num.h, down+den.d
	if n.l != 0 || n.r != 0 {
		h := mDelim2 * em
		if st == 0 {
			h = mDelim1 * em
		}
		lb, rb := l.delimOfHeight(n.l, h, em, st), l.delimOfHeight(n.r, h, em, st)
		out := &mBox{class: "ord", w: lb.w + b.w + rb.w}
		out.add(lb, 0, 0)
		out.add(b, lb.w, 0)
		out.add(rb, lb.w+b.w, 0)
		out.h, out.d = max(lb.h, b.h, rb.h), max(lb.d, b.d, rb.d)
		return out
	}
	return b
}

func (l *mLayout) supsub(n *mNode, st int) *mBox {
	em := l.em(st)
	base := l.node(n.base, st)
	if n.base.kind == mkOp && (n.base.limits == 1 || n.base.limits == 0 && n.base.dlim && st == 0) {
		return l.limits(base, n, st)
	}
	if n.base.kind == mkBrace { // the brace's label, over or under it
		b := l.limits(base, n, st)
		b.class = "ord"
		return b
	}
	ss := mSupStyle(st)
	sem := l.em(ss)
	var sup, sub *mBox
	if n.a != nil {
		sup = l.node(n.a, ss)
	}
	if n.b != nil {
		sub = l.node(n.b, ss)
	}
	var supShift, subShift float32
	if !base.char {
		supShift = base.h - mSupDrop*sem
		subShift = base.d + mSubDrop*sem
	}
	th := mRule * em
	xh := mxHeight * em
	b := &mBox{class: base.class}
	b.add(base, 0, 0)
	b.h, b.d = base.h, base.d
	ic := base.ic
	if n.base.kind == mkOp && n.base.text != "" {
		ic = 0
	}
	if sup != nil {
		min := mSup2 * em
		if st == 0 {
			min = mSup1 * em
		}
		supShift = max(supShift, min, sup.d+xh/4)
	}
	if sub != nil {
		if sup == nil {
			subShift = max(subShift, mSub1*em, sub.h-xh*4/5)
		} else {
			subShift = max(subShift, mSub2*em)
			if gap := (supShift - sup.d) - (sub.h - subShift); gap < 4*th {
				subShift = 4*th - (supShift - sup.d) + sub.h
				if psi := xh*4/5 - (supShift - sup.d); psi > 0 {
					supShift += psi
					subShift -= psi
				}
			}
		}
	}
	w := base.w
	if sup != nil {
		b.add(sup, base.w+ic, -supShift)
		w = max(w, base.w+ic+sup.w)
		b.h = max(b.h, supShift+sup.h)
		b.d = max(b.d, sup.d-supShift)
	}
	if sub != nil {
		// KaTeX draws an operator with its italic correction as a right
		// margin and pulls the subscript back by it: under the glyph's
		// advance, as for any other base.
		x := base.w
		b.add(sub, x, subShift)
		w = max(w, x+sub.w)
		b.d = max(b.d, subShift+sub.d)
		b.h = max(b.h, sub.h-subShift)
	}
	b.w = w + mScriptSp*em
	return b
}

// limits sets an operator's scripts above and below it.
func (l *mLayout) limits(op *mBox, n *mNode, st int) *mBox {
	em := l.em(st)
	ss := mSupStyle(st)
	var sup, sub *mBox
	w := op.w
	if n.a != nil {
		sup = l.node(n.a, ss)
		w = max(w, sup.w)
	}
	if n.b != nil {
		sub = l.node(n.b, ss)
		w = max(w, sub.w)
	}
	b := &mBox{class: "op", w: w}
	b.add(op, (w-op.w)/2, 0)
	b.h, b.d = op.h, op.d
	if sup != nil {
		gap := max(mBigOp1*em, mBigOp3*em-sup.d)
		y := op.h + gap + sup.d
		b.add(sup, (w-sup.w)/2+op.ic/2, -y)
		b.h = y + sup.h + mBigOp5*em
	}
	if sub != nil {
		gap := max(mBigOp2*em, mBigOp4*em-sub.h)
		y := op.d + gap + sub.h
		b.add(sub, (w-sub.w)/2-op.ic/2, y)
		b.d = y + sub.d + mBigOp5*em
	}
	return b
}

func (l *mLayout) sqrt(n *mNode, st int) *mBox {
	em := l.em(st)
	body := l.node(n.base, st)
	th := mRule * em
	phi := th
	if st == 0 {
		phi = mxHeight * em
	}
	clr := th + phi/4
	need := body.h + body.d + clr + th
	// The radical sign: the smallest of KaTeX's that reaches.
	var surd *mBox
	for _, f := range []string{"Main-Regular", "Size1-Regular", "Size2-Regular", "Size3-Regular", "Size4-Regular"} {
		m := mathMetrics[f][0x221a]
		if (m[0]+m[1])*em >= need || f == "Size4-Regular" {
			if (m[0]+m[1])*em >= need {
				surd = l.glyphBox(0x221a, f, em, "ord")
			}
			break
		}
	}
	var surdW, surdH, surdD float32
	if surd != nil {
		surdW, surdH, surdD = surd.w, surd.h, surd.d
		if extra := (surdH + surdD - th) - (body.h + body.d + clr); extra > 0 {
			clr += extra / 2
		}
	}
	top := body.h + clr + th // the top of the bar
	b := &mBox{class: "ord"}
	if surd != nil {
		// The sign's top meets the bar.
		y := -top + surdH
		b.add(surd, 0, y)
		b.d = max(body.d, y+surdD)
	} else { // taller than KaTeX's largest: drawn
		surdW = 1.056 * em
		bottom := body.d + clr/2
		h := top + bottom
		b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
			var pa ui.Path
			pa.MoveTo(x+0.1*surdW, y+bottom-h*0.45)
			pa.LineTo(x+0.25*surdW, y+bottom-h*0.52)
			pa.LineTo(x+0.5*surdW, y+bottom)
			pa.LineTo(x+surdW, y-top+th/2)
			p.StrokePath(&pa, th*1.2, c)
		}})
		b.d = max(body.d, bottom)
	}
	b.add(body, surdW, 0)
	b.items = append(b.items, mRuleItem(surdW, -top, body.w+0.05*em, th))
	b.w = surdW + body.w + 0.05*em
	b.h = top + th
	if n.a != nil { // the index, raised, overlapping the sign
		idx := l.node(n.a, 3)
		raise := 0.6 * (b.h - b.d)
		out := &mBox{class: "ord"}
		lead := 5 * mMu * em
		out.add(idx, lead, -raise)
		x := max(lead+idx.w-10*mMu*em, 0)
		out.add(b, x, 0)
		out.w = x + b.w
		out.h, out.d = max(b.h, raise+idx.h), b.d
		return out
	}
	return b
}

// delimOfHeight is delimiter r at least h tall, centered on the axis:
// KaTeX's sized glyphs, then a drawn one.
func (l *mLayout) delimOfHeight(r rune, h, em float32, st int) *mBox {
	axis := mAxis * em
	if r == 0 {
		return &mBox{w: mNullDelim * em, class: "ord"}
	}
	center := func(b *mBox) *mBox {
		y := -axis + (b.h-b.d)/2
		for i := range b.items {
			b.items[i].y += y
		}
		total := b.h + b.d
		b.h, b.d = total/2+axis, total/2-axis
		b.char = false
		return b
	}
	if r == '|' || r == 0x2016 { // rules
		h = max(h, 1.0*em)
		th := 0.056 * em
		b := &mBox{w: 0.278 * em, class: "ord"}
		xs := []float32{(b.w - th) / 2}
		if r == 0x2016 {
			b.w = 0.5 * em
			xs = []float32{0.14 * em, 0.5*em - 0.14*em - th}
		}
		for _, x := range xs {
			b.items = append(b.items, mRuleItem(x, -h/2-axis, th, h))
		}
		b.h, b.d = h/2+axis, h/2-axis
		return b
	}
	ch := r
	for _, f := range []string{"Main-Regular", "Size1-Regular", "Size2-Regular", "Size3-Regular", "Size4-Regular"} {
		m, ok := mathMetrics[f][ch]
		if !ok {
			continue
		}
		if (m[0]+m[1])*em >= h*0.98 {
			return center(l.glyphBox(ch, f, em, "ord"))
		}
	}
	return l.drawnDelim(r, h, em)
}

// drawnDelim draws a delimiter taller than KaTeX's sized glyphs.
func (l *mLayout) drawnDelim(r rune, h, em float32) *mBox {
	axis := mAxis * em
	w := 0.875 * em
	th := 0.08 * em
	switch r {
	case '[', ']', 0x230a, 0x230b, 0x2308, 0x2309:
		w = 0.667 * em
	case 0x27e8, 0x27e9:
		w = 0.806 * em
	}
	b := &mBox{w: w, h: h/2 + axis, d: h/2 - axis, class: "ord"}
	b.items = []mItem{{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
		top, bot := y-h/2-axis, y+h/2-axis
		mid := (top + bot) / 2
		l, rr := x+0.2*w, x+0.8*w
		var pa ui.Path
		switch r {
		case '(':
			pa.MoveTo(rr, top).QuadTo(l-0.15*w, mid, rr, bot).LineTo(rr-th*0.3, bot).QuadTo(l+th-0.15*w, mid, rr-th*0.3, top).Close()
			p.FillPath(&pa, c)
		case ')':
			pa.MoveTo(l, top).QuadTo(rr+0.15*w, mid, l, bot).LineTo(l+th*0.3, bot).QuadTo(rr-th+0.15*w, mid, l+th*0.3, top).Close()
			p.FillPath(&pa, c)
		case '[', 0x230a, 0x2308:
			p.Fill(ui.Rect{X: l + 0.1*w, Y: top, W: th * 0.6, H: bot - top}, c, 0)
			if r != 0x230a {
				p.Fill(ui.Rect{X: l + 0.1*w, Y: top, W: 0.45 * w, H: th * 0.5}, c, 0)
			}
			if r != 0x2308 {
				p.Fill(ui.Rect{X: l + 0.1*w, Y: bot - th*0.5, W: 0.45 * w, H: th * 0.5}, c, 0)
			}
		case ']', 0x230b, 0x2309:
			p.Fill(ui.Rect{X: rr - 0.1*w - th*0.6, Y: top, W: th * 0.6, H: bot - top}, c, 0)
			if r != 0x230b {
				p.Fill(ui.Rect{X: rr - 0.1*w - 0.45*w, Y: top, W: 0.45 * w, H: th * 0.5}, c, 0)
			}
			if r != 0x2309 {
				p.Fill(ui.Rect{X: rr - 0.1*w - 0.45*w, Y: bot - th*0.5, W: 0.45 * w, H: th * 0.5}, c, 0)
			}
		case '{', '}':
			cx := x + w/2
			s := float32(1)
			if r == '}' {
				s = -1
			}
			a, z := cx+s*0.22*w, cx-s*0.22*w
			pa.MoveTo(a, top).
				CubeTo(cx, top, cx, top+0.05*h, cx, top+0.12*h).
				LineTo(cx, mid-0.1*h).
				CubeTo(cx, mid-0.02*h, z+s*0.05*w, mid, z, mid).
				CubeTo(z+s*0.05*w, mid, cx, mid+0.02*h, cx, mid+0.1*h).
				LineTo(cx, bot-0.12*h).
				CubeTo(cx, bot-0.05*h, cx, bot, a, bot)
			p.StrokePath(&pa, th*0.7, c)
		case 0x27e8:
			pa.MoveTo(rr, top).LineTo(l, mid).LineTo(rr, bot)
			p.StrokePath(&pa, th*0.6, c)
		case 0x27e9:
			pa.MoveTo(l, top).LineTo(rr, mid).LineTo(l, bot)
			p.StrokePath(&pa, th*0.6, c)
		default:
			p.Fill(ui.Rect{X: x + w/2 - th/3, Y: top, W: th * 0.66, H: bot - top}, c, 0)
		}
	}}}
	return b
}

// delimHeight is how tall \left and \right make delimiters around body.
func (l *mLayout) delimHeight(body *mBox, st int) float32 {
	em := l.em(st)
	axis := mAxis * em
	maxDist := max(body.h-axis, body.d+axis)
	return max(maxDist/500*901, 2*maxDist-0.5*em)
}

func mathHasMiddle(kids []*mNode) bool {
	for _, k := range kids {
		if k.kind == mkMiddle {
			return true
		}
	}
	return false
}

// wrapDelims wraps body in delimiters as \left and \right size them.
func (l *mLayout) wrapDelims(body *mBox, lr, rr rune, st int) *mBox {
	em := l.em(st)
	h := l.delimHeight(body, st)
	lb, rb := l.delimOfHeight(lr, h, em, st), l.delimOfHeight(rr, h, em, st)
	b := &mBox{class: "inner", w: lb.w + body.w + rb.w}
	b.add(lb, 0, 0)
	b.add(body, lb.w, 0)
	b.add(rb, lb.w+body.w, 0)
	b.h, b.d = max(lb.h, body.h, rb.h), max(lb.d, body.d, rb.d)
	return b
}

func (l *mLayout) accent(n *mNode, st int) *mBox {
	em := l.em(st)
	body := l.node(n.base, st)
	b := &mBox{class: "ord", w: body.w, h: body.h, d: body.d}
	b.add(body, 0, 0)
	xh := mxHeight * em
	skew := float32(0)
	if body.char {
		skew = body.skew
	}
	if n.ch != 0 {
		acc := l.glyphBox(n.ch, "Main-Regular", em, "ord")
		clr := min(body.h, xh)
		y := -(body.h - clr)
		b.add(acc, (body.w-acc.w)/2+skew, y)
		b.h = max(b.h, -y+acc.h)
		return b
	}
	// Drawn: \vec, \widehat, \widetilde, \widecheck and the arrows, the
	// \under ones below.
	th := mRule * em
	if strings.HasPrefix(n.text, `\under`) {
		hh := 0.18 * em
		ay := body.d + 0.1*em + hh/2
		w := body.w
		kind := n.text
		b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
			mathDrawArrow(p, x, x+w, y+ay, hh, th, c, kind != `\underrightarrow`, kind != `\underleftarrow`)
		}})
		b.d = ay + hh/2 + th
		return b
	}
	top := max(body.h, xh) + 0.1*em
	w := body.w
	x0 := float32(0)
	if n.text == `\vec` {
		w = min(max(body.w*0.8, 0.4*em), 0.5*em)
		x0 = (body.w-w)/2 + skew
	}
	hh := 0.18 * em
	kind := n.text
	b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
		var pa ui.Path
		ay := y - top - hh/2
		switch kind {
		case `\widehat`:
			pa.MoveTo(x+x0, y-top).LineTo(x+x0+w/2, y-top-hh).LineTo(x+x0+w, y-top)
			p.StrokePath(&pa, th*1.1, c)
		case `\widetilde`:
			pa.MoveTo(x+x0, y-top-hh*0.2).CubeTo(x+x0+w*0.25, y-top-hh*1.2, x+x0+w*0.5, y-top+hh*0.2, x+x0+w*0.75, y-top-hh*0.6).
				LineTo(x+x0+w, y-top-hh)
			p.StrokePath(&pa, th*1.1, c)
		case `\widecheck`:
			pa.MoveTo(x+x0, y-top-hh).LineTo(x+x0+w/2, y-top).LineTo(x+x0+w, y-top-hh)
			p.StrokePath(&pa, th*1.1, c)
		case `\overleftrightarrow`:
			mathDrawArrow(p, x+x0, x+x0+w, ay, hh, th, c, true, true)
		case `\overleftarrow`:
			p.Line(x+x0+th, ay, x+x0+w, ay, th, c)
			pa.MoveTo(x+x0+hh, ay-hh*0.7).LineTo(x+x0, ay).LineTo(x+x0+hh, ay+hh*0.7)
			p.StrokePath(&pa, th, c)
		default: // \vec, \overrightarrow
			p.Line(x+x0, ay, x+x0+w-th, ay, th, c)
			pa.MoveTo(x+x0+w-hh, ay-hh*0.7).LineTo(x+x0+w, ay).LineTo(x+x0+w-hh, ay+hh*0.7)
			p.StrokePath(&pa, th, c)
		}
	}})
	b.h = max(b.h, top+hh+th)
	return b
}

// brace is \overbrace or \underbrace: a horizontal brace over or under
// base, drawn.
func (l *mLayout) brace(n *mNode, st int) *mBox {
	em := l.em(st)
	body := l.node(n.base, st)
	gap, bh, th := 0.1*em, 0.3*em, 0.07*em
	b := &mBox{class: "ord", w: body.w, h: body.h, d: body.d}
	b.add(body, 0, 0)
	over := n.bar
	var y0 float32 // the brace's flat edge, below the baseline positive
	if over {
		y0 = -(body.h + gap)
		b.h = body.h + gap + bh
	} else {
		y0 = body.d + gap
		b.d = body.d + gap + bh
	}
	w := body.w
	b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
		s := float32(1) // the tip's direction: up for over
		if over {
			s = -1
		}
		e := y + y0           // the ends
		m := e + s*bh*0.5     // the long runs
		tip := e + s*bh       // the middle tip
		r := min(bh*0.5, w/4) // the curl's run
		cx := x + w/2
		var pa ui.Path
		pa.MoveTo(x, e).QuadTo(x, m, x+r, m).LineTo(cx-r, m).QuadTo(cx, m, cx, tip).
			QuadTo(cx, m, cx+r, m).LineTo(x+w-r, m).QuadTo(x+w, m, x+w, e)
		p.StrokePath(&pa, th, c)
	}})
	return b
}

// mathDrawArrow draws a horizontal arrow from l to r at y, its heads hh
// tall at the ends asked for.
func mathDrawArrow(p *ui.Painter, l, r, y, hh, th float32, c ui.Color, left, right bool) {
	p.Line(l, y, r, y, th, c)
	var pa ui.Path
	if left {
		pa.MoveTo(l+hh, y-hh*0.7).LineTo(l, y).LineTo(l+hh, y+hh*0.7)
	}
	if right {
		pa.MoveTo(r-hh, y-hh*0.7).LineTo(r, y).LineTo(r-hh, y+hh*0.7)
	}
	p.StrokePath(&pa, th, c)
}

// xarrow is \xrightarrow and kin: an arrow as long as its labels, text
// over it and under it, on the axis.
func (l *mLayout) xarrow(n *mNode, st int) *mBox {
	em := l.em(st)
	ss := mSupStyle(st)
	var sup, sub *mBox
	lw := float32(0)
	if n.a != nil {
		sup = l.node(n.a, ss)
		lw = max(lw, sup.w)
	}
	if n.b != nil {
		sub = l.node(n.b, ss)
		lw = max(lw, sub.w)
	}
	w := max(lw+0.857*em, 1.5*em)
	axis := mAxis * em
	th := mRule * em
	hh := 0.18 * em
	b := &mBox{class: "rel", w: w + 0.556*em, h: axis + hh, d: max(0, hh-axis)}
	x0 := 0.278 * em
	if sup != nil && sup.w > 0 {
		y := axis + hh + 0.1*em + sup.d
		b.add(sup, x0+(w-sup.w)/2, -y)
		b.h = max(b.h, y+sup.h)
	}
	if sub != nil && sub.w > 0 {
		y := -axis + hh + 0.15*em + sub.h
		b.add(sub, x0+(w-sub.w)/2, y)
		b.d = max(b.d, y+sub.d)
	}
	kind := n.text
	b.items = append(b.items, mItem{draw: func(p *ui.Painter, x, y float32, c ui.Color) {
		ay := y - axis
		l, r := x+x0, x+x0+w
		double := kind == `\xRightarrow` || kind == `\xLeftarrow` || kind == `\xLeftrightarrow`
		left := kind == `\xleftarrow` || kind == `\xLeftarrow` || kind == `\xleftrightarrow` || kind == `\xLeftrightarrow` || kind == `\xhookleftarrow`
		right := !left || kind == `\xleftrightarrow` || kind == `\xLeftrightarrow`
		if kind == `\xlongequal` {
			left, right, double = false, false, true
		}
		if double {
			p.Line(l, ay-1.5*th, r, ay-1.5*th, th, c)
			p.Line(l, ay+1.5*th, r, ay+1.5*th, th, c)
		} else {
			p.Line(l, ay, r, ay, th, c)
		}
		var pa ui.Path
		if right {
			pa.MoveTo(r-hh, ay-hh*0.8).QuadTo(r-hh*0.4, ay-hh*0.15, r, ay).QuadTo(r-hh*0.4, ay+hh*0.15, r-hh, ay+hh*0.8)
		}
		if left {
			pa.MoveTo(l+hh, ay-hh*0.8).QuadTo(l+hh*0.4, ay-hh*0.15, l, ay).QuadTo(l+hh*0.4, ay+hh*0.15, l+hh, ay+hh*0.8)
		}
		switch kind {
		case `\xmapsto`:
			p.Line(l, ay-hh*0.7, l, ay+hh*0.7, th, c)
		case `\xhookrightarrow`:
			pa.MoveTo(l, ay).QuadTo(l-hh, ay, l-hh, ay-hh*0.5).QuadTo(l-hh, ay-hh, l, ay-hh)
		case `\xhookleftarrow`:
			pa.MoveTo(r, ay).QuadTo(r+hh, ay, r+hh, ay-hh*0.5).QuadTo(r+hh, ay-hh, r, ay-hh)
		}
		p.StrokePath(&pa, th, c)
	}})
	return b
}

func (l *mLayout) array(n *mNode, st int) *mBox {
	cs := n.style
	if cs == 1 && st > 1 {
		cs = st
	}
	em := l.em(st)
	cem := l.em(cs)
	cols := 0
	for _, r := range n.rows {
		cols = max(cols, len(r))
	}
	boxes := make([][]*mBox, len(n.rows))
	colW := make([]float32, cols)
	rowH := make([]float32, len(n.rows))
	rowD := make([]float32, len(n.rows))
	skip := mArraySkip * cem
	if n.stretch > 0 {
		skip *= n.stretch
	}
	for i, r := range n.rows {
		rowH[i], rowD[i] = 0.7*skip, 0.3*skip
		for j, cell := range r {
			b := l.hlist(cell, cs)
			boxes[i] = append(boxes[i], b)
			colW[j] = max(colW[j], b.w)
			rowH[i], rowD[i] = max(rowH[i], b.h), max(rowD[i], b.d)
		}
		if i < len(n.rows)-1 {
			rowD[i] += n.jot * cem
		}
	}
	align := func(j int) byte {
		a := n.align
		if len(a) == 0 {
			return 'c'
		}
		if a == "rl" { // align: pairs of right and left
			return a[j%2]
		}
		if j < len(a) {
			return a[j]
		}
		return a[len(a)-1]
	}
	gap := func(j int) float32 { // before column j > 0
		if n.align == "rl" {
			if j%2 == 1 {
				return 0
			}
			return 1 * em
		}
		return n.colsep * em
	}
	var total float32
	for i := range n.rows {
		total += rowH[i] + rowD[i]
	}
	axis := mAxis * em
	b := &mBox{class: "ord", h: total/2 + axis, d: total/2 - axis}
	y := -b.h
	for i := range n.rows {
		y += rowH[i]
		x := float32(0)
		for j := 0; j < cols; j++ {
			if j > 0 {
				x += gap(j)
			}
			if j < len(boxes[i]) {
				cb := boxes[i][j]
				cx := x
				switch align(j) {
				case 'c':
					cx += (colW[j] - cb.w) / 2
				case 'r':
					cx += colW[j] - cb.w
				}
				b.add(cb, cx, y)
			}
			x += colW[j]
		}
		b.w = max(b.w, x)
		y += rowD[i]
	}
	if n.l != 0 || n.r != 0 { // padding inside delimiters
		pad := 0.2 * em
		inner := &mBox{class: "ord", w: b.w + 2*pad, h: b.h, d: b.d}
		inner.add(b, pad, 0)
		return inner
	}
	return b
}

// ---- the app's ----

// mathRender is laid out math, or its failure.
type mathRender struct {
	box  *mBox
	ok   bool
	gen  uint64 // the fonts it was measured with (ui.TextGeneration)
	used uint64
}

const mathCacheMax = 512

var (
	mathCacheMu  sync.Mutex
	mathCache    = map[mathKey]*mathRender{}
	mathCacheSeq uint64
)

type mathKey struct {
	tex     string
	size    float32
	display bool
}

// mathLayout lays out tex at text size size (display style when
// display), keeping it in a bounded LRU cache.
func mathLayout(tex string, size float32, display bool) (*mBox, bool) {
	mathRegisterFonts()
	k := mathKey{tex, size, display}
	gen := ui.TextGeneration()
	mathCacheMu.Lock()
	if r := mathCache[k]; r != nil && r.gen == gen {
		mathCacheSeq++
		r.used = mathCacheSeq
		mathCacheMu.Unlock()
		return r.box, r.ok
	}
	mathCacheMu.Unlock()
	r := &mathRender{gen: gen}
	if n, ok := mathParse(strings.TrimSpace(tex)); ok {
		l := &mLayout{base: size * mKaTeXScale}
		st := 1
		if display {
			st = 0
		}
		r.box, r.ok = l.node(n, st), true
	}
	mathCacheMu.Lock()
	mathCacheSeq++
	r.used = mathCacheSeq
	if _, exists := mathCache[k]; !exists {
		for len(mathCache) >= mathCacheMax {
			var oldestKey mathKey
			var oldestUsed uint64
			first := true
			for ek, ev := range mathCache {
				if first || ev.used < oldestUsed {
					oldestKey, oldestUsed, first = ek, ev.used, false
				}
			}
			delete(mathCache, oldestKey)
		}
	}
	mathCache[k] = r
	mathCacheMu.Unlock()
	return r.box, r.ok
}

// msgInlineMath is Options.InlineMath: math within text, in color fg.
func msgInlineMath(fg ui.Color) func(tex string, size float32) (markdown.InlineObject, bool) {
	return func(tex string, size float32) (markdown.InlineObject, bool) {
		b, ok := mathLayout(tex, size, false)
		if !ok || b.w <= 0 {
			return markdown.InlineObject{}, false
		}
		return markdown.InlineObject{Width: b.w, Height: b.h, Depth: b.d, Draw: func(p *ui.Painter, r ui.Rect) {
			b.paint(p, r.X, r.Y+b.h, fg)
		}}, true
	}
}

// msgMathBlock builds display math ($$…$$) as .katex-display does:
// centered, a margin of 1em above and below, scrolling sideways when wider
// than the reply. TeX it cannot read shows as TeX.
func msgMathBlock(c *ui.Context, tex string, size float32, fg, muted ui.Color, mono string) {
	b, ok := mathLayout(tex, size, true)
	// Centered, the scroller as wide as its math, at most the reply.
	ui.Column(c).AlignSelf(ui.Stretch).AlignItems(ui.Center).Margin(size, 0).Children(func() {
		sc := ui.ScrollHorizontal(c).MaxWidthPercent(100)
		if !ok {
			sc.Children(func() {
				ui.Text(c, tex).Font(mono).FontSize(size * 0.9).TextColor(muted).NoWrap().Shrink(0)
			})
			return
		}
		sc.Label(tex).Children(func() {
			ui.Box(c).Size(b.w+2, b.h+b.d+2).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
				b.paint(p, r.X+1, r.Y+1+b.h, fg)
			})
		})
	})
}

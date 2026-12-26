package htmlmd

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/net/html"
)

// JSError is an exception the JavaScript would have thrown; Msg is V8's
// message, so a caller that reports it says what Node would have said.
type JSError struct{ Msg string }

func (e *JSError) Error() string { return e.Msg }

// ToMarkdown is the tools' htmlToMarkdown: Turndown (gfm, fenced code, atx
// headings) followed by trimming each line's end, folding blank-line runs and
// trimming the whole.
func ToMarkdown(input string) (md string, err error) {
	raw, err := Turndown(input)
	if err != nil {
		return "", err
	}
	lines := strings.Split(raw, "\n")
	for i, l := range lines {
		lines[i] = JSTrimEnd(l)
	}
	out := strings.Join(lines, "\n")
	out = manyNewlines.ReplaceAllString(out, "\n\n")
	return JSTrim(out), nil
}

var manyNewlines = lazyre.New(`\n{3,}`)

// Turndown is TurndownService.turndown(input) with the tools' options.
func Turndown(input string) (out string, err error) {
	if input == "" {
		return "", nil
	}
	doc := Parse(`<x-turndown id="turndown-root">` + input + `</x-turndown>`)
	var root *html.Node
	Walk(doc, func(n *html.Node) bool {
		if v, ok := Attr(n, "id"); ok && v == "turndown-root" {
			root = n
			return false
		}
		return true
	})
	if root == nil {
		return "", nil
	}
	// A <template>'s children are its content fragment, not its childNodes.
	var templates []*html.Node
	Walk(root, func(n *html.Node) bool {
		if IsHTMLElement(n, "template") {
			templates = append(templates, n)
		}
		return true
	})
	for _, t := range templates {
		for t.FirstChild != nil {
			t.RemoveChild(t.FirstChild)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			if je, ok := r.(*JSError); ok {
				out, err = "", je
				return
			}
			panic(r)
		}
	}()
	collapseWhitespace(root)
	c := &conv{flags: map[*html.Node]*nodeFlags{}}
	s := c.process(root)
	s = join(s, "")
	s = leadingTRN.ReplaceAllString(s, "")
	s = strings.TrimRightFunc(s, IsJSSpace)
	return s, nil
}

var leadingTRN = lazyre.New(`^[\t\r\n]+`)

var blockElements = set("ADDRESS", "ARTICLE", "ASIDE", "AUDIO", "BLOCKQUOTE", "BODY", "CANVAS",
	"CENTER", "DD", "DIR", "DIV", "DL", "DT", "FIELDSET", "FIGCAPTION", "FIGURE",
	"FOOTER", "FORM", "FRAMESET", "H1", "H2", "H3", "H4", "H5", "H6", "HEADER",
	"HGROUP", "HR", "HTML", "ISINDEX", "LI", "MAIN", "MENU", "NAV", "NOFRAMES",
	"NOSCRIPT", "OL", "OUTPUT", "P", "PRE", "SECTION", "TABLE", "TBODY", "TD",
	"TFOOT", "TH", "THEAD", "TR", "UL")

var voidElements = set("AREA", "BASE", "BR", "COL", "COMMAND", "EMBED", "HR", "IMG", "INPUT",
	"KEYGEN", "LINK", "META", "PARAM", "SOURCE", "TRACK", "WBR")

var meaningfulWhenBlank = set("A", "TABLE", "THEAD", "TBODY", "TFOOT", "TH", "TD", "IFRAME", "SCRIPT", "AUDIO", "VIDEO")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

func isBlock(n *html.Node) bool { return n.Type == html.ElementNode && blockElements[NodeName(n)] }
func isVoid(n *html.Node) bool  { return n.Type == html.ElementNode && voidElements[NodeName(n)] }

// has is Turndown's has(): some descendant matches getElementsByTagName for
// one of the names, which in an HTML document means an HTML element whose
// upper-cased name is listed (or a foreign one spelt exactly so).
func has(n *html.Node, names map[string]bool) bool {
	if n.Type != html.ElementNode {
		return false
	}
	found := false
	Walk(n, func(d *html.Node) bool {
		if d.Type != html.ElementNode {
			return true
		}
		name := d.Data
		if d.Namespace == "" {
			name = strings.ToUpper(name)
		}
		if names[name] {
			found = true
			return false
		}
		return true
	})
	return found
}

// collapseWhitespace is Turndown's port of collapse-whitespace.
func collapseWhitespace(element *html.Node) {
	isPre := func(n *html.Node) bool { return NodeName(n) == "PRE" }
	if element.FirstChild == nil || isPre(element) {
		return
	}
	next := func(prev, cur *html.Node) *html.Node {
		if (prev != nil && prev.Parent == cur) || isPre(cur) {
			if cur.NextSibling != nil {
				return cur.NextSibling
			}
			return cur.Parent
		}
		if cur.FirstChild != nil {
			return cur.FirstChild
		}
		if cur.NextSibling != nil {
			return cur.NextSibling
		}
		return cur.Parent
	}
	remove := func(n *html.Node) *html.Node {
		nx := n.NextSibling
		if nx == nil {
			nx = n.Parent
		}
		n.Parent.RemoveChild(n)
		return nx
	}
	var prevText *html.Node
	keepLeadingWs := false
	var prev *html.Node
	node := next(prev, element)
	for node != element {
		switch node.Type {
		case html.TextNode:
			text := asciiWsRun.ReplaceAllString(node.Data, " ")
			if (prevText == nil || strings.HasSuffix(prevText.Data, " ")) && !keepLeadingWs && strings.HasPrefix(text, " ") {
				text = text[1:]
			}
			if text == "" {
				node = remove(node)
				continue
			}
			node.Data = text
			prevText = node
		case html.ElementNode:
			if isBlock(node) || NodeName(node) == "BR" {
				if prevText != nil {
					prevText.Data = strings.TrimSuffix(prevText.Data, " ")
				}
				prevText = nil
				keepLeadingWs = false
			} else if isVoid(node) || isPre(node) {
				prevText = nil
				keepLeadingWs = true
			} else if prevText != nil {
				keepLeadingWs = false
			}
		default:
			node = remove(node)
			continue
		}
		nx := next(prev, node)
		prev = node
		node = nx
	}
	if prevText != nil {
		prevText.Data = strings.TrimSuffix(prevText.Data, " ")
		if prevText.Data == "" {
			remove(prevText)
		}
	}
}

var asciiWsRun = lazyre.New(`[ \r\n\t]+`)

type nodeFlags struct {
	isBlock, isCode, isBlank bool
	leading, trailing        string
}

type conv struct {
	flags map[*html.Node]*nodeFlags
}

func (c *conv) isCode(n *html.Node) bool {
	if f := c.flags[n]; f != nil {
		return f.isCode
	}
	return false
}

func (c *conv) decorate(n *html.Node) *nodeFlags {
	f := &nodeFlags{}
	f.isBlock = isBlock(n)
	f.isCode = NodeName(n) == "CODE" || c.isCode(n.Parent)
	f.isBlank = isVoidOrBlank(n)
	if !f.isBlock {
		lead, leadA, leadN, trail, trailN, trailA := edgeWhitespace(TextContent(n))
		f.leading, f.trailing = lead, trail
		if leadA != "" && flanked(n, true) {
			f.leading = leadN
		}
		if trailA != "" && flanked(n, false) {
			f.trailing = trailN
		}
	}
	c.flags[n] = f
	return f
}

func isVoidOrBlank(n *html.Node) bool {
	name := NodeName(n)
	return !isVoid(n) && !(n.Type == html.ElementNode && meaningfulWhenBlank[name]) &&
		JSIsBlank(TextContent(n)) && !has(n, voidElements) && !has(n, meaningfulWhenBlank)
}

// edgeWhitespace is Turndown's regex
// /^(([ \t\r\n]*)(\s*))(?:(?=\S)[\s\S]*\S)?((\s*?)([ \t\r\n]*))$/.
func edgeWhitespace(s string) (leading, leadingASCII, leadingNonASCII, trailing, trailingNonASCII, trailingASCII string) {
	isA := func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }
	li := strings.IndexFunc(s, func(r rune) bool { return !IsJSSpace(r) })
	if li < 0 {
		la := strings.IndexFunc(s, func(r rune) bool { return !isA(r) })
		if la < 0 {
			la = len(s)
		}
		return s, s[:la], s[la:], "", "", ""
	}
	leading = s[:li]
	la := strings.IndexFunc(leading, func(r rune) bool { return !isA(r) })
	if la < 0 {
		la = len(leading)
	}
	leadingASCII, leadingNonASCII = leading[:la], leading[la:]
	ti := strings.LastIndexFunc(s, func(r rune) bool { return !IsJSSpace(r) })
	// ti is the start of the last non-space rune; step past it.
	for ti++; ti < len(s) && !isRuneStart(s[ti]); ti++ {
	}
	trailing = s[ti:]
	ta := strings.LastIndexFunc(trailing, func(r rune) bool { return !isA(r) })
	if ta < 0 {
		ta = 0
	} else {
		for ta++; ta < len(trailing) && !isRuneStart(trailing[ta]); ta++ {
		}
	}
	trailingNonASCII, trailingASCII = trailing[:ta], trailing[ta:]
	return
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

func flanked(n *html.Node, left bool) bool {
	sib := n.NextSibling
	if left {
		sib = n.PrevSibling
	}
	if sib == nil {
		return false
	}
	var s string
	switch {
	case sib.Type == html.TextNode:
		s = sib.Data
	case sib.Type == html.ElementNode && !isBlock(sib):
		s = TextContent(sib)
	default:
		return false
	}
	if left {
		return strings.HasSuffix(s, " ")
	}
	return strings.HasPrefix(s, " ")
}

var escapes = []struct {
	re  *lazyre.Regexp
	rep string
}{
	{lazyre.New(`\\`), `\\`},
	{lazyre.New(`\*`), `\*`},
	{lazyre.New(`^-`), `\-`},
	{lazyre.New(`^\+ `), `\+ `},
	{lazyre.New(`^(=+)`), `\$1`},
	{lazyre.New(`^(#{1,6}) `), `\$1 `},
	{lazyre.New("`"), "\\`"},
	{lazyre.New(`^~~~`), `\~~~`},
	{lazyre.New(`\[`), `\[`},
	{lazyre.New(`\]`), `\]`},
	{lazyre.New(`^>`), `\>`},
	{lazyre.New(`_`), `\_`},
	{lazyre.New(`^(\d+)\. `), `$1\. `},
}

func escapeMD(s string) string {
	for _, e := range escapes {
		s = e.re.ReplaceAllString(s, e.rep)
	}
	return s
}

// join is Turndown's join(output, replacement).
func join(output, replacement string) string {
	s1 := strings.TrimRight(output, "\n")
	s2 := strings.TrimLeft(replacement, "\n")
	nls := max(len(output)-len(s1), len(replacement)-len(s2))
	if nls > 2 {
		nls = 2
	}
	return s1 + "\n\n"[:nls] + s2
}

func (c *conv) process(parent *html.Node) string {
	var buf []byte
	for n := parent.FirstChild; n != nil; n = n.NextSibling {
		f := c.decorate(n)
		var rep string
		switch n.Type {
		case html.TextNode:
			if f.isCode {
				rep = n.Data
			} else {
				rep = escapeMD(n.Data)
			}
		case html.ElementNode:
			rep = c.replacementFor(n, f)
		}
		end := len(buf)
		for end > 0 && buf[end-1] == '\n' {
			end--
		}
		trail := len(buf) - end
		s2 := strings.TrimLeft(rep, "\n")
		nls := max(trail, len(rep)-len(s2))
		if nls > 2 {
			nls = 2
		}
		buf = append(buf[:end], "\n\n"[:nls]...)
		buf = append(buf, s2...)
	}
	return string(buf)
}

func (c *conv) replacementFor(n *html.Node, f *nodeFlags) string {
	rule := c.ruleFor(n, f)
	content := c.process(n)
	if f.leading != "" || f.trailing != "" {
		content = JSTrim(content)
	}
	return f.leading + rule(content, n, f) + f.trailing
}

type replacement func(content string, n *html.Node, f *nodeFlags) string

func lowerName(n *html.Node) string { return strings.ToLower(NodeName(n)) }

func (c *conv) ruleFor(n *html.Node, f *nodeFlags) replacement {
	if f.isBlank {
		return func(_ string, _ *html.Node, f *nodeFlags) string {
			if f.isBlock {
				return "\n\n"
			}
			return ""
		}
	}
	name := NodeName(n)
	lname := lowerName(n)
	// gfm rules, in the order Turndown's unshift leaves them.
	if isCheckbox(n) && n.Parent != nil && NodeName(n.Parent) == "LI" {
		return func(string, *html.Node, *nodeFlags) string {
			if _, checked := Attr(n, "checked"); checked {
				return "[x] "
			}
			return "[ ] "
		}
	}
	switch lname {
	case "thead", "tbody", "tfoot":
		return func(content string, _ *html.Node, _ *nodeFlags) string { return content }
	}
	if name == "TABLE" && isHeadingRow(firstRow(n)) {
		return func(content string, _ *html.Node, _ *nodeFlags) string {
			content = strings.Replace(content, "\n\n", "\n", 1)
			return "\n\n" + content + "\n\n"
		}
	}
	if lname == "tr" {
		return func(content string, n *html.Node, _ *nodeFlags) string {
			border := ""
			if isHeadingRow(n) {
				for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type != html.ElementNode {
						panic(&JSError{Msg: "node.childNodes[i].getAttribute is not a function"})
					}
					b := "---"
					al, _ := Attr(ch, "align")
					switch strings.ToLower(al) {
					case "left":
						b = ":--"
					case "right":
						b = "--:"
					case "center":
						b = ":-:"
					}
					border += cell(b, ch)
				}
			}
			if border != "" {
				return "\n" + content + "\n" + border
			}
			return "\n" + content
		}
	}
	switch lname {
	case "th", "td":
		return func(content string, n *html.Node, _ *nodeFlags) string { return cell(content, n) }
	case "del", "s", "strike":
		return func(content string, _ *html.Node, _ *nodeFlags) string { return "~" + content + "~" }
	}
	if name == "DIV" && n.FirstChild != nil && NodeName(n.FirstChild) == "PRE" {
		cls, _ := Attr(n, "class")
		if m := highlightRe.FindStringSubmatch(cls); m != nil {
			return func(string, *html.Node, *nodeFlags) string {
				return "\n\n```" + m[1] + "\n" + TextContent(n.FirstChild) + "\n```\n\n"
			}
		}
	}
	// Turndown's own rules.
	switch lname {
	case "p":
		return func(content string, _ *html.Node, _ *nodeFlags) string { return "\n\n" + content + "\n\n" }
	case "br":
		return func(string, *html.Node, *nodeFlags) string { return "  \n" }
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(lname[1] - '0')
		return func(content string, _ *html.Node, _ *nodeFlags) string {
			return "\n\n" + strings.Repeat("#", level) + " " + content + "\n\n"
		}
	case "blockquote":
		return func(content string, _ *html.Node, _ *nodeFlags) string {
			return "\n\n" + prefixLines(trimNewlines(content), "> ") + "\n\n"
		}
	case "ul", "ol":
		return func(content string, n *html.Node, _ *nodeFlags) string {
			p := n.Parent
			if p != nil && NodeName(p) == "LI" && lastElementChild(p) == n {
				return "\n" + content
			}
			return "\n\n" + content + "\n\n"
		}
	case "li":
		return listItem
	}
	if name == "PRE" && n.FirstChild != nil && NodeName(n.FirstChild) == "CODE" {
		return fencedCode
	}
	if lname == "hr" {
		return func(string, *html.Node, *nodeFlags) string { return "\n\n* * *\n\n" }
	}
	if name == "A" {
		if href, _ := Attr(n, "href"); href != "" {
			return func(content string, n *html.Node, _ *nodeFlags) string {
				href = parenRe.ReplaceAllString(href, `\$1`)
				t, _ := Attr(n, "title")
				title := cleanAttribute(t)
				if title != "" {
					title = ` "` + strings.ReplaceAll(title, `"`, `\"`) + `"`
				}
				return "[" + content + "](" + href + title + ")"
			}
		}
	}
	switch lname {
	case "em", "i":
		return func(content string, _ *html.Node, _ *nodeFlags) string {
			if JSTrim(content) == "" {
				return ""
			}
			return "_" + content + "_"
		}
	case "strong", "b":
		return func(content string, _ *html.Node, _ *nodeFlags) string {
			if JSTrim(content) == "" {
				return ""
			}
			return "**" + content + "**"
		}
	}
	if name == "CODE" {
		hasSiblings := n.PrevSibling != nil || n.NextSibling != nil
		isCodeBlock := n.Parent != nil && NodeName(n.Parent) == "PRE" && !hasSiblings
		if !isCodeBlock {
			return inlineCode
		}
	}
	if lname == "img" {
		return func(string, *html.Node, *nodeFlags) string {
			a, _ := Attr(n, "alt")
			src, _ := Attr(n, "src")
			t, _ := Attr(n, "title")
			alt, title := cleanAttribute(a), cleanAttribute(t)
			if src == "" {
				return ""
			}
			tp := ""
			if title != "" {
				tp = ` "` + title + `"`
			}
			return "![" + alt + "](" + src + tp + ")"
		}
	}
	// keep: tables without a heading row.
	if name == "TABLE" && !isHeadingRow(firstRow(n)) {
		return func(_ string, n *html.Node, f *nodeFlags) string {
			if f.isBlock {
				return "\n\n" + OuterHTML(n) + "\n\n"
			}
			return OuterHTML(n)
		}
	}
	return func(content string, _ *html.Node, f *nodeFlags) string {
		if f.isBlock {
			return "\n\n" + content + "\n\n"
		}
		return content
	}
}

var highlightRe = lazyre.New(`highlight-(?:text|source)-([a-z0-9]+)`)
var parenRe = lazyre.New(`([()])`)

// isCheckbox is `node.type === 'checkbox'`: an <input> whose type attribute
// is checkbox (case-insensitively).
func isCheckbox(n *html.Node) bool {
	if !IsHTMLElement(n, "input") {
		return false
	}
	t, _ := Attr(n, "type")
	return strings.ToLower(t) == "checkbox"
}

// firstRow is table.rows[0]: domino lists every descendant <tr>.
func firstRow(table *html.Node) *html.Node {
	var tr *html.Node
	Walk(table, func(d *html.Node) bool {
		if IsHTMLElement(d, "tr") {
			tr = d
			return false
		}
		return true
	})
	if tr == nil {
		panic(&JSError{Msg: "Cannot read properties of undefined (reading 'parentNode')"})
	}
	return tr
}

func isHeadingRow(tr *html.Node) bool {
	p := tr.Parent
	if p == nil {
		panic(&JSError{Msg: "Cannot read properties of null (reading 'nodeName')"})
	}
	if NodeName(p) == "THEAD" {
		return true
	}
	if p.FirstChild != tr || !(NodeName(p) == "TABLE" || isFirstTbody(p)) {
		return false
	}
	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if NodeName(c) != "TH" {
			return false
		}
	}
	return true
}

func isFirstTbody(el *html.Node) bool {
	if NodeName(el) != "TBODY" {
		return false
	}
	ps := el.PrevSibling
	return ps == nil || (NodeName(ps) == "THEAD" && JSIsBlank(TextContent(ps)))
}

func cell(content string, n *html.Node) string {
	prefix := " "
	if n.Parent != nil && n.Parent.FirstChild == n {
		prefix = "| "
	}
	return prefix + content + " |"
}

func lastElementChild(n *html.Node) *html.Node {
	for c := n.LastChild; c != nil; c = c.PrevSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

func trimNewlines(s string) string { return strings.TrimRight(strings.TrimLeft(s, "\n"), "\n") }

// prefixLines is s.replace(/^/gm, p): the start and every position after a
// line terminator.
func prefixLines(s, p string) string {
	var b strings.Builder
	b.WriteString(p)
	for _, r := range s {
		b.WriteRune(r)
		if IsJSLineTerminator(r) {
			b.WriteString(p)
		}
	}
	return b.String()
}

func listItem(content string, n *html.Node, _ *nodeFlags) string {
	prefix := "*   "
	if p := n.Parent; p != nil && NodeName(p) == "OL" {
		idx := -1
		for i, ch := range ElementChildren(p) {
			if ch == n {
				idx = i
				break
			}
		}
		if start, _ := Attr(p, "start"); start != "" {
			prefix = jsNumberString(jsNumber(start)+float64(idx)) + ".  "
		} else {
			prefix = strconv.Itoa(idx+1) + ".  "
		}
	}
	isParagraph := strings.HasSuffix(content, "\n")
	content = trimNewlines(content)
	if isParagraph {
		content += "\n"
	}
	content = strings.ReplaceAll(content, "\n", "\n"+strings.Repeat(" ", UTF16Len(prefix)))
	if n.NextSibling != nil {
		return prefix + content + "\n"
	}
	return prefix + content
}

var languageRe = lazyre.New(`language-([^\s\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+)`)
var fenceRunRe = lazyre.New("(?m)^`{3,}")

func fencedCode(_ string, n *html.Node, _ *nodeFlags) string {
	code := n.FirstChild
	cls, _ := Attr(code, "class")
	lang := ""
	if m := languageRe.FindStringSubmatch(cls); m != nil {
		lang = m[1]
	}
	text := TextContent(code)
	size := 3
	for _, m := range fenceRunsJS(text) {
		if m >= size {
			size = m + 1
		}
	}
	fence := strings.Repeat("`", size)
	return "\n\n" + fence + lang + "\n" + strings.TrimSuffix(text, "\n") + "\n" + fence + "\n\n"
}

// fenceRunsJS lists the lengths of /^`{3,}/gm matches, where ^ follows any
// JS line terminator.
func fenceRunsJS(s string) []int {
	var out []int
	atStart := true
	for i := 0; i < len(s); {
		if atStart && s[i] == '`' {
			j := i
			for j < len(s) && s[j] == '`' {
				j++
			}
			if j-i >= 3 {
				out = append(out, j-i)
			}
			i = j
			atStart = false
			continue
		}
		r, size := rune(s[i]), 1
		if r >= 0x80 {
			r, size = utf8.DecodeRuneInString(s[i:])
		}
		atStart = IsJSLineTerminator(r)
		i += size
	}
	return out
}

var backtickRun = lazyre.New("`+")

func inlineCode(content string, _ *html.Node, _ *nodeFlags) string {
	if content == "" {
		return ""
	}
	content = strings.ReplaceAll(content, "\r\n", " ")
	content = strings.NewReplacer("\n", " ", "\r", " ").Replace(content)
	extra := ""
	if needsCodeSpace(content) {
		extra = " "
	}
	runs := map[string]bool{}
	for _, m := range backtickRun.FindAllString(content, -1) {
		runs[m] = true
	}
	delim := "`"
	for runs[delim] {
		delim += "`"
	}
	return delim + extra + content + extra + delim
}

// needsCodeSpace is /^`|^ .*?[^ ].* $|`$/.test(s).
func needsCodeSpace(s string) bool {
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return true
	}
	if len(s) < 3 || s[0] != ' ' || s[len(s)-1] != ' ' {
		return false
	}
	inner := []rune(s[1 : len(s)-1])
	lts := 0
	at := -1
	nonSpace := false
	for i, r := range inner {
		if IsJSLineTerminator(r) {
			lts++
			at = i
		}
		if r != ' ' {
			nonSpace = true
		}
	}
	switch lts {
	case 0:
		return nonSpace
	case 1:
		return inner[at] != ' '
	}
	return false
}

// cleanAttribute is attr.replace(/(\n+\s*)+/g, '\n') (or ” when absent).
func cleanAttribute(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\n' {
			b.WriteByte('\n')
			for i+1 < len(rs) && IsJSSpace(rs[i+1]) {
				i++
			}
			continue
		}
		b.WriteRune(rs[i])
	}
	return b.String()
}

// jsNumber is JavaScript's Number(string).
func jsNumber(s string) float64 {
	s = JSTrim(s)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			v, err := strconv.ParseUint(s[2:], base, 64)
			if err != nil || strings.Contains(s, "_") {
				return math.NaN()
			}
			return float64(v)
		}
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if !jsDecimal.MatchString(s) {
		return math.NaN()
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return v
		}
		return math.NaN()
	}
	return v
}

var jsDecimal = lazyre.New(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// jsNumberString is Number.prototype.toString().
func jsNumberString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	a := math.Abs(f)
	if a >= 1e-7 && a < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	// Go writes 1e+21 / 1e-07; JS writes 1e+21 / 1e-7.
	mant, exp, _ := strings.Cut(s, "e")
	sign := exp[0]
	exp = strings.TrimLeft(exp[1:], "0")
	return mant + "e" + string(sign) + exp
}

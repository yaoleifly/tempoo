package iabfetch

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/net/html"

	"github.com/yetone/alma/server-go/internal/htmlmd"
)

var skipTags = map[string]bool{
	"SCRIPT": true, "STYLE": true, "NOSCRIPT": true, "TEMPLATE": true, "HEAD": true, "TITLE": true, "META": true, "LINK": true,
	"SVG": true, "CANVAS": true, "IFRAME": true, "OBJECT": true, "EMBED": true, "SELECT": true, "DATALIST": true,
}

var blockTags = map[string]bool{
	"ADDRESS": true, "ARTICLE": true, "ASIDE": true, "BLOCKQUOTE": true, "BODY": true, "CAPTION": true, "DD": true,
	"DETAILS": true, "DIALOG": true, "DIV": true, "DL": true, "DT": true, "FIELDSET": true, "FIGCAPTION": true,
	"FIGURE": true, "FOOTER": true, "FORM": true, "HEADER": true, "HGROUP": true, "HR": true, "LEGEND": true,
	"LI": true, "MAIN": true, "MENU": true, "NAV": true, "OL": true, "PRE": true, "SECTION": true, "SUMMARY": true,
	"TABLE": true, "TBODY": true, "TFOOT": true, "THEAD": true, "TR": true, "UL": true,
}

// paragraphTags take innerText's two-line break.
var paragraphTags = map[string]bool{"P": true, "H1": true, "H2": true, "H3": true, "H4": true, "H5": true, "H6": true}

// jsWS is JS's \s (WhiteSpace and LineTerminator).
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	jsSpaceRun = lazyre.New(`[` + jsWS + `]+`)
	// /(^|;)\s*display\s*:\s*none/i: without the u flag, /i folds ASCII
	// letters only (Go's (?i) would also take ſ for s).
	displayNone = lazyre.New(`(?:^|;)[` + jsWS + `]*[dD][iI][sS][pP][lL][aA][yY][` + jsWS + `]*:[` + jsWS + `]*[nN][oO][nN][eE]`)
	manyBreaks  = lazyre.New(`\n{3,}`)
)

// tagName is el.tagName.toUpperCase().
func tagName(n *html.Node) string { return strings.ToUpper(n.Data) }

// jsLowerIs reports s.toLowerCase() === want for an ASCII want: Go lowers
// İ to i, JS to i and a combining dot.
func jsLowerIs(s, want string) bool {
	return !strings.ContainsRune(s, 'İ') && strings.ToLower(s) == want
}

func isHidden(n *html.Node) bool {
	if _, ok := htmlmd.Attr(n, "hidden"); ok {
		return true
	}
	style, _ := htmlmd.Attr(n, "style")
	if displayNone.MatchString(style) {
		return true
	}
	if n.Namespace == "" && n.Data == "input" {
		t, _ := htmlmd.Attr(n, "type")
		return jsLowerIs(t, "hidden")
	}
	return false
}

func hasPrevElement(n *html.Node) bool {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type == html.ElementNode {
			return true
		}
	}
	return false
}

func endsInJSSpace(b []byte) bool {
	r, size := utf8.DecodeLastRune(b)
	return size > 0 && htmlmd.IsJSSpace(r)
}

func trimSpaceTab(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == ' ' || b[len(b)-1] == '\t') {
		b = b[:len(b)-1]
	}
	return b
}

// VisibleText is visibleText: the visible text of root, laid out roughly
// as innerText does.
func VisibleText(root *html.Node) string {
	if root == nil {
		return ""
	}
	var out []byte
	pending := 0 // line breaks owed before the next text
	breakLine := func(n int) { pending = max(pending, n) }
	emit := func(s string) {
		if s == "" {
			return
		}
		if pending > 0 {
			if len(out) > 0 {
				out = trimSpaceTab(out)
				out = append(out, strings.Repeat("\n", pending)...)
			}
			pending = 0
		}
		out = append(out, s...)
	}
	var walk func(node *html.Node, pre bool)
	walk = func(node *html.Node, pre bool) {
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				raw := c.Data
				if pre {
					emit(raw)
					continue
				}
				s := jsSpaceRun.ReplaceAllString(raw, " ")
				if s == " " || (strings.HasPrefix(s, " ") && (len(out) == 0 || pending > 0 || endsInJSSpace(out))) {
					s = htmlmd.JSTrimStart(s)
				}
				if s != "" {
					emit(s)
				} else if raw != "" && len(out) > 0 && pending == 0 && !endsInJSSpace(out) {
					out = append(out, ' ')
				}
				continue
			}
			if c.Type != html.ElementNode {
				continue
			}
			tag := tagName(c)
			if skipTags[tag] || isHidden(c) {
				continue
			}
			if tag == "BR" {
				out = trimSpaceTab(out)
				// emit('') with a break owed is a no-op in iabFetch.ts too.
				out = append(out, '\n')
				continue
			}
			if tag == "TD" || tag == "TH" {
				if hasPrevElement(c) {
					emit("\t")
				}
				walk(c, pre)
				continue
			}
			block := 0
			if blockTags[tag] {
				block = 1
			} else if paragraphTags[tag] {
				block = 2
			}
			if block > 0 {
				breakLine(block)
			}
			walk(c, pre || tag == "PRE" || tag == "TEXTAREA")
			if block > 0 {
				breakLine(block)
			}
		}
	}
	walk(root, false)
	lines := strings.Split(string(out), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return htmlmd.JSTrim(manyBreaks.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// documentElement is doc.documentElement: the document's element child.
func documentElement(doc *html.Node) *html.Node {
	for c := doc.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

package htmlmd

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Parse parses a whole document the way domino.createDocument does. domino
// runs with scripting enabled, so a <noscript> in <head> holds raw text, but
// its "in body" mode has no noscript case and parses one there like any other
// element; x/net/html follows the spec in both places, so a body <noscript>'s
// raw text is parsed again as markup.
func Parse(s string) *html.Node {
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		// html.Parse only fails on reader errors; a strings.Reader has none.
		doc = &html.Node{Type: html.DocumentNode}
	}
	reparseNoscript(doc, false)
	return doc
}

var bodyContext = &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}

func reparseNoscript(n *html.Node, inHead bool) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if IsHTMLElement(c, "noscript") && !inHead {
			raw := TextContent(c)
			for c.FirstChild != nil {
				c.RemoveChild(c.FirstChild)
			}
			if raw != "" {
				kids, err := html.ParseFragment(strings.NewReader(raw), bodyContext)
				if err == nil {
					for _, k := range kids {
						c.AppendChild(k)
					}
				}
			}
		}
		reparseNoscript(c, inHead || IsHTMLElement(c, "head"))
	}
}

// NodeName is DOM nodeName: an HTML element's tag upper-cased, a foreign
// (SVG/MathML) element's name as written.
func NodeName(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		if n.Namespace == "" {
			return strings.ToUpper(n.Data)
		}
		return n.Data
	case html.TextNode:
		return "#text"
	case html.CommentNode:
		return "#comment"
	case html.DocumentNode:
		return "#document"
	case html.DoctypeNode:
		return n.Data
	}
	return ""
}

// IsHTMLElement reports an element in the HTML namespace named tag
// (lower-case).
func IsHTMLElement(n *html.Node, tag string) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == tag
}

// Attr is getAttribute: the value and whether the attribute is present.
func Attr(n *html.Node, name string) (string, bool) {
	if n == nil || n.Type != html.ElementNode {
		return "", false
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

// TextContent is Node.textContent: the data of every descendant text node.
func TextContent(n *html.Node) string {
	if n.Type == html.TextNode || n.Type == html.CommentNode {
		return n.Data
	}
	if IsHTMLElement(n, "template") {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				b.WriteString(c.Data)
			case html.ElementNode:
				// A <template>'s children live in its content fragment.
				if !IsHTMLElement(c, "template") {
					walk(c)
				}
			}
		}
	}
	walk(n)
	return b.String()
}

// Remove detaches n from its parent.
func Remove(n *html.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

// ElementChildren lists n's element children (parent.children).
func ElementChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// Walk visits n's descendants in tree order; returning false stops the walk.
func Walk(n *html.Node, fn func(*html.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !fn(c) {
			return false
		}
		if !Walk(c, fn) {
			return false
		}
	}
	return true
}

// Title is domino's document.title: the first <title>'s text with runs of
// ASCII whitespace collapsed and the ends stripped.
func Title(doc *html.Node) string {
	var t *html.Node
	Walk(doc, func(n *html.Node) bool {
		if IsHTMLElement(n, "title") {
			t = n
			return false
		}
		return true
	})
	if t == nil {
		return ""
	}
	return strings.Trim(asciiSpaceRun.ReplaceAllString(TextContent(t), " "), " ")
}

var asciiSpaceRun = lazyre.New(`[ \t\n\r\f]+`)

// domino's serializer (NodeUtils.serializeOne).

var rawContent = map[string]bool{"STYLE": true, "SCRIPT": true, "XMP": true, "IFRAME": true, "NOEMBED": true, "NOFRAMES": true, "PLAINTEXT": true}

var emptyElements = map[string]bool{"area": true, "base": true, "basefont": true, "bgsound": true, "br": true, "col": true, "embed": true, "frame": true, "hr": true, "img": true, "input": true, "keygen": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true}

// OuterHTML is element.outerHTML.
func OuterHTML(n *html.Node) string {
	var b strings.Builder
	serializeOne(&b, n, n.Parent)
	return b.String()
}

// InnerHTML is element.innerHTML.
func InnerHTML(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		serializeOne(&b, c, n)
	}
	return b.String()
}

func attrName(a html.Attribute) string {
	switch a.Namespace {
	case "":
		return a.Key
	case "xml":
		return "xml:" + a.Key
	case "xlink":
		return "xlink:" + a.Key
	case "xmlns":
		if a.Key == "xmlns" {
			return "xmlns"
		}
		return "xmlns:" + a.Key
	}
	return a.Namespace + ":" + a.Key
}

var escText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", " ", "&nbsp;")
var escAttr = strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;", " ", "&nbsp;")
var closingComment = lazyre.New(`(--!?)>`)

func serializeOne(b *strings.Builder, kid, parent *html.Node) {
	switch kid.Type {
	case html.ElementNode:
		tag := kid.Data
		b.WriteString("<" + tag)
		for _, a := range kid.Attr {
			b.WriteString(" " + attrName(a) + `="` + escAttr.Replace(a.Val) + `"`)
		}
		b.WriteByte('>')
		if !(kid.Namespace == "" && emptyElements[tag]) {
			inner := InnerHTML(kid)
			if rawContent[strings.ToUpper(tag)] {
				inner = escapeMatchingClosingTag(inner, tag)
			}
			b.WriteString(inner)
			b.WriteString("</" + tag + ">")
		}
	case html.TextNode:
		ptag := ""
		if parent != nil && parent.Type == html.ElementNode && parent.Namespace == "" {
			ptag = strings.ToUpper(parent.Data)
		}
		if rawContent[ptag] || ptag == "NOSCRIPT" {
			b.WriteString(kid.Data)
		} else {
			b.WriteString(escText.Replace(kid.Data))
		}
	case html.CommentNode:
		b.WriteString("<!--" + closingComment.ReplaceAllString(kid.Data, "$1&gt;") + "-->")
	case html.DoctypeNode:
		b.WriteString("<!DOCTYPE " + kid.Data + ">")
	}
}

func escapeMatchingClosingTag(raw, tag string) string {
	closing := "</" + strings.ToLower(tag)
	lower := strings.ToLower(raw)
	if len(lower) != len(raw) || !strings.Contains(lower, closing) {
		return raw
	}
	var b strings.Builder
	last := 0
	for i := 0; ; {
		j := strings.Index(lower[i:], closing)
		if j < 0 {
			break
		}
		at := i + j
		b.WriteString(raw[last:at])
		b.WriteString("&lt;")
		last = at + 1
		i = at + len(closing)
	}
	b.WriteString(raw[last:])
	return b.String()
}

// Body is document.body: the <html> element's first <body> (or <frameset>)
// child.
func Body(doc *html.Node) *html.Node {
	for h := doc.FirstChild; h != nil; h = h.NextSibling {
		if !IsHTMLElement(h, "html") {
			continue
		}
		for c := h.FirstChild; c != nil; c = c.NextSibling {
			if IsHTMLElement(c, "body") || IsHTMLElement(c, "frameset") {
				return c
			}
		}
	}
	return nil
}

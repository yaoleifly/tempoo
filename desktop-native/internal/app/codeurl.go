package app

// Inline code that is wholly an address one would type into a browser
// opens as a link, its look still code's: an agent writes the LAN address
// of a server it started as `http://10.0.0.111:8788/` or `my.local:8788`,
// and having to select and copy it was one step too many. The same rule
// runs on iOS (CodeURL.swift) and Android (CodeUrl.kt); keep the three
// and their tests together.
//
// What counts, the whole of the code and nothing else:
//   - http(s)://… with a host: an IP, a port, a path, a query;
//   - host:port[/path], made http://: localhost, an IPv4 address, [an IPv6
//     one], or a name on the LAN (.local, .lan, .internal, .home.arpa,
//     .localhost).
//
// A plain domain with a port is not taken (app.py:3 reads the same), nor a
// bind address (0.0.0.0:8788, *:8788), nor code with anything more in it
// (`curl http://x`). In a command's output, each word is taken that is
// wholly one, without the punctuation around it.

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	codeURLWeb  = lazyre.New(`(?i)^https?://[^\s/?#]+\S*$`)
	codeURLHost = lazyre.New(`(?i)^(localhost|\d{1,3}(?:\.\d{1,3}){3}|\[[0-9a-f:.]+\]|(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:local|lan|internal|home\.arpa|localhost)):(\d{1,5})((?:[/?#]\S*)?)$`)
)

// codeURL is the address code that is wholly one opens, or "".
func codeURL(code string) string {
	t := strings.TrimSpace(code)
	if t == "" || len(t) > 2048 {
		return ""
	}
	if codeURLWeb.MatchString(t) {
		if u, err := url.Parse(t); err != nil || u.Host == "" {
			return ""
		}
		return t
	}
	m := codeURLHost.FindStringSubmatch(t)
	if m == nil {
		return ""
	}
	host := m[1]
	switch {
	case host[0] == '[':
		if net.ParseIP(host[1:len(host)-1]) == nil {
			return ""
		}
	case host[0] >= '0' && host[0] <= '9':
		ip := net.ParseIP(host)
		if ip == nil || ip.IsUnspecified() {
			return ""
		}
	}
	if p, _ := strconv.Atoi(m[2]); p < 1 || p > 65535 {
		return ""
	}
	return "http://" + t
}

// codeURLWord is a word of a command's output that is an address: its
// bytes [start, end) and what it opens.
type codeURLWord struct {
	start, end int
	url        string
}

// codeURLWords are the words of text that are wholly an address, the
// brackets, quotes and sentence punctuation around them left out.
func codeURLWords(text string) []codeURLWord {
	if !strings.Contains(text, ":") {
		return nil
	}
	var out []codeURLWord
	i := 0
	for i < len(text) {
		for i < len(text) && codeURLSpace(text[i]) {
			i++
		}
		j := i
		for j < len(text) && !codeURLSpace(text[j]) {
			j++
		}
		s, e := i, j
		i = j
		for s < e && strings.IndexByte("([{<\"'`", text[s]) >= 0 {
			s++
		}
	trim:
		for s < e {
			c := text[e-1]
			switch {
			case strings.IndexByte(".,;:!?\"'`>", c) >= 0:
			case c == ')' && strings.Count(text[s:e], "(") < strings.Count(text[s:e], ")"):
			case c == ']' && strings.Count(text[s:e], "[") < strings.Count(text[s:e], "]"):
			case c == '}' && strings.Count(text[s:e], "{") < strings.Count(text[s:e], "}"):
			default:
				break trim
			}
			e--
		}
		if e-s < 6 || !strings.Contains(text[s:e], ":") {
			continue
		}
		if u := codeURL(text[s:e]); u != "" {
			out = append(out, codeURLWord{s, e, u})
		}
	}
	return out
}

func codeURLSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' || c == '\r' }

var (
	codeURLWordsMu    sync.Mutex
	codeURLWordsCache = map[string][]codeURLWord{}
)

// codeURLWordsOf is codeURLWords, kept: output is drawn every frame.
func codeURLWordsOf(text string) []codeURLWord {
	if !strings.Contains(text, ":") {
		return nil
	}
	codeURLWordsMu.Lock()
	defer codeURLWordsMu.Unlock()
	if w, ok := codeURLWordsCache[text]; ok {
		return w
	}
	w := codeURLWords(text)
	if len(codeURLWordsCache) > 256 {
		clear(codeURLWordsCache)
	}
	codeURLWordsCache[text] = w
	return w
}

// openCodeURL opens an address from code or output in this computer's
// browser (a var for tests).
var openCodeURL = openExternal

// monoLinked is a command's output in mono, as ui.Text draws it, with the
// words that are addresses links: still the output's color and face,
// underlined under the pointer, opening in the browser.
func monoLinked(c *ui.Context, p *theme.Palette, s string, size, lh float32, fg ui.Color) ui.Element {
	words := codeURLWordsOf(s)
	if len(words) == 0 {
		return ui.Text(c, s).Font(theme.FontMono).FontSize(size).LineHeight(lh).TextColor(fg).Selectable()
	}
	sp := func(t string) ui.Span { return ui.Span{Text: t, Font: theme.FontMono, Size: size, Color: fg} }
	el := ui.RichText(c, sp(s[:words[0].start])).Font(theme.FontMono).FontSize(size).LineHeight(lh).TextColor(fg).Selectable()
	el.Children(func() {
		for k, w := range words {
			l := ui.Link(c, "", "")
			l.TextColor(fg).DecorationColor(p.Primary.Alpha(.5)).Tooltip(w.url)
			l.LinkTarget(w.url)
			l.Children(func() { ui.RichText(c, sp(s[w.start:w.end])) })
			if l.Clicked() {
				openCodeURL(w.url)
			}
			end := len(s)
			if k+1 < len(words) {
				end = words[k+1].start
			}
			if w.end < end {
				ui.RichText(c, sp(s[w.end:end]))
			}
		}
	})
	return el
}

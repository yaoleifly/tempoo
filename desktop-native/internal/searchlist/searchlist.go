// Package searchlist reads a web search's answer given as text: the pages it
// lists, each with the words that follow it. MCP search tools answer this
// way — "1. Title — URL" and the page's text, "Title: … / URL: …" blocks, or
// an answer in prose with a "Sources:" list at its end.
//
// This file is the same in server-go and desktop-native (two modules), and
// electron/tools/searchList.ts is its twin; testdata/cases.json holds all
// three to one reading.
package searchlist

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Page is one page a search found; Text is what the answer says of it.
type Page struct{ Title, URL, Text string }

func lazy(src string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(src) })
}

var (
	numberedRe = lazy(`^(\d{1,3})[.)][ \t]+(.*)$`)
	titleRe    = lazy(`(?i)^title:[ \t]*(.+)$`)
	urlRe      = lazy(`(?i)^(?:(?:url|link):[ \t]*)?<?(https?://[^ \t<>]+)>?$`)
	markdownRe = lazy(`(?i)^\[(.*)\]\(<?(https?://[^ \t<>]+)>?\)$`)
	bracketRe  = lazy(`(?i)^(.*?)[ \t]*\(<?(https?://[^ \t<>]+)>?\)$`)
	dashedRe   = lazy(`(?i)^(?:(.*?)[ \t]*(?:—|–|-|\||:|\x{FF1A})[ \t]+)?<?(https?://[^ \t<>]+)>?$`)
	labelRe    = lazy(`(?i)^(?:content|summary|description|text|snippet|highlights):[ \t]*`)
	sourcesRe  = lazy(`(?i)^(?:#{1,6}[ \t]+)?(?:\*\*)?(?:sources|references|citations|来源|参考来源|参考资料)(?:\*\*)?[ \t]*[:\x{FF1A}]?(?:\*\*)?$`)
	listedRe   = lazy(`^(?:[-*•]|\d{1,3}[.)]|\[\d{1,3}\])[ \t]+(.*)$`)
)

func trim(s string) string { return strings.Trim(s, " \t\r\n") }

// Parse returns the pages text lists, and the words beside them (an answer
// written from the pages; "" for none). A text that lists none is all words.
func Parse(text string) ([]Page, string) {
	// raw keeps a page's own indents; lines is what a page is found by.
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lines := make([]string, len(raw))
	for i := range raw {
		lines[i] = trim(raw[i])
	}
	first := 0
	for first < len(lines) && lines[first] == "" {
		first++
	}
	if _, _, ok := startsPage(lines, first, 1); !ok {
		if pages, words := sourcesAtEnd(raw, lines); len(pages) > 0 {
			return pages, words
		}
	}
	return listed(raw, lines)
}

// listed reads pages one after another, each with its text under it.
func listed(raw, lines []string) ([]Page, string) {
	var pages []Page
	var words, body []string
	numbered := false
	flush := func() {
		if len(pages) == 0 {
			words = body
		} else {
			t := trim(strings.Join(body, "\n"))
			pages[len(pages)-1].Text = trim(labelRe().ReplaceAllString(t, ""))
		}
		body = nil
	}
	for i := 0; i < len(lines); {
		p, n, ok := startsPage(lines, i, len(pages)+1)
		// One answer lists its pages one way: another's shape inside a page's
		// text is that page's.
		byNumber := ok && numberedRe().MatchString(lines[i])
		if !ok || len(pages) > 0 && byNumber != numbered {
			body = append(body, raw[i])
			i++
			continue
		}
		flush()
		numbered = byNumber
		pages = append(pages, Page{Title: p.Title, URL: p.URL})
		if p.Text != "" {
			body = append(body, p.Text)
		}
		i += n
	}
	flush()
	w := trim(strings.Join(words, "\n"))
	// "Found 10 search results:" is no answer.
	if len(pages) > 0 && !strings.Contains(w, "\n") && (strings.HasSuffix(w, ":") || strings.HasSuffix(w, "\uff1a")) {
		w = ""
	}
	return once(pages), w
}

// startsPage is whether the page numbered n starts at line i, and how many
// lines name it.
func startsPage(lines []string, i, n int) (Page, int, bool) {
	if i >= len(lines) {
		return Page{}, 0, false
	}
	if m := numberedRe().FindStringSubmatch(lines[i]); m != nil {
		if k, _ := strconv.Atoi(m[1]); k != n {
			return Page{}, 0, false
		}
		if p, ok := linked(m[2]); ok {
			return p, 1, true
		}
		if i+1 < len(lines) {
			if u := urlRe().FindStringSubmatch(lines[i+1]); u != nil {
				return Page{Title: trim(m[2]), URL: u[1]}, 2, true
			}
		}
		return Page{}, 0, false
	}
	m := titleRe().FindStringSubmatch(lines[i])
	if m == nil {
		return Page{}, 0, false
	}
	// Its address is a line or a few below, past a date or a description.
	for j := i + 1; j < len(lines) && j <= i+5; j++ {
		if titleRe().MatchString(lines[j]) {
			break
		}
		if u := urlRe().FindStringSubmatch(lines[j]); u != nil {
			return Page{Title: trim(m[1]), URL: u[1], Text: trim(strings.Join(lines[i+1:j], "\n"))}, j - i + 1, true
		}
	}
	return Page{}, 0, false
}

// linked reads "Title — URL", "[Title](URL)", "Title (URL)" or a bare URL.
func linked(s string) (Page, bool) {
	s = trim(s)
	for _, re := range []func() *regexp.Regexp{markdownRe, bracketRe, dashedRe} {
		if m := re().FindStringSubmatch(s); m != nil {
			p := Page{Title: trim(m[1]), URL: m[2]}
			if p.Title == "" {
				p.Title = p.URL
			}
			return p, true
		}
	}
	return Page{}, false
}

// sourcesAtEnd reads an answer that ends with "Sources:" and a list of pages
// and nothing else.
func sourcesAtEnd(raw, lines []string) ([]Page, string) {
	at := len(lines) - 1
	for at >= 0 && !sourcesRe().MatchString(lines[at]) {
		at--
	}
	if at < 0 {
		return nil, ""
	}
	var pages []Page
	for _, l := range lines[at+1:] {
		if l == "" {
			continue
		}
		m := listedRe().FindStringSubmatch(l)
		if m == nil {
			return nil, ""
		}
		p, ok := linked(m[1])
		if !ok {
			return nil, ""
		}
		pages = append(pages, p)
	}
	return once(pages), trim(strings.Join(raw[:at], "\n"))
}

// once keeps each address's first page.
func once(pages []Page) []Page {
	seen := make(map[string]bool, len(pages))
	var out []Page
	for _, p := range pages {
		if !seen[p.URL] {
			seen[p.URL] = true
			out = append(out, p)
		}
	}
	return out
}

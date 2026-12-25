package app

// The sheets a blocked stylesheet @imports. CDP's CSS domain gives their
// rules like any sheet's (each with its own URL and lines), but the page
// can't see into a blocked sheet to find them, and a constructed
// CSSStyleSheet drops @import. So the app reads the @import rules from the
// fetched text and fetches those sheets too, and the provenance walk takes
// each import before the sheet's own rules, as the cascade does.

import (
	"net/url"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// z4Import is one @import of a sheet: the sheet's URL and its media query
// ("" for all).
type z4Import struct {
	Href  string `json:"href"`
	Media string `json:"media"`
}

const (
	z4ImportDepth  = 4  // nested imports followed
	z4ImportSheets = 32 // sheets fetched in all
)

var (
	z4CSSComment = lazyre.New(`(?s)/\*.*?\*/`)
	z4ImportRule = lazyre.New(`(?i)^@import\s+(?:url\(\s*(?:"([^"]*)"|'([^']*)'|([^)\s]*))\s*\)|"([^"]*)"|'([^']*)')\s*([^;]*);`)
	z4ImportFunc = lazyre.New(`(?i)\b(?:layer|supports)\((?:[^()]|\([^()]*\))*\)|\blayer\b`)
)

// z4SheetImports reads the @import rules at the head of a sheet's text
// (only @charset, @layer statements and other imports may come before
// them), resolved against the sheet's URL.
func z4SheetImports(text, base string) []z4Import {
	b, err := url.Parse(base)
	if err != nil {
		return nil
	}
	s := z4CSSComment.ReplaceAllString(text, " ")
	var out []z4Import
	for {
		s = strings.TrimLeft(s, " \t\r\n\f")
		low := strings.ToLower(s)
		switch {
		case strings.HasPrefix(low, "@import"):
			m := z4ImportRule.FindStringSubmatch(s)
			if m == nil {
				return out
			}
			ref := m[1] + m[2] + m[3] + m[4] + m[5]
			if u, err := b.Parse(strings.TrimSpace(ref)); err == nil && ref != "" {
				u.Fragment = ""
				media := strings.TrimSpace(z4ImportFunc.ReplaceAllString(m[6], " "))
				out = append(out, z4Import{Href: u.String(), Media: strings.Join(strings.Fields(media), " ")})
			}
			s = s[len(m[0]):]
		case strings.HasPrefix(low, "@charset"), strings.HasPrefix(low, "@layer"):
			i := strings.IndexAny(s, ";{")
			if i < 0 || s[i] == '{' {
				return out
			}
			s = s[i+1:]
		default:
			return out
		}
	}
}

// z4FetchSheetTree fetches the blocked sheets hrefs and, level by level,
// the sheets they import: each sheet's text, and the imports of each
// sheet that has any. An import back to a sheet on its own chain is left
// out (the browser refuses such a cycle).
func z4FetchSheetTree(hrefs []string, pageURL string) (map[string]string, map[string][]z4Import) {
	texts := map[string]string{}
	imports := map[string][]z4Import{}
	chain := map[string]map[string]bool{} // sheet -> the sheets importing it, itself included
	level := []string{}
	for _, h := range hrefs {
		if _, ok := chain[h]; !ok {
			chain[h] = map[string]bool{h: true}
			level = append(level, h)
		}
	}
	fetched := 0
	for depth := 0; len(level) > 0 && depth <= z4ImportDepth; depth++ {
		if room := z4ImportSheets - fetched; len(level) > room {
			level = level[:max(room, 0)]
		}
		fetched += len(level)
		got := z4FetchSheets(level, pageURL)
		var next []string
		for _, h := range level {
			text, ok := got[h]
			if !ok {
				continue
			}
			texts[h] = text
			if depth == z4ImportDepth {
				continue
			}
			for _, im := range z4SheetImports(text, h) {
				if chain[h][im.Href] {
					continue // a cycle
				}
				imports[h] = append(imports[h], im)
				if _, seen := chain[im.Href]; seen {
					continue
				}
				c := map[string]bool{im.Href: true}
				for k := range chain[h] {
					c[k] = true
				}
				chain[im.Href] = c
				next = append(next, im.Href)
			}
		}
		level = next
	}
	return texts, imports
}

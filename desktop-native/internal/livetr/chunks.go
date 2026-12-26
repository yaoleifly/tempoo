// Package livetr cuts an agent's reply into the blocks live translation
// sends: a port of src/lib/liveTranslateChunks.ts, held to it by the shared
// golden file (shared/lib/__fixtures__/live-translate-chunks.json). The server
// caches translations by block text, so every client must cut the same text
// into the same blocks.
package livetr

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Block is one block of a reply.
type Block struct {
	Text       string // trimmed markdown: what is sent and the cache key
	Start, End int    // first and last line, 0-based, inclusive
	Done       bool   // finished: something follows it, or the reply is
	Translate  bool   // prose worth asking the server about
}

var (
	fenceRe   = lazyre.New("^ {0,3}(`{3,}|~{3,})")
	headingRe = lazyre.New(`^ {0,3}#{1,6}(\s|$)`)
	itemRe    = lazyre.New(`^\s*([-*+]|\d{1,9}[.)])\s+\S`)
	quoteRe   = lazyre.New(`^ {0,3}>`)
	tableRe   = lazyre.New(`^\s*\|`)
	htmlRe    = lazyre.New(`^\s*</?[A-Za-z][^>]*>\s*$`)
	errorRe   = lazyre.New(`(?i)^\s*(?:(?:error|fatal|panic|warning|exception)(?:\[[^\]]*\])?:|Traceback \(most recent call last\)|[A-Za-z_.]*(?:Error|Exception):|at\s+\S+\s+\(.*:\d+(?::\d+)?\)\s*$)`)
	strips    = []struct {
		re   *lazyre.Regexp
		with string
	}{
		{lazyre.New("`+[^`]*`+"), " "},
		{lazyre.New(`\]\([^)]*\)`), "]"},
		{lazyre.New(`https?://\S+`), " "},
		{lazyre.New(`(?:^|\s)(?:~|\.{1,2})?/[^\s]*`), " "},
		{lazyre.New(`[A-Za-z0-9_.-]+\.[A-Za-z]{1,5}(?::\d+)?\b`), " "},
	}
)

// isRule is ^ {0,3}([-*_])(\s*\1){2,}\s*$ (RE2 has no backreferences).
func isRule(line string) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return false
	}
	ch := line[i]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	n := 0
	for ; i < len(line); i++ {
		switch c := line[i]; {
		case c == ch:
			n++
		case c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v':
		default:
			return false
		}
	}
	return n >= 3
}

type kind int

const (
	para kind = iota
	heading
	item
	quote
	skip
)

func kindOf(line string) kind {
	switch {
	case headingRe.MatchString(line):
		return heading
	case isRule(line) || tableRe.MatchString(line) || htmlRe.MatchString(line):
		return skip
	case itemRe.MatchString(line):
		return item
	case quoteRe.MatchString(line):
		return quote
	}
	return para
}

// WorthTranslating reports whether text has three letters or more of any
// script once inline code, link targets, URLs and paths are out, and is not
// all error or stack lines. The server tells its language and whether it
// needs translating (electron/live-translate.ts detectLiveLang).
func WorthTranslating(text string) bool {
	all := true
	for _, l := range strings.Split(text, "\n") {
		if !errorRe.MatchString(l) {
			all = false
			break
		}
	}
	if all {
		return false
	}
	prose := text
	for _, s := range strips {
		prose = s.re.ReplaceAllLiteralString(prose, s.with)
	}
	letters := 0
	for _, c := range prose {
		if isLetter(c) {
			letters++
		}
	}
	return letters >= 3
}

// isLetter: Latin (with accents), CJK, kana, Hangul.
func isLetter(c rune) bool {
	switch {
	case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= 0xc0 && c <= 0x24f && c != 0xd7 && c != 0xf7:
		return true
	case c >= 0x3040 && c <= 0x30ff, c >= 0x3400 && c <= 0x9fff, c >= 0xac00 && c <= 0xd7af, c >= 0xf900 && c <= 0xfaff:
		return true
	}
	return false
}

// Blocks cuts source into blocks; streaming: the reply is still coming.
func Blocks(source string, streaming bool) []Block {
	lines := strings.Split(source, "\n")
	var out []Block
	type run struct {
		k          kind
		start, end int
	}
	var cur *run
	var fence struct {
		ch  byte
		len int
		on  bool
	}
	closeCur := func(followed bool) {
		if cur == nil {
			return
		}
		text := strings.TrimSpace(strings.Join(lines[cur.start:cur.end+1], "\n"))
		if text != "" && cur.k != skip {
			out = append(out, Block{Text: text, Start: cur.start, End: cur.end, Done: followed, Translate: WorthTranslating(text)})
		}
		cur = nil
	}
	for i, line := range lines {
		m := fenceRe.FindStringSubmatch(line)
		if fence.on {
			if m != nil && m[1][0] == fence.ch && len(m[1]) >= fence.len && strings.TrimSpace(line) == m[1] {
				fence.on = false
			}
			continue
		}
		if m != nil {
			closeCur(true)
			fence.ch, fence.len, fence.on = m[1][0], len(m[1]), true
			continue
		}
		if strings.TrimSpace(line) == "" {
			closeCur(true)
			continue
		}
		k := kindOf(line)
		if cur != nil {
			var joins bool
			switch k {
			case para:
				joins = cur.k != heading && cur.k != skip
			case quote:
				joins = cur.k == quote
			case skip:
				joins = cur.k == skip
			}
			if joins {
				cur.end = i
				continue
			}
			closeCur(true)
		}
		cur = &run{k, i, i}
	}
	if cur != nil {
		ended := cur.end < len(lines)-1
		closeCur(!streaming || (ended && cur.k == heading))
	}
	return out
}

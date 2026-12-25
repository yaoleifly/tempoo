package app

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	mdOrderedLineRe = lazyre.New(`^([ \t]*)(\d+)([.)])[ \t]+(.*)$`)
	mdTaskLineRe    = lazyre.New(`^([ \t]*)([-*+])[ \t]+\[[ xX]\][ \t]+(.*)$`)
	mdBulletLineRe  = lazyre.New(`^([ \t]*)([-*+])[ \t]+(.*)$`)
)

// cmpMarkdownListEnter continues (or exits, on an empty marker) a Markdown
// ordered, bullet, or task list item when the user inserts a newline in the
// composer (X: @JonahFu). selStart and selEnd are rune offsets into text.
func cmpMarkdownListEnter(text string, selStart, selEnd int) (next string, caret int, ok bool) {
	runes := []rune(text)
	if selStart < 0 || selEnd < selStart || selEnd > len(runes) {
		return "", 0, false
	}
	lineStart := selStart
	for lineStart > 0 && runes[lineStart-1] != '\n' {
		lineStart--
	}
	lineEnd := selEnd
	for lineEnd < len(runes) && runes[lineEnd] != '\n' {
		lineEnd++
	}
	before := string(runes[lineStart:selStart])
	after := string(runes[selEnd:lineEnd])

	var contPrefix, body string
	switch {
	case mdTaskLineRe.MatchString(before):
		m := mdTaskLineRe.FindStringSubmatch(before)
		contPrefix = m[1] + m[2] + " [ ] "
		body = m[3]
	case mdOrderedLineRe.MatchString(before):
		m := mdOrderedLineRe.FindStringSubmatch(before)
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return "", 0, false
		}
		contPrefix = m[1] + strconv.Itoa(n+1) + m[3] + " "
		body = m[4]
	case mdBulletLineRe.MatchString(before):
		m := mdBulletLineRe.FindStringSubmatch(before)
		contPrefix = m[1] + m[2] + " "
		body = m[3]
	default:
		return "", 0, false
	}

	// Pressing newline on an empty list item ("2. ", "- ", "- [ ] ") clears
	// its marker to exit the list cleanly.
	if selStart == selEnd && strings.TrimSpace(body) == "" && strings.TrimSpace(after) == "" {
		head := string(runes[:lineStart])
		tail := string(runes[lineEnd:])
		return head + tail, lineStart, true
	}

	ins := "\n" + contPrefix
	head := string(runes[:selStart])
	tail := string(runes[selEnd:])
	return head + ins + tail, selStart + utf8.RuneCountInString(ins), true
}

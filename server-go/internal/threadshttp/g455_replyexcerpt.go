package threadshttp

// G455: replyExcerpt (shared/lib/messageReply.ts) in Go. normalizeReplyTo
// keeps replyExcerpt(v.excerpt), not the excerpt as sent, so a quote with a
// line break, a mention token, markdown furniture or a long text used to
// leave the turn's history (and GET /api/threads/:id/context-usage) to
// Node ("reply excerpt"). Now each pattern runs as JavaScript runs it: its
// \s is JavaScript's, and the multiline ^ of the list-marker pattern also
// starts a line after \r, U+2028 and U+2029. Only text Go cannot hold as
// JavaScript does (not UTF-8, a U+FFFD that may stand for a lone
// surrogate, a clip that splits a surrogate pair) stays Node's.

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// replyExcerptMax is REPLY_EXCERPT_MAX.
const replyExcerptMax = 280

// excerptSpaceChars is JavaScript's \s, inside a character class.
const excerptSpaceChars = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	excerptBlocks = []*lazyre.Regexp{
		lazyre.New(`(?s)<quote>.*?</quote>`),
		lazyre.New(`(?s)<appshot\b[^>]*>.*?</appshot>`),
		lazyre.New(`(?s)<picked-element\b[^>]*>.*?</picked-element>`),
		lazyre.New(`(?s)<system-reminder>.*?</system-reminder>`),
		lazyre.New(`(?s)<think>.*?(?:</think>|\z)`),
	}
	excerptMention = lazyre.New(`@\[([^\]\n]+)\]\(alma://[^)` + excerptSpaceChars + `]+\)`)
	excerptFence   = lazyre.New("```[^\\n]*\\n?")
	// excerptLead is /^\s{0,3}(#{1,6}|>|[-*+]|\d+\.)\s+/ at one line start.
	excerptLead   = lazyre.New(`\A[` + excerptSpaceChars + `]{0,3}(?:#{1,6}|>|[-*+]|[0-9]+\.)[` + excerptSpaceChars + `]+`)
	excerptSpaces = lazyre.New(`[` + excerptSpaceChars + `]+`)
)

// ReplyExcerpt is replyExcerpt(text) for other packages (cronops).
func ReplyExcerpt(text string) (string, bool) { return replyExcerpt(text) }

// replyExcerpt is replyExcerpt(text); ok false when Go cannot give what
// JavaScript gives.
func replyExcerpt(text string) (string, bool) {
	if !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError) {
		return "", false
	}
	s := text
	for _, re := range excerptBlocks {
		s = re.ReplaceAllString(s, " ")
	}
	s = excerptMention.ReplaceAllString(s, "@$1")
	s = excerptFence.ReplaceAllString(s, " ")
	s = stripExcerptLeads(s)
	s = jsonx.TrimJS(excerptSpaces.ReplaceAllString(s, " "))
	if utf16Len(s) <= replyExcerptMax {
		return s, true
	}
	// slice(0, max - 1): UTF-16 units.
	n, cut := 0, len(s)
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if n+w > replyExcerptMax-1 {
			if n < replyExcerptMax-1 {
				return "", false // the slice ends inside a surrogate pair
			}
			cut = i
			break
		}
		n += w
	}
	return strings.TrimRightFunc(s[:cut], jsonx.IsJSSpace) + "…", true
}

// stripExcerptLeads is s.replace(/^\s{0,3}(#{1,6}|>|[-*+]|\d+\.)\s+/gm, ""):
// a match is tried at every line start (after \n, \r, U+2028, U+2029) left
// to right, and the next try starts where a match ended.
func stripExcerptLeads(s string) string {
	var b strings.Builder
	i := 0
	lineStart := func(i int) bool {
		if i == 0 {
			return true
		}
		r, _ := utf8.DecodeLastRuneInString(s[:i])
		return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029
	}
	for i < len(s) {
		if lineStart(i) {
			if loc := excerptLead.FindStringIndex(s[i:]); loc != nil {
				i += loc[1]
				continue
			}
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		b.WriteString(s[i : i+w])
		i += w
	}
	return b.String()
}

package compaction

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The identifier checklist of a compaction request (postmortem/357):
// electron/compaction-identifiers.ts. Every `code span` and bare URL of the
// transcript that looks like a handle, once at its latest mention, oldest
// first, goes after the transcript in an <identifiers> block, so the
// summarizer accounts for each instead of having to find them. Both ports
// run testdata/identifier_cases.json.

// MaxIdentifiers is MAX_IDENTIFIERS.
const MaxIdentifiers = 200

const (
	maxIdentLine = 160
	maxIdentSpan = 200
)

var (
	identSpanRe  = lazyre.New("`([^`\n]+)`")
	identURLRe   = lazyre.New("https?://[^ \t\r\n\f\v`'\"<>)\\]）」]+")
	identURLTail = lazyre.New(`[.,;:。，；：]+$`)
	identHexRe   = lazyre.New(`^[0-9a-f]{7,40}$`)
	identDigitRe = lazyre.New(`[0-9]`)
	identNumRe   = lazyre.New(`[0-9]{3,}`)
	identNameRe  = lazyre.New(`^[A-Za-z0-9]+(?:[-_.][A-Za-z0-9]+)+$`)
)

func trimASCIISpaces(s string) string { return strings.Trim(s, " \t\r\f\v") }

func looksLikeHandle(v string) bool {
	n := utf8.RuneCountInString(v)
	if n < 2 || n > maxIdentSpan || strings.ContainsAny(v, " \t\r\n\f\v") {
		return false
	}
	if identHexRe.MatchString(v) && identDigitRe.MatchString(v) {
		return true
	}
	return strings.ContainsAny(v, "/:") || identNumRe.MatchString(v) || identNameRe.MatchString(v)
}

// Identifier is a handle and the line of its latest mention.
type Identifier struct {
	Value string `json:"value"`
	Line  string `json:"line"`
}

// ExtractIdentifiers is extractIdentifiers.
func ExtractIdentifiers(text string, max int) []Identifier {
	var order []string
	at := map[string]Identifier{}
	for _, raw := range strings.Split(text, "\n") {
		line := trimASCIISpaces(raw)
		if line == "" {
			continue
		}
		var values []string
		for _, m := range identSpanRe.FindAllStringSubmatch(line, -1) {
			values = append(values, trimASCIISpaces(m[1]))
		}
		for _, m := range identURLRe.FindAllString(line, -1) {
			values = append(values, identURLTail.ReplaceAllString(m, ""))
		}
		for _, v := range values {
			if !looksLikeHandle(v) {
				continue
			}
			shown := line
			if rs := []rune(line); len(rs) > maxIdentLine {
				shown = string(rs[:maxIdentLine-1]) + "…"
			}
			if _, ok := at[v]; ok {
				for i, o := range order {
					if o == v {
						order = append(order[:i], order[i+1:]...)
						break
					}
				}
			}
			order = append(order, v)
			at[v] = Identifier{Value: v, Line: shown}
		}
	}
	if len(order) > max {
		order = order[len(order)-max:]
	}
	out := make([]Identifier, len(order))
	for i, v := range order {
		out[i] = at[v]
	}
	return out
}

// IdentifierChecklist is identifierChecklist: the <identifiers> block a
// summarization request ends with, or "".
func IdentifierChecklist(formattedMessages string) string {
	ids := ExtractIdentifiers(formattedMessages, MaxIdentifiers)
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n<identifiers>\n")
	for i, id := range ids {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- `" + id.Value + "` — " + id.Line)
	}
	b.WriteString("\n</identifiers>")
	return b.String()
}

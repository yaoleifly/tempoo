package app

// The streaming half of parseArtifactsWithCleanText: an artifact whose
// closing tag or fence has not arrived yet is everything after its opener,
// titled "<Type> (generating...)", and the text ends at its placeholder.

import (
	"fmt"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	apOpenXMLRe   = lazyre.New(`(?i)<artifact\s+(?:[^>]*?\s+)?type=["']([^"']+)["'](?:\s+[^>]*?\s+)?(?:title=["']([^"']+)["'])?[^>]*>`)
	apOpenFenceRe = lazyre.New(msgFence3 + `artifact:(\w+)(?::([^\n]+))?\n`)
	apOpenAutoRe  = lazyre.New(msgFence3 + `(\w+)\n`)
	apHalfTagRe   = lazyre.New(`(?i)<artifact[^>]*$`)
)

func apGenerating(typ string) string {
	if typ == "" {
		return " (generating...)"
	}
	return strings.ToUpper(typ[:1]) + typ[1:] + " (generating...)"
}

// apStreamTail finds the unclosed artifact in text (already stripped of
// complete ones) and returns it with the text cut at its placeholder. n is
// how many complete artifacts came before it, for its stable id.
func apStreamTail(text, msgID string, n int) (msgArtifact, string, bool) {
	best := -1
	var art msgArtifact
	consider := func(start int, a msgArtifact) {
		if best < 0 || start < best {
			best, art = start, a
		}
	}
	for _, m := range apOpenXMLRe.FindAllStringSubmatchIndex(text, -1) {
		rest := text[m[1]:]
		if strings.Contains(strings.ToLower(rest), "</artifact>") {
			continue
		}
		typ := strings.ToLower(text[m[2]:m[3]])
		if !msgArtTypes[typ] {
			continue
		}
		title := ""
		if m[4] >= 0 {
			title = text[m[4]:m[5]]
		}
		if title == "" {
			title = apGenerating(typ)
		}
		consider(m[0], msgArtifact{typ: typ, title: title, content: strings.TrimSpace(rest)})
		break
	}
	for _, m := range apOpenFenceRe.FindAllStringSubmatchIndex(text, -1) {
		rest := text[m[1]:]
		if strings.Contains(rest, msgFence3) {
			continue
		}
		typ := strings.ToLower(text[m[2]:m[3]])
		if !msgArtTypes[typ] {
			continue
		}
		title := ""
		if m[4] >= 0 {
			title = strings.TrimSpace(text[m[4]:m[5]])
		}
		if title == "" {
			title = apGenerating(typ)
		}
		lang := map[string]string{"react": "tsx", "script": "typescript"}[typ]
		if lang == "" {
			lang = typ
		}
		consider(m[0], msgArtifact{typ: typ, title: title, lang: lang, content: rest})
		break
	}
	for _, m := range apOpenAutoRe.FindAllStringSubmatchIndex(text, -1) {
		rest := text[m[1]:]
		if strings.Contains(rest, msgFence3) {
			continue
		}
		lang := text[m[2]:m[3]]
		typ := msgDetectArtifact(lang, rest)
		if typ == "" || typ == "mermaid" {
			continue
		}
		consider(m[0], msgArtifact{typ: typ, title: apGenerating(typ), lang: lang, content: rest})
		break
	}
	if best < 0 {
		return art, apHalfTagRe.ReplaceAllString(text, ""), false
	}
	art.id = fmt.Sprintf("%s-%d", strings.Map(func(r rune) rune {
		if r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '-'
	}, msgID), n)
	return art, text[:best] + "<!--artifact:" + art.id + "-->", true
}

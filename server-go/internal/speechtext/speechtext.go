// Package speechtext is the Go port of electron/tts/sherpa/text-clean.ts
// (B56): the markdown/emoji/HTML clean-up and sentence splitting for
// on-device speech, and POST /api/tts/speech/split, which answers with it.
//
// JS regex semantics are kept where RE2 differs: \s and \S are JS's Unicode
// whitespace, and the multiline anchors (^ and $ under /m) see every JS
// line terminator (\n, \r, U+2028, U+2029), not only \n.
package speechtext

import (
	"net/http"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "tts"

// jsSpace is JS's \s class body.
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	reFencedCode = lazyre.New("(?s)```.*?```")
	reInlineCode = lazyre.New("`([^`]*)`")
	reImage      = lazyre.New(`!\[[^\]]*\]\([^)]*\)`)
	reLink       = lazyre.New(`\[([^\]]+)\]\([^)]*\)`)
	// The per-line patterns, anchored to a whole line (see perLine).
	reHeadingMark  = lazyre.New(`^[ \t]{0,3}#{1,6}[ \t]+`)
	reBlockquote   = lazyre.New(`^[ \t]{0,3}>[ \t]?`)
	reListMarker   = lazyre.New(`^[ \t]*([-*+]|\d+[.)])[ \t]+`)
	reTableDivider = lazyre.New(`^[ \t]*\|?[ \t:|-]+\|[ \t:|-]*$`)

	reEmphasis      = lazyre.New(`(\*\*|__|\*|_|~~)`)
	reHTMLTag       = lazyre.New(`<[^>]+>`)
	reBareURL       = lazyre.New(`https?://[^` + jsSpace + `]+`)
	reMultiNewline  = lazyre.New(`\n{3,}`)
	reMultiSpace    = lazyre.New(`[ \t]{2,}`)
	reHanSpaceHan   = lazyre.New(`(\p{Han})[ \t]+(\p{Han})`)
	reEmoji         = lazyre.New(`[\x{1F000}-\x{1FFFF}\x{2190}-\x{21FF}\x{2300}-\x{23FF}\x{2460}-\x{24FF}\x{2500}-\x{25FF}\x{2600}-\x{27BF}\x{2900}-\x{297F}\x{2B00}-\x{2BFF}\x{FE00}-\x{FE0F}\x{200D}\x{20E3}\x{2022}\x{2023}\x{2043}\x{2122}\x{2139}\x{3030}\x{303D}\x{3297}\x{3299}\x{00A9}\x{00AE}]`)
	reBracketGroup  = lazyre.New(`[（(][^（()）]*[)）]`)
	reQuotes        = lazyre.New(`["“”„「」『』《》〈〉]`)
	reAcronym       = lazyre.New(`[A-Z]{2,}`)
	reDashRun       = lazyre.New(`[—―]+`)
	reInterpunct    = lazyre.New(`[·・]`)
	reNumericRange  = lazyre.New(`([0-9])[` + jsSpace + `]*[—―～〜][` + jsSpace + `]*([0-9])`)
	reWaveDash      = lazyre.New(`[～〜]`)
	reSpaceAfterCJK = lazyre.New(`([，、；：。！？])[ \t]+`)
	reTrailingSpace = lazyre.New(`[ \t]+$`)
	reSecondary     = lazyre.New(`[^，、；：,;—…]*[，、；：,;—…]|[^，、；：,;—…]+$`)
)

const (
	maxRunesZH = 30
	maxRunesEN = 80
)

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

func isLatin(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }

// DominantLang is dominantSpeechLang: "en" only for text with Latin letters
// and no Han characters; "zh" otherwise.
func DominantLang(s string) string {
	latin := false
	for _, r := range s {
		if isHan(r) {
			return "zh"
		}
		if isLatin(r) {
			latin = true
		}
	}
	if latin {
		return "en"
	}
	return "zh"
}

func hasSpeechContent(s string) bool {
	for _, r := range s {
		if isHan(r) || isLatin(r) || (r >= '0' && r <= '9') {
			return true
		}
	}
	return false
}

func isLineTerm(r rune) bool { return r == '\n' || r == '\r' || r == ' ' || r == ' ' }

// perLine is s.replace(re, repl) for a /gm pattern that starts with ^ and
// cannot cross a line: re runs on each line between JS line terminators.
func perLine(s string, re *lazyre.Regexp, repl string) string {
	var b strings.Builder
	start := 0
	flush := func(end int) {
		line := s[start:end]
		if loc := re.FindStringSubmatchIndex(line); loc != nil {
			b.WriteString(string(re.ExpandString(nil, repl, line, loc)))
			b.WriteString(line[loc[1]:])
		} else {
			b.WriteString(line)
		}
	}
	for i, r := range s {
		if isLineTerm(r) {
			flush(i)
			b.WriteRune(r)
			start = i + len(string(r))
		}
	}
	flush(len(s))
	return b.String()
}

func stripDecorativeBrackets(s string) string {
	return reBracketGroup.ReplaceAllStringFunc(s, func(m string) string {
		if hasSpeechContent(m) {
			return m
		}
		return ""
	})
}

func collapseHanSpaces(s string) string {
	for {
		next := reHanSpaceHan.ReplaceAllString(s, "${1}${2}")
		if next == s {
			return s
		}
		s = next
	}
}

func expandAcronyms(s string) string {
	return reAcronym.ReplaceAllStringFunc(s, func(m string) string {
		return " " + strings.Join(strings.Split(strings.ToLower(m), ""), " ") + " "
	})
}

func normalizeSeparators(s string) string {
	rangeWord, pause := "到", "，"
	if DominantLang(s) == "en" {
		rangeWord, pause = " to ", ", "
	}
	s = reNumericRange.ReplaceAllString(s, "${1}"+rangeWord+"${2}")
	s = reDashRun.ReplaceAllLiteralString(s, pause)
	s = reInterpunct.ReplaceAllLiteralString(s, pause)
	return reWaveDash.ReplaceAllLiteralString(s, "")
}

func isCloser(r rune) bool {
	switch r {
	case '"', '\'', '”', '’', '」', '』', ')', '）', '】':
		return true
	}
	return false
}

func splitIntoSentences(s string) []string {
	runes := []rune(s)
	var out []string
	start := 0
	for i := 0; i < len(runes); i++ {
		end := false
		switch runes[i] {
		case '。', '！', '？', '!', '?', '\n':
			end = true
		case '.':
			next := i + 1
			atBoundary := next >= len(runes) || runes[next] == ' ' || isCloser(runes[next])
			prevDigit := i > 0 && runes[i-1] >= '0' && runes[i-1] <= '9'
			nextDigit := next < len(runes) && runes[next] >= '0' && runes[next] <= '9'
			end = atBoundary && !prevDigit && !nextDigit
		}
		if end {
			j := i + 1
			for j < len(runes) && isCloser(runes[j]) {
				j++
			}
			out = append(out, string(runes[start:j]))
			start = j
			i = j - 1
		}
	}
	if start < len(runes) {
		out = append(out, string(runes[start:]))
	}
	return out
}

func hardSplitAtWord(s string, max int) []string {
	runes := []rune(s)
	var out []string
	for len(runes) > max {
		cut := max
		for i := max; i > max/2; i-- {
			if runes[i] == ' ' {
				cut = i
				break
			}
		}
		if piece := jsonx.TrimJS(string(runes[:cut])); piece != "" {
			out = append(out, piece)
		}
		runes = runes[cut:]
	}
	if rest := jsonx.TrimJS(string(runes)); rest != "" {
		out = append(out, rest)
	}
	return out
}

func runeLen(s string) int { return len([]rune(s)) }

func splitLongChunk(s string, max int) []string {
	if runeLen(s) <= max {
		return []string{s}
	}
	var out []string
	var buf string
	bufLen := 0
	flush := func() {
		if bufLen > 0 {
			out = append(out, jsonx.TrimJS(buf))
			buf, bufLen = "", 0
		}
	}
	for _, part := range reSecondary.FindAllString(s, -1) {
		part = jsonx.TrimJS(part)
		if part == "" {
			continue
		}
		n := runeLen(part)
		if n > max {
			flush()
			out = append(out, hardSplitAtWord(part, max)...)
			continue
		}
		if bufLen+n > max {
			flush()
		}
		if buf != "" {
			buf += " "
		}
		buf += part
		bufLen += n
	}
	flush()
	return out
}

// StripMarkdown is stripMarkdownForSpeech: markdown, emoji, HTML and other
// noise speech cannot carry, removed.
func StripMarkdown(md string) string {
	s := md
	s = reFencedCode.ReplaceAllLiteralString(s, " ")
	s = reImage.ReplaceAllLiteralString(s, " ")
	s = reLink.ReplaceAllString(s, "${1}")
	s = reInlineCode.ReplaceAllString(s, "${1}")
	s = strings.ReplaceAll(s, "`", "")
	s = perLine(s, reTableDivider, "")
	s = perLine(s, reHeadingMark, "")
	s = perLine(s, reBlockquote, "")
	s = perLine(s, reListMarker, "")
	s = reEmphasis.ReplaceAllLiteralString(s, "")
	s = reHTMLTag.ReplaceAllLiteralString(s, " ")
	s = reBareURL.ReplaceAllLiteralString(s, " ")
	s = reEmoji.ReplaceAllLiteralString(s, "")
	s = stripDecorativeBrackets(s)
	s = reQuotes.ReplaceAllLiteralString(s, "")
	s = normalizeSeparators(s)
	s = expandAcronyms(s)
	s = strings.ReplaceAll(s, "|", " ")

	s = reMultiSpace.ReplaceAllLiteralString(s, " ")
	s = collapseHanSpaces(s)
	s = reMultiNewline.ReplaceAllLiteralString(s, "\n\n")

	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = reTrailingSpace.ReplaceAllLiteralString(ln, "")
	}
	return jsonx.TrimJS(strings.Join(lines, "\n"))
}

// Split is splitSpeechSentences: the cleaned text in sentence-sized chunks
// for streaming synthesis.
func Split(md string) []string {
	clean := StripMarkdown(md)
	out := []string{}
	if clean == "" {
		return out
	}
	for _, sentence := range splitIntoSentences(clean) {
		sentence = jsonx.TrimJS(sentence)
		if sentence == "" {
			continue
		}
		max := maxRunesZH
		if DominantLang(sentence) == "en" {
			max = maxRunesEN
		}
		for _, chunk := range splitLongChunk(sentence, max) {
			chunk = jsonx.TrimJS(chunk)
			if chunk == "" {
				continue
			}
			chunk = collapseHanSpaces(reSpaceAfterCJK.ReplaceAllString(chunk, "${1}"))
			if !hasSpeechContent(chunk) && len(out) > 0 {
				out[len(out)-1] += " " + chunk
				continue
			}
			out = append(out, chunk)
		}
	}
	return out
}

// reLoneSurrogate: a \uD800–\uDFFF escape, which Go's JSON decoding would
// turn into U+FFFD while JS keeps it.
var reLoneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// Register adds POST /api/tts/speech/split.
func Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/tts/speech/split", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		var text any
		if len(body) > 0 || over {
			o, ok := httpx.JSONBody(r, body, over)
			if !ok || reLoneSurrogate.Match(body) {
				return httpx.ErrDefer // body-parser's answers, an array, a lone surrogate
			}
			text = o.Val("text")
		}
		s, ok := text.(string)
		if !ok {
			httpx.Send(w, r, http.StatusBadRequest, "application/json; charset=utf-8", []byte(`{"error":"text is required"}`))
			return nil
		}
		out := jsonx.NewObject()
		sentences := Split(s)
		list := make([]any, len(sentences))
		for i, v := range sentences {
			list[i] = v
		}
		out.Set("sentences", list)
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	})
}

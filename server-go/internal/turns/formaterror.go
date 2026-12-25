package turns

// G7 (d) step 4 part 2: server.ts formatGenerationError and
// generation-error.ts condenseErrorResponseBody, on the error Go sent as
// Node rebuilds it (go-turn-bridge.ts deserializeError: a new Error with the
// TurnError's fields, its cause and lastError Errors too; capturedPlainValue
// for a captured value that was not an Error). A Node-less turn's captured
// stream error is reported in this text (generation_error's `error` and the
// automated turn's failure notice), as finalizeTurn's captured branch does.
//
// The text is kept as JS's UTF-16 units: its cuts (requestBody's 2000, the
// condensed body's, the notice's 500) are JS slices, and one that splits a
// surrogate pair leaves the high half, which JSON.stringify writes "\udXXX".
//
// The one difference: error.stack. Node's is the stack of the Error
// deserializeError made — its header (the toString) and the frames of
// Node's own bridge code, nothing of the provider's. Go writes the header
// alone.

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// js16 is a JS string: UTF-16 code units.
type js16 []uint16

func u16(s string) js16 { return js16(utf16.Encode([]rune(s))) }

// String is the text with a lone surrogate as U+FFFD (what a Go string can hold).
func (s js16) String() string { return string(utf16.Decode(s)) }

// Value is the text as jsonx writes it the way JSON.stringify does: a plain
// string, or (a lone surrogate in it) the JSON literal with "\udXXX".
func (s js16) Value() any {
	if !hasLone(s) {
		return s.String()
	}
	var b strings.Builder
	b.WriteByte('"')
	run := 0
	flush := func(i int) {
		if i > run {
			q := jsonx.MarshalString(string(utf16.Decode(s[run:i])))
			b.WriteString(q[1 : len(q)-1])
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 0xD800 && c < 0xDC00 && i+1 < len(s) && s[i+1] >= 0xDC00 && s[i+1] < 0xE000:
			i++
		case c >= 0xD800 && c < 0xE000:
			flush(i)
			b.WriteString(`\u`)
			const hex = "0123456789abcdef"
			b.WriteByte(hex[c>>12])
			b.WriteByte(hex[c>>8&15])
			b.WriteByte(hex[c>>4&15])
			b.WriteByte(hex[c&15])
			run = i + 1
		}
	}
	flush(len(s))
	b.WriteByte('"')
	return jsonx.Raw(b.String())
}

func hasLone(s js16) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0xD800 && c < 0xDC00 && i+1 < len(s) && s[i+1] >= 0xDC00 && s[i+1] < 0xE000 {
			i++
			continue
		}
		if c >= 0xD800 && c < 0xE000 {
			return true
		}
	}
	return false
}

// valueJS16 is the JS string of a value jsonx writes: a string, or a
// jsonx.Raw string literal (jsSliceValue's, a lone surrogate in it).
func valueJS16(v any) js16 {
	switch x := v.(type) {
	case string:
		return u16(x)
	case jsonx.Raw:
		r := string(x)
		if len(r) < 2 || r[0] != '"' || r[len(r)-1] != '"' {
			return u16(r)
		}
		r = r[1 : len(r)-1]
		var out js16
		for i := 0; i < len(r); {
			if r[i] != '\\' || i+1 >= len(r) {
				c, n := utf8.DecodeRuneInString(r[i:])
				out = append(out, utf16.Encode([]rune{c})...)
				i += n
				continue
			}
			switch e := r[i+1]; e {
			case 'u':
				if i+6 <= len(r) {
					if n, err := strconv.ParseUint(r[i+2:i+6], 16, 16); err == nil {
						out = append(out, uint16(n))
						i += 6
						continue
					}
				}
				out = append(out, '\\')
				i++
			case 'n':
				out, i = append(out, '\n'), i+2
			case 't':
				out, i = append(out, '\t'), i+2
			case 'r':
				out, i = append(out, '\r'), i+2
			case 'b':
				out, i = append(out, '\b'), i+2
			case 'f':
				out, i = append(out, '\f'), i+2
			default: // \" \\ \/
				out, i = append(out, uint16(e)), i+2
			}
		}
		return out
	}
	return nil
}

// slice is s.slice(0, n).
func (s js16) slice(n int) js16 {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// trim is String.prototype.trim (JS whitespace is all in the BMP).
func (s js16) trim() js16 {
	i, j := 0, len(s)
	for i < j && jsonx.IsJSSpace(rune(s[i])) {
		i++
	}
	for j > i && jsonx.IsJSSpace(rune(s[j-1])) {
		j--
	}
	return s[i:j]
}

func cat(parts ...js16) js16 {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make(js16, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func joinNL(lines []js16) js16 {
	var out js16
	for i, l := range lines {
		if i > 0 {
			out = append(out, '\n')
		}
		out = append(out, l...)
	}
	return out
}

// formatCapturedError is formatGenerationError(turn.capturedStreamError):
// capturedPlainValue's object as JSON.stringify(value, null, 2), else the
// deserialized Error.
func formatCapturedError(e *nodebridge.TurnError) js16 {
	if e != nil && len(e.Value) > 0 {
		if v, err := jsonx.Parse(e.Value); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				return u16(string(jsonx.MarshalIndent(o, "  ")))
			}
		}
	}
	return formatGenerationError(e)
}

// formatGenerationError is server.ts's for deserializeError(e).
func formatGenerationError(e *nodebridge.TurnError) js16 {
	if e == nil {
		e = &nodebridge.TurnError{Message: "Generation failed"}
	}
	name := e.Name
	if name == "" {
		name = "Error"
	}
	msg := e.Message
	// Error.prototype.toString.
	base := name
	if msg != "" {
		base = name + ": " + msg
	}
	var lines []js16
	if base != "" {
		lines = append(lines, u16(base))
	}
	// error.stack: V8 formats it on first read, after deserializeError set
	// the name, so its header is the toString again; the frames are Node's
	// (see the top).
	lines = append(lines, u16(base))
	if e.StatusCode != 0 {
		lines = append(lines, u16("statusCode: "+jsonx.FormatNumber(float64(e.StatusCode))))
	}
	if e.URL != "" {
		lines = append(lines, u16("url: "+e.URL))
	}
	if len(e.RequestBodyValues) > 0 {
		rb := js16(nil)
		if v, err := jsonx.Parse(e.RequestBodyValues); err == nil {
			rb = u16(jsonx.MarshalString(v))
		} else {
			rb = u16(string(e.RequestBodyValues))
		}
		if len(rb) > 2000 {
			rb = cat(rb.slice(2000), u16("… ("+jsonx.FormatNumber(float64(len(rb)))+" chars)"))
		}
		lines = append(lines, cat(u16("requestBody: "), rb))
	}
	if strings.TrimFunc(e.ResponseBody, jsonx.IsJSSpace) != "" {
		lines = append(lines, cat(u16("responseBody: '"), condenseErrorResponseBody(e.ResponseBody, 400), u16("'")))
	}
	if e.Cause != nil {
		lines = append(lines, cat(u16("cause: "), formatGenerationError(e.Cause)))
	}
	if e.LastError != nil {
		var le js16
		if os.Getenv("ALMA_NODE_TURN_ERROR_DETAIL") == "1" {
			// deserializeError leaves it a plain object: JSON.stringify(x, null, 2).
			raw, _ := json.Marshal(e.LastError)
			v, _ := jsonx.Parse(raw)
			le = u16(string(jsonx.MarshalIndent(v, "  ")))
		} else {
			le = formatGenerationError(e.LastError)
		}
		lines = append(lines, cat(u16("lastError: "), le))
	}
	return joinNL(lines)
}

// jsWS is JS's \s.
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// ci is a word matched case-insensitively as JS's /i does for ASCII
// (Go's (?i) would also fold ſ and K).
func ci(w string) string {
	var b strings.Builder
	for _, r := range w {
		if r >= 'a' && r <= 'z' {
			b.WriteString("[" + string(r) + string(r-32) + "]")
		} else {
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}

var (
	htmlStartRE  = lazyre.New(`^[` + jsWS + `]*(<!` + ci("doctype") + `[` + jsWS + `]+` + ci("html") + `|<` + ci("html") + `[` + jsWS + `>])`)
	htmlOpenRE   = lazyre.New(`<` + ci("html") + `[` + jsWS + `>]`)
	htmlCloseRE  = lazyre.New(`</` + ci("html") + `>`)
	htmlTitleRE  = lazyre.New(`<` + ci("title") + `[^>]*>([^<]*)</` + ci("title") + `>`)
	htmlScriptRE = lazyre.New(`(?s)<` + ci("script") + `.*?</` + ci("script") + `>`)
	htmlStyleRE  = lazyre.New(`(?s)<` + ci("style") + `.*?</` + ci("style") + `>`)
	htmlTagRE    = lazyre.New(`<[^>]+>`)
	jsSpacesRE   = lazyre.New(`[` + jsWS + `]+`)
)

// condenseErrorResponseBody is generation-error.ts's.
func condenseErrorResponseBody(body string, maxLen int) js16 {
	trimmed := strings.TrimFunc(body, jsonx.IsJSSpace)
	t16 := u16(trimmed)
	if htmlStartRE.MatchString(trimmed) || (htmlOpenRE.MatchString(trimmed) && htmlCloseRE.MatchString(trimmed)) {
		title := ""
		if m := htmlTitleRE.FindStringSubmatch(trimmed); m != nil {
			title = strings.TrimFunc(m[1], jsonx.IsJSSpace)
		}
		text := htmlScriptRE.ReplaceAllString(trimmed, " ")
		text = htmlStyleRE.ReplaceAllString(text, " ")
		text = htmlTagRE.ReplaceAllString(text, " ")
		text = jsSpacesRE.ReplaceAllString(text, " ")
		text = strings.TrimFunc(text, jsonx.IsJSSpace)
		excerpt := u16(text).slice(maxLen)
		parts := []js16{u16("[HTML error page, " + jsonx.FormatNumber(float64(len(t16))) + " bytes]")}
		if title != "" {
			parts = append(parts, u16(title))
		}
		if len(excerpt) > 0 && excerpt.String() != title {
			parts = append(parts, excerpt)
		}
		var out js16
		for i, p := range parts {
			if i > 0 {
				out = append(out, u16(" — ")...)
			}
			out = append(out, p...)
		}
		return out
	}
	if len(t16) > maxLen*5 {
		return cat(t16.slice(maxLen*5), u16("… [truncated, "+jsonx.FormatNumber(float64(len(t16)))+" bytes total]"))
	}
	return t16
}

// isAutomatedFailureNoticeSource is server.ts's: the sources whose terminal
// failure leaves a notice message in the thread.
func isAutomatedFailureNoticeSource(source string) bool {
	return source == "cron" || source == "background-resume" || source == "steering-followup" || source == "team"
}

// failureNoticeText is persistGenerationFailureNoticeForAutomatedTurn's
// text: toPublicGenerationError(errorText).message (a string's: trimmed,
// or the fallback) cut to 500.
func failureNoticeText(source string, errorText js16) js16 {
	brief := errorText.trim()
	if len(brief) == 0 {
		brief = u16("Generation failed")
	}
	return cat(u16("⚠️ Generation failed ("+source+"): "), brief.slice(500))
}

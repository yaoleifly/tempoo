package turnprep

// G7 (d) step 5, the idle entry's analyses: analysis-input.ts
// buildAnalysisInputText (Node base 0.4.1424), the bounded routing view of
// the turn's last user message that the tool, skill and memory analyses
// read (userTextForAnalysis), with services/attachmentFiles.ts'
// isTextMediaType / isTextLikeAttachment / looksLikeText. Lengths and cuts
// are JS's: UTF-16 code units. ok=false where Node would throw (a null
// part) or a cut would split a surrogate pair (the lone half Go's strings
// cannot carry).

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ANALYSIS_INPUT_MAX_CHARS and ANALYSIS_ATTACHMENT_EXCERPT_CHARS.
const (
	analysisInputMaxChars          = 6000
	analysisAttachmentExcerptChars = 1500
)

func len16(s string) int { return len(utf16.Encode([]rune(s))) }

func excerptMarker(omitted int) string {
	return "\n[… " + strconv.Itoa(omitted) + " characters omitted from this excerpt; the assistant receives the full content …]\n"
}

// excerptText is excerptText: the head and tail of text within maxChars.
func excerptText(text string, maxChars int) (string, bool) {
	u := utf16.Encode([]rune(text))
	if len(u) <= maxChars {
		return text, true
	}
	room := max(0, maxChars-len16(excerptMarker(len(u))))
	headLen := (room*3 + 3) / 4 // Math.ceil(room * 0.75)
	tailLen := room - headLen
	omitted := len(u) - headLen - tailLen
	if splitsPair(u, headLen) || (tailLen > 0 && splitsPair(u, len(u)-tailLen)) {
		return "", false
	}
	out := string(utf16.Decode(u[:headLen])) + excerptMarker(omitted)
	if tailLen > 0 {
		out += string(utf16.Decode(u[len(u)-tailLen:]))
	}
	return out, true
}

// splitsPair: a cut at i falls between a surrogate pair's halves.
func splitsPair(u []uint16, i int) bool {
	return i > 0 && i < len(u) && utf16.IsSurrogate(rune(u[i-1])) && u[i-1] < 0xDC00 && u[i] >= 0xDC00 && u[i] <= 0xDFFF
}

var textMediaTypes = map[string]bool{
	"application/json": true, "application/x-ndjson": true, "application/yaml": true, "application/x-yaml": true,
	"application/toml": true, "application/xml": true, "application/javascript": true, "application/x-javascript": true,
	"application/typescript": true, "application/x-typescript": true, "application/x-sh": true,
	"application/x-shellscript": true, "application/x-python": true, "application/x-python-script": true,
	"application/sql": true, "application/x-sql": true, "application/graphql": true, "application/x-tex": true,
	"application/x-subrip": true,
}

var textExtensions = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`txt md markdown csv tsv log json jsonl ndjson yaml yml toml ini cfg conf env
		xml html htm css scss less js mjs cjs jsx ts mts cts tsx vue svelte py rb go rs java kt kts swift c h cc
		cpp hpp cs m mm php lua pl r scala dart zig sh bash zsh fish ps1 bat sql graphql gql proto tex srt vtt
		diff patch gradle properties dockerfile makefile gitignore`) {
		textExtensions[e] = true
	}
}

var structuredSuffix = lazyre.New(`\+(json|xml|yaml)$`)

func baseMediaType(mediaType string) string {
	mt, _, _ := strings.Cut(strings.ToLower(mediaType), ";")
	return jsonx.TrimJS(mt)
}

// IsTextMediaType is isTextMediaType.
func IsTextMediaType(mediaType string) bool {
	mt := baseMediaType(mediaType)
	return strings.HasPrefix(mt, "text/") || textMediaTypes[mt] || structuredSuffix.MatchString(mt)
}

// IsTextLikeAttachment is isTextLikeAttachment.
func IsTextLikeAttachment(mediaType, filename string) bool {
	if IsTextMediaType(mediaType) {
		return true
	}
	mt := baseMediaType(mediaType)
	if strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "audio/") || mt == "application/pdf" || strings.Contains(mt, "officedocument") {
		return false
	}
	return textExtensions[extensionOf(filename)]
}

// extensionOf: the basename's text after its last dot, the whole name
// without one ("Dockerfile").
func extensionOf(filename string) string {
	if filename == "" {
		return ""
	}
	base := strings.ToLower(filepath.Base(filename))
	if i := strings.LastIndex(base, "."); i >= 0 {
		return base[i+1:]
	}
	return base
}

// LooksLikeText is looksLikeText: no NUL and valid UTF-8 in the first 8 KB
// (a sequence the window cuts off dropped first).
func LooksLikeText(b []byte) bool {
	head := b
	if len(head) > 8192 {
		head = head[:8192]
	}
	if strings.IndexByte(string(head), 0) >= 0 {
		return false
	}
	if len(head) < len(b) {
		end := len(head)
		for i := 1; i <= 3 && end-i >= 0; i++ {
			c := head[end-i]
			if c&0xc0 == 0x80 {
				continue
			}
			if c&0xc0 == 0xc0 {
				end -= i
			}
			break
		}
		head = head[:end]
	}
	return utf8.Valid(head)
}

var base64Header = lazyre.New(`(?i);base64`)

// decodeTextDataURL is decodeTextDataUrl; ok=false is its null.
func decodeTextDataURL(url, mediaType, filename string) (string, bool) {
	if !strings.HasPrefix(url, "data:") {
		return "", false
	}
	comma := strings.IndexByte(url, ',')
	if comma < 0 {
		return "", false
	}
	var header string
	if comma >= 5 {
		header = url[5:comma]
	}
	payload := url[comma+1:]
	var b []byte
	if base64Header.MatchString(header) {
		b = jsurl.NodeBase64(payload)
	} else {
		s, ok := jsurl.DecodeURIComponent(payload)
		if !ok {
			return "", false
		}
		b = []byte(s)
	}
	if !IsTextMediaType(mediaType) && !LooksLikeText(b) {
		return "", false
	}
	if !IsTextLikeAttachment(mediaType, filename) {
		return "", false
	}
	return jsurl.DecodeUTF8(b), true
}

// isModelNote is image-prompt.ts isModelNote: a note the chat view puts before
// a user message for the main model (its sent-at line, the busy-turn note),
// not the user's words.
func isModelNote(text string) bool {
	t := strings.TrimLeftFunc(text, jsonx.IsJSSpace)
	return strings.HasPrefix(t, "[Message sent-at:") || strings.HasPrefix(t, "[This message arrived while you were busy")
}

// AnalysisInputText is buildAnalysisInputText(message) with the default
// budget; a nil message gives an empty string.
func AnalysisInputText(message *jsonx.Object) (string, bool) {
	if message == nil {
		return "", true
	}
	parts, isArr := message.Val("parts").([]any)
	if !isArr {
		return "", true
	}
	var texts, attachments []string
	for _, raw := range parts {
		if raw == nil {
			return "", false // part.type of null throws
		}
		part, _ := jsonx.AsObject(raw)
		if part == nil {
			continue // a primitive or an array: no type
		}
		typ := part.Val("type")
		if t, isStr := part.Val("text").(string); typ == "text" && isStr {
			if !isModelNote(t) {
				texts = append(texts, t)
			}
			continue
		}
		if typ != "file" {
			continue
		}
		mediaType, _ := part.Val("mediaType").(string)
		filename, _ := part.Val("filename").(string)
		label := "file"
		if filename != "" {
			label = `"` + filename + `"`
		}
		if mediaType != "" {
			label += " (" + mediaType + ")"
		}
		url, _ := part.Val("url").(string)
		decoded, isText := "", false
		if url != "" {
			decoded, isText = decodeTextDataURL(url, mediaType, filename)
		}
		if isText {
			ex, ok := excerptText(decoded, analysisAttachmentExcerptChars)
			if !ok {
				return "", false
			}
			attachments = append(attachments, "[Attached text "+label+", "+strconv.Itoa(len16(decoded))+" characters:]\n"+ex)
		} else {
			attachments = append(attachments, "[Attached "+label+"]")
		}
	}
	typed := strings.Join(texts, "\n")
	if len(attachments) == 0 {
		return excerptText(typed, analysisInputMaxChars)
	}
	block, ok := excerptText(strings.Join(attachments, "\n\n"), analysisInputMaxChars/2)
	if !ok {
		return "", false
	}
	typedBlock, ok := excerptText(typed, max(0, analysisInputMaxChars-len16(block)-2))
	if !ok {
		return "", false
	}
	if jsonx.TrimJS(typedBlock) != "" {
		return typedBlock + "\n\n" + block, true
	}
	return block, true
}

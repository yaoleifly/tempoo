package compaction

// Shared Go port of electron/token-counter.ts's image-aware text and payload
// token estimation, used by threadshttp (GET /context-usage), turns (compact
// gate, compact decide, UI compaction), compaction/toolclear, and acpsession.

import (
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	CharsPerTokenEnglish     = 4
	CharsPerTokenCJK         = 2
	NativeImageTokenEstimate = 1_600
)

// ImageTokenPlaceholder is IMAGE_TOKEN_PLACEHOLDER: a fixed-size marker that
// EstimateTokensFromText prices at NativeImageTokenEstimate (1,600) tokens.
var ImageTokenPlaceholder = strings.Repeat("I", NativeImageTokenEstimate*CharsPerTokenEnglish)

// BinaryValueKeys mirrors electron/token-counter.ts's BINARY_VALUE_KEYS.
var BinaryValueKeys = map[string]bool{
	"image_base64": true,
	"audio_base64": true,
	"file_base64":  true,
	"blob":         true,
	"binary":       true,
	"data":         true,
	"b64_json":     true,
	"thumbBase64":  true,
	"image":        true,
	"screenshot":   true,
}

var (
	dataURLBase64Re       = lazyre.New(`(?i)data:([a-zA-Z0-9.+_-]+/[a-zA-Z0-9.+_-]+)(?:;[a-zA-Z0-9.+=_-]+)*;base64,([A-Za-z0-9+/=\-_]+)`)
	jsonBinaryFieldRe     = lazyre.New(`"(image_base64|audio_base64|file_base64|blob|binary|data|b64_json|thumbBase64|image|screenshot)"[ \t\r\n]*:[ \t\r\n]*"([A-Za-z0-9+/=\-_]+)"`)
	jsonImageCacheFieldRe = lazyre.New(`"image_cache_file"[ \t\r\n]*:[ \t\r\n]*"([^"]+)"`)
)

// IsImageDataURLPrefix reports whether s starts with "data:image/" (ASCII case-insensitive).
func IsImageDataURLPrefix(s string) bool {
	return len(s) >= len("data:image/") && indexASCIIFold(s[:len("data:image/")], "data:image/") == 0
}

// LooksBase64 is /^[A-Za-z0-9+/=\-_]+$/.test(v.slice(0, 256)).
func LooksBase64(v string) bool {
	n := 0
	for i := 0; i < len(v) && n < 256; i++ {
		c := v[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=' || c == '-' || c == '_') {
			return false
		}
		n++
	}
	return n > 0
}

// SanitizeInlineDataUrls replaces embedded data:image/...;base64,<16+ chars>
// (and non-image data:<mime>;base64,<4001+ chars>) URLs with ImageTokenPlaceholder.
func SanitizeInlineDataUrls(s string) string {
	if s == "" || indexASCIIFold(s, ";base64,") < 0 {
		return s
	}
	return dataURLBase64Re.ReplaceAllStringFunc(s, func(match string) string {
		sep := indexASCIIFold(match, ";base64,")
		if sep < 0 {
			return match
		}
		payload := match[sep+len(";base64,"):]
		isImage := IsImageDataURLPrefix(match)
		if isImage {
			if len(payload) >= 16 {
				return ImageTokenPlaceholder
			}
			return match
		}
		if len(payload) > 4_000 {
			return ImageTokenPlaceholder
		}
		return match
	})
}

// SanitizeStringForTokenEstimate mirrors sanitizeStringForTokenEstimate in
// electron/token-counter.ts for raw string tool inputs/outputs.
func SanitizeStringForTokenEstimate(s string) string {
	if s == "" {
		return s
	}
	out := SanitizeInlineDataUrls(s)
	if strings.ContainsRune(out, '"') {
		if strings.Contains(out, `"image_cache_file"`) {
			out = jsonImageCacheFieldRe.ReplaceAllString(out, `"image_cache_file":"`+ImageTokenPlaceholder+`"`)
		}
		if len(out) > 32 {
			out = jsonBinaryFieldRe.ReplaceAllStringFunc(out, func(match string) string {
				m := jsonBinaryFieldRe.FindStringSubmatch(match)
				if len(m) != 3 {
					return match
				}
				key, payload := m[1], m[2]
				if key == "image_base64" {
					if len(payload) >= 16 {
						return `"` + key + `":"` + ImageTokenPlaceholder + `"`
					}
					return match
				}
				if len(payload) > 4_000 {
					return `"` + key + `":"` + ImageTokenPlaceholder + `"`
				}
				return match
			})
		}
	}
	return out
}

// WithBinaryPlaceholders mirrors stringifyWithBinaryPlaceholders' JSON replacer.
func WithBinaryPlaceholders(key string, v any) any {
	switch x := v.(type) {
	case string:
		if key == "image_cache_file" && len(x) > 0 {
			return ImageTokenPlaceholder
		}
		if key == "image_base64" && utf16Len(x) >= 16 && LooksBase64(x) {
			return ImageTokenPlaceholder
		}
		if BinaryValueKeys[key] && utf16Len(x) > 4_000 && LooksBase64(x) {
			return ImageTokenPlaceholder
		}
		return SanitizeInlineDataUrls(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = WithBinaryPlaceholders("", e)
		}
		return out
	case *jsonx.Object:
		out := jsonx.NewRecord(x.Len())
		for _, k := range x.Keys() {
			out.Append(k, WithBinaryPlaceholders(k, x.Val(k)))
		}
		return out
	}
	return v
}

// StringifyWithBinaryPlaceholders mirrors electron/token-counter.ts's
// stringifyWithBinaryPlaceholders over jsonx values.
func StringifyWithBinaryPlaceholders(v any) string {
	return jsonx.MarshalString(WithBinaryPlaceholders("", v))
}

// IsImagePartType reports whether a UIMessage part type is an explicit image part.
func IsImagePartType(typ string) bool {
	return typ == "image" || typ == "image_url" || typ == "input_image"
}

// IsImageFilePart reports whether a "file" part represents an image attachment.
func IsImageFilePart(o *jsonx.Object) bool {
	if mt, ok := o.Val("mediaType").(string); ok && (mt == "image" || strings.HasPrefix(mt, "image/")) {
		return true
	}
	if mt, ok := o.Val("mimeType").(string); ok && (mt == "image" || strings.HasPrefix(mt, "image/")) {
		return true
	}
	for _, k := range []string{"url", "file", "data"} {
		if s, ok := o.Val(k).(string); ok && IsImageDataURLPrefix(s) {
			return true
		}
	}
	return false
}

func isCJKRune(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff || r >= 0x3400 && r <= 0x4dbf || r >= 0x3040 && r <= 0x309f || r >= 0x30a0 && r <= 0x30ff || r >= 0xac00 && r <= 0xd7af
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// EstimateTokensFromText mirrors electron/token-counter.ts's estimateTokensFromText.
func EstimateTokensFromText(s string) int {
	if s == "" {
		return 0
	}
	s = SanitizeInlineDataUrls(s)
	cjk, units := 0, 0
	for _, r := range s {
		if isCJKRune(r) {
			cjk++
		}
		units += utf16.RuneLen(r)
	}
	return (cjk+1)/CharsPerTokenCJK + (units-cjk+CharsPerTokenEnglish-1)/CharsPerTokenEnglish
}

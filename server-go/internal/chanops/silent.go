package chanops

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const silentWS = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var silentReplyRe = lazyre.New(
	`(?i)^[` + silentWS + `"'` + "`" + `*_~(\[（【]*(?:(?:NO_REPLY|SILENT_REPLY)[` + silentWS + `"'` + "`" + `*_~(\[（【)\]）】。.]*)+$`,
)

// IsSilentReply reports whether text is an explicit intentional-silence
// sentinel (NO_REPLY / SILENT_REPLY, optionally wrapped in quotes, brackets,
// or light markdown, once or several times over) that channel bridges must
// suppress instead of posting.
func IsSilentReply(text string) bool {
	t := jsonx.TrimJS(text)
	if t == "" {
		return false
	}
	return silentReplyRe.MatchString(t)
}

// IsEmptyStreamError reports whether a generation_error message came from
// LLM_EMPTY_STREAM exhaustion (suppressed in group chats so routine chatter
// never triggers error spam).
func IsEmptyStreamError(rawError string) bool {
	t := strings.ToLower(jsonx.TrimJS(rawError))
	if t == "" {
		return false
	}
	return strings.Contains(t, "llm_empty_stream") || strings.Contains(t, "llm returned empty response")
}

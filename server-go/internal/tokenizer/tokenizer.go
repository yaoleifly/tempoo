// Package tokenizer is electron/tokenizer.ts: tokenizeForIndex and
// tokenizeForSearch (the same function), CJK runs segmented by
// internal/jieba. It imports nothing of the server, so both the FTS write
// (msgindex) and the search route (threadshttp) can use it.
package tokenizer

import (
	"os"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jieba"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// cjk is tokenizer.ts CJK_REGEX (one character) and CJK_SEQUENCE_REGEX
// (a run).
var (
	cjk    = lazyre.New(`[\x{4e00}-\x{9fff}\x{3400}-\x{4dbf}\x{3040}-\x{309f}\x{30a0}-\x{30ff}\x{ac00}-\x{d7af}]`)
	cjkRun = lazyre.New(`[\x{4e00}-\x{9fff}\x{3400}-\x{4dbf}\x{3040}-\x{309f}\x{30a0}-\x{30ff}\x{ac00}-\x{d7af}]+`)
)

// JiebaEnv is the kill switch: set to 1, CJK text goes back to Node.
const JiebaEnv = "ALMA_NODE_JIEBA"

// ForIndex is tokenizeForIndex (= tokenizeForSearch): text without CJK is indexed as it is; in
// text with CJK each CJK run is replaced by its jieba words joined by
// spaces, and the pieces (runs and the text between them) are joined by
// spaces. ok=false, for Node, when the kill switch is on or CJK text is
// not valid UTF-8 (the CJK ranges are all in the BMP, so on valid text
// UTF-8 runes and JS's UTF-16 units find the same runs).
func ForIndex(text string) (string, bool) {
	if text == "" || !cjk.MatchString(text) {
		return text, true
	}
	if os.Getenv(JiebaEnv) == "1" || !utf8.ValidString(text) {
		return "", false
	}
	var parts []string
	last := 0
	for _, m := range cjkRun.FindAllStringIndex(text, -1) {
		if m[0] > last {
			parts = append(parts, text[last:m[0]])
		}
		parts = append(parts, strings.Join(jieba.Cut(text[m[0]:m[1]]), " "))
		last = m[1]
	}
	if last < len(text) {
		parts = append(parts, text[last:])
	}
	return strings.Join(parts, " "), true
}

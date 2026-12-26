package app

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// n4: origin 0df66f52 + 11764307 (shared/lib/noOutputReply.ts). A background
// run's "（无输出）" notice says nothing, in whatever words the model put
// it: the row renders nothing. The message stays in the list (thread state
// is untouched); it is only unseen.

const n4NoOutputWords = `(?:no output|nothing to report|无输出|無輸出|没有输出|沒有輸出|无内容|出力なし)`

var (
	n4NoOutputBare = lazyre.New(`(?i)^[\s"'` + "`" + `*_“”「」『』]*` + n4NoOutputWords + `[\s"'` + "`" + `*_“”「」『』。.]*$`)
	// Ending in the bracketed sentinel is the model's verdict of silence,
	// even after a stray line of narration.
	n4NoOutputTail = lazyre.New(`(?i)[(（]\s*` + n4NoOutputWords + `\s*[)）][\s"'` + "`" + `*_“”「」『』。.]*$`)
	// Nothing but the bracket, with a stray token the model let slip
	// inside it ("(no output京)").
	n4NoOutputStray = lazyre.New(`(?i)^[\s"'` + "`" + `*_“”「」『』]*[(（]\s*` + n4NoOutputWords + `[^()（）\n]{0,16}[)）][\s"'` + "`" + `*_“”「」『』。.]*$`)
)

// n4IsNoOutputSentinel is isNoOutputSentinel.
func n4IsNoOutputSentinel(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	return n4IsWholeNoOutputSentinel(t) || n4NoOutputTail.MatchString(t)
}

// n4IsWholeNoOutputSentinel is isWholeNoOutputSentinel: the sentinel and
// nothing else, no narration before it (a turn's real reply may end in
// "(no output)").
func n4IsWholeNoOutputSentinel(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	return n4NoOutputBare.MatchString(t) || n4NoOutputStray.MatchString(t)
}

var (
	n4NoOutputWordList  = []string{"no output", "nothing to report", "无输出", "無輸出", "没有输出", "沒有輸出", "无内容", "出力なし"}
	n4NoOutputTrailOnly = lazyre.New(`^[\s"'` + "`" + `*_“”「」『』。.]*$`)
	n4NoOutputStrayRest = lazyre.New(`^[^()（）\n]{0,16}(?:[)）][\s"'` + "`" + `*_“”「」『』。.]*)?$`)
)

// n4CouldBecomeNoOutputSentinel is couldBecomeNoOutputSentinel: text
// streamed so far that may still end up as the whole sentinel ("（",
// "(no out"). Such a reply is held back while it streams, so it never
// shows and then vanishes.
func n4CouldBecomeNoOutputSentinel(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	// The lead strip without a regexp (`^[\s"'`*_“”「」『』]*`, then `^\s+`
	// past a bracket): this runs on a streaming reply's whole text every
	// frame.
	t := strings.TrimLeft(text, n4NoOutputLeadSet)
	bracketed := strings.HasPrefix(t, "(") || strings.HasPrefix(t, "（")
	if bracketed {
		_, size := utf8.DecodeRuneInString(t)
		t = strings.TrimLeft(t[size:], n4NoOutputSpaceSet)
	}
	// Past any sentinel word's length, only a text that starts with one of
	// them can still match (ToLower maps rune by rune, so a prefix's
	// lowering is the lowering's prefix): reject the rest without lowering
	// the whole reply.
	if len(t) > n4NoOutputHead {
		cut := n4NoOutputHead
		for cut > 0 && !utf8.RuneStart(t[cut]) {
			cut--
		}
		head := strings.ToLower(t[:cut])
		starts := false
		for _, w := range n4NoOutputWordList {
			if strings.HasPrefix(head, w) {
				starts = true
				break
			}
		}
		if !starts {
			return false
		}
	}
	lower := strings.ToLower(t)
	if lower == "" {
		return true
	}
	for _, w := range n4NoOutputWordList {
		if strings.HasPrefix(w, lower) {
			return true
		}
		if !strings.HasPrefix(lower, w) {
			continue
		}
		rest := lower[len(w):]
		if bracketed && n4NoOutputStrayRest.MatchString(rest) || !bracketed && n4NoOutputTrailOnly.MatchString(rest) {
			return true
		}
	}
	return false
}

const (
	// RE2's \s, and the lead strip's class.
	n4NoOutputSpaceSet = "\t\n\f\r "
	n4NoOutputLeadSet  = n4NoOutputSpaceSet + "\"'`*_“”「」『』"
	// Longer than every word of n4NoOutputWordList (bytes).
	n4NoOutputHead = 32
)

// n4IsSilentReply is isSilentReply: an assistant reply that says nothing
// but the sentinel — a posted notice, or a turn the model answered with
// just "（无输出）" (it does, after a system note such as a background task
// finishing). A tool call, a file, an image or handed-over resources make
// it a real reply. While it streams it is held back as long as it may still
// become the sentinel; the verdict is made on the finished reply.
func n4IsSilentReply(m *api.Message, streaming bool) bool {
	if m == nil || m.Role() != "assistant" || len(m.Message.Parts) == 0 {
		return false
	}
	if n4IsNoOutputNotice(m) {
		return true
	}
	texts := make([]string, 0, len(m.Message.Parts))
	for _, p := range m.Message.Parts {
		switch p.Type {
		case "text":
			texts = append(texts, p.Text)
		case "step-start", "reasoning":
		default:
			return false
		}
	}
	var res []json.RawMessage
	if msgMeta(m, "endResources", &res) && len(res) > 0 {
		return false
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" {
		return false
	}
	if streaming {
		return n4CouldBecomeNoOutputSentinel(text)
	}
	return n4IsWholeNoOutputSentinel(text)
}

// n4IsNoOutputNotice is isNoOutputNotice: an assistant message the personal
// agent or a routine posted (metadata.personal) whose parts are all text
// and say nothing but the sentinel.
func n4IsNoOutputNotice(m *api.Message) bool {
	if m == nil || m.Role() != "assistant" || len(m.Message.Parts) == 0 {
		return false
	}
	var personal json.RawMessage
	if !msgMeta(m, "personal", &personal) || !n4Truthy(personal) {
		return false
	}
	texts := make([]string, 0, len(m.Message.Parts))
	for _, p := range m.Message.Parts {
		if p.Type != "text" {
			return false
		}
		texts = append(texts, p.Text)
	}
	return n4IsNoOutputSentinel(strings.TrimSpace(strings.Join(texts, "\n")))
}

// n4Truthy is JS truthiness for a JSON value.
func n4Truthy(raw json.RawMessage) bool {
	switch s := strings.TrimSpace(string(raw)); s {
	case "", "null", "false", "0", `""`:
		return false
	}
	return true
}

// ntSaysNothing: a notification whose text is the "(no output)" sentinel
// and nothing else. The list hides such a reply (n4IsSilentReply), so no
// notification raises it either: not the card, not the system's (a herdr
// · <space> run's "(no output)" popped up as a macOS notification).
func ntSaysNothing(n qwNtNotification) bool {
	return n4IsWholeNoOutputSentinel(n.Message)
}

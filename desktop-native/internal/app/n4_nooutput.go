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

// n4IsNoOutputSentinel is isNoOutputSentinel: the whole sentinel, or a text
// that ends in the bracketed one, which is the model's verdict of silence
// even after a stray line of narration.
func n4IsNoOutputSentinel(text string) bool {
	return n4IsWholeNoOutputSentinel(text) || n4EndsInNoOutput(strings.TrimSpace(text))
}

// n4IsWholeNoOutputSentinel is isWholeNoOutputSentinel: the sentinel and
// nothing else, no narration before it (a turn's real reply may end in
// "(no output)"). Quotes, emphasis and a full stop may stand around it, and
// a stray token the model let slip inside its bracket ("(no output京)").
//
// By hand, not with isWholeNoOutputSentinel's regexps (n4_nooutput_test.go
// holds the two to the same answers): the chat lists ask this of every
// message each frame, and Go's regexps, which back-track through each
// reply's first letters, were a fifth of a frame's time.
func n4IsWholeNoOutputSentinel(text string) bool {
	t := strings.TrimLeft(strings.TrimSpace(text), n4NoOutputLeadSet)
	if rest, ok := n4CutBracket(t, "(", "（"); ok {
		rest, ok = n4CutNoOutputWord(strings.TrimLeft(rest, n4NoOutputSpaceSet))
		if !ok {
			return false
		}
		// Up to 16 letters of the stray token, then the bracket's end.
		for n := 0; ; n++ {
			if after, ok := n4CutBracket(rest, ")", "）"); ok {
				return strings.TrimLeft(after, n4NoOutputTrailSet) == ""
			}
			r, size := utf8.DecodeRuneInString(rest)
			if size == 0 || n == 16 || r == '(' || r == '（' || r == '\n' {
				return false
			}
			rest = rest[size:]
		}
	}
	rest, ok := n4CutNoOutputWord(t)
	return ok && strings.TrimLeft(rest, n4NoOutputTrailSet) == ""
}

// n4EndsInNoOutput: the text's last words are the bracketed sentinel.
func n4EndsInNoOutput(t string) bool {
	t = strings.TrimRight(t, n4NoOutputTrailSet)
	in, ok := strings.CutSuffix(t, ")")
	if !ok {
		if in, ok = strings.CutSuffix(t, "）"); !ok {
			return false
		}
	}
	in = strings.TrimRight(in, n4NoOutputSpaceSet)
	for _, w := range n4NoOutputWordList {
		if len(in) < len(w) || !strings.EqualFold(in[len(in)-len(w):], w) {
			continue
		}
		before := strings.TrimRight(in[:len(in)-len(w)], n4NoOutputSpaceSet)
		return strings.HasSuffix(before, "(") || strings.HasSuffix(before, "（")
	}
	return false
}

// n4CutBracket cuts a bracket, half or full width, off t's start.
func n4CutBracket(t, half, full string) (string, bool) {
	if rest, ok := strings.CutPrefix(t, half); ok {
		return rest, true
	}
	return strings.CutPrefix(t, full)
}

// n4CutNoOutputWord cuts one of the sentinel's words, in any case, off t's
// start.
func n4CutNoOutputWord(t string) (string, bool) {
	for _, w := range n4NoOutputWordList {
		if len(t) >= len(w) && strings.EqualFold(t[:len(w)], w) {
			return t[len(w):], true
		}
	}
	return "", false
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
	n4NoOutputTrailSet = n4NoOutputLeadSet + "。."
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
	texts := make([]string, 0, 8) // on the stack: asked of every message each frame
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
	texts := make([]string, 0, 8) // on the stack: asked of every message each frame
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

package app

// y1: origin 5ab7ca64..abd7de98, the renderer side.
//   - b1a227cd src/lib/toolOutputMarkers.ts: the `[alma compacted …]` and
//     `[TRUNCATED for storage …]` markers are for the model; tool cards show
//     a quiet "…" where text was cut.
//   - b1a227cd shared/lib/duplicateReply.ts: a reply the server marked as a
//     repeat (metadata personalDuplicateOf) renders nothing.
//   - a38c0bb4 shared/lib/herdr/taskCards.ts: colour codes around the
//     `Herdr chat started` line don't hide the card.

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	// The cleaner's form: dots, the bracket, dots, on a line of its own.
	y1CompactedDotted = lazyre.New(`\n?\.{3}\[alma compacted\b[^\n]*?\]\.{3}\n?`)
	// Any other `[alma compacted …]`.
	y1CompactedBare = lazyre.New(`\.{0,3}\[alma compacted\b[^\]\n]*\]\.{0,3}`)
	// The storage cap's suffix.
	y1StorageTruncated = lazyre.New(`\n*\[TRUNCATED for storage:[^\n]*\]`)
	// For citations (webSearchUtils cleanCitationText).
	y1StorageTruncatedCite = lazyre.New(`\[TRUNCATED for storage:[^\]\n]*\]`)
	// A terminal colour code (taskCards ANSI).
	y1ANSI = lazyre.New("\x1b\\[[0-9;?]*[ -/]*[@-~]")
)

// y1HasModelMarkers is hasModelMarkers.
func y1HasModelMarkers(text string) bool {
	return strings.Contains(text, "[alma compacted") || strings.Contains(text, "[TRUNCATED for storage:")
}

// y1StripModelMarkers is stripModelMarkers.
func y1StripModelMarkers(text string) string {
	if !y1HasModelMarkers(text) {
		return text
	}
	text = y1CompactedDotted.ReplaceAllString(text, "\n…\n")
	text = y1CompactedBare.ReplaceAllString(text, "…")
	return y1StorageTruncated.ReplaceAllString(text, "\n…")
}

// y1StripValue is stripToolOutputMarkers over a decoded JSON value.
func y1StripValue(v any) any {
	switch t := v.(type) {
	case string:
		return y1StripModelMarkers(t)
	case []any:
		for i := range t {
			t[i] = y1StripValue(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = y1StripValue(t[k])
		}
	}
	return v
}

type y1Stripped struct {
	raw, out json.RawMessage
}

// y1StripCache keeps the stripped output per tool call (UI goroutine only).
var y1StripCache = map[string]y1Stripped{}

// y1StripOutput is a tool output with every string's markers stripped:
// the same slice when there are none.
func y1StripOutput(id string, raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte("[alma compacted")) && !bytes.Contains(raw, []byte("[TRUNCATED for storage:")) {
		return raw
	}
	if e, ok := y1StripCache[id]; ok && bytes.Equal(e.raw, raw) {
		return e.out
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(y1StripValue(v)) != nil {
		return raw
	}
	out := json.RawMessage(bytes.TrimRight(b.Bytes(), "\n"))
	if len(y1StripCache) > 512 {
		clear(y1StripCache)
	}
	y1StripCache[id] = y1Stripped{raw: raw, out: out}
	return out
}

// y1StripPart is the part a tool card shows: a copy with its output's
// markers stripped, or pt itself when there are none.
func y1StripPart(pt *api.Part) *api.Part {
	out := y1StripOutput(pt.ToolCallID, pt.Output)
	if len(out) == len(pt.Output) && (len(out) == 0 || &out[0] == &pt.Output[0]) {
		return pt
	}
	cp := *pt
	cp.Output = out
	return &cp
}

// y1IsHiddenDuplicateReply is isHiddenDuplicateReply.
func y1IsHiddenDuplicateReply(m *api.Message) bool {
	if m == nil || m.Role() != "assistant" {
		return false
	}
	var of string
	return msgMeta(m, "personalDuplicateOf", &of) && of != ""
}

package acpsession

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// An agent names a call by its title, and for a shell command some give the
// whole command: a script of 100 KB was stored three times, as the part's
// type, as its toolName and in its input, and every client read and compared
// all three (#814). A name this long keeps its start when the call's input has
// the rest.
const toolNameMax = 1000

// partName is the name the tool's part carries.
func (t *streamTool) partName() string {
	if len(t.toolName) <= toolNameMax {
		return t.toolName
	}
	// The part is built again on every word of the reply; the input is read
	// once for each value it takes (setArgs).
	if !t.nameRead {
		t.nameRead, t.nameCut = true, ""
		if holdsText(t.args, strings.Trim(t.toolName, "` \n"), 3) {
			n := toolNameMax
			for n > 0 && !utf8.RuneStart(t.toolName[n]) {
				n--
			}
			t.nameCut = strings.Clone(t.toolName[:n]) + "…"
		}
	}
	if t.nameCut != "" {
		return t.nameCut
	}
	return t.toolName
}

func (t *streamTool) setArgs(v any) { t.args, t.nameRead = unwrapArgs(v), false }

// holdsText: a string in v, down to depth levels, has all of text.
func holdsText(v any, text string, depth int) bool {
	switch v := v.(type) {
	case string:
		return len(v) >= len(text) && strings.Contains(v, text)
	case []any:
		if depth > 0 {
			for _, e := range v {
				if holdsText(e, text, depth-1) {
					return true
				}
			}
		}
	case *jsjson.Object:
		if depth > 0 {
			for _, k := range v.Keys() {
				if e, _ := v.Get(k); holdsText(e, text, depth-1) {
					return true
				}
			}
		}
	}
	return false
}

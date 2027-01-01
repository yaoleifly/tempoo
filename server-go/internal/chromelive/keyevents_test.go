package chromelive

import (
	"fmt"
	"testing"
)

func TestKeyEvents(t *testing.T) {
	for in, want := range map[string]string{
		"Enter":   "keyDown Enter \"\\r\" 0",
		"a":       "keyDown a \"a\" 0",
		"shift+a": "keyDown A \"A\" 8",
		"ctrl+a":  "rawKeyDown a <nil> 2",
		"Escape":  "rawKeyDown Escape <nil> 0",
	} {
		down, up := KeyEvents(in)
		txt := "<nil>"
		if s, ok := down["text"].(string); ok {
			txt = fmt.Sprintf("%q", s)
		}
		if got := fmt.Sprintf("%v %v %s %v", down["type"], down["key"], txt, down["modifiers"]); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
		if up["type"] != "keyUp" || up["key"] != down["key"] || up["code"] != down["code"] || up["text"] != nil {
			t.Errorf("%s lets go of something else: %v", in, up)
		}
	}
}

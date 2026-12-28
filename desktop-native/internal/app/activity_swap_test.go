package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A thought and a text that change places in a later copy of the message draw
// as what they now are: the groups were kept while only the states and the
// number of parts held, so the thought was drawn as the answer and the answer
// as "Thought for 1s" (Discord: 观复).
func TestSwappedPartsDeriveAnew(t *testing.T) {
	text := api.Part{Type: "text", Text: "It is closed.", State: "done"}
	thought := api.Part{Type: "reasoning", Text: "Did it close?", State: "done"}
	tail := api.Part{Type: "text", Text: "Anything else?", State: "done"}
	m := api.Message{ID: "m1", Message: api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{text, thought, tail}}}
	a := &App{}
	a.msgDerive(&m, false)
	m.Message.Parts = []api.Part{thought, text, tail}
	for _, g := range a.msgDerive(&m, false).groups {
		if isText := m.Message.Parts[g.start].Type == "text"; isText != (g.kind == msgGroupText) {
			t.Errorf("part %d (%s) is in a group of kind %v", g.start, m.Message.Parts[g.start].Type, g.kind)
		}
	}
}

package acpsession

import (
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
)

func delta(typ, id, text string) ai.StreamPart { return ai.StreamPart{Type: typ, ID: id, Text: text} }

// A part keeps its place and its kind from the first time it is shown: the
// clients add words by place. agy thinks between two pieces of one text block
// without ending it; the thought ended first and took the text's place, so the
// chat showed the thought as the answer and the answer as "Thought for 1s"
// (Discord: 观复).
func TestPartsKeepTheirPlace(t *testing.T) {
	cases := []struct {
		name  string
		parts []ai.StreamPart
		want  []string
	}{
		{"a thought inside a text block", []ai.StreamPart{
			{Type: "tool-input-start", ID: "c1", ToolName: "Bash"},
			{Type: "tool-result", ToolCallID: "c1", Output: "ok"},
			delta("text-start", "t0", ""), delta("text-delta", "t0", "Closing it."),
			delta("reasoning-start", "r0", ""), delta("reasoning-delta", "r0", "Did it "), delta("reasoning-delta", "r0", "close?"),
			delta("reasoning-end", "r0", ""),
			delta("text-delta", "t0", "It is "), delta("text-delta", "t0", "closed."), delta("text-end", "t0", ""),
			{Type: "finish"},
		}, []string{"tool-Bash", "text:Closing it.", "reasoning:Did it close?", "text:It is closed."}},
		{"a text inside a thought", []ai.StreamPart{
			delta("reasoning-start", "r0", ""), delta("reasoning-delta", "r0", "one"),
			delta("text-start", "t0", ""), delta("text-delta", "t0", "two"),
			delta("reasoning-delta", "r0", "three"), delta("reasoning-end", "r0", ""), delta("text-end", "t0", ""),
			{Type: "finish"},
		}, []string{"reasoning:one", "text:two", "reasoning:three"}},
		{"a tool while a thought is open", []ai.StreamPart{
			delta("reasoning-start", "r0", ""), delta("reasoning-delta", "r0", "one"),
			{Type: "tool-input-start", ID: "c1", ToolName: "Bash"},
			delta("reasoning-delta", "r0", "two"), delta("reasoning-end", "r0", ""),
			{Type: "finish"},
		}, []string{"reasoning:one", "tool-Bash", "reasoning:two"}},
		{"an empty thought does not cut a sentence", []ai.StreamPart{
			delta("text-start", "t0", ""), delta("text-delta", "t0", "one "),
			delta("reasoning-start", "r0", ""), delta("reasoning-delta", "r0", ""), delta("reasoning-end", "r0", ""),
			delta("text-delta", "t0", "two"), delta("text-end", "t0", ""),
			{Type: "finish"},
		}, []string{"text:one two"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var seen, last []string
			err := ProcessFullStream(slices.Values(c.parts), StreamDeps{SideChannel: NewSideChannel()}, func(m ai.UIMessage) bool {
				last = last[:0]
				for i, p := range m.Parts {
					if i == len(seen) {
						seen = append(seen, p.Type)
					}
					if seen[i] != p.Type {
						t.Errorf("part %d was shown as %s and is now %s", i, seen[i], p.Type)
						seen[i] = p.Type
					}
					w := p.Type
					if !strings.HasPrefix(w, "tool-") {
						w += ":" + p.Text
					}
					last = append(last, w)
				}
				if len(m.Parts) < len(seen) {
					t.Errorf("%d parts were shown, now %d", len(seen), len(m.Parts))
					seen = seen[:len(m.Parts)]
				}
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(last, c.want) {
				t.Fatalf("parts %q, want %q", last, c.want)
			}
		})
	}
}

package telegrambridge

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parseObj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

// A turn's first row (message_added) carries the first text chunk and the
// deltas follow it: the reply is the frame's text plus the deltas, each once.
func TestReplyAssembly(t *testing.T) {
	row := func(id, texts string) *jsonx.Object {
		return parseObj(t, `{"id":"`+id+`","threadId":"t1","message":{"id":"`+id+`","role":"assistant","parts":[{"type":"step-start"}`+texts+`]}}`)
	}
	text := func(s string) string { return `,{"type":"text","text":"` + s + `","state":"streaming"}` }
	appendDelta := func(g *gen, id, s string) {
		d := parseObj(t, `{"type":"text_append","partType":"text","partIndex":1,"text":"`+s+`"}`)
		g.addDeltaText(id, deltaText(d), false)
	}

	t.Run("first chunk in the first row", func(t *testing.T) {
		g := &gen{}
		g.addFrameText(row("a1", text("Short ")))
		appendDelta(g, "a1", "answer from ")
		appendDelta(g, "a1", "the mock.")
		if g.accumulatedText != "Short answer from the mock." {
			t.Fatalf("got %q", g.accumulatedText)
		}
	})
	t.Run("frame and deltas counted once", func(t *testing.T) {
		g := &gen{}
		g.addFrameText(row("a1", text("Short ")))
		appendDelta(g, "a1", "answer.")
		g.addFrameText(row("a1", text("Short answer.")))
		g.addFrameText(row("a1", text("Short answer. More")))
		appendDelta(g, "a1", " text.")
		g.addFrameText(row("a1", text("Short ")))
		if g.accumulatedText != "Short answer. More text." {
			t.Fatalf("got %q", g.accumulatedText)
		}
	})
	t.Run("empty first row, all from deltas", func(t *testing.T) {
		g := &gen{}
		g.addFrameText(row("a1", text("")))
		g.addDeltaText("a1", deltaText(parseObj(t, `{"type":"part_add","part":{"type":"text","text":"All "}}`)), true)
		appendDelta(g, "a1", "deltas.")
		if g.accumulatedText != "All deltas." {
			t.Fatalf("got %q", g.accumulatedText)
		}
	})
	t.Run("only assistant text parts", func(t *testing.T) {
		g := &gen{}
		g.addFrameText(parseObj(t, `{"id":"u1","message":{"role":"user","parts":[{"type":"text","text":"question"}]}}`))
		g.addFrameText(parseObj(t, `{"id":"a0","message":{"role":"assistant","parts":[{"type":"reasoning","text":"thinking"}]}}`))
		g.addFrameText(parseObj(t, `{"id":42,"message":{"role":"assistant","parts":[{"type":"text","text":"bad id"}]}}`))
		g.addFrameText(row("a1", text("One.")+text("Two.")))
		g.addFrameText(row("a2", text("After ")))
		appendDelta(g, "a2", "it.")
		if g.accumulatedText != "One.Two.After it." {
			t.Fatalf("got %q", g.accumulatedText)
		}
	})
	t.Run("delta kinds", func(t *testing.T) {
		for in, want := range map[string]string{
			`{"type":"text_append","partType":"output_text","text":"a"}`: "a",
			`{"type":"text_append","partType":"reasoning","text":"a"}`:   "",
			`{"type":"text-delta","textDelta":"b"}`:                      "b",
			`{"type":"part_add","part":{"type":"tool-Bash"}}`:            "",
			`{"type":"text_append","partType":"text","text":{"x":1}}`:    "",
		} {
			if got := deltaText(parseObj(t, in)); got != want {
				t.Errorf("%s: got %q want %q", in, got, want)
			}
		}
	})
	t.Run("ignores subagent rows and nested parentToolCallId parts", func(t *testing.T) {
		g := &gen{}
		g.addFrameText(parseObj(t, `{"id":"sub1","parentToolCallId":"tc_1","message":{"role":"assistant","parts":[{"type":"text","text":"subagent"}]}}`))
		g.addFrameText(parseObj(t, `{"id":"a1","message":{"role":"assistant","parts":[{"type":"text","text":"Main "},{"type":"text","text":"nested","parentToolCallId":"tc_1"}]}}`))
		if got := deltaText(parseObj(t, `{"type":"part_add","part":{"type":"text","text":"nested","parentToolCallId":"tc_1"}}`)); got != "" {
			t.Fatalf("nested part_add delta not ignored: %q", got)
		}
		if g.accumulatedText != "Main " {
			t.Fatalf("got %q want %q", g.accumulatedText, "Main ")
		}
		msg := parseObj(t, `{"role":"assistant","parts":[{"type":"text","text":"nested","parentToolCallId":"tc_1"},{"type":"text","text":"Final"}]}`)
		if got := textOf(msg, true); got != "Final" {
			t.Fatalf("textOf leaked nested part: %q", got)
		}
	})
}

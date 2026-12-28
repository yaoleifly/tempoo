package threads

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// bigDelta is a message_delta that carries a whole tool output.
func bigDelta(size int) *jsjson.Object {
	d := jsjson.NewObject()
	d.Set("type", "tool_output_set")
	d.Set("toolCallId", "c1")
	d.Set("output", strings.Repeat("a line of output\n", size/17))
	o := jsjson.NewObject()
	o.Set("messageId", "m1")
	o.Set("threadId", "t1")
	o.Set("deltas", []any{d})
	return o
}

// TestSideEffectDataOfADelta: the side effects see a delta's ids without the
// frame being written and read for them; any other event is seen whole.
func TestSideEffectDataOfADelta(t *testing.T) {
	big := bigDelta(1 << 20)
	got := sideEffectData("message_delta", big)
	if got.Val("threadId") != "t1" || got.Val("deltas") != nil {
		t.Fatalf("a delta's data: threadId %v, deltas %v", got.Val("threadId"), got.Val("deltas") != nil)
	}
	if n := testing.AllocsPerRun(20, func() { sideEffectData("message_delta", big) }); n > 12 {
		t.Fatalf("%v allocations for the ids of a delta", n)
	}
	if got := sideEffectData("generation_completed", map[string]any{"threadId": "t1", "assistantMessageId": "m2"}); got.Val("assistantMessageId") != "m2" {
		t.Fatal("an event's data isn't seen whole")
	}
	if got := sideEffectData("message_delta", map[string]any{"threadId": "t1", "n": 1}); got.Val("threadId") != "t1" {
		t.Fatal("a delta that isn't an object loses its id")
	}
	if sideEffectData("message_delta", nil) != nil {
		t.Fatal("no data became an object")
	}
}

func BenchmarkSideEffectData(b *testing.B) {
	for name, size := range map[string]int{"word": 17, "1MB": 1 << 20} {
		d := bigDelta(size)
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sideEffectData("message_delta", d)
			}
		})
		b.Run(name+"/whole", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sideEffectData("", d)
			}
		})
	}
}

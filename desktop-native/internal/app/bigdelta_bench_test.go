package app

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// A reply like the one of #581: 245 tool calls with a text after each.
func bigReply(outBytes int) (api.Message, []json.RawMessage) {
	m := benchMsgIn("bench", "big-a", "assistant", "", 1)
	m.Message.Parts = nil
	var outs []json.RawMessage
	for i := 0; i < 245; i++ {
		line := fmt.Sprintf("%04d internal/app/file_%d.go: if a < b && c > d { return \"x\" }\n", i, i)
		out, _ := json.Marshal(strings.Repeat(line, outBytes/len(line)+1)[:outBytes])
		outs = append(outs, out)
		var p, tx api.Part
		bigMust(json.Unmarshal([]byte(fmt.Sprintf(`{"type":"tool-Bash","toolCallId":"t%d","state":"output-available","input":{"command":"ls %d"},"output":%s}`, i, i, out)), &p))
		bigMust(json.Unmarshal([]byte(fmt.Sprintf(`{"type":"text","text":"Step %d is done, now the next one."}`, i)), &tx))
		m.Message.Parts = append(m.Message.Parts, p, tx)
	}
	return m, outs
}

func bigMust(err error) {
	if err != nil {
		panic(err)
	}
}

func TestBigDeltaCost(t *testing.T) {
	if os.Getenv("BIGDELTA") == "" {
		t.Skip("BIGDELTA=1 measures")
	}
	for _, c := range []struct {
		name  string
		bytes int
		tools int // tool outputs re-sent with the text
	}{{"245x5KB resent", 5000, 245}, {"text only", 5000, 0}, {"one 1.2MB output", 5000, -1}, {"whole message", 5000, 0}, {"text, code in it", 5000, 0}} {
		a := New()
		m, outs := bigReply(c.bytes)
		if c.name == "text, code in it" {
			for i := 1; i < len(m.Message.Parts); i += 20 {
				m.Message.Parts[i].Text += "\n\n```go\n" + strings.Repeat("x := call(1, 2)\n", 12) + "```\n"
			}
			m.Message.Parts[489].State = "streaming"
		}
		a.BenchLoad(1)
		passes := 0
		ts := a.state("bench")
		ts.data.Messages = []api.Message{m}
		tt := ui.NewTester(func(c *ui.Context) { passes++; a.View(c) }, 1440, 900)
		tt.Frame()
		one, _ := json.Marshal(strings.Repeat("0123456789 <abc> & \"def\"\n", 48000))
		seq := 0
		var uis, sock, frame []float64
		for n := 0; n < 40; n++ {
			var ds []map[string]any
			for i := 0; i < c.tools; i++ {
				seq++
				ds = append(ds, map[string]any{"type": "tool_output_set", "messageId": "big-a", "threadId": "bench", "streamEpoch": "e", "seq": seq, "partIndex": 2 * i, "toolCallId": fmt.Sprintf("t%d", i), "output": outs[i], "state": "output-available"})
			}
			if c.tools < 0 {
				seq++
				v := append([]byte(nil), one...)
				v[1] = byte('a' + n%26)
				ds = append(ds, map[string]any{"type": "tool_output_set", "messageId": "big-a", "threadId": "bench", "streamEpoch": "e", "seq": seq, "partIndex": 0, "toolCallId": "t0", "output": json.RawMessage(v), "state": "output-available"})
			}
			seq++
			ds = append(ds, map[string]any{"type": "text_append", "messageId": "big-a", "threadId": "bench", "streamEpoch": "e", "seq": seq, "partIndex": 489, "text": " word"})
			b, _ := json.Marshal(map[string]any{"messageId": "big-a", "threadId": "bench", "deltas": ds})
			ev := api.Event{Type: "message_delta", Data: b}
			if c.name == "whole message" {
				w := ts.data.Messages[0].Clone()
				w.Message.Parts[489].Text += " word"
				ev.Type = "message_updated"
				ev.Data, _ = json.Marshal(w)
				b = ev.Data
			}
			s, u := bigDeltaApply(a, ev)
			passes = 0
			t0 := time.Now()
			tt.Frame()
			sock, uis, frame = append(sock, s.Seconds()*1000), append(uis, u.Seconds()*1000), append(frame, time.Since(t0).Seconds()*1000/float64(passes))
			if n == 0 {
				fmt.Printf("BD %-18s event %d KB, %d passes\n", c.name, len(b)/1024, passes)
			}
		}
		sort.Float64s(uis)
		sort.Float64s(frame)
		sort.Float64s(sock)
		got := ts.data.Messages[0].Message.Parts
		fmt.Printf("BD %-18s ui thread median %.3f ms max %.3f, socket goroutine %.3f ms, one frame %.3f ms; parts %d last %q\n", c.name, uis[20], uis[39], sock[20], frame[20], len(got), got[489].Text[len(got[489].Text)-9:])
	}
}

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// longRun is an agent's reply as the long ones are: n steps in a row, a
// thought before every third of them, the answer after.
func longRun(id string, n int, live bool) api.Message {
	m := benchMsgIn("bench", id, "assistant", "", 3)
	m.Message.Parts = nil
	add := func(js string) {
		var p api.Part
		bigMust(json.Unmarshal([]byte(js), &p))
		m.Message.Parts = append(m.Message.Parts, p)
	}
	for i := 0; i < n; i++ {
		if i%3 == 0 {
			q, _ := json.Marshal(fmt.Sprintf("The setting is read in `file_%d.go`, so the next thing to look at is who writes it, and whether the write can come before the read.", i))
			add(`{"type":"reasoning","state":"done","text":` + string(q) + `}`)
		}
		out, _ := json.Marshal(strings.Repeat(fmt.Sprintf("%04d internal/app/file_%d.go: ok\n", i, i), 40))
		switch i % 4 {
		case 0, 1:
			add(fmt.Sprintf(`{"type":"tool-Bash","toolCallId":"t%d","state":"output-available","input":{"command":"go test ./internal/app -run Test%d"},"output":%s}`, i, i, out))
		case 2:
			add(fmt.Sprintf(`{"type":"tool-Read","toolCallId":"t%d","state":"output-available","input":{"file_path":"/w/alma/internal/app/file_%d.go"},"output":%s}`, i, i, out))
		case 3:
			add(fmt.Sprintf(`{"type":"tool-Edit","toolCallId":"t%d","state":"output-available","input":{"file_path":"/w/alma/internal/app/file_%d.go","old_string":"a := %d\nb := 2","new_string":"a := %d\nb := 3"},"output":"ok"}`, i, i, i, i+1))
		}
	}
	if live {
		add(`{"type":"tool-Bash","toolCallId":"live","state":"input-available","input":{"command":"go build ./..."}}`)
	} else {
		q, _ := json.Marshal(BenchReply)
		add(`{"type":"text","state":"done","text":` + string(q) + `}`)
	}
	return m
}

func TestLongRunCost(t *testing.T) {
	if os.Getenv("LONGREPLY") == "" {
		t.Skip("LONGREPLY=1 measures")
	}
	med := func(v []float64) float64 { sort.Float64s(v); return v[len(v)/2] }
	for _, mode := range []string{"live", "folded", "timeline"} {
		if o := os.Getenv("LONGMODE"); o != "" && o != mode {
			continue
		}
		for _, n := range []int{5, 60, 150, 300} {
			if os.Getenv("LONGN") != "" && os.Getenv("LONGN") != fmt.Sprint(n) {
				continue
			}
			var open, still, wheel, alloc []float64
			shows := 0
			for round := 0; round < 5; round++ {
				a := New()
				a.BenchLoad(2)
				if mode != "live" {
					a.BenchEndStream()
				}
				passes := 0
				tt := ui.NewTester(func(c *ui.Context) { passes++; a.View(c) }, 1440, 900)
				tt.Frame()
				ts := a.state("bench")
				msg := longRun("a-new", n, mode == "live")
				k := len(ts.data.Messages) - 1
				ts.data.Messages = append(append([]api.Message{}, ts.data.Messages[:k]...), msg)
				ts.list.ScrollToEnd()
				one := func(f func()) float64 {
					f()
					passes = 0
					t0 := time.Now()
					tt.Frame()
					return time.Since(t0).Seconds() * 1000 / float64(max(passes, 1))
				}
				open = append(open, one(func() {}))
				if mode == "timeline" {
					for _, st := range a.msgState().segs {
						st.timeline = true
					}
				}
				for i := 0; i < 6; i++ {
					tt.Advance(300 * time.Millisecond)
					tt.Frame()
				}
				var m0, m1 runtime.MemStats
				runtime.ReadMemStats(&m0)
				p0 := 0
				for i := 0; i < 20; i++ {
					still = append(still, one(func() { tt.Advance(33 * time.Millisecond) }))
					p0 += passes
				}
				runtime.ReadMemStats(&m1)
				alloc = append(alloc, float64(m1.TotalAlloc-m0.TotalAlloc)/1024/float64(p0))
				for i := 0; i < 20; i++ {
					wheel = append(wheel, one(func() { tt.Scroll(700, 400, 0, 40) }))
				}
				shows = len(tt.Texts())
				runtime.KeepAlive(tt)
			}
			fmt.Printf("RUN %-8s %4d steps: open %.2f ms a pass, still %.2f ms, wheel %.2f ms, %.0f KB a frame, %d texts\n", mode, n, med(open), med(still), med(wheel), med(alloc), shows)
		}
	}
}

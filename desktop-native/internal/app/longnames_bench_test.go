//go:build !windows && !js

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// longNamesRun is the reply of #814: n shell calls of an ACP agent, whose
// title for a call is the whole command, so the command stands in the
// part's type, in its toolName and in its input. big of them are whole
// scripts of 20 to 100 KB, the others a few KB.
func longNamesRun(id string, n, big int, live bool) api.Message {
	m := benchMsgIn("bench", id, "assistant", "", 3)
	m.Message.Parts = nil
	add := func(v map[string]any) {
		js, err := json.Marshal(v)
		bigMust(err)
		var p api.Part
		bigMust(json.Unmarshal(js, &p))
		m.Message.Parts = append(m.Message.Parts, p)
	}
	line := "rows = [r for r in load('data/part_%d.json') if r['kind'] == 'step' and r['ms'] > 16]  # pass %d\n"
	script := func(i, size int) string {
		var b strings.Builder
		b.WriteString("python3 -B -c '\nimport json, sys\n")
		for k := 0; b.Len() < size; k++ {
			fmt.Fprintf(&b, line, i, k)
		}
		b.WriteString("print(len(rows))'")
		return b.String()
	}
	for i := 0; i < n; i++ {
		if i%22 == 0 {
			add(map[string]any{"type": "reasoning", "state": "done", "text": fmt.Sprintf("Pass %d is read back before the next one is written.", i)})
		}
		size := 1500 + i%7*700
		if big > 0 && i%(n/big) == n/big-1 {
			size = 20000 + i*7919%82000
		}
		cmd := script(i, size)
		st := "output-available"
		if live && i == n-1 {
			st = "input-available"
		}
		add(map[string]any{"type": "tool-" + cmd, "toolName": cmd, "toolCallId": fmt.Sprintf("n%d", i), "state": st,
			"input": map[string]any{"command": cmd}, "output": strings.Repeat(fmt.Sprintf("%04d ok\n", i), 390)})
	}
	if !live {
		add(map[string]any{"type": "text", "state": "done", "text": BenchReply})
	}
	return m
}

// longCPU is what the process has used so far: the Macs that run this are
// busy, and a wall clock would time their other work.
func longCPU() time.Duration {
	var u syscall.Rusage
	bigMust(syscall.Getrusage(syscall.RUSAGE_SELF, &u))
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

func TestLongNamesCost(t *testing.T) {
	if os.Getenv("LONGNAMES") == "" {
		t.Skip("LONGNAMES=1 measures")
	}
	med := func(v []float64) float64 { sort.Float64s(v); return v[len(v)/2] }
	p95 := func(v []float64) float64 { sort.Float64s(v); return v[len(v)*95/100] }
	for _, mode := range []string{"live", "folded", "timeline"} {
		if o := os.Getenv("LONGMODE"); o != "" && o != mode {
			continue
		}
		for _, kind := range []string{"short", "long"} {
			if o := os.Getenv("LONGKIND"); o != "" && o != kind {
				continue
			}
			var open, still, wheel, alloc, held []float64
			shows := 0
			for round := 0; round < 1; round++ {
				a := New()
				a.BenchLoad(2)
				var h0, h1 runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&h0)
				if mode != "live" {
					a.BenchEndStream()
				}
				passes := 0
				tt := ui.NewTester(func(c *ui.Context) { passes++; a.View(c) }, 1440, 900)
				tt.Frame()
				ts := a.state("bench")
				var msg api.Message
				if kind == "short" {
					msg = longRun("a-new", 241, mode == "live")
				} else {
					msg = longNamesRun("a-new", 241, 21, mode == "live")
				}
				k := len(ts.data.Messages) - 1
				ts.data.Messages = append(append([]api.Message{}, ts.data.Messages[:k]...), msg)
				ts.list.ScrollToEnd()
				one := func(f func()) float64 {
					f()
					passes = 0
					t0 := longCPU()
					tt.Frame()
					return (longCPU() - t0).Seconds() * 1000 / float64(max(passes, 1))
				}
				open = append(open, one(func() {}))
				if mode == "timeline" {
					for _, st := range a.msgState().segs {
						st.timeline = true
					}
				}
				for i := 0; i < 3; i++ {
					tt.Advance(600 * time.Millisecond)
					tt.Frame()
				}
				var m0, m1 runtime.MemStats
				runtime.ReadMemStats(&m0)
				p0 := 0
				for i := 0; i < 4; i++ {
					still = append(still, one(func() { tt.Advance(33 * time.Millisecond) }))
					p0 += passes
				}
				runtime.ReadMemStats(&m1)
				alloc = append(alloc, float64(m1.TotalAlloc-m0.TotalAlloc)/1024/float64(p0))
				for i := 0; i < 15; i++ {
					wheel = append(wheel, one(func() { tt.Scroll(700, 400, 0, -160) }))
				}
				for i := 0; i < 15; i++ {
					wheel = append(wheel, one(func() { tt.Scroll(700, 400, 0, 160) }))
				}
				shows = len(tt.Texts())
				runtime.GC()
				runtime.ReadMemStats(&h1)
				held = append(held, (float64(h1.HeapAlloc)-float64(h0.HeapAlloc))/1e6)
				runtime.KeepAlive(tt)
			}
			fmt.Printf("RUN "+os.Getenv("LONGLABEL")+" %-8s %-5s open %.1f ms, still %.2f, wheel med %.2f p95 %.2f max %.1f ms, %.0f KB a frame, holds %.1f MB, %d texts\n", mode, kind,
				med(open), med(still), med(wheel), p95(wheel), wheel[len(wheel)-1], med(alloc), med(held), shows)
		}
	}
}

// A reply whose calls carry their scripts as names scrolls as one with
// plain names does (#814). It took a hundred times as long: every frame
// read every script again, in the footer, the phases and the row labels.
func TestLongToolNamesDrawLikePlainOnes(t *testing.T) {
	cost := func(msg api.Message, timeline bool) (ms float64, kb float64) {
		a := New()
		a.BenchLoad(2)
		a.BenchEndStream()
		passes := 0
		tt := ui.NewTester(func(c *ui.Context) { passes++; a.View(c) }, 1440, 900)
		tt.Frame()
		ts := a.state("bench")
		k := len(ts.data.Messages) - 1
		ts.data.Messages = append(append([]api.Message{}, ts.data.Messages[:k]...), msg)
		ts.list.ScrollToEnd()
		tt.Frame()
		if timeline {
			for _, st := range a.msgState().segs {
				st.timeline = true
			}
		}
		for i := 0; i < 3; i++ {
			tt.Advance(600 * time.Millisecond)
			tt.Frame()
		}
		var v []float64
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		all := 0
		for i := 0; i < 9; i++ {
			tt.Scroll(700, 400, 0, float32(160-320*(i%2)))
			passes = 0
			t0 := longCPU()
			tt.Frame()
			v = append(v, (longCPU()-t0).Seconds()*1000/float64(max(passes, 1)))
			all += passes
		}
		runtime.ReadMemStats(&m1)
		sort.Float64s(v)
		return v[len(v)/2], float64(m1.TotalAlloc-m0.TotalAlloc) / 1024 / float64(max(all, 1))
	}
	for _, timeline := range []bool{false, true} {
		plain, plainKB := cost(longRun("a-new", 241, false), timeline)
		long, longKB := cost(longNamesRun("a-new", 241, 21, false), timeline)
		t.Logf("timeline %v: plain %.2f ms %.0f KB, long %.2f ms %.0f KB", timeline, plain, plainKB, long, longKB)
		if long > 6*plain+2 {
			t.Errorf("timeline %v: a frame takes %.2f ms, %.2f ms with plain names", timeline, long, plain)
		}
		if longKB > 3*plainKB+40 {
			t.Errorf("timeline %v: a frame allocates %.0f KB, %.0f KB with plain names", timeline, longKB, plainKB)
		}
	}
}

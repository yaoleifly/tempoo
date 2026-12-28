package app

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// What a frame costs with a long Write or Edit opened in an agent's chat.
func TestLongCodeFrames(t *testing.T) {
	if os.Getenv("MYGO_PERF") == "" {
		t.Skip("MYGO_PERF")
	}
	a := &App{}
	p := theme.Dark()
	src := func(n int, tag string) string {
		var b strings.Builder
		for i := range n {
			if tag != "" && i%10 == 0 {
				fmt.Fprintf(&b, "\tresult := compute%s(%d, \"%s\") // changed\n", tag, i, tag)
				continue
			}
			fmt.Fprintf(&b, "\tif value, ok := table[%d]; ok { return value * %d }\n", i, i)
		}
		return b.String()
	}
	for _, n := range []int{50, 500, 2000} {
		for _, kind := range []string{"write", "edit"} {
			s, o := src(n, "New"), src(n, "Old")
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Scroll(c.Key("s")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
					if kind == "write" {
						a.hdcCode(c, p, s, "go")
					} else {
						hdcDiff(c, p, o, s, "a.go")
					}
				})
			}, 900, 700)
			t0 := time.Now()
			tt.Frame()
			first := time.Since(t0)
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			t0 = time.Now()
			k := 0
			for ; k < 200 && time.Since(t0) < 3*time.Second; k++ {
				tt.Scroll(400, 300, 0, -20)
				tt.Frame()
			}
			d := time.Since(t0)
			runtime.ReadMemStats(&m1)
			fmt.Printf("LONG %-5s %4d lines: first %6.1f ms, then %6.2f ms and %7.0f KB a frame\n", kind, n,
				float64(first.Microseconds())/1000, float64(d.Microseconds())/1000/float64(k), float64(m1.TotalAlloc-m0.TotalAlloc)/1024/float64(k))
		}
	}
	// A finished turn's footer counts the lines of everything it changed.
	for _, n := range []int{5, 40} {
		items := []herdr.ChatItem{{ID: "u", Kind: herdr.KindUser, Text: "go"}}
		for i := range n {
			items = append(items, herdr.ChatItem{ID: fmt.Sprint("t", i), Kind: herdr.KindTool, Tool: &herdr.ToolCall{Name: "Edit", Done: true, HasResult: true,
				Input: map[string]any{"file_path": "a.go", "old_string": src(60+i, "Old"), "new_string": src(60+i, "New")}}})
		}
		items = append(items, herdr.ChatItem{ID: "r", Kind: herdr.KindAssistant, Text: "done"})
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		t0 := time.Now()
		for range 100 {
			ux58Ends(items, false)
		}
		d := time.Since(t0)
		runtime.ReadMemStats(&m1)
		fmt.Printf("LONG turn of %2d edits: %6.3f ms and %7.0f KB a frame\n", n, float64(d.Microseconds())/1000/100, float64(m1.TotalAlloc-m0.TotalAlloc)/1024/100)
	}
}

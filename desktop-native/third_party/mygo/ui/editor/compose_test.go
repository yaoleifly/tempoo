package editor

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Something other than the input method that changes what it composes, or
// the caret, ends the composition: what comes next goes to the caret, and
// leaves the rest of the text.
func TestCompositionEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		act  func(tt *ui.Tester, b *Buffer)
		want string
	}{
		{"a click at the start", func(tt *ui.Tester, _ *Buffer) { tt.ClickAt(60, 12) }, "ㄱ안녕"},
		{"Select All", func(tt *ui.Tester, _ *Buffer) { tt.Command("selectAll") }, "ㄱ"},
		{"the app sets the text", func(_ *ui.Tester, b *Buffer) { b.Set("가나다") }, "가나다ㄱ"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := NewBuffer("")
			st := &State{Buffer: b}
			tt := ui.NewTester(func(c *ui.Context) { View(c, st).Size(400, 300) }, 400, 300)
			tt.Frame()
			tt.ClickAt(200, 12)
			tt.Type("안")
			tt.Compose("녕", 1)
			tt.Frame()
			if got := b.String(); got != "안녕" {
				t.Fatalf("composed %q", got)
			}
			c.act(tt, b)
			tt.Frame()
			tt.Compose("ㄱ", 1)
			tt.Frame()
			if got := b.String(); got != c.want {
				t.Fatalf("left %q, want %q", got, c.want)
			}
		})
	}
}

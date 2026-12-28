package richtext

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A key or a command the input method does not take ends the composition:
// the text stays where it was composed, and what comes next goes to the
// caret.
func TestCompositionEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		act  func(tt *ui.Tester)
		want string
	}{
		{"a key", func(tt *ui.Tester) { tt.Key(0, ui.KeyHome) }, "ㄱ안녕"},
		{"Select All", func(tt *ui.Tester) { tt.Command("selectAll") }, "ㄱ"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := NewDocument(NewText(""))
			tt := ui.NewTester(func(c *ui.Context) { Editor(c, doc).Size(400, 300) }, 400, 300)
			tt.Frame()
			tt.ClickAt(200, 20)
			tt.Type("안")
			tt.Compose("녕", 1)
			tt.Frame()
			c.act(tt)
			tt.Type("ㄱ")
			tt.Frame()
			if got := doc.Text().PlainText(); got != c.want {
				t.Fatalf("left %q, want %q", got, c.want)
			}
		})
	}
}

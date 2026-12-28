package markdown

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A CodeLink whose answers change (a file found on a slow disk only later)
// says so through CodeLinkRev; without a change a paragraph is not asked
// again (alma patch).
func TestCodeLinkRevAsksAgain(t *testing.T) {
	var rev uint64
	asked := 0
	o := &Options{
		CodeLink:    func(string) (string, string) { asked++; return "", "" },
		CodeLinkRev: func() uint64 { return rev },
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, "see `/w/a.go` here", o) }, 400, 200)
	tt.Frame()
	first := asked
	if first == 0 {
		t.Fatal("CodeLink was never asked")
	}
	tt.Frame()
	if asked != first {
		t.Errorf("asked again with nothing changed: %d, then %d", first, asked)
	}
	rev++
	tt.Frame()
	if asked == first {
		t.Error("not asked again after the answers changed")
	}
}

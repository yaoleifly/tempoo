//go:build e2e

package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Reply Style → Classic (Discord: zkliang): the reply in the user's
// bubble's size and full ink, as before 0.4.1488; Reading back to its own.
func TestE2EClassicProse(t *testing.T) {
	b, _ := json.Marshal(map[string]any{"threads": []any{
		polThread("classic-prose", "classic", [][2]string{{"同一句话 the same sentence 对比字号", f5Reply}}),
	}})
	a, p, tt, _ := msgE2EStart(t, string(b))
	defer a.Close()
	tt.SetSize(1400, 900)
	polSetTree(a, "ui", "chatWidth", "standard")
	polScheme(a, tt, "light")
	polOpen(t, a, p, tt, "classic-prose", 2)
	a.states["classic-prose"].list.ScrollTo(0, ui.Start)
	tt.Advance(600 * time.Millisecond)
	pl := theme.Light()
	if got := a.msgMarkdown(pl).prose.Theme.FontSize; got != msgProseSize {
		t.Fatalf("reading reply at %v, want %v", got, float32(msgProseSize))
	}
	p1Shot(t, a, p, tt, "classic-prose-reading")
	polSetTree(a, "ui", "replyStyle", "classic")
	tt.Advance(600 * time.Millisecond)
	th := a.msgMarkdown(pl).prose.Theme
	if th.FontSize != a.md.Theme.FontSize || th.FontSize == msgProseSize {
		t.Fatalf("classic reply at %v, want the page's %v", th.FontSize, a.md.Theme.FontSize)
	}
	if th.Text != a.md.Theme.Text || th.BlockSpacing != .8 {
		t.Fatalf("classic ink %v / gap %v, want %v / .8", th.Text, th.BlockSpacing, a.md.Theme.Text)
	}
	p1Shot(t, a, p, tt, "classic-prose-classic")
	polSetTree(a, "ui", "replyStyle", "reading")
	tt.Advance(300 * time.Millisecond)
	if got := a.msgMarkdown(pl).prose.Theme.FontSize; got != msgProseSize {
		t.Fatalf("back to reading at %v", got)
	}
}

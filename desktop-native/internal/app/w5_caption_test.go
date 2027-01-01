package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A file sent with a caption says what it is on its row, in full, and the
// row is as tall as that takes; one without a caption is a single line. The
// kind is after the name, without the extension the name already ends in.
func TestW5CardCaption(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	const long = "Third-quarter sales by region and month. East and South grew 18% and 11%; the North-West dropped in September, and page 4 explains why. The last page has next quarter's forecast."
	for _, dark := range []bool{false, true} {
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		a, ts := w5cApp(t)
		a.settingsTree = map[string]any{"general": map[string]any{"theme": scheme}}
		a.themeSetting = scheme
		m := &ts.data.Messages[len(ts.data.Messages)-1]
		m.Message.Metadata, _ = json.Marshal(map[string]any{"endResources": []map[string]any{
			{"type": "file", "path": "/out/q3-report.pdf", "title": "q3-report.pdf", "description": long},
			{"type": "file", "path": "/out/q3-sales.xlsx", "title": "q3-sales.xlsx", "description": "Raw numbers behind the report"},
			{"type": "file", "path": "/out/slides.pptx", "title": "slides.pptx"},
		}})
		tt := ui.NewTester(a.View, 1100, 820)
		tt.SetScale(2)
		tt.SetDark(dark)
		rfFrames(tt, 30)
		rfSave(t, tt, "card-caption-"+scheme)
		name, ok := tt.Find("q3-report.pdf")
		body, ok2 := tt.Find(long)
		if !ok || !ok2 || body.H < 30 || body.Y < name.Y+name.H-1 {
			t.Fatalf("%s: the caption is not whole under the name: %+v under %+v: %q", scheme, body, name, tt.Texts())
		}
		if !tt.HasText("Raw numbers behind the report") || !tt.HasText("Slides") || tt.HasText("Slides · PPTX") {
			t.Errorf("%s: cards say %q", scheme, tt.Texts())
		}
		tall, ok := tt.Find("Open q3-report.pdf")
		short, ok2 := tt.Find("Open q3-sales.xlsx")
		line, ok3 := tt.Find("Open slides.pptx")
		if !ok || !ok2 || !ok3 || tall.H <= short.H || short.H <= line.H || line.H != replyRowH {
			t.Errorf("%s: rows of %v, %v and %v, want the last %v", scheme, tall.H, short.H, line.H, replyRowH)
		}
		if tall.X != short.X || tall.W != line.W || short.Y < tall.Y+tall.H || line.Y < short.Y+short.H {
			t.Errorf("%s: the files are not one under another: %+v, %+v, %+v", scheme, tall, short, line)
		}
	}
}

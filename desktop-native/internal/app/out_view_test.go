package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Outputs open in full in the panel: documents, text and pictures; a page
// goes to the dock's browser, or shows as its source with no browser here;
// code, PDFs and archives stay with the editor (Discord: xiaoyumuxi).
func TestOutViewOpen(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "report.md")
	if err := os.WriteFile(md, []byte("# Report\n\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	cases := []struct {
		name string
		kind int
	}{
		{"report.md", outViewMarkdown}, {"NOTES.MARKDOWN", outViewMarkdown}, {"a.txt", outViewText},
		{"data.csv", outViewText}, {"shot.png", outViewImage}, {"p.JPEG", outViewImage},
		{"index.html", outViewText}, // no browser in a bare App: the page's source
		{"main.go", outViewNone}, {"spec.pdf", outViewNone}, {"out.zip", outViewNone},
	}
	for _, tc := range cases {
		var st outPanelSt
		ok := a.outViewOpen(&st, outFile{path: tc.name, abs: filepath.Join(dir, tc.name), line: 3})
		if ok != (tc.kind != outViewNone) {
			t.Fatalf("%s: opened %v", tc.name, ok)
		}
		if ok && (st.viewKind != tc.kind || st.view == "" || st.viewLine != 3) {
			t.Fatalf("%s: kind %d view %q line %d", tc.name, st.viewKind, st.view, st.viewLine)
		}
	}
	var st outPanelSt
	if a.outViewOpen(&st, outFile{path: "remote.md"}) || st.view != "" {
		t.Fatal("a file not on this computer opened")
	}
}

// A row opens in full with a click or Enter, rendered in the panel; Back
// returns to the list, the arrows move along it, and the row's menu has
// Preview too. No card with the file's head sits over the list (Discord:
// xiaoyumuxi).
func TestOutViewerInPanel(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "handoff.md")
	if err := os.WriteFile(md, []byte("# Handoff notes\n\nThe **launch** checklist:\n\n- ship the build\n- reply to users\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(cfg, []byte(`{"mcpServers": {"fs": {}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New()
	t.Cleanup(a.Close)
	p := theme.Light()
	st := &outPanelSt{}
	files := []outFile{
		{path: md, abs: md, rel: "handoff.md", at: time.Now(), content: "# Handoff notes"},
		{path: cfg, abs: cfg, rel: "mcp.json", at: time.Now().Add(-time.Minute)},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(300).Height(640).Children(func() {
			a.outPanel(c, p, st, files, nil, outOps{reveal: func(outFile) {}})
		})
	}, 300, 640)
	frames := func() {
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	artThumbShot(t, tt, "out-view-list")
	if tt.HasText("Preview") || tt.HasText("Handoff notes") {
		t.Fatalf("a card over the list: %s", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("handoff.md"); err != nil {
		t.Fatal(err)
	}
	frames()
	if st.view != md || st.sel != md || st.viewKind != outViewMarkdown {
		t.Fatalf("a click: view %q sel %q kind %d", st.view, st.sel, st.viewKind)
	}
	frames()
	texts := strings.Join(tt.Texts(), " | ")
	if !tt.HasText("reply to users") || strings.Contains(texts, "# Handoff") {
		t.Fatalf("not rendered in the panel: %s", texts)
	}
	artThumbShot(t, tt, "out-view-md")
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	frames()
	if st.view != "" || !tt.HasText("Outputs") {
		t.Fatalf("Back did not return to the list: %s", strings.Join(tt.Texts(), " | "))
	}
	// The arrows: down to the config, Enter shows it as text.
	st.focus = md
	frames()
	tt.Key(0, ui.KeyDown)
	frames()
	if st.sel != cfg {
		t.Fatalf("Down picked %q", st.sel)
	}
	tt.Key(0, ui.KeyEnter)
	for i := 0; i < 100 && !tt.HasText(`{"mcpServers": {"fs": {}}}`); i++ {
		time.Sleep(10 * time.Millisecond) // read in the background
		frames()
	}
	if st.view != cfg || st.viewKind != outViewText || !tt.HasText(`{"mcpServers": {"fs": {}}}`) {
		t.Fatalf("Enter on the config: view %q kind %d: %s", st.view, st.viewKind, strings.Join(tt.Texts(), " | "))
	}
	st.view = ""
	frames()
	if err := tt.RightClick("handoff.md"); err != nil {
		t.Fatal(err)
	}
	frames()
	if m := strings.Join(tt.Menu(), " | "); !strings.Contains(m, "Preview") || !strings.Contains(m, "Open in editor") {
		t.Fatalf("row menu: %s", m)
	}
}

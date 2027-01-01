package app

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The MCP Resources viewer keeps a long list inside its left column: the
// rows start under the title, left-aligned, and a scrolled list never
// draws over the header (Discord: Lifesign).
func TestMCPResourceViewerListLayout(t *testing.T) {
	fxWithLang(t, "en")
	a := New()
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab = "mcp", "mcp"
	tt := ui.NewTester(a.SettingsView, 980, 740)
	frames := func() {
		for i := 0; i < 40; i++ {
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	st := pageState[mcState](&a.sw, "mcp")
	st.asked, st.loaded, st.resLoaded = true, true, true
	for i := 0; i < 30; i++ {
		st.resources = append(st.resources, api.MCResource{ID: fmt.Sprint("r", i), ServerName: "docs",
			Name: fmt.Sprint("res-", i), MimeType: "text/markdown"})
	}
	st.res.open = true
	frames()
	shotTo := func(name string) {
		dir := os.Getenv("ALMA_MCRES_SHOTS")
		if dir == "" {
			return
		}
		var buf bytes.Buffer
		_ = png.Encode(&buf, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644)
	}
	shotTo("before-scroll")
	heads := tt.FindAll("Resources")
	if len(heads) == 0 {
		t.Fatalf("no viewer title: %q", tt.Texts())
	}
	head := heads[len(heads)-1]
	group, ok := tt.Find("docs")
	if !ok {
		t.Fatalf("no server group label: %q", tt.Texts())
	}
	first, _ := tt.Find("res-0")
	if group.Y < head.Y+head.H || first.Y < head.Y+head.H {
		t.Fatalf("list starts at y %.1f/%.1f, above the header's end %.1f", group.Y, first.Y, head.Y+head.H)
	}
	pill := tt.FindAll("text/markdown")
	if len(pill) == 0 || pill[0].X-head.X > 20 {
		t.Fatalf("rows start right of the header (%v vs x %.1f): centered, not left-aligned", pill, head.X)
	}
	tt.Wheel(first.X+20, first.Y+40, 0, 600)
	frames()
	shotTo("after-scroll")
}

// TestBrOaMCPNoOAuth: a connected server without an OAuth token shows no
// OAuth badge (Magpie's MCP hub needs none); one that is not connected still
// offers Authorize, and an authorized one still shows Authorized.
func TestBrOaMCPNoOAuth(t *testing.T) {
	for _, c := range []struct {
		status              string
		authed, authorizing bool
		want                bool
	}{
		{"connected", false, false, true},
		{"connected", true, false, false},
		{"connected", false, true, false},
		{"error", false, false, false},
		{"disconnected", false, false, false},
		{"", false, false, false},
	} {
		s := api.MCServer{Status: c.status}
		if got := brOaMCPNoOAuth(s, c.authed, c.authorizing); got != c.want {
			t.Errorf("status %q authed %v authorizing %v: %v, want %v", c.status, c.authed, c.authorizing, got, c.want)
		}
	}
}

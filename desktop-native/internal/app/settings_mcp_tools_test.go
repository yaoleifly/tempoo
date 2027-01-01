package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// An installed server's row says how many tools it has, and a click on
// that lists them, name and description (Discord: xinmm).
func TestMCPServerCardTools(t *testing.T) {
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
	st.servers = []api.MCServer{
		{ID: "1", Name: "fetch", Status: "connected", Config: api.MCConfig{Command: "uvx", Args: []string{"mcp-server-fetch"}}},
		{ID: "2", Name: "idle", Status: "disconnected", Config: api.MCConfig{Command: "npx"}},
	}
	st.tools = []api.CmpMCPTool{
		{ID: "fetch__fetch", ServerName: "fetch", Name: "fetch", Description: "Fetches a URL from the internet"},
		{ID: "fetch__fetch_raw", ServerName: "fetch", Name: "fetch_raw"},
	}
	frames()
	if n := len(tt.FindAll("2 tools")); n != 1 {
		t.Fatalf("%d tool counts, want one (only the connected server): %q", n, tt.Texts())
	}
	if _, ok := tt.Find("Fetches a URL from the internet"); ok {
		t.Fatal("the tools show before the count is clicked")
	}
	if err := tt.Click("2 tools"); err != nil {
		t.Fatal(err)
	}
	frames()
	if dir := os.Getenv("ALMA_MCTOOLS_SHOTS"); dir != "" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "tools-open.png"), buf.Bytes(), 0o644)
	}
	desc, ok := tt.Find("Fetches a URL from the internet")
	if !ok {
		t.Fatalf("no tool description after the click: %q", tt.Texts())
	}
	raw, ok := tt.Find("fetch_raw")
	if !ok || raw.Y < desc.Y {
		t.Fatalf("fetch_raw missing or above the first tool: %v %v", raw, desc)
	}
	if err := tt.Click("2 tools"); err != nil {
		t.Fatal(err)
	}
	frames()
	if _, ok := tt.Find("fetch_raw"); ok {
		t.Fatal("a second click leaves the list open")
	}
}

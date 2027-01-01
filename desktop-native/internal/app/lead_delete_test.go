package app

import (
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A thread's menu deletes it with its chat once asked, on a server that
// can (X: @T_t__biu).
func TestLeadPanelDeleteThread(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	fxWithLang(t, "en")
	a := New()
	defer a.Close()
	sent := make(chan map[string]string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/lead/delete" {
			b := map[string]string{}
			_ = json.NewDecoder(r.Body).Decode(&b)
			sent <- b
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	a.client = api.NewClient(srv.URL)
	r := &leadRef{ref: "alma:lead", links: &api.LeadLinks{
		Ref:  "alma:lead",
		Lead: &api.LeadInfo{Ref: "alma:lead", Title: "Lead", Active: true},
		Children: []api.LeadChild{
			{Ref: "herdr:p1", N: 1, Agent: "claude", Kind: "herdr", Title: "First try", State: "done", Deletable: true},
			{Ref: "alma:t2", N: 2, Agent: "alma", Kind: "alma", Title: "Second try", State: "done", Deletable: true},
			{Ref: "herdr:p3", N: 3, Agent: "pi", Kind: "herdr", Title: "Older server", State: "done"},
		},
	}}
	p := canvasPalette(theme.Dark())
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(p.Background).Children(func() {
			ui.Column(c).Width(leadPanelW).FillHeight().Children(func() { a.leadPanelBody(c, p, r) })
		})
	}, 760, 560)
	tt.SetScale(2)
	tt.SetDark(true)
	tt.SetFocused(true)
	settle := func() { tt.Advance(400 * time.Millisecond); tt.Frame() }
	menu := func(title string) {
		t.Helper()
		if err := tt.RightClick(title); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	shot := func(name string) {
		if d := os.Getenv("ALMA_SHOTS"); d != "" {
			f, err := os.Create(filepath.Join(d, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			_ = png.Encode(f, tt.Image())
		}
	}
	settle()

	menu("Older server")
	if tt.HasText("Delete…") {
		t.Fatal("Delete on a server without it")
	}
	if err := tt.Click("Open"); err != nil {
		t.Fatal(err)
	}
	settle()
	r.menu, r.det.ref = "", ""
	settle()

	menu("First try")
	shot("lead-menu")
	if err := tt.Click("Delete…"); err != nil {
		t.Fatal(err)
	}
	settle()
	shot("lead-delete")
	if !tt.HasText("Delete First try?") || !tt.HasText("The agent quits") || len(sent) != 0 {
		t.Fatalf("no question before deleting: %v", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	settle()
	if tt.HasText("Delete First try?") || !tt.HasText("First try") || len(sent) != 0 {
		t.Fatal("Cancel changed something")
	}

	menu("Second try")
	if err := tt.Click("Delete…"); err != nil {
		t.Fatal(err)
	}
	settle()
	if !tt.HasText("Recently Deleted") {
		t.Fatalf("an Alma chat's question: %v", tt.Texts())
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-sent:
		if b["lead"] != "alma:lead" || b["child"] != "alma:t2" {
			t.Fatalf("sent %v", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing sent")
	}
	settle()
	if tt.HasText("Second try") || !tt.HasText("First try") {
		t.Fatalf("list after deleting: %v", tt.Texts())
	}
}

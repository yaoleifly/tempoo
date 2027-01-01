//go:build e2e

package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2ESettingsKeepDialog: closing Settings half way through a dialog —
// off to the browser for a key — and opening it again comes back on the
// same page with the dialog up and what was typed in it; after Cancel it
// comes back clean (X: @gpt666666).
func TestE2ESettingsKeepDialog(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 900)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings", 20*time.Second, tt, func() bool { return a.settingsTree != nil })
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for i := time.Duration(0); i < d || time.Now().Before(end); i += 32 * time.Millisecond {
			for more := true; more; {
				select {
				case fn := <-p.ch:
					fn()
				default:
					more = false
				}
			}
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	clickText := func(s string) {
		t.Helper()
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q on screen", s)
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		settle(200 * time.Millisecond)
	}
	// reopen closes the window (as ⌘W or its close button do) and opens
	// it again as ⌘, does: on no tab of its own.
	reopen := func() {
		a.closeSettings()
		if a.settingsOpen || a.sw.pages != nil {
			t.Fatal("Settings still open after closeSettings")
		}
		settle(300 * time.Millisecond)
		a.showSettings("", "")
		settle(1200 * time.Millisecond)
	}
	// typeInto clicks the input under a field's label (placeholders are
	// not labels here) and types text.
	typeInto := func(label, text string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no field %q on screen: %q", label, tt.Texts())
		}
		tt.ClickAt(r.X+60, r.Y+r.H+provFieldGap+swControlH/2)
		settle(150 * time.Millisecond)
		tt.Type(text)
		settle(150 * time.Millisecond)
	}
	prov := func() *provState { return pageState[provState](&a.sw, "providers") }

	a.showSettings("providers", "")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !prov().loaded; {
		settle(100 * time.Millisecond)
	}
	settle(600 * time.Millisecond)
	clickText("Anthropic") // a provider other than the first one shown
	if prov().active != "anthropic" {
		t.Fatalf("active = %q, want anthropic", prov().active)
	}

	// Add Custom Provider, half filled in.
	provAddFrom(t, tt, provT("settings.providersUi.addCustomProvider"))
	settle(600 * time.Millisecond)
	typeInto(provT("settings.providersUi.providerName"), "Half Filled")
	typeInto(provT("settings.providersUi.baseUrl"), "https://half.example/v1")
	prov().custom.apiKey = "sk-half" // its label is rich text; the field is a password one
	settle(300 * time.Millisecond)
	if c := prov().custom; c.name != "Half Filled" || c.baseURL != "https://half.example/v1" {
		t.Fatalf("typed: name=%q base=%q", c.name, c.baseURL)
	}
	shot(t, tt, "keep-1-filled")

	reopen()
	st := prov()
	if a.sw.tab != "providers" {
		t.Fatalf("reopened on %q, want providers", a.sw.tab)
	}
	if !st.custom.open || st.custom.name != "Half Filled" || st.custom.baseURL != "https://half.example/v1" || st.custom.apiKey != "sk-half" {
		t.Fatalf("dialog after reopen: open=%v name=%q base=%q key=%q", st.custom.open, st.custom.name, st.custom.baseURL, st.custom.apiKey)
	}
	if st.active != "anthropic" {
		t.Fatalf("active after reopen = %q, want anthropic", st.active)
	}
	if _, ok := tt.Find(provT("settings.providersUi.providerName")); !ok {
		t.Fatal("the dialog is not on screen after reopen")
	}
	shot(t, tt, "keep-2-reopened")

	// Cancel: the next window opens clean, on the same provider.
	if err := tt.Click(provT("settings.providersUi.cancel")); err != nil {
		t.Fatal(err)
	}
	settle(600 * time.Millisecond)
	reopen()
	st = prov()
	if st.custom.open || st.custom.name != "" || st.custom.apiKey != "" {
		t.Fatalf("after Cancel: open=%v name=%q key=%q", st.custom.open, st.custom.name, st.custom.apiKey)
	}
	if st.active != "anthropic" || a.sw.tab != "providers" {
		t.Fatalf("after Cancel: tab=%q active=%q", a.sw.tab, st.active)
	}
	if _, ok := tt.Find(provT("settings.providersUi.providerName")); ok {
		t.Fatal("the dialog is on screen after Cancel")
	}
	shot(t, tt, "keep-3-after-cancel")
	// Opened again, the dialog starts empty.
	provAddFrom(t, tt, provT("settings.providersUi.addCustomProvider"))
	settle(600 * time.Millisecond)
	if st := prov(); !st.custom.open || st.custom.name != "" || st.custom.baseURL != "" {
		t.Fatalf("dialog opened after Cancel: %+v", st.custom)
	}
	prov().custom.open = false
	settle(600 * time.Millisecond)

	// MCP: Add Server, half filled in.
	a.showSettings("mcp", "")
	settle(1200 * time.Millisecond)
	if err := tt.Click(g4T("settings.mcp.addServer", "Add server")); err != nil {
		t.Fatal(err)
	}
	settle(600 * time.Millisecond)
	pageState[mcState](&a.sw, "mcp").form.name = "half-mcp"
	settle(300 * time.Millisecond)
	reopen()
	mc := pageState[mcState](&a.sw, "mcp")
	if a.sw.tab != "mcp" || !mc.add.open || mc.form.name != "half-mcp" {
		t.Fatalf("MCP after reopen: tab=%q open=%v name=%q", a.sw.tab, mc.add.open, mc.form.name)
	}
	shot(t, tt, "keep-4-mcp-reopened")
	tt.Key(0, ui.KeyEscape) // Esc cancels the dialog, not the window
	settle(600 * time.Millisecond)
	if mc.add.open || !a.settingsOpen {
		t.Fatalf("after Esc: dialog=%v settings=%v", mc.add.open, a.settingsOpen)
	}
	reopen()
	if mc := pageState[mcState](&a.sw, "mcp"); mc.add.open || mc.form.name != "" {
		t.Fatal("the MCP draft came back after Esc")
	}
}

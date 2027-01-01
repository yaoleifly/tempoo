package app

import "testing"

// TestSwKeep: what a closed Settings window leaves to the next one, and
// that the next one takes it back on the section's first use.
func TestSwKeep(t *testing.T) {
	a := New()
	defer a.Close()

	// A half-filled dialog keeps the whole page; the delete alert goes.
	st := pageState[provState](&a.sw, "providers")
	st.active = "anthropic"
	st.custom = provCustomDlg{open: true, name: "Half", baseURL: "https://x/v1", apiKey: "sk"}
	st.confirmOpen = true
	a.closeSettings()
	if got := pageState[provState](&a.sw, "providers"); got != st || !got.custom.open || got.custom.apiKey != "sk" || got.confirmOpen {
		t.Fatalf("kept = %+v", got.custom)
	}
	if len(a.sw.revived) != 1 || a.sw.kept["providers"] != nil {
		t.Fatalf("revived=%v kept=%v", a.sw.revived, a.sw.kept)
	}

	// Closed (Cancel): only the provider that was open is kept.
	st.custom.open = false
	a.closeSettings()
	got := pageState[provState](&a.sw, "providers")
	if got == st || got.active != "anthropic" || got.custom.name != "" {
		t.Fatalf("after Cancel: same=%v active=%q name=%q", got == st, got.active, got.custom.name)
	}

	// A section not drawn in a window keeps what it left for a later one.
	sec := pageState[secSState](&a.sw, "secrets")
	sec.dlgOpen, sec.name, sec.value = true, "TOKEN", "v"
	a.closeSettings()
	a.closeSettings()
	if got := pageState[secSState](&a.sw, "secrets"); got != sec || got.value != "v" {
		t.Fatal("the secrets dialog was lost over two windows")
	}

	// MCP with no dialog open keeps nothing.
	pageState[mcState](&a.sw, "mcp").search = "git"
	a.closeSettings()
	if _, ok := a.sw.kept["mcp"]; ok {
		t.Fatal("MCP kept with no dialog open")
	}

	// Channels keeps only the email form.
	ch := pageState[chState](&a.sw, "channels")
	ch.tab, ch.em.showAdd, ch.em.form.email = "email", true, "me@example.com"
	ch.em.asked = true
	a.closeSettings()
	gc := pageState[chState](&a.sw, "channels")
	if gc == ch || gc.tab != "email" || !gc.em.showAdd || gc.em.form.email != "me@example.com" || gc.em.asked {
		t.Fatalf("channels kept = tab %q %+v", gc.tab, gc.em.form)
	}
}

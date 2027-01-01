//go:build e2e

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestE2EDrWorkspacePopovers shoots the Settings > Projects dialogs
// (remote folder picker, pinned references, rename) in light and dark,
// as dr/ref-ws.mjs shoots the Electron ones (<scheme>-ws-<name>).
func TestE2EDrWorkspacePopovers(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	body := fmt.Sprintf(`{"id":"fake","name":"Fake","type":"custom","apiKey":"x","baseURL":%q,"enabled":true,"models":["fake-1"],"apiFormat":"openai-chat"}`, llm)
	if resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader([]byte(body))); err == nil {
		resp.Body.Close()
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings + models", 20*time.Second, tt, func() bool {
		return a.settingsTree != nil && len(a.models) > 0 && a.sw.providersAsked
	})
	// Real time for the network, and at least d of frame time.
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for el := time.Duration(0); time.Now().Before(end) || el < d; el += 8 * time.Millisecond {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	click := func(label string) {
		if err := tt.Click(label); err != nil {
			t.Logf("click %q: %v", label, err)
		}
		settle(400 * time.Millisecond)
	}
	a.sw.tab = "workspace"
	settle(1000 * time.Millisecond)
	for _, scheme := range []string{"light", "dark"} {
		a.sw.tab = "workspace" // the last Escape can leave the tab
		tt.SetDark(scheme == "dark")
		tt.Move(1, 1)
		settle(500 * time.Millisecond)
		click(i18n.T("workspace.remote.selectRemoteFolder", "Remote folder…"))
		settle(600 * time.Millisecond)
		shot(t, tt, scheme+"-ws-remote")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		click(i18n.T("workspace.pins.buttonTitle", "Pinned references"))
		settle(1500 * time.Millisecond)
		shot(t, tt, scheme+"-ws-pins")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		click(i18n.T("common.edit", "Edit"))
		settle(400 * time.Millisecond)
		shot(t, tt, scheme+"-ws-rename")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
	}
}

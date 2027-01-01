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
)

// TestE2ETeamStates shoots the expanded and opened states of the Chrome
// Relay, Mobile Relay and Team tabs that the at-rest shots do not cover,
// in the same steps as the Electron capture (cr-manual, mr-custom,
// team-host, team-invite, team-details).
func TestE2ETeamStates(t *testing.T) {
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
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for time.Now().Before(end) {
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
	click := func(s string) {
		if err := tt.Click(s); err != nil {
			t.Errorf("click %q: %v", s, err)
		}
		settle(800 * time.Millisecond)
	}
	settle(1000 * time.Millisecond)

	a.sw.tab = "chromeRelay"
	settle(1200 * time.Millisecond)
	click("Advanced")
	shot(t, tt, "cr-advanced")

	a.sw.tab = "mobileRelay"
	settle(1200 * time.Millisecond)
	click("Self-hosted relay")
	shot(t, tt, "mr-custom")

	resp, err := http.Post(base+"/api/team/host/enable", "application/json",
		bytes.NewReader([]byte(`{"port":23655,"name":"Ada Lovelace","email":""}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	a.sw.tab = "team"
	settle(2700 * time.Millisecond)
	shot(t, tt, "team-host")
	click("Create")
	settle(700 * time.Millisecond)
	shot(t, tt, "team-invite")
	click("Code and addresses")
	shot(t, tt, "team-details")
}

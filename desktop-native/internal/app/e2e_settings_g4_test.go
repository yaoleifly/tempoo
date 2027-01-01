//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestE2ESettingsG4 shoots the Computer Use, Appshots, MCP, Skills,
// Plugins and Hooks sections at rest (s-NN) and with their dialogs open
// (g4-*), against the sandbox server.
func TestE2ESettingsG4(t *testing.T) {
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
		// Both wall time (for the server) and virtual time (for motion)
		// must pass: a slow frame advances the clock only 8ms.
		end := time.Now().Add(d)
		for virt := time.Duration(0); time.Now().Before(end) || virt < d; virt += 8 * time.Millisecond {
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
	settle(1000 * time.Millisecond)
	only := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("ALMA_E2E_TABS"), ",") {
		if id != "" {
			only[id] = true
		}
	}
	// The references were taken with unsaved changes.
	a.sw.set("g4E2EDirty", true)
	for i, tab := range settingsTabs {
		if len(only) > 0 && !only[tab.id] {
			continue
		}
		a.sw.tab = tab.id
		settle(1500 * time.Millisecond)
		if fn := g4E2ESeed[tab.id]; fn != nil {
			fn(a)
			settle(300 * time.Millisecond)
		}
		shot(t, tt, fmt.Sprintf("s-%02d", i))
		if fn := g4E2EDialogs[tab.id]; fn != nil {
			// The dialog references were taken with everything saved.
			delete(a.sw.local, "g4E2EDirty")
			fn(t, a, tt, settle)
			a.sw.set("g4E2EDirty", true)
		}
	}
}

// g4E2EDialogs opens each section's dialogs and popovers and shoots them.
var g4E2EDialogs = map[string]func(t *testing.T, a *App, tt *ui.Tester, settle func(time.Duration)){}

// g4E2ESeed puts in what the reference machine's server reported where
// the sandbox on mac1 differs: there, the packaged Computer Use helper was
// installed and granted; on mac1 it is not.
var g4E2ESeed = map[string]func(a *App){
	"computer-use": func(a *App) {
		st := pageState[cuState](&a.sw, "computer-use")
		path := "/Applications/Alma.app/Contents/Resources/Alma Computer Use.app/Contents/MacOS/AlmaComputerUse"
		st.helper = &api.CUStatus{Available: true, HelperPath: &path, Platform: "darwin"}
		st.perms = &api.CUPermissions{Accessibility: true, ScreenRecording: true}
		st.ping = &api.CUPing{Pong: true, Version: "0.1.0", UptimeS: 12}
	},
}

func init() {
	g4E2EDialogs["hooks"] = func(t *testing.T, a *App, tt *ui.Tester, settle func(time.Duration)) {
		var cfg api.HKConfig
		raw := `{"hooks":{"tool.willExecute":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo hi","timeout":5000,"enabled":true},{"type":"command","command":"/usr/local/bin/check-tool.sh","timeout":10000,"enabled":false}]},{"matcher":".*","hooks":[]}],"app.ready":[{"hooks":[{"type":"command","command":"say ready"}]}]}}`
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := a.client.HKPut(a.ctx, cfg); err != nil {
			t.Fatal(err)
		}
		st := pageState[hkState](&a.sw, "hooks")
		a.hkLoad(st)
		settle(800 * time.Millisecond)
		shot(t, tt, "g4-hk-collapsed")
		if err := tt.Click("tool.willExecute"); err != nil {
			t.Error(err)
		}
		settle(600 * time.Millisecond)
		shot(t, tt, "g4-hk-expanded")
		if err := tt.Click("Choose…"); err != nil {
			t.Error(err)
		}
		settle(600 * time.Millisecond)
		shot(t, tt, "g4-hk-select")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		if err := tt.Click("Delete rule"); err != nil {
			t.Error(err)
		}
		settle(700 * time.Millisecond)
		shot(t, tt, "g4-hk-delrule")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		m := "Bash|Read"
		st.edit.Rules["tool.willExecute"][0].Matcher = &m
		st.dirty = true
		settle(500 * time.Millisecond)
		shot(t, tt, "g4-hk-dirty")
		// Leave the sandbox as the at-rest shot expects.
		_, _ = a.client.HKPut(a.ctx, api.HKConfig{Rules: map[string][]api.HKRule{}})
	}
}

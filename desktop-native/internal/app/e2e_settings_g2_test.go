//go:build e2e

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestE2EG2Settings shoots the agents, channels, workspace and chat tabs
// in the states g2/refs.mjs shoots the Electron ones: tall pages, open
// dialogs, hovered and focused controls. G2_SHOTS=chat-tall,ws-tall
// limits it to those shots.
func TestE2EG2Settings(t *testing.T) {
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
	// settle runs for d of real time (network) and at least d of frame
	// time: slow frames must not leave a 200ms dialog mid-fade.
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
	settle(1000 * time.Millisecond)
	only := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("G2_SHOTS"), ",") {
		if id != "" {
			only[id] = true
		}
	}
	want := func(name string) bool { return len(only) == 0 || only[name] }
	tall := func(name string, h int) {
		tt.SetSize(980, h)
		settle(500 * time.Millisecond)
		shot(t, tt, name)
		tt.SetSize(980, 740)
		settle(300 * time.Millisecond)
	}
	click := func(label string) {
		if err := tt.Click(label); err != nil {
			t.Logf("click %q: %v", label, err)
		}
		settle(400 * time.Millisecond)
	}
	tab := func(id string) {
		a.sw.tab = id
		settle(800 * time.Millisecond)
	}

	tab("chat")
	if want("chat-tall") {
		tall("chat-tall", 3400)
	}
	if want("chat-tall-on") {
		a.sw.set("chat.soundEffects.enabled", true)
		a.sw.set("chat.selectionActions", []any{map[string]any{"label": "", "prompt": ""}})
		settle(300 * time.Millisecond)
		tall("chat-tall-on", 3400)
	}
	// The reference takes chat-focus with chat-tall-on's edits still unsaved.
	if want("chat-focus") {
		a.sw.set("chat.soundEffects.enabled", true)
		a.sw.set("chat.selectionActions", []any{map[string]any{"label": "", "prompt": ""}})
		settle(300 * time.Millisecond)
		if r, ok := tt.Find("Max tokens"); ok {
			tt.ClickAt(r.X+20, r.Y+r.H+9.75+14)
		}
		settle(400 * time.Millisecond)
		shot(t, tt, "chat-focus")
		tt.Key(0, ui.KeyEscape)
		settle(200 * time.Millisecond)
	}
	a.sw.local, _ = deepCopy(a.sw.saved).(map[string]any)
	settle(300 * time.Millisecond)
	_ = click
	tab("workspace")
	if want("ws-tall") {
		tall("ws-tall", 1400)
	}
	if want("ws-remote") {
		click(i18n.T("workspace.remote.selectRemoteFolder", "Remote folder…"))
		settle(400 * time.Millisecond)
		shot(t, tt, "ws-remote")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
	}
	if want("ws-pins") {
		click(i18n.T("workspace.pins.buttonTitle", "Pinned references"))
		settle(1500 * time.Millisecond)
		shot(t, tt, "ws-pins")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
	}
	if want("ws-rename") {
		click(i18n.T("common.edit", "Edit"))
		shot(t, tt, "ws-rename")
		tt.Key(0, ui.KeyEscape)
		settle(300 * time.Millisecond)
	}
	g2E2EMore(t, tt, a, want, tab, tall, click, settle)
}

// g2E2EMore is filled in by the other tabs' shots.
var g2E2EMore = func(t *testing.T, tt *ui.Tester, a *App, want func(string) bool, tab func(string), tall func(string, int), click func(string), settle func(time.Duration)) {
}

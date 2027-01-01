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

// TestE2ESettingsProviders shoots the Providers tab's sub-views, as
// prov-ref.mjs shoots the Electron ones: the Fake provider's card, the
// models section's options dialog, and both add-provider dialogs.
func TestE2ESettingsProviders(t *testing.T) {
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
	// settle advances the tester's clock by d (and at least d of wall
	// time for the server), so animations finish however slow frames are.
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for i := time.Duration(0); i < d || time.Now().Before(end); i += 8 * time.Millisecond {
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
	a.sw.tab = "providers"
	settle(1200 * time.Millisecond)
	// The list loads over the network: wait for the row, not a fixed time.
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); settle(100 * time.Millisecond) {
		if _, ok := tt.Find("Fake"); ok {
			break
		}
	}
	st := pageState[provState](&a.sw, "providers")

	// The Fake custom provider's card (its models load from the fake LLM).
	if r, ok := tt.Find("Fake"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	} else {
		t.Fatal("no Fake row")
	}
	settle(2500 * time.Millisecond)
	shot(t, tt, "prov-fake")

	// Per-model API keys (alma-releases#894): a stored route comes back
	// with its key blank, and the fold shows it as saved.
	put, _ := http.NewRequest(http.MethodPut, base+"/api/providers/fake", bytes.NewReader([]byte(`{"keyRoutes":[{"id":"r1","apiKey":"sk-route-secret","models":["fake-1"],"modelPatterns":["gpt-*"]}]}`)))
	put.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(put); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	if resp, err := http.Get(base + "/api/providers"); err == nil {
		var buf bytes.Buffer
		buf.ReadFrom(resp.Body)
		resp.Body.Close()
		if bytes.Contains(buf.Bytes(), []byte("sk-route-secret")) || !bytes.Contains(buf.Bytes(), []byte(`"hasKey":true`)) {
			t.Fatalf("GET /api/providers shows a route key or no hasKey: %s", buf.String())
		}
	}
	a.provLoad(st)
	tt.SetSize(980, 1500) // the fold sits below the first screen
	settle(1500 * time.Millisecond)
	if err := tt.Click(i18n.T("settings.advanced.title", "Advanced")); err != nil { // the fold holds the rarely used rows
		t.Fatal(err)
	}
	settle(600 * time.Millisecond)
	if err := tt.Click(provT("settings.providersUi.keyRoutes")); err != nil {
		t.Fatal(err)
	}
	settle(800 * time.Millisecond)
	if err := tt.Click(provT("settings.providersUi.addKeyRoute")); err != nil {
		t.Fatal(err)
	}
	settle(800 * time.Millisecond)
	if rows := provKeyRoutes.rows["fake"]; len(rows) != 2 || !rows[0].hasKey || rows[0].models != "fake-1, gpt-*" {
		t.Fatalf("key rows = %d %+v", len(rows), rows)
	}
	shot(t, tt, "prov-keyroutes")
	tt.SetSize(980, 740)
	settle(600 * time.Millisecond)

	// Add Custom Provider dialog.
	provAddFrom(t, tt, provT("settings.providersUi.addCustomProvider"))
	settle(800 * time.Millisecond)
	shot(t, tt, "prov-custom-dlg")
	st.custom.open = false
	settle(600 * time.Millisecond)

	// Add Custom ACP Provider dialog.
	provAddFrom(t, tt, provT("settings.providersUi.addCustomAcpProvider"))
	settle(800 * time.Millisecond)
	shot(t, tt, "prov-acp-dlg")
	st.acpDlg.open = false
	settle(600 * time.Millisecond)

	// A built-in provider's card: Anthropic, not yet enabled.
	if r, ok := tt.Find("Anthropic"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	settle(800 * time.Millisecond)
	shot(t, tt, "prov-anthropic")

	// Magpie's card links to where Magpie is downloaded.
	if r, ok := tt.Find("Magpie"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	settle(800 * time.Millisecond)
	if _, ok := tt.Find(provT("settings.providersUi.getMagpie")); !ok {
		t.Fatal("no Get Magpie link on Magpie's card")
	}
	shot(t, tt, "prov-magpie")
}

// provAddFrom picks one of the list's "+" menu.
func provAddFrom(t *testing.T, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click(provT("settings.providersUi.addProvider")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatal(err)
	}
}

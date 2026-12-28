package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// noModelApp is an app whose model/provider state is already known, so the
// guidance renders without a server round trip.
func noModelApp(models []api.Model, provNone bool) *App {
	a, _ := liveApp()
	a.client = api.NewClient("http://127.0.0.1:1")
	a.models = models
	a.modelsLoaded = true
	a.cv.provChecked = true
	a.cv.provModels = len(models)
	a.cv.provKnown = true
	a.cv.provNone = provNone
	a.cv.provDirty = false
	a.cv.qs.probed = true
	a.settingsTree = map[string]any{}
	return a
}

// No providers: the home screen keeps the one-step setup card, and says it
// only there.
func TestNoModelGuidanceNoProviders(t *testing.T) {
	a := noModelApp(nil, true)
	a.current = ""
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("Connect a model to start chatting") {
		t.Fatalf("no setup card: %v", tt.Texts())
	}
	if !tt.HasText("More providers") {
		t.Fatalf("setup card actions missing: %v", tt.Texts())
	}
	if tt.HasText("Open Settings") {
		t.Fatalf("home says it twice: %v", tt.Texts())
	}
}

// A provider exists but no model is enabled: the same guidance points at
// Settings instead of showing nothing.
func TestNoModelGuidanceProvidersNoModels(t *testing.T) {
	a := noModelApp(nil, false)
	a.current = ""
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("No models are enabled") {
		t.Fatalf("no enable-models guidance: %v", tt.Texts())
	}
	if !tt.HasText("Enable at least one model in Settings to start chatting.") {
		t.Fatalf("enable-models body missing: %v", tt.Texts())
	}
	if !tt.HasText("Enable models in Settings") {
		t.Fatalf("enable-models action missing: %v", tt.Texts())
	}
}

// A usable model: no guidance and no disabled-composer hint.
func TestNoModelGuidanceUsableModel(t *testing.T) {
	a := noModelApp([]api.Model{{ProviderID: "p", ID: "m", Name: "M"}}, false)
	a.current = ""
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	for _, s := range []string{
		"Connect a model to start chatting",
		"No models are enabled",
		"Enable at least one model in Settings to start chatting.",
		"Enable models in Settings",
		"Open Settings",
	} {
		if tt.HasText(s) {
			t.Fatalf("guidance %q shown with a usable model: %v", s, tt.Texts())
		}
	}
}

// A thread (including a project thread) says it in the line above its
// composer when no model is usable.
func TestNoModelGuidanceThreadView(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provNone bool
		want     string
	}{
		{"no providers", true, "Open Settings"},
		{"providers but no models", false, "No models are enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := noModelApp(nil, tc.provNone)
			// liveApp leaves current on t1: an existing thread view.
			tt := ui.NewTester(a.View, 1280, 820)
			tt.Frame()
			if !tt.HasText(tc.want) {
				t.Fatalf("thread view guidance missing %q: %v", tc.want, tt.Texts())
			}
		})
	}
}

// The disabled composer's action opens Settings on the providers tab.
func TestDisabledComposerHintOpensSettings(t *testing.T) {
	a := noModelApp(nil, true)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("Open Settings") {
		t.Fatalf("disabled composer hint missing: %v", tt.Texts())
	}
	if err := tt.Click("Open Settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsTab != "providers" {
		t.Fatalf("hint action did not open Settings > Providers: open=%v tab=%q", a.settingsOpen, a.settingsTab)
	}
}

// The provider list is fetched when the model list is empty: one provider
// with no enabled models shows the enable-models guidance, not the
// one-step setup card.
func TestNoModelGuidanceFetchesProviders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/providers":
			_ = json.NewEncoder(w).Encode([]api.Provider{{ID: "p", Name: "P", Type: "openai", Enabled: true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, _ := liveApp()
	a.current = ""
	ch := make(chan func(), 64)
	a.post = func(fn func()) { ch <- fn }
	a.client = api.NewClient(srv.URL)
	a.modelsLoaded = true
	a.cv.qs.probed = true
	a.settingsTree = map[string]any{}

	tt := ui.NewTester(a.View, 1280, 820)
	deadline := time.Now().Add(5 * time.Second)
	for !a.cv.provKnown {
		if time.Now().After(deadline) {
			t.Fatal("provider list was never fetched")
		}
		select {
		case fn := <-ch:
			fn()
		default:
			time.Sleep(5 * time.Millisecond)
		}
		tt.Frame()
	}
	tt.Frame()
	if a.cv.provNone {
		t.Fatal("one provider was reported as no providers")
	}
	if !tt.HasText("No models are enabled") {
		t.Fatalf("enable-models guidance missing after provider fetch: %v", tt.Texts())
	}
}

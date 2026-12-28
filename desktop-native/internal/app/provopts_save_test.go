package app

import (
	"reflect"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// provOptsApp is an app whose provider "c" stores model "m" with the
// gateway's limits (both 262144) and the overrides over. auto is what the
// fetched list detected; nil leaves the list seeded from the stored record,
// which has capabilities but no autoDetectedCapabilities.
func provOptsApp(t *testing.T, over, auto map[string]any) (*App, *provState) {
	t.Helper()
	a := New()
	st := a.provState()
	m := map[string]any{"id": "m", "name": "m", "capabilities": map[string]any{
		"functionCalling": true, "contextWindow": float64(262144), "maxOutputTokens": float64(262144),
		"pricing": map[string]any{"input": float64(1), "output": float64(2)}}}
	if over != nil {
		m["capabilityOverrides"] = over
	}
	st.mergeList([]api.ProvConfig{{ID: "c", Type: "custom", Models: []string{"m"}, AvailableModels: []map[string]any{m}}})
	if auto != nil {
		st.avail["c"][0]["autoDetectedCapabilities"] = auto
	}
	return a, st
}

func provOptsOpen(a *App, st *provState) *provOptsDlg {
	a.provOpenOptions(st, "c", st.provCapsFor("c", "m"))
	return &st.opts
}

// provOptsSaved saves the dialog and returns the model's stored overrides.
func provOptsSaved(t *testing.T, a *App, st *provState) map[string]any {
	t.Helper()
	a.provSaveOptions(st)
	if st.opts.err != "" {
		t.Fatal(st.opts.err)
	}
	return provMap(st.byID("c").AvailableModels[0]["capabilityOverrides"])
}

func provOptsWant(t *testing.T, got, want map[string]any) {
	t.Helper()
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("capabilityOverrides %v, want %v", got, want)
	}
}

// Saving another option leaves what the gateway reports automatic: its
// max_output_tokens became an override, and every request then asked for
// the whole context window as output (#198).
func TestProvSaveOptionsKeepsDetectedAutomatic(t *testing.T) {
	a, st := provOptsApp(t, nil, nil)
	provOptsOpen(a, st).json = `{"thinking":{"type":"disabled"}}`
	provOptsWant(t, provOptsSaved(t, a, st), nil)
	if st.byID("c").AvailableModels[0]["providerOptions"] == nil {
		t.Error("the edited provider options were not saved")
	}

	a, st = provOptsApp(t, nil, nil)
	provOptsOpen(a, st).caps["vision"] = true
	provOptsWant(t, provOptsSaved(t, a, st), map[string]any{"vision": true})
}

// Overrides the user didn't touch stay as stored: a smaller limit written
// through the API, one equal to the detected value, and keys the dialog
// doesn't show.
func TestProvSaveOptionsKeepsStoredOverrides(t *testing.T) {
	detected := map[string]any{"contextWindow": float64(262144), "maxOutputTokens": float64(262144)}
	for name, auto := range map[string]map[string]any{"seeded": nil, "fetched": detected} {
		t.Run(name, func(t *testing.T) {
			stored := func() map[string]any {
				return map[string]any{"maxOutputTokens": float64(8192), "contextWindow": float64(262144),
					"serviceTiers": []any{"fast"}, "pricing": map[string]any{"input": float64(3)}}
			}
			a, st := provOptsApp(t, stored(), auto)
			d := provOptsOpen(a, st)
			if d.maxText != "8192" {
				t.Errorf("dialog shows max output %q, want the override 8192", d.maxText)
			}
			d.caps["vision"] = true
			want := stored()
			want["vision"] = true
			provOptsWant(t, provOptsSaved(t, a, st), want)
		})
	}
}

// An override written through the API while the dialog is open survives Save.
func TestProvSaveOptionsKeepsOverrideWrittenMeanwhile(t *testing.T) {
	a, st := provOptsApp(t, nil, nil)
	provOptsOpen(a, st).caps["vision"] = true
	st.byID("c").AvailableModels[0]["capabilityOverrides"] = map[string]any{"maxOutputTokens": float64(8192)}
	provOptsWant(t, provOptsSaved(t, a, st), map[string]any{"vision": true, "maxOutputTokens": float64(8192)})
}

// Clearing Max output tokens removes that override alone, and opening and
// saving again doesn't bring it back.
func TestProvSaveOptionsClearMaxOutput(t *testing.T) {
	for _, max := range []float64{8192, 262144} {
		a, st := provOptsApp(t, map[string]any{"maxOutputTokens": max, "contextWindow": float64(200000), "vision": true}, nil)
		stored := st.byID("c").AvailableModels[0]["capabilities"]
		provOptsOpen(a, st).fa2ProvTokens("maxOutputTokens", "")
		want := map[string]any{"contextWindow": float64(200000), "vision": true}
		provOptsWant(t, provOptsSaved(t, a, st), want)

		// Reopened on a reloaded list: the server kept the detected values.
		st.byID("c").AvailableModels[0]["capabilities"] = stored
		st.mergeList(st.list)
		provOptsOpen(a, st)
		provOptsWant(t, provOptsSaved(t, a, st), want)
	}
}

// What the user does edit is saved, and an edit back to the detected value
// drops the override.
func TestProvSaveOptionsSavesEdits(t *testing.T) {
	a, st := provOptsApp(t, map[string]any{"contextWindow": float64(128000), "pricing": map[string]any{"input": float64(3), "output": float64(4)}},
		map[string]any{"contextWindow": float64(262144), "maxOutputTokens": float64(262144), "pricing": map[string]any{"input": float64(1), "output": float64(2)}})
	d := provOptsOpen(a, st)
	d.fa2ProvTokens("maxOutputTokens", "8192")
	d.fa2ProvTokens("contextWindow", "262144")
	d.fa2ProvPrice("input", "")
	d.fa2ProvPrice("output", "5")
	d.caps["reasoning"] = true
	d.caps["reasoningLevels"] = []string{"low", "max"}
	got := provOptsSaved(t, a, st)
	if l, _ := got["reasoningLevels"].([]string); !slices.Equal(l, []string{"low", "max"}) {
		t.Errorf("reasoningLevels %v", got["reasoningLevels"])
	}
	delete(got, "reasoningLevels")
	provOptsWant(t, got, map[string]any{"maxOutputTokens": float64(8192), "reasoning": true, "pricing": map[string]any{"output": float64(5)}})
}

// Reset to Default drops every override, one equal to the detected value
// included; an edit made after it is saved.
func TestProvSaveOptionsReset(t *testing.T) {
	auto := map[string]any{"contextWindow": float64(262144), "maxOutputTokens": float64(262144)}
	a, st := provOptsApp(t, map[string]any{"maxOutputTokens": float64(262144), "contextWindow": float64(128000)}, auto)
	d := provOptsOpen(a, st)
	tt := ui.NewTester(func(c *ui.Context) { a.provOptsCaps(c, a.palette(c), d) }, 416, 800)
	tt.Frame()
	if err := tt.Click(provT("settings.providersUi.resetToDefault")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	d.caps["vision"] = true
	provOptsWant(t, provOptsSaved(t, a, st), map[string]any{"vision": true})
}

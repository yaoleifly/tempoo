package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Settings → Personal agent → Persona & memory: SOUL.md growing by itself
// has a switch, how often, and what the last look came to (Discord: fan).
func TestD6SoulGrowthRow(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{"main": "Morning plans"},
		growth: `{"enabled":true,"everyDays":3,"targets":[
			{"id":"alma","name":"Alma","lastRunAt":"` + time.Now().UTC().Format(time.RFC3339) + `","outcome":"added","trait":"I hum before I answer hard questions.","traitAt":"2026-12-23"},
			{"id":"b1","name":"Kit","outcome":"failed","error":"nope"}]}`}
	a, frames := d6PersonaApp(t, f)
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab = "personal", "personal"
	tt := ui.NewTester(a.SettingsView, 980, 1600)
	frames(tt, 40)
	for _, s := range []string{"Grows with you", "Every 3 days", "Dec 23: I hum before I answer hard questions."} {
		if !tt.HasText(s) {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
	}
	rfSave(t, tt, "growth-on")

	if err := tt.Click("Every 3 days"); err != nil {
		t.Fatal(err)
	}
	frames(tt, 40)
	rfSave(t, tt, "growth-menu")
	if err := tt.Click("Every week"); err != nil {
		t.Fatal(err)
	}
	frames(tt, 40)
	if m, _ := a.sw.get("memory.soulGrowth").(map[string]any); m["everyDays"] != float64(7) || m["enabled"] != true {
		t.Fatalf("saved %v", m)
	}

	rs := tt.FindAll("Grows with you") // the words, then the switch they name
	if len(rs) < 2 {
		t.Fatalf("no switch: %q", tt.Texts())
	}
	r := rs[len(rs)-1]
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	frames(tt, 40)
	if m, _ := a.sw.get("memory.soulGrowth").(map[string]any); m["everyDays"] != float64(7) || m["enabled"] != false {
		t.Fatalf("switched off: %v", m)
	}
	if tt.HasText("Every week") || tt.HasText("Dec 23: I hum before I answer hard questions.") {
		t.Fatalf("off still shows how often: %q", tt.Texts())
	}
	rfSave(t, tt, "growth-off")
}

// A server without the route shows the files alone.
func TestD6SoulGrowthOlderServer(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{"main": "Morning plans"}}
	a, frames := d6PersonaApp(t, f)
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab = "personal", "personal"
	tt := ui.NewTester(a.SettingsView, 980, 1600)
	frames(tt, 40)
	if !tt.HasText("SOUL.md") || tt.HasText("Grows with you") {
		t.Fatalf("%q", tt.Texts())
	}
}

func TestD6GrowthLine(t *testing.T) {
	fxWithLang(t, "en")
	for _, c := range []struct {
		t    api.SoulGrowthTarget
		want string
	}{
		{api.SoulGrowthTarget{ID: "alma"}, "Now and then, a line about what has changed is added to SOUL.md."},
		{api.SoulGrowthTarget{ID: "b1", Trait: "x", TraitAt: "2026-12-01"}, "Now and then, a line about what has changed is added to SOUL.md."},
		{api.SoulGrowthTarget{ID: "alma", LastRunAt: "2026-12-01T12:00:00Z", Outcome: "nothing"}, "Looked Dec 1, nothing new."},
		// What it last wrote says more than that a later look found nothing.
		{api.SoulGrowthTarget{ID: "alma", LastRunAt: "2026-12-09T12:00:00Z", Outcome: "nothing", Trait: "I nap.", TraitAt: "2026-12-01"}, "Dec 1: I nap."},
		{api.SoulGrowthTarget{ID: "alma", LastRunAt: "2026-12-01T12:00:00Z", Outcome: "failed", Error: "no key"}, "Last look failed Dec 1: no key"},
	} {
		if got := d6GrowthLine(&api.SoulGrowth{Targets: []api.SoulGrowthTarget{c.t}}); got != c.want {
			t.Errorf("%+v: %q, want %q", c.t, got, c.want)
		}
	}
}

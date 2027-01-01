//go:build e2e

package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The whole thinking-levels round trip against a real server: a custom
// provider's model gets its levels in the options dialog, Save, the
// composer offers and takes each saved level, the dialog reopens on them
// and still toggles; Reset to Default brings the standard levels back
// (Discord: 0XF4). The model is enabled but not in the stored
// availableModels (POST /api/providers keeps none; a refetch drops the
// models the provider does not list): Save used to close on nothing saved.
func TestE2EProvLevelsFlow(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Cleanup(cmpPrefsW.wg.Wait)
	llm := fakeLLM(t)
	brOaUpsert(t, base, "lvl", `{"id":"lvl","name":"Mine","type":"custom","apiKey":"x","baseURL":"`+llm+`","enabled":true,"models":["foo-x"],"availableModels":[{"id":"foo-x","name":"foo-x","isManual":true}],"apiFormat":"openai-chat"}`)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 1400)
	a.Connect(base)
	t.Cleanup(a.Close)
	h := &brOaH{t: t, a: a, tt: tt, p: p, base: base}
	h.settle = func(d time.Duration) {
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
	h.until("settings", 20*time.Second, func() bool { return a.settingsTree != nil && a.sw.providersAsked })
	st := h.openProvider("lvl")

	serverLevels := func() (bool, []string) {
		var r struct {
			Data []struct {
				ID, ProviderID string
				Capabilities   struct {
					Reasoning       bool     `json:"reasoning"`
					ReasoningLevels []string `json:"reasoningLevels"`
				} `json:"capabilities"`
			} `json:"data"`
		}
		h.getJSON("/api/models", &r)
		for _, m := range r.Data {
			if m.ProviderID == "lvl" && m.ID == "foo-x" {
				return m.Capabilities.Reasoning, m.Capabilities.ReasoningLevels
			}
		}
		t.Fatalf("no lvl:foo-x in /api/models")
		return false, nil
	}
	open := func() {
		prov := st.byID("lvl")
		var mm provModel
		for _, m := range st.provFiltered(prov) {
			if provMID(m) == "foo-x" {
				mm = m
			}
		}
		if mm == nil {
			t.Fatalf("no foo-x row")
		}
		a.provOpenOptions(st, "lvl", mm)
		h.settle(600 * time.Millisecond)
		if !st.opts.open {
			t.Fatal("options dialog did not open")
		}
	}
	click := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q; texts %v", label, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		h.settle(300 * time.Millisecond)
	}
	save := func() {
		click("Save")
		h.until("dialog closed", 10*time.Second, func() bool {
			if st.opts.err != "" {
				t.Fatalf("save: %s", st.opts.err)
			}
			return !st.opts.open
		})
		h.settle(800 * time.Millisecond)
	}
	composerPicks := func(want []string) {
		t.Helper()
		h.until("composer models", 10*time.Second, func() bool {
			a.cmpLoadModels() // the composer's frame does this; only Settings runs here
			m := a.cmpModel("lvl:foo-x")
			return m != nil && slices.Equal(cmpAllowedEfforts(m), want)
		})
		m := a.cmpModel("lvl:foo-x")
		if !a.cmpSupportsReasoning(m) {
			t.Fatalf("composer: no Reasoning for %+v", m.Capabilities)
		}
		if a.cmp.effort == nil {
			a.cmp.effort = map[string]string{}
		}
		for _, e := range want {
			a.cmpSetEffort("", e)
			if got := a.cmpEffort("", a.cmpModel("lvl:foo-x")); got != e {
				t.Errorf("composer picked %s, has %s (levels %v)", e, got, want)
			}
		}
	}

	// Turn reasoning on if the model is not known to think.
	open()
	if !provBool(st.opts.caps["reasoning"]) {
		st.opts.caps["reasoning"] = true
		h.settle(300 * time.Millisecond)
	}
	click("Max")    // on
	click("Medium") // off
	if got := st.opts.editLevels(); !slices.Equal(got, []string{"low", "high", "xhigh", "max"}) {
		t.Fatalf("dialog levels %v", got)
	}
	shot(t, tt, "prov-levels-flow-1")
	save()
	if on, l := serverLevels(); !on || !slices.Equal(l, []string{"low", "high", "xhigh", "max"}) {
		t.Fatalf("server: reasoning %v levels %v", on, l)
	}
	composerPicks([]string{"low", "high", "xhigh", "max"})

	// Reopen on the saved list: it shows and still toggles.
	open()
	if got := st.opts.editLevels(); !slices.Equal(got, []string{"low", "high", "xhigh", "max"}) {
		t.Fatalf("reopened dialog levels %v", got)
	}
	click("XHigh") // off
	click("Low")   // off
	if got := st.opts.editLevels(); !slices.Equal(got, []string{"high", "max"}) {
		t.Fatalf("reopened toggles → %v", got)
	}
	shot(t, tt, "prov-levels-flow-2")
	save()
	if _, l := serverLevels(); !slices.Equal(l, []string{"high", "max"}) {
		t.Fatalf("server after 2nd save: %v", l)
	}
	composerPicks([]string{"high", "max"})

	// Reset to Default: the standard four come back.
	open()
	click("Reset to default")
	st.opts.caps["reasoning"] = true
	h.settle(300 * time.Millisecond)
	save()
	_, l := serverLevels()
	t.Logf("after reset: %v", l)
	composerPicks(cmpDefaultEfforts)

}

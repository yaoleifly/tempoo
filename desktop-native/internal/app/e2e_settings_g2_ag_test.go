//go:build e2e

package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The agents shots. ag-tall is as g2/refs.mjs takes it: the whole page, left dirty by
// the chat shots before it (so the header and footer show "Unsaved
// changes"), with the reference's unreachable provider listing no models.
func init() {
	prev := g2E2EMore
	g2E2EMore = func(t *testing.T, tt *ui.Tester, a *App, want func(string) bool, tab func(string), tall func(string, int), click func(string), settle func(time.Duration)) {
		prev(t, tt, a, want, tab, tall, click, settle)
		tab("agents")
		st := pageState[agState](&a.sw, "agents")
		noModels := func() { st.modelsAsked, st.loading, st.models = true, false, nil }
		noModels()
		a.sw.set("chat.soundEffects.enabled", true)
		settle(800 * time.Millisecond)
		noModels()
		if want("ag-tall") {
			tall("ag-tall", 3000)
		}
		a.sw.local, _ = deepCopy(a.sw.saved).(map[string]any)
		settle(300 * time.Millisecond)
		// g2/refs-ag.mjs: the open model combobox and execution-mode select,
		// on a clean page at 3000 DIP.
		pop := func(name string, open func()) {
			if !want(name) {
				return
			}
			tt.SetSize(980, 3000)
			settle(800 * time.Millisecond)
			noModels()
			open()
			settle(400 * time.Millisecond)
			settle(2000 * time.Millisecond)
			shot(t, tt, name)
			tt.Key(0, ui.KeyEscape)
			settle(500 * time.Millisecond)
			tt.SetSize(980, 740)
			settle(300 * time.Millisecond)
		}
		pop("ag-model", func() {
			click(i18n.T("settings.agents.preferredModelPlaceholder", "Inherit parent conversation model"))
		})
		// The execution mode's select ends its row.
		pop("ag-mode", func() {
			if r, ok := tt.Find(i18n.T("settings.agents.executionMode", "Works as")); ok {
				tt.ClickAt(float32(900), r.Y+r.H/2)
			}
		})
	}
}

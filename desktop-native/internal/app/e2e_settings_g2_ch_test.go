//go:build e2e

package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The channels shots, in the order g2/refs.mjs and g2/refs-ch.mjs take
// them: each sub-tab at rest, then the enabled sections (which stay
// enabled, as the reference's settings PUTs do), the open workspace
// select and model combobox, and the email account form.
func init() {
	prev := g2E2EMore
	g2E2EMore = func(t *testing.T, tt *ui.Tester, a *App, want func(string) bool, tab func(string), tall func(string, int), click func(string), settle func(time.Duration)) {
		prev(t, tt, a, want, tab, tall, click, settle)
		tab("channels")
		st := pageState[chState](&a.sw, "channels")
		// The reference's fake provider is unreachable, so the combobox
		// lists no models.
		noModels := func() { st.modelsAsked, st.models = true, nil }
		sub := func(id string) {
			st.tab = id
			noModels()
			settle(800 * time.Millisecond)
			noModels()
		}
		for i, id := range []string{"telegram", "discord", "feishu", "lark", "weixin", "email"} {
			name := fmt.Sprint("ch-", i)
			if want(name) {
				sub(id)
				tall(name, 2000)
			}
		}
		on := func(id, name string) {
			sub(id)
			chUpdate(&a.sw, id, "enabled", true)
			settle(1500 * time.Millisecond)
			if want(name) {
				tall(name, 2000)
			}
		}
		on("telegram", "cx-tg-on")
		if want("cx-bind-sel") || want("cx-tg-model") {
			tt.Scroll(600, 400, 0, 293)
			// past the overlay scrollbar's fade, which Chromium's
			// scroll-into-view never shows
			settle(2500 * time.Millisecond)
		}
		if want("cx-bind-sel") {
			click(i18n.T("settings.channelBindings.add", "Add chat"))
			settle(400 * time.Millisecond)
			click(i18n.T("settings.channelBindings.selectWorkspace", "Select project…"))
			settle(400 * time.Millisecond)
			shot(t, tt, "cx-bind-sel")
			tt.Key(0, ui.KeyEscape)
			settle(400 * time.Millisecond)
		}
		if want("cx-tg-model") {
			click(i18n.T("settings.channels.selectModel", "Select a model…"))
			// settle's clock moves per frame, and the tall page's frames
			// are slow: give the fade-in time to finish.
			settle(2000 * time.Millisecond)
			shot(t, tt, "cx-tg-model")
			tt.Key(0, ui.KeyEscape)
			settle(400 * time.Millisecond)
		}
		on("discord", "cx-dc-on")
		on("feishu", "cx-fs-on")
		on("weixin", "cx-wx-on")
		if want("cx-em-add") {
			sub("email")
			click(i18n.T("channels.email.addAccount", "Add account"))
			tall("cx-em-add", 2000)
		}
	}
}

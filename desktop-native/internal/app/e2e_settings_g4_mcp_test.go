//go:build e2e

package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func init() {
	g4E2EDialogs["mcp"] = func(t *testing.T, a *App, tt *ui.Tester, settle func(time.Duration)) {
		st := pageState[mcState](&a.sw, "mcp")
		step := func(label string, d time.Duration, name string) {
			if err := tt.Click(label); err != nil {
				t.Errorf("%s: %v", label, err)
			}
			settle(d)
			if name != "" {
				shot(t, tt, name)
			}
		}
		esc := func() {
			tt.Key(0, ui.KeyEscape)
			settle(500 * time.Millisecond)
		}
		settle(1000 * time.Millisecond)
		shot(t, tt, "g4-mc-market")
		step("All categories", 500*time.Millisecond, "g4-mc-select")
		esc()
		step("Install", 700*time.Millisecond, "g4-mc-install")
		esc()
		step("Add server", 700*time.Millisecond, "g4-mc-add")
		step("Remote", 400*time.Millisecond, "g4-mc-add-remote")
		esc()

		s, err := a.client.MCCreate(a.ctx, api.MCInput{Name: "g4-local", Description: "A local test server",
			Config: &api.MCConfig{Command: "g4-no-such-cmd", Args: []string{"--port", "9"}}})
		if err != nil {
			t.Errorf("create: %v", err)
			return
		}
		defer func() {
			_ = a.client.MCDelete(a.ctx, s.ID)
			list, _ := a.client.MCList(a.ctx)
			st.servers = list
			settle(600 * time.Millisecond)
		}()
		list, _ := a.client.MCList(a.ctx)
		st.servers = list
		settle(1500 * time.Millisecond)
		shot(t, tt, "g4-mc-installed")
		step("Edit server", 700*time.Millisecond, "g4-mc-edit")
		esc()
		step("Delete", 700*time.Millisecond, "g4-mc-delete")
		esc()
	}
}

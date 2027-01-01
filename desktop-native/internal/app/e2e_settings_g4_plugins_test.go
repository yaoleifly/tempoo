//go:build e2e

package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// plE2EManifest is the plugin the reference script (plugins.mjs) puts in
// the global plugins folder.
const plE2EManifest = `{
  "id": "g4-demo", "name": "Demo Plugin", "version": "1.2.0",
  "description": "A demo plugin that adds a tool and a few settings.",
  "author": {"name": "Alma Team"}, "main": "main.mjs", "engines": {"alma": ">=0.1.0"},
  "type": ["tool", "transform"], "homepage": "https://example.com/demo",
  "permissions": ["network:fetch", "chat:read"],
  "contributes": {"configuration": {"title": "Demo Settings", "properties": {
    "demo.enabled": {"type": "boolean", "default": true, "description": "Turn the demo on"},
    "demo.mode": {"type": "string", "enum": ["fast", "slow"], "default": "fast", "description": "How it runs"},
    "demo.prompt": {"type": "string", "description": "Extra instructions"},
    "demo.maxItems": {"type": "number", "default": 5, "minimum": 1, "maximum": 10}
  }}}
}`

func init() {
	g4E2EDialogs["plugins"] = func(t *testing.T, a *App, tt *ui.Tester, settle func(time.Duration)) {
		root, err := a.client.PLPath(a.ctx)
		if err != nil || root == "" {
			t.Errorf("plugins path: %v", err)
			return
		}
		dir := filepath.Join(root, "g4-demo")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(plE2EManifest), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "main.mjs"), []byte("export function activate() { return { dispose() {} }; }\n"), 0o644)
		st := pageState[plState](&a.sw, "plugins")
		list, err := a.client.PLRefresh(a.ctx)
		if err != nil {
			t.Fatal(err)
		}
		st.plugins = list
		settle(1500 * time.Millisecond)
		shot(t, tt, "g4-pl-installed")
		step := func(label string, d time.Duration, name string) {
			if err := tt.Click(label); err != nil {
				t.Errorf("%s: %v", label, err)
			}
			settle(d)
			if name != "" {
				shot(t, tt, name)
			}
		}
		step("View details", 700*time.Millisecond, "g4-pl-details")
		step("View details", 500*time.Millisecond, "")
		step("Configuration", 700*time.Millisecond, "g4-pl-config")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		step("Uninstall", 700*time.Millisecond, "g4-pl-uninstall")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		step("Install plugin", 700*time.Millisecond, "g4-pl-install")
		step("Local", 400*time.Millisecond, "g4-pl-install-local")
		tt.Key(0, ui.KeyEscape)
		settle(500 * time.Millisecond)
		step("Marketplace", 1500*time.Millisecond, "g4-pl-market")
		// The sidebar has a "Providers" item too, so pick the chip directly.
		st.category = "provider"
		settle(600 * time.Millisecond)
		shot(t, tt, "g4-pl-market-provider")
		// Leave the sandbox as the at-rest shot expects.
		st.category, st.tab = "all", "installed"
		_ = a.client.PLUninstall(a.ctx, "g4-demo")
		os.RemoveAll(dir)
		if list, err := a.client.PLRefresh(a.ctx); err == nil {
			st.plugins = list
		}
	}
}

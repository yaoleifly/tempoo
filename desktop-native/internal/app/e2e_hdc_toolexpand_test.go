//go:build e2e

package app

// Settings → Chat → Tool calls reaches an agent's chat: Expanded opens
// every tool, Auto and Folded none.

import (
	"encoding/json"
	"testing"
)

func hdcToolExpandFixture(fx *hdcFixture) {
	items := []any{
		map[string]any{"id": "u1", "kind": "user", "text": "Run the build.", "time": "2026-11-02T09:00:00Z"},
		map[string]any{"id": "t1", "kind": "tool", "time": "2026-11-02T09:00:10Z", "tool": map[string]any{
			"id": "t1", "name": "Bash", "summary": "pnpm build", "done": true, "result": "built in 4.2s",
			"input": map[string]any{"command": "pnpm build --filter desktop"}}},
		map[string]any{"id": "a1", "kind": "assistant", "text": "It builds. Checking the config next.", "time": "2026-11-02T09:00:20Z"},
		map[string]any{"id": "t2", "kind": "tool", "time": "2026-11-02T09:00:30Z", "tool": map[string]any{
			"id": "t2", "name": "Fetch", "summary": "config", "done": true, "result": "fetched-config-body",
			"input": map[string]any{"url": "https://example.com/config", "prompt": "Read the build config"}}},
		map[string]any{"id": "a2", "kind": "assistant", "text": "Done.", "time": "2026-11-02T09:00:40Z"},
	}
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

func TestE2EHdcToolExpand(t *testing.T) {
	for _, c := range []struct {
		mode        string
		bash, fetch bool
	}{{"auto", false, false}, {"always", true, true}, {"never", false, false}} {
		t.Run(c.mode, func(t *testing.T) {
			hdcE2EFixture = hdcToolExpandFixture
			t.Cleanup(func() { hdcE2EFixture = nil })
			e := hdcE2ESetup(t, false)
			if e.a.settingsTree == nil {
				e.a.settingsTree = map[string]any{}
			}
			e.a.settingsTree["ui"] = map[string]any{"toolCardDefaultExpand": c.mode}
			tt := e.tt
			e.cur = "p2"
			tt.Frame()
			e.until(t, "p2 transcript", func() bool { return tt.HasText("Done.") })
			// Always opens the runs too; otherwise each is unfolded by hand.
			if c.mode != "always" {
				for _, l := range []string{"Ran 1 command", "Config"} {
					if err := tt.Click(l); err != nil {
						t.Fatalf("%v; texts: %v", err, tt.Texts())
					}
					e.idle(400 * 1e6)
				}
			}
			if got := tt.HasText("built in 4.2s"); got != c.bash {
				t.Fatalf("Bash open = %v, want %v", got, c.bash)
			}
			if got := tt.HasText("fetched-config-body"); got != c.fetch {
				t.Fatalf("Fetch open = %v, want %v", got, c.fetch)
			}
			shot(t, tt, "hdc-toolexpand-"+c.mode)
			if c.mode == "always" {
				// A fetch reads as its URL, its input as fields, never raw JSON.
				if !tt.HasText("https://example.com/config") || !tt.HasText("Read the build config") || tt.HasText(`"url"`) || tt.HasText("keys") {
					t.Fatalf("Fetch row/fields: %v", tt.Texts())
				}
			}
			if c.mode == "auto" {
				// Folded by default; a click on the row opens it.
				tt.Click("Bash")
				e.idle(400 * 1e6)
				if !tt.HasText("built in 4.2s") {
					t.Fatal("a click left the Bash row folded")
				}
			}
		})
	}
}

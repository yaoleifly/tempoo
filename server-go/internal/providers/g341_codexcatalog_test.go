package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G341 mirrors electron/codex-model-catalog.test.ts; the catalog is a
// file in a temp dir, never the real ~/.codex.
func g341Catalog(t *testing.T, body string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "models_cache.json")
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func g341Models(t *testing.T, raw string) []any {
	t.Helper()
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v.([]any)
}

func TestG341ReadCodexCatalog(t *testing.T) {
	cat := readCodexCatalog(g341Catalog(t, `{"fetched_at":"2026-12-06T00:00:00Z","models":[
		{"slug":"gpt-6.2-sol","additional_speed_tiers":["fast","ultrafast"],"service_tiers":[{"id":"priority"},{"id":"ultrafast"}],
		 "supported_reasoning_levels":[{"effort":"low","description":"x"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"ultra"}]},
		{"slug":"gpt-6.2-astra","service_tiers":[{"id":"priority"}]},
		{"slug":"codex-mini","additional_speed_tiers":[]},
		{"display_name":"no slug","additional_speed_tiers":["fast"]},
		{"slug":"plain","supported_reasoning_levels":["low","high",3,""]},
		{"slug":"none","supported_reasoning_levels":[]},
		null, 7
	]}`))
	if len(cat.fast) != 2 || !cat.fast["gpt-6.2-sol"] || !cat.fast["gpt-6.2-astra"] {
		t.Fatalf("fast %v", cat.fast)
	}
	if got := jsonx.MarshalString(cat.effort["gpt-6.2-sol"]); got != `["low","medium","high","xhigh","max","ultra"]` {
		t.Fatalf("sol %s", got)
	}
	if got := jsonx.MarshalString(cat.effort["plain"]); got != `["low","high"]` {
		t.Fatalf("plain %s", got)
	}
	if _, ok := cat.effort["none"]; ok {
		t.Fatal("none has levels")
	}
	for _, body := range []string{"{", `{"models":{}}`, `[]`, `null`} {
		if c := readCodexCatalog(g341Catalog(t, body)); len(c.fast)+len(c.effort) != 0 {
			t.Fatalf("%s read as %v", body, c)
		}
	}
	if c := readCodexCatalog(filepath.Join(t.TempDir(), "missing.json")); len(c.fast)+len(c.effort) != 0 {
		t.Fatal("missing file")
	}

	if got := CodexCatalogPath(" /x/codex ", "/h"); got != filepath.Join("/x/codex", "models_cache.json") {
		t.Fatalf("CODEX_HOME: %s", got)
	}
	if got := CodexCatalogPath("", "/h"); got != filepath.Join("/h", ".codex", "models_cache.json") {
		t.Fatalf("home: %s", got)
	}
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(home, "magpie-models.json")
	if err := os.WriteFile(custom, []byte(`{"models":[{"slug":"magpie/m1"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte("model_catalog_json = \"~/magpie-models.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodexCatalogPath("", home); got != custom {
		t.Fatalf("model_catalog_json: got %q, want %q", got, custom)
	}
	// Missing custom catalog falls back to models_cache.json if present.
	cacheFile := filepath.Join(codexDir, "models_cache.json")
	if err := os.WriteFile(cacheFile, []byte(`{"models":[{"slug":"fallback"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte("model_catalog_json = \"/missing/catalog.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CodexCatalogPath("", home); got != cacheFile {
		t.Fatalf("fallback: got %q, want %q", got, cacheFile)
	}
	for _, c := range []struct {
		cmd  string
		args any
		want bool
	}{
		{"codex-acp", nil, true},
		{"npx", []any{"-y", "@agentclientprotocol/Codex-ACP@latest"}, true},
		{"/usr/local/bin/codex-acp", nil, true},
		{"claude-code-acp", nil, false},
		{"", []any{"codex-acp"}, false},
	} {
		if got := isCodexAcpCommand(c.cmd, c.args); got != c.want {
			t.Errorf("%q %v: %v", c.cmd, c.args, got)
		}
	}
}

func TestG341WithCodexCatalog(t *testing.T) {
	cat := codexCatalog{
		fast: map[string]bool{"gpt-6.2-sol": true, "gpt-6-sol": true},
		effort: map[string][]string{
			"gpt-6.2-sol": {"low", "medium", "high", "xhigh", "max", "ultra"},
			"gpt-6.1-sol": {"low", "medium", "high"},
			"gpt-6-sol":   {"low", "high"},
			"odd":         {"turbo"},
		},
	}
	models := g341Models(t, `[
		{"id":"gpt-6.2-sol","capabilities":{"streaming":true}},
		{"id":"gpt-6.1-sol","capabilities":{"reasoning":true,"reasoningLevels":["low"],"acpEffortLevels":["low"]}},
		{"id":"gpt-6-sol","capabilities":{"acpFastMode":true}},
		{"id":"other","capabilities":{}},
		{"id":"odd"},
		{"name":"no id"}
	]`)
	next := withCodexCatalog(models, cat)
	want := `[{"id":"gpt-6.2-sol","capabilities":{"streaming":true,"acpFastMode":true,"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra"],"acpEffortLevels":["low","medium","high","xhigh","max","ultra"]}},` +
		`{"id":"gpt-6.1-sol","capabilities":{"reasoning":true,"reasoningLevels":["low"],"acpEffortLevels":["low"]}},` +
		`{"id":"gpt-6-sol","capabilities":{"acpFastMode":true,"reasoning":true,"reasoningLevels":["low","high"],"acpEffortLevels":["low","high"]}},` +
		`{"id":"other","capabilities":{}},{"id":"odd"},{"name":"no id"}]`
	if got := jsonx.MarshalString(next); got != want {
		t.Fatalf("next\n%s\nwant\n%s", got, want)
	}
	if next[1] != models[1] || next[3] != models[3] {
		t.Fatal("an untouched model was copied")
	}
	if got := jsonx.MarshalString(models[0]); got != `{"id":"gpt-6.2-sol","capabilities":{"streaming":true}}` {
		t.Fatalf("input changed: %s", got)
	}
	if withCodexCatalog(next, cat) != nil {
		t.Fatal("second pass changed something")
	}
	if withCodexCatalog(models, codexCatalog{}) != nil {
		t.Fatal("empty catalog changed something")
	}

	// gpt-6.3-astra carries persistent; stale stored models whose acpEffortLevels
	// already held persistent (before Alma recognized it) refresh reasoningLevels.
	astraCat := codexCatalog{
		fast:   map[string]bool{"gpt-6.3-astra": true},
		effort: map[string][]string{"gpt-6.3-astra": {"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}},
	}
	stale := g341Models(t, `[{"id":"gpt-6.3-astra","capabilities":{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra"],"acpEffortLevels":["low","medium","high","xhigh","max","ultra","persistent"]}}]`)
	healed := withCodexCatalog(stale, astraCat)
	wantHealed := `[{"id":"gpt-6.3-astra","capabilities":{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","ultra","persistent"],"acpEffortLevels":["low","medium","high","xhigh","max","ultra","persistent"]}}]`
	if got := jsonx.MarshalString(healed); got != wantHealed {
		t.Fatalf("healed\n%s\nwant\n%s", got, wantHealed)
	}
	if withCodexCatalog(healed, astraCat) != nil {
		t.Fatal("second pass on healed model changed something")
	}
}

// The backfill: Codex ACP providers only, written once, no broadcast.
func TestG341BackfillCodexCatalog(t *testing.T) {
	r := newRig(t)
	models := `[{"id":"gpt-6.2-sol","capabilities":{"streaming":true}},{"id":"x"}]`
	r.insert(t, map[string]any{"id": "codex", "type": "acp", "acpCommand": "codex-acp", "availableModels": models})
	r.insert(t, map[string]any{"id": "npx", "type": "acp", "acpCommand": "npx", "acpArgs": `["-y","@zed-industries/codex-acp"]`, "availableModels": models})
	r.insert(t, map[string]any{"id": "claude", "type": "acp", "acpCommand": "claude-code-acp", "availableModels": models})
	r.insert(t, map[string]any{"id": "openai", "type": "openai", "availableModels": models})
	file := g341Catalog(t, `{"models":[{"slug":"gpt-6.2-sol","additional_speed_tiers":["fast"],"supported_reasoning_levels":["low","high"]}]}`)
	ctx := context.Background()
	stored := func(id string) string {
		var s string
		if err := r.db.QueryRow(`SELECT available_models FROM providers WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	done := r.svc.BackfillCodexCatalog(ctx, file)
	if got := jsonx.MarshalString(done); got != `["npx","codex"]` && got != `["codex","npx"]` {
		t.Fatalf("updated %s", got)
	}
	want := `[{"id":"gpt-6.2-sol","capabilities":{"streaming":true,"acpFastMode":true,"reasoning":true,"reasoningLevels":["low","high"],"acpEffortLevels":["low","high"]}},{"id":"x"}]`
	for _, id := range []string{"codex", "npx"} {
		if got := stored(id); got != want {
			t.Fatalf("%s\n%s\nwant\n%s", id, got, want)
		}
	}
	for _, id := range []string{"claude", "openai"} {
		if got := stored(id); got != models {
			t.Fatalf("%s written: %s", id, got)
		}
	}
	if len(r.svc.BackfillCodexCatalog(ctx, file)) != 0 {
		t.Fatal("second run wrote")
	}
	if len(r.svc.BackfillCodexCatalog(ctx, filepath.Join(t.TempDir(), "missing.json"))) != 0 {
		t.Fatal("no catalog wrote")
	}
}

// Ultrafast comes from the catalog too, also for a model that has already run
// (its levels are recorded, Ultrafast is not), but never over a session's no.
func TestG341CatalogUltrafast(t *testing.T) {
	cat := readCodexCatalog(g341Catalog(t, `{"models":[
		{"slug":"sol","additional_speed_tiers":["fast","ultrafast"],"supported_reasoning_levels":["low"]},
		{"slug":"tier","additional_speed_tiers":["fast"],"service_tiers":[{"id":"priority"},{"id":"ultrafast"}],"supported_reasoning_levels":["low"]},
		{"slug":"ran","additional_speed_tiers":["fast","ultrafast"],"supported_reasoning_levels":["low"]},
		{"slug":"no","additional_speed_tiers":["fast","ultrafast"],"supported_reasoning_levels":["low"]},
		{"slug":"plain","additional_speed_tiers":["fast"],"supported_reasoning_levels":["low"]}]}`))
	next := withCodexCatalog(g341Models(t, `[{"id":"sol"},{"id":"tier"},
		{"id":"ran","capabilities":{"reasoningLevels":["low"],"acpEffortLevels":["low"],"acpFastMode":true}},
		{"id":"no","capabilities":{"reasoningLevels":["low"],"acpEffortLevels":["low"],"acpFastMode":true,"acpUltrafast":false}},
		{"id":"plain"}]`), cat)
	want := map[string]any{"sol": true, "tier": true, "ran": true, "no": false, "plain": nil}
	for _, m := range next {
		o, _ := jsonx.AsObject(m)
		caps, _ := jsonx.AsObject(o.Val("capabilities"))
		id := o.Val("id").(string)
		if got := caps.Val("acpUltrafast"); got != want[id] {
			t.Errorf("%s: acpUltrafast %v, want %v (%s)", id, got, want[id], jsonx.MarshalString(o))
		}
	}
	if withCodexCatalog(next, cat) != nil {
		t.Error("second pass changed something")
	}
}

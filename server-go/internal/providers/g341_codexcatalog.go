package providers

// G341: Codex's own model catalog (electron/codex-model-catalog.ts) in Go.
// codex-acp shows its Fast switch and its thinking-depth option only for
// the session's current model, so a Codex model not run yet had no /fast
// and no Reasoning picker. Node's database init backfills both from
// $CODEX_HOME/models_cache.json (backfillCodexAcpFast); with Node parked
// that init never ran, so Go runs the same backfill when it starts alone.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// codexCatalog is CodexCatalog: the slugs with a fast tier, and the
// thinking-depth values each slug takes.
type codexCatalog struct {
	fast   map[string]bool
	ultra  map[string]bool // Ultrafast above Fast
	effort map[string][]string
}

var (
	codexTomlLineSplit = lazyre.New(`\r?\n`)
	codexTomlTableRe   = lazyre.New(`^\[\s*(.+?)\s*\]\s*(?:#.*)?$`)
	codexTomlKVRe      = lazyre.New(`^([A-Za-z0-9_-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')\s*(?:#.*)?$`)
	codexTomlEscRe     = lazyre.New(`\\(.)`)
)

func expandCodexTilde(raw, home string) string {
	if raw == "~" {
		return home
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		return filepath.Join(home, raw[2:])
	}
	return raw
}

func parseCodexConfigCatalog(configFile, home string) string {
	b, err := os.ReadFile(configFile)
	if err != nil {
		return ""
	}
	tables := map[string]map[string]string{"": {}}
	table := ""
	for _, raw := range codexTomlLineSplit.Split(string(b), -1) {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			table = "\x00"
			continue
		}
		if m := codexTomlTableRe.FindStringSubmatch(line); m != nil && !strings.HasPrefix(m[1], "[") {
			parts := strings.Split(m[1], ".")
			for i, p := range parts {
				parts[i] = strings.Trim(strings.TrimSpace(p), `"'`)
			}
			table = strings.Join(parts, ".")
			if tables[table] == nil {
				tables[table] = map[string]string{}
			}
			continue
		}
		if strings.HasPrefix(line, "[") {
			table = "\x00"
			continue
		}
		if table == "\x00" {
			continue
		}
		m := codexTomlKVRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		val := m[3]
		if m[2] != "" || strings.Contains(line, `"`) {
			val = codexTomlEscRe.ReplaceAllString(m[2], "$1")
		}
		tables[table][m[1]] = val
	}
	top := tables[""]
	var prof map[string]string
	if p := strings.TrimSpace(top["profile"]); p != "" {
		prof = tables["profiles."+p]
	}
	raw := strings.TrimSpace(prof["model_catalog_json"])
	if raw == "" {
		raw = strings.TrimSpace(top["model_catalog_json"])
	}
	if raw == "" {
		return ""
	}
	expanded := expandCodexTilde(raw, home)
	if filepath.IsAbs(expanded) {
		return expanded
	}
	return filepath.Join(filepath.Dir(configFile), expanded)
}

// CodexCatalogPath is codexCatalogPath(): `model_catalog_json` from
// $CODEX_HOME/config.toml (honoring active profile), falling back to
// $CODEX_HOME/models_cache.json (~/.codex when CODEX_HOME is blank).
func CodexCatalogPath(codexHome, home string) string {
	h := jsonx.TrimJS(codexHome)
	if h != "" {
		h = expandCodexTilde(h, home)
	} else {
		h = filepath.Join(home, ".codex")
	}
	fallback := filepath.Join(h, "models_cache.json")
	if custom := parseCodexConfigCatalog(filepath.Join(h, "config.toml"), home); custom != "" && custom != fallback {
		if _, err := os.Stat(custom); err == nil {
			return custom
		}
		if _, err := os.Stat(fallback); err == nil {
			return fallback
		}
		return custom
	}
	return fallback
}
// readCodexCatalog is readCodexCatalog: empty when there is no readable one.
func readCodexCatalog(file string) codexCatalog {
	out := codexCatalog{fast: map[string]bool{}, ultra: map[string]bool{}, effort: map[string][]string{}}
	b, err := os.ReadFile(file)
	if err != nil {
		return out
	}
	var data struct {
		Models []json.RawMessage `json:"models"`
	}
	if json.Unmarshal(b, &data) != nil {
		return out // not JSON, or models not an array
	}
	for _, raw := range data.Models {
		var o map[string]any
		if json.Unmarshal(raw, &o) != nil || o == nil {
			continue
		}
		slug, _ := o["slug"].(string)
		if slug == "" {
			continue
		}
		speed, ultra := false, false
		if arr, ok := o["additional_speed_tiers"].([]any); ok {
			for _, t := range arr {
				if t == "fast" {
					speed = true
				}
				ultra = ultra || t == "ultrafast"
			}
		}
		tiers := false
		if arr, ok := o["service_tiers"].([]any); ok {
			for _, t := range arr {
				if m, ok := t.(map[string]any); ok && m["id"] == "priority" {
					tiers = true
				}
				if m, ok := t.(map[string]any); ok && m["id"] == "ultrafast" {
					ultra = true
				}
			}
		}
		if speed || tiers {
			out.fast[slug] = true
			if ultra {
				out.ultra[slug] = true
			}
		}
		if arr, ok := o["supported_reasoning_levels"].([]any); ok {
			var values []string
			for _, l := range arr {
				var v any = l
				if m, ok := l.(map[string]any); ok {
					v = m["effort"]
				}
				if str, ok := v.(string); ok && str != "" {
					values = append(values, str)
				}
			}
			if len(values) > 0 {
				out.effort[slug] = values
			}
		}
	}
	return out
}

var codexAcpRe = lazyre.New(`(?i)codex-acp`)

// isCodexAcpCommand is isCodexAcpCommand: the built-in preset, or a
// command or argument naming codex-acp.
func isCodexAcpCommand(command string, args any) bool {
	if command == "" {
		return false
	}
	if codexAcpRe.MatchString(command) {
		return true
	}
	arr, _ := args.([]any)
	for _, a := range arr {
		if str, ok := a.(string); ok && codexAcpRe.MatchString(str) {
			return true
		}
	}
	return false
}

// IsCodexACP reports whether the provider row's agent is codex-acp.
func IsCodexACP(row *jsonx.Object) bool {
	cmd, _ := row.Val("acpCommand").(string)
	return isCodexAcpCommand(cmd, row.Val("acpArgs"))
}

// withCodexCatalog is withCodexCatalog: Fast and the thinking depths the
// catalog gives a model where nothing is known yet (a model that ran a turn
// carries acpEffortLevels, and the live session's answer stands). nil when
// nothing changed.
func withCodexCatalog(models []any, cat codexCatalog) []any {
	if len(cat.fast) == 0 && len(cat.effort) == 0 {
		return nil
	}
	changed := false
	next := make([]any, len(models))
	for i, m := range models {
		next[i] = m
		o, ok := jsonx.AsObject(m)
		if !ok {
			continue
		}
		id, ok := o.Val("id").(string)
		if !ok {
			continue
		}
		var caps *jsonx.Object
		switch c := o.Val("capabilities").(type) {
		case nil:
			caps = jsonx.NewObject()
		case *jsonx.Object:
			caps = c
		default:
			continue // not an object: left as it is
		}
		// A model that ran before Alma knew Ultrafast has no word on it yet:
		// the catalog's stands until its next session answers.
		if cat.ultra[id] && jsonx.Truthy(caps.Val("acpFastMode")) && !caps.Has("acpUltrafast") {
			changed = true
			caps = caps.Clone()
			caps.Set("acpUltrafast", true)
			o = o.Clone()
			o.Set("capabilities", caps)
			next[i] = o
		}
		if jsonx.Truthy(caps.Val("acpEffortLevels")) {
			// Re-derive reasoningLevels when an already-recorded raw list holds a newly supported level (e.g. persistent).
			if len(cat.effort) > 0 {
				if rawArr, ok := caps.Val("acpEffortLevels").([]any); ok {
					if _, hasRL := caps.Val("reasoningLevels").([]any); hasRL {
						var rawLevels []string
						for _, v := range rawArr {
							if str, ok := v.(string); ok {
								rawLevels = append(rawLevels, str)
							}
						}
						if recomputed := acpsession.AlmaEffortLevels(rawLevels); len(recomputed) > 0 && !sameEffortLevels(caps.Val("reasoningLevels"), recomputed) {
							changed = true
							nc := caps.Clone()
							nc.Set("reasoning", true)
							nc.Set("reasoningLevels", strs(recomputed))
							nm := o.Clone()
							nm.Set("capabilities", nc)
							next[i] = nm
						}
					}
				}
			}
			continue
		}
		add := jsonx.NewObject()
		if cat.fast[id] && !jsonx.Truthy(caps.Val("acpFastMode")) {
			add.Set("acpFastMode", true)
		}
		if cat.ultra[id] && !caps.Has("acpUltrafast") {
			add.Set("acpUltrafast", true)
		}
		if values, ok := cat.effort[id]; ok {
			// acpEffortCapabilities
			if levels := acpsession.AlmaEffortLevels(values); len(levels) > 0 {
				add.Set("reasoning", true)
				add.Set("reasoningLevels", strs(levels))
				add.Set("acpEffortLevels", strs(values))
			}
		}
		if add.Len() == 0 {
			continue
		}
		changed = true
		nc := caps.Clone()
		for _, k := range add.Keys() {
			nc.Set(k, add.Val(k))
		}
		nm := o.Clone()
		nm.Set("capabilities", nc)
		next[i] = nm
	}
	if !changed {
		return nil
	}
	return next
}

// BackfillCodexCatalog is backfillCodexAcpFast: every ACP provider running
// codex-acp gets the catalog at file written into its stored models (no
// broadcast, as Node's). The ids of the providers updated.
func (s *Service) BackfillCodexCatalog(ctx context.Context, file string) []string {
	db, err := s.db()
	if err != nil {
		return nil
	}
	rows, err := allProviders(ctx, db)
	if err != nil {
		log.Printf("[ACP] Could not backfill Fast from the Codex catalog: %v", err)
		return nil
	}
	var codex []*jsonx.Object
	for _, p := range rows {
		cmd, _ := p.Val("acpCommand").(string)
		if p.Val("type") == "acp" && isCodexAcpCommand(cmd, p.Val("acpArgs")) {
			codex = append(codex, p)
		}
	}
	if len(codex) == 0 {
		return nil
	}
	cat := readCodexCatalog(file)
	if len(cat.fast) == 0 && len(cat.effort) == 0 {
		return nil
	}
	var done []string
	for _, p := range codex {
		models, _ := p.Val("availableModels").([]any)
		next := withCodexCatalog(models, cat)
		if next == nil {
			continue
		}
		id, _ := p.Val("id").(string)
		row, err := s.storeAvailable(ctx, db, id, validModels(next))
		if err != nil {
			log.Printf("[ACP] Could not backfill Fast from the Codex catalog: %v", err)
			continue
		}
		if row != nil {
			done = append(done, id)
			log.Printf("[ACP] Fast from the Codex catalog for provider %s", id)
		}
	}
	return done
}

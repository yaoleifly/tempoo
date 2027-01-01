package app

// An ACP agent's own environment variables (Discord: Kotori0629): set on
// the provider instead of in a wrapper script, e.g. CLAUDE_CONFIG_DIR for a
// second Claude home, or CLAUDE_CODE_EXECUTABLE for a wrapped claude. The
// server lays them over the env it builds (acpUserEnv in
// electron/acp-launch.ts). Folded by default: most agents need none.

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provEnvText is env as the field shows it: NAME=value lines, by name.
func provEnvText(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + env[k] + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// provParseEnv reads the field: NAME=value per line; blank lines, # notes
// and lines without a valid NAME are left out; "export " and a value's
// surrounding quotes are dropped, as a shell would.
func provParseEnv(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || !provEnvName(k) {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	return out
}

func provEnvName(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// provAcpEnvRow is what an agent is started with in its environment.
func (a *App) provAcpEnvRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	provRow(c, p, "env", sRowSpec{title: provT("settings.providersUi.acpEnv"), desc: provT("settings.providersUi.acpEnvHint"), below: func() {
		a.provDebouncedArea(c, p, st, "env-"+id, provEnvText(prov.AcpEnv), "CLAUDE_CONFIG_DIR=~/.claude-work", func(v string) {
			env := provParseEnv(v)
			var val any = env
			if len(env) == 0 {
				val, env = nil, nil
			}
			a.provPatch(st, id, map[string]any{"acpEnv": val}, func(x *api.ProvConfig) { x.AcpEnv = env }, nil)
		})
	}})
}

package herdr

import (
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var validEnvName = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)

// blockedEnvVars are loader/shell variables callers must not override via agent launch env.
var blockedEnvVars = map[string]bool{
	"PATH": true, "IFS": true, "SHELL": true, "ENV": true, "BASH_ENV": true,
	"ZDOTDIR": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
	"DYLD_INSERT_LIBRARIES": true, "DYLD_LIBRARY_PATH": true, "DYLD_FRAMEWORK_PATH": true,
	"NODE_OPTIONS": true, "PYTHONPATH": true, "HOME": true, "USER": true,
}

// sanitizeAgentEnv extracts a safe, bounded map of custom env vars from JSON.
func sanitizeAgentEnv(raw any) map[string]string {
	o := objOf(raw)
	if o == nil {
		return nil
	}
	out := map[string]string{}
	for _, k := range o.Keys() {
		if len(out) >= 32 {
			break
		}
		name := strings.TrimSpace(k)
		if !validEnvName.MatchString(name) {
			continue
		}
		upper := strings.ToUpper(name)
		if blockedEnvVars[upper] || strings.HasPrefix(upper, "LD_") || strings.HasPrefix(upper, "DYLD_") {
			continue
		}
		val, ok := o.Val(k).(string)
		if !ok || strings.ContainsAny(val, "\x00\r\n") || len(val) > 2048 {
			continue
		}
		out[name] = val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// envObj converts a sanitized env map back into a JSON object for RPC calls.
func envObj(env map[string]string) *jsonx.Object {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := jsonx.NewRecord(len(keys))
	for _, k := range keys {
		o.Set(k, env[k])
	}
	return o
}

// withEnvVars prefixes a shell command line with custom env variables using the
// shell's native syntax (matching onAccount in accounts.go).
func withEnvVars(shell, line string, env map[string]string) string {
	if len(env) == 0 {
		return line
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	switch shell {
	case "pwsh", "powershell":
		var save, set, restore []string
		for i, k := range keys {
			v := strings.ReplaceAll(env[k], "'", "''")
			tmp := "$almaEnv" + string(rune('A'+(i%26))) + string(rune('0'+(i/26)))
			save = append(save, tmp+"=$env:"+k)
			set = append(set, "$env:"+k+"='"+v+"'")
			restore = append(restore, "$env:"+k+"="+tmp)
		}
		return strings.Join(save, "; ") + "; " + strings.Join(set, "; ") + "; try { " + line + " } finally { " + strings.Join(restore, "; ") + " }"
	case "cmd":
		var set, clear []string
		for _, k := range keys {
			v := strings.ReplaceAll(env[k], `"`, `""`)
			set = append(set, `set "`+k+"="+v+`"`)
			clear = append(clear, `set "`+k+`="`)
		}
		return strings.Join(set, " && ") + " && " + line + " & " + strings.Join(clear, " & ")
	case "csh", "tcsh":
		parts := make([]string, 0, len(keys)+2)
		parts = append(parts, "env")
		for _, k := range keys {
			parts = append(parts, k+"="+shellQuote(env[k]))
		}
		parts = append(parts, line)
		return strings.Join(parts, " ")
	}
	parts := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		parts = append(parts, k+"="+shellQuote(env[k]))
	}
	parts = append(parts, line)
	return strings.Join(parts, " ")
}

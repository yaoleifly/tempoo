// Package browserenv is shared/lib/browserEnvironments.ts's normalize and
// find, with electron/browser-environments.ts's resolve error: the in-app
// browser's environments (separate cookie jars) as settings hold them.
package browserenv

import (
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// DefaultID names the default environment.
const DefaultID = "default"

// Env is one BrowserEnvironment. Lossy: slice(0, 40) split a surrogate
// pair, so JS holds a lone surrogate Go cannot (callers defer).
type Env struct {
	ID, Name, Color string
	Lossy           bool
}

// AnyLossy reports whether an env's name is not what JS holds.
func AnyLossy(envs []Env) bool {
	for _, e := range envs {
		if e.Lossy {
			return true
		}
	}
	return false
}

var idRE = lazyre.New(`^[a-z0-9-]{1,40}$`)

// colors are BROWSER_ENV_COLOR_HEX's keys; `color in` also sees
// Object.prototype's names.
var colors = map[string]bool{
	"blue": true, "green": true, "orange": true, "red": true, "purple": true, "pink": true, "teal": true, "yellow": true,
	"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__proto__": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// jsLower is toLowerCase where Go differs on a letter JS expands.
func jsLower(s string) string {
	if strings.ContainsRune(s, 0x130) {
		s = strings.ReplaceAll(s, "İ", "i̇")
	}
	return strings.ToLower(s)
}

// slice40 is String.prototype.slice(0, 40), in UTF-16 units.
func slice40(s string) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= 40 {
		return s, false
	}
	return string(utf16.Decode(u[:40])), utf16.IsSurrogate(rune(u[39])) && u[39] < 0xDC00
}

// Normalize is normalizeBrowserEnvironments: bad rows, duplicate ids and
// (case-insensitively) duplicate names are dropped.
func Normalize(raw any) []Env {
	rows, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []Env
	ids := map[string]bool{DefaultID: true}
	names := map[string]bool{}
	for _, row := range rows {
		o, ok := jsonx.AsObject(row)
		if !ok {
			continue
		}
		id, ok := o.Val("id").(string)
		if !ok || !idRE.MatchString(id) || ids[id] {
			continue
		}
		name, lossy := "", false
		if s, ok := o.Val("name").(string); ok {
			name, lossy = slice40(jsonx.TrimJS(s))
		}
		if name == "" || names[jsLower(name)] {
			continue
		}
		ids[id] = true
		names[jsLower(name)] = true
		color := "blue"
		if c, ok := o.Val("color").(string); ok && colors[c] {
			color = c
		}
		out = append(out, Env{ID: id, Name: name, Color: color, Lossy: lossy})
	}
	return out
}

// FromSettings is getBrowserEnvironments on the stored settings object
// (nil: no row).
func FromSettings(settings *jsonx.Object) []Env {
	if settings == nil {
		return nil
	}
	b, ok := jsonx.AsObject(settings.Val("browser"))
	if !ok {
		return nil
	}
	return Normalize(b.Val("environments"))
}

// Find is findBrowserEnvironment: "" or "default" is the default
// environment (ok, nil env); otherwise by id, then by name.
func Find(envs []Env, idOrName string) (env *Env, ok bool) {
	key := jsLower(jsonx.TrimJS(idOrName))
	if key == "" || key == DefaultID {
		return nil, true
	}
	for i := range envs {
		if envs[i].ID == key {
			return &envs[i], true
		}
	}
	for i := range envs {
		if jsLower(envs[i].Name) == key {
			return &envs[i], true
		}
	}
	return nil, false
}

// UnknownError is unknownBrowserEnvError: resolveBrowserEnvironment's
// message for a name that is not there, "" when it is (or env is empty).
func UnknownError(envs []Env, env string) string {
	if env == "" {
		return ""
	}
	if _, ok := Find(envs, env); ok {
		return ""
	}
	names := []string{jsonx.MarshalString(DefaultID)}
	for _, e := range envs {
		names = append(names, jsonx.MarshalString(e.Name))
	}
	return "No browser environment named " + jsonx.MarshalString(env) + ". Environments: " + strings.Join(names, ", ") + "."
}

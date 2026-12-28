package herdrtranscript

import (
	"bytes"
	"math"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Settings is HerdrAgentSettings: nil fields are null.
type Settings struct {
	Model, Effort, Cwd, GitBranch, PermissionMode *string
	// Provider is whose Model is (OpenCode, which has one name from several);
	// left out when the transcript doesn't say.
	Provider *string
	ContextTokens                                 *float64
}

// JS is the settings as res.json writes them; models, when set, is the
// `{...settings, models}` the chat route adds.
func (s *Settings) JS(models any) *jsonx.Object {
	o := jsonx.NewObject()
	str := func(k string, v *string) {
		if v == nil {
			o.Set(k, nil)
		} else {
			o.Set(k, *v)
		}
	}
	str("model", s.Model)
	str("effort", s.Effort)
	str("cwd", s.Cwd)
	str("gitBranch", s.GitBranch)
	str("permissionMode", s.PermissionMode)
	if s.ContextTokens == nil {
		o.Set("contextTokens", nil)
	} else {
		o.Set("contextTokens", *s.ContextTokens)
	}
	if s.Provider != nil {
		o.Set("modelProvider", *s.Provider)
	}
	if models != nil {
		o.Set("models", models)
	}
	return o
}

// ReadAgentSettings is readAgentSettings, for tests.
func ReadAgentSettings(buf []byte) (s *Settings, err error) {
	defer guard(&err)
	return readAgentSettings(buf), nil
}

func tokenCount(v any) float64 {
	if f, ok := v.(float64); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0 {
		return f
	}
	return 0
}

func ptr(s string) *string { return &s }

// readAgentSettings walks the lines from the newest: the latest main-chain
// reply names the model and effort, unless a `/model` or `/effort` came
// after it; its usage is how full the context is. The newest record with a
// cwd names the folder and branch, the newest permission-mode record the
// permission mode. Only lines that can hold a field still unknown are parsed.
func readAgentSettings(buf []byte) *Settings {
	out := &Settings{}
	contextKnown, permissionKnown := false, false
	// A switch to a model with no level says so: an older one isn't looked for.
	noEffort := false
	end := len(buf)
	done := func() bool {
		return out.Model != nil && (out.Effort != nil || noEffort) && out.Cwd != nil && permissionKnown && contextKnown
	}
	for end > 0 && !done() {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		line := decode(buf[start:end])
		if start > 0 {
			end = start - 1
		} else {
			end = 0
		}
		modelOrEffort := out.Model == nil || (out.Effort == nil && !noEffort)
		wanted := (modelOrEffort && (strings.Contains(line, "<local-command-stdout>") || strings.Contains(line, `"model_switched"`))) ||
			((modelOrEffort || !contextKnown) && strings.Contains(line, `"type":"assistant"`)) ||
			(!contextKnown && strings.Contains(line, `"compact_boundary"`)) ||
			(out.Cwd == nil && strings.Contains(line, `"cwd"`)) ||
			(!permissionKnown && strings.Contains(line, `"permissionMode"`))
		if !wanted {
			continue
		}
		e, ok := parseJSONString(line)
		if !ok || !truthy(e) || !isObj(e) || truthy(get(e, "isSidechain")) {
			continue
		}
		if s, ok := get(e, "cwd").(string); out.Cwd == nil && ok && s != "" {
			out.Cwd = ptr(s)
			out.GitBranch = nil
			if b, ok := get(e, "gitBranch").(string); ok && b != "" {
				out.GitBranch = ptr(b)
			}
		}
		typ := get(e, "type")
		if pm, ok := get(e, "permissionMode").(string); !permissionKnown && (typ == "permission-mode" || typ == "user") && ok && pm != "" {
			out.PermissionMode = ptr(pm)
			permissionKnown = true
		}
		if typ == "system" && is(e, "subtype", "compact_boundary") {
			contextKnown = true
		}
		provider, _ := get(e, "provider").(string)
		if typ == "system" && is(e, "subtype", "model_switched") { // OpenCode's (ocEmit.switched)
			if m, ok := get(e, "model").(string); out.Model == nil && ok && m != "" {
				out.Model, out.Provider = ptr(m), ptr(provider)
			}
			if ef, _ := get(e, "effort").(string); out.Effort == nil && !noEffort {
				if noEffort = ef == ""; !noEffort {
					out.Effort = ptr(jsLower(ef))
				}
			}
			continue
		}
		if typ == "assistant" {
			msg := get(e, "message")
			m, real := get(msg, "model").(string)
			real = real && m != "" && !strings.HasPrefix(m, "<")
			if out.Model == nil && real {
				out.Model = ptr(m)
				if provider != "" {
					out.Provider = ptr(provider)
				}
			}
			if ef, ok := get(e, "effort").(string); out.Effort == nil && !noEffort && ok && ef != "" {
				out.Effort = ptr(jsLower(ef))
			}
			if u := get(msg, "usage"); !contextKnown && real && truthy(u) && isObj(u) {
				tokens := tokenCount(get(u, "input_tokens")) + tokenCount(get(u, "cache_read_input_tokens")) + tokenCount(get(u, "cache_creation_input_tokens"))
				if math.IsInf(tokens, 0) {
					unsure() // JSON writes Infinity as null
					tokens = 0
				}
				if tokens > 0 {
					out.ContextTokens = &tokens
					contextKnown = true
				}
			}
			continue
		}
		// Claude Code 2.1 writes a command's output as a local_command system
		// record; earlier ones as a user record.
		var text string
		var has bool
		if typ == "user" {
			text, has = get(get(e, "message"), "content").(string)
		} else if typ == "system" {
			text, has = get(e, "content").(string)
		}
		if !has {
			continue
		}
		if out.Model == nil {
			if m := reSetModel.FindStringSubmatchIndex(text); m != nil {
				if m[2] >= 0 {
					out.Model = ptr(text[m[2]:m[3]])
				} else {
					out.Model = ptr(text[m[4]:m[5]])
				}
			}
		}
		if out.Effort == nil && !noEffort {
			if m := reSetEffort.FindStringSubmatch(text); m != nil {
				out.Effort = ptr(strings.ToLower(m[1]))
			}
		}
	}
	return out
}

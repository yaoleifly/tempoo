package providers

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/modelcaps"
)

// G355: opencode-go-provider.ts's URL resolver, protocol pick and catalog
// parse, for the model fetch and provider create / update.

const (
	// OpenCodeGoBaseURL is OPENCODE_GO_BASE_URL.
	OpenCodeGoBaseURL = "https://opencode.ai/inference/go/v1"
	// OpenCodeGoUserAgent is OPENCODE_GO_USER_AGENT.
	OpenCodeGoUserAgent = "Alma-Desktop/1.0"
)

// legacyOpenCodeBaseURLs are endpoints older configs still carry.
var legacyOpenCodeBaseURLs = map[string]bool{
	"https://opencode.ai/zen/go/v1":    true,
	"https://opencode.ai/zen/v1":       true,
	"https://opencode.ai/inference/v1": true,
}

var (
	openCodeAnthropicRE = []*lazyre.Regexp{lazyre.New(`(?i)^minimax-`), lazyre.New(`(?i)^qwen`), lazyre.New(`(?i)^claude-`)}
	openCodeResponsesRE = []*lazyre.Regexp{lazyre.New(`(?i)^muse-spark`), lazyre.New(`(?i)^grok-`), lazyre.New(`(?i)^gpt-`)}
	openCodeGoogleRE    = lazyre.New(`(?i)^gemini-`)
)

// OpenCodeGoBase is resolveOpenCodeGoBaseURL: trimmed, trailing slashes
// dropped, an empty or legacy URL mapped to the Go endpoint.
func OpenCodeGoBase(baseURL string) string {
	n := trailingSlashes.ReplaceAllString(jsonx.TrimJS(baseURL), "")
	if n == "" || legacyOpenCodeBaseURLs[n] {
		return OpenCodeGoBaseURL
	}
	return n
}

func anyRE(res []*lazyre.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// OpenCodeGoFamilyFormat is resolveOpenCodeGoApiFormat without metadata.
func OpenCodeGoFamilyFormat(modelID string) string {
	switch {
	case anyRE(openCodeAnthropicRE, modelID):
		return "anthropic"
	case anyRE(openCodeResponsesRE, modelID):
		return "openai-responses"
	case openCodeGoogleRE.MatchString(modelID):
		return "google"
	}
	return "openai-chat"
}

// dottedCapitalI is U+0130, which toLowerCase turns into an i and a
// combining dot (two characters), Go's ToLower into a bare i.
var dottedCapitalI = string(rune(0x130))
var iWithDot = string([]rune{'i', 0x307})

// jsLower is String.prototype.toLowerCase for the substring checks below.
func jsLower(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, dottedCapitalI, iWithDot))
}

// openCodeGoHint is transportHint: the model's protocol fields that are
// strings, joined by a space, lower-cased.
func openCodeGoHint(m *jsonx.Object) string {
	prov, _ := jsonx.AsObject(m.Val("provider"))
	api, _ := jsonx.AsObject(m.Val("api"))
	vals := []any{m.Val("apiFormat"), m.Val("api_format"), m.Val("endpoint"), m.Val("npm"), m.Val("api")}
	if prov != nil {
		vals = append(vals, prov.Val("npm"), prov.Val("api"))
	} else {
		vals = append(vals, nil, nil)
	}
	if api != nil {
		vals = append(vals, api.Val("npm"), api.Val("url"))
	}
	var parts []string
	for _, v := range vals {
		if s, ok := v.(string); ok {
			parts = append(parts, s)
		}
	}
	return jsLower(strings.Join(parts, " "))
}

// openCodeGoCatalogFormat is resolveOpenCodeGoApiFormat(id, model).
func openCodeGoCatalogFormat(id string, m *jsonx.Object) string {
	hint := openCodeGoHint(m)
	switch {
	case strings.Contains(hint, "anthropic") || strings.Contains(hint, "/messages"):
		return "anthropic"
	case strings.Contains(hint, "openai-compatible") || strings.Contains(hint, "chat/completions"):
		return "openai-chat"
	case strings.Contains(hint, "@ai-sdk/google") || strings.Contains(hint, "generatecontent"):
		return "google"
	case strings.Contains(hint, "@ai-sdk/openai") || strings.Contains(hint, "/responses"):
		return "openai-responses"
	}
	return OpenCodeGoFamilyFormat(id)
}

// ocgModel is OpenCodeGoCatalogModel; nil numbers and flags are undefined.
type ocgModel struct {
	id, name, description, apiFormat   string
	contextWindow, maxOutputTokens     any
	vision, reasoning, functionCalling any
}

func optString(v any) string {
	s, _ := v.(string)
	return jsonx.TrimJS(s)
}

func optNumber(v any) any {
	if f, ok := v.(float64); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0 {
		return f
	}
	return nil
}

func optBool(v any) any {
	if b, ok := v.(bool); ok {
		return b
	}
	return nil
}

// firstOf is a ?? chain over the optional* results (nil = undefined).
func firstOf(vs ...any) any {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

func firstString(vs ...any) string {
	for _, v := range vs {
		if s := optString(v); s != "" {
			return s
		}
	}
	return ""
}

// parseOpenCodeGoModels is parseOpenCodeGoModels: a bare array, data or
// models; entries without an id or seen before are skipped.
func parseOpenCodeGoModels(payload any) []ocgModel {
	raw, isArr := payload.([]any)
	if !isArr {
		if root, ok := jsonx.AsObject(payload); ok {
			if d, ok := root.Val("data").([]any); ok {
				raw = d
			} else if d, ok := root.Val("models").([]any); ok {
				raw = d
			}
		}
	}
	var out []ocgModel
	seen := map[string]bool{}
	for _, e := range raw {
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		id := firstString(m.Val("id"), m.Val("model_id"), m.Val("modelId"))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		limit, _ := jsonx.AsObject(m.Val("limit"))
		caps, _ := jsonx.AsObject(m.Val("capabilities"))
		mods, _ := jsonx.AsObject(m.Val("modalities"))
		val := func(o *jsonx.Object, k string) any {
			if o == nil {
				return nil
			}
			return o.Val(k)
		}
		var vision any
		if in, ok := val(mods, "input").([]any); ok {
			for _, x := range in {
				if x == "image" {
					vision = true
					break
				}
			}
		}
		name := firstString(m.Val("name"), m.Val("display_name"), m.Val("displayName"))
		if name == "" {
			name = id
		}
		out = append(out, ocgModel{
			id:              id,
			name:            name,
			description:     optString(m.Val("description")),
			apiFormat:       openCodeGoCatalogFormat(id, m),
			contextWindow:   firstOf(optNumber(val(limit, "context")), optNumber(m.Val("context_length")), optNumber(m.Val("contextWindow"))),
			maxOutputTokens: firstOf(optNumber(val(limit, "output")), optNumber(m.Val("max_output_tokens")), optNumber(m.Val("maxOutputTokens"))),
			vision:          firstOf(optBool(m.Val("attachment")), optBool(val(caps, "vision")), vision),
			reasoning:       firstOf(optBool(m.Val("reasoning")), optBool(val(caps, "reasoning"))),
			functionCalling: firstOf(optBool(m.Val("tool_call")), optBool(m.Val("toolCall")), optBool(val(caps, "functionCalling"))),
		})
	}
	return out
}

// capTypeFor is the capability lookup's provider type: an opencode-go
// model is looked up as anthropic or custom by its protocol.
func capTypeFor(typ string, apiFormat any) string {
	if typ != "opencode-go" {
		return typ
	}
	if apiFormat == "anthropic" {
		return "anthropic"
	}
	return "custom"
}

// fetchOpenCodeGo is fetchProviderModels' opencode-go case.
func (s *Service) fetchOpenCodeGo(ctx context.Context, row *jsonx.Object, apiKey, baseURL string) ([]fetched, string, *early, error) {
	id, _ := row.Val("id").(string)
	h := append(bearer(apiKey), header{"x-opencode-session", "alma-provider-models-" + id}, header{"user-agent", OpenCodeGoUserAgent})
	res, err := s.get(ctx, OpenCodeGoBase(baseURL)+"/models", h)
	if err != nil {
		// No try here: the handler's outer catch answers.
		var t *thrown
		if errors.As(err, &t) && t.known {
			return nil, "", &early{500, errorBody("Failed to fetch provider models: " + t.msg)}, nil
		}
		return nil, "", nil, errDefer
	}
	if !res.ok() {
		o := errorBody("Failed to fetch OpenCode Go models: " + strconv.Itoa(res.Status) + " " + res.StatusText)
		o.Set("details", res.text())
		return nil, "", &early{res.Status, o}, nil
	}
	data, ok := res.json()
	if !ok {
		return nil, "", nil, errDefer // the SyntaxError's V8 message
	}
	catalog := parseOpenCodeGoModels(data)
	if len(catalog) == 0 {
		return nil, "", &early{502, errorBody("OpenCode Go returned an empty or unsupported model catalog")}, nil
	}
	ops := make([]modelcaps.Op, len(catalog))
	for i, m := range catalog {
		ops[i] = modelcaps.Op{Fn: "forApi", ModelID: m.id, ProviderType: capTypeFor("opencode-go", m.apiFormat)}
	}
	caps, err := s.caps(ctx, false, ops)
	if err != nil {
		return nil, "", nil, err
	}
	out := make([]fetched, len(catalog))
	for i, m := range catalog {
		c := caps[i].Clone()
		c.Set("streaming", true)
		for _, kv := range []struct {
			k string
			v any
		}{{"contextWindow", m.contextWindow}, {"maxOutputTokens", m.maxOutputTokens}, {"vision", m.vision}, {"reasoning", m.reasoning}, {"functionCalling", m.functionCalling}} {
			if kv.v != nil {
				c.Set(kv.k, kv.v)
			}
		}
		out[i] = fetched{id: m.id, name: m.name, caps: c, apiFormat: m.apiFormat, description: m.description}
	}
	return out, "", nil, nil
}

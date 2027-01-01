package providers

import (
	"crypto/rand"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// maxEffortModel is MAX_EFFORT_MODEL_PATTERN (electron/reasoning-levels.ts).
var maxEffortModel = lazyre.New(`(?i)(?:^|/)gpt-(?:5\.(?:[6-9]|\d{2,})|[6-9]|\d{2,})(?:[.\-_]|$)`)

// inferReasoningLevels is inferReasoningLevels: nil when none.
func inferReasoningLevels(modelID string) []any {
	if modelID == "" || !maxEffortModel.MatchString(jsonx.TrimJS(modelID)) {
		return nil
	}
	return []any{"low", "medium", "high", "xhigh", "max"}
}

// HasInferredReasoningLevels reports MAX_EFFORT_MODEL_PATTERN (gpt-5.6+, gpt-6+).
func HasInferredReasoningLevels(modelID string) bool { return inferReasoningLevels(modelID) != nil }

// deepseekLevels is [...DEEPSEEK_REASONING_LEVELS].
func deepseekLevels() []any { return []any{"low", "high", "max"} }

var knownLevels = []string{"low", "medium", "high", "xhigh", "max", "persistent"}

// positive is gateway-model-hints' positive(): the first finite number > 0.
func positive(vals ...any) (float64, bool) {
	for _, v := range vals {
		if f, ok := v.(float64); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0 {
			return f, true
		}
	}
	return 0, false
}

// levelsOf is gateway-model-hints' levelsOf.
func levelsOf(raw any) []any {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	listed := map[string]bool{}
	for _, l := range arr {
		switch x := l.(type) {
		case string:
			listed[x] = true
		case *jsonx.Object:
			if s, ok := x.Val("effort").(string); ok {
				listed[s] = true
			}
		}
	}
	var out []any
	for _, l := range knownLevels {
		if listed[l] {
			out = append(out, l)
		}
	}
	return out
}

// nullish is JS `v ?? fallback`'s test (JSON null and absent both are).
func nullish(o *jsonx.Object, k string) any { return o.Val(k) }

// tiersOf is gateway-model-hints.ts tiersOf: ["priority"] or
// [{"id":"priority"}, …], deduplicated, in order.
func tiersOf(raw any) []any {
	xs, _ := raw.([]any)
	var out []any
	seen := map[string]bool{}
	for _, x := range xs {
		id, _ := x.(string)
		if o, ok := jsonx.AsObject(x); ok {
			id, _ = o.Val("id").(string)
		}
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// IsMagpieProvider is gateway-model-hints.ts isMagpieProvider: Magpie's
// card (id "magpie"), its local gateway, or a Magpie gateway key.
func IsMagpieProvider(id any, apiKey, baseURL string) bool {
	return id == "magpie" || AtMagpieGateway(baseURL) || strings.HasPrefix(strings.TrimSpace(apiKey), "sk-magpie-")
}

// IsMagpieProviderRow is IsMagpieProvider for a provider row.
func IsMagpieProviderRow(row *jsonx.Object) bool {
	if row == nil {
		return false
	}
	apiKey, _ := row.Val("apiKey").(string)
	baseURL, _ := row.Val("baseURL").(string)
	return IsMagpieProvider(row.Val("id"), apiKey, baseURL)
}

// isMagpieItem is gateway-model-hints.ts isMagpieItem: an item of
// Magpie's /v1/models, wherever it runs, carries Magpie's label fields.
func isMagpieItem(m *jsonx.Object) bool {
	_, by := m.Val("magpie_by").(string)
	_, label := m.Val("magpie_label").(string)
	return by || label
}

// gatewayModelName picks the display name a gateway attaches to a /models item
// (Magpie's magpie_label, else name / display_name / displayName differing
// from fallbackID), falling back to fallbackID (Discord: xinmm).
func gatewayModelName(m *jsonx.Object, fallbackID string) string {
	if m == nil {
		return fallbackID
	}
	if v, ok := m.Val("magpie_label").(string); ok {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	for _, k := range []string{"name", "display_name", "displayName"} {
		if v, ok := m.Val(k).(string); ok {
			if s := strings.TrimSpace(v); s != "" && s != fallbackID {
				return s
			}
		}
	}
	return fallbackID
}

// saysTakesTools is gateway-model-hints.ts saysTakesTools: models.dev's
// tool_call or OpenRouter's supported_parameters holding "tools".
func saysTakesTools(m *jsonx.Object) bool {
	if m.Val("tool_call") == true {
		return true
	}
	ps, _ := m.Val("supported_parameters").([]any)
	for _, p := range ps {
		if p == "tools" {
			return true
		}
	}
	return false
}

// takesImages is gateway-model-hints.ts inputModalities(m)?.includes('image').
func takesImages(m *jsonx.Object) bool {
	var in any
	if mod, ok := jsonx.AsObject(m.Val("modalities")); ok {
		in = mod.Val("input")
	}
	if in == nil {
		in = m.Val("input_modalities")
	}
	xs, _ := in.([]any)
	for _, x := range xs {
		if x == "image" {
			return true
		}
	}
	return false
}

// magpieToolAndVisionHints is gateway-model-hints.ts
// magpieToolAndVisionHints: a Magpie chat model (a routing group such as
// group/hydrogen, unknown to models.dev) takes native tools unless its item
// says tool_call: false or a known false stands with no claim from Magpie,
// and sees images when its input modalities hold image (X: @iamforu_).
func magpieToolAndVisionHints(base, m *jsonx.Object) *jsonx.Object {
	if drawsImages(m) || embeds(m) || base.Val("imageOutput") == true {
		return base
	}
	out := base
	_, hasFC := base.Get("functionCalling")
	if saysTakesTools(m) || (m.Val("tool_call") != false && !hasFC) {
		out = out.Clone()
		out.Set("functionCalling", true)
		out.Delete("functionCallingViaXml")
	}
	if takesImages(m) {
		if out == base {
			out = out.Clone()
		}
		out.Set("vision", true)
	}
	return out
}

// applyGatewayModelHints is electron/gateway-model-hints.ts for an object
// item; magpie is its opts.magpie (the provider is Magpie).
func applyGatewayModelHints(base *jsonx.Object, item *jsonx.Object, magpie bool) *jsonx.Object {
	if item == nil {
		return base
	}
	if magpie || isMagpieItem(item) {
		base = magpieToolAndVisionHints(base, item)
	}
	raw := nullish(item, "supported_reasoning_levels")
	if raw == nil {
		raw = item.Val("reasoning_levels")
	}
	levels := levelsOf(raw)
	reasoning := base.Val("reasoning") == true || item.Val("reasoning") == true || item.Val("supports_reasoning") == true || len(levels) > 0
	cw, hasCW := positive(item.Val("context_window"), item.Val("context_length"), item.Val("max_input_tokens"), item.Val("max_context_length"))
	mo, hasMO := positive(item.Val("max_output_tokens"), item.Val("max_completion_tokens"))
	out := base.Clone()
	if reasoning {
		out.Set("reasoning", true)
	}
	if len(levels) > 0 {
		out.Set("reasoningLevels", levels)
	}
	if hasCW {
		out.Set("contextWindow", cw)
	}
	if hasMO {
		out.Set("maxOutputTokens", mo)
	}
	if tiers := tiersOf(item.Val("service_tiers")); len(tiers) > 0 {
		out.Set("serviceTiers", tiers)
	}
	// An image model is sent to /images/generations, not chat.
	if drawsImages(item) {
		out.Set("imageOutput", true)
	}
	// One that embeds is sent to /embeddings: memory picks from these.
	if embeds(item) {
		out.Set("embedding", true)
	}
	return out
}

// MagpieDrawersHeader is gateway-model-hints.ts MAGPIE_DRAWERS_HEADER:
// Magpie lists the image models it draws with (gpt-image-*, seedream, …)
// only to a client that asks with it, as "kind": "image" items.
const MagpieDrawersHeader = "X-Magpie-Drawers"

// gatewayListHeaders is gateway-model-hints.ts gatewayListHeaders: the
// extra headers a /models fetch sends to a provider that is Magpie (here,
// or another one's gateway key).
func gatewayListHeaders(row *jsonx.Object, apiKey, baseURL string) []header {
	if IsMagpieProvider(row.Val("id"), apiKey, baseURL) {
		return []header{{MagpieDrawersHeader, "1"}}
	}
	return nil
}

// drawsImages is gateway-model-hints.ts drawsImages: Magpie's
// "kind": "image", or output modalities holding image.
func drawsImages(m *jsonx.Object) bool {
	if m.Val("kind") == "image" {
		return true
	}
	var out any
	if mod, ok := jsonx.AsObject(m.Val("modalities")); ok {
		out = mod.Val("output")
	}
	if out == nil {
		out = m.Val("output_modalities")
	}
	xs, _ := out.([]any)
	for _, x := range xs {
		if x == "image" {
			return true
		}
	}
	return false
}

// generateID is databaseService.generateId(): base-36 milliseconds plus
// the base-36 digits of a random fraction.
func generateID() string {
	var sb strings.Builder
	sb.WriteString(strconv.FormatInt(time.Now().UnixMilli(), 36))
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	for i := 0; i < 11; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			sb.WriteByte('0')
			continue
		}
		sb.WriteByte(digits[n.Int64()])
	}
	return sb.String()
}

// timestamp is new Date().toISOString().
func timestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// hasStoredCaps is `storedCaps && Object.keys(storedCaps).length > 0`.
func hasStoredCaps(v any) bool {
	switch x := v.(type) {
	case *jsonx.Object:
		return x != nil && x.Len() > 0
	case []any:
		return len(x) > 0
	case string:
		return x != ""
	}
	return false
}

// propOf is `v?.[k]` for a JSON value: only objects have the keys this
// package reads (strings and arrays have none of them).
func propOf(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

// copyIfPresent sets dst[k] = src[k] when src has k (`{ k: src?.k }` with
// the undefined dropped by JSON).
func copyIfPresent(dst, src *jsonx.Object, k string) {
	if src == nil {
		return
	}
	if v, ok := src.Get(k); ok {
		dst.Set(k, v)
	}
}

// isASCII reports whether s has only ASCII bytes.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// openAIOwnModel is gateway-model-hints.ts OPENAI_OWN_MODEL.
var openAIOwnModel = lazyre.New(`^(gpt-|o\d|chatgpt-|chat-latest|codex-)`)

// GatewayModelAPIFormat is gateway-model-hints.ts gatewayModelApiFormat:
// "openai-responses" for a gateway item whose native_endpoints (Magpie's:
// the APIs a request passes straight through on) hold Responses and not
// chat, or both for an OpenAI model; "" for the provider's own format
// (X: @NotForPenny). A Magpie item without them (a routing group, or any
// model told to a gateway key) goes by its name (X: @fuer9981); magpie is
// whether the provider is Magpie, for an item without its label fields.
func GatewayModelAPIFormat(item *jsonx.Object, magpie bool) string {
	if item == nil {
		return ""
	}
	id, _ := item.Val("id").(string)
	bare := strings.ToLower(id[strings.LastIndex(id, "/")+1:])
	openAIs := openAIOwnModel.MatchString(bare) && !strings.HasPrefix(bare, "gpt-oss")
	if !item.Has("native_endpoints") && (magpie || isMagpieItem(item)) {
		if kind, told := item.Get("kind"); told && kind != "chat" {
			return ""
		}
		drawsOnly := strings.HasPrefix(bare, "gpt-image") || strings.HasPrefix(bare, "chatgpt-image")
		if openAIs && !drawsOnly {
			return "openai-responses"
		}
		return ""
	}
	arr, _ := item.Val("native_endpoints").([]any)
	takes := func(path string) bool {
		for _, e := range arr {
			if s, ok := e.(string); ok && strings.HasSuffix(strings.TrimRight(s, "/"), path) {
				return true
			}
		}
		return false
	}
	if !takes("/responses") {
		return ""
	}
	if !takes("/chat/completions") {
		return "openai-responses"
	}
	if openAIs {
		return "openai-responses"
	}
	return ""
}

// CustomAPIFormat is gateway-model-hints.ts resolveCustomApiFormat: a
// custom provider's API for one model, apiFormat || (isResponseAPI ?
// 'openai-responses' : 'openai-chat'), raised from chat to Responses for a
// model stored with apiFormat "openai-responses" (GatewayModelAPIFormat).
// availableModels is the parsed list ([]any of objects) or its JSON text.
func CustomAPIFormat(apiFormat string, isResponseAPI bool, availableModels any, modelID string) string {
	format := apiFormat
	if format == "" {
		format = "openai-chat"
		if isResponseAPI {
			format = "openai-responses"
		}
	}
	if format != "openai-chat" {
		return format
	}
	if raw, ok := availableModels.(string); ok {
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return format
		}
		availableModels = v
	}
	list, _ := availableModels.([]any)
	for _, e := range list {
		if m, ok := jsonx.AsObject(e); ok && m.Val("id") == modelID {
			if m.Val("apiFormat") == "openai-responses" {
				return "openai-responses"
			}
			return format
		}
	}
	return format
}

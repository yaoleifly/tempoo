package turns

// go-bridge(turnprovideropts): the providerOptions a chat turn sends, the
// reasoning effort it runs at and whether native context management is on
// (electron/turn-provider-options.ts computeTurnProviderOptions, the
// "Build provider options based on provider type" block of
// prepareTurnRequest, with reasoning-provider-options.ts,
// native-context-management.ts, effective-reasoning-effort.ts,
// shared/lib/reasoningLevelSnap.ts and buildDeepSeekProviderOptions). Node
// POSTs TurnProviderOptionsRequest to ProviderOptionsPath and gets
// {"result": ...} or {"fallback": reason}: a non-ASCII model id (JS case
// mapping and regexps differ from Go's there), a user providerOptions that
// is a non-empty string or array or has a top-level "__proto__" key, and
// an availableModels Node would throw on stay in Node.

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	ProviderOptionsPath = "/__alma_go/turn/provider-options"
	ProviderOptionsEnv  = "ALMA_GO_TURN_PROVIDER_OPTIONS_URL"
)

// ProviderOptionsChildEnv points the Node child at ProviderOptionsPath;
// ALMA_NODE_TURN_PROVIDER_OPTIONS=1 keeps it in Node.
func ProviderOptionsChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, ProviderOptionsEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_PROVIDER_OPTIONS") != "1" {
		out = append(out, ProviderOptionsEnv+"="+url)
	}
	return out
}

// cacheKey is the prompt cache key: PromptCacheKey, else the thread's id.
func (req *TurnProviderOptionsRequest) cacheKey() string {
	if req.PromptCacheKey != "" {
		return req.PromptCacheKey
	}
	return req.ThreadID
}

// TurnProviderOptionsRequest is the bridge body.
type TurnProviderOptionsRequest struct {
	ThreadID string `json:"threadId"`
	// PromptCacheKey is the prompt cache key when not ThreadID: a branch's
	// is its root source's (Discord: Kayphoon).
	PromptCacheKey         string `json:"promptCacheKey,omitempty"`
	ProviderID             string `json:"providerId"`
	ModelID                string `json:"modelId"`
	IsPluginProvider       bool   `json:"isPluginProvider"`
	PluginSdkType          string `json:"pluginSdkType"`
	PluginUsesResponsesAPI bool   `json:"pluginUsesResponsesAPI"`
	Provider               *struct {
		Type            string          `json:"type"`
		BaseURL         string          `json:"baseURL"`
		APIFormat       string          `json:"apiFormat"`
		IsResponseAPI   bool            `json:"isResponseAPI"`
		Name            *string         `json:"name"`
		AvailableModels json.RawMessage `json:"availableModels"`
	} `json:"provider"`
	ModelSupportsReasoning   bool `json:"modelSupportsReasoning"`
	ModelSupportsImageOutput bool `json:"modelSupportsImageOutput"`
	Reasoning                struct {
		Requested      *string  `json:"requested"`
		ThreadEffort   *string  `json:"threadEffort"`
		ProjectDefault *string  `json:"projectDefault"`
		Levels         []string `json:"levels"`
	} `json:"reasoning"`
	AutoCompact struct {
		Enabled          bool     `json:"enabled"`
		ThresholdPercent float64  `json:"thresholdPercent"`
		ContextWindow    *float64 `json:"contextWindow"`
		MaxOutputTokens  *float64 `json:"maxOutputTokens"`
	} `json:"autoCompact"`
	ImageAspectRatio    json.RawMessage `json:"imageAspectRatio"`
	UserProviderOptions json.RawMessage `json:"userProviderOptions"`
}

var errProviderOptionsNode = errors.New("turnprovideropts: node")

func poIsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func poRaw(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	return jsjson.Decode(raw)
}

func poTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

// poSpread is `{...(v || {})}` for a JSON value.
func poSpread(v any) (*jsjson.Object, error) {
	switch x := v.(type) {
	case *jsjson.Object:
		if x == nil {
			return jsjson.NewObject(), nil
		}
		return x.Clone(), nil
	case []any:
		o := jsjson.NewObject()
		for i, e := range x {
			o.Set(strconv.Itoa(i), e)
		}
		return o, nil
	case string:
		if x != "" {
			return nil, errProviderOptionsNode
		}
	}
	return jsjson.NewObject(), nil
}

// poMerge is `{...(o[key] || {}), ...extra}` stored at key.
func poMerge(o *jsjson.Object, key string, extra *jsjson.Object) error {
	cur, _ := o.Get(key)
	m, err := poSpread(cur)
	if err != nil {
		return err
	}
	for _, k := range extra.Keys() {
		v, _ := extra.Get(k)
		m.Set(k, v)
	}
	o.Set(key, m)
	return nil
}

var reasoningLevelOrder = []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

func poIndex(list []string, s string) int {
	for i, l := range list {
		if l == s {
			return i
		}
	}
	return -1
}

// snapReasoningLevel is shared/lib/reasoningLevelSnap.ts.
func snapReasoningLevel(requested string, levels []string) string {
	var listed []string
	for _, l := range levels {
		if poIndex(reasoningLevelOrder, l) >= 0 {
			listed = append(listed, l)
		}
	}
	want := poIndex(reasoningLevelOrder, requested)
	if len(listed) == 0 || poIndex(listed, requested) >= 0 || want < 0 {
		return requested
	}
	abs := func(n int) int {
		if n < 0 {
			return -n
		}
		return n
	}
	best := listed[0]
	for _, l := range listed {
		d := abs(poIndex(reasoningLevelOrder, l) - want)
		bd := abs(poIndex(reasoningLevelOrder, best) - want)
		if d < bd || (d == bd && poIndex(reasoningLevelOrder, l) > poIndex(reasoningLevelOrder, best)) {
			best = l
		}
	}
	return best
}

// SnapReasoningLevel is snapReasoningLevel for the tool model's least effort.
func SnapReasoningLevel(requested string, levels []string) string {
	return snapReasoningLevel(requested, levels)
}

// ResolveReasoningEffort is resolveReasoningEffort for the turn's prepare
// (G7 4.3 step 3 part 3: openrouter's parallel-tool gate).
func ResolveReasoningEffort(supports bool, requested, threadEffort, projectDefault *string, levels []string) string {
	return resolveReasoningEffort(supports, requested, threadEffort, projectDefault, levels)
}

// resolveReasoningEffort is effective-reasoning-effort.ts.
func resolveReasoningEffort(supports bool, requested, threadEffort, projectDefault *string, levels []string) string {
	if !supports {
		return "off"
	}
	effort := "medium"
	for _, p := range []*string{requested, threadEffort, projectDefault} {
		if p != nil {
			effort = *p
			break
		}
	}
	if effort == "off" || len(levels) == 0 {
		return effort
	}
	return snapReasoningLevel(effort, levels)
}

// saidOff reports whether thinking was turned off for this turn. A model not
// marked as a reasoning one counts only when off was really picked: a gateway
// often doesn't say which of its models think, and nobody having picked
// anything is no wish to stop them.
func saidOff(supports bool, effort string, picks ...*string) bool {
	if supports {
		return effort == "off"
	}
	for _, p := range picks {
		if p != nil {
			return *p == "off"
		}
	}
	return false
}

func thinkingBudget(effort string) float64 {
	switch effort {
	case "low":
		return 4096
	case "medium":
		return 16384
	case "high":
		return 32768
	case "xhigh":
		return 131072
	case "max":
		return 196608
	case "ultra", "persistent":
		return 262144
	}
	return 0
}

func openAIReasoningEffort(effort string) string {
	switch effort {
	case "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return effort
	}
	return ""
}

var geminiVersionRE = lazyre.New(`(?i)(?:^|[/:_-])gemini-(\d+)(?:\.(\d+))?(?:-([a-z]+))?`)

func parseGeminiVersion(modelID string) (major, minor float64, variant string, ok bool) {
	m := geminiVersionRE.FindStringSubmatch(modelID)
	if m == nil {
		return 0, 0, "", false
	}
	major, _ = strconv.ParseFloat(m[1], 64)
	if m[2] != "" {
		minor, _ = strconv.ParseFloat(m[2], 64)
	}
	return major, minor, strings.ToLower(m[3]), true
}

func googleThinkingConfig(modelID, effort string) *jsjson.Object {
	if major, minor, variant, ok := parseGeminiVersion(modelID); ok && major >= 3 {
		level := "high"
		switch effort {
		case "low":
			level = "low"
		case "medium":
			level = "medium"
			if major == 3 && minor == 0 && variant == "pro" {
				level = "high"
			}
		}
		return jsjson.Obj("thinkingLevel", level, "includeThoughts", true)
	}
	return jsjson.Obj("thinkingBudget", thinkingBudget(effort), "includeThoughts", true)
}

var claudeVersionRE = lazyre.New(`(?i)claude-(opus|sonnet|haiku|fable)-(\d+)`)

// parseClaudeVersion is /claude-(opus|sonnet|haiku|fable)-(\d+)(?:[-.](\d{1,2})(?!\d))?/i:
// the greedy major never gives digits back, and the minor is there only
// when one or two digits follow the separator.
func parseClaudeVersion(modelID string) (family string, major, minor float64, ok bool) {
	m := claudeVersionRE.FindStringSubmatchIndex(modelID)
	if m == nil {
		return "", 0, 0, false
	}
	family = strings.ToLower(modelID[m[2]:m[3]])
	major, _ = strconv.ParseFloat(modelID[m[4]:m[5]], 64)
	if e := m[1]; e < len(modelID) && (modelID[e] == '-' || modelID[e] == '.') {
		n := 0
		for e+1+n < len(modelID) && modelID[e+1+n] >= '0' && modelID[e+1+n] <= '9' {
			n++
		}
		if n == 1 || n == 2 {
			minor, _ = strconv.ParseFloat(modelID[e+1:e+1+n], 64)
		}
	}
	return family, major, minor, true
}

func anthropicThinkingOptions(modelID, effort string) *jsjson.Object {
	family, major, minor, ok := parseClaudeVersion(modelID)
	adaptive := ok && (major >= 5 || (major == 4 && minor >= 6 && family != "haiku"))
	if !adaptive {
		return jsjson.Obj("thinking", jsjson.Obj("type", "enabled", "budgetTokens", thinkingBudget(effort)))
	}
	var e string
	switch effort {
	case "low", "medium", "high", "max":
		e = effort
	case "xhigh":
		e = "max"
		if major >= 5 || (major == 4 && minor >= 7) {
			e = "xhigh"
		}
	case "ultra", "persistent":
		e = "max"
	default:
		e = "medium"
	}
	return jsjson.Obj("thinking", jsjson.Obj("type", "adaptive", "display", "summarized"), "effort", e)
}

var forcedResponsesRE = lazyre.New(`^(o1|o3|o4-mini)`)

func forcedResponsesReasoningOptions(modelID string) *jsjson.Object {
	if forcedResponsesRE.MatchString(modelID) || (strings.HasPrefix(modelID, "gpt-5") && !strings.HasPrefix(modelID, "gpt-5-chat")) {
		return jsjson.NewObject()
	}
	return jsjson.Obj("forceReasoning", true, "systemMessageMode", "system")
}

// ForcedResponsesReasoningOptions is getForcedResponsesReasoningOptions.
func ForcedResponsesReasoningOptions(modelID string) *jsjson.Object {
	return forcedResponsesReasoningOptions(modelID)
}

func sendsOpenAIPromptCacheKey(providerType, pluginSdkType, customAPIFormat string) bool {
	if providerType == "openai" || providerType == "copilot" {
		return true
	}
	if providerType == "custom" {
		return customAPIFormat == "openai-responses"
	}
	if providerType == "volcengine" {
		return false
	}
	return pluginSdkType == "openai"
}

func deepSeekProviderOptions(effort string) *jsjson.Object {
	var mapped string
	switch effort {
	case "off", "none":
		return jsjson.Obj("thinking", jsjson.Obj("type", "disabled"))
	case "minimal", "low":
		mapped = "low"
	case "medium", "high", "xhigh":
		mapped = "high"
	case "max", "ultra", "persistent":
		mapped = "max"
	default:
		return nil
	}
	return jsjson.Obj("thinking", jsjson.Obj("type", "enabled"), "reasoningEffort", mapped)
}

var (
	nativeCMOpenAIRE    = lazyre.New(`(?i)^(?:gpt-(?:[6-9]|5\.(?:[2-9]|\d{2,}))(?:\b|-)|o[5-9](?:\b|-))`)
	nativeCMAnthropicRE = lazyre.New(`(?i)claude-(?:fable|mythos)-5|claude-(?:opus|sonnet)-(?:4[-.]6|4[-.]7|4[-.]8|5)(?:\b|-)`)
)

// nativeContextManagement is resolveNativeContextManagement.
func (req *TurnProviderOptionsRequest) nativeContextManagement(providerType string) (key string, threshold float64, opts *jsjson.Object) {
	ac := req.AutoCompact
	if !ac.Enabled || ac.ContextWindow == nil || *ac.ContextWindow == 0 || *ac.ContextWindow <= 0 || req.IsPluginProvider {
		return "", 0, nil
	}
	cw := *ac.ContextWindow
	tp := ac.ThresholdPercent
	if tp == 0 {
		tp = 80
	}
	percent := math.Max(1, math.Min(tp, 95))
	reserve := float64(outputTokenMax)
	if ac.MaxOutputTokens != nil {
		reserve = math.Min(*ac.MaxOutputTokens, outputTokenMax)
	}
	threshold = math.Max(1, math.Floor(math.Min(cw*(percent/100), cw-reserve)))
	baseURL := ""
	if req.Provider != nil {
		baseURL = req.Provider.BaseURL
	}
	switch providerType {
	case "openai":
		if (baseURL == "" || strings.Contains(baseURL, "api.openai.com")) && nativeCMOpenAIRE.MatchString(req.ModelID) {
			return "openai", threshold, jsjson.Obj("contextManagement", []any{jsjson.Obj("type", "compaction", "compactThreshold", threshold)})
		}
	case "anthropic":
		if (baseURL == "" || strings.Contains(baseURL, "api.anthropic.com")) && nativeCMAnthropicRE.MatchString(req.ModelID) {
			return "anthropic", threshold, jsjson.Obj("contextManagement", jsjson.Obj("edits", []any{jsjson.Obj(
				"type", "compact_20260112",
				"trigger", jsjson.Obj("type", "input_tokens", "value", threshold),
				"pauseAfterCompaction", false,
				"instructions", "Preserve the current user objective, completed work, tool results needed to continue, exact files, errors, decisions, and remaining steps.",
			)}))
		}
	}
	return "", 0, nil
}

// openCodeGoAPIFormat is getOpenCodeGoModelApiFormat over Node's parsed
// availableModels; a value Node's find would throw on goes to Node.
func openCodeGoAPIFormat(modelID string, available any) (string, error) {
	stored := ""
	switch x := available.(type) {
	case nil:
	case []any:
		for _, m := range x {
			if m == nil {
				return "", errProviderOptionsNode
			}
			o, ok := m.(*jsjson.Object)
			if !ok {
				continue
			}
			if id, _ := o.Get("id"); id == modelID {
				f, _ := o.Get("apiFormat")
				stored, _ = f.(string)
				break
			}
		}
	default:
		return "", errProviderOptionsNode
	}
	resolved := openCodeGoFamilyFormat(modelID)
	if stored == "openai-chat" && (resolved == "openai-responses" || resolved == "google") {
		return resolved, nil
	}
	if stored == "openai-chat" && openCodeClaudeRE.MatchString(modelID) {
		return "anthropic", nil
	}
	switch stored {
	case "anthropic", "openai-chat", "openai-responses", "google":
		return stored, nil
	}
	return resolved, nil
}

func poLog(msg string, userOptions bool) *jsjson.Object {
	if userOptions {
		return jsjson.Obj("msg", msg, "userOptions", true)
	}
	return jsjson.Obj("msg", msg)
}

var poKnownProviderKeys = map[string]bool{"openai": true, "anthropic": true, "google": true, "openrouter": true, "deepseek": true, "azure": true}

// poResponsesOnly are options only the Responses API has. On a
// chat-completions body they are unknown fields, which strict gateways answer
// with a 400; a user who wants one there has the model's Extra Body.
var poResponsesOnly = map[string]bool{"store": true, "include": true, "reasoningSummary": true, "promptCacheKey": true, "contextManagement": true}

func poChatOptions(o *jsjson.Object) *jsjson.Object {
	out := jsjson.NewObject()
	for _, k := range o.Keys() {
		if !poResponsesOnly[k] {
			v, _ := o.Get(k)
			out.Set(k, v)
		}
	}
	return out
}

// poOwnKey is the options key of a provider served by the OpenAI-compatible
// SDK (the name it is created with), "" for the others.
func poOwnKey(req *TurnProviderOptionsRequest, sdk, ptype, ocgFormat string) string {
	if req.IsPluginProvider {
		if sdk == "openai-compatible" {
			return "plugin-" + req.ProviderID
		}
		return ""
	}
	switch ptype {
	case "custom":
		if req.Provider.APIFormat == "anthropic" || req.Provider.Name == nil {
			return ""
		}
		first, _, _ := strings.Cut(*req.Provider.Name, ".")
		if key := jsTrim(first); key != "__proto__" {
			return key
		}
	case "moonshot", "volcengine", "zai-coding-plan", "ollama":
		return ptype
	case "opencode-go":
		if ocgFormat == "openai-chat" {
			return ptype
		}
	}
	return ""
}

// ComputeProviderOptions is computeTurnProviderOptions.
func ComputeProviderOptions(req *TurnProviderOptionsRequest) (*jsjson.Object, error) {
	modelID := req.ModelID
	if !poIsASCII(modelID) {
		return nil, errProviderOptionsNode
	}
	p := req.Provider
	ptype := ""
	if p != nil {
		ptype = p.Type
	}
	sdk := req.PluginSdkType
	var available any
	if p != nil {
		var err error
		if available, err = poRaw(p.AvailableModels); err != nil {
			return nil, errProviderOptionsNode
		}
	}
	userOptions, err := poRaw(req.UserProviderOptions)
	if err != nil {
		return nil, errProviderOptionsNode
	}
	aspect, err := poRaw(req.ImageAspectRatio)
	if err != nil {
		return nil, errProviderOptionsNode
	}
	var logs []any

	dbType := ptype
	ocgFormat := ""
	if ptype == "opencode-go" {
		if ocgFormat, err = openCodeGoAPIFormat(modelID, available); err != nil {
			return nil, err
		}
		dbType = "custom"
		if ocgFormat == "anthropic" {
			dbType = "anthropic"
		}
	} else if ptype == "kimi-coding-plan" {
		dbType = "anthropic"
	}
	effectiveType := sdk
	if effectiveType == "" {
		effectiveType = dbType
	}
	customAnthropic := !req.IsPluginProvider && ptype == "custom" && p.APIFormat == "anthropic"
	deepSeekResponses := ptype == "deepseek" && supportsDeepSeekResponsesAPI(modelID)

	r := req.Reasoning
	effort := resolveReasoningEffort(req.ModelSupportsReasoning, r.Requested, r.ThreadEffort, r.ProjectDefault, r.Levels)
	enabled := effort != "off"
	reasoning := req.ModelSupportsReasoning
	off := saidOff(reasoning, effort, r.Requested, r.ThreadEffort, r.ProjectDefault)

	po := jsjson.NewObject()
	usesNative := false
	ncmKey, ncmThreshold, ncmOpts := req.nativeContextManagement(effectiveType)

	if ptype == "google" || sdk == "google" {
		g := jsjson.Obj("safetySettings", []any{
			jsjson.Obj("category", "HARM_CATEGORY_HATE_SPEECH", "threshold", "OFF"),
			jsjson.Obj("category", "HARM_CATEGORY_DANGEROUS_CONTENT", "threshold", "OFF"),
			jsjson.Obj("category", "HARM_CATEGORY_HARASSMENT", "threshold", "OFF"),
			jsjson.Obj("category", "HARM_CATEGORY_SEXUALLY_EXPLICIT", "threshold", "OFF"),
		})
		if req.ModelSupportsImageOutput {
			g.Set("responseModalities", []any{"TEXT", "IMAGE"})
			ic := jsjson.Obj("imageSize", "4K")
			if poTruthy(aspect) && aspect != "auto" {
				ic.Set("aspectRatio", aspect)
			}
			g.Set("imageConfig", ic)
		}
		lower := strings.ToLower(modelID)
		thinking := reasoning
		if sdk == "google" && strings.Contains(lower, "claude") {
			thinking = strings.Contains(lower, "thinking")
		}
		if thinking && enabled {
			g.Set("thinkingConfig", googleThinkingConfig(modelID, effort))
		}
		po.Set("google", g)
	}

	if !req.IsPluginProvider && (effectiveType == "anthropic" || customAnthropic) && reasoning && enabled {
		po.Set("anthropic", anthropicThinkingOptions(modelID, effort))
	}

	if ncmKey == "anthropic" {
		if err := poMerge(po, "anthropic", ncmOpts); err != nil {
			return nil, err
		}
		usesNative = true
		logs = append(logs, poLog("[AutoCompact:native] Enabled Anthropic context management at "+jsjson.FormatNumber(ncmThreshold)+" tokens", false))
	}

	if ptype == "openrouter" && reasoning {
		if enabled {
			po.Set("openrouter", jsjson.Obj("reasoning", jsjson.Obj("max_tokens", thinkingBudget(effort))))
		} else {
			po.Set("openrouter", jsjson.Obj("reasoning", jsjson.Obj("exclude", true)))
		}
	}

	if ptype == "deepseek" && reasoning {
		if ds := deepSeekProviderOptions(effort); ds != nil {
			if err := poMerge(po, "deepseek", ds); err != nil {
				return nil, err
			}
		}
	}

	customFormat := ""
	if ptype == "custom" {
		customFormat = p.APIFormat
		if customFormat == "" {
			customFormat = "openai-chat"
			if p.IsResponseAPI {
				customFormat = "openai-responses"
			}
		}
	}
	customOpenAI := ptype == "custom" && (customFormat == "openai-chat" || customFormat == "openai-responses")
	if ptype == "openai" || ptype == "copilot" || sdk == "openai" || customOpenAI {
		oe := openAIReasoningEffort(effort)
		extra := jsjson.NewObject()
		if sendsOpenAIPromptCacheKey(ptype, sdk, customFormat) {
			extra.Set("promptCacheKey", req.cacheKey())
		}
		if oe != "" {
			extra.Set("reasoningEffort", oe)
		}
		if err := poMerge(po, "openai", extra); err != nil {
			return nil, err
		}
		stateless := jsjson.Obj("store", false, "include", []any{"reasoning.encrypted_content"}, "reasoningSummary", "auto")
		if req.IsPluginProvider && sdk == "openai" && req.PluginUsesResponsesAPI {
			_ = poMerge(po, "openai", stateless)
			logs = append(logs, poLog("[ProviderOptions] Set OpenAI Responses API options for plugin: "+req.ProviderID, false))
		}
		if ptype == "openai" {
			_ = poMerge(po, "openai", stateless)
			if ncmKey == "openai" {
				_ = poMerge(po, "openai", ncmOpts)
				usesNative = true
				logs = append(logs, poLog("[AutoCompact:native] Enabled OpenAI Responses context management at "+jsjson.FormatNumber(ncmThreshold)+" tokens", false))
			}
			logs = append(logs, poLog("[ProviderOptions] Set stateless OpenAI Responses API options for model: "+modelID, false))
		}
		if ptype == "copilot" {
			c := jsjson.Obj("store", false)
			if oe != "" {
				c.Set("reasoningEffort", oe)
			}
			if err := poMerge(po, "copilot", c); err != nil {
				return nil, err
			}
			if strings.HasPrefix(modelID, "gpt-5") {
				_ = poMerge(po, "copilot", jsjson.Obj("include", []any{"reasoning.encrypted_content"}, "reasoningSummary", "auto"))
				if len(modelID) > 6 && modelID[5] == '.' && modelID[6] >= '0' && modelID[6] <= '9' {
					_ = poMerge(po, "copilot", jsjson.Obj("textVerbosity", "low"))
				}
			}
			logs = append(logs, poLog("[ProviderOptions] Set Copilot SDK options for model: "+modelID, false))
		}
	}

	if req.IsPluginProvider && sdk == "openai-compatible" && (reasoning || off) {
		if oe := openAIReasoningEffort(effort); oe != "" {
			if err := poMerge(po, "plugin-"+req.ProviderID, jsjson.Obj("reasoningEffort", oe)); err != nil {
				return nil, err
			}
		} else if o := thinkingOffFields(modelID); off && o != nil {
			if err := poMerge(po, "plugin-"+req.ProviderID, o); err != nil {
				return nil, err
			}
		}
	}

	if customOpenAI && p != nil {
		key := ""
		if p.Name != nil {
			first, _, _ := strings.Cut(*p.Name, ".")
			key = jsTrim(first)
		}
		var o *jsjson.Object
		if oe := openAIReasoningEffort(effort); oe != "" {
			o = jsjson.Obj("reasoningEffort", oe)
		} else if off && customFormat == "openai-chat" {
			// Off has to be said: these models think unless told not to.
			o = thinkingOffFields(modelID)
		}
		if key != "" && o != nil {
			if key == "__proto__" {
				return nil, errProviderOptionsNode
			}
			if err := poMerge(po, key, o); err != nil {
				return nil, err
			}
		}
	}

	if ptype == "opencode-go" && effectiveType == "custom" {
		oe := ""
		if reasoning {
			oe = openAIReasoningEffort(effort)
		}
		switch {
		case ocgFormat == "google":
			if reasoning && enabled {
				if err := poMerge(po, "google", jsjson.Obj("thinkingConfig", googleThinkingConfig(modelID, effort))); err != nil {
					return nil, err
				}
			}
		case ocgFormat == "openai-responses":
			o := jsjson.Obj("store", false, "include", []any{"reasoning.encrypted_content"}, "reasoningSummary", "auto", "promptCacheKey", req.cacheKey())
			if oe != "" {
				o.Set("reasoningEffort", oe)
			}
			if err := poMerge(po, "openai", o); err != nil {
				return nil, err
			}
		case reasoning && isOpenCodeGoDeepSeek(modelID):
			// turn-provider-options.ts: DeepSeek behind OpenCode Go takes
			// `thinking` + low/high/max (Discord: Bmj0yp, #860).
			if ds := deepSeekProviderOptions(effort); ds != nil {
				if err := poMerge(po, "opencode-go", ds); err != nil {
					return nil, err
				}
			}
		case oe != "":
			if err := poMerge(po, "opencode-go", jsjson.Obj("reasoningEffort", oe)); err != nil {
				return nil, err
			}
		}
	}

	if ptype == "custom" && (p.APIFormat == "openai-responses" || p.IsResponseAPI) {
		o := jsjson.Obj("store", false)
		if reasoning && openAIReasoningEffort(effort) != "" {
			f := forcedResponsesReasoningOptions(modelID)
			for _, k := range f.Keys() {
				v, _ := f.Get(k)
				o.Set(k, v)
			}
		}
		if err := poMerge(po, "openai", o); err != nil {
			return nil, err
		}
		logs = append(logs, poLog("[ProviderOptions] Set store=false for custom openai-responses provider: "+req.ProviderID, false))
	}

	if ptype == "openai" && reasoning && openAIReasoningEffort(effort) != "" {
		if err := poMerge(po, "openai", forcedResponsesReasoningOptions(modelID)); err != nil {
			return nil, err
		}
	}

	// Off over the Responses API is effort "none" (thinkingoff.go).
	if off && (ptype == "openai" || ptype == "custom" && customFormat == "openai-responses") {
		if o := thinkingOffResponses(modelID); o != nil {
			if err := poMerge(po, "openai", o); err != nil {
				return nil, err
			}
		}
	}

	// The user's providerOptions: `if (x && Object.keys(x).length > 0)`.
	var user *jsjson.Object
	switch x := userOptions.(type) {
	case *jsjson.Object:
		if x != nil && x.Len() > 0 {
			user = x
		}
	case string:
		if x != "" {
			return nil, errProviderOptionsNode
		}
	case []any:
		if len(x) > 0 {
			return nil, errProviderOptionsNode
		}
	}
	if user != nil {
		perKey := func() error {
			for _, k := range user.Keys() {
				if k == "__proto__" {
					return errProviderOptionsNode
				}
				v, _ := user.Get(k)
				if o, ok := v.(*jsjson.Object); ok && o != nil {
					if err := poMerge(po, k, o); err != nil {
						return err
					}
				} else {
					po.Set(k, v)
				}
			}
			return nil
		}
		// The key this provider's own SDK instance reads its options under.
		ownKey := poOwnKey(req, sdk, ptype, ocgFormat)
		userObject := func(key string) *jsjson.Object {
			v, _ := user.Get(key)
			o, _ := v.(*jsjson.Object)
			return o
		}
		nested := ownKey != "" && userObject(ownKey) != nil
		for _, k := range user.Keys() {
			if poKnownProviderKeys[k] {
				nested = true
				break
			}
		}
		if nested {
			if err := perKey(); err != nil {
				return nil, err
			}
			// `{"openai": {...}}` on a provider whose SDK reads another key.
			if o := userObject("openai"); o != nil && ownKey != "" && ownKey != "openai" {
				if err := poMerge(po, ownKey, poChatOptions(o)); err != nil {
					return nil, err
				}
				if own := userObject(ownKey); own != nil {
					if err := poMerge(po, ownKey, own); err != nil {
						return nil, err
					}
				}
			}
			logs = append(logs, poLog("[ProviderOptions] Merged user-configured options (nested format) for model "+modelID+":", true))
		} else {
			target := sdk
			if target == "" {
				target = ptype
			}
			switch target {
			case "custom":
				target = "openai"
				if customAnthropic {
					target = "anthropic"
				}
			case "kimi-coding-plan":
				target = "anthropic"
			case "opencode-go":
				target = ocgFormat
				if ocgFormat == "openai-responses" {
					target = "openai"
				}
			}
			var targets []string
			if poKnownProviderKeys[target] {
				targets = append(targets, target)
				if err := poMerge(po, target, user); err != nil {
					return nil, err
				}
			}
			// An OpenAI-compatible SDK reads its options under the name it was
			// created with, never under "openai": {"thinking": …} on a custom
			// provider never reached the request (Discord: 小布haly).
			if ownKey != "" && !slices.Contains(targets, ownKey) {
				targets = append(targets, ownKey)
				if err := poMerge(po, ownKey, poChatOptions(user)); err != nil {
					return nil, err
				}
			}
			if len(targets) > 0 {
				logs = append(logs, poLog(`[ProviderOptions] Auto-wrapped user options into "`+strings.Join(targets, `" and "`)+`" for model `+modelID+":", true))
			} else {
				if err := perKey(); err != nil {
					return nil, err
				}
				logs = append(logs, poLog("[ProviderOptions] Merged user-configured options (fallback) for model "+modelID+":", true))
			}
		}
	}

	if ncmKey != "" {
		v, _ := po.Get(ncmKey)
		o, _ := v.(*jsjson.Object)
		cm, _ := o.Get("contextManagement")
		usesNative = poTruthy(cm)
	}

	if deepSeekResponses {
		if err := poMerge(po, "openai", jsjson.Obj("store", false)); err != nil {
			return nil, err
		}
	}

	if logs == nil {
		logs = []any{}
	}
	return jsjson.Obj("effort", effort, "providerOptions", po, "usesNativeContextManagement", usesNative, "logs", logs), nil
}

// ServeProviderOptions is the bridge.
func ServeProviderOptions(w http.ResponseWriter, r *http.Request) {
	var req TurnProviderOptionsRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn provider options request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out, err := ComputeProviderOptions(&req)
	if err != nil {
		b, _ := jsjson.Marshal(jsjson.Obj("fallback", err.Error()))
		_, _ = w.Write(b)
		return
	}
	b, err := jsjson.Marshal(jsjson.Obj("result", out))
	if err != nil {
		b, _ = jsjson.Marshal(jsjson.Obj("fallback", "turnprovideropts: encode"))
	}
	_, _ = w.Write(b)
}

// isOpenCodeGoDeepSeek is deepseek-language-model.ts isOpenCodeGoDeepSeek.
func isOpenCodeGoDeepSeek(modelID string) bool {
	id := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(id, "deepseek-")
}

package toolgen

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/turns"
)

// electron/aux-reasoning.ts for the provider types toolgen builds: a short
// tool-model call (tool and skill picks, the memory query rewrite, title,
// slug, branch name) asks for the least reasoning the model allows. A
// reasoning model left at its default (OpenAI thinks at medium) blew the 2 s
// head start on every send (X: @Xezn_w, gpt-6-luna as the tool model).
// Anthropic and Kimi don't think unless asked; moonshot, zai, volcengine and
// ollama get no reasoning control in Node either.

var openAIReasoningPrefix = lazyre.New(`^(o1|o3|o4-mini)`)

// isOpenAIReasoningModelID is isOpenAIReasoningModelId.
func isOpenAIReasoningModelID(modelID string) bool {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if openAIReasoningPrefix.MatchString(id) {
		return true
	}
	if strings.HasPrefix(id, "gpt-5") && !strings.HasPrefix(id, "gpt-5-chat") {
		return true
	}
	return providers.HasInferredReasoningLevels(id)
}

// settings.toolModel.thinking (normalizeAuxThinking), how much a tool-model
// call may think: least (the default) is the minimum the provider can be
// asked for, medium / high that effort where the provider takes one, model
// the model's own default. Gemini 2.5 and DeepSeek, which only turn thinking
// on or off, keep it off at least only (Discord: tangcuyu).
const (
	thinkLeast = "least"
	thinkModel = "model"
)

func normalizeAuxThinking(v string) string {
	if v == "medium" || v == "high" || v == thinkModel {
		return v
	}
	return thinkLeast
}

// toolModelThinking is toolModelThinking: settings.toolModel.thinking,
// least when unset or unreadable.
func toolModelThinking(ctx context.Context, db *sql.DB) string {
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default' LIMIT 1`).Scan(&raw); err != nil {
		return thinkLeast
	}
	var v struct {
		ToolModel struct {
			Thinking any `json:"thinking"`
		} `json:"toolModel"`
	}
	if json.Unmarshal([]byte(raw.String), &v) != nil {
		return thinkLeast
	}
	t, _ := v.ToolModel.Thinking.(string)
	return normalizeAuxThinking(t)
}

// auxEffort is the OpenAI-style effort for thinking: low at least, else the
// chosen level, each snapped to what the model lists.
func auxEffort(thinking string, levels []string) string {
	if thinking == thinkLeast {
		return turns.SnapReasoningLevel("low", levels)
	}
	return turns.SnapReasoningLevel(thinking, levels)
}

// auxReasoningOptions is buildAuxReasoningProviderOptions for typ: nil when
// nothing applies. entry is the stored model (nil when not listed).
func auxReasoningOptions(typ, providerName, modelID string, entry *modelEntry, thinking string) provider.ProviderOptions {
	thinking = normalizeAuxThinking(thinking)
	if thinking == thinkModel {
		return nil
	}
	openAIID := isOpenAIReasoningModelID(modelID)
	stored := entry != nil && entry.reasoning
	if !stored && !openAIID {
		return nil
	}
	var levels []string
	if entry != nil {
		levels = entry.levels
	}
	least := thinking == thinkLeast
	effort := auxEffort(thinking, levels)
	switch typ {
	case "openai":
		if off := turns.ThinkingOffResponses(modelID); least && stored && off != nil {
			return provider.ProviderOptions{"openai": off}
		}
		o := jsjson.Obj("reasoningEffort", effort, "reasoningSummary", nil)
		forced := turns.ForcedResponsesReasoningOptions(modelID)
		for _, k := range forced.Keys() {
			v, _ := forced.Get(k)
			o.Set(k, v)
		}
		return provider.ProviderOptions{"openai": o}
	case "google": // G426
		if tc := auxGoogleThinkingConfig(modelID); tc != nil && least {
			return provider.ProviderOptions{"google": jsjson.Obj("thinkingConfig", tc)}
		}
	case "deepseek": // G426
		if least {
			return provider.ProviderOptions{"deepseek": thinkingOff()}
		}
	case "openrouter": // G425
		// OpenRouter's effort would switch thinking ON for a Claude/Gemini
		// model; only an OpenAI reasoning model (which always thinks) is
		// turned down.
		if openAIID {
			return provider.ProviderOptions{"openrouter": jsjson.Obj("reasoning", jsjson.Obj("effort", effort, "exclude", true))}
		}
	case "custom":
		po := provider.ProviderOptions{"openai": jsjson.Obj("reasoningEffort", effort, "reasoningSummary", nil)}
		own := jsjson.Obj("reasoningEffort", effort)
		if off := turns.ThinkingOffFields(modelID); least && stored && off != nil {
			po["openai"], own = turns.ThinkingOffResponses(modelID), off
		}
		if key := strings.TrimSpace(strings.Split(providerName, ".")[0]); key != "" {
			po[key] = own
		}
		return po
	}
	return nil
}

// addAuxReasoning is addAuxReasoning: aux goes under each key the caller
// left without a reasoning choice, the caller's own fields win.
func addAuxReasoning(po, aux provider.ProviderOptions) provider.ProviderOptions {
	if aux == nil {
		return po
	}
	out := po.Clone()
	if out == nil {
		out = provider.ProviderOptions{}
	}
	for key, val := range aux {
		own := out[key]
		if own != nil && (own.Has("reasoningEffort") || own.Has("reasoning") || own.Has("thinking") || own.Has("thinkingConfig")) {
			continue
		}
		merged := val.Clone()
		if own != nil {
			for _, k := range own.Keys() {
				v, _ := own.Get(k)
				merged.Set(k, v)
			}
		}
		out[key] = merged
	}
	return out
}

// withAuxReasoning is withAuxReasoning.
func withAuxReasoning(m provider.LanguageModel, aux provider.ProviderOptions) provider.LanguageModel {
	if aux == nil {
		return m
	}
	return ai.WrapLanguageModel(ai.WrapLanguageModelOptions{Model: m, Middleware: []ai.LanguageModelMiddleware{{
		TransformParams: func(_ context.Context, _ ai.MiddlewareCallType, p provider.CallOptions, _ provider.LanguageModel) (provider.CallOptions, error) {
			p.ProviderOptions = addAuxReasoning(p.ProviderOptions, aux)
			return p, nil
		},
	}}})
}

// auxGoogleThinkingConfig is auxGoogleThinkingConfig: Gemini 3+ at its
// low floor, 2.5 Flash off (Pro floors at 128), older ids nil.
func auxGoogleThinkingConfig(modelID string) *jsjson.Object {
	major, minor, variant, ok := turns.ParseGeminiVersion(modelID)
	if !ok {
		return nil
	}
	if major >= 3 {
		return jsjson.Obj("thinkingLevel", "low", "includeThoughts", false)
	}
	if major == 2 && minor == 5 {
		budget := 0
		if variant == "pro" {
			budget = 128
		}
		return jsjson.Obj("thinkingBudget", budget, "includeThoughts", false)
	}
	return nil
}

// thinkingOff is buildDeepSeekProviderOptions('off').
func thinkingOff() *jsjson.Object { return jsjson.Obj("thinking", jsjson.Obj("type", "disabled")) }

// openCodeGoAuxReasoning is buildAuxReasoningProviderOptions for an
// opencode-go model (G354), keyed by the format the model is served in.
func openCodeGoAuxReasoning(modelID, availableModels string, entry *modelEntry, thinking string) provider.ProviderOptions {
	thinking = normalizeAuxThinking(thinking)
	if thinking == thinkModel {
		return nil
	}
	least := thinking == thinkLeast
	stored := entry != nil && entry.reasoning
	if !stored && !isOpenAIReasoningModelID(modelID) {
		return nil
	}
	var levels []string
	if entry != nil {
		levels = entry.levels
	}
	effort := auxEffort(thinking, levels)
	po := provider.ProviderOptions{}
	switch format := turns.OpenCodeGoFormat(modelID, availableModels); format {
	case "google":
		if tc := auxGoogleThinkingConfig(modelID); tc != nil && least {
			po["google"] = jsjson.Obj("thinkingConfig", tc)
		}
	case "openai-responses":
		o := jsjson.Obj("reasoningEffort", effort, "reasoningSummary", nil)
		forced := turns.ForcedResponsesReasoningOptions(modelID)
		for _, k := range forced.Keys() {
			v, _ := forced.Get(k)
			o.Set(k, v)
		}
		po["openai"] = o
	case "anthropic":
	default:
		if turns.IsOpenCodeGoDeepSeek(modelID) {
			if least {
				po["opencode-go"] = thinkingOff()
			}
		} else {
			po["opencode-go"] = jsjson.Obj("reasoningEffort", effort)
		}
	}
	if len(po) == 0 {
		return nil
	}
	return po
}

// withThinkingDisabled is aux-thinking-off.ts withThinkingDisabled: the
// call's own thinking choice under key wins.
func withThinkingDisabled(m provider.LanguageModel, key string) provider.LanguageModel {
	return ai.WrapLanguageModel(ai.WrapLanguageModelOptions{Model: m, Middleware: []ai.LanguageModelMiddleware{{
		TransformParams: func(_ context.Context, _ ai.MiddlewareCallType, p provider.CallOptions, _ provider.LanguageModel) (provider.CallOptions, error) {
			own := p.ProviderOptions[key]
			if own != nil && own.Has("thinking") {
				return p, nil
			}
			out := p.ProviderOptions.Clone()
			if out == nil {
				out = provider.ProviderOptions{}
			}
			merged := jsjson.Obj()
			if own != nil {
				merged = own.Clone()
			}
			merged.Set("thinking", jsjson.Obj("type", "disabled"))
			out[key] = merged
			p.ProviderOptions = out
			return p, nil
		},
	}}})
}

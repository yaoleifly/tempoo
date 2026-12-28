package turns

import (
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/providers"
)

// ResponsesModel is a model of the Responses API, or, when the address is a
// local Ollama, the same model in chat form: only there can the request get
// a context that holds it (providers/ollama.go). It keeps the name "openai",
// so the options of the turn still reach it.
func ResponsesModel(s openai.Settings, modelID string) provider.LanguageModel {
	key := ""
	if s.APIKey != nil {
		key = *s.APIKey
	}
	if s.Fetch != nil {
		s.Fetch = RefusedParams(modelID, s.Fetch)
	}
	if !providers.OllamaAt(s.BaseURL, key) {
		return openai.New(s).Responses(modelID)
	}
	return openaicompat.New(openaicompat.Settings{
		Name: "openai", BaseURL: s.BaseURL, APIKey: key, Headers: s.Headers, IncludeUsage: true,
		Fetch: rawStreamUsageFallback(CacheControlFallback(s.Fetch)),
	}).ChatModel(modelID)
}

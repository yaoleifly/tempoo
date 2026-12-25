package turns

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// getAIModel's 'aihubmix' case (aihubmix-language-model.ts): Chat
// Completions, or the Responses API when the provider says so or AIHubMix's
// catalog lists a responses endpoint for the model (Node reads the catalog
// in prepare: TurnPrepareResponse.AihubmixResponses).

const (
	aihubmixOpenAIBaseURL = "https://api.inferera.com/v1"
	aihubmixAppCode       = "OJQA1051"
)

var legacyAihubmixURLs = map[string]bool{"https://aihubmix.com": true, "https://aihubmix.com/v1": true}

// aihubmixBase is resolveAihubmixOpenAIBaseURL.
func aihubmixBase(baseURL string) string {
	n := trailingSlashesRE.ReplaceAllString(strings.TrimSpace(baseURL), "")
	if n == "" || legacyAihubmixURLs[n] {
		return aihubmixOpenAIBaseURL
	}
	return n
}

// aihubmixFetch is getAIModel's aihubmixFetch: APP-Code on every request
// and the 128K-output beta for Claude 3.7. ai-model.ts's (raw) sends no beta.
func aihubmixFetch(fetch providerutils.FetchFunc, modelID string, raw bool) providerutils.FetchFunc {
	if fetch == nil {
		fetch = providerutils.DefaultFetch
	}
	long := !raw && (strings.Contains(modelID, "claude-3-7") || strings.Contains(modelID, "claude-3.7"))
	return func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("APP-Code", aihubmixAppCode)
		if long {
			r.Header.Set("anthropic-beta", "output-128k-2025-02-19")
		}
		return fetch(r)
	}
}

// removeOrphanedToolChoice drops tool_choice when tools is an empty array.
func removeOrphanedToolChoice(body *jsjson.Object) *jsjson.Object {
	tools, ok := body.Get("tools")
	if arr, isArr := tools.([]any); !ok || !isArr || len(arr) != 0 {
		return body
	}
	if tc, ok := body.Get("tool_choice"); ok && jsTruthy(tc) {
		out := body.Clone()
		out.Delete("tool_choice")
		return out
	}
	return body
}

var aihubmixImageURLRE = lazyre.New(`^https?://.*$`)

// aihubmixModel is createAihubmixChatLanguageModel /
// createAihubmixResponsesLanguageModel.
func aihubmixModel(pr typedProvider, modelID string, fetch providerutils.FetchFunc) provider.LanguageModel {
	base := aihubmixBase(pr.BaseURL)
	f := aihubmixFetch(fetch, modelID, pr.AihubmixNoOutput128K)
	headers := map[string]string{"APP-Code": aihubmixAppCode}
	if pr.IsResponseAPI || pr.AihubmixResponses {
		return openai.New(openai.Settings{Name: "aihubmix", APIKey: pr.APIKey, BaseURL: base, Headers: headers, Fetch: f}).Responses(modelID)
	}
	key := ""
	if pr.APIKey != nil {
		key = *pr.APIKey
	}
	return openaicompat.New(openaicompat.Settings{
		Name: "aihubmix", APIKey: key, BaseURL: base, Headers: headers, Fetch: f,
		IncludeUsage: true, SupportsStructuredOutputs: true,
		SupportedURLs: func() map[string][]*regexp.Regexp {
			return map[string][]*regexp.Regexp{"image/*": {aihubmixImageURLRE.Std()}}
		},
		TransformRequestBody: removeOrphanedToolChoice,
	}).ChatModel(modelID)
}

// AihubmixRawModel is ai-model.ts getAIModel's 'aihubmix' case (no 128K
// beta): Responses when the provider says so or AIHubMix's catalog lists a
// responses endpoint for the model (G370).
func AihubmixRawModel(apiKey, baseURL, modelID string, responses bool, fetch providerutils.FetchFunc) provider.LanguageModel {
	return aihubmixModel(typedProvider{Type: "aihubmix", APIKey: &apiKey, BaseURL: baseURL, IsResponseAPI: responses, AihubmixNoOutput128K: true}, modelID, fetch)
}

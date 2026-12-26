package turns

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/ai/anthropic"
	"github.com/yetone/alma/server-go/ai/azure"
	"github.com/yetone/alma/server-go/ai/deepseek"
	"github.com/yetone/alma/server-go/ai/google"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/openrouter"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// typedProvider is what server.ts getAIModel reads from a provider row for
// the B6 provider types.
type typedProvider struct {
	Type          string
	APIKey        *string // nil = DB null (the SDKs then read their env var)
	BaseURL       string
	APIVersion    string
	IsResponseAPI bool
	// opencode-go: the provider's available_models JSON and the session
	// (the thread id; empty gets a fresh one).
	AvailableModels string
	SessionID       string
	// aihubmix: AIHubMix's catalog lists a responses endpoint for the model.
	AihubmixResponses bool
	// google: wrap the fetch in getRawAIModel's thinkingLevel fallback.
	GoogleThinkingLevelFallback bool
	// aihubmix: getRawAIModel's build, without the 128K-output beta header.
	AihubmixNoOutput128K bool
	// claude-subscription: the token owner (nil: Node owns the tokens).
	ClaudeSub ClaudeSubAuth
	// copilot: the account owner (nil: Node owns the accounts) and the
	// provider's account (empty: the first).
	Copilot          CopilotAuth
	CopilotAccountID string
}

// openAICompatDefaults are getAIModel's createOpenAICompatible types: the
// SDK name and the base URL used when the provider has none.
var openAICompatDefaults = map[string]struct{ name, baseURL string }{
	"moonshot":        {"moonshot", "https://api.moonshot.cn/v1"},
	"volcengine":      {"volcengine", "https://ark.cn-beijing.volces.com/api/v3"},
	"zai-coding-plan": {"zai-coding-plan", "https://api.z.ai/api/coding/paas/v4"},
	"ollama":          {"ollama", "http://localhost:11434/v1"},
}

const kimiCodingPlanBaseURL = "https://api.kimi.com/coding/v1"

var (
	azureSchemeRE   = lazyre.New(`^https?://`)
	azureEndpointRE = lazyre.New(`\.openai\.azure\.com.*$`)
)

// azureResourceName is getAIModel's
// baseURL.replace(/^https?:\/\//, "").replace(/\.openai\.azure\.com.*$/, "").
func azureResourceName(baseURL string) string {
	return azureEndpointRE.ReplaceAllString(azureSchemeRE.ReplaceAllString(baseURL, ""), "")
}

// azureTestHostRE matches the contract suite's stand-in Azure resource,
// https://ct-mock-<port>.openai.azure.com.
var azureTestHostRE = lazyre.New(`^ct-mock-(\d+)\.openai\.azure\.com$`)

// azureTestFetch is getAIModel's ALMA_TEST_AZURE_HTTP hook (server.ts
// azureTestFetch): with the env set to 1 (contract.sh sets it for both
// servers) a request to the resource ct-mock-<port> goes to
// http://127.0.0.1:<port> instead, path and query unchanged, so the mock LLM
// serves the URLs createAzure builds for a real resource. fetch otherwise.
func azureTestFetch(fetch providerutils.FetchFunc) providerutils.FetchFunc {
	if os.Getenv("ALMA_TEST_AZURE_HTTP") != "1" {
		return fetch
	}
	if fetch == nil {
		fetch = providerutils.DefaultFetch
	}
	return func(r *http.Request) (*http.Response, error) {
		if m := azureTestHostRE.FindStringSubmatch(r.URL.Hostname()); m != nil {
			r = r.Clone(r.Context())
			u := *r.URL
			u.Scheme, u.Host = "http", "127.0.0.1:"+m[1]
			r.URL, r.Host = &u, u.Host
		}
		return fetch(r)
	}
}

// typedModel is server.ts getAIModel for the provider types B6 admits
// (google, deepseek chat models, azure, openrouter, the OpenAI-compatible
// coding/regional types, kimi-coding-plan, cloudflare-ai-gateway). Node's
// prepare already built its own model, so getAIModel's "Using baseURL" log
// lines are printed there, not here.
func typedModel(pr typedProvider, modelID string, fetch providerutils.FetchFunc, parallelToolCalls *bool) (provider.LanguageModel, error) {
	strKey := ""
	if pr.APIKey != nil {
		strKey = *pr.APIKey
	}
	anthropicModel := func(base string) (provider.LanguageModel, error) {
		s := anthropic.Settings{APIKey: pr.APIKey, Fetch: fetch, Headers: map[string]string{"anthropic-beta": anthropicBetaHeader}}
		if base != "" {
			s.BaseURL = &base
		}
		ap, err := anthropic.New(s)
		if err != nil {
			return nil, err
		}
		return ap.LanguageModel(modelID), nil
	}
	googleModel := func() provider.LanguageModel {
		// createGoogleGenerativeAI({apiKey, baseURL: baseURL || undefined});
		// ai-model.ts's adds wrapFetchWithGoogleThinkingLevelFallback.
		f := fetch
		if pr.GoogleThinkingLevelFallback {
			f = googleThinkingLevelFallback(fetch)
		}
		return google.New(google.Settings{APIKey: pr.APIKey, BaseURL: pr.BaseURL, Fetch: f}).LanguageModel(modelID)
	}
	if d, ok := openAICompatDefaults[pr.Type]; ok {
		base := pr.BaseURL
		if base == "" {
			base = d.baseURL
		}
		key := strKey
		if pr.Type == "ollama" && key == "" {
			key = "ollama" // apiKey || 'ollama'
		}
		return openaicompat.New(openaicompat.Settings{Name: d.name, BaseURL: base, APIKey: key, Fetch: fetch}).ChatModel(modelID), nil
	}
	switch pr.Type {
	case "google":
		return googleModel(), nil
	case "opencode-go":
		return openCodeGoModel(pr, modelID, fetch)
	case "claude-subscription":
		return claudeSubModel(pr, modelID, fetch)
	case "aihubmix":
		return aihubmixModel(pr, modelID, fetch), nil
	case "copilot":
		return copilotModel(pr, modelID, fetch)
	case "kimi-coding-plan":
		base := pr.BaseURL
		if base == "" {
			base = kimiCodingPlanBaseURL
		}
		return anthropicModel(base)
	case "deepseek":
		// createDeepSeekLanguageModel: the Responses branch for the official
		// Responses models (deepseekresponses.go), else createDeepSeek({apiKey,
		// baseURL: baseURL || undefined}), here also sending user images
		// (UserImages), which the SDK drops.
		if supportsDeepSeekResponsesAPI(modelID) {
			return newDeepSeekResponsesModel(pr.APIKey, pr.BaseURL, modelID, fetch), nil
		}
		return deepseek.New(deepseek.Settings{APIKey: pr.APIKey, BaseURL: pr.BaseURL, Fetch: fetch, UserImages: true}).Chat(modelID), nil
	case "openrouter":
		// createOpenRouter({apiKey, baseURL: baseURL || undefined})(modelId, {parallelToolCalls}).
		return openrouter.New(openrouter.Settings{APIKey: pr.APIKey, BaseURL: pr.BaseURL, Fetch: fetch}).
			Chat(modelID, openrouter.ChatSettings{ParallelToolCalls: parallelToolCalls}), nil
	case "azure":
		if pr.BaseURL == "" {
			return nil, fmt.Errorf("Base URL (Azure resource endpoint) is required for Azure provider")
		}
		s := azure.Settings{
			ResourceName:           azureResourceName(pr.BaseURL),
			APIKey:                 pr.APIKey,
			UseDeploymentBasedURLs: !pr.IsResponseAPI,
			Fetch:                  azureTestFetch(fetch),
		}
		if !pr.IsResponseAPI {
			s.APIVersion = pr.APIVersion
			if s.APIVersion == "" {
				s.APIVersion = "2024-08-01-preview"
			}
		}
		ap := azure.New(s)
		if pr.IsResponseAPI {
			return ap.Responses(modelID), nil
		}
		return ap.Chat(modelID), nil
	case "cloudflare-ai-gateway":
		u := strings.ToLower(pr.BaseURL)
		switch {
		case strings.Contains(u, "/anthropic"):
			return anthropicModel(pr.BaseURL)
		case strings.Contains(u, "/google"):
			return googleModel(), nil
		default:
			// createOpenAI(...)(modelId): the Responses API in @ai-sdk/openai 4.
			return openai.New(openai.Settings{APIKey: pr.APIKey, BaseURL: pr.BaseURL, Fetch: fetch}).Responses(modelID), nil
		}
	}
	return nil, fmt.Errorf("provider type %s does not stream in Go", pr.Type)
}

// deepSeekResponsesModelIDs is deepseek-language-model.ts's
// DEEPSEEK_RESPONSES_MODEL_IDS.
var deepSeekResponsesModelIDs = map[string]bool{
	"deepseek-flash":               true,
	"deepseek-v4-pro":              true,
	"deepseek-v4-flash":            true,
	"deepseek-v4-flash-vision-exp": true,
}

func supportsDeepSeekResponsesAPI(modelID string) bool {
	return deepSeekResponsesModelIDs[strings.ToLower(strings.TrimSpace(modelID))]
}

package turns

import (
	"net/http"

	"github.com/yetone/alma/server-go/ai/anthropic"
	"github.com/yetone/alma/server-go/ai/google"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// B103: a plugin provider's turn. The plugin lives in Node (its JS runs
// there: authentication, the SDK config, its own fetch); Go builds the
// model ai-model.ts getAIModelForPluginProvider builds from that config
// and streams the turn. A plugin that supplies a fetch keeps it: each
// request goes through it in Node (pluginFetcher).

// pluginFetcher is the bridge's plugin-fetch transport (*nodebridge.Client).
type pluginFetcher interface {
	PluginFetch(threadID string) func(*http.Request) (*http.Response, error)
}

// pluginBaseFetch is the transport under the turn's fetch wrappers: the
// plugin's fetch in Node when it has one (wrapFetchWithProxy(sdkConfig.fetch)
// applies the proxy there), else the runner's network fetch
// (wrapFetchWithProxy(undefined)).
func (r *Runner) pluginBaseFetch(p *nodebridge.TurnPrepareResponse) providerutils.FetchFunc {
	if p.Plugin != nil && p.Plugin.Fetch {
		if pf, ok := r.Bridge.(pluginFetcher); ok {
			return pf.PluginFetch(p.ThreadID)
		}
	}
	return r.Fetch
}

// pluginModel is getAIModelForPluginProvider's switch on the SDK type.
func pluginModel(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	pl := p.Plugin
	switch pl.SDKType {
	case "google":
		return google.New(google.Settings{APIKey: pl.APIKey, BaseURL: pl.BaseURL, Fetch: googleThinkingLevelFallback(fetch), Headers: pl.Headers}).LanguageModel(p.ModelID), nil
	case "anthropic":
		s := anthropic.Settings{APIKey: pl.APIKey, Fetch: fetch, Headers: pl.Headers}
		if pl.BaseURL != "" {
			base := pl.BaseURL
			s.BaseURL = &base
		}
		ap, err := anthropic.New(s)
		if err != nil {
			return nil, err
		}
		return ap.LanguageModel(p.ModelID), nil
	case "openai-compatible":
		// wrapFetchWithCacheControlFallback(wrapFetchWithProxy(sdkConfig.fetch)).
		key := ""
		if pl.APIKey != nil {
			key = *pl.APIKey
		}
		return openaicompat.New(openaicompat.Settings{Name: "plugin-" + p.ProviderID, BaseURL: pl.BaseURL, APIKey: key, Fetch: CacheControlFallback(RefusedParams(p.ModelID, fetch)), Headers: pl.Headers}).ChatModel(p.ModelID), nil
	default:
		// openai(modelId) and openai.responses(modelId) are both the
		// Responses API in @ai-sdk/openai 4.
		return openai.New(openai.Settings{APIKey: pl.APIKey, BaseURL: pl.BaseURL, Fetch: RefusedParams(p.ModelID, fetch), Headers: pl.Headers}).Responses(p.ModelID), nil
	}
}

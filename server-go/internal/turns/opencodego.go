package turns

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/ai/anthropic"
	"github.com/yetone/alma/server-go/ai/google"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// opencode-go-provider.ts: OpenCode Go serves each model family over its own
// protocol, picked from the stored catalog entry or the family.

const (
	openCodeGoBaseURL   = providers.OpenCodeGoBaseURL
	openCodeGoUserAgent = providers.OpenCodeGoUserAgent
)

var (
	openCodeClaudeRE  = lazyre.New(`(?i)^claude-`)
	trailingSlashesRE = lazyre.New(`/+$`)
)

// openCodeGoBase is resolveOpenCodeGoBaseURL.
func openCodeGoBase(baseURL string) string { return providers.OpenCodeGoBase(baseURL) }

// openCodeGoFamilyFormat is resolveOpenCodeGoApiFormat without catalog
// metadata (a turn never passes any).
func openCodeGoFamilyFormat(modelID string) string { return providers.OpenCodeGoFamilyFormat(modelID) }

// openCodeGoFormat is getOpenCodeGoModelApiFormat over the provider's
// available_models JSON.
func openCodeGoFormat(modelID, availableModels string) string {
	var models []struct {
		ID        string `json:"id"`
		APIFormat any    `json:"apiFormat"`
	}
	_ = json.Unmarshal([]byte(availableModels), &models)
	stored := ""
	for _, m := range models {
		if m.ID == modelID {
			stored, _ = m.APIFormat.(string)
			break
		}
	}
	resolved := openCodeGoFamilyFormat(modelID)
	if stored == "openai-chat" && (resolved == "openai-responses" || resolved == "google") {
		return resolved
	}
	if stored == "openai-chat" && openCodeClaudeRE.MatchString(modelID) {
		return "anthropic"
	}
	switch stored {
	case "anthropic", "openai-chat", "openai-responses", "google":
		return stored
	}
	return resolved
}

// openCodeGoSessionID is resolveOpenCodeGoSessionId.
func openCodeGoSessionID(sessionID string) string {
	if s := strings.TrimSpace(sessionID); s != "" {
		return s
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return "alma-" + h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// openCodeGoFetch is createOpenCodeGoFetch: the session and user agent on
// every request.
func openCodeGoFetch(fetch providerutils.FetchFunc, sessionID string) providerutils.FetchFunc {
	if fetch == nil {
		fetch = providerutils.DefaultFetch
	}
	sid := openCodeGoSessionID(sessionID)
	return func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("x-opencode-session", sid)
		r.Header.Set("user-agent", openCodeGoUserAgent)
		return fetch(r)
	}
}

var thinkingBudgetUnsupportedRE = lazyre.New(`(?i)thinking budget is not supported`)

// thinkingLevelForBudget is reasoning-provider-options.ts's.
func thinkingLevelForBudget(budget float64) string {
	switch {
	case budget <= 4096:
		return "low"
	case budget <= 16384:
		return "medium"
	}
	return "high"
}

// googleThinkingLevelFallback is wrapFetchWithGoogleThinkingLevelFallback: a
// generateContent request whose thinkingConfig.thinkingBudget comes back 400
// "Thinking budget is not supported" is sent once more with the equivalent
// thinkingLevel.
func googleThinkingLevelFallback(fetch providerutils.FetchFunc) providerutils.FetchFunc {
	return func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			b, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				return nil, err
			}
			body = b
			r = r.Clone(r.Context())
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		}
		res, err := fetch(r)
		if err != nil || res.StatusCode != 400 || !bytes.Contains(body, []byte("thinkingBudget")) {
			return res, err
		}
		errText, rerr := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(errText))
		if rerr != nil || !thinkingBudgetUnsupportedRE.Match(errText) {
			return res, nil
		}
		// jsonx keeps JSON.parse/JSON.stringify's key order and numbers;
		// {...rest, thinkingLevel} puts thinkingLevel last.
		parsed, perr := jsonx.Parse(body)
		obj, _ := parsed.(*jsonx.Object)
		if perr != nil || obj == nil {
			return res, nil
		}
		gc, _ := jsonx.AsObject(obj.Val("generationConfig"))
		var tc *jsonx.Object
		if gc != nil {
			tc, _ = jsonx.AsObject(gc.Val("thinkingConfig"))
		}
		if tc == nil {
			return res, nil
		}
		budget, ok := tc.Val("thinkingBudget").(float64)
		if !ok {
			return res, nil
		}
		level := thinkingLevelForBudget(budget)
		tc.Delete("thinkingBudget")
		tc.Set("thinkingLevel", level)
		log.Printf("[Google] thinkingBudget rejected upstream; retrying with thinkingLevel=%s", level)
		nb := jsonx.Marshal(obj)
		r2 := r.Clone(r.Context())
		r2.Body = io.NopCloser(bytes.NewReader(nb))
		r2.ContentLength = int64(len(nb))
		r2.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(nb)), nil }
		return fetch(r2)
	}
}

// openCodeGoModel is createOpenCodeGoLanguageModel.
func openCodeGoModel(pr typedProvider, modelID string, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	base := openCodeGoBase(pr.BaseURL)
	f := openCodeGoFetch(fetch, pr.SessionID)
	switch openCodeGoFormat(modelID, pr.AvailableModels) {
	case "anthropic":
		ap, err := anthropic.New(anthropic.Settings{APIKey: pr.APIKey, BaseURL: &base, Fetch: f})
		if err != nil {
			return nil, err
		}
		return ap.LanguageModel(modelID), nil
	case "google":
		return google.New(google.Settings{APIKey: pr.APIKey, BaseURL: base, Fetch: googleThinkingLevelFallback(f)}).LanguageModel(modelID), nil
	case "openai-responses":
		return openai.New(openai.Settings{APIKey: pr.APIKey, BaseURL: base, Fetch: f}).Responses(modelID), nil
	}
	key := ""
	if pr.APIKey != nil {
		key = *pr.APIKey
	}
	return openaicompat.New(openaicompat.Settings{Name: "opencode-go", BaseURL: base, APIKey: key, Fetch: f}).ChatModel(modelID), nil
}

// OpenCodeGoFormat is openCodeGoFormat for the prepare's shadow (G7 step 4.2f).
func OpenCodeGoFormat(modelID, availableModels string) string {
	return openCodeGoFormat(modelID, availableModels)
}

// OpenCodeGoModel is createOpenCodeGoLanguageModel for the tool model
// (toolgen, G354): a fresh session per model, as Node's tool calls pass
// none.
func OpenCodeGoModel(apiKey, baseURL, modelID, availableModels string, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	return openCodeGoModel(typedProvider{Type: "opencode-go", APIKey: &apiKey, BaseURL: baseURL, AvailableModels: availableModels}, modelID, fetch)
}

// IsOpenCodeGoDeepSeek is isOpenCodeGoDeepSeek.
func IsOpenCodeGoDeepSeek(modelID string) bool { return isOpenCodeGoDeepSeek(modelID) }

// ParseGeminiVersion is reasoning-provider-options.ts parseGeminiVersion.
func ParseGeminiVersion(modelID string) (major, minor float64, variant string, ok bool) {
	return parseGeminiVersion(modelID)
}

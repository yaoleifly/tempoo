package turns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai/copilot"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// getAIModel's 'copilot' case: the Copilot SDK (ai/copilot) with
// createCopilotFetch's fresh token and request headers (copilot-service.ts).

// CopilotAuth is the Go owner of the Copilot accounts (*copilot.Service).
type CopilotAuth interface {
	Token(ctx context.Context, custom [][2]string) (any, error)
	TokenForAccount(ctx context.Context, id string, custom [][2]string) (any, error)
}

const copilotDefaultBaseURL = "https://api.githubcopilot.com"

// copilotRequestHeaders is COPILOT_REQUEST_HEADERS.
var copilotRequestHeaders = map[string]string{
	"Copilot-Integration-Id": "vscode-chat",
	"User-Agent":             "GitHubCopilotChat/0.26.7",
	"Editor-Version":         "vscode/1.104.1",
	"Editor-Plugin-Version":  "copilot-chat/0.26.7",
}

var copilotGPTRE = lazyre.New(`^gpt-(\d+)`)

// copilotUsesResponses is shouldUseResponses: GPT-5 and later, except
// gpt-5-mini.
func copilotUsesResponses(modelID string) bool {
	m := copilotGPTRE.FindStringSubmatch(modelID)
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1])
	return n >= 5 && !strings.HasPrefix(modelID, "gpt-5-mini")
}

// copilotRequestKind is createCopilotFetch's body sniffing: whether the
// request carries an image and whether its last message is not the user's.
func copilotRequestKind(url string, body []byte) (vision, agent bool, model string) {
	var b struct {
		Model    any               `json:"model"`
		Messages []json.RawMessage `json:"messages"`
		Input    []json.RawMessage `json:"input"`
	}
	if json.Unmarshal(body, &b) != nil {
		return
	}
	model, _ = b.Model.(string)
	type item struct {
		Role    any `json:"role"`
		Content any `json:"content"`
	}
	scan := func(list []json.RawMessage, imageType string) {
		for i, raw := range list {
			var it item
			_ = json.Unmarshal(raw, &it)
			if parts, ok := it.Content.([]any); ok {
				for _, p := range parts {
					if pm, ok := p.(map[string]any); ok && pm["type"] == imageType {
						vision = true
					}
				}
			}
			if i == len(list)-1 {
				agent = it.Role != "user"
			}
		}
		if len(list) == 0 {
			agent = true
		}
	}
	switch {
	case b.Messages != nil && strings.Contains(url, "completions"):
		scan(b.Messages, "image_url")
	case b.Input != nil:
		scan(b.Input, "input_image")
	}
	return
}

// copilotFetch is createCopilotFetch.
func copilotFetch(fetch providerutils.FetchFunc, auth CopilotAuth, accountID string) providerutils.FetchFunc {
	if fetch == nil {
		fetch = providerutils.DefaultFetch
	}
	return func(r *http.Request) (*http.Response, error) {
		var tok any
		var err error
		if accountID != "" {
			tok, err = auth.TokenForAccount(r.Context(), accountID, nil)
		} else {
			tok, err = auth.Token(r.Context(), nil)
		}
		if err != nil {
			return nil, err
		}
		token, err := authbase.Get(tok, "token")
		if err != nil {
			return nil, err
		}
		r = r.Clone(r.Context())
		var body []byte
		if r.Body != nil {
			if body, err = io.ReadAll(r.Body); err != nil {
				return nil, err
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		}
		vision, agent, model := copilotRequestKind(r.URL.String(), body)
		r.Header.Del("x-api-key")
		r.Header.Set("Authorization", "Bearer "+authbase.String(token))
		initiator := "user"
		if agent {
			initiator = "agent"
		}
		r.Header.Set("x-initiator", initiator)
		r.Header.Set("Openai-Intent", "conversation-edits")
		if vision {
			r.Header.Set("Copilot-Vision-Request", "true")
		}
		if strings.Contains(model, "claude") {
			r.Header.Set("anthropic-beta", "interleaved-thinking-2025-05-14")
		}
		return fetch(r)
	}
}

// copilotModel is getAIModel's 'copilot' case.
func copilotModel(pr typedProvider, modelID string, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	if pr.Copilot == nil {
		return nil, errors.New("copilot: the Go server does not own the Copilot accounts")
	}
	base := pr.BaseURL
	if base == "" {
		// A test mock under ALMA_TEST_AUTH_BASE.
		base = authbase.URL(copilotDefaultBaseURL)
	}
	p := copilot.New(copilot.Settings{
		Name: "github-copilot", APIKey: "copilot-dynamic", BaseURL: base,
		Headers: copilotRequestHeaders, Fetch: copilotFetch(fetch, pr.Copilot, pr.CopilotAccountID),
	})
	if copilotUsesResponses(modelID) {
		return p.Responses(modelID), nil
	}
	return p.Chat(modelID), nil
}

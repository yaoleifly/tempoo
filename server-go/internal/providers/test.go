package providers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// TestModelFunc builds the model server.ts getAIModel builds for a database
// provider (turns.Runner.CompletionModel, given the row's type and baseURL).
type TestModelFunc func(providerID, modelID, typ, baseURL string) (provider.LanguageModel, error)

// testModelTypes are the provider types whose getAIModel construction Go
// reproduces for a plain call (B23's GO_COMPLETION_PROVIDER_TYPES), and
// (G364) the getAIModel types a turn streams in Go (goTurnSdkTypes) that
// need nothing a turn's prepare works out: not claude-subscription (its
// system prompt) or copilot (Go-owned accounts). opencode-go (G368) takes
// testProvider's own session id, aihubmix (G370) AIHubMix's catalog.
var testModelTypes = map[string]bool{
	"custom": true, "openai": true, "anthropic": true,
	"google": true, "deepseek": true, "azure": true, "openrouter": true, "moonshot": true, "volcengine": true,
	"zai-coding-plan": true, "kimi-coding-plan": true, "ollama": true, "cloudflare-ai-gateway": true,
	"opencode-go": true, "aihubmix": true,
}

// defaultTestModel is testProvider's getDefaultTestModel.
func defaultTestModel(typ string) string {
	switch typ {
	case "anthropic":
		return "claude-3-5-haiku-latest"
	case "google":
		return "gemini-2.0-flash"
	}
	return "gpt-4o-mini"
}

var httpTokenRE = lazyre.New("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// customHeadersPortable is go-turn-bridge.ts goTurnCustomHeadersPortable,
// plus a name given twice in different case (Headers would join them).
func customHeadersPortable(raw any) bool {
	if raw == nil || raw == "" {
		return true
	}
	s, ok := raw.(string)
	if !ok {
		return false
	}
	v, err := jsonx.Parse([]byte(s))
	if err != nil || v == nil {
		return true
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return false
	}
	seen := map[string]bool{}
	for _, k := range o.Keys() {
		val, isStr := o.Val(k).(string)
		if !isStr || !httpTokenRE.MatchString(k) || k == "__proto__" || strings.ContainsAny(val, "\r\n\x00") {
			return false
		}
		lk := strings.ToLower(k)
		if seen[lk] {
			return false
		}
		seen[lk] = true
	}
	return true
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Test is POST /api/providers/:id/test (server.ts testProvider) for a
// database provider of a type Go builds the model for: one "Hi" with
// maxOutputTokens 16, timed. An ACP provider (G398) gets a throwaway agent
// session from the Go ACP host. Plugin providers, the other types and
// the provider shapes Go would call differently (custom headers it does not
// send the same way, a custom provider with no baseURL, a fractional proxy
// port) go to Node.
func (s *Service) Test(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	id := router.Param(r, "id")
	if isPluginProvider(id) {
		return httpx.DeferBecause("plugin provider") // G364: the wake says why
	}
	if s.TestModel == nil {
		return errDefer
	}
	// `const { modelId } = req.body`: an object body; anything else is Node's.
	req, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.DeferBecause("body shape")
	}
	requested := ""
	if v := req.Val("modelId"); jsonx.Truthy(v) {
		if requested, ok = v.(string); !ok {
			return httpx.DeferBecause("body shape")
		}
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	row, err := providerByID(ctx, db, id)
	if err != nil {
		return httpx.DeferBecause("provider read") // the 500 carries the driver's own message
	}
	if row == nil {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	typ, _ := row.Val("type").(string)
	if typ == "acp" {
		return s.testACP(w, r, db, row)
	}
	// G399: key routes are opened by CompletionModelWith (ModelAPIKey; a
	// route sealed by Electron fails the build, which defers), and several
	// keys are tried in turn by the fetch (WithMultiKeyRotation).
	if !jsonx.Truthy(row.Val("apiKey")) {
		httpx.Error(w, r, 400, "API key is required")
		return nil
	}
	if !testModelTypes[typ] {
		return httpx.DeferBecause("provider type")
	}
	baseURL, ok := stringOrFalsy(row.Val("baseURL"))
	if !ok {
		return httpx.DeferBecause("base url shape")
	}
	if typ == "custom" && (baseURL == "" || !customHeadersPortable(row.Val("customHeaders"))) {
		return httpx.DeferBecause("custom provider shape")
	}
	if p := loadNetSettings(ctx, db).Proxy; p.Enabled && p.Host != "" && p.Port < 0 {
		return httpx.DeferBecause("proxy port")
	}
	modelID := requested
	if modelID == "" {
		if list, _ := row.Val("models").([]any); len(list) > 0 && jsonx.Truthy(list[0]) {
			if modelID, ok = list[0].(string); !ok {
				return httpx.DeferBecause("model list shape")
			}
		}
	}
	if modelID == "" {
		modelID = defaultTestModel(typ)
	}

	start := s.now()
	model, err := s.TestModel(id, modelID, typ, baseURL)
	if err != nil {
		log.Printf("[TestProvider] %s:%s: %v; Node tests it", id, modelID, err)
		return httpx.DeferBecause("model build")
	}
	log.Printf("[providers] test %s:%s served in Go", id, modelID)
	maxTokens := 16 // some providers require at least 16
	// Node's handler does not tie the call to the client socket.
	res, err := ai.GenerateText(context.WithoutCancel(ctx), ai.GenerateTextOptions{
		Model:         model,
		PromptOptions: ai.PromptOptions{Messages: []ai.ModelMessage{ai.UserMessage("Hi")}},
		CallSettings:  ai.CallSettings{MaxOutputTokens: &maxTokens},
		Internal:      s.TestInternal,
	})
	if errors.Is(err, ErrUnportedFetch) {
		// Refused before anything was sent: Node makes the call.
		log.Printf("[providers] test %s:%s: %v; Node tests it", id, modelID, err)
		return httpx.DeferBecause("unported fetch")
	}
	out := jsonx.NewObject()
	if err != nil {
		log.Printf("[TestProvider] %s - Error: %v", typ, err)
		out.Set("success", false)
		out.Set("error", err.Error())
	} else {
		text := res.Text()
		if len(text) > 50 {
			text = text[:50]
		}
		log.Printf("[TestProvider] %s - Success, response: %s...", typ, text)
		out.Set("success", true)
	}
	out.Set("latencyMs", s.now().Sub(start).Milliseconds())
	out.Set("modelId", modelID)
	httpx.JSON(w, r, 200, out)
	return nil
}

// testACP is testProvider's ACP branch (G398): the command is required,
// then one session of a throwaway agent; success with "No models
// discovered" when it offers none. Node's while it owns the ACP agents
// (ALMA_NODE_ACP_TEST=1: always).
func (s *Service) testACP(w http.ResponseWriter, r *http.Request, db *sql.DB, row *jsonx.Object) error {
	if s.ACPTest == nil || os.Getenv("ALMA_NODE_ACP_TEST") == "1" {
		return httpx.DeferBecause("acp provider")
	}
	if !jsonx.Truthy(row.Val("acpCommand")) {
		httpx.Error(w, r, 400, "ACP command is required")
		return nil
	}
	start := s.now()
	run, ok := s.ACPTest(r.Context(), db, row)
	if !ok {
		return httpx.DeferBecause("acp provider")
	}
	models, err := run()
	out := jsonx.NewObject()
	if err != nil {
		out.Set("success", false)
		out.Set("error", err.Error())
		out.Set("latencyMs", s.now().Sub(start).Milliseconds())
	} else {
		out.Set("success", true)
		out.Set("latencyMs", s.now().Sub(start).Milliseconds())
		if models == 0 {
			out.Set("error", "No models discovered")
		}
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

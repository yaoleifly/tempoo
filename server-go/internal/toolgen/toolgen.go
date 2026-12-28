// Package toolgen is ai-model.ts getAIModelByProviderId for the tool model's
// background calls (query rewrites, titles, summaries …): the provider row
// read from the database, the model getRawAIModel builds for it, the
// withStreamingFallback and withUsageTracking wrappers, and generateText.
//
// Only the provider types whose construction this port reproduces are
// served: openai, anthropic, custom (OpenAI-compatible chat), opencode-go,
// openrouter, google, deepseek and the plain compatible ones (moonshot, zai-coding-plan,
// kimi-coding-plan, ollama, volcengine). Anything else — a plugin provider, another type, custom
// headers Go does not send the way undici does, a per-model header or body
// override, a request networkFetch's port cannot send — is ErrNode, and the
// caller leaves the whole route to Node. ErrNode is only ever returned
// before a request leaves the process.
//
// Kept out: the SSE debug stream (Node's openaiNetworkFetch emits every raw
// event-stream line to it; only the streaming-fallback path here reads an
// event stream) and the [AIModel] console logs.
package toolgen

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/anthropic"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/openrouter"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/turns"
)

// ErrNode means the call is Node's to make; nothing was sent.
var ErrNode = errors.New("toolgen: defer to Node")

// Usage is getAIModelByProviderId's usage option: Off is `usage: false`;
// otherwise Purpose (” = 'tool') and ThreadID (nil = null).
type Usage struct {
	Off      bool
	Purpose  string
	ThreadID *string
	// MinReasoning is getAIModelByProviderId's `minimalReasoning`: a short
	// call the reply or the sidebar waits on asks for the least reasoning.
	MinReasoning bool
}

// Service builds tool models.
type Service struct {
	DB func() *sql.DB
	// Net sends the requests (networkFetch).
	Net *providers.Streamer
	// Internal is passed to generateText (tests).
	Internal ai.Internal
	// Now stamps the aux usage rows (default time.Now).
	Now func() time.Time
}

const kimiBeta = "interleaved-thinking-2025-05-14,fine-grained-tool-streaming-2025-05-14"

// errUnportedFetch carries a request the Streamer would not send.
type errUnportedFetch struct{ err error }

func (e *errUnportedFetch) Error() string { return "toolgen: unported request: " + e.err.Error() }
func (e *errUnportedFetch) Unwrap() error { return ErrNode }

type row struct {
	name, typ, apiKey         string
	baseURL, customHeaders    sql.NullString
	availableModels           sql.NullString
	useMaxCompletion, enabled sql.NullBool
	aihubmixResponses         *bool // G370: nil, Node's
}

// Model is getAIModelByProviderId(providerID, modelID, { usage }): nil, nil
// is Node's null (no such provider, or a disabled one).
func (s *Service) Model(ctx context.Context, providerID, modelID string, u Usage) (provider.LanguageModel, error) {
	if strings.HasPrefix(providerID, "plugin:") {
		return nil, nodeBecause("plugin provider")
	}
	db := s.DB()
	if db == nil {
		return nil, nodeBecause("no DB")
	}
	var r row
	err := db.QueryRowContext(ctx, `SELECT name, type, api_key, base_url, custom_headers, available_models, use_max_completion_tokens, enabled FROM providers WHERE id = ?`, providerID).
		Scan(&r.name, &r.typ, &r.apiKey, &r.baseURL, &r.customHeaders, &r.availableModels, &r.useMaxCompletion, &r.enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, nodeBecause("provider read")
	}
	// drizzle's json column parses available_models on read: bad JSON throws.
	models, ok := parseAvailableModels(r.availableModels)
	if !ok {
		return nil, nodeBecause("available models")
	}
	if !r.enabled.Valid || !r.enabled.Bool {
		return nil, nil
	}
	// G338: providerForModel, a per-model key in place of the provider's.
	if r.apiKey, err = providers.ModelAPIKey(r.apiKey, providers.KeyRoutesOf(db, providerID), modelID); err != nil {
		return nil, nodeBecause("model key route")
	}
	if r.typ == "aihubmix" {
		r.aihubmixResponses = aihubmixWire(ctx, db, providerID, modelID) // G370
	}
	m, err := s.raw(r, modelID, models)
	if err != nil {
		return nil, err
	}
	// A tool-model call to DeepSeek on OpenCode Go runs without thinking
	// (Discord: Bmj0yp), unless settings.toolModel.thinking lets it think.
	thinking := toolModelThinking(ctx, db)
	if !u.Off && (u.Purpose == "" || u.Purpose == "tool") && r.typ == "opencode-go" && turns.IsOpenCodeGoDeepSeek(modelID) &&
		turns.OpenCodeGoFormat(modelID, r.availableModels.String) == "openai-chat" && thinking == thinkLeast {
		m = withThinkingDisabled(m, "opencode-go")
	}
	if u.MinReasoning {
		var entry *modelEntry
		for i := range models {
			if models[i].isID && models[i].id == modelID {
				entry = &models[i]
				break
			}
		}
		aux := auxReasoningOptions(r.typ, r.name, modelID, entry, thinking)
		if r.typ == "opencode-go" {
			aux = openCodeGoAuxReasoning(modelID, r.availableModels.String, entry, thinking)
		}
		m = withAuxReasoning(m, aux)
	}
	m = withStreamingFallback(m)
	if !u.Off {
		purpose := u.Purpose
		if purpose == "" {
			purpose = "tool"
		}
		m = s.withUsageTracking(m, purpose, providerID+":"+modelID, u.ThreadID)
	}
	return m, nil
}

// Text is generateText({ model, instructions, messages: [{ role: 'user',
// content: prompt }] }).text with the model Model builds. ok is false for
// Node's null model.
func (s *Service) Text(ctx context.Context, providerID, modelID, instructions, prompt string, u Usage) (text string, ok bool, err error) {
	return s.TextMax(ctx, providerID, modelID, instructions, prompt, nil, u)
}

// TextMax is Text with generateText's maxOutputTokens (nil = not given).
func (s *Service) TextMax(ctx context.Context, providerID, modelID, instructions, prompt string, maxOutputTokens *int, u Usage) (text string, ok bool, err error) {
	res, ok, err := s.generate(ctx, providerID, modelID, instructions, prompt, maxOutputTokens, nil, u, nil)
	if err != nil || !ok {
		return "", ok, err
	}
	return res.Text(), true, nil
}

// TextRetries is Text with generateText's maxRetries.
func (s *Service) TextRetries(ctx context.Context, providerID, modelID, instructions, prompt string, maxRetries int, u Usage) (text string, ok bool, err error) {
	res, ok, err := s.generate(ctx, providerID, modelID, instructions, prompt, nil, &maxRetries, u, nil)
	if err != nil || !ok {
		return "", ok, err
	}
	return res.Text(), true, nil
}

// TextUsage is Text plus the result's usage (inputTokens / outputTokens,
// nil when the provider reported none).
func (s *Service) TextUsage(ctx context.Context, providerID, modelID, instructions, prompt string, u Usage) (text string, in, out *int, ok bool, err error) {
	res, ok, err := s.generate(ctx, providerID, modelID, instructions, prompt, nil, nil, u, nil)
	if err != nil || !ok {
		return "", nil, nil, ok, err
	}
	return res.Text(), res.TotalUsage.InputTokens, res.TotalUsage.OutputTokens, true, nil
}

// Result is Text's whole generateText result (text, content, usage), for
// callers that read more than the text: tool analysis.
func (s *Service) Result(ctx context.Context, providerID, modelID, instructions, prompt string, u Usage) (*ai.GenerateTextResult, bool, error) {
	return s.generate(ctx, providerID, modelID, instructions, prompt, nil, nil, u, nil)
}

// ResultReady is Result with ready called once the model is built, before
// the request goes out (tool analysis reports its analyzing stage there).
func (s *Service) ResultReady(ctx context.Context, providerID, modelID, instructions, prompt string, u Usage, ready func()) (*ai.GenerateTextResult, bool, error) {
	return s.generate(ctx, providerID, modelID, instructions, prompt, nil, nil, u, ready)
}

// TextHeaders is Text with generateText's headers (the title call's
// x-session-id).
func (s *Service) TextHeaders(ctx context.Context, providerID, modelID, instructions, prompt string, headers map[string]string, u Usage) (text string, ok bool, err error) {
	res, ok, err := s.generateWith(ctx, providerID, modelID, instructions, prompt, nil, nil, headers, u, nil)
	if err != nil || !ok {
		return "", ok, err
	}
	return res.Text(), true, nil
}

// Prompt is generateText({model, messages: [{role: 'user', content:
// prompt}]}) with no instructions: no system message at all (Text's ""
// still sends an empty one).
func (s *Service) Prompt(ctx context.Context, providerID, modelID, prompt string, u Usage) (text string, ok bool, err error) {
	m, err := s.Model(ctx, providerID, modelID, u)
	if err != nil || m == nil {
		return "", false, err
	}
	res, err := ai.GenerateText(ctx, ai.GenerateTextOptions{
		Model:         m,
		PromptOptions: ai.PromptOptions{Messages: []ai.ModelMessage{{Role: "user", Content: prompt}}},
		Internal:      s.Internal,
	})
	if err != nil {
		if errors.Is(err, ErrNode) {
			return "", false, keepNode(err)
		}
		return "", true, err
	}
	return res.Text(), true, nil
}

func (s *Service) generate(ctx context.Context, providerID, modelID, instructions, prompt string, maxOutputTokens, maxRetries *int, u Usage, ready func()) (*ai.GenerateTextResult, bool, error) {
	return s.generateWith(ctx, providerID, modelID, instructions, prompt, maxOutputTokens, maxRetries, nil, u, ready)
}

func (s *Service) generateWith(ctx context.Context, providerID, modelID, instructions, prompt string, maxOutputTokens, maxRetries *int, headers map[string]string, u Usage, ready func()) (*ai.GenerateTextResult, bool, error) {
	return s.generateMsg(ctx, providerID, modelID, instructions, ai.ModelMessage{Role: "user", Content: prompt}, maxOutputTokens, maxRetries, headers, u, ready)
}

// TextParts is TextMax with the user message's content as parts:
// generateText({ model, instructions, messages: [{ role: 'user', content:
// parts }], maxOutputTokens }).text (images as data: URLs, then the text).
func (s *Service) TextParts(ctx context.Context, providerID, modelID, instructions string, parts []ai.ModelPart, maxOutputTokens *int, u Usage) (text string, ok bool, err error) {
	res, ok, err := s.generateMsg(ctx, providerID, modelID, instructions, ai.ModelMessage{Role: "user", Parts: parts}, maxOutputTokens, nil, nil, u, nil)
	if err != nil || !ok {
		return "", ok, err
	}
	return res.Text(), true, nil
}

func (s *Service) generateMsg(ctx context.Context, providerID, modelID, instructions string, msg ai.ModelMessage, maxOutputTokens, maxRetries *int, headers map[string]string, u Usage, ready func()) (*ai.GenerateTextResult, bool, error) {
	m, err := s.Model(ctx, providerID, modelID, u)
	if err != nil || m == nil {
		return nil, false, err
	}
	if ready != nil {
		ready()
	}
	res, err := ai.GenerateText(ctx, ai.GenerateTextOptions{
		Model: m,
		PromptOptions: ai.PromptOptions{
			Instructions: ai.InstructionsText(instructions),
			Messages:     []ai.ModelMessage{msg},
		},
		CallSettings: ai.CallSettings{MaxOutputTokens: maxOutputTokens},
		MaxRetries:   maxRetries,
		Headers:      headers,
		Internal:     s.Internal,
	})
	if err != nil {
		if errors.Is(err, ErrNode) {
			return nil, false, keepNode(err)
		}
		return nil, true, err
	}
	return res, true, nil
}

type modelEntry struct {
	id                             string
	isID, hasHeaders, hasExtraBody bool
	// reasoning and levels are the stored capabilities (overrides first).
	reasoning bool
	levels    []string
}

func parseAvailableModels(raw sql.NullString) ([]modelEntry, bool) {
	if !raw.Valid {
		return nil, true
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return nil, false
	}
	arr, isArr := v.([]any)
	if !isArr {
		// Not an array: `.find` would throw (or be undefined) — Node's.
		return nil, v == nil
	}
	out := make([]modelEntry, 0, len(arr))
	for _, e := range arr {
		o, isObj := jsonx.AsObject(e)
		if !isObj {
			// find's callback reads m.id: null throws, a primitive is skipped.
			if e == nil {
				return nil, false
			}
			out = append(out, modelEntry{})
			continue
		}
		id, isStr := o.Val("id").(string)
		e := modelEntry{id: id, isID: isStr, hasHeaders: truthy(o.Val("customHeaders")), hasExtraBody: truthy(o.Val("extraBody"))}
		e.reasoning, e.levels = storedReasoning(o)
		out = append(out, e)
	}
	return out, true
}

// storedReasoning is a stored model's reasoning capability and levels,
// capabilityOverrides before capabilities.
func storedReasoning(o *jsonx.Object) (bool, []string) {
	ov, _ := jsonx.AsObject(o.Val("capabilityOverrides"))
	caps, _ := jsonx.AsObject(o.Val("capabilities"))
	pick := func(key string) any {
		if ov != nil && ov.Has(key) && ov.Val(key) != nil {
			return ov.Val(key)
		}
		if caps != nil {
			return caps.Val(key)
		}
		return nil
	}
	on, _ := pick("reasoning").(bool)
	var levels []string
	if list, ok := pick("reasoningLevels").([]any); ok {
		for _, l := range list {
			if str, ok := l.(string); ok {
				levels = append(levels, str)
			}
		}
	}
	return on, levels
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func (s *Service) raw(r row, modelID string, models []modelEntry) (provider.LanguageModel, error) {
	base := r.baseURL.String // provider.baseURL || …
	key := r.apiKey
	net := turns.SSESanitizer(s.fetch(""))
	compat := func(name, def string) provider.LanguageModel {
		b := base
		if b == "" {
			b = def
		}
		return openaicompat.New(openaicompat.Settings{Name: name, BaseURL: b, APIKey: key, Fetch: net}).ChatModel(modelID)
	}
	switch r.typ {
	case "openai":
		return turns.ResponsesModel(openai.Settings{APIKey: &key, BaseURL: base, Fetch: net}, modelID), nil
	case "anthropic":
		st := anthropic.Settings{APIKey: &key, Fetch: net}
		if base != "" {
			st.BaseURL = &base
		}
		p, err := anthropic.New(st)
		if err != nil {
			return nil, err
		}
		return p.LanguageModel(modelID), nil
	case "kimi-coding-plan":
		b := base
		if b == "" {
			b = "https://api.kimi.com/coding/v1"
		}
		p, err := anthropic.New(anthropic.Settings{APIKey: &key, BaseURL: &b, Fetch: net, Headers: map[string]string{"anthropic-beta": kimiBeta}})
		if err != nil {
			return nil, err
		}
		return p.LanguageModel(modelID), nil
	case "moonshot":
		return compat("moonshot", "https://api.moonshot.cn/v1"), nil
	case "zai-coding-plan":
		return compat("zai-coding-plan", "https://api.z.ai/api/coding/paas/v4"), nil
	case "volcengine":
		return compat("volcengine", "https://ark.cn-beijing.volces.com/api/v3"), nil
	case "ollama":
		if key == "" {
			key = "ollama"
		}
		return compat("ollama", "http://localhost:11434/v1"), nil
	case "custom":
		return s.custom(r, modelID, models)
	case "opencode-go": // G354
		return turns.OpenCodeGoModel(key, base, modelID, r.availableModels.String, net)
	case "google": // G426
		return turns.GoogleRawModel(&key, base, modelID, net), nil
	case "deepseek": // G426
		return turns.DeepSeekRawModel(&key, base, modelID, net), nil
	case "openrouter": // G425: createOpenRouter({apiKey, baseURL: baseURL || undefined})(modelId)
		return openrouter.New(openrouter.Settings{APIKey: &key, BaseURL: base, Fetch: net}).LanguageModel(modelID), nil
	case "aihubmix": // G370
		if r.aihubmixResponses != nil {
			return turns.AihubmixRawModel(key, base, modelID, *r.aihubmixResponses, net), nil
		}
	}
	return nil, nodeBecause("provider type " + typeWord(r.typ))
}

var httpToken = lazyre.New("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// customHeaders is the parsed provider.customHeaders (goTurnCustomHeadersPortable
// decides what Go sends): ok false defers.
func customHeaders(raw sql.NullString) (map[string]string, string, bool) {
	if !raw.Valid || raw.String == "" {
		return nil, "", true
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil || v == nil {
		// JSON.parse throws (logged) or null: no headers.
		return nil, "", true
	}
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, "", false
	}
	out := map[string]string{}
	ua := ""
	for _, k := range o.Keys() {
		val, isStr := o.Val(k).(string)
		if !isStr || !httpToken.MatchString(k) || k == "__proto__" || strings.ContainsAny(val, "\r\n\x00") {
			return nil, "", false
		}
		lk := strings.ToLower(k)
		if _, dup := out[lk]; dup {
			// Two spellings of one name: Headers joins them; leave it to Node.
			return nil, "", false
		}
		out[lk] = val
		// pickCustomUserAgent: the first user-agent entry with a non-blank value.
		if lk == "user-agent" && ua == "" && strings.TrimSpace(val) != "" {
			ua = val
		}
	}
	return out, ua, true
}

func (s *Service) custom(r row, modelID string, models []modelEntry) (provider.LanguageModel, error) {
	if r.baseURL.String == "" {
		return nil, nodeBecause("custom provider without base URL")
	}
	for _, m := range models {
		if m.isID && m.id == modelID {
			if m.hasHeaders || m.hasExtraBody {
				return nil, nodeBecause("per-model headers or body")
			}
			break
		}
	}
	headers, ua, ok := customHeaders(r.customHeaders)
	if !ok {
		return nil, nodeBecause("custom headers")
	}
	f := turns.SSESanitizer(s.fetch(ua))
	if r.useMaxCompletion.Valid && r.useMaxCompletion.Bool {
		f = maxCompletionTokens(f)
	}
	// wrapFetchWithStreamUsageFallback(wrapFetchWithCacheControlFallback(customFetch)).
	f = streamUsageFallback(turns.CacheControlFallback(turns.RefusedParams(modelID, f)))
	return openaicompat.New(openaicompat.Settings{
		Name: r.name, BaseURL: r.baseURL.String, APIKey: r.apiKey, Fetch: f, Headers: headers, IncludeUsage: true,
	}).ChatModel(modelID), nil
}

// fetch is networkFetch as the SDK's fetch; ua, when set, is
// forceCustomUserAgent's value.
func (s *Service) fetch(ua string) providerutils.FetchFunc {
	return providers.LocalModelFetch(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost {
			return nil, &errUnportedFetch{fmt.Errorf("method %s", req.Method)}
		}
		var body []byte
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			req.Body.Close()
			if err != nil {
				return nil, err
			}
			body = b
		}
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		names := make([]string, 0, len(req.Header))
		for k := range req.Header {
			names = append(names, k)
		}
		sort.Strings(names)
		var hs [][2]string
		for _, k := range names {
			for _, v := range req.Header[k] {
				hs = append(hs, [2]string{strings.ToLower(k), v})
			}
		}
		res, err := s.Net.Net(req.Context(), providers.StreamRequest{URL: req.URL.String(), Headers: hs, Body: body, LLM: true})
		if err != nil {
			if providers.Unported(err) {
				return nil, &errUnportedFetch{err}
			}
			return nil, err
		}
		return &http.Response{
			StatusCode: res.Status,
			Status:     strconv.Itoa(res.Status) + " " + res.StatusText,
			Header:     res.Header,
			Body:       res.Body,
			Request:    req,
		}, nil
	})
}

// rebody runs next with a new body.
func rebody(req *http.Request, body []byte, next providerutils.FetchFunc) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return next(r)
}

func readBody(req *http.Request) ([]byte, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	b, err := io.ReadAll(req.Body)
	req.Body.Close()
	return b, err
}

// maxCompletionTokens is ai-model.ts's customFetch: a JSON body with a
// max_tokens key is sent with max_completion_tokens instead (the key moves
// to the end, as `obj.max_completion_tokens = …; delete obj.max_tokens`).
func maxCompletionTokens(next providerutils.FetchFunc) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		raw, err := readBody(req)
		if err != nil {
			return nil, err
		}
		v, perr := jsonx.Parse(raw)
		o, isObj := jsonx.AsObject(v)
		if raw != nil && perr == nil && isObj && o.Has("max_tokens") {
			o.Set("max_completion_tokens", o.Val("max_tokens"))
			o.Delete("max_tokens")
			raw = jsonx.Marshal(o)
		}
		return rebody(req, raw, next)
	}
}

var streamOptionsRe = lazyre.New(`(?i)stream_options|include_usage`)

// streamUsageFallback is wrapFetchWithStreamUsageFallback: a 4xx answer to
// a body carrying stream_options whose text names it is retried once
// without the field.
func streamUsageFallback(next providerutils.FetchFunc) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		raw, err := readBody(req)
		if err != nil {
			return nil, err
		}
		res, err := rebody(req, raw, next)
		if err != nil || res.StatusCode < 400 || res.StatusCode >= 500 || raw == nil {
			return res, err
		}
		v, perr := jsonx.Parse(raw)
		o, isObj := jsonx.AsObject(v)
		if perr != nil || !isObj || !o.Has("stream_options") {
			return res, nil
		}
		text, rerr := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(text))
		if rerr != nil || !streamOptionsRe.Match(text) {
			return res, nil
		}
		o.Delete("stream_options")
		return rebody(req, jsonx.Marshal(o), next)
	}
}

var (
	warnedMu sync.Mutex
	warned   = map[string]bool{}
)

// isEventStreamResponseError is streaming-fallback.ts's.
func isEventStreamResponseError(err error) bool {
	var ae *provider.APICallError
	if !errors.As(err, &ae) {
		return false
	}
	for k, v := range ae.ResponseHeaders {
		if strings.ToLower(k) == "content-type" {
			if strings.Contains(strings.ToLower(v), "text/event-stream") {
				return true
			}
			break
		}
	}
	body := strings.TrimLeft(ae.ResponseBody, " \t\n\r\v\f\u00a0\ufeff")
	return strings.HasPrefix(body, "data:") || strings.HasPrefix(body, "event:") || strings.HasPrefix(body, ": ")
}

// withStreamingFallback replays a generate call that was answered with an
// event stream through doStream and folds the stream back.
func withStreamingFallback(m provider.LanguageModel) provider.LanguageModel {
	label := m.Provider() + "/" + m.ModelID()
	return ai.WrapLanguageModel(ai.WrapLanguageModelOptions{Model: m, Middleware: []ai.LanguageModelMiddleware{{
		WrapGenerate: func(_ context.Context, w ai.WrapCall) (*provider.GenerateResult, error) {
			res, err := w.DoGenerate()
			if err == nil || !isEventStreamResponseError(err) {
				return res, err
			}
			warnedMu.Lock()
			if !warned[label] {
				warned[label] = true
				log.Printf("[AIModel] %s answered a non-streaming request with an event stream; replaying it as a streaming call", label)
			}
			warnedMu.Unlock()
			sr, err := w.DoStream()
			if err != nil {
				return nil, err
			}
			return collectStream(sr)
		},
	}}})
}

// collectStream is collectStreamAsGenerateResult.
func collectStream(sr *provider.StreamResult) (*provider.GenerateResult, error) {
	out := &provider.GenerateResult{Warnings: []provider.Warning{}, Request: sr.Request, Response: &provider.ResponseInfo{}}
	if sr.Response != nil {
		out.Response.Headers = sr.Response.Headers
	}
	open := map[string]int{}
	var finish *provider.FinishReason
	var usage *provider.Usage
	var streamErr any
	for part := range sr.Stream {
		switch part.Type {
		case "stream-start":
			if part.Warnings != nil {
				out.Warnings = part.Warnings
			}
		case "text-start", "reasoning-start":
			typ := "text"
			if part.Type == "reasoning-start" {
				typ = "reasoning"
			}
			open[part.ID] = len(out.Content)
			out.Content = append(out.Content, provider.Content{Type: typ, ProviderMetadata: part.ProviderMetadata})
		case "text-delta", "reasoning-delta":
			if i, ok := open[part.ID]; ok {
				out.Content[i].Text += part.Delta
				if part.ProviderMetadata != nil {
					out.Content[i].ProviderMetadata = part.ProviderMetadata
				}
			} else {
				typ := "text"
				if part.Type == "reasoning-delta" {
					typ = "reasoning"
				}
				open[part.ID] = len(out.Content)
				out.Content = append(out.Content, provider.Content{Type: typ, Text: part.Delta, ProviderMetadata: part.ProviderMetadata})
			}
		case "text-end", "reasoning-end":
			if i, ok := open[part.ID]; ok && part.ProviderMetadata != nil {
				out.Content[i].ProviderMetadata = part.ProviderMetadata
			}
		case "tool-input-start", "tool-input-delta", "tool-input-end", "raw":
		case "response-metadata":
			if part.ID != "" {
				out.Response.ID = part.ID
			}
			if part.Timestamp != nil {
				out.Response.Timestamp = part.Timestamp
			}
			if part.ModelID != "" {
				out.Response.ModelID = part.ModelID
			}
		case "finish":
			finish, usage = part.FinishReason, part.Usage
			if part.ProviderMetadata != nil {
				out.ProviderMetadata = part.ProviderMetadata
			}
		case "error":
			streamErr = part.Error
		default:
			out.Content = append(out.Content, part)
		}
		if streamErr != nil {
			break
		}
	}
	if streamErr != nil {
		if e, ok := streamErr.(error); ok {
			return nil, e
		}
		return nil, fmt.Errorf("%v", streamErr)
	}
	if finish != nil {
		out.FinishReason = *finish
	} else {
		out.FinishReason = provider.FinishReason{Unified: "other"}
	}
	if usage != nil {
		out.Usage = *usage
	}
	return out, nil
}

// WithUsageTracking is withUsageTracking for a model built elsewhere (a
// Go turn's compaction summary model).
func (s *Service) WithUsageTracking(m provider.LanguageModel, purpose, model string, threadID *string) provider.LanguageModel {
	return s.withUsageTracking(m, purpose, model, threadID)
}

// withUsageTracking writes one aux_usage_records row per call
// (usage-tracking.ts).
// WithSession is runInLlmSession: every tool-model call made with the
// returned context names threadID as its x-session-id (llmsession.With).
func WithSession(ctx context.Context, threadID string) context.Context {
	return llmsession.With(ctx, threadID)
}

// sessionHeader is usage-tracking's makeTransformParams: the call's headers
// with x-session-id set to the caller's threadID, else the context's
// session, unless a header of that name (any case) is already there.
func sessionHeader(ctx context.Context, headers map[string]string, threadID *string) map[string]string {
	session := ""
	if threadID != nil {
		session = *threadID
	}
	if session == "" {
		session = llmsession.From(ctx)
	}
	if session == "" {
		return headers
	}
	for k, v := range headers {
		if strings.EqualFold(k, "x-session-id") && v != "" {
			return headers
		}
	}
	out := make(map[string]string, len(headers)+1)
	for k, v := range headers {
		out[k] = v
	}
	out["x-session-id"] = session
	return out
}

func (s *Service) withUsageTracking(m provider.LanguageModel, purpose, model string, threadID *string) provider.LanguageModel {
	return ai.WrapLanguageModel(ai.WrapLanguageModelOptions{Model: m, Middleware: []ai.LanguageModelMiddleware{{
		TransformParams: func(ctx context.Context, _ ai.MiddlewareCallType, params provider.CallOptions, _ provider.LanguageModel) (provider.CallOptions, error) {
			params.Headers = sessionHeader(ctx, params.Headers, threadID)
			return params, nil
		},
		WrapGenerate: func(ctx context.Context, w ai.WrapCall) (*provider.GenerateResult, error) {
			res, err := w.DoGenerate()
			if err == nil && res != nil {
				s.record(ctx, purpose, model, threadID, &res.Usage)
			}
			return res, err
		},
		WrapStream: func(ctx context.Context, w ai.WrapCall) (*provider.StreamResult, error) {
			res, err := w.DoStream()
			if err != nil || res == nil {
				return res, err
			}
			out := *res
			src := res.Stream
			out.Stream = func(yield func(provider.StreamPart) bool) {
				for part := range src {
					if part.Type == "finish" {
						s.record(ctx, purpose, model, threadID, part.Usage)
					}
					if !yield(part) {
						return
					}
				}
			}
			return &out, nil
		},
	}}})
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// record is recordAuxUsage(flattenProviderUsage(usage)) → saveAuxUsageRecord.
func (s *Service) record(ctx context.Context, purpose, model string, threadID *string, u *provider.Usage) {
	if u == nil {
		return
	}
	in, out := deref(u.InputTokens.Total), deref(u.OutputTokens.Total)
	if in == 0 && out == 0 {
		return
	}
	total := in + out
	if total <= 0 {
		return
	}
	db := s.DB()
	if db == nil {
		return
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	t := now().UTC()
	ts := t.Format("2006-01-02T15:04:05.000Z")
	var providerID any
	if i := strings.Index(model, ":"); i >= 0 {
		providerID = model[:i]
	}
	var thread any
	if threadID != nil {
		thread = *threadID
	}
	id := "aux_" + strconv.FormatInt(t.UnixMilli(), 36) + "_" + randBase36(8)
	if _, err := db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO aux_usage_records (id, purpose, model, provider_id, thread_id, date, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, reasoning_tokens, total_tokens, timestamp, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, purpose, model, providerID, thread, ts[:10], in, out, deref(u.InputTokens.CacheRead), deref(u.InputTokens.CacheWrite), deref(u.OutputTokens.Reasoning), total, ts, ts); err != nil {
		log.Printf("[UsageTracking] Failed to save aux usage record: %v", err)
	}
}

func randBase36(n int) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			b[i] = '0'
			continue
		}
		b[i] = digits[k.Int64()]
	}
	return string(b)
}

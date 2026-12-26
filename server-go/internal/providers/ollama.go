package providers

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Ollama loads a model with a context of 4,096 tokens on a computer with
// less than 24 GB of graphics memory, and its OpenAI-compatible address
// takes no size. An Alma turn is some 17,000 tokens before the user has said
// much (the system prompt and the tools). Ollama either refuses that
// (X: @FreedomAIG: "17,545 tokens exceeds 4,096") or drops the oldest
// messages, cuts the system prompt short and answers the rest with a 200.
//
// Only Ollama's own /api/chat takes a size (num_ctx) and can be told not to
// drop anything (truncate: false). So a request that the loaded context
// holds goes out as it is, and one that it doesn't goes to /api/chat with a
// size that does; the answer comes back in the shape of the address that
// was asked. Whatever can't be told that way, or that Ollama refuses there,
// goes out as it is.

const (
	ollamaSmallestDefault = 4096 // a load without a size gets at least this
	ollamaOldDefault      = 2048 // the same, for a version that doesn't tell its size
	ollamaFirstBucket     = 8192
	ollamaAnswerRoom      = 8192 // tokens kept free for the answer, at most
	ollamaAnswerRoomMin   = 2048
	ollamaImageTokens     = 1500
	ollamaAskedKeep       = 5 * time.Minute // Ollama's own keep-alive
	ollamaShowKeep        = 10 * time.Minute
	ollamaMemoryKeep      = 10 * time.Minute
	ollamaLoadTimeout     = 10 * time.Minute
)

// ollamaModel is what is known about one model of one server.
type ollamaModel struct {
	turn chan struct{} // held while a request is sized

	maxCtx    int  // the model's own limit (0 unknown)
	cloud     bool // runs at ollama.com, which has its own sizes
	shownAt   time.Time
	defaults  int // the context a load without a size gets (0 unknown)
	asked     int // the size Alma asked for last
	askedAt   time.Time
	tooBig    int // a size the computer has no memory for
	tooBigTil time.Time
}

var ollamaModels = struct {
	sync.Mutex
	m map[string]*ollamaModel
}{m: map[string]*ollamaModel{}}

func ollamaModelFor(root, name string) *ollamaModel {
	key := root + "\x00" + ollamaName(name)
	ollamaModels.Lock()
	defer ollamaModels.Unlock()
	m := ollamaModels.m[key]
	if m == nil {
		m = &ollamaModel{turn: make(chan struct{}, 1)}
		ollamaModels.m[key] = m
	}
	return m
}

// ollamaName is the full name of a model: no tag is ":latest".
func ollamaName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if !strings.Contains(s[strings.LastIndex(s, "/")+1:], ":") {
		s += ":latest"
	}
	return s
}

// ollamaChat sends one /v1/chat/completions request.
func ollamaChat(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		body = b
	}
	asIs := func() (*http.Response, error) { return next(ollamaRequest(req, req.URL, body)) }
	chat, ok := readOllamaChat(body)
	if !ok {
		return asIs()
	}
	ctx, auth := req.Context(), req.Header.Get("Authorization")
	native := *req.URL
	native.Path = strings.TrimSuffix(req.URL.Path, "/v1/chat/completions") + "/api/chat"
	native.RawPath, native.RawQuery, native.Fragment = "", "", ""
	root := strings.TrimSuffix(native.String(), "/api/chat")
	m := ollamaModelFor(root, chat.Model)
	need := chat.tokens()

	for try := 0; ; try++ {
		numCtx, err := m.size(ctx, root, auth, chat.Model, need, chat.room())
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			log.Printf("[Ollama] could not size %s: %v", chat.Model, err)
		}
		if numCtx == 0 {
			return asIs()
		}
		res, err := next(ollamaRequest(req, &native, chat.native(numCtx)))
		if err != nil {
			return nil, err
		}
		if res.StatusCode/100 == 2 {
			return chat.answer(res), nil
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		msg := ollamaErrorText(raw)
		if tokens, tooLong := ollamaTooLong(msg); tooLong {
			grown := need * 2
			if tokens > 0 {
				grown = tokens
			}
			limit := m.limit()
			if try < 4 && grown > need && (limit == 0 || numCtx < limit) {
				log.Printf("[Ollama] %s: %s", chat.Model, msg)
				need = grown
				continue
			}
			if tokens == 0 {
				tokens = need
			}
			if limit == 0 {
				limit = numCtx
			}
			msg = fmt.Sprintf("This model's maximum context length is %d tokens. However, you requested %d tokens. (Ollama: %s)", limit, tokens, msg)
			return ollamaRefusal(res, http.StatusBadRequest, "invalid_request_error", "context_length_exceeded", msg), nil
		}
		switch {
		case strings.Contains(strings.ToLower(msg), "system memory"):
			// No room for a context that size: what the server can load has to
			// do, as before.
			log.Printf("[Ollama] %s with a context of %d: %s", chat.Model, numCtx, msg)
			m.noMemory(numCtx)
			return asIs()
		case res.StatusCode == http.StatusBadRequest, res.StatusCode == http.StatusNotFound,
			res.StatusCode == http.StatusMethodNotAllowed, res.StatusCode == http.StatusUnprocessableEntity,
			res.StatusCode == http.StatusNotImplemented:
			log.Printf("[Ollama] %s refused /api/chat (%d %s)", chat.Model, res.StatusCode, msg)
			return asIs()
		}
		return ollamaRefusal(res, res.StatusCode, "api_error", "", msg), nil
	}
}

// ollamaRequest is req for another address, with another body.
func ollamaRequest(req *http.Request, u *url.URL, body []byte) *http.Request {
	r := req.Clone(req.Context())
	to := *u
	r.URL = &to
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	r.ContentLength = int64(len(body))
	if r.Header.Get("Content-Length") != "" {
		r.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	return r
}

// ---- how large a context a request gets -----------------------------------

// size is the num_ctx for a request of prompt tokens with room for the
// answer; 0 is to send it as it is: the server's own size holds it, or
// nothing better can be had.
func (m *ollamaModel) size(ctx context.Context, root, auth, name string, prompt, room int) (int, error) {
	select {
	case m.turn <- struct{}{}:
		defer func() { <-m.turn }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if err := m.show(ctx, root, auth, name); err != nil {
		return 0, err
	}
	if m.cloud {
		return 0, nil
	}
	loaded, isLoaded, err := ollamaLoaded(ctx, root, auth, name)
	if err != nil {
		return 0, err
	}
	need := prompt + room
	if isLoaded && loaded == 0 { // a version that doesn't say
		m.defaults = ollamaOldDefault
	}
	held := loaded
	// The size asked for a moment ago counts as loaded: two requests at once
	// must not load the model back and forth.
	if m.asked > loaded && time.Since(m.askedAt) < ollamaAskedKeep {
		loaded = m.asked
	}
	if loaded == 0 {
		switch {
		case need <= ollamaSmallestDefault && m.defaults != ollamaOldDefault, need <= ollamaOldDefault:
			return 0, nil
		case m.defaults >= need:
			loaded = m.defaults
		case m.defaults == 0:
			// What a load without a size gets depends on the computer, the
			// server's settings and the model's own file: have it loaded, and
			// see.
			if err := ollamaLoad(ctx, root, auth, name); err != nil {
				return 0, err
			}
			if loaded, _, err = ollamaLoaded(ctx, root, auth, name); err != nil {
				return 0, err
			}
			held, m.defaults = loaded, loaded
			if loaded == 0 {
				m.defaults = ollamaOldDefault
			}
		}
	}
	if held >= need && held == m.defaults && loaded == held {
		return 0, nil
	}
	n := loaded
	if n < need {
		n = ollamaFirstBucket
		for n < need {
			n *= 2
		}
		if m.maxCtx > 0 && n > m.maxCtx {
			n = m.maxCtx
		}
		n = max(n, loaded)
	}
	if n > held && m.tooBig > 0 && n >= m.tooBig && time.Now().Before(m.tooBigTil) {
		return 0, nil
	}
	if n != loaded {
		log.Printf("[Ollama] %s: a context of %d for a request of about %d tokens (loaded: %d)", name, n, prompt, loaded)
	}
	m.asked, m.askedAt = n, time.Now()
	return n, nil
}

func (m *ollamaModel) limit() int {
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	return m.maxCtx
}

func (m *ollamaModel) noMemory(numCtx int) {
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	m.tooBig, m.tooBigTil = numCtx, time.Now().Add(ollamaMemoryKeep)
	m.asked = 0
}

// show reads the model's own limit.
func (m *ollamaModel) show(ctx context.Context, root, auth, name string) error {
	if !m.shownAt.IsZero() && time.Since(m.shownAt) < ollamaShowKeep {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ask, _ := json.Marshal(map[string]string{"model": name})
	status, body, err := localCall(ctx, http.MethodPost, root+"/api/show", auth, ask)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("/api/show: %d %s", status, ollamaErrorText(body))
	}
	var got struct {
		RemoteModel string                     `json:"remote_model"`
		RemoteHost  string                     `json:"remote_host"`
		ModelInfo   map[string]json.RawMessage `json:"model_info"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		return fmt.Errorf("/api/show: %w", err)
	}
	m.cloud = got.RemoteModel != "" || got.RemoteHost != ""
	m.maxCtx = 0
	var arch string
	_ = json.Unmarshal(got.ModelInfo["general.architecture"], &arch)
	var n float64
	if json.Unmarshal(got.ModelInfo[arch+".context_length"], &n) == nil && n > 0 {
		m.maxCtx = int(n)
	}
	m.shownAt = time.Now()
	return nil
}

// ollamaLoaded is the context the model is loaded with (0: not told).
func ollamaLoaded(ctx context.Context, root, auth, name string) (size int, loaded bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status, body, err := localGet(ctx, root+"/api/ps", auth)
	if err != nil {
		return 0, false, err
	}
	if status != http.StatusOK {
		return 0, false, fmt.Errorf("/api/ps: %d", status)
	}
	var got struct {
		Models []struct {
			Name          string `json:"name"`
			Model         string `json:"model"`
			ContextLength int    `json:"context_length"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		return 0, false, fmt.Errorf("/api/ps: %w", err)
	}
	want := ollamaName(name)
	for _, m := range got.Models {
		if ollamaName(m.Name) == want || ollamaName(m.Model) == want {
			return max(m.ContextLength, 0), true, nil
		}
	}
	return 0, false, nil
}

// ollamaLoad has the model loaded as the server would by itself.
func ollamaLoad(ctx context.Context, root, auth, name string) error {
	ctx, cancel := context.WithTimeout(ctx, ollamaLoadTimeout)
	defer cancel()
	ask, _ := json.Marshal(map[string]string{"model": name})
	status, body, err := localCall(ctx, http.MethodPost, root+"/api/generate", auth, ask)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("loading: %d %s", status, ollamaErrorText(body))
	}
	return nil
}

var ollamaTooLongRE = lazyre.New(`(?i)\((\d+) tokens\) exceeds the (?:available )?context`)

// ollamaTooLong: the request doesn't fit the context, and its real size (0:
// not told).
func ollamaTooLong(msg string) (tokens int, ok bool) {
	if m := ollamaTooLongRE.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, true
	}
	l := strings.ToLower(msg)
	return 0, strings.Contains(l, "exceeds the available context") || strings.Contains(l, "exceeds the context length")
}

// ---- the request ----------------------------------------------------------

type ollamaToolCall struct {
	ID       string `json:"id,omitempty"`
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type ollamaMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	Thinking   string           `json:"thinking,omitempty"`
	Images     []string         `json:"images,omitempty"`
	ToolCalls  []ollamaToolCall `json:"tool_calls,omitempty"`
	ToolName   string           `json:"tool_name,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type ollamaChatRequest struct {
	Model     string          `json:"model"`
	Messages  []ollamaMessage `json:"messages"`
	Tools     json.RawMessage `json:"tools,omitempty"`
	Format    json.RawMessage `json:"format,omitempty"`
	Think     any             `json:"think,omitempty"`
	KeepAlive json.RawMessage `json:"keep_alive,omitempty"`
	Options   map[string]any  `json:"options"`
	Stream    bool            `json:"stream"`
	Truncate  bool            `json:"truncate"`

	usage bool // stream_options.include_usage
}

type openAIMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Reasoning  string          `json:"reasoning"`
	Name       string          `json:"name"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

func (m *openAIMessage) calls() ([]ollamaToolCall, error) {
	var out []ollamaToolCall
	for _, c := range m.ToolCalls {
		var o ollamaToolCall
		o.ID, o.Function.Name = c.ID, c.Function.Name
		args := strings.TrimSpace(c.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		if args[0] != '{' || !json.Valid([]byte(args)) {
			return nil, errors.New("tool call arguments")
		}
		o.Function.Arguments = json.RawMessage(args)
		out = append(out, o)
	}
	return out, nil
}

// readOllamaChat reads a /v1/chat/completions body the way Ollama itself
// does (its openai.FromChatRequest); false is a request to send as it is.
func readOllamaChat(body []byte) (*ollamaChatRequest, bool) {
	var in struct {
		Model         string          `json:"model"`
		Messages      []openAIMessage `json:"messages"`
		Tools         json.RawMessage `json:"tools"`
		Stream        bool            `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		MaxTokens           *int            `json:"max_tokens"`
		MaxCompletionTokens *int            `json:"max_completion_tokens"`
		Seed                *int            `json:"seed"`
		Stop                json.RawMessage `json:"stop"`
		Temperature         *float64        `json:"temperature"`
		TopP                *float64        `json:"top_p"`
		FrequencyPenalty    *float64        `json:"frequency_penalty"`
		PresencePenalty     *float64        `json:"presence_penalty"`
		ResponseFormat      *struct {
			Type       string `json:"type"`
			JSONSchema *struct {
				Schema json.RawMessage `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
		Reasoning *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		ReasoningEffort string          `json:"reasoning_effort"`
		Logprobs        bool            `json:"logprobs"`
		KeepAlive       json.RawMessage `json:"keep_alive"`
	}
	if json.Unmarshal(body, &in) != nil || in.Model == "" || len(in.Messages) == 0 || in.Logprobs {
		return nil, false
	}
	out := &ollamaChatRequest{Model: in.Model, Stream: in.Stream, Options: map[string]any{}, usage: in.StreamOptions != nil && in.StreamOptions.IncludeUsage}
	if notNull(in.Tools) {
		out.Tools = in.Tools
	}
	if notNull(in.KeepAlive) {
		out.KeepAlive = in.KeepAlive
	}
	callNames := map[string]string{}
	for i := range in.Messages {
		m := &in.Messages[i]
		msgs, ok := m.ollama(callNames)
		if !ok {
			return nil, false
		}
		out.Messages = append(out.Messages, msgs...)
		for _, c := range m.ToolCalls {
			callNames[c.ID] = c.Function.Name
		}
	}
	if notNull(in.Stop) {
		var one string
		var many []string
		if json.Unmarshal(in.Stop, &one) == nil {
			many = []string{one}
		} else if json.Unmarshal(in.Stop, &many) != nil {
			return nil, false
		}
		out.Options["stop"] = many
	}
	if in.MaxCompletionTokens != nil && *in.MaxCompletionTokens > 0 {
		out.Options["num_predict"] = *in.MaxCompletionTokens
	} else if in.MaxTokens != nil {
		out.Options["num_predict"] = *in.MaxTokens
	}
	if in.Seed != nil {
		out.Options["seed"] = *in.Seed
	}
	for name, v := range map[string]*float64{"temperature": in.Temperature, "top_p": in.TopP,
		"frequency_penalty": in.FrequencyPenalty, "presence_penalty": in.PresencePenalty} {
		if v != nil {
			out.Options[name] = *v
		}
	}
	if f := in.ResponseFormat; f != nil {
		switch strings.ToLower(strings.TrimSpace(f.Type)) {
		case "json_object":
			out.Format = json.RawMessage(`"json"`)
		case "json_schema":
			if f.JSONSchema != nil && notNull(f.JSONSchema.Schema) {
				out.Format = f.JSONSchema.Schema
			}
		}
	}
	effort := in.ReasoningEffort
	if in.Reasoning != nil {
		effort = in.Reasoning.Effort
	}
	switch effort {
	case "":
	case "none":
		out.Think = false
	case "minimal":
		out.Think = "low"
	case "xhigh", "ultra":
		out.Think = "max"
	default:
		out.Think = effort
	}
	return out, true
}

func notNull(v json.RawMessage) bool {
	s := bytes.TrimSpace(v)
	return len(s) > 0 && string(s) != "null"
}

// ollama is one message: one of text, or one for each part of a list.
func (m *openAIMessage) ollama(callNames map[string]string) ([]ollamaMessage, bool) {
	calls, err := m.calls()
	if err != nil {
		return nil, false
	}
	tool, toolName := strings.EqualFold(m.Role, "tool"), ""
	if tool {
		if toolName = m.Name; toolName == "" {
			toolName = callNames[m.ToolCallID]
		}
	}
	whole := func(text string) []ollamaMessage {
		return []ollamaMessage{{Role: m.Role, Content: text, Thinking: m.Reasoning, ToolCalls: calls, ToolName: toolName, ToolCallID: m.ToolCallID}}
	}
	if !notNull(m.Content) {
		return whole(""), len(calls) > 0
	}
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return whole(text), true
	}
	var parts []struct {
		Type     string          `json:"type"`
		Text     *string         `json:"text"`
		ImageURL json.RawMessage `json:"image_url"`
	}
	if json.Unmarshal(m.Content, &parts) != nil {
		return nil, false
	}
	if len(parts) == 0 {
		return whole(""), len(calls) > 0 || tool
	}
	var out []ollamaMessage
	images := false
	for _, p := range parts {
		switch {
		case p.Type == "text" && p.Text != nil:
			out = append(out, ollamaMessage{Role: m.Role, Content: *p.Text})
		case p.Type == "image_url":
			img, ok := ollamaImage(p.ImageURL)
			if !ok {
				return nil, false
			}
			images = true
			out = append(out, ollamaMessage{Role: m.Role, Images: []string{img}})
		default:
			return nil, false
		}
	}
	if tool {
		if !images {
			var all strings.Builder
			for _, p := range out {
				all.WriteString(p.Content)
			}
			out = []ollamaMessage{{Role: m.Role, Content: all.String()}}
		}
		for i := range out {
			out[i].ToolName, out[i].ToolCallID = toolName, m.ToolCallID
		}
	}
	if len(calls) > 0 {
		last := &out[len(out)-1]
		last.ToolCalls, last.ToolName, last.ToolCallID, last.Thinking = calls, toolName, m.ToolCallID, m.Reasoning
	}
	return out, true
}

// ollamaImage is the base64 of a data: image; Ollama takes nothing else.
func ollamaImage(raw json.RawMessage) (string, bool) {
	var u string
	if json.Unmarshal(raw, &u) != nil {
		var o struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &o) != nil {
			return "", false
		}
		u = o.URL
	}
	for _, p := range []string{"data:image/jpeg;base64,", "data:image/jpg;base64,", "data:image/png;base64,", "data:image/webp;base64,", "data:;base64,"} {
		if b, ok := strings.CutPrefix(u, p); ok {
			return b, b != ""
		}
	}
	return "", false
}

// native is the body for /api/chat.
func (c *ollamaChatRequest) native(numCtx int) []byte {
	out := *c
	out.Options = map[string]any{"num_ctx": numCtx}
	for k, v := range c.Options {
		out.Options[k] = v
	}
	out.Truncate = false
	b, _ := json.Marshal(&out)
	return b
}

// tokens estimates the prompt, rather high than low: a request that turns
// out larger is answered with its real size, but by newer versions only.
func (c *ollamaChatRequest) tokens() int {
	ascii, other, images := len(c.Tools)+len(c.Format), 0, 0
	count := func(s string) {
		for i := 0; i < len(s); i++ {
			switch b := s[i]; {
			case b < 0x80:
				ascii++
			case b >= 0xc0: // the first byte of a character
				other++
			}
		}
	}
	for _, m := range c.Messages {
		ascii += 16
		count(m.Content)
		count(m.Thinking)
		images += len(m.Images)
		for _, t := range m.ToolCalls {
			count(t.Function.Name)
			count(string(t.Function.Arguments))
		}
	}
	return int(float64(ascii)/3.3) + other + images*ollamaImageTokens
}

// room is what the answer may need: as much as was asked for, or as the
// prompt itself up to a limit.
func (c *ollamaChatRequest) room() int {
	if n, ok := c.Options["num_predict"].(int); ok && n > 0 {
		return min(n, ollamaAnswerRoom)
	}
	return min(max(c.tokens(), ollamaAnswerRoomMin), ollamaAnswerRoom)
}

// ---- the answer -----------------------------------------------------------

type ollamaAnswer struct {
	Model   string `json:"model"`
	Message struct {
		Content   string           `json:"content"`
		Thinking  string           `json:"thinking"`
		ToolCalls []ollamaToolCall `json:"tool_calls"`
	} `json:"message"`
	Done         bool   `json:"done"`
	DoneReason   string `json:"done_reason"`
	PromptTokens int    `json:"prompt_eval_count"`
	AnswerTokens int    `json:"eval_count"`
	CachedTokens *int   `json:"prompt_eval_cached_count"`
	Error        any    `json:"error"`
}

func (a *ollamaAnswer) usage() map[string]any {
	u := map[string]any{"prompt_tokens": a.PromptTokens, "completion_tokens": a.AnswerTokens, "total_tokens": a.PromptTokens + a.AnswerTokens}
	if a.CachedTokens != nil {
		u["prompt_tokens_details"] = map[string]any{"cached_tokens": *a.CachedTokens}
	}
	return u
}

// ollamaTurn turns one /api/chat answer into /v1/chat/completions'.
type ollamaTurn struct {
	id, model string
	created   int64
	calls     int
	role      bool
	usage     bool
}

func randomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func (t *ollamaTurn) toolCalls(calls []ollamaToolCall) []any {
	var out []any
	for _, c := range calls {
		id := c.ID
		if id == "" {
			id = randomID("call_")
		}
		args := string(c.Function.Arguments)
		if args == "" || args == "null" {
			args = "{}"
		}
		out = append(out, map[string]any{"index": t.calls, "id": id, "type": "function",
			"function": map[string]any{"name": c.Function.Name, "arguments": args}})
		t.calls++
	}
	return out
}

func (t *ollamaTurn) finish(reason string) string {
	if reason == "" {
		reason = "stop"
	}
	if reason == "stop" && t.calls > 0 {
		return "tool_calls"
	}
	return reason
}

func (t *ollamaTurn) chunk(delta map[string]any, finish any) map[string]any {
	return map[string]any{"id": t.id, "object": "chat.completion.chunk", "created": t.created, "model": t.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
}

// answer is res in the shape of /v1/chat/completions.
func (c *ollamaChatRequest) answer(res *http.Response) *http.Response {
	t := &ollamaTurn{id: randomID("chatcmpl-"), model: c.Model, created: time.Now().Unix(), usage: c.usage}
	out := *res
	out.Header = res.Header.Clone()
	out.Header.Del("Content-Length")
	out.ContentLength = -1
	if c.Stream {
		out.Header.Set("Content-Type", "text/event-stream")
		out.Body = &ollamaStream{t: t, src: res.Body, in: bufio.NewReaderSize(res.Body, 64<<10)}
		return &out
	}
	out.Header.Set("Content-Type", "application/json")
	out.Body = &lazyBody{src: res.Body, make: func() ([]byte, error) {
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		var a ollamaAnswer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("ollama: %w", err)
		}
		msg := map[string]any{"role": "assistant", "content": a.Message.Content}
		if a.Message.Thinking != "" {
			msg["reasoning"] = a.Message.Thinking
		}
		if calls := t.toolCalls(a.Message.ToolCalls); calls != nil {
			msg["tool_calls"] = calls
		}
		return json.Marshal(map[string]any{"id": t.id, "object": "chat.completion", "created": t.created, "model": t.model,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": t.finish(a.DoneReason)}},
			"usage":   a.usage()})
	}}
	return &out
}

// lazyBody is a body made from the whole of another.
type lazyBody struct {
	src  io.ReadCloser
	make func() ([]byte, error)
	r    *bytes.Reader
	err  error
}

func (l *lazyBody) Read(p []byte) (int, error) {
	if l.r == nil && l.err == nil {
		b, err := l.make()
		l.r, l.err = bytes.NewReader(b), err
	}
	if l.err != nil {
		return 0, l.err
	}
	return l.r.Read(p)
}

func (l *lazyBody) Close() error { return l.src.Close() }

// ollamaStream reads /api/chat's lines as server-sent events.
type ollamaStream struct {
	t    *ollamaTurn
	src  io.ReadCloser
	in   *bufio.Reader
	out  bytes.Buffer
	done bool
	err  error
}

func (s *ollamaStream) Close() error { return s.src.Close() }

func (s *ollamaStream) Read(p []byte) (int, error) {
	for s.out.Len() == 0 {
		if s.err != nil {
			return 0, s.err
		}
		line, err := s.in.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 && !s.done {
			s.line(line)
		}
		if err != nil {
			if err == io.EOF && !s.done {
				err = io.ErrUnexpectedEOF // cut short: never a finished answer
			}
			s.err = err
		}
	}
	return s.out.Read(p)
}

func (s *ollamaStream) event(v any) {
	b, _ := json.Marshal(v)
	s.out.WriteString("data: ")
	s.out.Write(b)
	s.out.WriteString("\n\n")
}

func (s *ollamaStream) line(line []byte) {
	var a ollamaAnswer
	if err := json.Unmarshal(line, &a); err != nil {
		return
	}
	if a.Error != nil {
		s.event(ollamaErrorBody("api_error", "", ollamaErrorText(line)))
		s.out.WriteString("data: [DONE]\n\n")
		s.done = true
		return
	}
	t := s.t
	delta := func(kv ...any) {
		d := map[string]any{}
		if !t.role {
			t.role = true
			d["role"] = "assistant"
		}
		for i := 0; i < len(kv); i += 2 {
			d[kv[i].(string)] = kv[i+1]
		}
		s.event(t.chunk(d, nil))
	}
	if a.Message.Thinking != "" {
		delta("reasoning", a.Message.Thinking)
	}
	if a.Message.Content != "" {
		delta("content", a.Message.Content)
	}
	if calls := t.toolCalls(a.Message.ToolCalls); calls != nil {
		delta("tool_calls", calls)
	}
	if !a.Done {
		return
	}
	if !t.role {
		delta("content", "")
	}
	s.event(t.chunk(map[string]any{}, t.finish(a.DoneReason)))
	if t.usage {
		last := t.chunk(nil, nil)
		last["choices"] = []any{}
		last["usage"] = a.usage()
		s.event(last)
	}
	s.out.WriteString("data: [DONE]\n\n")
	s.done = true
}

// ollamaErrorText is the message of {"error": "…"} or {"error":
// {"message": "…"}}, else the body itself.
func ollamaErrorText(body []byte) string {
	var one struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &one) == nil && notNull(one.Error) {
		var s string
		if json.Unmarshal(one.Error, &s) == nil {
			return s
		}
		var o struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(one.Error, &o) == nil && o.Message != "" {
			return o.Message
		}
		return string(one.Error)
	}
	return strings.TrimSpace(string(body))
}

func ollamaErrorBody(typ, code, msg string) map[string]any {
	e := map[string]any{"message": msg, "type": typ, "param": nil, "code": nil}
	if code != "" {
		e["code"] = code
	}
	return map[string]any{"error": e}
}

func ollamaRefusal(res *http.Response, status int, typ, code, msg string) *http.Response {
	b, _ := json.Marshal(ollamaErrorBody(typ, code, msg))
	out := *res
	out.StatusCode = status
	out.Status = strconv.Itoa(status) + " " + http.StatusText(status)
	out.Header = res.Header.Clone()
	out.Header.Set("Content-Type", "application/json")
	out.Header.Del("Content-Length")
	out.ContentLength = int64(len(b))
	out.Body = io.NopCloser(bytes.NewReader(b))
	return &out
}

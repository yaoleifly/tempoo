package llmproxy

// G271: the Anthropic route's prepare step in Go. Node's
// /__alma_go/proxy/prepare (go-proxy-bridge.ts prepareProxyRequest over
// server.ts resolveProxyRoute) woke the Node sidecar for every request
// Claude Code sent through /anthropic-proxy/:providerId; Go now resolves
// the provider, validates the body (anthropicMessagesRequestSchema), builds
// both upstream requests (buildAnthropicChatPayload through the OpenAI
// SDK's request shape, buildAnthropicResponsesRequest) and keeps the model
// API-type cache. It answers the object Node's prepare would, so the rest
// of the route is unchanged.
//
// Whatever Go does not mirror goes to Node's prepare as before: a plugin,
// Google or Copilot provider (a Copilot token fetch), ACP agents Node owns,
// a body the schema rejects (Node's zod issues), a base URL the WHATWG URL
// parser would rewrite, an unknown bundled Node runtime, OPENAI_ORG_ID or
// OPENAI_PROJECT_ID in the environment, and the Responses route.
//
// ALMA_NODE_PROXY_PREPARE=1 sends every request to Node's prepare again.

import (
	"context"
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// PrepareInGo is false under ALMA_NODE_PROXY_PREPARE=1.
func PrepareInGo() bool { return os.Getenv("ALMA_NODE_PROXY_PREPARE") != "1" }

// SDKVersion is the openai package the sidecar bundles (pnpm-lock.yaml):
// its User-Agent and X-Stainless-Package-Version.
//
// The bundled server's minifier renames the client class, so Node itself
// sends "<minified name>/JS <version>" (constructor.name); Go sends the
// name the SDK means, as an unbundled Node does.
const SDKVersion = "6.25.0"

// LinkedModels is the ACP session manager's linked-provider state
// (acpsession.Manager).
type LinkedModels interface {
	TargetModelForLinkedProvider(id string) string
	PassthroughModelsForLinkedProvider(id string) []string
}

// Runtime is the Node runtime the sidecar bundles, as its VERSION file
// names it: process.version and the platform line (Go names).
type Runtime struct {
	NodeVersion  string
	GOOS, GOARCH string
}

var nodeVersionRe = lazyre.New(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// ParseRuntime reads almapack's VERSION file ("alma-server X", "node vX",
// "abi N", "platform os/arch").
func ParseRuntime(b []byte) (Runtime, bool) {
	var rt Runtime
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch k {
		case "node":
			rt.NodeVersion = v
		case "platform":
			rt.GOOS, rt.GOARCH, _ = strings.Cut(v, "/")
		}
	}
	_, _, ok := sdkPlatform(rt)
	return rt, ok
}

// sdkPlatform is the SDK's X-Stainless-OS and X-Stainless-Arch for the
// runtime (normalizePlatform, normalizeArch).
func sdkPlatform(rt Runtime) (osName, arch string, ok bool) {
	if !nodeVersionRe.MatchString(rt.NodeVersion) {
		return "", "", false
	}
	switch rt.GOOS {
	case "darwin":
		osName = "MacOS"
	case "windows":
		osName = "Windows"
	case "linux":
		osName = "Linux"
	case "freebsd":
		osName = "FreeBSD"
	case "openbsd":
		osName = "OpenBSD"
	default:
		return "", "", false
	}
	switch rt.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	default:
		return "", "", false
	}
	return osName, arch, true
}

// Preparer is what the Go prepare step reads.
type Preparer struct {
	// Row is the provider row (getProviderByIdFromDatabaseOnly), nil when
	// there is none.
	Row func(ctx context.Context, id string) (*jsonx.Object, error)
	// Caps is resolveModelCapabilities(providerId, model); false defers.
	Caps func(ctx context.Context, providerID, model string) (*jsonx.Object, bool)
	// ACP is the session manager Go runs, nil while Node owns the agents.
	ACP func() LinkedModels
	// Runtime is the bundled Node runtime; false defers.
	Runtime   func() (Runtime, bool)
	LookupEnv func(string) (string, bool)
	Logf      func(format string, args ...any)
	// Copilot is copilotService, nil while Node owns the accounts (G276:
	// a Copilot provider is then left to Node's prepare).
	Copilot func() CopilotTokens
}

// CopilotTokens is the part of copilot.Service the Copilot route uses:
// getTokenForAccount(id) and getToken().
type CopilotTokens interface {
	TokenForAccount(ctx context.Context, id string, custom [][2]string) (any, error)
	Token(ctx context.Context, custom [][2]string) (any, error)
}

// CopilotInGo: ALMA_NODE_PROXY_COPILOT=1 leaves a Copilot provider's
// prepare to Node again (G276).
func CopilotInGo() bool { return os.Getenv("ALMA_NODE_PROXY_COPILOT") != "1" }

// copilotHeaders is resolveProxyRoute's options.headers for a Copilot
// provider: COPILOT_REQUEST_HEADERS (electron/copilot-service.ts), then
// x-initiator and Openai-Intent, in the object's own order.
var copilotHeaders = [][2]string{
	{"Copilot-Integration-Id", "vscode-chat"},
	{"User-Agent", "GitHubCopilotChat/0.26.7"},
	{"Editor-Version", "vscode/1.104.1"},
	{"Editor-Plugin-Version", "copilot-chat/0.26.7"},
	{"editor-version", "vscode/1.104.1"},
	{"editor-plugin-version", "copilot-chat/0.26.7"},
	{"x-initiator", "agent"},
	{"Openai-Intent", "conversation-edits"},
}

// copilotKey is resolveProxyRoute's Copilot step: the short-lived token
// that replaces the API key. A failed exchange is the route's 500 (reply,
// with errBody's shape); ok false leaves the request to Node.
func (p *Preparer) copilotKey(ctx context.Context, row *jsonx.Object, logTag string, errBody func(string) *jsonx.Object) (key string, reply *jsonx.Object, ok bool) {
	if p.Copilot == nil || !CopilotInGo() {
		return "", nil, false
	}
	svc := p.Copilot()
	if svc == nil {
		return "", nil, false
	}
	var tok any
	var err error
	switch id := row.Val("copilotAccountId").(type) {
	case nil:
		tok, err = svc.Token(ctx, nil)
	case string:
		if id == "" {
			tok, err = svc.Token(ctx, nil)
		} else {
			tok, err = svc.TokenForAccount(ctx, id, nil)
		}
	default:
		return "", nil, false
	}
	if err != nil {
		p.logf("%s Error: %v", logTag, err)
		return "", prepReply(500, errBody(err.Error())), true
	}
	o, isObj := jsonx.AsObject(tok)
	if !isObj || o == nil {
		return "", nil, false
	}
	switch v := o.Val("token").(type) {
	case nil:
		return "", nil, true
	case string:
		return v, nil, true
	}
	return "", nil, false
}

func (p *Preparer) logf(format string, args ...any) {
	if p.Logf != nil {
		p.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (p *Preparer) lookupEnv(k string) bool {
	if p.LookupEnv != nil {
		_, ok := p.LookupEnv(k)
		return ok
	}
	_, ok := os.LookupEnv(k)
	return ok
}

func prepReply(status int, body *jsonx.Object) *jsonx.Object {
	return obj("kind", "reply", "status", float64(status), "body", jsonx.MarshalString(body))
}

func anthropicReplyError(typ, msg string) *jsonx.Object {
	return obj("type", "error", "error", obj("type", typ, "message", msg))
}

// prepareAnthropic is prepareProxyRequest for the Anthropic route; nil
// asks Node's.
func (s *Service) prepareAnthropic(ctx context.Context, providerID string, body any) *jsonx.Object {
	p := s.Prepare
	if p == nil || !PrepareInGo() || p.Row == nil || p.Caps == nil || p.ACP == nil || p.Runtime == nil {
		return nil
	}
	if providerID == "" {
		return prepReply(400, anthropicReplyError("invalid_request_error", "Provider ID is required in the URL path."))
	}
	if strings.HasPrefix(providerID, "plugin:") {
		return nil
	}
	in, ok := jsonx.AsObject(body)
	if !ok || in == nil {
		return nil
	}
	rt, ok := p.Runtime()
	if !ok || p.lookupEnv("OPENAI_ORG_ID") || p.lookupEnv("OPENAI_PROJECT_ID") {
		return nil
	}
	acp := p.ACP()
	if acp == nil {
		return nil
	}
	row, err := p.Row(ctx, providerID)
	if err != nil {
		return nil
	}
	if row == nil {
		return prepReply(404, anthropicReplyError("invalid_request_error", "Provider not found: "+providerID))
	}
	typ, ok1 := row.Val("type").(string)
	name, ok2 := row.Val("name").(string)
	if !ok1 || !ok2 {
		return nil
	}
	var baseURL string
	if typ == "google" {
		if !GoogleInGo() {
			return nil
		}
		baseURL = googleBaseURL(row.Val("baseURL"))
	} else if baseURL, ok = proxyBaseURL(typ, row.Val("baseURL")); !ok {
		return nil
	}
	apiKey, _ := row.Val("apiKey").(string)
	var extra [][2]string
	if typ == "copilot" {
		key, reply, ok := p.copilotKey(ctx, row, "[Anthropic API]", func(msg string) *jsonx.Object {
			return anthropicReplyError("api_error", msg)
		})
		if !ok {
			return nil
		}
		if reply != nil {
			return reply
		}
		apiKey, extra = key, copilotHeaders
	}
	if apiKey == "" {
		return prepReply(401, anthropicReplyError("authentication_error", "Provider "+name+" has no API key configured."))
	}
	if !headerSafe(apiKey) {
		return nil
	}

	model, ok := p.proxyModel(providerID, in, row, acp)
	if !ok {
		return nil
	}
	p.logf("[Anthropic API] Proxying to %s (provider: %s, model: %s)", baseURL, name, model)
	req := in.Clone()
	req.Set("model", model)
	a, ok := parseAnthropicRequest(req)
	if !ok {
		return nil
	}
	if typ == "google" {
		return p.googleAnswer(a, baseURL, apiKey)
	}
	caps, ok := p.Caps(ctx, providerID, a.model)
	if !ok || caps == nil {
		return nil
	}
	modelMax := 16384.0
	switch v := caps.Val("maxOutputTokens").(type) {
	case nil:
	case float64:
		if v != 0 {
			modelMax = v
		}
	case bool:
		if v {
			return nil
		}
	case string:
		if v != "" {
			return nil
		}
	default:
		return nil
	}
	maxTokens := math.Min(a.maxTokens, modelMax)

	cached := s.apiTypeOf(baseURL, a.model)
	ans := obj("kind", "go", "route", "anthropic", "stream", a.stream, "model", a.model, "baseUrl", baseURL)
	if cached != "" {
		p.logf("[Anthropic API] Using cached API type %q for model %q", cached, a.model)
		ans.Set("cachedApiType", cached)
	} else {
		ans.Set("cachedApiType", nil)
	}
	if cached != "responses" {
		if a.maxTokens > modelMax {
			p.logf("[Anthropic API] Capping max_tokens from %s to %s (model: %s)", jsonx.FormatNumber(a.maxTokens), jsonx.FormatNumber(modelMax), a.model)
		}
		chat, ok := sdkChatUpstream(baseURL, apiKey, extra, anthChatPayload(a, maxTokens, a.stream, p.logf), rt, 600000)
		if !ok {
			return nil
		}
		ans.Set("chat", chat)
	}
	payload, instr := anthResponsesPayload(a, maxTokens, a.stream)
	if instr != "" && a.stream {
		p.logf("[Anthropic API/Responses] Detected assistant prefill %q, moved to instructions", instr)
	}
	rh := []any{[]any{"Content-Type", "application/json"}, []any{"Authorization", "Bearer " + apiKey}}
	for _, h := range extra {
		rh = append(rh, []any{h[0], h[1]})
	}
	ans.Set("responses", obj(
		"url", baseURL+"/responses",
		"headers", rh,
		"body", jsonx.MarshalString(payload),
	))
	p.logf("[Anthropic API] Go serves the request (stream: %t)", a.stream)
	return ans
}

// headerSafe: the key goes into an Authorization header as is (Headers
// would trim or reject anything else).
func headerSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// proxyBaseURL is resolveProxyRoute's base URL for the Anthropic route;
// false for Google, whose route is googleAnswer's (googleBaseURL).
func proxyBaseURL(typ string, v any) (string, bool) {
	b, _ := v.(string)
	or := func(d string) (string, bool) {
		if b != "" {
			return b, true
		}
		return d, true
	}
	switch typ {
	case "google":
		return "", false
	case "copilot":
		return or("https://api.githubcopilot.com")
	case "openai":
		return or("https://api.openai.com/v1")
	case "openrouter":
		return or("https://openrouter.ai/api/v1")
	case "aihubmix":
		return aihubmixOpenAIBase(b), true
	case "deepseek":
		return or("https://api.deepseek.com")
	case "azure", "custom", "cloudflare-ai-gateway":
		return or("")
	case "moonshot":
		return or("https://api.moonshot.cn/v1")
	case "volcengine":
		return or("https://ark.cn-beijing.volces.com/api/v3")
	case "zai-coding-plan":
		return or("https://api.z.ai/api/coding/paas/v4")
	case "kimi-coding-plan":
		return or("https://api.kimi.com/coding/v1")
	case "ollama":
		return or("http://localhost:11434/v1")
	}
	return or("https://api.openai.com/v1")
}

// ProviderBaseURL is a provider's own OpenAI-compatible address: the one set
// on it, else its type's.
func ProviderBaseURL(typ, baseURL string) string {
	b, _ := proxyBaseURL(typ, baseURL)
	return b
}

// aihubmixOpenAIBase is resolveAihubmixOpenAIBaseURL (shared/lib/aihubmix.ts).
func aihubmixOpenAIBase(b string) string {
	n := strings.TrimRight(jsonx.TrimJS(b), "/")
	if n == "" || n == "https://aihubmix.com" || n == "https://aihubmix.com/v1" {
		return "https://api.inferera.com/v1"
	}
	return n
}

// proxyModel is the request's model after resolveProxyRoute: the ACP
// session's choice (resolveAcpProxyModel), the request's own, or the
// provider's first enabled model. false when Node would answer otherwise
// (a model zod rejects, a models column JS would spread oddly).
func (p *Preparer) proxyModel(providerID string, in, row *jsonx.Object, acp LinkedModels) (string, bool) {
	reqModel, hasModel := in.Get("model")
	known := acp.PassthroughModelsForLinkedProvider(providerID)
	models, _ := row.Get("models")
	enabled, isArr := models.([]any)
	if !isArr && models != nil {
		return "", false
	}
	for _, m := range enabled {
		if s, ok := m.(string); ok {
			known = append(known, s)
		}
	}
	avail, _ := row.Get("availableModels")
	switch av := avail.(type) {
	case nil:
	case []any:
		for _, m := range av {
			if mo, ok := jsonx.AsObject(m); ok && mo != nil {
				if s, ok := mo.Val("id").(string); ok {
					known = append(known, s)
				}
			}
		}
	default:
		return "", false
	}
	requested := ""
	if s, ok := reqModel.(string); ok {
		requested = jsonx.TrimJS(s)
	}
	sel := acpProxyModel(requested, acp.TargetModelForLinkedProvider(providerID), known)
	var target any = reqModel
	reqStr := "undefined"
	if hasModel {
		reqStr = jsonx.ToString(reqModel)
	}
	switch {
	case sel != "":
		target = sel
		p.logf("[Anthropic API] Model for ACP session request: %s -> %s", reqStr, sel)
	case hasModel && jsonx.Truthy(reqModel):
		p.logf("[Anthropic API] Using request model: %s", reqStr)
	case len(enabled) > 0:
		target = enabled[0]
		p.logf("[Anthropic API] No model specified, using first enabled model: %s", jsonx.ToString(target))
	}
	s, ok := target.(string)
	return s, ok
}

// acpProxyModel is resolveAcpProxyModel (electron/acp-proxy-model.ts) for
// a trimmed request model ("" for none); "" is undefined.
func acpProxyModel(requested, sessionTarget string, known []string) string {
	if requested != "" {
		set := map[string]bool{}
		for _, m := range known {
			if t := jsonx.TrimJS(m); t != "" {
				set[t] = true
			}
		}
		if set[requested] {
			return requested
		}
		if base := acpBaseModelID(requested); set[base] {
			return base
		}
	}
	if sessionTarget != "" {
		return sessionTarget
	}
	return requested
}

// acpBaseModelID is baseModelId: a trailing [variant] stripped
// (/\[[^\]]*\]$/).
func acpBaseModelID(m string) string {
	if !strings.HasSuffix(m, "]") {
		return m
	}
	inner := m[:len(m)-1]
	from := strings.LastIndex(inner, "]") + 1
	i := strings.Index(inner[from:], "[")
	if i < 0 {
		return m
	}
	return m[:from+i]
}

// anthReq is the request as anthropicMessagesRequestSchema parses it.
type anthReq struct {
	model      string
	messages   []anthMsg
	maxTokens  float64
	sysOn      bool // `if (body.system)`
	sysText    string
	stop       any // undefined or []any
	stream     bool
	temp, topP any // undefined or float64
	topK       any // undefined or float64 (Gemini's)
	tools      []*jsonx.Object
	toolChoice *jsonx.Object
}

type anthMsg struct {
	role   string
	isText bool
	text   string
	blocks []*jsonx.Object
}

const maxSafeInt = 1<<53 - 1

func safeInt(f float64) bool { return f == math.Trunc(f) && math.Abs(f) <= maxSafeInt }

// optional is a z.optional() key: absent passes, anything else must pass ok.
func optional(o *jsonx.Object, k string, ok func(v any) bool) bool {
	v, has := o.Get(k)
	return !has || ok(v)
}

func isStr(v any) bool { _, ok := v.(string); return ok }

func isBool(v any) bool { _, ok := v.(bool); return ok }

// validRecord is z.record(z.string(), z.unknown()) whose output JSON
// equals its input's: a plain object, no own "__proto__" key (zod's copy
// would set the prototype instead).
func validRecord(v any) bool {
	o, ok := jsonx.AsObject(v)
	return ok && o != nil && !o.Has("__proto__")
}

func asObj(v any) *jsonx.Object {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	return o
}

func unit(v any) bool {
	f, ok := v.(float64)
	return ok && f >= 0 && f <= 1
}

// parseAnthropicRequest is anthropicMessagesRequestSchema.safeParse; false
// for a body it rejects (Node answers with zod's issues) or one Go's
// conversion would read otherwise than JS.
func parseAnthropicRequest(b *jsonx.Object) (*anthReq, bool) {
	r := &anthReq{stop: undefined, temp: undefined, topP: undefined, topK: undefined}
	var ok bool
	if r.model, ok = b.Val("model").(string); !ok {
		return nil, false
	}
	msgs, ok := b.Val("messages").([]any)
	if !ok {
		return nil, false
	}
	for _, m := range msgs {
		mo := asObj(m)
		if mo == nil {
			return nil, false
		}
		msg := anthMsg{}
		msg.role, _ = mo.Val("role").(string)
		if msg.role != "user" && msg.role != "assistant" && msg.role != "system" {
			return nil, false
		}
		switch c := mo.Val("content").(type) {
		case string:
			msg.isText, msg.text = true, c
		case []any:
			for _, bl := range c {
				bo := asObj(bl)
				if bo == nil || !validBlock(bo) {
					return nil, false
				}
				msg.blocks = append(msg.blocks, bo)
			}
		default:
			return nil, false
		}
		r.messages = append(r.messages, msg)
	}
	if r.maxTokens, ok = b.Val("max_tokens").(float64); !ok || !safeInt(r.maxTokens) || r.maxTokens < 1 {
		return nil, false
	}
	if v, has := b.Get("system"); has {
		switch x := v.(type) {
		case string:
			r.sysOn, r.sysText = x != "", x
		case []any:
			parts := make([]string, 0, len(x))
			for _, e := range x {
				eo := asObj(e)
				if eo == nil || eo.Val("type") != "text" {
					return nil, false
				}
				t, ok := eo.Val("text").(string)
				if !ok {
					return nil, false
				}
				parts = append(parts, t)
			}
			r.sysOn, r.sysText = true, strings.Join(parts, "\n")
		default:
			return nil, false
		}
	}
	if !optional(b, "metadata", func(v any) bool {
		o := asObj(v)
		return o != nil && optional(o, "user_id", isStr)
	}) {
		return nil, false
	}
	if v, has := b.Get("stop_sequences"); has {
		a, ok := v.([]any)
		if !ok {
			return nil, false
		}
		for _, e := range a {
			if !isStr(e) {
				return nil, false
			}
		}
		r.stop = a
	}
	if v, has := b.Get("stream"); has {
		if r.stream, ok = v.(bool); !ok {
			return nil, false
		}
	}
	if v, has := b.Get("temperature"); has {
		if !unit(v) {
			return nil, false
		}
		r.temp = v
	}
	if v, has := b.Get("top_p"); has {
		if !unit(v) {
			return nil, false
		}
		r.topP = v
	}
	if v, has := b.Get("top_k"); has {
		if f, ok := v.(float64); !ok || !safeInt(f) || f < 0 {
			return nil, false
		}
		r.topK = v
	}
	if v, has := b.Get("tools"); has {
		a, ok := v.([]any)
		if !ok {
			return nil, false
		}
		for _, e := range a {
			t := asObj(e)
			if t == nil || !isStr(t.Val("name")) || !optional(t, "description", isStr) || !validRecord(t.Val("input_schema")) {
				return nil, false
			}
			r.tools = append(r.tools, t)
		}
	}
	if v, has := b.Get("tool_choice"); has {
		t := asObj(v)
		if t == nil {
			return nil, false
		}
		switch t.Val("type") {
		case "auto", "any":
		case "tool":
			if !isStr(t.Val("name")) {
				return nil, false
			}
		default:
			return nil, false
		}
		r.toolChoice = t
	}
	return r, true
}

var imageTypes = map[any]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

// validBlock is anthropicContentBlockSchema, plus a tool result whose text
// Go joins as JS does.
func validBlock(o *jsonx.Object) bool {
	switch o.Val("type") {
	case "text":
		return isStr(o.Val("text"))
	case "image":
		src := asObj(o.Val("source"))
		return src != nil && src.Val("type") == "base64" && imageTypes[src.Val("media_type")] && isStr(src.Val("data"))
	case "tool_use":
		return isStr(o.Val("id")) && isStr(o.Val("name")) && validRecord(o.Val("input"))
	case "tool_result":
		if !isStr(o.Val("tool_use_id")) || !optional(o, "is_error", isBool) {
			return false
		}
		if !optional(o, "content", func(v any) bool { _, a := v.([]any); return isStr(v) || a }) {
			return false
		}
		_, ok := toolResultText(o)
		return ok
	}
	return false
}

// toolResultText is a tool_result block's content as both converters read
// it ("Error: " prefixed for is_error); false where JS would throw (a null
// element) or join a non-string.
func toolResultText(o *jsonx.Object) (string, bool) {
	s := ""
	switch c := o.Val("content").(type) {
	case string:
		s = c
	case []any:
		parts := []string{}
		for _, e := range c {
			if e == nil {
				return "", false
			}
			eo := asObj(e)
			if eo == nil || eo.Val("type") != "text" {
				continue
			}
			switch t := eo.Val("text").(type) {
			case nil:
				parts = append(parts, "")
			case string:
				parts = append(parts, t)
			default:
				return "", false
			}
		}
		s = strings.Join(parts, "\n")
	}
	if o.Val("is_error") == true {
		s = "Error: " + s
	}
	return s, true
}

func blockText(o *jsonx.Object) string { s, _ := o.Val("text").(string); return s }

func nonBlank(s string) bool { return jsonx.TrimJS(s) != "" }

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// prefillOf is detectAssistantPrefill.
func prefillOf(msgs []anthMsg) (string, bool) {
	if len(msgs) == 0 {
		return "", false
	}
	last := msgs[len(msgs)-1]
	if last.role != "assistant" {
		return "", false
	}
	text := last.text
	if !last.isText {
		var b strings.Builder
		for _, bl := range last.blocks {
			if bl.Val("type") == "text" {
				b.WriteString(blockText(bl))
			}
		}
		text = b.String()
	}
	t := jsonx.TrimJS(text)
	if utf16Len(t) <= 10 && (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) {
		return t, true
	}
	return "", false
}

func prefillInstruction(p string) string {
	return "\n\nIMPORTANT: Your response must start with \"" + p + "\" and be valid JSON."
}

func imageDataURL(b *jsonx.Object) string {
	src := asObj(b.Val("source"))
	mt, _ := src.Val("media_type").(string)
	data, _ := src.Val("data").(string)
	return "data:" + mt + ";base64," + data
}

func toolCallID(v any) string { s, _ := slice64(v, "id").(string); return s }

func systemMsgText(m anthMsg) string {
	if m.isText {
		if nonBlank(m.text) {
			return m.text
		}
		return ""
	}
	var parts []string
	for _, b := range m.blocks {
		if b.Val("type") == "text" {
			if t := blockText(b); nonBlank(t) {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// anthChatPayload is buildAnthropicChatPayload (convertToOpenAIMessages,
// convertToOpenAITools, convertToolChoice) with the capped max tokens.
func anthChatPayload(a *anthReq, maxTokens float64, stream bool, logf func(string, ...any)) *jsonx.Object {
	messages := []any{}
	pre, hasPre := prefillOf(a.messages)
	sys := ""
	if a.sysOn {
		sys = a.sysText
	}
	if hasPre {
		sys += prefillInstruction(pre)
		logf("[Anthropic API] Detected assistant prefill %q, moved to system prompt", pre)
	}
	if sys != "" {
		messages = append(messages, obj("role", "system", "content", sys))
	}
	msgs := a.messages
	if hasPre {
		msgs = msgs[:len(msgs)-1]
	}
	pushSystem := func(text string) {
		if text == "" {
			return
		}
		if len(messages) > 0 {
			if prev, ok := messages[len(messages)-1].(*jsonx.Object); ok && prev.Val("role") == "system" {
				if s, ok := prev.Val("content").(string); ok {
					messages[len(messages)-1] = obj("role", "system", "content", s+"\n\n"+text)
					return
				}
			}
		}
		messages = append(messages, obj("role", "system", "content", text))
	}
	pendingToolCalls := false
	var deferredSystem []string
	flushDeferred := func() {
		for _, text := range deferredSystem {
			pushSystem(text)
		}
		deferredSystem = deferredSystem[:0]
	}
	for _, m := range msgs {
		if m.role == "system" {
			if text := systemMsgText(m); text != "" {
				if pendingToolCalls {
					deferredSystem = append(deferredSystem, text)
				} else {
					pushSystem(text)
				}
			}
			continue
		}
		if m.isText {
			if nonBlank(m.text) {
				if pendingToolCalls {
					flushDeferred()
					pendingToolCalls = false
				}
				messages = append(messages, obj("role", m.role, "content", m.text))
			}
			continue
		}
		if m.role == "user" {
			parts, tools := []any{}, []any{}
			for _, b := range m.blocks {
				switch b.Val("type") {
				case "text":
					if t := blockText(b); nonBlank(t) {
						parts = append(parts, obj("type", "text", "text", t))
					}
				case "image":
					parts = append(parts, obj("type", "image_url", "image_url", obj("url", imageDataURL(b))))
				case "tool_result":
					text, _ := toolResultText(b)
					tools = append(tools, obj("role", "tool", "tool_call_id", toolCallID(b.Val("tool_use_id")), "content", text))
				}
			}
			if len(tools) > 0 {
				if len(parts) > 0 {
					messages = append(messages, obj("role", "user", "content", parts))
				}
				messages = append(messages, tools...)
				if pendingToolCalls {
					pendingToolCalls = false
					flushDeferred()
				}
			} else if len(parts) > 0 {
				if pendingToolCalls {
					flushDeferred()
					pendingToolCalls = false
				}
				messages = append(messages, obj("role", "user", "content", parts))
			}
			continue
		}
		texts, calls := []string{}, []any{}
		for _, b := range m.blocks {
			switch b.Val("type") {
			case "text":
				if t := blockText(b); nonBlank(t) {
					texts = append(texts, t)
				}
			case "tool_use":
				calls = append(calls, obj("id", toolCallID(b.Val("id")), "type", "function",
					"function", obj("name", b.Val("name"), "arguments", jsonx.MarshalString(b.Val("input")))))
			}
		}
		switch {
		case len(calls) > 0:
			if pendingToolCalls {
				flushDeferred()
			}
			content := " "
			if len(texts) > 0 {
				content = strings.Join(texts, "\n")
			}
			messages = append(messages, obj("role", "assistant", "content", content, "tool_calls", calls))
			pendingToolCalls = true
		case len(texts) > 0:
			if pendingToolCalls {
				flushDeferred()
				pendingToolCalls = false
			}
			messages = append(messages, obj("role", "assistant", "content", strings.Join(texts, "\n")))
		}
	}
	flushDeferred()
	var tools any = undefined
	if len(a.tools) > 0 {
		list := make([]any, len(a.tools))
		for i, t := range a.tools {
			desc, has := t.Get("description")
			if !has {
				desc = undefined
			}
			list[i] = obj("type", "function", "function", obj("name", t.Val("name"), "description", desc, "parameters", t.Val("input_schema")))
		}
		tools = list
	}
	var choice any = undefined
	if a.toolChoice != nil {
		switch a.toolChoice.Val("type") {
		case "auto":
			choice = "auto"
		case "any":
			choice = "required"
		case "tool":
			choice = obj("type", "function", "function", obj("name", a.toolChoice.Val("name")))
		}
	}
	p := obj("model", a.model, "messages", messages)
	if stream {
		p.Set("stream", true)
		p.Set("stream_options", obj("include_usage", true))
	}
	p.Set("max_completion_tokens", maxTokens)
	setv(p, "temperature", a.temp)
	setv(p, "top_p", a.topP)
	setv(p, "stop", a.stop)
	setv(p, "tools", tools)
	setv(p, "tool_choice", choice)
	return p
}

// anthResponsesPayload is buildAnthropicResponsesRequest's payload
// (convertToResponsesInput, convertToResponsesTools), and the prefill it
// moved into the instructions ("" for none).
func anthResponsesPayload(a *anthReq, maxTokens float64, stream bool) (*jsonx.Object, string) {
	var instructions any
	if a.sysOn {
		instructions = a.sysText
	}
	pre, hasPre := prefillOf(a.messages)
	msgs := a.messages
	if hasPre {
		s, _ := instructions.(string)
		instructions = s + prefillInstruction(pre)
		msgs = msgs[:len(msgs)-1]
	}
	input := []any{}
	pushSystem := func(text string) {
		if text == "" {
			return
		}
		if len(input) > 0 {
			if prev, ok := input[len(input)-1].(*jsonx.Object); ok && prev.Val("type") == "message" && prev.Val("role") == "system" {
				if parts, ok := prev.Val("content").([]any); ok && len(parts) == 1 {
					if part, ok := parts[0].(*jsonx.Object); ok && part.Val("type") == "input_text" {
						if s, ok := part.Val("text").(string); ok {
							input[len(input)-1] = obj("type", "message", "role", "system", "content", []any{obj("type", "input_text", "text", s+"\n\n"+text)})
							return
						}
					}
				}
			}
		}
		input = append(input, obj("type", "message", "role", "system", "content", []any{obj("type", "input_text", "text", text)}))
	}
	pendingToolCalls := false
	var deferredSystem []string
	flushDeferred := func() {
		for _, text := range deferredSystem {
			pushSystem(text)
		}
		deferredSystem = deferredSystem[:0]
	}
	for _, m := range msgs {
		if m.role == "system" {
			if text := systemMsgText(m); text != "" {
				if pendingToolCalls {
					deferredSystem = append(deferredSystem, text)
				} else {
					pushSystem(text)
				}
			}
			continue
		}
		if m.isText {
			if nonBlank(m.text) {
				if pendingToolCalls {
					flushDeferred()
					pendingToolCalls = false
				}
				kind := "input_text"
				if m.role == "assistant" {
					kind = "output_text"
				}
				input = append(input, obj("type", "message", "role", m.role, "content", []any{obj("type", kind, "text", m.text)}))
			}
			continue
		}
		if m.role == "user" {
			parts := []any{}
			hasToolResult := false
			for _, b := range m.blocks {
				switch b.Val("type") {
				case "text":
					if t := blockText(b); nonBlank(t) {
						parts = append(parts, obj("type", "input_text", "text", t))
					}
				case "image":
					parts = append(parts, obj("type", "input_image", "image_url", imageDataURL(b)))
				case "tool_result":
					text, _ := toolResultText(b)
					hasToolResult = true
					input = append(input, obj("type", "function_call_output", "call_id", toolCallID(b.Val("tool_use_id")), "output", text))
				}
			}
			if hasToolResult && pendingToolCalls {
				pendingToolCalls = false
				flushDeferred()
			}
			if len(parts) > 0 {
				if pendingToolCalls {
					flushDeferred()
					pendingToolCalls = false
				}
				input = append(input, obj("type", "message", "role", "user", "content", parts))
			}
			continue
		}
		texts := []string{}
		var toolUses []*jsonx.Object
		for _, b := range m.blocks {
			switch b.Val("type") {
			case "text":
				if t := blockText(b); nonBlank(t) {
					texts = append(texts, t)
				}
			case "tool_use":
				toolUses = append(toolUses, b)
			}
		}
		if len(toolUses) > 0 || len(texts) > 0 {
			if pendingToolCalls {
				flushDeferred()
				pendingToolCalls = false
			}
			for _, b := range toolUses {
				input = append(input, obj("type", "function_call", "call_id", toolCallID(b.Val("id")), "name", b.Val("name"),
					"arguments", jsonx.MarshalString(b.Val("input"))))
			}
			if len(texts) > 0 {
				input = append(input, obj("type", "message", "role", "assistant", "content",
					[]any{obj("type", "output_text", "text", strings.Join(texts, "\n"))}))
			}
			if len(toolUses) > 0 {
				pendingToolCalls = true
			}
		}
	}
	flushDeferred()
	var tools any = undefined
	if len(a.tools) > 0 {
		list := make([]any, len(a.tools))
		for i, t := range a.tools {
			desc, has := t.Get("description")
			if !has {
				desc = undefined
			}
			list[i] = obj("type", "function", "name", t.Val("name"), "description", desc, "parameters", t.Val("input_schema"))
		}
		tools = list
	}
	p := obj("model", a.model, "input", input)
	p.Set("instructions", instructions)
	p.Set("max_output_tokens", maxTokens)
	setv(p, "temperature", a.temp)
	setv(p, "top_p", a.topP)
	setv(p, "tools", tools)
	p.Set("stream", stream)
	if !hasPre {
		pre = ""
	}
	return p, pre
}

// sdkChatUpstream is sdkChatRequest: the request
// `client.chat.completions.create(payload)` sends first, for a base URL
// the WHATWG URL parser keeps as written, with the client's timeout (the
// SDK default, 600000, unless the route sets one).
//
// extra is the client's defaultHeaders (options.headers): buildHeaders lets
// each name in it replace the SDK's own (object keys overwrite, never
// append), and the body's content-type comes after it.
func sdkChatUpstream(baseURL, apiKey string, extra [][2]string, payload *jsonx.Object, rt Runtime, timeoutMs float64) (*jsonx.Object, bool) {
	osName, arch, ok := sdkPlatform(rt)
	if !ok || !simpleBaseURL(baseURL) {
		return nil, false
	}
	u := baseURL + "/chat/completions"
	if strings.HasSuffix(baseURL, "/") {
		u = baseURL + "chat/completions"
	}
	// Headers' own order: lower-cased names, sorted.
	hs := []any{
		[]any{"accept", "application/json"},
		[]any{"authorization", "Bearer " + apiKey},
		[]any{"content-type", "application/json"},
		[]any{"user-agent", "OpenAI/JS " + SDKVersion},
		[]any{"x-stainless-arch", arch},
		[]any{"x-stainless-lang", "js"},
		[]any{"x-stainless-os", osName},
		[]any{"x-stainless-package-version", SDKVersion},
		[]any{"x-stainless-retry-count", "0"},
		[]any{"x-stainless-runtime", "node"},
		[]any{"x-stainless-runtime-version", rt.NodeVersion},
	}
	if len(extra) > 0 {
		hs = mergeSDKHeaders(hs, extra)
	}
	return obj("url", u, "headers", hs, "body", jsonx.MarshalString(payload), "timeoutMs", timeoutMs, "maxRetries", 2.0), true
}

// simpleBaseURL: an http(s) base URL `new URL(base + path).toString()`
// leaves as written (no userinfo, query, fragment, escapes, dot segments,
// upper-case or IDN host, IPv6, IPv4 shorthand, or default port).
func simpleBaseURL(base string) bool {
	rest, defPort := "", ""
	switch {
	case strings.HasPrefix(base, "https://"):
		rest, defPort = base[len("https://"):], "443"
	case strings.HasPrefix(base, "http://"):
		rest, defPort = base[len("http://"):], "80"
	default:
		return false
	}
	hostport, path := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		hostport, path = rest[:i], rest[i:]
	}
	host, port, hasPort := strings.Cut(hostport, ":")
	if hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || port == "" || port[0] == '0' || n > 65535 || port == defPort {
			return false
		}
		for _, c := range port {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	if host == "" || strings.Contains(host, "xn--") {
		return false
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return false
		}
	}
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	if lastLabel := labels[len(labels)-1]; lastLabel == "" || lastLabel[0] >= '0' && lastLabel[0] <= '9' {
		// WHATWG reads a host ending in a number as IPv4: only the
		// canonical dotted quad stays as written.
		if strings.HasSuffix(host, ".") || len(labels) != 4 {
			return false
		}
		for _, l := range labels {
			n, err := strconv.Atoi(l)
			if err != nil || n > 255 || strconv.Itoa(n) != l {
				return false
			}
		}
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
		for _, c := range seg {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)) {
				return false
			}
		}
	}
	return true
}

// apiTypeOf is getModelApiType ("" for none).
func (s *Service) apiTypeOf(baseURL, model string) string {
	s.typesMu.Lock()
	defer s.typesMu.Unlock()
	return s.apiTypes[baseURL+":"+model]
}

// markAPIType is markModelAsChatCompletions / markModelAsResponsesApiRequired.
func (s *Service) markAPIType(baseURL, model, typ string) {
	key := baseURL + ":" + model
	s.typesMu.Lock()
	defer s.typesMu.Unlock()
	if s.apiTypes == nil {
		s.apiTypes = map[string]string{}
	}
	switch typ {
	case "chat":
		if _, ok := s.apiTypes[key]; !ok {
			s.apiTypes[key] = "chat"
			log.Printf("[Anthropic API] Cached: model %q supports Chat Completions API", model)
		}
	case "responses":
		s.apiTypes[key] = "responses"
		log.Printf("[Anthropic API] Cached: model %q requires Responses API", model)
	}
}

// mergeSDKHeaders is buildHeaders over the SDK's headers and defaultHeaders
// (extra), the content-type kept, in Headers' order: lower-cased, sorted.
func mergeSDKHeaders(hs []any, extra [][2]string) []any {
	m := map[string]string{}
	for _, h := range hs {
		kv := h.([]any)
		m[kv[0].(string)] = kv[1].(string)
	}
	ct := m["content-type"]
	for _, kv := range extra {
		m[strings.ToLower(kv[0])] = strings.Trim(kv[1], " \t\r\n")
	}
	m["content-type"] = ct
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, k := range names {
		out = append(out, []any{k, m[k]})
	}
	return out
}

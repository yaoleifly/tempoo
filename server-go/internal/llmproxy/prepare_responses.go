package llmproxy

import (
	"context"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G272: the Responses route (`/proxy/:providerId/v1/responses`, what the
// Codex ACP agent sends) prepares in Go as the Anthropic route does
// (G271): resolveProxyRoute's provider, key and model, the
// createResponseParamsSchema parse, buildResponseObject and
// buildChatCompletionPayload (electron/responses-api.ts), and the SDK's
// first chat request. Anything it does not mirror is Node's
// prepareProxyRequest, as before.

// respTimeoutMs is RESPONSES_UPSTREAM_TIMEOUT_MS.
const respTimeoutMs = 90000

// respMaxOutput is buildChatCompletionPayload's MAX_OUTPUT_SIZE.
const respMaxOutput = 10_000_000

func respReplyError(msg, typ, code string) *jsonx.Object {
	return obj("error", obj("message", msg, "type", typ, "code", code))
}

// prepareResponses is prepareProxyRequest for the Responses route; nil
// asks Node's.
func (s *Service) prepareResponses(ctx context.Context, providerID, auth string, hasAuth bool, body any) *jsonx.Object {
	p := s.Prepare
	if p == nil || !PrepareInGo() || p.Row == nil || p.ACP == nil || p.Runtime == nil {
		return nil
	}
	if providerID == "" {
		return prepReply(400, respReplyError("Provider ID is required in the URL path.", "invalid_request_error", "missing_provider_id"))
	}
	if strings.HasPrefix(providerID, "plugin:") {
		return nil
	}
	in, ok := jsonx.AsObject(body)
	if !ok {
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
		return prepReply(404, respReplyError("Provider not found: "+providerID, "invalid_request_error", "provider_not_found"))
	}
	typ, ok1 := row.Val("type").(string)
	name, ok2 := row.Val("name").(string)
	if !ok1 || !ok2 {
		return nil
	}
	switch typ {
	case "zai-coding-plan", "kimi-coding-plan", "google":
		// The Responses route never had these cases: the default applies.
		typ = "openai"
	}
	baseURL, ok := proxyBaseURL(typ, row.Val("baseURL"))
	if !ok {
		return nil
	}
	apiKey := ""
	if hasAuth && strings.HasPrefix(auth, "Bearer ") {
		apiKey = auth[len("Bearer "):]
	}
	var extra [][2]string
	if typ == "copilot" {
		key, reply, ok := p.copilotKey(ctx, row, "[Responses API]", func(msg string) *jsonx.Object {
			return respReplyError(msg, "internal_server_error", "server_error")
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
		return prepReply(401, respReplyError("API key is required. Provide it via Authorization header.", "authentication_error", "missing_api_key"))
	}
	if !headerSafe(apiKey) {
		return nil
	}

	model, ok := p.responsesModel(providerID, in, row, acp)
	if !ok {
		return nil
	}
	p.logf("[Responses API] Proxying to %s (provider: %s, model: %s)", baseURL, name, model)
	req := in.Clone()
	req.Set("model", model)
	r, ok := parseResponsesRequest(req)
	if !ok {
		return nil
	}
	payload, ok := respChatPayload(r)
	if !ok {
		return nil
	}
	chat, ok := sdkChatUpstream(baseURL, apiKey, extra, payload, rt, respTimeoutMs)
	if !ok {
		return nil
	}
	p.logf("[Responses API] Go serves the request (stream: %t)", r.stream)
	return obj("kind", "go", "route", "responses", "stream", r.stream, "responseObject", s.responseObjectOf(r), "chat", chat)
}

// responsesModel is resolveProxyRoute's model on the Responses route: the
// ACP session's choice, the request's own, or the provider's first
// enabled model; false when Node would answer otherwise.
func (p *Preparer) responsesModel(providerID string, in, row *jsonx.Object, acp LinkedModels) (string, bool) {
	reqModel, has := in.Get("model")
	reqStr := "undefined"
	if has {
		reqStr = jsonx.ToString(reqModel)
	}
	target := reqModel
	if sel := acp.TargetModelForLinkedProvider(providerID); sel != "" {
		target = sel
		p.logf("[Responses API] Using user-selected model from ACP session: %s -> %s", reqStr, sel)
	} else if has && jsonx.Truthy(reqModel) {
		p.logf("[Responses API] Using request model: %s", reqStr)
	} else {
		switch m := row.Val("models").(type) {
		case nil:
		case []any:
			if len(m) > 0 {
				target = m[0]
				p.logf("[Responses API] No model specified, using first enabled model: %s", jsonx.ToString(target))
			}
		default:
			return "", false
		}
	}
	str, ok := target.(string)
	return str, ok
}

// respReq is the request as createResponseParamsSchema parses it.
type respReq struct {
	input        any             // a string input, else undefined
	items        []*jsonx.Object // the parsed items the conversion reads (nil: dropped)
	instructions any             // nil or string
	maxOut       any             // nil or float64
	metadata     any             // nil or *jsonx.Object
	model        string
	reasoning    any // undefined, nil or {effort, summary}
	stream       bool
	temp, topP   float64
	text         any // undefined or {format}
	toolChoice   any // undefined, string or {type, name}
	tools        any // undefined or []any
}

func respEnum(v any, vals ...string) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, x := range vals {
		if s == x {
			return true
		}
	}
	return false
}

func respStrMax(v any, n int) bool {
	s, ok := v.(string)
	return ok && utf16Len(s) <= n
}

func respNum(v any, lo, hi float64) bool {
	f, ok := v.(float64)
	return ok && f >= lo && f <= hi
}

// respTypeDefault is `type: z.enum(['message']).default('message')`.
func respTypeDefault(o *jsonx.Object) bool {
	v, has := o.Get("type")
	return !has || v == "message"
}

var respStatus = []string{"in_progress", "completed", "incomplete"}

// parseResponsesRequest is createResponseParamsSchema.safeParse; false for
// a body it rejects (Node answers with zod's issues) or one Go would read
// otherwise than JS.
func parseResponsesRequest(b *jsonx.Object) (*respReq, bool) {
	r := &respReq{input: undefined, reasoning: undefined, text: undefined, toolChoice: undefined, tools: undefined}
	strs := func(v any) bool {
		a, ok := v.([]any)
		if !ok {
			return false
		}
		for _, x := range a {
			if !isStr(x) {
				return false
			}
		}
		return true
	}
	if !optional(b, "include", strs) || !optional(b, "store", isBool) ||
		!optional(b, "previous_response_id", func(v any) bool { return v == nil || isStr(v) }) {
		return nil, false
	}

	switch in := b.Val("input").(type) {
	case string:
		r.input = in
	case []any:
		for _, v := range in {
			it, ok := parseRespItem(v)
			if !ok {
				return nil, false
			}
			r.items = append(r.items, it)
		}
	default:
		return nil, false
	}

	switch v := b.Val("instructions").(type) {
	case nil, string:
		r.instructions = v
	default:
		return nil, false
	}
	switch v := b.Val("max_output_tokens").(type) {
	case nil:
	case float64:
		if !safeInt(v) || v < 0 {
			return nil, false
		}
		r.maxOut = v
	default:
		return nil, false
	}
	if v := b.Val("metadata"); v != nil {
		m, ok := jsonx.AsObject(v)
		if !ok || !validRecord(m) || m.Len() > 16 {
			return nil, false
		}
		for _, k := range m.Keys() {
			if utf16Len(k) > 64 || !respStrMax(m.Val(k), 512) {
				return nil, false
			}
		}
		r.metadata = m.Clone()
	}
	model, ok := b.Val("model").(string)
	if !ok {
		return nil, false
	}
	r.model = model

	if v, has := b.Get("reasoning"); has {
		if v == nil {
			r.reasoning = nil
		} else {
			o, ok := jsonx.AsObject(v)
			if !ok {
				return nil, false
			}
			var effort, summary any = "medium", nil
			if e, has := o.Get("effort"); has {
				if !respEnum(e, "low", "medium", "high") {
					return nil, false
				}
				effort = e
			}
			if sm := o.Val("summary"); sm != nil {
				if !respEnum(sm, "auto", "concise", "detailed") {
					return nil, false
				}
				summary = sm
			}
			r.reasoning = obj("effort", effort, "summary", summary)
		}
	}
	if v, has := b.Get("stream"); has {
		bv, ok := v.(bool)
		if !ok {
			return nil, false
		}
		r.stream = bv
	}
	r.temp, r.topP = 1, 1
	if v, has := b.Get("temperature"); has {
		if !respNum(v, 0, 2) {
			return nil, false
		}
		r.temp = v.(float64)
	}
	if v, has := b.Get("top_p"); has {
		if !unit(v) {
			return nil, false
		}
		r.topP = v.(float64)
	}
	if v, has := b.Get("text"); has {
		o := asObj(v)
		if o == nil {
			return nil, false
		}
		f, ok := parseRespFormat(asObj(o.Val("format")))
		if !ok {
			return nil, false
		}
		r.text = obj("format", f)
	}
	if v, has := b.Get("tool_choice"); has {
		switch {
		case respEnum(v, "auto", "none", "required"):
			r.toolChoice = v
		case asObj(v) != nil && asObj(v).Val("type") == "function" && isStr(asObj(v).Val("name")):
			r.toolChoice = obj("type", "function", "name", asObj(v).Val("name"))
		default:
			return nil, false
		}
	}
	if v, has := b.Get("tools"); has {
		list, ok := v.([]any)
		if !ok {
			return nil, false
		}
		tools := make([]any, 0, len(list))
		for _, t := range list {
			pt, ok := parseRespTool(asObj(t))
			if !ok {
				return nil, false
			}
			tools = append(tools, pt)
		}
		r.tools = tools
	}
	return r, true
}

// parseRespItem is one `input` item: the union's first option that
// parses (the second never does past the first). A catch-all item of
// another type is dropped by the conversion (nil); one of a type the
// conversion reads raw is Node's.
func parseRespItem(v any) (*jsonx.Object, bool) {
	o := asObj(v)
	if o == nil {
		return nil, false
	}
	if m, ok := respUserMessage(o); ok {
		return m, true
	}
	if m, ok := respAssistantMessage(o); ok {
		return m, true
	}
	optKey := func(k string, ok func(any) bool) bool { return optional(o, k, ok) }
	str := func(k string) bool { return isStr(o.Val(k)) }
	status := func(v any) bool { return respEnum(v, respStatus...) }
	switch o.Val("type") {
	case "function_call":
		if optKey("id", isStr) && str("call_id") && str("name") && str("arguments") && optKey("status", status) {
			return obj("type", "function_call", "call_id", o.Val("call_id"), "name", o.Val("name"), "arguments", o.Val("arguments")), true
		}
	case "function_call_output":
		if str("call_id") && str("output") && optKey("id", isStr) && optKey("status", status) {
			return obj("type", "function_call_output", "call_id", o.Val("call_id"), "output", o.Val("output")), true
		}
	}
	switch t := o.Val("type").(type) {
	case string:
		if t == "message" || t == "function_call" || t == "function_call_output" {
			return nil, false
		}
		return nil, true
	}
	return nil, false
}

// respUserMessage is the first option: any role, string or input content.
func respUserMessage(o *jsonx.Object) (*jsonx.Object, bool) {
	if !respTypeDefault(o) || !respEnum(o.Val("role"), "user", "assistant", "system", "developer") {
		return nil, false
	}
	var content any
	switch c := o.Val("content").(type) {
	case string:
		content = c
	case []any:
		parts := make([]any, 0, len(c))
		for _, x := range c {
			e := asObj(x)
			switch {
			case e == nil:
				return nil, false
			case e.Val("type") == "input_text" && isStr(e.Val("text")):
				parts = append(parts, obj("type", "input_text", "text", e.Val("text")))
			case e.Val("type") == "input_image" && isStr(e.Val("image_url")):
				parts = append(parts, obj("type", "input_image", "image_url", e.Val("image_url")))
			default:
				return nil, false
			}
		}
		content = parts
	default:
		return nil, false
	}
	return obj("type", "message", "role", o.Val("role"), "content", content), true
}

// respAssistantMessage is the third option: an assistant's output text
// and refusals.
func respAssistantMessage(o *jsonx.Object) (*jsonx.Object, bool) {
	if !respTypeDefault(o) || o.Val("role") != "assistant" || !optional(o, "id", isStr) ||
		!optional(o, "status", func(v any) bool { return respEnum(v, respStatus...) }) {
		return nil, false
	}
	list, ok := o.Val("content").([]any)
	if !ok {
		return nil, false
	}
	records := func(v any) bool {
		if v == nil {
			return true
		}
		a, ok := v.([]any)
		if !ok {
			return false
		}
		for _, x := range a {
			if asObj(x) == nil {
				return false
			}
		}
		return true
	}
	parts := make([]any, 0, len(list))
	for _, x := range list {
		e := asObj(x)
		switch {
		case e == nil:
			return nil, false
		case e.Val("type") == "output_text" && isStr(e.Val("text")) && optional(e, "annotations", records) && optional(e, "logprobs", records):
			parts = append(parts, obj("type", "output_text", "text", e.Val("text")))
		case e.Val("type") == "refusal" && isStr(e.Val("refusal")):
			parts = append(parts, obj("type", "refusal"))
		default:
			return nil, false
		}
	}
	return obj("type", "message", "role", "assistant", "content", parts), true
}

var respSchemaName = lazyre.New(`^[a-zA-Z0-9_-]+$`)

// parseRespFormat is `text.format`'s union.
func parseRespFormat(f *jsonx.Object) (*jsonx.Object, bool) {
	if f == nil {
		return nil, false
	}
	switch f.Val("type") {
	case "text", "json_object":
		return obj("type", f.Val("type")), true
	case "json_schema":
		name := f.Val("name")
		schema := f.Val("schema")
		if !respStrMax(name, 64) || !respSchemaName.MatchString(name.(string)) || !optional(f, "description", isStr) ||
			!validRecord(schema) || !optional(f, "strict", isBool) {
			return nil, false
		}
		strict := any(false)
		if v, has := f.Get("strict"); has {
			strict = v
		}
		return obj("type", "json_schema", "name", name, "description", get(f, "description"),
			"schema", asObj(schema).Clone(), "strict", strict), true
	}
	return nil, false
}

// parseRespTool is one `tools` entry: a function tool (its keys in the
// schema's order), else the catch-all (type first, then the rest). A
// function tool the first option rejects is Node's (the conversion reads
// it raw), and so is a catch-all whose own __proto__ zod would drop.
func parseRespTool(t *jsonx.Object) (*jsonx.Object, bool) {
	if t == nil {
		return nil, false
	}
	if t.Val("type") == "function" {
		if !isStr(t.Val("name")) || !optional(t, "parameters", validRecord) || !optional(t, "strict", isBool) || !optional(t, "description", isStr) {
			return nil, false
		}
		params := get(t, "parameters")
		if po := asObj(params); po != nil {
			params = po.Clone()
		}
		return obj("name", t.Val("name"), "parameters", params, "strict", get(t, "strict"), "type", "function", "description", get(t, "description")), true
	}
	if !isStr(t.Val("type")) || t.Has("__proto__") {
		return nil, false
	}
	out := obj("type", t.Val("type"))
	for _, k := range t.Keys() {
		if k != "type" {
			out.Set(k, t.Val(k))
		}
	}
	return out, true
}

// jsSlice is s.slice(0, n) in UTF-16 units; false when the cut would keep
// half a surrogate pair.
func jsSlice(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, true
	}
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if u[n-1] >= 0xd800 && u[n-1] < 0xdc00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// normalizeJSONSchema is normalizeJsonSchema; false for a schema whose
// spread or reassignment JS would turn into something else (an array
// copied into an object, a "__proto__" key).
func normalizeJSONSchema(v any) (any, bool) {
	switch x := v.(type) {
	case []any:
		return nil, false
	case *jsonx.Object:
		if x == nil {
			return v, true
		}
		if x.Has("__proto__") {
			return nil, false
		}
		r := x.Clone()
		if r.Val("type") == "object" {
			if r.Val("properties") == nil {
				r.Set("properties", jsonx.NewObject())
			}
			if r.Val("required") == nil {
				r.Set("required", []any{})
			}
			switch props := r.Val("properties").(type) {
			case []any:
				return nil, false
			case *jsonx.Object:
				n := jsonx.NewObject()
				for _, k := range props.Keys() {
					nv, ok := normalizeJSONSchema(props.Val(k))
					if !ok || k == "__proto__" {
						return nil, false
					}
					n.Set(k, nv)
				}
				r.Set("properties", n)
			}
		}
		switch items := r.Val("items").(type) {
		case []any:
			return nil, false
		case *jsonx.Object:
			ni, ok := normalizeJSONSchema(items)
			if !ok {
				return nil, false
			}
			r.Set("items", ni)
		}
		for _, c := range []string{"anyOf", "oneOf", "allOf"} {
			list, isArr := r.Val(c).([]any)
			if !isArr {
				continue
			}
			out := make([]any, len(list))
			for i, e := range list {
				ne, ok := normalizeJSONSchema(e)
				if !ok {
					return nil, false
				}
				out[i] = ne
			}
			r.Set(c, out)
		}
		return r, true
	}
	return v, true
}

// respChatPayload is buildChatCompletionPayload.
func respChatPayload(r *respReq) (*jsonx.Object, bool) {
	var tools []any
	if list, ok := r.tools.([]any); ok {
		for _, x := range list {
			t := x.(*jsonx.Object)
			if t.Val("type") != "function" {
				continue // web_search, code_interpreter, ...: not chat tools
			}
			params := get(t, "parameters")
			if isUndef(params) {
				params = jsonx.NewObject()
			}
			np, ok := normalizeJSONSchema(params)
			if !ok {
				return nil, false
			}
			tools = append(tools, obj("type", "function", "function",
				obj("name", t.Val("name"), "parameters", np, "description", get(t, "description"), "strict", get(t, "strict"))))
		}
	}

	var msgs []*jsonx.Object
	if s, ok := r.instructions.(string); ok && s != "" {
		msgs = append(msgs, obj("role", "system", "content", s))
	}
	if !isUndef(r.input) {
		msgs = append(msgs, obj("role", "user", "content", r.input))
	}
	for _, it := range r.items {
		if it == nil {
			continue
		}
		switch it.Val("type") {
		case "function_call":
			id, ok := jsSlice(it.Val("call_id").(string), 64)
			if !ok {
				return nil, false
			}
			msgs = append(msgs, obj("role", "assistant", "content", nil, "tool_calls", []any{
				obj("id", id, "type", "function", "function", obj("name", it.Val("name"), "arguments", it.Val("arguments"))),
			}))
		case "function_call_output":
			out := it.Val("output").(string)
			id, ok := jsSlice(it.Val("call_id").(string), 64)
			if !ok || len(out) > respMaxOutput && utf16Len(out) > respMaxOutput {
				return nil, false
			}
			msgs = append(msgs, obj("role", "tool", "content", out, "tool_call_id", id))
		case "message":
			role := it.Val("role")
			if role == "developer" {
				role = "system"
			}
			content := it.Val("content")
			if parts, ok := content.([]any); ok {
				outParts := make([]any, 0, len(parts))
				for _, x := range parts {
					c := x.(*jsonx.Object)
					switch c.Val("type") {
					case "input_text":
						outParts = append(outParts, obj("type", "text", "text", c.Val("text")))
					case "output_text":
						if c.Val("text") != "" {
							outParts = append(outParts, obj("type", "text", "text", c.Val("text")))
						}
					case "input_image":
						outParts = append(outParts, obj("type", "image_url", "image_url", obj("url", c.Val("image_url"))))
					}
				}
				content = outParts
				if len(outParts) == 1 && outParts[0].(*jsonx.Object).Val("type") == "text" {
					content = outParts[0].(*jsonx.Object).Val("text")
				}
			}
			msgs = append(msgs, obj("role", role, "content", content))
		}
	}
	// Consecutive system messages merge (some providers reject them).
	for i := len(msgs) - 1; i > 0; i-- {
		if msgs[i].Val("role") == "system" && msgs[i-1].Val("role") == "system" {
			prev, _ := msgs[i-1].Val("content").(string)
			curr, _ := msgs[i].Val("content").(string)
			msgs[i-1] = obj("role", "system", "content", prev+"\n\n"+curr)
			msgs = append(msgs[:i], msgs[i+1:]...)
		}
	}
	messages := make([]any, len(msgs))
	for i, m := range msgs {
		messages[i] = m
	}

	var format, effort, toolChoice, toolsOut any = undefined, undefined, undefined, undefined
	if t, ok := r.text.(*jsonx.Object); ok {
		f := t.Val("format").(*jsonx.Object)
		if f.Val("type") == "json_schema" {
			format = obj("type", "json_schema", "json_schema", obj("description", get(f, "description"), "name", f.Val("name"), "schema", f.Val("schema"), "strict", false))
		} else {
			format = obj("type", f.Val("type"))
		}
	}
	if rs, ok := r.reasoning.(*jsonx.Object); ok {
		effort = rs.Val("effort")
	}
	switch tc := r.toolChoice.(type) {
	case string:
		toolChoice = tc
	case *jsonx.Object:
		toolChoice = obj("type", "function", "function", obj("name", tc.Val("name")))
	}
	if len(tools) > 0 {
		toolsOut = tools
	}
	maxTokens := r.maxOut
	if maxTokens == nil {
		maxTokens = undefined
	}
	return obj("model", r.model, "messages", messages, "stream", true, "stream_options", obj("include_usage", true),
		"max_tokens", maxTokens, "response_format", format, "reasoning_effort", effort, "temperature", r.temp,
		"tool_choice", toolChoice, "tools", toolsOut, "top_p", r.topP), true
}

// responseObjectOf is buildResponseObject.
func (s *Service) responseObjectOf(r *respReq) *jsonx.Object {
	toolChoice, tools := r.toolChoice, r.tools
	if isUndef(toolChoice) {
		toolChoice = "auto"
	}
	if isUndef(tools) {
		tools = []any{}
	}
	return obj(
		"created_at", float64(s.now().Unix()),
		"error", nil,
		"id", uniqueID("resp"),
		"instructions", r.instructions,
		"max_output_tokens", r.maxOut,
		"metadata", r.metadata,
		"model", r.model,
		"object", "response",
		"output", []any{},
		"status", "in_progress",
		"text", r.text,
		"tool_choice", toolChoice,
		"tools", tools,
		"temperature", r.temp,
		"top_p", r.topP,
		"usage", obj(
			"input_tokens", 0.0,
			"input_tokens_details", obj("cached_tokens", 0.0),
			"output_tokens", 0.0,
			"output_tokens_details", obj("reasoning_tokens", 0.0),
			"total_tokens", 0.0,
		),
	)
}

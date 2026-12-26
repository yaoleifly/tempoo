package server

// G23: POST /api/chat/completions' prepare while the lazy Node child is
// idle. prepareChatCompletion (electron/go-completions-bridge.ts) reads
// nothing Node holds in memory for the requests Go serves: the provider
// row, the network settings' proxy port, and chatCompletions' message
// pipeline, which for text-only messages and no tools is
// normalizeMessagesForConversion → convertToModelMessages →
// withSanitizedModelMessages (turns.ConvertHistory, the turn history's
// port) and applyCaching (the file, vision and rehydrate steps do nothing
// to text). Go answers {kind:'go'} for those itself; every other request
// (validation errors, tools, a plugin provider, another provider type, a
// Gemini model, anything not text) is asked of Node as before. Kill
// switch: ALMA_NODE_GEN_LAZY_COMPLETIONS=1.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/turns"
)

// goCompletionProviderTypes is GO_COMPLETION_PROVIDER_TYPES.
var goCompletionProviderTypes = map[string]bool{"custom": true, "openai": true, "anthropic": true}

// idleCompletionsPrepare is prepareChatCompletion's {kind:'go'} answer, or
// false: Node's prepare decides.
func (s *Server) idleCompletionsPrepare(ctx context.Context, body []byte) (*nodebridge.CompletionsPrepareResponse, bool) {
	if !s.idleFor("COMPLETIONS") {
		return nil, false
	}
	db := s.DB()
	if db == nil {
		return nil, false
	}
	v, err := jsonx.Parse(body)
	if err != nil {
		return nil, false
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	messages, ok := o.Val("messages").([]any)
	if !ok {
		return nil, false
	}
	model, _ := o.Val("model").(string)
	providerID, modelID, ok := embeddings.ParseModelString(model)
	if !ok {
		return nil, false
	}
	if t := o.Val("tools"); t != nil {
		if arr, ok := t.([]any); !ok || len(arr) > 0 {
			return nil, false // resolveToolSelection: Node's
		}
	}
	if strings.HasPrefix(providerID, "plugin:") {
		return nil, false
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil || row == nil || !jsonx.Truthy(row.Val("enabled")) {
		return nil, false
	}
	typ, _ := row.Val("type").(string)
	if !goCompletionProviderTypes[typ] {
		return nil, false
	}
	if typ == "custom" && (!customHeadersPortable(row.Val("customHeaders")) || !jsonx.Truthy(row.Val("baseURL"))) {
		return nil, false // providerBlocker: custom-headers-shape, custom-no-base-url
	}
	if providers.ProxyPortInvalid(ctx, db) {
		return nil, false // providerBlocker: proxy-port
	}
	// A non-ASCII model id is left to Node: toLowerCase and strings.ToLower
	// need not agree on it.
	if !asciiOnly(modelID) || strings.Contains(strings.ToLower(modelID), "gemini") {
		return nil, false
	}
	if !uiMessagesAreText(messages) {
		return nil, false
	}
	enabled := false
	if models, ok := row.Val("models").([]any); ok {
		for _, m := range models {
			id := m
			if mo, ok := jsonx.AsObject(m); ok {
				id = mo.Val("id")
			} else if _, ok := m.(string); !ok {
				id = nil
			}
			if id == modelID {
				enabled = true
				break
			}
		}
	} else if row.Val("models") != nil {
		return nil, false // provider.models || [] that is not an array: .map throws
	}
	raws := make([]json.RawMessage, len(messages))
	for i, m := range messages {
		raws[i] = json.RawMessage(jsonx.Marshal(m))
	}
	converted, err := turns.ConvertHistory(&turns.TurnHistoryRequest{Messages: raws})
	if err != nil || !modelMessagesAreText(converted) {
		return nil, false
	}
	converted = completionsApplyCaching(converted, typ)
	wire, err := json.Marshal(converted)
	if err != nil {
		return nil, false
	}
	prov, ok := publicProvider(row)
	if !ok {
		return nil, false
	}
	log.Printf("[completions-g23] %s:%s prepared in Go (Node idle)", providerID, modelID)
	if !enabled {
		log.Printf(`[REST] Model "%s" is not in the enabled list for provider "%s". Proceeding anyway.`, modelID, providerID)
	}
	stream := true
	if o.Has("stream") {
		stream = jsonx.Truthy(o.Val("stream"))
	}
	return &nodebridge.CompletionsPrepareResponse{Kind: "go", Stream: stream, ProviderID: providerID, ModelID: modelID, Provider: prov, ModelMessages: wire}, true
}

func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// uiMessagesAreText is completionMessagesAreText.
func uiMessagesAreText(messages []any) bool {
	for _, m := range messages {
		o, ok := jsonx.AsObject(m)
		if !ok {
			return false
		}
		switch o.Val("role") {
		case "user", "assistant", "system":
		default:
			return false
		}
		parts, ok := o.Val("parts").([]any)
		if !ok {
			return false
		}
		if o.Has("content") && o.Val("content") != "" {
			return false // JSON has no undefined: a present content must be ''
		}
		for _, p := range parts {
			po, ok := jsonx.AsObject(p)
			if !ok || po.Val("type") != "text" {
				return false
			}
			if _, ok := po.Val("text").(string); !ok {
				return false
			}
		}
	}
	return true
}

// modelMessagesAreText is completionModelMessagesAreText.
func modelMessagesAreText(msgs []ai.ModelMessage) bool {
	for _, m := range msgs {
		switch m.Role {
		case "user", "assistant", "system":
		default:
			return false
		}
		for _, p := range m.Parts {
			if p.Type != "text" {
				return false
			}
		}
	}
	return true
}

var httpToken = lazyre.New("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// customHeadersPortable is goTurnCustomHeadersPortable.
func customHeadersPortable(raw any) bool {
	if raw == nil || raw == "" {
		return true
	}
	str, ok := raw.(string)
	if !ok {
		return false
	}
	v, err := jsonx.Parse([]byte(str))
	if err != nil {
		return true
	}
	if v == nil {
		return true
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return false
	}
	for _, k := range o.Keys() {
		val, ok := o.Val(k).(string)
		if !ok || !httpToken.MatchString(k) || k == "__proto__" || strings.ContainsAny(val, "\r\n\x00") {
			return false
		}
	}
	return true
}

// publicProvider is publicProviderConfig read as Go reads Node's answer.
func publicProvider(row *jsonx.Object) (*nodebridge.TurnProvider, bool) {
	out := jsonx.NewObject()
	for _, k := range []string{"id", "name", "type", "baseURL", "apiVersion", "isResponseAPI", "useMaxCompletionTokens", "apiFormat", "enabled"} {
		if row.Has(k) {
			out.Set(k, row.Val(k))
		}
	}
	ch, _ := row.Val("customHeaders").(string)
	out.Set("hasCustomHeaders", jsonx.TrimJS(ch) != "")
	var p nodebridge.TurnProvider
	if err := json.Unmarshal(jsonx.Marshal(out), &p); err != nil {
		return nil, false
	}
	return &p, true
}

// completionsApplyCaching is applyCaching (internal/turns/promptcache.go,
// which keeps it to itself): the first two system messages and the last
// two others marked, message level for anthropic/bedrock or a message
// without content parts, else on the last part.
func completionsApplyCaching(msgs []ai.ModelMessage, providerType string) []ai.ModelMessage {
	var marked, nonSystem []int
	systems := 0
	for i, m := range msgs {
		if m.Role == "system" {
			if systems < 2 {
				marked = append(marked, i)
			}
			systems++
		} else {
			nonSystem = append(nonSystem, i)
		}
	}
	if len(nonSystem) > 2 {
		nonSystem = nonSystem[len(nonSystem)-2:]
	}
	marked = append(marked, nonSystem...)
	messageLevel := strings.Contains(providerType, "anthropic") || strings.Contains(providerType, "bedrock")
	for _, i := range marked {
		m := &msgs[i]
		if !messageLevel && len(m.Parts) > 0 {
			last := &m.Parts[len(m.Parts)-1]
			last.ProviderOptions = mergeCacheOptions(last.ProviderOptions)
			continue
		}
		m.ProviderOptions = mergeCacheOptions(m.ProviderOptions)
	}
	return msgs
}

// mergeCacheOptions is applyCaching's PROMPT_CACHE_PROVIDER_OPTIONS merge
// (the openaiCompatible entry left out under ALMA_NO_OPENAI_CACHE_CONTROL=1).
func mergeCacheOptions(po provider.ProviderOptions) provider.ProviderOptions {
	entries := []struct {
		provider string
		opts     *jsjson.Object
	}{
		{"anthropic", jsjson.Obj("cacheControl", jsjson.Obj("type", "ephemeral"))},
		{"openrouter", jsjson.Obj("cacheControl", jsjson.Obj("type", "ephemeral"))},
		{"bedrock", jsjson.Obj("cachePoint", jsjson.Obj("type", "default"))},
		{"openaiCompatible", jsjson.Obj("cache_control", jsjson.Obj("type", "ephemeral"))},
		{"copilot", jsjson.Obj("copilot_cache_control", jsjson.Obj("type", "ephemeral"))},
	}
	out := make(provider.ProviderOptions, len(po)+len(entries))
	for k, v := range po {
		out[k] = v
	}
	for _, e := range entries {
		if e.provider == "openaiCompatible" && os.Getenv("ALMA_NO_OPENAI_CACHE_CONTROL") == "1" {
			continue
		}
		if cur, ok := out[e.provider]; ok && cur != nil {
			m := cur.Clone()
			for _, k := range e.opts.Keys() {
				v, _ := e.opts.Get(k)
				m.Set(k, v)
			}
			out[e.provider] = m
		} else {
			out[e.provider] = e.opts
		}
	}
	return out
}

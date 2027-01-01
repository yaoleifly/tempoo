// Package provider is the Go port of @ai-sdk/provider's LanguageModelV4
// specification: the contract between the high-level ai package and the
// concrete providers (openai, anthropic, google, ...).
package provider

import (
	"context"
	"iter"
	"regexp"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// SpecificationVersion is the spec version implemented by this package.
const SpecificationVersion = "v4"

// ProviderOptions / ProviderMetadata: provider name -> ordered JSON object.
type ProviderOptions map[string]*jsjson.Object

// ProviderMetadata has the same shape as ProviderOptions.
type ProviderMetadata = ProviderOptions

// Clone returns a shallow copy of the outer map.
func (p ProviderOptions) Clone() ProviderOptions {
	if p == nil {
		return nil
	}
	c := make(ProviderOptions, len(p))
	for k, v := range p {
		c[k] = v
	}
	return c
}

// Get returns the object stored for a provider name (nil when absent).
func (p ProviderOptions) Get(name string) *jsjson.Object {
	if p == nil {
		return nil
	}
	return p[name]
}

// MarshalJSON renders provider keys in insertion-insensitive sorted order
// (Go maps have no order; virtually every value has one key).
func (p ProviderOptions) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("null"), nil
	}
	o := jsjson.NewObject()
	for _, k := range sortedKeys(p) {
		o.Set(k, p[k])
	}
	return o.MarshalJSON()
}

// UnmarshalJSON preserves inner key order.
func (p *ProviderOptions) UnmarshalJSON(b []byte) error {
	v, err := jsjson.Decode(b)
	if err != nil {
		return err
	}
	obj, ok := v.(*jsjson.Object)
	if !ok {
		*p = nil
		return nil
	}
	out := ProviderOptions{}
	for _, k := range obj.Keys() {
		vv, _ := obj.Get(k)
		if o, ok := vv.(*jsjson.Object); ok {
			out[k] = o
		}
	}
	*p = out
	return nil
}

// LanguageModel is LanguageModelV4.
type LanguageModel interface {
	// Provider is the provider id, e.g. "openai.chat".
	Provider() string
	// ModelID is the provider-specific model id.
	ModelID() string
	// SupportedURLs maps media type patterns ("image/*") to URL regexps the
	// model accepts natively (others are downloaded).
	SupportedURLs(ctx context.Context) map[string][]*regexp.Regexp
	DoGenerate(ctx context.Context, opts CallOptions) (*GenerateResult, error)
	DoStream(ctx context.Context, opts CallOptions) (*StreamResult, error)
}

// ResponseFormat is the call's response format.
type ResponseFormat struct {
	Type        string `json:"type"` // "text" | "json"
	Schema      any    `json:"schema,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// Tool is a LanguageModelV4FunctionTool (Type "function") or
// LanguageModelV4ProviderTool (Type "provider").
type Tool struct {
	Type            string          `json:"type"`
	Name            string          `json:"name"`
	Description     *string         `json:"description,omitempty"`
	InputSchema     any             `json:"inputSchema,omitempty"`
	InputExamples   []ToolExample   `json:"inputExamples,omitempty"`
	Strict          *bool           `json:"strict,omitempty"`
	ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
	// provider tools
	ID   string         `json:"id,omitempty"`
	Args *jsjson.Object `json:"args,omitempty"`
}

// ToolExample is one input example.
type ToolExample struct {
	Input any `json:"input"`
}

// ToolChoice: Type is auto|none|required|tool.
type ToolChoice struct {
	Type     string `json:"type"`
	ToolName string `json:"toolName,omitempty"`
}

// CallOptions is LanguageModelV4CallOptions. The abort signal is the ctx.
type CallOptions struct {
	Prompt           Prompt            `json:"prompt"`
	MaxOutputTokens  *int              `json:"maxOutputTokens,omitempty"`
	Temperature      *float64          `json:"temperature,omitempty"`
	StopSequences    []string          `json:"stopSequences,omitempty"`
	TopP             *float64          `json:"topP,omitempty"`
	TopK             *float64          `json:"topK,omitempty"`
	PresencePenalty  *float64          `json:"presencePenalty,omitempty"`
	FrequencyPenalty *float64          `json:"frequencyPenalty,omitempty"`
	ResponseFormat   *ResponseFormat   `json:"responseFormat,omitempty"`
	Seed             *int              `json:"seed,omitempty"`
	Tools            []Tool            `json:"tools,omitempty"`
	ToolChoice       *ToolChoice       `json:"toolChoice,omitempty"`
	IncludeRawChunks bool              `json:"includeRawChunks,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	// Reasoning: "" (unset) | provider-default | none | minimal | low | medium | high | xhigh
	Reasoning       string          `json:"reasoning,omitempty"`
	ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

// InputTokens is the input side of Usage.
type InputTokens struct {
	Total      *int `json:"total"`
	NoCache    *int `json:"noCache"`
	CacheRead  *int `json:"cacheRead"`
	CacheWrite *int `json:"cacheWrite"`
}

// OutputTokens is the output side of Usage.
type OutputTokens struct {
	Total     *int `json:"total"`
	Text      *int `json:"text"`
	Reasoning *int `json:"reasoning"`
}

// Usage is LanguageModelV4Usage.
type Usage struct {
	InputTokens  InputTokens  `json:"inputTokens"`
	OutputTokens OutputTokens `json:"outputTokens"`
	Raw          any          `json:"raw,omitempty"`

	// Spent is what the call used over all its requests, when that is more
	// than the counts above say (an ACP turn: they measure its last request,
	// the size of the context). Nil: the counts are the whole of it. Alma's
	// own; it isn't part of the wire format.
	Spent *Usage `json:"-"`
}

// FinishReason pairs the unified reason with the provider's raw value.
type FinishReason struct {
	Unified string `json:"unified"` // stop|length|content-filter|tool-calls|error|other
	Raw     string `json:"raw,omitempty"`
}

// Unified finish reasons.
const (
	FinishStop          = "stop"
	FinishLength        = "length"
	FinishContentFilter = "content-filter"
	FinishToolCalls     = "tool-calls"
	FinishError         = "error"
	FinishOther         = "other"
)

// Warning is SharedV4Warning.
type Warning struct {
	Type    string `json:"type"` // unsupported | compatibility | deprecated | other
	Feature string `json:"feature,omitempty"`
	Details string `json:"details,omitempty"`
	Setting string `json:"setting,omitempty"`
	Message string `json:"message,omitempty"`
}

// RequestInfo describes the HTTP request sent.
type RequestInfo struct {
	Body any `json:"body,omitempty"`
}

// ResponseInfo describes the HTTP response.
type ResponseInfo struct {
	ID        string            `json:"id,omitempty"`
	Timestamp *time.Time        `json:"timestamp,omitempty"`
	ModelID   string            `json:"modelId,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      any               `json:"body,omitempty"`
}

// GenerateResult is LanguageModelV4GenerateResult.
type GenerateResult struct {
	Content          []Content        `json:"content"`
	FinishReason     FinishReason     `json:"finishReason"`
	Usage            Usage            `json:"usage"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
	Request          *RequestInfo     `json:"request,omitempty"`
	Response         *ResponseInfo    `json:"response,omitempty"`
	Warnings         []Warning        `json:"warnings"`
}

// StreamResult is LanguageModelV4StreamResult. Stream is single-use; breaking
// out of the loop releases the underlying connection.
type StreamResult struct {
	Stream   iter.Seq[StreamPart]
	Request  *RequestInfo
	Response *ResponseInfo // headers only
}

// Bool returns a pointer to b.
func Bool(b bool) *bool { return &b }

// Int returns a pointer to n.
func Int(n int) *int { return &n }

// Float returns a pointer to f.
func Float(f float64) *float64 { return &f }

// Str returns a pointer to s.
func Str(s string) *string { return &s }

// IsTrue reports whether p is non-nil and true.
func IsTrue(p *bool) bool { return p != nil && *p }

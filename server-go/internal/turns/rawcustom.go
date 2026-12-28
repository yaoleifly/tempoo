package turns

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// errRawAvailableModels: provider.availableModels?.find would throw (not an
// array, or a null entry before the model's), so getRawAIModel throws.
var errRawAvailableModels = errors.New("availableModels.find is not a function")

// rawCustomModel is ai-model.ts's getRawAIModel custom branch, which builds a
// subagent's preferred model (go-bridge(task setup): SubagentRequest's
// customRaw): always createOpenAICompatible, whatever the apiFormat, with
// includeUsage, the model's own customHeaders spread over the provider's, a
// configured User-Agent forced onto the wire, the model's extraBody merged
// into each JSON body, useMaxCompletionTokens' body rewrite (headers left as
// they are), wrapFetchWithCacheControlFallback around that and
// wrapFetchWithStreamUsageFallback outermost.
func rawCustomModel(db *sql.DB, providerID, modelID, name, apiKey, base, providerHeaders string, useMaxCompletion bool, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	var avail sql.NullString
	_ = db.QueryRow(`select "available_models" from "providers" where "id"=?`, providerID).Scan(&avail)
	entry, err := rawModelEntry(modelID, avail.String)
	if err != nil {
		return nil, err
	}
	headers := withMonkDefaultHeaders(withSessionHeaders(modelHeaders(entry, parseCustomHeaders(providerHeaders)), base, ""), base)
	sdkH, hErr := sdkHeaders(headers)
	f := fetch
	if hErr != nil {
		f = func(*http.Request) (*http.Response, error) { return nil, hErr }
	}
	f = withModelExtraBody(entry, withCustomUserAgent(headers, f))
	if useMaxCompletion {
		f = rawBodyRewrite(f, func(o *jsonx.Object) *jsonx.Object {
			if !o.Has("max_tokens") {
				return nil
			}
			o.Set("max_completion_tokens", o.Val("max_tokens"))
			o.Delete("max_tokens")
			return o
		})
	}
	if base == "" {
		f = func(*http.Request) (*http.Response, error) { return nil, providers.ErrInvalidURL }
	}
	f = rawStreamUsageFallback(CacheControlFallback(RefusedParams(modelID, f)))
	return openaicompat.New(openaicompat.Settings{Name: name, BaseURL: base, APIKey: apiKey, Fetch: f, Headers: sdkH, IncludeUsage: true}).ChatModel(modelID), nil
}

// withCustomUserAgent is fetch with the User-Agent the user set in headers on
// every request, as they wrote it: the SDK appends its own "ai-sdk/…" to it,
// and some gateways refuse that (Discord: weeme). Without one, it is fetch.
func withCustomUserAgent(headers []headerEntry, fetch providerutils.FetchFunc) providerutils.FetchFunc {
	for _, e := range headers {
		ua, ok := e.value.(string)
		if !ok || asciiLower(e.name) != "user-agent" || jsonx.TrimJS(ua) == "" {
			continue
		}
		return func(req *http.Request) (*http.Response, error) {
			req.Header.Set("User-Agent", ua)
			return fetch(req)
		}
	}
	return fetch
}

// modelHeaders is a model's own customHeaders spread over its provider's.
func modelHeaders(entry *jsonx.Object, headers []headerEntry) []headerEntry {
	if entry == nil {
		return headers
	}
	if raw, ok := entry.Val("customHeaders").(string); ok && raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			return spreadEntries(headers, spreadOf(v))
		}
	}
	return headers
}

// withModelExtraBody merges a model's extraBody into each JSON body sent.
func withModelExtraBody(entry *jsonx.Object, next providerutils.FetchFunc) providerutils.FetchFunc {
	if entry == nil {
		return next
	}
	raw, ok := entry.Val("extraBody").(string)
	if !ok || raw == "" {
		return next
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil || !jsonx.Truthy(v) {
		return next
	}
	extra := spreadOf(v)
	return rawBodyRewrite(next, func(o *jsonx.Object) *jsonx.Object {
		out := o.Clone()
		for _, e := range extra {
			out.Set(e.name, bodyValue(e.value))
		}
		return out
	})
}

// rawModelEntry is provider.availableModels?.find(m => m.id === modelId).
func rawModelEntry(modelID, avail string) (*jsonx.Object, error) {
	if avail == "" {
		return nil, nil
	}
	v, err := jsonx.Parse([]byte(avail))
	if err != nil || v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, errRawAvailableModels
	}
	for _, m := range arr {
		if m == nil {
			return nil, errRawAvailableModels
		}
		if o, ok := jsonx.AsObject(m); ok && o.Val("id") == modelID {
			return o, nil
		}
	}
	return nil, nil
}

// spreadOf is the own enumerable entries `{ ...v }` copies.
func spreadOf(v any) []headerEntry {
	var out []headerEntry
	switch x := v.(type) {
	case *jsonx.Object:
		for _, k := range x.Keys() {
			out = append(out, headerEntry{k, x.Val(k)})
		}
	case []any:
		for i, e := range x {
			out = append(out, headerEntry{strconv.Itoa(i), e})
		}
	case string:
		for i, u := range utf16.Encode([]rune(x)) {
			out = append(out, headerEntry{strconv.Itoa(i), jsUnits{u}})
		}
	}
	return out
}

// spreadEntries is `{ ...a, ...b }`: a key b repeats keeps a's place.
func spreadEntries(a, b []headerEntry) []headerEntry {
	o := jsonx.NewObject()
	for _, e := range a {
		o.Set(e.name, e.value)
	}
	for _, e := range b {
		o.Set(e.name, e.value)
	}
	out := make([]headerEntry, 0, o.Len())
	for _, k := range o.Keys() {
		out = append(out, headerEntry{k, o.Val(k)})
	}
	return out
}

func bodyValue(v any) any {
	if u, ok := v.(jsUnits); ok {
		return u.text()
	}
	return v
}

// rawBodyRewrite re-serializes a JSON object body as edit returns it (nil:
// the body goes as it is), headers untouched.
func rawBodyRewrite(next providerutils.FetchFunc, edit func(*jsonx.Object) *jsonx.Object) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		if req.Body == nil || req.Body == http.NoBody {
			return next(req)
		}
		raw, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		if v, perr := jsonx.Parse(raw); perr == nil {
			if o, ok := jsonx.AsObject(v); ok {
				if out := edit(o); out != nil {
					raw = jsonx.Marshal(out)
				}
			}
		}
		return next(withBody(req, raw))
	}
}

func withBody(req *http.Request, body []byte) *http.Request {
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return req
}

var rawStreamOptionsRe = lazyre.New(`(?i)stream_options|include_usage`)

// rawStreamUsageFallback is wrapFetchWithStreamUsageFallback: a 4xx answer
// to a body carrying stream_options whose text names it is retried once
// without the field.
func rawStreamUsageFallback(next providerutils.FetchFunc) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		var raw []byte
		if req.Body != nil && req.Body != http.NoBody {
			b, err := io.ReadAll(req.Body)
			req.Body.Close()
			if err != nil {
				return nil, err
			}
			raw = b
		}
		first := req.Clone(req.Context())
		res, err := next(withBody(first, raw))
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
		if rerr != nil || !rawStreamOptionsRe.Match(text) {
			return res, nil
		}
		o.Delete("stream_options")
		return next(withBody(req.Clone(req.Context()), jsonx.Marshal(o)))
	}
}

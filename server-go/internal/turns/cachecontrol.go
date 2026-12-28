package turns

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// CacheControlFallback is electron/cacheControlFallback.ts's
// wrapFetchWithCacheControlFallback: Alma marks the system prompt and the
// last messages with cache_control (PROMPT_CACHE_PROVIDER_OPTIONS
// .openaiCompatible), which a strict OpenAI-compatible upstream refuses
// (Mistral through Magpie: 422 "messages[0].system.cache_control — Extra
// inputs are not permitted"). A request that carried the marker and got a
// 4xx whose body names it is sent once more without it, and that endpoint
// and model get none from then on (until the server restarts).
//
// Wrapped around the custom provider's fetch (server.ts getAIModel and
// ai-model.ts getRawAIModel, inside wrapFetchWithStreamUsageFallback) and a
// plugin's openai-compatible fetch (getAIModelForPluginProvider).
func CacheControlFallback(next providerutils.FetchFunc) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		// typeof init?.body !== 'string': nothing to parse.
		if req.Body == nil || req.Body == http.NoBody {
			return next(req)
		}
		raw, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		v, perr := jsonx.Parse(raw)
		o, isObj := jsonx.AsObject(v)
		if perr != nil || !isObj {
			return next(withBody(req, raw))
		}
		if _, ok := o.Val("messages").([]any); !ok {
			return next(withBody(req, raw))
		}
		model, _ := o.Val("model").(string)
		key := cacheControlKey(req, model)
		// GPT Chat caches prefixes automatically. Moving Anthropic's markers
		// from one tool call/result to the next rewrites the previous messages
		// even on relays that accept the field. Omit them from step one.
		tools, _ := o.Val("tools").([]any)
		if (len(tools) > 0 && gptChatModel.MatchString(model)) || cacheControlRefused(key) {
			if stripCacheControl(o) {
				return next(withBody(req, jsonx.Marshal(o)))
			}
			return next(withBody(req, raw))
		}
		res, err := next(withBody(req.Clone(req.Context()), raw))
		if err == nil && res.StatusCode >= 200 && res.StatusCode < 300 && bytes.Contains(raw, cacheControlField) {
			// A relay that opened its stream before the upstream answered
			// (Magpie, keeping the connection alive) sends the upstream's
			// 4xx as the stream's first event, under a 200 (Discord: dalek).
			if !streamRefusesCacheControl(res) || !stripCacheControl(o) {
				return res, nil
			}
			cacheControlRefuse(key)
			return next(withBody(req.Clone(req.Context()), jsonx.Marshal(o)))
		}
		if err != nil || res.StatusCode < 400 || res.StatusCode >= 500 {
			return res, err
		}
		// res.clone().text().catch(() => ''): the answer goes back readable.
		text, rerr := io.ReadAll(res.Body)
		res.Body.Close()
		res.Body = io.NopCloser(bytes.NewReader(text))
		if rerr != nil || !cacheControlRe.Match(text) || !stripCacheControl(o) {
			return res, nil
		}
		cacheControlRefuse(key)
		return next(withBody(req.Clone(req.Context()), jsonx.Marshal(o)))
	}
}

var gptChatModel = lazyre.New(`(?i)^(?:openai/)?gpt-[0-9]`)
var cacheControlRe = lazyre.New(`(?i)cache_control`)

var cacheControlField = []byte("cache_control")

// streamRefusesCacheControl reads an event stream up to its first event:
// true (the body closed) when that event is an error naming cache_control;
// else the body is left to its reader as it came.
func streamRefusesCacheControl(res *http.Response) bool {
	if res.Body == nil || !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		return false
	}
	var head []byte
	var first []byte
	found := false
	buf := make([]byte, 4096)
	for !found && len(head) <= 1<<16 {
		n, rerr := res.Body.Read(buf)
		head = append(head, buf[:n]...)
		if end := bytes.LastIndexByte(head, '\n'); end >= 0 {
			for _, line := range bytes.Split(head[:end], []byte("\n")) {
				line = bytes.TrimSuffix(line, []byte("\r"))
				if d, ok := bytes.CutPrefix(line, []byte("data:")); ok {
					first, found = bytes.TrimSpace(d), true
					break
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if found && cacheControlRe.Match(first) {
		isError := false
		if v, err := jsonx.Parse(first); err == nil {
			if ev, ok := jsonx.AsObject(v); ok {
				isError = ev.Has("error") || ev.Val("type") == "error"
			}
		} else {
			isError = bytes.Contains(first, []byte(`"error"`))
		}
		if isError {
			res.Body.Close()
			return true
		}
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), res.Body), res.Body}
	return false
}

var (
	cacheControlMu       sync.Mutex
	cacheControlRefusals = map[string]bool{}
)

// cacheControlKey is endpointKey: the URL and the body's model (a string,
// else "").
func cacheControlKey(req *http.Request, model any) string {
	m, _ := model.(string)
	return req.URL.String() + "\x00" + m
}

func cacheControlRefused(key string) bool {
	cacheControlMu.Lock()
	defer cacheControlMu.Unlock()
	return cacheControlRefusals[key]
}

func cacheControlRefuse(key string) {
	cacheControlMu.Lock()
	cacheControlRefusals[key] = true
	cacheControlMu.Unlock()
}

// resetCacheControlRefusals is resetCacheControlRefusals (tests).
func resetCacheControlRefusals() {
	cacheControlMu.Lock()
	clear(cacheControlRefusals)
	cacheControlMu.Unlock()
}

// stripCacheControl removes every cache_control from the body's messages
// (on a message, its content parts or its tool calls); whether there was any.
func stripCacheControl(body *jsonx.Object) bool {
	msgs, ok := body.Val("messages").([]any)
	if !ok {
		return false
	}
	found := false
	for _, m := range msgs {
		mo, ok := jsonx.AsObject(m)
		if !ok {
			continue
		}
		if mo.Has("cache_control") {
			mo.Delete("cache_control")
			found = true
		}
		for _, field := range []string{"content", "tool_calls"} {
			parts, _ := mo.Val(field).([]any)
			for _, part := range parts {
				if po, ok := jsonx.AsObject(part); ok && po.Has("cache_control") {
					po.Delete("cache_control")
					found = true
				}
			}
		}
	}
	return found
}

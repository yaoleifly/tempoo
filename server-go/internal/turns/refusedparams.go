package turns

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// RefusedParams is electron/refusedParamsFallback.ts's
// wrapFetchWithRefusedParams: Alma adds fields to a request that nobody
// asked it for (prompt_cache_key, tool_choice "auto", store, …), and a
// gateway may refuse the whole message over one of them. LiteLLM checks
// every field against the backend it routes to: 400 "anthropic does not
// support parameters: ['prompt_cache_key'], for model=…" (X: @rawfruitsugar),
// so no message ever got through. A 4xx that says such a field is not
// supported gets the request again without it, and that endpoint and model
// are sent it no more (until the server restarts).
//
// Only fields the model answers just as well without are dropped, and only
// when the answer calls the field itself unsupported: a refused *value* is
// the user's to see. What a user's own Extra Body adds goes in further down
// and is never taken out.
func RefusedParams(modelID string, next providerutils.FetchFunc) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		if req.Body == nil || req.Body == http.NoBody {
			return next(req)
		}
		raw, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		key := req.URL.String() + "\x00" + modelID
		if known := refusedParamsOf(key); len(known) > 0 {
			raw, _ = dropParams(raw, known)
		}
		// An API that names one field at a time is asked again per field.
		for tries := 0; ; tries++ {
			res, err := next(withBody(req.Clone(req.Context()), raw))
			if err != nil || (res.StatusCode != 400 && res.StatusCode != 422) || tries == maxParamRetries {
				return res, err
			}
			text, rerr := io.ReadAll(res.Body)
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(text))
			if rerr != nil {
				return res, nil
			}
			less, dropped := dropParams(raw, unsupportedParams(string(text)))
			if len(dropped) == 0 && refusedOffRe.Match(text) && thinkingOffFields(modelID) != nil {
				less, dropped = dropParams(raw, thinkingOffParams)
			}
			if len(dropped) == 0 {
				return res, nil
			}
			log.Printf("[RefusedParams] %s does not take %s for %s: sent again without", req.URL.Host, strings.Join(dropped, ", "), modelID)
			refuseParams(key, dropped)
			raw = less
		}
	}
}

const maxParamRetries = 4

// droppableParams are the fields Alma adds on its own that a reply does not
// need.
var droppableParams = map[string]bool{
	"prompt_cache_key": true, "prompt_cache_retention": true, "safety_identifier": true,
	"store": true, "include": true, "tool_choice": true, "parallel_tool_calls": true,
	"reasoning_effort": true, "reasoning": true, "reasoning.effort": true, "reasoning.summary": true,
	"verbosity": true, "text.verbosity": true,
	"thinking": true, "enable_thinking": true,
}

// thinkingOffParams are what thinkingoff.go sends for Off. A model that
// cannot stop thinking refuses the switch in words of its own ("only supports
// thinking mode"), so an error that speaks of thinking is enough: it thinks,
// as it did when Off sent nothing, and the message gets through.
var thinkingOffParams = []string{"thinking", "enable_thinking", "reasoning.effort=none"}

var refusedOffRe = lazyre.New(`(?i)think|reasoning|effort|\bnone\b`)

var (
	// LiteLLM: does not support parameters: ['a', 'b'] (a dict in old versions).
	refusedListRe = lazyre.New(`(?i)not support param(?:eter)?s?:?\s*[\[{]([^\]}]*)[\]}]`)
	refusedWordRe = lazyre.New(`[a-z_]+(?:\.[a-z_]+)*`)
	refusedNameRe = lazyre.New(
		// OpenAI: Unsupported parameter: 'a' …; Unknown parameter: 'a'.;
		// Unrecognized request argument supplied: a. Gemini: Unknown name "a".
		// Go and Rust servers: unknown field "a". Python: unexpected keyword argument 'a'.
		"(?i)(?:unsupported|unknown|unrecognized|unexpected)(?: request| keyword)? (?:parameter|param|argument|field|name|property)(?:s|\\(s\\))?(?: supplied)?\\s*:?\\s*[\\\\\"'`]*([a-z_]+(?:\\.[a-z_]+)*)" +
			// Groq: property 'a' is unsupported. Others: "a" is not supported.
			"|[\"'`]([a-z_]+(?:\\.[a-z_]+)*)[\\\\\"'`]+ (?:is|are) (?:not supported|unsupported|not permitted|not allowed)")
	// pydantic: {"type":"extra_forbidden","loc":["body","a"],…}; a: Extra inputs are not permitted.
	refusedExtraRe = lazyre.New(`(?i)extra_forbidden|extra inputs are not permitted`)
	refusedLocRe   = lazyre.New(`(?i)"body\\*"\s*,\s*\\*"([a-z_]+)\\*"\s*\]|([a-z_]+(?:\.[a-z_]+)*)\s*(?::|—|-)\s*extra inputs`)
)

// unsupportedParams are the fields an error text calls unsupported, of
// those Alma can do without.
func unsupportedParams(text string) []string {
	var out []string
	add := func(names ...string) {
		for _, n := range names {
			if n = strings.ToLower(n); droppableParams[n] {
				out = append(out, n)
			}
		}
	}
	for _, m := range refusedListRe.FindAllStringSubmatch(text, -1) {
		add(refusedWordRe.FindAllString(m[1], -1)...)
	}
	for _, m := range refusedNameRe.FindAllStringSubmatch(text, -1) {
		add(m[1:]...)
	}
	if refusedExtraRe.MatchString(text) {
		for _, m := range refusedLocRe.FindAllStringSubmatch(text, -1) {
			add(m[1:]...)
		}
	}
	return out
}

// dropParams takes the named fields out of a JSON body: the new body and
// the names that were in it. A tool_choice that asks for more than "auto"
// (which is what leaving it out means) stays, and so does a thinking switch
// that is not off. "a.b=v" names the field only while it is v.
func dropParams(raw []byte, names []string) ([]byte, []string) {
	if len(names) == 0 {
		return raw, nil
	}
	v, err := jsonx.Parse(raw)
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		return raw, nil
	}
	var dropped []string
	for _, n := range names {
		path, only, _ := strings.Cut(n, "=")
		at, field := o, path
		parent, child, nested := strings.Cut(path, ".")
		if nested {
			if at, ok = jsonx.AsObject(o.Val(parent)); !ok {
				continue
			}
			field = child
		} else if n == "reasoning_effort" && !o.Has(n) {
			field = "reasoning" // the Responses API's name for it
		}
		if !at.Has(field) || (field == "tool_choice" && at.Val(field) != "auto") || !thinkingSwitchOff(field, at.Val(field)) ||
			(only != "" && at.Val(field) != only) {
			continue
		}
		at.Delete(field)
		if nested && at.Len() == 0 {
			o.Delete(parent)
		}
		dropped = append(dropped, n)
	}
	if len(dropped) == 0 {
		return raw, nil
	}
	return jsonx.Marshal(o), dropped
}

// thinkingSwitchOff: a thinking switch goes only when it says off; one that
// turns thinking on is what the user picked. Other fields always pass.
func thinkingSwitchOff(field string, v any) bool {
	switch field {
	case "thinking":
		o, ok := jsonx.AsObject(v)
		return ok && o.Val("type") == "disabled"
	case "enable_thinking":
		return v == false
	}
	return true
}

var (
	refusedParamsMu sync.Mutex
	refusedParams   = map[string][]string{}
)

func refusedParamsOf(key string) []string {
	refusedParamsMu.Lock()
	defer refusedParamsMu.Unlock()
	return refusedParams[key]
}

func refuseParams(key string, names []string) {
	refusedParamsMu.Lock()
	defer refusedParamsMu.Unlock()
	// A new slice: refusedParamsOf handed the old one out.
	refusedParams[key] = append(append([]string(nil), refusedParams[key]...), names...)
}

// resetRefusedParams is resetRefusedParams (tests).
func resetRefusedParams() {
	refusedParamsMu.Lock()
	clear(refusedParams)
	refusedParamsMu.Unlock()
}

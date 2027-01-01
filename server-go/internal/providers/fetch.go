package providers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/router"
)

// thrown is an exception inside one of fetchProviderModels' try blocks.
// known: its message is one this port reproduces (a networkFetch
// rejection, the handler's own `HTTP <status>: <text>`); otherwise it is a
// V8 TypeError/SyntaxError, fine where Node falls back but deferred where
// Node shows the message.
type thrown struct {
	msg   string
	known bool
}

func (t *thrown) Error() string { return t.msg }

func typeError() error { return &thrown{} }

// early is an answer fetchProviderModels gives before writing anything.
type early struct {
	status int
	body   *jsonx.Object
}

func errorBody(msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("error", msg)
	return o
}

func failedFetch(res *fetchResult) *early {
	o := errorBody("Failed to fetch models: " + strconv.Itoa(res.Status) + " " + res.StatusText)
	o.Set("details", res.text())
	return &early{res.Status, o}
}

func httpThrown(res *fetchResult) error {
	return &thrown{"HTTP " + strconv.Itoa(res.Status) + ": " + res.StatusText, true}
}

// fetched is one entry of modelsWithCapabilities.
type fetched struct {
	id   string
	name any
	caps *jsonx.Object
	// apiFormat is the stored model's apiFormat ("" for none): a custom
	// gateway's Responses-native model (GatewayModelAPIFormat), an
	// opencode-go model's protocol.
	apiFormat string
	// description is the model's subtitle ("" for none): opencode-go.
	description string
	// probedCaps is true when ACP discovery explicitly probed this model's
	// live configOptions (empty effort/fast is authoritative; do not
	// resurrect stale values via keepACPCaps).
	probedCaps bool
}

// get is networkFetch: a *thrown for a rejection, errDefer for anything
// this port does not reproduce.
func (s *Service) get(ctx context.Context, url string, h []header) (*fetchResult, error) {
	res, err := s.fetch.Fetch(ctx, url, h)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return nil, &thrown{fe.msg, true}
		}
		return nil, httpx.DeferBecause(fetchErrWhy(err))
	}
	return res, nil
}

// forAPI is `await getModelCapabilitiesForApi(id, typ)` for each id.
func (s *Service) forAPI(ctx context.Context, ids []string, typ string) ([]*jsonx.Object, error) {
	ops := make([]modelcaps.Op, len(ids))
	for i, id := range ids {
		ops[i] = modelcaps.Op{Fn: "forApi", ModelID: id, ProviderType: typ}
	}
	return s.caps(ctx, false, ops)
}

// withCaps pairs ids (as names too) with their forApi capabilities.
func (s *Service) withCaps(ctx context.Context, ids []string, names []any, typ string) ([]fetched, error) {
	caps, err := s.forAPI(ctx, ids, typ)
	if err != nil {
		return nil, err
	}
	out := make([]fetched, len(ids))
	for i, id := range ids {
		var name any = id
		if names != nil {
			name = names[i]
		}
		out[i] = fetched{id: id, name: name, caps: caps[i]}
	}
	return out, nil
}

// idsOfData is `data.data?.map(m => m.id) || []`. A null `data` or a
// non-array `data.data` throws a TypeError; a non-string id defers (Node
// would hand it to the capabilities lookup).
func idsOfData(data any, key string) ([]string, error) {
	if data == nil {
		return nil, typeError()
	}
	d := propOf(data, key)
	if d == nil {
		return nil, nil
	}
	arr, ok := d.([]any)
	if !ok {
		return nil, typeError()
	}
	ids := make([]string, 0, len(arr))
	for _, e := range arr {
		if e == nil {
			return nil, typeError()
		}
		id, ok := propOf(e, "id").(string)
		if !ok {
			return nil, httpx.DeferBecause("model id not a string")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// googleIDs is `(data.models || []).map(m => m.name.replace('models/', ”))`.
func googleIDs(data any) ([]string, []*jsonx.Object, error) {
	if data == nil {
		return nil, nil, typeError()
	}
	list, ok := listOrEmpty(propOf(data, "models"))
	if !ok {
		return nil, nil, typeError()
	}
	ids := make([]string, 0, len(list))
	objs := make([]*jsonx.Object, 0, len(list))
	for _, e := range list {
		m, ok := jsonx.AsObject(e)
		if !ok {
			return nil, nil, typeError() // null.name / undefined.replace
		}
		name, ok := m.Val("name").(string)
		if !ok {
			return nil, nil, typeError()
		}
		ids = append(ids, strings.Replace(name, "models/", "", 1))
		objs = append(objs, m)
	}
	return ids, objs, nil
}

// itemsWithID is `(Array.isArray(data.data) ? data.data : []).filter(item
// => typeof item?.id === 'string' && item.id.length > 0)`.
func itemsWithID(data any) ([]*jsonx.Object, error) {
	if data == nil {
		return nil, typeError()
	}
	arr, _ := propOf(data, "data").([]any)
	var out []*jsonx.Object
	for _, e := range arr {
		if m, ok := jsonx.AsObject(e); ok {
			if id, _ := m.Val("id").(string); id != "" {
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func (s *Service) gatewayModels(ctx context.Context, items []*jsonx.Object, typ string, magpie bool) ([]fetched, error) {
	ids := make([]string, len(items))
	names := make([]any, len(items))
	for i, m := range items {
		ids[i] = m.Val("id").(string)
		names[i] = gatewayModelName(m, ids[i])
	}
	list, err := s.withCaps(ctx, ids, names, typ)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].caps = applyGatewayModelHints(list[i].caps, items[i], magpie)
		if typ == "custom" {
			list[i].apiFormat = GatewayModelAPIFormat(items[i], magpie)
		}
	}
	return list, nil
}

// standard runs the try/catch most cases share: on success parse(data);
// a non-ok status answers it (custom base URL) or throws `HTTP <s>: <t>`;
// the catch answers "Failed to connect to provider" (custom base URL) or
// falls back.
func (s *Service) standard(ctx context.Context, custom bool, url string, h []header, parse func(data any) ([]fetched, error), fallback func() ([]fetched, error)) ([]fetched, *early, error) {
	res, err := s.get(ctx, url, h)
	if err == nil {
		if res.ok() {
			data, ok := res.json()
			if !ok {
				err = typeError()
			} else {
				var list []fetched
				if list, err = parse(data); err == nil {
					return list, nil, nil
				}
			}
		} else {
			if custom {
				return nil, failedFetch(res), nil
			}
			err = httpThrown(res)
		}
	}
	var t *thrown
	if !errors.As(err, &t) {
		return nil, nil, fetchDefer(err, "fetch rejected")
	}
	if custom {
		if !t.known {
			return nil, nil, httpx.DeferBecause("custom fetch error")
		}
		return nil, &early{500, errorBody("Failed to connect to provider: " + t.msg)}, nil
	}
	if fallback == nil {
		return nil, nil, nil
	}
	list, err := fallback()
	return list, nil, err
}

func bearer(key string) []header {
	return []header{{"Authorization", "Bearer " + key}, {"Content-Type", "application/json"}}
}

func anthropicHeaders(key string) []header {
	return []header{{"x-api-key", key}, {"anthropic-version", "2023-06-01"}, {"Content-Type", "application/json"}}
}

var (
	trailingSlashes = lazyre.New(`/+$`)
	versionSuffix   = lazyre.New(`(?i)/v\d+[a-z]*$`)
)

// deferredFetchTypes need Node: OAuth tokens (copilot,
// claude-subscription), ACP agent processes.
var deferredFetchTypes = map[string]bool{"copilot": true, "claude-subscription": true, "acp": true}

// FetchModels is POST /api/providers/:id/models/fetch.
func (s *Service) FetchModels(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	if isPluginProvider(id) {
		return httpx.DeferBecause("plugin provider") // the plugin runtime fetches
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if s.Bridge == nil {
		return httpx.DeferBecause("no bridge")
	}
	ctx := r.Context()
	row, err := providerByID(ctx, db, id)
	if err != nil {
		return httpx.DeferBecause("provider row")
	}
	if row == nil {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	typ, _ := row.Val("type").(string)
	if deferredFetchTypes[typ] && !(typ == "acp" && s.acpFetchInGo()) {
		return httpx.DeferBecause("provider type " + typ)
	}
	// Inputs the merge after the switch throws on, and values the URL and
	// headers are built from that this port only handles as strings: leave
	// them to Node before calling the provider.
	existing, err := existingModelMap(row.Val("availableModels"))
	if err != nil {
		return err
	}
	var list []fetched
	var warning string
	if typ == "acp" {
		var er *early
		if list, er, err = s.fetchACP(ctx, db, row); err != nil {
			return err
		}
		if er != nil {
			httpx.JSON(w, r, er.status, er.body)
			return nil
		}
	} else {
		apiKey, ok := row.Val("apiKey").(string)
		if !ok {
			return httpx.DeferBecause("apiKey not a string")
		}
		baseURL, ok := stringOrFalsy(row.Val("baseURL"))
		if !ok || !isASCII(baseURL) {
			return httpx.DeferBecause("baseURL")
		}
		if ch := row.Val("customHeaders"); ch != nil {
			if _, ok := ch.(string); !ok {
				return httpx.DeferBecause("customHeaders not a string")
			}
		}
		var er *early
		list, warning, er, err = s.fetchEachKey(ctx, row, typ, apiKey, baseURL)
		if err != nil {
			return err
		}
		if er != nil {
			httpx.JSON(w, r, er.status, er.body)
			return nil
		}
	}

	// Merge with the stored list, keeping the user's per-model settings.
	fetchedIDs := map[string]bool{}
	autoByID := map[string]*jsonx.Object{}
	for _, f := range list {
		fetchedIDs[f.id] = true
		autoByID[f.id] = f.caps
	}
	toStore := make([]*jsonx.Object, 0, len(list))
	for _, f := range list {
		ex := existing[f.id]
		o := jsonx.NewObject()
		o.Set("id", f.id)
		o.Set("name", f.name)
		if f.description != "" {
			o.Set("description", f.description)
		}
		if typ == "acp" && !f.probedCaps {
			o.Set("capabilities", keepACPCaps(f.caps, ex))
		} else {
			o.Set("capabilities", f.caps)
		}
		if f.apiFormat != "" {
			o.Set("apiFormat", f.apiFormat)
		}
		for _, k := range []string{"capabilityOverrides", "providerOptions", "customHeaders", "extraBody", "imageGenerationMode"} {
			copyIfPresent(o, ex, k)
		}
		toStore = append(toStore, o)
	}
	stored, _ := row.Val("availableModels").([]any)
	for _, e := range stored {
		m, ok := jsonx.AsObject(e)
		if !ok || !jsonx.Truthy(m.Val("isManual")) {
			continue
		}
		mid, _ := m.Val("id").(string)
		if mid == "" || fetchedIDs[mid] {
			continue
		}
		o := jsonx.NewObject()
		o.Set("id", mid)
		for _, k := range []string{"name", "isManual", "apiFormat", "capabilityOverrides", "providerOptions", "customHeaders", "extraBody", "imageGenerationMode"} {
			copyIfPresent(o, m, k)
		}
		toStore = append(toStore, o)
	}

	// The answer's capabilities, computed before the write so a bridge
	// failure still defers cleanly.
	autos := make([]*jsonx.Object, len(toStore))
	var ops []modelcaps.Op
	var at []int
	for i, m := range toStore {
		mid := m.Val("id").(string)
		if c, ok := autoByID[mid]; ok {
			autos[i] = c
			continue
		}
		ops = append(ops, modelcaps.Op{Fn: "forApi", ModelID: mid, ProviderType: capTypeFor(typ, m.Val("apiFormat"))})
		at = append(at, i)
	}
	res, err := s.caps(ctx, false, ops)
	if err != nil {
		return err
	}
	for k, i := range at {
		autos[i] = res[k]
	}
	ops = make([]modelcaps.Op, len(toStore))
	for i, m := range toStore {
		ops[i] = modelcaps.Op{Fn: "withOverrides", ModelID: m.Val("id").(string), ProviderType: capTypeFor(typ, m.Val("apiFormat")), Options: forProvider(overrideOptions(m, autos[i], true), row)}
	}
	merged, err := s.caps(ctx, false, ops)
	if err != nil {
		return err
	}

	all := make([]any, len(toStore))
	for i, m := range toStore {
		all[i] = m
	}
	valid := validModels(all)

	cur, err := s.storeAvailable(ctx, db, id, valid)
	if err != nil {
		return err
	}
	if cur == nil {
		httpx.Error(w, r, 500, "Failed to update provider models")
		return nil
	}
	s.broadcast("provider_updated", cur)

	ids := make([]any, len(toStore))
	models := make([]any, len(toStore))
	for i, m := range toStore {
		ids[i] = m.Val("id")
		o := jsonx.NewObject()
		o.Set("id", m.Val("id"))
		copyIfPresent(o, m, "name")
		copyIfPresent(o, m, "description")
		o.Set("capabilities", merged[i])
		o.Set("autoDetectedCapabilities", autos[i])
		copyIfPresent(o, m, "isManual")
		copyIfPresent(o, m, "apiFormat")
		models[i] = o
	}
	out := jsonx.NewObject()
	if warning != "" {
		out.Set("warning", warning)
	}
	out.Set("data", ids)
	out.Set("models", models)
	httpx.JSON(w, r, 200, out)
	return nil
}

// fetchList is fetchProviderModels' switch.
// fetchEachKey is fetchList for a key field holding several keys
// (multi-key-fetch.ts): each key lists the models it reaches, and the lists
// are merged in key order. Keys that fail are skipped; when every one does,
// the first key's answer stands.
func (s *Service) fetchEachKey(ctx context.Context, row *jsonx.Object, typ, apiKey, baseURL string) ([]fetched, string, *early, error) {
	keys := SplitAPIKeys(apiKey)
	if len(keys) < 2 {
		list, warning, er, err := s.fetchList(ctx, row, typ, apiKey, baseURL)
		return uniqueFetched(list), warning, er, err
	}
	var merged []fetched
	seen := map[string]bool{}
	var warning string
	var firstEr *early
	var firstErr error
	ok := false
	for i, k := range keys {
		list, warn, er, err := s.fetchList(ctx, row, typ, k, baseURL)
		if err != nil || er != nil {
			if i == 0 {
				firstEr, firstErr = er, err
			}
			continue
		}
		ok = true
		if warning == "" {
			warning = warn
		}
		for _, f := range list {
			if !seen[f.id] {
				seen[f.id] = true
				merged = append(merged, f)
			}
		}
	}
	if !ok {
		return nil, "", firstEr, firstErr
	}
	return merged, warning, nil, nil
}

// uniqueFetched keeps the first model of each id. Magpie asked with
// X-Magpie-Drawers lists a model that both chats and draws (Nano Banana)
// twice under one id, once as a chat model and once as kind "image": stored
// twice, it showed as two rows of one name, and only one of them toggled
// (X: @iamforu_).
func uniqueFetched(list []fetched) []fetched {
	seen := make(map[string]bool, len(list))
	out := list[:0:0]
	for _, f := range list {
		if !seen[f.id] {
			seen[f.id] = true
			out = append(out, f)
		}
	}
	return out
}

func (s *Service) fetchList(ctx context.Context, row *jsonx.Object, typ, apiKey, baseURL string) ([]fetched, string, *early, error) {
	custom := baseURL != ""
	or := func(def string) string {
		if baseURL != "" {
			return baseURL
		}
		return def
	}
	static := func(ids []string, names []any, capType string) func() ([]fetched, error) {
		return func() ([]fetched, error) { return s.withCaps(ctx, ids, names, capType) }
	}
	switch typ {
	case "openai":
		u := or("https://api.openai.com/v1") + "/models"
		h := append(bearer(apiKey), gatewayListHeaders(row, apiKey, baseURL)...)
		list, er, err := s.standard(ctx, custom, u, h,
			func(data any) ([]fetched, error) {
				items, err := itemsWithID(data)
				if err != nil {
					return nil, err
				}
				magpie := IsMagpieProvider(row.Val("id"), apiKey, baseURL)
				list, err := s.gatewayModels(ctx, items, "openai", magpie)
				if err != nil {
					return nil, err
				}
				return s.withEmbedders(ctx, row, list, items, u, h, "openai", magpie)
			},
			static([]string{"gpt-4o-mini", "gpt-4o", "gpt-4-turbo", "gpt-3.5-turbo"}, nil, "openai"))
		return list, "", er, err

	case "anthropic":
		list, er, err := s.standard(ctx, custom, or("https://api.anthropic.com/v1")+"/models", anthropicHeaders(apiKey),
			func(data any) ([]fetched, error) {
				ids, err := idsOfData(data, "data")
				if err != nil {
					return nil, err
				}
				return s.withCaps(ctx, ids, nil, "anthropic")
			},
			static([]string{
				"claude-opus-4-1-20250805", "claude-opus-4-20250514", "claude-sonnet-4-20250514", "claude-3-7-sonnet-20250219",
				"claude-3-5-haiku-20241022", "claude-3-haiku-20240307", "claude-opus-4-1", "claude-opus-4-0", "claude-sonnet-4-0",
				"claude-3-7-sonnet-latest", "claude-3-5-haiku-latest",
			}, nil, "anthropic"))
		return list, "", er, err

	case "google":
		base := trailingSlashes.ReplaceAllString(or("https://generativelanguage.googleapis.com/v1beta"), "")
		list, er, err := s.standard(ctx, custom, base+"/models?key="+apiKey, []header{{"x-goog-api-key", apiKey}},
			func(data any) ([]fetched, error) {
				ids, objs, err := googleIDs(data)
				if err != nil {
					return nil, err
				}
				// Every throw a model can cause comes before the lookup.
				names := make([]any, len(ids))
				streaming := make([]bool, len(ids))
				for i, m := range objs {
					names[i] = ids[i]
					if d := m.Val("displayName"); jsonx.Truthy(d) {
						names[i] = d
					}
					switch g := m.Val("supportedGenerationMethods").(type) {
					case nil:
					case []any:
						for _, x := range g {
							if x == "generateContent" {
								streaming[i] = true
							}
						}
					case string:
						streaming[i] = strings.Contains(g, "generateContent")
					default:
						if jsonx.Truthy(g) {
							return nil, typeError() // .includes is not a function
						}
					}
				}
				list, err := s.withCaps(ctx, ids, names, "google")
				if err != nil {
					return nil, err
				}
				for i := range list {
					if streaming[i] {
						c := list[i].caps.Clone()
						c.Set("streaming", true)
						list[i].caps = c
					}
				}
				return list, nil
			},
			static([]string{"gemini-2.5-flash", "gemini-2.0-flash", "gemini-1.5-pro", "gemini-1.5-flash", "gemini-1.0-pro"}, nil, "google"))
		return list, "", er, err

	case "aihubmix": // G356
		list, er, err := s.fetchAihubmix(ctx, apiKey, baseURL)
		return list, "", er, err

	case "opencode-go": // G355
		return s.fetchOpenCodeGo(ctx, row, apiKey, baseURL)

	case "openrouter": // G353
		list, err := s.fetchOpenRouter(ctx, row, apiKey, baseURL)
		return list, "", nil, err

	case "deepseek", "zai-coding-plan":
		def, capType := "https://api.deepseek.com", "deepseek"
		fb := static([]string{"deepseek-flash", "deepseek-v4-pro"}, nil, "deepseek")
		if typ == "zai-coding-plan" {
			def, capType = "https://api.z.ai/api/coding/paas/v4", "zhipuai"
			fb = static([]string{"glm-4.7", "glm-4.6", "glm-4.5"}, []any{"GLM 4.7", "GLM 4.6", "GLM 4.5"}, "zhipuai")
		}
		list, er, err := s.standard(ctx, false, or(def)+"/models", bearer(apiKey),
			func(data any) ([]fetched, error) {
				ids, err := idsOfData(data, "data")
				if err != nil {
					return nil, err
				}
				return s.withCaps(ctx, ids, nil, capType)
			}, fb)
		return list, "", er, err

	case "moonshot", "volcengine":
		def := "https://api.moonshot.cn/v1"
		if typ == "volcengine" {
			def = "https://ark.cn-beijing.volces.com/api/v3"
		}
		res, err := s.get(ctx, or(def)+"/models", bearer(apiKey))
		if err != nil {
			// No try here: the handler's outer catch answers.
			var t *thrown
			if errors.As(err, &t) && t.known {
				return nil, "", &early{500, errorBody("Failed to fetch provider models: " + t.msg)}, nil
			}
			return nil, "", nil, fetchDefer(err, "fetch rejected")
		}
		if !res.ok() {
			return nil, "", failedFetch(res), nil
		}
		data, ok := res.json()
		if !ok {
			return nil, "", nil, httpx.DeferBecause("response not JSON")
		}
		ids, err := idsOfData(data, "data")
		if err != nil {
			return nil, "", nil, fetchDefer(err, "model list shape")
		}
		list, err := s.withCaps(ctx, ids, nil, typ)
		if err != nil {
			return nil, "", nil, err
		}
		if typ == "volcengine" {
			for i := range list {
				if !isASCII(list[i].id) {
					return nil, "", nil, httpx.DeferBecause("non-ASCII model id") // toLowerCase's Unicode rules
				}
				// Node sets imageOutput on the object the lookup returned;
				// a copy keeps any cached capabilities intact.
				if strings.Contains(strings.ToLower(list[i].id), "seedream") {
					c := list[i].caps.Clone()
					c.Set("imageOutput", true)
					list[i].caps = c
				}
			}
		}
		return list, "", nil, nil

	case "kimi-coding-plan":
		fb := func() ([]fetched, error) {
			return []fetched{{id: "kimi-for-coding", name: "kimi-for-coding", caps: kimiCaps(jsonx.NewObject())}}, nil
		}
		list, er, err := s.standard(ctx, false, or("https://api.kimi.com/coding/v1")+"/models", bearer(apiKey),
			func(data any) ([]fetched, error) {
				if data == nil {
					return nil, typeError()
				}
				items, ok := listOrEmpty(propOf(data, "data"))
				if !ok {
					return nil, typeError()
				}
				out := make([]fetched, 0, len(items))
				for _, e := range items {
					if e == nil {
						return nil, typeError()
					}
					m, ok := jsonx.AsObject(e)
					if !ok {
						return nil, httpx.DeferBecause("model entry shape")
					}
					mid, ok := m.Val("id").(string)
					if !ok {
						return nil, httpx.DeferBecause("model entry shape")
					}
					var name any = mid
					if d := m.Val("display_name"); jsonx.Truthy(d) {
						name = d
					}
					out = append(out, fetched{id: mid, name: name, caps: kimiCaps(m)})
				}
				return out, nil
			}, fb)
		return list, "", er, err

	case "azure":
		list, err := s.withCaps(ctx,
			[]string{"model-router", "gpt-4o-mini", "gpt-4o", "gpt-4", "gpt-4-turbo", "gpt-35-turbo", "o1-preview", "o1-mini"},
			[]any{"Model Router", "GPT-4o Mini", "GPT-4o", "GPT-4", "GPT-4 Turbo", "GPT-3.5 Turbo", "o1 Preview", "o1 Mini"}, "azure")
		return list, "", nil, err

	case "custom":
		return s.fetchCustom(ctx, row, apiKey, baseURL)

	case "ollama":
		base := or("http://localhost:11434/v1")
		res, err := s.get(ctx, base+"/models", []header{{"Content-Type", "application/json"}})
		if err == nil {
			if !res.ok() {
				return nil, "", failedFetch(res), nil
			}
			data, ok := res.json()
			if !ok {
				return nil, "", nil, httpx.DeferBecause("response not JSON")
			}
			ids, err := idsOfData(data, "data")
			if err != nil {
				return nil, "", nil, fetchDefer(err, "model list shape")
			}
			list, err := s.withCaps(ctx, ids, nil, "ollama")
			return list, "", nil, err
		}
		var t *thrown
		if errors.As(err, &t) && t.known {
			return nil, "", &early{500, errorBody("Failed to connect to Ollama. Make sure Ollama is running at " + base + ": " + t.msg)}, nil
		}
		return nil, "", nil, fetchDefer(err, "fetch rejected")

	case "cloudflare-ai-gateway":
		if baseURL == "" {
			return nil, "", &early{400, errorBody("Gateway URL is required (e.g., https://gateway.ai.cloudflare.com/v1/{account_id}/{gateway_id}/openai)")}, nil
		}
		cf := strings.ToLower(baseURL)
		var url, capType string
		var h []header
		var fb func() ([]fetched, error)
		parse := func(data any) ([]fetched, error) {
			ids, err := idsOfData(data, "data")
			if err != nil {
				return nil, err
			}
			return s.withCaps(ctx, ids, nil, capType)
		}
		switch {
		case strings.Contains(cf, "/anthropic"):
			url, capType = baseURL+"/models", "anthropic"
			h = []header{{"x-api-key", apiKey}, {"anthropic-version", "2023-06-01"}}
			fb = static([]string{"claude-sonnet-4-20250514", "claude-opus-4-20250918", "claude-3-5-haiku-20241022"}, nil, "anthropic")
		case strings.Contains(cf, "/google"):
			url, capType = baseURL+"/models?key="+apiKey, "google"
			fb = func() ([]fetched, error) { return nil, nil }
			parse = func(data any) ([]fetched, error) {
				ids, _, err := googleIDs(data)
				if err != nil {
					return nil, err
				}
				return s.withCaps(ctx, ids, nil, "google")
			}
		default:
			url, capType = baseURL+"/models", "openai"
			h = bearer(apiKey)
			fb = static([]string{"gpt-4o", "gpt-4o-mini", "gpt-4-turbo"}, nil, "openai")
		}
		// A non-ok status leaves the list empty (no throw); every throw
		// in the try falls back.
		res, err := s.get(ctx, url, h)
		if err == nil {
			if !res.ok() {
				return nil, "", nil, nil
			}
			data, ok := res.json()
			if !ok {
				err = typeError()
			} else {
				var list []fetched
				if list, err = parse(data); err == nil {
					return list, "", nil, nil
				}
			}
		}
		var t *thrown
		if !errors.As(err, &t) {
			return nil, "", nil, fetchDefer(err, "fetch rejected")
		}
		list, err := fb()
		return list, "", nil, err
	}
	return nil, "", &early{400, errorBody("Unsupported provider type")}, nil
}

// kimiCaps is the Kimi case's buildCapabilities.
func kimiCaps(m *jsonx.Object) *jsonx.Object {
	or := func(k string) any {
		if v := m.Val(k); v != nil {
			return v
		}
		return false
	}
	vision := or("supports_image_in")
	if !jsonx.Truthy(vision) {
		vision = or("supports_video_in")
	}
	c := jsonx.NewObject()
	c.Set("streaming", true)
	c.Set("functionCalling", true)
	c.Set("vision", vision)
	c.Set("reasoning", or("supports_reasoning"))
	if v, has := m.Get("context_length"); has {
		c.Set("contextWindow", v)
	}
	return c
}

// fetchCustom is the 'custom' case: /models (and /v1/models) with the
// provider's headers; any failure falls back to the stored list with a
// warning.
func (s *Service) fetchCustom(ctx context.Context, row *jsonx.Object, apiKey, baseURL string) ([]fetched, string, *early, error) {
	var customHeaders any
	if raw, _ := row.Val("customHeaders").(string); raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			customHeaders = v
		}
	}
	if baseURL == "" {
		return nil, "", &early{400, errorBody("Base URL is required for custom providers")}, nil
	}
	anthropic := row.Val("apiFormat") == "anthropic"

	// {...authHeaders, 'Content-Type': ..., ...customHeadersObj}
	hdr := jsonx.NewObject()
	if anthropic {
		hdr.Set("x-api-key", apiKey)
		hdr.Set("anthropic-version", "2023-06-01")
	} else {
		hdr.Set("Authorization", "Bearer "+apiKey)
	}
	hdr.Set("Content-Type", "application/json")
	for _, g := range gatewayListHeaders(row, apiKey, baseURL) {
		hdr.Set(g.Name, g.Value)
	}
	switch ch := customHeaders.(type) {
	case nil, float64, bool:
	case *jsonx.Object:
		for _, k := range ch.Keys() {
			v, ok := ch.Val(k).(string)
			if !ok {
				return nil, "", nil, httpx.DeferBecause("custom header value not a string") // undici's String() of the value
			}
			hdr.Set(k, v)
		}
	default:
		return nil, "", nil, httpx.DeferBecause("custom headers not an object") // a string or an array spreads its indexes
	}
	h := make([]header, 0, hdr.Len())
	for _, k := range hdr.Keys() {
		h = append(h, header{k, hdr.Val(k).(string)})
	}

	base := trailingSlashes.ReplaceAllString(baseURL, "")
	urls := []string{base + "/models"}
	if !versionSuffix.MatchString(base) {
		urls = append(urls, base+"/v1/models")
	}
	capType := "custom"
	if anthropic {
		capType = "anthropic"
	}

	var res *fetchResult
	var err error
	var from string
	for _, from = range urls {
		if res, err = s.get(ctx, from, h); err != nil || res.ok() {
			break
		}
	}
	if err == nil {
		if res.ok() {
			data, ok := res.json()
			if !ok {
				return nil, "", nil, httpx.DeferBecause("response not JSON") // the SyntaxError's text is in the warning
			}
			items, err := itemsWithID(data)
			if err != nil {
				return nil, "", nil, fetchDefer(err, "model list shape")
			}
			magpie := IsMagpieProvider(row.Val("id"), apiKey, baseURL)
			list, err := s.gatewayModels(ctx, items, capType, magpie)
			if err == nil {
				list, err = s.withEmbedders(ctx, row, list, items, from, h, capType, magpie)
			}
			return list, "", nil, err
		}
		err = httpThrown(res)
	}
	var t *thrown
	if !errors.As(err, &t) || !t.known {
		return nil, "", nil, fetchDefer(err, "fetch rejected")
	}
	warning := "Could not list models from the provider (" + t.msg + "). Showing previously stored models — add model names manually if the list is incomplete."
	stored, _ := row.Val("availableModels").([]any)
	var ids []string
	var names []any
	embedders := map[string]bool{}
	for _, e := range stored {
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		mid, _ := m.Val("id").(string)
		if mid == "" {
			continue
		}
		ids = append(ids, mid)
		embedders[mid] = storedEmbeds(m)
		var name any = mid
		if n := m.Val("name"); jsonx.Truthy(n) {
			name = n
		}
		names = append(names, name)
	}
	if len(ids) == 0 {
		return nil, warning, nil, nil
	}
	list, err := s.withCaps(ctx, ids, names, "custom")
	for i := range list {
		if embedders[list[i].id] { // only the gateway could say so
			list[i].caps = list[i].caps.Clone()
			list[i].caps.Set("embedding", true)
		}
	}
	return list, warning, nil, err
}

// storeAvailable is updateProviderAvailableModels: nil when the row is gone.
func (s *Service) storeAvailable(ctx context.Context, db *sql.DB, id string, valid []any) (*jsonx.Object, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, httpx.DeferBecause("store")
	}
	defer tx.Rollback()
	cur, err := providerByID(ctx, tx, id)
	if err != nil {
		return nil, httpx.DeferBecause("store")
	}
	if cur == nil {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `update "providers" set "available_models" = ? where "providers"."id" = ?`, jsonx.MarshalString(valid), id); err != nil {
		return nil, httpx.DeferBecause("store")
	}
	if err := tx.Commit(); err != nil {
		return nil, httpx.DeferBecause("store")
	}
	cur.Set("availableModels", valid)
	return cur, nil
}

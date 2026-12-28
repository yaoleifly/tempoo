// Package embeddings is the Go port of the remote half of Alma's text
// embeddings: AlmaServer.getEmbeddingProvider (electron/server.ts), which
// picks the provider from settings.memory.embeddingModel and the stored
// providers, and memoryService.generateEmbedding's OpenAI-compatible and
// Google calls (electron/memory-service.ts), made through networkFetch.
//
// The local model (provider "__local__") runs in Go when the Local runner
// given to MemoryEmbedder and EmbedVia can run it (localembed.Runner,
// G263); otherwise Embed answers ErrNode for it, and the caller asks
// Node's /__alma_go/memory-embedding bridge instead. ErrNode is also the answer
// wherever this port is not sure it would do what Node does: a URL whose
// WHATWG validity Go cannot vouch for, a request networkFetch's Go port
// does not reproduce, or a provider answer of an unexpected shape (Node
// then makes the same request again).
package embeddings

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
)

// ErrNode means: ask Node.
var ErrNode = errors.New("embeddings: defer to Node")

// Provider is memory-service.ts EmbeddingProvider.
type Provider struct {
	Type    string // openai | google | custom | local
	APIKey  string // "" = undefined
	BaseURL string // "" = undefined
	Model   string
}

// Result is one generateEmbedding outcome, in the shape of Node's
// /__alma_go/memory-embedding answer.
type Result struct {
	Vector []float64
	// JSON is JSON.stringify(vector), the text Node's SQL inserts.
	JSON string
	// Failed: generateEmbedding threw; Message is the Error's message.
	Failed  bool
	Message string
}

const defaultModel = "text-embedding-3-small"

var schemeRE = lazyre.New(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

// validURL is `new URL(s)` not throwing. ok=false: Go cannot tell.
func validURL(s string) (valid, ok bool) {
	if s == "" {
		return false, true
	}
	t := strings.TrimFunc(s, func(r rune) bool { return r <= 0x20 })
	if !schemeRE.MatchString(t) {
		// No scheme: a relative URL with no base always throws.
		if strings.ContainsAny(t, ":") {
			return false, false
		}
		return false, true
	}
	scheme := strings.ToLower(t[:strings.IndexByte(t, ':')])
	if scheme != "http" && scheme != "https" {
		return false, false
	}
	for _, c := range t {
		if c <= 0x20 || c == '\\' || c > 0x7e {
			return false, false
		}
	}
	u, err := url.Parse(t)
	if err != nil {
		return false, false
	}
	if u.Host == "" || u.Opaque != "" {
		return false, false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n > 65535 {
			return false, false
		}
	}
	return true, true
}

// sdkType is database-schema.ts getEmbeddingSdkType.
func sdkType(t string) string {
	switch t {
	case "openai", "aihubmix", "openrouter", "deepseek", "azure", "moonshot", "ollama":
		return "openai"
	case "google":
		return "google"
	}
	return "custom"
}

const aihubmixOpenAIBaseURL = "https://api.inferera.com/v1"

// aihubmixBase is shared/lib/aihubmix.ts resolveAihubmixOpenAIBaseURL.
func aihubmixBase(base string) string {
	n := strings.TrimRightFunc(strings.TrimFunc(base, jsonx.IsJSSpace), func(r rune) bool { return r == '/' })
	if n == "" || n == "https://aihubmix.com" || n == "https://aihubmix.com/v1" {
		return aihubmixOpenAIBaseURL
	}
	return n
}

// ParseModelString is electron/model-utils.ts parseModelString.
func ParseModelString(m string) (providerID, modelID string, ok bool) {
	if m == "" {
		return "", "", false
	}
	if strings.HasPrefix(m, "plugin:") {
		parts := strings.Split(m, ":")
		if len(parts) >= 4 {
			providerID = strings.Join(parts[:3], ":")
			modelID = strings.Join(parts[3:], ":")
			if providerID != "" && modelID != "" {
				return providerID, modelID, true
			}
		}
		return "", "", false
	}
	i := strings.IndexByte(m, ':')
	if i <= 0 || i == len(m)-1 {
		return "", "", false
	}
	return m[:i], m[i+1:], true
}

type row struct {
	id, typ, apiKey, baseURL string
	hasBase, enabled         bool
	models                   any // the stored list
}

func rowOf(o *jsonx.Object) (row, bool) {
	r := row{}
	var ok bool
	if r.id, ok = o.Val("id").(string); !ok {
		return r, false
	}
	if r.typ, ok = o.Val("type").(string); !ok {
		return r, false
	}
	if r.apiKey, ok = o.Val("apiKey").(string); !ok {
		return r, false
	}
	r.apiKey = providers.PrimaryAPIKey(r.apiKey)
	r.models = o.Val("availableModels")
	switch b := o.Val("baseURL").(type) {
	case string:
		r.baseURL, r.hasBase = b, b != ""
	case nil:
	default:
		return r, false
	}
	if r.enabled, ok = o.Val("enabled").(bool); !ok {
		return r, false
	}
	return r, true
}

// Resolve is getEmbeddingProvider: nil when there is none.
func Resolve(ctx context.Context, db *sql.DB) (*Provider, error) {
	rowsObj, err := providers.AllRows(ctx, db)
	if err != nil {
		return nil, ErrNode
	}
	rows := make([]row, 0, len(rowsObj))
	for _, o := range rowsObj {
		r, ok := rowOf(o)
		if !ok {
			return nil, ErrNode
		}
		rows = append(rows, r)
	}
	var vErr error
	valid := func(s string) bool {
		v, ok := validURL(s)
		if !ok {
			vErr = ErrNode
		}
		return v
	}
	hasCredentials := func(p row) bool {
		return p.apiKey != "" || (p.typ == "custom" && p.hasBase && valid(p.baseURL))
	}

	configured := ""
	model := defaultModel
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err == nil {
		// A parse error, a non-object, or a non-string embeddingModel (on
		// which parseModelString throws) all keep the defaults.
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				if mem, ok := jsonx.AsObject(o.Val("memory")); ok {
					if s, ok := mem.Val("embeddingModel").(string); ok && s != "" {
						if pid, mid, ok := ParseModelString(s); ok {
							configured, model = pid, mid
						} else {
							model = s
						}
					}
				}
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNode
	}

	if configured == "__local__" {
		return &Provider{Type: "local", Model: model}, nil
	}
	base := func(p row) string {
		if p.hasBase && valid(p.baseURL) {
			return p.baseURL
		}
		return ""
	}
	done := func(p *Provider) (*Provider, error) {
		if vErr != nil {
			return nil, vErr
		}
		return p, nil
	}
	if configured != "" {
		for _, p := range rows {
			if p.id == configured && p.enabled && hasCredentials(p) {
				return done(&Provider{Type: sdkType(p.typ), APIKey: p.apiKey, BaseURL: base(p), Model: providers.EmbedderOf(p.models, model)})
			}
		}
	}
	find := func(typ string) (row, bool) {
		for _, p := range rows {
			if p.typ == typ && p.enabled && p.apiKey != "" {
				return p, true
			}
		}
		return row{}, false
	}
	if p, ok := find("openai"); ok {
		return done(&Provider{Type: "openai", APIKey: p.apiKey, BaseURL: base(p), Model: providers.EmbedderOf(p.models, model)})
	}
	if p, ok := find("aihubmix"); ok {
		b := aihubmixOpenAIBaseURL
		if p.hasBase && valid(p.baseURL) {
			b = aihubmixBase(p.baseURL)
		}
		return done(&Provider{Type: "openai", APIKey: p.apiKey, BaseURL: b, Model: model})
	}
	if p, ok := find("openrouter"); ok {
		b := base(p)
		if b == "" {
			b = "https://openrouter.ai/api/v1"
		}
		return done(&Provider{Type: "openai", APIKey: p.apiKey, BaseURL: b, Model: model})
	}
	if p, ok := find("google"); ok {
		m := model
		if m == "" {
			m = "text-embedding-004"
		}
		return done(&Provider{Type: "google", APIKey: p.apiKey, BaseURL: base(p), Model: m})
	}
	for _, p := range rows {
		if p.typ == "custom" && p.enabled && hasCredentials(p) && p.hasBase && valid(p.baseURL) {
			if configured == "" {
				return done(nil)
			}
			return done(&Provider{Type: "custom", APIKey: p.apiKey, BaseURL: p.baseURL, Model: model})
		}
	}
	return done(nil)
}

// Embed is memoryService.generateEmbedding(text, p) for a remote provider.
func Embed(ctx context.Context, db func() *sql.DB, p *Provider, text string) (*Result, error) {
	if p.Type == "local" {
		return nil, ErrNode
	}
	var target string
	var body *jsonx.Object
	headers := []providers.Header{{Name: "Content-Type", Value: "application/json"}}
	label := "Embedding API error"
	if p.Type == "google" {
		model := p.Model
		if model == "" {
			model = "text-embedding-004"
		}
		b := p.BaseURL
		if b == "" {
			b = "https://generativelanguage.googleapis.com/v1beta"
		}
		target = b + "/models/" + model + ":embedContent?key=" + p.APIKey
		part := jsonx.NewObject()
		part.Set("text", text)
		content := jsonx.NewObject()
		content.Set("parts", []any{part})
		body = jsonx.NewObject()
		body.Set("model", "models/"+model)
		body.Set("content", content)
		label = "Google Embedding API error"
	} else {
		b := p.BaseURL
		if b == "" {
			b = "https://api.openai.com/v1"
		}
		model := p.Model
		if model == "" {
			model = defaultModel
		}
		target = b + "/embeddings"
		if p.APIKey != "" {
			headers = append(headers, providers.Header{Name: "Authorization", Value: "Bearer " + p.APIKey})
		}
		body = jsonx.NewObject()
		body.Set("input", text)
		body.Set("model", model)
	}
	res, err := providers.NetForward(ctx, db, "POST", target, headers, jsonx.Marshal(body))
	if err != nil {
		if errors.Is(err, providers.ErrUnportedFetch) || ctx.Err() != nil {
			return nil, ErrNode
		}
		return &Result{Failed: true, Message: err.Error()}, nil
	}
	if !res.OK() {
		return &Result{Failed: true, Message: label + ": " + strconv.Itoa(res.Status) + " - " + res.Text()}, nil
	}
	data, ok := res.JSON()
	if !ok {
		return nil, ErrNode
	}
	var vec any
	if p.Type == "google" {
		if o, ok := data.(*jsonx.Object); ok && o != nil {
			if e, ok := o.Val("embedding").(*jsonx.Object); ok && e != nil {
				vec = e.Val("values")
			}
		}
	} else if o, ok := data.(*jsonx.Object); ok && o != nil {
		if arr, ok := o.Val("data").([]any); ok && len(arr) > 0 {
			if first, ok := arr[0].(*jsonx.Object); ok && first != nil {
				vec = first.Val("embedding")
			}
		}
	}
	arr, ok := vec.([]any)
	if !ok {
		return nil, ErrNode
	}
	out := make([]float64, len(arr))
	for i, v := range arr {
		f, ok := v.(float64)
		if !ok || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, ErrNode
		}
		out[i] = f
	}
	return &Result{Vector: out, JSON: string(jsonx.Marshal(arr))}, nil
}

// Local runs a local model in Go (localembed.Runner.Embed); an error
// leaves the text to Node.
type Local func(ctx context.Context, model, text string) ([]float32, error)

// local is generateEmbedding for the local provider, in Go. With nil, why
// is the fixed phrase the Node wake reason gives (G374b).
func local(ctx context.Context, run Local, p *Provider, text string) (e *nodebridge.MemoryEmbedding, why string) {
	if run == nil {
		return nil, "no local runner"
	}
	v, err := run(ctx, p.Model, text)
	if err != nil {
		if why = httpx.DeferWhy(err); why == "" {
			why = "local model error"
		}
		return nil, why
	}
	if len(v) == 0 {
		return nil, "local model empty vector"
	}
	arr := make([]any, len(v))
	for i, x := range v {
		f := float64(x)
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, "local model bad vector"
		}
		arr[i] = f
	}
	return &nodebridge.MemoryEmbedding{JSON: string(jsonx.Marshal(arr)), Dims: len(arr)}, ""
}

// toNode is node with the wake saying why.
func toNode(ctx context.Context, node func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error), text *string, why string) (*nodebridge.MemoryEmbedding, error) {
	return node(httpx.WithDeferWhy(ctx, why), text)
}

// MemoryEmbedder is Node's /__alma_go/memory-embedding answered in Go
// (getEmbeddingProvider, then generateEmbedding): a nil text only probes
// for a provider. The local model runs in run when it can; it and every
// ErrNode case otherwise go to node, the bridge itself.
func MemoryEmbedder(db func() *sql.DB, node func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error), run Local) func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
	return func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
		d := db()
		if d == nil {
			return toNode(ctx, node, text, "no database")
		}
		p, err := Resolve(ctx, d)
		if err != nil {
			return toNode(ctx, node, text, "embedding provider settings")
		}
		if p == nil {
			return &nodebridge.MemoryEmbedding{NoProvider: true}, nil
		}
		if text == nil {
			return &nodebridge.MemoryEmbedding{}, nil
		}
		if p.Type == "local" {
			e, why := local(ctx, run, p, *text)
			if e != nil {
				return e, nil
			}
			return toNode(ctx, node, text, why)
		}
		res, err := Embed(ctx, db, p, *text)
		if err != nil {
			return toNode(ctx, node, text, "remote embedding")
		}
		if res.Failed {
			return &nodebridge.MemoryEmbedding{Failed: true, Details: res.Message, Text: res.Message, Restore: res.Message}, nil
		}
		return &nodebridge.MemoryEmbedding{JSON: res.JSON, Dims: len(res.Vector)}, nil
	}
}

// EmbedVia is generateEmbedding(text, p) for a provider resolved once (the
// rebuild's): Go for the remote providers and the local models run can
// run, node for the other local models and every ErrNode case.
func EmbedVia(db func() *sql.DB, node func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error), run Local) func(ctx context.Context, p *Provider, text string) (*nodebridge.MemoryEmbedding, error) {
	return func(ctx context.Context, p *Provider, text string) (*nodebridge.MemoryEmbedding, error) {
		if p.Type == "local" {
			e, why := local(ctx, run, p, text)
			if e != nil {
				return e, nil
			}
			return toNode(ctx, node, &text, why)
		}
		res, err := Embed(ctx, db, p, text)
		if err != nil {
			return toNode(ctx, node, &text, "remote embedding")
		}
		if res.Failed {
			return &nodebridge.MemoryEmbedding{Failed: true, Details: res.Message, Text: res.Message, Restore: res.Message}, nil
		}
		return &nodebridge.MemoryEmbedding{JSON: res.JSON, Dims: len(res.Vector)}, nil
	}
}

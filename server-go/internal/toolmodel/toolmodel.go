// Package toolmodel is the Go port of GET /api/tool-model and GET
// /api/tool-model/memory (getEffectiveToolModel / getMemoryToolModel in
// electron/tool-model.ts).
//
// Auto-detection also weighs plugin providers, which live in Node's plugin
// runtime (providerRegistry). They sort last, so Go answers whenever a
// configured model or a database provider decides the result, and defers
// to Node when only a plugin provider could — unless Node has just said
// its plugin registry is empty (SetPluginsEmpty): then the answer is null
// here too. POST /api/tool-model/test is internal/toolanalysis's (B90).
package toolmodel

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "tool-model"

var preferred = map[string][]string{
	"openai":    {"gpt-4o-mini", "gpt-4o-mini-2024-07-18", "gpt-4o", "gpt-4o-2024-11-20"},
	"anthropic": {"claude-haiku-4-5-20251001", "claude-3-5-haiku-20241022", "claude-3-haiku-20240307"},
	"google":    {"gemini-2.5-flash", "gemini-2.0-flash", "gemini-2.0-flash-exp", "gemini-1.5-flash"},
}

var priority = []string{"openai", "anthropic", "google", "openrouter", "custom", "plugin"}

var officialHosts = map[string]bool{"api.openai.com": true, "api.anthropic.com": true, "generativelanguage.googleapis.com": true}

var pluginsEmpty atomic.Pointer[func() bool]

// SetPluginsEmpty installs the check that Node's plugin provider registry
// is empty (providerRegistry.list() is []): auto-detection that no
// database provider decides is then null, as Node's loop finds nothing
// either. Nil, an answer of false, or ALMA_NODE_TOOL_MODEL_PLUGINS=1 keeps
// deferring to Node.
func SetPluginsEmpty(f func() bool) {
	if f == nil {
		pluginsEmpty.Store(nil)
		return
	}
	pluginsEmpty.Store(&f)
}

func noPluginProviders() bool {
	if os.Getenv("ALMA_NODE_TOOL_MODEL_PLUGINS") == "1" {
		return false
	}
	f := pluginsEmpty.Load()
	return f != nil && (*f)()
}

// Register adds the group's Go routes.
func Register(r *router.Registry, db func() *sql.DB) {
	handler := func(memory bool) router.Handler {
		return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
			if db == nil || db() == nil {
				return httpx.DeferBecause("no database")
			}
			res, err := resolve(db(), memory)
			if err != nil {
				if why := httpx.DeferWhy(err); why != "" {
					return httpx.DeferBecause(why) // G421
				}
				return httpx.DeferBecause("database read")
			}
			httpx.JSON(w, r, 200, res)
			return nil
		}
	}
	r.Handle(http.MethodGet, "/api/tool-model", Group, false, handler(false))
	r.Handle(http.MethodGet, "/api/tool-model/memory", Group, false, handler(true))
}

func result(model any, auto bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("model", model)
	o.Set("isAutoDetected", auto)
	return o
}

// resolve is getMemoryToolModel (memory) or getEffectiveToolModel.
// ErrDefer when Node's answer depends on its plugin providers or Node
// would throw.
func resolve(db *sql.DB, memory bool) (*jsonx.Object, error) {
	settings, err := readSettings(db)
	if err != nil {
		return nil, err
	}
	if memory {
		if m := dig(settings, "memory", "toolModel"); jsonx.Truthy(m) {
			return result(m, false), nil
		}
	}
	if m := dig(settings, "toolModel", "model"); jsonx.Truthy(m) {
		return result(m, false), nil
	}
	providers, err := readProviders(db)
	if err != nil {
		return nil, err
	}
	model, decided, pluginsNext := autoDetect(providers)
	if !decided {
		if pluginsNext && noPluginProviders() {
			return result(nil, true), nil // getAutoDetectedToolModel's null
		}
		if pluginsNext {
			return nil, httpx.DeferBecause("plugin providers decide")
		}
		return nil, httpx.DeferBecause("base URL Go cannot parse")
	}
	return result(model, true), nil
}

// dig is parsed.a?.b, with parse errors and a TypeError on a null parsed
// value both ignored by Node's try/catch.
func dig(v any, a, b string) any {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	inner, ok := jsonx.AsObject(o.Val(a))
	if !ok {
		return nil
	}
	return inner.Val(b)
}

// readSettings is JSON.parse(getSettings().settingsData), nil when absent
// or unparseable.
func readSettings(db *sql.DB) (any, error) {
	var raw any
	err := db.QueryRow(`SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default' LIMIT 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s, ok := raw.(string)
	if !ok {
		return nil, httpx.DeferBecause("settings not text")
	}
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return nil, nil
	}
	return v, nil
}

// provider is the part of a providers row auto-detection reads.
type provider struct {
	id, typ, apiKey string
	enabled         bool
	baseURL         *string
	models, avail   any
}

// readProviders is getAllProviders() (created_at desc). Every json
// column is parsed, as Drizzle does, so a row Node would fail on defers.
func readProviders(db *sql.DB) ([]provider, error) {
	rows, err := db.Query(`SELECT "id", "type", "api_key", "enabled", "base_url", "models", "available_models", "acp_args", "acp_mcp_server_ids", "acp_model_mapping" FROM "providers" ORDER BY "created_at" DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []provider
	for rows.Next() {
		var id, typ, apiKey, enabled, baseURL any
		js := make([]any, 5)
		if err := rows.Scan(&id, &typ, &apiKey, &enabled, &baseURL, &js[0], &js[1], &js[2], &js[3], &js[4]); err != nil {
			return nil, err
		}
		var p provider
		var ok1, ok2, ok3 bool
		p.id, ok1 = id.(string)
		p.typ, ok2 = typ.(string)
		p.apiKey, ok3 = apiKey.(string)
		if !ok1 || !ok2 || !ok3 {
			return nil, httpx.DeferBecause("provider row shape")
		}
		switch x := enabled.(type) {
		case int64:
			p.enabled = x == 1
		case nil:
		default:
			return nil, httpx.DeferBecause("provider row shape")
		}
		switch x := baseURL.(type) {
		case string:
			p.baseURL = &x
		case nil:
		default:
			return nil, httpx.DeferBecause("provider row shape")
		}
		parsed := make([]any, len(js))
		for i, v := range js {
			switch x := v.(type) {
			case nil:
			case string:
				pv, err := jsonx.Parse([]byte(x))
				if err != nil {
					return nil, httpx.DeferBecause("provider json column")
				}
				parsed[i] = pv
			default:
				return nil, httpx.DeferBecause("provider json column")
			}
		}
		p.models, p.avail = parsed[0], parsed[1]
		out = append(out, p)
	}
	return out, rows.Err()
}

var simpleURL = lazyre.New(`^[hH][tT][tT][pP][sS]?://([A-Za-z0-9.-]+)(?::([0-9]*))?(?:[/?#][!-~]*)?$`)

// official is isOfficialBaseURL; ok=false for a URL whose WHATWG parse
// this port does not reproduce.
func official(baseURL *string) (isOfficial, ok bool) {
	if baseURL == nil || *baseURL == "" {
		return true, true
	}
	m := simpleURL.FindStringSubmatch(*baseURL)
	if m == nil || strings.Contains(*baseURL, `\`) {
		return false, notOfficialAnyParse(*baseURL)
	}
	if port := strings.TrimLeft(m[2], "0"); len(port) > 5 || (len(port) == 5 && port > "65535") {
		return false, true // new URL throws: treated as third-party
	}
	return officialHosts[strings.ToLower(m[1])], true
}

// notOfficialAnyParse (G421) is true when no WHATWG parse of u (any
// scheme: new URL takes "ftp:" or "localhost:8080" too) can give one of
// the official hostnames, so isOfficialBaseURL is false whether new URL
// throws or not. A hostname comes from u's own characters, lowercased,
// percent-decoded and IDNA-mapped, with tabs and newlines dropped: an
// ASCII u without "%" that holds no official name (tabs and newlines
// removed, lowercased) has none.
func notOfficialAnyParse(u string) bool {
	low := strings.ToLower(strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(u))
	for i := 0; i < len(low); i++ {
		if low[i] >= 0x80 || low[i] == '%' {
			return false
		}
	}
	for h := range officialHosts {
		if strings.Contains(low, h) {
			return false
		}
	}
	return true
}

func rank(typ string) int {
	for i, p := range priority {
		if p == typ {
			return i
		}
	}
	return -1
}

// autoDetect is getAutoDetectedToolModel over the database providers.
// decided=false when none of them yields a model: Node would go on to its
// plugin providers (always ranked after these), pluginsNext=true; false
// when this port cannot tell (a base URL it does not parse).
func autoDetect(providers []provider) (model any, decided, pluginsNext bool) {
	var cands []provider
	for _, p := range providers {
		if p.enabled && p.apiKey != "" && p.typ != "acp" {
			cands = append(cands, p)
		}
	}
	// A stable sort by priority, as V8's Array.prototype.sort.
	sorted := make([]provider, 0, len(cands))
	for _, want := range append([]int{-1}, 0, 1, 2, 3, 4, 5) {
		for _, p := range cands {
			if rank(p.typ) == want {
				sorted = append(sorted, p)
			}
		}
	}
	for _, p := range sorted {
		pref := preferred[p.typ]
		if len(pref) == 0 {
			continue
		}
		isOfficial, ok := official(p.baseURL)
		if !ok {
			return nil, false, false
		}
		var pick string
		if isOfficial {
			pick = pref[0]
		} else {
			known := knownModels(p)
			if len(known) == 0 {
				pick = pref[0]
			} else {
				for _, m := range pref {
					if known[m] {
						pick = m
						break
					}
				}
			}
		}
		if pick == "" {
			continue
		}
		return p.id + ":" + pick, true, false
	}
	return nil, false, true
}

// knownModels is the string ids of models and availableModels[].id.
func knownModels(p provider) map[string]bool {
	known := map[string]bool{}
	if arr, ok := p.models.([]any); ok {
		for _, m := range arr {
			if s, ok := m.(string); ok {
				known[s] = true
			}
		}
	}
	if arr, ok := p.avail.([]any); ok {
		for _, m := range arr {
			if o, ok := jsonx.AsObject(m); ok {
				if s, ok := o.Val("id").(string); ok {
					known[s] = true
				}
			}
		}
	}
	return known
}

// Resolve is getMemoryToolModel (memory) or getEffectiveToolModel for other
// packages: {model, isAutoDetected}, or ErrDefer when Node's plugin
// providers decide or Node would throw.
func Resolve(db *sql.DB, memory bool) (*jsonx.Object, error) { return resolve(db, memory) }

// Setting is JSON.parse(getSettings().settingsData)?.[a]?.[b], nil when
// absent (a missing row, unparseable JSON, a null parsed value).
func Setting(db *sql.DB, a, b string) (any, error) {
	v, err := readSettings(db)
	if err != nil {
		return nil, err
	}
	return dig(v, a, b), nil
}

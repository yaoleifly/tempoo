// Package providers is the Go port of the provider routes of
// electron/server.ts: the provider CRUD (/api/providers), the model lists
// (GET /api/models, GET/PUT /api/providers/:id/models), fetching a
// provider's model list from its API (POST /api/providers/:id/models/fetch)
// and the /ws/providers channel.
//
// Node keeps no copy of a provider row (every reader goes to the database),
// so a Go write needs no cache refresh in Node, with one exception: PUT
// models drops Node's usage-stats cache (nodebridge.ProviderModelsWritten).
// Model capabilities come from catalogs Node holds in memory (models.dev,
// aihubmix, ACP), and plugin providers live in Node's plugin runtime: the
// handlers ask Node for both through the bridge, and defer when it fails.
//
// Proxied to Node: plugin providers (`plugin:*` ids), the
// authenticate/logout/accounts/refresh-quotas/plugin-sign-in routes,
// and fetching models for the aihubmix, openrouter, opencode-go, copilot,
// claude-subscription and acp types (catalog files, OAuth tokens, ACP
// processes), plus a system proxy (Chromium's resolver).
package providers

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/visionmem"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// Group is the route group's kill-switch name.
const Group = "providers"

// Service serves the providers group.
type Service struct {
	DB     func() *sql.DB // nil until the database is open
	Bridge *nodebridge.Client
	// Caps answers the capability lookups (modelcaps.Catalog); nil defers.
	Caps Capabilities
	// For the /ws/providers channel Register builds.
	NodeAddr  func() string
	WaitReady func(ctx context.Context) error
	Admit     func(c *wshub.Client) bool

	Channel *wshub.Channel
	// Changed is called after every frame Go sends on /ws/providers: the
	// phones have no socket there and hear of it over /ws/threads.
	Changed func()

	// TestModel builds the model POST /api/providers/:id/test calls (B43);
	// nil leaves the route to Node. TestInternal and Now are for tests.
	TestModel    TestModelFunc
	TestInternal ai.Internal
	Now          func() time.Time
	// ACPTest prepares an ACP provider's test (G398): run starts a
	// throwaway agent and answers with the models its session offers.
	// ok false (or nil) leaves the test to Node.
	ACPTest func(ctx context.Context, db *sql.DB, row *jsonx.Object) (run func() (int, error), ok bool)
	// ACPDiscover prepares an ACP provider's model discovery (G442): run
	// starts a throwaway agent and answers with its session/new response
	// as JSON. ok false (or nil) leaves the fetch to Node.
	ACPDiscover func(ctx context.Context, db *sql.DB, row *jsonx.Object) (run func() ([]byte, error), ok bool)
	// CodexCatalogFile is codex's models_cache.json (G442; nil: none).
	CodexCatalogFile func() string

	// ResolveSystemProxy answers the proxy test's "system" type (the
	// proxy for a target, "" for direct); nil leaves that test to Node.
	ResolveSystemProxy func(ctx context.Context, target string) (string, error)

	enabled bool
	mu      sync.Mutex // serializes this process's provider writes

	changedOnce sync.Once // changedCh: magpieChanged
	changedCh   chan struct{}
	fetch       *netFetcher
}

var errDefer = httpx.ErrDefer

// Capabilities runs model-capabilities calls (modelcaps.Catalog.Run).
type Capabilities interface {
	Run(ctx context.Context, warm bool, ops []modelcaps.Op) ([]any, error)
}

// Register adds the group's routes, in Express registration order.
func (s *Service) Register(r *router.Registry) {
	if s.Channel == nil {
		s.Channel = &wshub.Channel{Name: "providers", WaitReady: s.WaitReady, Admit: s.Admit}
		if s.NodeAddr != nil && !nodebridge.SyncHubsOwned() { // G8: Node's frames come over the bridge
			s.Channel.Upstream = func() string { return "ws://" + s.NodeAddr() + "/ws/providers" }
		}
	}
	s.Channel.OnUpstreamReconnect = s.Resync
	s.fetch = &netFetcher{DB: s.DB, ResolveSystemProxy: s.ResolveSystemProxy}
	s.enabled = r.Enabled(Group)

	r.Handle(http.MethodGet, "/api/providers", Group, false, s.List)
	r.Handle(http.MethodPost, "/api/providers", Group, true, s.Create)
	r.Handle(http.MethodPut, "/api/providers/:id", Group, true, s.Update)
	r.Handle(http.MethodDelete, "/api/providers/:id", Group, false, s.Delete)
	r.Handle(http.MethodGet, "/api/models", Group, false, s.Models)
	r.Handle(http.MethodGet, "/api/providers/:id/models", Group, false, s.ProviderModels)
	r.Handle(http.MethodPost, "/api/providers/:id/models/fetch", Group, false, s.FetchModels)
	r.Handle(http.MethodPut, "/api/providers/:id/models", Group, true, s.PutModels)
	r.Handle(http.MethodPost, "/api/providers/:id/test", Group, true, s.Test) // B43
	r.Handle(http.MethodGet, "/api/providers/:id/gateway-quotas", Group, false, s.GatewayQuotas)
	r.Handle(http.MethodPost, "/api/providers/:id/gateway-quotas/refresh", Group, false, s.GatewayQuotas)
	s.registerPluginRoutes(r)
	r.HandleWS("/ws/providers", Group, s.Channel)
}

// Run keeps the /ws/providers upstream to Node (Node's own broadcasts,
// from the routes it still serves) while ctx lives.
func (s *Service) Run(ctx context.Context) {
	if s.enabled {
		s.Channel.RunUpstream(ctx)
	}
}

// Resync tells clients to refetch, for any Node broadcast they may have
// missed while the upstream was down.
func (s *Service) Resync() { s.broadcast("provider_updated", jsonx.NewObject()) }

func (s *Service) db() (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil {
		return nil, errDefer
	}
	return s.DB(), nil
}

// broadcast is broadcastProviderSync.
func (s *Service) broadcast(typ string, data any) {
	if s.Channel == nil {
		return
	}
	if o, ok := jsonx.AsObject(data); ok {
		data = stripAvailableModels(o)
	}
	m := jsonx.NewObject()
	m.Set("type", typ)
	m.Set("data", data)
	m.Set("timestamp", timestamp(time.Now()))
	s.Channel.Broadcast(jsonx.Marshal(m), nil)
	if s.Changed != nil {
		s.Changed()
	}
}

func isPluginProvider(id string) bool { return strings.HasPrefix(id, "plugin:") }

// bridgeCtx bounds a bridge call made after a commit.
func bridgeCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// ---- create ---------------------------------------------------------------

var typeAliases = map[string]string{"gemini": "google", "google-gemini": "google", "gpt": "openai", "claude": "anthropic", "llama": "ollama"}

// createExtraKeys are the fields createProvider applies after the insert,
// in its order.
var createExtraKeys = []string{"enabled", "models", "acpCommand", "acpArgs", "acpEnv", "acpAuthMethodId", "acpMcpServerIds", "apiFormat", "isResponseAPI", "useMaxCompletionTokens", "customHeaders", "imageGenerationMode", "icon"}

// stringOrFalsy returns v as a string when it is one, "" when it is falsy;
// ok=false for a truthy non-string (Node would bind or call it oddly).
func stringOrFalsy(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", !jsonx.Truthy(v)
}

// Create is POST /api/providers.
func (s *Service) Create(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if !jsonx.Truthy(b.Val("name")) || !jsonx.Truthy(b.Val("type")) {
		httpx.Error(w, r, 400, "Missing required fields")
		return nil
	}
	typ, ok := b.Val("type").(string)
	name, nameOK := b.Val("name").(string)
	if !ok || !nameOK {
		return errDefer // type.toLowerCase() throws / a non-string name
	}
	lower := typ
	if isASCII(typ) {
		lower = strings.ToLower(typ)
	}
	if lower == "constructor" || lower == "__proto__" {
		return errDefer // TYPE_ALIASES' prototype keys
	}
	if a, ok := typeAliases[lower]; ok {
		typ = a
	}
	id, ok1 := stringOrFalsy(b.Val("id"))
	apiKey, ok2 := stringOrFalsy(b.Val("apiKey"))
	baseURL, ok3 := stringOrFalsy(b.Val("baseURL"))
	if !ok1 || !ok2 || !ok3 {
		return errDefer
	}
	if typ == "opencode-go" { // G355
		if v := b.Val("baseURL"); v != nil {
			if _, isStr := v.(string); !isStr {
				return errDefer // baseURL?.trim() throws
			}
		}
		baseURL = OpenCodeGoBase(baseURL)
	}
	if MultipleAPIKeys(apiKey) {
		apiKey = strings.Join(SplitAPIKeys(apiKey), ",") // G400: several keys are stored as `a,b` (server.ts)
	}
	if id == "" && (typ == "openai" || typ == "custom") && AtMagpieGateway(baseURL) {
		return errDefer // Magpie's connector fills the Magpie card's record (magpie-provider.ts)
	}
	if id == "" {
		id = generateID()
	}
	var base any
	if baseURL != "" {
		base = baseURL
	}

	// The follow-up updateProvider: validate every value first, so an
	// input Node would fail on is deferred before anything is written.
	type set struct {
		col column
		val any
	}
	var extra []set
	for _, k := range createExtraKeys {
		v, has := b.Get(k)
		if !has {
			continue
		}
		c := columnByKey[k]
		if k == "models" {
			v = normalizeEnabledModelIds(v)
		}
		dv, ok := toDriver(c, v)
		if !ok {
			return errDefer
		}
		extra = append(extra, set{c, dv})
	}
	if v, has := b.Get("keyRoutes"); has { // G402: sealKeyRoutes(keyRoutes, null)
		dv, ok := sealedKeyRoutes(v, nil)
		if !ok {
			return errDefer
		}
		extra = append(extra, set{columnByKey["keyRoutes"], dv})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback()
	now := timestamp(time.Now())
	_, err = tx.ExecContext(ctx, `insert into "providers" ("id", "name", "type", "models", "available_models", "api_key", "base_url", "is_response_api", "use_max_completion_tokens", "image_generation_mode", "enabled", "created_at", "updated_at") values (?, ?, ?, '[]', '[]', ?, ?, 0, 0, 'sync', 1, ?, ?)`,
		id, name, typ, apiKey, base, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: providers.id") {
			httpx.Error(w, r, 500, "Failed to create provider: UNIQUE constraint failed: providers.id")
			return nil
		}
		return errDefer
	}
	if len(extra) > 0 {
		cols := make([]string, 0, len(extra)+1)
		args := make([]any, 0, len(extra)+2)
		for _, e := range extra {
			cols = append(cols, `"`+e.col.name+`" = ?`)
			args = append(args, e.val)
		}
		cols = append(cols, `"updated_at" = ?`)
		args = append(args, timestamp(time.Now()), id)
		if _, err := tx.ExecContext(ctx, `update "providers" set `+strings.Join(cols, ", ")+` where "providers"."id" = ?`, args...); err != nil {
			return errDefer
		}
	}
	row, err := providerByID(ctx, tx, id)
	if err != nil || row == nil {
		return errDefer
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	s.broadcast("provider_created", row)
	s.magpieProviderChanged(row)
	httpx.JSON(w, r, 201, row)
	return nil
}

// ---- update ---------------------------------------------------------------

// Update is PUT /api/providers/:id.
func (s *Service) Update(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	id := router.Param(r, "id")
	if isPluginProvider(id) {
		return errDefer // the icon lives in the plugin settings
	}
	updates, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	if updates.Has("id") {
		return errDefer // Drizzle would rewrite the primary key
	}
	if k, _ := updates.Val("apiKey").(string); MultipleAPIKeys(k) {
		updates.Set("apiKey", strings.Join(SplitAPIKeys(k), ",")) // G400: stored as `a,b`; a header cannot carry a new line
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	// Drizzle's set(): the keys that are columns, in the body's order.
	var cols []string
	var args []any
	baseAt, routesAt := -1, -1
	for _, k := range updates.Keys() {
		c, isCol := columnByKey[k]
		if !isCol || k == "updatedAt" {
			continue
		}
		v := updates.Val(k)
		if k == "keyRoutes" { // G402: sealed below, against the stored routes
			routesAt = len(args)
			cols = append(cols, `"`+c.name+`" = ?`)
			args = append(args, nil)
			continue
		}
		if k == "models" {
			v = normalizeEnabledModelIds(v)
		}
		dv, ok := toDriver(c, v)
		if !ok {
			return errDefer
		}
		if k == "baseURL" {
			baseAt = len(args)
		}
		cols = append(cols, `"`+c.name+`" = ?`)
		args = append(args, dv)
	}
	// updatedAt: now always wins over a body value (it is spread last).
	cols = append(cols, `"updated_at" = ?`)

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback()
	old, err := providerByID(ctx, tx, id)
	if err != nil {
		return errDefer
	}
	newBase, hasBase := updates.Get("baseURL")
	if old != nil && old.Val("type") == "opencode-go" && hasBase { // G355
		v, isStr := newBase.(string)
		if baseAt < 0 {
			return errDefer
		}
		if newBase != nil && !isStr {
			return errDefer // baseURL?.trim() throws
		}
		newBase = OpenCodeGoBase(v)
		args[baseAt] = newBase
	}
	baseChanging := old != nil && hasBase && !strictEqual(old.Val("baseURL"), newBase)
	if old == nil {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	if routesAt >= 0 { // sealKeyRoutes(updates.keyRoutes, oldProvider.keyRoutes)
		var raw any
		if err := tx.QueryRowContext(ctx, `select "key_routes" from "providers" where "providers"."id" = ?`, id).Scan(&raw); err != nil {
			return errDefer
		}
		stored, ok := keyRoutesColumn(raw)
		if !ok {
			return errDefer
		}
		dv, ok := sealedKeyRoutes(updates.Val("keyRoutes"), stored)
		if !ok {
			return errDefer
		}
		args[routesAt] = dv
	}
	args = append(args, timestamp(time.Now()), id)
	if _, err := tx.ExecContext(ctx, `update "providers" set `+strings.Join(cols, ", ")+` where "providers"."id" = ?`, args...); err != nil {
		return errDefer
	}
	row, err := providerByID(ctx, tx, id)
	if err != nil || row == nil {
		return errDefer
	}
	if baseChanging {
		if _, err := tx.ExecContext(ctx, `update "providers" set "available_models" = '[]' where "providers"."id" = ?`, id); err != nil {
			return errDefer
		}
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	// The answer is the row before availableModels was cleared, as Node's.
	s.broadcast("provider_updated", row)
	s.magpieProviderChanged(row)
	httpx.JSON(w, r, 200, row)
	return nil
}

// strictEqual is === for the JSON values a row and a body hold.
func strictEqual(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case string:
		y, ok := b.(string)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false // objects: identity, never equal across a parse
}

// ---- delete ---------------------------------------------------------------

// Delete is DELETE /api/providers/:id.
func (s *Service) Delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := db.ExecContext(r.Context(), `delete from "providers" where "providers"."id" = ?`, id)
	if err != nil {
		return errDefer
	}
	n, err := res.RowsAffected()
	if err != nil {
		return errDefer
	}
	if n == 0 {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	data := jsonx.NewObject()
	data.Set("id", id)
	s.broadcast("provider_deleted", data)
	httpx.NoContent(w)
	return nil
}

// ---- PUT models -------------------------------------------------------------

// editedModelKeys is the "providerId:modelId" of every availableModels
// entry that carries capabilityOverrides (the key, whatever its value):
// Node's updateProviderModels forgets those models' image refusals.
func editedModelKeys(providerID string, avail any) []string {
	l, _ := avail.([]any)
	var keys []string
	for _, m := range l {
		o, _ := m.(*jsonx.Object)
		if o == nil || !o.Has("capabilityOverrides") {
			continue
		}
		if mid, ok := o.Val("id").(string); ok {
			keys = append(keys, providerID+":"+mid)
		}
	}
	return keys
}

// PutModels is PUT /api/providers/:id/models.
func (s *Service) PutModels(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	id := router.Param(r, "id")
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	if isPluginProvider(id) {
		return errDefer // plugin settings storage
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	// Node drops its usage-stats cache first, whatever happens next, and
	// the image refusals of the models whose options were edited.
	forget := editedModelKeys(id, b.Val("availableModels"))
	for _, k := range forget {
		visionmem.Default.Forget(k) // G282: Go's turns' refusals too
	}
	dropUsage := func() {
		if s.Bridge == nil {
			return
		}
		ctx, cancel := bridgeCtx()
		defer cancel()
		if err := s.Bridge.ProviderModelsWritten(ctx, forget); err != nil {
			log.Printf("[providers] bridge providers-written: %v", err)
		}
	}
	models, isArr := b.Val("models").([]any)
	if !isArr {
		dropUsage()
		httpx.Error(w, r, 400, "Models array is required")
		return nil
	}
	avail, hasAvail := b.Val("availableModels").([]any)

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback()
	row, err := providerByID(ctx, tx, id)
	if err != nil {
		return errDefer
	}
	if row == nil {
		tx.Rollback()
		dropUsage()
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	ids := normalizeEnabledModelIds(models)

	var converted []any
	if hasAvail {
		existing, err := existingModelMap(row.Val("availableModels"))
		if err != nil {
			return err
		}
		converted = []any{}
		for _, e := range avail {
			m, ok := jsonx.AsObject(e)
			if !ok {
				continue
			}
			mid, _ := m.Val("id").(string)
			if mid == "" {
				continue
			}
			ex := existing[mid]
			o := jsonx.NewObject()
			o.Set("id", mid)
			copyIfPresent(o, m, "name")
			copyIfPresent(o, m, "isManual")
			if v := m.Val("apiFormat"); v != nil {
				o.Set("apiFormat", v)
			} else {
				copyIfPresent(o, ex, "apiFormat")
			}
			copyIfPresent(o, m, "providerOptions")
			for _, k := range []string{"customHeaders", "extraBody", "imageGenerationMode"} {
				if m.Has(k) {
					o.Set(k, m.Val(k))
				} else {
					copyIfPresent(o, ex, k)
				}
			}
			if m.Has("capabilityOverrides") {
				if v := m.Val("capabilityOverrides"); v != nil {
					o.Set("capabilityOverrides", v)
				}
			} else {
				copyIfPresent(o, ex, "capabilityOverrides")
			}
			copyIfPresent(o, ex, "capabilities")
			converted = append(converted, o)
		}
	}

	if _, err := tx.ExecContext(ctx, `update "providers" set "models" = ? where "providers"."id" = ?`, jsonx.MarshalString(ids), id); err != nil {
		return errDefer
	}
	row.Set("models", ids)
	if hasAvail {
		if _, err := tx.ExecContext(ctx, `update "providers" set "available_models" = ? where "providers"."id" = ?`, jsonx.MarshalString(converted), id); err != nil {
			return errDefer
		}
		row.Set("availableModels", converted)
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	dropUsage()
	s.broadcast("provider_updated", row)
	s.magpieProviderChanged(row)
	httpx.JSON(w, r, 200, row)
	return nil
}

// existingModelMap is `new Map(availableModels.map(m => [m.id, m]))` for
// the string ids (the only ones a lookup can hit). errDefer when Node
// would throw: a null entry, or a truthy list that is not an array.
func existingModelMap(v any) (map[string]*jsonx.Object, error) {
	out := map[string]*jsonx.Object{}
	if !jsonx.Truthy(v) {
		return out, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, httpx.DeferBecause("stored model list")
	}
	for _, e := range arr {
		if e == nil {
			return nil, httpx.DeferBecause("stored model list")
		}
		if o, ok := jsonx.AsObject(e); ok {
			if id, ok := o.Val("id").(string); ok {
				out[id] = o
			}
		}
	}
	return out, nil
}

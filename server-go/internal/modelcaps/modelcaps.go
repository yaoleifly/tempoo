// Package modelcaps is electron/model-capabilities.ts and
// electron/aihubmix-model-catalog.ts: a model's capabilities from the
// models.dev catalog (memory, backed by the model_capabilities_cache table
// Node's module shares), the AIHubMix catalog, the ACP catalog lookup, the
// hardcoded tables and the user's per-model overrides.
package modelcaps

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

type object = jsonx.Object

func newObject() *object { return jsonx.NewObject() }

func trimJS(s string) string { return jsonx.TrimJS(s) }

func jsLower(s string) string { return strings.ToLower(s) }

// undefinedT is a key Node's objects carry with the value undefined
// (`{ contextWindow: apiModel.limit?.context }`): JSON drops it, but the key
// keeps its place, so a later spread that sets it does not move it to the
// end. Values parsed from JSON never hold it; strip removes it from what
// leaves the package.
type undefinedT struct{}

var undef any = undefinedT{}

// get is a property read: ok=false for a missing or undefined key.
func get(o *object, k string) (any, bool) {
	v, ok := o.Get(k)
	if !ok || v == undef {
		return nil, false
	}
	return v, true
}

// setMaybe is `o[k] = v`, v undefined when !ok.
func setMaybe(o *object, k string, v any, ok bool) {
	if !ok {
		v = undef
	}
	o.Set(k, v)
}

func truthy(v any) bool { return v != undef && jsonx.Truthy(v) }

// strip is a deep copy without the undefined keys (JSON.stringify's view).
func strip(v any) any {
	switch x := v.(type) {
	case undefinedT:
		return nil
	case *object:
		o := newObject()
		for _, k := range x.Keys() {
			if e := x.Val(k); e != undef {
				o.Set(k, strip(e))
			}
		}
		return o
	case []any:
		c := make([]any, len(x))
		for i, e := range x {
			if e == undef {
				c[i] = nil
			} else {
				c[i] = strip(e)
			}
		}
		return c
	}
	return v
}

const (
	cacheTTL          = 10 * time.Minute
	modelsDevURL      = "https://models.dev/api.json"
	refreshTimeout    = 30 * time.Second
	noCacheWait       = 10 * time.Second
	fetchRetryBackoff = 5 * time.Minute
	persistSlice      = 300

	aihubmixCatalogURL = "https://api.inferera.com/api/v1/models"
	aihubmixTTL        = 10 * time.Minute
	aihubmixBackoff    = 5 * time.Minute
	aihubmixTimeout    = 3 * time.Second
)

// ErrUnported marks a value Node would spread or index in a way this port
// does not reproduce (a string or array where capabilities belong); the
// caller defers to Node.
var ErrUnported = errors.New("modelcaps: defer to Node")

// FetchJSON is fetchJsonWithDeadline's fetch through networkFetch: a GET
// of url with headers, ctx bounding all of it (headers, body, retries). A
// non-2xx answer, a rejected fetch and a body that is not JSON are errors.
type FetchJSON func(ctx context.Context, url string, headers [][2]string) (any, error)

// FetchBody is a GET of url as FetchJSON does it, its body unparsed. tag is
// the ETag of the answer at hand ("" without one); same reports that the
// server says it still holds. next is the new answer's ETag.
type FetchBody func(ctx context.Context, url, tag string) (body []byte, next string, same bool, err error)

// maxKnown caps extractKnownModelID's remembered answers.
const maxKnown = 4096

// Catalog holds what the Node module keeps in module state.
type Catalog struct {
	DB    func() *sql.DB // nil until the database is open
	Fetch FetchJSON
	// FetchBody is Fetch for the models.dev catalog, when set: unparsed, and
	// only if it changed.
	FetchBody FetchBody
	Now       func() time.Time // tests

	mu        sync.Mutex
	all       *pack             // nil: no cache
	parsed    map[string]any    // the entries asked for so far
	extra     []string          // keys read from the database since that all does not have
	known     map[string]string // extractKnownModelID's answers by lowercase id (at most maxKnown)
	fetchedAt time.Time
	tag       string   // the ETag of the answer all was built from; "": from the database, or none sent
	sum       [32]byte // that answer's body
	dbLoaded  bool
	lastFail  time.Time
	inflight  chan struct{}

	ahm         map[string]*object   // AIHubMix capabilities by lowered model_id; nil: no cache
	ahmNames    map[string][2]string // G356: the same entries' name and description
	ahmResp     map[string]bool      // G370: the entries whose endpoints list responses
	ahmAt       time.Time
	ahmFail     time.Time
	ahmInflight chan struct{}
}

func (c *Catalog) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Catalog) db() *sql.DB {
	if c.DB == nil {
		return nil
	}
	return c.DB()
}

// ---- models.dev ----

func (c *Catalog) hasCache() bool { return c.all != nil }

// setAll replaces the cache; c.mu is held.
func (c *Catalog) setAll(p *pack, at time.Time) {
	c.all, c.parsed, c.extra, c.known, c.fetchedAt = p, nil, nil, nil, at
}

func (c *Catalog) setParsed(k string, v any) {
	if c.parsed == nil {
		c.parsed = map[string]any{}
	}
	c.parsed[k] = v
}

// loadDB is loadCapabilitiesFromDatabase; c.mu is held. A database that is
// not open yet is tried again on the next call (Node, whose database opens
// first, marks it loaded).
func (c *Catalog) loadDB() {
	if c.dbLoaded {
		return
	}
	db := c.db()
	if db == nil {
		return
	}
	c.dbLoaded = true
	rows, err := db.Query(`SELECT id, capabilities, fetched_at FROM model_capabilities_cache`)
	if err != nil {
		log.Printf("[ModelCapabilities] Failed to load capabilities from database: %v", err)
		return
	}
	defer rows.Close()
	var (
		all        = newPacker()
		newest     time.Time
		lastAt     string
		lastAtTime time.Time
		lastAtOK   bool
		n          int
	)
	for rows.Next() {
		var id, raw, at string
		if err := rows.Scan(&id, &raw, &at); err != nil {
			log.Printf("[ModelCapabilities] Failed to load capabilities from database: %v", err)
			return
		}
		all.add(id, raw)
		if at != lastAt {
			lastAt = at
			lastAtTime, lastAtOK = parseISO(at)
		}
		if lastAtOK && lastAtTime.After(newest) {
			newest = lastAtTime
		}
		n++
	}
	if rows.Err() != nil {
		log.Printf("[ModelCapabilities] Failed to load capabilities from database: %v", rows.Err())
		return
	}
	if n > 0 {
		if now := c.now(); newest.After(now) {
			newest = now
		}
		c.setAll(all.done(), newest)
		log.Printf("[ModelCapabilities] Loaded %d model capabilities from database cache", n)
	}
}

func parseISO(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

var firstParty = map[string]bool{
	"openai": true, "anthropic": true, "google": true, "deepseek": true, "xai": true, "mistral": true,
	"moonshotai": true, "zai": true, "alibaba": true, "minimax": true, "meta": true, "cohere": true, "perplexity": true,
}

// mergeUnprefixed is mergeUnprefixedCapabilities; took reports that the
// result is incoming itself.
func mergeUnprefixed(existing *object, existingProvider string, hasExisting bool, incoming *object, incomingProvider string) (out *object, took bool) {
	if existing == nil {
		return incoming, true
	}
	if hasExisting && firstParty[existingProvider] {
		return existing, false
	}
	if firstParty[incomingProvider] {
		return incoming, true
	}
	m := existing.Clone()
	or := func(k string) {
		if a := existing.Val(k); truthy(a) {
			m.Set(k, a)
		} else {
			b, ok := get(incoming, k)
			setMaybe(m, k, b, ok)
		}
	}
	max := func(k string) {
		a, aok := get(existing, k)
		b, bok := get(incoming, k)
		switch {
		case !aok && !bok:
			m.Set(k, undef)
		case !aok:
			m.Set(k, b)
		case !bok:
			m.Set(k, a)
		default:
			x, y := jsonx.ToNumber(a), jsonx.ToNumber(b)
			switch {
			case x != x || y != y:
				m.Set(k, nil) // NaN
			case y > x:
				m.Set(k, y)
			default:
				m.Set(k, x)
			}
		}
	}
	for _, k := range []string{"vision", "imageOutput", "functionCalling", "jsonMode", "streaming", "reasoning"} {
		or(k)
	}
	max("contextWindow")
	max("maxOutputTokens")
	if p, ok := get(existing, "pricing"); ok && p != nil {
		m.Set("pricing", p)
	} else {
		p, ok := get(incoming, "pricing")
		setMaybe(m, "pricing", p, ok)
	}
	return m, false
}

// includes is `(v ?? []).includes(s)` for an array or a string.
func includes(v any, s string) (bool, error) {
	switch x := v.(type) {
	case nil:
		return false, nil
	case []any:
		for _, e := range x {
			if e == s {
				return true, nil
			}
		}
		return false, nil
	case string:
		return strings.Contains(x, s), nil
	}
	return false, ErrUnported
}

// prop is `v?.[k]` for a JSON value (undefined for a primitive).
func prop(v any, k string) (any, bool) {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Get(k)
	}
	return nil, false
}

// transform is transformApiModelToCapabilities.
func transform(m any) (*object, error) {
	mods, _ := prop(m, "modalities")
	in, _ := prop(mods, "input")
	outm, _ := prop(mods, "output")
	img, err := includes(in, "image")
	if err != nil {
		return nil, err
	}
	vid, err := includes(in, "video")
	if err != nil {
		return nil, err
	}
	imgOut, err := includes(outm, "image")
	if err != nil {
		return nil, err
	}
	is := func(k string) bool { v, _ := prop(m, k); return v == true }
	o := newObject()
	o.Set("vision", img || vid || is("attachment"))
	o.Set("imageOutput", imgOut)
	o.Set("functionCalling", is("tool_call"))
	o.Set("jsonMode", is("structured_output"))
	o.Set("streaming", true)
	o.Set("reasoning", is("reasoning"))
	limit, _ := prop(m, "limit")
	v, ok := prop(limit, "context")
	setMaybe(o, "contextWindow", v, ok)
	v, ok = prop(limit, "output")
	setMaybe(o, "maxOutputTokens", v, ok)
	o.Set("pricing", undef)
	if cost, _ := prop(m, "cost"); truthy(cost) {
		p := newObject()
		for _, f := range [][2]string{{"input", "input"}, {"output", "output"}, {"cache_read", "cacheRead"}, {"cache_write", "cacheWrite"}} {
			if v, ok := prop(cost, f[0]); ok {
				p.Set(f[1], v)
			}
		}
		if p.Len() > 0 {
			o.Set("pricing", p)
		}
	}
	return o, nil
}

// values is Object.values for what the feed may hold.
func values(v any) ([]any, error) {
	switch x := v.(type) {
	case *object:
		keys := x.Keys()
		out := make([]any, len(keys))
		for i, k := range keys {
			out[i] = x.Val(k)
		}
		return out, nil
	case []any:
		return x, nil
	case string:
		out := make([]any, 0, len(x))
		for _, r := range x {
			out = append(out, string(r))
		}
		return out, nil
	case nil:
		return nil, ErrUnported // Object.values(null) throws
	}
	return nil, nil
}

type dbEntry struct {
	id   string
	caps string // JSON
}

// build is the parse half of fetchCapabilitiesFromApi.
func build(feed any) (*object, []dbEntry, error) {
	providers, err := values(feed)
	if err != nil {
		return nil, nil, err
	}
	caps := newObject()
	var entries []dbEntry
	source := map[string]string{}
	for _, p := range providers {
		if p == nil {
			return nil, nil, ErrUnported // provider.models throws
		}
		models, _ := prop(p, "models")
		if !truthy(models) {
			continue
		}
		list, err := values(models)
		if err != nil {
			return nil, nil, err
		}
		pid := jsString(prop(p, "id"))
		for _, m := range list {
			if m == nil {
				return nil, nil, ErrUnported
			}
			c, err := transform(m)
			if err != nil {
				return nil, nil, err
			}
			mid := jsString(prop(m, "id"))
			caps.Set(pid+":"+mid, c)
			entries = append(entries, dbEntry{pid + ":" + mid, jsonx.MarshalString(strip(c))})
			ex, _ := jsonx.AsObject(caps.Val(mid))
			src, has := source[mid]
			merged, took := mergeUnprefixed(ex, src, has, c, pid)
			caps.Set(mid, merged)
			if took {
				source[mid] = pid
			}
		}
	}
	for _, k := range caps.Keys() {
		if !strings.Contains(k, ":") {
			o, _ := jsonx.AsObject(caps.Val(k))
			entries = append(entries, dbEntry{k, jsonx.MarshalString(strip(o))})
		}
	}
	return caps, entries, nil
}

// jsString is `${v}` for a property read (ok=false: undefined).
func jsString(v any, ok bool) string {
	if !ok {
		return "undefined"
	}
	if _, isObj := v.(*object); isObj {
		return "[object Object]"
	}
	return jsonx.ToString(v)
}

// refresh is fetchCapabilitiesFromApi: it never fails; a failure starts the
// retry backoff and keeps the cache.
func (c *Catalog) refresh() {
	err := func() error {
		if c.Fetch == nil && c.FetchBody == nil {
			return errors.New("no fetch")
		}
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		// Under the contract suite (ALMA_TEST_AUTH_BASE) the catalog is its
		// fixture (ALMA_TEST_MODELS_DEV), or empty, as in Node: no test
		// reaches models.dev.
		var feed any = newObject()
		var err error
		var next string
		var sum [32]byte
		if !authbase.Testing() && c.FetchBody != nil {
			c.mu.Lock()
			tag, was := c.tag, c.sum
			c.mu.Unlock()
			var body []byte
			var same bool
			if body, next, same, err = c.FetchBody(ctx, modelsDevURL, tag); err == nil {
				if !same {
					sum = sha256.Sum256(body)
				}
				if same || sum == was {
					c.unchanged(next)
					return nil
				}
				feed, err = jsonx.Parse(body)
			}
		} else if !authbase.Testing() {
			feed, err = c.Fetch(ctx, modelsDevURL, nil)
		} else if f := os.Getenv("ALMA_TEST_MODELS_DEV"); f != "" {
			var b []byte
			if b, err = os.ReadFile(f); err == nil {
				feed, err = jsonx.Parse(b)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("models.dev: no complete response within %ds", int(refreshTimeout/time.Second))
			}
			return err
		}
		data, entries, err := build(feed)
		if err != nil {
			return err
		}
		feed = nil
		b := newPacker()
		for _, k := range data.Keys() {
			o, _ := jsonx.AsObject(data.Val(k))
			b.add(k, packJSON(o))
		}
		all, n := b.done(), data.Len()
		data = nil
		now := c.now()
		c.mu.Lock()
		c.setAll(all, now)
		c.tag, c.sum = next, sum
		c.mu.Unlock()
		if err := c.persist(entries, now); err != nil {
			log.Printf("[ModelCapabilities] Failed to persist capabilities to database: %v", err)
		}
		c.mu.Lock()
		c.lastFail = time.Time{}
		c.mu.Unlock()
		log.Printf("[ModelCapabilities] Cached %d model capabilities from API", n)
		return nil
	}()
	if err != nil {
		c.mu.Lock()
		first := c.lastFail.IsZero()
		c.lastFail = c.now()
		c.mu.Unlock()
		if first {
			log.Printf("[ModelCapabilities] Failed to fetch capabilities from API: %v; falling back to heuristics, no retry for %ds", err, int(fetchRetryBackoff/time.Second))
		} else {
			log.Printf("[ModelCapabilities] models.dev still unreachable; still using heuristics.")
		}
	}
}

// unchanged is refresh with the catalog models.dev still holds: only its
// time moves on, in one row, as loadDB takes the newest of them all.
func (c *Catalog) unchanged(tag string) {
	now := c.now()
	c.mu.Lock()
	c.tag, c.fetchedAt, c.lastFail = tag, now, time.Time{}
	id := ""
	if c.all.len() > 0 {
		id = c.all.key(0)
	}
	c.mu.Unlock()
	if db := c.db(); db != nil {
		if _, err := db.Exec(`UPDATE model_capabilities_cache SET fetched_at = ? WHERE id = ?`, isoString(now), id); err != nil {
			log.Printf("[ModelCapabilities] Failed to persist capabilities to database: %v", err)
		}
	}
}

// rowKeep is how long a row that still holds what the feed says is left
// alone. The rotator drops rows not written for 30 days.
const rowKeep = 7 * 24 * time.Hour

// changed is the entries the database does not hold yet, and at least one,
// for its time. A new feed differs from the last one in a few models: all
// 15,000 rows written again were most of a refresh's cost.
func changed(db *sql.DB, entries []dbEntry, now time.Time) ([]dbEntry, error) {
	rows, err := db.Query(`SELECT id, capabilities FROM model_capabilities_cache WHERE updated_at > ?`, isoString(now.Add(-rowKeep)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	last := make(map[string]int, len(entries)) // the entry that decides an id's row
	for i, e := range entries {
		last[e.id] = i
	}
	held := make([]bool, len(entries))
	var id, raw sql.RawBytes
	for rows.Next() {
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if i, ok := last[string(id)]; ok && entries[i].caps == string(raw) {
			held[i] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []dbEntry
	for i, e := range entries {
		if j := last[e.id]; i == j && !held[i] {
			out = append(out, e)
		}
	}
	if len(out) == 0 && len(entries) > 0 {
		out = append(out, entries[last[entries[0].id]])
	}
	return out, nil
}

// persist is bulkSetModelCapabilitiesCache over slices of persistSlice
// rows, each its own transaction.
func (c *Catalog) persist(entries []dbEntry, fetched time.Time) error {
	db := c.db()
	if db == nil {
		return errors.New("Database not initialized")
	}
	entries, err := changed(db, entries, time.Now())
	if err != nil {
		return err
	}
	at := isoString(fetched)
	for i := 0; i < len(entries); i += persistSlice {
		end := min(i+persistSlice, len(entries))
		now := isoString(time.Now())
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, e := range entries[i:end] {
			if _, err := tx.Exec(`INSERT INTO model_capabilities_cache (id, capabilities, fetched_at, created_at, updated_at)
            VALUES (?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                capabilities = excluded.capabilities,
                fetched_at = excluded.fetched_at,
                updated_at = excluded.updated_at`, e.id, e.caps, at, now, now); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// isoString is Date.prototype.toISOString.
func isoString(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// startRefresh starts a refresh unless one runs; c.mu is held.
func (c *Catalog) startRefresh() chan struct{} {
	if c.inflight == nil {
		ch := make(chan struct{})
		c.inflight = ch
		go func() {
			c.refresh()
			c.mu.Lock()
			if c.inflight == ch {
				c.inflight = nil
			}
			c.mu.Unlock()
			close(ch)
		}()
	}
	return c.inflight
}

// Ensure is ensureCacheLoaded: with a cache, a stale one is served and
// refreshed in the background; with none, the first refresh is waited for,
// up to noCacheWait (or ctx).
func (c *Catalog) Ensure(ctx context.Context) {
	c.mu.Lock()
	c.loadDB()
	now := c.now()
	if c.hasCache() && now.Sub(c.fetchedAt) < cacheTTL {
		c.mu.Unlock()
		return
	}
	inBackoff := !c.lastFail.IsZero() && now.Sub(c.lastFail) < fetchRetryBackoff
	if c.hasCache() {
		if !inBackoff {
			c.startRefresh()
		}
		c.mu.Unlock()
		return
	}
	if c.inflight == nil && inBackoff {
		c.mu.Unlock()
		return
	}
	ch := c.startRefresh()
	c.mu.Unlock()
	t := time.NewTimer(noCacheWait)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	case <-ctx.Done():
	}
}

// Ready is isCapabilitiesCacheReady.
func (c *Catalog) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dbLoaded && c.hasCache()
}

// Prewarm is the startup's initializeCapabilitiesCache, and the AIHubMix
// catalog when an enabled provider is of that type.
func (c *Catalog) Prewarm(ctx context.Context) {
	c.Ensure(ctx)
	db := c.db()
	if db == nil {
		return
	}
	var n int
	if db.QueryRowContext(ctx, `SELECT COUNT(*) FROM providers WHERE enabled = 1 AND type = 'aihubmix'`).Scan(&n) == nil && n > 0 {
		c.aihubmixCatalog(ctx)
	}
}

// memo is `capabilitiesCache.data[k]` when truthy; c.mu is held.
func (c *Catalog) memo(k string) (any, bool) {
	if v, ok := c.parsed[k]; ok {
		return v, truthy(v)
	}
	if c.all == nil {
		return nil, false
	}
	i := c.all.find(k)
	if i < 0 {
		return nil, false
	}
	v, ok := unpackJSON(c.all.json(i))
	if !ok {
		return nil, false
	}
	c.setParsed(k, v)
	return v, truthy(v)
}

// cached is getCachedCapabilities: memory, then the database row.
func (c *Catalog) cached(ctx context.Context, id, pt string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if pt != "" {
		if v, ok := c.memo(pt + ":" + id); ok {
			return v, true
		}
	}
	if v, ok := c.memo(id); ok {
		return v, true
	}
	db := c.db()
	if db == nil {
		return nil, false
	}
	row := func(k string) (any, bool) {
		var raw string
		if db.QueryRowContext(ctx, `SELECT capabilities FROM model_capabilities_cache WHERE id = ?`, k).Scan(&raw) != nil {
			return nil, false
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, false
		}
		if c.hasCache() {
			if _, had := c.parsed[k]; !had && c.all.find(k) < 0 {
				c.extra = append(c.extra, k)
				c.known = nil
			}
			c.setParsed(k, v)
		}
		return v, true
	}
	if pt != "" {
		if v, ok := row(pt + ":" + id); ok {
			return v, true
		}
	}
	return row(id)
}

// extractKnownModelID is extractKnownModelId: the longest known id inside
// id, the first of equal length in key order; c.mu is held.
func (c *Catalog) extractKnownModelID(id string) string {
	if !c.hasCache() {
		return ""
	}
	l := jsLower(id)
	if l == "" {
		return ""
	}
	if hit, ok := c.known[l]; ok {
		return hit
	}
	best, n := c.all.longestIn(l)
	for _, k := range c.extra {
		if kl := jsLower(k); len(kl) > n && strings.Contains(l, kl) {
			best, n = k, len(kl)
		}
	}
	if c.known == nil {
		c.known = make(map[string]string, 64)
	} else if len(c.known) >= maxKnown {
		clear(c.known)
	}
	c.known[l] = best
	return best
}

// ---- capability values ----

// spreadInto is `{...dst, ...v}` into dst for a capabilities value.
func spreadInto(dst *object, v any) error {
	switch x := v.(type) {
	case nil, bool, float64, undefinedT:
		return nil
	case *object:
		for _, k := range x.Keys() {
			dst.Set(k, x.Val(k))
		}
		return nil
	case string:
		if x == "" {
			return nil
		}
	}
	return ErrUnported
}

func spread(vs ...any) (*object, error) {
	o := newObject()
	for _, v := range vs {
		if err := spreadInto(o, v); err != nil {
			return nil, err
		}
	}
	return o, nil
}

// asCaps is a capabilities value a caller reads properties of; Node
// throws on null and spreads strings and arrays oddly.
func asCaps(v any) (*object, error) {
	if o, ok := jsonx.AsObject(v); ok {
		return o, nil
	}
	return nil, ErrUnported
}

func defaultCaps() *object { return kvs("streaming", true) }

// applyOverrides is applyCapabilityOverrides: the first matching entry.
func applyOverrides(id string, caps any) (any, error) {
	l := asciiLower(id)
	for _, o := range capabilityOverrides {
		if o.match(l) {
			out, err := spread(caps)
			if err != nil {
				return nil, err
			}
			o.set(out)
			return out, nil
		}
	}
	return caps, nil
}

// withInferredVision fills vision from the model name when caps has none.
func withInferredVision(id string, caps any) (any, error) {
	o, err := asCaps(caps)
	if err != nil {
		return nil, err
	}
	if _, ok := get(o, "vision"); ok {
		return caps, nil
	}
	if !visionName.MatchString(asciiLower(id)) {
		return caps, nil
	}
	out := o.Clone()
	out.Set("vision", true)
	return out, nil
}

// withInferredFunctionCalling mirrors withInferredFunctionCalling in
// model-capabilities.ts: fills functionCalling from the model name when no
// authoritative source supplied it (and never on an image-output model).
func withInferredFunctionCalling(id string, caps any) (any, error) {
	o, err := asCaps(caps)
	if err != nil {
		return nil, err
	}
	if _, ok := get(o, "functionCalling"); ok {
		return caps, nil
	}
	if v, ok := get(o, "imageOutput"); ok && v == true {
		return caps, nil
	}
	l := asciiLower(id)
	if nonFunctionCallingName.MatchString(l) || !functionCallingName.MatchString(l) {
		return caps, nil
	}
	out := o.Clone()
	out.Set("functionCalling", true)
	return out, nil
}

func isType(pt, want string) bool { return jsLower(trimJS(pt)) == want }

// acpCatalog is acpCatalogCapabilities; c.mu is held.
func (c *Catalog) acpCatalog(id, description, name string) *object {
	facts := newObject()
	if !c.hasCache() {
		return facts
	}
	v, ok := c.memo(AcpCatalogModelID(id, description, name))
	if !ok {
		return facts
	}
	cat, ok := jsonx.AsObject(v)
	if !ok {
		return facts
	}
	if v, ok := get(cat, "vision"); ok {
		facts.Set("vision", v)
	}
	if v, ok := get(cat, "reasoning"); ok {
		facts.Set("reasoning", v)
	}
	if v := cat.Val("contextWindow"); truthy(v) {
		facts.Set("contextWindow", v)
	}
	if v := cat.Val("maxOutputTokens"); truthy(v) {
		facts.Set("maxOutputTokens", v)
	}
	return facts
}

func (c *Catalog) withAcp(id string, caps any) (any, error) {
	c.mu.Lock()
	facts := c.acpCatalog(id, "", "")
	c.mu.Unlock()
	return spread(facts, caps)
}

// providerCatalog is applyProviderCatalogCapabilities (cached=false) or
// applyCachedProviderCatalogCapabilities (cached=true).
func (c *Catalog) providerCatalog(ctx context.Context, cached bool, pt, id string, caps any) (any, error) {
	if isType(pt, "acp") {
		if !cached {
			c.Ensure(ctx)
		}
		return c.withAcp(id, caps)
	}
	if !isType(pt, "aihubmix") {
		return caps, nil
	}
	var meta *object
	if cached {
		meta = c.aihubmixCached(id)
	} else {
		meta = c.aihubmixMetadata(ctx, id)
	}
	if meta == nil {
		return caps, nil
	}
	return spread(caps, meta)
}

// lookup is getModelCapabilities (sync=false) or getModelCapabilitiesSync.
func (c *Catalog) lookup(ctx context.Context, sync bool, id, pt string) (any, error) {
	if id == "" {
		return defaultCaps(), nil
	}
	finish := func(caps any) (any, error) {
		v, err := applyOverrides(id, caps)
		if err != nil {
			return nil, err
		}
		return c.providerCatalog(ctx, sync, pt, id, v)
	}
	l := asciiLower(id)
	for _, h := range hardcodedCapabilities {
		if h.re.MatchString(l) {
			return finish(h.caps())
		}
	}
	if sync {
		c.mu.Lock()
		var v any
		ok := false
		if pt != "" {
			v, ok = c.memo(pt + ":" + id)
		}
		if !ok {
			v, ok = c.memo(id)
		}
		c.mu.Unlock()
		if ok {
			return finish(v)
		}
	} else {
		c.Ensure(ctx)
		if v, ok := c.cached(ctx, id, pt); ok {
			return finish(v)
		}
		c.mu.Lock()
		k := c.extractKnownModelID(id)
		var v any
		ok := false
		if k != "" && jsLower(k) != jsLower(id) {
			v, ok = c.memo(k)
		}
		c.mu.Unlock()
		if ok {
			return finish(v)
		}
	}
	v, err := applyOverrides(id, defaultCaps())
	if err != nil {
		return nil, err
	}
	if v, err = withInferredVision(id, v); err != nil {
		return nil, err
	}
	if v, err = withInferredFunctionCalling(id, v); err != nil {
		return nil, err
	}
	return c.providerCatalog(ctx, sync, pt, id, v)
}

// forAPI is getModelCapabilitiesForApi(Sync).
func (c *Catalog) forAPI(ctx context.Context, sync bool, id, pt string) (any, error) {
	v, err := c.lookup(ctx, sync, id, pt)
	if err != nil {
		return nil, err
	}
	o, err := asCaps(v)
	if err != nil {
		return nil, err
	}
	if truthy(o.Val("functionCalling")) {
		return v, nil
	}
	out := o.Clone()
	out.Set("functionCallingViaXml", true)
	return out, nil
}

// withOverrides is getModelCapabilitiesWithOverrides(Sync).
func (c *Catalog) withOverrides(ctx context.Context, sync bool, id, pt string, opts *object) (any, error) {
	var user, injected any
	forAPI := true
	gatewayTakesTools := false
	if opts != nil {
		user = opts.Val("userCapabilities")
		if v, ok := opts.Get("forApiResponse"); ok {
			forAPI = truthy(v)
		}
		injected = opts.Val("autoCapabilities")
		gatewayTakesTools = truthy(opts.Val("gatewayTakesTools"))
	}
	auto := injected
	if auto == nil {
		var err error
		if forAPI {
			auto, err = c.forAPI(ctx, sync, id, pt)
		} else {
			auto, err = c.lookup(ctx, sync, id, pt)
		}
		if err != nil {
			return nil, err
		}
	} else if saved, ok := jsonx.AsObject(auto); ok {
		// Saved caps with no vision or functionCalling (a /models fetch while
		// models.dev was unreachable) say nothing authoritative: backfill from
		// models.dev / the model name, clearing the stale functionCallingViaXml
		// stub when native functionCalling: true is resolved.
		_, hasVision := get(saved, "vision")
		_, hasFC := get(saved, "functionCalling")
		if !hasVision || !hasFC {
			looked, err := c.lookup(ctx, sync, id, pt)
			if err != nil {
				return nil, err
			}
			if lo, ok := jsonx.AsObject(looked); ok {
				var out *object
				if !hasVision {
					if v, has := get(lo, "vision"); has {
						out = saved.Clone()
						out.Set("vision", v)
					}
				}
				if !hasFC {
					if fc, has := get(lo, "functionCalling"); has {
						if out == nil {
							out = saved.Clone()
						}
						out.Set("functionCalling", fc)
						if fc == true {
							out.Delete("functionCallingViaXml")
						}
					}
				}
				if out != nil {
					auto = out
				}
			}
		}
	}
	auto, err := c.providerCatalog(ctx, sync, pt, id, auto)
	if err != nil {
		return nil, err
	}
	if sync {
		l := asciiLower(id)
		for _, o := range capabilityOverrides {
			if o.match(l) {
				out, err := spread(auto)
				if err != nil {
					return nil, err
				}
				o.set(out)
				auto = out
			}
		}
	}
	userNoChat := false // the user says it draws, or embeds
	if uo, ok := jsonx.AsObject(user); ok && (uo.Val("imageOutput") == true || uo.Val("embedding") == true) {
		userNoChat = true
	}
	if gatewayTakesTools && !userNoChat {
		if auto, err = withGatewayToolCalling(auto); err != nil {
			return nil, err
		}
	}
	if !truthy(user) {
		return auto, nil
	}
	u, ok := jsonx.AsObject(user)
	if !ok {
		if _, isStr := user.(string); isStr {
			return nil, ErrUnported
		}
		if a, isArr := user.([]any); isArr && len(a) > 0 {
			return nil, ErrUnported
		}
		return auto, nil // Object.keys(true / 5 / []) is empty
	}
	if u.Len() == 0 {
		return auto, nil
	}
	a, err := asCaps(auto)
	if err != nil {
		return nil, err
	}
	merged, err := spread(a, u)
	if err != nil {
		return nil, err
	}
	if up, ok := u.Get("pricing"); ok && truthy(up) {
		if upo, isObj := jsonx.AsObject(up); !isObj {
			if _, isStr := up.(string); isStr {
				return nil, ErrUnported
			}
			if arr, isArr := up.([]any); isArr && len(arr) > 0 {
				return nil, ErrUnported
			}
		} else if upo.Len() > 0 {
			p, err := spread(a.Val("pricing"), upo)
			if err != nil {
				return nil, err
			}
			merged.Set("pricing", p)
		}
	}
	if u.Has("functionCalling") {
		merged.Set("functionCalling", u.Val("functionCalling"))
		if forAPI {
			if !truthy(u.Val("functionCalling")) {
				merged.Set("functionCallingViaXml", true)
			} else {
				merged.Delete("functionCallingViaXml")
			}
		}
	} else {
		v, ok := get(a, "functionCalling")
		setMaybe(merged, "functionCalling", v, ok)
		v, ok = get(a, "functionCallingViaXml")
		setMaybe(merged, "functionCallingViaXml", v, ok)
	}
	if !truthy(merged.Val("functionCallingViaXml")) {
		merged.Delete("functionCallingViaXml")
	}
	return merged, nil
}

// withGatewayToolCalling is model-capabilities.ts withGatewayToolCalling
// (the gatewayTakesTools option, set for a Magpie provider): a chat model
// whose functionCalling nothing stated takes native tools, and loses the
// functionCallingViaXml stub. A known value, an image model and one that
// embeds stay.
func withGatewayToolCalling(caps any) (any, error) {
	a, err := asCaps(caps)
	if err != nil {
		return nil, err
	}
	if _, has := get(a, "functionCalling"); has || a.Val("imageOutput") == true || a.Val("embedding") == true {
		return caps, nil
	}
	out, err := spread(a)
	if err != nil {
		return nil, err
	}
	out.Set("functionCalling", true)
	out.Delete("functionCallingViaXml")
	return out, nil
}

// ---- the public calls ----

// Op is one capabilities call: Fn is forApi, forApiSync, withOverrides,
// withOverridesSync, pricing or acpCatalog; Options are the withOverrides
// options, Description acpCatalog's model description.
type Op struct {
	Fn           string
	ModelID      string
	ProviderType string
	Options      *jsonx.Object
	Description  string
	Name         string
}

// Run runs ops in order; warm first loads the cache when it is not ready
// (as the routes that read only the memory cache do). The results are the
// caller's to change.
func (c *Catalog) Run(ctx context.Context, warm bool, ops []Op) ([]any, error) {
	if warm && !c.Ready() {
		c.Ensure(ctx)
	}
	out := make([]any, len(ops))
	for i, op := range ops {
		var v any
		var err error
		switch op.Fn {
		case "forApi":
			v, err = c.forAPI(ctx, false, op.ModelID, op.ProviderType)
		case "forApiSync":
			v, err = c.forAPI(ctx, true, op.ModelID, op.ProviderType)
		case "withOverrides":
			v, err = c.withOverrides(ctx, false, op.ModelID, op.ProviderType, op.Options)
		case "withOverridesSync":
			v, err = c.withOverrides(ctx, true, op.ModelID, op.ProviderType, op.Options)
		case "pricing":
			v, err = c.Pricing(ctx, op.ModelID, op.ProviderType)
		case "acpCatalog": // G442: the memory cache only, as Node's
			c.mu.Lock()
			v = c.acpCatalog(op.ModelID, op.Description, op.Name)
			c.mu.Unlock()
		default:
			err = fmt.Errorf("unknown op %s", op.Fn)
		}
		if err != nil {
			return nil, err
		}
		out[i] = strip(v)
	}
	return out, nil
}

// Pricing is getModelPricing: nil when the model has none.
func (c *Catalog) Pricing(ctx context.Context, modelID, providerType string) (any, error) {
	v, err := c.lookup(ctx, false, modelID, providerType)
	if err != nil {
		return nil, err
	}
	o, err := asCaps(v)
	if err != nil {
		return nil, err
	}
	return strip(o.Val("pricing")), nil
}

// PricingSync is getModelPricingSync: the memory cache only, nil when the
// model has none.
func (c *Catalog) PricingSync(ctx context.Context, modelID, providerType string) (any, error) {
	v, err := c.lookup(ctx, true, modelID, providerType)
	if err != nil {
		return nil, err
	}
	o, err := asCaps(v)
	if err != nil {
		return nil, err
	}
	return strip(o.Val("pricing")), nil
}

// Is is supportsReasoning / supportsImageOutput (key "reasoning" /
// "imageOutput"): getModelCapabilities(modelID, providerType)[key] === true.
func (c *Catalog) Is(ctx context.Context, modelID, providerType, key string) (bool, error) {
	v, err := c.lookup(ctx, false, modelID, providerType)
	if err != nil {
		return false, err
	}
	o, ok := v.(*object)
	if !ok {
		return false, nil
	}
	got, ok := get(o, key)
	return ok && got == true, nil
}

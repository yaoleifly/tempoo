package providers

// gatewaylimits is electron/gateway-limits-refresh.ts (Node 9bf95173f):
// the context window and reply limit a gateway reports for its models are
// re-read from its /models list at startup (after 20 s) and every three
// hours, and written onto the models a provider already has. Only those
// two numbers and the service tiers (Fast) change, and only when the gateway states them; the user's
// overrides (capabilityOverrides) are never touched.
//
// The Go server runs it (Node is told with ALMA_GO_GATEWAY_LIMITS=1 and
// skips its own); ALMA_NODE_GEN_GATEWAY_LIMITS=1 leaves it to Node.
//
// Known differences, on inputs no working gateway sends: a customHeaders
// block that is not a JSON object is left out (Node spreads a string's or
// an array's indexes), and a stored capabilities value that is not an
// object leaves that model alone (Node spreads it).

import (
	"context"
	"database/sql"
	"log"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// GatewayLimitsEnv tells Node the Go server runs the refresh.
const GatewayLimitsEnv = "ALMA_GO_GATEWAY_LIMITS"

// GatewayLimitsInGo: the refresh runs here (not killed).
func GatewayLimitsInGo() bool { return os.Getenv("ALMA_NODE_GEN_GATEWAY_LIMITS") != "1" }

const (
	gatewayLimitsFirst = 20 * time.Second
	gatewayLimitsEvery = 3 * time.Hour
	// magpieModelsEvery: Magpie's list is read more often, so a provider
	// changed in Magpie shows in Alma's model list soon after.
	magpieModelsEvery = 10 * time.Minute
	// magpieChangedWait: adding a provider writes it two or three times;
	// its list is read once, after the last.
	magpieChangedWait = time.Second
	gatewayFetchLimit = 15 * time.Second
)

// applyGatewayLimits is applyGatewayLimits: stored with the gateway's
// current limits applied, or nil when nothing changed. apiFormats (a
// custom provider in an OpenAI format) also sets each model's apiFormat to
// GatewayModelAPIFormat's, or drops a Responses one the gateway no longer
// passes through. magpie: the provider is Magpie, for a list that doesn't
// say so.
func applyGatewayLimits(stored []any, items []any, apiFormats, magpie bool) []any {
	byID := map[string]*jsonx.Object{}
	for _, it := range items {
		if o, ok := jsonx.AsObject(it); ok {
			if id, ok := o.Val("id").(string); ok {
				// Magpie with X-Magpie-Drawers lists a dual-mode chat+image model twice
				// (chat item first, kind: "image" second); keep the first item so the
				// bare image entry does not clobber limits, service_tiers, or apiFormat.
				if _, exists := byID[id]; !exists {
					byID[id] = o
				}
			}
		}
	}
	changed := false
	next := make([]any, len(stored))
	for i, m := range stored {
		next[i] = m
		model, ok := jsonx.AsObject(m)
		if !ok {
			continue
		}
		id, ok := model.Val("id").(string)
		if !ok {
			continue
		}
		item := byID[id]
		if item == nil {
			continue
		}
		cw, hasCW := positive(item.Val("context_window"), item.Val("context_length"), item.Val("max_input_tokens"), item.Val("max_context_length"))
		mo, hasMO := positive(item.Val("max_output_tokens"), item.Val("max_completion_tokens"))
		var caps *jsonx.Object
		switch c := model.Val("capabilities").(type) {
		case *jsonx.Object:
			caps = c.Clone()
		default:
			if jsonx.Truthy(c) {
				continue // {...'str'} spreads indexes: not reproduced
			}
			caps = jsonx.NewObject()
		}
		modelChanged := false
		if hasCW {
			if cur, ok := caps.Val("contextWindow").(float64); !ok || cur != cw {
				caps.Set("contextWindow", cw)
				modelChanged = true
			}
		}
		if hasMO {
			if cur, ok := caps.Val("maxOutputTokens").(float64); !ok || cur != mo {
				caps.Set("maxOutputTokens", mo)
				modelChanged = true
			}
		}
		// Fast: a model added before service_tiers were read had none
		// stored, so /fast said it had none (Node 2026-12-07; Discord: Sloan).
		if tiers := tiersOf(item.Val("service_tiers")); len(tiers) > 0 && jsonx.MarshalString(caps.Val("serviceTiers")) != jsonx.MarshalString(tiers) {
			caps.Set("serviceTiers", tiers)
			modelChanged = true
		}
		// Thinking levels: a model added before the gateway or Alma knew a
		// level kept the list it was added with, so GPT-6.3 Astra never
		// offered Persistent until its models were fetched again by hand
		// (Discord: BakaFT).
		raw := nullish(item, "supported_reasoning_levels")
		if raw == nil {
			raw = item.Val("reasoning_levels")
		}
		if levels := levelsOf(raw); len(levels) > 0 && jsonx.MarshalString(caps.Val("reasoningLevels")) != jsonx.MarshalString(levels) {
			caps.Set("reasoningLevels", levels)
			caps.Set("reasoning", true)
			modelChanged = true
		}
		var nm *jsonx.Object
		if apiFormats {
			want := GatewayModelAPIFormat(item, magpie)
			if have, _ := model.Get("apiFormat"); want != "" && have != want {
				nm = model.Clone()
				nm.Set("apiFormat", want)
			} else if want == "" && have == "openai-responses" {
				nm = model.Clone()
				nm.Delete("apiFormat")
			}
		}
		if !modelChanged && nm == nil {
			continue
		}
		changed = true
		if nm == nil {
			nm = model.Clone()
		}
		if modelChanged {
			nm.Set("capabilities", caps)
		}
		next[i] = nm
	}
	if !changed {
		return nil
	}
	return next
}

// dropGoneMagpieModels is dropGoneMagpieModels: stored without the models
// Magpie no longer lists, or nil when every one is still there. A provider
// removed or changed in Magpie left its models in Alma's list, and each had
// to be switched off by hand (Discord: xiaoyumuxi). A model added by hand
// stays, and an empty list proves nothing (Magpie starting, or not signed
// in), so it drops nothing. Nor does a short list, right after a start, say a
// model is gone for good, and what the user set on one (its context window)
// went with it: a model with settings of its own stays (Discord: Blues).
// items are its chat models, embedding the ones it embeds with, asked for
// apart: when none came back, the stored ones that embed stay.
func dropGoneMagpieModels(stored, items, embedding []any) []any {
	if len(items) == 0 {
		return nil
	}
	listed := map[string]bool{}
	for _, list := range [][]any{items, embedding} {
		for _, it := range list {
			if o, ok := jsonx.AsObject(it); ok {
				if id, ok := o.Val("id").(string); ok {
					listed[id] = true
				}
			}
		}
	}
	if len(listed) == 0 {
		return nil
	}
	next := make([]any, 0, len(stored))
	for _, m := range stored {
		if model, ok := jsonx.AsObject(m); ok && model.Val("isManual") != true {
			if id, ok := model.Val("id").(string); ok && !listed[id] && !hasOwnSettings(model) &&
				!(len(embedding) == 0 && storedEmbeds(model)) {
				continue
			}
		}
		next = append(next, m)
	}
	if len(next) == len(stored) || len(next) == 0 {
		return nil
	}
	return next
}

// hasOwnSettings is hasOwnSettings: the user set something on this model
// itself, which a fetch never does.
func hasOwnSettings(model *jsonx.Object) bool {
	for _, k := range []string{"capabilityOverrides", "providerOptions", "customHeaders", "extraBody", "imageGenerationMode"} {
		v := model.Val(k)
		if o, ok := jsonx.AsObject(v); ok {
			if o.Len() > 0 {
				return true
			}
		} else if jsonx.Truthy(v) {
			return true
		}
	}
	return false
}

// gatewayModelsURLs is gatewayModelsUrls: the /models URLs to try.
func gatewayModelsURLs(typ, baseURL string) []string {
	base := trailingSlashes.ReplaceAllString(jsonx.TrimJS(baseURL), "")
	if base == "" {
		return nil
	}
	urls := []string{base + "/models"}
	if typ == "custom" && !versionSuffix.MatchString(base) {
		urls = append(urls, base+"/v1/models")
	}
	return urls
}

// GatewayLimits runs the refresh; start Run once.
type GatewayLimits struct {
	Service *Service
	// ResolveSystemProxy answers network.proxy type "system"; nil skips a
	// gateway behind it this round.
	ResolveSystemProxy func(ctx context.Context, target string) (string, error)
	// First, Every and MagpieEvery override the 20 s / 3 h / 10 min
	// schedule, ChangedWait the second after a written provider (tests).
	First, Every, MagpieEvery, ChangedWait time.Duration
}

// Run is startGatewayLimitsRefresh: once after First, then every Every,
// until ctx ends. ready gates the first round (the database is open).
func (g *GatewayLimits) Run(ctx context.Context, ready func(ctx context.Context) error) {
	first, every, magpieEvery := g.First, g.Every, g.MagpieEvery
	if magpieEvery == 0 {
		magpieEvery = magpieModelsEvery
	}
	if first == 0 {
		first = gatewayLimitsFirst
	}
	if every == 0 {
		every = gatewayLimitsEvery
	}
	if ready != nil && ready(ctx) != nil {
		return
	}
	timer := time.NewTimer(first)
	defer timer.Stop()
	tick := time.NewTicker(every)
	defer tick.Stop()
	magpie := time.NewTicker(magpieEvery)
	defer magpie.Stop()
	wait := g.ChangedWait
	if wait == 0 {
		wait = magpieChangedWait
	}
	changed := time.NewTimer(wait)
	changed.Stop()
	defer changed.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			g.Refresh(ctx)
		case <-tick.C:
			g.Refresh(ctx)
		case <-magpie.C:
			g.refresh(ctx, true)
		case <-g.Service.magpieChanged():
			changed.Reset(wait)
		case <-changed.C:
			g.refresh(ctx, true)
		}
	}
}

// magpieChanged says a Magpie provider was added or written.
func (s *Service) magpieChanged() chan struct{} {
	s.changedOnce.Do(func() { s.changedCh = make(chan struct{}, 1) })
	return s.changedCh
}

// magpieProviderChanged is magpieProviderChanged: a Magpie provider was
// added or its models were written, so its list is read right away, and what
// only the list says (Fast, the API a model takes) is there from the first
// message, not at the next round (X: @T_t__biu).
func (s *Service) magpieProviderChanged(row *jsonx.Object) {
	if !IsMagpieProviderRow(row) {
		return
	}
	select {
	case s.magpieChanged() <- struct{}{}:
	default:
	}
}

// Refresh is refreshGatewayLimits: every enabled OpenAI-style provider
// with its own base URL.
func (g *GatewayLimits) Refresh(ctx context.Context) { g.refresh(ctx, false) }

// refresh is Refresh, over Magpie's providers alone when magpieOnly.
func (g *GatewayLimits) refresh(ctx context.Context, magpieOnly bool) {
	s := g.Service
	db, err := s.db()
	if err != nil {
		return
	}
	rows, err := allProviders(ctx, db)
	if err != nil {
		return
	}
	for _, p := range rows {
		if ctx.Err() != nil {
			return
		}
		if p.Val("enabled") == false || (magpieOnly && !IsMagpieProviderRow(p)) {
			continue
		}
		typ, _ := p.Val("type").(string)
		format, _ := p.Val("apiFormat").(string)
		base, _ := p.Val("baseURL").(string)
		if !(typ == "openai" || (typ == "custom" && format != "anthropic")) || base == "" {
			continue
		}
		g.refreshProvider(ctx, db, p, typ, base)
	}
}

func (g *GatewayLimits) refreshProvider(ctx context.Context, db *sql.DB, p *jsonx.Object, typ, base string) {
	stored, _ := p.Val("availableModels").([]any)
	if len(stored) == 0 {
		return
	}
	hdr := jsonx.NewObject()
	key, _ := p.Val("apiKey").(string)
	primaryKey := PrimaryAPIKey(key)
	for _, g := range gatewayListHeaders(p, primaryKey, base) {
		hdr.Set(g.Name, g.Value)
	}
	if raw, _ := p.Val("customHeaders").(string); raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				for _, k := range o.Keys() {
					hdr.Set(k, jsonx.ToString(o.Val(k)))
				}
			}
		}
	}
	if key != "" {
		hdr.Set("Authorization", "Bearer "+primaryKey)
	}
	h := make([]header, 0, hdr.Len())
	for _, k := range hdr.Keys() {
		h = append(h, header{k, hdr.Val(k).(string)})
	}
	id, _ := p.Val("id").(string)
	f := &netFetcher{DB: g.Service.DB, Cancelable: true, ResolveSystemProxy: g.ResolveSystemProxy}
	for _, u := range gatewayModelsURLs(typ, base) {
		items, ok := g.fetchItems(ctx, f, u, h)
		if !ok {
			continue // offline, not ok, or not JSON: the next URL
		}
		var embedding []any
		if IsMagpieProviderRow(p) || hasMagpieItem(items) {
			more, _ := g.fetchItems(ctx, f, embeddingListURL(u), h)
			embedding = embeddingItems(more)
		}
		if g.store(ctx, db, id, items, embedding, typ == "custom", IsMagpieProviderRow(p)) {
			log.Printf("[GatewayLimits] %s: limits updated from %s", id, u)
		}
		return
	}
}

// fetchItems is one try: ok=false when Node's loop would go on to the
// next URL (a rejection, a non-2xx answer, a body that is not JSON).
func (g *GatewayLimits) fetchItems(ctx context.Context, f *netFetcher, u string, h []header) ([]any, bool) {
	ctx, cancel := context.WithTimeout(ctx, gatewayFetchLimit)
	defer cancel()
	res, err := f.Fetch(ctx, u, h)
	if err != nil || !res.ok() {
		return nil, false
	}
	data, ok := res.json()
	if !ok {
		return nil, false
	}
	o, _ := jsonx.AsObject(data)
	var items []any
	if o != nil {
		items, _ = o.Val("data").([]any)
	}
	if items == nil {
		items = []any{}
	}
	return items, true
}

// store applies the items to the provider's current models and writes
// them (updateProviderAvailableModels) when something changed. It reads
// the row again inside the write, so a model list changed while the
// gateway answered is kept.
func (g *GatewayLimits) store(ctx context.Context, db *sql.DB, id string, items, embedding []any, apiFormats, magpie bool) bool {
	s := g.Service
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback() //nolint:errcheck
	cur, err := providerByID(ctx, tx, id)
	if err != nil || cur == nil {
		return false
	}
	stored, _ := cur.Val("availableModels").([]any)
	next := applyGatewayLimits(stored, items, apiFormats, magpie)
	if magpie {
		base := next
		if base == nil {
			base = stored
		}
		if kept := dropGoneMagpieModels(base, items, embedding); kept != nil {
			next = kept
		}
	}
	base := next
	if base == nil {
		base = stored
	}
	if more := addEmbedders(base, embedding); more != nil {
		next = more
	}
	if next == nil {
		return false
	}
	if _, err := tx.ExecContext(ctx, `update "providers" set "available_models" = ? where "providers"."id" = ?`, jsonx.MarshalString(validModels(next)), id); err != nil {
		return false
	}
	return tx.Commit() == nil
}

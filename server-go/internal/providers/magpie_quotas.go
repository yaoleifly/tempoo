package providers

// The allowances a Magpie gateway knows of (each subscription's 5-hour and
// weekly windows, plans, balances), for the provider's own page in Settings
// (Discord: lzyleo.). Magpie answers its Usage page's cards at
// /v1/magpie/quotas/cards from what it has kept, asking no vendor, and
// reads them again on a POST to /v1/magpie/quotas/refresh.
//
// Go only: Node has no such route.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

const (
	magpieGatewayBase   = "http://127.0.0.1:3425/v1"
	magpieQuotasLimit   = 10 * time.Second
	magpieQuotasRefresh = 40 * time.Second // Magpie waits up to 30 s for its vendors
)

// Why there are no cards.
const (
	quotasUnreachable = "unreachable" // no answer
	quotasTooOld      = "tooOld"      // a Magpie from before the endpoint
	quotasRefused     = "refused"     // the key, or a Magpie that tells only its own machine
	quotasFailed      = "failed"      // any other answer
)

// magpieQuotasURL is the endpoint beside a provider's base URL, which may
// end in a version (…/v1, …/v1beta) or not.
func magpieQuotasURL(base, name string) string {
	base = trailingSlashes.ReplaceAllString(jsonx.TrimJS(base), "")
	if base == "" {
		base = magpieGatewayBase
	}
	return versionSuffix.ReplaceAllString(base, "") + "/v1/magpie/quotas/" + name
}

// GatewayQuotas is GET /api/providers/:id/gateway-quotas (the cards Magpie
// has kept) and POST …/gateway-quotas/refresh (read again first):
// {cards, reason?}, reason saying why there are none.
func (s *Service) GatewayQuotas(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	if isPluginProvider(id) {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	row, err := providerByID(r.Context(), db, id)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to read provider")
		return nil
	}
	if row == nil {
		httpx.Error(w, r, 404, "Provider not found")
		return nil
	}
	if !IsMagpieProviderRow(row) {
		httpx.Error(w, r, 400, "Not a Magpie provider")
		return nil
	}
	cards, reason := s.magpieQuotas(r.Context(), row, r.Method == http.MethodPost)
	o := jsonx.NewObject()
	o.Set("cards", cards)
	if reason != "" {
		o.Set("reason", reason)
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

// MagpieQuotaCards are the cards of every gateway a switched-on Magpie
// provider points at, each gateway asked once; ok is false when one of them
// gave no answer.
func (s *Service) MagpieQuotaCards(ctx context.Context, refresh bool) (cards []any, ok bool) {
	db, err := s.db()
	if err != nil {
		return nil, false
	}
	rows, err := allProviders(ctx, db)
	if err != nil {
		return nil, false
	}
	ok = true
	asked := map[string]bool{}
	for _, row := range rows {
		if row.Val("enabled") == false || !IsMagpieProviderRow(row) {
			continue
		}
		base, _ := row.Val("baseURL").(string)
		url := magpieQuotasURL(base, "cards")
		if asked[url] {
			continue
		}
		list, reason := s.magpieQuotas(ctx, row, refresh)
		switch reason {
		case "":
			asked[url] = true
			cards = append(cards, list...)
		case quotasRefused: // another provider may hold a key it takes
		case quotasTooOld:
			asked[url] = true
		default:
			asked[url], ok = true, false
		}
	}
	return cards, ok
}

func (s *Service) magpieQuotas(ctx context.Context, row *jsonx.Object, refresh bool) ([]any, string) {
	base, _ := row.Val("baseURL").(string)
	key, _ := row.Val("apiKey").(string)
	method, name, limit := http.MethodGet, "cards", magpieQuotasLimit
	if refresh {
		method, name, limit = http.MethodPost, "refresh", magpieQuotasRefresh
	}
	hdr := jsonx.NewObject()
	if raw, _ := row.Val("customHeaders").(string); raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				for _, k := range o.Keys() {
					hdr.Set(k, jsonx.ToString(o.Val(k)))
				}
			}
		}
	}
	if k := PrimaryAPIKey(key); k != "" {
		hdr.Set("Authorization", "Bearer "+k)
	}
	h := make([]header, 0, hdr.Len())
	for _, k := range hdr.Keys() {
		h = append(h, header{k, hdr.Val(k).(string)})
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	f := &netFetcher{DB: s.DB, Cancelable: true, ResolveSystemProxy: s.ResolveSystemProxy}
	res, err := f.Do(ctx, method, magpieQuotasURL(base, name), h, nil)
	if err != nil {
		return []any{}, quotasUnreachable
	}
	switch {
	case res.Status == 404 || res.Status == 405:
		return []any{}, quotasTooOld
	case res.Status == 401 || res.Status == 403:
		return []any{}, quotasRefused
	case !res.ok():
		return []any{}, quotasFailed
	}
	data, ok := res.json()
	o, _ := jsonx.AsObject(data)
	if !ok || o == nil {
		return []any{}, quotasFailed
	}
	items, ok := o.Val("data").([]any)
	if !ok {
		return []any{}, quotasFailed
	}
	return magpieQuotaCards(items), ""
}

// magpieQuotaCards keeps what Alma shows of each card. Those with numbers
// come first, in Magpie's order; the rest have only a name to show.
func magpieQuotaCards(items []any) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		q, ok := jsonx.AsObject(it)
		if !ok {
			continue
		}
		name := str(q, "name")
		if name == "" {
			if name = str(q, "provider"); name == "" {
				continue
			}
		}
		c := jsonx.NewObject()
		c.Set("name", name)
		setStr(c, "provider", str(q, "provider"))
		setStr(c, "icon", str(q, "icon"))
		account := str(q, "alias")
		if account == "" {
			account = str(q, "user")
		}
		setStr(c, "account", account)
		setStr(c, "plan", str(q, "plan"))
		setStr(c, "balance", str(q, "balance"))
		setStr(c, "asOf", str(q, "asOf")) // the numbers are from then, not now
		c.Set("windows", magpieQuotaWindows(q))
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return quotaCardTells(out[i].(*jsonx.Object)) && !quotaCardTells(out[j].(*jsonx.Object))
	})
	return out
}

func quotaCardTells(c *jsonx.Object) bool {
	ws, _ := c.Val("windows").([]any)
	return len(ws) > 0 || c.Val("balance") != nil
}

// magpieQuotaWindows are a card's windows. Models that share one allowance
// (Antigravity's "Gemini", "Claude & GPT") each come with a window of their
// own beside the group's; the group's stand for them, under its name.
func magpieQuotaWindows(q *jsonx.Object) []any {
	list, _ := q.Val("windows").([]any)
	grouped := map[string]bool{}
	for _, e := range list {
		if w, ok := jsonx.AsObject(e); ok && str(w, "pool") != "" && str(w, "family") == "" {
			grouped[str(w, "pool")] = true
		}
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		w, ok := jsonx.AsObject(e)
		if !ok || str(w, "name") == "" {
			continue
		}
		pool := str(w, "pool")
		if grouped[pool] && str(w, "family") != "" {
			continue
		}
		o := jsonx.NewObject()
		o.Set("name", str(w, "name"))
		if grouped[pool] {
			o.Set("group", pool)
		}
		if text := str(w, "text"); text != "" { // a row of words, with no share to draw
			o.Set("text", text)
		} else {
			used, _ := w.Val("used").(float64)
			o.Set("used", max(0, min(100, used)))
		}
		setStr(o, "display", str(w, "display"))
		if w.Val("unlimited") == true {
			o.Set("unlimited", true)
		}
		setStr(o, "resetsAt", str(w, "resetsAt"))
		out = append(out, o)
	}
	return out
}

func str(o *jsonx.Object, key string) string {
	v, _ := o.Val(key).(string)
	return strings.TrimSpace(v)
}

func setStr(o *jsonx.Object, key, v string) {
	if v != "" {
		o.Set(key, v)
	}
}

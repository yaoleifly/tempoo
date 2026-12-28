package providers

// OpenCode Go's plan usage (5-hour, weekly and monthly meters) for the
// sidebar's quota display. Read with the provider's own API key from
// GET <base>/usage; percent is the share already used, as the vendor
// reports it.
//
// Go only: Node has no such source.

import (
	"context"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const openCodeGoUsageLimit = 10 * time.Second

// openCodeGoMeters are the vendor's usage fields in the order they show.
var openCodeGoMeters = []struct{ field, name string }{
	{"rolling", "5 hours"},
	{"weekly", "Weekly"},
	{"monthly", "Monthly"},
}

// OpenCodeGoQuotaCards reads every switched-on opencode-go provider's usage.
// ok is false when one of them gave no answer, so the caller keeps the
// numbers it had. A key the vendor refuses and an address without the
// endpoint stay that way, so they are passed over.
func (s *Service) OpenCodeGoQuotaCards(ctx context.Context, _ bool) (cards []any, ok bool) {
	db, err := s.db()
	if err != nil {
		return nil, false
	}
	rows, err := allProviders(ctx, db)
	if err != nil {
		return nil, false
	}
	ok = true
	for _, row := range rows {
		if row.Val("enabled") == false || str(row, "type") != "opencode-go" {
			continue
		}
		key := PrimaryAPIKey(str(row, "apiKey"))
		if key == "" {
			continue
		}
		card, status := s.openCodeGoQuota(ctx, row, key)
		switch {
		case card != nil:
			cards = append(cards, card)
		case status == 401 || status == 403 || status == 404:
		default:
			ok = false
		}
	}
	return cards, ok
}

// openCodeGoQuota is nil without numbers; status is the vendor's, 0 when it
// was not reached.
func (s *Service) openCodeGoQuota(ctx context.Context, row *jsonx.Object, key string) (card *jsonx.Object, status int) {
	hdr := []header{
		{"Authorization", "Bearer " + key},
		{"User-Agent", OpenCodeGoUserAgent},
		{"Accept", "application/json"},
	}
	if raw, _ := row.Val("customHeaders").(string); raw != "" {
		if v, err := jsonx.Parse([]byte(raw)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				for _, k := range o.Keys() {
					hdr = append(hdr, header{k, jsonx.ToString(o.Val(k))})
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, openCodeGoUsageLimit)
	defer cancel()
	f := &netFetcher{DB: s.DB, Cancelable: true, ResolveSystemProxy: s.ResolveSystemProxy}
	res, err := f.Do(ctx, http.MethodGet, OpenCodeGoBase(str(row, "baseURL"))+"/usage", hdr, nil)
	if err != nil {
		return nil, 0
	}
	data, ok := res.json()
	if !res.ok() || !ok {
		return nil, res.Status
	}
	root, _ := jsonx.AsObject(data)
	usage, _ := jsonx.AsObject(root.Val("usage"))
	if usage == nil {
		return nil, res.Status
	}
	windows := make([]any, 0, len(openCodeGoMeters))
	for _, m := range openCodeGoMeters {
		w, ok := jsonx.AsObject(usage.Val(m.field))
		if !ok {
			continue
		}
		percent, ok := number(w.Val("percent"))
		if !ok {
			continue
		}
		win := jsonx.NewObject()
		win.Set("name", m.name)
		win.Set("used", max(0, min(100, percent)))
		setStr(win, "resetsAt", str(w, "resetsAt"))
		windows = append(windows, win)
	}
	if len(windows) == 0 {
		return nil, res.Status
	}
	name := str(row, "name")
	if name == "" {
		name = "OpenCode Go"
	}
	card = jsonx.NewObject()
	card.Set("provider", "opencode-go")
	card.Set("name", name)
	card.Set("windows", windows)
	return card, res.Status
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	}
	return 0, false
}

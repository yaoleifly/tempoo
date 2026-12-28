package server

// G172: the personal agent's costOf (what a reply cost, for the day's
// spend) is priced in Go while the lazy Node child is idle: Node's answer
// then is its capabilities cache and the providers table, as G22's usage
// prices are, with no plugin provider registered. A plugin model, a price
// or usage Go does not read, or Node up asks Node, as before.

import (
	"context"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/legion"
	"github.com/yetone/alma/server-go/internal/personal"
)

func (s *Server) personalCostGo(h *personal.NodeHost) {
	if os.Getenv(personalNoticesNodeKey) == "1" {
		return
	}
	h.GoCostOf = s.costOfGo
}

// costOfGo is the costOf lambda; ok false leaves it to Node.
func (s *Server) costOfGo(ctx context.Context, model string, usage any) (float64, bool) {
	if !s.usageInGo([]string{model}, nil) { // G210: with Node up too
		return 0, false
	}
	if strings.HasPrefix(model, "plugin:") {
		return 0, false
	}
	u, ok := costUsage(usage)
	if !ok {
		return 0, false
	}
	if !s.Caps.Ready() {
		go s.Caps.Ensure(context.WithoutCancel(ctx))
		return 0, true
	}
	db := s.DB()
	if db == nil {
		return 0, false
	}
	provs, err := usageProviders(ctx, db)
	if err != nil {
		return 0, false
	}
	v, err := s.resolveModelPricing(ctx, model, provs)
	if err != nil {
		return 0, false
	}
	if !jsonx.Truthy(v) {
		return 0, true
	}
	p, ok := costPricing(v)
	if !ok {
		return 0, false
	}
	return legion.CostOfTotals(u, p), true
}

// costNum is a number field read as `x ?? 0`; ok false for one that is
// not a number.
func costNum(o *jsonx.Object, k string) (float64, bool) {
	switch x := o.Val(k).(type) {
	case nil:
		return 0, true
	case float64:
		return x, true
	}
	return 0, false
}

// costUsage is the usage's token counts (`?? 0` each).
func costUsage(v any) (legion.Usage, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return legion.Usage{}, true // a primitive's fields are undefined
	}
	var u legion.Usage
	for _, f := range []struct {
		k string
		p *float64
	}{{"inputTokens", &u.Input}, {"outputTokens", &u.Output}, {"cachedInputTokens", &u.CachedInput}, {"cacheWriteInputTokens", &u.CacheWriteInput}} {
		n, ok := costNum(o, f.k)
		if !ok {
			return legion.Usage{}, false
		}
		*f.p = n
	}
	return u, true
}

// costPricing is a ModelPricing whose prices are numbers (or missing).
func costPricing(v any) (*legion.Pricing, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	var p legion.Pricing
	for _, f := range []struct {
		k string
		p *float64
	}{{"input", &p.Input}, {"output", &p.Output}, {"cacheRead", &p.CacheRead}, {"cacheWrite", &p.CacheWrite}} {
		n, ok := costNum(o, f.k)
		if !ok {
			return nil, false
		}
		*f.p = n
	}
	return &p, true
}

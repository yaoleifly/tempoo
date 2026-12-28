package legion

// cost.go is cost.ts: what a herdr agent has spent since a time, from its
// session file (Claude Code's usage records; Codex's token counts).

import (
	"bytes"
	"math"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Pricing is a ModelPricing: dollars per million tokens.
type Pricing struct {
	Input, Output, CacheRead, CacheWrite float64
}

// PricingOf reads a ModelPricing; nil for none.
func PricingOf(v any) *Pricing {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	n := func(k string) float64 { f, _ := o.Val(k).(float64); return f }
	return &Pricing{Input: n("input"), Output: n("output"), CacheRead: n("cacheRead"), CacheWrite: n("cacheWrite")}
}

// Usage is a TokenUsage.
type Usage struct {
	Input, Output, CachedInput, CacheWriteInput float64
}

// Cost is calculateCost(u, p).totalCost.
func Cost(u Usage, p *Pricing) float64 {
	if p == nil {
		return 0
	}
	var in, out, read, write float64
	if p.Input != 0 {
		in = u.Input / 1_000_000 * p.Input
	}
	if p.Output != 0 {
		out = u.Output / 1_000_000 * p.Output
	}
	if p.CacheRead != 0 && u.CachedInput != 0 {
		read = u.CachedInput / 1_000_000 * p.CacheRead
	}
	if p.CacheWrite != 0 && u.CacheWriteInput != 0 {
		write = u.CacheWriteInput / 1_000_000 * p.CacheWrite
	}
	return in + out + read + write
}

// CostOfTotals is calculateCostOfTotals(u, p).totalCost: Cost for a usage as
// Alma records it, whose Input counts every token sent, cached ones too. Those
// are taken out of Input first, so that each is paid for once. A model without
// a cache price of its own pays the input price for them.
func CostOfTotals(u Usage, p *Pricing) float64 {
	if p == nil {
		return 0
	}
	q := *p
	if q.CacheRead == 0 {
		q.CacheRead = q.Input
	}
	if q.CacheWrite == 0 {
		q.CacheWrite = q.Input
	}
	u.Input = math.Max(0, u.Input-u.CachedInput-u.CacheWriteInput)
	return Cost(u, &q)
}

const sessionMaxBytes = 64 << 20

// SessionCost sums the session's usage records at or after since (ms);
// ok false when the file is not one it reads.
func SessionCost(file string, since int64, price func(model string) *Pricing) (float64, bool) {
	st, err := os.Stat(file)
	if err != nil || st.Size() > sessionMaxBytes {
		return 0, false
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return 0, false
	}
	n := func(v any) float64 {
		if f, ok := v.(float64); ok && f > 0 && !math.IsInf(f, 0) {
			return f
		}
		return 0
	}
	get := func(v any, path ...string) any {
		for _, k := range path {
			o, ok := jsonx.AsObject(v)
			if !ok {
				return nil
			}
			v = o.Val(k)
		}
		return v
	}
	total, seen := 0.0, false
	codexModel := ""
	counted := map[string]bool{}
	for _, line := range bytes.Split(text, []byte("\n")) {
		if !bytes.Contains(line, []byte("usage")) && !bytes.Contains(line, []byte("token_count")) && !bytes.Contains(line, []byte("turn_context")) {
			continue
		}
		v, err := jsonx.Parse(line)
		if err != nil {
			continue
		}
		e, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		at, hasAt := int64(0), false
		if ts, ok := e.Val("timestamp").(string); ok {
			at, hasAt = parseTime(ts)
		}
		if e.Val("type") == "turn_context" {
			if m, ok := get(e, "payload", "model").(string); ok {
				codexModel = m
			}
		}
		if e.Val("type") == "event_msg" && get(e, "payload", "type") == "token_count" {
			u := get(e, "payload", "info", "last_token_usage")
			if !jsonx.Truthy(u) || !hasAt || at < since {
				continue
			}
			seen = true
			cached := n(get(u, "cached_input_tokens"))
			total += Cost(Usage{Input: math.Max(0, n(get(u, "input_tokens"))-cached), Output: n(get(u, "output_tokens")), CachedInput: cached}, price(codexModel))
			continue
		}
		m := e.Val("message")
		if e.Val("type") != "assistant" || !jsonx.Truthy(get(m, "usage")) || !hasAt || at < since {
			continue
		}
		if id, _ := get(m, "id").(string); id != "" {
			if counted[id] {
				continue
			}
			counted[id] = true
		}
		seen = true
		u := get(m, "usage")
		model, _ := get(m, "model").(string)
		total += Cost(Usage{
			Input:           n(get(u, "input_tokens")),
			Output:          n(get(u, "output_tokens")),
			CachedInput:     n(get(u, "cache_read_input_tokens")),
			CacheWriteInput: n(get(u, "cache_creation_input_tokens")),
		}, price(model))
	}
	return total, seen
}

// parseTime is Date.parse for the ISO stamps session files carry.
func parseTime(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli(), true
	}
	// No zone: local time, as Date.parse reads a date-time; a bare date is UTC.
	if t, err := time.ParseInLocation("2006-01-02T15:04:05.999999999", s, time.Local); err == nil {
		return t.UnixMilli(), true
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UnixMilli(), true
	}
	return 0, false
}

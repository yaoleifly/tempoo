package legion

import (
	"math"
	"testing"
)

// A recorded usage counts every token sent, the cached ones too: each is paid
// for once.
func TestCostOfTotals(t *testing.T) {
	own := &Pricing{Input: 2, Output: 10, CacheRead: 0.2, CacheWrite: 2.5}
	for _, c := range []struct {
		name string
		u    Usage
		p    *Pricing
		want float64 // millionths of a dollar
	}{
		{"nothing cached", Usage{Input: 1000, Output: 100}, own, 1000*2 + 100*10},
		{"most of it read from the cache", Usage{Input: 1000, Output: 100, CachedInput: 900}, own, 100*2 + 900*0.2 + 100*10},
		{"some written to it", Usage{Input: 1000, CachedInput: 600, CacheWriteInput: 300}, own, 100*2 + 600*0.2 + 300*2.5},
		{"no cache price: the input price", Usage{Input: 1000, CachedInput: 600, CacheWriteInput: 300}, &Pricing{Input: 2}, 1000 * 2},
		{"more cached than sent", Usage{Input: 100, CachedInput: 900}, own, 900 * 0.2},
		{"free", Usage{Input: 1000, Output: 5, CachedInput: 900}, &Pricing{}, 0},
		{"no price", Usage{Input: 1000, CachedInput: 900}, nil, 0},
	} {
		if got := CostOfTotals(c.u, c.p) * 1_000_000; math.Abs(got-c.want) > 1e-6 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if own.CacheRead != 0.2 || own.CacheWrite != 2.5 {
		t.Fatal("the price was changed", own)
	}
}

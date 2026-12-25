package turns

import (
	"math"
	"strconv"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	bashMinTimeoutMs      = 1000
	bashMinTimeoutMessage = "Too small: timeout_ms is in milliseconds and at least 1000 (one second); 120 seconds is 120000"
)

var bashTimeoutDigits = lazyre.New(`^[0-9]+(\.[0-9]+)?$`)

// bashInput is bashInput.ts's: Bash's input with a `timeout`, the limit's old
// name, read as the `timeout_ms` it is now. That name says no unit, so its
// size does: under 1000 is seconds (at most the ten minutes a command may
// have), the rest is milliseconds (postmortem 491).
func bashInput(v any) any {
	in, ok := v.(*jsjson.Object)
	if !ok || in == nil || !in.Has("timeout") {
		return v
	}
	timeout, _ := in.Get("timeout")
	out := jsjson.NewObject()
	for _, k := range in.Keys() {
		if k != "timeout" {
			x, _ := in.Get(k)
			out.Set(k, x)
		}
	}
	if out.Has("timeout_ms") || timeout == nil || jsjson.IsUndefined(timeout) {
		return out
	}
	if s, ok := timeout.(string); ok && bashTimeoutDigits.MatchString(s) {
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			timeout = n
		}
	}
	if n, ok := timeout.(float64); ok && n > 0 && n < 1000 {
		// Math.round, for a number above zero.
		timeout = math.Min(math.Floor(n*1000+0.5), 600_000)
	}
	out.Set("timeout_ms", timeout)
	return out
}

// nativeInput is the schema's z.preprocess, for the tools that have one.
func nativeInput(kind string, v any) any {
	if kind == "Bash" {
		return bashInput(v)
	}
	return v
}

package turnprep

// G7 step 4.2, begin's fields: what Node's `begin` still composes for
// turn_run beyond the request (go-turn-bridge.ts beginAttempt), built in Go
// from the same inputs and compared field by field when the turn_run comes:
//
//   - "stream settings": server.ts goTurnStreamSettings' timeouts, its
//     request headers and OVERFLOW_DIR, with prepareTurnRequest's
//     modelSupportsReasoning and modelServiceTiers they read;
//   - "mcp direct": toolTimeoutSettings() and OVERFLOW_ENABLED, the limits
//     of a turn whose MCP calls Go runs (whether it does stays Node's:
//     mcpDirectAllowed reads plugin hooks and the personal agent).
//
// A part that agrees is adopted (Go's values are the turn's). The thinking
// ledger verdict and thinkingDisabled stay Node's (Node runtime state).

import (
	"bytes"
	"math"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const (
	streamInactivityTimeoutMs = 60_000     // server.ts STREAM_INACTIVITY_TIMEOUT_MS, the idle limits' base
	toolExecutionTimeoutMs    = 600_000    // server.ts TOOL_EXECUTION_TIMEOUT_MS
	maxLLMTimerMs             = 3_600_000  // network.ts MAX_LLM_TIMER_MS
	toolTimeoutDefaultMs      = 300_000    // toolHooks.ts TOOL_TIMEOUT_DEFAULT_MS
	toolTimeoutLongMs         = 14_400_000 // toolHooks.ts TOOL_TIMEOUT_LONG_MS
	toolTimeoutMaxMs          = 1_800_000  // toolHooks.ts TOOL_TIMEOUT_MAX_MS
)

// StreamInputs is what goTurnStreamSettings reads for a turn with no plugin
// provider.
type StreamInputs struct {
	ModelID string
	// ServiceTiers is prepareTurnRequest's modelServiceTiers (a gateway's
	// service_tiers on the stored model; nil: undefined), Fast the turn's
	// Fast choice (turn.opts.fastMode ?? thread.fastMode; nil: none), which
	// serviceTierHeader reads (G410).
	ServiceTiers []string
	Fast         any
	// Cron is isCronThread(thread).
	Cron bool
	// Reasoning is prepareTurnRequest's modelSupportsReasoning.
	Reasoning bool
	// IdleTimeout is getNetworkSettings().streamIdleTimeout (StreamIdleTimeout).
	IdleTimeout float64
	// OverflowDir is overflowStore.ts OVERFLOW_DIR.
	OverflowDir string
}

// OverflowDir is OVERFLOW_DIR: ~/.config/alma/tool-overflow.
func OverflowDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home + string(os.PathSeparator) + ".config" + string(os.PathSeparator) + "alma" + string(os.PathSeparator) + "tool-overflow"
}

// StreamIdleTimeout is network.ts normalizeLlmTimer(settings.network.streamIdleTimeout, 0)
// as getNetworkSettings reads it from the settings row (nil: no row).
func StreamIdleTimeout(settings *jsonx.Object) float64 {
	if settings == nil {
		return 0
	}
	net, ok := jsonx.AsObject(settings.Val("network"))
	if !ok || !net.Has("streamIdleTimeout") {
		return 0
	}
	n := jsonx.ToNumber(net.Val("streamIdleTimeout"))
	switch {
	case math.IsNaN(n) || math.IsInf(n, 0):
		return 0
	case n <= 0:
		return 0
	}
	return math.Min(maxLLMTimerMs, math.Max(10_000, n))
}

// imageGenModel is goTurnStreamSettings' isImageGenModel: "nano-banana" in
// the id, or IMAGEN_MODEL_NAME_RE (/(?<![a-z])imagen(?![a-z])/i).
func imageGenModel(id string) bool {
	if strings.Contains(id, "nano-banana") {
		return true
	}
	letter := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	l := strings.ToLower(id)
	for i := 0; ; {
		j := strings.Index(l[i:], "imagen")
		if j < 0 {
			return false
		}
		at := i + j
		if (at == 0 || !letter(id[at-1])) && (at+6 >= len(id) || !letter(id[at+6])) {
			return true
		}
		i = at + 1
	}
}

// BuildStream is the stream settings part as Go composes it.
func BuildStream(in StreamInputs) *jsonx.Object {
	img := in.ModelID != "" && imageGenModel(in.ModelID)
	// stream-idle-timeout.ts autoStreamIdleTimeoutMs: the same patience for
	// every model, known to think or not (X: @Fghvayxs).
	auto := float64(streamInactivityTimeoutMs * 4)
	if in.Cron {
		auto = streamInactivityTimeoutMs * 5
	}
	streamTimeout := auto
	if in.IdleTimeout > 0 {
		streamTimeout = in.IdleTimeout
		if in.Cron || img {
			streamTimeout = math.Max(in.IdleTimeout, auto)
		}
	}
	tool := float64(toolExecutionTimeoutMs)
	if in.Cron {
		tool *= 2
	}
	var chatty any
	if in.IdleTimeout <= 0 {
		chatty = float64(streamInactivityTimeoutMs)
		if in.Cron {
			chatty = float64(streamInactivityTimeoutMs * 2)
		}
	}
	o := jsonx.NewObject()
	o.Set("modelSupportsReasoning", in.Reasoning)
	if in.ServiceTiers != nil {
		o.Set("modelServiceTiers", stringsAny(in.ServiceTiers))
	} else {
		o.Set("modelServiceTiers", nil)
	}
	o.Set("streamTimeoutMs", streamTimeout)
	o.Set("toolTimeoutMs", tool)
	o.Set("chattyTimeoutMs", chatty)
	o.Set("requestHeaders", ServiceTierHeader(in.ServiceTiers, in.Fast))
	o.Set("overflowDir", in.OverflowDir)
	return o
}

// ServiceTierHeader is network-hints.ts serviceTierHeader: the chat's Fast
// choice for a model that offers the priority tier, as the hint the LLM
// fetch turns into service_tier (none when the chat made no choice).
func ServiceTierHeader(tiers []string, fast any) *jsonx.Object {
	h := jsonx.NewObject()
	b, chose := fast.(bool)
	if !chose || !slices.Contains(tiers, "priority") {
		return h
	}
	if b {
		h.Set("x-alma-service-tier", "priority")
	} else {
		h.Set("x-alma-service-tier", "default")
	}
	return h
}

// FastChoice is a fastMode as Node takes it: a boolean, else none.
func FastChoice(v any) any {
	if b, ok := v.(bool); ok {
		return b
	}
	return nil
}

// nodeStream is the same part as Node's turn_run carries it.
func nodeStream(p *nodebridge.TurnPrepareResponse) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("modelSupportsReasoning", p.ModelSupportsReasoning)
	if p.ModelServiceTiers == nil {
		o.Set("modelServiceTiers", nil)
	} else {
		o.Set("modelServiceTiers", stringsAny(p.ModelServiceTiers))
	}
	o.Set("streamTimeoutMs", p.StreamTimeoutMs)
	o.Set("toolTimeoutMs", p.ToolTimeoutMs)
	if p.ChattyTimeoutMs == nil {
		o.Set("chattyTimeoutMs", nil)
	} else {
		o.Set("chattyTimeoutMs", *p.ChattyTimeoutMs)
	}
	h := jsonx.NewObject()
	keys := make([]string, 0, len(p.RequestHeaders))
	for k := range p.RequestHeaders {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Set(k, p.RequestHeaders[k])
	}
	o.Set("requestHeaders", h)
	o.Set("overflowDir", p.OverflowDir)
	return o
}

func checkStream(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "stream settings"}
	switch {
	case q.StreamWhy != "":
		o.Why = q.StreamWhy
		return o
	case q.Stream == nil:
		o.Why = "no history section"
		return o
	}
	a, b := jsonx.Marshal(q.Stream), jsonx.Marshal(nodeStream(p))
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	// Adopted: the turn's stream settings are Go's.
	p.ModelSupportsReasoning = q.Stream.Val("modelSupportsReasoning") == true
	p.ModelServiceTiers = nil
	p.StreamTimeoutMs = jsonx.ToNumber(q.Stream.Val("streamTimeoutMs"))
	p.ToolTimeoutMs = jsonx.ToNumber(q.Stream.Val("toolTimeoutMs"))
	p.ChattyTimeoutMs = nil
	if v, ok := q.Stream.Val("chattyTimeoutMs").(float64); ok {
		p.ChattyTimeoutMs = &v
	}
	p.RequestHeaders = nil
	p.OverflowDir, _ = q.Stream.Val("overflowDir").(string)
	return o
}

// jsParseIntMs is toolHooks.ts num(): parseInt(v, 10), kept when finite and > 0.
func jsParseIntMs(v string, fallback float64) float64 {
	s := strings.TrimLeft(v, " \t\n\v\f\r\u00a0\ufeff")
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n, digits := 0.0, 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		n = n*10 + float64(s[digits]-'0')
		digits++
	}
	if digits == 0 || neg || n <= 0 || math.IsInf(n, 0) {
		return fallback
	}
	return n
}

// MCPDirectLimits is toolTimeoutSettings() and OVERFLOW_ENABLED as Node's
// process reads them from getenv (Node inherits Go's environment).
func MCPDirectLimits(getenv func(string) string) nodebridge.TurnMCPDirect {
	return nodebridge.TurnMCPDirect{
		TimeoutMs:     jsParseIntMs(getenv("ALMA_TOOL_TIMEOUT_MS"), toolTimeoutDefaultMs),
		LongTimeoutMs: jsParseIntMs(getenv("ALMA_TOOL_TIMEOUT_LONG_MS"), toolTimeoutLongMs),
		MaxTimeoutMs:  jsParseIntMs(getenv("ALMA_TOOL_TIMEOUT_MAX_MS"), toolTimeoutMaxMs),
		Overflow:      getenv("ALMA_TOOL_OVERFLOW") != "0",
	}
}

func mcpDirectJSON(m nodebridge.TurnMCPDirect) []byte {
	o := jsonx.NewObject()
	o.Set("timeoutMs", m.TimeoutMs)
	o.Set("longTimeoutMs", m.LongTimeoutMs)
	o.Set("maxTimeoutMs", m.MaxTimeoutMs)
	o.Set("overflow", m.Overflow)
	return jsonx.Marshal(o)
}

func checkMCPDirect(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "mcp direct"}
	if q.MCPDirect == nil {
		o.Why = "no history section"
		return o
	}
	a, b := mcpDirectJSON(*q.MCPDirect), mcpDirectJSON(*p.MCPDirect)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	m := *q.MCPDirect // adopted
	p.MCPDirect = &m
	return o
}

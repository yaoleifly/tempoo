// G4a: a Go turn's trace work is Go's own.
//
// What a Go turn still sent on /turn/trace after the trace op moved to Go
// (go-bridge(turn-trace)) was Node-memory bookkeeping:
//   - a step's thinking signatures, for thinkingBindingLedger.record
//     (thinkingBinding.ts) under the turn's system hash;
//   - a stream error, for contextLimits.recordRejection (the context-window
//     rejection ledger) and, when Go could not write the op's error row,
//     agentTracingService.recordError.
//
// With G4a on (TraceInGoEnabled) the signatures go to goThinkingLedger, a
// process-wide ledger of what Go's turns produced; a stream error's rejected
// size is worked out here and rides on the turn's finish frame
// (TurnFinishRequest.ContextRejection), which Node records before it handles
// the finish — nothing of Node reads the window between the error and the
// finish of a Go turn; and the op's error row is written by Go, also for a
// steered bubble (Node's recordError updated that row by id too). Node's
// thinking ledger keeps what Node's own turns and invalidations wrote; the
// two together are the ledger Node had:
//   - a Go turn reads Node's entries from turn_run as before and, at each
//     check, Go's (staleThinking ∪ goThinkingLedger.isStale);
//   - a Node-driven turn pulls Go's entries for its history before it
//     streams (POST ThinkingLedgerPath, thinkingBinding.ts pullGoThinkingLedger)
//     and merges them into Node's ledger;
//
// What is left on /turn/trace: an error Go cannot write the row for (no
// message, or a value that is neither an Error nor an object), and the
// ALMA_NODE_TURN_ERROR_TRACE / ALMA_NODE_TURN_TRACE kill switches.
//
// A signature is produced by exactly one step, Go's or Node's, so the two
// `recorded` maps never hold the same key; `invalid` only grows.
//
// Kill switch: ALMA_NODE_GEN_TRACE=1 (also ALMA_NODE_GEN_OWNER /
// ALMA_NODE_GEN_REGISTRY): everything goes to Node on /turn/trace again.
package turns

import (
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// ThinkingLedgerPath answers Go's ledger entries for a list of signatures.
	ThinkingLedgerPath = "/__alma_go/thinking-ledger"
	// ThinkingLedgerEnv points Node at ThinkingLedgerPath (G4a on).
	ThinkingLedgerEnv = "ALMA_GO_THINKING_LEDGER_URL"
)

// TraceInGoEnabled is G4a's switch.
func TraceInGoEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_TRACE") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// ThinkingLedgerChildEnv sets ThinkingLedgerEnv=<url> (the Go server's base)
// when Go streams turns and G4a is on.
func ThinkingLedgerChildEnv(env []string, goTurns bool, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, ThinkingLedgerEnv+"=") {
			out = append(out, kv)
		}
	}
	if goTurns && TraceInGoEnabled() {
		out = append(out, ThinkingLedgerEnv+"="+url)
	}
	return out
}

// thinkingLedgerLimit is thinkingBinding.ts's LEDGER_LIMIT.
const thinkingLedgerLimit = 20_000

// thinkingLedger is thinkingBinding.ts's ThinkingBindingLedger: insertion
// ordered, oldest evicted past the limit.
type thinkingLedger struct {
	mu sync.Mutex
	// recorded: signature → system hash; order: insertion order (a record
	// of a known signature moves it last, as Map delete+set does).
	recorded map[string]string
	order    []string
	invalid  map[string]bool
	invOrder []string
}

var goThinkingLedger = newThinkingLedger()

func newThinkingLedger() *thinkingLedger {
	return &thinkingLedger{recorded: map[string]string{}, invalid: map[string]bool{}}
}

func (l *thinkingLedger) record(signature, systemHash string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.recorded[signature]; ok {
		for i, s := range l.order {
			if s == signature {
				l.order = append(l.order[:i:i], l.order[i+1:]...)
				break
			}
		}
	}
	l.recorded[signature] = systemHash
	l.order = append(l.order, signature)
	if len(l.order) > thinkingLedgerLimit {
		delete(l.recorded, l.order[0])
		l.order = l.order[1:]
	}
}

func (l *thinkingLedger) invalidate(signatures []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range signatures {
		if l.invalid[s] {
			continue
		}
		l.invalid[s] = true
		l.invOrder = append(l.invOrder, s)
		if len(l.invOrder) > thinkingLedgerLimit {
			delete(l.invalid, l.invOrder[0])
			l.invOrder = l.invOrder[1:]
		}
	}
}

func (l *thinkingLedger) isStale(signature, systemHash string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.invalid[signature] {
		return true
	}
	h, ok := l.recorded[signature]
	return ok && h != systemHash
}

// entries is ThinkingBindingLedger.entries as JSON: {invalid, recorded}.
func (l *thinkingLedger) entries(signatures []string) *jsonx.Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	invalid := []any{}
	recorded := jsonx.NewObject()
	for _, s := range signatures {
		if l.invalid[s] {
			invalid = append(invalid, s)
		}
		if h, ok := l.recorded[s]; ok {
			recorded.Set(s, h)
		}
	}
	o := jsonx.NewObject()
	o.Set("invalid", invalid)
	o.Set("recorded", recorded)
	return o
}

// ServeThinkingLedger answers POST {signatures: string[]} with Go's entries.
func ServeThinkingLedger(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	var sigs []string
	if err == nil {
		v, perr := jsonx.Parse(body)
		if o, ok := jsonx.AsObject(v); perr == nil && ok {
			if arr, ok := o.Val("signatures").([]any); ok {
				for _, x := range arr {
					if s, ok := x.(string); ok && s != "" {
						sigs = append(sigs, s)
					}
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(jsonx.Marshal(goThinkingLedger.entries(sigs)))
}

// ---- contextLimits.ts: what a stream error says about the window ----------

// isContextWindowError is contextLimits.ts isContextWindowError.
func isContextWindowError(message string) bool {
	m := jsToLowerASCII(message)
	for _, s := range []string{"exceeds the context window", "exceeds the available context", "context window", "context_length_exceeded",
		"maximum context length", "too many tokens", "prompt is too long", "exceeds the model",
		"已超过该模型", "超过上下文", "上下文超限"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// jsToLowerASCII is String.prototype.toLowerCase as far as the needles
// above can tell: Go lowers U+0130 to a bare "i", JS to "i\u0307", which
// never continues an ASCII needle.
func jsToLowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\u0130' {
			return r
		}
		return unicode.ToLower(r)
	}, s)
}

var rejectedTokenPatterns = func() []*lazyre.Regexp {
	const ws = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	return []*lazyre.Regexp{
		lazyre.New(`(?i)input` + ws + `+([\d,]{4,})` + ws + `+tokens`),
		lazyre.New(`(?i)([\d,]{4,})` + ws + `+tokens?\)?` + ws + `*(?:>|exceeds|exceed)`),
		lazyre.New(`(?i)(?:requested|resulted in)` + ws + `+([\d,]{4,})` + ws + `+tokens`),
		lazyre.New(`(?i)your input[^.]*?([\d,]{5,})`),
		lazyre.New(`(?i)(?:上下文约|约)` + ws + `*([\d,]{4,})` + ws + `*tokens?`),
	}
}()

// parseRejectedTokens is contextLimits.ts parseRejectedTokens (0: none).
// JS's /i without u does not fold U+212A or U+017F into k / s; Go's (?i)
// does, so those letters are blanked first (they match only [^.] either way).
func parseRejectedTokens(message string) float64 {
	text := strings.Map(func(r rune) rune {
		if r == '\u212a' || r == '\u017f' {
			return 0
		}
		return r
	}, message)
	for _, re := range rejectedTokenPatterns {
		m := re.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
		if err == nil && !math.IsInf(n, 0) && n > 1000 {
			return n
		}
		// JS: a match whose number fails stops nothing; the next pattern runs.
	}
	return 0
}

// streamRejection is the onError half of recordStreamError: a context-window
// error's size (0: none). Node records it from the turn's finish frame
// (TurnFinishRequest.ContextRejection) before anything reads the ledger again.
func streamRejection(message string) float64 {
	if !isContextWindowError(message) {
		return 0
	}
	return parseRejectedTokens(message)
}

// noteContextRejection keeps the turn's smallest rejection for its finish:
// recordRejection keeps the smallest, so one is all Node needs.
func (t *turn) noteContextRejection(rejected float64) {
	if rejected <= 0 {
		return
	}
	if t.nodeLess() {
		// No finish frame reaches a Node: recordRejection in Go, at onError
		// as streamTurn's was.
		t.recordRejectionLocal(rejected)
		return
	}
	t.presendMu.Lock()
	if t.contextRejection == 0 || rejected < t.contextRejection {
		t.contextRejection = rejected
	}
	t.presendMu.Unlock()
}

func (t *turn) takeContextRejection() float64 {
	t.presendMu.Lock()
	defer t.presendMu.Unlock()
	r := t.contextRejection
	t.contextRejection = 0
	return r
}

// systemHash is the hash a step's thinking blocks bind to: Go's (R5), else
// hashSystemPrompt of the prompt Node prepared, as recordStepSignatures did.
func (t *turn) systemHash() string {
	if t.p.SystemHashInGo != "" {
		return t.p.SystemHashInGo
	}
	return hashSystemPrompt(t.p.SystemPrompt)
}

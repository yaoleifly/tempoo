package turns

// G7 (c), part 2 (PLAN.md "G7 (c)"): the retry shell's decisions built in
// Go. Lifecycle slice D1 moved the shell's counts, budget and backoff to Go;
// Node still classified the rethrown error (GoRetryHost.classify: the
// branch, the provider's Retry-After, the [RETRY] log's error type) and
// built the give-up's generation_error. Go now builds both from the error
// it sent and compares them:
//
//   - the branch: with Node's finish answer (`[GoRetry] thread …: retry
//     agrees with Go` / `[GoRetry] mismatch retry, …`); an agreeing answer
//     is run from Go's values;
//   - the give-up's generation_error: sent with the giveup step; Node
//     compares it with its own and broadcasts Go's when they agree
//     (`[GoRetry] … giveup generation_error agrees with Go`, else
//     `[GoRetry] mismatch giveup generation_error`, Node's sent);
//   - the settle's follow-up model (settle.go): with Node's answer.
//
// Kill switch ALMA_NODE_GEN_RETRY_SHELL=1 (or ALMA_NODE_GEN_OWNER=1 /
// ALMA_NODE_GEN_REGISTRY=1): no build, Node's values alone.

import (
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// retryShellInGo: G7 (c) part 2 is on.
func retryShellInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_RETRY_SHELL") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// retryBranch is GoRetryHost.classify's answer (Kind "" = null: Node's shell).
type retryBranch struct {
	Kind         string
	RetryAfterMs *float64
	ErrorType    string
	IsTimeout    bool
}

// classifyRetry is server.ts goRetryHost().classify for the error Go sent,
// as finalizeTurnError rethrows it (LLM_EMPTY_STREAM, the inactivity
// timeout and a retryable error go out as they came; everything else is
// Node's shell). now is Date.now() for an HTTP-date Retry-After.
func classifyRetry(e *nodebridge.TurnError, now time.Time) retryBranch {
	if e == nil {
		return retryBranch{}
	}
	if e.Message == "LLM_EMPTY_STREAM" {
		return retryBranch{Kind: nodebridge.RetryEmpty}
	}
	ok, ra := isRetryableTurnErrorAt(e, now)
	if !ok {
		return retryBranch{}
	}
	isTimeout := e.Message == "STREAM_INACTIVITY_TIMEOUT"
	b := retryBranch{Kind: nodebridge.RetryRetryable, IsTimeout: isTimeout, RetryAfterMs: ra}
	if isTimeout {
		b.ErrorType = "stream inactivity timeout"
	} else {
		// msg.slice(0, 80); a high surrogate it leaves alone reaches Go
		// (encoding/json) from Node as U+FFFD.
		head, hi := jsCut16(e.Message, 80)
		if hi != 0 {
			head += "\uFFFD"
		}
		b.ErrorType = "retryable error (" + head + ")"
	}
	return b
}

var http499RE = lazyre.New(`(?i)\b(?:http|status(?:\s+code)?)\s*:?\s*499\b|\b499\s+(?:client\s+closed|canceled|cancelled)`)

// isRetryableTurnError is server.ts isRetryableError on the deserialized
// error (IMAGE_INPUT_REJECTED / THINKING_BINDING_REJECTED are Node's own
// rethrows, never Go's message).
func isRetryableTurnError(e *nodebridge.TurnError) bool {
	ok, _ := isRetryableTurnErrorAt(e, time.Now())
	return ok
}

func isRetryableTurnErrorAt(e *nodebridge.TurnError, now time.Time) (bool, *float64) {
	if e == nil {
		return false, nil
	}
	if e.Name == turnLimitErrorName {
		return false, nil // the person's own cap (runlimits.go)
	}
	msg := e.Message
	if msg == "IMAGE_INPUT_REJECTED" || msg == "THINKING_BINDING_REJECTED" {
		return true, nil
	}
	if fatalProviderError(e) != "" {
		return false, nil
	}
	if !isRetryableTurnErrorMatch(e, msg) {
		return false, nil
	}
	// Provider explicitly asked for a cooldown longer than our outer retry cap
	// (60s): do not retry prematurely inside the cooldown window; fail now so
	// generation_error carries details.resetAt.
	ra := retryAfterMsOf(e, now)
	if ra != nil && *ra > retryAfterCapMs {
		return false, ra
	}
	return true, ra
}

func isRetryableTurnErrorMatch(e *nodebridge.TurnError, msg string) bool {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "429") || strings.Contains(lower, "rate limit"):
		return true
	case strings.Contains(msg, "529") || strings.Contains(lower, "overloaded"):
		return true
	case http499RE.MatchString(msg):
		return true
	case strings.Contains(msg, "500") || strings.Contains(msg, "502") || strings.Contains(msg, "503") || strings.Contains(msg, "504") || strings.Contains(msg, "server_error"):
		return true
	case strings.Contains(msg, "ECONNRESET") || strings.Contains(msg, "ETIMEDOUT") || strings.Contains(msg, "fetch failed") || strings.Contains(msg, "network"):
		return true
	case msg == "STREAM_INACTIVITY_TIMEOUT":
		return true
	case isStreamTermination(e, 0):
		return true
	case strings.Contains(lower, "floating point nan") || strings.Contains(lower, "not-a-number"):
		return true
	}
	for _, r := range errChain(e) {
		switch r.StatusCode {
		case 429, 499, 529, 500, 502, 503, 504:
			return true
		}
	}
	return false
}

// stream-termination.ts.
var (
	streamTerminationMessages = []string{"terminated", "other side closed", "socket hang up", "premature close"}
	streamTerminationCodes    = map[string]bool{"UND_ERR_SOCKET": true, "ECONNRESET": true, "EPIPE": true, "ERR_STREAM_PREMATURE_CLOSE": true}
)

func isStreamTermination(e *nodebridge.TurnError, depth int) bool {
	if e == nil || depth > 4 {
		return false
	}
	lower := strings.ToLower(jsonx.TrimJS(e.Message))
	for _, m := range streamTerminationMessages {
		if strings.Contains(lower, m) {
			return true
		}
	}
	if streamTerminationCodes[e.Code] {
		return true
	}
	return isStreamTermination(e.Cause, depth+1)
}

// retry-classify.ts.
var (
	usageLimitRE = lazyre.New(`(?i)usage limit|usage_limit|hit your (?:(?:weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit|\d+-hour limit\b|weekly limit\b|insufficient_quota|exceeded your current quota|quota (?:has been )?exceeded|out of credits|credit balance is too low|insufficient (?:balance|credits?)|billing hard limit|余额不足|额度已用完|用量已达上限`)
	unreachRE    = lazyre.New(`(?i)\bECONNREFUSED\b|\bENOTFOUND\b|connect: connection refused|: no such host\b`)
	nanRE        = lazyre.New(`(?i)floating point nan|not-a-number`)
)

// errChain is retry-classify.ts chain: the error and what it wraps
// (lastError, cause, originalError), breadth first, once each, at most 16.
func errChain(e *nodebridge.TurnError) []*nodebridge.TurnError {
	var out []*nodebridge.TurnError
	seen := map[*nodebridge.TurnError]bool{}
	queue := []*nodebridge.TurnError{e}
	for len(queue) > 0 && len(out) < 16 {
		r := queue[0]
		queue = queue[1:]
		if r == nil || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
		queue = append(queue, r.LastError, r.Cause, r.OriginalError)
	}
	return out
}

// fatalProviderError is retry-classify.ts's ("" = null).
func fatalProviderError(e *nodebridge.TurnError) string {
	links := errChain(e)
	var text strings.Builder
	for _, r := range links {
		if r.Code == "ECONNREFUSED" || r.Code == "ENOTFOUND" {
			return "unreachable"
		}
		if r.Cause != nil && (r.Cause.Code == "ECONNREFUSED" || r.Cause.Code == "ENOTFOUND") {
			return "unreachable"
		}
		text.WriteString(r.Message + "\n")
		if r.ResponseBody != "" {
			text.WriteString(r.ResponseBody + "\n")
		}
	}
	t := text.String()
	if unreachRE.MatchString(t) {
		return "unreachable"
	}
	if usageLimitRE.MatchString(t) {
		return "usage-limit"
	}
	if nanRE.MatchString(t) {
		return ""
	}
	for _, r := range links {
		if s := r.StatusCode; s != 0 && s >= 400 && s < 500 && s != 408 && s != 409 && s != 429 && s != 499 {
			return "client"
		}
	}
	return ""
}

// jsDateParse covers the Date.parse forms a provider header carries: ISO
// 8601 and the HTTP date.
func jsDateParse(s string) (float64, bool) {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04:05.000"} {
		if t, err := time.Parse(f, s); err == nil {
			return float64(t.UnixMilli()), true
		}
	}
	if t, err := http.ParseTime(s); err == nil {
		return float64(t.UnixMilli()), true
	}
	return 0, false
}

func retryAfterHeader(headers map[string]string, lowerName string) (string, bool) {
	if len(headers) == 0 {
		return "", false
	}
	var matchKey, matchVal string
	var multi []string
	for k, v := range headers {
		if !strings.EqualFold(k, lowerName) {
			continue
		}
		t := jsonx.TrimJS(v)
		if t == "" {
			continue
		}
		if matchKey == "" {
			matchKey, matchVal = k, t
		} else {
			if multi == nil {
				multi = []string{matchKey}
			}
			multi = append(multi, k)
		}
	}
	if multi != nil {
		sort.Strings(multi)
		return jsonx.TrimJS(headers[multi[0]]), true
	}
	return matchVal, matchKey != ""
}

// retryAfterMsOf is retry-classify.ts getRetryAfterMs on the deserialized
// error, walking errChain (LastError, Cause, OriginalError).
func retryAfterMsOf(e *nodebridge.TurnError, now time.Time) *float64 {
	for _, r := range errChain(e) {
		if len(r.ResponseHeaders) == 0 {
			continue
		}
		if rawMs, ok := retryAfterHeader(r.ResponseHeaders, "retry-after-ms"); ok {
			if ms, ok := finiteNum(rawMs); ok {
				v := math.Max(0, ms)
				return &v
			}
		}
		if raw, ok := retryAfterHeader(r.ResponseHeaders, "retry-after"); ok {
			if secs, ok := finiteNum(raw); ok {
				v := math.Max(0, secs*1000)
				return &v
			}
			if ms, ok := jsDateParse(raw); ok {
				v := math.Max(0, ms-float64(now.UnixMilli()))
				return &v
			}
		}
	}
	return nil
}

// checkRetryBranch compares Go's branch for the error the finish sent with
// Node's answer, and runs an agreeing answer from Go's values.
func (t *turn) checkRetryBranch(terr *nodebridge.TurnError, resp *nodebridge.TurnFinishResponse) {
	if !retryShellInGo() || terr == nil || resp == nil || resp.Stopped || resp.Aborted || (resp.Retry == "" && !resp.Adopted) {
		return
	}
	g := classifyRetry(terr, time.Now())
	tid := t.p.ThreadID
	if resp.Adopted {
		// Node's shell took it: a kind Go does not retry, or a turn Node
		// could not start again from Go.
		if g.Kind == "" {
			log.Printf("[GoRetry] thread %s: retry agrees with Go (Node's shell)", tid)
		} else {
			log.Printf("[GoRetry] thread %s: retry not compared (Node's shell adopted a %s branch)", tid, g.Kind)
		}
		return
	}
	same := g.Kind == resp.Retry && g.ErrorType == resp.ErrorType && g.IsTimeout == resp.IsTimeout
	switch {
	case !same:
	case (g.RetryAfterMs == nil) != (resp.RetryAfterMs == nil):
		same = false
	case g.RetryAfterMs != nil && math.Abs(*g.RetryAfterMs-*resp.RetryAfterMs) > 5000:
		// An HTTP-date Retry-After reads each side's clock.
		same = false
	}
	if !same {
		log.Printf("[GoRetry] mismatch retry, thread %s: go %s %q timeout=%v after=%s, node %s %q timeout=%v after=%s", tid,
			g.Kind, g.ErrorType, g.IsTimeout, msPtr(g.RetryAfterMs), resp.Retry, resp.ErrorType, resp.IsTimeout, msPtr(resp.RetryAfterMs))
		return
	}
	log.Printf("[GoRetry] thread %s: retry agrees with Go", tid)
	resp.ErrorType, resp.IsTimeout, resp.RetryAfterMs = g.ErrorType, g.IsTimeout, g.RetryAfterMs
	t.giveUpErr = terr
}

func msPtr(v *float64) string {
	if v == nil {
		return "null"
	}
	return jsMs(*v)
}

// modelString is the turn's model as Node's TurnContext holds it: the
// frame's, for a send Go entered; else prepare's provider and model ids.
func modelString(p *nodebridge.TurnPrepareResponse) string {
	if p.GoEntered != nil && p.GoEntered.Model != "" {
		return p.GoEntered.Model
	}
	return p.ProviderID + ":" + p.ModelID
}

// describeStreamTimeout is server.ts's.
func describeStreamTimeout(e *nodebridge.TurnError) string {
	if e.Name == "StreamInactivityTimeoutError" && e.ThresholdMs != nil {
		secs := jsMs(math.Floor(*e.ThresholdMs/1000 + 0.5))
		if e.DuringTool != nil && *e.DuringTool {
			return "a tool produced no output for " + secs + "s"
		}
		return "the provider sent no data for " + secs + "s"
	}
	return "the provider stopped sending data"
}

// giveUpPayload is goRetryHost().giveUp's generation_error (nil: not built
// in Go, why says so).
func giveUpPayload(p *nodebridge.TurnPrepareResponse, e *nodebridge.TurnError, kind string, streak int) (*jsonx.Object, string) {
	if e == nil {
		return nil, "no error"
	}
	if p.GoEntered == nil {
		return nil, "not a send Go entered"
	}
	o := jsonx.NewObject()
	o.Set("threadId", p.ThreadID)
	o.Set("model", modelString(p))
	switch {
	case kind == nodebridge.RetryEmpty:
		o.Set("error", "LLM returned empty response after multiple retries. Please try again.")
	case e.Message == "STREAM_INACTIVITY_TIMEOUT":
		o.Set("error", "Stream timed out after "+strconv.Itoa(streak)+" attempts: "+describeStreamTimeout(e)+". The AI provider may be slow or experiencing issues; the idle timeout is adjustable in Settings → Network.")
	default:
		o.Set("error", "Generation failed after "+strconv.Itoa(streak)+" retries: "+e.Message)
		src := e
		if e.OriginalError != nil {
			src = e.OriginalError
		}
		o.Set("details", publicGenerationError(src, time.Now()))
	}
	f := p.GoEntered
	if f.HasSource {
		o.Set("source", f.Source)
	}
	if f.HasCronRunID {
		o.Set("cronRunId", f.CronRunID)
	}
	if f.HasCronAttemptID {
		o.Set("cronAttemptId", f.CronAttemptID)
	}
	return o, ""
}

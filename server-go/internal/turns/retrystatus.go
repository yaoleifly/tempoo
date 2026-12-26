package turns

// Live retry visibility (Discord: xiaoyumuxi): when an upstream LLM request
// fails with a retryable error (HTTP 499, 500, 502, 503, 504, 429, network
// drop, stream inactivity timeout, empty stream), broadcast a `generation_retry`
// frame BEFORE sleeping through the backoff delay so Desktop, iOS and Android
// replace the silent "Thinking..." indicator immediately with the status code,
// concise reason, countdown and attempt counter.

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const (
	retryLayerRequest = "request"
	retryLayerTurn    = "turn"
	maxRetryMsgRunes  = 120
)

var (
	retryRedactBearerRE = lazyre.New(`(?i)\bbearer\s+[A-Za-z0-9._\-/+]{8,}`)
	retryRedactKeyRE    = lazyre.New(`\bsk-[A-Za-z0-9_\-]{12,}`)
	retryWrapPrefixRE   = lazyre.New(`(?i)^(?:(?:AI_RetryError|RetryError):\s*)?Failed after \d+ attempts(?: with non-retryable error)?\.?\s*(?:Last error:\s*)?`)
	retryErrPrefixRE    = lazyre.New(`^(?:AI_APICallError|APICallError|Error):\s*`)
	retryHTMLTitleRE    = lazyre.New(`(?is)<title[^>]*>([^<]*)</title>`)
	retryHTMLTagRE      = lazyre.New(`(?s)<[^>]+>`)
	retryStatusCodeRE   = lazyre.New(`(?i)\b(?:http|status(?:\s+code)?)\s*:?\s*(408|409|429|499|5\d{2})\b|\b(408|409|429|499|500|502|503|504|529)\s+(?:client\s+closed|canceled|cancelled|internal\s+server|bad\s+gateway|service\s+unavailable|gateway\s+time|too\s+many\s+requests|overloaded|request\s+timeout)`)
	retryOuterWrapRE    = lazyre.New(`^retryable error \((.+)\)$`)
	retrySpacesRE       = lazyre.New(`\s+`)
)

// retryStatusPayload builds the wire payload for a `generation_retry` broadcast.
func retryStatusPayload(threadID string, attempt, maxAttempts, statusCode int, message string, retryInMs int64, now time.Time, layer string) *jsonx.Object {
	if retryInMs < 0 {
		retryInMs = 0
	}
	o := jsonx.NewObject()
	o.Set("threadId", threadID)
	o.Set("attempt", attempt)
	o.Set("maxAttempts", maxAttempts)
	if statusCode > 0 {
		o.Set("statusCode", statusCode)
	}
	if clean := sanitizeRetryMessage(message); clean != "" {
		o.Set("message", clean)
	}
	o.Set("retryInMs", retryInMs)
	o.Set("retryAtMs", now.UnixMilli()+retryInMs)
	if layer != "" {
		o.Set("layer", layer)
	}
	return o
}

// retryClearPayload builds the clear frame for `generation_retry`.
func retryClearPayload(threadID string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("threadId", threadID)
	o.Set("clear", true)
	return o
}

// sanitizeRetryMessage turns a raw provider or transport error string into a
// concise, single-line, secret-redacted description suitable for the inline
// retry indicator.
func sanitizeRetryMessage(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip outer SDK / retry wrappers (possibly nested).
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(retryWrapPrefixRE.ReplaceAllString(s, ""))
		next = strings.TrimSpace(retryErrPrefixRE.ReplaceAllString(next, ""))
		if next == s {
			break
		}
		s = next
	}
	// Collapse HTML gateway error pages (Cloudflare / Nginx 502/504/499).
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") || (strings.Contains(lower, "<html") && strings.Contains(lower, "</html>")) {
		if m := retryHTMLTitleRE.FindStringSubmatch(s); len(m) > 1 {
			s = strings.TrimSpace(m[1])
		} else {
			s = strings.TrimSpace(retryHTMLTagRE.ReplaceAllString(s, " "))
		}
	}
	s = redactSecrets(s)
	s = retryRedactBearerRE.ReplaceAllString(s, "Bearer [REDACTED]")
	s = retryRedactKeyRE.ReplaceAllString(s, "[REDACTED]")
	s = strings.TrimSpace(retrySpacesRE.ReplaceAllString(s, " "))
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > maxRetryMsgRunes {
		s = strings.TrimSpace(string(runes[:maxRetryMsgRunes-1])) + "…"
	}
	return s
}

func statusCodeFromText(s string) int {
	m := retryStatusCodeRE.FindStringSubmatch(s)
	for i := 1; i < len(m); i++ {
		if m[i] != "" {
			if n, err := strconv.Atoi(m[i]); err == nil {
				return n
			}
		}
	}
	return 0
}

// retryErrorInfo extracts statusCode and a concise human-readable reason from
// an inner SDK retry error (ai.RetryEvent.Error).
func retryErrorInfo(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var apiErr *provider.APICallError
	if errors.As(err, &apiErr) && apiErr != nil {
		code := apiErr.StatusCode
		var msg string
		if body := strings.TrimSpace(apiErr.ResponseBody); body != "" {
			if pv, perr := jsonx.Parse([]byte(body)); perr == nil {
				pe := parseProviderError(pv, 0)
				if pe.hasMsg && strings.TrimSpace(pe.message) != "" {
					msg = pe.message
				}
			}
		}
		if msg == "" {
			msg = apiErr.Message
		}
		if code == 0 {
			code = statusCodeFromText(msg)
		}
		return code, sanitizeRetryMessage(msg)
	}
	msg := sanitizeRetryMessage(err.Error())
	return statusCodeFromText(msg), msg
}

// retryTurnErrorInfo extracts statusCode and a concise reason from an outer
// turn-level retry failure (localretry.go / retry.go).
func retryTurnErrorInfo(e *nodebridge.TurnError, kind, fallbackErrorType string) (int, string) {
	if kind == nodebridge.RetryEmpty || (e != nil && e.Message == "LLM_EMPTY_STREAM") {
		return 0, "Empty response"
	}
	if e != nil {
		if e.Message == "STREAM_INACTIVITY_TIMEOUT" {
			return 0, sanitizeRetryMessage("Stream timed out (" + describeStreamTimeout(e) + ")")
		}
		var code int
		var providerMsg, fallbackMsg string
		for _, r := range errChain(e) {
			if code == 0 && r.StatusCode != 0 {
				code = r.StatusCode
			}
			if providerMsg == "" && strings.TrimSpace(r.ResponseBody) != "" {
				if pv, err := jsonx.Parse([]byte(r.ResponseBody)); err == nil {
					pe := parseProviderError(pv, 0)
					if pe.hasMsg && strings.TrimSpace(pe.message) != "" {
						providerMsg = pe.message
					}
				}
			}
			if fallbackMsg == "" {
				if m := sanitizeRetryMessage(r.Message); m != "" {
					fallbackMsg = m
				}
			}
		}
		msg := sanitizeRetryMessage(providerMsg)
		if msg == "" {
			msg = fallbackMsg
		}
		if code == 0 {
			code = statusCodeFromText(msg)
			if code == 0 {
				code = statusCodeFromText(e.Message)
			}
		}
		return code, msg
	}
	if fallbackErrorType != "" {
		raw := strings.TrimSpace(fallbackErrorType)
		if m := retryOuterWrapRE.FindStringSubmatch(raw); len(m) > 1 {
			raw = m[1]
		}
		msg := sanitizeRetryMessage(raw)
		return statusCodeFromText(msg), msg
	}
	return 0, ""
}

func isRetryClearingChunk(p ai.StreamPart) bool {
	switch p.Type {
	case "text-delta", "reasoning-delta":
		return p.Text != ""
	case "tool-input-start", "tool-input-delta", "tool-call", "file", "reasoning-file":
		return true
	}
	return false
}

func hasStreamingOutputForRetryClear(parts []ai.UIMessagePart) bool {
	for i := range parts {
		p := &parts[i]
		switch {
		case p.Type == "text" || p.Type == "output_text" || p.Type == "reasoning":
			if strings.TrimSpace(p.Text) != "" {
				return true
			}
		case strings.HasPrefix(p.Type, "tool-") || p.Type == "dynamic-tool":
			return true
		case p.Type == "file" || p.Type == "image" || p.Type == "output_image":
			return true
		}
	}
	return false
}

func (r *Runner) broadcastRetryStatus(threadID string, payload *jsonx.Object) {
	if r == nil || r.Threads == nil || threadID == "" || payload == nil {
		return
	}
	bctx, cancel := context.WithTimeout(context.Background(), broadcastTimeout)
	defer cancel()
	if err := r.Threads.Broadcast(bctx, "generation_retry", payload, nil); err != nil {
		log.Printf("[turns] thread %s: generation_retry broadcast: %v", threadID, err)
	}
}

func (t *turn) clearRetryStatus() {
	if !t.retryShown.CompareAndSwap(true, false) {
		return
	}
	t.r.broadcastRetryStatus(t.p.ThreadID, retryClearPayload(t.p.ThreadID))
}

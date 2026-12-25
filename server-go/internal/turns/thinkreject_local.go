package turns

// G282 (PLAN.md): the thinking-binding retry of a Node-less turn. Anthropic
// refuses a replayed thinking block whose prefix changed ("Invalid signature
// in thinking block"); Node's finalizeTurnError (and finalizeTurn's captured
// stream error) then marks the blocks the error named, and every one after
// them, stale in the thinking ledger and throws THINKING_BINDING_REJECTED:
// the retry shell's backoff runs the next attempt, whose prepareStep drops
// them (dropUnboundThinking). Twice per generation at most.
//
// Kill switch ALMA_NODE_LOCAL_THINKING_REJECT=1: the error ends the turn as
// before.

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func localThinkingRejectOn() bool {
	return os.Getenv("ALMA_NODE_LOCAL_THINKING_REJECT") != "1"
}

var (
	thinkingBindingRE = lazyre.New(`(?i)invalid signature in thinking block|bound to a different conversation|block_binding`)
	blockCoordinateRE = lazyre.New(`messages\.(\d+)\.content\.(\d+)`)
)

// isThinkingBindingRejection is thinkingBinding.ts's.
func isThinkingBindingRejection(text string) bool { return thinkingBindingRE.MatchString(text) }

// anthropicMessageStarts is thinkingBinding.ts's: the index of the first
// message of each Anthropic wire message (consecutive assistant messages
// merge, so do user and tool ones; system messages are not counted).
func anthropicMessageStarts(msgs []ai.ModelMessage) []int {
	var starts []int
	current := ""
	for i, m := range msgs {
		if m.Role == "system" {
			continue
		}
		block := "user"
		if m.Role == "assistant" {
			block = "assistant"
		}
		if block != current {
			starts = append(starts, i)
			current = block
		}
	}
	return starts
}

func signaturesOfMessage(m ai.ModelMessage) []string {
	if m.Role != "assistant" || m.Parts == nil {
		return nil
	}
	var out []string
	for _, p := range m.Parts {
		if s := modelPartSignature(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// signaturesRejectedBy is thinkingBinding.ts's: the signatures at and after
// the coordinate the provider named (all of them when it named none).
func signaturesRejectedBy(msgs []ai.ModelMessage, errorText string) []string {
	from := 0
	if m := blockCoordinateRE.FindStringSubmatch(errorText); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			if starts := anthropicMessageStarts(msgs); n < len(starts) {
				from = starts[n]
			}
		}
	}
	return signaturesInModelMessages(msgs[from:])
}

// signaturesInModelMessages is thinkingBinding.ts's.
func signaturesInModelMessages(msgs []ai.ModelMessage) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, signaturesOfMessage(m)...)
	}
	return out
}

// thinkingRejected is thinkingBindingRejectionError: the provider refused
// a stale thinking block the last request replayed. The blocks are marked
// stale in Go's ledger, which the next attempt's prepareStep reads.
func (t *turn) thinkingRejected(e *nodebridge.TurnError) bool {
	if e == nil || !localThinkingRejectOn() || !t.localRetryOn() || !TraceInGoEnabled() {
		return false
	}
	text := providerErrorText(e)
	t.mu.Lock()
	sent := t.lastSent
	tries := t.retryState.ThinkingRetries
	t.mu.Unlock()
	if !isThinkingBindingRejection(text) || tries >= 2 || sent == nil {
		return false
	}
	rejected := signaturesRejectedBy(sent, text)
	if len(rejected) == 0 {
		rejected = signaturesInModelMessages(sent)
	}
	if len(rejected) == 0 {
		return false
	}
	t.mu.Lock()
	t.retryState.ThinkingRetries++
	t.mu.Unlock()
	goThinkingLedger.invalidate(rejected)
	log.Printf("[ThinkingBinding] %s refused %d stale thinking block(s); retrying without them", modelString(t.p), len(rejected))
	return true
}

// thinkingRejectedRetry hands THINKING_BINDING_REJECTED to the retry shell.
func (t *turn) thinkingRejectedRetry(ctx context.Context, storageID string, resp *nodebridge.TurnFinishResponse) {
	sentinel := &nodebridge.TurnError{Name: "Error", Message: "THINKING_BINDING_REJECTED"}
	t.localShell(ctx, storageID, sentinel, classifyRetry(sentinel, time.Now()), resp)
}

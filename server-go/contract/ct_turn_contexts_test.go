//go:build contract

package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

var (
	tcNow    = regexp.MustCompile(`Authoritative Local DateTime: [^)]*\)`)
	tcSentAt = regexp.MustCompile(`\[Message sent-at: [^\]]*\]`)
	// The fatigue section reads the local hour (fatigueService.ts timeFatigue:
	// +8 after lunch, +15/+30 at night, which also changes its level).
	// Its level stands in every message, the rules of the level in a once block.
	tcFatigue      = regexp.MustCompile(`\\n\\nFATIGUE [^(]*\(fatigue: [^)]*\)\.?`)
	tcFatigueRules = regexp.MustCompile(`(\\u003cfatigue_rules\\u003e).*?(\\n\\u003c/fatigue_rules\\u003e)`)
)

// go-bridge(turncontexts), request build R1: the turn contexts a request
// carries (electron/turnContext.ts placeTurnContexts and its save; Go's
// turns/turncontexts.go for a Go turn in go mode). One thread with a file
// memory: a first turn (fresh context with the file memory), a second (the
// first turn's saved context replayed, the file memory not repeated), a
// retry of the second after the file memory changed (its saved context
// kept, not the fresh one) and a third turn (every earlier context replayed,
// the new file memory in the fresh one). The golden keeps each request's
// user messages (contexts normalised for the clock, the sent-at headers, the
// home and the tag) and whether each earlier user message is byte-identical
// to the request that first sent it.
//
//	CT_UPDATE_GOLDEN=1 CT_RUN='TestCtTurnContexts$' sh server-go/scripts/contract.sh node
//	CT_RUN='TestCtTurnContexts$' sh server-go/scripts/contract.sh go
func TestCtTurnContexts(t *testing.T) {
	inGo := b24Turns() && os.Getenv("ALMA_NODE_GEN_TURN_CONTEXTS") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
	placedInGo := func() int { return strings.Count(b24Log(t), "turn contexts placed in Go") }
	c := newClient(t)
	home := ctSandboxHome(t, c)
	cfg := filepath.Join(home, ".config", "alma")
	// Without an embedding model Go recalls memories by their words, Node none:
	// what an earlier turn said would stand in one golden and not in the other.
	ctPatchSettingsUndo(t, c, map[string]any{"memory": map[string]any{"enabled": false}})
	tag := uniq("ct-tctx")
	today := time.Now().Format("2006-01-02")
	ctPut(t, filepath.Join(cfg, "MEMORY.md"), "memory v1 "+tag)

	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "anthropic", nil, nil)
	llm.On(func(r *mockllm.Request) bool { return r.IsGeneration() && strings.Contains(r.LastUserText(), tag) },
		mockllm.Reply{Text: "ok " + tag})
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ws := wsDial(t, "/ws/threads")

	norm := func(s string) string {
		s = strings.ReplaceAll(s, tag, "<tag>")
		s = strings.ReplaceAll(s, tid, "<thread>") // THREAD ID in the turn's context (bb9d19a15)
		s = strings.ReplaceAll(s, home, "<home>")
		s = strings.ReplaceAll(s, today, "<today>")
		s = tcNow.ReplaceAllString(s, "Authoritative Local DateTime: <now>)")
		s = tcFatigue.ReplaceAllLiteralString(s, `\n\nFATIGUE <hour>`)
		s = tcFatigueRules.ReplaceAllString(s, `$1<hour>$2`)
		return tcSentAt.ReplaceAllString(s, "[Message sent-at: <t>]")
	}
	// userMsgs: the request's user messages, as sent and without cache markers.
	userMsgs := func(r *mockllm.Request) (out, bare []string) {
		msgs, _ := r.JSON["messages"].([]any)
		for _, m := range msgs {
			if dig(m, "role") == "user" {
				out = append(out, string(mustJSON(dig(m, "content"))))
				// The cache markers move to the newest messages; the rest must not.
				if parts, ok := dig(m, "content").([]any); ok {
					for _, p := range parts {
						if pm, ok := p.(map[string]any); ok {
							delete(pm, "cache_control")
						}
					}
				}
				bare = append(bare, string(mustJSON(dig(m, "content"))))
			}
		}
		return out, bare
	}
	var lines []string
	var firstSent []string // each user message as the request that first sent it carried it
	step := func(label string, send func() int) {
		t.Helper()
		before := len(llm.RequestsOf(mockllm.KindAnthropic))
		placed := placedInGo()
		mark := send()
		evs := turnEvents(t, ws, mark, tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: did not complete; types %v", label, evTypes(evs))
		}
		var req *mockllm.Request
		reqs := llm.RequestsOf(mockllm.KindAnthropic)
		for i := before; i < len(reqs); i++ {
			r := &reqs[i]
			// The turn's own request carries the longest system prompt (not a title's).
			if r.IsGeneration() && strings.Contains(r.LastUserText(), tag) && r.JSON["system"] != nil &&
				(req == nil || len(fmt.Sprint(r.JSON["system"])) > len(fmt.Sprint(req.JSON["system"]))) {
				req = r
			}
		}
		if req == nil {
			t.Fatalf("%s: no generation request", label)
		}
		if got := placedInGo() - placed; b24HasLog(t) && inGo && got == 0 {
			t.Fatalf("%s: Go did not place the turn contexts", label)
		} else if !inGo && got != 0 {
			t.Fatalf("%s: Go placed the turn contexts (%d)", label, got)
		}
		users, bare := userMsgs(req)
		lines = append(lines, fmt.Sprintf("%s: %d user message(s)", label, len(users)))
		for i, u := range users {
			same := "first sent here"
			if i < len(firstSent) {
				same = fmt.Sprintf("identical to its first request, cache markers aside: %t", bare[i] == firstSent[i])
			} else {
				firstSent = append(firstSent, bare[i])
			}
			lines = append(lines, fmt.Sprintf("  user %d (%s): %s", i+1, same, norm(u)))
		}
	}

	step("turn 1", func() int { return generate(t, ws, tid, model, "one "+tag) })
	step("turn 2", func() int { return generate(t, ws, tid, model, "two "+tag) })
	ctPut(t, filepath.Join(cfg, "MEMORY.md"), "memory v2 "+tag)
	ids, rows := tfRows(t, c, tid)
	retryOf := ""
	for i := len(ids) - 1; i >= 0 && retryOf == ""; i-- {
		if str(dig(rows[ids[i]], "message", "role")) == "assistant" {
			retryOf = ids[i]
		}
	}
	step("retry of turn 2", func() int {
		return tfSend(ws, "generate_response", map[string]any{"threadId": tid, "model": model, "enabledMCPServerIds": []any{}, "retryOfMessageId": retryOf})
	})
	step("turn 3", func() int { return generate(t, ws, tid, model, "three "+tag) })
	goldenCompare(t, "turn-contexts.golden.txt", lines)
}

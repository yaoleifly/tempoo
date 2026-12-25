package hermes

// Port of stream-json-recovery.ts createStreamJsonRecoveryTransform
// (@ai-sdk-tool/parser 5.1.4): a text block that starts like a bare tool
// call payload (a JSON object, an array of calls, a recoverable fence, a
// leaked call tag) is held until the block ends, then re-emitted as tool
// calls when it resolves to known tools, or flushed as text.

import (
	"strings"

	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const maxHeldBlockLength = 1e4

var recoverableFenceRe = lazyre.New("(?i)^```(?:json|ya?ml|xml)?[\\t\\n\\v\\f\\r \\x{a0}\\x{1680}\\x{2000}-\\x{200a}\\x{2028}\\x{2029}\\x{202f}\\x{205f}\\x{3000}\\x{feff}]*(?:\\n|$)")

var recoverableQwenCallTags = []string{"call", "function", "tool", "invoke"}

func fenceStillViable(leading string) bool {
	if polUtf16Len(leading) < 3 {
		return strings.HasPrefix("```", leading)
	}
	if !strings.HasPrefix(leading, "```") {
		return false
	}
	nl := strings.IndexByte(leading, '\n')
	if nl == -1 {
		return recoverableFenceRe.MatchString(leading+"\n") || polUtf16Len(leading) < 12
	}
	return recoverableFenceRe.MatchString(leading[:nl+1])
}

func recoverableTagStillViable(leading string) bool {
	lower := jsToLowerCase(leading)
	if strings.HasPrefix(toolCallStart, lower) || strings.HasPrefix(lower, toolCallStart) {
		return true
	}
	for _, tagName := range recoverableQwenCallTags {
		tagStart := "<" + tagName
		if strings.HasPrefix(tagStart, lower) {
			return true
		}
		if !strings.HasPrefix(lower, tagStart) {
			continue
		}
		if len(lower) == len(tagStart) {
			return true
		}
		next := lower[len(tagStart)]
		return next == '=' || next == '>' || next == '/' || isJSSpaceAt(lower, len(tagStart))
	}
	return false
}

// jsToLowerCase lowercases like String.prototype.toLowerCase for the
// prefixes compared here (ASCII tags; other characters only need to stay
// non-matching).
func jsToLowerCase(s string) string { return strings.ToLower(s) }

func heldBlockStillViable(content string) bool {
	if polUtf16Len(content) > maxHeldBlockLength {
		return false
	}
	leading := polJsTrimStart(content)
	if leading == "" || strings.HasPrefix(leading, "{") {
		return true
	}
	if strings.HasPrefix(leading, "[") {
		second := polJsTrimStart(leading[1:])
		return second == "" || strings.HasPrefix(second, "{")
	}
	if strings.HasPrefix(leading, "`") {
		return fenceStillViable(leading)
	}
	return recoverableTagStillViable(leading)
}

type heldBlock struct {
	startPart provider.StreamPart
	id        string
	content   string
}

type streamJsonRecovery struct {
	tools []Tool
	held  *heldBlock
	out   []provider.StreamPart
}

func (r *streamJsonRecovery) enqueue(p provider.StreamPart) { r.out = append(r.out, p) }

func (r *streamJsonRecovery) flushHeld(closeBlock bool) {
	if r.held == nil {
		return
	}
	h := r.held
	r.enqueue(h.startPart)
	if h.content != "" {
		r.enqueue(provider.StreamPart{Type: provider.StreamTextDelta, ID: h.id, Delta: h.content})
	}
	if closeBlock {
		r.enqueue(provider.StreamPart{Type: provider.StreamTextEnd, ID: h.id})
	}
	r.held = nil
}

func (r *streamJsonRecovery) emitRecoveredParts(content []recoveredPart) {
	for _, part := range content {
		switch part.Type {
		case "text":
			if part.Text == "" {
				continue
			}
			id := generateId()
			r.enqueue(provider.StreamPart{Type: provider.StreamTextStart, ID: id})
			r.enqueue(provider.StreamPart{Type: provider.StreamTextDelta, ID: id, Delta: part.Text})
			r.enqueue(provider.StreamPart{Type: provider.StreamTextEnd, ID: id})
		case "tool-call":
			r.enqueue(provider.StreamPart{Type: provider.StreamToolInputStart, ID: part.ToolCallID, ToolName: part.ToolName})
			if part.Input != "" {
				r.enqueue(provider.StreamPart{Type: provider.StreamToolInputDelta, ID: part.ToolCallID, Delta: part.Input})
			}
			r.enqueue(provider.StreamPart{Type: provider.StreamToolInputEnd, ID: part.ToolCallID})
			r.enqueue(provider.StreamPart{Type: provider.StreamToolCall, ToolCallID: part.ToolCallID, ToolName: part.ToolName, Input: part.Input})
		}
	}
}

func (r *streamJsonRecovery) resolveHeld(closeBlock bool) {
	if r.held == nil {
		return
	}
	rec := recoverToolCallFromJsonCandidatesWithStatus(r.held.content, r.tools)
	hasToolCall := false
	for _, p := range rec.content {
		if p.Type == "tool-call" {
			hasToolCall = true
			break
		}
	}
	if (rec.kind == "recovered" && hasToolCall) || rec.kind == "dropped-sensitive-candidate" {
		r.held = nil
		r.emitRecoveredParts(rec.content)
		return
	}
	r.flushHeld(closeBlock)
}

// push runs one part through the transform and returns what it emits (the
// slice is reused by the next call).
func (r *streamJsonRecovery) push(part provider.StreamPart) []provider.StreamPart {
	r.out = r.out[:0]
	if len(r.tools) == 0 {
		r.enqueue(part)
		return r.out
	}
	switch {
	case part.Type == provider.StreamTextStart:
		r.flushHeld(false)
		r.held = &heldBlock{startPart: part, id: part.ID}
	case part.Type == provider.StreamTextDelta && r.held != nil && part.ID == r.held.id:
		r.held.content += part.Delta
		if !heldBlockStillViable(r.held.content) {
			r.flushHeld(false)
		}
	case part.Type == provider.StreamTextEnd:
		if r.held != nil && part.ID == r.held.id {
			r.resolveHeld(true)
		} else {
			r.enqueue(part)
		}
	case part.Type == provider.StreamFinish:
		r.resolveHeld(true)
		r.enqueue(part)
	default:
		if r.held != nil {
			r.flushHeld(false)
		}
		r.enqueue(part)
	}
	return r.out
}

// flush is the TransformStream flush at the end of the stream.
func (r *streamJsonRecovery) flush() []provider.StreamPart {
	r.out = r.out[:0]
	if len(r.tools) > 0 {
		r.resolveHeld(true)
	}
	return r.out
}

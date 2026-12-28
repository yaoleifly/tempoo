package compaction

// Old tool outputs cleared at compaction (Discord: kenton): the Go port of
// electron/tool-output-clearing.ts. A compaction clears the tool outputs in
// its kept tail that are older than the newest few: each becomes a one-line
// note, its original goes into the compaction's archive, and the newest
// cleared call's id is kept on the indicator row
// (toolOutputsClearedThrough) so every later request clears the same ones.

import (
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ToolOutputsClearedKey is the indicator row's metadata key.
const ToolOutputsClearedKey = "toolOutputsClearedThrough"

const (
	clearMinChars    = 600
	keepLastResults  = 3
	minSavedTokens   = 8_000
	maxProtectTokens = 40_000
)

// ClearedToolOutputNote is clearedToolOutputNote.
func ClearedToolOutputNote(chars int, toolCallID string) string {
	return "[Output cleared to save context: " + strconv.Itoa(chars) +
		" chars. The compaction archives listed in the summary keep it in full; grep them for " + toolCallID +
		". Run the tool again for a current result.]"
}

// ToolOutputProtectTokens is toolOutputProtectTokens (+Inf: nothing is cleared).
func ToolOutputProtectTokens(target float64) float64 {
	if !(target > 0) {
		return math.Inf(1)
	}
	return math.Max(1, math.Min(maxProtectTokens, math.Floor(target*0.25)))
}

func hasMedia(output any) bool {
	o, ok := output.(*jsonx.Object)
	if !ok {
		return false
	}
	if _, ok := o.Val("image_base64").(string); ok {
		return true
	}
	if cf, ok := o.Val("image_cache_file").(string); ok && cf != "" {
		return true
	}
	var items []any
	if v, ok := o.Val("value").([]any); ok && o.Val("type") == "content" {
		items = v
	} else if c, ok := o.Val("content").([]any); ok {
		items = c
	} else {
		return false
	}
	for _, it := range items {
		io, ok := it.(*jsonx.Object)
		if !ok || io.Val("type") != "text" {
			return true
		}
	}
	return false
}

// outputChars is a stored output's size in UTF-16 units: a string's length,
// else its JSON's (a missing output is 0).
func outputChars(o *jsonx.Object, key string) int {
	v, ok := o.Get(key)
	if !ok {
		return 0
	}
	if s, ok := v.(string); ok {
		return jsLen(s)
	}
	return jsLen(jsonx.MarshalString(v))
}

func isToolPartType(t any) bool {
	s, ok := t.(string)
	return ok && (strings.HasPrefix(s, "tool-") || s == "dynamic-tool")
}

// clearableUI is clearableUIToolOutput: the call id and size of a UI tool
// part's output when it may be cleared.
func clearableUI(part any) (string, int, bool) {
	p, ok := part.(*jsonx.Object)
	if !ok || !isToolPartType(p.Val("type")) || p.Val("state") != "output-available" {
		return "", 0, false
	}
	id, ok := p.Val("toolCallId").(string)
	if !ok || id == "" || hasMedia(p.Val("output")) {
		return "", 0, false
	}
	n := outputChars(p, "output")
	return id, n, n >= clearMinChars
}

// resultOutput is a model tool-result's `output ?? result`.
func resultOutput(p *jsonx.Object) (any, string) {
	if v := p.Val("output"); v != nil {
		return v, "output"
	}
	return p.Val("result"), "result"
}

// clearableModel is clearableModelToolResult.
func clearableModel(part any) (string, int, bool) {
	p, ok := part.(*jsonx.Object)
	if !ok || p.Val("type") != "tool-result" {
		return "", 0, false
	}
	id, ok := p.Val("toolCallId").(string)
	if !ok || id == "" {
		return "", 0, false
	}
	out, _ := resultOutput(p)
	if hasMedia(out) {
		return "", 0, false
	}
	value := out
	if o, ok := out.(*jsonx.Object); ok && o.Has("value") && o.Len() <= 3 {
		value = o.Val("value")
	}
	n := 0
	switch v := value.(type) {
	case string:
		n = jsLen(v)
	case nil:
		if o, ok := out.(*jsonx.Object); ok && o.Has("value") {
			n = 4 // "null"
		}
	default:
		n = jsLen(jsonx.MarshalString(v))
	}
	return id, n, n >= clearMinChars
}

// outputTokens is estimateTokensFromText of an output with binary payloads
// replaced by fixed-cost placeholders so image base64 does not blow up the
// keep-budget calculation.
func outputTokens(v any, est func(string) int) int {
	if s, ok := v.(string); ok {
		return est(SanitizeStringForTokenEstimate(s))
	}
	if v == nil {
		return est(`""`)
	}
	return est(StringifyWithBinaryPlaceholders(v))
}

type clearEntry struct {
	id        string
	tokens    int
	clearable bool
}

// planClearing is planToolOutputClearing: the boundary and the cleared ids
// ("" when clearing would save too little).
func planClearing(entries []clearEntry, protect float64) (string, map[string]bool, int) {
	kept, keptTokens, boundary := 0, 0, -1
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if kept < keepLastResults || float64(keptTokens+e.tokens) <= protect {
			kept++
			keptTokens += e.tokens
			continue
		}
		boundary = i
		break
	}
	if boundary < 0 {
		return "", nil, 0
	}
	through := ""
	cleared := map[string]bool{}
	saved := 0
	for i := boundary; i >= 0; i-- {
		e := entries[i]
		if !e.clearable {
			continue
		}
		if through == "" {
			through = e.id
		}
		cleared[e.id] = true
		saved += max(0, e.tokens-60)
	}
	if through == "" || saved < minSavedTokens {
		return "", nil, 0
	}
	return through, cleared, saved
}

// ToolOutputClearing is a clearing's result: the messages, the boundary
// ("" when nothing was cleared) and the cleared outputs whole, for the archive.
type ToolOutputClearing struct {
	Messages  []any
	Through   string
	Originals []any
	Saved     int
}

// ClearOldUIToolOutputs is clearOldUIToolOutputs over jsonx UIMessages.
func ClearOldUIToolOutputs(msgs []any, protect float64, est func(string) int) ToolOutputClearing {
	var entries []clearEntry
	for _, m := range msgs {
		mo, _ := m.(*jsonx.Object)
		if mo == nil {
			continue
		}
		parts, _ := mo.Val("parts").([]any)
		for _, part := range parts {
			p, ok := part.(*jsonx.Object)
			if !ok || !isToolPartType(p.Val("type")) || p.Val("state") != "output-available" {
				continue
			}
			id, ok := p.Val("toolCallId").(string)
			if !ok {
				continue
			}
			_, _, c := clearableUI(p)
			entries = append(entries, clearEntry{id: id, tokens: outputTokens(p.Val("output"), est), clearable: c})
		}
	}
	through, cleared, saved := planClearing(entries, protect)
	if through == "" {
		return ToolOutputClearing{Messages: msgs}
	}
	out := make([]any, len(msgs))
	var originals []any
	for i, m := range msgs {
		out[i] = m
		mo, _ := m.(*jsonx.Object)
		if mo == nil {
			continue
		}
		parts, _ := mo.Val("parts").([]any)
		var kept []any
		var next []any
		for j, part := range parts {
			p, _ := part.(*jsonx.Object)
			id, n, ok := clearableUI(part)
			if p == nil || !ok || !cleared[id] {
				if next != nil {
					next[j] = part
				}
				continue
			}
			if next == nil {
				next = append([]any(nil), parts...)
			}
			kept = append(kept, part)
			c := p.Clone()
			c.Set("output", ClearedToolOutputNote(n, id))
			next[j] = c
		}
		if next == nil {
			continue
		}
		orig := mo.Clone()
		orig.Set("parts", kept)
		originals = append(originals, orig)
		nm := mo.Clone()
		nm.Set("parts", next)
		out[i] = nm
	}
	return ToolOutputClearing{Messages: out, Through: through, Originals: originals, Saved: saved}
}

// ClearOldModelToolOutputs is clearOldModelToolOutputs over jsonx ModelMessages.
func ClearOldModelToolOutputs(msgs []any, protect float64, est func(string) int) ToolOutputClearing {
	var entries []clearEntry
	for _, m := range msgs {
		mo, _ := m.(*jsonx.Object)
		if mo == nil || mo.Val("role") != "tool" {
			continue
		}
		content, _ := mo.Val("content").([]any)
		for _, part := range content {
			p, ok := part.(*jsonx.Object)
			if !ok || p.Val("type") != "tool-result" {
				continue
			}
			id, ok := p.Val("toolCallId").(string)
			if !ok {
				continue
			}
			out, _ := resultOutput(p)
			_, _, c := clearableModel(p)
			entries = append(entries, clearEntry{id: id, tokens: outputTokens(out, est), clearable: c})
		}
	}
	through, cleared, saved := planClearing(entries, protect)
	if through == "" {
		return ToolOutputClearing{Messages: msgs}
	}
	out := make([]any, len(msgs))
	var originals []any
	for i, m := range msgs {
		out[i] = m
		mo, _ := m.(*jsonx.Object)
		if mo == nil || mo.Val("role") != "tool" {
			continue
		}
		content, ok := mo.Val("content").([]any)
		if !ok {
			continue
		}
		var kept, next []any
		for j, part := range content {
			p, _ := part.(*jsonx.Object)
			id, n, ok := clearableModel(part)
			if p == nil || !ok || !cleared[id] {
				if next != nil {
					next[j] = part
				}
				continue
			}
			if next == nil {
				next = append([]any(nil), content...)
			}
			kept = append(kept, part)
			note := jsonx.NewRecord(2)
			note.Set("type", "text")
			note.Set("value", ClearedToolOutputNote(n, id))
			c := p.Clone()
			c.Delete("result")
			c.Set("output", note)
			next[j] = c
		}
		if next == nil {
			continue
		}
		orig := mo.Clone()
		orig.Set("content", kept)
		originals = append(originals, orig)
		nm := mo.Clone()
		nm.Set("content", next)
		out[i] = nm
	}
	return ToolOutputClearing{Messages: out, Through: through, Originals: originals, Saved: saved}
}

// ClearingMarks is clearingMark: the boundaries a thread's rows carry, in order.
type ClearingMarks struct {
	marks  []string
	folded bool // a compaction followed the newest mark, so it may have folded the call into its summary
}

// Row reads one row's metadata.
func (c *ClearingMarks) Row(meta *jsonx.Object) {
	if meta.Val("isCompactionIndicator") == true {
		c.folded = true
	}
	if s, ok := meta.Val(ToolOutputsClearedKey).(string); ok && s != "" {
		c.marks, c.folded = append(c.marks, s), false
	}
}

// lostMarks are the marks already logged as missing.
var lostMarks sync.Map

// In is the boundary in force for these parts: the newest mark whose call is
// still there ("" without one). The newest one alone isn't enough: an edited
// thread, or a provider that names two calls alike, can leave it without its
// call, and then every output it cleared was sent whole again (GitHub #670).
func (c *ClearingMarks) In(parts [][]any) string {
	if len(c.marks) == 0 {
		return ""
	}
	here := map[string]bool{}
	for _, ps := range parts {
		for _, part := range ps {
			if p, ok := part.(*jsonx.Object); ok {
				if id, ok := p.Val("toolCallId").(string); ok {
					here[id] = true
				}
			}
		}
	}
	through := ""
	for _, m := range slices.Backward(c.marks) {
		if here[m] {
			through = m
			break
		}
	}
	if newest := c.marks[len(c.marks)-1]; through != newest && !c.folded {
		if _, seen := lostMarks.LoadOrStore(newest, true); !seen {
			log.Printf("[ToolOutputClearing] The boundary %q names no tool call of its thread; using %q", newest, through)
		}
	}
	return through
}

// ApplyToolOutputsCleared is applyToolOutputsCleared over parts lists: each
// clearable UI tool output up to and including the part of `through`, in
// order, becomes the note. parts[i] is replaced by a new slice when any of
// its parts changes; nothing changes when `through` is not there.
func ApplyToolOutputsCleared(parts [][]any, through string) [][]any {
	if through == "" {
		return parts
	}
	found := false
	for _, ps := range parts {
		for _, part := range ps {
			if p, ok := part.(*jsonx.Object); ok && p.Val("toolCallId") == through {
				found = true
			}
		}
	}
	if !found {
		return parts
	}
	out := make([][]any, len(parts))
	done := false
	for i, ps := range parts {
		out[i] = ps
		if done {
			continue
		}
		var next []any
		for j, part := range ps {
			if done {
				break
			}
			p, ok := part.(*jsonx.Object)
			if ok && p.Val("toolCallId") == through {
				done = true
			}
			id, n, c := clearableUI(part)
			if !c {
				continue
			}
			if next == nil {
				next = append([]any(nil), ps...)
			}
			cp := p.Clone()
			cp.Set("output", ClearedToolOutputNote(n, id))
			next[j] = cp
		}
		if next != nil {
			out[i] = next
		}
	}
	return out
}

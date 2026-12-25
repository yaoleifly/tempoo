package acpsession

import (
	"sync"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// toolPartSettlement.ts: what a tool part becomes when its turn ends without
// a result, and the results ACP agents report only through tool_call_update.

// NoToolResultRecorded is NO_TOOL_RESULT_RECORDED.
const NoToolResultRecorded = "No result was recorded for this tool call (the turn ended before its output reached Alma)."

const maxSideChannelResults = 2000

// SideChannelResult is a result reported through tool_call_update.
type SideChannelResult struct {
	Output  any
	IsError bool
}

type sideEntry struct {
	res SideChannelResult
	seq uint64
}

// SideChannel is the bounded store of those results (LRU by insertion).
type SideChannel struct {
	mu    sync.Mutex
	seq   uint64
	order []string
	m     map[string]sideEntry
}

// NewSideChannel returns an empty store.
func NewSideChannel() *SideChannel { return &SideChannel{m: map[string]sideEntry{}} }

var dupSuffixRE = lazyre.New(`_dup_\d+$`)

// Seq returns the current monotonic write sequence number.
func (c *SideChannel) Seq() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq
}

// Record is recordSideChannelToolResult.
func (c *SideChannel) Record(toolCallID string, r SideChannelResult) {
	if toolCallID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	if _, ok := c.m[toolCallID]; ok {
		for i, k := range c.order {
			if k == toolCallID {
				c.order = append(c.order[:i], c.order[i+1:]...)
				break
			}
		}
	}
	c.m[toolCallID] = sideEntry{res: r, seq: c.seq}
	c.order = append(c.order, toolCallID)
	for len(c.order) > maxSideChannelResults {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

// Delete removes any stale cached result for toolCallID (and its base id when
// suffixed) so a reused ACP tool call id never inherits a previous run's output.
func (c *SideChannel) Delete(toolCallID string) {
	if toolCallID == "" {
		return
	}
	base := dupSuffixRE.ReplaceAllString(toolCallID, "")
	c.mu.Lock()
	defer c.mu.Unlock()
	remove := func(id string) {
		if _, ok := c.m[id]; !ok {
			return
		}
		delete(c.m, id)
		for i, k := range c.order {
			if k == id {
				c.order = append(c.order[:i], c.order[i+1:]...)
				break
			}
		}
	}
	remove(toolCallID)
	if base != toolCallID {
		remove(base)
	}
}

// Get is getSideChannelToolResult: the id, else its _dup_N base.
func (c *SideChannel) Get(toolCallID string) (SideChannelResult, bool) {
	return c.GetSince(toolCallID, 0)
}

// GetSince returns a recorded result only if it was written strictly after minSeq.
func (c *SideChannel) GetSince(toolCallID string, minSeq uint64) (SideChannelResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.m[toolCallID]; ok && e.seq > minSeq {
		return e.res, true
	}
	base := dupSuffixRE.ReplaceAllString(toolCallID, "")
	if base != toolCallID {
		if e, ok := c.m[base]; ok && e.seq > minSeq {
			return e.res, true
		}
	}
	return SideChannelResult{}, false
}

// Clear is clearSideChannelToolResults.
func (c *SideChannel) Clear() {
	c.mu.Lock()
	c.order, c.m = nil, map[string]sideEntry{}
	c.mu.Unlock()
}

// IsUnfinishedToolState: input-streaming or input-available.
func IsUnfinishedToolState(s string) bool { return s == "input-streaming" || s == "input-available" }

func hasOutput(v any) bool {
	if v == nil || jsjson.IsUndefined(v) || v == ai.JSNull {
		return false
	}
	s, isStr := v.(string)
	return !isStr || s != ""
}

// Settled is a settled part's state, output (nil = dropped) and error text.
type Settled struct {
	State     string
	Output    any
	ErrorText string
}

// SettleUnfinishedToolPart is settleUnfinishedToolPart over a part's state
// and output; a finished part comes back as it is.
func SettleUnfinishedToolPart(state string, output any, side *SideChannelResult) Settled {
	if !IsUnfinishedToolState(state) {
		return Settled{State: state, Output: output}
	}
	if side != nil {
		if side.IsError {
			text, _ := side.Output.(string)
			if text == "" {
				text = "Tool execution failed"
			}
			return Settled{State: "output-error", Output: output, ErrorText: text}
		}
		out := side.Output
		if out == nil || jsjson.IsUndefined(out) {
			out = ""
		}
		return Settled{State: "output-available", Output: out}
	}
	if hasOutput(output) {
		return Settled{State: "output-available", Output: output}
	}
	return Settled{State: "output-error", ErrorText: NoToolResultRecorded}
}

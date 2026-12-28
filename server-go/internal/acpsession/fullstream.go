package acpsession

import (
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// processACPFullStream: an ACP turn's fullStream as the assistant message
// it builds, yielded after every change. Unlike readUIMessageStream it keeps
// text before and after a tool call apart, gives repeated tool_use ids their
// own toolCallId, nests a subagent's calls (and the text and thinking read
// from its transcript) under its Task, and settles the tool parts the
// stream never finished.

// StreamDeps are the session manager's lookups.
type StreamDeps struct {
	// ToolParent is getAcpToolParent: the Task a tool call belongs to.
	ToolParent func(toolUseID string) string
	// IsAsyncLaunch is isAcpAsyncLaunch.
	IsAsyncLaunch func(toolUseID string) bool
	// TaskSession is getAcpTaskSession: the subagent's Claude session id.
	TaskSession func(taskToolCallID string) string
	// SideChannel holds results reported through tool_call_update.
	SideChannel *SideChannel
	// MinSideSeq ignores SideChannel results written at or before this sequence
	// (captured before the turn starts so cross-turn reused toolCallIDs never
	// inherit a prior turn's cached result).
	MinSideSeq uint64
	// SubagentReader opens a subagent transcript reader (nil = the real one).
	SubagentReader func(sessionID, taskToolCallID string) interface{ ReadBlocks() []SubagentBlock }
	OnError        func(error)
	Log            func(format string, a ...any)
	// Redact masks the stored secrets in a tool's output (G340): the parts
	// the clients see and the saved reply are built from the stream.
	Redact func(string) string
}

type streamTool struct {
	toolCallID, toolName string
	args                 any
	argsText             string
	state                string
	output               any
	errText              *string
	partIndex            int
	providerExecuted     *bool
	originalPartID       string
	parentToolCallID     string
	asyncAgentLaunched   bool
	minSideSeq           uint64
	// The cut name partName found for args, once it has read them.
	nameCut  string
	nameRead bool
}

// slot is a finished part, or the tool whose state renders there.
type slot struct {
	part ai.UIMessagePart
	tool *streamTool
}

type acpStream struct {
	d                     StreamDeps
	slots                 []slot
	textID, reasoningID   *string
	textBuf, reasoningBuf string
	tools                 map[string]*streamTool
	toolOrder             []*streamTool
	usedIDs               map[string]bool
	partIDToToolCallID    map[string]string
	dupCounter            int
	subagentReaders       map[string]interface{ ReadBlocks() []SubagentBlock }
	subagentOrder         []string
}

// StreamError is a stream's error part or failure, after the accumulated
// message was yielded.
type StreamError struct{ Err any }

func (e *StreamError) Error() string { return errorText(e.Err) }

func errorText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case error:
		return x.Error()
	case nil:
		return "undefined"
	}
	return fmt.Sprint(v)
}

// mask is RedactToolOutput for a stream part, whose objects keep their keys'
// order.
func (s *acpStream) mask(output any) any {
	if s.d.Redact == nil || output == nil || jsjson.IsUndefined(output) {
		return output
	}
	if text, ok := output.(string); ok {
		return s.d.Redact(text)
	}
	j, err := jsjson.Marshal(output)
	if err != nil {
		return output
	}
	masked := s.d.Redact(string(j))
	if masked == string(j) {
		return output
	}
	v, err := jsjson.DecodeString(masked)
	if err != nil {
		return output
	}
	return v
}

// ProcessFullStream runs the stream through yield. It returns the stream's
// error part, if any, after yielding what was built.
func ProcessFullStream(stream iter.Seq[ai.StreamPart], d StreamDeps, yield func(ai.UIMessage) bool) error {
	if d.Log == nil {
		d.Log = func(string, ...any) {}
	}
	if d.ToolParent == nil {
		d.ToolParent = func(string) string { return "" }
	}
	if d.IsAsyncLaunch == nil {
		d.IsAsyncLaunch = func(string) bool { return false }
	}
	if d.TaskSession == nil {
		d.TaskSession = func(string) string { return "" }
	}
	if d.SubagentReader == nil {
		d.SubagentReader = func(sid, tid string) interface{ ReadBlocks() []SubagentBlock } {
			return realSubagentReader{NewSubagentTranscriptReader(sid, tid, "")}
		}
	}
	s := &acpStream{d: d, tools: map[string]*streamTool{}, usedIDs: map[string]bool{}, partIDToToolCallID: map[string]string{},
		subagentReaders: map[string]interface{ ReadBlocks() []SubagentBlock }{}}
	stopped := false
	emit := func() {
		if !stopped && !yield(s.build()) {
			stopped = true
		}
	}
	var streamErr any
	failed := false
	for part := range stream {
		if stopped {
			break
		}
		if part.Type == "error" {
			if d.OnError != nil {
				d.OnError(toError(part.Error))
			}
			streamErr, failed = part.Error, true
			break
		}
		if part.Type == "abort" {
			return nil
		}
		s.handle(part, emit)
	}
	if failed {
		d.Log("[processACPFullStream] Stream error (yielding accumulated content): %s", errorText(streamErr))
		s.flushText()
		s.flushReasoning()
		emit()
		if d.OnError != nil {
			d.OnError(toError(streamErr))
		}
		return &StreamError{Err: streamErr}
	}
	if stopped {
		return nil
	}
	s.flushText()
	s.flushReasoning()
	for _, id := range s.subagentOrder {
		s.syncSubagent(id)
	}
	for _, t := range s.toolOrder {
		if !IsUnfinishedToolState(t.state) {
			continue
		}
		from := t.state
		s.adoptSideChannel(t)
		if IsUnfinishedToolState(t.state) {
			st := SettleUnfinishedToolPart(t.state, t.output, nil)
			t.state = st.State
			if st.State == "output-error" {
				e := st.ErrorText
				t.errText = &e
			}
		}
		d.Log("[processACPFullStream] Settled stuck tool %s from %s to %s", t.toolCallID, from, t.state)
	}
	emit()
	return nil
}

func toError(v any) error {
	if e, ok := v.(error); ok {
		return e
	}
	return errors.New(errorText(v))
}

func nowMs() int64 { return time.Now().UnixMilli() }

type realSubagentReader struct{ r *SubagentTranscriptReader }

func (r realSubagentReader) ReadBlocks() []SubagentBlock { return r.r.Read(nowMs()) }

func (s *acpStream) pushPart(p ai.UIMessagePart) { s.slots = append(s.slots, slot{part: p}) }

func (s *acpStream) flushText() {
	if s.textID != nil && s.textBuf != "" {
		s.pushPart(ai.UIMessagePart{Type: "text", Text: s.textBuf, State: "done"})
		s.textID, s.textBuf = nil, ""
	}
}

func (s *acpStream) flushReasoning() {
	if s.reasoningID != nil && s.reasoningBuf != "" {
		s.pushPart(ai.UIMessagePart{Type: "reasoning", Text: s.reasoningBuf, State: "done"})
		s.reasoningID, s.reasoningBuf = nil, ""
	}
}

func (s *acpStream) adoptSideChannel(t *streamTool) {
	if !IsUnfinishedToolState(t.state) || s.d.SideChannel == nil {
		return
	}
	side, ok := s.d.SideChannel.GetSince(t.toolCallID, t.minSideSeq)
	if !ok && t.originalPartID != "" {
		side, ok = s.d.SideChannel.GetSince(t.originalPartID, t.minSideSeq)
	}
	if !ok {
		return
	}
	s.applyParent(t)
	st := SettleUnfinishedToolPart(t.state, t.output, &side)
	t.state = st.State
	if st.State == "output-error" {
		e := st.ErrorText
		t.errText = &e
	} else {
		t.output = st.Output
	}
}

func (s *acpStream) toolPart(t *streamTool) ai.UIMessagePart {
	name := t.partName()
	p := ai.UIMessagePart{Type: "tool-" + name, ToolCallID: t.toolCallID, State: t.state, Input: t.args,
		Output: t.output, ErrorText: t.errText, ProviderExecuted: t.providerExecuted}
	if p.Input == nil {
		p.Input = jsjson.NewObject()
	}
	extra := jsjson.Obj("toolName", name)
	if t.parentToolCallID != "" {
		extra.Set("parentToolCallId", t.parentToolCallID)
	}
	if t.asyncAgentLaunched {
		extra.Set("asyncAgentLaunched", true)
	}
	p.Extra = extra
	return p
}

// closeText and closeReasoning end the open segment where it stands. A part
// keeps the place it was first shown at: every client adds words by that place,
// so a segment that stayed open while another kind began, and ended after it,
// left the two with each other's words (agy: a sentence, a thought, the answer).
// More of a closed segment opens a new part after what came between. A segment
// counts from its first word: one still empty is not shown and closes nothing.
func (s *acpStream) closeText() {
	s.flushText()
	s.textID, s.textBuf = nil, ""
}

func (s *acpStream) closeReasoning() {
	s.flushReasoning()
	s.reasoningID, s.reasoningBuf = nil, ""
}

func (s *acpStream) build() ai.UIMessage {
	parts := make([]ai.UIMessagePart, 0, len(s.slots)+2)
	for _, sl := range s.slots {
		if sl.tool != nil {
			s.adoptSideChannel(sl.tool)
			parts = append(parts, s.toolPart(sl.tool))
		} else {
			parts = append(parts, sl.part.Clone())
		}
	}
	if s.textID != nil && s.textBuf != "" {
		parts = append(parts, ai.UIMessagePart{Type: "text", Text: s.textBuf, State: "streaming"})
	}
	if s.reasoningID != nil && s.reasoningBuf != "" {
		parts = append(parts, ai.UIMessagePart{Type: "reasoning", Text: s.reasoningBuf, State: "streaming"})
	}
	return ai.UIMessage{Role: "assistant", Parts: parts}
}

func (s *acpStream) find(id string) *streamTool {
	if m, ok := s.partIDToToolCallID[id]; ok {
		if t := s.tools[m]; t != nil {
			return t
		}
	}
	return s.tools[id]
}

// findOpen is the tool-result/tool-error lookup: a terminal match falls
// through to an unfinished duplicate of the same original id.
func (s *acpStream) findOpen(id string) *streamTool {
	t := s.find(id)
	if t != nil && (t.state == "output-available" || t.state == "output-error") {
		for _, o := range s.toolOrder {
			if o.originalPartID == id && o.state != "output-available" && o.state != "output-error" {
				return o
			}
		}
	}
	return t
}

func (s *acpStream) applyParent(t *streamTool) {
	if t == nil || t.originalPartID == "" {
		return
	}
	if t.parentToolCallID == "" {
		t.parentToolCallID = s.d.ToolParent(t.originalPartID)
	}
	if !t.asyncAgentLaunched && s.d.IsAsyncLaunch(t.originalPartID) {
		t.asyncAgentLaunched = true
	}
}

func (s *acpStream) syncSubagent(taskID string) bool {
	if taskID == "" {
		return false
	}
	r := s.subagentReaders[taskID]
	if r == nil {
		sid := s.d.TaskSession(taskID)
		if sid == "" {
			return false
		}
		r = s.d.SubagentReader(sid, taskID)
		s.subagentReaders[taskID] = r
		s.subagentOrder = append(s.subagentOrder, taskID)
	}
	blocks := r.ReadBlocks()
	if len(blocks) == 0 {
		return false
	}
	s.flushText()
	s.flushReasoning()
	for _, b := range blocks {
		s.pushPart(ai.UIMessagePart{Type: b.Type, Text: b.Text, State: "done", Extra: jsjson.Obj("parentToolCallId", taskID)})
	}
	return true
}

// unwrapArgs: ACP may wrap a call's args as {toolCallId, toolName, args}.
func unwrapArgs(v any) any {
	if o, ok := v.(*jsjson.Object); ok {
		if a, ok := o.Get("args"); ok && jsjson.IsObjectLike(a) {
			return a
		}
	}
	return v
}

func (s *acpStream) handle(part ai.StreamPart, emit func()) {
	switch part.Type {
	case "start-step":
		s.pushPart(ai.UIMessagePart{Type: "step-start"})
		emit()
	case "text-start":
		s.flushText()
		id := part.ID
		s.textID, s.textBuf = &id, ""
	case "text-delta":
		if s.textID == nil || *s.textID != part.ID {
			s.flushText()
			id := part.ID
			s.textID, s.textBuf = &id, ""
		}
		if part.Text != "" {
			s.closeReasoning()
		}
		s.textBuf += part.Text
		emit()
	case "text-end":
		if s.textID != nil && *s.textID == part.ID {
			if s.textBuf != "" {
				s.pushPart(ai.UIMessagePart{Type: "text", Text: s.textBuf, State: "done"})
			}
			s.textID, s.textBuf = nil, ""
			emit()
		}
	case "reasoning-start":
		s.flushReasoning()
		id := part.ID
		s.reasoningID, s.reasoningBuf = &id, ""
	case "reasoning-delta":
		if s.reasoningID == nil && part.Text != "" {
			id := part.ID
			s.reasoningID, s.reasoningBuf = &id, ""
		}
		if s.reasoningID != nil && *s.reasoningID == part.ID {
			if part.Text != "" {
				s.closeText()
			}
			s.reasoningBuf += part.Text
			emit()
		}
	case "reasoning-end":
		if s.reasoningID != nil && *s.reasoningID == part.ID {
			if s.reasoningBuf != "" {
				s.pushPart(ai.UIMessagePart{Type: "reasoning", Text: s.reasoningBuf, State: "done"})
			}
			s.reasoningID, s.reasoningBuf = nil, ""
			emit()
		}
	case "tool-input-start":
		s.closeText()
		s.closeReasoning()
		id := part.ID
		minSideSeq := s.d.MinSideSeq
		if s.usedIDs[part.ID] {
			s.dupCounter++
			id = fmt.Sprintf("%s_dup_%d", part.ID, s.dupCounter)
			if s.d.SideChannel != nil {
				if seq := s.d.SideChannel.Seq(); seq > minSideSeq {
					minSideSeq = seq
				}
			}
			s.d.Log("[processACPFullStream] Duplicate tool_use id detected: %s, using %s instead", part.ID, id)
		}
		s.usedIDs[id] = true
		s.partIDToToolCallID[part.ID] = id
		parent := s.d.ToolParent(part.ID)
		s.syncSubagent(parent)
		t := &streamTool{toolCallID: id, toolName: part.ToolName, args: jsjson.NewObject(), state: "input-streaming",
			partIndex: len(s.slots), providerExecuted: part.ProviderExecuted, originalPartID: part.ID, parentToolCallID: parent, minSideSeq: minSideSeq}
		s.slots = append(s.slots, slot{tool: t})
		s.tools[id] = t
		s.toolOrder = append(s.toolOrder, t)
		emit()
	case "tool-input-delta":
		if t := s.find(part.ID); t != nil {
			t.state = "input-streaming"
			if part.Delta != "" {
				t.argsText += part.Delta
				if v, ok := jsjson.BestEffortParse(t.argsText); ok && jsjson.IsObjectLike(v) {
					t.setArgs(v)
				}
			}
			emit()
		}
	case "tool-input-end":
		if t := s.find(part.ID); t != nil {
			s.applyParent(t)
			t.state = "input-available"
			emit()
		}
	case "tool-call":
		if t := s.find(part.ToolCallID); t != nil {
			s.applyParent(t)
			in := part.Input
			if in == nil || jsjson.IsUndefined(in) {
				in = jsjson.NewObject()
			}
			t.setArgs(in)
			t.state = "input-available"
			emit()
		}
	case "tool-result":
		if t := s.findOpen(part.ToolCallID); t != nil {
			s.applyParent(t)
			if t.originalPartID != "" {
				s.syncSubagent(t.originalPartID)
			} else if t.parentToolCallID != "" {
				s.syncSubagent(t.parentToolCallID)
			}
			t.output = s.mask(part.Output)
			t.state = "output-available"
			emit()
		}
	case "tool-error":
		if t := s.findOpen(part.ToolCallID); t != nil {
			s.applyParent(t)
			e := errorText(part.Error)
			if s.d.Redact != nil {
				e = s.d.Redact(e)
			}
			t.errText = &e
			t.state = "output-error"
			emit()
		}
	case "file":
		if part.File != nil {
			s.closeText()
			s.closeReasoning()
			url := ""
			if part.File.Base64 != "" {
				url = "data:" + part.File.MediaType + ";base64," + part.File.Base64
			}
			s.pushPart(ai.UIMessagePart{Type: "file", URL: url, MediaType: part.File.MediaType})
			emit()
		}
	case "source":
	case "finish-step", "finish":
		s.flushText()
		s.flushReasoning()
		emit()
	default:
		s.d.Log("[processACPFullStream] Skipping unknown stream part type: %s", part.Type)
	}
}

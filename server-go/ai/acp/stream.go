package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// emitter receives the stream parts a notification turns into.
type emitter interface {
	enqueue(p provider.StreamPart)
	// close ends the stream (the client-tool finish); a mock emitter ignores it.
	close()
}

type toolCallInfo struct {
	index          int
	name           string
	inputAvailable bool
}

// streamState is the model's stream conversion state (resetStreamState).
type streamState struct {
	mu              sync.Mutex
	textBlockIndex  int
	thinkBlockIndex int
	currentTextID   string
	currentThinkID  string
	toolOrder       []string
	toolCalls       map[string]*toolCallInfo
	// clientToolAbort is set while a doStream prompt runs; resolving it ends
	// the stream on a client tool.
	clientToolAbort func()
	// contextUsed is the agent's latest usage_update.used for the session
	// (0: none this turn), for the finish's usage (withContextUsed).
	contextUsed int
}

func (s *streamState) reset() {
	s.textBlockIndex = 0
	s.thinkBlockIndex = 0
	s.currentTextID = ""
	s.currentThinkID = ""
	s.toolOrder = nil
	s.toolCalls = map[string]*toolCallInfo{}
	s.clientToolAbort = nil
	s.contextUsed = 0
}

func (s *streamState) addTool(id string, info *toolCallInfo) {
	if s.toolCalls == nil {
		s.toolCalls = map[string]*toolCallInfo{}
	}
	info.index = len(s.toolOrder)
	s.toolCalls[id] = info
	s.toolOrder = append(s.toolOrder, id)
}

// emptyUsage is the provider's usage: every count undefined.
func emptyUsage() *provider.Usage { return &provider.Usage{} }

func finishPart(unified string) provider.StreamPart {
	return finishWith(provider.FinishReason{Unified: unified})
}

func finishWith(reason provider.FinishReason) provider.StreamPart {
	return provider.StreamPart{Type: provider.StreamFinish, FinishReason: &reason, Usage: emptyUsage()}
}

// usageCount reads a non-negative token count; ok is false when absent.
func usageCount(o *jsjson.Object, k string) (int, bool) {
	v, _ := o.Get(k)
	var f float64
	switch n := v.(type) {
	case json.Number:
		x, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = x
	case float64:
		f = n
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	default:
		return 0, false
	}
	if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return int(f), true
}

// promptUsage is the turn's usage from a PromptResponse's `usage` (ACP Usage,
// unstable; claude-agent-acp fills it per turn), or emptyUsage when it has
// none. The provider left every count undefined, so Claude Code showed 0
// tokens (Discord: Xmegz). electron/acp-usage.ts is the Node twin.
func promptUsage(response *jsjson.Object) *provider.Usage {
	if response == nil {
		return emptyUsage()
	}
	raw, _ := response.Get("usage")
	u, _ := raw.(*jsjson.Object)
	if u == nil {
		return emptyUsage()
	}
	in, okIn := usageCount(u, "inputTokens")
	out, okOut := usageCount(u, "outputTokens")
	if !okIn && !okOut {
		return emptyUsage()
	}
	read, _ := usageCount(u, "cachedReadTokens")
	write, _ := usageCount(u, "cachedWriteTokens")
	total, okTotal := usageCount(u, "totalTokens")
	// ACP leaves open whether inputTokens counts the cached tokens. A total
	// that covers input, output and both caches says it does not
	// (claude-agent-acp sums all four); otherwise they are inside it.
	cacheOutside := read+write > 0 && okTotal && total >= in+out+read+write
	noCache := in
	if !cacheOutside {
		noCache = max(0, in-read-write)
	}
	inTotal := noCache + read + write
	usage := &provider.Usage{
		InputTokens:  provider.InputTokens{Total: &inTotal, NoCache: &noCache, CacheRead: &read, CacheWrite: &write},
		OutputTokens: provider.OutputTokens{Total: &out},
	}
	if thought, ok := usageCount(u, "thoughtTokens"); ok {
		text := max(0, out-thought)
		usage.OutputTokens.Reasoning = &thought
		usage.OutputTokens.Text = &text
	}
	return usage
}

// contextUsedOf is acpContextUsed: `used` of a usage_update notification,
// the tokens in the agent's context right now.
func contextUsedOf(notification *jsjson.Object) (int, bool) {
	update, _ := notification.Get("update")
	u, _ := update.(*jsjson.Object)
	if u == nil || u.GetString("sessionUpdate") != "usage_update" {
		return 0, false
	}
	used, ok := usageCount(u, "used")
	return used, ok && used > 0
}

// withContextUsed is withContextUsed (electron/acp-usage.ts): the turn's
// usage measured against the context the agent says it holds. A
// PromptResponse's usage covers the whole turn — agy adds up the input of
// every request, so a turn of a dozen tool calls reported 2,086,358 input
// tokens on a 1,048,576 window and the gauge read 199% (Discord: tangcuyu).
// Alma's usage is the last request's; the agent's latest used is that. A
// larger sum is scaled down to it, keeping the cache split; the sum itself
// goes along as Spent, for the usage records (X: @Karmiator, whose Codex
// turns were counted at a twentieth of what they had used).
func withContextUsed(u *provider.Usage, used int) *provider.Usage {
	if used <= 0 {
		return u
	}
	if u == nil || u.InputTokens.Total == nil {
		c := provider.Usage{}
		if u != nil {
			c = *u
		}
		if c.OutputTokens.Total == nil {
			out := 0
			c.OutputTokens.Total = &out
		}
		total, noCache, read, write := used, used, 0, 0
		c.InputTokens = provider.InputTokens{Total: &total, NoCache: &noCache, CacheRead: &read, CacheWrite: &write}
		return &c
	}
	if *u.InputTokens.Total <= used {
		return u
	}
	f := float64(used) / float64(*u.InputTokens.Total)
	scale := func(p *int) int {
		if p == nil {
			return 0
		}
		return int(math.Round(float64(*p) * f))
	}
	read, write := scale(u.InputTokens.CacheRead), scale(u.InputTokens.CacheWrite)
	noCache := max(0, used-read-write)
	total := noCache + read + write
	c := *u
	c.InputTokens = provider.InputTokens{Total: &total, NoCache: &noCache, CacheRead: &read, CacheWrite: &write}
	c.Spent = u
	return &c
}

// stopReasonToFinish maps a PromptResponse's stopReason, and keeps it as
// the raw reason: a turn the agent ended on max_tokens, max_turn_requests or
// refusal then says so in the message's trace and turnEndReason, instead of
// stopping mid-thought with nothing to tell why (Discord: JohnWangggg, agy
// with Gemini thinking for minutes and then ending).
func stopReasonToFinish(response *jsjson.Object) provider.FinishReason {
	raw := ""
	if response != nil {
		raw = response.GetString("stopReason")
	}
	if raw == "end_turn" {
		return provider.FinishReason{Unified: provider.FinishStop, Raw: raw}
	}
	return provider.FinishReason{Unified: provider.FinishOther, Raw: raw}
}

func dynamicToolCall(toolCallID, toolName string, args any) provider.StreamPart {
	return provider.StreamPart{
		Type:       provider.StreamToolCall,
		ToolCallID: toolCallID,
		ToolName:   AgentDynamicToolName,
		Input:      jsjson.MarshalString(jsjson.Obj("toolCallId", toolCallID, "toolName", toolName, "args", args)),
	}
}

// HasToolInput is hasToolInput: null/undefined → false, an object → has
// keys, a string → non-empty, anything else → true.
func HasToolInput(input any) bool {
	switch v := input.(type) {
	case nil:
		return false
	case *jsjson.Object:
		return v != nil && v.Len() > 0
	case []any:
		return len(v) > 0
	case string:
		return v != ""
	}
	return !jsjson.IsUndefined(input)
}

// FormatToolError is formatToolError: the text of the result's
// {type: "content", content: {type: "text"}} blocks joined by "\n", or
// "Unknown tool error" when the result is empty. A result that is not a
// list (JS throws iterating it) returns an error.
func FormatToolError(toolResult any) (string, error) {
	switch v := toolResult.(type) {
	case nil:
		return "Unknown tool error", nil
	case bool:
		if !v {
			return "Unknown tool error", nil
		}
	case float64:
		if v == 0 {
			return "Unknown tool error", nil
		}
	case string:
		if v == "" {
			return "Unknown tool error", nil
		}
		// A string iterates as characters, none of which has a type.
		return "", nil
	case []any:
		if len(v) == 0 {
			return "Unknown tool error", nil
		}
		var parts []string
		for _, b := range v {
			blk, ok := b.(*jsjson.Object)
			if b == nil || (ok && blk == nil) {
				return "", errors.New("Cannot read properties of null (reading 'type')")
			}
			if !ok || blk.GetString("type") != "content" {
				continue
			}
			c, _ := mustGet(blk, "content").(*jsjson.Object)
			if c == nil {
				return "", errors.New("Cannot read properties of undefined (reading 'type')")
			}
			if c.GetString("type") == "text" {
				parts = append(parts, fmt.Sprint(textValue(c)))
			}
		}
		return strings.Join(parts, "\n"), nil
	}
	if jsjson.IsUndefined(toolResult) {
		return "Unknown tool error", nil
	}
	return "", errors.New("toolResult is not iterable")
}

func textValue(c *jsjson.Object) any {
	v, ok := c.Get("text")
	if !ok {
		return "undefined"
	}
	if s, isStr := v.(string); isStr {
		return s
	}
	return jsjson.MarshalString(v)
}

// clientToolInfo is isClientToolResult's answer.
type clientToolInfo struct {
	isClientTool bool
	toolName     any
}

func isClientToolResult(toolResult any) clientToolInfo {
	arr, ok := toolResult.([]any)
	if !ok || len(arr) == 0 {
		return clientToolInfo{}
	}
	content, _ := arr[0].(*jsjson.Object)
	if content == nil || !jsTruthy(mustGet(content, "type")) {
		return clientToolInfo{}
	}
	text := ""
	switch content.GetString("type") {
	case "text":
		text, _ = mustGet(content, "text").(string)
	case "content":
		if inner, _ := mustGet(content, "content").(*jsjson.Object); inner != nil && inner.GetString("type") == "text" {
			text, _ = mustGet(inner, "text").(string)
		}
	}
	if text == "" {
		return clientToolInfo{}
	}
	v, err := jsjson.DecodeString(text)
	if err != nil {
		return clientToolInfo{}
	}
	parsed, _ := v.(*jsjson.Object)
	if parsed == nil {
		return clientToolInfo{}
	}
	if b, _ := mustGet(parsed, "isClientTool").(bool); b {
		return clientToolInfo{isClientTool: true, toolName: undefinedIfAbsent(parsed, "toolName")}
	}
	return clientToolInfo{}
}

// emitRawContent emits a tool update's diff and terminal blocks as raw
// parts bound to the tool call.
func emitRawContent(e emitter, content any, toolCallID string) {
	arr, _ := content.([]any)
	for _, item := range arr {
		o, _ := item.(*jsjson.Object)
		if o == nil {
			continue
		}
		if t := o.GetString("type"); t == "diff" || t == "terminal" {
			raw := o.Clone()
			raw.Set("toolCallId", toolCallID)
			e.enqueue(provider.StreamPart{Type: provider.StreamRaw, RawValue: jsjson.MarshalString(raw)})
		}
	}
}

func (s *streamState) flushPendingToolCalls(e emitter) {
	for _, id := range s.toolOrder {
		info := s.toolCalls[id]
		if !info.inputAvailable {
			info.inputAvailable = true
			e.enqueue(dynamicToolCall(id, info.name, jsjson.NewObject()))
		}
	}
}

func (s *streamState) endText(e emitter) {
	if s.currentTextID != "" {
		e.enqueue(provider.StreamPart{Type: provider.StreamTextEnd, ID: s.currentTextID})
		s.currentTextID = ""
	}
}

func (s *streamState) endReasoning(e emitter) {
	if s.currentThinkID != "" {
		e.enqueue(provider.StreamPart{Type: provider.StreamReasoningEnd, ID: s.currentThinkID})
		s.currentThinkID = ""
	}
}

// title || toolCallId.
func toolNameOf(update *jsjson.Object, toolCallID string) string {
	if t, _ := mustGet(update, "title").(string); t != "" {
		return t
	}
	return toolCallID
}

func (s *streamState) rename(info *toolCallInfo, update *jsjson.Object, toolCallID string) {
	if t, _ := mustGet(update, "title").(string); t != "" && info.name != t && t != toolCallID {
		info.name = t
	}
}

// orEmpty is `x ?? {}`.
func orEmpty(v any, ok bool) any {
	if !ok || v == nil || jsjson.IsUndefined(v) {
		return jsjson.NewObject()
	}
	return v
}

// handle is handleStreamNotification. It returns an error where the JS
// handler throws (the notification's remaining parts are not emitted).
func (s *streamState) handle(e emitter, notification *jsjson.Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	update, _ := mustGet(notification, "update").(*jsjson.Object)
	if update == nil {
		return errors.New("Cannot read properties of undefined (reading 'sessionUpdate')")
	}
	switch update.GetString("sessionUpdate") {
	case "plan":
		s.flushPendingToolCalls(e)
		entries := undefinedIfAbsent(update, "entries")
		e.enqueue(provider.StreamPart{Type: provider.StreamRaw, RawValue: jsjson.MarshalString(jsjson.Obj("type", "plan", "entries", entries))})
	case "agent_thought_chunk":
		s.flushPendingToolCalls(e)
		content, _ := mustGet(update, "content").(*jsjson.Object)
		if content == nil {
			return errors.New("Cannot read properties of undefined (reading 'type')")
		}
		if s.currentThinkID == "" {
			s.currentThinkID = fmt.Sprintf("reasoning - %d ", s.thinkBlockIndex)
			s.thinkBlockIndex++
			e.enqueue(provider.StreamPart{Type: provider.StreamReasoningStart, ID: s.currentThinkID})
		}
		delta := ""
		if content.GetString("type") == "text" {
			delta = content.GetString("text")
		}
		e.enqueue(provider.StreamPart{Type: provider.StreamReasoningDelta, ID: s.currentThinkID, Delta: delta})
	case "agent_message_chunk":
		s.flushPendingToolCalls(e)
		s.endReasoning(e)
		content, _ := mustGet(update, "content").(*jsjson.Object)
		if content == nil {
			return errors.New("Cannot read properties of undefined (reading 'type')")
		}
		if content.GetString("type") == "text" {
			if s.currentTextID == "" {
				s.currentTextID = fmt.Sprintf("text - %d ", s.textBlockIndex)
				s.textBlockIndex++
				e.enqueue(provider.StreamPart{Type: provider.StreamTextStart, ID: s.currentTextID})
			}
			e.enqueue(provider.StreamPart{Type: provider.StreamTextDelta, ID: s.currentTextID, Delta: content.GetString("text")})
		}
	case "tool_call":
		s.endText(e)
		s.endReasoning(e)
		toolCallID := update.GetString("toolCallId")
		toolName := toolNameOf(update, toolCallID)
		toolInput := orEmpty(update.Get("rawInput"))
		hasInput := HasToolInput(toolInput)
		status, _ := mustGet(update, "status").(string)
		terminal := status == "completed" || status == "failed"
		existing := s.toolCalls[toolCallID]
		if existing == nil {
			// When the first tool_call packet already carries a terminal status
			// (e.g. completed/failed from a fast tool or polling adapter like
			// agy-acp), leave dynamicToolCall + StreamToolResult to
			// handleToolCallUpdate below so the result is not dropped and the
			// tool call is not emitted twice (Discord: wankeycheng).
			s.addTool(toolCallID, &toolCallInfo{name: toolName, inputAvailable: hasInput && !terminal})
			e.enqueue(provider.StreamPart{Type: provider.StreamToolInputStart, ID: toolCallID, ToolName: toolName})
			if hasInput && !terminal {
				e.enqueue(dynamicToolCall(toolCallID, toolName, toolInput))
			}
		} else if !existing.inputAvailable && hasInput && !terminal {
			existing.inputAvailable = true
			s.rename(existing, update, toolCallID)
			e.enqueue(dynamicToolCall(toolCallID, existing.name, toolInput))
		}
		if terminal {
			return s.handleToolCallUpdate(e, update)
		}
	case "tool_call_update":
		return s.handleToolCallUpdate(e, update)
	}
	return nil
}

func (s *streamState) handleToolCallUpdate(e emitter, update *jsjson.Object) error {
	toolCallID := update.GetString("toolCallId")
	toolName := toolNameOf(update, toolCallID)
	var toolResult any
	if v, ok := update.Get("rawOutput"); ok && v != nil && !jsjson.IsUndefined(v) {
		toolResult = v
	} else if v, ok := update.Get("content"); ok && v != nil && !jsjson.IsUndefined(v) {
		toolResult = v
	}
	status, _ := mustGet(update, "status").(string)
	isError := status == "failed"
	effectiveStatus := status
	if v, ok := update.Get("status"); !ok || v == nil {
		effectiveStatus = "in_progress"
	}
	updateInput := orEmpty(update.Get("rawInput"))
	content, _ := mustGet(update, "content").([]any)
	info := s.toolCalls[toolCallID]
	if effectiveStatus == "in_progress" {
		if info == nil {
			info = &toolCallInfo{name: toolName}
			s.addTool(toolCallID, info)
			e.enqueue(provider.StreamPart{Type: provider.StreamToolInputStart, ID: toolCallID, ToolName: toolName})
		}
		if !info.inputAvailable || HasToolInput(updateInput) {
			info.inputAvailable = true
			s.rename(info, update, toolCallID)
			e.enqueue(dynamicToolCall(toolCallID, info.name, updateInput))
		}
		emitRawContent(e, content, toolCallID)
		return nil
	}
	if effectiveStatus != "completed" && effectiveStatus != "failed" {
		return nil
	}
	if info == nil {
		info = &toolCallInfo{name: toolName, inputAvailable: true}
		s.addTool(toolCallID, info)
		e.enqueue(dynamicToolCall(toolCallID, toolName, updateInput))
	} else if !info.inputAvailable || HasToolInput(updateInput) {
		info.inputAvailable = true
		s.rename(info, update, toolCallID)
		e.enqueue(dynamicToolCall(toolCallID, info.name, updateInput))
	}
	if ct := isClientToolResult(toolResult); ct.isClientTool {
		logf("[acp-ai-provider] Detected client tool: %v, stopping stream", jsDisplay(ct.toolName))
		emitRawContent(e, content, toolCallID)
		if s.clientToolAbort != nil {
			e.enqueue(finishPart(provider.FinishToolCalls))
			e.close()
			abort := s.clientToolAbort
			// resolve() then cleanup(): the doStream side runs cleanup.
			abort()
		}
		return nil
	}
	part := provider.StreamPart{Type: provider.StreamToolResult, ToolCallID: toolCallID, ToolName: AgentDynamicToolName, Result: toolResult}
	if isError {
		msg, err := FormatToolError(toolResult)
		if err != nil {
			return err
		}
		part.IsError = provider.Bool(true)
		part.Result = errors.New(msg)
	}
	e.enqueue(part)
	emitRawContent(e, content, toolCallID)
	return nil
}

func jsDisplay(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if jsjson.IsUndefined(v) {
		return "undefined"
	}
	return jsjson.MarshalString(v)
}

// DebugEnabled is isDebugEnabled: ACP_AI_PROVIDER_DEBUG is "1" or "true".
func DebugEnabled() bool {
	v := os.Getenv("ACP_AI_PROVIDER_DEBUG")
	return v == "1" || v == "true"
}

// debugLog is ensureDebugLogFile / appendDebugAgentMessage.
type debugLog struct {
	mu   sync.Mutex
	path string
}

func (d *debugLog) ensure() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path != "" || !DebugEnabled() {
		return
	}
	dir, err := os.MkdirTemp(os.TempDir(), "acp-ai-provider-")
	if err != nil {
		return
	}
	d.path = filepath.Join(dir, "agent-messages.ndjson")
	logf("[acp-ai-provider] Agent message log: %s", d.path)
}

func (d *debugLog) append(notification *jsjson.Object) {
	d.ensure()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path == "" {
		return
	}
	line := jsjson.MarshalString(jsjson.Obj("timestamp", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "notification", notification))
	f, err := os.OpenFile(d.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

// Path is the debug log file ("" when debugging is off).
func (d *debugLog) Path() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.path
}

package acpsession

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// setupSessionUpdateHandler and its permission and elicitation bridges
// (acp-session-manager.ts): what a session's notifications and requests
// mean to Alma.

// ApprovalDecision is PersistedApprovalDecision.
type ApprovalDecision struct {
	Action    string `json:"action"`
	Reason    string `json:"reason,omitempty"`
	DecidedAt int64  `json:"decidedAt"`
}

// ToolExecutionResult is ACPToolExecutionResult.
type ToolExecutionResult struct {
	ToolCallID, ToolName string
	Output               any
	IsError              bool
	Status               string
	ThreadID, ProviderID string
	ApprovalDecision     *ApprovalDecision
	ParentToolCallID     string
	AsyncAgentLaunched   bool
	// InStream: the running prompt's stream holds this call, so the result
	// also reaches the turn as a stream part.
	InStream bool
}

// ApprovalRequest is requestToolApproval's request.
type ApprovalRequest struct {
	Source       string         `json:"source"`
	Title        string         `json:"title"`
	Message      string         `json:"message"`
	ConfirmLabel string         `json:"confirmLabel"`
	CancelLabel  string         `json:"cancelLabel"`
	Type         string         `json:"type"`
	ThreadID     string         `json:"threadId"`
	Metadata     *jsjson.Object `json:"metadata"`
}

// Approval is requestToolApproval's answer.
type Approval struct {
	Approved   bool   `json:"approved"`
	Action     string `json:"action"` // allow_once | allow_always | deny | deny_with_reason
	Reason     string `json:"reason,omitempty"`
	DenyReason string `json:"denyReason,omitempty"`
}

// QuestionRequest is requestUserQuestion's request.
type QuestionRequest struct {
	Source    string         `json:"source"`
	Questions []QuestionItem `json:"questions"`
	ThreadID  string         `json:"threadId"`
	Metadata  *jsjson.Object `json:"metadata"`
}

// QuestionResult is requestUserQuestion's answer.
type QuestionResult struct {
	Action  string           `json:"action"` // accept | decline | cancel
	Answers []QuestionAnswer `json:"answers,omitempty"`
}

// UpdateHooks are what the session's notifications and requests reach.
type UpdateHooks struct {
	OnCompaction         func(threadID string, s CompactionStatus)
	OnContextUsage       func(threadID string, totalTokens, contextWindow int)
	OnToolResult         func(ToolExecutionResult)
	streamsTool          func(toolCallID string) bool // acp.Model.StreamsTool, set by Observe
	RequestApproval      func(ctx context.Context, r ApprovalRequest) (Approval, error)
	RequestUserQuestion  func(ctx context.Context, r QuestionRequest) (QuestionResult, error)
	RecordReportedWindow func(key string, window int)
	// HookContext is toolHooksContext.getContext(): the calling source and
	// whether a subagent is running ("", false for a chat turn).
	HookContext func() (source string, subagent bool)
}

const maxTracked = 5000

type tracking struct {
	parents     map[string]string
	taskSession map[string]string
	async       map[string]bool
}

func (m *Manager) track() *tracking {
	if m.tracked == nil {
		m.tracked = &tracking{parents: map[string]string{}, taskSession: map[string]string{}, async: map[string]bool{}}
	}
	return m.tracked
}

// ToolParent is getAcpToolParent.
func (m *Manager) ToolParent(toolCallID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track().parents[toolCallID]
}

// nest records call as one of the Task parent's, for an agent whose updates
// don't say it (agysubagents.go).
func (m *Manager) nest(call, parent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.track()
	if len(t.parents) > maxTracked {
		t.parents = map[string]string{}
	}
	t.parents[call] = parent
}

// TaskSession is getAcpTaskSession.
func (m *Manager) TaskSession(taskToolCallID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track().taskSession[taskToolCallID]
}

// IsAsyncLaunch is isAcpAsyncLaunch.
func (m *Manager) IsAsyncLaunch(toolCallID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track().async[toolCallID]
}

func toPlain(o *jsjson.Object) map[string]any {
	var out map[string]any
	_ = json.Unmarshal(jsjson.MustMarshal(o), &out)
	return out
}

func fromPlain(v any) *jsjson.Object {
	b, _ := json.Marshal(v)
	d, _ := jsjson.Decode(b)
	o, _ := d.(*jsjson.Object)
	return o
}

func str(v any) string { s, _ := v.(string); return s }

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// requestThread is session.config.requestThreadId || session.threadId.
func (s *Session) requestThread() string {
	if s.Config.RequestThreadID != "" {
		return s.Config.RequestThreadID
	}
	return s.ThreadID
}

// Observe is setupSessionUpdateHandler: it installs the notification
// observer and the permission and elicitation handlers on model.
func (m *Manager) Observe(s *Session, model *acp.Model, h UpdateHooks) {
	if h.HookContext == nil {
		h.HookContext = func() (string, bool) { return "", false }
	}
	if IsAgyCommand(s.Config.Command) {
		s.agy = newAgySubagents(model.Inject, m.nest)
	}
	h.streamsTool = model.StreamsTool
	model.SetSessionUpdateObserver(func(n *jsjson.Object) *jsjson.Object { return m.observeUpdate(s, h, n) })
	model.SetElicitationHandler(func(ctx context.Context, _ string, params any) (any, error) {
		return m.elicitation(ctx, s, h, params)
	})
	model.SetPermissionRequestHandler(func(ctx context.Context, params *jsjson.Object) (any, error) {
		return m.permission(ctx, s, h, toPlain(params))
	})
}

// IsCurrent reports whether s is still the active session for its key.
func (m *Manager) IsCurrent(s *Session) bool {
	if s == nil {
		return false
	}
	return m.isCurrentSession(s)
}

func (m *Manager) isCurrentSession(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[s.Key] == s
}

func (m *Manager) observeUpdate(s *Session, h UpdateHooks, n *jsjson.Object) *jsjson.Object {
	plain := toPlain(n)
	update, _ := plain["update"].(map[string]any)
	if s.agy != nil && s.agy.fold(plain) {
		return nil
	}
	changed := false
	s.noteContextUsed(update) // for compacting at the set window (g_compactguard.go)
	// The patched client.sessionUpdate: compaction status, then parentage.
	if c := CompactionStatusOf(update); c != nil {
		if h.OnCompaction != nil {
			h.OnCompaction(s.requestThread(), *c)
		}
		if IsCompactionStatusOnly(c) {
			return nil
		}
		if c.Kind == CompactionFailed {
			nu := make(map[string]any, len(update))
			for k, v := range update {
				nu[k] = v
			}
			content := map[string]any{}
			if cm, ok := update["content"].(map[string]any); ok {
				for k, v := range cm {
					content[k] = v
				}
			}
			content["text"] = "\n\n" + c.Text
			nu["content"] = content
			update = nu
			plain["update"] = nu
			changed = true
		}
	}
	toolCallID := str(dig(update, "toolCallId"))
	parent := str(dig(update, "_meta", "claudeCode", "parentToolUseId"))
	isAsync, _ := dig(update, "_meta", "claudeCode", "toolResponse", "isAsync").(bool)
	if !isAsync && str(dig(update, "_meta", "claudeCode", "toolResponse", "status")) == "async_launched" {
		isAsync = true
	}
	m.mu.Lock()
	t := m.track()
	if parent != "" && toolCallID != "" {
		if len(t.parents) > maxTracked {
			t.parents = map[string]string{}
		}
		t.parents[toolCallID] = parent
		if sid := str(plain["sessionId"]); sid != "" {
			if len(t.taskSession) > maxTracked {
				t.taskSession = map[string]string{}
			}
			t.taskSession[parent] = sid
		}
	}
	if isAsync && toolCallID != "" {
		if len(t.async) > maxTracked {
			t.async = map[string]bool{}
		}
		t.async[toolCallID] = true
	}
	parentOf := t.parents[toolCallID]
	asyncOf := t.async[toolCallID]
	m.mu.Unlock()
	reportedWindow, hasWindow := ReportedWindowFromSessionUpdate(update, IsClaudeCodeAcp(s.Config.Command, s.Config.Args))
	if hasWindow && h.RecordReportedWindow != nil {
		if mid := s.CurrentModelID(); mid != "" {
			h.RecordReportedWindow(ContextWindowKey(s.ProviderID, mid), reportedWindow)
		}
	}
	// An agent can compact several times within one prompt. Publish its latest
	// measurement even when it falls, never a child or replaced session's.
	if s.Guard != nil && s.ThreadID == s.AlmaThreadID && m.isCurrentSession(s) {
		if liveUsed, ok := s.Guard.LiveContextUsed(str(plain["sessionId"]), update); ok {
			s.mu.Lock()
			s.liveCtxUsed = liveUsed
			s.mu.Unlock()
			if hasWindow && h.OnContextUsage != nil {
				window := reportedWindow
				if cw, ok := CompactWindowFor(s.Config); ok {
					window = cw
				}
				h.OnContextUsage(s.ThreadID, liveUsed, window)
			}
		}
	}
	if s.Guard != nil && IsReplyUsageUpdate(update) {
		s.Guard.NoteReply(str(plain["sessionId"]))
	}
	// A bare elapsed-time tick would open a nameless tool row
	// (progresstick.go); what it said about parentage is kept above.
	if IsProgressTick(update) {
		return nil
	}

	// The wrapped stream handler: commands, tool results, readable errors.
	switch str(update["sessionUpdate"]) {
	case "available_commands_update":
		var cmds []AvailableCommand
		if raw, err := json.Marshal(update["availableCommands"]); err == nil {
			_ = json.Unmarshal(raw, &cmds)
		}
		if cmds == nil {
			cmds = []AvailableCommand{}
		}
		m.SetAvailableCommands(s, cmds)
	case "tool_call", "tool_call_update":
		// ACP tool_call_update is an incremental patch: an omitted status means
		// still in_progress (matching ai/acp/stream.go), never completed.
		// A tool_call only reports a result here when its first packet is
		// already terminal (completed/failed, Discord: wankeycheng).
		status := str(update["status"])
		if status == "" {
			status = "in_progress"
		}
		if status != "completed" && status != "failed" || h.OnToolResult == nil {
			break // nothing to record yet: the stream shows a running call
		}
		name := str(update["title"])
		if name == "" {
			name = toolCallID
		}
		output := update["rawOutput"]
		if output == nil {
			output = update["content"]
		}
		output = m.redactOutput(output) // G340
		h.OnToolResult(ToolExecutionResult{ToolCallID: toolCallID, ToolName: name, Output: output, IsError: status == "failed",
			Status: status, ThreadID: s.requestThread(), ProviderID: s.ProviderID, ParentToolCallID: parentOf, AsyncAgentLaunched: asyncOf,
			InStream: h.streamsTool != nil && h.streamsTool(toolCallID)})
	}
	if out := WithReadableToolError(plain); changed || !sameMap(out, plain) {
		return fromPlain(out)
	}
	return n
}

func sameMap(a, b map[string]any) bool {
	return len(a) == len(b) && a["update"] != nil && b["update"] != nil &&
		jsjson.MarshalString(a["update"]) == jsjson.MarshalString(b["update"])
}

// formatRawInput is formatRawInputForDisplay.
func formatRawInput(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

func findOption(options []any, kinds ...string) map[string]any {
	for _, k := range kinds {
		for _, o := range options {
			if om, ok := o.(map[string]any); ok && om["kind"] == k {
				return om
			}
		}
	}
	return nil
}

// sessionAllowOptions are the adapters' "allow always" answers that end with
// the agent's session (codex-acp's option-ids.ts).
var sessionAllowOptions = map[string]bool{"allow_for_session": true, "allow_session": true, "allow_permissions_session": true}

// allowOption is the agent's option an approval answers with: its allow_once,
// also when the user picked "Allow in This Chat". That scope is Alma's own
// (toolapproval's grants, by thread), which answers the chat's next requests
// without a card. The agent's allow_always is wider than the button says:
// Claude Code writes it to the project's .claude/settings.local.json and
// Codex to ~/.codex/rules, so every other chat stopped asking too, for good,
// and Claude's exit from plan mode takes it as "bypass permissions"
// (Discord: humorce). An agent with no allow_once gets a session-long
// option, and only without one its allow_always.
func allowOption(options []any) map[string]any {
	if o := findOption(options, "allow_once"); o != nil {
		return o
	}
	for _, o := range options {
		if om, ok := o.(map[string]any); ok && om["kind"] == "allow_always" {
			if id, _ := om["optionId"].(string); sessionAllowOptions[id] {
				return om
			}
		}
	}
	return findOption(options, "allow_always")
}

func selected(optionID any, meta *jsjson.Object) *jsjson.Object {
	o := jsjson.Obj("outcome", "selected", "optionId", optionID)
	if meta != nil && meta.Len() > 0 {
		o.Set("_meta", meta)
	}
	return jsjson.Obj("outcome", o)
}

var cancelled = func() *jsjson.Object { return jsjson.Obj("outcome", jsjson.Obj("outcome", "cancelled")) }

func metadata(kv ...any) *jsjson.Object {
	o := jsjson.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		if s, isStr := kv[i+1].(string); isStr && s == "" && kv[i] == "source" {
			continue
		}
		if kv[i+1] == nil {
			continue
		}
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// PermissionToolName is acpPermissionToolName: what the card calls the tool.
// CodeBuddy sends neither a title nor a kind, only its own name for the tool;
// its cards said "Unknown Tool".
func PermissionToolName(toolCall map[string]any) string {
	for _, v := range []any{toolCall["title"], dig(toolCall, "_meta", "codebuddy.ai/toolName"), toolCall["kind"]} {
		if n := str(v); n != "" {
			return n
		}
	}
	return "Unknown Tool"
}

func (m *Manager) permission(ctx context.Context, s *Session, h UpdateHooks, params map[string]any) (any, error) {
	tc, _ := params["toolCall"].(map[string]any)
	toolCallID := str(tc["toolCallId"])
	toolName := PermissionToolName(tc)
	source, subagent := h.HookContext()
	thread := s.requestThread()
	options, _ := params["options"].([]any)
	result := func(r ToolExecutionResult) {
		if h.OnToolResult != nil {
			r.ToolCallID, r.ThreadID, r.ProviderID = toolCallID, thread, s.ProviderID
			h.OnToolResult(r)
		}
	}

	if q := ParsePermissionMeta(params["_meta"]); q != nil {
		name := str(tc["title"])
		if name == "" {
			name = "AskUserQuestion"
		}
		result(ToolExecutionResult{ToolName: name, Status: "permission-requested"})
		if h.RequestUserQuestion == nil {
			return cancelled(), nil
		}
		res, err := h.RequestUserQuestion(ctx, QuestionRequest{Source: q.Source, Questions: q.Questions, ThreadID: thread,
			Metadata: metadata("providerId", s.ProviderID, "toolCallId", toolCallID, "source", source, "isSubagent", subagent)})
		if err != nil {
			return nil, err
		}
		if res.Action == "cancel" {
			return cancelled(), nil
		}
		allow := findOption(options, "allow_once", "allow_always")
		if allow == nil && len(options) > 0 {
			allow, _ = options[0].(map[string]any)
		}
		if allow == nil {
			return cancelled(), nil
		}
		var meta *jsjson.Object
		if res.Action == "accept" {
			meta = PermissionOutcomeMeta(q, res.Answers)
		}
		return selected(allow["optionId"], meta), nil
	}

	result(ToolExecutionResult{ToolName: toolName, Status: "permission-requested"})
	raw := formatRawInput(tc["rawInput"])
	lines := []string{"ACP requested permission for tool: " + toolName}
	if k := str(tc["kind"]); k != "" {
		lines = append(lines, "Kind: "+k)
	}
	if raw != "" {
		// filter(Boolean) drops the '' separator.
		lines = append(lines, "Input:", raw)
	}
	md := metadata("providerId", s.ProviderID, "toolCallId", toolCallID, "toolName", toolName, "kind", tc["kind"], "isSubagent", subagent, "source", source)
	if h.RequestApproval == nil {
		return cancelled(), nil
	}
	ap, err := h.RequestApproval(ctx, ApprovalRequest{Source: "acp", Title: "Allow ACP Tool Permission?", Message: strings.Join(lines, "\n"),
		ConfirmLabel: "Allow", CancelLabel: "Deny", Type: "warning", ThreadID: thread, Metadata: md})
	if err != nil {
		return nil, err
	}
	allow := allowOption(options)
	reject := findOption(options, "reject_once", "reject_always")
	decision := &ApprovalDecision{Action: ap.Action, Reason: ap.DenyReason, DecidedAt: m.d.Now().UnixMilli()}
	switch {
	case ap.Approved && allow != nil:
		result(ToolExecutionResult{ToolName: toolName, Status: "approval-responded", ApprovalDecision: decision})
		m.d.Log("[ACP] Permission approved for %s: %s %s", s.Key, toolName, str(allow["kind"]))
		return selected(allow["optionId"], nil), nil
	case !ap.Approved && reject != nil:
		out := ap.DenyReason
		if out == "" {
			out = ap.Reason
		}
		result(ToolExecutionResult{ToolName: toolName, Output: nilIfEmpty(out), IsError: true, Status: "permission-denied", ApprovalDecision: decision})
		m.d.Log("[ACP] Permission denied for %s: %s %s", s.Key, toolName, ap.Reason)
		return selected(reject["optionId"], nil), nil
	}
	out := ap.Reason
	if ap.Approved {
		out = "missing-allow-option"
	}
	result(ToolExecutionResult{ToolName: toolName, Output: nilIfEmpty(out), IsError: true, Status: "permission-denied", ApprovalDecision: decision})
	return cancelled(), nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (m *Manager) elicitation(ctx context.Context, s *Session, h UpdateHooks, params any) (any, error) {
	q := ParseElicitation(params)
	if q == nil || h.RequestUserQuestion == nil {
		return jsjson.Obj("action", "decline"), nil
	}
	source, subagent := h.HookContext()
	var toolCallID any
	if r, ok := asRec(params); ok {
		if id, _ := r.get("toolCallId").(string); id != "" {
			toolCallID = id
		}
	}
	res, err := h.RequestUserQuestion(ctx, QuestionRequest{Source: q.Source, Questions: q.Questions, ThreadID: s.requestThread(),
		Metadata: metadata("providerId", s.ProviderID, "toolCallId", toolCallID, "source", source, "isSubagent", subagent)})
	if err != nil {
		return nil, err
	}
	switch res.Action {
	case "cancel", "decline":
		return jsjson.Obj("action", res.Action), nil
	}
	return jsjson.Obj("action", "accept", "content", ElicitationResponseContent(q, res.Answers)), nil
}

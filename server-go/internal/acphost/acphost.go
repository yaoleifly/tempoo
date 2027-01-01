// Package acphost runs ACP turns' agents in the Go server (B102): the
// acpsession.Manager that owns the agent processes, the session-update hooks
// server.ts installs (handleACPToolExecutionResult, the compaction
// broadcasts, the approval and question dialogs), and the per-thread state a
// turn reads (the denied tool calls and the permission-denial continuation).
package acphost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/secrets"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/userquestion"
)

// Hooks is the part of Node an ACP turn still needs (nodebridge.Client).
type Hooks interface {
	ACPHook(ctx context.Context, op string, body any, out any) error
}

// Broadcaster sends thread-sync broadcasts (threads.Service).
type Broadcaster interface {
	Broadcast(ctx context.Context, typ string, data any, partTypes []string) error
}

// Deps are the host's collaborators.
type Deps struct {
	Hooks   Hooks
	Threads Broadcaster
	DB      func() *sql.DB
	// APIPort is the local API port the agents' env points at.
	APIPort string
	// Spawn overrides the agent process launch (tests).
	Spawn  acp.SpawnFunc
	Stderr io.Writer
	// Manager overrides the session manager's deps (tests): Host, TurnDir,
	// ListProcesses and the like. Spawn, TurnContext, OnPendingCleanup and
	// APIPort are always the host's.
	Manager acpsession.ManagerDeps
	Log     func(format string, a ...any)
	// Questions is the Go dispatcher for AskUserQuestion cards; nil asks
	// Node's (the "question" and "cancel-questions" hooks).
	Questions *userquestion.Dispatcher
	// Approvals is the Go tool-approval dispatcher; nil asks Node's (the
	// "approval" hook).
	Approvals *toolapproval.Dispatcher
	// Secrets is the user's stored secrets as Go opens them (G340): the
	// env ones go into each agent's launch env and every value is masked
	// in its tool output. nil: none.
	Secrets func() []secrets.Value
	// LiveTurn: a turn of this server is streaming the thread's reply, and
	// saves that reply itself. nil: none ever is.
	LiveTurn func(threadID string) bool
}

// Host is the server's ACP host; one per server.
type Host struct {
	d    Deps
	mgr  *acpsession.Manager
	side *acpsession.SideChannel
	// redact masks the stored secrets in a text; nil without any source.
	redact func(string) string

	mu            sync.Mutex
	deniedThreads map[string]bool
	deniedIDs     map[string]map[string]bool
	resets        map[string]func()
	sources       map[string]string
	// compacting: threads whose agent reported a compaction's start and
	// not its end yet.
	compacting map[string]bool
	pins       map[*acp.Model]*acpsession.ModelPin
	// targets keep one ModelTarget per agent model, so the session
	// response's config options stay as the agent last answered across turns
	// (a fresh view would re-read session/new's and misjudge the current
	// effort as unchanged).
	targets map[*acp.Model]acpsession.ModelTarget
	// effortLevels is what was last reported to Node per provider/model.
	effortLevels map[string]string

	limitsMu  sync.Mutex
	limitsAt  time.Time
	limitsTTL time.Duration
	limitsMax int
}

// idleLimits is the reaper's settings, re-read at most every 15s.
func (h *Host) idleLimits() (time.Duration, int) {
	h.limitsMu.Lock()
	defer h.limitsMu.Unlock()
	if !h.limitsAt.IsZero() && time.Since(h.limitsAt) < 15*time.Second {
		return h.limitsTTL, h.limitsMax
	}
	h.limitsAt = time.Now()
	h.limitsTTL, h.limitsMax = 0, 0
	db := h.d.DB()
	if db == nil {
		return 0, 0
	}
	var raw string
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return 0, 0
	}
	h.limitsTTL, h.limitsMax = acpsession.IdleLimitsFromSettings([]byte(raw))
	return h.limitsTTL, h.limitsMax
}

const hookTimeout = 30 * time.Second

// New returns the host.
func New(d Deps) *Host {
	if d.Log == nil {
		d.Log = log.Printf
	}
	h := &Host{d: d, side: acpsession.NewSideChannel(),
		deniedThreads: map[string]bool{}, deniedIDs: map[string]map[string]bool{},
		resets: map[string]func(){}, sources: map[string]string{}, pins: map[*acp.Model]*acpsession.ModelPin{},
		targets: map[*acp.Model]acpsession.ModelTarget{}, effortLevels: map[string]string{}}
	md := d.Manager
	md.Spawn = acpsession.ModelSpawn(acpsession.ModelSpawnOptions{Stderr: d.Stderr, Spawn: d.Spawn, ToolProxyServer: acp.NodeToolProxyServer})
	md.TurnContext = acpsession.TurnFromContext
	md.EndAtReply = func(threadID string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return personal.IsBackgroundSource(h.sources[threadID])
	}
	md.APIPort = d.APIPort
	md.OnPendingCleanup = func(threadID string) {
		if d.Questions != nil {
			d.Questions.CancelThread(threadID)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
		defer cancel()
		if err := d.Hooks.ACPHook(ctx, "cancel-questions", map[string]string{"threadId": threadID}, nil); err != nil {
			d.Log("[ACP] cancel pending questions for %s: %v", threadID, err)
		}
	}
	if md.Log == nil {
		md.Log = d.Log
	}
	if d.Secrets != nil {
		if md.SecretEnv == nil {
			md.SecretEnv = func() map[string]string { return secrets.EnvValues(d.Secrets()) }
		}
		if md.Redact == nil {
			md.Redact = func(text string) string {
				if text == "" {
					return text
				}
				return secrets.RedactValues(d.Secrets(), text)
			}
		}
	}
	if md.IdleLimits == nil && d.DB != nil {
		md.IdleLimits = h.idleLimits
	}
	if md.CompactionMark == nil && d.DB != nil {
		md.CompactionMark = h.compactionMark
	}
	prevOnDispose := md.OnDispose
	md.OnDispose = func(s *acpsession.Session) {
		h.forgetSession(s)
		if prevOnDispose != nil {
			prevOnDispose(s)
		}
	}
	h.redact = md.Redact
	h.mgr = acpsession.NewManager(md)
	return h
}

// compactionMark is the thread's latest compaction indicator (Alma's own
// compactions write one; an agent's /compact does not), for
// acpsession.Deps.CompactionMark.
func (h *Host) compactionMark(threadID string) (string, bool) {
	db := h.d.DB()
	if db == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM chat_messages WHERE thread_id = ? AND metadata LIKE '%"isCompactionIndicator":true%' ORDER BY created_at DESC, id DESC LIMIT 1`, threadID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", true
	}
	return id, err == nil
}

// forgetSession drops per-model pin/target state when a session is retired
// (idle reap, cleanup, or config change) so dead *acp.Model instances are GC'd.
func (h *Host) forgetSession(s *acpsession.Session) {
	if s == nil {
		return
	}
	ma, ok := s.Agent.(*acpsession.ModelAgent)
	if !ok || ma == nil {
		return
	}
	m := ma.Model()
	if m == nil {
		return
	}
	h.mu.Lock()
	delete(h.pins, m)
	delete(h.targets, m)
	h.mu.Unlock()
}

// forgetThread drops per-thread turn bookkeeping for a cleaned-up thread.
func (h *Host) forgetThread(threadID string) {
	h.mu.Lock()
	delete(h.sources, threadID)
	delete(h.resets, threadID)
	delete(h.deniedThreads, threadID)
	delete(h.deniedIDs, threadID)
	h.mu.Unlock()
}

// Manager is the session manager (the slash-command and cleanup routes).
func (h *Host) Manager() *acpsession.Manager { return h.mgr }

// Model is getAIModel's 'acp' case for a Go turn: the thread's session (one
// agent per thread and provider), its update hooks, and the selected model
// pushed to the agent. tools are the turn's tools (the agent's MCP proxy).
func (h *Host) Model(ctx context.Context, p *nodebridge.TurnPrepareResponse, tools *ai.ToolSet) (provider.LanguageModel, error) {
	if p.ThreadID == "" {
		return nil, fmt.Errorf("Thread ID is required for ACP provider")
	}
	if p.ACP == nil {
		return nil, fmt.Errorf("ACP turn without a session config")
	}
	m, err := h.session(p.ThreadID, p.ProviderID, p.ACP.Config, p.ACP.Source)
	if err != nil {
		return nil, err
	}
	h.mgr.SetSessionModel(p.ThreadID, p.ProviderID, p.ModelID)
	m.ExpectSystemPrompt(p.SystemPrompt)
	if _, err := m.InitSession(ctx, tools); err != nil {
		// An agent that could not start: the turn says so, it does not
		// wait (Discord: tovelo).
		if said := agentStartFailure(p.ACP.Config, err); said != nil {
			h.d.Log("[ACP] Agent failed to start: %v", err)
			h.mgr.CleanupForProvider(p.ThreadID, p.ProviderID)
			return nil, said
		}
		h.d.Log("[ACP] Error initializing session: %v", err)
	}
	normalized := acpsession.NormalizeModelID(p.ACP.AcpCommand, p.ModelID)
	if normalized != p.ModelID {
		h.d.Log("[ACP] Normalized model ID: %q -> %q", p.ModelID, normalized)
	}
	h.mu.Lock()
	target := h.targets[m]
	if target == nil {
		target = acpsession.ModelTargetOf(m)
		h.targets[m] = target
	}
	pin := h.pins[m]
	if pin == nil {
		pin = &acpsession.ModelPin{}
		h.pins[m] = pin
		m.SetAfterStartSession(func(sctx context.Context) {
			pin.AfterStartSession(sctx, target)
		})
	}
	h.mu.Unlock()
	if p.ACP.AcpCommand == "agy-acp" && !acpsession.UsesModelConfigOption(target) {
		if normalized != "default" {
			if err := acpsession.SetConfigOption(ctx, target, "model", normalized); err != nil {
				h.d.Log("[ACP] Could not set agy-acp model %q: %v", normalized, err)
			} else {
				h.d.Log("[ACP] Applied agy-acp model config option: %s", normalized)
			}
		}
	} else {
		if method, err := pin.Sync(ctx, target, normalized); err != nil {
			h.d.Log("[ACP] Could not set session model %q: %v", normalized, err)
		} else {
			cur := m.CurrentModelID()
			if cur == "" {
				cur = "unknown"
			}
			h.d.Log("[ACP] Session model: requested %q via %s; agent reports %q", normalized, method, cur)
		}
	}
	// Thinking depth, after the model whose own effort option the agent
	// advertises (Claude Code "effort", codex-acp "reasoning_effort", agy "thought_level").
	if res, err := pin.SyncEffort(ctx, target, p.ACP.ReasoningEffort); err != nil {
		h.d.Log("[ACP] Could not set session effort %q: %v", p.ACP.ReasoningEffort, err)
	} else if res == acpsession.EffortApplied {
		h.d.Log("[ACP] Session effort: applied %q", p.ACP.ReasoningEffort)
	}
	// Fast, after the effort (codex-acp "fast-mode", only for a model with a
	// fast tier).
	if res, err := pin.SyncFast(ctx, target, p.ACP.FastMode, p.ACP.Ultrafast); err != nil {
		h.d.Log("[ACP] Could not set session Fast %v: %v", *p.ACP.FastMode, err)
	} else if res == acpsession.EffortApplied {
		h.d.Log("[ACP] Session Fast: applied %v (Ultrafast: %v)", *p.ACP.FastMode, p.ACP.Ultrafast)
	}
	if r := target.SessionResponse(); r != nil {
		h.reportEffortLevels(ctx, p.ProviderID, p.ModelID, acpsession.EffortValues(r), acpsession.SupportsFast(r), acpsession.SupportsUltrafast(r))
	}
	if db := h.d.DB(); db != nil {
		m.SetPendingNotices(trailingNoticesForACP(ctx, db, p.ThreadID, p.ProviderID))
	}
	return m, nil
}

// reportEffortLevels hands Node (recordAcpEffortLevels) the thinking-depth
// levels and the Fast option the agent advertises for the model, when they
// changed since the last report: Node stores them so the composer offers
// them.
func (h *Host) reportEffortLevels(ctx context.Context, providerID, modelID string, levels []string, fast, ultra bool) {
	if levels == nil {
		levels = []string{}
	}
	b, _ := json.Marshal(levels)
	if fast {
		b = append(b, "+fast"...)
	}
	if ultra {
		b = append(b, "+ultrafast"...)
	}
	key := providerID + "\x00" + modelID
	h.mu.Lock()
	last, seen := h.effortLevels[key]
	h.effortLevels[key] = string(b)
	h.mu.Unlock()
	if seen && last == string(b) {
		return
	}
	body := map[string]any{"providerId": providerID, "modelId": modelID, "levels": levels, "fast": fast, "ultrafast": ultra}
	if err := h.d.Hooks.ACPHook(ctx, "effort-levels", body, nil); err != nil {
		h.d.Log("[ACP] Could not report effort levels for %q: %v", modelID, err)
		h.mu.Lock()
		delete(h.effortLevels, key)
		h.mu.Unlock()
	}
}

// session is getOrCreateSession + cleanupOtherProvidersForThread +
// setupSessionUpdateHandler: the thread's agent for the provider, the
// thread's other agents stopped, its update hooks wired.
func (h *Host) session(threadID, providerID string, c nodebridge.TurnACPConfig, source string) (*acp.Model, error) {
	s, err := h.mgr.GetOrCreate(threadID, providerID, acpsession.SessionConfig{
		Command: c.Command, Args: c.Args, Cwd: c.Cwd, RequestThreadID: c.RequestThreadID,
		AuthMethodID: c.AuthMethodID, APIProviderEnv: c.APIProviderEnv, LinkedProviderID: c.LinkedProviderID,
		TargetModelID: c.TargetModelID, PassthroughModelIDs: c.PassthroughModelIDs, MCPServers: c.MCPServers,
		SpawnCwd: c.SpawnCwd, StdinFirst: c.StdinFirst, AdditionalDirectories: c.AdditionalDirectories, Ephemeral: c.Ephemeral, CompactWindow: c.CompactWindow,
	})
	if err != nil {
		return nil, err
	}
	h.mgr.CleanupOtherProviders(threadID, providerID)
	h.mu.Lock()
	h.sources[threadID] = source
	h.mu.Unlock()
	m := h.mgr.Wire(s, acpsession.UpdateHooks{
		OnCompaction:         h.onCompaction,
		OnContextUsage:       h.onContextUsage,
		OnToolResult:         h.onToolResult,
		RequestApproval:      h.requestApproval,
		RequestUserQuestion:  h.requestQuestion,
		RecordReportedWindow: h.recordWindow,
		HookContext: func() (string, bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.sources[threadID], false
		},
	})
	if m == nil {
		return nil, fmt.Errorf("ACP session for %s has no model", s.Key)
	}
	return m, nil
}

// StreamDeps are processACPFullStream's lookups for a turn.
func (h *Host) StreamDeps(onError func(error)) acpsession.StreamDeps {
	return acpsession.StreamDeps{
		ToolParent:    h.mgr.ToolParent,
		IsAsyncLaunch: h.mgr.IsAsyncLaunch,
		TaskSession:   h.mgr.TaskSession,
		SideChannel:   h.side,
		OnError:       onError,
		Log:           h.d.Log,
		Redact:        h.redact,
	}
}

var dupSuffixRE = lazyre.New(`_dup_\d+$`)

// Denied is shouldPauseTimer's denied check: the tool call (its _dup_N
// suffix stripped) was denied in this thread.
func (h *Host) Denied(threadID, toolCallID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := h.deniedIDs[threadID]
	return ids != nil && ids[dupSuffixRE.ReplaceAllString(toolCallID, "")]
}

// TakeDenial reports whether the thread had a permission denial since the
// last take and clears the thread's denied state.
func (h *Host) TakeDenial(threadID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	had := h.deniedThreads[threadID]
	delete(h.deniedThreads, threadID)
	delete(h.deniedIDs, threadID)
	return had
}

// ClearDenial forgets the thread's denied state (the turn ended).
func (h *Host) ClearDenial(threadID string) { h.TakeDenial(threadID) }

// CancelForSteer sends a soft ACP session/cancel for the thread's in-flight
// prompt so a mid-turn steering message can be folded without waiting for a
// long agent run to finish.
func (h *Host) CancelForSteer(threadID string) bool {
	if h == nil || h.mgr == nil {
		return false
	}
	return h.mgr.CancelForSteer(threadID)
}

// SetTimerReset is generationTimerResetRefs: a permission denial resets the
// turn's inactivity timer (nil unbinds).
func (h *Host) SetTimerReset(threadID string, reset func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if reset == nil {
		delete(h.resets, threadID)
		return
	}
	h.resets[threadID] = reset
}

func (h *Host) resetTimer(threadID string) {
	h.mu.Lock()
	f := h.resets[threadID]
	h.mu.Unlock()
	if f != nil {
		f()
	}
}

func (h *Host) broadcast(typ string, data any) {
	if h.d.Threads == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	if err := h.d.Threads.Broadcast(ctx, typ, data, nil); err != nil {
		h.d.Log("[ACP] broadcast %s: %v", typ, err)
	}
}

// LiveContextUsage returns the latest matching main-session usage_update.used
// when the session is still current and matches the thread's latest compaction.
func (h *Host) LiveContextUsage(threadID, providerID, modelID string) (used int, inflight bool, ok bool) {
	if h == nil || h.mgr == nil {
		return 0, false, false
	}
	s := h.mgr.Get(threadID, providerID)
	if s == nil || s.ThreadID != s.AlmaThreadID || !h.mgr.IsCurrent(s) {
		return 0, false, false
	}
	if modelID != "" {
		if cur := s.CurrentModelID(); cur != "" && cur != modelID {
			return 0, false, false
		}
	}
	used = s.LiveContextUsed()
	if used <= 0 {
		return 0, false, false
	}
	mark, markOK := h.compactionMark(threadID)
	if !markOK || mark != s.Config.CompactionMark {
		return 0, false, false
	}
	return used, s.Guard != nil && s.Guard.HasInflight(), true
}

// TurnContextUsed returns the latest matching usage_update.used recorded
// during the session's most recent prompt turn.
func (h *Host) TurnContextUsed(threadID, providerID string) int {
	if h == nil || h.mgr == nil {
		return 0
	}
	s := h.mgr.Get(threadID, providerID)
	if s == nil || s.ThreadID != s.AlmaThreadID || s.Guard == nil {
		return 0
	}
	return s.Guard.TurnContextUsed()
}

// onContextUsage publishes the active prompt's latest measured context usage
// so the gauge updates during long agent turns and drops after compaction.
func (h *Host) onContextUsage(threadID string, totalTokens, contextWindow int) {
	if threadID == "" || contextWindow <= 0 {
		return
	}
	usagePercent := math.Round(float64(totalTokens)/float64(contextWindow)*1000) / 10
	h.broadcast("context_usage_update", jsjson.Obj(
		"threadId", threadID,
		"totalTokens", totalTokens,
		"contextWindow", contextWindow,
		"usagePercent", usagePercent,
	))
}

// onCompaction is the agent's own context compaction, shown as Alma's.
func (h *Host) onCompaction(threadID string, s acpsession.CompactionStatus) {
	if threadID == "" {
		return
	}
	h.mu.Lock()
	if s.Kind == acpsession.CompactionStarted {
		if h.compacting == nil {
			h.compacting = map[string]bool{}
		}
		h.compacting[threadID] = true
	} else {
		delete(h.compacting, threadID)
	}
	h.mu.Unlock()
	if s.Kind == acpsession.CompactionStarted {
		h.broadcast("context_compaction_started", jsjson.Obj("threadId", threadID, "messageCount", 0, "byAgent", true))
		return
	}
	h.broadcast("context_compacted", jsjson.Obj("threadId", threadID, "originalTokens", 0, "compactedTokens", 0,
		"compactedMessageCount", 0, "success", s.Kind == acpsession.CompactionCompleted, "byAgent", true))
}

// EndCompaction closes a compaction the agent left open when its turn ended.
func (h *Host) EndCompaction(threadID string) {
	h.mu.Lock()
	open := h.compacting[threadID]
	h.mu.Unlock()
	if open {
		h.onCompaction(threadID, acpsession.CompactionStatus{Kind: acpsession.CompactionFailed})
	}
}

func (h *Host) requestApproval(ctx context.Context, r acpsession.ApprovalRequest) (acpsession.Approval, error) {
	var out acpsession.Approval
	if a := h.d.Approvals; a != nil {
		b, err := json.Marshal(r)
		if err != nil {
			return out, err
		}
		v, err := jsonx.Parse(b)
		if err != nil {
			return out, err
		}
		o, _ := jsonx.AsObject(v)
		dec := a.Request(ctx, toolapproval.InputFrom(o))
		err = json.Unmarshal(jsonx.Marshal(dec.JSON()), &out)
		return out, err
	}
	err := h.d.Hooks.ACPHook(ctx, "approval", r, &out)
	return out, err
}

func (h *Host) requestQuestion(ctx context.Context, r acpsession.QuestionRequest) (acpsession.QuestionResult, error) {
	var out acpsession.QuestionResult
	if q := h.d.Questions; q != nil {
		b, err := json.Marshal(r)
		if err != nil {
			return out, err
		}
		v, err := jsonx.Parse(b)
		if err != nil {
			return out, err
		}
		o, _ := jsonx.AsObject(v)
		res := q.Request(ctx, userquestion.InputFrom(o))
		err = json.Unmarshal(jsonx.Marshal(res.JSON()), &out)
		return out, err
	}
	err := h.d.Hooks.ACPHook(ctx, "question", r, &out)
	return out, err
}

func (h *Host) recordWindow(key string, window int) {
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	if err := h.d.Hooks.ACPHook(ctx, "reported-window", map[string]any{"key": key, "window": window}, nil); err != nil {
		h.d.Log("[ACP] record reported window: %v", err)
	}
}

// SideChannelResult is getSideChannelToolResult(id) from the host's store.
func (h *Host) SideChannelResult(toolCallID string) (output any, isError, ok bool) {
	r, ok := h.side.Get(toolCallID)
	return r.Output, r.IsError, ok
}

// onToolResult is handleACPToolExecutionResult.
func (h *Host) onToolResult(r acpsession.ToolExecutionResult) {
	if r.Status == "permission-denied" {
		h.mu.Lock()
		h.deniedThreads[r.ThreadID] = true
		if h.deniedIDs[r.ThreadID] == nil {
			h.deniedIDs[r.ThreadID] = map[string]bool{}
		}
		h.deniedIDs[r.ThreadID][r.ToolCallID] = true
		h.mu.Unlock()
		// The running turn saves its own copy of the step, which would end
		// as "no result was recorded" when the agent says nothing more of it.
		h.side.Record(r.ToolCallID, acpsession.SideChannelResult{Output: deniedText(r.Output), IsError: true})
	}
	if r.Status == "completed" || r.Status == "failed" {
		h.side.Record(r.ToolCallID, acpsession.SideChannelResult{Output: r.Output, IsError: r.IsError})
		// The result is on its way into the running turn too, which streams
		// it to the clients and saves the reply (about once a second and at
		// the end). Setting it in the stored row here as well read, rewrote
		// and re-sent the whole reply for every tool call (postmortem 709).
		if r.InStream && h.d.LiveTurn != nil && h.d.LiveTurn(r.ThreadID) {
			return
		}
	}
	found, err := h.updateToolPart(r)
	if err != nil {
		h.d.Log("[ACP] Error handling tool call update: %v", err)
	}
	if !found && err == nil {
		h.d.Log("[ACP] Tool part not found for toolCallId: %s", r.ToolCallID)
	}
	if r.Status == "permission-denied" {
		h.resetTimer(r.ThreadID)
	}
}

// updateToolPart finds the thread's stored part for the tool call and sets
// its state; Node saves the row and broadcasts it. A status with no stored
// state reports found without writing.
func (h *Host) updateToolPart(r acpsession.ToolExecutionResult) (bool, error) {
	if h.d.DB == nil {
		return false, nil
	}
	db := h.d.DB()
	if db == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	// Only a message that names the call: an id JSON writes as it is can be
	// looked for in the stored text (a "_dup_N" part's id contains it).
	query, args := `SELECT id, message FROM chat_messages WHERE thread_id = ? ORDER BY timestamp ASC`, []any{r.ThreadID}
	if plainID(r.ToolCallID) {
		query, args = `SELECT id, message FROM chat_messages WHERE thread_id = ? AND instr(message, ?) > 0 ORDER BY timestamp ASC`, append(args, r.ToolCallID)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	type row struct{ id, msg string }
	var all []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.msg); err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, x := range all {
		updated, state, ok := applyToolResult(x.msg, r)
		if !ok {
			continue
		}
		if updated == nil {
			return true, nil
		}
		if err := h.d.Hooks.ACPHook(ctx, "message-content", map[string]any{"messageId": x.id, "message": updated}, nil); err != nil {
			return true, err
		}
		h.d.Log("[ACP] Updated tool state for %s to %s", r.ToolCallID, state)
		return true, nil
	}
	return false, nil
}

// plainID: JSON writes the id without escaping anything.
func plainID(id string) bool {
	for i := 0; i < len(id); i++ {
		switch c := id[i]; {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '_', c == '-', c == '.', c == ':':
		default:
			return false
		}
	}
	return id != ""
}

// applyToolResult is the part update of handleACPToolExecutionResult on one
// stored message: ok when the message holds the tool call; updated nil when
// the status sets nothing.
func applyToolResult(raw string, r acpsession.ToolExecutionResult) (updated *jsjson.Object, state string, ok bool) {
	v, err := jsjson.DecodeString(raw)
	if err != nil {
		return nil, "", false
	}
	msg, isObj := v.(*jsjson.Object)
	if !isObj {
		return nil, "", false
	}
	pv, _ := msg.Get("parts")
	parts, _ := pv.([]any)
	idx := -1
	for i, pa := range parts {
		po, isPO := pa.(*jsjson.Object)
		if !isPO {
			continue
		}
		idv, has := po.Get("toolCallId")
		if !has {
			continue
		}
		id, _ := idv.(string)
		if id == r.ToolCallID || dupSuffixRE.ReplaceAllString(id, "") == r.ToolCallID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, "", false
	}
	part := parts[idx].(*jsjson.Object)
	if r.ParentToolCallID != "" && !truthy(part, "parentToolCallId") {
		part.Set("parentToolCallId", r.ParentToolCallID)
	}
	if r.AsyncAgentLaunched {
		part.Set("asyncAgentLaunched", true)
	}
	decision := func() {
		if r.ApprovalDecision != nil {
			part.Set("approvalDecision", decisionObj(r.ApprovalDecision))
		}
	}
	switch r.Status {
	case "completed", "failed":
		part.Set("output", plainToJS(r.Output))
		if r.IsError {
			part.Set("state", "output-error")
			// A result after the turn settled the part as "no result recorded"
			// replaces that error, which every client draws (Discord: spaghetti311).
			if et, _ := part.Get("errorText"); et == nil || et == "" || et == acpsession.NoToolResultRecorded {
				text, _ := r.Output.(string)
				if text == "" {
					text = "Tool execution failed"
				}
				part.Set("errorText", text)
			}
		} else {
			part.Set("state", "output-available")
			part.Delete("errorText")
		}
	case "permission-requested", "approval-requested":
		part.Set("state", "approval-requested")
	case "approval-responded":
		part.Set("state", "approval-responded")
		decision()
	case "permission-denied":
		part.Set("state", "permission-denied")
		part.Set("errorText", deniedText(r.Output))
		decision()
	default:
		return nil, "", true
	}
	msg.Set("parts", parts)
	st, _ := part.Get("state")
	s, _ := st.(string)
	return msg, s, true
}

// deniedText is what a refused step says.
func deniedText(output any) string {
	reason, isStr := output.(string)
	if !isStr {
		reason = "Permission denied"
	}
	return "Permission denied (" + reason + ")"
}

func truthy(o *jsjson.Object, k string) bool {
	v, ok := o.Get(k)
	if !ok || v == nil {
		return false
	}
	if s, isStr := v.(string); isStr {
		return s != ""
	}
	return true
}

func decisionObj(d *acpsession.ApprovalDecision) *jsjson.Object {
	o := jsjson.Obj("action", d.Action)
	if d.Reason != "" {
		o.Set("reason", d.Reason)
	}
	o.Set("decidedAt", d.DecidedAt)
	return o
}

// plainToJS turns a decoded tool output (plain maps) into jsjson values.
func plainToJS(v any) any {
	if v == nil {
		return nil
	}
	if _, ok := v.(string); ok {
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	out, err := jsjson.Decode(b)
	if err != nil {
		return v
	}
	return out
}

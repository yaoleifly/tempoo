package acp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// acp-system-prompt.ts: Alma's system prompt handed to an ACP agent the way
// the agent takes one, instead of a "System: " text block in a session's
// first prompt, which agy answered as a quote (X: @Xezn_w) and which Codex
// titled every session Alma started by ("Alma persona and behavior rules",
// X: @yuhaijun).

// SystemPromptResendInterval is how long a session keeps the system prompt
// it was given before a changed one goes again (acp-system-prompt.ts
// RESEND_INTERVAL_MS): Codex reloads the thread for new instructions. agy
// reads the whole conversation again after one, so an open agy session keeps
// the prompt it has, and a changed one goes when the session is next opened
// (GitHub #670, postmortem 727).
const SystemPromptResendInterval = 15 * time.Minute

// sysNow is the clock of the resend interval (tests move it).
var sysNow = time.Now

// SystemPromptChannel is how an agent takes a client's system prompt
// (acp-system-prompt.ts SystemPromptChannel); "" when it takes none.
type SystemPromptChannel string

const (
	// SystemPromptACP is ACP's systemPrompt {mode: append, content} on
	// session/new, load and resume (sessionCapabilities.systemPrompt:
	// codex-acp, Zed's claude-agent-acp).
	SystemPromptACP SystemPromptChannel = "acp"
	// SystemPromptAgy is _meta.antigravity.systemPrompt.append (agy).
	SystemPromptAgy SystemPromptChannel = "agy"
	// SystemPromptClaude is _meta.systemPrompt.append (acp-extension-claude,
	// which offers nothing: known by its agentInfo name). A resume of a
	// session it holds open keeps that session as it is.
	SystemPromptClaude SystemPromptChannel = "claude"
)

// AgentTakesSystemPromptAppend is agentTakesSystemPromptAppend: initialize's
// answer offers _meta.antigravity.systemPrompt.append.
func AgentTakesSystemPromptAppend(initResult *jsjson.Object) bool {
	caps, _ := mustGet(initResult, "agentCapabilities").(*jsjson.Object)
	meta, _ := mustGet(caps, "_meta").(*jsjson.Object)
	ag, _ := mustGet(meta, "antigravity").(*jsjson.Object)
	sp, _ := mustGet(ag, "systemPrompt").(*jsjson.Object)
	v, _ := mustGet(sp, "append").(bool)
	return v
}

// claudeMetaAgents read _meta.systemPrompt.append without offering it.
var claudeMetaAgents = map[string]bool{"acp-extension-claude": true, "@zed-industries/claude-code-acp": true, "claude-code-acp": true}

// AgentSystemPromptChannel is systemPromptChannel: how the agent takes a
// client's system prompt, from initialize's answer.
func AgentSystemPromptChannel(initResult *jsjson.Object) SystemPromptChannel {
	caps, _ := mustGet(initResult, "agentCapabilities").(*jsjson.Object)
	sc, _ := mustGet(caps, "sessionCapabilities").(*jsjson.Object)
	if _, ok := mustGet(sc, "systemPrompt").(*jsjson.Object); ok {
		return SystemPromptACP
	}
	if AgentTakesSystemPromptAppend(initResult) {
		return SystemPromptAgy
	}
	info, _ := mustGet(initResult, "agentInfo").(*jsjson.Object)
	if name, _ := mustGet(info, "name").(string); claudeMetaAgents[name] {
		return SystemPromptClaude
	}
	return ""
}

// WithSystemPromptAppend is withSystemPromptAppend: meta (a copy) with
// antigravity.systemPrompt.append set to text, its other keys kept.
func WithSystemPromptAppend(meta any, text string) *jsjson.Object {
	base, _ := meta.(*jsjson.Object)
	out := base.Clone()
	if out == nil {
		out = jsjson.NewObject()
	}
	ag, _ := mustGet(base, "antigravity").(*jsjson.Object)
	agOut := ag.Clone()
	if agOut == nil {
		agOut = jsjson.NewObject()
	}
	agOut.Set("systemPrompt", jsjson.Obj("append", text))
	out.Set("antigravity", agOut)
	return out
}

// SetSystemPrompt is withSystemPrompt: params carry text the channel's way,
// their other keys (and _meta's) kept. params is changed in place.
func SetSystemPrompt(params *jsjson.Object, channel SystemPromptChannel, text string) {
	base, _ := params.Get("_meta")
	switch channel {
	case SystemPromptACP:
		params.Set("systemPrompt", jsjson.Obj("mode", "append", "content", []any{jsjson.Obj("type", "text", "text", text)}))
	case SystemPromptAgy:
		params.Set("_meta", WithSystemPromptAppend(base, text))
	case SystemPromptClaude:
		b, _ := base.(*jsjson.Object)
		meta := b.Clone()
		if meta == nil {
			meta = jsjson.NewObject()
		}
		meta.Set("systemPrompt", jsjson.Obj("append", text))
		params.Set("_meta", meta)
	}
}

// SplitLeadingSystem is splitLeadingSystem: the system prompt (the leading
// system messages, joined) and the prompt without it. A system message
// further down (a legacy thread's) stays.
func SplitLeadingSystem(prompt provider.Prompt) (string, provider.Prompt) {
	i := 0
	var parts []string
	for i < len(prompt) && prompt[i].Role == provider.RoleSystem {
		if t := strings.TrimSpace(prompt[i].System); t != "" {
			parts = append(parts, t)
		}
		i++
	}
	return strings.Join(parts, "\n\n"), prompt[i:]
}

// sameText reports whether two texts differ in white space at most: the
// request joins the prompt's parts anew, and that is no change.
func sameText(a, b string) bool {
	return a == b || slices.Equal(strings.Fields(a), strings.Fields(b))
}

// ExpectSystemPrompt names the coming call's system prompt before the session
// is opened for it (InitSession), so that the session/new or session/resume
// carries it and no second session/resume has to bring it.
func (m *Model) ExpectSystemPrompt(system string) {
	if system = strings.TrimSpace(system); system == "" || !m.settings.SystemPromptAppend {
		return
	}
	m.mu.Lock()
	m.pendingSystem = system
	m.mu.Unlock()
}

// SessionSystemPrompt is the system prompt to reopen the session with
// (Settings.ResumeSystem): the last call's, else the one it holds; "" when
// the agent takes none.
func (m *Model) SessionSystemPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sysChannel == "" {
		return ""
	}
	if m.pendingSystem != "" {
		return m.pendingSystem
	}
	return m.appliedSystem.text
}

// withSystem puts the pending system prompt into session params when the
// agent takes one, and returns the text they carry ("" when none). A session
// opened again (reopen) before any call named one, for its slash commands,
// gets the one it had.
func (m *Model) withSystem(params *jsjson.Object, reopen bool) string {
	m.mu.Lock()
	text, channel := m.pendingSystem, m.sysChannel
	if text == "" && reopen {
		if text = m.appliedSystem.text; text == "" {
			text = m.settings.ResumeSystem
		}
	}
	m.mu.Unlock()
	if channel == "" || text == "" {
		return ""
	}
	SetSystemPrompt(params, channel, text)
	return text
}

// noteSessionOpened records the session's params (a resume names them
// again) and the system prompt they carried.
func (m *Model) noteSessionOpened(sessionID string, mcpServers []any, sent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionMCP = mcpServers
	if m.sessionID != sessionID {
		m.sessionConfig = nil
	}
	if sent != "" {
		m.appliedSystem = appliedSystem{session: sessionID, text: sent, at: sysNow()}
	} else if m.appliedSystem.session != sessionID {
		m.appliedSystem = appliedSystem{}
	}
}

func isCodexPromptAgent(name string) bool {
	switch name {
	case "@agentclientprotocol/codex-acp", "@zed-industries/codex-acp", "codex-acp":
		return true
	}
	return false
}

// rememberSessionConfig keeps explicit UI choices when an unused warm session
// must be replaced. Only successful writes to the current session count.
func (m *Model) rememberSessionConfig(params *jsjson.Object) {
	if params == nil || params.GetString("configId") == "" {
		return
	}
	value, ok := params.Get("value")
	if !ok {
		return
	}
	option := jsjson.Obj("configId", params.GetString("configId"), "value", value)
	if _, boolean := value.(bool); boolean {
		option.Set("type", "boolean")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if params.GetString("sessionId") != m.sessionID {
		return
	}
	m.sessionConfig = setSessionOption(m.sessionConfig, option)
}

func setSessionOption(options []any, option *jsjson.Object) []any {
	for i, v := range options {
		if o, _ := v.(*jsjson.Object); o.GetString("configId") == option.GetString("configId") {
			options[i] = option
			return options
		}
	}
	return append(options, option)
}

// Codex's deprecated models block uses e.g. "model[high]", while its
// model config option (and Alma's picker) uses "model". Prefer that option
// so restoring a base id does not call legacy set_model with an invalid id.
func sessionConfigModelID(resp *jsjson.Object) string {
	options, _ := mustGet(resp, "configOptions").([]any)
	for _, v := range options {
		o, _ := v.(*jsjson.Object)
		if o.GetString("category") == "model" || o.GetString("id") == "model" {
			if value := o.GetString("currentValue"); value != "" {
				return value
			}
		}
	}
	models, _ := mustGet(resp, "models").(*jsjson.Object)
	return models.GetString("currentModelId")
}

// replaceUnpromptedCodexSession runs under setupMu, before any prompt is sent.
// Codex's UI warmup session has no persisted rollout yet: resume cannot add its
// first developer instructions. Create it with the prompt instead (GitHub #308).
// Never replace loaded/resumed sessions or any session that has had a prompt.
func (m *Model) replaceUnpromptedCodexSession(ctx context.Context, conn *ClientSideConnection, mcpServers []any) (bool, error) {
	m.mu.Lock()
	id, text, applied := m.sessionID, m.pendingSystem, m.appliedSystem
	oldResponse, oldMCP := m.sessionResponse, m.sessionMCP
	replace := m.codexAgent && m.sysChannel == SystemPromptACP && id != "" && m.isFresh && text != "" && (applied.session != id || !sameText(applied.text, text))
	modelID, modeID, canClose := m.currentModelID, m.currentModeID, m.canClose
	options := append([]any(nil), m.sessionConfig...)
	m.mu.Unlock()
	if !replace {
		return false, nil
	}
	params, sent := m.sessionParams(mcpServers)
	if len(options) > 0 {
		initial, _ := mustGet(params, "configOptions").([]any)
		initial = append([]any(nil), initial...)
		for _, v := range options {
			option, _ := v.(*jsjson.Object)
			initial = setSessionOption(initial, option)
		}
		params.Set("configOptions", initial)
	}
	resp, err := conn.NewSession(ctx, params)
	if err != nil {
		return false, fmt.Errorf("create Codex session with system prompt: %w", err)
	}
	newID := resp.GetString("sessionId")
	if newID == "" || newID == id {
		return false, fmt.Errorf("Codex did not create a new session for the system prompt")
	}
	committed := false
	defer func() {
		closeID := id
		if !committed {
			// The old session is still unused and open. Keep its choices so a
			// failed model/mode restore cannot weaken the next retry's mode.
			m.mu.Lock()
			m.sessionID, m.sessionResponse = id, oldResponse
			m.currentModelID, m.currentModeID = modelID, modeID
			m.appliedSystem, m.sessionMCP, m.sessionConfig = applied, oldMCP, options
			m.mu.Unlock()
			closeID = newID
		}
		if canClose {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if _, err := conn.Connection().SendRequest(closeCtx, MethodSessionClose, jsjson.Obj("sessionId", closeID)); err != nil {
				logf("[ACP] Could not close unused Codex session: %v", err)
			}
		}
	}()
	m.noteSessionOpened(newID, mcpServers, sent)
	modes, _ := mustGet(resp, "modes").(*jsjson.Object)
	m.mu.Lock()
	m.sessionID, m.sessionResponse, m.resumed = newID, resp, false
	m.currentModelID, m.currentModeID = sessionConfigModelID(resp), modes.GetString("currentModeId")
	m.mu.Unlock()
	// The id the first session opened with is nobody's choice (Codex spells it
	// "model[effort]"): only a model set since is put back.
	opened, _ := mustGet(oldResponse, "models").(*jsjson.Object)
	if modelID != "" && modelID != opened.GetString("currentModelId") && modelID != m.CurrentModelID() {
		if err := m.SetModel(ctx, modelID); err != nil {
			return true, err
		}
	}
	if modeID != "" && modeID != m.CurrentModeID() {
		if err := m.SetMode(ctx, modeID); err != nil {
			return true, err
		}
	}
	m.applySessionDelay()
	m.runAfterStartSession(ctx)
	committed = true
	return true, nil
}

type appliedSystem struct {
	session string
	text    string
	at      time.Time
	// reopened: the session was opened again and had no call since. A changed
	// prompt may still go now: the agent has just read the session anew.
	reopened bool
}

// takeSystemPrompt readies a call's prompt: with SystemPromptAppend, the
// leading system messages wait in pendingSystem for the session params and
// rest is the prompt without them; system is "" when there are none.
func (m *Model) takeSystemPrompt(prompt provider.Prompt) (system string, rest provider.Prompt) {
	if !m.settings.SystemPromptAppend {
		return "", prompt
	}
	system, rest = SplitLeadingSystem(prompt)
	m.mu.Lock()
	m.pendingSystem = system
	m.mu.Unlock()
	return system, rest
}

// applySystemPrompt makes the session hold the call's system prompt (true),
// through session/resume when it holds another or none. False: the agent
// takes none, or the session holds none and could not be given it — the
// prompt then carries it inline.
func (m *Model) applySystemPrompt(ctx context.Context, system string) bool {
	if system == "" {
		return false
	}
	m.setupMu.Lock()
	defer m.setupMu.Unlock()
	m.mu.Lock()
	channel, canResume, conn, sessionID := m.sysChannel, m.canResume, m.conn, m.sessionID
	applied, mcpServers, ephemeral := m.appliedSystem, m.sessionMCP, m.ephemeralLocked()
	m.mu.Unlock()
	if channel == "" || conn == nil || sessionID == "" {
		return false
	}
	held := applied.session == sessionID
	if held && sameText(applied.text, system) {
		m.mu.Lock()
		m.appliedSystem.reopened = false
		m.mu.Unlock()
		return true
	}
	// A change waits for the next opening (agy) or out the interval
	// (SystemPromptResendInterval).
	if held && !applied.reopened && (channel == SystemPromptAgy || sysNow().Sub(applied.at) < SystemPromptResendInterval) {
		return true
	}
	// acp-extension-claude keeps a session it holds open as it is; Codex
	// refuses a new system prompt for one it doesn't save, which gets the
	// current one when it is next opened.
	if !canResume || channel == SystemPromptClaude || ephemeral {
		return held
	}
	if mcpServers == nil {
		mcpServers = []any{}
	}
	params := m.withAdditionalDirectories(jsjson.Obj("sessionId", sessionID, "cwd", m.sessionCwd(false), "mcpServers", mcpServers))
	if m.settings.Session != nil {
		if base, ok := m.settings.Session.Get("_meta"); ok {
			params.Set("_meta", base)
		}
	}
	SetSystemPrompt(params, channel, system)
	if _, err := conn.ResumeSession(ctx, params); err != nil {
		logf("[ACP] Could not hand the system prompt to the agent: %v", err)
		return held
	}
	m.mu.Lock()
	m.appliedSystem = appliedSystem{session: sessionID, text: system, at: sysNow()}
	m.mu.Unlock()
	logf("[ACP] Handed the system prompt to the agent (%s, %d chars, session %s)", channel, len(system), sessionID)
	return true
}

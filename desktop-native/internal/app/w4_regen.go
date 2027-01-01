package app

import (
	"errors"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// w4_regen.go: regenerate with the composer's selections (ChatMessageCard
// retryAssistantMessage / retryFromConversationEnd). Tools, MCP servers and
// reasoning effort come from the thread's composer; fastMode is omitted, as
// origin does ("omitted = the thread's choice"). A click while the thread is
// generating stops it first, on the same socket, so the stop lands first.

// w4RegenPayload is the generate_response body for a retry of the thread.
func (a *App) w4RegenPayload(threadID string) map[string]any {
	m := a.cmpModel(a.pickModelFor(threadID))
	tools := a.cmpTools(threadID)
	var toolsAPI any = []string{cmpAuto}
	mcp := a.cmp.mcp[threadID]
	if tools.auto {
		mcp = a.cmpEnabledMCP()
	} else {
		toolsAPI = cmpSelJSON(tools)
	}
	if mcp == nil {
		mcp = []string{}
	}
	payload := map[string]any{
		"threadId":            threadID,
		"tools":               toolsAPI,
		"enabledMCPServerIds": mcp,
		"model":               a.pickModelFor(threadID),
		"userMessage":         nil,
		"fromQuickChat":       false,
	}
	if a.cmpSupportsReasoning(m) {
		payload["reasoningEffort"] = a.cmpEffort(threadID, m)
	}
	a.ux34Restrict(threadID, payload) // ux34_side_agent.go: a side question reads
	return payload
}

// w4Regenerate retries assistantID (or, when it is "", regenerates from the
// conversation end). Stopping only when something is generating: stopping
// an idle thread broadcasts a spurious thread_generating:false.
func (a *App) w4Regenerate(threadID, assistantID string) {
	sock := a.socket
	if sock == nil {
		return
	}
	a.cmpInit()
	if assistantID == "" {
		// The reply is off the screen while it is being replaced, so the row
		// pressed again has none after it.
		assistantID = a.redoTarget(a.states[threadID]) // y2_retry.go
	}
	payload := a.w4RegenPayload(threadID)
	var redo *threadRedo
	if assistantID != "" {
		payload["retryOfMessageId"] = assistantID
		redo = a.redoStart(threadID, assistantID, false)
	} else {
		payload["regenerate"] = true
		a.fa1RetryEndStart(threadID) // fa1_edit.go: onRetryStart('')
	}
	stop := func() error { return nil }
	if a.generating[threadID] {
		if redo != nil {
			redo.stops++ // its end is not this retry's
		}
		stop = a.ux34Sender(threadID, sock, "stop_generation", map[string]any{"threadId": threadID, "goesOn": true})
	}
	send := a.ux34Sender(threadID, sock, "generate_response", payload) // ux34_side_agent.go
	go func() {
		_ = stop()
		err := send()
		a.update(func() {
			if err == nil {
				a.redoSent(threadID, redo)
				return
			}
			a.redoFailed(threadID, redo)
			if !errors.Is(err, api.ErrTakenBack) {
				a.showToast("Couldn't regenerate: " + sendWhy(err))
			}
		})
	}()
}

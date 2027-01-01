package turns

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// B102: ACP turns. streamTurn's isAcpProvider differences: the agent is a
// thread's ACP session (acphost.Host), the history replay is bounded, the
// call is one step (the agent runs its own tool loop), snapshots come from
// processACPFullStream, a denied tool does not pause the inactivity timer,
// steering folds without the response messages, and a permission denial
// auto-continues in a new bubble instead of the same-bubble auto-continue.

// maxACPDenialContinuations is MAX_ACP_DENIAL_CONTINUATIONS.
const maxACPDenialContinuations = 3

// ACPHost runs ACP turns' agents (*acphost.Host).
type ACPHost interface {
	// Model is the thread's agent model, its hooks wired and the selected
	// model pushed; ctx carries the turn (acpsession.WithTurn).
	Model(ctx context.Context, p *nodebridge.TurnPrepareResponse, tools *ai.ToolSet) (provider.LanguageModel, error)
	// StreamDeps are processACPFullStream's lookups.
	StreamDeps(onError func(error)) acpsession.StreamDeps
	// Denied: the tool call was denied in the thread.
	Denied(threadID, toolCallID string) bool
	// TakeDenial reports and clears the thread's permission denial.
	TakeDenial(threadID string) bool
	// ClearDenial forgets the thread's denied state.
	ClearDenial(threadID string)
	// SetTimerReset binds the thread's inactivity-timer reset (nil unbinds).
	SetTimerReset(threadID string, reset func())
	// EndCompaction closes the agent's own compaction when the turn ends
	// with it still open: a stopped agent may never report its end.
	EndCompaction(threadID string)
}

// acpSteerCanceller is an optional capability on ACPHost (*acphost.Host) to
// send a soft session/cancel for an in-flight ACP prompt when a mid-turn
// steering message arrives.
type acpSteerCanceller interface {
	CancelForSteer(threadID string) bool
}

// acpContextUsedReader is an optional capability on ACPHost (*acphost.Host) to
// read the latest matching usage_update.used for the most recent ACP turn.
type acpContextUsedReader interface {
	TurnContextUsed(threadID, providerID string) int
}

// acpSteerPoll is how often an ACP turn polls for a queued steering message
// while its prompt is in flight.
var acpSteerPoll = 250 * time.Millisecond

// ACPBridge is the Node side of an ACP turn's continuation
// (*nodebridge.Client).
type ACPBridge interface {
	TurnACPContinue(ctx context.Context, turnID string) (*nodebridge.TurnACPContinueResponse, error)
}

// toolPausedExcept is shouldPauseTimer for ACP: a tool part waiting on its
// result pauses the timer unless its call was denied.
func toolPausedExcept(parts []ai.UIMessagePart, denied func(toolCallID string) bool) bool {
	for _, p := range parts {
		if strings.HasPrefix(p.Type, "tool-") && p.State == ai.ToolStateInputAvailable && !denied(p.ToolCallID) {
			return true
		}
	}
	return false
}

// resetWatchdog is generationTimerResetRefs' current(): the live
// iteration's inactivity timer starts over.
func (t *turn) resetWatchdog() {
	t.mu.Lock()
	wd := t.wd
	t.mu.Unlock()
	if wd != nil {
		wd.reset()
	}
}

// acpAfterDenial is the next prompt after a refused tool: the messages so
// far, what the agent said in the bubble that just ended, and "continue".
// The agent's words have to stand between the two user messages: a session
// that is already running is sent the user messages at the end of the list,
// so without them the request went out a second time in front of "continue"
// and the agent asked for the same tool again.
func acpAfterDenial(current []ai.ModelMessage, ended *ai.UIMessage) []ai.ModelMessage {
	said := "(The user refused permission for a tool call.)"
	if ended != nil {
		if text := assistantResponseText(ended.Parts); text != "" {
			said = text + "\n\n" + said
		}
	}
	return append(append([]ai.ModelMessage{}, current...),
		ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "text", Text: said}}},
		ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "continue"}}})
}

// acpContinue has Node save the 'continue' user message and retarget the
// turn's assistant row to the next bubble; a Node-less turn's is Go's
// (G279), which also answers the next bubble's insert options (nil: Node
// placed it).
func (t *turn) acpContinue() (*nodebridge.TurnACPContinueResponse, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	if t.nodeLess() {
		return t.acpContinueLocal(ctx)
	}
	b, ok := t.r.Bridge.(ACPBridge)
	if !ok {
		return nil, nil, errors.New("bridge has no ACP continuation")
	}
	r, err := b.TurnACPContinue(ctx, t.p.TurnID)
	return r, nil, err
}

// acpContinueLocal is goTurnAcpContinue for a turn Node holds no side of:
// the 'continue' row (Runner.ACPContinueRow), then the next bubble's ids
// and its place at the active path's end. The denial was cleared by
// TakeDenial; the in-flight bubble is the turn's storage id.
func (t *turn) acpContinueLocal(ctx context.Context) (*nodebridge.TurnACPContinueResponse, []byte, error) {
	if t.isAborted() {
		return &nodebridge.TurnACPContinueResponse{Aborted: true}, nil, nil
	}
	if t.r.ACPContinueRow == nil || t.r.DB == nil || t.r.DB() == nil {
		return nil, nil, ErrNodeLess
	}
	threadID := t.p.ThreadID
	if !t.r.ACPContinueRow(ctx, threadID) {
		return nil, nil, errors.New("the continuation message was not written")
	}
	path, err := threadActivePath(ctx, t.r.DB(), threadID)
	if err != nil {
		return nil, nil, err
	}
	uiID := dbrow.NewID()
	return &nodebridge.TurnACPContinueResponse{MessageStorageID: threadID + "--" + uiID, UIMessageID: uiID}, jsonx.Marshal(appendInsertOptions(path)), nil
}

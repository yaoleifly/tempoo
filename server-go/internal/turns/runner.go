// Package turns drives a chat turn's stream in Go (server-go PLAN.md, "B3
// design"). Node prepares the turn (prompt, tools, row ids), hands it over
// the /ws/threads bridge socket as turn_run, runs the tools
// (/__alma_go/turn/tool), writes the assistant row (/turn/row), owns the
// steering queue (/turn/steering) and finalizes (/turn/finish). Go runs the
// streamText loop of streamTurn: the model call, the snapshot loop with its
// message_delta broadcasts, the inactivity watchdog, steering folds and
// same-bubble auto-continues.
package turns

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"math"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/anthropic"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openai"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/hermes"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/snapshots"
	"github.com/yetone/alma/server-go/internal/tasks"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/userquestion"
	"github.com/yetone/alma/server-go/internal/userwait"
)

// Bridge is the Node side of a Go-driven turn (*nodebridge.Client).
type Bridge interface {
	TurnRow(ctx context.Context, req nodebridge.TurnRowRequest) (*nodebridge.TurnRowResponse, error)
	TurnSteering(ctx context.Context, req nodebridge.TurnSteeringRequest) (*nodebridge.TurnSteeringResponse, error)
	TurnTool(ctx context.Context, req nodebridge.TurnToolRequest) (*nodebridge.TurnToolResponse, error)
	TurnToolResult(ctx context.Context, req nodebridge.TurnToolResultRequest) (*nodebridge.TurnToolResponse, error)
	TurnFinish(ctx context.Context, req nodebridge.TurnFinishRequest) (*nodebridge.TurnFinishResponse, error)
	TurnValidate(ctx context.Context, req nodebridge.TurnValidateRequest) (*nodebridge.TurnValidateResponse, error)
	TurnTrace(ctx context.Context, req nodebridge.TurnTraceRequest) error
	TurnAbort(ctx context.Context, req nodebridge.TurnAbortRequest) error
}

// Broadcaster sends thread-sync broadcasts through Node (*threads.Service).
type Broadcaster interface {
	Broadcast(ctx context.Context, typ string, data any, partTypes []string) error
	Fence(ctx context.Context) error
}

// ModelFunc builds the turn's language model on the given fetch.
type ModelFunc func(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error)

// Runner runs the turns Node hands to Go; it implements threads.TurnRunner.
type Runner struct {
	Bridge  Bridge
	Threads Broadcaster
	DB      func() *sql.DB
	// RowReindex (go-bridge(row-reindex)) is msgindex.Reindex, which turns
	// cannot import (msgindex → refs → threadshttp → toolgen → turns):
	// the settle-time search reindex of row id; inGo=false hands it to
	// Node (msgindex.ErrNode). Unset, Node reindexes.
	RowReindex func(ctx context.Context, db *sql.DB, id string) (inGo bool, err error)
	// TurnRows (G7 (d) step 2, rowlocal.go), when set, writes the assistant
	// row's first and stopped ops in Go. Unset, Node's ops write them.
	TurnRows TurnRowStore
	// DataDir and PublicPort place the gallery cache (<DataDir>/gallery_cache)
	// and its URLs (http://localhost:<PublicPort>/api/gallery/cache/…) for a
	// row with images (rowimages.go); unset, Node writes such rows.
	DataDir    string
	PublicPort int
	// Fetch is the network fetch under Node's wrappers (default: the
	// proxy-aware global client).
	Fetch providerutils.FetchFunc
	// Model defaults to the custom (OpenAI-compatible) provider in the DB.
	Model ModelFunc
	// MCP (B7) is the Go server's MCP manager (nil: none, and a turn's MCP
	// calls go through Node).
	MCP func() MCPHost
	// IAB is the Go server's in-app browser host (nil, or a nil result:
	// none, and the Browser* tools go through Node).
	IAB func() IABHost
	// Browser is where the Browser* tools go when that is not IAB: a server
	// without the desktop app has a browser of its own (nil: IAB).
	Browser func() IABHost
	// ChromeRelay is the Go server's Chrome extension hub (nil, or a nil
	// result: Node runs the ChromeRelay* tools).
	ChromeRelay func() ChromeRelayHost
	// Bun is the Go server's Bun sandbox for the native run_script (nil, or
	// a nil result: Node runs run_script).
	Bun func() BunHost
	// Archive, when it returns non-nil, is the Go thread archiver's
	// ArchiveThread (the archiver group on): a finished turn reports to it
	// instead of finalizeTurn's POST to /__alma_go/archive-node.
	Archive func() func(threadID string)
	// Title (G5a, title.go), when it returns non-nil, schedules a thread's
	// completion-pass title in Go (the Go title service's
	// ScheduleCompletionTitle, its fallback asked of Node).
	Title func() func(ctx context.Context, threadID string)
	// FollowTitle, when it returns non-nil, is followThreadTitle for a
	// Node-less turn (the Go title service's FollowTitle): Node's
	// finalizeTurn, which runs it for the others, never sees that turn.
	FollowTitle func() func(ctx context.Context, threadID string)
	// AfterTurn (G5c, afterturn.go), when set, is the after-turn steps Go
	// offers a turn and how it runs the due ones for a stored message
	// (internal/afterturn.Service).
	AfterTurn AfterTurnHost
	// TurnFiles (G247), when it returns non-nil, records a turn's files
	// under attachments/ and in their messages (recordTurnAttachments, the
	// server's G142 recorder); false leaves the history's steps to Node.
	TurnFiles func() func(ctx context.Context, threadID string) bool
	// OnEnd (B24) runs when a turn's runner returns, after TurnFinish.
	OnEnd func(threadID, turnID string)
	// FinishFacts (G7 (c), finishanswer.go), when set, reads the Node
	// state finalizeTurn's answer reads, for Go's build of that answer.
	FinishFacts func(ctx context.Context, p *nodebridge.TurnPrepareResponse) *FinishFacts
	// Prepare (G7c, turnprep.Check) compares Go's build of the request
	// with turn_run's (one that names a prepareId) and adopts what agrees.
	Prepare func(p *nodebridge.TurnPrepareResponse)
	// BotBashEnv is what a command of threadID's turn carries to say which
	// bot runs it (ALMA_BOT_ID, ALMA_TURN_TOKEN, ALMA_ROOM_ID); botbashenv.go.
	BotBashEnv func(threadID string) map[string]string
	// RetryAttempt (G7 (d) step 5) is told, before Go's retry shell asks
	// Node for the next attempt of a send Go entered, the counts that
	// attempt goes on from: its prepare is the entered send's again.
	RetryAttempt func(threadID string, st nodebridge.TurnRetryState)
	// SteerQueue (B28), when set, is the registry's steering queue for a
	// thread (genreg.Steers): the step check reads it after a fence instead
	// of asking Node, and the take and the finish carry it to Node's mirror.
	SteerQueue func(threadID string) []string
	// NeedNode (G7 (d) step 5), when set, starts the lazy Node child and
	// waits for it (nodechild.Supervisor.Need): a Node-less turn's tool call
	// runs on Node's tool shell. nil: Node is not lazy.
	NeedNode func(ctx context.Context, reason string) error
	// NodeIdle (G460), when set, reports that no Node process exists (the
	// lazy child was not asked for), so Node's shellManager holds no shell:
	// BashOutput and KillShell of a shell Go does not hold answer as Node's
	// would, not found, instead of waking it.
	NodeIdle func() bool
	// BgShells (G28b), when set, keeps a Node-less turn's background-shell
	// notices in Go while Node is idle ("done", "consumed", "shell-start",
	// "shell-end"): true = Go took the op, false = Node's, as before.
	BgShells func(req nodebridge.TurnBashRequest) bool
	// LeadBash (G222), when set, is leadBashGate: a lead chat's denial of
	// a Bash command ("" when it may run, or the chat does not lead).
	LeadBash func(threadID, command string) string
	// BashPR (G30), when set, is the Bash tool's PR detection in Go
	// (workspaces.DetectPR): true = done, false = the "pr" op goes to Node.
	BashPR func(ctx context.Context, req nodebridge.TurnBashRequest) bool
	// SteerBodies (B30), when set, is the registry's queue and its bodies
	// from one read (genreg.SteerSnapshot): the take carries both, and Node
	// folds Go's bodies.
	SteerBodies func(threadID string) ([]string, []json.RawMessage)
	// RememberOverhead (G4c), when set, writes the thread's remembered
	// fixed overhead (threadshttp.RememberFixedOverhead): with the Threads
	// socket, a step's remember is Go's (compact_overhead.go).
	RememberOverhead func(ctx context.Context, threadID string, tokens float64) error
	// GenEntry (lifecycle slice D5) reads the registry's entry for a
	// thread (genreg.Get): settleTurnEnd's takeover read. nil, or no
	// Starter: settleTurnEnd stays Node's.
	GenEntry func(threadID string) (owner, turnID string, ok bool)
	// Starter (lifecycle slice D5) claims an idle thread and sends the
	// turn Go starts on it (threads.Service): the late-steer follow-up.
	Starter TurnStarter
	// EndGen (lifecycle endgame F3, gendelete.go): deletes the Go turn's
	// generation in Go's registry and Node's mirror at its end.
	EndGen func(threadID, turnID string) bool
	// G25 (localretry.go): a Node-less turn's retry shell. FixStuck is
	// fixMessageStuckToolStates (the row for message_updated, or nil);
	// DiscardFailed is discardFailedAssistantMessage (the thread row for
	// thread_updated, or nil); LocalRetry builds the next attempt's request
	// (the server's idleRequest), why when it could not; RetakeGen hands the
	// thread's generation to the next attempt (genreg.Retake).
	FixStuck      func(ctx context.Context, rowID, errorText string) *jsonx.Object
	DiscardFailed func(ctx context.Context, threadID, rowID string) *jsonx.Object
	// RollbackReplacement (G26) is rollbackFailedReplacement for a retry's
	// empty attempt (the thread row for thread_updated, or nil).
	RollbackReplacement func(ctx context.Context, threadID, targetID, replacementID string) *jsonx.Object
	LocalRetry          func(ctx context.Context, threadID string, st nodebridge.TurnRetryState) (*nodebridge.TurnPrepareResponse, string)
	RetakeGen           func(threadID, oldTurn, newTurn string) bool
	// NextModel (fallback.go) is the model a generation of threadID goes on
	// with when the last of tried failed for good; "" none.
	NextModel func(ctx context.Context, threadID string, tried []string) string
	// PushCall (lifecycle endgame F4, finishpush.go): a turn's finish or end
	// state as a push on the bridge socket (threads.Service.PushTurnCall).
	PushCall func(ctx context.Context, call string, body, out any) error
	// PersistCompaction (request build R7a, presend.go) writes a pre-send
	// compaction's marks and indicator in one transaction
	// (threadshttp.PersistCompactionBody); it answers the time clues Node indexes.
	PersistCompaction func(ctx context.Context, db *sql.DB, body []byte) ([]string, error)
	// PresendPersisted (G7 (d) step 7) is presendPersistCall's op persisted
	// for a Node-less turn: the indexing and the rows' broadcasts
	// (threadshttp.Service.PresendPersisted).
	PresendPersisted func(ctx context.Context, threadID, indicatorID string, compacted, clues []string)
	// ClaudeSub, when it returns non-nil, is the Go owner of the Claude
	// subscription tokens: claude-subscription turns run in Go.
	ClaudeSub func() ClaudeSubAuth
	// Copilot, when it returns non-nil, is the Go owner of the Copilot
	// accounts: copilot turns run in Go.
	Copilot func() CopilotAuth
	// ACP (B102), when it returns non-nil, runs ACP turns' agents in Go
	// (acphost.Host); a prepared turn with an ACP config needs it.
	ACP func() ACPHost
	// Remote is the Go server's remote daemon client (remotehosts.Daemons)
	// for the file tools in a remote workspace (native_remote.go). nil: Node
	// runs them.
	Remote RemoteFS
	// ToolCookies is toolCookieJar.headerFor for the native WebFetch and
	// WebSearch (protocol, lower-case hostname, pathname); an error leaves
	// the call to Node. nil: no cookies are sent.
	ToolCookies func(protocol, host, pathname string) (string, error)
	// ToolText is generateText on the tool model's provider
	// (getAIModelByProviderId, default usage) for the native ToolSearch: ok
	// is false for Node's null model, and ErrToolTextNode means nothing was
	// sent and the call is Node's. nil: ToolSearch stays in Node.
	ToolText func(ctx context.Context, providerID, modelID, instructions, prompt string) (text string, ok bool, err error)
	// Todos is the Go server's todo store (getTodosForThread) for
	// SlashCommand /todo. nil: /todo stays in Node.
	Todos func(threadID string) []any
	// Questions is the Go server's AskUserQuestion dispatcher. nil:
	// AskUserQuestion stays in Node.
	Questions *userquestion.Dispatcher
	// Approvals is the Go server's tool approval dispatcher, for native
	// Bash's gate (bash_gate.go). nil: the gate stays in Node.
	Approvals *toolapproval.Dispatcher
	// Pricing (runlimits.go) is a model's ModelPricing for "provider:model"
	// (nil: unknown), for the turn's cost cap; unset, only the time cap
	// applies.
	Pricing func(ctx context.Context, model string) any
	// PTC is the Go server's run_script session host (G3c step 4); nil
	// leaves the session to Node (the bridge's ptc ops).
	PTC PTCHost
	// Tasks is the Go server's copy of taskManager's records for the native
	// TaskOutput. nil, or not Ready: TaskOutput stays in Node.
	Tasks *tasks.Mirror
	// PersonalGate (G178) is toolHooks' noteToolCall then the personal
	// gate, on the Go personal agent: block is the tool's result when
	// not "". ok=false: no agent here, so Node's hooks run them.
	PersonalGate func(ctx context.Context, toolName string, input json.RawMessage, threadID, source, userMessageID string) (block string, ok bool)
	// PersonalHeld (G178) is DirectBlocked: the agent's main thread or a
	// background turn, whose Task and run_script stay in Node (the tools
	// they run inside are held to the gate there).
	PersonalHeld func(ctx context.Context, threadID, source string) bool
	// ToolsList (PM-502) is every tool a thread may call (GET
	// /api/tools/list's body), for a script's listTools(); ok false: Node's.
	ToolsList func(ctx context.Context, threadID string) (body []byte, ok bool)
	// TaskResolve is the Task call's input resolution in Go
	// (taskresolve.Resolver): errText is the error Node's Task throws, and
	// ErrTaskResolveNode (or any error) hands the call to Node. nil: the
	// native Task asks Node to resolve (op "begin").
	TaskResolve func(ctx context.Context, in TaskResolveInput) (res *TaskResolveResult, errText string, err error)
	// UsageTracking (C3) wraps a model with withUsageTracking's
	// aux_usage_records row per call (toolgen.Service.WithUsageTracking).
	// nil: the mid-turn compaction's summary call stays in Node.
	UsageTracking func(m provider.LanguageModel, purpose, model string, threadID *string) provider.LanguageModel
	// NodeSummary (C9) is Node's generateSummaryText on the summary model
	// it registered under id (nodebridge.Client.CompactSummarize), for a
	// compaction Go runs whose summary model only Node builds. nil: such a
	// compaction stays in Node.
	NodeSummary func(ctx context.Context, id, instructions, prompt, transcript, previousSummary string) (string, error)
	// ACPSummary (G279c-2c) is the ACP session config for a summary model
	// Node lent (an ACP provider's), when the Go ACP host makes its calls;
	// threadWorkspace: the manual route's project (the thread's), else the
	// turn's. nil, "": not an ACP provider; a why: Node's call.
	ACPSummary func(ctx context.Context, threadID, providerID, modelID string, threadWorkspace bool) (*nodebridge.TurnACP, string)
	// SubagentModel replaces the subagent run's model (tests).
	SubagentModel func(*SubagentRequest) (provider.LanguageModel, error)
	// SubagentSummarize replaces a Node-less subagent's compaction summary
	// call (tests).
	SubagentSummarize func(context.Context, compaction.Request) (string, error)
	// SubagentPrompt (go-bridge(subagent prompt)) builds a subagent run's
	// system prompt from the request's systemPromptInput
	// (subagentprompt.Builder); an error keeps Node's systemPrompt. nil:
	// Node's string is used.
	SubagentPrompt func(ctx context.Context, input json.RawMessage) (string, error)
	// TaskTemplateEnv (G32b) reads what only the server knows for a Task
	// setup template built in Go (task_template.go); nil: none is built.
	TaskTemplateEnv func(ctx context.Context) (*TaskTemplateEnv, error)
	// G7 (d) step 4 (localfinish.go), a Node-less turn's finish:
	// Rearview is the rearview ledger (nil: not Go's; the chain is not
	// recorded), ReplyNotify the background reply notification,
	// SteerDrop the registry's steering-queue delete (a follow-up's),
	// BroadcastRow the finalized row as message_updated sends it (nil: a
	// row Go does not broadcast), EstimateContext the turn-end estimate
	// of the thread's context (no inputTokens).
	Rearview     RearviewLedger
	ReplyNotify  func(threadID, messageID, overview string)
	SteerDrop    func(threadID string)
	BroadcastRow func(ctx context.Context, rowID string) *jsonx.Object

	// SteerTake removes the steers a Node-less turn's fold took from the
	// registry's queue (steerfold.go; nil: such a fold is left undone).
	SteerTake func(threadID string, ids []string)
	// MarkSteeringState updates metadata.steeringState ("delivered" or
	// "dropped") on the thread's steering rows and broadcasts message_updated.
	MarkSteeringState func(ctx context.Context, threadID string, ids []string, state string) []string
	// ACPContinueRow writes a Node-less ACP turn's 'continue' user message
	// (threadshttp.ACPContinueRow, G279); false: nothing was written.
	ACPContinueRow func(ctx context.Context, threadID string) bool
	// FailureNotice writes an automated turn's failure notice row
	// (threadshttp.FailureNotice): its index and message_added; false:
	// nothing was written.
	FailureNotice func(ctx context.Context, threadID, uiID string, text any) bool
	// PersistLiveCompaction writes a Node-less turn's live-only compaction
	// at its end (threadshttp.PersistLiveCompaction); false: nothing written.
	PersistLiveCompaction func(ctx context.Context, w LiveCompactionWrite) bool
	// SideChannel is getSideChannelToolResult for a Node-less turn's
	// finalize: the result an ACP agent reported only through
	// tool_call_update (acphost's store); nil: Node holds them.
	SideChannel     func(toolCallID string) (output any, isError, ok bool)
	EstimateContext func(ctx context.Context, threadID, systemPrompt string) (float64, error)
	// HostZone is Intl's resolvedOptions().timeZone as Node reads it
	// (threadshttp.HostZone), for the memory step's hostZone.
	HostZone func() string

	subRuns sync.Map // run id → *subagentRun
	// taskRuns: the subagent runs Go's own Task drives (task_run.go), task
	// id → context.CancelFunc, which Node's abort cancels.
	taskRuns sync.Map
	// subStreams: a Node-less run's subagent message accumulators
	// (subagent_stream.go), subagent message id → *subagentStream.
	subStreams sync.Map
	// liveMsgs: active main-thread assistant message parts and exact
	// (epoch, seq) watermark (live_stream.go), storage id → *liveMsgState.
	liveMsgs  sync.Map
	liveEpoch atomic.Uint64
	// localTaskRuns: Node's side of a Node-less turn's Task runs
	// (task_local.go), task id → *localTaskRun; subagentBashSeq numbers
	// their Bash streams' deltas (server.ts's subagentBashSeq).
	localTaskRuns   sync.Map
	subagentBashSeq atomic.Int64

	mu    sync.Mutex
	turns map[string]*turn
	// retryFacts (G7 (c) part 2) is, by thread, the entered send's facts
	// a retry attempt goes on with: the send's turn_prompt was the first
	// attempt's, so a later attempt's prepare has none of its own.
	retryFacts sync.Map
}

// New returns a runner on Node's bridge.
func New(b Bridge, db func() *sql.DB, th Broadcaster) *Runner {
	r := &Runner{Bridge: b, Threads: th, DB: db}
	r.Fetch = providers.GlobalClient(db).Do
	r.Model = r.dbModel
	return r
}

// maxGenerationTime is streamTurn's 4 h watchdog (a var so tests can shorten it).
var maxGenerationTime = 4 * time.Hour

const (
	maxSteps            = 100
	rowWriteInterval    = time.Second
	rowWriteIntervalMax = 5 * time.Second
	rowBytesPerSecond   = 512 << 10
	activePathRefresh   = 2 * time.Second
	stepsTimeout        = 5 * time.Second
	fenceTimeout        = 5 * time.Second
	traceTimeout        = 5 * time.Second
	broadcastTimeout    = 10 * time.Second
	bridgeCallTimeout   = 30 * time.Second
	defaultAutoContinue = 10
)

func maxAutoContinue() int {
	if n, err := strconv.Atoi(os.Getenv("ALMA_MAX_AUTO_CONTINUE")); err == nil && n >= 0 {
		return n
	}
	return defaultAutoContinue
}

// anthropicBetaHeader is what server.ts getAIModel's 'anthropic' case sends.
const anthropicBetaHeader = "interleaved-thinking-2025-05-14,fine-grained-tool-streaming-2025-05-14"

// dbModel is server.ts getAIModel for the provider types Node hands to Go
// (goTurnStreamBlocker checked the request shape), wrapped like getAIModel
// wraps every non-ACP model: withUniversalMultimodalInput, then (outermost)
// withHostedProviderTools (B5).
func (r *Runner) dbModel(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	return r.dbModelWith(p, fetch, r.hostedImagePersist(p.TurnID))
}

// CompletionModel (B23) is chatCompletions' getAIModel(provider, modelId,
// {withTools: false}): the construction a turn's model gets (dbModel), on
// r.Fetch, with persist for withHostedProviderTools' image results (Node's
// gallery cache, not tied to a turn). Node's completions prepare admitted
// only the types and provider shapes dbModel reproduces.
func (r *Runner) CompletionModel(providerID, modelID string, prov *nodebridge.TurnProvider, persist func(base64, mediaType string) string) (provider.LanguageModel, error) {
	if persist == nil {
		persist = func(string, string) string { return "" }
	}
	return r.dbModelWith(&nodebridge.TurnPrepareResponse{ProviderID: providerID, ModelID: modelID, Provider: prov}, r.Fetch, persist)
}

// CompletionModelWith is CompletionModel on another fetch: server.ts
// getAIModel for a call that sends no llmRequestHints (testProvider's
// networkFetch, with its retries and header timeout). An opencode-go call
// runs in testProvider's own session, alma-provider-test-<id> (G368);
// aihubmixResponses is AIHubMix's catalog answer for an aihubmix row (G370).
func (r *Runner) CompletionModelWith(fetch providerutils.FetchFunc, providerID, modelID string, prov *nodebridge.TurnProvider, aihubmixResponses bool) (provider.LanguageModel, error) {
	p := &nodebridge.TurnPrepareResponse{ProviderID: providerID, ModelID: modelID, Provider: prov, AihubmixResponses: aihubmixResponses}
	if prov != nil && prov.Type == "opencode-go" {
		p.ThreadID = "alma-provider-test-" + providerID
	}
	return r.dbModelWith(p, fetch, func(string, string) string { return "" })
}

func (r *Runner) dbModelWith(p *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc, persist hostedImagePersist) (provider.LanguageModel, error) {
	if p.Plugin != nil {
		// B103: getAIModelByProviderId's plugin branch (no provider row,
		// and no hosted provider tools: only getAIModel adds them).
		m, err := pluginModel(p, fetch)
		if err != nil {
			return nil, err
		}
		return withDSMLToolCalls(withUniversalMultimodalInput(m)), nil
	}
	db := r.DB()
	if db == nil {
		return nil, errors.New("database is not open")
	}
	var name, key, baseURL, customHeaders sql.NullString
	var useMaxCompletion, isResponseAPI sql.NullBool
	var apiFormat, availableModels sql.NullString
	err := db.QueryRow(`select "name","api_key","base_url","custom_headers","use_max_completion_tokens","is_response_api","api_format","available_models" from "providers" where "id"=?`, p.ProviderID).
		Scan(&name, &key, &baseURL, &customHeaders, &useMaxCompletion, &isResponseAPI, &apiFormat, &availableModels)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", p.ProviderID, err)
	}
	// G338: providerForModel, a per-model key in place of the provider's.
	routed, err := providers.ModelAPIKey(key.String, providers.KeyRoutesOf(db, p.ProviderID), p.ModelID)
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", p.ProviderID, err)
	}
	if routed != key.String {
		key = sql.NullString{String: routed, Valid: true}
	}
	base := baseURL.String
	if p.Provider != nil && p.Provider.BaseURL != "" {
		base = p.Provider.BaseURL
	}
	typ := "custom"
	if p.Provider != nil {
		typ = p.Provider.Type
	}
	var apiKey *string
	if key.Valid {
		k := key.String
		apiKey = &k
	}
	var m provider.LanguageModel
	switch typ {
	case "custom":
		if p.CustomRaw {
			// go-bridge(task setup): a subagent's preferred model is getRawAIModel's.
			m, err = rawCustomModel(db, p.ProviderID, p.ModelID, name.String, key.String, base, customHeaders.String, useMaxCompletion.Bool, fetch)
			if err != nil {
				return nil, err
			}
			break
		}
		// The model's own headers and Extra Body, as the settings page promises
		// ("merged into every request body for this model"): chat turns sent
		// neither, only the utility calls did (Discord: 小布haly).
		entry, _ := rawModelEntry(p.ModelID, availableModels.String)
		headers := withMonkDefaultHeaders(withSessionHeaders(modelHeaders(entry, parseCustomHeaders(customHeaders.String)), base, p.ThreadID), base)
		sdkH, hErr := sdkHeaders(headers)
		fetch := withModelExtraBody(entry, withCustomUserAgent(headers, fetch))
		if hErr != nil {
			// #7: the SDK's getHeaders throws Headers' TypeError inside
			// doStream, before any fetch (ALMA_NODE_CUSTOM_HEADERS=1 keeps
			// these turns in Node).
			fetch = func(*http.Request) (*http.Response, error) { return nil, hErr }
		}
		// resolveCustomApiFormat: apiFormat || (isResponseAPI ?
		// 'openai-responses' : 'openai-chat'), with a model the gateway
		// passes Responses through for (Magpie) raised to Responses.
		format := providers.CustomAPIFormat(apiFormat.String, isResponseAPI.Bool, availableModels.String, p.ModelID)
		switch format {
		case "anthropic":
			// createAnthropic({apiKey, baseURL: baseURL || undefined, headers}): no beta header.
			s := anthropic.Settings{APIKey: apiKey, Fetch: fetch, Headers: sdkH}
			if base != "" {
				s.BaseURL = &base
			}
			ap, err := anthropic.New(s)
			if err != nil {
				return nil, err
			}
			m = ap.LanguageModel(p.ModelID)
		case "openai-responses":
			// createOpenAI({apiKey, baseURL, headers}).responses(modelId).
			m = ResponsesModel(openai.Settings{APIKey: apiKey, BaseURL: base, Fetch: fetch, Headers: sdkH}, p.ModelID)
		default:
			// server.ts's createOpenAICompatible, with includeUsage and
			// wrapFetchWithStreamUsageFallback(wrapFetchWithCacheControlFallback(…))
			// as ai-model.ts's: without
			// stream_options.include_usage a stream that follows OpenAI
			// (a relay passing the request through) carries no usage, so the
			// turn saved none, the context meter fell back to an estimate
			// and a token counter plugin read 0 (Discord: tangcuyu).
			// customFetch rewrites
			// max_tokens when useMaxCompletionTokens is set.
			f := fetch
			if useMaxCompletion.Bool {
				f = withMaxCompletionTokens(fetch, headers)
			}
			if base == "" {
				// #7: with no baseURL, createOpenAICompatible's url() is
				// new URL(`${baseURL}${path}`) ("undefined/chat/completions"),
				// a TypeError before any fetch (ALMA_NODE_CUSTOM_NO_BASE_URL=1
				// keeps this turn in Node).
				f = func(*http.Request) (*http.Response, error) { return nil, providers.ErrInvalidURL }
			}
			f = rawStreamUsageFallback(CacheControlFallback(RefusedParams(p.ModelID, f)))
			m = openaicompat.New(openaicompat.Settings{Name: name.String, BaseURL: base, APIKey: key.String, Fetch: f, Headers: sdkH, IncludeUsage: true}).ChatModel(p.ModelID)
		}
	case "openai":
		// createOpenAI({apiKey, baseURL: baseURL || undefined}); gpt-5* names
		// .responses explicitly, the rest openai(modelId) — also Responses in
		// @ai-sdk/openai 4. (Node's prepare built its own model, so it already
		// logged "[openai] Using Responses API".)
		m = ResponsesModel(openai.Settings{APIKey: apiKey, BaseURL: base, Fetch: fetch}, p.ModelID)
	case "anthropic":
		// createAnthropic({apiKey, baseURL: baseURL || undefined, headers}).
		s := anthropic.Settings{APIKey: apiKey, Fetch: fetch, Headers: map[string]string{"anthropic-beta": anthropicBetaHeader}}
		if base != "" {
			s.BaseURL = &base
		}
		ap, err := anthropic.New(s)
		if err != nil {
			return nil, err
		}
		m = ap.LanguageModel(p.ModelID)
	default:
		// B6: the other getAIModel provider types (providertypes.go).
		pr := typedProvider{Type: typ, APIKey: apiKey, BaseURL: base}
		if p.Provider != nil {
			pr.APIVersion = p.Provider.APIVersion
			pr.IsResponseAPI = p.Provider.IsResponseAPI != nil && *p.Provider.IsResponseAPI
		}
		if typ == "opencode-go" {
			var avail sql.NullString
			_ = db.QueryRow(`select "available_models" from "providers" where "id"=?`, p.ProviderID).Scan(&avail)
			pr.AvailableModels, pr.SessionID = avail.String, p.ThreadID
		}
		pr.AihubmixResponses = p.AihubmixResponses
		pr.GoogleThinkingLevelFallback = p.GoogleThinkingLevelFallback
		pr.AihubmixNoOutput128K = p.AihubmixNoOutput128K
		if typ == "claude-subscription" {
			pr.SessionID = p.ThreadID
			if r.ClaudeSub != nil {
				pr.ClaudeSub = r.ClaudeSub()
			}
		}
		if typ == "copilot" {
			var acct sql.NullString
			_ = db.QueryRow(`select "copilot_account_id" from "providers" where "id"=?`, p.ProviderID).Scan(&acct)
			pr.CopilotAccountID = acct.String
			if r.Copilot != nil {
				pr.Copilot = r.Copilot()
			}
		}
		var parallel *bool
		if p.DisableParallelToolCalls {
			f := false
			parallel = &f
		}
		tm, err := typedModel(pr, p.ModelID, fetch, parallel)
		if err != nil {
			return nil, err
		}
		m = tm
	}
	return withHostedProviderTools(withHermesDSML(withUniversalMultimodalInput(m), p.HermesToolMiddleware), persist), nil
}

// withHermesDSML is hermes with the DSML recovery outside it, as getAIModel
// orders them: hermes moves the tools into the prompt and sends the model
// none, so a DSML layer under it never knew a tool and let the markup through
// as text — a routing-group DeepSeek with no catalog entry answered a few
// words, then DSML the reply hides, and no tool ran (Discord: WuSix).
//
// A <think>/<thinking> reasoning summary a gateway leaves in the text is
// taken out between the two, as getAIModel's withThinkTags (Discord:
// xiaoyumuxi), so the DSML layer never reads it as markup.
func withHermesDSML(m provider.LanguageModel, hermesOn bool) provider.LanguageModel {
	return withDSMLToolCallsOpts(withThinkTags(withHermes(m, hermesOn)), !hermesOn)
}

// withHermes is getAIModel's hermesToolMiddleware wrap (withTools and no
// native function calling, decided by Node in prepare), between the
// multimodal normalization and the hosted provider tools as in getAIModel.
func withHermes(m provider.LanguageModel, on bool) provider.LanguageModel {
	if !on {
		return m
	}
	return hermes.Wrap(m)
}

// toolContextOpener is the bridge's tool-context/open call (*nodebridge.Client).
type toolContextOpener interface {
	TurnToolContextOpen(ctx context.Context, turnID string) (*nodebridge.TurnToolContextOpenResponse, error)
}

// openToolContext opens the turn's per-thread tool contexts in Node (subagent
// events, bash streaming) as the turn starts (B26): Node's prepare no longer
// opens them, and its /turn/tool opens them at the first tool if this call
// did not get through.
//
// go-bridge(tool-context-lazy): when Node says it opens them at the first
// tool (lazyContexts), the call is skipped: every Node entry a tool of this
// turn reaches (/turn/tool, /turn/bash, /turn/task, /turn/ptc) opens them
// before it runs, and nothing else reads them. Kill switch
// ALMA_NODE_TOOL_CONTEXT_OPEN=1.
func (t *turn) openToolContext() {
	if t.p.LazyContexts && os.Getenv("ALMA_NODE_TOOL_CONTEXT_OPEN") != "1" {
		log.Printf("[tool-context] turn %s: contexts left to Node's first tool", t.p.TurnID)
		return
	}
	if t.nodeLess() {
		return // no Node tool will run on this turn's contexts
	}
	op, ok := t.r.Bridge.(toolContextOpener)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	res, err := op.TurnToolContextOpen(ctx, t.p.TurnID)
	switch {
	case err != nil:
		log.Printf("[turns] turn %s: tool-context/open: %v (Node opens them at the first tool)", t.p.TurnID, err)
	case !res.Open:
		log.Printf("[turns] turn %s: tool contexts not opened (aborted=%v)", t.p.TurnID, res.Aborted)
	}
}

// imagePersister is the bridge's persist-image call (*nodebridge.Client).
type imagePersister interface {
	TurnPersistImage(ctx context.Context, req nodebridge.TurnPersistImageRequest) (string, error)
}

// hostedImagePersist is getHostedProviderToolMiddleware's persistImage:
// Node's persistInlineDataUrlToCache owns gallery_cache's inline files and
// their URL, so Go asks it.
func (r *Runner) hostedImagePersist(turnID string) hostedImagePersist {
	return func(b64, mediaType string) string {
		ip, ok := r.Bridge.(imagePersister)
		if !ok {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
		defer cancel()
		url, err := ip.TurnPersistImage(ctx, nodebridge.TurnPersistImageRequest{TurnID: turnID, Base64: b64, MediaType: mediaType})
		if err != nil {
			log.Printf("[turns] go turn %s: persisting a hosted image failed: %v", turnID, err)
			return ""
		}
		return url
	}
}

// Run starts a turn (turn_run). It must not block.
// runnerProviderOptions is the turn's providerOptions as the runner reads them.
func runnerProviderOptions(p *nodebridge.TurnPrepareResponse) provider.ProviderOptions {
	var providerOptions provider.ProviderOptions
	if len(p.ProviderOptions) > 0 && string(p.ProviderOptions) != "null" {
		if err := json.Unmarshal(p.ProviderOptions, &providerOptions); err != nil {
			providerOptions = nil
		}
	}
	return providerOptions
}

func (r *Runner) Run(raw json.RawMessage) {
	var p nodebridge.TurnPrepareResponse
	err := json.Unmarshal(raw, &p)
	if err == nil && r.Prepare != nil && p.GoPrepare != nil && p.GoPrepare.ID != "" {
		// G7c: Go's own build of the request, compared and adopted.
		r.Prepare(&p)
	}
	if err == nil {
		r.addBotBashEnv(&p)
	}
	r.start(&p, err)
}

// RunPrepared runs a turn_run Go composed itself (the idle driver,
// server/idledrive.go: no Node frame, so no Prepare).
func (r *Runner) RunPrepared(p *nodebridge.TurnPrepareResponse) {
	r.start(p, nil)
}

// start runs a turn_run (err: it did not decode).
func (r *Runner) start(pp *nodebridge.TurnPrepareResponse, err error) {
	r.startWith(pp, err, nil)
}

// startClaimed runs a Node-less turn's next attempt (localretry.go) once
// claim takes the generation for it; false = claim refused, nothing runs.
func (r *Runner) startClaimed(pp *nodebridge.TurnPrepareResponse, claim func(turnID string) bool) bool {
	return r.startWith(pp, nil, claim)
}

func (r *Runner) startWith(pp *nodebridge.TurnPrepareResponse, err error, claim func(turnID string) bool) bool {
	p := *pp
	if err == nil {
		// go-bridge(turntools): built-ins Node sent by catalog key.
		err = nodebridge.FillBuiltinTools(p.Tools)
	}
	if err == nil && len(p.ProviderOptionsInGo) > 0 {
		// go-bridge(turnprovideropts), request build R3: prepare's provider-options block.
		err = applyProviderOptionsInGo(&p)
	}
	if err == nil && len(p.MaxOutputTokensInGo) > 0 {
		// go-bridge(turnmaxout), request build R2: prepare's maxOutputTokens block.
		err = applyMaxOutputTokensInGo(&p)
	}
	// G7 step 5: Node's prepared.systemPrompt is the prompt before the
	// tail (Node appends it when it builds the stream, not in prepare).
	preTailSystemPrompt := p.SystemPrompt
	if err == nil && p.SystemTailInGo != nil {
		// go-bridge(turnsystemtail), request build R5: the system prompt's tail.
		applySystemTailInGo(&p)
	}
	if err == nil && len(p.AttemptCompletionInGo) > 0 {
		// go-bridge(turntoolcatalog), request build R6: Gemini's AttemptCompletion.
		err = applyAttemptCompletionInGo(&p)
	}
	if f, ok := r.retryFacts.LoadAndDelete(p.ThreadID); ok && err == nil && p.Retry != nil && p.GoEntered == nil {
		p.GoEntered = f.(*nodebridge.TurnEnteredFacts)
	}
	if err != nil || p.TurnID == "" {
		log.Printf("[turns] bad turn_run: %v", err)
		if p.TurnID != "" && claim == nil {
			go r.finishError(p.TurnID, &nodebridge.TurnError{Message: "bad turn_run: " + errString(err), Name: "Error"}, nil)
		}
		return false
	}
	if nodebridge.TurnBeginInGo() {
		stampGenerationRequested(&p, time.Now())
	}
	// Side calls the turn makes on the tool model (Bash analysis, ToolSearch)
	// name its chat as x-session-id, as the turn's own requests do; a gateway
	// listed them under no session (Discord: xinmm).
	ctx, cancel := context.WithCancel(llmsession.With(context.Background(), p.ThreadID))
	t := &turn{r: r, p: &p, ctx: ctx, cancel: cancel, storageID: p.MessageStorageID, uiMessageID: p.UIMessageID, thinkingDisabled: p.ThinkingDisabled || (p.Retry != nil && p.Retry.ThinkingDisabled),
		modelOutputs: map[string]*provider.ToolResultOutput{}, approvals: map[string]*jsjson.Object{},
		toolStartTS: map[string]float64{}, toolStart: map[string]time.Time{}, toolDur: map[string]float64{},
		reasonStart: map[int]float64{}, reasonDur: map[int]float64{}, preTailSystemPrompt: preTailSystemPrompt,
		firstRow: make(chan struct{})}
	if len(p.InsertOptions) > 0 && string(p.InsertOptions) != "null" {
		t.insertOpts = append([]byte(nil), p.InsertOptions...) // rowlocal.go's shadow
	}
	if p.Retry != nil && (p.Retry.Attempt > 0 || p.Retry.Empty > 0 || p.Retry.Model != "") {
		// An outer retry broadcast `generation_retry` before starting this
		// attempt; clear it as soon as the retry streams real output.
		t.retryShown.Store(true)
	}
	r.mu.Lock()
	if r.turns == nil {
		r.turns = map[string]*turn{}
	}
	r.turns[p.TurnID] = t
	r.mu.Unlock()
	if claim != nil && !claim(p.TurnID) {
		r.mu.Lock()
		delete(r.turns, p.TurnID)
		r.mu.Unlock()
		cancel()
		return false
	}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[turns] go turn %s thread %s: recovered panic in turn goroutine: %v\n%s", p.TurnID, p.ThreadID, rec, debug.Stack())
			}
			// G25: a Node-less turn's retry, while the failed attempt is
			// still the runner's (a stop during the backoff finds it).
			if t.localRetry != nil {
				func() {
					defer func() {
						if rec := recover(); rec != nil {
							log.Printf("[turns] go turn %s thread %s: recovered panic in localRetry: %v\n%s", p.TurnID, p.ThreadID, rec, debug.Stack())
						}
					}()
					r.continueLocal(t)
				}()
			}
			r.mu.Lock()
			delete(r.turns, p.TurnID)
			r.mu.Unlock()
			cancel()
			if r.OnEnd != nil {
				r.OnEnd(p.ThreadID, p.TurnID)
			}
			// Lifecycle slice D1: the retry the finish handed Go, after the
			// turn ended (its registry entry is Node's for the backoff).
			if t.retryNext != nil {
				func() {
					defer func() {
						if rec := recover(); rec != nil {
							log.Printf("[turns] go turn %s thread %s: recovered panic in runRetry: %v\n%s", p.TurnID, p.ThreadID, rec, debug.Stack())
						}
					}()
					r.runRetry(&p, t.retryState, t.retryNext, r.retryPush(&p), t.giveUpErr, t.wroteStep.Load())
				}()
			}
		}()
		t.run()
	}()
	return true
}

// Abort stops a turn Node stopped (turn_aborted).
func (r *Runner) Abort(turnID string) {
	r.mu.Lock()
	t := r.turns[turnID]
	r.mu.Unlock()
	if t != nil {
		t.abort()
	}
}

// GenFrames (lifecycle endgame F2, threads/genabort.go) reports whether
// Node takes a stop or supersede of the running turn as Go's gen abort frame
// (its begin said genFrames).
func (r *Runner) GenFrames(turnID string) bool {
	r.mu.Lock()
	t := r.turns[turnID]
	r.mu.Unlock()
	return t != nil && t.p.GenFrames
}

// SteerTurn (G4b, threads/steeradd.go) is what a steer for the turn reads:
// live — it runs and was not aborted (isGenerationActuallyLive) — and
// whether it is a background-resume turn.
func (r *Runner) SteerTurn(turnID string) (live, bgResume bool) {
	r.mu.Lock()
	t := r.turns[turnID]
	r.mu.Unlock()
	if t == nil {
		return false, false
	}
	return !t.isAborted() && !t.settling.Load(), t.p.BgResume
}

// stopGateTimeout bounds how long a stopped turn waits for the Go-served
// stop that holds it (a var so tests can shorten it).
var stopGateTimeout = 20 * time.Second

// HoldStop (B24) arms a running turn's stop gate before Go serves a user stop
// for it: once aborted, the turn waits at the gate before its stopped row and
// its finish, so Go's stop broadcasts — and the frames the client sent right
// after the stop — reach Node first, as they do when Node's stopGeneration
// runs them in one go. Each hold has its own release (idempotent); the gate
// opens when every hold is released. false = no such turn running.
func (r *Runner) HoldStop(turnID string) (release func(), ok bool) {
	r.mu.Lock()
	t := r.turns[turnID]
	r.mu.Unlock()
	if t == nil {
		return func() {}, false
	}
	t.mu.Lock()
	if t.gate == nil {
		t.gate = make(chan struct{})
	}
	t.gateHolds++
	t.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			t.gateHolds--
			if t.gateHolds == 0 && t.gate != nil {
				close(t.gate)
				t.gate = nil
			}
			t.mu.Unlock()
		})
	}, true
}

// waitStopGate waits (bounded) for a Go-served stop's release.
func (t *turn) waitStopGate() {
	t.mu.Lock()
	gate := t.gate
	t.mu.Unlock()
	if gate == nil {
		return
	}
	timer := time.NewTimer(stopGateTimeout)
	defer timer.Stop()
	select {
	case <-gate:
	case <-timer.C:
		log.Printf("[turns] turn %s: stop gate not released in %v", t.p.TurnID, stopGateTimeout)
	}
}

// Activity resets a turn's inactivity watchdog: one of its tools is producing
// output in Node (turn_activity; streamTurn's externalResetRef).
func (r *Runner) Activity(turnID string) {
	r.mu.Lock()
	t := r.turns[turnID]
	r.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	wd := t.wd
	t.mu.Unlock()
	if wd != nil {
		wd.reset()
	}
}

func errString(err error) string {
	if err == nil {
		return "missing turnId"
	}
	return err.Error()
}

func (r *Runner) finishError(turnID string, e, captured *nodebridge.TurnError) {
	r.fence()
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	if _, err := r.Bridge.TurnFinish(ctx, nodebridge.TurnFinishRequest{TurnID: turnID, Error: e, CapturedError: captured}); err != nil {
		log.Printf("[turns] turn %s: finish failed: %v", turnID, err)
	}
}

// fence waits until Node has handled every broadcast sent before it, so an
// HTTP call that follows lands after them.
func (r *Runner) fence() {
	if r.Threads == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), fenceTimeout)
	defer cancel()
	if err := r.Threads.Fence(ctx); err != nil {
		log.Printf("[turns] fence: %v", err)
	}
}

// turn is one Go-driven turn.
type turn struct {
	r      *Runner
	p      *nodebridge.TurnPrepareResponse
	ctx    context.Context
	cancel context.CancelFunc

	storageID, uiMessageID string

	// personalGated (G178): the tool calls whose personal ack and gate Go
	// ran (personalPreGate), so /turn/tool tells Node to skip them.
	personalGated sync.Map
	// nodeWhys (G415): why a tool call went to Node, by call id.
	nodeWhys sync.Map

	mu              sync.Mutex
	aborted         bool
	streamDone      bool
	gate            chan struct{} // B24: a Go-served stop holds the stopped turn here
	gateHolds       int
	injected        []injectedPart
	modelOutputs    map[string]*provider.ToolResultOutput
	approvals       map[string]*jsjson.Object
	captured        any
	latestStepInput []ai.ModelMessage

	// firstRow is closed once the assistant row is written (or the stream
	// loop ended without one): a subagent's events and mid-turn file/voice
	// deliveries wait for it, so the row exists in SQLite and message_added
	// goes out first (task_run.go, b97.go, b99.go). Guarded by mu; nil (a
	// subagent's own turn, tests): no wait.
	firstRow       chan struct{}
	firstRowClosed bool
	// wroteStep: a row write carried a finished tool step (a tool part with
	// its output). A retryable failure's row stays and the retry folds it
	// in; only a finished step makes the next attempt's counts progressed. A
	// half-written reply alone does not: a model that times out before every
	// Write would otherwise reset the streak forever (Discord: Jerry, 41
	// timeouts in one turn).
	wroteStep atomic.Bool
	// rowHasTool: the current assistant bubble carried a generated file or a
	// tool part past input-streaming (started executing, reached approval, or
	// finished). Reset when setBubbleID opens a new bubble.
	rowHasTool atomic.Bool
	// rowKeepsTools: the reply has a row, so keepLoadedTools has a place to
	// write to.
	rowKeepsTools atomic.Bool
	// settling: set before settle() snapshots the steer queue so SteerTurn
	// never claims a steer that arrived after settle() already read an empty
	// queue (preventing orphaned 'queued' steers during post-turn hooks).
	settling atomic.Bool
	// retryShown: true while an active `generation_retry` notice has been
	// broadcast for this turn and not yet cleared by streaming output.
	retryShown atomic.Bool
	// repeats: the turn's identical-tool-call guard (repeatcall.go), kept
	// across auto-continue.
	repeats repeatGuard

	// lifecycle slice C (finwindow.go): the finalize window, open from
	// finalizeGo until /turn/finish returned; a stop that came first claims
	// the turn (stopClaimed) and the window never opens.
	finWin      chan struct{}
	finClosed   bool
	stopClaimed bool
	// selectionsChanged: a Node tool changed finalizeTurn's selections.
	selectionsChanged bool
	// finIngredients (G7 (c)): the finalize window's clocks finalizeGo
	// read (nil: it did not run), for Go's finish answer.
	finIngredients *nodebridge.TurnFinalizeResponse

	// sentImages is attempt.sentImages for the images a step sent (Node
	// set it from the prepared messages; the retry shell reads it).
	sentImages bool
	// thinkingDisabled is turn.thinkingDisabledForGeneration (it outlives
	// one attempt: Node seeds it and keeps what Go reports).
	thinkingDisabled bool
	// presendUIIDs (G7 step 5): the ids of the messages a pre-send
	// compaction left (nil: none ran), the finish state's uiMessageIds.
	presendUIIDs []string
	// summaryModel is presendInGo's summary model (nil: prepare sent none),
	// which a Node-less turn's mid-turn compaction summarises with when it
	// is not the turn's own model (compaction_summary.go).
	summaryModel *TurnStartSummaryModel
	// tokenRecovery (G281) is what the token-limit recovery reads off the
	// pre-send compaction block (nil: prepare sent none).
	tokenRecovery *recoveryPrep
	// steerFolded (G7 step 5): a steering fold ran. Node's takeSteering
	// pushes the steers onto turn.messages, which is uiMessagesForCompaction
	// too when prepare kept the array (no notice, plugin hook or
	// compaction); Go cannot tell, so the finish state sends no ids then.
	steerFolded bool
	// startModel is chat_threads.model as the turn began: a steer that
	// finds the thread on another model ends the turn (steermodel.go).
	startModel string
	// preTailSystemPrompt (G7 step 5): turn_run's systemPrompt before
	// applySystemTailInGo, which is what bt.prepared holds until a step
	// request carries the completed prompt (tailAdopted): Node's bridge
	// takes that one into bt.prepared, so the finish state sends it then.
	preTailSystemPrompt string
	tailAdopted         atomic.Bool
	// Lifecycle slice D1 (retry.go): retryState is the retry shell's counts
	// this attempt started with; retryNext the retry the finish handed Go.
	retryState nodebridge.TurnRetryState
	retryNext  *nodebridge.TurnFinishResponse
	// G7 (c) part 2 (retryshell.go): the error of a retry whose branch Go
	// agreed with, for the give-up's generation_error.
	giveUpErr *nodebridge.TurnError
	// lastSent is turn.lastSentModelMessages (the thinking-binding
	// rejection retry reads it).
	lastSent []ai.ModelMessage
	wd       *watchdog
	// activated: tools ToolSearch (or an overflow-archive pointer) turned on,
	// in order; kept across auto-continue iterations like streamTurn's set.
	activated []string
	// toolsKept: what keepLoadedTools wrote last, the row's id and how many
	// tools were turned on by then.
	toolsKept string
	// rearview: direct MCP calls' rearview visits not yet sent to Node (B7).
	rearview []nodebridge.RearviewVisit
	// bashCtx: a subagent run's tool context for native Bash (nil on a main
	// turn: the thread and the row are the turn's own).
	bashCtx *subagentBashCtx
	// bashSeq is a Node-less turn's bashDeltaSeq (localbash.go).
	bashSeq atomic.Int64
	// builtModel is the turn's model as stream built it (its modelId and
	// AI SDK provider string; empty: an ACP turn or not built yet), for the
	// Task setup template's goFinish (task_template.go). Under mu.
	builtModelID, builtModelProvider string
	// tplShadow: the Task setup template was checked against Node's.
	tplShadow sync.Once

	// tool / reasoning timing (ToolCallTimingTracker, ReasoningTimingTracker)
	toolStartTS map[string]float64
	toolStart   map[string]time.Time
	toolDur     map[string]float64
	reasonStart map[int]float64
	reasonDur   map[int]float64

	// active path cache
	pathAt time.Time
	path   []string

	// throttled row writes
	rowMu               sync.Mutex
	lastWrite           time.Time
	lastRowBytes        int           // the last saved row's size (rowInterval)
	pending             *ai.UIMessage // serialized only when written
	pendingTimer        *time.Timer
	latestSnap          *ai.UIMessage // newest snapshot handed to writeStream for latestSnapStorageID
	latestSnapStorageID string
	rowDirty            bool // latestSnap has not yet been written to SQLite
	// streamRowLogged: the first streaming row Go wrote is logged (streamrow.go).
	streamRowLogged bool
	// endedRowLogged, readRowLogged: rowlocal.go's first reasoning-end
	// stream row and row read in Go are logged.
	endedRowLogged, readRowLogged bool
	imageRowLogged                bool
	// G7 (d) step 2 (rowlocal.go): the next bubble's insert options as Go
	// knows them (nil: unknown), and the first Go-written row's log.
	insertOpts     []byte
	firstRowLogged bool
	// go-bridge(turn-touch) (touch.go): the last /turn/row touch, a
	// turn_injected since it, and the first skipped touch logged.
	lastTouch       time.Time
	injectPending   bool
	touchSkipLogged bool
	// trace (turn-trace): the op Go starts, steps and finalizes when the
	// begin answer said traceByGo (trace.go); nil: Node's.
	trace *opTrace
	// presendState (request build R7a): the pre-send compaction's state for
	// Node's tables, carried by the turn's first frame to Node (presend.go).
	presendMu    sync.Mutex
	presendState json.RawMessage
	// contextRejection (G4a): the smallest context-window rejection a stream
	// error named, for the finish frame (under presendMu).
	contextRejection float64
	// compactionThrash: the latest mid-turn thrash update (suspend or re-arm
	// delete) to sync into Node's compactionThrashState at finish (under presendMu).
	compactionThrash *nodebridge.TurnThrashUpdate
	// localAbortReason (localbridge.go): a Node-less turn's watchdog reason,
	// bt.abortReason.
	localAbortReason string
	// compaction (cutshort_compaction.go) is the running stream's mid-turn
	// compaction, under mu.
	compaction *midTurnCompaction
	// earlierBubbles are the bubbles this turn wrote before storageID (a
	// steer starts a new one), oldest first, under mu.
	earlierBubbles []string
	// localStopped (localstop.go): a user stop aborted this Node-less turn.
	localStopped bool
	// shellOpen (localbridge.go): a Node-less turn's call reached Node's
	// tool shell, which the turn's end closes.
	shellOpen bool
	// localNotice (localfinish.go): a Node-less automated turn's failure
	// notice, written between its end state and its generation_error.
	localNotice js16
	// localNoticeLate (localretry.go): the notice of the retry shell's
	// give-up, written after its generation_error.
	localNoticeLate bool
	// localRetry (localretry.go): the retry the finish decided on, run by
	// continueLocal before the turn leaves the runner.
	localRetry *localRetryPlan
	// spend: what the turn's model calls used so far (usagerecord.go; mu).
	spend turnSpend
	// retakenBy: the turn that took over the generation as this one's next
	// attempt (a stop of this turn is that turn's).
	retakenBy string
	// fgTasks: foreground Go-driven Task subagent runs currently awaited by
	// this turn (promoted to background if the stream watchdog fires).
	fgTasks map[string]*taskRun
}

func (t *turn) registerFGTask(id string, run *taskRun) {
	t.mu.Lock()
	if t.fgTasks == nil {
		t.fgTasks = map[string]*taskRun{}
	}
	t.fgTasks[id] = run
	t.mu.Unlock()
}

func (t *turn) unregisterFGTask(id string, run *taskRun) {
	t.mu.Lock()
	if t.fgTasks != nil && t.fgTasks[id] == run {
		delete(t.fgTasks, id)
	}
	t.mu.Unlock()
}

func (t *turn) wdFired() bool {
	t.mu.Lock()
	wd := t.wd
	t.mu.Unlock()
	return wd != nil && wd.hasFired()
}

// promoteForegroundTasks moves any foreground Go-driven Task runs still
// executing when the stream inactivity watchdog fires into the background, so
// they keep running, TaskOutput can await them, and their completion notifies
// the parent thread.
func (t *turn) promoteForegroundTasks() {
	if t.isAborted() {
		return
	}
	t.mu.Lock()
	runs := make([]*taskRun, 0, len(t.fgTasks))
	for _, run := range t.fgTasks {
		runs = append(runs, run)
	}
	t.mu.Unlock()
	for _, run := range runs {
		if _, ok := run.promote(); ok {
			log.Printf("[subagent %s] parent stream timed out: foreground run moved to background", run.taskID)
		}
	}
}

func (t *turn) abort() {
	t.mu.Lock()
	t.aborted = true
	t.mu.Unlock()
	t.cancel()
}

func (t *turn) isAborted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.aborted
}

// stoppedByUser: aborted by a stop, not by the watchdog.
func (t *turn) stoppedByUser() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.aborted && t.localAbortReason == ""
}

func (t *turn) setInjected(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	inj := decodeInjected(raw)
	t.mu.Lock()
	t.injected = inj
	t.mu.Unlock()
}

func (t *turn) getInjected() []injectedPart {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.injected
}

func (t *turn) setCaptured(err any, onlyIfNil bool) {
	t.mu.Lock()
	if !onlyIfNil || t.captured == nil {
		t.captured = err
	}
	t.mu.Unlock()
}

func (t *turn) onTransport() {
	t.mu.Lock()
	wd := t.wd
	t.mu.Unlock()
	if wd != nil {
		wd.reset()
	}
}

func (t *turn) onKeepalive() {
	t.mu.Lock()
	wd := t.wd
	t.mu.Unlock()
	if wd != nil {
		wd.keepalive()
	}
}

// userWait is the thread's waits on its user (approval cards and
// AskUserQuestion, held by the Go dispatchers, Node's forwarded ones
// included): the turn's clocks stop for them. nil without either.
func (t *turn) userWait() userwait.StateFunc {
	if t.r == nil || t.p == nil || t.p.ThreadID == "" {
		return nil
	}
	tid := t.p.ThreadID
	var fs []userwait.StateFunc
	if a := t.r.Approvals; a != nil {
		fs = append(fs, func() (bool, time.Duration) { return a.WaitState(tid) })
	}
	if q := t.r.Questions; q != nil {
		fs = append(fs, func() (bool, time.Duration) { return q.WaitState(tid) })
	}
	if len(fs) == 0 {
		return nil
	}
	return userwait.Merge(fs...)
}

func epochMs(tm time.Time) float64 { return float64(tm.UnixMilli()) }

// epochMsFine is epochMs to the microsecond (performance.now()'s resolution).
func epochMsFine(tm time.Time) float64 { return float64(tm.UnixMicro()) / 1000 }

func (t *turn) run() {
	p := t.p
	log.Printf("[turns] go turn %s thread %s started", p.TurnID, p.ThreadID)
	t.beginLocalRearview()
	t.startTrace()
	t.openToolContext()
	defer t.closeNodeShell()
	defer t.firstRowDone()
	// 4 h of the turn's own time: a card left waiting on the user stops it.
	stopMax := userwait.AfterActive(maxGenerationTime, t.userWait(), func() {
		log.Printf("[turns] turn %s exceeded %v, aborting", p.TurnID, maxGenerationTime)
		// Node's watchdog: the reason, then the turn's controller (its tools stop too).
		ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
		if err := t.bridge().TurnAbort(ctx, nodebridge.TurnAbortRequest{TurnID: p.TurnID, Reason: "max_generation_time"}); err != nil {
			log.Printf("[turns] turn %s: abort in Node: %v", p.TurnID, err)
		}
		cancel()
		t.abort()
	})
	defer stopMax()

	outcome, terr := t.streamSafe()
	// The pre-generation snapshot (taken beside the stream) is stamped on
	// the user row before the turn ends, as when it was taken first. A
	// stopped turn does not wait.
	_ = t.awaitSnapshot("turn end")
	t.mu.Lock()
	t.streamDone = true
	t.mu.Unlock()
	t.firstRowDone()
	if t.isAborted() {
		t.waitStopGate()
	}
	t.mu.Lock()
	captured := t.captured
	t.mu.Unlock()
	var capturedErr *nodebridge.TurnError
	if captured != nil {
		capturedErr = capturedTurnError(captured)
	}
	ctFinishHold(p)
	t.r.fence()
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	req := nodebridge.TurnFinishRequest{TurnID: p.TurnID, Outcome: outcome, Error: terr}
	// G7 step 5: finish and finalize read the prepared request from Go's
	// state (off with G7's kill switches).
	req.State = t.finishState()
	// Lifecycle slice D1: the counts (an adopted shell goes on from them), and
	// whether Go runs the retry when the finish rethrows.
	t.retryState = retryStateFrom(p)
	rs := t.retryState
	req.RetryState = &rs
	if _, ok := t.r.Bridge.(retrier); ok && retryInGo() && !t.nodeLess() {
		req.RetryByGo = true
	}
	if q := t.r.SteerQueue; q != nil {
		// After the fence: every steer Node queued before it is here.
		sq := q(p.ThreadID)
		if sq == nil {
			sq = []string{}
		}
		req.SteerQueue = &sq
	}
	t.mu.Lock()
	req.SentImages = t.sentImages
	req.ThinkingDisabled = t.thinkingDisabled
	lastSent := t.lastSent
	req.Rearview = t.rearview
	t.rearview = nil
	t.mu.Unlock()
	if outcome != nil {
		req.CapturedError = capturedErr
		outcome.UsageRecordByGo = usageRecordInGo() && t.r.DB != nil && t.r.DB() != nil
		outcome.ArchiveByGo = t.r.archiver() != nil
		// G5a (title.go).
		outcome.TitleByGo = t.r.titler() != nil
		// G5c (afterturn.go).
		outcome.AfterTurnByGo = t.r.afterTurnSteps()
		// Lifecycle slice D2 (endstate.go).
		outcome.EndStateByGo = t.endStateByGo()
		// Lifecycle slice D3 (endstate.go).
		outcome.CompletedByGo = outcome.EndStateByGo && completedInGo()
	} else if terr != nil {
		// Lifecycle slice D4 (endstate.go).
		req.ErrorEndByGo = errorEndInGo() && t.endStateByGo()
	}
	// Lifecycle endgame F3 (endstate.go): Go deletes the generation.
	req.GenDeleteByGo = ((outcome != nil && outcome.EndStateByGo) || req.ErrorEndByGo) && t.genDeleteByGo()
	// Only an error path reads turn.lastSentModelMessages
	// (thinkingBindingRejectionError).
	if (terr != nil || req.CapturedError != nil) && lastSent != nil {
		if b, err := json.Marshal(lastSent); err == nil {
			req.LastSentModelMessages = b
		}
	}
	if terr != nil && terr.Name == "StreamInactivityTimeoutError" {
		// withInactivityTimeout's abortReasonRef.
		req.AbortReason = "inactivity_timeout"
		if terr.DuringTool != nil && *terr.DuringTool {
			req.AbortReason = "tool_execution_timeout"
		}
	}
	t.finishTrace(outcome, t.traceAbortReason(req.AbortReason))
	// The 4 h cap may not abort a turn whose finalize Go writes: Node defers
	// stops through the window, and a cap that already fired keeps it Node's.
	if stopMax() {
		t.finalizeGo(outcome, req.AbortReason)
	}
	resp, err := t.turnFinish(ctx, req)
	t.closeFinalizeWindow()
	if t.localRetry != nil {
		// G25: the retry's backoff is a running turn's (Node's controller
		// reset): a stop claims it and ends the shell (continueLocal).
		t.mu.Lock()
		t.finWin, t.finClosed, t.stopClaimed = nil, false, false
		t.mu.Unlock()
	}
	t.checkFinishAnswer(ctx, outcome, capturedErr != nil, resp, err)
	if err == nil && resp.EndState != "" {
		t.endGeneration(req.GenDeleteByGo)
		t.writeEndState(resp)
	}
	t.finishUsageRecord(outcome, resp, err)
	t.finishArchive(outcome, resp, err)
	t.finishTitle(outcome, resp, err)
	t.finishAfterTurn(outcome, resp, err)
	switch {
	case err != nil:
		log.Printf("[turns] go turn %s: finish failed: %v", p.TurnID, err)
	case resp.Adopted:
		log.Printf("[turns] go turn %s finished: Node's retry shell adopted it", p.TurnID)
		if req.RetryByGo {
			t.checkRetryBranch(terr, resp)
		}
	case t.localRetry != nil:
		log.Printf("[turns] go turn %s finished: Go retries it locally", p.TurnID)
	case resp.Retry != "" && resp.RetryID != "":
		log.Printf("[turns] go turn %s finished: Go retries it (%s)", p.TurnID, resp.Retry)
		t.checkRetryBranch(terr, resp)
		t.retryNext = resp
	case terr != nil:
		log.Printf("[turns] go turn %s finished with error: %s", p.TurnID, terr.Message)
	default:
		log.Printf("[turns] go turn %s finished", p.TurnID)
	}
}

// streamSafe runs t.stream and converts any unexpected panic into a TurnError
// so t.run still finishes cleanly (clearing is_generating and broadcasting
// generation_error) instead of crashing the whole alma-server process.
func (t *turn) streamSafe() (outcome *nodebridge.TurnOutcome, terr *nodebridge.TurnError) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[turns] go turn %s thread %s: recovered panic in stream: %v\n%s", t.p.TurnID, t.p.ThreadID, rec, debug.Stack())
			outcome = nil
			terr = &nodebridge.TurnError{Message: fmt.Sprintf("turn panic: %v", rec), Name: "Error"}
		}
	}()
	return t.stream()
}

// stream is streamTurn's loop: it returns the outcome or the attempt's error.
func (t *turn) stream() (*nodebridge.TurnOutcome, *nodebridge.TurnError) {
	p := t.p
	if len(p.PresendInGo) > 0 && string(p.PresendInGo) != "null" {
		// go-bridge(turnpresend), request build R7a: prepare's pre-send compaction.
		if err := t.presend(); err != nil {
			return nil, &nodebridge.TurnError{Message: err.Error(), Name: "Error"}
		}
		t.recomputeInsertOptions() // as Node's computeInsertOptions after it
	}
	if len(p.HistoryInGo) > 0 {
		// go-bridge(turnhistory), request build R4: prepare's history conversion.
		if err := applyHistoryInGo(t.ctx, presendCarrier{t.r.Bridge, t}, p); err != nil {
			return nil, &nodebridge.TurnError{Message: err.Error(), Name: "Error"}
		}
	}
	sink, _ := t.r.Threads.(SSEDebugSink)
	fetch := withSSECallbacks(t.r.pluginBaseFetch(p), t.onTransport, t.onKeepalive, sink)
	var acpHost ACPHost
	if p.ACP != nil {
		if t.r.ACP != nil {
			acpHost = t.r.ACP()
		}
		if acpHost == nil {
			return nil, &nodebridge.TurnError{Message: "ACP turn without the Go ACP host", Name: "Error"}
		}
		acpHost.SetTimerReset(p.ThreadID, t.resetWatchdog)
		defer func() {
			acpHost.SetTimerReset(p.ThreadID, nil)
			acpHost.ClearDenial(p.ThreadID)
			acpHost.EndCompaction(p.ThreadID)
		}()
	}
	tools := t.toolSet()
	var model provider.LanguageModel
	var err error
	if acpHost != nil {
		// getAIModel's 'acp' case; the agent sees Alma's tools through its
		// MCP proxy, plus the dynamic tool its own tool calls arrive as.
		tools = acp.AcpTools(tools)
		model, err = acpHost.Model(acpsession.WithTurn(t.ctx, p.ThreadID, t.storageID), p, tools)
		if err == nil {
			model = withUniversalMultimodalInput(model)
		}
	} else {
		model, err = t.r.Model(p, fetch)
	}
	if err != nil {
		return nil, &nodebridge.TurnError{Message: err.Error(), Name: "Error"}
	}
	if model == nil {
		return nil, &nodebridge.TurnError{Message: "turn model is nil", Name: "Error"}
	}
	if p.AIModelInGo && acpHost == nil {
		// go-bridge(turnaimodel): what prepare derived from the model it left to Go.
		adoptAIModel(p, model.Provider())
	}
	if acpHost == nil {
		t.mu.Lock()
		t.builtModelID, t.builtModelProvider = model.ModelID(), model.Provider()
		t.mu.Unlock()
	}
	var current []ai.ModelMessage
	if len(p.ModelMessages) > 0 {
		if err := json.Unmarshal(p.ModelMessages, &current); err != nil {
			return nil, &nodebridge.TurnError{Message: "bad modelMessages: " + err.Error(), Name: "Error"}
		}
	}
	instructions := ai.InstructionsText(p.SystemPrompt)
	if len(p.SystemWithCache) > 0 && string(p.SystemWithCache) != "null" {
		var sys []ai.ModelMessage
		if err := json.Unmarshal(p.SystemWithCache, &sys); err == nil && len(sys) > 0 {
			instructions = ai.InstructionsMessages(sys...)
		}
	}
	if p.StripStatelessInGo {
		// go-bridge(turnprovideropts), request build R3: prepare's
		// sanitizeStatelessResponseMessages on the prepared messages.
		current = stripUnpersistedResponseItemIDs(current, statelessResponseProviderKeys(runnerProviderOptions(p)))
	}
	if p.TurnContexts != nil {
		// go-bridge(turncontexts): prepare's placeTurnContexts + save, before the markers.
		current = t.placeTurnContextsInGo(current, p.TurnContexts)
	}
	if p.PromptCacheInGo {
		// go-bridge(turnpromptcache): prepare's applyCaching + buildSystemWithCacheControl.
		current = applyCaching(current, p.EffectiveProviderType)
		sys := buildSystemWithCacheControl(p.SystemPrompt, p.EffectiveProviderType)
		instructions = ai.InstructionsMessages(sys...)
		log.Printf("[PromptCache] Applied cache markers for %s provider (system: %d part(s), messages: last 2 marked)", p.EffectiveProviderType, len(sys))
	}
	if p.ThoughtSignaturesInGo {
		// go-bridge(turnthoughtsig): prepare's injectThoughtSignaturesForGemini, after the markers.
		current = injectThoughtSignaturesForGemini(current)
		log.Printf("[ThoughtSignature] Injected dummy thought signatures for Gemini image generation model: %s (Go)", p.ModelID)
	}
	providerOptions := runnerProviderOptions(p)
	var activeTools []string
	if p.InitialActiveTools != nil {
		activeTools = append([]string{}, (*p.InitialActiveTools)...)
		if activeTools == nil {
			activeTools = []string{}
		}
	}
	var maxOut *int
	if p.MaxOutputTokens != nil && *p.MaxOutputTokens > 0 {
		n := int(*p.MaxOutputTokens)
		maxOut = &n
	}

	var (
		tr            *tracker
		trStorageID   string
		seed          *ai.UIMessage
		latest        *ai.UIMessage
		hasVisible    bool
		firstTok      *float64
		lastStr       *float64
		notification  string
		autoContinues int
		maxAutoCont   = maxAutoContinue()
		brokenOff     = 0 // replies asked for again because they broke off
		announced     int
		brokenLeaks   int
		cutStreak     int
		prevReasoning bool
		acpDenials    int
		// firstWaiting is a first row held for the next chunk (firstRowWaits).
		firstWaiting *ai.UIMessage
		firstEnded   bool
	)
	defer func() {
		if tr != nil {
			t.r.clearLiveMsg(trStorageID, tr.epoch)
		}
	}()

	// sanitizeStatelessResponseMessages: Node strips the prepared messages;
	// each streamText call and step input is stripped again here.
	statelessKeys := statelessResponseProviderKeys(providerOptions)
	staleThinking := map[string]bool{}
	for _, sig := range p.StaleThinkingSignatures {
		staleThinking[sig] = true
	}
	// G4a: what Go's own turns recorded is in Go's ledger, not Node's.
	traceInGo := TraceInGoEnabled()
	turnHash := t.systemHash()
	// The provider's own type decides whether thinking is bound to the prefix:
	// effectiveProviderType is only the SDK family speaking the wire, and
	// kimi-coding-plan's is "anthropic" (goTurnSdkTypes), which made
	// bindsThinking(effectiveProviderType) always true for a Kimi plan.
	providerType := p.EffectiveProviderType
	if p.Provider != nil && p.Provider.Type != "" {
		providerType = p.Provider.Type
	}
	thinkingBound := bindsThinking(providerType)
	isStaleThinking := func(sig string) bool {
		if !thinkingBound {
			return false
		}
		return staleThinking[sig] || (traceInGo && goThinkingLedger.isStale(sig, turnHash))
	}
	// B6: streamTurn's Gemini AttemptCompletion handling (gemini.go).
	geminiCompletion := false
	if p.IsGeminiTextModel {
		for _, tl := range p.Tools {
			if tl.Name == attemptCompletionTool {
				geminiCompletion = true
				break
			}
		}
	}
	recovery := newCompletionRecovery(p.HasCalledOtherToolsInSession)
	// B6: prepareStep's mid-turn compaction (compaction.go).
	compaction := t.newCompaction(sink, statelessKeys)
	t.setCompaction(compaction) // a turn cut short keeps it too (cutshort_compaction.go)
	// Run limits (runlimits.go): the turn's time and cost caps.
	limits := t.runLimits()
	t.startModel = t.threadModelNow()
	baseHeaders := turnHeaders(p)
	supportsFast := slices.Contains(p.ModelServiceTiers, "priority") || baseHeaders["x-alma-service-tier"] != ""
	initialFastVal, initialFastSet := t.threadFastNow()
	for {
		compaction.startCall()
		current = dropHollowAssistantModelMessages(stripUnpersistedResponseItemIDs(current, statelessKeys))
		iterCtx, iterCancel := context.WithCancel(t.ctx)
		wd := newWatchdog(p, iterCancel, t.userWait())
		iterCtx = providers.WithLocalModelNotice(iterCtx, wd.localModel)
		t.mu.Lock()
		t.wd = wd
		t.mu.Unlock()
		wd.reset()

		var stepMu sync.Mutex
		turnMessages := current
		stopWhen := stopConditions(
			func(steps []*ai.StepResult) bool { return len(steps) >= maxSteps+compaction.extraStep() },
			geminiCompletion,
			func([]*ai.StepResult) bool { return t.steeringPending() },
		)
		if limits != nil {
			stopWhen = append(stopWhen, limits.reached)
		}
		streamCtx := iterCtx
		if acpHost != nil {
			// A fresh agent session gets the whole history flattened into one
			// prompt: keep the replay within budget (acp-replay-budget.ts).
			window := 0
			if p.ContextWindow != nil {
				window = int(*p.ContextWindow)
			}
			// agy also cuts any prompt past ~192 KB, newest text first to go.
			maxBytes := acpsession.ReplayBudgetBytes(acpsession.IsAgyCommand(p.ACP.AcpCommand), p.SystemPrompt)
			if replay := acpsession.BoundReplayMessagesWithin(current, acpsession.ReplayBudgetTokens(window), maxBytes, 0); replay.Changed {
				log.Printf("[ACP] Bounded the history replay: %d oldest messages left out, %d parts clipped", replay.OmittedMessages, replay.ClippedParts)
				turnMessages = replay.Messages
			}
			// One step: the agent runs its own tool loop.
			stopWhen = []ai.StopCondition{func(steps []*ai.StepResult) bool { return len(steps) >= 1 }}
			streamCtx = acpsession.WithTurn(iterCtx, p.ThreadID, t.storageID)
		}
		var acpTrace *acpStepTracker
		var onChunk func(ai.StreamPart)
		var turnMinSideSeq uint64
		if acpHost != nil {
			sd := acpHost.StreamDeps(nil)
			if sd.SideChannel != nil {
				turnMinSideSeq = sd.SideChannel.Seq()
			}
			acpTrace = newACPStepTracker(sd.ToolParent, func(o *jsjson.Object) {
				t.emitTraceStep(o, nil)
			})
			onChunk = acpTrace.Observe
		}
		baseOnChunk := onChunk
		onChunk = func(part ai.StreamPart) {
			if isRetryClearingChunk(part) {
				t.clearRetryStatus()
			}
			if baseOnChunk != nil {
				baseOnChunk(part)
			}
		}
		onRetry := func(ev ai.RetryEvent) {
			if t.isAborted() || t.r == nil || t.r.Threads == nil {
				return
			}
			wd.resetStep()
			code, msg := retryErrorInfo(ev.Error)
			if code == 0 {
				code = ev.StatusCode
			}
			t.retryShown.Store(true)
			t.r.broadcastRetryStatus(p.ThreadID, retryStatusPayload(
				p.ThreadID, ev.Attempt, ev.MaxAttempts, code, msg, ev.Delay.Milliseconds(), time.Now(), retryLayerRequest,
			))
		}
		streamCtx, brokenLeak := withDSMLBroken(streamCtx)
		result := ai.StreamText(streamCtx, ai.StreamTextOptions{
			Model: model,
			PromptOptions: ai.PromptOptions{
				Instructions:          instructions,
				Messages:              turnMessages,
				AllowSystemInMessages: true,
			},
			CallSettings:    ai.CallSettings{MaxOutputTokens: maxOut},
			Tools:           tools,
			ActiveTools:     activeTools,
			Headers:         baseHeaders,
			ProviderOptions: providerOptions,
			StopWhen:        stopWhen,
			DeferToolCalls:  t.deferToolCallsForSteer(acpHost != nil),
			PrepareStep: func(o ai.PrepareStepOptions) (*ai.PrepareStepResult, error) {
				wd.resetStep()
				var res *ai.PrepareStepResult
				if hdrs := t.stepFastHeaders(baseHeaders, supportsFast, initialFastVal, initialFastSet); hdrs != nil {
					res = &ai.PrepareStepResult{Headers: hdrs}
				}
				if sanitized := stripUnpersistedResponseItemIDs(o.Messages, statelessKeys); len(o.Messages) > 0 && &sanitized[0] != &o.Messages[0] {
					if res == nil {
						res = &ai.PrepareStepResult{}
					}
					res.Messages = sanitized
				}
				at, loaded := t.widenActiveTools(o)
				t.keepLoadedTools()
				if len(loaded) > 0 {
					base := o.Messages
					if res != nil && res.Messages != nil {
						base = res.Messages
					}
					if noted, changed := noteDeferredToolsLoaded(base, loaded); changed {
						if res == nil {
							res = &ai.PrepareStepResult{}
						}
						res.Messages = noted
					}
				}
				if at != nil {
					if res == nil {
						res = &ai.PrepareStepResult{}
					}
					res.ActiveTools = at
				}
				// Gemini: remind the model to finish the tool loop (step > 0
				// only, after ToolSearch widening, from the step's own messages).
				if geminiCompletion && o.StepNumber > 0 {
					if calledOther, calledCompletion := recovery.observe(o.Steps); calledOther && !calledCompletion && recovery.takeStepReminder() {
						log.Printf("[AttemptCompletion:prepareStep] Reminding Gemini to finish the tool loop")
						withReminder := append(append([]ai.ModelMessage{}, o.Messages...), attemptCompletionReminderMessage())
						if res == nil {
							res = &ai.PrepareStepResult{}
						}
						res.Messages = stripUnpersistedResponseItemIDs(withReminder, statelessKeys)
					}
				}
				// A Gemini model behind another API's format ends every step
				// with a user turn (gemini.go relayedGeminiUserTurn).
				if geminiCompletion && o.StepNumber > 0 && p.EffectiveProviderType != "google" {
					base := o.Messages
					if res != nil && res.Messages != nil {
						base = res.Messages
					}
					if ended, changed := relayedGeminiUserTurn(base); changed {
						if res == nil {
							res = &ai.PrepareStepResult{}
						}
						res.Messages = ended
					}
				}
				// The prepareStep wrapper: this step's tool results were built
				// after the turn-start vision strip; later steps move the cache
				// breakpoints to the tail.
				stepMessages := o.Messages
				if res != nil && res.Messages != nil {
					stepMessages = res.Messages
				}
				setMessages := func(m []ai.ModelMessage) {
					if res == nil {
						res = &ai.PrepareStepResult{}
					}
					res.Messages = m
					stepMessages = m
				}
				// Mid-turn compaction (Node's prepareStepCompaction), on the
				// step's messages before the wrapper, as streamTurn orders it.
				if compaction.shouldCheckStep(o.StepNumber) {
					names := activeTools
					if res != nil && res.ActiveTools != nil {
						names = res.ActiveTools
					}
					if compacted, stale := compaction.step(iterCtx, o, stepMessages, names, wd.reset); compacted != nil {
						for _, sig := range stale {
							staleThinking[sig] = true
						}
						setMessages(compacted)
					}
				}
				if cleaned, n := stripEmptyToolResultTexts(stepMessages); n > 0 {
					setMessages(cleaned)
				}
				if safe := stripImagesForNonVisionModel(stepMessages, p.TurnVisionInput); len(safe) > 0 && &safe[0] != &stepMessages[0] {
					setMessages(safe)
				}
				t.mu.Lock()
				if !t.sentImages {
					t.sentImages = messagesContainImages(stepMessages)
				}
				t.mu.Unlock()
				if o.StepNumber > 0 {
					setMessages(refreshCacheMarkers(stepMessages, p.EffectiveProviderType))
				}
				// Replayed thinking whose prefix changed would 400 the whole
				// request. Node's ledger named the stale signatures at handoff;
				// what this turn records is bound to its own system prompt.
				if bound, dropped, disable := dropUnboundThinking(stepMessages, isStaleThinking); dropped > 0 {
					setMessages(bound)
					suffix := ""
					if disable {
						suffix = "; thinking off for the rest of this turn"
					}
					log.Printf("[ThinkingBinding] Step %d: dropped %d thinking block(s) bound to an older prefix%s", o.StepNumber, dropped, suffix)
					if disable {
						t.mu.Lock()
						t.thinkingDisabled = true
						t.mu.Unlock()
					}
				}
				// latestStepInputMessages = turn.lastSentModelMessages = stepResult.messages ?? stepArgs.messages
				stepMu.Lock()
				t.latestStepInput = stepMessages
				stepMu.Unlock()
				t.mu.Lock()
				t.lastSent = stepMessages
				thinkingOff := t.thinkingDisabled
				t.mu.Unlock()
				if thinkingOff {
					if res == nil {
						res = &ai.PrepareStepResult{}
					}
					res.ProviderOptions = thinkingDisabledProviderOptions()
				}
				return res, nil
			},
			RepairToolCall: repairToolCall,
			OnChunk:        onChunk,
			OnRetry:        onRetry,
			OnError:        t.onStreamError,
			OnStepFinish: func(s *ai.StepResult) {
				t.addSpend(s)
				if acpTrace != nil {
					t.recordACPFinalTraceStep(acpTrace, s)
				} else {
					t.recordTraceStep(s)
				}
				if !emptyStep(s) {
					var cu any
					var ok bool
					if acpHost != nil {
						if r, isReader := acpHost.(acpContextUsedReader); isReader && p.ContextWindow != nil && *p.ContextWindow > 0 {
							if used := r.TurnContextUsed(p.ThreadID, p.ProviderID); used > 0 {
								cu, ok = contextUsageUpdate(p.ThreadID, float64(used), *p.ContextWindow), true
							}
						}
					}
					if !ok {
						cu, ok = stepContextUsage(p.ThreadID, s.Usage, p.ContextWindow)
					}
					if ok {
						if err := t.r.Threads.Broadcast(t.ctx, "context_usage_update", cu, nil); err != nil {
							log.Printf("[turns] go turn %s: step context_usage_update: %v", p.TurnID, err)
						}
					}
				}
				if p.IsGeminiTextModel && slices.ContainsFunc(s.ToolCalls(), func(tc ai.StreamPart) bool { return tc.ToolName == attemptCompletionTool }) {
					log.Printf("[AttemptCompletion] Model called AttemptCompletion, marking as complete")
				}
			},
		})

		var acpSteerCancelled atomic.Bool
		var stopACPSteerWatch func()
		if acpHost != nil {
			if sc, ok := acpHost.(acpSteerCanceller); ok {
				if steered := t.steerPending(); steered != nil {
					watchDone := make(chan struct{})
					var watchWG sync.WaitGroup
					watchWG.Add(1)
					go func() {
						defer watchWG.Done()
						tick := time.NewTicker(acpSteerPoll)
						defer tick.Stop()
						for {
							select {
							case <-watchDone:
								return
							case <-iterCtx.Done():
								return
							case <-tick.C:
								if t.isAborted() {
									return
								}
								if steered() && sc.CancelForSteer(p.ThreadID) {
									acpSteerCancelled.Store(true)
									log.Printf("[turns] turn %s: pending steer triggered ACP soft session/cancel for thread %s", p.TurnID, p.ThreadID)
									return
								}
							}
						}
					}()
					stopACPSteerWatch = func() {
						close(watchDone)
						watchWG.Wait()
					}
				}
			}
		}
		stopACPWatch := func() {
			if stopACPSteerWatch != nil {
				stopACPSteerWatch()
				stopACPSteerWatch = nil
			}
		}

		iterations := 0
		var lastRaw []ai.UIMessagePart
		// ReadUIMessageStream is pull-based (no unbounded queue to bound).
		var snapshots iter.Seq2[ai.UIMessage, error]
		if acpHost != nil {
			// processACPFullStream: text and tool parts in the agent's order.
			deps := acpHost.StreamDeps(func(err error) {
				log.Printf("ACP stream error: %v", err)
				t.setCaptured(acpsession.WithAgyAcpHint(err, p.ACP.AcpCommand), true)
			})
			deps.MinSideSeq = turnMinSideSeq
			snapshots = func(yield func(ai.UIMessage, error) bool) {
				_ = acpsession.ProcessFullStream(result.Stream(), deps, func(m ai.UIMessage) bool { return yield(m, nil) })
			}
		} else {
			snapshots = ai.ReadUIMessageStream(ai.ReadUIMessageStreamOptions{
				Message: seed,
				Stream: repairUIMessageChunks(ai.ToUIMessageStream(result.Stream(), ai.UIMessageStreamOptions{
					Tools:   tools,
					OnError: uiErrorText,
				})),
				OnError:          func(err error) { t.setCaptured(err, true) },
				TerminateOnError: false,
			})
			// G339: a by-name call to a tool this turn left out is loaded and
			// retried (PrepareStep above): its unavailable-tool card is not a
			// failure.
			var catalog map[string]*ai.Tool
			if activeTools != nil && tools != nil {
				catalog = tools.Tools
			}
			snapshots = hideLoadedToolErrors(snapshots, catalog)
		}
		// writeFirst inserts the assistant row (/turn/row first); stop
		// reports an abort.
		writeFirst := func(store ai.UIMessage, eff []ai.UIMessagePart, ended bool) (bool, *nodebridge.TurnError) {
			body, err := json.Marshal(store)
			if err != nil {
				log.Printf("[turns] turn %s: marshal row: %v", p.TurnID, err)
				return false, nil
			}
			if hasFinishedStep(store.Parts) {
				t.wroteStep.Store(true)
			}
			if hasExecutedToolOrFile(store.Parts) {
				t.rowHasTool.Store(true)
			}
			t.r.fence()
			resp, err := t.row(nodebridge.RowFirst, body, ended)
			t.firstRowDone()
			if err != nil {
				stopACPWatch()
				iterCancel()
				t.stopTimer()
				wd.stop()
				return false, &nodebridge.TurnError{Message: "assistant row insert failed: " + err.Error(), Name: "Error"}
			}
			if resp.Aborted {
				t.abort()
				return true, nil
			}
			t.rowKeepsTools.Store(true)
			t.keepLoadedTools()
			var stored []ai.UIMessagePart
			if len(resp.Parts) > 0 {
				if err := json.Unmarshal(resp.Parts, &stored); err != nil {
					stored = eff
				}
			}
			if tr != nil {
				t.r.clearLiveMsg(trStorageID, tr.epoch)
			}
			tr = &tracker{epoch: t.r.nextStreamEpoch(p.TurnID)}
			trStorageID = t.storageID
			tr.init(stored)
			t.r.setLiveMsg(p.ThreadID, t.storageID, tr.epoch, int64(tr.seq), stored)
			t.resetRowState()
			return false, nil
		}
		var loops loopGuard
		var loopErr *nodebridge.TurnError
		for msg := range snapshots {
			iterations++
			if t.isAborted() || wd.hasFired() {
				break
			}
			parts := msg.Parts
			lastRaw = parts
			if loopErr = loops.check(parts); loopErr != nil {
				log.Printf("[turns] turn %s: reasoning loops (one passage repeated); stopping the stream", p.TurnID)
				iterCancel()
				break
			}
			if loopErr = t.repeats.check(parts); loopErr != nil {
				log.Printf("[turns] turn %s: the same tool call finished %d times in a row; stopping the stream", p.TurnID, repeatCallMax)
				iterCancel()
				break
			}
			if acpHost != nil {
				wd.setInTool(toolPausedExcept(parts, func(id string) bool { return acpHost.Denied(p.ThreadID, id) }))
			} else {
				wd.setInTool(toolPaused(parts))
			}
			wd.reset()
			msg.ID = t.uiMessageID
			if n := stripNotificationFromParts(parts); n != "" {
				notification = n
			}
			eff := mergeInjectedParts(parts, t.getInjected())
			emittedDelta := false
			if tr != nil && t.inActivePath() {
				if deltas := tr.deltas(t.storageID, p.ThreadID, eff); len(deltas) > 0 {
					emittedDelta = true
					// Publish the watermarked live snapshot before broadcasting
					// so a client resyncing immediately upon seeing a later seq
					// observes at least this seq even on loopback.
					t.r.setLiveMsg(p.ThreadID, t.storageID, tr.epoch, int64(tr.seq), eff)
					types := make([]string, len(eff))
					for i := range eff {
						types[i] = eff[i].Type
					}
					bctx, bcancel := context.WithTimeout(context.Background(), broadcastTimeout)
					if err := t.r.Threads.Broadcast(bctx, "message_delta",
						jsjson.Obj("messageId", t.storageID, "threadId", p.ThreadID, "deltas", deltas), types); err != nil {
						log.Printf("[turns] turn %s: delta broadcast: %v", p.TurnID, err)
					}
					bcancel()
				}
			}
			t.applyApprovals(eff)
			t.annotateToolDurations(eff)
			t.annotateReasoningDurations(eff)
			if emittedDelta && tr != nil {
				t.r.setLiveMsg(p.ThreadID, t.storageID, tr.epoch, int64(tr.seq), eff)
			}
			store := ai.UIMessage{ID: t.uiMessageID, Role: msg.Role, Metadata: msg.Metadata, Parts: eff}
			if hasExecutedToolOrFile(eff) {
				t.rowHasTool.Store(true)
			}
			if emittedDelta || hasStreamingOutputForRetryClear(eff) {
				t.clearRetryStatus()
			}
			if hasUserVisibleOutput(eff) {
				hasVisible = true
			}
			latest = &store
			// performance.now()'s sub-millisecond reading: finalizeTurn's
			// streamingDurationMs (and so tokensPerSecond) of a fast stream is
			// last − first, which whole milliseconds would make 0.
			now := epochMsFine(time.Now())
			if msg.Role == "assistant" && firstTok == nil && hasUserVisibleOutput(eff) {
				firstTok = &now
			}
			nowCopy := now
			lastStr = &nowCopy

			isReasoning := partsInReasoning(eff)
			ended := !isReasoning && prevReasoning
			prevReasoning = isReasoning
			if tr != nil {
				// Serialized only when the throttle writes it: a snapshot a
				// chunk is the whole reply so far, and marshaling each made
				// a long one-word-per-chunk reply quadratic (the turn stalled).
				t.writeStream(&store, ended)
				continue
			}
			// Node's first row is the snapshot its loop reads, and
			// readUIMessageStream queues the one live message object: by
			// then the chunk after a text-start / reasoning-start (the first
			// delta, from the same provider read) has landed in it. So an
			// opening empty text or reasoning part waits for the next chunk.
			if acpHost == nil && firstRowWaits(eff) {
				firstWaiting = &store
				firstEnded = firstEnded || ended
				continue
			}
			if acpHost != nil && acpSteerCancelled.Load() && len(eff) == 0 {
				continue
			}
			ended = ended || firstEnded
			firstWaiting, firstEnded = nil, false
			stop, terr := writeFirst(store, eff, ended)
			if terr != nil {
				return nil, terr
			}
			if stop {
				break
			}
		}
		stopACPWatch()
		// The stream ended on a waiting first row (no chunk came after its
		// text-start): Node had written it at the text-start.
		if firstWaiting != nil && tr == nil && !t.isAborted() && !wd.hasFired() {
			if _, terr := writeFirst(*firstWaiting, firstWaiting.Parts, firstEnded); terr != nil {
				return nil, terr
			}
		}
		firstWaiting, firstEnded = nil, false
		t.firstRowDone()
		wd.stop()
		t.stopTimer()
		if acpTrace != nil {
			acpTrace.FlushPending()
		}

		if fired, e := wd.result(); fired {
			t.promoteForegroundTasks()
			iterCancel()
			return nil, e
		}
		if loopErr != nil && !t.isAborted() {
			return nil, loopErr
		}
		aborted := t.isAborted()
		if !aborted {
			if acpSteerCancelled.Load() && latest != nil && settleSteerInterruptedParts(latest.Parts) {
				if tr != nil && t.inActivePath() {
					if deltas := tr.deltas(t.storageID, p.ThreadID, latest.Parts); len(deltas) > 0 {
						t.r.setLiveMsg(p.ThreadID, t.storageID, tr.epoch, int64(tr.seq), latest.Parts)
						types := make([]string, len(latest.Parts))
						for i := range latest.Parts {
							types[i] = latest.Parts[i].Type
						}
						bctx, bcancel := context.WithTimeout(context.Background(), broadcastTimeout)
						if err := t.r.Threads.Broadcast(bctx, "message_delta",
							jsjson.Obj("messageId", t.storageID, "threadId", p.ThreadID, "deltas", deltas), types); err != nil {
							log.Printf("[turns] turn %s: steer settle delta broadcast: %v", p.TurnID, err)
						}
						bcancel()
					}
				}
				t.writeStream(latest, false)
			}
			t.flushPending()
		} else {
			t.waitStopGate()
		}
		if aborted && latest != nil && iterations > 0 {
			if body, err := json.Marshal(latest); err == nil {
				t.r.fence()
				if _, err := t.row(nodebridge.RowStopped, body, false); err != nil {
					log.Printf("[turns] turn %s: stopped row: %v", p.TurnID, err)
				}
			}
		}
		t.reindex("settle", t.storageID)
		if iterations == 0 && !aborted {
			if acpSteerCancelled.Load() && t.steeringPending() {
				// Soft session/cancel for a mid-turn steer ended the ACP prompt
				// before any snapshot arrived; clear any cancel error and fold.
				t.setCaptured(nil, false)
			} else {
				iterCancel()
				t.mu.Lock()
				captured := t.captured
				t.mu.Unlock()
				if captured != nil {
					t.setCaptured(nil, false)
					return nil, toTurnError(captured)
				}
				return nil, &nodebridge.TurnError{Message: "LLM_EMPTY_STREAM", Name: "Error"}
			}
		}
		if aborted {
			iterCancel()
			return nil, &nodebridge.TurnError{Message: "Generation stopped", Name: "AbortError"}
		}

		steps := awaitSteps(result)
		compaction.endCall(steps)
		limits.endCall(steps)
		// continuationBase is what a continuation call (steering, the Gemini
		// retry, a nudge) sends again: the last step's request as it went
		// out plus that step's output. A mid-turn compaction replaces the
		// history only in the step requests, so current plus every response
		// would send the history from before the compaction again, and
		// compact it a second time (Discord: iamguantik).
		continuationBase := func() []ai.ModelMessage {
			stepMu.Lock()
			stepInput := t.latestStepInput
			stepMu.Unlock()
			if len(steps) > 0 && stepInput != nil && steps[len(steps)-1].Response.Messages != nil {
				return append(append([]ai.ModelMessage{}, stepInput...), steps[len(steps)-1].Response.Messages...)
			}
			var resp []ai.ModelMessage
			if end := result.End(); end != nil {
				resp = end.ResponseMessages
			}
			return append(append([]ai.ModelMessage{}, current...), resp...)
		}

		// Steering: fold the user's mid-turn messages in, continue in a new bubble.
		// A steer sent after a model switch is not folded: the turn ends and
		// the follow-up turn runs it on the new model (steermodel.go).
		pending := t.steeringPending()
		steerSwitch := pending && t.steerModelSwitch() != ""
		if pending && !steerSwitch {
			t.r.fence()
			// G4b: the fold in Go (steerfold.go); Node's take where Go would not
			// reproduce it.
			if SteeringInGoEnabled() && t.isAborted() {
				iterCancel()
				return nil, &nodebridge.TurnError{Message: "Generation stopped", Name: "AbortError"}
			}
			if f, why := t.foldSteersInGo(); f != nil {
				steers := f.steers
				if acpHost != nil {
					current = append(append([]ai.ModelMessage{}, current...), steers...)
				} else {
					current = append(continuationBase(), steers...)
				}
				t.setBubbleID(f.storageID, f.uiMessageID)
				t.setInsertOptions(f.insert)
				if tr != nil && trStorageID != "" {
					t.r.clearLiveMsg(trStorageID, tr.epoch)
				}
				tr, seed, latest = nil, nil, nil
				trStorageID = ""
				prevReasoning = false
				t.mu.Lock()
				t.injected = nil
				t.captured = nil
				t.mu.Unlock()
				t.resetTimings()
				t.steerFolded = true
				limits.restart()
				log.Printf("[turns] turn %s: folded %d steering message(s); continuing", p.TurnID, len(steers))
				iterCancel()
				continue
			} else if why != "kill switch" {
				log.Printf("[turns] turn %s: steering fold left to Node (%s)", p.TurnID, why)
			}
			sctx, scancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
			take := nodebridge.TurnSteeringRequest{TurnID: p.TurnID, Take: true}
			if sb := t.r.SteerBodies; sb != nil {
				take.Queue, take.Bodies = sb(p.ThreadID)
			} else if q := t.r.SteerQueue; q != nil {
				take.Queue = q(p.ThreadID)
			}
			sr, err := t.bridge().TurnSteering(sctx, take)
			scancel()
			switch {
			case err != nil:
				log.Printf("[turns] turn %s: steering take: %v", p.TurnID, err)
			case sr.Aborted:
				t.abort()
				iterCancel()
				return nil, &nodebridge.TurnError{Message: "Generation stopped", Name: "AbortError"}
			case len(sr.Steers) > 0 && string(sr.Steers) != "null":
				var steers []ai.ModelMessage
				if err := json.Unmarshal(sr.Steers, &steers); err != nil {
					log.Printf("[turns] turn %s: bad steers: %v", p.TurnID, err)
					break
				}
				if acpHost != nil {
					// steeredPrompt for ACP: the agent keeps its own history.
					current = append(append([]ai.ModelMessage{}, current...), steers...)
				} else {
					current = append(continuationBase(), steers...)
				}
				if sr.MessageStorageID != "" {
					t.setBubbleID(sr.MessageStorageID, sr.UIMessageID)
					t.setInsertOptions(nil) // Node's take placed the bubble
				}
				if tr != nil && trStorageID != "" {
					t.r.clearLiveMsg(trStorageID, tr.epoch)
				}
				tr, seed, latest = nil, nil, nil
				trStorageID = ""
				prevReasoning = false
				t.mu.Lock()
				t.injected = nil
				t.captured = nil
				t.mu.Unlock()
				t.resetTimings()
				t.steerFolded = true
				limits.restart()
				log.Printf("[turns] turn %s: folded %d steering message(s); continuing", p.TurnID, len(steers))
				t.markSteeringDelivered(take.Queue)
				iterCancel()
				continue
			}
			// No Node to take what Go refused: end the turn as after a model
			// switch, so the follow-up turn runs the steer. Continuing would
			// skip every tool call for a message the model never gets.
			if t.nodeLess() && sr != nil && sr.Pending > 0 {
				log.Printf("[Steering] turn %s: ending the turn so its follow-up runs the steer Go could not fold", p.TurnID)
				steerSwitch = true
			}
		}

		if msg := limits.message(); msg != "" {
			log.Printf("[turns] turn %s: run limit reached, ending the turn", p.TurnID)
			iterCancel()
			return nil, &nodebridge.TurnError{Message: msg, Name: turnLimitErrorName}
		}

		// ACP: a denied tool can end the agent's turn with nothing to say;
		// continue so it can acknowledge the denial (at most 3 times).
		if acpHost != nil && !steerSwitch {
			if acpDenials < maxACPDenialContinuations && !t.isAborted() && acpHost.TakeDenial(p.ThreadID) {
				acpDenials++
				log.Printf("[ACP] Auto-continuing after permission denial (attempt %d/%d)", acpDenials, maxACPDenialContinuations)
				t.r.fence()
				cr, ins, err := t.acpContinue()
				switch {
				case err != nil:
					log.Printf("[turns] turn %s: ACP continuation: %v", p.TurnID, err)
				case cr.Aborted:
					t.abort()
					iterCancel()
					return nil, &nodebridge.TurnError{Message: "Generation stopped", Name: "AbortError"}
				default:
					t.setBubbleID(cr.MessageStorageID, cr.UIMessageID)
					t.setInsertOptions(ins) // nil: Node's continuation placed the bubble
					if tr != nil && trStorageID != "" {
						t.r.clearLiveMsg(trStorageID, tr.epoch)
					}
					current = acpAfterDenial(current, latest)
					tr, seed, latest = nil, nil, nil
					trStorageID = ""
					prevReasoning = false
					t.mu.Lock()
					t.injected = nil
					t.mu.Unlock()
					t.setCaptured(nil, false)
					iterCancel()
					continue
				}
			}
		}

		// Gemini stopped without AttemptCompletion: retry in the same bubble.
		if acpHost == nil && geminiCompletion && len(steps) > 0 && !steerSwitch {
			calledOther, calledCompletion := recovery.observe(steps)
			lastStep := steps[len(steps)-1]
			final := hasFinalAnswer(lastStep)
			if recovery.shouldRetry(t.isAborted(), lastStep.FinishReason, calledOther, calledCompletion, final) {
				n := recovery.startRetry()
				log.Printf("[AttemptCompletion] Gemini stopped mid-task, starting recovery #%d", n)
				if end := result.End(); end != nil {
					resp := end.ResponseMessages
					current = append(continuationBase(), attemptCompletionReminderMessage())
					log.Printf("[AttemptCompletion] Retrying with %d messages (added %d response messages + 1 reminder)", len(current), len(resp))
					t.setCaptured(nil, false)
					seed = t.sameBubbleSeed()
					iterCancel()
					continue
				}
				log.Printf("[AttemptCompletion] Failed to get response messages for retry")
			} else if calledOther && !calledCompletion && !final && !t.isAborted() {
				log.Printf("[AttemptCompletion] Gemini stopped without final output (recovery attempts: %d)", recovery.retryCount())
			}
		}

		// Same-bubble auto-continue (off for the Gemini AttemptCompletion config).
		var last *ai.StepResult
		if len(steps) > 0 {
			last = steps[len(steps)-1]
		}
		cut := findCutOffToolInput(lastRaw)
		// Cut off by us, not in transit: its arguments ran away (runaway.go).
		runaway := ""
		if cut != "" {
			runaway = takeRunawayToolInput(findCutOffToolCallID(lastRaw))
		}
		// Where streamTurn asks (cutOffStreak.exceeded): only when it could continue.
		if acpHost == nil && !geminiCompletion && last != nil && autoContinues < maxAutoCont && !t.isAborted() {
			if cut == "" {
				cutStreak = 0
			} else {
				cutStreak++
			}
		}
		if cut != "" && cutStreak > maxCutOffContinues {
			log.Printf("[turns] turn %s: %s call cut off %d times in a row, stopping", p.TurnID, cut, cutStreak)
			iterCancel()
			msg := cutOffStopMessage(cut, cutStreak)
			if runaway != "" {
				msg = runawayStopMessage(cut, runaway, cutStreak)
			}
			return nil, &nodebridge.TurnError{Message: msg, Name: "Error"}
		}
		for _, s := range steps {
			if len(s.ToolCalls()) > 0 {
				announced = 0
				break
			}
		}
		announces := tools != nil && len(tools.Tools) > 0 && announced < maxAnnouncedContinues && announcedNextStep(last)
		rewrite := brokenLeak.Load() && brokenLeaks < maxBrokenLeakContinues
		// Tools ran, and then the reply stopped in the middle of its thinking:
		// the turn looked finished and nothing said it wasn't. (With nothing
		// done yet the turn is retried whole, as LLM_EMPTY_STREAM below.)
		brokeOff := last != nil && brokenOff < maxBrokenOffReasks && stepBrokeOff(steps, last.Text()) &&
			latest != nil && hasExecutedToolWork(latest.Parts)
		if brokeOff {
			brokenOff++
		}
		if acpHost == nil && !geminiCompletion && last != nil && autoContinues < maxAutoCont && !steerSwitch && (shouldAutoContinue(last, cut) || announces || rewrite || brokeOff) {
			autoContinues++
			nudge := "Your turn ended before the task was finished. Continue working from where you left off until it is fully complete."
			switch {
			case rewrite && cut == "":
				brokenLeaks++
				nudge = brokenLeakNudge
			case announces && !shouldAutoContinue(last, cut):
				announced++
				nudge = announcedNudge
			case cut != "" && runaway != "":
				nudge = runawayNudge(cut, runaway)
			case cut != "":
				nudge = "Your previous " + cut + " tool call was cut off in transit while its arguments were streaming, so it never ran. Issue it again; if its arguments are very long, split the work into smaller calls."
			case last.FinishReason == "length":
				nudge = "Your previous message reached the output length limit and was cut off. Continue from exactly where you left off; do not repeat any text you already wrote."
			}
			current = append(continuationBase(), ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "<system-reminder>" + nudge + "</system-reminder>"}}})
			t.setCaptured(nil, false)
			seed = t.sameBubbleSeed()
			log.Printf("[turns] turn %s: auto-continue %d/%d (finish %s)", p.TurnID, autoContinues, maxAutoCont, last.FinishReason)
			iterCancel()
			continue
		}
		iterCancel()
		if acpSteerCancelled.Load() && steerSwitch {
			t.setCaptured(nil, false)
		}

		if latest != nil {
			executed := hasExecutedToolWork(latest.Parts)
			if !hasVisible && !executed && !(acpSteerCancelled.Load() && steerSwitch) {
				if te := t.takeCapturedError(); te != nil {
					return nil, te
				}
				if !isSilentNotificationOnlyTurn(last, notification, t.isChannelTurn()) {
					return nil, &nodebridge.TurnError{Message: "LLM_EMPTY_STREAM", Name: "Error"}
				}
				log.Printf("[turns] turn %s: silent channel completion (notification-only, finish=stop)", p.TurnID)
			}
			if hasVisible && !executed && isToolSelectionPayloadText(assistantResponseText(latest.Parts)) {
				return nil, &nodebridge.TurnError{Message: "LLM_EMPTY_STREAM", Name: "Error"}
			}
		} else if !hasVisible && !(acpSteerCancelled.Load() && steerSwitch) {
			if te := t.takeCapturedError(); te != nil {
				return nil, te
			}
			return nil, &nodebridge.TurnError{Message: "LLM_EMPTY_STREAM", Name: "Error"}
		}

		out := &nodebridge.TurnOutcome{
			MessageStorageID: t.storageID,
			UIMessageID:      t.uiMessageID,
			FirstTokenAtMs:   firstTok,
			LastStreamAtMs:   lastStr,
			LiveCompaction:   compaction.liveCompaction(),
		}
		t.mu.Lock()
		out.ToolTimingTracker = nodebridge.TurnToolTiming{StartTimestamps: copyMap(t.toolStartTS), Durations: copyMap(t.toolDur)}
		activated := append([]string{}, t.activated...)
		t.mu.Unlock()
		if t.p.StickyTools && t.p.InitialActiveTools != nil {
			out.LoadedTools = turnLoadedTools(*t.p.InitialActiveTools, activated, t.p.Tools)
		}
		if acpHost != nil {
			if r, isReader := acpHost.(acpContextUsedReader); isReader {
				out.ACPContextTokens = r.TurnContextUsed(p.ThreadID, p.ProviderID)
			}
		}
		if notification != "" {
			n := notification
			out.AlmaNotificationOverview = &n
		}
		// streamTurn reads this iteration's result only: the last step's
		// usage (else result.usage), and result.providerMetadata (the final
		// step's) for Anthropic's cache-write tokens.
		if len(steps) > 0 {
			if b, err := json.Marshal(steps[len(steps)-1].Usage); err == nil {
				out.TotalUsage = b
			}
			out.CacheWriteInputTokens = cacheWriteTokens(steps[len(steps)-1].ProviderMetadata)
			all := make([]*jsjson.Object, 0, len(steps))
			for _, s := range steps {
				o := jsjson.Obj("finishReason", s.FinishReason)
				if s.RawFinishReason != "" {
					o.Set("rawFinishReason", s.RawFinishReason)
				}
				o.Set("usage", s.Usage)
				if s.Performance != nil {
					o.Set("performance", s.Performance)
				}
				all = append(all, o)
			}
			if b, err := jsjson.Marshal(all); err == nil {
				out.AllSteps = b
			}
		} else if u, ok := awaitUsage(result); ok {
			if b, err := json.Marshal(u); err == nil {
				out.TotalUsage = b
			}
		}
		return out, nil
	}
}

// turnSource returns the best-known source tag for this turn (Go-entered
// facts first, then tool-gate metadata when Node prepared the turn).
func (t *turn) turnSource() string {
	if s := t.localSource(); s != "" {
		return s
	}
	if t.p.PersonalGate != nil && t.p.PersonalGate.Source != nil && *t.p.PersonalGate.Source != "" {
		return *t.p.PersonalGate.Source
	}
	if nt := t.p.NativeTools; nt != nil {
		if nt.BashGate != nil && nt.BashGate.Source != nil && *nt.BashGate.Source != "" {
			return *nt.BashGate.Source
		}
		if nt.AskUser != nil && nt.AskUser.Source != nil && *nt.AskUser.Source != "" {
			return *nt.AskUser.Source
		}
	}
	return ""
}

// sentFromApp reports whether the user sent this turn in the app: it is
// known to name no source, as a channel's turn, a scheduled task's and one
// that resumes the thread do. The thread may be a channel's all the same,
// and what the turn sends goes to the conversation, not to that chat
// (ALMA_CHAT_ID; Discord: fan). A turn whose source is not told is not.
func (t *turn) sentFromApp() bool {
	nt := t.p.NativeTools
	told := t.p.GoEntered != nil || nt != nil && (nt.BashGate != nil || nt.AskUser != nil)
	return told && t.turnSource() == ""
}

// isChannelTurn reports whether this turn belongs to an external channel
// conversation (either by its source or by a channel_mappings row).
func (t *turn) isChannelTurn() bool {
	if isChannelSource(t.turnSource()) {
		return true
	}
	if t.r.DB == nil || t.p.ThreadID == "" {
		return false
	}
	db := t.r.DB()
	if db == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM channel_mappings WHERE thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, t.p.ThreadID).Scan(&one) == nil
}

// sameBubbleSeed is captureSameBubbleContinuation: the stored assistant row
// seeds the next call's snapshots (nil restarts from empty parts).
func (t *turn) sameBubbleSeed() *ai.UIMessage {
	if snap := t.dirtySnapshotFor(t.storageID); snap != nil {
		cp := *snap
		return &cp
	}
	if m, ok := t.readRowGo(); ok {
		return m
	}
	resp, err := t.row(nodebridge.RowRead, nil, false)
	if err != nil || len(resp.Message) == 0 || string(resp.Message) == "null" {
		return nil
	}
	var m ai.UIMessage
	if json.Unmarshal(resp.Message, &m) == nil && m.Role == "assistant" {
		return &m
	}
	return nil
}

// stopConditions is streamTurn's stopWhen: the step limit, then (Gemini
// with AttemptCompletion) hasToolCall('AttemptCompletion'), then steering.
func stopConditions(stepLimit ai.StopCondition, geminiCompletion bool, steering ai.StopCondition) []ai.StopCondition {
	if geminiCompletion {
		return []ai.StopCondition{stepLimit, ai.HasToolCall(attemptCompletionTool), steering}
	}
	return []ai.StopCondition{stepLimit, steering}
}

func copyMap[K comparable](m map[K]float64) map[K]float64 {
	out := make(map[K]float64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// maxAnnouncedContinues caps consecutive announcedNextStep continuations (reset whenever a step calls a tool).
const maxAnnouncedContinues = 4

// brokenLeakNudge follows a tool call the model wrote as broken text markup
// (withDSMLBroken); maxBrokenLeakContinues bounds the retries in a turn.
const brokenLeakNudge = "Your previous message ended in a tool call written as text markup that was broken off, so it never ran and was not shown. Issue that call again through the tool-call mechanism, not as text."

const maxBrokenLeakContinues = 2

// maxCutOffContinues is MAX_CUT_OFF_CONTINUES (electron/cutOffStreak.ts): a
// tool call cut off in transit is issued again this many times in a row, and
// the next cut ends the turn with cutOffStopMessage — a provider that cuts a
// long call once cuts it again, and ten re-writes of an 8–12 KB Bash call
// helped nobody (X: @Xezn_w).
const maxCutOffContinues = 2

// cutOffStopMessage is cutOffStopMessage (electron/cutOffStreak.ts).
func cutOffStopMessage(tool string, times int) string {
	return "The " + tool + " call was cut off " + strconv.Itoa(times) + " times in a row while the model was still writing its arguments: the provider ended the reply mid-call each time, so Alma stopped retrying. Ask for the work in smaller steps (a long script as a file written in parts), or try another model or provider."
}

const announcedNudge = "Your message ended by announcing your next step, but you made no tool call, so that step never ran. Carry it out now with your tools; if there is nothing left to do, say so in one sentence."

// announcedNextStep: the model's last step announced what it would do next
// and stopped there with no tool call, so the step never ran and the person
// had to type 继续 again and again. Two shapes:
//   - it ended on a colon ("同时我先排查 19 的 .bashrc 有没有拖慢启动的东西："),
//     Discord: signalhill, DeepSeek V4.1 Flash;
//   - its last clause says it is about to act ("好的，我来看一下。",
//     "OK, let me check the logs."), Discord: fan — 它会说好的，然后就没有下文了.
//
// A conditional offer ("如果需要，我来改") or a sign-off ("我先到这",
// "我继续盯着") is an answer, not an announcement. Node has the same rule
// (electron/announced-next-step.ts).
func announcedNextStep(last *ai.StepResult) bool {
	if last == nil || last.FinishReason != "stop" || len(last.ToolCalls()) > 0 {
		return false
	}
	text := strings.TrimRightFunc(last.Text(), func(r rune) bool { return unicode.IsSpace(r) || r == '*' || r == '_' || r == '`' })
	if strings.HasSuffix(text, ":") || strings.HasSuffix(text, "：") {
		return true
	}
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, "？") {
		return false
	}
	sentence, clause := announcedLastClause(text)
	if clause == "" || announcedConditional.MatchString(sentence) {
		return false
	}
	for _, s := range announcedSignOff {
		if strings.Contains(sentence, s) {
			return false
		}
	}
	// Any clause of the last sentence: "好嘞，我这就去核对 V89 的切断点，
	// 同时读取画布节点" announces in its second clause and lists the rest
	// (Discord: fan, Gemini).
	for _, c := range strings.FieldsFunc(sentence, func(r rune) bool { return strings.ContainsRune("，,；;", r) }) {
		c = strings.TrimLeft(c, " \t\r\n*_`>#-")
		if announcedCN.MatchString(c) || announcedEN.MatchString(c) {
			return true
		}
	}
	return false
}

var (
	announcedCN          = lazyre.New(`^(?:我|让我)(?:这就|马上|立刻|立即|现在|先|来|去|开始|接着|继续)|^让我|^(?:这就|马上|立刻|立即)(?:去|来|开始|动手|处理)|^正在|^稍等`)
	announcedEN          = lazyre.New(`^(?:let me|let's|i'll|i will|i'm going to|i am going to|going to)(?: now| first| go| quickly)? (?:check|look|run|start|begin|investigate|fix|update|read|search|open|try|take|dig|inspect|review|test|write|create|add|implement|find|see|explore|examine|debug|verify|edit|modify|change|install|build|make|go|do|get|pull|fetch|analy[sz]e)\b`)
	announcedSignOff     = []string{"先到这", "先这样", "先停", "盯着", "关注", "留意", "等你", "等您", "让我知道"}
	announcedConditional = lazyre.New(`如果|要是|的话|是否|要不要|if |whether|would you|should i|want me`)
)

// announcedLastClause is the text's last sentence, lower-cased, and that
// sentence's last clause.
func announcedLastClause(text string) (sentence, clause string) {
	body := strings.TrimRightFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("。．.!！…~～", r) })
	cut := 0
	for _, s := range []string{"\n", "。", "！", "!", "？", "?", ". "} {
		if i := strings.LastIndex(body, s); i >= 0 && i+len(s) > cut {
			cut = i + len(s)
		}
	}
	sentence = strings.ToLower(strings.TrimSpace(body[cut:]))
	from := 0
	for _, s := range []string{"，", ",", "；", ";"} {
		if i := strings.LastIndex(sentence, s); i >= 0 && i+len(s) > from {
			from = i + len(s)
		}
	}
	clause = strings.TrimLeft(sentence[from:], " \t\r\n*_`>#-")
	return sentence, clause
}

// shouldAutoContinue is streamTurn's same-bubble continuation trigger.
func shouldAutoContinue(last *ai.StepResult, cut string) bool {
	if cut != "" {
		return true
	}
	calls, results := len(last.ToolCalls()), len(last.ToolResults())
	switch last.FinishReason {
	case "tool-calls", "length":
		return true
	case "stop", "error":
	default: // a reason the SDK did not recognise, with calls = still working
		if calls > 0 {
			return true
		}
	}
	return calls > results
}

func awaitSteps(result *ai.StreamTextResult) []*ai.StepResult {
	type res struct {
		steps []*ai.StepResult
		err   error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := result.Steps()
		ch <- res{s, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			log.Printf("[turns] steps: %v", r.err)
		}
		return r.steps
	case <-time.After(stepsTimeout):
		log.Printf("[turns] steps: timed out")
		return nil
	}
}

// awaitUsage is result.usage under streamTurn's 5 s metrics timeout.
func awaitUsage(result *ai.StreamTextResult) (ai.Usage, bool) {
	type res struct {
		u   ai.Usage
		err error
	}
	ch := make(chan res, 1)
	go func() {
		u, err := result.TotalUsage()
		ch <- res{u, err}
	}()
	select {
	case r := <-ch:
		return r.u, r.err == nil && result.End() != nil
	case <-time.After(stepsTimeout):
		return ai.Usage{}, false
	}
}

// cacheWriteTokens is providerMetadata.anthropic.cacheCreationInputTokens
// when truthy.
func cacheWriteTokens(md provider.ProviderMetadata) *float64 {
	a := md["anthropic"]
	if a == nil {
		return nil
	}
	v, _ := a.Get("cacheCreationInputTokens")
	if f, ok := v.(float64); ok && f != 0 && !math.IsNaN(f) {
		return &f
	}
	return nil
}

func uiErrorText(err any) string {
	switch e := err.(type) {
	case nil:
		return "unknown error"
	case error:
		return e.Error()
	case string:
		return e
	}
	b, err2 := jsjson.Marshal(err)
	if err2 != nil {
		return fmt.Sprint(err)
	}
	return string(b)
}

func (t *turn) steeringPending() bool {
	if q := t.r.SteerQueue; q != nil {
		// B28: the registry's queue, after a fence (every steer Node queued
		// before it has reached Go).
		t.r.fence()
		return len(q(t.p.ThreadID)) > 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), stepsTimeout)
	defer cancel()
	resp, err := t.bridge().TurnSteering(ctx, nodebridge.TurnSteeringRequest{TurnID: t.p.TurnID})
	if err != nil {
		return false
	}
	return resp.Pending > 0
}

// row runs one /turn/row op and applies its injected parts / abort flag.
func (t *turn) row(op string, body json.RawMessage, reasoningEnded bool) (*nodebridge.TurnRowResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	switch op {
	case nodebridge.RowFirst:
		if resp, ok := t.firstRowGo(body, reasoningEnded); ok {
			return resp, nil
		}
	case nodebridge.RowStopped:
		if t.stoppedRowGo(body) {
			return &nodebridge.TurnRowResponse{}, nil
		}
	}
	resp, err := t.turnRow(ctx, nodebridge.TurnRowRequest{TurnID: t.p.TurnID, Op: op, Message: body, ReasoningEnded: reasoningEnded})
	if err != nil {
		return nil, err
	}
	t.setInjected(resp.InjectedParts)
	if resp.Aborted && op != nodebridge.RowFirst {
		t.abort()
	}
	return resp, nil
}

// writeStream is the throttled streaming upsert: at once when reasoning just
// ended or a second has passed since the last write, else deferred to the
// end of that second (the latest snapshot wins). Each snapshot is a deep
// copy nothing mutates once it is queued, so it is marshaled at write time.
func (t *turn) resetRowState() {
	t.rowMu.Lock()
	if t.pendingTimer != nil {
		t.pendingTimer.Stop()
		t.pendingTimer = nil
	}
	t.pending = nil
	t.latestSnap = nil
	t.latestSnapStorageID = ""
	t.rowDirty = false
	t.rowMu.Unlock()
}

func (t *turn) dirtySnapshotFor(storageID string) *ai.UIMessage {
	t.rowMu.Lock()
	defer t.rowMu.Unlock()
	if !t.rowDirty || t.latestSnap == nil || t.latestSnapStorageID != storageID {
		return nil
	}
	return t.latestSnap
}

// rowInterval is how long a streaming reply waits before it is saved again. A
// save writes the whole reply, so a long one is saved less often: about 512 KB
// a second at most, up to five seconds apart. Until then it is read from the
// turn itself (OverlayLiveMessages), and a stop or the turn's end saves it at
// once.
func rowInterval(lastBytes int) time.Duration {
	return min(max(rowWriteInterval, time.Duration(lastBytes)*time.Second/rowBytesPerSecond), rowWriteIntervalMax)
}

func (t *turn) writeStream(msg *ai.UIMessage, ended bool) {
	t.rowMu.Lock()
	defer t.rowMu.Unlock()
	t.latestSnap = msg
	t.latestSnapStorageID = t.p.ThreadID + "--" + msg.ID
	t.rowDirty = true
	if ended || time.Since(t.lastWrite) >= rowInterval(t.lastRowBytes) {
		if t.pendingTimer != nil {
			t.pendingTimer.Stop()
			t.pendingTimer = nil
		}
		t.pending = nil
		t.writeLocked(msg, ended)
		return
	}
	t.pending = msg
	if t.pendingTimer == nil {
		remaining := rowInterval(t.lastRowBytes) - time.Since(t.lastWrite)
		t.pendingTimer = time.AfterFunc(remaining, func() {
			t.rowMu.Lock()
			defer t.rowMu.Unlock()
			t.pendingTimer = nil
			if t.pending != nil && !t.isAborted() {
				b := t.pending
				t.pending = nil
				t.writeLocked(b, false)
			}
		})
	}
}

func (t *turn) writeLocked(msg *ai.UIMessage, ended bool) bool {
	body, err := json.Marshal(msg)
	if err != nil {
		log.Printf("[turns] turn %s: marshal row: %v", t.p.TurnID, err)
		return false
	}
	t.r.fence()
	if hasFinishedStep(msg.Parts) {
		t.wroteStep.Store(true)
	}
	if hasExecutedToolOrFile(msg.Parts) {
		t.rowHasTool.Store(true)
	}
	wrote := t.streamRowGo(msg.ID, body, ended)
	if !wrote {
		if _, err := t.row(nodebridge.RowStream, body, ended); err != nil {
			log.Printf("[turns] turn %s: stream row: %v", t.p.TurnID, err)
		} else {
			wrote = true
		}
	}
	t.lastWrite, t.lastRowBytes = time.Now(), len(body)
	if wrote && t.latestSnap == msg {
		t.rowDirty = false
	}
	return wrote
}

func (t *turn) stopTimer() {
	t.rowMu.Lock()
	defer t.rowMu.Unlock()
	if t.pendingTimer != nil {
		t.pendingTimer.Stop()
		t.pendingTimer = nil
	}
}

func (t *turn) flushPending() {
	t.rowMu.Lock()
	defer t.rowMu.Unlock()
	if t.pending != nil {
		b := t.pending
		t.pending = nil
		t.writeLocked(b, false)
		return
	}
	if t.rowDirty && t.latestSnap != nil {
		t.writeLocked(t.latestSnap, false)
	}
}

// inActivePath is the delta gate: the row is on the thread's active path
// (an empty path means every row is). The path is re-read every 2 s.
func (t *turn) inActivePath() bool {
	if time.Since(t.pathAt) >= activePathRefresh {
		t.pathAt = time.Now()
		t.path = nil
		if db := t.r.DB(); db != nil {
			var meta sql.NullString
			if err := db.QueryRow(`SELECT metadata FROM chat_threads WHERE id=?`, t.p.ThreadID).Scan(&meta); err == nil && meta.Valid {
				var m struct {
					ActivePath []any `json:"activePath"`
				}
				if json.Unmarshal([]byte(meta.String), &m) == nil {
					for _, v := range m.ActivePath {
						if s, ok := v.(string); ok {
							t.path = append(t.path, s)
						}
					}
				}
			}
		}
	}
	if len(t.path) == 0 {
		return true
	}
	for _, id := range t.path {
		if id == t.storageID {
			return true
		}
	}
	return false
}

func (t *turn) resetTimings() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reasonStart = map[int]float64{}
	t.reasonDur = map[int]float64{}
}

func setExtra(p *ai.UIMessagePart, k string, v any) {
	if p.Extra == nil {
		p.Extra = jsjson.NewObject()
	}
	p.Extra.Set(k, v)
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func (t *turn) applyApprovals(parts []ai.UIMessagePart) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.approvals) == 0 {
		return
	}
	for i := range parts {
		if d, ok := t.approvals[parts[i].ToolCallID]; ok && parts[i].ToolCallID != "" {
			setExtra(&parts[i], "approvalDecision", d.Clone())
		}
	}
}

// annotateToolDurations is annotateToolCallDurations.
func (t *turn) annotateToolDurations(parts []ai.UIMessagePart) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for i := range parts {
		p := &parts[i]
		if !isToolType(p.Type) || p.ToolCallID == "" {
			continue
		}
		id := p.ToolCallID
		if _, ok := t.toolStart[id]; !ok {
			if ts, ok := toFloat(extraValue(p, "executionStartedAt")); ok {
				t.toolStartTS[id] = ts
				t.toolStart[id] = time.UnixMilli(int64(ts))
			} else {
				t.toolStart[id] = now
				t.toolStartTS[id] = epochMs(now)
			}
		}
		setExtra(p, "executionStartedAt", t.toolStartTS[id])
		if p.State == ai.ToolStateOutputAvailable || p.State == ai.ToolStateOutputError {
			if _, ok := t.toolDur[id]; !ok {
				d := now.Sub(t.toolStart[id]).Milliseconds()
				t.toolDur[id] = float64(max(0, d))
			}
		}
		if d, ok := t.toolDur[id]; ok {
			setExtra(p, "executionDurationMs", d)
		}
	}
}

// annotateReasoningDurations is annotateReasoningDurations (by part index).
func (t *turn) annotateReasoningDurations(parts []ai.UIMessagePart) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := epochMs(time.Now())
	for i := range parts {
		p := &parts[i]
		if p.Type != "reasoning" {
			continue
		}
		if _, ok := t.reasonStart[i]; !ok {
			if ts, ok := toFloat(extraValue(p, "reasoningStartedAt")); ok {
				t.reasonStart[i] = ts
			} else {
				t.reasonStart[i] = now
			}
		}
		started := t.reasonStart[i]
		setExtra(p, "reasoningStartedAt", started)
		if p.State != "streaming" {
			if _, ok := t.reasonDur[i]; !ok {
				if d, ok := toFloat(extraValue(p, "reasoningDurationMs")); ok {
					t.reasonDur[i] = d
				} else {
					t.reasonDur[i] = max(0, now-started)
				}
			}
		}
		if d, ok := t.reasonDur[i]; ok {
			setExtra(p, "reasoningDurationMs", d)
		}
	}
}

// toolSet is the prepared tools, each executed in Node.
func (t *turn) toolSet() *ai.ToolSet {
	if len(t.p.Tools) == 0 {
		return nil
	}
	ts := &ai.ToolSet{}
	for _, def := range t.p.Tools {
		ts.Add(def.Name, t.tool(def))
	}
	return ts
}

func decodeOrNil(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	v, err := jsjson.Decode(raw)
	if err != nil {
		return nil
	}
	return v
}

func (t *turn) tool(def nodebridge.TurnTool) *ai.Tool {
	tool := &ai.Tool{Description: def.Description, Strict: def.Strict}
	switch def.Type {
	case "dynamic":
		tool.Type = "dynamic"
	case "provider":
		tool.Type = "provider"
		tool.ID = def.ID
		if o, ok := decodeOrNil(def.Args).(*jsjson.Object); ok {
			tool.Args = o
		}
	}
	schema := decodeOrNil(def.InputSchema)
	if schema == nil {
		schema = jsjson.Obj("type", "object", "properties", jsjson.NewObject())
	}
	name := def.Name
	// The AI SDK validates a call's input when it parses it (and repairs it
	// on failure); the validator is the tool's real schema in Node, or for a
	// native or MCP tool Go's copy of it (native_validate.go, mcp_validate.go)
	// when the input passes.
	nativeKind := nativeKindOf(def)
	// G35: an MCP tool's zod, read back from its schema (mcp_validate.go).
	var mcpZod *zodNode
	if def.MCP != nil {
		mcpZod, _ = compileMCPSchema(schema)
	}
	tool.InputSchema = &ai.Schema{JSONSchema: schema, Validate: func(v any) (any, error) {
		if nativeKind != "" {
			if out, ok := nativeValidate(nativeKind, v); ok {
				return out, nil
			}
			// G165: zod's error text, written in Go where it is sure of it.
			if cause, ok := nativeIssues(nativeKind, v); ok {
				return nil, &provider.RenderedError{Message: cause, Rendered: cause}
			}
		}
		if mcpZod != nil {
			if out, ok := mcpZod.parse(v); ok {
				return out, nil
			}
			// G166: zod's error text, written in Go where it is sure of it.
			if cause, ok := mcpZod.issues(v); ok {
				return nil, &provider.RenderedError{Message: cause, Rendered: cause}
			}
		}
		return t.validate(name, v)
	}}
	if len(def.ProviderOptions) > 0 && string(def.ProviderOptions) != "null" {
		var po provider.ProviderOptions
		if json.Unmarshal(def.ProviderOptions, &po) == nil {
			tool.ProviderOptions = po
		}
	}
	tool.Execute = func(input any, opts ai.ToolExecutionOptions) (any, error) {
		if block, blocked := t.personalPreGate(def, input, opts); blocked {
			return block, nil
		}
		if err := t.awaitSnapshot(name); err != nil {
			return nil, err
		}
		defer t.personalGated.Delete(opts.ToolCallID)
		if def.MCP != nil {
			if out, handled, err := t.execMCP(def, input, opts); handled {
				return out, err
			}
		}
		if def.Native == nil {
			// G446: the wake says Go was never given the tool
			t.noteNodeWhy(opts.ToolCallID, "not tagged native")
		} else if t.personalKeepsInNode(def, opts) {
			t.noteNodeWhy(opts.ToolCallID, "personal gate")
		} else if out, handled, err := t.execNative(def, input, opts); handled {
			return out, err
		}
		return t.execInNode(name, input, opts)
	}
	tool.ToModelOutput = func(o ai.ToModelOutputOptions) (provider.ToolResultOutput, error) {
		t.mu.Lock()
		mo := t.modelOutputs[o.ToolCallID]
		t.mu.Unlock()
		if mo != nil {
			return *mo, nil
		}
		if s, ok := o.Output.(string); ok {
			return provider.ToolResultOutput{Type: "text", Value: s}, nil
		}
		return provider.ToolResultOutput{Type: "json", Value: o.Output}, nil
	}
	return tool
}

// execInNode runs one tool call in Node (/turn/tool).
func (t *turn) execInNode(name string, input any, opts ai.ToolExecutionOptions) (any, error) {
	_, gated := t.personalGated.Load(opts.ToolCallID)
	ctx := opts.Ctx
	if ctx == nil {
		ctx = t.ctx
	}
	in, err := jsjson.Marshal(input)
	if err != nil || jsjson.IsUndefined(input) || input == nil {
		in = json.RawMessage("{}")
	}
	msgs := nodeToolMessages(opts.Messages)
	resp, err := t.bridge().TurnTool(ctx, nodebridge.TurnToolRequest{TurnID: t.p.TurnID, ToolCallID: opts.ToolCallID, ToolName: name, Input: in, Messages: msgs, Validated: true, Rearview: t.takeRearview(), Gated: gated, BashEnv: t.nodeBashEnv(name)})
	if err != nil {
		return nil, err
	}
	if resp.Aborted {
		t.abort()
		return nil, errors.New("Generation stopped")
	}
	t.setInjected(resp.InjectedParts)
	t.mu.Lock()
	if resp.SelectionsChanged {
		t.selectionsChanged = true
	}
	if len(resp.ModelOutput) > 0 && string(resp.ModelOutput) != "null" {
		var mo provider.ToolResultOutput
		if json.Unmarshal(resp.ModelOutput, &mo) == nil {
			t.modelOutputs[opts.ToolCallID] = &mo
		}
	}
	if d, ok := decodeOrNil(resp.ApprovalDecision).(*jsjson.Object); ok && d != nil {
		t.approvals[opts.ToolCallID] = d
	}
	t.mu.Unlock()
	if resp.Error != "" {
		if resp.ErrorString != "" {
			// What node mode's model reads (getErrorMessage), e.g. a thrown ZodError.
			return nil, &provider.RenderedError{Message: resp.Error, Rendered: resp.ErrorString}
		}
		return nil, errors.New(resp.Error)
	}
	return decodeOrNil(resp.Output), nil
}

// validate runs safeValidateTypes against the tool's schema in Node.
func (t *turn) validate(toolName string, v any) (any, error) {
	in, err := jsjson.Marshal(v)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(t.ctx, bridgeCallTimeout)
	defer cancel()
	resp, err := t.bridge().TurnValidate(ctx, nodebridge.TurnValidateRequest{TurnID: t.p.TurnID, ToolName: toolName, Input: in})
	if err != nil {
		return nil, err
	}
	if !resp.Success {
		// Cause is getErrorMessage(cause) already: Go must not render it again.
		return nil, &provider.RenderedError{Message: resp.Cause, Rendered: resp.Cause}
	}
	if len(resp.Value) == 0 {
		return jsjson.NewObject(), nil
	}
	return jsjson.Decode(resp.Value)
}

// toTurnError maps a stream error onto what Node's error classification reads.
// takeCapturedError is the stream's captured error, as the turn's error, for
// a turn that ended without visible output: server.ts throws it in place of
// LLM_EMPTY_STREAM, so a deterministic failure (an ACP agent's -32603) is
// shown as itself instead of retried three times as an empty reply (#885).
// nil when the stream captured none.
func (t *turn) takeCapturedError() *nodebridge.TurnError {
	t.mu.Lock()
	captured := t.captured
	t.mu.Unlock()
	if captured == nil {
		return nil
	}
	t.setCaptured(nil, false)
	return toTurnError(captured)
}

func toTurnError(err any) *nodebridge.TurnError {
	if te := cutError(err); te != nil {
		return te
	}
	return toTurnErrorAsIs(err)
}

// capturedTurnError is toTurnError for the turn's captured stream error,
// with Value set when it is not an Error: Node's onError keeps a stream
// error chunk's plain object, and a node-mode finish reports it as
// JSON.stringify(value, null, 2), not as an Error's message and stack.
func capturedTurnError(v any) *nodebridge.TurnError {
	te := toTurnError(v)
	switch v.(type) {
	case nil, error, string:
		return te
	}
	if b, err := jsjson.Marshal(v); err == nil && (len(b) > 0 && b[0] == '{') && os.Getenv("ALMA_NODE_TURN_CAPTURED_VALUE") != "1" {
		te.Value = b
	}
	return te
}

// toTurnErrorAsIs is toTurnError without the cut mapping, for an API call
// error's cause: a connection that died before the response is the fetch's
// rejection, not a cut body.
func toTurnErrorAsIs(err any) *nodebridge.TurnError {
	switch e := err.(type) {
	case nil:
		return &nodebridge.TurnError{Message: "unknown error", Name: "Error"}
	case *provider.APICallError:
		retryable := e.IsRetryable
		out := &nodebridge.TurnError{Message: e.Message, Name: e.Name(), StatusCode: e.StatusCode, ResponseBody: e.ResponseBody, ResponseHeaders: e.ResponseHeaders, URL: e.URL, IsRetryable: &retryable}
		if e.Cause != nil {
			out.Cause = toTurnErrorAsIs(e.Cause)
		}
		if e.RequestBodyValues != nil && turnErrorDetailInGo() {
			if b, err := jsjson.Marshal(e.RequestBodyValues); err == nil {
				out.RequestBodyValues = b
			}
		}
		return out
	case *acp.RequestError:
		// An ACP agent's JSON-RPC error: Node turns it into an Error whose
		// message carries data.details (acpStreamError).
		return &nodebridge.TurnError{Message: e.Detail(), Name: "Error"}
	case *ai.RetryError:
		out := &nodebridge.TurnError{Message: e.Message, Name: e.Name()}
		if e.LastError != nil {
			out.LastError = toTurnError(e.LastError)
		}
		return out
	case error:
		name := "Error"
		if n, ok := e.(interface{ Name() string }); ok {
			name = n.Name()
		}
		if errors.Is(e, context.Canceled) {
			name = "AbortError"
		}
		out := &nodebridge.TurnError{Message: e.Error(), Name: name}
		// A Node system error's code (TypeError ERR_INVALID_URL):
		// toPublicGenerationError reads it into details.code.
		if c, ok := e.(interface{ Code() string }); ok {
			out.Code = c.Code()
		}
		return out
	case string:
		return &nodebridge.TurnError{Message: e, Name: "Error"}
	}
	return &nodebridge.TurnError{Message: uiErrorText(err), Name: "Error"}
}

// turnErrorDetailInGo: ALMA_NODE_TURN_ERROR_DETAIL=1 leaves an API call
// error's request body off its TurnError again (Node reads the same switch
// and leaves a RetryError's lastError a plain object).
func turnErrorDetailInGo() bool { return os.Getenv("ALMA_NODE_TURN_ERROR_DETAIL") != "1" }

// turnCutErrorInGo: ALMA_NODE_TURN_CUT_ERROR=1 sends a transport cut as Go's
// own error ("unexpected EOF", through streamTurn's onError) again.
func turnCutErrorInGo() bool { return os.Getenv("ALMA_NODE_TURN_CUT_ERROR") != "1" }

// wsaECONNRESET is WSAECONNRESET, Windows' ECONNRESET.
const wsaECONNRESET = syscall.Errno(10054)

// cutError is undici's body error for a response that broke off mid-body,
// for the Go error that says so: `TypeError: terminated` whose cause is the
// socket's (SocketError UND_ERR_SOCKET "other side closed" for a closed
// connection, ECONNRESET for a reset). stream-termination.ts and
// isRetryableError read it as a cut stream, and toPublicGenerationError's
// details come from the cause. A fetch's own rejection (an APICallError,
// "Cannot connect to API") is not a cut. nil when err is not one.
func cutError(err any) *nodebridge.TurnError {
	e, ok := err.(error)
	if !ok || e == nil || !turnCutErrorInGo() {
		return nil
	}
	var api *provider.APICallError
	if errors.As(e, &api) || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return nil
	}
	switch {
	case errors.Is(e, io.ErrUnexpectedEOF):
		return &nodebridge.TurnError{Name: "TypeError", Message: "terminated",
			Cause: &nodebridge.TurnError{Name: "SocketError", Code: "UND_ERR_SOCKET", Message: "other side closed"}}
	case errors.Is(e, syscall.ECONNRESET) || (runtime.GOOS == "windows" && errors.Is(e, wsaECONNRESET)):
		return &nodebridge.TurnError{Name: "TypeError", Message: "terminated",
			Cause: &nodebridge.TurnError{Name: "Error", Code: "ECONNRESET", Message: "read ECONNRESET"}}
	}
	return nil
}

// toolCompanions is activeToolSet.ts TOOL_COMPANIONS (in its key order): a
// parent tool is never exposed without the tools that finish or cancel it.
var toolCompanions = []struct {
	parent     string
	companions []string
}{
	{"Bash", []string{"BashOutput", "KillShell"}},
	{"Task", []string{"TaskOutput"}},
}

func expandActiveToolCompanions(active []string, available map[string]bool) []string {
	out := append([]string{}, active...)
	has := map[string]bool{}
	for _, n := range out {
		has[n] = true
	}
	for _, c := range toolCompanions {
		if !has[c.parent] {
			continue
		}
		for _, n := range c.companions {
			if available[n] && !has[n] {
				has[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// mentionsOverflowArchive is activeToolSet.ts mentionsOverflowArchive: a
// tool result in context names the overflow archive directory.
func mentionsOverflowArchive(msgs []ai.ModelMessage, dir string) bool {
	if dir == "" {
		return false
	}
	esc, _ := json.Marshal(dir)
	escaped := string(esc[1 : len(esc)-1])
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		for _, part := range m.Parts {
			if part.Output == nil {
				continue
			}
			b, err := jsjson.Marshal(part.Output)
			if err != nil {
				continue
			}
			if s := string(b); strings.Contains(s, dir) || strings.Contains(s, escaped) {
				return true
			}
		}
	}
	return false
}

// deferredCall is a call to a catalog tool this turn left out, by call id.
type deferredCall struct{ id, name string }

// deferredToolsCalled is activeToolSet.ts deferredToolsCalled: the last
// step's invalid calls (the SDK's NoSuchToolError) to tools of the catalog
// that are not active. Such a call is as good as a ToolSearch for that tool.
func deferredToolsCalled(calls []ai.StreamPart, catalog map[string]bool, active func(string) bool) []deferredCall {
	var out []deferredCall
	for _, call := range calls {
		if !call.Invalid || call.ToolCallID == "" {
			continue
		}
		name := call.ToolName
		switch e := call.Error.(type) {
		case *ai.NoSuchToolError:
			name = e.ToolName
		case *ai.InvalidToolInputError:
			name = e.ToolName
		}
		if !catalog[name] || active(name) {
			continue
		}
		replaced := false
		for i := range out { // a Map: a repeated id keeps its first place
			if out[i].id == call.ToolCallID {
				out[i].name, replaced = name, true
			}
		}
		if !replaced {
			out = append(out, deferredCall{call.ToolCallID, name})
		}
	}
	return out
}

// noteDeferredToolsLoaded is activeToolSet.ts noteDeferredToolsLoaded: the
// tool-error results of those calls, reworded so the model calls the tool
// again rather than reading "unavailable" as final.
func noteDeferredToolsLoaded(msgs []ai.ModelMessage, loaded []deferredCall) ([]ai.ModelMessage, bool) {
	if len(loaded) == 0 {
		return msgs, false
	}
	nameOf := func(id string) string {
		for _, l := range loaded {
			if l.id == id {
				return l.name
			}
		}
		return ""
	}
	var out []ai.ModelMessage
	for i, m := range msgs {
		if m.Role != "tool" || !m.HasParts() {
			continue
		}
		var parts []ai.ModelPart
		for j, part := range m.Parts {
			name := ""
			if part.ToolCallID != "" {
				name = nameOf(part.ToolCallID)
			}
			if part.Type != "tool-result" || name == "" {
				continue
			}
			if parts == nil {
				parts = append([]ai.ModelPart{}, m.Parts...)
			}
			parts[j].Output = &provider.ToolResultOutput{Type: "error-text", Value: "Tool '" + name + "' was not loaded yet; it is loaded now. Call it again with the same input."}
		}
		if parts == nil {
			continue
		}
		if out == nil {
			out = append([]ai.ModelMessage{}, msgs...)
		}
		m.Parts = parts
		out[i] = m
	}
	if out == nil {
		return msgs, false
	}
	return out, true
}

// turnLoadedTools is activeToolSet.ts turnLoadedTools: the tools the turn
// ended with active (the initial set, the ones it activated, their
// companions), less AttemptCompletion and anything not in the catalog,
// kept as metadata.loadedTools when the catalog has ToolSearch (auto tool
// selection), so later turns' tool lists only grow (the prompt cache).
func turnLoadedTools(initial, activated []string, tools []nodebridge.TurnTool) []string {
	available := map[string]bool{}
	for _, d := range tools {
		available[d.Name] = true
	}
	if !available["ToolSearch"] {
		return nil
	}
	set := append([]string{}, initial...)
	for _, a := range activated {
		if !slices.Contains(set, a) {
			set = append(set, a)
		}
	}
	var out []string
	for _, n := range expandActiveToolCompanions(set, available) {
		if n != "AttemptCompletion" && available[n] && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// keepLoadedTools writes the tools the turn has active on its row: when the
// row is new, and again once a ToolSearch loaded more. finalizeTurn writes
// the same list, but a turn that is stopped, fails or dies with the app never
// gets there, and the next turn, starting without those tools, would send a
// shorter tool list: the provider reads the whole conversation again (GitHub
// #670, postmortem 719).
func (t *turn) keepLoadedTools() {
	if !t.p.StickyTools || t.p.InitialActiveTools == nil || !t.rowKeepsTools.Load() {
		return
	}
	rows := t.localRows()
	if rows == nil {
		return
	}
	t.mu.Lock()
	activated := append([]string{}, t.activated...)
	key := t.storageID + " " + strconv.Itoa(len(activated))
	kept := t.toolsKept == key
	t.toolsKept = key
	t.mu.Unlock()
	if kept {
		return
	}
	tools := turnLoadedTools(*t.p.InitialActiveTools, activated, t.p.Tools)
	if len(tools) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	if !rows.MarkLoadedTools(ctx, t.storageID, tools) {
		// The next step tries again.
		t.mu.Lock()
		t.toolsKept = ""
		t.mu.Unlock()
	}
}

// widenActiveTools is the activeTools half of streamTurn's prepareStep: an
// overflow-archive pointer activates Read, a direct call to a tool the turn
// left out loads it (returned, so its error result is reworded), and the
// tools a ToolSearch of the last step found are activated (with their
// companions). nil = keep the initial set.
func (t *turn) widenActiveTools(o ai.PrepareStepOptions) ([]string, []deferredCall) {
	p := t.p
	if p.InitialActiveTools == nil || len(p.Tools) == 0 {
		return nil, nil
	}
	initial := *p.InitialActiveTools
	available := map[string]bool{}
	for _, d := range p.Tools {
		available[d.Name] = true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	isActivated := func(n string) bool {
		for _, a := range t.activated {
			if a == n {
				return true
			}
		}
		return false
	}
	add := func(n string) {
		if !isActivated(n) {
			t.activated = append(t.activated, n)
		}
	}
	if available["Read"] && !slices.Contains(initial, "Read") && !isActivated("Read") && mentionsOverflowArchive(o.Messages, p.OverflowDir) {
		add("Read")
	}
	var loaded []deferredCall
	if n := len(o.Steps); n > 0 && o.Steps[n-1] != nil {
		active := func(name string) bool { return slices.Contains(initial, name) || isActivated(name) }
		if loaded = deferredToolsCalled(o.Steps[n-1].ToolCalls(), available, active); len(loaded) > 0 {
			names := make([]string, 0, len(loaded))
			for _, l := range loaded {
				add(l.name)
				names = append(names, l.name)
			}
			log.Printf("[ToolSearch:prepareStep] Loaded tools the model called directly: %v", names)
		}
	}
	if n := len(o.Steps); n > 0 && o.Steps[n-1] != nil {
		last := o.Steps[n-1]
		results := last.ToolResults()
		for _, call := range last.ToolCalls() {
			if call.ToolName != "ToolSearch" {
				continue
			}
			for _, r := range results {
				if r.ToolCallID != call.ToolCallID {
					continue
				}
				out, _ := r.Output.(*jsjson.Object)
				if out == nil {
					break
				}
				found, _ := out.Get("tools")
				list, _ := found.([]any)
				for _, item := range list {
					obj, _ := item.(*jsjson.Object)
					if obj == nil {
						continue
					}
					id, _ := obj.Get("id")
					if s, ok := id.(string); ok && s != "" && available[s] {
						add(s)
					}
				}
				break
			}
		}
	}
	if len(t.activated) == 0 {
		return nil, loaded
	}
	set := append([]string{}, initial...)
	for _, a := range t.activated {
		if !slices.Contains(set, a) {
			set = append(set, a)
		}
	}
	log.Printf("[turns] turn %s: ToolSearch activated %v", p.TurnID, t.activated)
	return expandActiveToolCompanions(set, available), loaded
}

// recordTraceStep is streamTurn's onStepEnd -> agentTracingService.recordStep:
// the fields recordStep reads, sent to Node with /turn/finish.
func (t *turn) recordTraceStep(s *ai.StepResult) {
	if s == nil {
		return
	}
	o := jsjson.Obj("stepNumber", s.StepNumber, "finishReason", s.FinishReason, "usage", s.Usage,
		"toolCalls", dedupTraceToolCalls(s.ToolCalls()), "text", s.Text())
	if s.RawFinishReason != "" {
		o.Set("rawFinishReason", s.RawFinishReason)
	}
	if s.Response.ID != "" {
		o.Set("response", jsjson.Obj("id", s.Response.ID))
	}
	if len(s.Warnings) > 0 {
		o.Set("warnings", s.Warnings)
	}
	if s.ProviderMetadata != nil {
		o.Set("providerMetadata", s.ProviderMetadata)
	}
	t.emitTraceStep(o, stepThinkingSignatures(s))
}

func (t *turn) recordACPFinalTraceStep(tr *acpStepTracker, s *ai.StepResult) {
	if s == nil {
		return
	}
	t.emitTraceStep(tr.FinishStep(s), stepThinkingSignatures(s))
}

func stepThinkingSignatures(s *ai.StepResult) []string {
	var sigs []string
	for _, c := range s.Content {
		if sig := thinkingSignatureOf(c); sig != "" {
			sigs = append(sigs, sig)
		}
	}
	return sigs
}

func (t *turn) emitTraceStep(o *jsjson.Object, sigs []string) {
	// streamTurn's onStepEnd runs inside the stream: record the step now, so
	// a stopped or timed-out turn keeps it, then bind its thinking blocks.
	step, err := jsjson.Marshal(o)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()
	if TraceInGoEnabled() {
		// G4a: the thinking blocks are bound in Go's ledger.
		hash := t.systemHash()
		for _, sig := range sigs {
			goThinkingLedger.record(sig, hash)
		}
		sigs = nil
	}
	if t.trace != nil {
		// turn-trace: the step is Go's; Node binds the thinking blocks only.
		if t.trace.messageID == t.storageID {
			t.trace.recordStep(ctx, step)
		}
		if len(sigs) == 0 {
			return
		}
		step = nil
	}
	req := nodebridge.TurnTraceRequest{TurnID: t.p.TurnID, Step: step, MessageStorageID: t.storageID, Signatures: sigs}
	if len(sigs) > 0 {
		req.SystemHash = t.p.SystemHashInGo
		req.State = t.stepState(sigs, req.SystemHash)
	}
	req.Presend = t.takePresendState()
	if err := t.bridge().TurnTrace(ctx, req); err != nil {
		t.restorePresendState(req.Presend)
		log.Printf("[turns] turn %s: trace step: %v", t.p.TurnID, err)
	}
}

// finishState (G7 step 5) is what finish and finalize read of the prepared
// request, from Go's turn state; nil with G7's kill switches.
func (t *turn) finishState() *nodebridge.TurnFinishState {
	if !turnprep.Enabled() {
		return nil
	}
	st := nodebridge.FinishStateFrom(t.p)
	if t.presendUIIDs != nil {
		st.UIMessageIDs = t.presendUIIDs
	}
	if !t.tailAdopted.Load() {
		st.SystemPrompt = t.preTailSystemPrompt
	}
	if t.steerFolded {
		st.UIMessageIDs = nil
	}
	return st
}

// stepState (G7 step 5, group 3) is a step post's state: the model, and
// the hash Node binds sigs to when Go sent none; nil with G7's kill
// switches.
func (t *turn) stepState(sigs []string, systemHash string) *nodebridge.TurnStepState {
	if !turnprep.Enabled() {
		return nil
	}
	st := &nodebridge.TurnStepState{ModelID: t.p.ModelID}
	if len(sigs) > 0 && systemHash == "" {
		st.SystemHash = t.systemHash()
	}
	return st
}

// onStreamError is streamTurn's onError: the captured error, the trace's
// error record (Go's when Go owns the op), then Node's bookkeeping (the
// context-window rejection ledger, and the error record when Go did not
// write it).
func (t *turn) onStreamError(err any) {
	if cutError(err) != nil {
		// A body cut off mid-stream is not an error chunk in Node: undici's
		// "terminated" errors the provider's pipe, streamText's onError never
		// sees it (no trace record, no rejection check) and readUIMessageStream's
		// onError captures it if nothing came first.
		log.Printf("[turns] turn %s: transport cut (%v) is undici's terminated", t.p.TurnID, err)
		t.setCaptured(err, true)
		return
	}
	t.setCaptured(err, false)
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()
	te := toTurnError(err)
	traced := false
	if t.trace != nil && t.trace.messageID == t.storageID {
		t.trace.noteError()
		traced = t.trace.recordError(ctx, err, te)
	}
	req := nodebridge.TurnTraceRequest{TurnID: t.p.TurnID, MessageStorageID: t.storageID, Error: te, ErrorTraced: traced, State: t.stepState(nil, "")}
	o, isObj := err.(*jsjson.Object)
	if isObj && o != nil {
		if b, e := jsjson.Marshal(o); e == nil {
			req.RawError = b
		}
	}
	if TraceInGoEnabled() && t.trace != nil && te != nil {
		// G4a: recordStreamError in Go. Node read String(error): a provider's
		// plain error object is "[object Object]", never a context-window one.
		if !traced && t.trace.messageID != t.storageID {
			// A steered bubble has no op of its own: Node's recordError
			// updated a row by that id, which is what this does.
			traced = (&opTrace{db: t.trace.db, id: traceOpID(t.storageID)}).recordError(ctx, err, te)
		}
		if traced {
			if !isObj || o == nil {
				t.noteContextRejection(streamRejection(te.Message))
			}
			return
		}
		// Go could not write the op's error row the way Node does: the
		// whole of recordStreamError stays Node's.
	}
	req.Presend = t.takePresendState()
	if e := t.bridge().TurnTrace(ctx, req); e != nil {
		t.restorePresendState(req.Presend)
		log.Printf("[turns] turn %s: trace error: %v", t.p.TurnID, e)
	}
}

// thinkingSignatureOf is thinkingBinding.ts's: the Anthropic signature (or
// redacted payload) a reasoning part replays as.
func thinkingSignatureOf(c ai.StreamPart) string {
	if c.Type != "reasoning" {
		return ""
	}
	a := c.ProviderMetadata["anthropic"]
	if a == nil {
		return ""
	}
	if v, ok := a.Get("signature"); ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	if v, ok := a.Get("redactedData"); ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// ctFinishHold (contract tests only, B28): ALMA_CT_FINISH_HOLD_MS holds a turn
// whose model messages carry ctFinishMarker between its last steering check
// and its finish, so a test's steer lands in that window (settleTurnEnd's
// late follow-up).
func ctFinishHold(p *nodebridge.TurnPrepareResponse) {
	ms, err := strconv.Atoi(os.Getenv("ALMA_CT_FINISH_HOLD_MS"))
	if err != nil || ms <= 0 || !bytes.Contains(p.ModelMessages, []byte(ctFinishMarker)) {
		return
	}
	log.Printf("[turns] go turn %s: finish held %d ms (contract)", p.TurnID, ms)
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

const ctFinishMarker = "ct-hold-finish"

// ctFinalizeHold (contract tests only, lifecycle slice B): with
// ALMA_CT_FINISH_HOLD_MS set, a turn whose model messages carry
// ctFinalizeMarker is held inside its finalize window (after
// /turn/finalize, before /turn/finish), so a test's stop or supersede lands
// in the window.
func ctFinalizeHold(p *nodebridge.TurnPrepareResponse) {
	ms, err := strconv.Atoi(os.Getenv("ALMA_CT_FINISH_HOLD_MS"))
	if err != nil || ms <= 0 || !bytes.Contains(p.ModelMessages, []byte(ctFinalizeMarker)) {
		return
	}
	log.Printf("[turns] go turn %s: finalize window held %d ms (contract)", p.TurnID, ms)
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

const ctFinalizeMarker = "ct-hold-finalize"

// ctStaleSelections (contract only, ALMA_CT_FINISH_HOLD_MS set): a turn whose
// messages carry ctStaleMarker takes its finalize ingredients from Node, as
// one whose Recall changed the selections or that left a tool part
// unfinished does. Neither happens to a contract turn (Recall is not in any
// tool set; an unfinished part needs an ACP agent), so this is how the
// /turn/finalize route and its Go state are covered (G7 4.3).
func ctStaleSelections(p *nodebridge.TurnPrepareResponse) bool {
	ms, err := strconv.Atoi(os.Getenv("ALMA_CT_FINISH_HOLD_MS"))
	return err == nil && ms > 0 && bytes.Contains(p.ModelMessages, []byte(ctStaleMarker))
}

const ctStaleMarker = "ct-stale-selections"

// turnHeaders is the turn's streamText headers past the x-alma hints
// (those steer Node's fetch wrapper): 'x-session-id': threadId, which names
// the conversation for gateways that group calls by session (Magpie), then
// prepare's service-tier header.
func turnHeaders(p *nodebridge.TurnPrepareResponse) map[string]string {
	h := map[string]string{}
	if p.ThreadID != "" {
		h["x-session-id"] = p.ThreadID
	}
	for k, v := range p.RequestHeaders {
		h[k] = v
	}
	return h
}

// threadFastNow reads chat_threads.fast_mode (0/1/NULL) so a mid-turn Fast
// toggle takes effect on the very next step without aborting (Discord: tangcuyu).
func (t *turn) threadFastNow() (val bool, set bool) {
	if t.r == nil || t.r.DB == nil || t.p == nil || t.p.ThreadID == "" {
		return false, false
	}
	db := t.r.DB()
	if db == nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), stepsTimeout)
	defer cancel()
	var fm sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT fast_mode FROM chat_threads WHERE id = ?`, t.p.ThreadID).Scan(&fm); err != nil || !fm.Valid {
		return false, false
	}
	return fm.Int64 != 0, true
}

// stepFastHeaders returns updated step headers when the thread's fast_mode was
// toggled after the turn started, else nil (keep baseHeaders).
func (t *turn) stepFastHeaders(base map[string]string, supportsFast, initialVal, initialSet bool) map[string]string {
	if !supportsFast {
		return nil
	}
	curVal, curSet := t.threadFastNow()
	if !curSet || (initialSet && curVal == initialVal) {
		return nil
	}
	h := make(map[string]string, len(base)+1)
	for k, v := range base {
		h[k] = v
	}
	if curVal {
		h["x-alma-service-tier"] = "priority"
	} else {
		h["x-alma-service-tier"] = "default"
	}
	return h
}

// stampGenerationRequested (G7 part 6, nodebridge.TurnBeginInGo) is Go's
// own generationRequestedAt: the time-to-first-token base, stamped where
// the stream starts (Node stamps performance.now() right before its own
// stream). The finalize window gets it on Node's performance clock (the
// base finalizeWrite subtracts the window's perfOffsetMs from), and the
// finish state tells Node to adopt it (GoClock). Without the window's
// offset Go has no place to put it on Node's clock: Node's stays.
func stampGenerationRequested(p *nodebridge.TurnPrepareResponse, now time.Time) {
	fw := p.FinalizeWindow
	if fw == nil || fw.PerfOffsetMs == nil || fw.GenerationRequestedAt == nil {
		return
	}
	ms := float64(now.UnixMicro()) / 1000
	g := ms - *fw.PerfOffsetMs
	w := *fw
	w.GenerationRequestedAt = &g
	p.FinalizeWindow = &w
	p.GenerationRequestedAtMs = ms
	p.GoClock = true
}

// setBubbleID switches the turn to a fresh assistant bubble (steering fold,
// ACP denial continuation) under t.mu and resets firstRow for the new row.
func (t *turn) setBubbleID(storageID, uiID string) {
	t.mu.Lock()
	if t.storageID != "" && t.storageID != storageID {
		t.earlierBubbles = append(t.earlierBubbles, t.storageID)
	}
	t.storageID, t.uiMessageID = storageID, uiID
	if t.firstRow != nil {
		if !t.firstRowClosed {
			close(t.firstRow)
		}
		t.firstRow = make(chan struct{})
		t.firstRowClosed = false
	}
	t.mu.Unlock()
	t.rowHasTool.Store(false)
	t.resetRowState()
}

// firstRowDone opens the subagent events' and live delivery's wait (firstRow).
func (t *turn) firstRowDone() {
	t.mu.Lock()
	if t.firstRow != nil && !t.firstRowClosed {
		t.firstRowClosed = true
		close(t.firstRow)
	}
	t.mu.Unlock()
}

// firstRowWait bounds awaitFirstRow: the row comes from the loop's own
// snapshots, so this is only a guard against a stream that never yields
// one; past it the events go out unordered rather than the tool stalling.
const firstRowWait = 10 * time.Second

// awaitFirstRow waits until the assistant row is written, the turn's
// stream loop ended, ctx is done, or firstRowWait passed. Tools run in the stream's producer
// (ai.StreamText executes them at the model call's end) while the loop
// that writes the first row reads behind it, so without the wait a Task
// tool's first pushed event or an immediate `alma send voice/file` could
// land before the assistant row is committed to SQLite.
func (t *turn) awaitFirstRow(ctx context.Context) {
	t.mu.Lock()
	ch := t.firstRow
	t.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
		return
	default:
	}
	timer := time.NewTimer(firstRowWait)
	defer timer.Stop()
	select {
	case <-ch:
	case <-ctx.Done():
	case <-t.ctx.Done():
	case <-timer.C:
		log.Printf("[turns] turn %s: the assistant row was not written in %s; continuing without waiting", t.p.TurnID, firstRowWait)
	}
}

// awaitSnapshot holds a tool call until the workspace's pre-generation
// snapshot (started beside the stream, server/idledrive.go) is taken: the
// model changes files only through tools, so the snapshot is still the
// workspace before the reply. No snapshot in flight: no wait.
func (t *turn) awaitSnapshot(tool string) error {
	if t.p.WorkspacePath == nil || *t.p.WorkspacePath == "" {
		return nil
	}
	start := time.Now()
	if err := snapshots.Await(t.ctx, *t.p.WorkspacePath); err != nil {
		return err
	}
	if d := time.Since(start); d >= 100*time.Millisecond {
		log.Printf("[Snapshot] %s waited %dms for the pre-generation snapshot", tool, d.Milliseconds())
	}
	return nil
}

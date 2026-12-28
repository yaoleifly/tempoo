package nodebridge

// go-bridge(turns): stage B2 of moving generation to Go (PLAN.md "B2
// result"). The Go server drives a thread turn's stream while Node keeps
// prepare / tools / finalize, through four endpoints in
// electron/go-turn-bridge.ts:
//
//	POST /__alma_go/turn/prepare                 TurnPrepareRequest  -> TurnPrepareResponse
//	POST /__alma_go/turn/tool                    TurnToolRequest     -> TurnToolResponse
//	POST /__alma_go/turn/finish                  TurnFinishRequest   -> TurnFinishResponse
//	POST /__alma_go/turn/broadcast-side-effects  TurnSideEffectsRequest -> TurnSideEffectsResponse
//
// B10 adds POST /__alma_go/turn/resolve-proxy {url} -> {uri|null}
// (ResolveProxy) for network.proxy type "system".
//
// B3 adds /turn/row and /turn/steering, and routes real turns through Go
// when ALMA_GO_TURNS=1 (Node hands them over the /ws/threads bridge socket
// as turn_run; see internal/turns).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/yetone/alma/server-go/internal/turntools"
)

// TurnsEnabled reports whether Go may drive chat turns itself (B3). On by
// default; ALMA_GO_TURNS=0 hands every turn back to Node's
// generate_response. The server also needs the threads group on
// (server.turnsChildEnv), and tells its Node child with ALMA_GO_TURNS=1.
func TurnsEnabled() bool { return os.Getenv("ALMA_GO_TURNS") != "0" }

// Prepare kinds.
const (
	TurnKindGo   = "go"   // Go owns the stream; end it with exactly one Finish
	TurnKindNode = "node" // run the turn in Node (Adopted: Node already does)
	TurnKindDone = "done" // the image shortcut ran the turn
)

// TurnUserMessage is the user message a turn answers ({role, parts}, UI shape).
type TurnUserMessage struct {
	Role  string          `json:"role"`
	Parts json.RawMessage `json:"parts"`
}

// TurnPrepareRequest starts a turn: what generate_response carries.
type TurnPrepareRequest struct {
	ThreadID    string           `json:"threadId"`
	Model       string           `json:"model"`
	UserMessage *TurnUserMessage `json:"userMessage"`
	// Opts is GenerateChatResponseOptions (chat-turn-context.ts) as JSON.
	Opts json.RawMessage `json:"opts,omitempty"`
}

// TurnProvider is the provider config without credentials (Go reads the key
// from the DB itself).
type TurnProvider struct {
	ID                     string `json:"id"`
	Name                   string `json:"name,omitempty"`
	Type                   string `json:"type"`
	BaseURL                string `json:"baseURL,omitempty"`
	APIVersion             string `json:"apiVersion,omitempty"`
	IsResponseAPI          *bool  `json:"isResponseAPI,omitempty"`
	UseMaxCompletionTokens *bool  `json:"useMaxCompletionTokens,omitempty"`
	APIFormat              string `json:"apiFormat,omitempty"`
	Enabled                bool   `json:"enabled"`
	HasCustomHeaders       bool   `json:"hasCustomHeaders"`
}

// TurnTool is one tool as the model sees it; Go runs it through Tool.
type TurnTool struct {
	Name            string          `json:"name"`
	Type            string          `json:"type"` // function | provider | dynamic
	Description     string          `json:"description,omitempty"`
	InputSchema     json.RawMessage `json:"inputSchema"`
	ID              string          `json:"id,omitempty"`   // provider tools
	Args            json.RawMessage `json:"args,omitempty"` // provider tools
	Strict          *bool           `json:"strict,omitempty"`
	ProviderOptions json.RawMessage `json:"providerOptions,omitempty"`
	// MCP (B7) is set on an MCP tool when the turn has MCPDirect: Go calls
	// the server itself instead of going through /turn/tool.
	MCP *TurnMCPTool `json:"mcp,omitempty"`
	// Native is set on a built-in tool Go runs itself this turn (Read, Write,
	// Edit, Grep): the turn has NativeTools.
	Native *TurnNativeTool `json:"native,omitempty"`
	// Builtin (go-bridge(turntools)) is the catalog key of a built-in tool
	// Node sent without its definition; TurnPrepare and turns.Runner.Run
	// (turn_run) fill it in from turntools (FillBuiltinTools) and clear it.
	Builtin string `json:"builtin,omitempty"`
}

// FillBuiltinTools puts the turntools catalog's definition on each tool Node
// sent by catalog key.
func FillBuiltinTools(tools []TurnTool) error {
	for i := range tools {
		t := &tools[i]
		if t.Builtin == "" {
			continue
		}
		d, ok := turntools.Builtin(t.Builtin)
		if !ok {
			return fmt.Errorf("nodebridge: turn/prepare: tool %s: no built-in %q in the catalog", t.Name, t.Builtin)
		}
		t.Type = d.Type
		t.Description = ""
		if d.Description != nil {
			t.Description = *d.Description
		}
		t.InputSchema = d.InputSchema
		t.ID = d.ID
		t.Args = d.Args
		t.Strict = d.Strict
		t.ProviderOptions = d.ProviderOptions
		t.Builtin = ""
	}
	return nil
}

// TurnNativeTool: Kind is the tool Go implements; SafetyMode is
// getToolResultSafetyMode(name) at prepare.
type TurnNativeTool struct {
	Kind       string `json:"kind"`
	SafetyMode string `json:"safetyMode,omitempty"`
}

// TurnNativeTools is set when Go runs this turn's built-in file tools itself:
// a local workspace (Root, absolute), no plugin tool hooks, not the personal
// agent's main thread or a background turn. The limits are wrapToolExecute's,
// as for MCPDirect.
type TurnNativeTools struct {
	Root string `json:"root"`
	TurnMCPDirect
	// Bash is set when Go may run Bash, BashOutput and KillShell itself: a
	// local bash shell and no stored secrets (Node injects and redacts those).
	Bash *TurnNativeBash `json:"bash,omitempty"`
	// Remote is set in a remote (ssh) workspace, where Root is empty: Go
	// runs the listed kinds over its own remote daemon (native_remote.go).
	Remote *TurnNativeRemote `json:"remote,omitempty"`
	// Web is set where WebFetch and WebSearch fetch over HTTP (headless):
	// Go runs them with Node's user agent. They need no workspace root.
	Web *TurnNativeWeb `json:"web,omitempty"`
	// Skills is set when Go may run the Skill tool: the skills Node loaded
	// for this turn's (local, or absent) workspace, without their content,
	// which Go reads from each SKILL.md.
	Skills *TurnNativeSkills `json:"skills,omitempty"`
	// ToolSearch is set when Go may run ToolSearch: the Go server owns the
	// MCP connections, and Node lists what only it knows.
	ToolSearch *TurnNativeToolSearch `json:"toolSearch,omitempty"`
	// Slash is set when Go may run SlashCommand (a local workspace).
	Slash *TurnNativeSlash `json:"slashCommand,omitempty"`
	// AskUser is set when the Go server holds the AskUserQuestion
	// dispatcher (user-question.ts in Go mode).
	AskUser *TurnNativeAskUser `json:"askUserQuestion,omitempty"`
	// BashGate is set when Go may run native Bash's approval gate
	// (bashApprovalGate) itself: Go holds the tool approvals and
	// ALMA_NODE_BASH_GATE is not 1. Source is the tool context's source.
	BashGate *TurnNativeAskUser `json:"bashGate,omitempty"`
	// TaskOutput is set when the Go server holds a copy of taskManager's
	// records (go-tasks-mirror.ts).
	TaskOutput *struct{} `json:"taskOutput,omitempty"`
	// Task is set when Go may run the Task tool (native_task.go): the Go
	// server writes the task records (ALMA_GO_TASKS_STORE) and Node did not
	// set ALMA_NODE_TASK=1.
	Task *TurnNativeTask `json:"task,omitempty"`
	// Browser is set when Go may run the Browser* tools
	// (native_browser.go): the native app's server, whose Browser* tools go
	// to the in-app browser host Go holds, and ALMA_NODE_BROWSER_TOOLS is
	// not 1.
	Browser *struct{} `json:"browser,omitempty"`
	// ChromeRelay is set when Go may run the ChromeRelay* tools
	// (native_chromerelay.go): Go owns the Chrome extension's socket
	// (chromeRelayManager.goMode) and ALMA_NODE_CHROME_RELAY_TOOLS is not 1.
	ChromeRelay *struct{} `json:"chromeRelay,omitempty"`
	// Hashline is set while hashline edit mode is on (tools.hashlineEdit)
	// and ALMA_NODE_HASHLINE_TOOLS is not 1: Go's Read prefixes LINE#HASH
	// and Go runs the hashline Edit tool (native_hashline.go).
	Hashline *struct{} `json:"hashline,omitempty"`
	// Presentation is set unless ALMA_NODE_PRESENTATION_TOOLS is 1 (or Node's
	// locale orders the icon names unlike code units): Go answers
	// PresentationListDesigns/Layouts/Icons (native_presentation.go).
	Presentation *struct{} `json:"presentation,omitempty"`
	// PresentationValidate is set unless ALMA_NODE_GEN_NATIVE_TOOLS2 (or
	// ALMA_NODE_GEN_OWNER) is 1: Go runs PresentationValidate in a local
	// workspace (internal/presentations/validate.go).
	PresentationValidate *struct{} `json:"presentationValidate,omitempty"`
	// RunScript is set when Go may run run_script (native_runscript.go):
	// Go holds the tool approvals and ALMA_NODE_RUN_SCRIPT is not 1. Source
	// is the tool context's source.
	RunScript *TurnNativeRunScript `json:"runScript,omitempty"`
}

// TurnNativeRunScript is RunScript's config. PTC is set when Go holds the
// run's session itself (G3c step 4, internal/ptchost): the sandbox's setup
// that `open` answered (ptcPrepare, read in the turn's workspace). Unset
// (ALMA_NODE_GEN_TASK_RUNTIME / _OWNER / _REGISTRY, or a turn whose tool set
// has no run_script closure) the session stays Node's (TurnPTC).
type TurnNativeRunScript struct {
	Source *string        `json:"source,omitempty"`
	PTC    *TurnNativePTC `json:"ptc,omitempty"`
}

// TurnNativePTC is ptcPrepare's answer.
type TurnNativePTC struct {
	Preamble         string `json:"preamble"`
	APIBaseURL       string `json:"apiBaseUrl"`
	AlmaBin          string `json:"almaBin"`
	WorkingDirectory string `json:"workingDirectory,omitempty"`
}

// TurnNativeTask: Run is set when Go may run the subagent itself too
// (task_run.go; ALMA_NODE_TASK_RUN=1 leaves it to executeAgent).
type TurnNativeTask struct {
	Run bool `json:"run,omitempty"`
	// Begin (G3a, go-bridge(task-runtime)): Go answers go-task-bridge's
	// `begin` off the turn itself; nil when ALMA_NODE_GEN_TASK_RUNTIME=1
	// (or ALMA_NODE_GEN_OWNER / _REGISTRY) leaves it to Node.
	Begin *TurnNativeTaskBegin `json:"begin,omitempty"`
	// Setup (G3c step 3, go-bridge(task-setup)): run-setup's per-turn half
	// (go-task-run.ts goTaskSetupTemplate), from which Go builds an
	// inherited-model run's SubagentRequest itself (turns/task_setup.go);
	// absent when every run asks run-setup.
	Setup json.RawMessage `json:"setup,omitempty"`
}

// TurnNativeTaskBegin is what begin reads that Go's turn does not hold:
// getWorkspaceRoot() in the turn's context (turn.workspacePath, or
// DEFAULT_WORKSPACE_ROOT).
type TurnNativeTaskBegin struct {
	WorkspacePath string `json:"workspacePath"`
}

// TurnNativeAskUser is the turn's tool context for askUserQuestion.ts:
// its source (turn.opts.source), nil when undefined.
type TurnNativeAskUser struct {
	Source *string `json:"source,omitempty"`
}

// TurnNativeSlash is what /pwd needs: tools/utils.ts DEFAULT_WORKSPACE_ROOT.
type TurnNativeSlash struct {
	DefaultRoot string `json:"defaultRoot"`
}

// TurnNativeToolSearch is toolSearch.ts's catalog apart from MCP:
// Object.keys(builtInTools) without ToolSearch, and getPluginToolsInfo()
// with each tool's callable name (pluginToolIdToApiName).
type TurnNativeToolSearch struct {
	Builtin []string                   `json:"builtin"`
	Plugin  []TurnNativePluginToolInfo `json:"plugin"`
}

// TurnNativePluginToolInfo is one plugin tool.
type TurnNativePluginToolInfo struct {
	ID          string `json:"id"`
	APIName     string `json:"apiName"`
	Name        string `json:"name"`
	PluginID    string `json:"pluginId"`
	Description string `json:"description"`
}

// TurnNativeSkills is skillsManager's cache at prepare: every loaded skill,
// the names getEnabledSkills offers (the not-found message lists them), the
// project boundary's skill allow-list (checkSkillAgainstBoundary), and the
// turn's own skills when the chat chose them (turnSkillAllow).
type TurnNativeSkills struct {
	List      []TurnNativeSkill  `json:"list"`
	Available []string           `json:"available"`
	Boundary  *TurnSkillBoundary `json:"boundary,omitempty"`
	// Allow is turnSkillAllow: the ids of the skills Skill may load this
	// turn (a chat that chose its skills), or nil for any enabled one. An
	// empty list allows none.
	Allow *[]string `json:"allow,omitempty"`
}

// TurnNativeSkill is one loaded skill.
type TurnNativeSkill struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	// ManualOnly: a disable-model-invocation skill this turn's message does
	// not name; Skill answers as skill.ts's manualOnlyText.
	ManualOnly bool `json:"manualOnly,omitempty"`
}

// TurnSkillBoundary is a restricted project's skill allow-list.
type TurnSkillBoundary struct {
	WorkspaceName string   `json:"workspaceName"`
	Skills        []string `json:"skills"`
}

// TurnNativeWeb is what the web tools need from Node.
type TurnNativeWeb struct {
	UserAgent string `json:"userAgent"`
	// Engine is Settings → Web Search's engine (getSearchEngineFromSettings):
	// "google" has WebSearch read Google in the native app's web view.
	Engine string `json:"engine,omitempty"`
}

// TurnNativeBash is shellManager.ts buildShellSpawn's local branch as Node
// resolved it: the shell, its args, the running CLI's directory (bound onto
// PATH), the environment (getEnhancedEnv + CI + DEBIAN_FRONTEND), the scratch
// dir (the cwd fallback), RTK's prefix and database, and the thread's channel
// chat id (ALMA_CHAT_ID; a turn sent in the app gets none, turns.sentFromApp).
type TurnNativeBash struct {
	Shell      string            `json:"shell"`
	ShellArgs  []string          `json:"shellArgs"`
	CliDir     string            `json:"cliDir,omitempty"`
	Env        map[string]string `json:"env"`
	ScratchDir string            `json:"scratchDir"`
	Rtk        *TurnNativeRtk    `json:"rtk,omitempty"`
	ChatID     string            `json:"chatId,omitempty"`
	// ShellType is getShellInfo().type: "" or "bash", or "powershell" (G300,
	// set by the Go server on Windows only).
	ShellType string `json:"shellType,omitempty"`
	// Secrets (G332) are the stored secrets the Go server opened for the
	// turn: the env ones go into its shells under Env, and every one is
	// masked out of their output. Set by the Go server only, never sent.
	Secrets []TurnSecret `json:"-"`
}

// TurnSecret is one stored secret's value (secretsService's cache entry).
type TurnSecret struct {
	Name  string
	Value string
	Env   bool
}

// TurnNativeRtk is rtkBridge.ts rtkNativeConfig.
type TurnNativeRtk struct {
	Prefix string `json:"prefix"`
	DBPath string `json:"dbPath"`
	// PowerShell: the prefix is getRtkInvocationPrefix's `& '...' ` (G300):
	// no VAR=value prefix, no rewrite, isRtkPrefixed only at the start.
	PowerShell bool `json:"powershell,omitempty"`
	// Binary is the rtk executable, for `rtk rewrite` (empty: no rewrite).
	Binary string `json:"binary,omitempty"`
}

// TurnMCPTool (B7) names what an MCP tool calls: Server's Tool, or, for the
// resource tools, Resource 'list' | 'read'. SafetyMode is
// getToolResultSafetyMode(name) at prepare: exact | compact | passthrough.
type TurnMCPTool struct {
	Server     string `json:"server,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Resource   string `json:"resource,omitempty"`
	SafetyMode string `json:"safetyMode,omitempty"`
}

// TurnMCPDirect (B7) is what wrapToolExecute reads from the environment for a
// direct MCP call: resolveToolTimeoutMs' three limits and whether
// spillOverflow writes archives.
type TurnMCPDirect struct {
	TimeoutMs     float64 `json:"timeoutMs"`
	LongTimeoutMs float64 `json:"longTimeoutMs"`
	MaxTimeoutMs  float64 `json:"maxTimeoutMs"`
	Overflow      bool    `json:"overflow"`
}

// RearviewVisit (B7) is one rearview.visit of a direct MCP call; Mark is
// "\u2713" or "!".
type RearviewVisit struct {
	Tool string `json:"tool"`
	Mark string `json:"mark"`
}

// TurnPrepareResponse is prepare's answer. For Kind "go" every field is set;
// otherwise only Kind, Reason, Adopted (and for "done" ThreadID /
// SavedUserMessageID).
type TurnPrepareResponse struct {
	Kind    string `json:"kind"`
	Reason  string `json:"reason,omitempty"`
	Adopted bool   `json:"adopted,omitempty"`

	TurnID                    string  `json:"turnId,omitempty"`
	ThreadID                  string  `json:"threadId,omitempty"`
	SavedUserMessageID        *string `json:"savedUserMessageId,omitempty"`
	MessageStorageID          string  `json:"messageStorageId,omitempty"`
	UIMessageID               string  `json:"uiMessageId,omitempty"`
	RetryReplacementStorageID *string `json:"retryReplacementStorageId,omitempty"`
	// RetryOf (G26) is a Node-less turn's opts.retryOfMessageId, the row
	// its empty attempt's rollback restores.
	RetryOf string `json:"-"`
	// BgResume (G4b) is set on a background-resume turn (opts.source):
	// a plain generate_response does not fold into it.
	BgResume bool `json:"bgResume,omitempty"`
	// Retry (lifecycle slice D1) is set on a retry attempt Go runs: the
	// retry shell's counts it goes on from.
	Retry           *TurnRetryState `json:"retry,omitempty"`
	WorkspacePath   *string         `json:"workspacePath,omitempty"`
	WorkspaceHostID *string         `json:"workspaceHostId,omitempty"`

	// TraceByGo (turn-trace): Node did not start the trace op; the Go turn
	// starts, steps and finalizes it (ALMA_NODE_TURN_TRACE=1 keeps it in Node).
	TraceByGo bool `json:"traceByGo,omitempty"`
	// TouchPush (go-bridge(turn-touch)): Node pushes turn_aborted and
	// turn_injected for this turn, so a streaming row Go writes needs no
	// /turn/row touch while neither came (internal/turns/touch.go).
	TouchPush bool `json:"touchPush,omitempty"`
	// LazyContexts (go-bridge(tool-context-lazy)): Node opens the turn's
	// tool contexts at the first tool that reaches it, so the runner skips
	// /turn/tool-context/open (internal/turns/runner.go openToolContext).
	LazyContexts bool `json:"lazyContexts,omitempty"`
	// GenFrames (lifecycle endgame F2): Node takes this turn's stop or
	// supersede as Go's gen abort frame on the bridge socket instead of
	// /turn/tool-context/close (internal/threads/genabort.go).
	GenFrames bool `json:"genFrames,omitempty"`
	// GenDelete (lifecycle endgame F3): Node deletes this turn's controller
	// on Go's gen delete frame (internal/threads/genend.go).
	GenDelete bool `json:"genDelete,omitempty"`
	// FinishPush (lifecycle endgame F4): Node takes this turn's finish and
	// end state as pushes on the bridge socket (internal/threads/turncall.go).
	FinishPush bool `json:"finishPush,omitempty"`
	// RowPush (lifecycle endgame F5): Node takes this turn's row ops as
	// pushes on the bridge socket (call "row") instead of /turn/row.
	RowPush bool `json:"rowPush,omitempty"`
	// RetryPush (lifecycle endgame F8): Node takes the steps of this turn's
	// retry as pushes on the bridge socket (call "retry") instead of
	// /turn/retry.
	RetryPush bool `json:"retryPush,omitempty"`
	// FinalizeWindow (lifecycle slice C): Node asks Go before every stop of
	// this turn (/__alma_go/turn/stop-gate), so the finalize window is Go's;
	// these are finalizeTurn's ingredients as of the begin (perfOffsetMs,
	// generationRequestedAt, selections). nil: Node keeps the window
	// (ALMA_NODE_TURN_FINALIZE_WINDOW=1, or an older Node).
	FinalizeWindow *TurnFinalizeResponse `json:"finalizeWindow,omitempty"`

	ProviderID            string        `json:"providerId,omitempty"`
	ModelID               string        `json:"modelId,omitempty"`
	Provider              *TurnProvider `json:"provider,omitempty"`
	EffectiveProviderType string        `json:"effectiveProviderType,omitempty"`
	EffectiveToolKeys     []string      `json:"effectiveToolKeys,omitempty"`
	// InitialActiveTools nil = every tool is active.
	InitialActiveTools *[]string `json:"initialActiveTools,omitempty"`
	// StickyTools (auto tool selection): the runner reports the tools the
	// turn ended with active (TurnOutcome.LoadedTools), which later turns
	// keep active (activeToolSet.ts turnLoadedTools).
	StickyTools  bool   `json:"stickyTools,omitempty"`
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// SystemWithCache is []SystemModelMessage (AI SDK shape).
	SystemWithCache   json.RawMessage `json:"systemWithCache,omitempty"`
	UsedMemories      json.RawMessage `json:"usedMemories,omitempty"`
	EffectiveSkillIDs []string        `json:"effectiveSkillIds,omitempty"`
	TurnStartedAtMs   float64         `json:"turnStartedAtMs,omitempty"`
	// AutoCompactSettings, UIMessagesForCompaction, ModelMessages (AI SDK
	// ModelMessage[], binary as base64), InsertOptions and ProviderOptions
	// are passed through as JSON.
	AutoCompactSettings                 json.RawMessage `json:"autoCompactSettings,omitempty"`
	ContextWindow                       *float64        `json:"contextWindow,omitempty"`
	UIMessagesForCompaction             json.RawMessage `json:"uiMessagesForCompaction,omitempty"`
	TurnVisionInput                     *bool           `json:"turnVisionInput,omitempty"`
	ModelMessages                       json.RawMessage `json:"modelMessages,omitempty"`
	InsertOptions                       json.RawMessage `json:"insertOptions,omitempty"`
	ModelSupportsReasoning              bool            `json:"modelSupportsReasoning,omitempty"`
	ModelServiceTiers                   []string        `json:"modelServiceTiers,omitempty"`
	ProviderOptions                     json.RawMessage `json:"providerOptions,omitempty"`
	UsesNativeContextManagement         bool            `json:"usesNativeContextManagement,omitempty"`
	UseWireSafeBinaryCompactionEstimate bool            `json:"useWireSafeBinaryCompactionEstimate,omitempty"`
	// CompactOutputLimit is the output limit prepare resolved for
	// auto-compaction (null: none), read by the local step gate.
	CompactOutputLimit *float64 `json:"compactOutputLimit,omitempty"`
	// CompactOverhead is what the step decision needs to price the fixed
	// overhead (system prompt + active tools) itself; nil: Node decides.
	CompactOverhead       *CompactOverhead `json:"compactOverhead,omitempty"`
	IsGeminiTextModel     bool             `json:"isGeminiTextModel,omitempty"`
	PromptCacheInGo       bool             `json:"promptCacheInGo,omitempty"`
	ThoughtSignaturesInGo bool             `json:"thoughtSignaturesInGo,omitempty"`
	// TurnContexts (go-bridge(turncontexts), request build R1): prepare left
	// the turn contexts to Go; nil: they are in ModelMessages already.
	TurnContexts *TurnContextsWire `json:"turnContexts,omitempty"`
	// AIModelInGo (go-bridge(turnaimodel)): prepare left getAIModel to Go,
	// so UseWireSafeBinaryCompactionEstimate is the runner's to work out.
	AIModelInGo                  bool     `json:"aiModelInGo,omitempty"`
	HasCalledOtherToolsInSession bool     `json:"hasCalledOtherToolsInSession,omitempty"`
	IsAcpProvider                bool     `json:"isAcpProvider,omitempty"`
	MaxOutputTokens              *float64 `json:"maxOutputTokens,omitempty"`
	// MaxOutputTokensInGo (go-bridge(turnmaxout), request build R2): prepare
	// left maxOutputTokens to Go; these are turn-max-output-tokens.ts's
	// inputs (turns.TurnMaxOutputTokensRequest), MaxOutputTokens is unset.
	MaxOutputTokensInGo json.RawMessage `json:"maxOutputTokensInGo,omitempty"`
	// ProviderOptionsInGo (go-bridge(turnprovideropts), request build R3):
	// prepare left the provider options, the effort and the stateless strip
	// of ModelMessages to Go; these are turn-provider-options.ts's inputs
	// (turns.TurnProviderOptionsRequest), ProviderOptions is {}.
	ProviderOptionsInGo json.RawMessage `json:"providerOptionsInGo,omitempty"`
	// StripStatelessInGo: the runner strips ModelMessages' unpersisted
	// Responses item ids as prepare does after the provider options (set by
	// the runner when it worked them out, never on the wire).
	StripStatelessInGo bool `json:"-"`
	// HistoryInGo (go-bridge(turnhistory), request build R4): prepare left
	// the history conversion to Go; this is turn-history.ts's bridge body
	// (turns.TurnHistoryRequest), ModelMessages is [].
	HistoryInGo json.RawMessage `json:"historyInGo,omitempty"`
	// GoPrepare (G7c, turnprep/request.go): the prepareId of the
	// turn_prompt / turn_tools frames this prepare sent, and what Node
	// changed in the messages after them ("" for nothing).
	GoPrepare *TurnGoPrepare `json:"goPrepare,omitempty"`
	// GoEntered (G7 (c), turns/finishanswer.go): the generate_response
	// frame Go entered for this turn, as its finish answer reads it (nil:
	// not a send Go entered). Never on the wire.
	GoEntered *TurnEnteredFacts `json:"-"`
	// HistoryModelCount: the runner converted the history (or had Node
	// convert it); mid-turn compaction counts the turn's history with it.
	HistoryModelCount *int `json:"-"`
	// SystemTailInGo (go-bridge(turnsystemtail), request build R5): prepare
	// left the end of the system prompt (the activity capability hint, the
	// QuickChat Hummingbird guidance) to Go; SystemPrompt stops before it.
	SystemTailInGo *TurnSystemTail `json:"systemTailInGo,omitempty"`
	// PresendInGo (go-bridge(turnpresend), request build R7a): prepare left
	// its pre-send compaction (decideTurnStartCompaction, the compaction,
	// its persist and broadcasts, and the thread_generating that follows)
	// to Go; the messages are HistoryInGo's. turns.presendWire.
	PresendInGo json.RawMessage `json:"presendInGo,omitempty"`
	// AttemptCompletionInGo (go-bridge(turntoolcatalog), request build R6):
	// prepare left Gemini's AttemptCompletion decision to Go (the tool is
	// already in the catalog); this is turn-attempt-completion.ts's bridge
	// body (turns.TurnAttemptCompletionRequest), IsGeminiTextModel is false
	// and InitialActiveTools lacks the tool's push until the runner decides.
	AttemptCompletionInGo json.RawMessage `json:"attemptCompletionInGo,omitempty"`
	// ThinkingLedger (R5): with the tail Go's, Node's thinkingBindingLedger
	// entries for the history's signatures; the runner hashes the final
	// prompt and works StaleThinkingSignatures out from them.
	ThinkingLedger *ThinkingLedgerEntries `json:"thinkingLedger,omitempty"`
	// SystemHashInGo: hashSystemPrompt of the prompt the runner completed
	// (set by the runner, never on the wire); Node binds this turn's
	// thinking signatures to it.
	SystemHashInGo string `json:"-"`
	// DisableParallelToolCalls is prepare's openrouter rule (B6): getAIModel
	// passes parallelToolCalls:false to the openrouter model when set.
	DisableParallelToolCalls bool `json:"disableParallelToolCalls,omitempty"`
	// HasSummaryModel: prepare resolved a summaryAiModel, so mid-turn
	// compaction can run (B6).
	HasSummaryModel bool `json:"hasSummaryModel,omitempty"`
	// CompactSummaryInGo (go-bridge(compaction) C3): the summary model is
	// the turn's own DB-provider model, built as getAIModel builds it, so a
	// Go turn may make the mid-turn compaction's summary call itself.
	CompactSummaryInGo bool `json:"compactSummaryInGo,omitempty"`
	// CompactionArchive (go-bridge(compaction) C4): where compactModelMessages
	// archives what it compacts; set by a Node that takes /turn/compact's
	// "apply", so a Go turn may apply its mid-turn compaction itself.
	CompactionArchive *CompactionArchive `json:"compactionArchive,omitempty"`
	// AihubmixResponses (B101): an aihubmix model AIHubMix's catalog lists
	// with a responses endpoint (getAIModel's useResponsesApi).
	AihubmixResponses bool `json:"aihubmixResponses,omitempty"`
	// HermesToolMiddleware (b3:no-function-calling): getAIModel wraps the
	// model in hermesToolMiddleware (tools in the system prompt, <tool_call>
	// text parsed back into calls) because it has tools and no native
	// function calling; Go wraps it the same way (internal/hermes).
	HermesToolMiddleware bool `json:"hermesToolMiddleware,omitempty"`
	// GoogleThinkingLevelFallback (go-bridge(google admission)): a google
	// model built as ai-model.ts's getRawAIModel builds it (a subagent's
	// preferred model); getAIModel's has no fallback.
	GoogleThinkingLevelFallback bool `json:"googleThinkingLevelFallback,omitempty"`
	// AihubmixNoOutput128K (go-bridge(aihubmix admission)): an aihubmix
	// model built as getRawAIModel builds it (a subagent's preferred model):
	// no Claude 3.7 128K-output beta header, which only getAIModel adds.
	AihubmixNoOutput128K bool `json:"aihubmixNoOutput128k,omitempty"`
	// CustomRaw (go-bridge(task setup)): a custom provider's model built as
	// getRawAIModel builds it (a subagent's preferred model): always
	// OpenAI-compatible chat, includeUsage, the model's headers and extraBody.
	CustomRaw bool `json:"customRaw,omitempty"`
	// ACP (B102) is set for an ACP provider's turn: Go runs the agent.
	ACP *TurnACP `json:"acp,omitempty"`
	// Plugin (B103) is set for a plugin provider's turn: Go builds the
	// model from the plugin's SDK config.
	Plugin *TurnPlugin `json:"plugin,omitempty"`
	// PersonalGate (G178) is set when the personal agent is Go's: Go runs
	// toolHooks' noteToolCall and personal gate before each tool call
	// itself (Runner.PersonalGate) and tells /turn/tool it did (Gated).
	PersonalGate *TurnPersonalGate `json:"personalGate,omitempty"`
	// GenerationRequestedAtMs is epoch ms (time-to-first-token base).
	GenerationRequestedAtMs float64 `json:"generationRequestedAtMs,omitempty"`
	// GoClock (G7 part 6, TurnBeginInGo): Go stamped GenerationRequestedAtMs
	// at its own stream start (the runner's turn_run), not Node's wire value.
	GoClock bool `json:"-"`
	// NodeLess (G7 (d) step 2 part 3, turns/localbridge.go): Node holds no
	// side of this turn (the idle entry composed it in Go), so the runner's
	// Bridge calls are answered in Go and a call only Node can answer
	// fails with turns.ErrNodeLess. Never on the wire.
	NodeLess bool `json:"-"`
	// ToolShell (G7 (d) step 5, turnprep/toolshell.go): a Node-less turn's
	// keys for Node's tool shell, which its tool calls wake Node onto. nil:
	// Go could not compose them (the turn's calls fail with ErrNodeLess).
	ToolShell *TurnToolShell `json:"-"`
	Tools     []TurnTool     `json:"tools,omitempty"`

	// B3 stream settings (GoStreamSettings): the inactivity tiers and the
	// request headers Node's streamTurn would send.
	StreamTimeoutMs float64           `json:"streamTimeoutMs,omitempty"`
	ToolTimeoutMs   float64           `json:"toolTimeoutMs,omitempty"`
	ChattyTimeoutMs *float64          `json:"chattyTimeoutMs,omitempty"`
	RequestHeaders  map[string]string `json:"requestHeaders,omitempty"`
	// OverflowDir is Node's OVERFLOW_DIR: a pointer to it in the context
	// activates Read.
	OverflowDir string `json:"overflowDir,omitempty"`
	// StaleThinkingSignatures (B4) are the signatures in ModelMessages that
	// Node's thinkingBindingLedger calls stale for this turn's system prompt
	// (prepareStep's dropUnboundThinking); ThinkingDisabled is
	// turn.thinkingDisabledForGeneration at handoff.
	StaleThinkingSignatures []string `json:"staleThinkingSignatures,omitempty"`
	ThinkingDisabled        bool     `json:"thinkingDisabled,omitempty"`
	// MCPDirect (B7) is set when Go runs this turn's MCP calls itself.
	MCPDirect *TurnMCPDirect `json:"mcpDirect,omitempty"`
	// NativeTools is set when Go runs the tools marked Native itself.
	NativeTools *TurnNativeTools `json:"nativeTools,omitempty"`
}

// TurnToolRequest runs one tool call of a Go-owned turn in Node.
type TurnToolRequest struct {
	TurnID     string          `json:"turnId"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	// Messages is the step's ModelMessage[] (ToolExecutionOptions.messages).
	Messages json.RawMessage `json:"messages,omitempty"`
	// Validated (B4): Input already went through /turn/validate (the SDK's
	// parse position), so Node runs the tool on it as is.
	Validated bool `json:"validated,omitempty"`
	// Rearview (B7): the direct MCP calls' visits since the last Node call.
	Rearview []RearviewVisit `json:"rearview,omitempty"`
	// Shell (G7 step 4): for a turn Go entered (no bridged turn in Node), the
	// turn's keys; Node builds the tool set and turn context from them on the
	// first call (prepareTurnRequest's tool half alone) and reuses it after.
	Shell *TurnToolShell `json:"shell,omitempty"`
	// Gated (G178): Go already ran the personal agent's ack and gate for
	// this call, so Node's wrapToolExecute skips them.
	Gated bool `json:"gated,omitempty"`
	// BashEnv, for a Bash call, is what the command carries besides Node's
	// own environment: which bot runs it, and its turn token.
	BashEnv map[string]string `json:"bashEnv,omitempty"`
}

// TurnPersonalGate is the tool context the personal gate reads besides
// the turn's thread and saved user message: turn.opts.source (nil when
// not a string).
type TurnPersonalGate struct {
	Source *string `json:"source,omitempty"`
}

// TurnToolShell is go-turn-bridge.ts's GoToolShellRequest.
type TurnToolShell struct {
	ThreadID string `json:"threadId"`
	Model    string `json:"model"`
	// ToolKeys is the request's tool keys as sent (nil: absent).
	ToolKeys           []string `json:"toolKeys,omitempty"`
	EffectiveSkillIDs  []string `json:"effectiveSkillIds"`
	SkillRequiredTools []string `json:"skillRequiredTools"`
	EffectiveToolKeys  []string `json:"effectiveToolKeys"`
	// ActiveTools is the turn's initial active list (nil, sent as null: unset).
	ActiveTools      []string `json:"activeTools"`
	WorkspacePath    *string  `json:"workspacePath"`
	WorkspaceHostID  *string  `json:"workspaceHostId"`
	Source           string   `json:"source,omitempty"`
	MessageStorageID string   `json:"messageStorageId"`
	UserMessageID    string   `json:"userMessageId,omitempty"`
	VisionInput      *bool    `json:"visionInput,omitempty"`
	// Tools is Go's tool names for the turn; Node logs when its catalog differs.
	Tools []string `json:"tools,omitempty"`
}

// TurnToolResultRequest (B7) hands Node a direct MCP call's raw result to
// clean (cleanToolResult) and convert (toModelOutput) in the turn's context.
// The answer is a TurnToolResponse.
type TurnToolResultRequest struct {
	TurnID     string          `json:"turnId"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	Result     json.RawMessage `json:"result"`
	Rearview   []RearviewVisit `json:"rearview,omitempty"`
	// Shell (G7 (d) step 5): a turn Go entered, as on TurnToolRequest.
	Shell *TurnToolShell `json:"shell,omitempty"`
}

// TurnValidateRequest (B4) checks a tool call's input against the tool's
// real input schema in Node (safeValidateTypes), as the AI SDK does when it
// parses the call.
type TurnValidateRequest struct {
	TurnID   string          `json:"turnId"`
	ToolName string          `json:"toolName"`
	Input    json.RawMessage `json:"input"`
	// Shell (G7 (d) step 5): a turn Go entered, as on TurnToolRequest.
	Shell *TurnToolShell `json:"shell,omitempty"`
}

// TurnValidateResponse: Success with the (transformed) Value, or Cause, the
// message of the validator's error (TypeValidationError.cause).
type TurnValidateResponse struct {
	Success bool            `json:"success"`
	Value   json.RawMessage `json:"value,omitempty"`
	Cause   string          `json:"cause,omitempty"`
}

// TurnTraceRequest (B4) records one finished step of a Go-owned turn
// (streamTurn's onStepEnd), as it finishes.
type TurnTraceRequest struct {
	TurnID string          `json:"turnId"`
	Step   json.RawMessage `json:"step,omitempty"`
	// MessageStorageID is the row the step belongs to (it moves on a
	// steering fold).
	MessageStorageID string `json:"messageStorageId,omitempty"`
	// Signatures: the step's thinking signatures, for thinkingBindingLedger.
	Signatures []string `json:"signatures,omitempty"`
	// SystemHash (request build R5): the hash they are bound to, when the
	// runner completed the system prompt.
	SystemHash string `json:"systemHash,omitempty"`
	// Error: streamTurn's onError (recordRejection + recordError).
	Error *TurnError `json:"error,omitempty"`
	// ErrorTraced: Go wrote recordError's row half (the op's error name and
	// message) itself; Node keeps the rejection ledger only.
	ErrorTraced bool `json:"errorTraced,omitempty"`
	// State (G7 step 5, group 3): the prepared request's fields this
	// step's bookkeeping reads, from Go's turn state (Node compares).
	State *TurnStepState `json:"state,omitempty"`
	// RawError: the stream error itself when it is a provider's error
	// object, which streamTurn's onError saw as a plain object (Error
	// carries it as an Error for the classification).
	RawError json.RawMessage `json:"rawError,omitempty"`
	// Presend (request build R7a): the runner's pre-send compaction state
	// for Node's tables (the wire ratio, the thrash phase, the signatures it
	// invalidated) and the compacted messages. It rides on the turn's first
	// frame to Node after the compaction — a row op, a trace, the history
	// conversion or the finish — never a call of its own.
	Presend json.RawMessage `json:"presend,omitempty"`
	// Step is omitted for an error-only post.
}

// TurnAbortRequest (B4) stops a Go-owned turn's Node side (running tools,
// bash, subagents) with Node's watchdog reason.
type TurnAbortRequest struct {
	TurnID string `json:"turnId"`
	Reason string `json:"reason"`
}

// Tool error kinds.
const (
	ToolErrNoSuchTool   = "no-such-tool"
	ToolErrInvalidInput = "invalid-input"
	ToolErrExecution    = "execution"
)

// TurnToolResponse is the tool's result. Error set = the tool failed (feed
// it to the model as a tool error); Aborted = the turn was stopped, end the
// stream without Finish.
type TurnToolResponse struct {
	Output           json.RawMessage `json:"output,omitempty"`
	ModelOutput      json.RawMessage `json:"modelOutput,omitempty"`
	ApprovalDecision json.RawMessage `json:"approvalDecision,omitempty"`
	Error            string          `json:"error,omitempty"`
	// ErrorString is getErrorMessage(error), the tool error's model text in
	// node mode (an execution error).
	ErrorString string `json:"errorString,omitempty"`
	ErrorKind   string `json:"errorKind,omitempty"`
	Aborted     bool   `json:"aborted,omitempty"`
	// InjectedParts (B3) is the out-of-band parts queued for the assistant
	// row ([{afterToolCallId?, part}]).
	InjectedParts json.RawMessage `json:"injectedParts,omitempty"`
	// SelectionsChanged (lifecycle slice C): the call changed finalizeTurn's
	// selections (a Recall added used memories), so the begin's are stale.
	SelectionsChanged bool `json:"selectionsChanged,omitempty"`
}

// TurnToolTiming is ToolCallTimingTracker as Go reports it (epoch ms).
type TurnToolTiming struct {
	StartTimestamps map[string]float64 `json:"startTimestamps"`
	Durations       map[string]float64 `json:"durations"`
}

// TurnOutcome is StreamTurnOutcome (chat-turn-context.ts) with timestamps in
// epoch ms.
type TurnOutcome struct {
	MessageStorageID         string          `json:"messageStorageId"`
	UIMessageID              string          `json:"uiMessageId"`
	LiveCompaction           json.RawMessage `json:"liveCompaction,omitempty"`
	ToolTimingTracker        TurnToolTiming  `json:"toolTimingTracker"`
	FirstTokenAtMs           *float64        `json:"firstTokenAtMs,omitempty"`
	LastStreamAtMs           *float64        `json:"lastStreamAtMs,omitempty"`
	AlmaNotificationOverview *string         `json:"almaNotificationOverview,omitempty"`
	TotalUsage               json.RawMessage `json:"totalUsage,omitempty"`
	// ACPContextTokens is the agent's latest usage_update.used for this turn
	// (avoids double-counting cumulative outputTokens in context size checks).
	ACPContextTokens         int             `json:"acpContextTokens,omitempty"`
	AllSteps                 json.RawMessage `json:"allSteps,omitempty"`
	CacheWriteInputTokens    *float64        `json:"cacheWriteInputTokens,omitempty"`
	// LoadedTools (StickyTools): the tools the turn ended with active, its
	// row's metadata.loadedTools.
	LoadedTools []string `json:"loadedTools,omitempty"`
	// UsageRecordByGo: Go writes the turn's usage_records row once
	// /turn/finish answers, so finalizeTurn skips its deferred save.
	UsageRecordByGo bool `json:"usageRecordByGo,omitempty"`
	// ArchiveByGo: the Go turn reports its end to the Go thread archiver
	// itself; finalizeTurn skips its POST to /__alma_go/archive-node.
	ArchiveByGo bool `json:"archiveByGo,omitempty"`
	// TraceByGo (turn-trace): the Go turn finalized its own trace op and
	// read TurnEndReason (the last step's rawFinishReason, else the trace's
	// live reason: TurnEndReasonTraced); finalizeTurn uses them.
	TraceByGo           bool    `json:"traceByGo,omitempty"`
	TurnEndReason       *string `json:"turnEndReason,omitempty"`
	TurnEndReasonTraced bool    `json:"turnEndReasonTraced,omitempty"`
	// FinalizeByGo (turn-finalize): Go wrote finalizeTurn's row update.
	FinalizeByGo *TurnFinalizeByGo `json:"finalizeByGo,omitempty"`
	// EndStateByGo (lifecycle slice D2): Go writes the end state
	// (isGenerating false, the bare thread_generating false) when the finish
	// answers EndState; finalizeTurn leaves it to Go.
	EndStateByGo bool `json:"endStateByGo,omitempty"`
	// CompletedByGo (lifecycle slice D3, with EndStateByGo): Go broadcasts
	// generation_completed before the end state and the turn-end context
	// usage after it; the finish answers them (TurnFinishResponse.Completed,
	// ContextUsage).
	CompletedByGo bool `json:"completedByGo,omitempty"`
	// TitleByGo (G5a): the Go turn runs finalizeTurn's completion-pass title
	// schedule itself when the finish answers TitleDue.
	TitleByGo bool `json:"titleByGo,omitempty"`
	// AfterTurnByGo (G5c): finalizeTurn's after-turn pipelines the Go turn
	// runs itself (internal/afterturn): the ones finalizeTurn reaches come
	// back in TurnFinishResponse.AfterTurn.
	AfterTurnByGo []string `json:"afterTurnByGo,omitempty"`
}

// TurnError is a failed attempt as Node's error path classifies it.
type TurnError struct {
	Message      string `json:"message"`
	Name         string `json:"name,omitempty"`
	Code         string `json:"code,omitempty"`
	StatusCode   int    `json:"statusCode,omitempty"`
	ResponseBody string `json:"responseBody,omitempty"`
	// ResponseHeaders feed generation-error.ts limitResetAt (retry-after,
	// *-ratelimit-reset): when a rate limit lifts.
	ResponseHeaders map[string]string `json:"responseHeaders,omitempty"`
	OriginalError   *TurnError        `json:"originalError,omitempty"`
	// B3: what Node's error classification reads off an AI SDK error.
	IsRetryable *bool      `json:"isRetryable,omitempty"`
	URL         string     `json:"url,omitempty"`
	LastError   *TurnError `json:"lastError,omitempty"`
	Cause       *TurnError `json:"cause,omitempty"`
	// RequestBodyValues is an API call error's request body, as the AI SDK's
	// APICallError carries it: formatGenerationError's `requestBody:` line.
	RequestBodyValues json.RawMessage `json:"requestBodyValues,omitempty"`
	// StreamInactivityTimeoutError's fields.
	ThresholdMs *float64 `json:"thresholdMs,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	DuringTool  *bool    `json:"duringTool,omitempty"`
	// Value is a captured stream error that was not an Error (an
	// openai-compatible stream's `{"error":{...}}` chunk): Node keeps the
	// plain value, which formatGenerationError reports as
	// JSON.stringify(value, null, 2).
	Value json.RawMessage `json:"value,omitempty"`
}

// TurnThrashUpdate carries a mid-turn auto-compaction thrash transition
// ("suspended" with optional baseline, or "delete" when re-armed) back to Node.
type TurnThrashUpdate struct {
	Phase             string  `json:"phase"`
	SuspendedAtTokens float64 `json:"suspendedAtTokens,omitempty"`
}

// TurnFinishRequest ends a Go-owned turn: exactly one of Outcome or Error.
type TurnFinishRequest struct {
	TurnID string `json:"turnId"`
	// Presend (request build R7a): the pre-send compaction's state, when no
	// earlier frame of the turn carried it (TurnTraceRequest.Presend).
	Presend json.RawMessage `json:"presend,omitempty"`
	// ContextRejection (G4a): the smallest context-window size a stream
	// error of the turn named; Node records it (recordRejection under the
	// prepared modelId) before it handles the finish.
	ContextRejection float64 `json:"contextRejection,omitempty"`
	// CompactionThrash carries a mid-turn thrash state change (suspend or
	// re-arm delete) decided in Go so Node's thread map stays in sync.
	CompactionThrash *TurnThrashUpdate `json:"compactionThrash,omitempty"`
	Outcome          *TurnOutcome      `json:"outcome,omitempty"`
	Error            *TurnError        `json:"error,omitempty"`
	// CapturedError (B3) is the turn's last stream error even when the turn
	// produced output (finalize ends such a turn as generation_error).
	CapturedError *TurnError `json:"capturedError,omitempty"`
	// TraceSteps (B3) is every finished step of the turn, in the shape
	// agentTracingService.recordStep reads (streamTurn's onStepEnd).
	TraceSteps json.RawMessage `json:"traceSteps,omitempty"`
	// AbortReason (B4) is set when Go's inactivity watchdog or the 4 h cap
	// ended the turn: 'inactivity_timeout' | 'tool_execution_timeout' |
	// 'max_generation_time'. Node finalizes the trace as aborted with it and
	// aborts the turn's tools.
	AbortReason string `json:"abortReason,omitempty"`
	// SteerQueue (B28) is the registry's steering queue at the finish
	// (after a fence); settleTurnEnd compares it with Node's late steers.
	SteerQueue *[]string `json:"steerQueue,omitempty"`
	// SentImages (B4): a step sent an image (prepareStep's
	// attempt.sentImages update); the retry shell's image-rejection retry
	// reads it.
	SentImages bool `json:"sentImages,omitempty"`
	// ThinkingDisabled (B4) is turn.thinkingDisabledForGeneration after this
	// attempt: a step dropped the open tool loop's thinking.
	ThinkingDisabled bool `json:"thinkingDisabled,omitempty"`
	// LastSentModelMessages (B4) is turn.lastSentModelMessages, sent when
	// the attempt failed: the thinking-binding rejection retry reads it.
	LastSentModelMessages json.RawMessage `json:"lastSentModelMessages,omitempty"`
	// Rearview (B7): the direct MCP calls' visits not yet sent.
	Rearview []RearviewVisit `json:"rearview,omitempty"`
	// RetryByGo (lifecycle slice D1): Go runs the retry shell's empty-stream
	// and retryable retries; Node answers Retry for them instead of adopting.
	RetryByGo bool `json:"retryByGo,omitempty"`
	// ErrorEndByGo (lifecycle slice D4): a turn that ended with an error
	// whose terminal end (not retried) Go writes: the end state, then the
	// generation_error the finish answers (TurnFinishResponse.EndState,
	// GenerationError).
	ErrorEndByGo bool `json:"errorEndByGo,omitempty"`
	// GenDeleteByGo (lifecycle endgame F3, with an end state Go writes):
	// Go deletes the turn's generation (threads/genend.go); finalizeTurn
	// leaves a Go-minted controller in activeGenerations for Go's frame.
	GenDeleteByGo bool `json:"genDeleteByGo,omitempty"`
	// RetryState is the turn's retry counts so far (an adopted turn's shell
	// goes on from them).
	RetryState *TurnRetryState `json:"retryState,omitempty"`
	// State (G7 step 5): what finish and finalize read of the prepared
	// request, from Go's turn state; Node compares it with its own and
	// adopts the fields that agree.
	State *TurnFinishState `json:"state,omitempty"`
}

// TurnFinishState (G7 step 5) is the prepared request's fields finalizeTurn,
// postGenSelections and recordContextRejection read, as Go's turn holds them
// (turn_run, after Go's system tail). GenerationRequestedAt is epoch ms.
// Empty lists go as [] and an absent autoCompactSettings as null;
// UIMessageIDs nil (null) is not known (Node keeps its own).
type TurnFinishState struct {
	ProviderID            string          `json:"providerId"`
	ModelID               string          `json:"modelId"`
	SystemPrompt          string          `json:"systemPrompt"`
	TurnStartedAtMs       float64         `json:"turnStartedAtMs"`
	GenerationRequestedAt float64         `json:"generationRequestedAt"`
	AutoCompactSettings   json.RawMessage `json:"autoCompactSettings"`
	UIMessageIDs          []string        `json:"uiMessageIds"`
	EffectiveToolKeys     []string        `json:"effectiveToolKeys"`
	EffectiveSkillIDs     []string        `json:"effectiveSkillIds"`
	UsedMemories          json.RawMessage `json:"usedMemories"`
	// Group 2 (the context finish and finalize run in, and finalizeTurn's
	// memory pass): Provider without credentials (null: none; Node keeps
	// its own object, which has the key), TurnVisionInput (null: Node's
	// undefined), ToolCatalog (the turn's tool names in turn_run's order,
	// runInTurnContext's toolCatalog) and SkillAllow (turnSkillAllow:
	// absent when Go does not hold it, i.e. no native Skill config; null
	// for any enabled skill).
	Provider        *TurnProvider   `json:"provider"`
	TurnVisionInput *bool           `json:"turnVisionInput"`
	ToolCatalog     []string        `json:"toolCatalog"`
	SkillAllow      json.RawMessage `json:"skillAllow,omitempty"`
	// GoClock (G7 part 6): GenerationRequestedAt is Go's own stamp, which
	// Node adopts (on its performance clock) instead of comparing.
	GoClock bool `json:"goClock,omitempty"`
}

// TurnStepState (G7 step 5, group 3) is what a step's bookkeeping reads of
// the prepared request: the model (recordStreamError's rejection ledger)
// and, for thinking signatures Go sent no SystemHash for, the hash of the
// system prompt Node would bind them to.
type TurnStepState struct {
	ModelID    string `json:"modelId"`
	SystemHash string `json:"systemHash,omitempty"`
}

// FinishStateFrom (G7 step 5) is p's TurnFinishState.
func FinishStateFrom(p *TurnPrepareResponse) *TurnFinishState {
	st := &TurnFinishState{
		ProviderID: p.ProviderID, ModelID: p.ModelID, SystemPrompt: p.SystemPrompt,
		TurnStartedAtMs: p.TurnStartedAtMs, GenerationRequestedAt: p.GenerationRequestedAtMs, GoClock: p.GoClock,
		AutoCompactSettings: rawOrNull(p.AutoCompactSettings), UIMessageIDs: []string{},
		EffectiveToolKeys: nonNilStrings(p.EffectiveToolKeys), EffectiveSkillIDs: nonNilStrings(p.EffectiveSkillIDs),
		UsedMemories: rawOrEmptyList(p.UsedMemories),
		Provider:     p.Provider, TurnVisionInput: p.TurnVisionInput, ToolCatalog: []string{},
	}
	for _, tl := range p.Tools {
		st.ToolCatalog = append(st.ToolCatalog, tl.Name)
	}
	if p.NativeTools != nil && p.NativeTools.Skills != nil {
		st.SkillAllow = json.RawMessage("null")
		if a := p.NativeTools.Skills.Allow; a != nil {
			list := *a
			if list == nil {
				list = []string{}
			}
			if b, err := json.Marshal(list); err == nil {
				st.SkillAllow = b
			}
		}
	}
	var ms []struct {
		ID string `json:"id"`
	}
	if len(p.UIMessagesForCompaction) > 0 && json.Unmarshal(p.UIMessagesForCompaction, &ms) == nil {
		for _, m := range ms {
			st.UIMessageIDs = append(st.UIMessageIDs, m.ID)
		}
	}
	return st
}

func rawOrNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

func rawOrEmptyList(r json.RawMessage) json.RawMessage {
	if len(r) == 0 || string(r) == "null" {
		return json.RawMessage("[]")
	}
	return r
}

// TurnRetryState (lifecycle slice D1) is generateChatResponse's retry
// counts: emptyStreamRetryCount and GenerationRetryBudget's streak
// (attempt) and total (failures). Progressed (on a retry attempt's body
// only): the failed attempt persisted work, so the streak starts over.
type TurnRetryState struct {
	Empty      int  `json:"empty"`
	Attempt    int  `json:"attempt"`
	Failures   int  `json:"failures"`
	Progressed bool `json:"progressed,omitempty"`
	// TokenLimitTried (G281): the send's token-limit compaction ran
	// (turn.hasAttemptedTokenLimitCompaction): a second overflow ends it.
	TokenLimitTried bool `json:"tokenLimitTried,omitempty"`
	// ThinkingRetries (G282) are the generation's thinking-binding retries
	// (thinkingBindingRetries, two at most); ThinkingDisabled is
	// turn.thinkingDisabledForGeneration, which outlives the attempt.
	ThinkingRetries  int  `json:"thinkingRetries,omitempty"`
	ThinkingDisabled bool `json:"thinkingDisabled,omitempty"`
	// Model is the fallback model the generation moved to (chat.fallbackModels:
	// turns/fallback.go), "" while it runs on the send's own; Tried are the
	// models it left behind, the send's first.
	Model string   `json:"model,omitempty"`
	Tried []string `json:"tried,omitempty"`
}

// Retry branches (TurnFinishResponse.Retry).
const (
	RetryEmpty     = "empty"     // LLM_EMPTY_STREAM
	RetryRetryable = "retryable" // isRetryableError (not an image / thinking rejection)
)

// Retry ops (/turn/retry).
const (
	RetryOpGiveUp  = "giveup"
	RetryOpReset   = "reset"
	RetryOpAttempt = "attempt"
)

// TurnRetryRequest is Go's next step of a retry (/turn/retry).
type TurnRetryRequest struct {
	RetryID    string          `json:"retryId"`
	Op         string          `json:"op"`
	RetryState *TurnRetryState `json:"retryState,omitempty"`
	// Gid (lifecycle endgame F1) is the generation Go reserved for the
	// reset's new controller (op reset only; 0 = Node mints it).
	Gid uint64 `json:"gid,omitempty"`
	// GenerationError (G7 (c) part 2, op giveup): Go's build of the
	// give-up's generation_error; Node broadcasts it when it agrees with
	// its own (none: Node's).
	GenerationError json.RawMessage `json:"generationError,omitempty"`
}

// TurnRetryResponse: Stopped = the turn was stopped or superseded, the
// retry ended in Node; TurnID = the next attempt's Go turn (turn_run);
// Node = the next attempt stays in Node.
type TurnRetryResponse struct {
	OK      bool   `json:"ok"`
	Stopped bool   `json:"stopped,omitempty"`
	TurnID  string `json:"turnId,omitempty"`
	Node    bool   `json:"node,omitempty"`
}

// Row ops (B3, /turn/row).
const (
	RowFirst   = "first"   // insert the assistant row, broadcast message_added
	RowStream  = "stream"  // throttled upsert of the streaming row
	RowStopped = "stopped" // settle a stopped turn's last snapshot
	RowRead    = "read"    // the stored assistant row (same-bubble continuation)
	RowReindex = "reindex" // settle-time search reindex
)

// TurnRowRequest is one assistant-row operation of a Go-driven turn.
type TurnRowRequest struct {
	TurnID string `json:"turnId"`
	Op     string `json:"op"`
	// Presend (request build R7a): the pre-send compaction's state, on the
	// turn's first frame to Node (TurnTraceRequest.Presend).
	Presend        json.RawMessage `json:"presend,omitempty"`
	Message        json.RawMessage `json:"message,omitempty"` // UIMessage
	ReasoningEnded bool            `json:"reasoningEnded,omitempty"`
	// Insert (G7 (d) step 2), on a touch: answer the insert options the
	// first op would use (TurnRowResponse.InsertOptions).
	Insert bool `json:"insert,omitempty"`
}

// TurnRowResponse: Parts (first) is the stored row's parts; Message (read)
// is the stored UIMessage or null.
type TurnRowResponse struct {
	Parts         json.RawMessage `json:"parts,omitempty"`
	Message       json.RawMessage `json:"message,omitempty"`
	InjectedParts json.RawMessage `json:"injectedParts,omitempty"`
	Aborted       bool            `json:"aborted,omitempty"`
	// InsertOptions answers a touch with Insert: bt.insertOptions ({} for
	// none).
	InsertOptions json.RawMessage `json:"insertOptions,omitempty"`
}

// TurnSteeringRequest peeks at (Take false) or takes the thread's steering
// messages.
type TurnSteeringRequest struct {
	TurnID string `json:"turnId"`
	Take   bool   `json:"take"`
	// Queue (B28) is the registry's steering queue at the take (after a
	// fence); Node compares it with its own.
	Queue []string `json:"queue,omitempty"`
	// Bodies (B30) are the queued messages Go holds, aligned with Queue
	// (nil when Go has none for it): Node folds these.
	Bodies []json.RawMessage `json:"bodies,omitempty"`
}

// TurnSteeringResponse: Steers (ModelMessage[]) set = the fold happened and
// the assistant row moved to MessageStorageID / UIMessageID.
type TurnSteeringResponse struct {
	Pending          int             `json:"pending"`
	Steers           json.RawMessage `json:"steers,omitempty"`
	UIMessageID      string          `json:"uiMessageId,omitempty"`
	MessageStorageID string          `json:"messageStorageId,omitempty"`
	Aborted          bool            `json:"aborted,omitempty"`
}

// TurnFinishResponse: Adopted = Node's retry shell took the turn over (a
// retryable error); Aborted = the turn had been stopped, nothing ran.
type TurnFinishResponse struct {
	OK      bool `json:"ok"`
	Adopted bool `json:"adopted,omitempty"`
	Aborted bool `json:"aborted,omitempty"`
	// Lifecycle slice D1 (RetryByGo): Retry is the retry shell's branch Go
	// runs (RetryEmpty / RetryRetryable) under RetryID; RetryAfterMs is the
	// provider's Retry-After (null = none), ErrorType the [RETRY] log's
	// name of the error. Stopped = the turn was stopped or superseded: the
	// shell ended it.
	Retry        string   `json:"retry,omitempty"`
	RetryID      string   `json:"retryId,omitempty"`
	RetryAfterMs *float64 `json:"retryAfterMs,omitempty"`
	ErrorType    string   `json:"errorType,omitempty"`
	IsTimeout    bool     `json:"isTimeout,omitempty"`
	Stopped      bool     `json:"stopped,omitempty"`
	// Lifecycle slice D2 (EndStateByGo): finalizeTurn left the end state to
	// Go under this id; Node holds the thread's stops and new turns until
	// /turn/end-state.
	EndState string `json:"endState,omitempty"`
	// Lifecycle slice D3 (CompletedByGo, with EndState): finalizeTurn's
	// generation_completed payload (none: the turn did not complete) and the
	// turn-end context usage (none: not resolved in time, Node's).
	Completed    json.RawMessage   `json:"completed,omitempty"`
	ContextUsage *TurnContextUsage `json:"contextUsage,omitempty"`
	// Lifecycle slice D4 (ErrorEndByGo, with EndState): finalizeTurnError's
	// generation_error payload (none: an abort).
	GenerationError json.RawMessage `json:"generationError,omitempty"`
	// G5a (TitleByGo): finalizeTurn reached its completion-pass title
	// schedule and left it to Go (Node had no title hand-off of the thread
	// in flight).
	TitleDue bool `json:"titleDue,omitempty"`
	// G5c (AfterTurnByGo): the after-turn steps finalizeTurn reached and
	// left to Go, for the stored assistant message.
	AfterTurn *TurnAfterTurn `json:"afterTurn,omitempty"`
}

// TurnEnteredFacts (G7 (c)) is what finalizeTurn reads of the turn's
// opts: data.source and data.userMessageMetadata's cronRunId and
// cronAttemptId, each as the frame had it (Has*: present, so JSON.stringify
// writes it, a null included).
type TurnEnteredFacts struct {
	// Model is the frame's data.model (G7 (c) part 2: the turn's model
	// string, as Node's TurnContext holds it).
	Model                                     string
	Source, CronRunID, CronAttemptID          any
	HasSource, HasCronRunID, HasCronAttemptID bool
	// StandIn is data.standInModel: Model answers this turn because the
	// chat's own could not; the chat is not moved to it.
	StandIn bool
}

// TurnAfterTurn is the finish's afterTurn: the steps due and the message
// they run for.
type TurnAfterTurn struct {
	MessageID string   `json:"messageId"`
	Steps     []string `json:"steps"`
	// G5c-3, with the memory step due: Node's host time zone (Intl
	// resolvedOptions) and toLocaleTimeString() of local 04:05:06 and
	// 15:04:05.
	HostZone    string   `json:"hostZone,omitempty"`
	TimeSamples []string `json:"timeSamples,omitempty"`
}

// TurnContextUsage is finalizeTurn's context_usage_update payload and, when
// the turn overflowed its window, its context_overflow_detected one.
type TurnContextUsage struct {
	Update   json.RawMessage `json:"update"`
	Overflow json.RawMessage `json:"overflow,omitempty"`
}

// TurnEndStateRequest (lifecycle slice D2) reports the end state Go wrote:
// Written = isGenerating false and thread_generating false are out (false:
// Node writes them). Lifecycle slice D3: Completed / ContextUsage = Go
// broadcast the finish's generation_completed / context usage (false: Node
// broadcasts them, in Node's order). Lifecycle slice D4: ErrorSent = Go
// broadcast the finish's generation_error.
type TurnEndStateRequest struct {
	ID           string `json:"id"`
	Written      bool   `json:"written"`
	Completed    bool   `json:"completed"`
	ContextUsage bool   `json:"contextUsage"`
	ErrorSent    bool   `json:"errorSent"`
	// Settle (lifecycle slice D5) is Go's settleTurnEnd for the turn: nil =
	// Node settles it (settleTurnEnd), as before.
	Settle *TurnSettle `json:"settle,omitempty"`
}

// TurnSettle (lifecycle slice D5) is settleTurnEnd as Go decided it, from
// its own state: Aborted (the turn's stop), TakenOver (Go's registry holds
// the thread for another generation), Steers (Go's copy of the steering
// queue, read once the registry dropped the turn), SafetyNet (the thread
// was still marked generating and Go reset it: isGenerating false and the
// bare thread_generating false). With steers left at the end and the turn
// neither stopped nor taken over, Go holds a claim on the thread for the
// follow-up turn (FollowUp).
type TurnSettle struct {
	Aborted   bool     `json:"aborted"`
	TakenOver bool     `json:"takenOver"`
	Steers    []string `json:"steers"`
	SafetyNet bool     `json:"safetyNet,omitempty"`
	FollowUp  bool     `json:"followUp,omitempty"`
}

// TurnEndStateResponse (lifecycle slice D5): Settled "go" = Node agreed
// with Go's settle (it made only its in-memory part); FollowUpModel set =
// Node took the late steers off its queue and Go starts the follow-up turn
// on that model. Settled "node" (or empty: an older Node) = Node settled the
// turn itself; Go releases its claim.
type TurnEndStateResponse struct {
	OK            bool   `json:"ok"`
	Settled       string `json:"settled,omitempty"`
	FollowUpModel string `json:"followUpModel,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// TurnBroadcast is one thread-sync broadcast ({type, data}).
type TurnBroadcast struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// TurnSideEffectsRequest runs broadcastThreadSync's in-process side effects
// for a broadcast Go sends.
type TurnSideEffectsRequest struct {
	ThreadID string        `json:"threadId,omitempty"`
	Payload  TurnBroadcast `json:"payload"`
}

// TurnSideEffectsResponse: Send false = suppress the broadcast (a
// channel-mapped thread's thread_created/updated).
type TurnSideEffectsResponse struct {
	OK   bool `json:"ok"`
	Send bool `json:"send"`
}

// TurnHTTPError is a non-200 answer (404 = unknown turn, 400 = malformed).
type TurnHTTPError struct {
	Path   string
	Status int
	Body   string
}

func (e *TurnHTTPError) Error() string {
	return fmt.Sprintf("nodebridge: %s: HTTP %d %s", e.Path, e.Status, e.Body)
}

// turnHTTP has no client timeout: a tool call runs as long as the tool
// does; the caller's context bounds it (and cancels it on stop).
var turnHTTP = &http.Client{Transport: &http.Transport{Proxy: nil}}

func (c *Client) callJSON(ctx context.Context, path string, body, out any) error {
	addr := c.addrFor(ctx)
	if addr == "" {
		return fmt.Errorf("nodebridge: Node server is not running")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SecretHeader, c.Secret)
	resp, err := turnHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		if len(data) > 4096 {
			data = data[:4096]
		}
		return &TurnHTTPError{Path: path, Status: resp.StatusCode, Body: string(data)}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("nodebridge: %s: %w", path, err)
	}
	return nil
}

// TurnPrepare asks Node to start a turn.
func (c *Client) TurnPrepare(ctx context.Context, req TurnPrepareRequest) (*TurnPrepareResponse, error) {
	var out TurnPrepareResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/prepare", req, &out); err != nil {
		return nil, err
	}
	switch out.Kind {
	case TurnKindGo:
		if out.TurnID == "" {
			return nil, fmt.Errorf("nodebridge: turn/prepare: kind go without a turnId")
		}
		if err := FillBuiltinTools(out.Tools); err != nil {
			return nil, err
		}
	case TurnKindNode, TurnKindDone:
	default:
		return nil, fmt.Errorf("nodebridge: turn/prepare: unknown kind %q", out.Kind)
	}
	return &out, nil
}

// TurnTool runs one tool call in Node.
func (c *Client) TurnTool(ctx context.Context, req TurnToolRequest) (*TurnToolResponse, error) {
	if len(req.Input) == 0 {
		req.Input = json.RawMessage("{}")
	}
	if sh := req.Shell; sh != nil {
		cp := *sh
		cp.EffectiveSkillIDs = nonNilStrings(cp.EffectiveSkillIDs)
		cp.SkillRequiredTools = nonNilStrings(cp.SkillRequiredTools)
		cp.EffectiveToolKeys = nonNilStrings(cp.EffectiveToolKeys)
		req.Shell = &cp
	}
	var out TurnToolResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/tool", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnShellClose (G7 step 4) drops a Go-entered turn's tool shell at the
// turn's end; aborted stops its tools still running. It reports whether a
// shell was open.
func (c *Client) TurnShellClose(ctx context.Context, turnID string, aborted bool) (bool, error) {
	var out struct {
		Closed bool `json:"closed"`
	}
	req := struct {
		TurnID  string `json:"turnId"`
		Aborted bool   `json:"aborted,omitempty"`
	}{turnID, aborted}
	if err := c.callJSON(ctx, "/__alma_go/turn/shell/close", req, &out); err != nil {
		return false, err
	}
	return out.Closed, nil
}

// TurnShellSteer notifies Node's tool shell for a Node-less Go turn that a
// steer is queued while toolCallID is running, promoting any foreground wait
// (Task, Bash, etc.) to the background (Discord: SongRenShuo).
// active reports whether toolCallID was currently executing on the shell.
func (c *Client) TurnShellSteer(ctx context.Context, turnID, toolCallID string) (active bool, promoted int, err error) {
	var out struct {
		Active   bool `json:"active"`
		Promoted int  `json:"promoted"`
	}
	req := struct {
		TurnID     string `json:"turnId"`
		ToolCallID string `json:"toolCallId,omitempty"`
	}{turnID, toolCallID}
	if err := c.callJSON(ctx, "/__alma_go/turn/shell/steer", req, &out); err != nil {
		return false, 0, err
	}
	return out.Active, out.Promoted, nil
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// TurnToolResult (B7) cleans a direct MCP call's result in Node.
func (c *Client) TurnToolResult(ctx context.Context, req TurnToolResultRequest) (*TurnToolResponse, error) {
	if len(req.Input) == 0 {
		req.Input = json.RawMessage("{}")
	}
	var out TurnToolResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/tool-result", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnBashRequest is one /turn/bash op of native Bash: gate (approval),
// stream (live output), end (the injected parts after the call), done and
// consumed (background-task resume), pr (PR detection), filter (BashOutput's
// JS RegExp line filter).
type TurnBashRequest struct {
	Op         string   `json:"op"`
	TurnID     string   `json:"turnId,omitempty"`
	ToolCallID string   `json:"toolCallId,omitempty"`
	Command    string   `json:"command,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Stdout     string   `json:"stdout,omitempty"`
	Stderr     string   `json:"stderr,omitempty"`
	ThreadID   string   `json:"threadId,omitempty"`
	ID         string   `json:"id,omitempty"`
	Completion any      `json:"completion,omitempty"`
	Filter     string   `json:"filter,omitempty"`
	Texts      []string `json:"texts,omitempty"`
	// Updates is the part op's tool-part update (Go's Bash gate).
	Updates any `json:"updates,omitempty"`
}

// TurnBashResponse: gate answers Allowed or Error (a denial: the tool's
// error) or Aborted; filter answers Texts or Error.
type TurnBashResponse struct {
	Allowed          bool            `json:"allowed,omitempty"`
	Aborted          bool            `json:"aborted,omitempty"`
	Error            string          `json:"error,omitempty"`
	ApprovalDecision json.RawMessage `json:"approvalDecision,omitempty"`
	InjectedParts    json.RawMessage `json:"injectedParts,omitempty"`
	Texts            []string        `json:"texts,omitempty"`
}

// TurnTaskRequest is one op of Go's native Task (/__alma_go/turn/task),
// run in the turn's tool context:
//
//   - begin: subagentsEnabled, getSubagentExecutionInfo, the tool hooks
//     context's thread and parent task, getWorkspaceRoot, and (Resolve) the
//     call's input resolution while Go has no resolver of its own.
//   - run: Fields (the record Go built) go into taskManager's map, then
//     executeAgentWithCurrentModel (or InBackground) runs it.
//   - run-setup: executeAgent's reads for a run Go drives (task_run.go),
//     on the record in Fields: the current model, the subagent's tools,
//     model, options and contexts, as Request (a SubagentRequest). Nothing
//     is written, so Fallback still hands the run to "run".
type TurnTaskRequest struct {
	Op         string          `json:"op"`
	TurnID     string          `json:"turnId"`
	ToolCallID string          `json:"toolCallId"`
	Resolve    bool            `json:"resolve,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	TaskID     string          `json:"taskId,omitempty"`
	// Fields are the record's keys in order; a field without V is undefined.
	Fields     []TurnTaskField `json:"fields,omitempty"`
	Background bool            `json:"background,omitempty"`
}

// TurnTaskField is one key of a task record.
type TurnTaskField struct {
	K string          `json:"k"`
	V json.RawMessage `json:"v,omitempty"`
}

// TurnTaskAgent is the managed agent profile the call resolved to.
type TurnTaskAgent struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	ExecutionMode   string  `json:"executionMode"`
	ReasoningEffort *string `json:"reasoningEffort,omitempty"`
}

// TurnTaskResolved is resolveTaskInputs' answer.
type TurnTaskResolved struct {
	SubagentType string         `json:"subagentType"`
	Model        *string        `json:"model,omitempty"`
	FromCaller   bool           `json:"fromCaller"`
	Agent        *TurnTaskAgent `json:"agent,omitempty"`
}

// TurnTaskResponse: Error is the text Node's Task would throw; Fallback
// hands the whole call to Node.
type TurnTaskResponse struct {
	Aborted  bool   `json:"aborted,omitempty"`
	Error    string `json:"error,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
	// begin
	ThreadID         *string           `json:"threadId,omitempty"`
	ParentMessageID  *string           `json:"parentMessageId,omitempty"`
	BoundaryThreadID string            `json:"boundaryThreadId,omitempty"`
	ParentTaskID     string            `json:"parentTaskId,omitempty"`
	WorkspacePath    string            `json:"workspacePath,omitempty"`
	Resolved         *TurnTaskResolved `json:"resolved,omitempty"`
	// run: the executor's answer and the record after it.
	Success bool `json:"success,omitempty"`
	Started bool `json:"started,omitempty"`
	// Promoted: a steer or parent stream timeout moved the foreground run to
	// the background (foregroundTaskPromotion.ts); it goes on, and its result
	// resumes the thread. TimedOut distinguishes timeout promotion from steer.
	Promoted  bool            `json:"promoted,omitempty"`
	TimedOut  bool            `json:"timedOut,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	ErrorText json.RawMessage `json:"errorText,omitempty"`
	Status    json.RawMessage `json:"status,omitempty"`
	CreatedAt json.RawMessage `json:"createdAt,omitempty"`
	UpdatedAt json.RawMessage `json:"updatedAt,omitempty"`
	// run-setup: no current model (executeAgentWithCurrentModel's check),
	// or the run's SubagentRequest.
	NoModel bool            `json:"noModel,omitempty"`
	Request json.RawMessage `json:"request,omitempty"`
	// EventPush (go-bridge(task-event)): Node takes the run's progress
	// events pushed on the bridge socket (op task_event).
	EventPush bool `json:"eventPush,omitempty"`
	// BashStreamPush (G3c): a native Bash's output chunks are pushed as
	// "bash_stream" events too, not call:bash op=stream.
	BashStreamPush bool `json:"bashStreamPush,omitempty"`
	// RecordPush (G3c): Go writes the run's record on its copy of the
	// task map and pushes the write as a "record" task event.
	RecordPush bool `json:"recordPush,omitempty"`
	// GoFinish (G3b): Go traces the run (the subagent op of
	// agent_op_traces), writes its usage row and sends the rest of its end
	// as a "finish" event instead of the finish op; Model and ProviderID are
	// what agentTracingService.start got (the execution model's modelId and
	// its AI SDK provider label).
	GoFinish *TurnTaskGoFinish `json:"goFinish,omitempty"`
}

// TurnTaskGoFinish is run-setup's goFinish.
type TurnTaskGoFinish struct {
	Model      *string `json:"model"`
	ProviderID *string `json:"providerId"`
	// UsageModel and UsageThreadID are recordAuxUsage's modelString and
	// threadId (the execution model string; the parent thread).
	UsageModel    string  `json:"usageModel"`
	UsageThreadID *string `json:"usageThreadId"`
}

// TurnTaskRunRequest is one op of a subagent run Go drives
// (/__alma_go/turn/task-run), in the async context run-setup left
// (executeAgent's subagent tool context); it works after the turn ended,
// for a background run:
//
//   - record: Fields go into taskManager's map (adoptTaskFields). Start
//     begins the run's Node side (the rearview line, the trace): Base, the
//     record run-setup read, goes into the map first, and the notes it
//     deferred are appended after the fields; Background
//     tracks it as a running agent (runningAgents); Result fires the
//     completion listeners with it and ends the run's Node side; CrewResult
//     has Node sync the result to the crew rows (a summary Go cannot cut).
//     Answers the record's status, createdAt and updatedAt.
//   - call: one of the run's calls (CallOp: validate, tool, tool-result,
//     bash, compact), as answerGoSubagentCall answers it.
//   - event: one progress event (added, delta, step, stream_error, or a
//     tool log line Go wrote).
//   - finish: the run's end in Node (tracing, usage, the plugin hook, the
//     final progress event, the failure's log line); answers the stack of
//     the error Node would have thrown.
type TurnTaskRunRequest struct {
	Op         string          `json:"op"`
	TaskID     string          `json:"taskId"`
	TurnID     string          `json:"turnId,omitempty"`
	Fields     []TurnTaskField `json:"fields,omitempty"`
	Base       []TurnTaskField `json:"base,omitempty"`
	Start      bool            `json:"start,omitempty"`
	Background bool            `json:"background,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	CrewResult bool            `json:"crewResult,omitempty"`
	CallOp     string          `json:"callOp,omitempty"`
	Req        json.RawMessage `json:"req,omitempty"`
	Event      json.RawMessage `json:"event,omitempty"`
	End        json.RawMessage `json:"end,omitempty"`
	Success    bool            `json:"success,omitempty"`
	FinalText  string          `json:"finalText,omitempty"`
	Failure    json.RawMessage `json:"failure,omitempty"`
	// GoFinish (record start): Go took run-setup's goFinish.
	GoFinish bool `json:"goFinish,omitempty"`
	// Stack is the failure's stack Go made (goFinish).
	Stack string `json:"stack,omitempty"`
}

// TurnTaskRun runs one op of a Go-driven subagent run in Node; the answer
// is the op's JSON.
func (c *Client) TurnTaskRun(ctx context.Context, req TurnTaskRunRequest) (json.RawMessage, error) {
	var out json.RawMessage
	if err := c.callJSON(ctx, "/__alma_go/turn/task-run", req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// TurnPTCRequest is one op of the native run_script's session in Node
// (go-turn-bridge.ts ptc):
//   - "open" (after the approval, in the turn's tool context): the session
//     the sandbox's almaTool() calls use, and the sandbox's setup.
//   - "close": ends Session; StdoutTokens is the run's stdout estimate. The
//     answer is the result's toolCalls, savedTokens and note.
//   - "discard": ends Session without a record (the run failed).
type TurnPTCRequest struct {
	Op           string  `json:"op"`
	TurnID       string  `json:"turnId,omitempty"`
	ToolCallID   string  `json:"toolCallId,omitempty"`
	Session      string  `json:"session,omitempty"`
	StdoutTokens float64 `json:"stdoutTokens"`
}

// TurnPTCResponse answers a TurnPTCRequest.
type TurnPTCResponse struct {
	Aborted bool   `json:"aborted,omitempty"`
	Error   string `json:"error,omitempty"`
	// open
	Preamble         string `json:"preamble,omitempty"`
	APIBaseURL       string `json:"apiBaseUrl,omitempty"`
	AlmaBin          string `json:"almaBin,omitempty"`
	WorkingDirectory string `json:"workingDirectory,omitempty"`
	Session          string `json:"session,omitempty"`
	Token            string `json:"token,omitempty"`
	// close
	ToolCalls   json.RawMessage `json:"toolCalls,omitempty"`
	SavedTokens float64         `json:"savedTokens"`
	Note        string          `json:"note,omitempty"`
}

// TurnPTC runs one native run_script session op in Node.
func (c *Client) TurnPTC(ctx context.Context, req TurnPTCRequest) (*TurnPTCResponse, error) {
	var out TurnPTCResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/ptc", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnTask runs one native Task op in Node.
func (c *Client) TurnTask(ctx context.Context, req TurnTaskRequest) (*TurnTaskResponse, error) {
	var out TurnTaskResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/task", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnBash runs one native Bash op in Node.
func (c *Client) TurnBash(ctx context.Context, req TurnBashRequest) (*TurnBashResponse, error) {
	var out TurnBashResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/bash", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnBashFeed is TurnBash for a background shell's "shell-start" and
// "shell-end": the count Node mirrors of the shells Go runs. Its own name
// tells the server's parker it is not use (G252f).
func (c *Client) TurnBashFeed(ctx context.Context, req TurnBashRequest) (*TurnBashResponse, error) {
	var out TurnBashResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/bash", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ResolveProxy (B10) asks Node which proxy its dispatcher uses for url under
// network.proxy type "system": a proxy URL, or "" to go direct.
func (c *Client) ResolveProxy(ctx context.Context, url string) (string, error) {
	var out struct {
		URI *string `json:"uri"`
	}
	if err := c.callJSON(ctx, "/__alma_go/turn/resolve-proxy", map[string]any{"url": url}, &out); err != nil {
		return "", err
	}
	if out.URI == nil {
		return "", nil
	}
	return *out.URI, nil
}

// TurnFinish ends a Go-owned turn.
func (c *Client) TurnFinish(ctx context.Context, req TurnFinishRequest) (*TurnFinishResponse, error) {
	if (req.Outcome == nil) == (req.Error == nil) {
		return nil, fmt.Errorf("nodebridge: turn/finish needs exactly one of outcome or error")
	}
	var out TurnFinishResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/finish", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnRetry is Go's next step of a retry the finish handed it (lifecycle
// slice D1).
func (c *Client) TurnRetry(ctx context.Context, req TurnRetryRequest) (*TurnRetryResponse, error) {
	var out TurnRetryResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/retry", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnEndState ends the finish Go wrote the end state of (lifecycle slice D2).
func (c *Client) TurnEndState(ctx context.Context, req TurnEndStateRequest) (*TurnEndStateResponse, error) {
	var out TurnEndStateResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/end-state", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnRow runs one assistant-row operation in Node.
func (c *Client) TurnRow(ctx context.Context, req TurnRowRequest) (*TurnRowResponse, error) {
	var out TurnRowResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/row", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnValidate validates a tool call's input in Node.
func (c *Client) TurnValidate(ctx context.Context, req TurnValidateRequest) (*TurnValidateResponse, error) {
	if len(req.Input) == 0 {
		req.Input = json.RawMessage("{}")
	}
	var out TurnValidateResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/validate", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnTrace records a finished step in Node's agent trace.
func (c *Client) TurnTrace(ctx context.Context, req TurnTraceRequest) error {
	var out struct {
		OK bool `json:"ok"`
	}
	return c.callJSON(ctx, "/__alma_go/turn/trace", req, &out)
}

// TurnAbort aborts the Node side of a turn (Node's 4 h watchdog path).
func (c *Client) TurnAbort(ctx context.Context, req TurnAbortRequest) error {
	var out struct {
		OK bool `json:"ok"`
	}
	return c.callJSON(ctx, "/__alma_go/turn/abort", req, &out)
}

// TurnSteering peeks at or takes the thread's steering messages.
func (c *Client) TurnSteering(ctx context.Context, req TurnSteeringRequest) (*TurnSteeringResponse, error) {
	var out TurnSteeringResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/steering", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnSideEffects runs Node's side effects of a thread-sync broadcast and
// reports whether Go should send it.
func (c *Client) TurnSideEffects(ctx context.Context, req TurnSideEffectsRequest) (*TurnSideEffectsResponse, error) {
	if len(req.Payload.Data) == 0 {
		req.Payload.Data = json.RawMessage("null")
	}
	var out TurnSideEffectsResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/broadcast-side-effects", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnPersistImageRequest (B5) is withHostedProviderTools' persistImage for
// a Go turn: Node writes the hosted image to the gallery cache
// (persistInlineDataUrlToCache) and answers its URL.
type TurnPersistImageRequest struct {
	TurnID    string `json:"turnId"`
	Base64    string `json:"base64"`
	MediaType string `json:"mediaType"`
}

// TurnPersistImage persists a hosted image result; "" = not persisted.
func (c *Client) TurnPersistImage(ctx context.Context, req TurnPersistImageRequest) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.callJSON(ctx, "/__alma_go/turn/persist-image", req, &out); err != nil {
		return "", err
	}
	return out.URL, nil
}

// CompactOverhead is compactOverheadForWire (go-turn-bridge.ts): the system
// prompt's estimate, the overhead prepare remembered (nil: none), and each
// selectedTools entry as [name, length of `"name":<JSON>`, CJK characters]
// (length -1: left out by JSON.stringify). Tools nil: no selectedTools.
type CompactOverhead struct {
	SystemPromptTokens float64  `json:"systemPromptTokens"`
	Remembered         *float64 `json:"remembered"`
	Tools              *[][]any `json:"tools"`
}

// TurnCompactState (B6) is streamTurn's mid-turn compaction state
// (StepCompactionState). Go holds it for the turn and sends it with every
// /turn/compact; Node answers it updated. LastCompactionStep nil = -Infinity.
type TurnCompactState struct {
	LastCompactionStep      *float64        `json:"lastCompactionStep"`
	AllowOneExtraStep       bool            `json:"allowOneExtraStep"`
	RewroteModelList        bool            `json:"rewroteModelList"`
	LiveCompaction          json.RawMessage `json:"liveCompaction,omitempty"`
	TurnStepsBeforeThisCall int             `json:"turnStepsBeforeThisCall"`
	StreamCallIndex         int             `json:"streamCallIndex"`
	VerifyAfterCompaction   bool            `json:"verifyAfterCompaction,omitempty"`
	Suspended               bool            `json:"suspended,omitempty"`
	SuspendedAtTokens       float64         `json:"suspendedAtTokens,omitempty"`
}

// TurnCompactInput is StepCompactionInput. Messages is omitted (nil) when
// the previous step's usage is known: Node then answers need-messages
// exactly when compaction triggers.
type TurnCompactInput struct {
	StepNumber           int      `json:"stepNumber"`
	StepCount            int      `json:"stepCount"`
	Usage                any      `json:"usage,omitempty"`
	LastStepToolMessages any      `json:"lastStepToolMessages"`
	Messages             any      `json:"messages,omitempty"`
	ActiveToolNames      []string `json:"activeToolNames,omitempty"`
	Quiet                bool     `json:"quiet,omitempty"`
	// RememberOverhead: with Quiet, Node still remembers the fixed overhead
	// (Go decided the step and its count of the overhead moved).
	RememberOverhead bool `json:"rememberOverhead,omitempty"`
}

// TurnCompactRequest is POST /__alma_go/turn/compact.
type TurnCompactRequest struct {
	TurnID string           `json:"turnId"`
	State  TurnCompactState `json:"state"`
	Input  TurnCompactInput `json:"input"`
	// GoSummary (C3): Go makes the summary call. Node then answers kind
	// "summarize" when the compaction reaches it, and the step goes on
	// with a request carrying Summary (the call's result) alone.
	GoSummary bool                `json:"goSummary,omitempty"`
	Summary   *TurnCompactSummary `json:"summary,omitempty"`
	// Apply (C4): Go compacted the step itself; Node unbinds the thinking
	// signatures and, with Persist, runs persistCompactionResult.
	Apply *TurnCompactApply `json:"apply,omitempty"`
	// WireSafe (go-bridge(turnaimodel)) is the wire-safe binary estimate
	// the runner worked out for a prepare that left the model to Go.
	WireSafe *bool `json:"wireSafe,omitempty"`
	// TurnHistoryModelCount (go-bridge(turnhistory)): the history the
	// runner converted has this many model messages (Node's prepared
	// modelMessages is []).
	TurnHistoryModelCount *int `json:"turnHistoryModelCount,omitempty"`
	// SystemPrompt (go-bridge(turnsystemtail), request build R5): the
	// system prompt the runner completed, for Node's estimate.
	SystemPrompt *string `json:"systemPrompt,omitempty"`
}

// TurnSystemTail is chat-turn-context.ts's TurnSystemTail (request build R5).
// TurnGoPrepare is turn_run's goPrepare (G7c).
type TurnGoPrepare struct {
	ID     string `json:"id"`
	Edited string `json:"edited"`
}

type TurnSystemTail struct {
	Activity  bool `json:"activity"`
	QuickChat bool `json:"quickChat"`
}

// ThinkingLedgerEntries is thinkingBinding.ts's ThinkingLedgerEntries: a
// signature is stale when it is Invalid, or Recorded under another hash.
type ThinkingLedgerEntries struct {
	Invalid  []string          `json:"invalid"`
	Recorded map[string]string `json:"recorded"`
}

// TurnHistoryNodeRequest is POST /__alma_go/turn/history-node: prepare's own
// conversion of a history it left to Go (request build R4).
type TurnHistoryNodeRequest struct {
	TurnID string `json:"turnId"`
	// Presend (request build R7a): the pre-send compaction's state, which
	// Node applies before it converts (TurnTraceRequest.Presend).
	Presend json.RawMessage `json:"presend,omitempty"`
}

// TurnHistoryNodeResponse carries the converted messages as prepare would
// have sent them.
type TurnHistoryNodeResponse struct {
	ModelMessages json.RawMessage `json:"modelMessages"`
}

// TurnHistoryNode runs prepare's conversion of a deferred history.
func (c *Client) TurnHistoryNode(ctx context.Context, req TurnHistoryNodeRequest) (*TurnHistoryNodeResponse, error) {
	var out TurnHistoryNodeResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/history-node", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CompactionArchive is compaction-archive.ts's store: its root and whether
// ALMA_COMPACTION_ARCHIVE leaves it on.
type CompactionArchive struct {
	Root    string `json:"root"`
	Enabled bool   `json:"enabled"`
}

// TurnCompactApply is what Node still does for a step Go compacted.
type TurnCompactApply struct {
	StaleSignatures []string            `json:"staleSignatures"`
	Persist         *TurnCompactPersist `json:"persist,omitempty"`
}

// TurnCompactPersist is persistCompactionResult's CompactionResult.
type TurnCompactPersist struct {
	Summary             string   `json:"summary"`
	CompactedMessageIDs []string `json:"compactedMessageIds"`
	OriginalTokenCount  float64  `json:"originalTokenCount"`
	CompactedTokenCount float64  `json:"compactedTokenCount"`
	// Old tool outputs in the kept tail were cleared through this call.
	ToolOutputsClearedThrough string `json:"toolOutputsClearedThrough,omitempty"`
}

// TurnCompactSummary answers a "summarize": Text is the summary, Node true
// leaves the call to Node (Go cannot make it identically), else Error is
// the call's failure.
type TurnCompactSummary struct {
	ID    string  `json:"id"`
	Text  *string `json:"text,omitempty"`
	Error string  `json:"error,omitempty"`
	Node  bool    `json:"node,omitempty"`
}

// TurnCompactResponse is StepCompactionResult plus the updated state. Kind
// is "none", "need-messages", "summarize" or "compacted" (Messages: the step's new
// AI SDK ModelMessage[]; StaleSignatures: thinking the compaction unbound).
type TurnCompactResponse struct {
	Kind string `json:"kind"`
	// "summarize" (C3): the summary call buildSummarizationRequest's
	// arguments (PreviousSummary nil = none).
	SummaryID         string  `json:"summaryId,omitempty"`
	FormattedMessages string  `json:"formattedMessages,omitempty"`
	PreviousSummary   *string `json:"previousSummary,omitempty"`
	// Source is the transcript uncapped, the gap pass's ("" = FormattedMessages).
	Source          string           `json:"source,omitempty"`
	Messages        json.RawMessage  `json:"messages,omitempty"`
	StaleSignatures []string         `json:"staleSignatures,omitempty"`
	State           TurnCompactState `json:"state"`
}

// TurnCompact runs prepareStep's compaction for one step of a Go turn.
func (c *Client) TurnCompact(ctx context.Context, req TurnCompactRequest) (*TurnCompactResponse, error) {
	var out TurnCompactResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/compact", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// B24: the controls Go serves for the turns it streams (go-turn-bridge.ts).

// TurnToolContextCloseRequest: Reason "stop" or "supersede" (B27). For a
// stop, Settle false is stopGeneration's context phase (abort, registry,
// processes, hooks); Settle true is its row phase and releases the turn,
// after Go's stop broadcasts. "supersede" is stopGeneration(threadId,
// {superseded:true}) at once (both phases, no isGenerating write, no
// broadcast); Node releases the turn when the superseding turn registers.
type TurnToolContextCloseRequest struct {
	TurnID string `json:"turnId"`
	Reason string `json:"reason"`
	Settle bool   `json:"settle,omitempty"`
}

// TurnToolContextCloseResponse: Stopped false = the turn is not live any more
// (Go hands the client's stop to Node); Settled answers a settle call.
type TurnToolContextCloseResponse struct {
	Stopped  bool   `json:"stopped"`
	ThreadID string `json:"threadId,omitempty"`
	Settled  bool   `json:"settled"`
	// Inflight (supersede): the turn's in-flight assistant row, or nil.
	Inflight *string `json:"inflight,omitempty"`
}

// TurnToolContextClose runs a phase of a Go-served stop in Node.
func (c *Client) TurnToolContextClose(ctx context.Context, req TurnToolContextCloseRequest) (*TurnToolContextCloseResponse, error) {
	var out TurnToolContextCloseResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/tool-context/close", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnToolContextOpenResponse: Open = the turn's tool contexts are open.
type TurnToolContextOpenResponse struct {
	Open    bool `json:"open"`
	Aborted bool `json:"aborted,omitempty"`
}

// TurnToolContextOpen reports whether a turn's tool contexts are open.
func (c *Client) TurnToolContextOpen(ctx context.Context, turnID string) (*TurnToolContextOpenResponse, error) {
	var out TurnToolContextOpenResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/tool-context/open", map[string]string{"turnId": turnID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnSteeringAdd is a client's steer for a live Go turn: Type is the frame's
// (steer_generation / generate_response), UserMessage and Metadata its data.
type TurnSteeringAdd struct {
	Type                string          `json:"type"`
	UserMessage         json.RawMessage `json:"userMessage"`
	UserMessageMetadata json.RawMessage `json:"userMessageMetadata,omitempty"`
}

// TurnSteeringAddResponse: Queued false = Node's own handler must run the
// frame (the turn is not live, or Node's path forks / does not fold).
type TurnSteeringAddResponse struct {
	Queued bool   `json:"queued"`
	Reason string `json:"reason,omitempty"`
}

// TurnSteeringAdd queues a steer into a live Go turn (steerActiveGeneration).
func (c *Client) TurnSteeringAdd(ctx context.Context, turnID string, add TurnSteeringAdd) (*TurnSteeringAddResponse, error) {
	var out TurnSteeringAddResponse
	body := struct {
		TurnID string          `json:"turnId"`
		Add    TurnSteeringAdd `json:"add"`
	}{turnID, add}
	if err := c.callJSON(ctx, "/__alma_go/turn/steering", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnNativeRemote is a remote workspace's native file tools: the workspace
// root on the host (POSIX), the remote_hosts id, and the tool kinds Go runs
// there (each one's ALMA_NODE_REMOTE_<KIND> kill switch is off).
type TurnNativeRemote struct {
	Root   string   `json:"root"`
	HostID string   `json:"hostId"`
	Kinds  []string `json:"kinds"`
	// Bash is set when Bash, BashOutput and KillShell are in Kinds: what
	// shellManager spawns ssh with (its cwd, almaScratchDir(), and Node's
	// process.env, which also finds ssh on PATH).
	Bash *TurnNativeRemoteBash `json:"bash,omitempty"`
}

// TurnNativeRemoteBash is goNativeRemoteBashConfig in server.ts.
type TurnNativeRemoteBash struct {
	ScratchDir string            `json:"scratchDir"`
	Env        map[string]string `json:"env"`
}

// TurnFinalizeRequest (turn-finalize) opens finalizeTurn's write window for a
// Go turn: Node answers the ingredients only Node holds and, until
// /turn/finish returns, defers every stop of the thread so it lands as a
// stop after the finish would (the idle reset), never between Go's write and
// Node's broadcasts. ToolCallIDs are the row's unfinished tool parts.
type TurnFinalizeRequest struct {
	TurnID      string   `json:"turnId"`
	ToolCallIDs []string `json:"toolCallIds"`
	// IngredientsOnly (lifecycle slice C): the window is Go's; Node only
	// answers the ingredients (or aborted) and opens no window.
	IngredientsOnly bool `json:"ingredientsOnly,omitempty"`
	// State (G7 step 5, group 3): finish's state, read here by
	// finalizeIngredients (generationRequestedAt and the selections).
	State *TurnFinishState `json:"state,omitempty"`
}

// TurnFinalizeResponse: Aborted = the turn was stopped (Go writes nothing,
// as Node's finish answers aborted). PerfOffsetMs and GenerationRequestedAt
// are finalizeTurn's timing base; Selections the postGenMetadata keys Node
// owns (autoSelectedTools, autoSelectedSkills, autoSelectedSkillNames,
// usedMemories, in that order); SideChannel getSideChannelToolResult per id.
type TurnFinalizeResponse struct {
	Aborted               bool            `json:"aborted,omitempty"`
	PerfOffsetMs          *float64        `json:"perfOffsetMs,omitempty"`
	GenerationRequestedAt *float64        `json:"generationRequestedAt,omitempty"`
	Selections            json.RawMessage `json:"selections,omitempty"`
	SideChannel           json.RawMessage `json:"sideChannel,omitempty"`
}

// TurnFinalize opens the finalize window (see TurnFinalizeRequest).
func (c *Client) TurnFinalize(ctx context.Context, req TurnFinalizeRequest) (*TurnFinalizeResponse, error) {
	if req.ToolCallIDs == nil {
		req.ToolCallIDs = []string{}
	}
	var out TurnFinalizeResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/finalize", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TurnFinalizeByGo (turn-finalize): Go ran finalizeTurn's read, settle and
// write; Written = it wrote the row (finalizeTurn's updatedMessage), which
// Node reads back for message_updated.
type TurnFinalizeByGo struct {
	Written bool `json:"written"`
}

// TurnContextsWire is what prepareTurnRequest's turn-context block works
// from: the user message ids (normalizedUserIds) and the fresh context.
type TurnContextsWire struct {
	UserIDs    []string `json:"userIds"`
	Memory     string   `json:"memory"`
	Dynamic    string   `json:"dynamic"`
	FileMemory string   `json:"fileMemory"`
	// Once are the blocks the current message carries only when the history
	// does not (turnContext.ts newOnceBlocks).
	Once []string `json:"once"`
}

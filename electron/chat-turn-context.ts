/**
 * The seams of one chat turn (`APIServer.generateChatResponse`).
 *
 * A turn used to be one ~6.6k-line function whose phases shared state through
 * closure variables. Stage B1 of moving generation to Go (server-go/PLAN.md,
 * "Design decision: how generation moves" and "B1 result") cuts it into
 *
 *   prepareTurn         once per call: admission, user-message persist, history
 *                       load, workspace, generation registration + the first
 *                       `thread_generating: true` broadcast        -> TurnContext
 *   prepareTurnRequest  once per attempt: model/provider resolution, tool/skill/
 *                       memory analysis, system prompt, pre-send compaction,
 *                       model messages, provider options, model instance
 *                                                                  -> PreparedTurnRequest
 *   streamTurn          once per attempt: the streamText loop (watchdogs, steering,
 *                       AttemptCompletion / auto-continue / ACP-denial continuations,
 *                       throttled row writes, deltas, tracing)     -> StreamTurnOutcome
 *   finalizeTurn        success path: fix-ups + metadata write, usage, notifications,
 *                       memories/suggestions/skills, the `thread_generating: false`
 *   finalizeTurnError   failure path of one attempt (rethrows what the retry loop handles)
 *
 * with the retry policy (empty stream, retryable errors, token-limit compaction)
 * and the late-steering / safety-net `finally` staying in generateChatResponse.
 *
 * Everything that used to be a closure variable read or written on both sides of a
 * seam now lives on one of the objects below, so each phase's inputs are explicit.
 * Values that are fixed once a phase returns cross as plain fields; values that are
 * still written afterwards are mutable fields of the SAME object (never copies), so
 * every writer and reader keeps seeing one binding exactly as the closures did.
 */
/* eslint-disable @typescript-eslint/no-explicit-any -- tool sets and provider options are `any`-typed in server.ts */
import type { AutoSelectionStats } from './auto-selection-stats';
import type { LanguageModel, LanguageModelUsage, ModelMessage, SystemModelMessage, UIMessage } from 'ai';
import type { WebSocket } from 'ws';
import type { resolveAutoCompactSettings } from '../shared/lib/autoCompactDefaults';
import type { CompletionRecovery } from './completionRecovery';
import type { LiveTurnCompaction } from './context-compactor';
import type { Provider } from './database-sqlite';
import type { FrontAppContext, TraversalResult } from './services/focusedWindowProbe';
import type { TurnMaxOutputTokensRequest } from './turn-max-output-tokens';
import type { TurnAttemptCompletionRequest } from './turn-attempt-completion';
import type { TurnHistoryWire } from './turn-history';

/** go-bridge(turnsystemtail), request build R5: the sections at the end of a turn's system prompt. */
export interface TurnSystemTail {
    /** The activity recorder's capability hint (the store exists, the recorder is not switched off). */
    activity: boolean;
    /** The QuickChat Hummingbird guidance. */
    quickChat: boolean;
}
import type { TurnProviderOptionsRequest } from './turn-provider-options';
import type { TurnCompactDecideInput } from './turn-compact-decide';

/**
 * go-bridge(turnpresend), request build R7a: what Go's runner needs for a
 * turn's pre-send compaction (turns/presend.go's presendWire): the decision's
 * input but its messages (historyInGo's), the summary model as
 * goCompactTurnStart hands it to Go, the archive, and the model string the
 * isGenerating write records.
 */
export interface TurnPresendWire {
    decide: Omit<TurnCompactDecideInput, 'messages'>;
    summary: Record<string, unknown>;
    archive: { root: string; enabled: boolean };
    model: string;
}

/** The options of one `generateChatResponse` call. */
/** G7 4.3 step 2: a user row Go's entry wrote; `taken` once prepareTurn adopts it. */
// holdMs (contract tests only): the test hold of the row, slept when prepareTurn takes it.
export type GoEnteredRow = {
    saved: { id: string; broadcast: boolean; timeClues?: Promise<unknown> };
    taken: boolean;
    holdMs?: number;
    /** G7 part 6: the turn clock Go's entry stamped; the send's first prepare adopts it (and clears it). */
    turnStartedAtMs?: number;
};

export interface GenerateChatResponseOptions {
    retryOfMessageId?: string | null;
    replaceMessageId?: string | null;
    /** Regenerate from the end of the conversation (no message named); supersedes a live turn */
    regenerate?: boolean;
    toolKeys?: string[];
    reasoningEffort?: 'off' | 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'ultra' | 'persistent';
    /** Fast mode for this turn; undefined = the thread's setting */
    fastMode?: boolean;
    enabledMCPServerIds?: string[];
    sourceClient?: WebSocket;
    /**
     * go-bridge(turns) B25: the turn was begun by GoTurnBridge for a frame on the
     * Go server's bridge socket (`sourceClient`), ALMA_GO_TURNS=1. Its new rows
     * (the user row, an edit's or a retry's replacement, the assistant row's
     * first write) are inserted by the Go server in one transaction
     * (server-go/internal/msgtree); Node keeps every side effect around them.
     */
    goRowWrites?: boolean;
    /**
     * go-bridge(turns) B27: the Go server already stopped the live Go turn this
     * retry / edit / regenerate supersedes (tool-context/close supersede);
     * `inflight` is that turn's in-flight assistant row (regenerateRetryTarget).
     */
    goSuperseded?: { turnId: string; inflight: string | null };
    /**
     * Lifecycle endgame F1: the generation id the Go server reserved for this
     * send's turn (server-go/internal/genreg/create.go). prepareTurn gives its
     * new controller this id (assignGenerationId), so the set reaches Go as
     * gen create.
     */
    goGid?: number;
    /**
     * G7 4.3 step 2: the user row the Go server's entry already wrote for this
     * claimed send (server-go/internal/threads/entry.go), taken once by
     * goUserSave as its S4a answer — never saved again.
     */
    goEntered?: GoEnteredRow;
    source?: string;
    /** The bot a Bot Room / Team channel turn speaks as (Go's StartBotTurn). */
    botId?: string;
    /** The Bot Room the turn belongs to. */
    roomThreadId?: string;
    noTools?: boolean;
    /** A side question (readOnlyTurn.ts): only the reading tools. */
    readOnly?: boolean;
    ephemeralModel?: boolean;
    /** The model stands in for the chat's own on this turn: the chat keeps its own. */
    standInModel?: boolean;
    userMessageMetadata?: Record<string, unknown>;
    // Ephemeral context from channel bridges (platformHint, groupChatContext, etc.)
    // Injected only into the current AI request, NOT stored in DB, to prevent
    // context snowballing that causes Request Entity Too Large errors.
    ephemeralContext?: string;
    // QuickChat sets this so we can inject a fresh "what's on screen right now"
    // block (Hummingbird-style) into the current message only.
    fromQuickChat?: boolean;
    // Pre-warmed context captured by the renderer BEFORE QuickChat
    // stole focus. When present, we use this directly and skip the
    // server-side probe: the window
    // knows what was frontmost before it appeared; we trust it.
    hummingbirdContext?: {
        frontApp: FrontAppContext | null;
        traversal: TraversalResult | null;
    };
}

/** `[PERF]` phase clock of one call (reset at the start of each attempt). */
export interface TurnPerf {
    readonly genStart: number;
    phaseMark: number;
}

/**
 * Per-call state: lives across retry attempts.
 *
 * Mutable after prepareTurn (and who writes it):
 * - `messages`: the UI history the request is built from. Rewritten by the retry
 *   loop (refreshMessagesForRetry: resume / compaction rebase; token-limit
 *   recovery: compacted view).
 * - `abortController`: replaced by the retryable-error backoff path so Stop reaches
 *   the next attempt; read by every phase.
 * - `capturedStreamError`: the provider error captured by streamText's onError
 *   (readUIMessageStream rethrows a simplified one). Reset per attempt; written by
 *   stream callbacks, the AttemptCompletion / auto-continue / ACP paths, and the
 *   token-limit recovery; read by finalize and the error path.
 * - `hasAttemptedTokenLimitCompaction`: token-limit recovery latch (retry loop).
 * - `systemPromptForRecovery`: the last built system prompt (prepareTurnRequest),
 *   read by token-limit recovery.
 * - `thinkingDisabledForGeneration` / `lastSentModelMessages`: thinking-block
 *   binding (written in streamTurn's request options, read by the rejection check).
 *
 * Fixed once prepareTurn returns: `savedUserMessageId`, `workspacePath`,
 * `workspaceHostId`, `snapshotPromise`.
 */
export interface TurnContext {
    readonly threadId: string;
    readonly model: string;
    /** The call's options after prepareTurn's rewrites (captured interactive settings, regenerate target, ...). */
    readonly opts: GenerateChatResponseOptions | undefined;
    readonly perf: TurnPerf;
    /** Logs a `[PERF]` line for the phase since the previous mark. */
    readonly perfPhase: (label: string) => void;
    /** Re-reads the thread before a retry (resume / compaction rebase); rewrites `messages`. */
    readonly refreshMessagesForRetry: (opts: { onlyIfCompacted: boolean }) => { added: number; rebased: boolean; progressed: boolean };
    /** Classifies a stale-thinking-block rejection (bounded to two retries per call). */
    readonly thinkingBindingRejectionError: (error: unknown) => Error | null;
    savedUserMessageId: string | undefined;
    /** G7 4.3 step 3 part 3: the send carried a user message (Go's savedUserMessageId is null without one). */
    withUserMessage?: boolean;
    messages: UIMessage[];
    /** Messages before ephemeralContext / QuickChat screen context injection, used for pre-turn tool/skill/memory analysis. */
    analysisMessages?: UIMessage[];
    abortController: AbortController;
    workspacePath: string | null;
    workspaceHostId: string | null;
    snapshotPromise: Promise<void> | null;
    capturedStreamError: unknown;
    hasAttemptedTokenLimitCompaction: boolean;
    systemPromptForRecovery: string;
    thinkingDisabledForGeneration: boolean;
    lastSentModelMessages: ModelMessage[] | undefined;
    /** True while a `generation_retry` status has been broadcast and not yet cleared by output. */
    retryStatusShown?: boolean;
    /** G7c: why `messages` is no longer what a database read builds (a retry's fold, a token-limit compaction). */
    goPrepareEdited?: string;
    /** How this attempt's tool and skill picks went (metadata.autoSelection, auto-selection-stats.ts). */
    autoSelection?: AutoSelectionStats;
}

/**
 * Per-attempt state (one executeGeneration run), shared by prepareTurnRequest,
 * streamTurn, finalizeTurn and finalizeTurnError.
 * - `sentImages`: whether a request of this attempt carried inline images
 *   (prepare sets it, a mid-turn rebuild in stream re-sets it; the image-rejection
 *   check reads it).
 * - `messageStorageId`: the in-flight assistant row (`threadId--uiMessageId`).
 *   Set when streaming starts; ACP denial / steering continuations move it to a
 *   new row; finalize and the error path read it.
 * - `retryReplacementStorageId`: the row a retry replaces (error path discards it
 *   on an empty stream).
 * - `activeProviderId`: for the error path's provider-specific messaging.
 */
export interface TurnAttempt {
    sentImages: boolean;
    /** The turn's model is not confirmed to see images (vision undefined), so any it was sent went on trust. */
    imagesUnconfirmed?: boolean;
    messageStorageId: string | undefined;
    /** The rows this attempt wrote before steering messages moved it on to `messageStorageId`, oldest first. */
    earlierBubbleIds?: string[];
    retryReplacementStorageId: string | null;
    activeProviderId: string | undefined;
    /**
     * Captured in finalizeTurnError BEFORE fixMessageStuckToolStates mutates
     * input-streaming parts into output-error: true when this attempt's row has
     * no executed/finished tool steps or generated files and may be discarded
     * if the retry shell decides to retry (never on give-up or user stop).
     */
    discardablePartialOnRetry?: boolean;
    /**
     * Captured in finalizeTurnError BEFORE fixMessageStuckToolStates: whether
     * this attempt's row already had a completed tool step (`output-available`
     * or `output-error`), so a stuck tool rewritten by cleanup is never
     * mistaken for retry progress.
     */
    hadFinishedToolStep?: boolean;
    /**
     * go-bridge(turns) B102: the attempt the Go server streams (go-turn-bridge
     * begin). An ACP provider's prepare then leaves the agent to Go (`acp`);
     * Node's own retries are fresh attempts and run the agent here.
     */
    goDriven?: boolean;
}

/** Where the attempt's assistant row goes in the message tree. */
export interface TurnInsertOptions {
    parentId?: string | null;
    slotId?: string | null;
    depth?: number | null;
    appendToActivePath?: boolean;
    replaceAtMessageId?: string;
}

/**
 * What prepareTurnRequest hands streamTurn / finalizeTurn for one attempt.
 *
 * Serializable (B2: `/__alma_go/turn/prepare` can return these as JSON): ids, the
 * system prompt, model messages, tool keys / active tool names, skill ids, memory
 * ids, compaction settings and window, insert options, reasoning / service-tier
 * flags, provider options (plain JSON), timings and booleans.
 *
 * Process-local (B2 must re-create or replace them on the Go side):
 * - `selectedTools`: AI SDK tool objects with `execute` closures -> Go gets the JSON
 *   schemas and calls back `/__alma_go/turn/tool` to run one.
 * - `aiModel` / `summaryAiModel`: AI SDK model instances -> Go builds its own client
 *   from provider + model id (server-go/ai).
 * - `completionRecovery`: Gemini AttemptCompletion state machine (stream-local).
 * - `sanitizeStatelessResponseMessages`: closure over the provider's stateless
 *   response keys (strips unpersisted response item ids before a resend).
 * - `provider`: the provider row (contains credentials).
 *
 * All fields are final when prepareTurnRequest returns except `initialActiveTools`,
 * `insertOptions` and `hasCalledOtherToolsInSession`, which streamTurn keeps as its
 * own locals and rewrites (ToolSearch activation, continuation rows, AttemptCompletion).
 */
export interface PreparedTurnRequest {
    providerId: string;
    modelId: string;
    provider: Provider | null;
    /** The SDK family the request is built for (plugin SDK type, or the provider type with format overrides). */
    effectiveProviderType: string;
    effectiveToolKeys: string[];
    selectedTools: Record<string, any> | undefined;
    initialActiveTools: string[] | undefined;
    usedMemories: Array<{ id: string; content: string }>;
    systemPrompt: string;
    effectiveSkillIds: string[];
    /** The skills Skill may load this turn (ids), or null for any enabled one (turnSkillAllow). */
    skillAllow?: string[] | null;
    turnStartedAtMs: number;
    autoCompactSettings: ReturnType<typeof resolveAutoCompactSettings>;
    contextWindow: number | undefined;
    summaryAiModel: LanguageModel | undefined;
    /** go-bridge(compaction) C3: summaryAiModel is the turn's DB-provider model (getAIModel, same provider and model). */
    summaryIsTurnModel?: boolean;
    /** go-bridge(turns) B101: an aihubmix model goes over Responses (getAIModel's useResponsesApi); set by goTurnStreamBlocker. */
    aihubmixResponses?: boolean;
    /** go-bridge(turns) b3: getAIModel wraps the model in hermesToolMiddleware (tools, no native function calling); set by goTurnStreamBlocker. */
    hermesToolMiddleware?: boolean;
    /** UI history the request was built from (after pre-send compaction); mid-turn compaction marks rows of it. */
    uiMessagesForCompaction: UIMessage[];
    turnVisionInput: boolean | undefined;
    modelMessages: ModelMessage[];
    insertOptions: TurnInsertOptions;
    modelSupportsReasoning: boolean;
    modelServiceTiers: string[] | undefined;
    providerOptions: Record<string, any>;
    usesNativeContextManagement: boolean;
    useWireSafeBinaryCompactionEstimate: boolean;
    /** The output limit prepare resolved for auto-compaction (a Go turn's local step gate reads it). */
    compactOutputLimit?: number;
    /** The fixed overhead (system prompt + active tools) prepare remembered for the thread (a Go turn's step decision starts from it). */
    fixedOverheadAtPrepare?: number;
    sanitizeStatelessResponseMessages: (messages: ModelMessage[]) => ModelMessage[];
    systemWithCache: SystemModelMessage[];
    /** go-bridge(turnpromptcache): prepare left the cache markers (modelMessages, systemWithCache) to Go. */
    promptCacheInGo?: boolean;
    /** go-bridge(turnthoughtsig): prepare left a Gemini image model's thought signatures to Go. */
    thoughtSignaturesInGo?: boolean;
    /**
     * go-bridge(turncontexts), request build R1: prepare left the turn contexts
     * (turnContext.ts placeTurnContexts + the save) to Go: the user message ids
     * and the fresh context it would have placed.
     */
    turnContextsInGo?: { userIds: string[]; memory: string; dynamic: string; fileMemory: string; once: string[] };
    /**
     * go-bridge(turnmaxout), request build R2: prepare left maxOutputTokens
     * to Go's runner (turn-max-output-tokens.ts's inputs); maxOutputTokens is
     * undefined until then.
     */
    maxOutputTokensInGo?: TurnMaxOutputTokensRequest;
    /** What a plugin's chat.params.transform set; such a turn streams in Node. */
    samplingParams?: { temperature?: number; topP?: number; topK?: number };
    /**
     * go-bridge(turnprovideropts), request build R3: prepare left the provider
     * options, the effort and the stateless strip of modelMessages to Go's
     * runner (turn-provider-options.ts's inputs); providerOptions is `{}`.
     */
    providerOptionsInGo?: TurnProviderOptionsRequest;
    /**
     * go-bridge(turnhistory), request build R4: prepare left the history
     * conversion to Go's runner (turn-history.ts's bridge body);
     * modelMessages is `[]` until then. convertHistoryInNode is prepare's own
     * conversion (Node streaming the prepare, or Go's fallback).
     */
    historyInGo?: TurnHistoryWire;
    /** G7c: the prepareId of this prepare's turn_prompt frame, and what Node changed in the messages after Go built them ('' for nothing). */
    goPrepare?: { id: string; edited: string };
    /** G7 step 4.2i: the uiMessageId Go minted for beginStream. */
    goStreamUiMessageId?: string;
    /** G7 4.3 step 3 part 3: the turnId Go minted for the begin (taken once). */
    goTurnId?: string;
    convertHistoryInNode?: () => Promise<ModelMessage[]>;
    /**
     * go-bridge(turnpresend), request build R7a: prepare left its pre-send
     * compaction (the decision, the compaction, its persist and their
     * broadcasts, then the thread's isGenerating/model write) to Go's runner;
     * the messages are historyInGo's. runPresendInNode runs prepare's own
     * (Node streaming the prepare, or Go handing it back) and answers what
     * changed; applyPresendFromGo takes the state Go's run left (its trace).
     * Both clear presendInGo and refresh uiMessagesForCompaction,
     * insertOptions and the deferred turn contexts' user ids in place.
     */
    presendInGo?: TurnPresendWire;
    runPresendInNode?: (into: PreparedTurnRequest) => Promise<{ messages?: UIMessage[]; signatures: string[] }>;
    applyPresendFromGo?: (into: PreparedTurnRequest, state: Record<string, unknown>) => void;
    /** go-bridge(turnpresend): Go's persist of the compaction, pushed (its post-commit work and broadcasts). */
    presendPersistCall?: (body: Record<string, unknown>) => Promise<void>;
    /**
     * go-bridge(turnsystemtail), request build R5: prepare left the system
     * prompt's tail to Go's runner — `systemPrompt` stops before it.
     */
    systemTailInGo?: TurnSystemTail;
    /**
     * go-bridge(turntoolcatalog), request build R6: prepare left Gemini's
     * AttemptCompletion decision (and the tool's place in initialActiveTools)
     * to Go's runner; `isGeminiTextModel` is false until it is made.
     */
    attemptCompletionInGo?: TurnAttemptCompletionRequest;
    isGeminiTextModel: boolean;
    completionRecovery: CompletionRecovery;
    hasCalledOtherToolsInSession: boolean;
    aiModel: LanguageModel;
    /**
     * go-bridge(turnaimodel): a Go-driven prepare left getAIModel to Go —
     * `aiModel` is unset and useWireSafeBinaryCompactionEstimate is the
     * runner's; resolveAiModel builds Node's model (once) if it needs it.
     */
    aiModelInGo?: boolean;
    resolveAiModel?: () => Promise<LanguageModel>;
    /** performance.now() just before the first request (time-to-first-token base). */
    generationRequestedAt: number;
    isAcpProvider: boolean;
    maxOutputTokens: number | undefined;
    /** go-bridge(turns) B6: getAIModel's openrouter parallelToolCalls:false (Go builds its own model). */
    disableParallelToolCalls?: boolean;
    /**
     * go-bridge(turns) B102: a Go-driven ACP attempt's agent: the session
     * config getAIModel would have spawned it with. `aiModel` is then unset —
     * the agent runs in the Go server.
     */
    acp?: { config: Record<string, unknown>; acpCommand?: string; source?: string; reasoningEffort?: string; fastMode?: boolean };
    /**
     * go-bridge(turns) B103: a plugin provider's SDK config for a Go-driven
     * attempt (Go builds the model; `fetch`: the plugin's own fetch runs here,
     * through /__alma_go/plugin-fetch).
     */
    plugin?: { sdkType: string; apiKey?: string; baseURL?: string; headers?: Record<string, string>; useResponsesAPI?: boolean; fetch: boolean };
}

/** Per-generation tool-call timing (keyed by toolCallId). */
export type ToolCallTimingTracker = {
    startTimes: Map<string, number>;
    startTimestamps: Map<string, number>; // Wall-clock timestamps for persistence across reconnects
    durations: Map<string, number>;
};

/**
 * What the stream loop hands finalizeTurn once it has settled on a final response
 * (the values are final: the stream has ended and nothing writes them afterwards).
 * Everything here is plain data B2's Go stream can report back, except that
 * `liveCompaction` and `allSteps` are AI SDK shaped (JSON-serializable).
 */
export interface StreamTurnOutcome {
    /** The assistant row streamed into last (`threadId--uiMessageId`; attempt.messageStorageId at stream end). */
    messageStorageId: string;
    /** The assistant bubble streamed into last (continuations may have moved it). */
    uiMessageId: string;
    /** A mid-turn compaction that could only be applied to this turn's own bubble; persisted at turn end. */
    liveCompaction: LiveTurnCompaction | null;
    toolTimingTracker: ToolCallTimingTracker;
    firstTokenTimestamp: number | null;
    lastStreamTimestamp: number | null;
    /** Body of the notification tag the stream stripped from the reply (background-turn notification). */
    almaNotificationOverview: string | undefined;
    totalUsage: LanguageModelUsage | undefined;
    allSteps: any[];
    /** Highest per-step 1s sliding-window output tok/s calibrated by outputTokens. */
    peakTokensPerSecond?: number;
    /** Anthropic cache-creation tokens from provider metadata. */
    cacheWriteInputTokens: number | undefined;
    /**
     * The tools the turn ended with active, for metadata.loadedTools (auto
     * tool selection only; activeToolSet.ts turnLoadedTools). A Go turn
     * reports its own.
     */
    loadedTools?: string[];
    /** go-bridge(turn-finish): a Go turn writes its own usage_records row after finalize (server-go/internal/turns/usagerecord.go). */
    usageRecordByGo?: boolean;
    /** go-bridge(turn-finish): the Go turn reports its end to the Go thread archiver itself. */
    archiveByGo?: boolean;
    /**
     * G5a: the Go turn schedules finalizeTurn's completion-pass title itself
     * (server-go/internal/turns/title.go). finalizeTurn sets `due` instead of
     * scheduling it when Node has no title hand-off of the thread in flight.
     */
    titleByGo?: { due: boolean };
    /**
     * G5c: finalizeTurn's after-turn pipelines the Go turn runs itself
     * (server-go/internal/afterturn): `offered` is what Go said it runs;
     * finalizeTurn pushes a step on `due` where it would have started it, and
     * the finish answers `afterTurn` with them and the message they belong to.
     */
    afterTurnByGo?: { offered: string[]; due: string[]; messageId?: string };
    /**
     * go-bridge(turn-trace): the Go turn finalized its own trace op
     * (server-go/internal/turns/trace.go) and computed turnEndReason (the last
     * step's rawFinishReason, else the trace's live reason; turnEndReasonTraced
     * when it came from the trace).
     */
    traceByGo?: boolean;
    turnEndReason?: string;
    turnEndReasonTraced?: boolean;
    /**
     * go-bridge(turn-finalize): the Go turn ran finalizeTurn's read, settle and
     * row update itself (server-go/internal/turns/finalize.go); `written` = it
     * wrote the row, which finalizeTurn reads back for message_updated.
     */
    finalizeByGo?: { written: boolean };
    /**
     * Lifecycle slice D2: the Go turn writes the end state (isGenerating:false
     * and the bare `thread_generating:false`) itself. finalizeTurn still makes
     * the takeover check and Node's in-memory cleanup in its tick, and sets
     * `deferred` instead of writing; the finish holds the thread's stops and
     * new turns until Go's /turn/end-state.
     */
    endStateByGo?: {
        deferred: boolean;
        /**
         * Lifecycle endgame F3: Go deletes the generation at its end state
         * (its gen delete frame); finalizeTurn leaves a Go-minted controller
         * in activeGenerations for it and sets `genLeft`.
         */
        genDelete?: boolean;
        genLeft?: boolean;
    };
    /**
     * Lifecycle slice D3 (with endStateByGo only): the Go turn broadcasts the
     * completion — generation_completed before its end state, the turn-end
     * context usage after it. finalizeTurn builds the payloads (they read
     * Node-only state) and leaves them here instead of broadcasting.
     */
    completedByGo?: TurnCompletionByGo;
}

/** Lifecycle slice D3: the turn-end context usage (context_usage_update, and context_overflow_detected when the answer overflowed). */
export interface TurnContextUsage {
    update: Record<string, unknown>;
    overflow?: Record<string, unknown>;
}

/** Lifecycle slice D3: what finalizeTurn left for the Go turn to broadcast, and Node's own broadcasts of it. */
export interface TurnCompletionByGo {
    /**
     * Go writes only the end state (D3 off): Node broadcasts the completion
     * in finalizeTurn as before, and only the context usage waits — for
     * after Go's end state, where Node's async lookup put it.
     */
    usageOnly?: boolean;
    /** generation_completed's payload (unset: none is owed — a captured error or an abort). */
    completed?: Record<string, unknown>;
    /** The turn-end context usage, once the model's capabilities resolve (null: none). */
    contextUsage?: Promise<TurnContextUsage | null>;
    /** Node's broadcast of `completed`, when Go did not make it. */
    emitCompleted?: () => void;
    /** Node's broadcast of the context usage, when Go did not make it. */
    emitContextUsage?: (usage: TurnContextUsage) => void;
}

/**
 * Lifecycle slice D4: finalizeTurnError's terminal end for a Go turn. Where
 * the turn still owns its thread, finalizeTurnError makes Node's in-memory
 * cleanup and leaves the end state and generation_error (built here) to Go,
 * which broadcasts them in that order.
 */
export interface TurnErrorEndByGo {
    deferred: boolean;
    /** Lifecycle endgame F3: as endStateByGo's genDelete / genLeft. */
    genDelete?: boolean;
    genLeft?: boolean;
    /** generation_error's payload (unset: an abort, which broadcasts none). */
    generationError?: Record<string, unknown>;
    /** Node's broadcast of generationError, for what Go did not send. */
    emitGenerationError?: () => void;
}

/**
 * go-bridge(turns) B6: streamTurn's mid-turn compaction state, shared by the
 * Node stream loop and a Go-driven turn (POST /__alma_go/turn/compact).
 * prepareStepCompaction mutates it in place.
 */
export interface StepCompactionState {
    /** Step number of the last prepareStep compaction (-Infinity: none yet this call). */
    lastCompactionStep: number;
    /** A compaction this call grants the stop condition one extra step. */
    allowOneExtraStep: boolean;
    /** An earlier compaction this turn already rewrote the model list. */
    rewroteModelList: boolean;
    liveCompaction: LiveTurnCompaction | null;
    /** Steps the bubble accumulated in earlier streamText calls of this turn. */
    turnStepsBeforeThisCall: number;
    streamCallIndex: number;
    /** Verify post-compaction usage on the next measured step; suspend if still >= threshold. */
    verifyAfterCompaction?: boolean;
    /** Mid-turn auto-compaction suspended for this turn after failure or non-convergence. */
    suspended?: boolean;
    /** Token baseline at which mid-turn auto-compaction was suspended (used to re-arm on growth). */
    suspendedAtTokens?: number;
}

/** What prepareStep knows when it considers compacting. */
export interface StepCompactionInput {
    stepNumber: number;
    /** `steps.length` of this streamText call. */
    stepCount: number;
    /** The previous step's usage (undefined/zero input: priced from the messages). */
    usage: { inputTokens?: number; outputTokens?: number; inputTokenDetails?: { cacheReadTokens?: number } } | undefined;
    /** The previous step's tool-role response messages. */
    lastStepToolMessages: ModelMessage[];
    /**
     * The messages this step would be sent with. A Go turn omits them when the
     * previous usage is known; the answer is then `need-messages` exactly when
     * compaction triggers, and Go asks again with them (`quiet`).
     */
    messages?: ModelMessage[];
    /** The active tool names (undefined: all of selectedTools). */
    activeToolNames: string[] | undefined;
    /** A repeated ask (Go's second phase): skip the per-step measurement log. */
    quiet?: boolean;
    /** With `quiet`: remember the fixed overhead anyway (a Go turn decided the step and its overhead moved). */
    rememberOverhead?: boolean;
}

export type StepCompactionResult =
    | { kind: 'none' }
    | { kind: 'need-messages' }
    /** `staleSignatures`: thinking signatures the compaction invalidated. */
    | { kind: 'compacted'; messages: ModelMessage[]; staleSignatures: string[] };

/**
 * A turn the Go bridge started (prepareTurn ran, maybe prepareTurnRequest too)
 * and hands back to Node's own retry shell (B2: `/__alma_go/turn/prepare`
 * answering `{kind:'node', adopted:true}`, or `/turn/finish` with an error the
 * retry loop handles). generateChatResponse then skips prepareTurn and resumes
 * the first attempt where the bridge left it:
 * - `prepared`: prepareTurnRequest's result (null = the image shortcut ran) —
 *   the attempt goes straight to streamTurn;
 * - `error`: prepareTurnRequest threw — the attempt's error path runs;
 * - `thrown`: finalizeTurnError already ran and rethrew — the retry loop
 *   handles it as it would its own attempt's rethrow.
 */
export interface AdoptedTurn {
    turn: TurnContext;
    attempt: TurnAttempt;
    first: { prepared: PreparedTurnRequest | null } | { error: unknown } | { thrown: unknown };
    /**
     * Lifecycle slice D1: the retry shell's counts so far, when Go ran the
     * turn's earlier retries (the empty-stream count and the retry budget's
     * streak and total): the shell goes on from them.
     */
    retry?: AdoptedRetryState;
}

/** Lifecycle slice D1: the retry shell's counts a Go-retried turn carries. */
export interface AdoptedRetryState {
    emptyStreamRetryCount: number;
    /** GenerationRetryBudget's consecutive failures. */
    consecutive: number;
    /** GenerationRetryBudget's failures this turn. */
    total: number;
}

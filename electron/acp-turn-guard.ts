/**
 * Stop means stop: carrying an abort through to the ACP agent.
 *
 * acp-ai-provider's doStream ignores `options.abortSignal`. When the AI SDK
 * aborts, it cancels the stream, whose `cancel()` calls the model's
 * `cleanup()` — a no-op under `persistSession: true`. So a Stop in Alma
 * showed "Stopped" while the agent's prompt turn kept running: codex went on
 * for ~30 minutes issuing `alma herdr answer/send` (Discord: jplay0647).
 *
 * This wraps the language model so that:
 *   - an abort sends ACP `session/cancel` for the in-flight prompt;
 *   - if the agent has not ended that prompt within a grace period, the
 *     owner is told (`onCancelIgnored`) and kills the agent;
 *   - the owner learns when a prompt starts and settles, which is what the
 *     idle reaper in acp-session-manager keys on.
 *
 * Prompts are observed by patching `connection.prompt`; the connection is
 * created lazily by `connectClient()`, so the wrapper connects first (the
 * library's own doStream does the same, and `connectClient` is idempotent).
 */

import { acpCompactPrompt } from './acp-compact-guard';
import { type AcpModelUsage, acpContextUsed, acpPromptUsage, acpUsageIsEmpty, withContextUsed } from './acp-usage';

export interface AcpTurnHooks {
    onPromptStart?: () => void;
    onPromptSettled?: () => void;
    /**
     * Stop was pressed on a prompt in flight (session/cancel just went out).
     * session/cancel ends the agent's turn but not the command it is running,
     * so the owner kills that (acp-turn-processes.ts).
     */
    onCancel?: () => void;
    /** The agent did not end the prompt within the grace after session/cancel. */
    onCancelIgnored?: () => void;
    /**
     * Asked as a prompt goes out: end the turn at the agent's reply rather
     * than when its background tasks drain (see endAtReply below).
     */
    endAtReply?: () => boolean;
    /**
     * Asked as a prompt goes out: send `/compact` first, as the agent's
     * context has passed the window the user set (acp-compact-guard.ts).
     * A string is the command to send (`/compress`); true is `/compact`.
     */
    compactFirst?: () => boolean | string | undefined;
    log?: (message: string) => void;
}

export interface AcpTurnGuardOptions {
    /** How long the agent gets to end a cancelled prompt before onCancelIgnored. */
    cancelGraceMs?: number;
}

interface AcpConnectionLike {
    prompt: (params: { sessionId?: string | null; [key: string]: unknown }) => Promise<unknown>;
    cancel?: (params: { sessionId: string }) => Promise<void> | void;
}

interface AcpModelLike {
    doStream: (options: { abortSignal?: AbortSignal; [key: string]: unknown }) => Promise<unknown>;
    connectClient?: () => Promise<void>;
    connection?: AcpConnectionLike | null;
}

interface InflightPrompt {
    promise: Promise<unknown>;
    connection: AcpConnectionLike;
    sessionId: string | null | undefined;
    settled: boolean;
    steerCancelled?: boolean;
    /** Stop was pressed: a prompt still to follow /compact is not sent. */
    cancelled?: boolean;
    /** The /compact sent before the prompt is running; its reply is not the turn's. */
    compacting?: boolean;
    detachAbort?: () => void;
    /** Where this prompt's usage goes (null: no doStream asked for it). */
    usageSlot: UsageSlot | null;
    /** Ends the turn at the agent's reply (null: it waits for the agent). */
    endAtReply: (() => void) | null;
}

interface GuardState {
    hooks: AcpTurnHooks;
    graceMs: number;
    inflight: InflightPrompt | null;
    /** Abort wiring of the doStream that is about to call prompt(). */
    pending: { signal: AbortSignal } | null;
    /** Where the doStream that is about to call prompt() wants its usage. */
    pendingUsage: UsageSlot | null;
    /** Latest matching `usage_update.used` from the most recent doStream turn. */
    turnContextUsed?: number;
}

interface UsageSlot {
    usage?: AcpModelUsage;
    /** The agent's latest `usage_update.used` during the prompt. */
    contextUsed?: number;
}

const GUARD = Symbol.for('alma.acpTurnGuard');
const PATCHED = Symbol.for('alma.acpTurnGuard.prompt');

export const DEFAULT_CANCEL_GRACE_MS = 10_000;

/**
 * How long after its reply a turn may still end by itself. A turn with no
 * background task ends at its reply; one the agent holds for its tasks does not.
 */
export const REPLY_END_GRACE_MS = 2_000;

/**
 * Claude Code (acp-extension-claude) holds a prompt open after the reply
 * until every background task the turn started has finished, and each
 * task's notice wakes the model inside that prompt. A Monitor or a long
 * `sleep` kept a personal run "running" for hours, the model answering
 * every notice with "this is an old timer notice, nothing new" (Discord:
 * Kotori0629). The reply is the turn's `result`, the one usage_update with
 * a cost that is not a task-notification follow-up's.
 */
function isReplyUsageUpdate(update: unknown): boolean {
    const u = update as { sessionUpdate?: unknown; cost?: unknown; _meta?: Record<string, unknown> } | null | undefined;
    if (!u || u.sessionUpdate !== 'usage_update' || !u.cost || typeof u.cost !== 'object') return false;
    const origin = u._meta?.['_claude/origin'] as { kind?: unknown } | undefined;
    return origin?.kind !== 'task-notification';
}

function stateOf(model: unknown): GuardState | undefined {
    return (model as Record<symbol, GuardState> | null)?.[GUARD];
}

/** True while the model has a prompt turn the agent has not ended. */
export function hasInflightAcpPrompt(model: unknown): boolean {
    const s = stateOf(model);
    return !!s?.inflight && !s.inflight.settled;
}

/**
 * Send ACP `session/cancel` for the model's in-flight prompt and arm the
 * grace timer. Returns false when nothing was in flight.
 */
export function cancelAcpPrompt(model: unknown): boolean {
    const s = stateOf(model);
    const inflight = s?.inflight;
    if (!s || !inflight || inflight.settled) return false;
    inflight.cancelled = true;
    const { hooks, graceMs } = s;
    if (inflight.sessionId && typeof inflight.connection.cancel === 'function') {
        hooks.log?.(`[ACP] Abort → session/cancel ${inflight.sessionId}`);
        try {
            void Promise.resolve(inflight.connection.cancel({ sessionId: inflight.sessionId })).catch(() => {});
        } catch {
            // The connection may already be gone; the grace timer still decides.
        }
    }
    try {
        hooks.onCancel?.();
    } catch {
        // Killing the turn's commands is best-effort; the cancel itself stands.
    }
    if (graceMs > 0) {
        const timer = setTimeout(() => {
            if (!inflight.settled) {
                hooks.log?.(`[ACP] Agent did not end the cancelled prompt within ${graceMs}ms`);
                hooks.onCancelIgnored?.();
            }
        }, graceMs);
        timer.unref?.();
    }
    return true;
}

/**
 * Soft ACP `session/cancel` triggered by a mid-turn steering message: sends
 * `session/cancel` once without firing `onCancel` or arming `onCancelIgnored`,
 * so cooperative agents yield promptly while agents that ignore cancel finish
 * normally without being killed.
 */
export function softCancelAcpPrompt(model: unknown): boolean {
    const s = stateOf(model);
    const inflight = s?.inflight;
    if (!s || !inflight || inflight.settled || inflight.steerCancelled) return false;
    if (!inflight.sessionId || typeof inflight.connection.cancel !== 'function') return false;
    inflight.steerCancelled = true;
    s.hooks.log?.(`[ACP] Steer → session/cancel ${inflight.sessionId}`);
    try {
        void Promise.resolve(inflight.connection.cancel({ sessionId: inflight.sessionId })).catch(() => {});
    } catch {
        // Ignore transport errors; prompt resolves or finishes normally.
    }
    return true;
}

function patchConnection(model: AcpModelLike, state: GuardState): void {
    const connection = model.connection as (AcpConnectionLike & { [PATCHED]?: boolean }) | null | undefined;
    if (!connection || typeof connection.prompt !== 'function' || connection[PATCHED]) return;
    connection[PATCHED] = true;
    const original = connection.prompt.bind(connection);
    connection.prompt = params => {
        const send = (p: typeof params): Promise<unknown> => {
            try {
                return Promise.resolve(original(p));
            } catch (err) {
                return Promise.reject(err);
            }
        };
        let compactCommand: string | undefined;
        try {
            const want = typeof params?.sessionId === 'string' && !!params.sessionId ? state.hooks.compactFirst?.() : undefined;
            compactCommand = typeof want === 'string' && want ? want : want === true ? '/compact' : undefined;
        } catch {
            compactCommand = undefined;
        }
        const compactFirst = compactCommand !== undefined;
        // Filled in below, before either promise settles.
        let entryRef: InflightPrompt | null = null;
        let agentPromise: Promise<unknown>;
        if (compactFirst) {
            state.hooks.log?.(`[ACP] Context passed the window set on the model; ${compactCommand} before the prompt`);
            agentPromise = send(acpCompactPrompt(params.sessionId as string, compactCommand))
                .catch(err => {
                    state.hooks.log?.(`[ACP] ${compactCommand} before the prompt failed: ${err instanceof Error ? err.message : String(err)}`);
                    return undefined;
                })
                .then(res => {
                    if (entryRef) entryRef.compacting = false;
                    return entryRef?.cancelled ? (res ?? { stopReason: 'cancelled' }) : send(params);
                });
        } else {
            agentPromise = send(params);
        }
        let wantsEnd = false;
        try {
            wantsEnd = !!state.hooks.endAtReply?.();
        } catch {
            wantsEnd = false;
        }
        let promise = agentPromise;
        let endAtReply: (() => void) | null = null;
        if (wantsEnd) {
            // The agent's prompt, or end_turn once the reply is in and the agent
            // still holds the prompt past the grace. A later prompt goes to the
            // agent's queue as usual; the follow-ups land in a closed stream.
            promise = new Promise((resolve, reject) => {
                let timer: ReturnType<typeof setTimeout> | null = null;
                agentPromise.then(
                    v => {
                        if (timer) clearTimeout(timer);
                        resolve(v);
                    },
                    e => {
                        if (timer) clearTimeout(timer);
                        reject(e);
                    }
                );
                endAtReply = () => {
                    if (timer) return;
                    timer = setTimeout(() => {
                        state.hooks.log?.('[ACP] Reply is in; ending the turn without waiting for the agent’s background tasks');
                        resolve({ stopReason: 'end_turn' });
                    }, REPLY_END_GRACE_MS);
                    timer.unref?.();
                };
            });
        }
        const usageSlot = state.pendingUsage;
        state.pendingUsage = null;
        const entry: InflightPrompt = { promise, connection, sessionId: params?.sessionId, settled: false, usageSlot, endAtReply, compacting: compactFirst };
        entryRef = entry;
        const pending = state.pending;
        state.pending = null;
        state.inflight = entry;
        // Registered before the provider awaits this promise, so the usage is
        // in the slot when the provider enqueues its (countless) finish.
        if (usageSlot) {
            promise.then(
                response => {
                    usageSlot.usage = withContextUsed(acpPromptUsage(response), usageSlot.contextUsed);
                },
                () => {}
            );
        }
        if (pending) {
            const onAbort = () => cancelAcpPrompt(model);
            pending.signal.addEventListener('abort', onAbort, { once: true });
            entry.detachAbort = () => pending.signal.removeEventListener('abort', onAbort);
            // Aborted before the prompt went out: cancel it as soon as it exists.
            if (pending.signal.aborted) queueMicrotask(onAbort);
        }
        try {
            state.hooks.onPromptStart?.();
        } catch {
            /* bookkeeping must not break the turn */
        }
        const settle = () => {
            entry.settled = true;
            entry.detachAbort?.();
            if (state.inflight === entry) state.inflight = null;
            try {
                state.hooks.onPromptSettled?.();
            } catch {
                /* bookkeeping must not break the turn */
            }
        };
        promise.then(settle, settle);
        return promise;
    };
}

/**
 * A session/update reached the client: an in-flight prompt keeps the agent's
 * latest `usage_update.used` for its finish (acp-usage.ts withContextUsed).
 * Updates of another session (a subagent's) are not this prompt's context.
 */
export function noteAcpSessionUpdate(model: unknown, params: { sessionId?: unknown; update?: unknown } | null | undefined): number | undefined {
    const state = stateOf(model);
    const inflight = state?.inflight;
    if (!inflight || inflight.settled) return;
    if (typeof params?.sessionId === 'string' && inflight.sessionId && params.sessionId !== inflight.sessionId) return;
    if (inflight.endAtReply && !inflight.compacting && isReplyUsageUpdate(params?.update)) inflight.endAtReply();
    if (!inflight.usageSlot) return;
    const used = acpContextUsed(params?.update);
    if (used !== undefined) inflight.usageSlot.contextUsed = used;
    // Only a matching prompt can drive the live gauge. Keep the finish fallback above.
    if (inflight.sessionId && params?.sessionId === inflight.sessionId) {
        if (used !== undefined && state) state.turnContextUsed = used;
        return used;
    }
}

/** Latest matching `usage_update.used` recorded during the model's most recent doStream turn. */
export function getAcpTurnContextUsed(model: unknown): number | undefined {
    return stateOf(model)?.turnContextUsed;
}

/**
 * The provider ends a turn with every token count undefined; fill its finish
 * with the usage the agent's PromptResponse reported (Discord: Xmegz).
 */
function withPromptUsage(result: unknown, slot: UsageSlot): unknown {
    const r = result as { stream?: unknown } | null;
    if (!r || typeof ReadableStream === 'undefined' || !(r.stream instanceof ReadableStream)) return result;
    const stream = (r.stream as ReadableStream<unknown>).pipeThrough(
        new TransformStream<unknown, unknown>({
            transform(part, controller) {
                const p = part as { type?: string; usage?: unknown } | null;
                if (p?.type === 'finish' && slot.usage && acpUsageIsEmpty(p.usage)) {
                    controller.enqueue({ ...p, usage: slot.usage });
                    return;
                }
                controller.enqueue(part);
            },
        })
    );
    return { ...r, stream };
}

/**
 * Wrap an ACP language model so aborts reach the agent. Idempotent: a model
 * is wrapped once; a later call only replaces the hooks.
 */
export function guardAcpModel(model: unknown, hooks: AcpTurnHooks, options: AcpTurnGuardOptions = {}): boolean {
    const m = model as (AcpModelLike & { [GUARD]?: GuardState }) | null;
    if (!m || typeof m.doStream !== 'function') return false;
    const graceMs = options.cancelGraceMs ?? DEFAULT_CANCEL_GRACE_MS;
    const existing = m[GUARD];
    if (existing) {
        existing.hooks = hooks;
        existing.graceMs = graceMs;
        return true;
    }
    const state: GuardState = { hooks, graceMs, inflight: null, pending: null, pendingUsage: null };
    m[GUARD] = state;
    const originalDoStream = m.doStream.bind(m);
    m.doStream = async callOptions => {
        // Connect first so this turn's prompt() goes through the patched connection
        // (the connection is new after every forceCleanup).
        if (typeof m.connectClient === 'function') await m.connectClient();
        patchConnection(m, state);
        const signal = callOptions?.abortSignal;
        state.pending = signal ? { signal } : null;
        const usageSlot: UsageSlot = {};
        state.pendingUsage = usageSlot;
        state.turnContextUsed = undefined;
        let result: unknown;
        try {
            result = await originalDoStream(callOptions);
        } finally {
            // Only the prompt() of this doStream may claim it.
            state.pending = null;
            state.pendingUsage = null;
        }
        return withPromptUsage(result, usageSlot);
    };
    return true;
}

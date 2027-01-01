import type { ChatMessage, ChatThreadWithMessages } from '../types/chat';

/**
 * Thread state ledger — the single reconciliation rulebook for the current
 * thread's message list.
 *
 * Motivation (recurring bug family: "streamed messages vanish until reload",
 * PM-120 / new-chat clobber / second-turn wipe): thread messages historically
 * had several competing sources of truth — ChatLayout component state fed by
 * WebSocket events, the SWR `thread-<id>` cache (pre-warmed snapshots and
 * flag-only patches that never receive streamed messages), async refetches,
 * and optimistic inserts. Every ad-hoc "sync" between them could wholesale
 * replace live state with a stale snapshot, silently deleting messages the
 * user was watching stream in.
 *
 * The ledger enforces one invariant everywhere:
 *
 *   A snapshot may only remove a message it can prove is outdated —
 *   either the id is tombstoned (explicit deletion/rollback), or the
 *   snapshot comes from a server fetch REQUESTED AFTER the message's
 *   last live write (so the server authoritatively excluded it, e.g.
 *   a version switch to another branch).
 *
 * Everything else is merge-only. Cache patches (which carry no fetch
 * timestamp) may never touch the message list at all.
 */

/** Last time a message id was written by a live WebSocket event (ms epoch). */
const liveWrites = new Map<string, number>();
/** Ids removed on purpose (deletion, rollback). */
const tombstones = new Map<string, number>();
/** Ids dropped by an authoritative reconcile (e.g. version switch) — exempt from the vanish guard. */
const pathDropped = new Map<string, number>();
/**
 * Ids currently being regenerated (retry). Between "old version removed" and
 * "new version's first broadcast" there is a multi-second window where slot
 * continuity cannot prove the removal legitimate — the replacement doesn't
 * exist yet. Retry initiators register the target here; resolution (success,
 * error, replacement arrival) clears it.
 */
const pendingReplacements = new Map<string, number>();
const PENDING_REPLACEMENT_TTL_MS = 5 * 60 * 1000;

const MAX_ENTRIES = 1000;

function bound(map: Map<string, number>) {
    if (map.size <= MAX_ENTRIES) return;
    const excess = map.size - MAX_ENTRIES;
    let i = 0;
    for (const key of map.keys()) {
        map.delete(key);
        if (++i >= excess) break;
    }
}

/** Record that a live WebSocket event wrote this message. */
export function markLiveWrite(messageId: string): void {
    liveWrites.set(messageId, Date.now());
    // A message that just got written is present again by definition.
    pathDropped.delete(messageId);
    bound(liveWrites);
}

export function getLiveWriteTime(messageId: string): number | undefined {
    return liveWrites.get(messageId);
}

/** Record an intentional removal (deletion, rollback) so snapshots/guards never resurrect it. */
export function addTombstone(messageId: string): void {
    tombstones.set(messageId, Date.now());
    bound(tombstones);
}

export function isTombstoned(messageId: string): boolean {
    return tombstones.has(messageId);
}

export function isPathDropped(messageId: string): boolean {
    return pathDropped.has(messageId);
}

/** Register a message as being regenerated — its disappearance is expected. */
export function markPendingReplacement(messageId: string): void {
    pendingReplacements.set(messageId, Date.now());
    bound(pendingReplacements);
}

export function clearPendingReplacement(messageId: string): void {
    pendingReplacements.delete(messageId);
}

export function isPendingReplacement(messageId: string): boolean {
    const at = pendingReplacements.get(messageId);
    if (at === undefined) return false;
    if (Date.now() - at > PENDING_REPLACEMENT_TTL_MS) {
        pendingReplacements.delete(messageId);
        return false;
    }
    return true;
}

/** Test-only reset. */
export function __resetLedgerForTests(): void {
    liveWrites.clear();
    tombstones.clear();
    pathDropped.clear();
    pendingReplacements.clear();
    newChatHandshakeEntryStamps.clear();
}

/**
 * A route-entry cache may seed an empty live state only when the snapshot was
 * requested after that navigation began. Old SWR entries retain their original
 * fetch stamp, so they fail this fence even if a metadata-only patch gives the
 * cached object a new identity later.
 */
export function isFreshThreadEntrySnapshot(
    snapshotThreadId: string,
    expectedThreadId: string | undefined,
    fetchRequestedAt: number | undefined,
    entryFence: number
): boolean {
    return snapshotThreadId === expectedThreadId && typeof fetchRequestedAt === 'number' && fetchRequestedAt > entryFence;
}

/**
 * A genuine, not-yet-applied server fetch for the CURRENTLY-entered route.
 *
 * Combines the two conditions the renderer must both hold before it may treat
 * an incoming SWR object as authoritative (and reconcile-with-drop against it):
 *   - the snapshot was fetched for this thread AFTER this navigation began
 *     (`isFreshThreadEntrySnapshot`), and
 *   - it is not the exact fetch we already folded in (`lastAppliedFetchStamp`),
 *     so a re-delivery of the same object is treated as a cache patch, not a
 *     second authoritative reconcile.
 */
export function isGenuineEntryFetch(
    snapshotThreadId: string,
    expectedThreadId: string | undefined,
    fetchRequestedAt: number | undefined,
    entryFence: number,
    lastAppliedFetchStamp: number | undefined
): boolean {
    return (
        isFreshThreadEntrySnapshot(snapshotThreadId, expectedThreadId, fetchRequestedAt, entryFence) &&
        (lastAppliedFetchStamp === undefined || fetchRequestedAt! > lastAppliedFetchStamp)
    );
}

/** How the renderer should fold an incoming SWR thread object into live state. */
export type SnapshotApplication =
    | 'reconcile' // genuine server fetch: authoritative, reconcile with the recency fence
    | 'block' // no live state yet + not the owning handshake: keep loading, never seed from stale cache
    | 'cache-metadata'; // cache patch or owning handshake: apply thread metadata only, never the message list

/**
 * THE renderer decision. `ChatLayout`'s swrThread effect used to inline this
 * three-way precedence, and every past mistake in it produced the recurring P0
 * family ("streamed messages vanish until reload", "a new turn wipes older
 * turns", "switch away mid-generation and back clobbers the thread"). It lives
 * here as one pure function so the precedence is locked by an exhaustive test
 * table (see threadStateLedger.test.ts) instead of being re-derivable — and
 * re-breakable — inline.
 *
 * Precedence (order matters):
 *   1. A genuine entry fetch always wins → reconcile (rule 2: only an
 *      authoritative fetch may drop messages, and only via the recency fence).
 *   2. Otherwise, if there is no live state AND this is not the navigation that
 *      owns the new-chat handshake → block. An old cache object must never seed
 *      submit-capable history for a freshly-entered route (rule 8); the entry
 *      refresh's stamped fetch will arrive and take branch 1.
 *   3. Otherwise (live state exists, or this entry owns the handshake) →
 *      cache-metadata: a pre-warm / isGenerating flip / switch-away writeback
 *      may update thread metadata but must never replace the live message list
 *      (rule 1).
 */
export function decideSnapshotApplication(input: { isGenuineFetch: boolean; hasLiveState: boolean; isNewChatHandshake: boolean }): SnapshotApplication {
    if (input.isGenuineFetch) return 'reconcile';
    if (!input.hasLiveState && !input.isNewChatHandshake) return 'block';
    return 'cache-metadata';
}

/** Which route entry (by fence stamp) claimed a thread's new-chat handshake. */
const newChatHandshakeEntryStamps = new Map<string, number>();

/**
 * A new-chat handshake is the ONE exemption from the route-entry fence above:
 * src/pages/Main.tsx pre-warms `thread-<id>` with a single optimistic user
 * message flagged `fromNewChatPreview` and navigates, and that one entry is
 * allowed to seed live state from the cache (and to skip the entry refresh)
 * so the animated user bubble isn't clobbered by the DB's pre-persistence
 * snapshot.
 *
 * The exemption belongs to that NAVIGATION, not to the cached object. The
 * per-thread SWR cache uses revalidateIfStale:false, so nothing ever replaces
 * the pre-warm object — sniffing it alone made the exemption permanent, and
 * every later entry into a thread created from the home composer would adopt
 * its stale 1-message array while ALSO skipping the refresh that would heal
 * it. Older turns then vanish and the running turn's assistant reply renders
 * in the previous assistant's slot until reload.
 *
 * So: the first entry to see a handshake claims it, and only that entry's
 * fence stamp is honoured. Any later navigation gets a fresh stamp and treats
 * the object as the ordinary stale cache it is.
 */
export function isActiveNewChatHandshake(threadId: string | undefined, entryFence: number, cached: ChatThreadWithMessages | null | undefined): boolean {
    if (!threadId) return false;
    const hasPreview = !!cached?.messages?.some(m => String(m.id).startsWith('optimistic-') && m.metadata?.fromNewChatPreview);
    if (!hasPreview) {
        // Superseded by real data — drop the claim so the map can't grow
        // unbounded and a re-created handshake for this id can claim afresh.
        newChatHandshakeEntryStamps.delete(threadId);
        return false;
    }
    const claimedBy = newChatHandshakeEntryStamps.get(threadId);
    if (claimedBy === undefined) {
        newChatHandshakeEntryStamps.set(threadId, entryFence);
        return true;
    }
    return claimedBy === entryFence;
}

/**
 * Merge a single live message into a thread (used by message_added and by
 * snapshot reconciliation). Replaces the optimistic placeholder occupying the
 * same depth/role slot instead of duplicating it, preserves slotIds so version
 * chips stay stable, and truncates forward when a message replaces an
 * existing slot (edit-resend).
 */
export function mergeMessageIntoThread(thread: ChatThreadWithMessages, newMessage: ChatMessage): ChatThreadWithMessages {
    if (thread.id !== newMessage.threadId) return thread;

    const existingIndex = thread.messages.findIndex(message => message.id === newMessage.id);
    if (existingIndex !== -1) {
        const existingSlotId = thread.messages[existingIndex].metadata?.slotId;
        const messageWithSlotId =
            existingSlotId && existingSlotId !== newMessage.metadata?.slotId
                ? { ...newMessage, metadata: { ...newMessage.metadata, slotId: existingSlotId } }
                : newMessage;
        const updatedMessages = [...thread.messages];
        updatedMessages[existingIndex] = messageWithSlotId;
        return { ...thread, messages: updatedMessages };
    }

    // Exact reconciliation: the server echoes the client's optimistic
    // placeholder id in metadata.optimisticId, so the persisted row can claim
    // its bubble regardless of any depth drift between the client's local list
    // and the server's activePath (the drift is what used to leave the
    // optimistic bubble behind → two identical adjacent user messages).
    const claimedOptimisticId = newMessage.metadata?.optimisticId;
    const claimedIndex = claimedOptimisticId
        ? thread.messages.findIndex(message => message.id === claimedOptimisticId && message.id.startsWith('optimistic-'))
        : -1;
    if (claimedIndex !== -1) {
        const optimisticSlotId = thread.messages[claimedIndex].metadata?.slotId;
        const claimed =
            optimisticSlotId && optimisticSlotId !== newMessage.metadata?.slotId
                ? { ...newMessage, metadata: { ...newMessage.metadata, slotId: optimisticSlotId } }
                : newMessage;
        const updatedMessages = [...thread.messages];
        updatedMessages[claimedIndex] = claimed;
        return { ...thread, messages: updatedMessages };
    }

    // Legacy fallback: positional match. Role must agree — without it a
    // streaming assistant row landing at the same depth would swallow the
    // optimistic USER bubble.
    const newDepth = newMessage.metadata?.depth;
    const newRole = newMessage.message?.role;
    const optimisticIndex = thread.messages.findIndex(
        message => message.id.startsWith('optimistic-') && message.metadata?.depth === newDepth && message.message?.role === newRole
    );

    let messageWithSlotId = newMessage;
    if (optimisticIndex !== -1) {
        const optimisticSlotId = thread.messages[optimisticIndex].metadata?.slotId;
        if (optimisticSlotId && optimisticSlotId !== newMessage.metadata?.slotId) {
            messageWithSlotId = { ...newMessage, metadata: { ...newMessage.metadata, slotId: optimisticSlotId } };
        }
        const updatedMessages = [...thread.messages];
        updatedMessages[optimisticIndex] = messageWithSlotId;
        return { ...thread, messages: updatedMessages };
    }

    const newSlotId = newMessage.metadata?.slotId;
    if (newSlotId) {
        const existingSlotIndex = thread.messages.findIndex(message => message.metadata?.slotId === newSlotId && message.id !== newMessage.id);
        if (existingSlotIndex !== -1) {
            // The incoming message replaces this slot (new version / edit-resend):
            // everything from the slot onward leaves the active path by server
            // authority — record it so the vanish guard doesn't resurrect the
            // replaced version or the truncated tail.
            for (const droppedMessage of thread.messages.slice(existingSlotIndex)) {
                if (droppedMessage.id !== newMessage.id) {
                    pathDropped.set(droppedMessage.id, Date.now());
                }
            }
            bound(pathDropped);
            const updatedMessages = thread.messages.slice(0, existingSlotIndex);
            updatedMessages.push(messageWithSlotId);
            return { ...thread, messages: updatedMessages };
        }
    }

    return { ...thread, messages: [...thread.messages, messageWithSlotId] };
}

export interface ReconcileResult {
    thread: ChatThreadWithMessages;
    /** Ids the reconcile intentionally dropped (server-authoritative removals). */
    dropped: string[];
}

/**
 * Reconcile live state with a server-fetched snapshot.
 *
 * @param prev        Current live thread state (may be null on first load).
 * @param snapshot    The thread returned by the server fetch.
 * @param requestedAt When the fetch was INITIATED (ms epoch). Messages live-written
 *                    after this instant cannot be removed by this snapshot — the
 *                    fetch predates them, so their absence proves nothing.
 */
export function reconcileSnapshot(prev: ChatThreadWithMessages | null, snapshot: ChatThreadWithMessages, requestedAt: number): ReconcileResult {
    const dropped: string[] = [];

    // Different thread (or nothing to protect): adopt the snapshot, minus tombstones.
    if (!prev || prev.id !== snapshot.id) {
        return { thread: { ...snapshot, messages: snapshot.messages.filter(m => !isTombstoned(m.id)) }, dropped };
    }

    const prevById = new Map(prev.messages.map(m => [m.id, m] as const));

    // Base list: the snapshot's ordering, tombstones removed. For messages
    // present on both sides, keep the live copy when it was written after the
    // fetch started (the snapshot's DB row is older than the streamed truth),
    // and preserve the live slotId either way.
    const baseMessages: ChatMessage[] = [];
    for (const snapMessage of snapshot.messages) {
        if (isTombstoned(snapMessage.id)) continue;
        const liveCopy = prevById.get(snapMessage.id);
        if (!liveCopy) {
            baseMessages.push(snapMessage);
            continue;
        }
        const liveTime = getLiveWriteTime(snapMessage.id) ?? 0;
        let chosen = liveTime > requestedAt ? liveCopy : snapMessage;
        const liveSlotId = liveCopy.metadata?.slotId;
        if (liveSlotId && chosen.metadata?.slotId !== liveSlotId) {
            chosen = { ...chosen, metadata: { ...chosen.metadata, slotId: liveSlotId } };
        }
        baseMessages.push(chosen);
    }

    let merged: ChatThreadWithMessages = { ...snapshot, messages: baseMessages };
    const baseIds = new Set(baseMessages.map(m => m.id));
    const mergedSlotIds = new Set(baseMessages.map(m => m.metadata?.slotId).filter(Boolean));
    const mergedOptimisticClaims = new Set(baseMessages.map(m => m.metadata?.optimisticId).filter(Boolean));

    for (const [index, liveMessage] of prev.messages.entries()) {
        if (baseIds.has(liveMessage.id)) continue;
        if (isTombstoned(liveMessage.id)) continue;

        const isOptimistic = liveMessage.id.startsWith('optimistic-');
        if (isOptimistic) {
            // An optimistic placeholder is superseded once a real message
            // claims it by optimisticId or occupies its slot; otherwise keep it
            // (its real counterpart just hasn't broadcast yet). The
            // optimisticId claim matters when the message_added broadcast was
            // missed: the snapshot's persisted row carries a fresh slotId, so
            // slot occupancy alone can never prove supersession and the
            // bubble would be re-merged next to the real row — two identical
            // adjacent user messages.
            if (mergedOptimisticClaims.has(liveMessage.id)) {
                continue;
            }
            const slotId = liveMessage.metadata?.slotId;
            if (slotId && mergedSlotIds.has(slotId)) {
                continue;
            }
            merged = mergeHeldMessage(merged, liveMessage, prev.messages, index);
            continue;
        }

        const liveTime = getLiveWriteTime(liveMessage.id) ?? 0;
        if (liveTime > requestedAt) {
            // Live-written after the fetch started — the snapshot simply
            // predates it. Keep it, where it stood.
            merged = mergeHeldMessage(merged, liveMessage, prev.messages, index);
        } else {
            // The server had every chance to include this message and did not:
            // authoritative removal (version switch to another branch, external
            // deletion). Record so the vanish guard doesn't resurrect it.
            dropped.push(liveMessage.id);
            pathDropped.set(liveMessage.id, Date.now());
            bound(pathDropped);
        }
    }

    return { thread: merged, dropped };
}

/**
 * Apply a cache-originated thread object (pre-warmed snapshot, isGenerating
 * flag patch, switch-away writeback) to live state: thread METADATA only.
 * Cache copies never receive streamed messages, so their message arrays are
 * chronically stale and must never replace the live list.
 */
export function applyCacheMetadata(prev: ChatThreadWithMessages | null, cached: ChatThreadWithMessages): ChatThreadWithMessages {
    if (!prev || prev.id !== cached.id) {
        // Nothing live to protect — adopt the cache copy (e.g. initial mount).
        return { ...cached, messages: cached.messages.filter(m => !isTombstoned(m.id)) };
    }
    return { ...cached, messages: prev.messages };
}

const VANISH_GUARD_WINDOW_MS = 10 * 60 * 1000;

/**
 * Last-resort vanish guard: given a state transition prev → next for the SAME
 * thread, return the messages that disappeared without any legitimate cause.
 * Any non-empty result is a bug in whatever code produced `next`; callers
 * should restore the messages and report loudly.
 */
export function findIllegitimatelyLostMessages(prev: ChatThreadWithMessages, next: ChatThreadWithMessages): ChatMessage[] {
    if (prev.id !== next.id) return [];
    const nextIds = new Set(next.messages.map(m => m.id));
    const nextSlotIds = new Set(next.messages.map(m => m.metadata?.slotId).filter(Boolean));
    const now = Date.now();

    return prev.messages.filter(m => {
        if (nextIds.has(m.id)) return false;
        // Optimistic placeholders are replaced by design.
        if (m.id.startsWith('optimistic-')) return false;
        // Slot continuity: a new version replaced this message in its slot.
        if (m.metadata?.slotId && nextSlotIds.has(m.metadata.slotId)) return false;
        if (isTombstoned(m.id)) return false;
        if (isPathDropped(m.id)) return false;
        // Being regenerated: the replacement hasn't broadcast yet, so slot
        // continuity can't prove legitimacy — the retry initiator vouches.
        if (isPendingReplacement(m.id)) return false;
        const liveTime = getLiveWriteTime(m.id);
        // Only guard messages we saw arrive over the wire recently; ancient
        // history is the server's business (pagination, compaction, ...).
        return liveTime !== undefined && now - liveTime < VANISH_GUARD_WINDOW_MS;
    });
}

/** Restore lost messages where they stood in prev (without prev: merged as new). */
export function restoreLostMessages(next: ChatThreadWithMessages, lost: ChatMessage[], prev?: ChatThreadWithMessages): ChatThreadWithMessages {
    if (lost.length === 0) return next;
    const at = new Map((prev?.messages ?? []).map((m, i) => [m.id, i] as const));
    let merged = next;
    for (const message of lost) {
        const index = at.get(message.id);
        merged = prev && index !== undefined ? mergeHeldMessage(merged, message, prev.messages, index) : mergeMessageIntoThread(merged, message);
    }
    return merged;
}

/**
 * mergeMessageIntoThread for prev[index], a message the list already held
 * that is going back in (a snapshot that lacks it, the vanish guard). The
 * merge's last resort is the end of the list: right for a message new to the
 * thread, wrong for one that had rows after it. A user message a fetch did
 * not have went below the reply streaming to it, and that reply, no longer
 * last, read as the end of the answer before it. It goes back before the
 * first row that followed it in prev and is still in the list; with none (it
 * was last), at the end as before.
 */
function mergeHeldMessage(thread: ChatThreadWithMessages, message: ChatMessage, prevMessages: ChatMessage[], index: number): ChatThreadWithMessages {
    const n = thread.messages.length;
    const next = mergeMessageIntoThread(thread, message);
    const last = next.messages.length - 1;
    if (next.messages.length !== n + 1 || next.messages[last].id !== message.id) return next;
    for (const after of prevMessages.slice(index + 1)) {
        const at = next.messages.findIndex(
            (m, i) => i < last && (m.id === after.id || (after.id.startsWith('optimistic-') && m.metadata?.optimisticId === after.id)),
        );
        if (at >= 0) {
            const messages = [...next.messages.slice(0, at), next.messages[last], ...next.messages.slice(at, last)];
            return { ...next, messages };
        }
    }
    return next;
}

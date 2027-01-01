import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import {
    __resetLedgerForTests,
    addTombstone,
    clearPendingReplacement,
    markPendingReplacement,
    applyCacheMetadata,
    decideSnapshotApplication,
    findIllegitimatelyLostMessages,
    isActiveNewChatHandshake,
    isFreshThreadEntrySnapshot,
    isGenuineEntryFetch,
    markLiveWrite,
    mergeMessageIntoThread,
    reconcileSnapshot,
    restoreLostMessages,
} from './threadStateLedger';
import type { SnapshotApplication } from './threadStateLedger';
import type { ChatMessage, ChatThreadWithMessages } from '../types/chat';

const msg = (id: string, role: 'user' | 'assistant', overrides: Partial<ChatMessage> = {}): ChatMessage =>
    ({
        id,
        threadId: 't1',
        message: { id, role, parts: [{ type: 'text', text: `text-${id}` }] },
        timestamp: '2026-07-17T00:00:00.000Z',
        createdAt: '2026-07-17T00:00:00.000Z',
        updatedAt: '2026-07-17T00:00:00.000Z',
        metadata: {},
        ...overrides,
    }) as ChatMessage;

const thread = (messages: ChatMessage[], overrides: Partial<ChatThreadWithMessages> = {}): ChatThreadWithMessages =>
    ({
        id: 't1',
        title: 'T',
        messages,
        ...overrides,
    }) as ChatThreadWithMessages;

/**
 * Faithful mirror of ChatLayout's swrThread fold-in: pick the branch via the
 * ledger decision, then apply the matching ledger function — the SAME path the
 * component takes. The end-to-end replays below route through this so they
 * exercise the real decision + primitives, not a re-derivation.
 */
function foldIn(
    prev: ChatThreadWithMessages | null,
    incoming: ChatThreadWithMessages,
    opts: { fetchRequestedAt?: number; entryFence: number; lastAppliedFetchStamp?: number; isNewChatHandshake: boolean }
): ChatThreadWithMessages | null {
    const isGenuineFetch = isGenuineEntryFetch(incoming.id, incoming.id, opts.fetchRequestedAt, opts.entryFence, opts.lastAppliedFetchStamp);
    const decision = decideSnapshotApplication({ isGenuineFetch, hasLiveState: prev != null, isNewChatHandshake: opts.isNewChatHandshake });
    if (decision === 'reconcile') return reconcileSnapshot(prev, incoming, opts.fetchRequestedAt!).thread;
    if (decision === 'block') return prev;
    return applyCacheMetadata(prev, incoming);
}

beforeEach(() => {
    __resetLedgerForTests();
});

describe('applyCacheMetadata (cache patches must never touch the live message list)', () => {
    it('keeps live messages when a stale flag-patched cache snapshot arrives (new-chat vanish bug)', () => {
        // Live state: user1 + streamed assistant1. Cache: frozen pre-warm with only user1.
        const live = thread([msg('user1', 'user'), msg('assistant1', 'assistant')]);
        const staleCache = thread([msg('user1', 'user')], { isGenerating: false } as Partial<ChatThreadWithMessages>);

        const result = applyCacheMetadata(live, staleCache);

        expect(result.messages.map(m => m.id)).toEqual(['user1', 'assistant1']);
        expect(result.isGenerating).toBe(false); // metadata still applied
    });

    it('keeps the whole prior turn when the frozen optimistic pre-warm resurfaces on turn 2 (second-turn wipe bug)', () => {
        // Live: real user1 + assistant1 + optimistic user2. Cache: frozen [optimistic-user1].
        const live = thread([
            msg('user1', 'user'),
            msg('assistant1', 'assistant'),
            msg('optimistic-2', 'user', { metadata: { depth: 2, slotId: 'optimistic-2' } }),
        ]);
        const frozen = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, slotId: 'optimistic-1' } })], {
            isGenerating: true,
        } as Partial<ChatThreadWithMessages>);

        const result = applyCacheMetadata(live, frozen);

        expect(result.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'optimistic-2']);
    });

    it('adopts the cache copy when there is no live state yet (initial mount)', () => {
        const cached = thread([msg('user1', 'user')]);
        const result = applyCacheMetadata(null, cached);
        expect(result.messages.map(m => m.id)).toEqual(['user1']);
    });
});

describe('thread-entry snapshot fence', () => {
    it('rejects a cached fetch from before navigation and accepts the entry refresh', () => {
        const entryFence = 200;

        expect(isFreshThreadEntrySnapshot('t1', 't1', 199, entryFence)).toBe(false);
        expect(isFreshThreadEntrySnapshot('t1', 't1', 201, entryFence)).toBe(true);
        expect(isFreshThreadEntrySnapshot('other', 't1', 201, entryFence)).toBe(false);
        expect(isFreshThreadEntrySnapshot('t1', 't1', undefined, entryFence)).toBe(false);
    });
});

describe('new-chat handshake exemption is one-shot per navigation', () => {
    // Main.tsx's pre-warm: one optimistic user message flagged fromNewChatPreview.
    const prewarm = () => thread([msg('optimistic-1', 'user', { metadata: { depth: 0, fromNewChatPreview: true } } as Partial<ChatMessage>)]);

    it('honours the handshake for the entry that claims it, across re-renders', () => {
        const entry = 1000;
        expect(isActiveNewChatHandshake('t1', entry, prewarm())).toBe(true);
        // Same navigation re-evaluates many times (every swrThread identity change).
        expect(isActiveNewChatHandshake('t1', entry, prewarm())).toBe(true);
        expect(isActiveNewChatHandshake('t1', entry, prewarm())).toBe(true);
    });

    it('refuses the SAME pre-warm object on a later navigation (the switch-back clobber)', () => {
        expect(isActiveNewChatHandshake('t1', 1000, prewarm())).toBe(true);
        // User navigates away and comes back: new entry fence, same immortal cache
        // object (revalidateIfStale:false means SWR never replaced it). If this
        // returned true, ChatLayout would adopt the 1-message array wholesale AND
        // skip the entry refresh that heals it — older turns vanish and the running
        // turn's reply lands in the previous assistant's slot until reload.
        expect(isActiveNewChatHandshake('t1', 2000, prewarm())).toBe(false);
        expect(isActiveNewChatHandshake('t1', 3000, prewarm())).toBe(false);
    });

    it('is per-thread: one thread claiming a handshake does not exempt another', () => {
        expect(isActiveNewChatHandshake('t1', 1000, prewarm())).toBe(true);
        expect(
            isActiveNewChatHandshake(
                't2',
                2000,
                thread([msg('optimistic-9', 'user', { metadata: { fromNewChatPreview: true } } as Partial<ChatMessage>)], { id: 't2' })
            )
        ).toBe(true);
        // t1's claim is untouched by t2's.
        expect(isActiveNewChatHandshake('t1', 1000, prewarm())).toBe(true);
    });

    it('is false for ordinary cached threads and releases the claim once real data lands', () => {
        expect(isActiveNewChatHandshake('t1', 1000, thread([msg('user1', 'user')]))).toBe(false);
        expect(isActiveNewChatHandshake('t1', 1000, null)).toBe(false);
        expect(isActiveNewChatHandshake(undefined, 1000, prewarm())).toBe(false);

        // Claim, then the pre-warm is superseded by a real fetch → claim released,
        // so a genuinely new handshake for this id can claim again later.
        expect(isActiveNewChatHandshake('t1', 1000, prewarm())).toBe(true);
        expect(isActiveNewChatHandshake('t1', 1000, thread([msg('user1', 'user'), msg('assistant1', 'assistant')]))).toBe(false);
        expect(isActiveNewChatHandshake('t1', 4000, prewarm())).toBe(true);
    });
});

describe('reconcileSnapshot (server fetches with a recency fence)', () => {
    it('keeps messages live-written after the fetch was requested (stale async refetch race)', () => {
        const requestedAt = Date.now() - 1000;
        markLiveWrite('assistant1'); // written now, after the fetch started
        const live = thread([msg('user1', 'user'), msg('assistant1', 'assistant')]);
        const staleFetch = thread([msg('user1', 'user')]);

        const { thread: result } = reconcileSnapshot(live, staleFetch, requestedAt);

        expect(result.messages.map(m => m.id)).toEqual(['user1', 'assistant1']);
    });

    it('prefers the live copy of a message streamed after the fetch started (throttled DB row)', () => {
        const requestedAt = Date.now() - 1000;
        markLiveWrite('assistant1');
        const liveCopy = msg('assistant1', 'assistant');
        (liveCopy.message.parts![0] as { text: string }).text = 'full streamed text';
        const staleCopy = msg('assistant1', 'assistant');
        (staleCopy.message.parts![0] as { text: string }).text = 'partial';
        const live = thread([msg('user1', 'user'), liveCopy]);
        const snap = thread([msg('user1', 'user'), staleCopy]);

        const { thread: result } = reconcileSnapshot(live, snap, requestedAt);

        expect((result.messages[1].message.parts![0] as { text: string }).text).toBe('full streamed text');
    });

    it('drops messages the server authoritatively excluded (version switch)', () => {
        markLiveWrite('assistant1-v1');
        const requestedAt = Date.now() + 1000; // fetch requested after the old branch streamed
        const live = thread([msg('user1', 'user'), msg('assistant1-v1', 'assistant')]);
        const newBranch = thread([msg('user1', 'user'), msg('assistant1-v2', 'assistant')]);

        const { thread: result, dropped } = reconcileSnapshot(live, newBranch, requestedAt);

        expect(result.messages.map(m => m.id)).toEqual(['user1', 'assistant1-v2']);
        expect(dropped).toEqual(['assistant1-v1']);
        // ...and the vanish guard must NOT resurrect a path-dropped message
        expect(findIllegitimatelyLostMessages(live, result)).toEqual([]);
    });

    it('never resurrects tombstoned messages from a snapshot', () => {
        addTombstone('deleted1');
        const live = thread([msg('user1', 'user')]);
        const snap = thread([msg('user1', 'user'), msg('deleted1', 'assistant')]);

        const { thread: result } = reconcileSnapshot(live, snap, Date.now());

        expect(result.messages.map(m => m.id)).toEqual(['user1']);
    });

    it('keeps an optimistic placeholder whose real counterpart has not broadcast yet, and drops it once superseded', () => {
        const requestedAt = Date.now();
        const optimistic = msg('optimistic-9', 'user', { metadata: { depth: 2, slotId: 'optimistic-9' } });
        const live = thread([msg('user1', 'user'), optimistic]);
        const snap = thread([msg('user1', 'user')]);

        const { thread: kept } = reconcileSnapshot(live, snap, requestedAt);
        expect(kept.messages.map(m => m.id)).toEqual(['user1', 'optimistic-9']);

        // Real counterpart present in snapshot with the same slotId → placeholder superseded.
        const real = msg('user2', 'user', { metadata: { depth: 2, slotId: 'optimistic-9' } });
        const snap2 = thread([msg('user1', 'user'), real]);
        const { thread: superseded } = reconcileSnapshot(live, snap2, requestedAt);
        expect(superseded.messages.map(m => m.id)).toEqual(['user1', 'user2']);
    });
});

describe('findIllegitimatelyLostMessages (vanish guard)', () => {
    it('flags a recently streamed message that disappears without a tombstone', () => {
        markLiveWrite('assistant1');
        const prev = thread([msg('user1', 'user'), msg('assistant1', 'assistant')]);
        const next = thread([msg('user1', 'user')]);

        const lost = findIllegitimatelyLostMessages(prev, next);
        expect(lost.map(m => m.id)).toEqual(['assistant1']);

        const restored = restoreLostMessages(next, lost);
        expect(restored.messages.map(m => m.id)).toEqual(['user1', 'assistant1']);
    });

    it('does not flag legitimate removals (tombstoned, optimistic, slot-replaced, never-live)', () => {
        markLiveWrite('deleted1');
        addTombstone('deleted1');
        markLiveWrite('v1');
        const prev = thread([
            msg('deleted1', 'assistant'),
            msg('optimistic-3', 'user'),
            msg('v1', 'assistant', { metadata: { slotId: 'slot-a' } }),
            msg('history1', 'user'), // never live-written this session
        ]);
        const next = thread([msg('v2', 'assistant', { metadata: { slotId: 'slot-a' } })]);

        expect(findIllegitimatelyLostMessages(prev, next)).toEqual([]);
    });
});

describe('regeneration (pending replacement) exemption', () => {
    it('does not resurrect a message that is being regenerated (removal precedes the replacement broadcast)', () => {
        markLiveWrite('assistant1');
        markPendingReplacement('assistant1');
        const prev = thread([msg('user1', 'user'), msg('assistant1', 'assistant')]);
        const next = thread([msg('user1', 'user')]);
        expect(findIllegitimatelyLostMessages(prev, next)).toEqual([]);

        // Once the retry resolves the guard protects the message again.
        clearPendingReplacement('assistant1');
        expect(findIllegitimatelyLostMessages(prev, next).map(m => m.id)).toEqual(['assistant1']);
    });

    it('does not resurrect the replaced version or the truncated tail after a slot replacement lands', () => {
        markLiveWrite('assistant1');
        markLiveWrite('user2');
        markLiveWrite('assistant2');
        const base = thread([
            msg('user1', 'user'),
            msg('assistant1', 'assistant', { metadata: { slotId: 'slot-1' } }),
            msg('user2', 'user'),
            msg('assistant2', 'assistant'),
        ]);
        // New version arrives for slot-1: replaces assistant1 and truncates the tail.
        const v2 = msg('assistant1-v2', 'assistant', { metadata: { slotId: 'slot-1', versionIndex: 1 } });
        const merged = mergeMessageIntoThread(base, v2);
        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'assistant1-v2']);
        // The guard must treat the whole removal as server-authoritative.
        expect(findIllegitimatelyLostMessages(base, merged)).toEqual([]);
    });
});

describe('mergeMessageIntoThread', () => {
    it('replaces the optimistic placeholder at the same depth instead of duplicating', () => {
        const base = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, slotId: 'optimistic-1' } })]);
        const real = msg('user1', 'user', { metadata: { depth: 0 } });
        const merged = mergeMessageIntoThread(base, real);
        expect(merged.messages.map(m => m.id)).toEqual(['user1']);
        expect(merged.messages[0].metadata?.slotId).toBe('optimistic-1');
    });

    it('never replaces an unrelated stale optimistic user at a different depth', () => {
        // A stale route cache can contain an ancient optimistic user at depth 0.
        // A later real user at depth 2 must append; role-only fallback matching
        // used to replace the old user and produce the reported "new user wipes
        // the first user" half of the P0.
        const stale = thread([
            msg('optimistic-old', 'user', { metadata: { depth: 0, slotId: 'optimistic-old' } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
        ]);
        const realUser2 = msg('user2', 'user', { metadata: { depth: 2, slotId: 'user2' } });

        const merged = mergeMessageIntoThread(stale, realUser2);

        expect(merged.messages.map(m => m.id)).toEqual(['optimistic-old', 'assistant1', 'user2']);
    });

    it('preserves the live slotId when the same message reappears in a snapshot (stable render key, E2)', () => {
        // The render key is slotId||id. If reconcile let the snapshot's slotId
        // overwrite the live one, the optimistic→real swap would remount the card
        // and replay the fly-in animation. The live slotId must win.
        const requestedAt = Date.now();
        const live = thread([msg('user1', 'user', { metadata: { depth: 0, slotId: 'stable-slot' } })]);
        const snap = thread([msg('user1', 'user', { metadata: { depth: 0, slotId: 'different-slot' } })]);

        const { thread: result } = reconcileSnapshot(live, snap, requestedAt);

        expect(result.messages[0].metadata?.slotId).toBe('stable-slot');
    });
});

// ===========================================================================
// Duplicate adjacent user messages (0.0.891 field report).
//
// The optimistic user bubble's ONLY removal mechanism used to be a broadcast
// whose depth exactly matched the bubble's local depth. The persisted row
// carries a different id AND a different slotId, so any client/server
// list-length drift (mid-turn steer fold computes depth from the DB
// activePath while step rows are landing) — or a missed message_added later
// healed by a snapshot — left the bubble sitting next to the real row: two
// identical adjacent user messages. The server now echoes the bubble's id in
// metadata.optimisticId so reconciliation is exact, not positional.
// ===========================================================================
describe('optimisticId exact reconciliation (duplicate user bubble P0)', () => {
    it('broadcast with optimisticId claims the bubble even when depth drifted (steer fold mid-turn)', () => {
        // Client list: [user1, assistant1(streaming), optimistic-7 @depth 2].
        // Server persisted the steered copy at depth 3 (its activePath already
        // held the next step row). Positional matching misses → duplicate.
        const base = thread([
            msg('user1', 'user', { metadata: { depth: 0, slotId: 'user1' } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
            msg('optimistic-7', 'user', { metadata: { depth: 2, slotId: 'optimistic-7' } }),
        ]);
        const real = msg('user-steer-9', 'user', { metadata: { depth: 3, slotId: 'user-steer-9', optimisticId: 'optimistic-7' } });

        const merged = mergeMessageIntoThread(base, real);

        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user-steer-9']);
        // The real row adopts the bubble's slotId so the card keeps its render key.
        expect(merged.messages[2].metadata?.slotId).toBe('optimistic-7');
    });

    it('the persisted steer row keeps its steering flag when it claims the optimistic bubble', () => {
        // liveTail.ts reads metadata.steering to keep the streaming reply live
        // while an inserted message trails it; the claim must not drop it.
        const base = thread([
            msg('user1', 'user', { metadata: { depth: 0, slotId: 'user1' } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
            msg('optimistic-7', 'user', { metadata: { depth: 2, slotId: 'optimistic-7', steering: true } }),
        ]);
        const real = msg('user-steer-9', 'user', {
            metadata: { depth: 2, slotId: 'user-steer-9', optimisticId: 'optimistic-7', steering: true },
        });

        const merged = mergeMessageIntoThread(base, real);

        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user-steer-9']);
        expect(merged.messages[2].metadata?.steering).toBe(true);
    });

    it('an optimisticId claiming an already-gone bubble appends normally (no false replace of real rows)', () => {
        const base = thread([msg('user1', 'user', { metadata: { depth: 0, slotId: 'user1' } })]);
        const real = msg('user-steer-9', 'user', { metadata: { depth: 1, slotId: 'user-steer-9', optimisticId: 'optimistic-gone' } });

        const merged = mergeMessageIntoThread(base, real);

        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'user-steer-9']);
    });

    it('depth fallback requires matching role: a streaming assistant row must not swallow the user bubble', () => {
        const base = thread([
            msg('user1', 'user', { metadata: { depth: 0, slotId: 'user1' } }),
            msg('optimistic-7', 'user', { metadata: { depth: 1, slotId: 'optimistic-7' } }),
        ]);
        // Next assistant step row lands at the same depth the bubble occupies locally.
        const assistantRow = msg('assistant2', 'assistant', { metadata: { depth: 1, slotId: 'assistant2' } });

        const merged = mergeMessageIntoThread(base, assistantRow);

        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'optimistic-7', 'assistant2']);
    });

    it('a snapshot whose persisted row claims the bubble by optimisticId supersedes it (missed-broadcast heal)', () => {
        // message_added never arrived (WS hiccup / thread switched away); the
        // entry snapshot contains the real row. Slot occupancy can never prove
        // supersession here (fresh slotId) — the optimisticId claim must.
        const requestedAt = Date.now();
        const live = thread([msg('user1', 'user'), msg('optimistic-7', 'user', { metadata: { depth: 1, slotId: 'optimistic-7' } })]);
        const snap = thread([
            msg('user1', 'user'),
            msg('user-steer-9', 'user', { metadata: { depth: 1, slotId: 'user-steer-9', optimisticId: 'optimistic-7' } }),
        ]);

        const { thread: healed } = reconcileSnapshot(live, snap, requestedAt);

        expect(healed.messages.map(m => m.id)).toEqual(['user1', 'user-steer-9']);
    });

    it('a snapshot without the claim still keeps an unclaimed bubble (real counterpart not broadcast yet)', () => {
        const requestedAt = Date.now();
        const live = thread([msg('user1', 'user'), msg('optimistic-7', 'user', { metadata: { depth: 1, slotId: 'optimistic-7' } })]);
        const snap = thread([msg('user1', 'user')]);

        const { thread: kept } = reconcileSnapshot(live, snap, requestedAt);

        expect(kept.messages.map(m => m.id)).toEqual(['user1', 'optimistic-7']);
    });
});

// ===========================================================================
// The renderer fold-in precedence (ChatLayout's swrThread effect crux).
//
// This three-way decision is where the "vanish / clobber" P0 family kept
// regressing for over a year. It now lives as one pure function so a future
// edit that reorders or drops a condition fails a test here instead of
// shipping the bug again. Every branch and every marquee failure mode is
// pinned below.
// ===========================================================================
describe('decideSnapshotApplication (renderer fold-in precedence — P0 crux)', () => {
    it('exhaustive truth table: BLOCK only when there is no genuine fetch, no live state, and this is not the owning handshake', () => {
        // [isGenuineFetch, hasLiveState, isNewChatHandshake] -> expected branch
        const cases: Array<[boolean, boolean, boolean, SnapshotApplication]> = [
            [true, true, true, 'reconcile'],
            [true, true, false, 'reconcile'],
            [true, false, true, 'reconcile'],
            [true, false, false, 'reconcile'], // a genuine fetch heals even a switch that cleared live state
            [false, true, true, 'cache-metadata'],
            [false, true, false, 'cache-metadata'], // isGenerating flip / writeback while viewing
            [false, false, true, 'cache-metadata'], // the owning new-chat handshake seeds from cache
            [false, false, false, 'block'], // stale cache for a freshly-entered route: never seed
        ];
        for (const [isGenuineFetch, hasLiveState, isNewChatHandshake, expected] of cases) {
            expect(
                decideSnapshotApplication({ isGenuineFetch, hasLiveState, isNewChatHandshake }),
                `genuine=${isGenuineFetch} live=${hasLiveState} handshake=${isNewChatHandshake}`
            ).toBe(expected);
        }
    });

    it('genuine fetch reconciles even with no live state (thread-switch heal, A3)', () => {
        expect(decideSnapshotApplication({ isGenuineFetch: true, hasLiveState: false, isNewChatHandshake: false })).toBe('reconcile');
    });

    it('A→B switch race (rule 8): a stale pre-fence cache for freshly-entered B blocks, never seeds submit-capable history', () => {
        const entryFence = 5000;
        // Cache object fetched long before this navigation (or with no stamp at all).
        expect(isGenuineEntryFetch('tB', 'tB', 4000, entryFence, undefined)).toBe(false);
        expect(decideSnapshotApplication({ isGenuineFetch: false, hasLiveState: false, isNewChatHandshake: false })).toBe('block');
    });

    it('switch-back clobber (A4/A5): re-entering a home-created thread with no live state blocks the immortal pre-warm, then heals on the entry refresh', () => {
        const tid = 'tA';
        const prewarm = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, fromNewChatPreview: true } } as Partial<ChatMessage>)], { id: tid });

        // First navigation claims the handshake.
        expect(isActiveNewChatHandshake(tid, 1000, prewarm)).toBe(true);

        // Re-entry: new fence. The same immortal pre-warm object is now ordinary stale cache.
        const reentryFence = 2000;
        const isHandshakeNow = isActiveNewChatHandshake(tid, reentryFence, prewarm);
        expect(isHandshakeNow).toBe(false);
        const isGenuineFetch = isGenuineEntryFetch(tid, tid, undefined, reentryFence, undefined); // no stamp
        expect(decideSnapshotApplication({ isGenuineFetch, hasLiveState: false, isNewChatHandshake: isHandshakeNow })).toBe('block');

        // Entry refresh lands a genuine, post-fence fetch → reconcile.
        const healed = isGenuineEntryFetch(tid, tid, reentryFence + 5, reentryFence, undefined);
        expect(decideSnapshotApplication({ isGenuineFetch: healed, hasLiveState: false, isNewChatHandshake: isHandshakeNow })).toBe('reconcile');
    });

    it('the owning new-chat handshake seeds from cache (cache-metadata), NOT block (A10)', () => {
        expect(decideSnapshotApplication({ isGenuineFetch: false, hasLiveState: false, isNewChatHandshake: true })).toBe('cache-metadata');
    });

    it('isGenerating flag flip mid-stream (A8) is a cache patch: metadata only', () => {
        // Live state present, cache patch carries no fetch stamp.
        const isGenuineFetch = isGenuineEntryFetch('t1', 't1', undefined, 100, undefined);
        expect(decideSnapshotApplication({ isGenuineFetch, hasLiveState: true, isNewChatHandshake: false })).toBe('cache-metadata');
    });

    it('a re-delivered already-applied fetch is treated as a cache patch, not a second reconcile', () => {
        const entryFence = 100;
        const stamp = 150;
        expect(isGenuineEntryFetch('t1', 't1', stamp, entryFence, undefined)).toBe(true); // first delivery
        expect(isGenuineEntryFetch('t1', 't1', stamp, entryFence, stamp)).toBe(false); // same stamp already applied
        expect(decideSnapshotApplication({ isGenuineFetch: false, hasLiveState: true, isNewChatHandshake: false })).toBe('cache-metadata');
    });
});

describe('isGenuineEntryFetch (genuine, not-yet-applied server fetch for the current entry)', () => {
    it('accepts a post-fence stamped fetch for this thread that has not been applied', () => {
        expect(isGenuineEntryFetch('t1', 't1', 201, 200, undefined)).toBe(true);
    });

    it('rejects a pre-fence fetch, a missing stamp (cache object), a thread mismatch (keepPreviousData), an already-applied stamp, and an out-of-order older stamp', () => {
        expect(isGenuineEntryFetch('t1', 't1', 199, 200, undefined)).toBe(false);
        expect(isGenuineEntryFetch('t1', 't1', undefined, 200, undefined)).toBe(false);
        expect(isGenuineEntryFetch('other', 't1', 201, 200, undefined)).toBe(false);
        expect(isGenuineEntryFetch('t1', 't1', 201, 200, 201)).toBe(false);
        expect(isGenuineEntryFetch('t1', 't1', 201, 200, 250)).toBe(false);
    });
});

// ===========================================================================
// End-to-end replays of the marquee failure modes. Each drives the actual
// trigger sequence through the SAME decision + ledger primitives ChatLayout
// uses (via foldIn), and — per the PM-121 lesson that "switch away and back
// restores it" masked regressions — asserts final state on BOTH the live path
// and the rebuild (fresh-fetch) path.
// ===========================================================================
describe('e2e replay: first-turn vanish (A1)', () => {
    it('handshake seed → real user → streamed assistant → isGenerating flag patch keeps everything (live + rebuild)', () => {
        const tid = 't1';
        const entryFence = 1000;

        // 1. Main.tsx pre-warms one optimistic user and navigates. This entry owns the handshake.
        const prewarm = thread([
            msg('optimistic-1', 'user', { metadata: { depth: 0, slotId: 'optimistic-1', fromNewChatPreview: true } } as Partial<ChatMessage>),
        ]);
        const isHandshake = isActiveNewChatHandshake(tid, entryFence, prewarm);
        expect(isHandshake).toBe(true);
        let live = foldIn(null, prewarm, { entryFence, isNewChatHandshake: isHandshake });
        expect(live!.messages.map(m => m.id)).toEqual(['optimistic-1']); // seeded, not blocked

        // 2. Real user arrives over WS — merge replaces the optimistic at depth 0.
        markLiveWrite('user1');
        live = mergeMessageIntoThread(live!, msg('user1', 'user', { metadata: { depth: 0 } }));
        expect(live.messages.map(m => m.id)).toEqual(['user1']);

        // 3. Assistant streams in.
        markLiveWrite('assistant1');
        live = mergeMessageIntoThread(live, msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }));
        expect(live.messages.map(m => m.id)).toEqual(['user1', 'assistant1']);

        // 4. Generation ends: the FROZEN pre-warm object gets an isGenerating patch,
        //    re-firing the fold-in as a cache patch with live state present.
        const frozenPatch = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, fromNewChatPreview: true } } as Partial<ChatMessage>)], {
            isGenerating: false,
        } as Partial<ChatThreadWithMessages>);
        const afterPatch = foldIn(live, frozenPatch, { entryFence, isNewChatHandshake: isActiveNewChatHandshake(tid, entryFence, frozenPatch) });
        expect(afterPatch!.messages.map(m => m.id)).toEqual(['user1', 'assistant1']); // streamed reply survives
        expect(afterPatch!.isGenerating).toBe(false); // metadata still applied
        expect(findIllegitimatelyLostMessages(live, afterPatch!)).toEqual([]); // VanishGuard silent

        // 5. Rebuild path: a genuine entry fetch afterwards keeps both, too.
        const serverSnap = thread([
            msg('user1', 'user', { metadata: { depth: 0 } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
        ]);
        const rebuilt = foldIn(afterPatch, serverSnap, { fetchRequestedAt: entryFence + 500, entryFence, isNewChatHandshake: false });
        expect(rebuilt!.messages.map(m => m.id)).toEqual(['user1', 'assistant1']);
    });
});

describe('e2e replay: second-turn wipe (A2)', () => {
    it('submitting turn 2 while a frozen pre-warm resurfaces keeps the whole prior turn (live + rebuild)', () => {
        const tid = 't1';
        const entryFence = 1000;
        // Turn 1 already live: real user1 + assistant1. Turn 2's optimistic user just inserted.
        markLiveWrite('user1');
        markLiveWrite('assistant1');
        const live = thread([
            msg('user1', 'user', { metadata: { depth: 0 } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
            msg('optimistic-2', 'user', { metadata: { depth: 2, slotId: 'optimistic-2' } }),
        ]);

        // The frozen 1-message pre-warm resurfaces as a cache patch (isGenerating flip).
        const frozen = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, fromNewChatPreview: true } } as Partial<ChatMessage>)], {
            isGenerating: true,
        } as Partial<ChatThreadWithMessages>);
        const afterPatch = foldIn(live, frozen, { entryFence, isNewChatHandshake: isActiveNewChatHandshake(tid, entryFence, frozen) });
        expect(afterPatch!.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'optimistic-2']);

        // Real user2 (same depth as the optimistic) arrives — replaces the placeholder, keeps history.
        markLiveWrite('user2');
        const withRealUser2 = mergeMessageIntoThread(afterPatch!, msg('user2', 'user', { metadata: { depth: 2, slotId: 'optimistic-2' } }));
        expect(withRealUser2.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user2']);
        // The prior turn's user must NOT be eaten (the role-only-fallback half of the P0).
        expect(findIllegitimatelyLostMessages(live, withRealUser2)).toEqual([]);

        // Rebuild path: a genuine 4-message fetch keeps everything.
        markLiveWrite('assistant2');
        const withAssistant2 = mergeMessageIntoThread(withRealUser2, msg('assistant2', 'assistant', { metadata: { depth: 3, slotId: 'assistant2' } }));
        const serverSnap = thread([
            msg('user1', 'user', { metadata: { depth: 0 } }),
            msg('assistant1', 'assistant', { metadata: { depth: 1, slotId: 'assistant1' } }),
            msg('user2', 'user', { metadata: { depth: 2, slotId: 'optimistic-2' } }),
            msg('assistant2', 'assistant', { metadata: { depth: 3, slotId: 'assistant2' } }),
        ]);
        const rebuilt = foldIn(withAssistant2, serverSnap, { fetchRequestedAt: entryFence + 500, entryFence, isNewChatHandshake: false });
        expect(rebuilt!.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user2', 'assistant2']);
    });
});

describe('e2e replay: switch-back clobber (A4) — the 2026-07-20 recurrence', () => {
    it('re-entering a home-created thread while another generates shows all messages, never the stale 1-message array', () => {
        // NB: the msg() factory stamps threadId 't1', and mergeMessageIntoThread
        // guards thread.id === newMessage.threadId — so the thread id must be 't1'
        // for the streaming-merge step to actually apply.
        const tid = 't1';
        const prewarm = thread([msg('optimistic-1', 'user', { metadata: { depth: 0, fromNewChatPreview: true } } as Partial<ChatMessage>)], { id: tid });

        // First navigation into tA claimed the handshake (fence 1000) and built full state.
        expect(isActiveNewChatHandshake(tid, 1000, prewarm)).toBe(true);

        // User goes home, creates thread C; while C generates, switches BACK to tA.
        // Route entry clears live state (prev=null) and mints a fresh fence. The immortal
        // pre-warm object is still under the SWR key.
        const reentryFence = 2000;
        const isHandshakeNow = isActiveNewChatHandshake(tid, reentryFence, prewarm);
        expect(isHandshakeNow).toBe(false);

        // The bug was adopting the 1-message array here. The fix blocks instead.
        const blocked = foldIn(null, prewarm, { entryFence: reentryFence, isNewChatHandshake: isHandshakeNow });
        expect(blocked).toBeNull();

        // The entry refresh lands the genuine, complete server fetch → all four messages.
        const serverSnap = thread(
            [
                msg('uA1', 'user', { metadata: { depth: 0 } }),
                msg('aA1', 'assistant', { metadata: { depth: 1, slotId: 'aA1' } }),
                msg('uA2', 'user', { metadata: { depth: 2 } }),
                msg('aA2', 'assistant', { metadata: { depth: 3, slotId: 'aA2' } }),
            ],
            { id: tid }
        );
        const rebuilt = foldIn(null, serverSnap, { fetchRequestedAt: reentryFence + 10, entryFence: reentryFence, isNewChatHandshake: false });
        expect(rebuilt!.messages.map(m => m.id)).toEqual(['uA1', 'aA1', 'uA2', 'aA2']);

        // The still-running turn keeps streaming into aA2 (in-place live update) — the
        // reply stays in its OWN slot, not the previous assistant's, and nothing is lost.
        markLiveWrite('aA2');
        const aA2Updated: ChatMessage = {
            ...msg('aA2', 'assistant', { metadata: { depth: 3, slotId: 'aA2' } }),
            message: { id: 'aA2', role: 'assistant', parts: [{ type: 'text', text: 'aA2 streamed further' }] },
        };
        const streamed = mergeMessageIntoThread(rebuilt!, aA2Updated);
        expect(streamed.messages.map(m => m.id)).toEqual(['uA1', 'aA1', 'uA2', 'aA2']);
        expect((streamed.messages[3].message.parts![0] as { text: string }).text).toBe('aA2 streamed further');
        expect(findIllegitimatelyLostMessages(rebuilt!, streamed)).toEqual([]);
    });
});

describe('tombstone durability (deleted messages never resurrect)', () => {
    it('a deleted message stays gone across a cache-metadata patch, a stale reconcile, and the vanish guard', () => {
        markLiveWrite('gone1');
        addTombstone('gone1');
        // It was live; a naive guard would try to resurrect it.
        const prev = thread([msg('user1', 'user'), msg('gone1', 'assistant')]);
        const next = thread([msg('user1', 'user')]);
        expect(findIllegitimatelyLostMessages(prev, next)).toEqual([]); // tombstoned → not resurrected

        // A stale server snapshot that still lists it must not bring it back.
        const { thread: reconciled } = reconcileSnapshot(next, thread([msg('user1', 'user'), msg('gone1', 'assistant')]), Date.now());
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1']);

        // Initial-mount cache adoption also filters tombstones.
        const adopted = applyCacheMetadata(null, thread([msg('user1', 'user'), msg('gone1', 'assistant')]));
        expect(adopted.messages.map(m => m.id)).toEqual(['user1']);
    });
});

describe('atomic retry replacement (rule 9, B25): a thread switch racing a retry', () => {
    afterEach(() => {
        vi.useRealTimers();
    });

    const T0 = Date.parse('2026-11-10T00:00:00.000Z');
    const live = () =>
        thread([
            msg('user1', 'user', { metadata: { slotId: 'slot-u1' } }),
            msg('assistant1', 'assistant', { metadata: { slotId: 'slot-1' } }),
            msg('user2', 'user', { metadata: { slotId: 'slot-u2' } }),
            msg('assistant2', 'assistant', { metadata: { slotId: 'slot-a2' } }),
        ]);
    const replacement = msg('assistant1-v2', 'assistant', { metadata: { slotId: 'slot-1', versionIndex: 1 } });

    function startRetry() {
        vi.useFakeTimers();
        vi.setSystemTime(T0);
        for (const id of ['user1', 'assistant1', 'user2', 'assistant2']) markLiveWrite(id);
        vi.setSystemTime(T0 + 1000);
        markPendingReplacement('assistant1');
    }

    it('a snapshot from BEFORE the commit (the old path) keeps the turn, and the replacement then lands cleanly', () => {
        startRetry();
        const prev = live();
        const requestedAt = T0 + 2000;
        vi.setSystemTime(requestedAt + 10);
        const { thread: reconciled, dropped } = reconcileSnapshot(prev, live(), requestedAt);
        expect(dropped).toEqual([]);
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user2', 'assistant2']);

        vi.setSystemTime(T0 + 3000);
        markLiveWrite(replacement.id);
        const merged = mergeMessageIntoThread(reconciled, replacement);
        clearPendingReplacement('assistant1');
        expect(merged.messages.map(m => m.id)).toEqual(['user1', 'assistant1-v2']);
        expect(findIllegitimatelyLostMessages(reconciled, merged)).toEqual([]);
    });

    it('a snapshot from AFTER the commit (truncated path + replacement) matches the live state', () => {
        startRetry();
        vi.setSystemTime(T0 + 3000);
        markLiveWrite(replacement.id);
        const prev = mergeMessageIntoThread(live(), replacement);
        clearPendingReplacement('assistant1');
        const requestedAt = T0 + 4000;
        vi.setSystemTime(requestedAt + 10);
        const snapshot = thread([msg('user1', 'user', { metadata: { slotId: 'slot-u1' } }), replacement]);
        const { thread: reconciled, dropped } = reconcileSnapshot(prev, snapshot, requestedAt);
        expect(dropped).toEqual([]);
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1', 'assistant1-v2']);
        expect(findIllegitimatelyLostMessages(prev, reconciled)).toEqual([]);
    });

    it('the destructive midpoint (path truncated, replacement not on it) would drop the live replacement — why the server must never expose it', () => {
        startRetry();
        vi.setSystemTime(T0 + 3000);
        markLiveWrite(replacement.id);
        const prev = mergeMessageIntoThread(live(), replacement);
        clearPendingReplacement('assistant1');
        const requestedAt = T0 + 4000;
        vi.setSystemTime(requestedAt + 10);
        const midpoint = thread([msg('user1', 'user', { metadata: { slotId: 'slot-u1' } })]);
        const { thread: reconciled, dropped } = reconcileSnapshot(prev, midpoint, requestedAt);
        // The ledger takes a post-write fetch as authoritative: the client
        // cannot tell a midpoint from a real removal. Only the one-transaction
        // write (truncate + insert + append) keeps this snapshot from existing.
        expect(dropped).toEqual(['assistant1-v2']);
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1']);
    });
});

// A message the list held goes back where it stood, not at the end. A fetch
// that lacked the user's message (or the vanish guard putting it back)
// appended it below the reply streaming to it; that reply, no longer last,
// read as the end of the answer before it, its thinking as answer text, with
// the question under it (X: @JonahFu, after a compaction).
describe('held messages keep their place', () => {
    it('a live-written message the snapshot lacks stays before the rows that followed it', () => {
        const requestedAt = Date.now() - 1000;
        markLiveWrite('user2');
        const prev = thread([msg('user1', 'user'), msg('assistant1', 'assistant'), msg('user2', 'user'), msg('compaction1', 'assistant'), msg('assistant2', 'assistant')]);
        const snapshot = thread([msg('user1', 'user'), msg('assistant1', 'assistant'), msg('compaction1', 'assistant'), msg('assistant2', 'assistant')]);
        const { thread: reconciled, dropped } = reconcileSnapshot(prev, snapshot, requestedAt);
        expect(dropped).toEqual([]);
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'user2', 'compaction1', 'assistant2']);
    });

    it('an unclaimed optimistic message stays in place; several keep their order', () => {
        const requestedAt = Date.now() - 1000;
        markLiveWrite('user3');
        const prev = thread([msg('assistant1', 'assistant'), msg('optimistic-7', 'user', { metadata: { optimisticId: 'optimistic-7', depth: 1 } }), msg('user3', 'user', { metadata: { depth: 2 } }), msg('assistant2', 'assistant')]);
        const snapshot = thread([msg('assistant1', 'assistant'), msg('assistant2', 'assistant')]);
        const { thread: reconciled } = reconcileSnapshot(prev, snapshot, requestedAt);
        expect(reconciled.messages.map(m => m.id)).toEqual(['assistant1', 'optimistic-7', 'user3', 'assistant2']);
    });

    it('a held message that was last stays last', () => {
        const prev = thread([msg('user1', 'user'), msg('assistant1', 'assistant'), msg('optimistic-8', 'user', { metadata: { optimisticId: 'optimistic-8' } })]);
        const snapshot = thread([msg('user1', 'user'), msg('assistant1', 'assistant'), msg('assistant1b', 'assistant')]);
        const { thread: reconciled } = reconcileSnapshot(prev, snapshot, Date.now());
        expect(reconciled.messages.map(m => m.id)).toEqual(['user1', 'assistant1', 'assistant1b', 'optimistic-8']);
    });

    it('the vanish guard restores a message where it stood', () => {
        markLiveWrite('user2');
        const prev = thread([msg('assistant1', 'assistant'), msg('user2', 'user'), msg('compaction1', 'assistant'), msg('assistant2', 'assistant')]);
        const next = thread([msg('assistant1', 'assistant'), msg('compaction1', 'assistant'), msg('assistant2', 'assistant')]);
        const lost = findIllegitimatelyLostMessages(prev, next);
        expect(restoreLostMessages(next, lost, prev).messages.map(m => m.id)).toEqual(['assistant1', 'user2', 'compaction1', 'assistant2']);
    });
});

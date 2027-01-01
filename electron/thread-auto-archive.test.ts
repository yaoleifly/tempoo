import { describe, expect, it } from 'vitest';
import {
    AUTO_ARCHIVE_CANDIDATES_SQL,
    ThreadAutoArchiver,
    autoArchiveDays,
    followUpPatch,
    revivePatch,
    sweepInactiveThreads,
    type AutoArchiveCandidate,
    type AutoArchiveStore,
} from './thread-auto-archive';

const NOW = new Date('2026-11-27T12:00:00.000Z');
const daysAgo = (d: number) => new Date(NOW.getTime() - d * 86400000).toISOString();

function row(id: string, over: Partial<AutoArchiveCandidate> & { meta?: Record<string, unknown> } = {}): AutoArchiveCandidate {
    const { meta, ...rest } = over;
    return {
        id,
        title: 'A chat',
        metadata: JSON.stringify(meta ?? {}),
        is_generating: 0,
        is_favorited: 0,
        is_favorite_pinned: 0,
        sidebar_pin_slot: null,
        prompt_app_id: null,
        updated_at: daysAgo(10),
        last_message_at: daysAgo(10),
        ...rest,
    };
}

/** An in-memory chat_threads: candidates() applies the SQL's updated_at pre-filter. */
function memStore(rows: AutoArchiveCandidate[]) {
    const byId = new Map(rows.map(r => [r.id, { ...r }]));
    const store: AutoArchiveStore & { meta(id: string): Record<string, unknown>; updatedAt(id: string): string | null } = {
        candidates: cutoff => [...byId.values()].filter(r => (r.updated_at ?? '') < cutoff).map(r => ({ ...r })),
        patchMetadata: (id, patch) => {
            const r = byId.get(id);
            if (!r) return undefined;
            r.metadata = JSON.stringify({ ...JSON.parse(r.metadata || '{}'), ...patch });
            return { id, metadata: JSON.parse(r.metadata) };
        },
        meta: id => JSON.parse(byId.get(id)!.metadata || '{}'),
        updatedAt: id => byId.get(id)!.updated_at,
    };
    return store;
}

describe('autoArchiveDays', () => {
    it('is off unless a positive number', () => {
        expect(autoArchiveDays(undefined)).toBe(0);
        expect(autoArchiveDays({})).toBe(0);
        expect(autoArchiveDays({ chat: {} })).toBe(0);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: 0 } })).toBe(0);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: -3 } })).toBe(0);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: 'off' } })).toBe(0);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: null } })).toBe(0);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: 7 } })).toBe(7);
        expect(autoArchiveDays({ chat: { autoArchiveInactiveDays: '3' } })).toBe(3);
    });
});

describe('sweepInactiveThreads', () => {
    it('archives a chat idle past N days and keeps the status it came from', () => {
        const store = memStore([
            row('old'),
            row('done', { meta: { gtdStatus: 'done' } }),
            row('fresh', { updated_at: daysAgo(1), last_message_at: daysAgo(1) }),
        ]);
        const sent: unknown[] = [];
        const ids = sweepInactiveThreads(store, 7, NOW, { broadcast: r => sent.push(r) });
        expect(ids.sort()).toEqual(['done', 'old']);
        expect(store.meta('old')).toMatchObject({ gtdStatus: 'archived', archivedFrom: 'inbox', autoArchivedAt: NOW.toISOString() });
        expect(store.meta('done')).toMatchObject({ gtdStatus: 'archived', archivedFrom: 'done' });
        expect(store.meta('fresh').gtdStatus).toBeUndefined();
        expect(sent).toHaveLength(2);
    });

    it('judges by the last message as well as updatedAt', () => {
        const store = memStore([row('msg', { updated_at: daysAgo(30), last_message_at: daysAgo(2) })]);
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual([]);
        expect(sweepInactiveThreads(store, 1, NOW)).toEqual(['msg']);
    });

    it('changes nothing when off', () => {
        const store = memStore([row('old', { updated_at: daysAgo(400), last_message_at: daysAgo(400) })]);
        for (const days of [0, -1, NaN]) expect(sweepInactiveThreads(store, days, NOW)).toEqual([]);
        expect(store.meta('old')).toEqual({});
    });

    it('leaves the exempt ones alone', () => {
        const store = memStore([
            row('fav', { is_favorited: 1 }),
            row('favpin', { is_favorite_pinned: 1 }),
            row('pinned', { sidebar_pin_slot: 0 }),
            row('generating', { is_generating: 1 }),
            row('busy'),
            row('todo', { meta: { gtdStatus: 'todo' } }),
            row('doing', { meta: { gtdStatus: 'in_progress' } }),
            row('already', { meta: { gtdStatus: 'archived', archivedFrom: 'inbox' } }),
            row('cron', { meta: { isCron: true } }),
            row('cronTitle', { title: '⏰ Cron: daily digest' }),
            row('app', { prompt_app_id: 'pa1' }),
            row('team', { meta: { teamChannel: { id: 'c1' } } }),
            row('lane', { meta: { botLane: { botId: 'alma', roomThreadId: 'r1' } } }),
            row('badMeta', { metadata: '[1,2]' }),
        ]);
        const ids = sweepInactiveThreads(store, 7, NOW, { busy: id => id === 'busy' });
        expect(ids).toEqual([]);
    });

    it('archives threads with empty-string prompt_app_id while exempting real prompt apps', () => {
        const store = memStore([
            row('emptyApp', { prompt_app_id: '' }),
            row('realApp', { prompt_app_id: 'pa1' }),
        ]);
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual(['emptyApp']);
    });

    it('does not undo an Unarchive until something new happens', () => {
        const store = memStore([row('back', { meta: { gtdStatus: 'inbox', autoArchivedAt: daysAgo(3) } })]);
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual([]);
        // A message after that archive: eligible again once it too is old.
        const store2 = memStore([
            row('back', { updated_at: daysAgo(9), last_message_at: daysAgo(9), meta: { gtdStatus: 'inbox', autoArchivedAt: daysAgo(20) } }),
        ]);
        expect(sweepInactiveThreads(store2, 7, NOW)).toEqual(['back']);
    });

    it('writes metadata only — never the messages, activePath or updatedAt', () => {
        const store = memStore([row('t', { meta: { activePath: ['m1', 'm2'], gtdStatus: 'inbox' } })]);
        const before = store.updatedAt('t');
        sweepInactiveThreads(store, 7, NOW);
        expect(store.meta('t').activePath).toEqual(['m1', 'm2']);
        expect(store.updatedAt('t')).toBe(before);
    });

    it('pre-filters by updated_at in SQL and reads the last message time', () => {
        expect(AUTO_ARCHIVE_CANDIDATES_SQL).toMatch(/WHERE t\.updated_at < \?/);
        expect(AUTO_ARCHIVE_CANDIDATES_SQL).toMatch(/MAX\(m\.created_at\)/);
    });
});

describe('revivePatch', () => {
    it('a new message brings an archived chat back to the status it had, else inbox', () => {
        expect(revivePatch({ gtdStatus: 'archived', archivedFrom: 'inbox' })).toEqual({ gtdStatus: 'inbox', archivedFrom: null });
        expect(revivePatch({ gtdStatus: 'archived', archivedFrom: 'todo' })).toEqual({ gtdStatus: 'todo', archivedFrom: null });
        expect(revivePatch({ gtdStatus: 'archived', archivedFrom: 'done' })).toEqual({ gtdStatus: 'inbox', archivedFrom: null });
        expect(revivePatch({ gtdStatus: 'done', labelIds: ['x'] })).toEqual({ gtdStatus: 'inbox' });
        expect(revivePatch({ gtdStatus: 'archived' })).toEqual({ gtdStatus: 'inbox', archivedFrom: null });
        expect(revivePatch({ gtdStatus: 'archived', archivedFrom: '' })).toEqual({ gtdStatus: 'inbox', archivedFrom: null });
        expect(revivePatch({ gtdStatus: 'inbox' })).toBeNull();
        expect(revivePatch({ gtdStatus: 'todo' })).toBeNull();
        expect(revivePatch(null)).toBeNull();
    });

    it('an auto-archived, revived chat is archived again only after its new message goes stale', () => {
        const store = memStore([row('r')]);
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual(['r']);
        const revive = revivePatch(store.meta('r'))!;
        store.patchMetadata('r', revive);
        expect(store.meta('r').gtdStatus).toBe('inbox');
        // Same moment, nothing new since the archive: left alone.
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual([]);
    });
});

describe('followUpPatch', () => {
    it("lists a routine's run once the person writes in it", () => {
        expect(followUpPatch({ isCron: true, cronFor: 'home' }, null)).toEqual({ cronFollowUp: true });
        expect(followUpPatch({ isCron: true }, { gtdStatus: 'inbox' })).toEqual({ gtdStatus: 'inbox', cronFollowUp: true });
        expect(followUpPatch({ isCron: true, cronFollowUp: true }, null)).toBeNull();
        expect(followUpPatch({ cronFor: 'home' }, null)).toBeNull();
        expect(followUpPatch(null, null)).toBeNull();
    });
});

describe('ThreadAutoArchiver', () => {
    it('runs a pass on kick with the current setting and survives a failing store', () => {
        let days = 0;
        const store = memStore([row('a')]);
        const a = new ThreadAutoArchiver({ days: () => days, store: () => store, broadcast: () => {}, now: () => NOW });
        expect(a.run()).toEqual([]);
        days = 3;
        expect(a.run()).toEqual(['a']);
        const broken = new ThreadAutoArchiver({
            days: () => 3,
            store: () => ({
                candidates: () => {
                    throw new Error('db gone');
                },
                patchMetadata: () => undefined,
            }),
            broadcast: () => {},
        });
        expect(broken.run()).toEqual([]);
    });

    it('uses wall-clock time across sleep/wake instead of waiting for a full monotonic interval', () => {
        let now = new Date('2026-11-27T12:00:00.000Z');
        // Thread is 2 days old at start; threshold is 3 days.
        const store = memStore([row('sleepy', { updated_at: daysAgo(2), last_message_at: daysAgo(2) })]);
        const a = new ThreadAutoArchiver({
            days: () => 3,
            store: () => store,
            broadcast: () => {},
            now: () => now,
            intervalMs: 60 * 60 * 1000,
        });
        expect(a.run()).toEqual([]);
        // 30 minutes later: wall-clock interval not reached yet.
        now = new Date(now.getTime() + 30 * 60 * 1000);
        expect(a.check()).toEqual([]);
        // Wake 2 days later: check() sees >= 1h wall-clock elapsed and archives the now-4-day-old thread.
        now = new Date(NOW.getTime() + 2 * 86400000);
        expect(a.check()).toEqual(['sleepy']);
        expect(store.meta('sleepy').gtdStatus).toBe('archived');
    });
});

describe("a bot's own chat (Discord: cheng)", () => {
    it('stays out of Archived', () => {
        const store = memStore([row('dm', { meta: { botDm: { botId: 'b' } } }), row('old')]);
        expect(sweepInactiveThreads(store, 7, NOW)).toEqual(['old']);
        expect(AUTO_ARCHIVE_CANDIDATES_SQL).toMatch(/NOT EXISTS \(SELECT 1 FROM bots b WHERE b\.dm_thread_id = t\.id\)/);
    });
});

/**
 * Auto-archive inactive chats (chat.autoArchiveInactiveDays, Off by default).
 *
 * A chat with no new message for N days is archived the way a person
 * archives one: metadata.gtdStatus = 'archived' with archivedFrom = the status
 * it had, so GTD mode shows it under Archived and Simple/Projects modes take
 * it out of the list into the Archived shelf (desktop ux38_archive.go). Every
 * client reads the same metadata; the write is metadata only, skipUpdatedAt,
 * and goes out as thread_updated — it never touches the message array or
 * activePath (CLAUDE.md, postmortem/011).
 *
 * Left alone: favorited and pinned chats, one still generating, GTD To Do and
 * In Progress, Cron / prompt-app / team-channel / room-lane threads (never in the list),
 * and one this pass archived before and someone brought back with nothing
 * new since (autoArchivedAt >= its last activity) — Unarchive must stick.
 *
 * A user message sent in an archived chat brings it back (reviveArchivedThread,
 * from prepareTurn).
 *
 * The Go server (server-go internal/threadshttp autoarchive.go) runs the same
 * sweep when it is in front; ALMA_GO_THREAD_AUTO_ARCHIVE=1 then keeps this one
 * idle.
 */

import { isBotLaneThread } from './bot-lane';

export const AUTO_ARCHIVE_SETTING = 'chat.autoArchiveInactiveDays';
/** The choices Settings offers (0 = Off). Any positive number works from the CLI. */
export const AUTO_ARCHIVE_CHOICES = [0, 1, 3, 7, 30] as const;
export const AUTO_ARCHIVE_INTERVAL_MS = 60 * 60 * 1000;
/** Wall-clock poll interval so laptop sleep does not stall an hourly timer across days. */
export const AUTO_ARCHIVE_CHECK_INTERVAL_MS = 60 * 1000;
const DAY_MS = 24 * 60 * 60 * 1000;
const MAX_DAYS = 3650;

/** The setting's days, 0 when off or not a positive number. */
export function autoArchiveDays(settings: unknown): number {
    const chat = (settings as { chat?: { autoArchiveInactiveDays?: unknown } } | null | undefined)?.chat;
    let v = chat?.autoArchiveInactiveDays;
    if (typeof v === 'string' && v.trim() !== '') v = Number(v);
    if (typeof v !== 'number' || !Number.isFinite(v) || v <= 0) return 0;
    return Math.min(v, MAX_DAYS);
}

/** One chat_threads row as the sweep reads it (snake_case: raw SQL). */
export interface AutoArchiveCandidate {
    id: string;
    title: string | null;
    metadata: string | null;
    is_generating: number | null;
    is_favorited: number | null;
    is_favorite_pinned: number | null;
    sidebar_pin_slot: number | null;
    prompt_app_id: string | null;
    updated_at: string | null;
    last_message_at: string | null;
}

/**
 * The rows the sweep looks at: last touched before the cutoff. A thread's
 * updated_at moves with every message, so this is the cheap pre-filter; the
 * last message's time is checked again per row.
 */
export const AUTO_ARCHIVE_CANDIDATES_SQL = `SELECT t.id, t.title, t.metadata, t.is_generating, t.is_favorited, t.is_favorite_pinned,
       t.sidebar_pin_slot, t.prompt_app_id, t.updated_at,
       (SELECT MAX(m.created_at) FROM chat_messages m WHERE m.thread_id = t.id) AS last_message_at
  FROM chat_threads t
 WHERE t.updated_at < ?
   AND NOT EXISTS (SELECT 1 FROM bots b WHERE b.dm_thread_id = t.id)`;

function parseMeta(raw: string | null): Record<string, unknown> | null {
    if (raw == null || raw === '') return {};
    try {
        const v = JSON.parse(raw);
        return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
    } catch {
        return null;
    }
}

function truthy(v: unknown): boolean {
    return !(v === undefined || v === null || v === false || v === 0 || v === '');
}

function later(a: string | null, b: string | null): string {
    const x = a ?? '';
    const y = b ?? '';
    return x > y ? x : y;
}

/**
 * The patch that archives row now, or null when it stays. `busy` is the
 * generation registry's view (a DB flag can lag).
 */
export function autoArchivePatch(
    row: AutoArchiveCandidate,
    cutoffIso: string,
    nowIso: string,
    busy?: (id: string) => boolean
): Record<string, unknown> | null {
    const meta = parseMeta(row.metadata);
    if (!meta) return null; // not an object: leave it to a person
    const status = typeof meta.gtdStatus === 'string' && meta.gtdStatus !== '' ? meta.gtdStatus : 'inbox';
    if (status === 'archived' || status === 'todo' || status === 'in_progress') return null;
    if (truthy(row.is_favorited) || truthy(row.is_favorite_pinned) || row.sidebar_pin_slot != null) return null;
    if (truthy(row.is_generating) || busy?.(row.id)) return null;
    if ((row.prompt_app_id != null && row.prompt_app_id !== '') || truthy(meta.isCron) || (row.title ?? '').startsWith('⏰ Cron:')) return null;
    // A bot's own chat stays: the sidebar's Bots group opens it (Discord: cheng).
    if (truthy(meta.teamChannel) || isBotLaneThread({ metadata: meta }) || truthy(meta.botDm)) return null;
    const last = later(row.updated_at, row.last_message_at);
    if (last === '' || last >= cutoffIso) return null;
    // Archived here once and brought back with nothing new since: it stays.
    if (typeof meta.autoArchivedAt === 'string' && meta.autoArchivedAt >= last) return null;
    return { gtdStatus: 'archived', archivedFrom: status, autoArchivedAt: nowIso };
}

export interface AutoArchiveStore {
    candidates(cutoffIso: string): AutoArchiveCandidate[];
    /** Merge patch into the thread's metadata without moving updatedAt; the row after, for the broadcast. */
    patchMetadata(id: string, patch: Record<string, unknown>): unknown;
    /** Optional: cascade `archived` to non-generating Lead children after a parent is auto-archived. */
    cascadeLeadArchive?(parentId: string, nowIso: string): unknown[];
}

/** One pass: archives what has been idle `days` days; returns the archived rows. */
export function sweepInactiveThreads(
    store: AutoArchiveStore,
    days: number,
    now: Date,
    opts?: { busy?: (id: string) => boolean; broadcast?: (row: unknown) => void }
): string[] {
    if (!(days > 0)) return [];
    const cutoffIso = new Date(now.getTime() - days * DAY_MS).toISOString();
    const nowIso = now.toISOString();
    const done: string[] = [];
    for (const row of store.candidates(cutoffIso)) {
        const patch = autoArchivePatch(row, cutoffIso, nowIso, opts?.busy);
        if (!patch) continue;
        const updated = store.patchMetadata(row.id, patch);
        if (!updated) continue;
        done.push(row.id);
        opts?.broadcast?.(updated);
        if (store.cascadeLeadArchive) {
            for (const childRow of store.cascadeLeadArchive(row.id, nowIso)) {
                opts?.broadcast?.(childRow);
            }
        }
    }
    return done;
}

/**
 * The metadata a new message gives a thread that was put away, else null: an
 * archived one comes back under the status it was archived from, and one marked
 * Done goes back to the Inbox. There is something new in it, so it isn't done
 * (X: @nnnnnnmsl); To Do and In Progress are the user's to manage.
 */
export function revivePatch(metadata: unknown): Record<string, unknown> | null {
    const meta = metadata && typeof metadata === 'object' && !Array.isArray(metadata) ? (metadata as Record<string, unknown>) : null;
    if (meta?.gtdStatus === 'done') return { gtdStatus: 'inbox' };
    if (!meta || meta.gtdStatus !== 'archived') return null;
    const from =
        typeof meta.archivedFrom === 'string' && !['', 'archived', 'done'].includes(meta.archivedFrom) ? meta.archivedFrom : 'inbox';
    return { gtdStatus: from, archivedFrom: null };
}

/**
 * `revive` with `cronFollowUp` for a routine's run the person writes in for the
 * first time: the run is listed from then on, under the conversation it belongs
 * to, until they archive it (X: @bxgz233).
 */
export function followUpPatch(metadata: unknown, revive: Record<string, unknown> | null): Record<string, unknown> | null {
    const meta = metadata && typeof metadata === 'object' && !Array.isArray(metadata) ? (metadata as Record<string, unknown>) : null;
    if (!meta?.isCron || meta.cronFollowUp) return revive;
    return { ...revive, cronFollowUp: true };
}

/**
 * The sweep's clock: a pass now, then whenever at least AUTO_ARCHIVE_INTERVAL_MS
 * of wall-clock time has elapsed (checked every minute so system sleep does not
 * stall a 1-hour monotonic timer across days); kick() runs one at once (a
 * settings change). A pass that throws is logged and the clock goes on.
 */
export class ThreadAutoArchiver {
    private timer: NodeJS.Timeout | null = null;
    private lastRunAt: number | null = null;

    constructor(
        private readonly deps: {
            days: () => number;
            store: () => AutoArchiveStore | null;
            busy?: (id: string) => boolean;
            broadcast: (row: unknown) => void;
            now?: () => Date;
            intervalMs?: number;
            checkIntervalMs?: number;
        }
    ) {}

    start(): void {
        if (this.timer) return;
        this.run();
        const checkMs = this.deps.checkIntervalMs ?? AUTO_ARCHIVE_CHECK_INTERVAL_MS;
        this.timer = setInterval(() => this.check(), checkMs);
        this.timer.unref?.();
    }

    stop(): void {
        if (this.timer) clearInterval(this.timer);
        this.timer = null;
    }

    kick(): void {
        this.run();
    }

    check(): string[] {
        const nowMs = (this.deps.now?.() ?? new Date()).getTime();
        const intervalMs = this.deps.intervalMs ?? AUTO_ARCHIVE_INTERVAL_MS;
        if (this.lastRunAt !== null && nowMs >= this.lastRunAt && nowMs - this.lastRunAt < intervalMs) {
            return [];
        }
        return this.run();
    }

    run(): string[] {
        try {
            const now = this.deps.now?.() ?? new Date();
            const days = this.deps.days();
            const store = days > 0 ? this.deps.store() : null;
            if (days <= 0) {
                this.lastRunAt = now.getTime();
                return [];
            }
            if (!store) return [];
            const ids = sweepInactiveThreads(store, days, now, {
                busy: this.deps.busy,
                broadcast: this.deps.broadcast,
            });
            this.lastRunAt = now.getTime();
            if (ids.length > 0) console.log(`[AutoArchive] archived ${ids.length} chat(s) idle for ${days}+ day(s)`);
            return ids;
        } catch (error) {
            console.error('[AutoArchive] sweep failed:', error);
            return [];
        }
    }
}

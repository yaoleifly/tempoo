/**
 * Time clues from team posts that address this member — 「@我 + 时间」.
 *
 * A member's machine stores no channel messages (the renderer reads them
 * from the host through the loopback relay), so the ordinary clue index,
 * which walks this machine's chat_messages, never sees a team post here.
 * The host's copy is the organizer's: a post by someone else addressed to
 * me is a clue on MY machine, so it gets its own small ledger, fed from the
 * team WebSocket as posts arrive and from a search on connect for whatever
 * landed while this instance was offline. The organizer needs none of this:
 * channel posts are local user messages there and are indexed like any other.
 */
import { createHash } from 'node:crypto';
import type { DatabaseService } from '../database-sqlite';
import { extractTimeClues, type TimeExpressionClue } from '../../shared/lib/references/timeClues';
import { formatMessageUri, formatReferenceUri } from '../../shared/lib/references/core';
import { naturalDateRange, type DateReferenceRange } from '../../shared/lib/references/dateRange';
import { mentionsName } from '../../shared/lib/teamMentions';
import type { IndexedTimeClue } from './timeClues';
import { rememberTimeClueIndexState, timeClueIndexState, type TimeClueIndexResult, type TimeClueParser } from './timeClueState';
import { parseTimeCluesWithModel, timeClueModelAvailable } from './timeClueModel';

export const TEAM_TIME_CLUES_MIGRATION = `
CREATE TABLE IF NOT EXISTS team_time_clues (
 id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL, slot_id TEXT,
 channel_title TEXT NOT NULL, author TEXT NOT NULL, sent_at TEXT NOT NULL, time_zone TEXT,
 date TEXT, clue TEXT NOT NULL, end_date TEXT, ignored INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_team_time_clues_date ON team_time_clues(date);
CREATE INDEX IF NOT EXISTS idx_team_time_clues_message ON team_time_clues(message_id);
`;

/** A channel post as the host hands it out (TeamMessageView), reduced to what a clue needs. */
export interface TeamPostForClues {
    id: string;
    threadId: string;
    role: string;
    parts: unknown;
    timestamp: string;
    metadata?: Record<string, unknown> | null;
}

export interface TeamClueSource {
    threadId: string;
    slotId: string;
    channelTitle: string;
    author: string;
}

export type TeamIndexedTimeClue = IndexedTimeClue & { team: TeamClueSource };

const textOf = (parts: unknown): string =>
    Array.isArray(parts)
        ? parts
              .filter((p): p is { type: 'text'; text: string } => p?.type === 'text' && typeof p.text === 'string')
              .map(p => p.text)
              .join('\n')
        : '';

const stateKey = (postId: string) => `team:${postId}`;
const sourceHash = (post: TeamPostForClues, text: string, me: string | null, timeZone: string | null): string =>
    createHash('sha256')
        .update(JSON.stringify([text, post.timestamp, timeZone, post.role, me]))
        .digest('hex');

const inFlight = new Map<string, Promise<TimeClueIndexResult>>();
type Delivery = { post: TeamPostForClues; me: { name: string | null }; channelTitle: string; version: string };
const latest = new Map<string, Delivery>();

/**
 * (Re)index one post for the local member. Only people's posts count — the
 * team's Alma answering "@Been 明天" is not Been being addressed. A post
 * addressed to me is read by the tool model (the offline grammar without
 * one), once per version of its text: a re-delivery of the same post costs
 * no call and is a no-op, so an ignored clue stays ignored. A post that no
 * longer mentions me (edited) drops its rows.
 */
export function indexTeamMentionClues(
    db: DatabaseService,
    post: TeamPostForClues,
    me: { name: string | null },
    channelTitle: string
): Promise<TimeClueIndexResult> {
    const meta = post.metadata ?? {};
    const version = `${sourceHash(post, textOf(post.parts), me.name, typeof meta.sentAtTimeZone === 'string' ? meta.sentAtTimeZone : null)}\n${channelTitle}`;
    if (latest.get(post.id)?.version !== version) latest.set(post.id, { post, me, channelTitle, version });
    const pending = inFlight.get(post.id);
    if (pending) return pending;
    const task = (async () => {
        // An edit delivered while the model reads the previous version is read
        // after it; every caller gets the reading of the newest version.
        for (;;) {
            const delivery = latest.get(post.id)!;
            const result = await readTeamPostClues(db, delivery.post, delivery.me, delivery.channelTitle);
            if (latest.get(post.id)?.version === delivery.version) return result;
        }
    })().finally(() => {
        inFlight.delete(post.id);
        latest.delete(post.id);
    });
    inFlight.set(post.id, task);
    return task;
}

/** True when this version of the post has already been read (by the model, or by the grammar with no model to improve on it). */
export function teamPostCluesCurrent(db: DatabaseService, post: TeamPostForClues, me: { name: string | null }): boolean {
    const meta = post.metadata ?? {};
    const timeZone = typeof meta.sentAtTimeZone === 'string' ? meta.sentAtTimeZone : null;
    const state = timeClueIndexState(db, stateKey(post.id));
    return !!state && state.sourceHash === sourceHash(post, textOf(post.parts), me.name, timeZone) && (state.parser === 'model' || !timeClueModelAvailable());
}

async function readTeamPostClues(db: DatabaseService, post: TeamPostForClues, me: { name: string | null }, channelTitle: string): Promise<TimeClueIndexResult> {
    const sqlite = db.getSqlite()!;
    const meta = post.metadata ?? {};
    const author = (meta.teamAuthor as { name?: string } | undefined)?.name ?? '';
    const text = textOf(post.parts);
    const timeZone = typeof meta.sentAtTimeZone === 'string' ? meta.sentAtTimeZone : null;
    const slotId = typeof meta.slotId === 'string' && meta.slotId ? meta.slotId : post.id;
    const hash = sourceHash(post, text, me.name, timeZone);
    if (teamPostCluesCurrent(db, post, me)) {
        sqlite.prepare('UPDATE team_time_clues SET channel_title=? WHERE message_id=?').run(channelTitle, post.id);
        const { count } = sqlite.prepare('SELECT COUNT(*) AS count FROM team_time_clues WHERE message_id=?').get(post.id) as { count: number };
        return { count, hasMore: false, parser: timeClueIndexState(db, stateKey(post.id))?.parser ?? null };
    }
    const addressed = post.role === 'user' && !!me.name && mentionsName(text, me.name);
    let parser: TimeClueParser = 'grammar';
    let read: { clues: TimeExpressionClue[]; hasMore: boolean } = { clues: [], hasMore: false };
    if (addressed) {
        const modelRead = timeClueModelAvailable() ? await parseTimeCluesWithModel(text, post.timestamp, meta.sentAtTimeZone) : null;
        if (modelRead) parser = 'model';
        read = modelRead ?? extractTimeClues(text, post.timestamp, meta.sentAtTimeZone);
    } else if (timeClueModelAvailable()) {
        parser = 'model';
    }
    const { clues, hasMore } = read;
    sqlite.transaction(() => {
        const ids = clues.map(clue =>
            createHash('sha256')
                .update(JSON.stringify(['team', post.id, post.timestamp, timeZone, clue]))
                .digest('hex')
        );
        // Rows this version of the post no longer yields go, receipts with them.
        const stale = (sqlite.prepare('SELECT id FROM team_time_clues WHERE message_id=?').all(post.id) as Array<{ id: string }>)
            .map(r => r.id)
            .filter(id => !ids.includes(id));
        for (const id of stale) {
            sqlite.prepare('DELETE FROM time_clue_seen WHERE clue_id=?').run(id);
            sqlite.prepare('DELETE FROM team_time_clues WHERE id=?').run(id);
        }
        const insert = sqlite.prepare(
            `INSERT OR IGNORE INTO team_time_clues(id,message_id,thread_id,slot_id,channel_title,author,sent_at,time_zone,date,end_date,clue)
             VALUES(?,?,?,?,?,?,?,?,?,?,?)`
        );
        clues.forEach((clue, i) =>
            insert.run(ids[i], post.id, post.threadId, slotId, channelTitle, author, post.timestamp, timeZone, clue.date, clue.endDate, JSON.stringify(clue))
        );
        // A renamed channel is reflected on the rows the post already had.
        if (clues.length) sqlite.prepare('UPDATE team_time_clues SET channel_title=? WHERE message_id=?').run(channelTitle, post.id);
        rememberTimeClueIndexState(db, stateKey(post.id), hash, parser);
    }).immediate();
    return { count: clues.length, hasMore, parser };
}

export function forgetTeamMessageClues(db: DatabaseService, messageId: string): void {
    const sqlite = db.getSqlite()!;
    sqlite.transaction(() => {
        sqlite.prepare('DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM team_time_clues WHERE message_id=?)').run(messageId);
        sqlite.prepare('DELETE FROM team_time_clues WHERE message_id=?').run(messageId);
        sqlite.prepare('DELETE FROM time_clue_index_state WHERE message_id=?').run(`team:${messageId}`);
    }).immediate();
}

/** Leaving the team: its posts are out of reach, so the clues pointing at them go too. */
export function forgetAllTeamClues(db: DatabaseService): void {
    const sqlite = db.getSqlite()!;
    sqlite.transaction(() => {
        sqlite.prepare('DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM team_time_clues)').run();
        sqlite.prepare('DELETE FROM team_time_clues').run();
        sqlite.prepare("DELETE FROM time_clue_index_state WHERE message_id LIKE 'team:%'").run();
    }).immediate();
}

const coversRange = 'c.date<? AND COALESCE(c.end_date,c.date)>=?';
const coversDay = 'c.date<=? AND COALESCE(c.end_date,c.date)>=?';

/** Team clues inside the range, in the shape of the ordinary rows plus where they came from. */
export function readTeamTimeClues(db: DatabaseService, range: DateReferenceRange, now = new Date()): { clues: TeamIndexedTimeClue[]; unread: number } {
    const sqlite = db.getSqlite()!;
    const today = naturalDateRange('today', now, range.timeZone)?.startDate ?? range.startDate;
    const rows = sqlite
        .prepare(
            `SELECT c.*, EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id) AS seen
             FROM team_time_clues c WHERE c.ignored=0 AND ${coversRange}
             ORDER BY c.date,c.sent_at,c.id LIMIT 200`
        )
        .all(today, range.endDate, range.startDate) as Array<{
        id: string;
        thread_id: string;
        slot_id: string | null;
        channel_title: string;
        author: string;
        sent_at: string;
        time_zone: string | null;
        clue: string;
        seen: number;
    }>;
    const clues: TeamIndexedTimeClue[] = rows.map(row => ({
        ...JSON.parse(row.clue),
        id: row.id,
        threadId: row.thread_id,
        threadTitle: row.channel_title,
        sourceUri: formatMessageUri(row.thread_id, row.slot_id || row.id),
        threadUri: formatReferenceUri('thread', row.thread_id),
        originalSentAt: row.sent_at,
        originalTimeZone: row.time_zone || 'unknown',
        seen: Boolean(row.seen),
        team: { threadId: row.thread_id, slotId: row.slot_id || '', channelTitle: row.channel_title, author: row.author },
    }));
    const unread = sqlite
        .prepare(
            `SELECT COUNT(*) AS count FROM team_time_clues c WHERE c.ignored=0 AND ${coversRange} AND ${coversDay}
             AND NOT EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id)`
        )
        .get(range.endDate, range.startDate, today, today, today) as { count: number };
    return { clues, unread: unread.count };
}

export function ignoreTeamTimeClue(db: DatabaseService, id: string): boolean {
    return db.getSqlite()!.prepare('UPDATE team_time_clues SET ignored=1 WHERE id=?').run(id).changes > 0;
}

/** Same receipt table as ordinary clues; only IDs that cover `day` are accepted. */
export function acknowledgeTeamTimeClues(db: DatabaseService, day: string, ids: string[]): void {
    const sqlite = db.getSqlite()!;
    const insert = sqlite.prepare(`INSERT OR IGNORE INTO time_clue_seen(day,clue_id) SELECT ?,id FROM team_time_clues c WHERE id=? AND ${coversDay}`);
    for (const id of ids.slice(0, 50)) insert.run(day, id, day, day);
}

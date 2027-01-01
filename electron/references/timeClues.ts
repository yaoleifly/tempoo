import { createHash } from 'node:crypto';
import type { ChatMessage, DatabaseService } from '../database-sqlite';
import { isUserParticipation } from '../../shared/lib/conversationTime';
import { extractTimeClues, type TimeExpressionClue } from '../../shared/lib/references/timeClues';
import { parseTimeCluesWithModel, timeClueModelAvailable } from './timeClueModel';
import { rememberTimeClueIndexState, timeClueIndexState, type TimeClueIndexResult, type TimeClueParser } from './timeClueState';

export type { TimeClueIndexResult, TimeClueParser } from './timeClueState';
import { formatMessageUri, formatReferenceUri } from '../../shared/lib/references/core';
import { naturalDateRange, type DateReferenceRange } from '../../shared/lib/references/dateRange';
import { uiMessageText } from './messageText';
import { notBotLaneSql } from '../bot-lane';
import { acknowledgeTeamTimeClues, ignoreTeamTimeClue, readTeamTimeClues, type TeamIndexedTimeClue } from './teamTimeClues';

export const TIME_CLUES_MIGRATION = `
CREATE TABLE IF NOT EXISTS message_time_clues (
 id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL,
 date TEXT, clue TEXT NOT NULL, end_date TEXT, ignored INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_time_clues_date ON message_time_clues(date);
CREATE INDEX IF NOT EXISTS idx_time_clues_thread ON message_time_clues(thread_id);
CREATE INDEX IF NOT EXISTS idx_time_clues_message ON message_time_clues(message_id);
CREATE TABLE IF NOT EXISTS time_clue_seen (day TEXT NOT NULL, clue_id TEXT NOT NULL, PRIMARY KEY(day, clue_id));
CREATE TABLE IF NOT EXISTS time_clue_repairs (name TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS time_clue_index_state (message_id TEXT PRIMARY KEY, source_hash TEXT NOT NULL, parser TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS invalidate_time_clues_update AFTER UPDATE OF message, created_at, metadata ON chat_messages
WHEN OLD.message IS NOT NEW.message OR OLD.created_at IS NOT NEW.created_at
 OR json_extract(OLD.metadata,'$.sentAtTimeZone') IS NOT json_extract(NEW.metadata,'$.sentAtTimeZone')
 OR json_extract(OLD.metadata,'$.source') IS NOT json_extract(NEW.metadata,'$.source')
 OR json_extract(OLD.metadata,'$.automated') IS NOT json_extract(NEW.metadata,'$.automated')
BEGIN DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM message_time_clues WHERE message_id=NEW.id);
DELETE FROM message_time_clues WHERE message_id=NEW.id; END;
CREATE TRIGGER IF NOT EXISTS invalidate_time_clues_delete AFTER DELETE ON chat_messages
BEGIN DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM message_time_clues WHERE message_id=OLD.id);
DELETE FROM message_time_clues WHERE message_id=OLD.id; END;
CREATE TRIGGER IF NOT EXISTS invalidate_time_clues_thread_delete AFTER DELETE ON chat_threads
BEGIN DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM message_time_clues WHERE thread_id=OLD.id);
DELETE FROM message_time_clues WHERE thread_id=OLD.id; END;
CREATE TRIGGER IF NOT EXISTS invalidate_time_clue_state_update AFTER UPDATE OF message, created_at, metadata ON chat_messages
BEGIN DELETE FROM time_clue_index_state WHERE message_id=NEW.id; END;
CREATE TRIGGER IF NOT EXISTS invalidate_time_clue_state_delete AFTER DELETE ON chat_messages
BEGIN DELETE FROM time_clue_index_state WHERE message_id=OLD.id; END;
CREATE TRIGGER IF NOT EXISTS invalidate_time_clue_state_thread_delete AFTER DELETE ON chat_threads
BEGIN DELETE FROM time_clue_index_state WHERE message_id IN (SELECT id FROM chat_messages WHERE thread_id=OLD.id); END;
`;

const none: TimeClueIndexResult = { count: 0, hasMore: false, parser: null };

type ClueSource = { id: string; threadId: string; createdAt: string; metadata?: { sentAtTimeZone?: unknown } | null };

const sourceHash = (row: ClueSource, text: string): string =>
    createHash('sha256')
        .update(JSON.stringify([text, row.createdAt, row.metadata?.sentAtTimeZone ?? null]))
        .digest('hex');

/** Rows this reading no longer yields go (receipts with them); the rest stay, so an ignored clue stays ignored. */
function writeMessageClues(db: DatabaseService, row: ClueSource, clues: TimeExpressionClue[], parser: TimeClueParser, hash: string): void {
    const sqlite = db.getSqlite()!;
    // IMMEDIATE: this reads before it writes, and a deferred transaction whose
    // snapshot another connection (the Go server) has committed past cannot
    // upgrade: SQLite answers SQLITE_BUSY at once, busy_timeout or not.
    sqlite.transaction(() => {
        const ids = clues.map(clue =>
            createHash('sha256')
                .update(JSON.stringify([row.id, row.createdAt, row.metadata?.sentAtTimeZone, clue]))
                .digest('hex')
        );
        const stale = (sqlite.prepare('SELECT id FROM message_time_clues WHERE message_id=?').all(row.id) as Array<{ id: string }>)
            .map(r => r.id)
            .filter(id => !ids.includes(id));
        for (const id of stale) {
            sqlite.prepare('DELETE FROM time_clue_seen WHERE clue_id=?').run(id);
            sqlite.prepare('DELETE FROM message_time_clues WHERE id=?').run(id);
        }
        const insert = sqlite.prepare('INSERT OR IGNORE INTO message_time_clues(id,message_id,thread_id,date,end_date,clue) VALUES(?,?,?,?,?,?)');
        clues.forEach((clue, i) => insert.run(ids[i], row.id, row.threadId, clue.date, clue.endDate, JSON.stringify(clue)));
        rememberTimeClueIndexState(db, row.id, hash, parser);
    }).immediate();
}

const clueCount = (db: DatabaseService, messageId: string): number =>
    (db.getSqlite()!.prepare('SELECT COUNT(*) AS count FROM message_time_clues WHERE message_id=?').get(messageId) as { count: number }).count;

const inFlight = new Map<string, Promise<TimeClueIndexResult>>();

/**
 * New original human messages only — one tool-model reading per message,
 * never a walk over history or a schedule. Without a tool model (or when
 * its answer is unusable) the offline grammar reads the message instead,
 * synchronously. Concurrent calls for the same message share one reading.
 */
export function indexMessageTimeClues(db: DatabaseService, messageId: string): Promise<TimeClueIndexResult> {
    const pending = inFlight.get(messageId);
    if (pending) return pending;
    const row = db.getMessageById(messageId);
    if (!row || !isUserParticipation(row) || db.getThreadById(row.threadId)?.isIncognito) return Promise.resolve(none);
    const text = uiMessageText(row.message);
    const hash = sourceHash(row, text);
    const state = timeClueIndexState(db, row.id);
    const modelAvailable = timeClueModelAvailable();
    if (state?.sourceHash === hash && (state.parser === 'model' || !modelAvailable)) {
        return Promise.resolve({ count: clueCount(db, row.id), hasMore: false, parser: state.parser });
    }
    if (!modelAvailable) {
        const { clues, hasMore } = extractTimeClues(text, row.createdAt, row.metadata?.sentAtTimeZone);
        writeMessageClues(db, row, clues, 'grammar', hash);
        return Promise.resolve({ count: clues.length, hasMore, parser: 'grammar' });
    }
    const task = readWithModel(db, row, text, hash).finally(() => {
        if (inFlight.get(messageId) === task) inFlight.delete(messageId);
    });
    inFlight.set(messageId, task);
    return task;
}

/**
 * go-bridge(turns) S4b: the Go server reads a user row it saved (its
 * user_saved said timeClues) and reports the result. The reading becomes
 * this message's in-flight one, so every indexMessageTimeClues caller in the
 * meantime shares it, as they share Node's own; null (Go deferred, nothing
 * written) and a lost answer fall back to Node's reading.
 */
export function adoptTimeClueReading(db: DatabaseService, messageId: string, reading: Promise<TimeClueIndexResult | null>): Promise<TimeClueIndexResult> {
    const pending = inFlight.get(messageId);
    if (pending) return pending;
    const settle = (result: TimeClueIndexResult | null): Promise<TimeClueIndexResult> | TimeClueIndexResult => {
        if (inFlight.get(messageId) === task) inFlight.delete(messageId);
        return result ?? indexMessageTimeClues(db, messageId);
    };
    const task: Promise<TimeClueIndexResult> = reading.then(settle, () => settle(null));
    inFlight.set(messageId, task);
    return task;
}

/**
 * go-bridge(turns) S4b: run fn with `task` as the message's in-flight
 * reading, so the indexMessageTimeClues calls it makes synchronously share
 * it even when it has already settled. The entry goes again afterwards
 * unless it was there before.
 */
export function shareTimeClueReading<T>(messageId: string, task: Promise<TimeClueIndexResult>, fn: () => T): T {
    if (inFlight.has(messageId)) return fn();
    inFlight.set(messageId, task);
    try {
        return fn();
    } finally {
        if (inFlight.get(messageId) === task) inFlight.delete(messageId);
    }
}

async function readWithModel(db: DatabaseService, row: ChatMessage, text: string, hash: string): Promise<TimeClueIndexResult> {
    const modelResult = await parseTimeCluesWithModel(text, row.createdAt, row.metadata?.sentAtTimeZone);
    const parser: TimeClueParser = modelResult ? 'model' : 'grammar';
    const { clues, hasMore } = modelResult ?? extractTimeClues(text, row.createdAt, row.metadata?.sentAtTimeZone);
    // The message may have been edited or deleted while the model was reading
    // it: a stale reading is never written, the edit is read instead.
    const current = db.getMessageById(row.id);
    if (!current) return none;
    if (sourceHash(current, uiMessageText(current.message)) !== hash) {
        inFlight.delete(row.id);
        return indexMessageTimeClues(db, row.id);
    }
    writeMessageClues(db, row, clues, parser, hash);
    return { count: clues.length, hasMore, parser };
}

/** The offline reading, synchronously — for one-off repairs of rows that already exist, never for new messages. */
export function indexMessageTimeCluesOffline(db: DatabaseService, messageId: string): TimeClueIndexResult {
    const row = db.getMessageById(messageId);
    if (!row || !isUserParticipation(row) || db.getThreadById(row.threadId)?.isIncognito) return none;
    const text = uiMessageText(row.message);
    const { clues, hasMore } = extractTimeClues(text, row.createdAt, row.metadata?.sentAtTimeZone);
    writeMessageClues(db, row, clues, 'grammar', sourceHash(row, text));
    return { count: clues.length, hasMore, parser: 'grammar' };
}

// Clues indexed before the grammar masked materialised chips (see
// extractTimeClues): every message whose clues quote a chip is read again
// once, so the five rows one date chip produced collapse into its one. Seen
// receipts follow the clue ids that survive; only orphans go.
const chipCluesRepaired = new WeakSet<object>();
function repairChipClues(db: DatabaseService): void {
    const sqlite = db.getSqlite()!;
    if (chipCluesRepaired.has(sqlite)) return;
    chipCluesRepaired.add(sqlite);
    if (sqlite.prepare("SELECT 1 FROM time_clue_repairs WHERE name='chips'").get()) return;
    const rows = sqlite.prepare("SELECT DISTINCT message_id FROM message_time_clues WHERE clue LIKE '%](alma://%'").all() as Array<{ message_id: string }>;
    sqlite.transaction(() => {
        const remove = sqlite.prepare('DELETE FROM message_time_clues WHERE message_id=?');
        for (const { message_id } of rows) {
            remove.run(message_id);
            indexMessageTimeCluesOffline(db, message_id);
        }
        sqlite.prepare('DELETE FROM time_clue_seen WHERE clue_id NOT IN (SELECT id FROM message_time_clues)').run();
        sqlite.prepare("INSERT INTO time_clue_repairs(name) VALUES('chips')").run();
    }).immediate();
}

export interface IndexedTimeClue extends TimeExpressionClue {
    id: string;
    threadId: string;
    threadTitle: string;
    sourceUri: string;
    threadUri: string;
    originalSentAt: string;
    originalTimeZone: string;
    seen: boolean;
}

// A clue covers [date, end_date] inclusively; single dates have no end_date.
const coversRange = 'c.date<? AND COALESCE(c.end_date,c.date)>=?';
const coversDay = 'c.date<=? AND COALESCE(c.end_date,c.date)>=?';

/** Seen receipts are always stamped with the current local day (see acknowledgeTimeClues), so any
 * range — today, this week, a custom span — must check them against today, not its own start date. */
export function readTimeClues(db: DatabaseService, range: DateReferenceRange, threadId?: string, offset = 0, now = new Date()) {
    repairChipClues(db);
    const sqlite = db.getSqlite()!;
    const today = naturalDateRange('today', now, range.timeZone)?.startDate ?? range.startDate;
    const rows = sqlite
        .prepare(
            `SELECT c.id,c.thread_id,c.clue,m.id AS message_id,m.slot_id,m.created_at,m.metadata,t.title,
      EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id) AS seen
      FROM message_time_clues c JOIN chat_messages m ON m.id=c.message_id JOIN chat_threads t ON t.id=c.thread_id
      WHERE t.is_incognito=0 AND ${notBotLaneSql('t.')} AND c.ignored=0 AND (${coversRange} OR c.thread_id=?)
      AND EXISTS(SELECT 1 FROM json_each(json_extract(t.metadata,'$.activePath')) p WHERE p.value=m.id)
      ORDER BY CASE WHEN ${coversRange} THEN 0 ELSE 1 END,c.date IS NULL,c.date,m.created_at,c.id LIMIT 51 OFFSET ?`
        )
        .all(today, range.endDate, range.startDate, threadId || '', range.endDate, range.startDate, offset) as Array<{
        id: string;
        thread_id: string;
        clue: string;
        message_id: string;
        slot_id: string | null;
        created_at: string;
        metadata: string | null;
        title: string;
        seen: number;
    }>;
    const clues: Array<IndexedTimeClue | TeamIndexedTimeClue> = rows.slice(0, 50).map(row => ({
        ...JSON.parse(row.clue),
        id: row.id,
        threadId: row.thread_id,
        threadTitle: row.title,
        sourceUri: formatMessageUri(row.thread_id, row.slot_id || row.message_id),
        threadUri: formatReferenceUri('thread', row.thread_id),
        originalSentAt: row.created_at,
        originalTimeZone: JSON.parse(row.metadata || '{}').sentAtTimeZone || 'unknown',
        seen: Boolean(row.seen),
    }));
    const unread = sqlite
        .prepare(
            `SELECT COUNT(*) AS count FROM message_time_clues c
        JOIN chat_messages m ON m.id=c.message_id JOIN chat_threads t ON t.id=c.thread_id
        WHERE ${coversRange} AND ${coversDay} AND t.is_incognito=0 AND ${notBotLaneSql('t.')} AND c.ignored=0
        AND EXISTS(SELECT 1 FROM json_each(json_extract(t.metadata,'$.activePath')) p WHERE p.value=m.id)
        AND NOT EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id)`
        )
        .get(range.endDate, range.startDate, today, today, today) as { count: number };
    // Posts addressed to me in the team ride along with the first page — few,
    // and read from their own ledger rather than paged out of this one.
    const team = offset === 0 ? readTeamTimeClues(db, range, now) : { clues: [], unread: 0 };
    return {
        clues: [...clues, ...team.clues],
        unread: unread.count + team.unread,
        hasMore: rows.length > 50,
        nextOffset: rows.length > 50 ? offset + 50 : null,
        coverage: 'new-original-user-messages-tool-model-or-grammar' as const,
        allHistoryIndexed: false as const,
    };
}

/**
 * Dismiss one clue for good. The flag lives on the indexed row, so editing the
 * source message (which re-indexes it) surfaces the clue again on purpose: the
 * user ignored what the message said then, not whatever it says now.
 */
export function ignoreTimeClue(db: DatabaseService, id: string): boolean {
    const sqlite = db.getSqlite()!;
    return sqlite.prepare('UPDATE message_time_clues SET ignored=1 WHERE id=?').run(id).changes > 0 || ignoreTeamTimeClue(db, id);
}

/** Acknowledge exactly the displayed IDs: later arrivals cannot be marked seen. */
export function acknowledgeTimeClues(db: DatabaseService, day: string, ids: string[]): void {
    const sqlite = db.getSqlite()!;
    sqlite.transaction(() => {
        const insert = sqlite.prepare(`INSERT OR IGNORE INTO time_clue_seen(day,clue_id) SELECT ?,id FROM message_time_clues c WHERE id=? AND ${coversDay}`);
        for (const id of ids.slice(0, 50)) insert.run(day, id, day, day);
        acknowledgeTeamTimeClues(db, day, ids);
        sqlite.prepare('DELETE FROM time_clue_seen WHERE day<?').run(day);
    }).immediate();
}

/**
 * Activity Recorder Store — SQLite-backed persistence for sessions, events,
 * snapshots, OCR frames and cached summaries.
 *
 * Table layout is created by `database-sqlite.ts::createTables()`; we just
 * issue raw statements against the shared better-sqlite3 handle here.
 */

/* eslint-disable @typescript-eslint/no-explicit-any */
import type Database from 'better-sqlite3';
import { randomUUID } from 'crypto';

// ── Types ────────────────────────────────────────────────────

export type AnalysisStatus = 'pending' | 'skipped' | 'analyzed' | 'failed' | 'not_worth';
export type StorageTier = 'hot' | 'warm' | 'cold';
export type SessionTrigger = 'idle' | 'manual' | 'startup' | 'shutdown';
export type SnapshotTrigger = 'heartbeat' | 'click' | 'keypress' | 'app_focus' | 'typing_pause' | 'visual_change' | 'manual';

export type EventKind = 'click' | 'keypress' | 'app_focus' | 'window_title' | 'heartbeat' | 'system' | 'lock' | 'unlock' | 'browser_visit';

// ── Extracted entities (populated by analyzer) ─────────────────
// Structured extraction that survives across the pipeline so the
// day-level report generator can cite specifics (PR #282, @slin1237,
// tokenspeed-grpc-proto, v0.0.760, …) instead of reproducing title+desc.

export interface EntityRef {
    /** Freeform label as shown in OCR, e.g. "PR #282", "#1431", "T-204" */
    label: string;
    /** Canonical identifier when extractable, e.g. "282" */
    ref?: string;
    /** Repo / project / tracker slug when available, e.g. "yetone/alma" */
    repo?: string;
    /** Direct URL if visible */
    url?: string;
}

export interface EntityPerson {
    /** Handle as seen, e.g. "@slin1237", "slin1237", "Simo Lin" */
    handle: string;
    /** Full name if distinct */
    name?: string;
}

export interface ExtractedEntities {
    /** Pull requests / merge requests */
    prs?: EntityRef[];
    /** Issues / tickets (Linear, Jira, GitHub Issues) */
    issues?: EntityRef[];
    /** Commits / SHAs */
    commits?: EntityRef[];
    /** People mentioned in UI, chats, commits, PR authors */
    people?: EntityPerson[];
    /** Code identifiers worth quoting: file names, function names, type names, proto names, config keys */
    identifiers?: string[];
    /** Repos / projects touched, e.g. "yetone/alma", "tokenspeed" */
    repos?: string[];
    /** Version numbers: "v0.0.760", "0.0.761-beta", "iOS 18.2" */
    versions?: string[];
    /** Meeting / event names if applicable, e.g. "refactor standup" */
    events?: string[];
    /** Decisions made or outcomes reached — short phrases */
    decisions?: string[];
    /** URLs actually present on screen (from browser or OCR) */
    urls?: string[];
}

export interface ActivitySessionRow {
    id: string;
    startedAt: number;
    endedAt: number | null;
    durationMs: number | null;
    triggerKind: SessionTrigger;
    appNames: string[];
    eventCount: number;
    snapshotCount: number;
    totalBytes: number;
    analysisStatus: AnalysisStatus;
    analysisTitle: string | null;
    analysisDescription: string | null;
    analysisModel: string | null;
    analysisError: string | null;
    analyzedAt: number | null;
    worthMemory: boolean;
    worthKnowledge: boolean;
    isMeeting: boolean;
    storageTier: StorageTier;
    /** LLM-extracted structured entities (PRs, people, identifiers, versions, etc.) */
    entities: ExtractedEntities;
    /** Short topic/tag labels for theme clustering, e.g. ["tokenspeed", "grpc"] */
    topics: string[];
    /** Canonical project/codebase name this session belongs to, when attributable */
    project: string | null;
    /** 1-3 short bullets of what actually got accomplished (not what was looked at) */
    highlights: string[];
    createdAt: number;
    updatedAt: number;
}

export interface ActivitySnapshotRow {
    id: string;
    sessionId: string;
    timestamp: number;
    filePath: string;
    width: number;
    height: number;
    sizeBytes: number;
    trigger: SnapshotTrigger;
    appName: string | null;
    windowTitle: string | null;
    hashHex: string | null;
    histogram: number[] | null;
    diffPct: number | null;
    storageTier: StorageTier;
    createdAt: number;
}

export interface ActivityEventRow {
    id: string;
    sessionId: string;
    timestamp: number;
    kind: EventKind;
    appName: string | null;
    data: Record<string, unknown>;
    createdAt: number;
}

export interface ActivityOcrFrameRow {
    id: string;
    snapshotId: string;
    sessionId: string;
    text: string;
    charCount: number;
    tokenCount: number;
    embedding: Float32Array | null;
    embeddingModel: string | null;
    embeddingDim: number | null;
    createdAt: number;
}

/**
 * 'daily_report' is the journal report (activityReport.ts). It shared 'daily'
 * with the stats summary once, and each overwrote the other's row (#475).
 */
export type ActivitySummaryKind = 'daily' | 'weekly' | 'daily_report';

export interface ActivitySummaryRow {
    id: string;
    kind: ActivitySummaryKind;
    dateKey: string;
    summary: string | null;
    stats: Record<string, unknown>;
    model: string | null;
    isPartial: boolean;
    createdAt: number;
    updatedAt: number;
}

// ── Helpers ─────────────────────────────────────────────────

function now(): number {
    return Date.now();
}

function safeJsonParse<T>(s: string | null | undefined, fallback: T): T {
    if (!s) return fallback;
    try {
        return JSON.parse(s) as T;
    } catch {
        return fallback;
    }
}

function rowToSession(row: any): ActivitySessionRow {
    return {
        id: row.id,
        startedAt: row.started_at,
        endedAt: row.ended_at ?? null,
        durationMs: row.duration_ms ?? null,
        triggerKind: (row.trigger_kind ?? 'idle') as SessionTrigger,
        appNames: safeJsonParse<string[]>(row.app_names, []),
        eventCount: row.event_count ?? 0,
        snapshotCount: row.snapshot_count ?? 0,
        totalBytes: row.total_bytes ?? 0,
        analysisStatus: (row.analysis_status ?? 'pending') as AnalysisStatus,
        analysisTitle: row.analysis_title ?? null,
        analysisDescription: row.analysis_description ?? null,
        analysisModel: row.analysis_model ?? null,
        analysisError: row.analysis_error ?? null,
        analyzedAt: row.analyzed_at ?? null,
        worthMemory: !!row.worth_memory,
        worthKnowledge: !!row.worth_knowledge,
        isMeeting: !!row.is_meeting,
        storageTier: (row.storage_tier ?? 'hot') as StorageTier,
        entities: safeJsonParse<ExtractedEntities>(row.entities, {}),
        topics: safeJsonParse<string[]>(row.topics, []),
        project: row.project ?? null,
        highlights: safeJsonParse<string[]>(row.highlights, []),
        createdAt: row.created_at,
        updatedAt: row.updated_at,
    };
}

function rowToSnapshot(row: any): ActivitySnapshotRow {
    return {
        id: row.id,
        sessionId: row.session_id,
        timestamp: row.timestamp,
        filePath: row.file_path,
        width: row.width ?? 0,
        height: row.height ?? 0,
        sizeBytes: row.size_bytes ?? 0,
        trigger: (row.trigger ?? 'heartbeat') as SnapshotTrigger,
        appName: row.app_name ?? null,
        windowTitle: row.window_title ?? null,
        hashHex: row.hash_hex ?? null,
        histogram: row.histogram ? safeJsonParse<number[]>(row.histogram, []) : null,
        diffPct: row.diff_pct ?? null,
        storageTier: (row.storage_tier ?? 'hot') as StorageTier,
        createdAt: row.created_at,
    };
}

function rowToEvent(row: any): ActivityEventRow {
    return {
        id: row.id,
        sessionId: row.session_id,
        timestamp: row.timestamp,
        kind: (row.kind ?? 'system') as EventKind,
        appName: row.app_name ?? null,
        data: safeJsonParse<Record<string, unknown>>(row.data, {}),
        createdAt: row.created_at,
    };
}

function rowToOcrFrame(row: any): ActivityOcrFrameRow {
    return {
        id: row.id,
        snapshotId: row.snapshot_id,
        sessionId: row.session_id,
        text: row.text ?? '',
        charCount: row.char_count ?? 0,
        tokenCount: row.token_count ?? 0,
        embedding: row.embedding ? bufferToFloat32(row.embedding) : null,
        embeddingModel: row.embedding_model ?? null,
        embeddingDim: row.embedding_dim ?? null,
        createdAt: row.created_at,
    };
}

function rowToSummary(row: any): ActivitySummaryRow {
    return {
        id: row.id,
        kind: (row.kind ?? 'daily') as ActivitySummaryKind,
        dateKey: row.date_key,
        summary: row.summary ?? null,
        stats: safeJsonParse<Record<string, unknown>>(row.stats, {}),
        model: row.model ?? null,
        isPartial: !!row.is_partial,
        createdAt: row.created_at,
        updatedAt: row.updated_at,
    };
}

function float32ToBuffer(v: Float32Array): Buffer {
    return Buffer.from(v.buffer, v.byteOffset, v.byteLength);
}

function bufferToFloat32(b: Buffer): Float32Array {
    if ((b.byteOffset & 3) === 0 && (b.byteLength & 3) === 0) {
        return new Float32Array(b.buffer, b.byteOffset, b.byteLength / 4);
    }
    // Unaligned slice fallback: copy into an aligned ArrayBuffer
    const copy = new ArrayBuffer(b.byteLength);
    new Uint8Array(copy).set(new Uint8Array(b.buffer, b.byteOffset, b.byteLength));
    return new Float32Array(copy);
}

// ── Store ────────────────────────────────────────────────────

function asciiPrefixRange(s: string): [string, string] | null {
    if (!s) return null;
    const codes: number[] = new Array(s.length);
    for (let i = 0; i < s.length; i++) {
        let c = s.charCodeAt(i);
        if (c >= 0x7f || c === 0x25 /* % */ || c === 0x5f /* _ */) return null;
        if (c >= 0x41 && c <= 0x5a) c += 32;
        codes[i] = c;
    }
    const lo = String.fromCharCode(...codes);
    codes[codes.length - 1] += 1;
    return [lo, String.fromCharCode(...codes)];
}

export class ActivityStore {
    private embeddingRevision = 0;
    private closedPerAppCache = new Map<string, { sig: string; durations: Map<string, number> }>();
    constructor(private readonly db: Database.Database) {}

    // ── Sessions ───────────────────────────────────────────────

    createSession(
        params: {
            triggerKind?: SessionTrigger;
            startedAt?: number;
        } = {}
    ): ActivitySessionRow {
        const id = `sess_${randomUUID()}`;
        const t = now();
        const startedAt = params.startedAt ?? t;
        this.db
            .prepare(
                `INSERT INTO activity_sessions (
                    id, started_at, ended_at, duration_ms, trigger_kind, app_names,
                    event_count, snapshot_count, total_bytes, analysis_status,
                    worth_memory, worth_knowledge, is_meeting, storage_tier,
                    created_at, updated_at
                ) VALUES (?, ?, NULL, NULL, ?, '[]', 0, 0, 0, 'pending', 0, 0, 0, 'hot', ?, ?)`
            )
            .run(id, startedAt, params.triggerKind ?? 'manual', t, t);
        return this.getSession(id)!;
    }

    getSession(id: string): ActivitySessionRow | null {
        // Exact match first.
        let row = this.db.prepare('SELECT * FROM activity_sessions WHERE id = ?').get(id);
        // Prefix match fallback (like git short hashes) — only if unambiguous.
        if (!row && id.length >= 6) {
            const range = asciiPrefixRange(id);
            const matches = range
                ? (this.db.prepare('SELECT * FROM activity_sessions WHERE LOWER(id) >= ? AND LOWER(id) < ? LIMIT 2').all(range[0], range[1]) as any[])
                : (this.db.prepare('SELECT * FROM activity_sessions WHERE id LIKE ? LIMIT 2').all(`${id}%`) as any[]);
            if (matches.length === 1) row = matches[0];
        }
        return row ? rowToSession(row) : null;
    }

    listSessions(params: { limit?: number; offset?: number; since?: number; until?: number; analysisStatus?: AnalysisStatus }): ActivitySessionRow[] {
        const where: string[] = [];
        const args: (string | number)[] = [];
        if (params.since != null) {
            where.push('started_at >= ?');
            args.push(params.since);
        }
        if (params.until != null) {
            where.push('started_at < ?');
            args.push(params.until);
        }
        if (params.analysisStatus) {
            where.push('analysis_status = ?');
            args.push(params.analysisStatus);
        }
        const whereSql = where.length ? `WHERE ${where.join(' AND ')}` : '';
        const limit = Math.min(Math.max(params.limit ?? 100, 1), 1000);
        const offset = Math.max(params.offset ?? 0, 0);
        const rows = this.db.prepare(`SELECT * FROM activity_sessions ${whereSql} ORDER BY started_at DESC LIMIT ? OFFSET ?`).all(...args, limit, offset);
        return (rows as any[]).map(rowToSession);
    }

    listOpenSessions(): ActivitySessionRow[] {
        const rows = this.db.prepare('SELECT * FROM activity_sessions WHERE ended_at IS NULL').all();
        return (rows as any[]).map(rowToSession);
    }

    closeSession(id: string, endedAt?: number): void {
        const t = endedAt ?? now();
        const session = this.getSession(id);
        if (!session) return;
        const duration = t - session.startedAt;
        this.db.prepare('UPDATE activity_sessions SET ended_at = ?, duration_ms = ?, updated_at = ? WHERE id = ?').run(t, Math.max(0, duration), now(), id);
    }

    incrementSessionCounters(id: string, deltas: { events?: number; snapshots?: number; bytes?: number; appName?: string }): void {
        const session = this.getSession(id);
        if (!session) return;
        const appNames = new Set(session.appNames);
        if (deltas.appName && deltas.appName.trim()) appNames.add(deltas.appName.trim());
        this.db
            .prepare(
                `UPDATE activity_sessions
                   SET event_count = event_count + ?,
                       snapshot_count = snapshot_count + ?,
                       total_bytes = total_bytes + ?,
                       app_names = ?,
                       updated_at = ?
                 WHERE id = ?`
            )
            .run(deltas.events ?? 0, deltas.snapshots ?? 0, deltas.bytes ?? 0, JSON.stringify([...appNames]), now(), id);
    }

    setSessionAnalysis(
        id: string,
        payload: {
            status: AnalysisStatus;
            title?: string | null;
            description?: string | null;
            model?: string | null;
            error?: string | null;
            worthMemory?: boolean;
            worthKnowledge?: boolean;
            isMeeting?: boolean;
            entities?: ExtractedEntities | null;
            topics?: string[] | null;
            project?: string | null;
            highlights?: string[] | null;
        }
    ): void {
        this.db
            .prepare(
                `UPDATE activity_sessions
                   SET analysis_status = ?,
                       analysis_title = ?,
                       analysis_description = ?,
                       analysis_model = ?,
                       analysis_error = ?,
                       analyzed_at = ?,
                       worth_memory = ?,
                       worth_knowledge = ?,
                       is_meeting = ?,
                       entities = ?,
                       topics = ?,
                       project = ?,
                       highlights = ?,
                       updated_at = ?
                 WHERE id = ?`
            )
            .run(
                payload.status,
                payload.title ?? null,
                payload.description ?? null,
                payload.model ?? null,
                payload.error ?? null,
                now(),
                payload.worthMemory ? 1 : 0,
                payload.worthKnowledge ? 1 : 0,
                payload.isMeeting ? 1 : 0,
                JSON.stringify(payload.entities ?? {}),
                JSON.stringify(payload.topics ?? []),
                payload.project ?? null,
                JSON.stringify(payload.highlights ?? []),
                now(),
                id
            );
    }

    setSessionStorageTier(id: string, tier: StorageTier): void {
        this.db.prepare('UPDATE activity_sessions SET storage_tier = ?, updated_at = ? WHERE id = ?').run(tier, now(), id);
    }

    private ocrFtsV2Cache = false;

    private ocrFtsVersion(): '0' | '1' | '2' {
        if (this.ocrFtsV2Cache) return '2';
        try {
            const row = this.db.prepare("SELECT value FROM fts_metadata WHERE key = 'ocr_fts_trigram'").get() as { value?: string } | undefined;
            if (row?.value === '2') {
                this.ocrFtsV2Cache = true;
                return '2';
            }
            if (row?.value === '1') return '1';
        } catch {}
        return '0';
    }

    deleteSession(id: string): void {
        if (this.ocrFtsVersion() === '1') {
            try {
                const hasFrame = this.db.prepare('SELECT 1 FROM activity_ocr_frames WHERE session_id = ? LIMIT 1').get(id);
                if (hasFrame) {
                    this.db.prepare('DELETE FROM activity_ocr_fts WHERE frame_id IN (SELECT id FROM activity_ocr_frames WHERE session_id = ?)').run(id);
                }
            } catch {}
        }
        this.db.prepare('DELETE FROM activity_sessions WHERE id = ?').run(id);
        this.closedPerAppCache.delete(id);
        this.embeddingRevision++;
    }

    /**
     * Merge `fromId` into `toId`: moves all events / snapshots / ocr_frames from
     * `fromId` to `toId`, recomputes the target session counters & bounds, then
     * deletes the source. No-op if either session doesn't exist.
     */
    mergeSessionInto(fromId: string, toId: string): boolean {
        if (fromId === toId) return false;
        const from = this.getSession(fromId);
        const to = this.getSession(toId);
        if (!from || !to) return false;

        const tx = this.db.transaction(() => {
            this.db.prepare('UPDATE activity_events SET session_id = ? WHERE session_id = ?').run(toId, fromId);
            this.db.prepare('UPDATE activity_snapshots SET session_id = ? WHERE session_id = ?').run(toId, fromId);
            this.db.prepare('UPDATE activity_ocr_frames SET session_id = ? WHERE session_id = ?').run(toId, fromId);

            // Recompute counters & bounds on the target
            const counts = this.db
                .prepare(
                    `SELECT
                        (SELECT COUNT(*) FROM activity_events WHERE session_id = ?) AS ec,
                        (SELECT COUNT(*) FROM activity_snapshots WHERE session_id = ?) AS sc,
                        (SELECT COALESCE(SUM(size_bytes),0) FROM activity_snapshots WHERE session_id = ?) AS bytes`
                )
                .get(toId, toId, toId) as { ec: number; sc: number; bytes: number };

            const merged = mergeAppNameLists(from.appNames, to.appNames);
            const newStart = Math.min(from.startedAt, to.startedAt);
            const newEnd = Math.max(from.endedAt ?? from.startedAt, to.endedAt ?? to.startedAt);

            this.db
                .prepare(
                    `UPDATE activity_sessions
                       SET event_count = ?, snapshot_count = ?, total_bytes = ?,
                           app_names = ?, started_at = ?, ended_at = ?, duration_ms = ?, updated_at = ?
                     WHERE id = ?`
                )
                .run(counts.ec, counts.sc, counts.bytes, JSON.stringify(merged), newStart, newEnd, Math.max(0, newEnd - newStart), now(), toId);
            this.db.prepare('DELETE FROM activity_sessions WHERE id = ?').run(fromId);
        });
        try {
            tx.immediate();
            this.closedPerAppCache.delete(fromId);
            this.closedPerAppCache.delete(toId);
            return true;
        } catch (err) {
            console.error('[ActivityStore] mergeSessionInto failed:', err);
            return false;
        }
    }

    countSessions(): number {
        const row = this.db.prepare('SELECT COUNT(*) AS c FROM activity_sessions').get() as { c: number };
        return row.c;
    }

    // ── Events ────────────────────────────────────────────────

    insertEvent(
        sessionId: string,
        params: {
            timestamp: number;
            kind: EventKind;
            appName?: string | null;
            data?: Record<string, unknown>;
        }
    ): ActivityEventRow {
        const id = `ev_${randomUUID()}`;
        const t = now();
        this.db
            .prepare(
                `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at)
                 VALUES (?, ?, ?, ?, ?, ?, ?)`
            )
            .run(id, sessionId, params.timestamp, params.kind, params.appName ?? null, JSON.stringify(params.data ?? {}), t);
        this.incrementSessionCounters(sessionId, { events: 1, appName: params.appName ?? undefined });
        return {
            id,
            sessionId,
            timestamp: params.timestamp,
            kind: params.kind,
            appName: params.appName ?? null,
            data: params.data ?? {},
            createdAt: t,
        };
    }

    listEvents(sessionId: string, limit = 500): ActivityEventRow[] {
        const rows = this.db
            .prepare('SELECT * FROM activity_events WHERE session_id = ? ORDER BY timestamp ASC LIMIT ?')
            .all(sessionId, Math.min(Math.max(limit, 1), 5000));
        return (rows as any[]).map(rowToEvent);
    }

    /**
     * A session's events of the given kinds, oldest first. Browser visits and
     * window titles are read this way rather than picked out of listEvents():
     * a busy session's first few hundred events are app switches and input
     * bursts, and a LIMIT over all kinds left none of them (#475).
     */
    listEventsByKind(sessionId: string, kinds: readonly string[], limit = 500): ActivityEventRow[] {
        if (!kinds.length) return [];
        const rows = this.db
            .prepare(`SELECT * FROM activity_events WHERE session_id = ? AND kind IN (${kinds.map(() => '?').join(', ')}) ORDER BY timestamp ASC LIMIT ?`)
            .all(sessionId, ...kinds, Math.min(Math.max(limit, 1), 5000));
        return (rows as any[]).map(rowToEvent);
    }

    /**
     * Compute per-app focus duration for a session by scanning app_focus events.
     * Falls back to even distribution when no focus events are available
     * (e.g. on platforms without focus tracking).
     */
    perAppDurationsForSession(sessionId: string): Map<string, number> {
        const out = new Map<string, number>();
        const session = this.getSession(sessionId);
        if (!session) return out;
        const closedSig =
            session.endedAt !== null
                ? `${session.startedAt}:${session.endedAt}:${session.eventCount}:${session.updatedAt}:${session.appNames.join('\0')}`
                : null;
        if (closedSig !== null) {
            const cached = this.closedPerAppCache.get(session.id);
            if (cached && cached.sig === closedSig) {
                return new Map(cached.durations);
            }
        }
        const endTs = session.endedAt ?? Date.now();
        const startTs = session.startedAt;

        const rows = this.db
            .prepare(`SELECT timestamp, app_name FROM activity_events WHERE session_id = ? AND kind = 'app_focus' ORDER BY timestamp ASC`)
            .all(session.id) as Array<{ timestamp: number; app_name: string | null }>;

        if (rows.length === 0) {
            // No focus events — distribute across known apps evenly
            const apps = session.appNames;
            if (apps.length === 0) {
                if (closedSig !== null) this.storeClosedPerApp(session.id, closedSig, out);
                return out;
            }
            const per = Math.max(0, (endTs - startTs) / apps.length);
            for (const a of apps) out.set(a, (out.get(a) ?? 0) + per);
            if (closedSig !== null) this.storeClosedPerApp(session.id, closedSig, out);
            return out;
        }

        let prevTs = startTs;
        let prevApp: string | null = rows[0].app_name ?? null;
        for (let i = 0; i < rows.length; i++) {
            const { timestamp, app_name } = rows[i];
            if (prevApp) {
                const delta = Math.max(0, timestamp - prevTs);
                out.set(prevApp, (out.get(prevApp) ?? 0) + delta);
            }
            prevTs = timestamp;
            prevApp = app_name ?? prevApp;
        }
        if (prevApp) {
            out.set(prevApp, (out.get(prevApp) ?? 0) + Math.max(0, endTs - prevTs));
        }
        if (closedSig !== null) this.storeClosedPerApp(session.id, closedSig, out);
        return out;
    }

    private storeClosedPerApp(sessionId: string, sig: string, durations: Map<string, number>): void {
        if (this.closedPerAppCache.size >= 2048) this.closedPerAppCache.clear();
        this.closedPerAppCache.set(sessionId, { sig, durations: new Map(durations) });
    }

    // ── Snapshots ─────────────────────────────────────────────

    insertSnapshot(params: {
        sessionId: string;
        timestamp: number;
        filePath: string;
        width: number;
        height: number;
        sizeBytes: number;
        trigger: SnapshotTrigger;
        appName?: string | null;
        windowTitle?: string | null;
        hashHex?: string | null;
        histogram?: number[] | null;
        diffPct?: number | null;
    }): ActivitySnapshotRow {
        const id = `snap_${randomUUID()}`;
        const t = now();
        this.db
            .prepare(
                `INSERT INTO activity_snapshots (
                    id, session_id, timestamp, file_path, width, height, size_bytes,
                    trigger, app_name, window_title, hash_hex, histogram, diff_pct,
                    storage_tier, created_at
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'hot', ?)`
            )
            .run(
                id,
                params.sessionId,
                params.timestamp,
                params.filePath,
                params.width,
                params.height,
                params.sizeBytes,
                params.trigger,
                params.appName ?? null,
                params.windowTitle ?? null,
                params.hashHex ?? null,
                params.histogram ? JSON.stringify(params.histogram) : null,
                params.diffPct ?? null,
                t
            );
        this.incrementSessionCounters(params.sessionId, {
            snapshots: 1,
            bytes: params.sizeBytes,
            appName: params.appName ?? undefined,
        });
        return {
            id,
            sessionId: params.sessionId,
            timestamp: params.timestamp,
            filePath: params.filePath,
            width: params.width,
            height: params.height,
            sizeBytes: params.sizeBytes,
            trigger: params.trigger,
            appName: params.appName ?? null,
            windowTitle: params.windowTitle ?? null,
            hashHex: params.hashHex ?? null,
            histogram: params.histogram ?? null,
            diffPct: params.diffPct ?? null,
            storageTier: 'hot',
            createdAt: t,
        };
    }

    listSnapshots(sessionId: string, limit = 1000): ActivitySnapshotRow[] {
        const rows = this.db
            .prepare('SELECT * FROM activity_snapshots WHERE session_id = ? ORDER BY timestamp ASC LIMIT ?')
            .all(sessionId, Math.min(Math.max(limit, 1), 10000));
        return (rows as any[]).map(rowToSnapshot);
    }

    getLatestSnapshotInSession(sessionId: string): ActivitySnapshotRow | null {
        const row = this.db.prepare('SELECT * FROM activity_snapshots WHERE session_id = ? ORDER BY timestamp DESC LIMIT 1').get(sessionId);
        return row ? rowToSnapshot(row) : null;
    }

    getLatestSnapshotAnywhere(): ActivitySnapshotRow | null {
        const row = this.db.prepare('SELECT * FROM activity_snapshots ORDER BY timestamp DESC LIMIT 1').get();
        return row ? rowToSnapshot(row) : null;
    }

    deleteSnapshot(id: string): void {
        this.db.prepare('DELETE FROM activity_snapshots WHERE id = ?').run(id);
    }

    listSnapshotsForTier(tier: StorageTier, limit: number): ActivitySnapshotRow[] {
        const rows = this.db.prepare('SELECT * FROM activity_snapshots WHERE storage_tier = ? ORDER BY timestamp ASC LIMIT ?').all(tier, limit);
        return (rows as any[]).map(rowToSnapshot);
    }

    setSnapshotTier(id: string, tier: StorageTier): void {
        this.db.prepare('UPDATE activity_snapshots SET storage_tier = ? WHERE id = ?').run(tier, id);
    }

    /** Update size/width/height after tier-demotion recompression. */
    updateSnapshotAfterRecompress(id: string, params: { sizeBytes: number; width?: number; height?: number; filePath?: string; tier?: StorageTier }): void {
        const session = this.db.prepare('SELECT session_id, size_bytes FROM activity_snapshots WHERE id = ?').get(id) as
            | { session_id: string; size_bytes: number }
            | undefined;
        if (!session) return;
        const delta = params.sizeBytes - (session.size_bytes ?? 0);

        this.db
            .prepare(
                `UPDATE activity_snapshots
                   SET size_bytes = ?,
                       width = COALESCE(?, width),
                       height = COALESCE(?, height),
                       file_path = COALESCE(?, file_path),
                       storage_tier = COALESCE(?, storage_tier)
                 WHERE id = ?`
            )
            .run(params.sizeBytes, params.width ?? null, params.height ?? null, params.filePath ?? null, params.tier ?? null, id);

        // Keep the session's cached total_bytes consistent.
        this.db
            .prepare('UPDATE activity_sessions SET total_bytes = MAX(0, total_bytes + ?), updated_at = ? WHERE id = ?')
            .run(delta, now(), session.session_id);
    }

    totalStorageBytes(): number {
        if (process.env.ALMA_NO_SNAPSHOT_SIZE_COUNTER !== '1') {
            try {
                const cached = this.db
                    .prepare("SELECT value FROM fts_metadata WHERE key = 'activity_snapshots_total_bytes'")
                    .get() as { value?: string } | undefined;
                if (cached?.value !== undefined) {
                    const n = Number(cached.value);
                    if (Number.isFinite(n) && n >= 0) return n;
                }
            } catch {
                // Fall back to full sum when fts_metadata is absent (e.g. minimal test DB).
            }
        }
        const row = this.db.prepare('SELECT COALESCE(SUM(size_bytes), 0) AS total FROM activity_snapshots').get() as { total: number };
        return row.total ?? 0;
    }

    // ── OCR frames ────────────────────────────────────────────

    insertOcrFrame(params: { snapshotId: string; sessionId: string; text: string }): ActivityOcrFrameRow {
        const id = `ocr_${randomUUID()}`;
        const t = now();
        const charCount = params.text.length;
        const tokenCount = approximateTokenCount(params.text);
        this.db
            .prepare(
                `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, char_count, token_count, created_at)
                 VALUES (?, ?, ?, ?, ?, ?, ?)`
            )
            .run(id, params.snapshotId, params.sessionId, params.text, charCount, tokenCount, t);
        if (params.text && this.ocrFtsVersion() === '1') {
            try {
                this.db.prepare('INSERT INTO activity_ocr_fts (frame_id, text) VALUES (?, ?)').run(id, params.text);
            } catch {}
        }
        return {
            id,
            snapshotId: params.snapshotId,
            sessionId: params.sessionId,
            text: params.text,
            charCount,
            tokenCount,
            embedding: null,
            embeddingModel: null,
            embeddingDim: null,
            createdAt: t,
        };
    }

    listOcrForSession(sessionId: string, limit = 500): ActivityOcrFrameRow[] {
        const rows = this.db
            .prepare(
                `SELECT f.* FROM activity_ocr_frames f
                 WHERE f.session_id = ?
                 ORDER BY f.created_at ASC LIMIT ?`
            )
            .all(sessionId, Math.min(Math.max(limit, 1), 5000));
        return (rows as any[]).map(rowToOcrFrame);
    }

    listOcrPendingEmbedding(limit: number): ActivityOcrFrameRow[] {
        const rows = this.db
            .prepare('SELECT * FROM activity_ocr_frames WHERE embedding IS NULL ORDER BY created_at ASC LIMIT ?')
            .all(Math.min(Math.max(limit, 1), 1000));
        return (rows as any[]).map(rowToOcrFrame);
    }

    updateOcrEmbedding(id: string, embedding: Float32Array, model: string): void {
        this.db
            .prepare('UPDATE activity_ocr_frames SET embedding = ?, embedding_model = ?, embedding_dim = ? WHERE id = ?')
            .run(float32ToBuffer(embedding), model, embedding.length, id);
        this.embeddingRevision++;
    }

    /** Cheap covering-index watermark for ActivityEmbedder's normalized vector cache. */
    getOcrEmbeddingWatermark(): { count: number; maxCreatedAt: number; revision: number } {
        const row = this.db
            .prepare('SELECT COUNT(*) AS c, COALESCE(MAX(created_at), 0) AS m FROM activity_ocr_frames WHERE embedding IS NOT NULL')
            .get() as { c?: number; m?: number } | undefined;
        return {
            count: Number(row?.c) || 0,
            maxCreatedAt: Number(row?.m) || 0,
            revision: this.embeddingRevision,
        };
    }

    listOcrWithEmbeddings(limit: number, sinceMs: number | null = null): ActivityOcrFrameRow[] {
        const rows =
            sinceMs != null
                ? this.db
                      .prepare('SELECT * FROM activity_ocr_frames WHERE embedding IS NOT NULL AND created_at >= ? ORDER BY created_at DESC LIMIT ?')
                      .all(sinceMs, limit)
                : this.db.prepare('SELECT * FROM activity_ocr_frames WHERE embedding IS NOT NULL ORDER BY created_at DESC LIMIT ?').all(limit);
        return (rows as any[]).map(rowToOcrFrame);
    }

    /**
     * Lightweight embedding scan for semantic ranking: skips multi-KB `text`
     * columns during candidate scoring, then callers hydrate only top-K winners
     * via `getOcrFramesByIds`. Uses `idx_activity_ocr_frames_embedded_time`.
     */
    listOcrEmbeddingsForSearch(
        limit: number,
        sinceMs: number | null = null
    ): Array<{ id: string; sessionId: string; createdAt: number; embedding: Float32Array }> {
        const rows = (
            sinceMs != null
                ? this.db
                      .prepare(
                          'SELECT id, session_id, created_at, embedding FROM activity_ocr_frames WHERE embedding IS NOT NULL AND created_at >= ? ORDER BY created_at DESC LIMIT ?'
                      )
                      .all(sinceMs, limit)
                : this.db
                      .prepare(
                          'SELECT id, session_id, created_at, embedding FROM activity_ocr_frames WHERE embedding IS NOT NULL ORDER BY created_at DESC LIMIT ?'
                      )
                      .all(limit)
        ) as Array<{ id: string; session_id: string; created_at: number; embedding: Buffer | null }>;
        const out: Array<{ id: string; sessionId: string; createdAt: number; embedding: Float32Array }> = [];
        for (const r of rows) {
            if (!r.embedding) continue;
            out.push({ id: r.id, sessionId: r.session_id, createdAt: r.created_at, embedding: bufferToFloat32(r.embedding) });
        }
        return out;
    }

    getOcrFramesByIds(ids: string[]): Map<string, ActivityOcrFrameRow> {
        const out = new Map<string, ActivityOcrFrameRow>();
        if (ids.length === 0) return out;
        const placeholders = ids.map(() => '?').join(',');
        const rows = this.db.prepare(`SELECT * FROM activity_ocr_frames WHERE id IN (${placeholders})`).all(...ids) as any[];
        for (const r of rows) {
            const frame = rowToOcrFrame(r);
            out.set(frame.id, frame);
        }
        return out;
    }

    searchOcrText(keyword: string, limit: number): ActivityOcrFrameRow[] {
        const clamped = Math.min(Math.max(limit, 1), 500);
        // Fast path: trigram FTS5 index (INDEX 0:M2, ~0.3 ms vs ~105 ms full scan + temp B-tree).
        // SQLite trigram requires >= 3 codepoints and matches literal `_` (whereas LIKE treats `_` as wildcard).
        const ftsVer = !keyword.includes('_') && Array.from(keyword).length >= 3 ? this.ocrFtsVersion() : '0';
        if (ftsVer === '2' || ftsVer === '1') {
            try {
                const ftsQuery = `"${keyword.replace(/"/g, '""')}"`;
                const joinCond = ftsVer === '2' ? 'f.rowid = idx.rowid' : 'f.id = idx.frame_id';
                const rows = this.db
                    .prepare(
                        `SELECT f.id, f.snapshot_id, f.session_id, f.text, f.char_count, f.token_count,
                                f.embedding_model, f.embedding_dim, f.created_at
                         FROM activity_ocr_fts idx
                         JOIN activity_ocr_frames f ON ${joinCond}
                         WHERE activity_ocr_fts MATCH ?
                         ORDER BY f.created_at DESC
                         LIMIT ?`
                    )
                    .all(ftsQuery, clamped);
                return (rows as any[]).map(rowToOcrFrame);
            } catch {}
        }
        const like = `%${keyword.replace(/%/g, '\\%')}%`;
        const rows = this.db
            .prepare(
                'SELECT id, snapshot_id, session_id, text, char_count, token_count, embedding_model, embedding_dim, created_at FROM activity_ocr_frames WHERE text LIKE ? ESCAPE ' +
                    `'\\'` +
                    ' ORDER BY created_at DESC LIMIT ?'
            )
            .all(like, clamped);
        return (rows as any[]).map(rowToOcrFrame);
    }

    // ── Summaries ─────────────────────────────────────────────

    upsertSummary(params: {
        kind: ActivitySummaryKind;
        dateKey: string;
        summary?: string | null;
        stats: Record<string, unknown>;
        model?: string | null;
        isPartial?: boolean;
    }): ActivitySummaryRow {
        const id = `${params.kind}:${params.dateKey}`;
        const t = now();
        const existing = this.db.prepare('SELECT * FROM activity_summaries WHERE kind = ? AND date_key = ?').get(params.kind, params.dateKey);

        if (existing) {
            this.db
                .prepare(
                    `UPDATE activity_summaries
                       SET summary = ?, stats = ?, model = ?, is_partial = ?, updated_at = ?
                     WHERE kind = ? AND date_key = ?`
                )
                .run(
                    params.summary ?? null,
                    JSON.stringify(params.stats ?? {}),
                    params.model ?? null,
                    params.isPartial === false ? 0 : 1,
                    t,
                    params.kind,
                    params.dateKey
                );
        } else {
            this.db
                .prepare(
                    `INSERT INTO activity_summaries (id, kind, date_key, summary, stats, model, is_partial, created_at, updated_at)
                     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
                )
                .run(
                    id,
                    params.kind,
                    params.dateKey,
                    params.summary ?? null,
                    JSON.stringify(params.stats ?? {}),
                    params.model ?? null,
                    params.isPartial === false ? 0 : 1,
                    t,
                    t
                );
        }
        return this.getSummary(params.kind, params.dateKey)!;
    }

    getSummary(kind: ActivitySummaryKind, dateKey: string): ActivitySummaryRow | null {
        const row = this.db.prepare('SELECT * FROM activity_summaries WHERE kind = ? AND date_key = ?').get(kind, dateKey);
        return row ? rowToSummary(row) : null;
    }

    // ── Maintenance ───────────────────────────────────────────

    /**
     * Failed sessions whose next retry is due: fewer than `maxAttempts`
     * retries so far and a retry time that has passed (or was never set — a
     * session that failed before retries existed gets one).
     */
    listRetryableFailedSessions(at: number, maxAttempts: number, limit: number): ActivitySessionRow[] {
        const rows = this.db
            .prepare(
                `SELECT * FROM activity_sessions
                  WHERE analysis_status = 'failed'
                    AND analysis_attempts < ?
                    AND (analysis_retry_at IS NULL OR analysis_retry_at <= ?)
                  ORDER BY COALESCE(analysis_retry_at, 0) ASC, started_at DESC
                  LIMIT ?`
            )
            .all(maxAttempts, at, limit);
        return (rows as any[]).map(rowToSession);
    }

    /** Counts one more failed attempt and sets when the next is due; returns the attempts so far. */
    recordAnalysisFailure(id: string, backoff: (attempts: number) => number, at = now()): number {
        const row = this.db.prepare('SELECT analysis_attempts FROM activity_sessions WHERE id = ?').get(id) as { analysis_attempts: number } | undefined;
        if (!row) return 0;
        const attempts = (row.analysis_attempts ?? 0) + 1;
        this.db
            .prepare('UPDATE activity_sessions SET analysis_attempts = ?, analysis_retry_at = ? WHERE id = ?')
            .run(attempts, at + backoff(attempts), id);
        return attempts;
    }

    /** A session analyzed (or skipped) starts its retry budget over. */
    clearAnalysisRetry(id: string): void {
        this.db.prepare('UPDATE activity_sessions SET analysis_attempts = 0, analysis_retry_at = NULL WHERE id = ?').run(id);
    }

    /** Re-analyze asked for by hand: every failed session goes back to pending with a fresh retry budget. */
    resetFailedSessions(): number {
        return this.db
            .prepare(
                `UPDATE activity_sessions
                    SET analysis_status = 'pending', analysis_error = NULL,
                        analysis_attempts = 0, analysis_retry_at = NULL, updated_at = ?
                  WHERE analysis_status = 'failed'`
            )
            .run(now()).changes;
    }

    countFailedSessions(): number {
        const row = this.db.prepare("SELECT COUNT(*) AS n FROM activity_sessions WHERE analysis_status = 'failed'").get() as { n: number };
        return row.n ?? 0;
    }

    /**
     * Deletes up to `limit` raw input events (click / keypress) older than
     * `before`, oldest first. The session keeps its event_count and its
     * analysis; only the per-keystroke rows go (alma-releases#620: nothing
     * ever deleted them, and they were most of the database).
     */
    pruneInputEvents(before: number, limit: number): number {
        return this.db
            .prepare(
                `DELETE FROM activity_events WHERE rowid IN (
                    SELECT rowid FROM activity_events
                     WHERE kind IN ('click', 'keypress') AND timestamp < ?
                     LIMIT ?)`
            )
            .run(before, limit).changes;
    }

    /**
     * Removes up to `limit` legacy orphan `activity_ocr_frames` rows whose backing
     * `activity_snapshots` row no longer exists.
     */
    pruneOrphanOcrFrames(limit: number): number {
        if (limit <= 0) return 0;
        try {
            const res = this.db
                .prepare(
                    `DELETE FROM activity_ocr_frames WHERE rowid IN (
                        SELECT f.rowid FROM activity_ocr_frames f
                         WHERE f.snapshot_id IS NOT NULL
                           AND NOT EXISTS (SELECT 1 FROM activity_snapshots s WHERE s.id = f.snapshot_id)
                         LIMIT ?)`
                )
                .run(limit);
            const n = Number(res.changes) || 0;
            if (n > 0) this.embeddingRevision++;
            return n;
        } catch {
            return 0;
        }
    }

    /**
     * Removes up to `limit` `turn_contexts` rows belonging to threads inactive
     * before `cutoffIso` (provider prompt caches expire in minutes to hours) or
     * whose thread row no longer exists.
     */
    pruneStaleTurnContexts(cutoffIso: string, limit: number): number {
        if (limit <= 0 || !cutoffIso) return 0;
        try {
            const res = this.db
                .prepare(
                    `DELETE FROM turn_contexts WHERE rowid IN (
                        SELECT tc.rowid FROM turn_contexts tc
                         LEFT JOIN chat_threads t ON t.id = tc.thread_id
                         WHERE t.id IS NULL
                            OR (length(t.updated_at) >= 19 AND substr(t.updated_at, 5, 1) = '-' AND t.updated_at < ?)
                         LIMIT ?)`
                )
                .run(cutoffIso, limit);
            return Number(res.changes) || 0;
        } catch {
            return 0;
        }
    }

    /**
     * Removes up to `limit` rows from a whitelisted table whose ISO-8601 UTC
     * timestamp column is older than `cutoffIso`.
     */
    pruneStaleByIso(
        table: 'agent_op_trace_steps' | 'model_capabilities_cache' | 'aux_usage_records',
        col: 'created_at' | 'updated_at',
        cutoffIso: string,
        limit: number
    ): number {
        if (limit <= 0 || !cutoffIso) return 0;
        try {
            const res = this.db
                .prepare(
                    `DELETE FROM ${table} WHERE rowid IN (
                        SELECT rowid FROM ${table}
                         WHERE length(${col}) >= 19 AND substr(${col}, 5, 1) = '-' AND ${col} < ?
                         LIMIT ?)`
                )
                .run(cutoffIso, limit);
            return Number(res.changes) || 0;
        } catch {
            return 0;
        }
    }

    /**
     * Removes up to `limit` orphan `thread_diff_stats_cache` rows whose thread
     * no longer exists in `chat_threads`.
     */
    pruneOrphanDiffStats(limit: number): number {
        if (limit <= 0) return 0;
        try {
            const res = this.db
                .prepare(
                    `DELETE FROM thread_diff_stats_cache WHERE rowid IN (
                        SELECT d.rowid FROM thread_diff_stats_cache d
                         LEFT JOIN chat_threads t ON t.id = d.id
                         WHERE t.id IS NULL
                         LIMIT ?)`
                )
                .run(limit);
            return Number(res.changes) || 0;
        } catch {
            return 0;
        }
    }

    /**
     * Removes up to `limit` orphan `activity_ocr_fts` rows whose backing
     * `activity_ocr_frames` row was deleted (e.g. snapshot cascade deletes).
     */
    pruneOcrFtsOrphans(limit: number): number {
        if (limit <= 0 || this.ocrFtsVersion() !== '1') return 0;
        try {
            const res = this.db
                .prepare(
                    `DELETE FROM activity_ocr_fts WHERE rowid IN (
                        SELECT idx.rowid FROM activity_ocr_fts idx
                         LEFT JOIN activity_ocr_frames f ON f.id = idx.frame_id
                         WHERE f.id IS NULL
                         LIMIT ?)`
                )
                .run(limit);
            return Number(res.changes) || 0;
        } catch {
            return 0;
        }
    }

    /** The index pruning walks; built on first use, in an idle rotator pass, not at launch. */
    ensureEventPruneIndex(): void {
        this.db.exec('CREATE INDEX IF NOT EXISTS idx_activity_events_kind_timestamp ON activity_events(kind, timestamp)');
        try {
            this.db.exec(
                'CREATE INDEX IF NOT EXISTS idx_activity_events_session_kind_ts ON activity_events(session_id, kind, timestamp, app_name)'
            );
            const hasStat1 = this.db.prepare("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1' LIMIT 1").get();
            const hasIdxStat = hasStat1
                ? this.db.prepare("SELECT 1 FROM sqlite_stat1 WHERE idx = 'idx_activity_events_session_kind_ts' LIMIT 1").get()
                : null;
            if (!hasIdxStat) this.db.exec('ANALYZE activity_events');
        } catch {
            // Non-fatal on older/minimal schemas or read-only connections.
        }
    }

    /** The database file; empty for an in-memory database. */
    databasePath(): string {
        const name = (this.db as { name?: string }).name ?? '';
        return name && name !== ':memory:' ? name : '';
    }

    pageStats(): { autoVacuum: number; freelistPages: number; pageSize: number; pageCount: number } {
        // prepare/exec, not better-sqlite3's pragma(), so node:sqlite runs it in tests.
        const n = (p: string) => Number(Object.values((this.db.prepare(`PRAGMA ${p}`).get() as object) ?? {})[0]) || 0;
        return { autoVacuum: n('auto_vacuum'), freelistPages: n('freelist_count'), pageSize: n('page_size'), pageCount: n('page_count') };
    }

    /** Hands up to `pages` free pages back to the file system (auto_vacuum = INCREMENTAL only). */
    incrementalVacuum(pages: number): void {
        this.db.exec(`PRAGMA incremental_vacuum(${Math.max(1, Math.floor(pages))})`);
    }

    /**
     * A database made before incremental auto-vacuum was the default
     * (auto_vacuum = NONE) never shrinks: free pages stay in the file, and
     * incremental_vacuum does nothing. Switching it takes one full VACUUM —
     * the caller runs this only while the user is idle, never at launch.
     */
    enableIncrementalAutoVacuum(): void {
        this.db.exec('PRAGMA wal_checkpoint(TRUNCATE)');
        this.db.exec('PRAGMA auto_vacuum = INCREMENTAL');
        this.db.exec('VACUUM');
        this.db.exec('PRAGMA wal_checkpoint(TRUNCATE)');
    }

    vacuum(): void {
        try {
            this.db.exec('VACUUM');
        } catch (err) {
            console.error('[ActivityStore] VACUUM failed:', err);
        }
    }
}

// Rough token estimate used to keep analyzer prompts from blowing up.
function approximateTokenCount(s: string): number {
    if (!s) return 0;
    return Math.ceil(s.length / 4);
}

function mergeAppNameLists(a: string[], b: string[]): string[] {
    const set = new Set<string>();
    for (const x of a) if (x && x.trim()) set.add(x);
    for (const x of b) if (x && x.trim()) set.add(x);
    return [...set];
}

// ── Utility: embedding helpers exported for callers ─────────

export const activityStoreUtils = {
    float32ToBuffer,
    bufferToFloat32,
    approximateTokenCount,
};

/**
 * Duplicate assistant reply cleanup & automated notice burst-dedup guard.
 * Exact behavioral parity with server-go/internal/threadshttp/dedupe_replies.go.
 */

export interface DedupeSqliteLike {
    prepare(sql: string): {
        get(...params: unknown[]): unknown;
        all(...params: unknown[]): unknown[];
        run(...params: unknown[]): unknown;
    };
    transaction<T>(fn: () => T): { immediate(): T };
}

export type DedupeRepliesResult =
    | { status: 200; removed: number; kept: number }
    | { status: 404 | 409; error: string };

const CHUNK_SIZE = 400;
const NOTICE_BURST_WINDOW_MS = 60_000;
const NOTICE_CONSECUTIVE_CAP = 3;
const NOTICE_CONSECUTIVE_WINDOW_MS = 15 * 60_000;

/**
 * Classify one top-level chat_messages row for duplicate-reply cleanup / notice burst dedup.
 * Mirrors server-go/internal/threadshttp/dedupe_replies.go dedupeReplyClassify.
 */
export function classifyDedupeReply(
    msgRaw: string,
    metaRaw: string | null | undefined
): { normText: string; eligible: boolean; isBoundary: boolean } {
    let meta: Record<string, unknown> | null = null;
    if (metaRaw && metaRaw.trim()) {
        try {
            const parsed = JSON.parse(metaRaw);
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) meta = parsed as Record<string, unknown>;
        } catch {
            return { normText: '', eligible: false, isBoundary: true };
        }
    }
    if (meta) {
        if (
            meta.isCompactionIndicator ||
            meta.isCompactionSummary ||
            meta.isRecoveryInjected ||
            (typeof meta.compactionSummary === 'string' && meta.compactionSummary.trim() !== '') ||
            (typeof meta.compactedPartsBefore === 'number' && meta.compactedPartsBefore > 0)
        ) {
            return { normText: '', eligible: false, isBoundary: true };
        }
    }
    let msg: Record<string, unknown>;
    try {
        const parsed = JSON.parse(msgRaw);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            return { normText: '', eligible: false, isBoundary: true };
        }
        msg = parsed as Record<string, unknown>;
    } catch {
        return { normText: '', eligible: false, isBoundary: true };
    }
    if (msg.role !== 'assistant') {
        return { normText: '', eligible: false, isBoundary: true };
    }
    if (meta) {
        if (meta.voice) return { normText: '', eligible: false, isBoundary: false };
        if (Array.isArray(meta.endResources) && meta.endResources.length > 0) {
            return { normText: '', eligible: false, isBoundary: false };
        }
    }
    const textChunks: string[] = [];
    if (msg.parts !== undefined && msg.parts !== null) {
        if (!Array.isArray(msg.parts)) return { normText: '', eligible: false, isBoundary: false };
        for (const p of msg.parts) {
            if (!p || typeof p !== 'object' || Array.isArray(p)) return { normText: '', eligible: false, isBoundary: false };
            const po = p as Record<string, unknown>;
            const pt = typeof po.type === 'string' ? po.type : '';
            if (pt === 'text') {
                if (typeof po.text === 'string' && po.text.trim() !== '') textChunks.push(po.text);
            } else if (pt === 'step-start' || pt === 'reasoning') {
                // Structural step markers and reasoning do not introduce distinct tool/file/image outputs.
            } else {
                return { normText: '', eligible: false, isBoundary: false };
            }
        }
    } else if (typeof msg.content === 'string' && msg.content.trim() !== '') {
        textChunks.push(msg.content);
    }
    const normText = textChunks.join('\n').trim();
    if (!normText) return { normText: '', eligible: false, isBoundary: false };
    return { normText, eligible: true, isBoundary: false };
}

/**
 * Atomically remove duplicate assistant replies on a thread's active path and cleanly
 * re-link surviving neighbors' parent_id + thread metadata.activePath/savedTails.
 */
export function dedupeDuplicateRepliesInDb(
    sqlite: DedupeSqliteLike,
    threadId: string,
    options?: { messageId?: string; deleteFts?: (messageId: string) => void; nowIso?: string }
): DedupeRepliesResult {
    const targetMessageId = options?.messageId?.trim() || '';

    return sqlite.transaction(() => {
        const threadRow = sqlite
            .prepare('SELECT metadata, is_generating FROM chat_threads WHERE id = ?')
            .get(threadId) as { metadata: string | null; is_generating: number | null } | undefined;
        if (!threadRow) {
            return { status: 404 as const, error: 'Thread not found' };
        }
        if (threadRow.is_generating) {
            return { status: 409 as const, error: 'Thread is generating' };
        }

        const rows = sqlite
            .prepare(
                'SELECT id, parent_id, message, metadata FROM chat_messages WHERE thread_id = ? AND parent_tool_call_id IS NULL ORDER BY timestamp ASC, created_at ASC, rowid ASC'
            )
            .all(threadId) as Array<{ id: string; parent_id: string | null; message: string; metadata: string | null }>;

        type Classified = {
            id: string;
            parentId: string | null;
            normText: string;
            eligible: boolean;
            isBoundary: boolean;
        };
        const orderedAll: string[] = [];
        const byId = new Map<string, Classified>();
        for (const r of rows) {
            const c = classifyDedupeReply(r.message, r.metadata);
            orderedAll.push(r.id);
            byId.set(r.id, { id: r.id, parentId: r.parent_id, ...c });
        }

        if (targetMessageId && !byId.has(targetMessageId)) {
            return { status: 404 as const, error: 'Message not found' };
        }

        let threadMeta: Record<string, unknown> = {};
        if (threadRow.metadata && threadRow.metadata.trim()) {
            try {
                const parsed = JSON.parse(threadRow.metadata);
                if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                    threadMeta = parsed as Record<string, unknown>;
                }
            } catch {}
        }

        let activePath: string[] = [];
        if (Array.isArray(threadMeta.activePath) && threadMeta.activePath.length > 0) {
            const seen = new Set<string>();
            for (const item of threadMeta.activePath) {
                if (typeof item === 'string' && !seen.has(item) && byId.has(item)) {
                    seen.add(item);
                    activePath.push(item);
                }
            }
        }
        if (activePath.length === 0) {
            activePath = orderedAll;
        }

        const delSet = new Set<string>();
        if (targetMessageId) {
            const targetIdx = activePath.indexOf(targetMessageId);
            if (targetIdx >= 0) {
                const target = byId.get(activePath[targetIdx]);
                if (target?.eligible) {
                    let segStart = targetIdx;
                    while (segStart > 0 && !byId.get(activePath[segStart - 1])?.isBoundary) segStart--;
                    let segEnd = targetIdx + 1;
                    while (segEnd < activePath.length && !byId.get(activePath[segEnd])?.isBoundary) segEnd++;
                    let keptFirst = false;
                    for (let i = segStart; i < segEnd; i++) {
                        const row = byId.get(activePath[i]);
                        if (!row || !row.eligible || row.normText !== target.normText) continue;
                        if (!keptFirst) keptFirst = true;
                        else delSet.add(row.id);
                    }
                }
            }
        } else {
            let prevText = '';
            for (const id of activePath) {
                const row = byId.get(id);
                if (!row || !row.eligible) {
                    prevText = '';
                    continue;
                }
                if (prevText !== '' && row.normText === prevText) {
                    delSet.add(id);
                } else {
                    prevText = row.normText;
                }
            }
        }

        const toDelete: string[] = [];
        const surviving: string[] = [];
        for (const id of activePath) {
            if (delSet.has(id)) toDelete.push(id);
            else surviving.push(id);
        }

        if (toDelete.length === 0) {
            return { status: 200 as const, removed: 0, kept: surviving.length };
        }

        const redirect = new Map<string, string | null>();
        let lastKept: string | null = null;
        for (const id of activePath) {
            if (delSet.has(id)) redirect.set(id, lastKept);
            else lastKept = id;
        }

        const relinkRows = sqlite
            .prepare('SELECT id, parent_id FROM chat_messages WHERE thread_id = ? AND parent_id IS NOT NULL')
            .all(threadId) as Array<{ id: string; parent_id: string }>;
        const updateParentStmt = sqlite.prepare('UPDATE chat_messages SET parent_id = ? WHERE id = ?');
        for (const r of relinkRows) {
            if (delSet.has(r.id)) continue;
            if (redirect.has(r.parent_id)) {
                updateParentStmt.run(redirect.get(r.parent_id) ?? null, r.id);
            }
        }

        if (options?.deleteFts) {
            for (const id of toDelete) {
                options.deleteFts(id);
            }
        }
        for (let i = 0; i < toDelete.length; i += CHUNK_SIZE) {
            const chunk = toDelete.slice(i, i + CHUNK_SIZE);
            const placeholders = chunk.map(() => '?').join(',');
            try {
                sqlite.prepare(`DELETE FROM gallery_images WHERE message_id IN (${placeholders})`).run(...chunk);
            } catch {}
            try {
                sqlite.prepare(`DELETE FROM reference_links WHERE message_id IN (${placeholders})`).run(...chunk);
            } catch {}
            sqlite.prepare(`DELETE FROM chat_messages WHERE id IN (${placeholders})`).run(...chunk);
        }

        const nextMeta: Record<string, unknown> = { ...threadMeta, activePath: surviving };
        if (threadMeta.savedTails && typeof threadMeta.savedTails === 'object' && !Array.isArray(threadMeta.savedTails)) {
            const nextTails: Record<string, string[]> = {};
            for (const [k, v] of Object.entries(threadMeta.savedTails as Record<string, unknown>)) {
                if (delSet.has(k)) continue;
                if (Array.isArray(v)) {
                    nextTails[k] = v.filter((x): x is string => typeof x === 'string' && !delSet.has(x));
                }
            }
            nextMeta.savedTails = nextTails;
        }

        sqlite
            .prepare('UPDATE chat_threads SET metadata = ?, updated_at = ? WHERE id = ?')
            .run(JSON.stringify(nextMeta), options?.nowIso ?? new Date().toISOString(), threadId);

        return { status: 200 as const, removed: toDelete.length, kept: surviving.length };
    }).immediate();
}

/**
 * Burst-dedup guard for automated/daemon notifications (POST /api/threads/:threadId/notify
 * and personal notices). Returns the existing tail message id when identical trimmed text
 * was already posted as the latest assistant/notice message within 60s, or repeated 3+ times
 * consecutively at the tail within 15m.
 */
export function findRecentDuplicateNoticeInDb(
    sqlite: Pick<DedupeSqliteLike, 'prepare'>,
    threadId: string,
    text: string,
    nowMs = Date.now()
): string | null {
    const trimmed = text.trim();
    if (!trimmed) return null;

    const threadRow = sqlite
        .prepare('SELECT metadata, is_generating FROM chat_threads WHERE id = ?')
        .get(threadId) as { metadata: string | null; is_generating: number | null } | undefined;
    if (!threadRow || threadRow.is_generating) return null;

    let tailIds: string[] = [];
    if (threadRow.metadata && threadRow.metadata.trim()) {
        try {
            const meta = JSON.parse(threadRow.metadata) as { activePath?: unknown };
            if (Array.isArray(meta.activePath) && meta.activePath.length > 0) {
                tailIds = meta.activePath.slice(-NOTICE_CONSECUTIVE_CAP).filter((x): x is string => typeof x === 'string');
            }
        } catch {}
    }

    type TailRow = { id: string; message: string; metadata: string | null; created_at: string; timestamp: string };
    let tail: TailRow[] = [];
    if (tailIds.length > 0) {
        const placeholders = tailIds.map(() => '?').join(',');
        const rows = sqlite
            .prepare(`SELECT id, message, metadata, created_at, timestamp FROM chat_messages WHERE thread_id = ? AND id IN (${placeholders})`)
            .all(threadId, ...tailIds) as TailRow[];
        const byId = new Map(rows.map(r => [r.id, r]));
        tail = tailIds.map(id => byId.get(id)).filter((r): r is TailRow => r !== undefined);
    } else {
        const rows = sqlite
            .prepare(
                'SELECT id, message, metadata, created_at, timestamp FROM chat_messages WHERE thread_id = ? AND parent_tool_call_id IS NULL ORDER BY timestamp DESC, created_at DESC, rowid DESC LIMIT ?'
            )
            .all(threadId, NOTICE_CONSECUTIVE_CAP) as TailRow[];
        tail = rows.reverse();
    }
    if (tail.length === 0) return null;

    const last = tail[tail.length - 1];
    const lastClassified = classifyDedupeReply(last.message, last.metadata);
    if (!lastClassified.eligible || lastClassified.normText !== trimmed) return null;
    const lastMs = Date.parse(last.created_at) || Date.parse(last.timestamp);
    if (!Number.isFinite(lastMs)) return null;

    if (nowMs - lastMs <= NOTICE_BURST_WINDOW_MS) return last.id;
    if (tail.length >= NOTICE_CONSECUTIVE_CAP && nowMs - lastMs <= NOTICE_CONSECUTIVE_WINDOW_MS) {
        const slice = tail.slice(-NOTICE_CONSECUTIVE_CAP);
        if (
            slice.every(r => {
                const c = classifyDedupeReply(r.message, r.metadata);
                return c.eligible && c.normText === trimmed;
            })
        ) {
            return last.id;
        }
    }
    return null;
}

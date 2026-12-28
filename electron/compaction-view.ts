/**
 * THE single rulebook for turning stored thread rows into the message list the
 * LLM actually sees, with respect to compaction state.
 *
 * Four call sites used to carry hand-rolled copies of this filter (main
 * generation, manual /compact, GET context-usage, post-response usage
 * broadcast) — exactly the divergence PM-143 lesson 3 warned about. They had
 * already drifted: the main-generation copy let a compaction indicator WITHOUT
 * a summary (fallbackCompaction produces those) fall through as a regular
 * message, so the literal "🗜️ **Context Compacted**" divider text was sent to
 * the model as assistant output.
 *
 * Rules:
 * - A row marked `isCompacted` is dead: its content lives on in a summary.
 * - A compaction indicator WITH a summary re-materializes as a `user` message
 *   wrapping the summary. It keeps the indicator's own id so a LATER
 *   compaction can mark the indicator itself as compacted in turn.
 * - A compaction indicator WITHOUT a summary (pure truncation) contributes
 *   nothing — it must never leak its human-facing divider text into the
 *   prompt.
 * - A row marked `compactedPartsBefore: n` is PARTIALLY dead: its first `n`
 *   parts (completed tool steps of one huge agentic turn) live on in a
 *   summary, the rest is still live. The effective message carries the offset
 *   in its metadata so a later compaction can extend the boundary.
 * - A row marked `toolOutputsClearedThrough: <tool call id>` (the last such
 *   row whose call is still there wins) clears old tool outputs: each clearable output up to that call
 *   reads as a short note (tool-output-clearing.ts).
 */

import type { UIMessage } from 'ai';

import { activeWorkBlockOf, resumeHint } from './active-work';
import { hasAssistantContentParts } from './assistant-content';
import { applyToolOutputsCleared, clearingMark } from './tool-output-clearing';
import { replyOrCitesContextText } from '../shared/lib/messageReply';

export interface CompactionViewRow {
    id: string;
    message: UIMessage;
    createdAt?: string;
    timestamp?: string;
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    metadata?: Record<string, any> | null;
}

export const COMPACTION_SUMMARY_TAG = 'context_from_earlier_conversation';

export function wrapCompactionSummary(summary: string): string {
    return `<${COMPACTION_SUMMARY_TAG}>\n${summary}\n</${COMPACTION_SUMMARY_TAG}>`;
}

/**
 * Map stored rows to the effective LLM-facing message list.
 */
export function buildEffectiveMessages(rows: CompactionViewRow[]): UIMessage[] {
    const messages: UIMessage[] = [];
    // An indicator row sits where the thread ENDED when it was written, but its
    // summary stands in for rows that came before the kept tail. Emitting it at
    // the indicator's position put the summary AFTER the tail on the wire (the
    // model read "what happened earlier" last, and the next compaction never
    // recognised it as a leading summary to merge). Remember where the first
    // row this summary replaced would have been and splice it in there.
    let summarySlot: number | null = null;
    // Rows the open slot's summary stands in for, and the last summary emitted
    // with the rows it covered. A retry that restarted from the pre-compaction
    // prompt used to re-run the SAME compaction and append a second (and third)
    // indicator covering exactly the rows the first one already covered. Those
    // threads exist on disk: the duplicate summary has no slot, so it landed
    // AFTER the live tail -- the same history twice, the copy after the user's
    // last ask. A slot-less indicator whose rows are all covered by the previous
    // summary is a re-run of it, not new context: it replaces it in place.
    let openCovered = new Set<string>();
    let lastSummary: { message: UIMessage; covered: Set<string> } | null = null;
    // The latest summary, while no assistant reply has followed its indicator:
    // the request being built is the first generation after that compaction,
    // which reads resumeHint (active-work.ts). A live (mid-turn) compaction's
    // first generation was the rest of its own turn.
    let resume: { message: UIMessage; summary: string; pending: boolean } | null = null;

    for (const row of rows) {
        if (row.metadata?.isCompacted) {
            summarySlot ??= messages.length;
            openCovered.add(row.id);
            continue;
        }

        if (row.metadata?.isCompactionIndicator) {
            const summaryMessage = summaryMessageOf(row);
            const covered = openCovered;
            openCovered = new Set<string>();
            const ids = row.metadata?.compactedMessageIds;
            const isRerun =
                summarySlot === null &&
                lastSummary !== null &&
                Array.isArray(ids) &&
                ids.length > 0 &&
                ids.every(id => typeof id === 'string' && lastSummary!.covered.has(id));
            const pending = !row.metadata?.liveTurnMessageId;
            if (isRerun) {
                const previousIndex = messages.indexOf(lastSummary!.message);
                if (summaryMessage && previousIndex >= 0) {
                    messages[previousIndex] = summaryMessage;
                    lastSummary = { message: summaryMessage, covered: lastSummary!.covered };
                    resume = { message: summaryMessage, summary: row.metadata!.compactionSummary, pending };
                }
                continue;
            }
            if (summaryMessage) {
                messages.splice(summarySlot ?? messages.length, 0, summaryMessage);
                lastSummary = { message: summaryMessage, covered };
                resume = { message: summaryMessage, summary: row.metadata!.compactionSummary, pending };
            }
            summarySlot = null;
            continue;
        }

        if (resume && row.message.role === 'assistant' && hasAssistantContentParts(row.message.parts || [])) resume.pending = false;

        const compactedPartsBefore = partialCompactionOffset(row);
        if (compactedPartsBefore === null) {
            pushRow(messages, row, row.message);
            continue;
        }
        const parts = row.message.parts || [];
        // The boundary swallowed every part: the row is effectively dead.
        summarySlot ??= messages.length;
        openCovered.add(row.id);
        if (compactedPartsBefore >= parts.length) continue;
        // So is an assistant row whose live tail holds nothing but a step-start,
        // reasoning or blank text: sent as is it is an assistant message with
        // neither content nor tool calls, which strict providers reject.
        if (row.message.role === 'assistant' && !hasAssistantContentParts(parts.slice(compactedPartsBefore))) continue;
        pushRow(messages, row, {
            ...row.message,
            parts: parts.slice(compactedPartsBefore),
            metadata: { ...(row.message.metadata as Record<string, unknown> | undefined), compactedPartsBefore },
        });
    }

    if (resume?.pending) {
        const index = messages.indexOf(resume.message);
        if (index >= 0) messages[index] = withResumeHint(resume.message, resume.summary);
    }

    // Old tool outputs a compaction cleared (tool-output-clearing.ts).
    return applyToolOutputsCleared(
        messages,
        clearingMark(
            messages,
            rows.map(row => row.metadata)
        )
    );
}

/**
 * Which stored rows a compaction marks, as database ids: rows folded whole
 * into the summary get `isCompacted`, a row split inside its parts gets
 * `compactedPartsBefore`. `compactedDbIds` (both kinds, in row order of each
 * kind) is what the indicator records as `compactedMessageIds`.
 */
export function planCompactionMarks(
    threadId: string,
    result: { compactedMessageIds: string[]; partialCompactions?: Array<{ messageId: string; keepFromPart: number }> },
    dbMessages: ReadonlyArray<{ id: string }>
): { compacted: string[]; partial: Array<{ dbId: string; keepFromPart: number }>; compactedDbIds: string[] } {
    const uiIdOf = (dbId: string) => dbId.replace(`${threadId}--`, '');
    const compactedIdSet = new Set(result.compactedMessageIds);
    const compacted = dbMessages.filter(row => compactedIdSet.has(uiIdOf(row.id))).map(row => row.id);
    const partialByUiId = new Map((result.partialCompactions ?? []).map(p => [p.messageId, p.keepFromPart]));
    const partial = dbMessages
        .filter(row => partialByUiId.has(uiIdOf(row.id)))
        .map(row => ({ dbId: row.id, keepFromPart: partialByUiId.get(uiIdOf(row.id))! }));
    return { compacted, partial, compactedDbIds: [...compacted, ...partial.map(p => p.dbId)] };
}

/**
 * The `user` message an indicator's summary re-materializes as, or null for a
 * summary-less indicator (fallback truncation), which must never leak its
 * human-facing divider text into the prompt.
 */
function summaryMessageOf(row: CompactionViewRow): UIMessage | null {
    const summary = row.metadata?.compactionSummary;
    if (typeof summary !== 'string' || summary.trim().length === 0) return null;
    return {
        id: row.message.id,
        role: 'user',
        parts: [{ type: 'text', text: wrapCompactionSummary(summary) }],
        // Marks this as compaction plumbing so the keep-boundary logic
        // never counts it as a real conversational turn.
        metadata: { isCompactionSummary: true },
    };
}

/**
 * A summary message with the first-generation resume hint as a second text
 * part: the carrier's first part stays the bare summary block, so the next
 * compaction still recognises and merges it.
 */
export function withResumeHint(message: UIMessage, summary: string): UIMessage {
    return { ...message, parts: [...message.parts, { type: 'text', text: resumeHint(activeWorkBlockOf(summary)) }] };
}

/** Positive part offset of a partially compacted row, or null when the row is whole. */
function partialCompactionOffset(row: CompactionViewRow): number | null {
    const raw = row.metadata?.compactedPartsBefore;
    if (typeof raw !== 'number' || !Number.isFinite(raw) || raw <= 0) return null;
    if (row.metadata?.isCompactionIndicator) return null;
    return Math.floor(raw);
}

/**
 * Render a sent-at instant as LOCAL wall-clock time with an explicit offset.
 * A bare UTC ISO string made models compare "2026-09-12T23:30Z" against the
 * local "today 2026-09-13" and call a message from this morning "yesterday"
 * for every user east of UTC. Uses the sender's recorded zone, else the host
 * zone (Alma runs on the user's machine), and says which one it is.
 */
export function formatSentAtLocal(iso: string, sourceZone: string | null, hostZone?: string): string {
    const date = new Date(iso);
    const tryFormat = (timeZone: string | undefined): string | null => {
        try {
            const parts = Object.fromEntries(
                new Intl.DateTimeFormat('en-US', {
                    timeZone,
                    year: 'numeric',
                    month: '2-digit',
                    day: '2-digit',
                    hour: '2-digit',
                    minute: '2-digit',
                    second: '2-digit',
                    weekday: 'short',
                    hourCycle: 'h23',
                    timeZoneName: 'longOffset',
                })
                    .formatToParts(date)
                    .map(p => [p.type, p.value])
            );
            const offset = parts.timeZoneName === 'GMT' ? 'UTC+00:00' : String(parts.timeZoneName).replace('GMT', 'UTC');
            const zone = timeZone || Intl.DateTimeFormat().resolvedOptions().timeZone;
            return `${parts.year}-${parts.month}-${parts.day} ${parts.hour}:${parts.minute}:${parts.second} ${parts.weekday} (${zone}, ${offset})`;
        } catch {
            return null;
        }
    };
    if (sourceZone) {
        const local = tryFormat(sourceZone);
        if (local) return `${local} sender local time`;
    }
    const local = tryFormat(hostZone);
    return local ? `${local} host local time; sender timezone not recorded` : `${iso}; original local timezone unknown`;
}

/**
 * A message the user sent to the personal main conversation while it was
 * mid-turn becomes a background run of its own (server.ts
 * answerBusyMainTurn), and the row records it as `personalDispatch: <run id>`.
 * Without saying so, the main conversation's model reads a bare user message
 * nobody in this thread answered: it told the user it had "missed" it and
 * offered to start the same work again while the run was still on it.
 */
export function busyDispatchNote(metadata: Record<string, unknown> | null | undefined): string | null {
    const runId = metadata?.personalDispatch;
    if (typeof runId !== 'string' || !/^[\w-]{1,64}$/.test(runId)) {
        // Saved, but the side reply or the run is still being worked out
        // (up to half a minute): already not this conversation's turn to answer.
        if (metadata?.personalBusy !== true) return null;
        return "[This message arrived while you were busy with another turn. It was not part of that turn and is handled on its own, outside your turns: it gets a reply of its own and, if it asks for work, a background run whose result is posted in this conversation, quoting it. It is not missed — don't answer it or start it again. Asked about it, say it is being handled; `alma personal runs` lists the runs.]";
    }
    return `[This message arrived while you were busy with another turn. It was not part of that turn: it was handed to background run ${runId}, which works on it on its own and posts its result in this conversation, quoting this message. It is not missed — don't start it again. Asked about it before that result is in, say it is being worked on; \`alma personal run ${runId}\` shows where it is.]`;
}

function pushRow(messages: UIMessage[], row: CompactionViewRow, rawMessage: UIMessage): void {
    // A reply names the message it answers (shared/lib/messageReply.ts). Built
    // from the stored excerpt, so it reads the same on every request and after
    // the original itself has been compacted away.
    const replyNote = rawMessage.role === 'user' ? replyOrCitesContextText(row.metadata) : null;
    const dispatched = rawMessage.role === 'user' ? busyDispatchNote(row.metadata) : null;
    const notes = [...(dispatched ? [dispatched] : []), ...(replyNote ? [replyNote] : [])];
    const message: UIMessage = notes.length
        ? { ...rawMessage, parts: [...notes.map(text => ({ type: 'text' as const, text })), ...(rawMessage.parts || [])] }
        : rawMessage;
    const sentAt = row.createdAt || row.timestamp;
    if (sentAt && Number.isFinite(Date.parse(sentAt))) {
        const iso = new Date(sentAt).toISOString();
        const timeZone = typeof row.metadata?.sentAtTimeZone === 'string' ? row.metadata.sentAtTimeZone : null;
        // Preserve DB time through model conversion and compaction, without
        // changing the original stored text or mistaking it for event time.
        messages.push({
            ...message,
            metadata: { ...(message.metadata as Record<string, unknown> | undefined), sentAt: iso, ...(timeZone ? { sentAtTimeZone: timeZone } : {}) },
            parts:
                message.role === 'user'
                    ? [
                          {
                              type: 'text',
                              text: `[Message sent-at: ${formatSentAtLocal(iso, timeZone)} (= ${iso}); message time is not event/due/completion time.]`,
                          },
                          ...(message.parts || []),
                      ]
                    : message.parts,
        });
    } else {
        messages.push(message);
    }
}

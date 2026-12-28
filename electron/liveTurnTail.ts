import type { LiveTurnCompaction } from './context-compactor';

/** A bubble of the turn, as stored. */
export interface TurnBubble {
    id: string;
    parts: ReadonlyArray<{ type: string }>;
}

/** Where the tail a live compaction kept starts: the bubble and the part in it. */
export interface LiveTailStart {
    /** Index into the turn's bubbles. */
    bubble: number;
    part: number;
    /** Set when the tail's first tool call is in another part than its first step. */
    toolCallPart?: number;
}

/** The first part of the step that made the call; -1 when the call is not in these parts. */
function stepOfCall(parts: TurnBubble['parts'], toolCallId: string | null): number {
    if (!toolCallId) return -1;
    let at = parts.findIndex(part => (part as { toolCallId?: unknown }).toolCallId === toolCallId);
    while (at > 0 && parts[at].type !== 'step-start') at--;
    return at;
}

/**
 * Finds the kept tail in the turn's bubbles, oldest first. A steered turn goes
 * on in a new bubble after each steer while `keepFromStep` counts its steps
 * from the turn's start, so the tail may begin in any of them
 * (server-go/internal/threadshttp/livecompact.go does the same).
 *
 * The tool-call anchor is the FIRST tool call in the kept tail, which is at or
 * after the tail's first step: a tail that opens with text-only steps (a long
 * answer cut at the output limit, then auto-continued) starts earlier than its
 * first tool call. The step index locates that first step directly. Keep from
 * whichever is earlier: keeping a step the summary also covers costs a few
 * redundant tokens, dropping a step the summary never saw loses it for good.
 */
export function liveTailStart(
    bubbles: ReadonlyArray<TurnBubble>,
    live: Pick<LiveTurnCompaction, 'anchorToolCallId' | 'keepFromStep'>
): LiveTailStart | null {
    let start: LiveTailStart | null = null;
    let step = live.keepFromStep;
    for (const [bubble, { parts }] of bubbles.entries()) {
        const callPart = stepOfCall(parts, live.anchorToolCallId);
        if (callPart >= 0 && !start) start = { bubble, part: callPart };
        const stepStarts = parts.flatMap((part, index) => (part.type === 'step-start' ? [index] : []));
        if (step >= 0 && step < stepStarts.length) {
            const stepPart = stepStarts[step];
            if (!start || (start.bubble === bubble && stepPart < start.part)) start = { bubble, part: stepPart };
            if (callPart >= 0 && callPart !== stepPart) start.toolCallPart = callPart;
        }
        step -= stepStarts.length;
    }
    return start;
}

/**
 * The rows of this turn that come before the kept bubble on the path: its
 * earlier bubbles and the steering messages between them. The summary covers
 * them, and none of them was in the history the turn started from.
 */
export function rowsBeforeTail(activePath: ReadonlyArray<string>, firstBubbleId: string, keptBubbleId: string): string[] {
    const from = activePath.indexOf(firstBubbleId);
    const to = activePath.indexOf(keptBubbleId);
    return from >= 0 && to > from ? activePath.slice(from, to) : [];
}

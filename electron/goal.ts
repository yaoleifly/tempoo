/**
 * Goals: keep a thread working until a condition holds.
 *
 * Modelled on Claude Code's /goal, which is a session-scoped Stop hook: when a
 * turn finishes, the condition and the transcript go to a small fast model that
 * answers yes/no with a short reason. "No" starts another turn with the reason
 * as guidance; "yes" clears the goal. The point is that completion is judged by
 * a DIFFERENT model than the one doing the work — the worker is a poor judge of
 * whether it is finished.
 *
 * Two deliberate differences from that design, both because Alma is not a CLI:
 *
 * 1. A goal belongs to a THREAD, not a session. Alma threads outlive the app,
 *    are opened from several surfaces (desktop, Telegram, Discord), and can be
 *    resumed weeks later. So the goal is persisted in thread metadata and the
 *    thread is the unit of ownership — which also means a goal set from the
 *    desktop keeps working when the next message arrives from Telegram.
 *
 * 2. Everything that decides whether to spend another turn lives in this file
 *    as pure functions. Alma's turn path is already the largest, most reworked
 *    code in the repo; a feature that can silently burn tokens in a loop must
 *    not have its stopping rules spread through it.
 *
 * This module decides. It never starts a turn itself.
 */

/** What the evaluator is asked to judge, and what it answered last time. */
export type GoalState = {
    condition: string;
    /** ms epoch when the goal was set. */
    setAt: number;
    /** Turns the evaluator has judged so far. */
    turnsEvaluated: number;
    /** The evaluator's most recent reason, shown in the UI and fed to the next turn. */
    lastReason?: string;
    /** Set when the condition has been met; a finished goal is kept for the status view. */
    achievedAt?: number;
    /** Output tokens attributed to goal-driven turns, so the cost is visible. */
    tokensSpent?: number;
    /** Set while the user has paused it: kept, shown, but not spending turns. */
    pausedAt?: number;
    /** Evaluator calls in a row that gave no verdict; cleared by the next real one. */
    evalFailures?: number;
};

/** The condition is user prose. Keep it bounded — it is prepended to every evaluation. */
export const MAX_CONDITION_LENGTH = 4000;

/**
 * A goal must not be able to run forever on its own.
 *
 * Claude Code bounds this socially: you write "or stop after 20 turns" into the
 * condition and the evaluator judges it. That is not enough on its own here,
 * because an Alma goal can be driven by a channel message hours later with
 * nobody watching, and every turn costs real money on the user's key. So there
 * is a hard ceiling as well, and it is reported rather than silently applied.
 */
export const MAX_GOAL_TURNS = 50;

/**
 * unavailable: the evaluator gave no verdict at all (no tool model, the call
 * failed, an answer that is not the JSON asked for). That is not "not met":
 * read as one, a goal that was already done kept starting turns for as long
 * as the evaluator was down (Discord: Fu Hsi).
 */
export type EvaluatorVerdict = { met: boolean; reason: string; unavailable?: boolean };

export const UNAVAILABLE_VERDICT: EvaluatorVerdict = { met: false, unavailable: true, reason: 'Evaluator unavailable.' };

/**
 * An evaluator with no verdict is asked again, later, and only the evaluator:
 * no turn is started on its account. After this many retries in a row the goal
 * pauses and says why, once.
 */
export const MAX_EVAL_RETRIES = 3;

/** The wait before retry n (1-based): 30 s, 2 min, 8 min. */
export const evalRetryDelayMs = (attempt: number): number => 30_000 * 4 ** Math.max(0, Math.min(attempt, MAX_EVAL_RETRIES) - 1);

/** What to do now that a turn has finished. */
export type GoalDecision =
    | { action: 'continue'; reason: string; nextTurnGuidance: string }
    | { action: 'achieved'; reason: string }
    | { action: 'exhausted'; reason: string }
    | { action: 'retry'; reason: string; attempt: number; delayMs: number }
    | { action: 'paused'; reason: string }
    | { action: 'none' };

export function createGoal(condition: string): GoalState {
    const trimmed = condition.trim();
    if (!trimmed) throw new Error('A goal needs a condition');
    return {
        condition: trimmed.slice(0, MAX_CONDITION_LENGTH),
        setAt: Date.now(),
        turnsEvaluated: 0,
    };
}

/** Still the user's goal: shown in the UI, whether or not it is currently running. */
export const isGoalActive = (goal: GoalState | null | undefined): boolean => !!goal && !goal.achievedAt;

/**
 * Actually allowed to spend a turn.
 *
 * Pausing has to be distinct from clearing: a paused goal keeps its condition,
 * its turn count and its last verdict, and resumes where it was. Clearing
 * throws all of that away, and a control that silently did one when it looked
 * like the other would be the worst kind of button.
 */
export const isGoalRunning = (goal: GoalState | null | undefined): boolean => isGoalActive(goal) && !goal!.pausedAt;

/**
 * The evaluator's prompt.
 *
 * It is told plainly that it cannot inspect anything: it judges only what the
 * transcript shows. That constraint is the whole reason a condition has to name
 * its own evidence ("npm test exits 0") rather than describe a feeling
 * ("the code is clean") — and saying so in the prompt keeps the model from
 * inventing a verdict it has no basis for.
 */
export function buildEvaluatorPrompt(condition: string, transcript: string): string {
    return [
        'You are judging whether a stated condition has been met, based ONLY on the transcript below.',
        'You cannot run commands, read files, or check anything yourself. If the transcript does not',
        'demonstrate the condition, the answer is no — even if it seems likely to be true.',
        '',
        `CONDITION: ${condition}`,
        '',
        'TRANSCRIPT:',
        transcript,
        '',
        'Answer with a single line of JSON and nothing else:',
        '{"met": true|false, "reason": "<one sentence, max 200 chars>"}',
        '',
        'If met is false, the reason is read as guidance for the next turn, so say what is still missing.',
    ].join('\n');
}

/**
 * Read the evaluator's answer.
 *
 * A small model asked for JSON will still sometimes wrap it in prose or a code
 * fence, and an unparseable answer must not be read as success: the failure
 * mode of guessing "met" is a goal that stops early and reports done, which is
 * worse than one that runs an extra turn. Reading it as "not met" was no
 * better: it starts a turn on a goal that may well be done. So anything
 * unrecognisable is no verdict (unavailable), and says so.
 */
export function parseVerdict(raw: string): EvaluatorVerdict {
    const text = (raw ?? '').trim();
    const start = text.indexOf('{');
    // The answer ends at the first "}" that closes it: a reason may hold one too.
    for (let end = start < 0 ? -1 : text.indexOf('}', start); end >= 0; end = text.indexOf('}', end + 1)) {
        try {
            const parsed = JSON.parse(text.slice(start, end + 1)) as { met?: unknown; reason?: unknown };
            if (typeof parsed.met === 'boolean') {
                const reason =
                    typeof parsed.reason === 'string' && parsed.reason.trim() ? parsed.reason.trim() : parsed.met ? 'Condition met.' : 'Not met yet.';
                return { met: parsed.met, reason: reason.slice(0, 200) };
            }
            break;
        } catch {
            // Not closed yet: try the next "}", else the conservative default below.
        }
    }
    return { met: false, unavailable: true, reason: `Evaluator gave no usable verdict (${text.slice(0, 80) || 'empty'}).` };
}

/**
 * Given a verdict, decide what happens next.
 *
 * Pure, so the rules that spend money can be read in one place and tested
 * without a model or a turn.
 */
export function decideAfterTurn(goal: GoalState | null | undefined, verdict: EvaluatorVerdict): GoalDecision {
    if (!isGoalRunning(goal) || !goal) return { action: 'none' };

    if (verdict.unavailable) {
        const attempt = (goal.evalFailures ?? 0) + 1;
        if (attempt > MAX_EVAL_RETRIES) {
            return {
                action: 'paused',
                reason: `Paused: the evaluator could not judge the goal after ${MAX_EVAL_RETRIES} retries (${verdict.reason}) Resume the goal to check again.`,
            };
        }
        return { action: 'retry', reason: verdict.reason, attempt, delayMs: evalRetryDelayMs(attempt) };
    }

    if (verdict.met) return { action: 'achieved', reason: verdict.reason };

    // turnsEvaluated counts the turn just judged.
    if (goal.turnsEvaluated + 1 >= MAX_GOAL_TURNS) {
        return {
            action: 'exhausted',
            reason: `Stopped after ${MAX_GOAL_TURNS} goal turns without meeting the condition. Last check: ${verdict.reason}`,
        };
    }

    return {
        action: 'continue',
        reason: verdict.reason,
        nextTurnGuidance: [
            '<system-reminder>',
            `You are working toward this goal: ${goal.condition}`,
            `A separate evaluator judged the goal not yet met: ${verdict.reason}`,
            'Continue from where you left off. Do not repeat work already done, and make the evidence for the',
            'condition visible in your output so it can be judged.',
            '</system-reminder>',
        ].join('\n'),
    };
}

/** Fold a decision back into the stored state. */
export function applyDecision(goal: GoalState, decision: GoalDecision, tokensThisTurn = 0): GoalState {
    // No verdict judged no turn: the count stays, the failure is remembered.
    if (decision.action === 'retry') return { ...goal, evalFailures: decision.attempt };
    if (decision.action === 'paused') {
        const paused: GoalState = { ...goal, pausedAt: Date.now(), lastReason: decision.reason };
        delete paused.evalFailures;
        return paused;
    }
    const next: GoalState = {
        ...goal,
        turnsEvaluated: goal.turnsEvaluated + 1,
        tokensSpent: (goal.tokensSpent ?? 0) + tokensThisTurn,
    };
    if (decision.action === 'achieved') {
        next.achievedAt = Date.now();
        next.lastReason = decision.reason;
    } else if (decision.action === 'continue' || decision.action === 'exhausted') {
        next.lastReason = decision.reason;
        if (decision.action === 'exhausted') next.achievedAt = Date.now();
    }
    delete next.evalFailures;
    return next;
}

/** text's first `head` and last `tail` UTF-16 units when it is longer than both, never half a surrogate pair. */
function clipEnds(text: string, head: number, tail: number): string {
    if (text.length <= head + tail) return text;
    const start = text.slice(0, head).replace(/[\uD800-\uDBFF]$/, '');
    const end = text.slice(text.length - tail).replace(/^[\uDC00-\uDFFF]/, '');
    return `${start}…${end}`;
}

/**
 * A message as the evaluator reads it: its text, and each finished tool call
 * with what it ran and what came back.
 *
 * A stored tool call's part is `tool-<Name>` (or `dynamic-tool`), never
 * `tool-result`. Reading only the latter hid every tool output, so "npm test
 * exits 0" was judged on the worker's word for it. An output keeps its two
 * ends: the exit code and a test run's summary are at the end.
 *
 * Mirrored by server-go/internal/threadshttp/goal.go goalPartText; both run
 * server-go/internal/threadshttp/testdata/goal_transcript_cases.json.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function goalMessageText(parts: any[] | null | undefined): string {
    const out: string[] = [];
    for (const part of parts ?? []) {
        const type = part?.type;
        if (type === 'text' || type === 'tool-result') {
            out.push(typeof part.text === 'string' ? part.text : JSON.stringify(part.output ?? '').slice(0, 500));
            continue;
        }
        if (typeof type !== 'string' || (type !== 'dynamic-tool' && !type.startsWith('tool-'))) continue;
        const failed = part.state === 'output-error';
        if (!failed && part.state !== 'output-available') continue;
        const name = type === 'dynamic-tool' ? (typeof part.toolName === 'string' ? part.toolName : 'tool') : type.slice('tool-'.length);
        const input = part.input == null ? '' : ` ${clipEnds(JSON.stringify(part.input), 200, 100)}`;
        const result = failed ? (typeof part.errorText === 'string' ? part.errorText : '') : JSON.stringify(part.output ?? '');
        out.push(`[${name}${input}] ${failed ? 'failed' : 'returned'}: ${clipEnds(result, 150, 350)}`);
    }
    return out.join('\n');
}

/**
 * The transcript the evaluator sees.
 *
 * Only the tail, because the evaluation runs after every turn and a long thread
 * would make each one cost more than the work it is judging. The tail is where
 * the evidence is: the condition is about what just happened.
 */
export function buildTranscript(messages: Array<{ role: string; text: string }>, budget = 12_000): string {
    const lines: string[] = [];
    let used = 0;
    for (let i = messages.length - 1; i >= 0; i--) {
        const m = messages[i];
        const line = `${m.role}: ${m.text}`;
        if (used + line.length > budget) {
            // The newest message alone can pass the budget (a long turn is one
            // message with all its tool calls): keep its end, or the evaluator
            // would read nothing at all.
            if (lines.length === 0) lines.unshift(`${m.role}: ${clipEnds(m.text, 0, budget)}`);
            lines.unshift('[earlier turns omitted]');
            break;
        }
        lines.unshift(line);
        used += line.length;
    }
    return lines.join('\n\n');
}

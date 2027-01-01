/**
 * Coding tasks the personal agent handed to herdr, watched until they are
 * really over. A herdr chat that stops is not always finished: it may have
 * stopped to ask a question (a permission prompt, an AskUserQuestion, or a
 * turn that ends on "should I …?"). Each time a watched chat stops, the
 * personal agent is told how it stopped and what it said, and decides:
 * report the result, answer for the user, or ask the user.
 */
import fs from 'fs';
import type { HerdrChatItem } from './transcript';
import { isFreeText, isWriteIn, moveKeys, rowOfOption, stepsTo, WRITE_IN_OPEN, type PendingPrompt } from '../../shared/lib/herdr/prompt';

export interface HerdrTaskWatch {
    paneId: string;
    /** The conversation that handed the task over; follow-ups report there. */
    threadId: string;
    task: string;
    workspace: string;
    /** herdr's id for `workspace` (absent on watches saved before it was kept). */
    workspaceId?: string;
    agent: string;
    /** Follow-ups so far, each a time the chat stopped. */
    stops: number;
    startedAt: number;
    /** When it last worked or stopped; a watch idle for long is checked on (stalled). */
    activeAt?: number;
    /** Already checked on in this idle stretch. */
    stalled?: boolean;
    /** How long it sits still before it is checked on (`--nudge-after`); STALL_MS when unset. */
    nudgeMs?: number;
    /** At most this many check-ons (`--max-nudges`); only MAX_STOPS bounds them when unset. */
    maxNudges?: number;
    /** Check-ons so far. */
    nudges?: number;
    /** The Alma project its follow-ups' threads go in (`--project`); the default one when unset. */
    projectId?: string;
}

/** What `alma herdr follow` may set on a watch besides its task. */
export type HerdrWatchOptions = Pick<HerdrTaskWatch, 'nudgeMs' | 'maxNudges' | 'projectId'>;

/** The watch fields a caller gives; the rest are kept by the watch itself. */
export type HerdrWatchInput = Omit<HerdrTaskWatch, 'stops' | 'startedAt' | 'activeAt' | 'stalled' | 'nudges'>;

export interface HerdrTaskStop {
    watch: HerdrTaskWatch;
    /** `blocked`: waiting on a prompt on screen; `done`/`idle`: the turn ended. */
    status: string;
    /** The chat's last words, its final reply. */
    lastReply: string | null;
    /** An AskUserQuestion it is waiting on, as text. */
    question: string | null;
    /** The choice on screen, when it waits on one. */
    prompt: PendingPrompt | null;
    /** Set when nothing happened for this long after it stopped: a check-in, not a fresh stop. */
    idleMinutes?: number;
    /** It stopped on a network error that was retried (sent "继续") this many times, and still failed. */
    transportError?: { error: string; retries: number };
}

/**
 * A chat that stopped on a dropped connection, not on anything it decided:
 * Claude Code ends the turn with "API Error: Connection dropped (ECONNRESET)…"
 * and waits, though sending "继续" picks it up again. The error's text when
 * the last reply is such an error, else null. Limits, logins, a refused
 * account and other errors a retry can't fix are not transport errors.
 */
export function retryableTransportError(reply: string | null): string | null {
    const t = reply?.trim();
    if (!t || t.length > 400) return null;
    if (!TRANSPORT_ERROR_LEAD.test(t)) return null;
    if (!TRANSPORT_ERROR_WORDS.test(t) || NOT_TRANSPORT.test(t)) return null;
    return t;
}

// What a turn that ended on an error starts with (Claude Code, codex, pi).
const TRANSPORT_ERROR_LEAD = /^(?:api error\b|error\b|stream (?:disconnected|error)\b|request failed\b|connection (?:dropped|lost|reset|refused|error|closed)\b|network error\b|fetch failed\b)/i;
const TRANSPORT_ERROR_WORDS =
    /\b(?:ECONNRESET|ECONNREFUSED|ECONNABORTED|ETIMEDOUT|EPIPE|ENOTFOUND|EAI_AGAIN|ENETUNREACH|EHOSTUNREACH|UND_ERR_\w+)\b|socket hang up|connection (?:dropped|lost|reset|refused|error|closed)|stopped arriving|server error mid-response|stream disconnected|\b(?:HTTP\s*)?(?:500|502|503|504|529)\b|bad gateway|service unavailable|gateway time-?out|timed? ?out|overloaded|network error|fetch failed/i;
// A retry can't fix these: limits, logins, a refused account or region, a bad request.
const NOT_TRANSPORT = /\blimit\b|\/login|log ?in\b|logged in|\b40[0-4]\b|\b413\b|\b429\b|account|credits?\b|blocked|region|prompt is too long|invalid|not allowed|model\b/i;

/** Waits before each "继续" sent to a chat that stopped on a transport error; after the last, the user is told. */
export const TRANSPORT_RETRY_DELAYS_MS = [2_000, 5_000, 15_000, 30_000, 60_000] as const;
export const MAX_TRANSPORT_RETRIES = TRANSPORT_RETRY_DELAYS_MS.length;

/**
 * Retries per chat of a turn that stopped on a transport error. They count
 * up until the chat stops on anything else (the retry took), which starts
 * the count again.
 */
export class HerdrTransportRetries {
    private readonly tries = new Map<string, { attempts: number; lastError: string }>();

    /** The next retry for a chat that just stopped on `error`, or null when they are used up. */
    next(paneId: string, error: string): { attempt: number; delayMs: number } | null {
        const attempts = this.tries.get(paneId)?.attempts ?? 0;
        if (attempts >= MAX_TRANSPORT_RETRIES) return null;
        this.tries.set(paneId, { attempts: attempts + 1, lastError: error });
        return { attempt: attempts + 1, delayMs: TRANSPORT_RETRY_DELAYS_MS[attempts] };
    }

    /**
     * What to do with a followed chat that just stopped with `reply` as its
     * last words: retry it (send "继续" after `delayMs`), give up on it (tell
     * the user, with the last error), or null, an ordinary stop.
     */
    onStop(
        paneId: string,
        reply: string | null
    ): { retry: { attempt: number; delayMs: number; error: string } } | { giveUp: { error: string; retries: number } } | null {
        const error = retryableTransportError(reply);
        if (!error) {
            this.reset(paneId);
            return null;
        }
        const next = this.next(paneId, error);
        if (next) return { retry: { ...next, error } };
        this.reset(paneId);
        return { giveUp: { error, retries: MAX_TRANSPORT_RETRIES } };
    }

    attempts(paneId: string): number {
        return this.tries.get(paneId)?.attempts ?? 0;
    }

    reset(paneId: string): void {
        this.tries.delete(paneId);
    }
}

/** A watch gives up after this many stops, or this long without activity, so a chat can't keep the agent talking forever. */
export const MAX_STOPS = 20;
const MAX_AGE_MS = 3 * 24 * 60 * 60 * 1000;
/** A followed chat that sat stopped this long, with nobody moving it on, is checked on once. */
export const STALL_MS = 30 * 60 * 1000;
/** A task's text as kept: its start (what was asked) and its latest additions. */
const TASK_HEAD = 3_000;
const TASK_TAIL = 3_000;
/** A status must hold this long to count: a chat flips through states as it answers. */
export const SETTLE_MS = 4_000;

const STOPPED = new Set(['done', 'idle', 'blocked']);

/** Whether a status change ends a stretch of work: work that ended, or anything that now waits on the user. */
export function isStop(from: string, to: string): boolean {
    if (to === 'blocked') return from !== 'blocked';
    return from === 'working' && STOPPED.has(to);
}

export class HerdrTaskWatches {
    private watches = new Map<string, HerdrTaskWatch>();

    constructor(
        private readonly file: string | null,
        private readonly now: () => number = Date.now,
        /** Which chats are followed (or how far along one is) changed: the running-tasks list refetches. */
        private readonly onChange?: () => void
    ) {
        if (!file) return;
        try {
            const saved = JSON.parse(fs.readFileSync(file, 'utf8')) as HerdrTaskWatch[];
            for (const w of saved) if (w?.paneId && w.threadId) this.watches.set(w.paneId, w);
            this.sweep();
        } catch {
            /* none yet */
        }
    }

    /**
     * Watches a chat for a task just sent to it. More sent to a chat already
     * followed (an answer, the next step) adds to its task: what it was
     * first asked still says what "done" means.
     */
    watch(w: HerdrWatchInput): void {
        const now = this.now();
        const prev = this.get(w.paneId);
        if (prev && prev.threadId === w.threadId) {
            if (prev.task.trim() !== w.task.trim()) {
                prev.task = keepTask(`${prev.task}\n\n[Later sent to it:]\n${w.task}`);
                prev.activeAt = now;
                prev.stalled = false;
            }
            // Options given again (a later follow) replace the ones it had.
            if (w.nudgeMs !== undefined) prev.nudgeMs = w.nudgeMs;
            if (w.maxNudges !== undefined) prev.maxNudges = w.maxNudges;
            if (w.projectId !== undefined) prev.projectId = w.projectId;
        } else {
            this.watches.set(w.paneId, { ...w, task: keepTask(w.task), stops: 0, startedAt: now, activeAt: now });
        }
        this.save();
    }

    all(): HerdrTaskWatch[] {
        this.sweep();
        return [...this.watches.values()];
    }

    /** The chat is working again: a new stretch of work, checked on afresh when it next sits idle. */
    active(paneId: string): void {
        const w = this.watches.get(paneId);
        if (!w) return;
        const was = w.stalled;
        w.activeAt = this.now();
        w.stalled = false;
        if (was) this.save();
    }

    /** Followed chats that stopped and then sat still for their nudge interval (`idleMs` by default), not yet checked on, with check-ons left. */
    idle(idleMs = STALL_MS): HerdrTaskWatch[] {
        const now = this.now();
        return this.all().filter(
            w => !w.stalled && (w.maxNudges === undefined || (w.nudges ?? 0) < w.maxNudges) && now - (w.activeAt ?? w.startedAt) >= (w.nudgeMs ?? idleMs)
        );
    }

    /**
     * Not checked on now: its agent is waiting on work of its own (a
     * background job, a wakeup it scheduled), which wakes it by itself. The
     * idle stretch starts again, so it is looked at once more later.
     */
    postpone(paneId: string): void {
        const w = this.watches.get(paneId);
        if (!w) return;
        w.activeAt = this.now();
        this.save();
    }

    /** Counts a check-on of an idle chat, once per idle stretch. */
    checkedOn(paneId: string): HerdrTaskWatch | undefined {
        const w = this.get(paneId);
        if (!w) return undefined;
        w.stalled = true;
        w.nudges = (w.nudges ?? 0) + 1;
        w.stops++;
        if (w.stops >= MAX_STOPS) this.watches.delete(paneId);
        this.save();
        return w;
    }

    get(paneId: string): HerdrTaskWatch | undefined {
        this.sweep();
        return this.watches.get(paneId);
    }

    /** Counts a stop; the watch for it, or undefined when the pane isn't watched (or no longer). */
    stopped(paneId: string): HerdrTaskWatch | undefined {
        const w = this.get(paneId);
        if (!w) return undefined;
        w.stops++;
        w.activeAt = this.now();
        w.stalled = false;
        if (w.stops >= MAX_STOPS) this.watches.delete(paneId);
        this.save();
        return w;
    }

    unwatch(paneId: string): void {
        if (this.watches.delete(paneId)) this.save();
    }

    /** Drops watches on panes that closed. */
    keepOnly(paneIds: Set<string>): void {
        let changed = false;
        for (const id of this.watches.keys()) if (!paneIds.has(id)) changed = this.watches.delete(id) || changed;
        if (changed) this.save();
    }

    private sweep(): void {
        const now = this.now();
        let changed = false;
        for (const [id, w] of this.watches) if (now - (w.activeAt ?? w.startedAt) > MAX_AGE_MS) changed = this.watches.delete(id) || changed;
        if (changed) this.onChange?.();
    }

    private save(): void {
        this.onChange?.();
        if (!this.file) return;
        try {
            fs.writeFileSync(this.file, JSON.stringify([...this.watches.values()]));
        } catch {
            /* a lost watch only means no follow-up */
        }
    }
}

/** A followed chat as the running-tasks list shows it, with how it is doing now. */
export interface FollowedHerdrChat {
    paneId: string;
    workspace: string;
    agent: string;
    /** What it is on now: its latest turn once named, else its terminal title. */
    title: string | null;
    /** The first line of what it was asked, for when it has no title yet. */
    task: string;
    /** herdr's agent_status: working, blocked, done, idle or unknown. */
    status: string;
    cwd: string | null;
    startedAt: string;
    activeAt: string;
}

interface FollowedSnapshot {
    panes?: {
        pane_id: string;
        workspace_id?: string;
        agent?: string | null;
        agent_status?: string | null;
        turn_title?: string | null;
        terminal_title_stripped?: string | null;
        cwd?: string | null;
    }[];
    workspaces?: { workspace_id: string; label?: string }[];
}

/**
 * The followed chats still open, newest activity first. Without a live herdr
 * (offline, or no snapshot yet) there is nothing to say how they are doing,
 * so none are listed rather than guessed at; a chat missing from the
 * snapshot closed.
 */
export function followedChats(watches: HerdrTaskWatch[], snapshot: unknown, online: boolean): FollowedHerdrChat[] {
    const s = snapshot as FollowedSnapshot | null;
    if (!online || !s?.panes) return [];
    const panes = new Map(s.panes.map(p => [p.pane_id, p]));
    const labels = new Map((s.workspaces ?? []).map(w => [w.workspace_id, w.label]));
    const out: FollowedHerdrChat[] = [];
    for (const w of watches) {
        const p = panes.get(w.paneId);
        if (!p) continue;
        const title = (p.turn_title || p.terminal_title_stripped || '').trim();
        out.push({
            paneId: w.paneId,
            workspace: (p.workspace_id && labels.get(p.workspace_id)) || w.workspace,
            agent: p.agent || w.agent,
            title: title || null,
            task: clip(
                w.task
                    .split('\n')
                    .find(l => l.trim())
                    ?.trim() ?? '',
                140
            ),
            status: p.agent_status || 'unknown',
            cwd: p.cwd || null,
            startedAt: new Date(w.startedAt).toISOString(),
            activeAt: new Date(w.activeAt ?? w.startedAt).toISOString(),
        });
    }
    return out.sort((a, b) => b.activeAt.localeCompare(a.activeAt));
}

function keepTask(task: string): string {
    const t = task.trim();
    return t.length > TASK_HEAD + TASK_TAIL ? `${t.slice(0, TASK_HEAD)}\n…\n${t.slice(-TASK_TAIL)}` : t;
}

/** A background job, or a wakeup the agent scheduled, counts as still coming this long at most. */
export const OWN_WAIT_MS = 6 * 60 * 60 * 1000;
/** A scheduled wakeup that is this late has not come. */
const WAKEUP_SLACK_MS = 10 * 60 * 1000;

/**
 * Whether the chat's agent stopped to wait on work of its own that wakes it
 * by itself: a background shell, subagent or monitor it started since the
 * user's last message and whose end it has not yet been told of, or a
 * ScheduleWakeup still to come. Checking on it then only interrupts it
 * (Discord: lioders).
 */
export function waitsOnItself(items: HerdrChatItem[], now: number): boolean {
    let started = 0;
    let ended = 0;
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'user' && !it.queued) break;
        const at = it.time ? Date.parse(it.time) : NaN;
        const recent = !Number.isFinite(at) || now - at <= OWN_WAIT_MS;
        if (it.kind === 'notice' && (it.tool || /<task-notification>/.test(it.text ?? ''))) ended++;
        const t = it.tool;
        if (it.kind !== 'tool' || !t) continue;
        if (t.name === 'ScheduleWakeup' && t.is_error !== true) {
            const delay = Number((t.input as { delaySeconds?: unknown } | undefined)?.delaySeconds);
            // The last call says when: a later one moved it.
            if (Number.isFinite(at) && Number.isFinite(delay) && started === 0 && ended === 0)
                return now < at + Math.min(delay * 1000, OWN_WAIT_MS) + WAKEUP_SLACK_MS;
        }
        const background =
            t.background === true || (t.input as { run_in_background?: unknown } | undefined)?.run_in_background === true || t.name === 'Monitor';
        if (background && t.is_error !== true && recent && !(t.background && t.done)) started++;
    }
    return started > ended;
}

/** The chat's last reply: the text of its final assistant message after the last user message. */
export function lastReply(items: HerdrChatItem[]): string | null {
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'user' && !it.queued) return null;
        if (it.kind === 'assistant' && it.text?.trim()) return it.text.trim();
    }
    return null;
}

interface AskInput {
    questions?: { question?: string; header?: string; multiSelect?: boolean; options?: { label?: string; description?: string }[] }[];
}

/**
 * Whether the chat ends on a question to the person still unanswered:
 * Claude Code's AskUserQuestion, or pi's and omp's `ask`. Such an agent sits
 * idle, but it is waiting on someone, not done.
 */
export function waitsOnAnswer(items: HerdrChatItem[]): boolean {
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'user' && !it.queued) return false;
        if (it.kind !== 'tool' || !it.tool) continue;
        return (it.tool.name === 'AskUserQuestion' || it.tool.name === 'ask_user_question' || it.tool.name === 'ask') && !it.tool.done && it.tool.result === undefined;
    }
    return false;
}

/** An AskUserQuestion still waiting for its answer at the end of the chat, as text. */
export function pendingQuestion(items: HerdrChatItem[]): string | null {
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'user') return null;
        if (it.kind !== 'tool' || !it.tool) continue;
        if (it.tool.name !== 'AskUserQuestion' && it.tool.name !== 'ask_user_question') return null;
        if (it.tool.result !== undefined) return null;
        const qs = (it.tool.input as AskInput | undefined)?.questions ?? [];
        const lines: string[] = [];
        qs.forEach((q, n) => {
            lines.push(`${qs.length > 1 ? `${n + 1}. ` : ''}${q.question ?? ''}${q.multiSelect ? ' (pick any)' : ''}`);
            for (const o of q.options ?? []) lines.push(`   - ${o.label ?? ''}${o.description ? ` — ${o.description}` : ''}`);
        });
        return lines.join('\n').trim() || null;
    }
    return null;
}

/** The choice on screen as the follow-up reads it: numbered options, the cursor's one marked. */
export function promptText(p: PendingPrompt): string {
    const rows = p.options.map(o => `${o.number}. ${o.checked === null ? '' : o.checked ? '[x] ' : '[ ] '}${o.label}${o.selected ? '   ← cursor' : ''}`);
    return [
        p.question ?? '(no question line)',
        ...(p.context?.command ? [`Command: ${p.context.command}`] : []),
        ...rows,
        ...(p.submit ? [`(then ${p.submit.label})`] : []),
    ].join('\n');
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n)}…` : s);

/**
 * What finished means, the way the user counts it. A chat that says "done,
 * committed on a branch" or "PR opened" has not finished the user's task.
 */
export const DONE_MEANS =
    'Done means done the way the user counts it, not the way the chat says it. For code: the change is committed and merged into the main branch (a PR it opened is merged by it, not left open; a branch is not the end), and, when the user ships their work (they may have said so, e.g. "收尾就是合并、发版、验证发版成功") or the task said so, released and the release checked to have worked. Follow any rule the user gave in the conversation about what finishing means.';

/** What the personal agent is asked each time a watched chat stops, or sits idle after a stop. */
export function stopBrief(stop: HerdrTaskStop): string {
    const w = stop.watch;
    const pane = w.paneId;
    const waits = stop.status === 'blocked' || !!stop.question || !!stop.prompt;
    const idle = stop.idleMinutes !== undefined;
    const lines = [
        idle
            ? `[A herdr chat you are following for the user has sat still for ${stop.idleMinutes} minutes since it last stopped. Check on it: nobody else is moving it on.]`
            : `[A herdr chat you handed a coding task to has stopped. Decide what it needs; nobody but you has looked at it yet.]`,
        '',
        `Chat: ${pane} [${w.agent}] in "${w.workspace}". Status now: ${stop.status}${waits ? ' (waiting on an answer)' : ''}. Stops so far: ${w.stops} of ${MAX_STOPS}${w.maxNudges !== undefined ? `; check-ons ${w.nudges ?? 0} of ${w.maxNudges}` : ''}.`,
        '',
        'The task it was given:',
        w.task,
    ];
    if (stop.lastReply) lines.push('', 'Its last reply:', clip(stop.lastReply, 6_000));
    if (stop.transportError)
        lines.push(
            '',
            `It stopped on a network error, and was already sent "继续" ${stop.transportError.retries} times, a little longer apart each time (${TRANSPORT_RETRY_DELAYS_MS.map(ms => `${ms / 1_000}s`).join(', ')}); it failed every time. Do not send it "继续" again. Tell the user (4): the chat ${pane} keeps losing its connection, with the last error: ${stop.transportError.error}`
        );
    if (stop.question) lines.push('', 'It asked (AskUserQuestion, still unanswered):', stop.question);
    if (stop.prompt) lines.push('', 'On its screen, waiting for a choice:', promptText(stop.prompt));
    lines.push(
        '',
        DONE_MEANS,
        '',
        'Decide which of these it is, and act:',
        `1. It finished the whole task, by that measure (or gave up for good and nothing can move it on). Run \`alma herdr follow --pane ${pane} --stop\`, then reply with what came of it, for the user, in 1–3 short lines in their language: the outcome (merged, released as vX, checked), not a report about the chat. That reply is texted to them.`,
        `2. It stopped short of that: it reports its part done but the rest is not (committed but not merged, a PR open, merged but not released, released but not checked), or it stopped mid-way. Do NOT tell the user it is done. Send it the next step: \`alma herdr send --pane ${pane} "<the next step, e.g. merge the PR, then release and check the release worked>"\`. Then reply exactly "(no output)": you will hear from this chat again when it next stops.`,
        `3. It stopped to ask something or wait for a go-ahead ("should I…?", "which one?", a permission prompt, a plan to approve). Answer it yourself, the way the user would, from the task, the conversation and sensible defaults: pick the option that keeps the task moving toward done. Answer a choice on screen with \`alma herdr answer --pane ${pane} --option <n>\` (add \`--text "<words>"\` for a "Type something" row); answer a question in its reply with \`alma herdr send --pane ${pane} "<answer>"\`. Then reply exactly "(no output)".`,
        '4. It asks something only the user can decide: their taste or a real choice between outcomes, credentials or accounts, money, anything destructive or hard to undo (deleting data, force-pushing), or the task is ambiguous enough that guessing would waste the work. Merging, releasing and checking a release are not such questions when the user counts them as part of done. Then reply with the question to the user, short, in their language, with the options if there are any. That reply is texted to them.',
        '',
        `A reply you text the user (1 or 4) is posted with this chat's card under it, which opens ${pane}: name the chat in words (what it worked on, its workspace), not by its pane id.`,
        '',
        'Check before you act: `alma herdr chats` shows its status now; if it is already working again, someone moved it on, so reply "(no output)".'
    );
    if (idle)
        lines.push(
            'It has been idle a while: if you already asked the user about it and they have not answered (see the conversation), reply "(no output)"; if it finished and you already told the user, run the --stop command and reply "(no output)". Otherwise move it on (2 or 3), or ask the user (4).'
        );
    if (w.stops >= MAX_STOPS - 1) lines.push('', 'This chat has stopped many times; unless the next step is obvious, ask the user (4) instead.');
    return lines.join('\n');
}

/** `until`: words the screen must show before the steps after it go. */
export type AnswerStep = { keys: string[] } | { text: string } | { until: string };

/**
 * The keys that answer a choice on screen, as the prompt banner presses
 * them: move to the option's row and press Enter, or type its number when
 * the cursor can't be seen. A "Type something" row gets `text` typed in
 * place of its label; agy's "Write-in..." opens a field first, and the text
 * waits for it. A box in a multiple-choice question toggles, and the question
 * stays until `submit`. A string is why it can't be answered.
 */
export function answerSteps(p: PendingPrompt, choice: { option?: number; text?: string; submit?: boolean }): AnswerStep[] | string {
    if (choice.submit) {
        if (!p.submit) return 'this choice has no Submit row; pick an option';
        const steps = stepsTo(p, p.submit.row);
        return steps === null ? "can't see the cursor on the screen" : [{ keys: [...moveKeys(steps), 'enter'] }];
    }
    const n = choice.option;
    if (!n || n < 1 || n > p.options.length) return `pick an option from 1 to ${p.options.length}`;
    const i = n - 1;
    const option = p.options[i];
    if (option.keys?.length) return option.keys.map(keys => ({ keys }));
    const steps = stepsTo(p, rowOfOption(p, i));
    if (isFreeText(p, i)) {
        const words = (choice.text ?? '').trim();
        if (!words) return `option ${n} takes your own words: pass --text`;
        if (isWriteIn(option.label)) {
            const typed: AnswerStep[] = [{ text: words }, { keys: ['enter'] }];
            if (option.label.startsWith(WRITE_IN_OPEN)) return typed;
            return [steps === null ? { text: option.number } : { keys: [...moveKeys(steps), 'enter'] }, { until: WRITE_IN_OPEN }, ...typed];
        }
        if (steps === null) return "can't see the cursor on the screen";
        const erase = option.label.startsWith('Type something') ? 0 : [...option.label].length;
        return [{ keys: [...moveKeys(steps), ...Array<string>(erase).fill('backspace')] }, { text: words }, ...(p.submit ? [] : [{ keys: ['enter'] }])];
    }
    return steps === null ? [{ text: option.number }] : [{ keys: [...moveKeys(steps), 'enter'] }];
}

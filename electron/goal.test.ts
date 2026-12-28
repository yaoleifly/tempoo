/**
 * A goal spends the user's money one turn at a time, so the rules that decide
 * whether to spend another are tested here rather than trusted.
 *
 * The two failure modes are not symmetric. Running one extra turn wastes tokens;
 * declaring a goal met when it is not tells the user work is finished when it
 * isn't. Every ambiguous case below therefore resolves to "not met".
 */

import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import {
    applyDecision,
    buildTranscript,
    createGoal,
    decideAfterTurn,
    evalRetryDelayMs,
    goalMessageText,
    isGoalActive,
    isGoalRunning,
    MAX_CONDITION_LENGTH,
    MAX_EVAL_RETRIES,
    MAX_GOAL_TURNS,
    parseVerdict,
    UNAVAILABLE_VERDICT,
} from './goal';

describe('createGoal', () => {
    it('trims and keeps the condition', () => {
        expect(createGoal('  tests pass  ').condition).toBe('tests pass');
    });

    it('refuses an empty condition', () => {
        expect(() => createGoal('   ')).toThrow();
    });

    it('bounds the condition, because it is prepended to every evaluation', () => {
        expect(createGoal('x'.repeat(MAX_CONDITION_LENGTH + 500)).condition.length).toBe(MAX_CONDITION_LENGTH);
    });
});

describe('parseVerdict', () => {
    it('reads a clean answer', () => {
        expect(parseVerdict('{"met": true, "reason": "all 12 tests passed"}')).toEqual({ met: true, reason: 'all 12 tests passed' });
    });

    it('reads an answer wrapped in prose or a fence', () => {
        expect(parseVerdict('Here is my verdict:\n```json\n{"met": false, "reason": "lint still fails"}\n```').met).toBe(false);
        expect(parseVerdict('```\n{"met": true, "reason": "clean"}\n```').met).toBe(true);
    });

    it('reads a reason that holds braces', () => {
        expect(parseVerdict('{"met": true, "reason": "config is {} as asked"}')).toEqual({ met: true, reason: 'config is {} as asked' });
        expect(parseVerdict('{"met": false, "reason": "missing } in a.ts"} Hope {this} helps').reason).toBe('missing } in a.ts');
    });

    it('treats an unusable answer as no verdict, never as met', () => {
        // The asymmetry that matters: guessing "met" would report finished work
        // that was never done; guessing "not met" starts turns on a goal that
        // may be done already.
        for (const raw of ['', 'yes', 'I think so', '{"met": "true"}', 'null', '{broken']) {
            const v = parseVerdict(raw);
            expect(v.met, JSON.stringify(raw)).toBe(false);
            expect(v.unavailable, JSON.stringify(raw)).toBe(true);
        }
        expect(parseVerdict('{"met": false, "reason": "lint"}').unavailable).toBeUndefined();
    });

    it('says why it could not read the answer', () => {
        expect(parseVerdict('maybe?').reason).toContain('no usable verdict');
    });

    it('caps the reason so it cannot bloat the next prompt', () => {
        expect(parseVerdict(`{"met": false, "reason": "${'x'.repeat(500)}"}`).reason.length).toBe(200);
    });
});

describe('decideAfterTurn', () => {
    const goal = createGoal('npm test exits 0');

    it('does nothing when no goal is active', () => {
        expect(decideAfterTurn(null, { met: false, reason: 'x' }).action).toBe('none');
        expect(decideAfterTurn({ ...goal, achievedAt: Date.now() }, { met: false, reason: 'x' }).action).toBe('none');
    });

    it('clears the goal when the condition is met', () => {
        expect(decideAfterTurn(goal, { met: true, reason: 'tests green' })).toEqual({ action: 'achieved', reason: 'tests green' });
    });

    it('continues, and carries the reason into the next turn as guidance', () => {
        const d = decideAfterTurn(goal, { met: false, reason: 'two tests still failing' });
        expect(d.action).toBe('continue');
        if (d.action !== 'continue') throw new Error('unreachable');
        expect(d.nextTurnGuidance).toContain('npm test exits 0');
        expect(d.nextTurnGuidance).toContain('two tests still failing');
    });

    it('stops at the hard ceiling instead of running forever', () => {
        // A goal can be driven by a channel message with nobody watching, and
        // every turn costs real money, so the ceiling is not advisory.
        const nearlyDone = { ...goal, turnsEvaluated: MAX_GOAL_TURNS - 1 };
        const d = decideAfterTurn(nearlyDone, { met: false, reason: 'still failing' });
        expect(d.action).toBe('exhausted');
        if (d.action !== 'exhausted') throw new Error('unreachable');
        expect(d.reason).toContain(String(MAX_GOAL_TURNS));
        expect(d.reason).toContain('still failing');
    });

    // Discord: Fu Hsi — with the evaluator down, a finished goal kept starting
    // turns, every "unavailable" read as "not met".
    it('never starts a turn without a verdict: retries the evaluator with backoff, then pauses', () => {
        let g = { ...goal, turnsEvaluated: 4 };
        const delays: number[] = [];
        for (let i = 1; i <= MAX_EVAL_RETRIES; i++) {
            const d = decideAfterTurn(g, UNAVAILABLE_VERDICT);
            expect(d.action).toBe('retry');
            if (d.action !== 'retry') throw new Error('unreachable');
            expect(d.attempt).toBe(i);
            delays.push(d.delayMs);
            g = applyDecision(g, d);
            expect(g.turnsEvaluated).toBe(4);
            expect(isGoalRunning(g)).toBe(true);
        }
        expect(delays).toEqual([30_000, 120_000, 480_000]);
        const d = decideAfterTurn(g, UNAVAILABLE_VERDICT);
        expect(d.action).toBe('paused');
        g = applyDecision(g, d);
        expect(isGoalActive(g)).toBe(true);
        expect(isGoalRunning(g)).toBe(false);
        expect(g.lastReason).toContain('Paused');
        expect(g.evalFailures).toBeUndefined();
        // Paused: nothing more happens until the user resumes it.
        expect(decideAfterTurn(g, UNAVAILABLE_VERDICT).action).toBe('none');
    });

    it('a real verdict after a failed check clears the failures', () => {
        const failing = applyDecision(goal, { action: 'retry', reason: 'x', attempt: 2, delayMs: evalRetryDelayMs(2) });
        expect(failing.evalFailures).toBe(2);
        const d = decideAfterTurn(failing, { met: false, reason: 'one test left' });
        expect(d.action).toBe('continue');
        const next = applyDecision(failing, d);
        expect(next.evalFailures).toBeUndefined();
        expect(next.turnsEvaluated).toBe(1);
        expect(applyDecision(failing, decideAfterTurn(failing, { met: true, reason: 'done' })).achievedAt).toBeTypeOf('number');
    });

    it('still honours a met condition on the very last turn', () => {
        const nearlyDone = { ...goal, turnsEvaluated: MAX_GOAL_TURNS - 1 };
        expect(decideAfterTurn(nearlyDone, { met: true, reason: 'green' }).action).toBe('achieved');
    });
});

describe('applyDecision', () => {
    it('counts the turn and accumulates spend', () => {
        const g = applyDecision(createGoal('c'), { action: 'continue', reason: 'r', nextTurnGuidance: 'g' }, 1200);
        expect(g.turnsEvaluated).toBe(1);
        expect(g.tokensSpent).toBe(1200);
        expect(isGoalActive(g)).toBe(true);
    });

    it('finishes the goal on achieved and on exhausted', () => {
        const achieved = applyDecision(createGoal('c'), { action: 'achieved', reason: 'done' });
        expect(isGoalActive(achieved)).toBe(false);
        expect(achieved.lastReason).toBe('done');

        const exhausted = applyDecision(createGoal('c'), { action: 'exhausted', reason: 'gave up' });
        expect(isGoalActive(exhausted)).toBe(false);
    });
});

describe('buildTranscript', () => {
    // A long turn is one message with all its tool calls; dropping it whole left the evaluator nothing to judge.
    it('keeps the end of a newest message that alone passes the budget', () => {
        const out = buildTranscript([
            { role: 'user', text: 'go' },
            { role: 'assistant', text: `${'x'.repeat(13_000)} exit code 0` },
        ]);
        expect(out.startsWith('[earlier turns omitted]\n\nassistant: …xxx')).toBe(true);
        expect(out.endsWith(' exit code 0')).toBe(true);
        expect(out.length).toBeLessThan(12_100);
    });

    it('keeps the tail, where the evidence is', () => {
        const msgs = Array.from({ length: 40 }, (_, i) => ({ role: 'assistant', text: `line ${i}` }));
        const out = buildTranscript(msgs, 120);
        expect(out).toContain('line 39');
        expect(out).not.toContain('line 0');
        expect(out).toContain('[earlier turns omitted]');
    });

    it('keeps everything when it fits', () => {
        const out = buildTranscript([
            { role: 'user', text: 'hi' },
            { role: 'assistant', text: 'hello' },
        ]);
        expect(out).not.toContain('omitted');
        expect(out).toContain('user: hi');
    });
});

describe('goalMessageText', () => {
    const cases = JSON.parse(fs.readFileSync(path.join(__dirname, '../server-go/internal/threadshttp/testdata/goal_transcript_cases.json'), 'utf8')) as Array<{
        name: string;
        parts: unknown[];
        want: string;
    }>;
    for (const c of cases) it(c.name, () => expect(goalMessageText(c.parts)).toBe(c.want));
});

describe('pausing', () => {
    it('keeps the goal but stops it spending turns', () => {
        // Pause must not be a disguised clear: the condition, the turn count and
        // the last verdict all have to survive so it can resume where it was.
        const paused = { ...createGoal('tests pass'), turnsEvaluated: 3, lastReason: 'two left', pausedAt: Date.now() };
        expect(isGoalActive(paused)).toBe(true);
        expect(isGoalRunning(paused)).toBe(false);
        expect(decideAfterTurn(paused, { met: false, reason: 'still two left' }).action).toBe('none');
        expect(paused.turnsEvaluated).toBe(3);
    });

    it('runs again once resumed', () => {
        const resumed = { ...createGoal('tests pass'), turnsEvaluated: 3, pausedAt: undefined };
        expect(isGoalRunning(resumed)).toBe(true);
        expect(decideAfterTurn(resumed, { met: false, reason: 'x' }).action).toBe('continue');
    });

    it('does not resurrect a finished goal', () => {
        expect(isGoalRunning({ ...createGoal('c'), achievedAt: Date.now() })).toBe(false);
    });
});

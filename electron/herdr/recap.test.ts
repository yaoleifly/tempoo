import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';
import { cleanRecap, HerdrRecaps, planRecap, readRecap, recapConversation, recapOpening, RECAP_AWAY_MS, RECAP_SYSTEM, type HerdrRecap } from './recap';
import type { HerdrChatItem } from './transcript';

const T0 = Date.parse('2026-12-09T10:00:00Z');
const at = (min: number) => new Date(T0 + min * 60_000).toISOString();
const later = T0 + 60 * 60_000;

function chat(): HerdrChatItem[] {
    return [
        { id: 'u1', kind: 'user', time: at(0), text: 'fix the flaky login test' },
        { id: 't1', kind: 'tool', time: at(1), tool: { id: 't1', name: 'Bash', input: { command: 'pnpm test login' }, done: true, is_error: true } },
        { id: 'a1', kind: 'assistant', time: at(2), text: 'The test raced the session cookie; I added a wait and it passes now.' },
    ];
}

describe('planRecap', () => {
    it('is due once the agent has been quiet a while, hung after the last item', () => {
        const plan = planRecap(chat(), { now: later, lastActivity: 0, status: 'idle' });
        expect(plan.due).toBe(true);
        if (plan.due) {
            expect(plan.after).toBe('a1');
            expect(plan.conversation).toContain('User: fix the flaky login test');
            expect(plan.conversation).toContain('Tool Bash: pnpm test login (failed)');
            expect(plan.conversation).toContain('Agent: The test raced');
        }
    });

    it('waits while the agent works or was active just now', () => {
        expect(planRecap(chat(), { now: later, lastActivity: 0, status: 'working' })).toEqual({ due: false, reason: 'busy' });
        expect(planRecap(chat(), { now: T0 + 3 * 60_000, lastActivity: 0, status: 'idle' })).toEqual({ due: false, reason: 'recent' });
        // The file changed after the items' last time (a tool result being written).
        expect(planRecap(chat(), { now: later, lastActivity: later - RECAP_AWAY_MS + 1, status: 'idle' })).toEqual({ due: false, reason: 'recent' });
    });

    it('writes no second recap for the same spot, and none with nothing new since the last', () => {
        const prev: HerdrRecap = { id: 'r', text: 'x', time: at(30), after: 'a1', ask: '' };
        expect(planRecap(chat(), { now: later, lastActivity: 0, status: 'idle', prev })).toEqual({ due: false, reason: 'nothing_new' });
        const more = [...chat(), { id: 'u2', kind: 'user', time: at(40), text: 'thanks' } as HerdrChatItem];
        expect(planRecap(more, { now: later, lastActivity: 0, status: 'idle', prev })).toEqual({ due: false, reason: 'nothing_new' });
        const answered = [...more, { id: 'a2', kind: 'assistant', time: at(41), text: 'Anytime.' } as HerdrChatItem];
        const plan = planRecap(answered, { now: later, lastActivity: 0, status: 'idle', prev });
        expect(plan.due && plan.after).toBe('a2');
        expect(plan.due && plan.conversation.startsWith('Earlier recap: x')).toBe(true);
    });

    it('writes one from before recaps said what the session is for again, once', () => {
        const prev: HerdrRecap = { id: 'r', text: 'x', time: at(30), after: 'a1' };
        const plan = planRecap(chat(), { now: later, lastActivity: 0, status: 'idle', prev });
        expect(plan.due && plan.after).toBe('a1');
        expect(plan.due && plan.conversation).not.toContain('Earlier recap');
        expect(planRecap(chat(), { now: later, lastActivity: 0, status: 'working', prev })).toEqual({ due: false, reason: 'busy' });
        for (const ask of ['', 'fix the login test']) {
            expect(planRecap(chat(), { now: later, lastActivity: 0, status: 'idle', prev: { ...prev, ask } })).toEqual({ due: false, reason: 'nothing_new' });
        }
    });

    it("leaves Claude Code's own recap alone", () => {
        const items = [...chat(), { id: 'r1', kind: 'recap', time: at(30), text: 'Fixed the login test.' } as HerdrChatItem];
        expect(planRecap(items, { now: later, lastActivity: 0, status: 'idle' })).toEqual({ due: false, reason: 'native' });
    });

    it('skips a one-line exchange and a reply still being written', () => {
        const hi: HerdrChatItem[] = [
            { id: 'u1', kind: 'user', time: at(0), text: 'hi' },
            { id: 'a1', kind: 'assistant', time: at(0), text: 'Hello!' },
        ];
        expect(planRecap(hi, { now: later, lastActivity: 0, status: 'idle' })).toEqual({ due: false, reason: 'nothing_new' });
        const streaming = [...chat(), { id: 'a2', kind: 'assistant', time: at(3), text: 'Also…', streaming: true } as HerdrChatItem];
        const plan = planRecap(streaming, { now: later, lastActivity: 0, status: 'idle' });
        expect(plan.due && plan.after).toBe('a1');
    });

    it("leaves Alma's lead-mode notes out of what the model reads", () => {
        const items: HerdrChatItem[] = [
            ...chat(),
            { id: 'n1', kind: 'user', time: at(3), text: 'Lead mode is off for this conversation: you can do things yourself.' },
            { id: 'a2', kind: 'assistant', time: at(3), text: 'Understood.' },
        ];
        const text = recapConversation(items);
        expect(text).not.toContain('Lead mode');
        expect(text).not.toContain('Understood');
    });
});

describe('recapConversation', () => {
    it('keeps both ends of long messages and preserves explicit interruptions', () => {
        const items = chat();
        items[0].text = 'Request: ' + 'x'.repeat(1800) + ' Check the final column.';
        items[2].text = 'Completed: ' + '😀'.repeat(1000) + ' All checks passed.';
        const plan = planRecap(items, { now: later, lastActivity: 0, status: 'idle' });
        expect(plan.due).toBe(true);
        if (!plan.due) throw new Error(plan.reason);
        expect(plan.conversation).toContain('User: Request:');
        expect(plan.conversation).toContain('Check the final column.');
        expect(plan.conversation).toContain('Agent: Completed:');
        expect(plan.conversation).toContain('All checks passed.');
        expect(plan.conversation.match(/\[…excerpt clipped for recap…\]/g)).toHaveLength(2);
        expect(plan.after).toBe('a1');
        expect(plan.conversation).not.toContain('Interrupted');
        const interrupted = planRecap([...items, { id: 'n', kind: 'notice', text: 'Interrupted' }], {
            now: later,
            lastActivity: 0,
            status: 'idle',
        });
        expect(interrupted.due && interrupted.conversation).toContain('Notice: Interrupted');
        expect(RECAP_SYSTEM).toContain('explicit evidence');
        expect(new TextDecoder().decode(new TextEncoder().encode(plan.conversation))).toBe(plan.conversation);
    });

    it('counts the earlier recap and omission markers against the UTF-16 budget', () => {
        const items: HerdrChatItem[] = Array.from({ length: 20 }, (_, i) => ({
            id: String(i),
            kind: 'assistant',
            text: '😀'.repeat(700) + ' done.',
        }));
        const prev = { id: 'r', after: 'old', time: at(0), text: 'Previous work. ' + '😀'.repeat(6500) };
        const text = recapConversation(items, prev);
        expect(text.length).toBeLessThanOrEqual(12_000);
        expect(text).toMatch(/^Earlier recap: Previous work\./);
        expect(text).toContain('[…excerpt clipped for recap…]');
        expect(text).toMatch(/ done\.$/);
        expect(new TextDecoder().decode(new TextEncoder().encode(text))).toBe(text);
    });
});

describe('cleanRecap', () => {
    it('drops labels, markdown and line breaks', () => {
        expect(cleanRecap('Recap: **Fixed** the test.\nNext I will ship it.')).toBe('Fixed the test. Next I will ship it.');
        expect(cleanRecap('回顾：修好了登录测试，接下来发版。')).toBe('修好了登录测试，接下来发版。');
        expect(cleanRecap('  ')).toBeNull();
        expect(cleanRecap(null)).toBeNull();
        expect(cleanRecap('a'.repeat(599) + '😀 done')).toBe('a'.repeat(599) + '…');
    });
});

describe('recapOpening', () => {
    it('gives the first messages and the first words back', () => {
        const text = recapOpening(chat());
        expect(text).toBe('User: fix the flaky login test\n\nAgent: The test raced the session cookie; I added a wait and it passes now.');
    });

    it('says a session opened with a picture alone', () => {
        const items: HerdrChatItem[] = [
            { id: 'u1', kind: 'user', text: '', images: [{ media_type: 'image/png', data: '' } as never] },
            { id: 'a1', kind: 'assistant', text: 'The page says why the model got worse; I will add that to the routes page.' },
            { id: 'u2', kind: 'user', text: '继续' },
            { id: 'u3', kind: 'user', text: '把路由页的说明也改掉' },
        ];
        const text = recapOpening(items);
        expect(text).toContain('User: (only a picture or a file, no words)\n\nAgent: The page says why');
    });

    it('stops after three messages, and counts a command with its task as one', () => {
        const items: HerdrChatItem[] = [
            { id: 'n0', kind: 'notice', text: '/model', command: 'input' },
            { id: 'n1', kind: 'notice', text: '/loop 30m check the deploy', command: 'input' },
            ...['two', 'three', 'four'].map((t, i) => ({ id: `u${i}`, kind: 'user', text: `do ${t} things` }) as HerdrChatItem),
        ];
        const text = recapOpening(items);
        expect(text).toBe('User: /loop 30m check the deploy\n\nUser: do two things\n\nUser: do three things');
    });

    it("leaves Alma's lead-mode notes and their answers out", () => {
        const items: HerdrChatItem[] = [
            { id: 'n1', kind: 'user', text: 'Lead mode is on for this conversation: hand the work out.' },
            { id: 'a0', kind: 'assistant', text: 'Understood.' },
            ...chat(),
        ];
        expect(recapOpening(items).startsWith('User: fix the flaky login test')).toBe(true);
    });
});

describe('readRecap', () => {
    it('takes the two lines apart', () => {
        expect(readRecap('Ask: fix the flaky login test\nRecap: Fixed; next I will run the full suite.')).toEqual({
            ask: 'fix the flaky login test',
            text: 'Fixed; next I will run the full suite.',
        });
        expect(readRecap('**Ask:** 路由页说明降智的根源；后来又改了发版脚本\n\n**Recap:** 已随 v0.1.7404 发布。\n你可以更新后确认。')).toEqual({
            ask: '路由页说明降智的根源；后来又改了发版脚本',
            text: '已随 v0.1.7404 发布。 你可以更新后确认。',
        });
        expect(readRecap('原始需求：修登录测试\n回顾：修好了。')).toEqual({ ask: '修登录测试', text: '修好了。' });
        expect(readRecap('원래 요청: 로그인 테스트 수정\n요약: 고쳤어요.')).toEqual({ ask: '로그인 테스트 수정', text: '고쳤어요.' });
        expect(readRecap('Ask: fix the login test Recap: Fixed.')).toEqual({ ask: 'fix the login test', text: 'Fixed.' });
        expect(readRecap('Ask: fix the login test\nFixed; nothing is waiting on you.')).toEqual({
            ask: 'fix the login test',
            text: 'Fixed; nothing is waiting on you.',
        });
    });

    it('keeps a recap that came without what was asked for', () => {
        expect(readRecap('Recap: Fixed the test.')).toEqual({ ask: null, text: 'Fixed the test.' });
        expect(readRecap('Fixed the test. Ask me to ship it.')).toEqual({ ask: null, text: 'Fixed the test. Ask me to ship it.' });
        for (const none of ['', 'none', 'N/A', '(unknown)', '无', '不明确。', '없음', '-'])
            expect(readRecap(`Ask: ${none}\nRecap: Fixed.`)).toEqual({ ask: null, text: 'Fixed.' });
        expect(readRecap('Ask: fix the login test')).toBeNull();
        expect(readRecap('')).toBeNull();
        expect(readRecap(null)).toBeNull();
    });
});

describe('HerdrRecaps', () => {
    it('keeps what the session was for, read from its first items only when a recap is written', async () => {
        const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'recaps-')), 'recaps.json');
        const old: HerdrRecap = { id: 'r', text: 'Fixed.', time: at(30), after: 'a1' };
        fs.writeFileSync(file, JSON.stringify({ s1: [old] }));
        const write = vi.fn(async (_: string) => 'Ask: make the signup page load faster\nRecap: Fixed the login test too.' as string | null);
        const recaps = new HerdrRecaps(write, file);
        const head = vi.fn((): HerdrChatItem[] => [{ id: 'u0', kind: 'user', text: 'the signup page takes 8 s to load, make it fast' }]);
        const opts = { now: later, lastActivity: 0, status: 'idle', head };
        // The one kept from before says nothing of it: written again in its place, and only once.
        expect(await recaps.ensure('s1', chat(), opts)).toEqual({ made: true });
        expect(recaps.of('s1')).toHaveLength(1);
        expect(recaps.of('s1')[0]).toMatchObject({ after: 'a1', ask: 'make the signup page load faster', text: 'Fixed the login test too.' });
        expect(write.mock.calls[0][0]).toMatch(
            /^How the session began:\n\nUser: the signup page takes 8 s[^]*----\n\nThe latest turns:\n\nUser: fix the flaky login test/
        );
        expect(await recaps.ensure('s1', chat(), opts)).toEqual({ made: false, reason: 'nothing_new' });
        expect(head).toHaveBeenCalledTimes(1);
        recaps.save();
        expect(new HerdrRecaps(null, file).of('s1')).toEqual(recaps.of('s1'));
    });

    it("never shows the user's own message: the summary from before when a model gives none, or no line", async () => {
        const opts = { now: later, lastActivity: 0, status: 'idle' };
        const answers = ['Fixed the login test.', 'Ask: 行乐\nRecap: Fixed the login test.', 'Ask: none\nRecap: Fixed the login test.'];
        for (const answer of answers) {
            const recaps = new HerdrRecaps(async () => answer);
            await recaps.ensure('s', chat(), opts);
            expect(recaps.of('s')[0].ask).toBe('');
            expect(await recaps.ensure('s', chat(), opts)).toEqual({ made: false, reason: 'nothing_new' });
        }
        const write = vi.fn(async (_: string) => 'Ask: stop the login test failing at random\nRecap: Fixed.' as string | null);
        const recaps = new HerdrRecaps(write);
        await recaps.ensure('s', chat(), opts);
        write.mockResolvedValue('Recap: The signup form works too.');
        const more: HerdrChatItem[] = [
            ...chat(),
            { id: 'u2', kind: 'user', time: at(3), text: 'now the signup form' },
            { id: 'a2', kind: 'assistant', time: at(4), text: 'The signup form works too.' },
        ];
        await recaps.ensure('s', more, opts);
        expect(recaps.of('s').map(r => [r.after, r.ask])).toEqual([
            ['a1', 'stop the login test failing at random'],
            ['a2', 'stop the login test failing at random'],
        ]);
    });

    it('writes one recap per spot, shares a running one, and keeps them in a file', async () => {
        const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'recaps-')), 'recaps.json');
        let release!: (s: string) => void;
        const write = vi.fn(() => new Promise<string | null>(r => (release = r)));
        const recaps = new HerdrRecaps(write, file);
        const opts = { now: later, lastActivity: 0, status: 'idle' };
        const a = recaps.ensure('s1', chat(), opts);
        const b = recaps.ensure('s1', chat(), opts);
        release('Recap: Fixed the flaky login test; next I will run the full suite.');
        expect(await a).toEqual({ made: true });
        expect(await b).toEqual({ made: true });
        expect(write).toHaveBeenCalledTimes(1);
        expect(await recaps.ensure('s1', chat(), opts)).toEqual({ made: false, reason: 'nothing_new' });
        const [r] = recaps.of('s1');
        expect(r).toMatchObject({ after: 'a1', text: 'Fixed the flaky login test; next I will run the full suite.' });
        recaps.save();
        expect(new HerdrRecaps(null, file).of('s1')).toEqual([r]);
    });

    it('says why none was made', async () => {
        expect(await new HerdrRecaps(null).ensure('s', chat(), { now: later, lastActivity: 0, status: 'idle' })).toEqual({ made: false, reason: 'no_model' });
        const failing = new HerdrRecaps(() => Promise.reject(new Error('boom')));
        expect(await failing.ensure('s', chat(), { now: later, lastActivity: 0, status: 'idle' })).toEqual({ made: false, reason: 'failed' });
        const slow = new HerdrRecaps(() => new Promise(() => {}), null, 10);
        expect(await slow.ensure('s', chat(), { now: later, lastActivity: 0, status: 'idle' })).toEqual({ made: false, reason: 'failed' });
        expect(slow.of('s')).toEqual([]);
    });
});

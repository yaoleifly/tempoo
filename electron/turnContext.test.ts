import { describe, expect, it } from 'vitest';
import type { ModelMessage } from 'ai';
import { NO_TASKS_BLOCK } from './active-tasks';
import { applyTurnContext, placeTurnContexts, type TurnContext } from './turnContext';

const user = (text: string): ModelMessage => ({ role: 'user', content: [{ type: 'text', text }] });
const assistant = (text: string): ModelMessage => ({ role: 'assistant', content: [{ type: 'text', text }] });

describe('applyTurnContext', () => {
    it('puts the context block in front of the memory part, as the first request did', () => {
        const message = user('hi') as Extract<ModelMessage, { role: 'user' }>;
        applyTurnContext(message, { memory: 'MEM', dynamic: 'DYN' });
        expect(message.content).toEqual([
            { type: 'text', text: '[Context: DYN]\n\nMEM' },
            { type: 'text', text: 'hi' },
        ]);
    });
});

describe('placeTurnContexts', () => {
    const FILE = '\n\nFILE-BASED MEMORY — FILE';
    const fresh = { memory: 'MEM2', dynamic: `date2${FILE}`, fileMemory: FILE, once: [] };

    it('replays the saved context of earlier turns so the history stays byte-identical', () => {
        const saved = new Map<string, TurnContext>([['u1', { memory: 'MEM1', dynamic: 'date1' }]]);
        const firstTurn = [user('one')];
        placeTurnContexts(firstTurn, ['u1'], saved, fresh);
        const secondTurn = [user('one'), assistant('ok'), user('two')];
        const placed = placeTurnContexts(secondTurn, ['u1', 'u2'], saved, fresh);
        expect(secondTurn[0]).toEqual(firstTurn[0]);
        expect(placed).toEqual({ context: { memory: 'MEM2', dynamic: `date2${FILE}` }, isNew: true });
    });

    it('keeps a continuing turn on its saved context', () => {
        const saved = new Map<string, TurnContext>([['u1', { memory: 'MEM1', dynamic: 'date1' }]]);
        const messages = [user('one'), assistant('calling a tool')];
        expect(placeTurnContexts(messages, ['u1'], saved, fresh)).toEqual({ context: saved.get('u1'), isNew: false });
        expect((messages[0].content as { text: string }[])[0].text).toBe('[Context: date1]\n\nMEM1');
    });

    it('does not repeat file memory or memories an earlier turn already carries', () => {
        const saved = new Map<string, TurnContext>([['u1', { memory: 'MEM2', dynamic: `date1${FILE}` }]]);
        const placed = placeTurnContexts([user('one'), assistant('ok'), user('two')], ['u1', 'u2'], saved, fresh);
        expect(placed?.context).toEqual({ memory: '', dynamic: 'date2' });
    });

    it('only touches the last user message when the pairing is unknown', () => {
        const saved = new Map<string, TurnContext>([['u1', { memory: '', dynamic: 'date1' }]]);
        const messages = [user('one'), assistant('ok'), user('two')];
        placeTurnContexts(messages, ['u0', 'u1', 'u2'], saved, fresh);
        expect(messages[0]).toEqual(user('one'));
    });

    it('says a once block again only when it changes or the message that said it is gone', () => {
        const [a, a2, r] = ['<a>\n1\n</a>', '<a>\n1\n2\n</a>', '<r>\nrules\n</r>'];
        const saved = new Map<string, TurnContext>();
        const ask = (id: string, earlier: string[], once: string[]): string => {
            const messages = [...earlier.flatMap(() => [user('q'), assistant('ok')]), user('q')];
            const placed = placeTurnContexts(messages, [...earlier, id], saved, { memory: '', dynamic: 'date', fileMemory: '', once });
            saved.set(id, placed!.context);
            return placed!.context.dynamic;
        };
        expect(ask('u1', [], [a, r])).toBe(`date\n\n${a}\n\n${r}`);
        expect(ask('u2', ['u1'], [a, r])).toBe('date');
        expect(ask('u3', ['u1', 'u2'], [a2, r])).toBe(`date\n\n${a2}`);
        // Back to an older one: the newer one is what stands.
        expect(ask('u4', ['u1', 'u2', 'u3'], [a, r])).toBe(`date\n\n${a}`);
        // Compacted away: u1, which carried the rules, is gone.
        expect(ask('u5', ['u4'], [a, r])).toBe(`date\n\n${r}`);
    });

    /** The context of a new turn after turns that carried `earlier`. */
    const after = (earlier: string[], now: { dynamic: string; fileMemory?: string; once?: string[] }): string => {
        const saved = new Map<string, TurnContext>(earlier.map((dynamic, i) => [`u${i}`, { memory: '', dynamic }]));
        const messages = [...earlier.flatMap(() => [user('q'), assistant('ok')]), user('q')];
        return placeTurnContexts(messages, [...saved.keys(), 'now'], saved, { memory: '', fileMemory: '', once: [], ...now })!.context.dynamic;
    };

    describe('file memory stands until another was said after it (X: @ycyc0421)', () => {
        const mem = (day: string, notes: string): string => `\n\nFILE-BASED MEMORY — Today is ${day}.\n\n${notes}`;
        const [a, b] = [mem('Monday', '- deploy to blue'), mem('Monday', '- deploy to green')];
        const plain = '\n\nMEMORY — What you remember from earlier conversations:\n- blue';
        const thread = '\n\nTHREAD ID - t1';
        const tags = '\n\n<active_tasks>\nx\n</active_tasks>';
        it.each([
            ['never said', ['date'], a, true],
            ['unchanged', [`date${a}`, 'date'], a, false],
            ['unchanged, other sections behind it', [`date${a}${thread}${tags}`], a, false],
            ['unchanged, a once block behind it', [`date${a}${tags}`], a, false],
            ['changed', [`date${a}`], b, true],
            ['changed and changed back', [`date${a}`, `date${b}`], a, true],
            ['back, then unchanged', [`date${a}`, `date${b}`, `date${a}`, 'date'], a, false],
            ['twice unchanged, then the other', [`date${a}`, 'date', `date${b}`, 'date'], a, true],
            ['a new day', [`date${a}`], mem('Tuesday', '- deploy to blue'), true],
            ['one line fewer', [`date${a}\n- ask before pushing`], a, true],
            ['the copies were compacted away', ['date'], a, true],
            ['plain chat memory, unchanged', [`date${plain}`], plain, false],
            ['another kind of memory said later', [`date${a}`, `date${plain}`], a, false],
        ])('%s', (_name, earlier, file, said) => {
            expect(after(earlier, { dynamic: `date${file}${thread}`, fileMemory: file })).toBe(said ? `date${file}${thread}` : `date${thread}`);
        });
    });

    describe('the task list rides once until it changes (X: @ycyc0421)', () => {
        const list = (s: string): string => `<active_tasks>\nACTIVE TASKS — ${s}\n</active_tasks>`;
        const [one, two] = [list('1. ship'), list('1. ship\n2. reply')];
        it.each([
            ['a fresh chat without tasks', [], NO_TASKS_BLOCK, false],
            ['never any', ['date', 'date'], NO_TASKS_BLOCK, false],
            ['the first list', ['date'], one, true],
            ['unchanged', [`date\n\n${one}`, 'date'], one, false],
            ['one more', [`date\n\n${one}`], two, true],
            ['back to one', [`date\n\n${one}`, `date\n\n${two}`], one, true],
            ['all done', [`date\n\n${one}`, 'date'], NO_TASKS_BLOCK, true],
            ['all done, said', [`date\n\n${one}`, `date\n\n${NO_TASKS_BLOCK}`, 'date'], NO_TASKS_BLOCK, false],
            ['all done after the old inline list', ['date\n\nACTIVE TASKS — 1. ship\n\nTHREAD ID - t1'], NO_TASKS_BLOCK, true],
            ['the list was compacted away', ['date'], one, true],
        ] as [string, string[], string, boolean][])('%s', (_name, earlier, block, said) => {
            expect(after(earlier, { dynamic: 'date', once: [block] })).toBe(said ? `date\n\n${block}` : 'date');
        });
    });
});

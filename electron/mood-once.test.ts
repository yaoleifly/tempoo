import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';
import { describe, expect, it } from 'vitest';
import { splitMood } from './mood-once';
import { newOnceBlocks, type TurnContext } from './turnContext';

const here = path.dirname(fileURLToPath(import.meta.url));
const EMOTION = '\n\nEMOTION SYSTEM — x\nCurrent state:\n- BLENDED: calm (valence: 5/10, energy: 6/10)';
const RULES = '\n\nHOW TO USE (CRITICAL — x):\n- r1\n- r2';
const awake = (n: number) => `\n\nFATIGUE SYSTEM: Current state: AWAKE (fatigue: ${n}/100). You can manage your energy:\n- alma sleep`;
const tired = (n: number) => `\n\nFATIGUE & SLEEP STATE: TIRED (fatigue: ${n}/100)\nYou're getting a bit tired.`;

describe('splitMood', () => {
    it('leaves the state in the message and says the rules once', () => {
        expect(splitMood(EMOTION + RULES, awake(12), '\n\nSELFIE ALBUM — a')).toEqual({
            state: `${EMOTION}\n\nFATIGUE SYSTEM: Current state: AWAKE (fatigue: 12/100).`,
            once: [
                '<emotion_rules>\nHOW TO USE (CRITICAL — x):\n- r1\n- r2\n</emotion_rules>',
                '<fatigue_rules>\nYou can manage your energy:\n- alma sleep\n</fatigue_rules>',
                '<selfie_album>\nSELFIE ALBUM — a\n</selfie_album>',
            ],
        });
    });

    it('cuts at the last head: a mood may quote it', () => {
        const { state, once } = splitMood(`${EMOTION}${RULES}${RULES}`, '', '');
        expect(state).toBe(EMOTION + RULES);
        expect(once).toHaveLength(1);
    });

    it('keeps texts it does not know as they are', () => {
        expect(splitMood('\n\nMOOD', '\n\nFATIGUE', '')).toEqual({ state: '\n\nMOOD\n\nFATIGUE', once: [] });
        expect(splitMood('', '', '')).toEqual({ state: '', once: [] });
    });

    // The texts the split counts on, where they are written.
    it('matches the texts of mood-context.ts and fatigueService.ts', () => {
        expect(fs.readFileSync(path.join(here, 'mood-context.ts'), 'utf8')).toContain('\n\nHOW TO USE (CRITICAL');
        const fatigue = fs.readFileSync(path.join(here, 'services/fatigueService.ts'), 'utf8');
        expect(fatigue.match(/`\\n\\nFATIGUE [^\n]*\(fatigue: \$\{fatigue\}\/100\)/g)).toHaveLength(4);
    });

    it('a conversation repeats a rule only when it changes', () => {
        const said: TurnContext[] = [];
        const send = (fatigue: string) => {
            const { state, once } = splitMood(EMOTION + RULES, fatigue, '');
            const added = newOnceBlocks(once, said);
            said.push({ memory: '', dynamic: [state, ...added].join('\n\n') });
            return added.map(b => b.slice(1, b.indexOf('>')));
        };
        expect(send(awake(10))).toEqual(['emotion_rules', 'fatigue_rules']);
        expect(send(awake(11))).toEqual([]);
        expect(send(tired(41))).toEqual(['fatigue_rules']);
        expect(send(tired(42))).toEqual([]);
        expect(send(awake(5))).toEqual(['fatigue_rules']);
        expect(said[1].dynamic).toContain('AWAKE (fatigue: 11/100)');
        expect(said[1].dynamic.length).toBeLessThan(200);
    });
});

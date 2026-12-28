/**
 * Every tool switched off is a plain chat (plainChat.ts): the prompt tells the
 * model so and leaves out the tool, CLI, mood and task sections that led a
 * small local model astray (X: @SatoshiSilk).
 */
import fs from 'fs';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';

vi.mock('./database-sqlite', () => ({ databaseService: {} }));
vi.mock('./mood-context', () => ({ loadMoodContext: vi.fn() }));
vi.mock('./persona-context', () => ({ loadPersonaContext: vi.fn() }));
vi.mock('./shellDetector', () => ({ getShellInfo: vi.fn(), isPwsh: vi.fn() }));

import { assembleBasePrompt, type BasePromptFacts } from './turn-prompt';

const CASES = path.join(__dirname, '..', 'server-go', 'internal', 'turnprompt', 'testdata', 'cases.json');

function facts(name: string): BasePromptFacts {
    const cases = JSON.parse(fs.readFileSync(CASES, 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
    return cases.find(c => c.name === name)!.facts;
}

describe('the prompt of a plain chat', () => {
    it('is short and names no tool', () => {
        const f = facts('win-plain-chat-everything');
        const p = assembleBasePrompt(f);
        expect(p.systemPrompt.length).toBeLessThan(3000);
        expect(assembleBasePrompt({ ...f, plainChat: false }).systemPrompt.length).toBeGreaterThan(20_000);
        expect(p.systemPrompt).toContain('TOOLS OFF');
        const all = p.systemPrompt + p.dynamicContext;
        for (const s of ['Bash', 'alma ', '<notification_protocol>', 'EMOTION SYSTEM', 'ACTIVE TASKS', 'SELFIE', 'PERSONALITY EVOLUTION', 'you can update this file', 'Write to it']) {
            expect(all, s).not.toContain(s);
        }
        expect(p.once).toBeUndefined();
    });

    it('keeps who the user is, the soul, the security rules and what is remembered', () => {
        const p = assembleBasePrompt(facts('win-plain-chat-everything'));
        for (const s of ['USER PROFILE: Ann', 'Calm and short.', 'SECURITY RULES: r', 'Be brief.']) expect(p.systemPrompt).toContain(s);
        expect(p.dynamicContext).toContain('Ann likes tea.');
        expect(p.dynamicContext).toContain(p.fileMemoryContext);
    });
});

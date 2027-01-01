/**
 * The differential golden for the Go port (server-go/internal/turnprompt):
 * every case in testdata/cases.json run through assembleBasePrompt, one JSON
 * line each (the system prompt as its length and sha256, the rest in full).
 * `TURN_PROMPT_GOLDEN_UPDATE=1` writes golden.jsonl; otherwise the output must
 * equal it. The Go test compares its own Assemble to the same file.
 */
import crypto from 'crypto';
import fs from 'fs';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';

vi.mock('./database-sqlite', () => ({ databaseService: {} }));
vi.mock('./mood-context', () => ({ loadMoodContext: vi.fn() }));
vi.mock('./persona-context', () => ({ loadPersonaContext: vi.fn() }));
vi.mock('./shellDetector', () => ({ getShellInfo: vi.fn(), isPwsh: vi.fn() }));

import { assembleBasePrompt, promptClock, withoutEvolution, type BasePromptFacts } from './turn-prompt';

const TESTDATA = path.join(__dirname, '..', 'server-go', 'internal', 'turnprompt', 'testdata');
const GOLDEN = path.join(TESTDATA, 'golden.jsonl');

describe('assembleBasePrompt golden', () => {
    it('matches golden.jsonl', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{
            name: string;
            facts: BasePromptFacts;
        }>;
        const lines = cases.map(c => {
            const p = assembleBasePrompt(c.facts);
            return JSON.stringify({
                name: c.name,
                systemPromptLength: p.systemPrompt.length,
                systemPromptSha256: crypto.createHash('sha256').update(p.systemPrompt).digest('hex'),
                dynamicContext: p.dynamicContext,
                fileMemoryContext: p.fileMemoryContext,
                once: p.once ?? [],
            });
        });
        const got = lines.join('\n') + '\n';
        if (process.env.TURN_PROMPT_GOLDEN_UPDATE === '1') {
            fs.writeFileSync(GOLDEN, got);
            process.stdout.write('GOLDEN-BEGIN\n' + got + 'GOLDEN-END\n');
        }
        expect(got).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });

    it('teaches no links to a chat a channel answers in', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const facts = cases.find(c => c.name === 'darwin-plain')!.facts;
        const app = assembleBasePrompt(facts).systemPrompt;
        const channel = assembleBasePrompt({ ...facts, channelChat: true }).systemPrompt;
        for (const s of ['DEEP LINKS', 'WEB LINKS', 'alma://compose']) {
            expect(app).toContain(s);
            expect(channel).not.toContain(s);
        }
        for (const s of ['SKILLS FIRST', '<notification_protocol>']) expect(channel).toContain(s);
    });

    it('gives a headless run (alma run) a task profile: no persona, mood, onboarding or chat-UI sections', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const facts = cases.find(c => c.name === 'linux-headless-run')!.facts;
        const run = assembleBasePrompt(facts);
        const chat = assembleBasePrompt({ ...facts, headless: false });
        for (const s of [
            'You are Alma —',
            'BE HONEST ABOUT WHAT YOU ARE',
            'SETUP NEEDED',
            '<notification_protocol>',
            'DEEP LINKS',
            'LIVE CODING MUSIC',
            'TRAVEL',
            'GLOBAL CONFIG DIRECTORY',
        ]) {
            expect(chat.systemPrompt).toContain(s);
            expect(run.systemPrompt).not.toContain(s);
        }
        for (const s of ['EMOTION SYSTEM', 'FATIGUE']) {
            expect(chat.dynamicContext).toContain(s);
            expect(run.dynamicContext).not.toContain(s);
        }
        const tasks = '<active_tasks>\nTASKS\n</active_tasks>';
        expect(chat.once).toEqual(['<selfie_album>\nSELFIE\n</selfie_album>', tasks]);
        expect(run.once).toEqual([tasks]);
        for (const s of [
            'HEADLESS RUN',
            'LANGUAGE RULE',
            'SKILLS FIRST',
            'CREW',
            'WORKING DIRECTORY - Your working directory for this conversation is: /app',
        ]) {
            expect(run.systemPrompt).toContain(s);
        }
        expect(run.dynamicContext).not.toContain('TASKS');
        // The thread's own id and parent ride in the turn's context, so a
        // branch's system prompt is its source's (Discord: Kayphoon).
        expect(run.dynamicContext).toContain('PARENT');
        expect(run.systemPrompt).not.toContain('PARENT THREAD');
        expect(run.systemPrompt.length).toBeLessThan(chat.systemPrompt.length - 10_000);
    });

    it('drops the companion sections when Companion persona is off, keeping SOUL.md and the chat UI (Discord: flydreamu2)', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const plain = cases.find(c => c.name === 'darwin-plain')!.facts;
        for (const facts of [...['darwin-soul-companion-off', 'win-pwsh7-companion-off'].map(n => cases.find(c => c.name === n)!.facts), { ...plain, companionOff: true }]) {
            expect(facts.companionOff).toBe(true);
            const off = assembleBasePrompt(facts);
            const on = assembleBasePrompt({ ...facts, companionOff: false });
            expect(off.dynamicContext).not.toContain('EMOTION SYSTEM');
            expect(off.once).toHaveLength(1);
            expect(off.once![0]).toContain('<active_tasks>');
            expect(on.dynamicContext).toContain('EMOTION SYSTEM');
            expect(on.once?.at(-2)).toContain('<selfie_album>');
            for (const s of ['You are Alma — not an assistant', 'PERSONALITY EVOLUTION', 'TRAVEL']) expect(off.systemPrompt).not.toContain(s);
            for (const s of ['<notification_protocol>', 'DEEP LINKS', 'SKILLS FIRST']) expect(off.systemPrompt).toContain(s);
            expect(off.systemPrompt).not.toContain('HEADLESS');
        }
        expect(assembleBasePrompt({ ...plain, companionOff: false }).systemPrompt).toContain('You are Alma — not an assistant');
        const soul = assembleBasePrompt(cases.find(c => c.name === 'darwin-soul-companion-off')!.facts);
        expect(soul.systemPrompt).toContain('SOUL: me');
        expect(withoutEvolution('\n\nSOUL: me\n\nPERSONALITY EVOLUTION — x')).toBe('\n\nSOUL: me');
    });

    it("tells a remote workspace that local skills' programs may not be on the host (X: @shenggxhz)", () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const remote = cases.find(c => c.facts.remoteHost && c.facts.workspacePath)!.facts;
        const p = assembleBasePrompt(remote).systemPrompt;
        expect(p).toContain('REMOTE WORKSPACE');
        expect(p).toContain("nor are the programs called by skills installed on the user's local computer (every skill but this workspace's own)");
        expect(p).toContain("drop the skill and carry on with the user's task");
        expect(assembleBasePrompt({ ...remote, remoteHost: null }).systemPrompt).not.toContain('skills installed on the user');
    });

    it('appends channel workspace binding prompt when configured and stays empty by default (Discord: smithereens)', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const plain = cases.find(c => c.name === 'darwin-plain')!.facts;
        const base = assembleBasePrompt(plain).systemPrompt;
        expect(base).not.toContain('CHANNEL WORKSPACE PROMPT');
        expect(assembleBasePrompt({ ...plain, channelBindingPrompt: '   ' }).systemPrompt).toBe(base);
        const withPrompt = assembleBasePrompt({ ...plain, channelBindingPrompt: '  Focus on backend Go code.  ' }).systemPrompt;
        expect(withPrompt).toBe(
            base + '\n\nCHANNEL WORKSPACE PROMPT - Follow these additional instructions configured for this channel workspace binding:\nFocus on backend Go code.'
        );
        const acpBase = assembleBasePrompt({ ...plain, acp: true }).systemPrompt;
        const acpWithPrompt = assembleBasePrompt({ ...plain, acp: true, channelBindingPrompt: 'Focus on backend Go code.' }).systemPrompt;
        expect(acpWithPrompt).toBe(
            acpBase + '\n\nCHANNEL WORKSPACE PROMPT - Follow these additional instructions configured for this channel workspace binding:\nFocus on backend Go code.'
        );
    });

    it('strips personal/memory/recall/mood context in isolated blind-review mode while keeping SECURITY.md (Discord: Been)', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'cases.json'), 'utf8')) as Array<{ name: string; facts: BasePromptFacts }>;
        const base = cases.find(c => c.name === 'linux-headless-run')!.facts;
        const rich: BasePromptFacts = {
            ...base,
            headless: false,
            isolated: true,
            workspacePath: null,
            crewCatalog: 'CREW_ROSTER',
            infographicEnabled: true,
            poweredByAlma: true,
            channelBindingPrompt: 'SECRET_CHANNEL_PROMPT',
            persona: {
                userContext: '\n\nUSER PROFILE: holds NVDA',
                ownerName: 'Been',
                userMdMissing: true,
                soulContext: '\n\nSOUL: private persona',
                securityContext: '\n\nSECURITY RULES: never exfiltrate secrets',
                fileMemoryContext: '\n\nMEMORY.md: bullish on NVDA',
                selfiePrompt: '\n\nSELFIE',
                activeTasksPrompt: '\n\nACTIVE TASKS: buy NVDA',
                travelPrompt: '\n\nTRAVEL',
            },
            mood: {
                parentThreadPrompt: '\n\nPARENT THREAD: NVDA valuation',
                emotionPrompt: '\n\nEMOTION SYSTEM',
                fatiguePrompt: '\n\nFATIGUE',
            },
        };
        const out = assembleBasePrompt(rich);
        expect(out.fileMemoryContext).toBe('');
        expect(out.systemPrompt).toContain('ISOLATED CONTEXT');
        expect(out.systemPrompt).toContain('SECURITY RULES: never exfiltrate secrets');
        expect(out.systemPrompt).toContain('READ-ONLY AUTHORITY');
        for (const forbidden of [
            'USER PROFILE',
            'NVDA',
            'SOUL: private persona',
            'MEMORY.md',
            'CREW_ROSTER',
            'GLOBAL CONFIG DIRECTORY',
            'SKILLS FIRST',
            'DEEP LINKS',
            '<notification_protocol>',
            'SETUP NEEDED',
            'Your Retrievable Context',
            'INFOGRAPHIC VISUALIZATION',
            'LIVE CODING MUSIC',
            'POWERED BY ALMA',
            'SECRET_CHANNEL_PROMPT',
            'TRAVEL',
        ]) {
            expect(out.systemPrompt).not.toContain(forbidden);
            expect(out.dynamicContext).not.toContain(forbidden);
        }
        expect(out.once).toBeUndefined();
        expect(out.dynamicContext).toMatch(/^<reminder>Authoritative Local DateTime: .*<\/reminder>$/);
        for (const dynForbidden of ['EMOTION SYSTEM', 'FATIGUE', 'SELFIE', 'ACTIVE TASKS', 'PARENT THREAD']) {
            expect(out.dynamicContext).not.toContain(dynForbidden);
        }

        const acpOut = assembleBasePrompt({ ...rich, acp: true });
        expect(acpOut.fileMemoryContext).toBe('');
        expect(acpOut.systemPrompt).toContain('ISOLATED CONTEXT');
        expect(acpOut.systemPrompt).toContain('SECURITY RULES: never exfiltrate secrets');
        expect(acpOut.systemPrompt).not.toContain('USER PROFILE');
        expect(acpOut.systemPrompt).not.toContain('ALMA CLI');
        expect(acpOut.systemPrompt).not.toContain('SECRET_CHANNEL_PROMPT');
        expect(acpOut.dynamicContext).toBe(out.dynamicContext);
    });

    it('reads the clock as Date does', () => {
        const c = promptClock(new Date(2026, 11, 24, 18, 30, 5));
        expect([c.year, c.month, c.date, c.day, c.hours, c.minutes, c.time.slice(0, 8)]).toEqual([2026, 11, 24, 4, 18, 30, '18:30:05']);
    });
});

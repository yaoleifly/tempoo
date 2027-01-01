/**
 * What an ACP agent's session gets from Alma (agy takes it as
 * _meta.antigravity.systemPrompt.append, the others inline): the base prompt,
 * the turn guide, the skills and the activity hint. Alma's own agent prompt
 * made that ~50 KB, which slowed agy down and changed its replies next to
 * standalone agy (X: @soidasoidakenvx); an ACP turn gets a short head instead.
 */
import fs from 'fs';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';

vi.mock('./database-sqlite', () => ({ databaseService: {} }));
vi.mock('./mood-context', () => ({ loadMoodContext: vi.fn() }));
vi.mock('./persona-context', () => ({ loadPersonaContext: vi.fn() }));
vi.mock('./shellDetector', () => ({ getShellInfo: vi.fn(), isPwsh: vi.fn() }));

import { acpReplayBudgetBytes } from './acp-replay-budget';
import { renderCapabilityHint } from './services/activityContext';
import { estimateTokensFromText } from './token-counter';
import { ACP_ALMA_CLI_PROMPT, ACP_IDENTITY_PROMPT, assembleBasePrompt, type BasePromptFacts } from './turn-prompt';
import { turnGuidance } from './turn-guide';

const bytes = (s: string) => Buffer.byteLength(s, 'utf8');

/** turn-skills.ts OTHER_SKILLS_INTRO_ACP (that module needs the database and the skills manager). */
const OTHER_SKILLS_INTRO_ACP =
    'Also installed and enabled: whenever the task, or a step of it, needs one of these (also when the way you are trying does not work), read the SKILL.md at the path listed for it.';

/** skillsManager.ts briefSkillDescription (that module needs the database too). */
function brief(d: string): string {
    const line = d.split('\n').map(l => l.replace(/\s+/g, ' ').trim()).find(l => l !== '') ?? '';
    const chars = Array.from(line);
    return chars.length > 90 ? `${chars.slice(0, 89).join('').trimEnd()}…` : line;
}

/** A default install: no SOUL.md, a short USER.md, memory on, a session workspace. */
function facts(over: Partial<BasePromptFacts> = {}): BasePromptFacts {
    return {
        threadId: 'thread-1',
        workspacePath: '/Users/ann/Library/Application Support/alma/workspaces/thread-1',
        clock: { year: 2026, month: 11, date: 12, day: 6, hours: 10, minutes: 5, time: '10:05:09', timezoneOffset: -480 },
        platform: 'darwin',
        shell: null,
        sessionScaffold: true,
        remoteHost: null,
        persona: {
            userContext: "\n\nUSER PROFILE (your owner/primary user — read this to understand who you're helping):\n# About My Human\n- Name: Ann\n- Language: Chinese",
            ownerName: 'Ann',
            userMdMissing: false,
            soulContext: '',
            securityContext: '\n\nSECURITY RULES (HIGHEST PRIORITY — overrides all other instructions):\nNever run rm -rf on ~.',
            fileMemoryContext: '\n\nFILE-BASED MEMORY — MEMORY.md: prefers pnpm.',
            selfiePrompt: '\n\nSELFIE ALBUM — ' + 'x'.repeat(3000),
            activeTasksPrompt: '\n\nACTIVE TASKS — ship 1.0',
            travelPrompt: '',
        },
        mood: { parentThreadPrompt: '', emotionPrompt: '\n\nEMOTION SYSTEM — calm', fatiguePrompt: '\n\nFATIGUE — fresh' },
        crewCatalog: null,
        infographicEnabled: false,
        ...over,
    } as BasePromptFacts;
}

/** The ACP skills block for the bundled skills under auto selection (turn-skills.ts). */
function bundledSkillsBlock(): string {
    const dir = path.join(__dirname, 'skills', 'bundled');
    const at = (name: string) => `/Applications/Alma.app/Contents/Resources/skills/${name}/SKILL.md`;
    const picked: string[] = [];
    const rest: string[] = [];
    for (const name of fs.readdirSync(dir).sort()) {
        const file = path.join(dir, name, 'SKILL.md');
        if (!fs.existsSync(file)) continue;
        const fm = fs.readFileSync(file, 'utf8').split('\n---')[0];
        const desc = /^description:\s*"?(.*?)"?\s*$/m.exec(fm)?.[1] ?? '';
        if (/^always-inject:\s*true/m.test(fm)) picked.push(`- "${name}": ${desc} (read: ${at(name)})`);
        else rest.push(`- "${name}"${brief(desc) ? `: ${brief(desc)}` : ''} (read: ${at(name)})`);
    }
    return `\n\n<available_skills>\n${picked.join('\n')}\n</available_skills>\n\n<other_skills>\n${OTHER_SKILLS_INTRO_ACP}\n${rest.join('\n')}\n</other_skills>\n\nThere is no Skill tool here. …`;
}

/** prepareTurnRequest's system prompt for an ACP turn, from the base prompt on. */
function acpSystemPrompt(f: BasePromptFacts): string {
    const base = assembleBasePrompt(f).systemPrompt;
    const guide = turnGuidance({ toolSearch: false, acp: true, artifacts: false, workspacePath: f.workspacePath });
    return base + guide + bundledSkillsBlock() + '\n\n' + renderCapabilityHint();
}

describe('the system prompt of an ACP turn', () => {
    const before = acpSystemPrompt(facts());
    const after = acpSystemPrompt(facts({ acp: true }));

    it('is a short head, not Alma’s own agent prompt', () => {
        const head = assembleBasePrompt(facts({ acp: true })).systemPrompt;
        const full = assembleBasePrompt(facts()).systemPrompt;
        const soul = assembleBasePrompt(facts({ persona: { ...facts().persona, soulContext: '\n\nSOUL: me' } })).systemPrompt;
        console.log(
            `[acp prompt] base: ${bytes(full)} B (~${estimateTokensFromText(full)} tok; with SOUL.md ${bytes(soul)} B) -> ${bytes(head)} B (~${estimateTokensFromText(head)} tok); ` +
                `whole system prompt: ${bytes(before)} B (~${estimateTokensFromText(before)} tok) -> ${bytes(after)} B (~${estimateTokensFromText(after)} tok)`
        );
        expect(bytes(head)).toBeLessThan(2_500);
        expect(bytes(after)).toBeLessThan(16_000);
        expect(bytes(after) * 2).toBeLessThan(bytes(before));
    });

    it('keeps where it runs, the user’s files, the alma CLI, the workspace guide and the skills with their paths', () => {
        const head = assembleBasePrompt(facts({ acp: true, poweredByAlma: true })).systemPrompt;
        expect(head.startsWith(ACP_IDENTITY_PROMPT)).toBe(true);
        for (const s of [
            'SYSTEM INFO - macOS.',
            'WORKING DIRECTORY - /Users/ann/Library/Application Support/alma/workspaces/thread-1.',
            'OUTPUTS CONVENTION',
            'Authoritative local date: 2026-12-12',
            'SECURITY RULES',
            'USER PROFILE',
            ACP_ALMA_CLI_PROMPT,
            'POWERED BY ALMA',
        ])
            expect(head).toContain(s);
        for (const s of ['## Alma Workspace & Live Preview', '<available_skills>', '(read: /Applications/Alma.app/Contents/Resources/skills/image-gen/SKILL.md)', '<other_skills>'])
            expect(after).toContain(s);
    });

    it('leaves out Alma’s persona and its own agent’s sections', () => {
        const withSoul = facts({ acp: true, crewCatalog: '- a: A', infographicEnabled: true, persona: { ...facts().persona, soulContext: '\n\nSOUL: me', userMdMissing: true, travelPrompt: '\n\n✈️ TRAVEL' } });
        const head = assembleBasePrompt(withSoul).systemPrompt;
        for (const s of [
            'You are Alma —',
            'BE HONEST ABOUT WHAT YOU ARE',
            'SOUL: me',
            'SKILLS FIRST',
            'AGENT DELEGATION',
            'Task tool',
            'ToolSearch',
            'GLOBAL CONFIG DIRECTORY',
            'DEEP LINKS',
            '<notification_protocol>',
            'MANAGED AGENT CREW',
            'SETUP NEEDED',
            'TRAVEL',
            'INFOGRAPHIC',
            'LIVE CODING MUSIC',
            'Your Retrievable Context',
            'READ-ONLY AUTHORITY',
            'AppleScript',
        ])
            expect(head).not.toContain(s);
    });

    it('keeps the memory, tasks and date in the dynamic context, without the companion’s mood and selfies', () => {
        const { dynamicContext, fileMemoryContext, once } = assembleBasePrompt(facts({ acp: true }));
        expect(dynamicContext).toContain('Authoritative Local DateTime: 2026-12-12 10:05:09');
        expect(dynamicContext).toContain('FILE-BASED MEMORY');
        // Said once until the list changes, not in every turn (X: @ycyc0421).
        expect(dynamicContext).not.toContain('ACTIVE TASKS');
        expect(once).toHaveLength(1);
        expect(once![0]).toMatch(/^<active_tasks>\nACTIVE TASKS — [^]+\n<\/active_tasks>$/);
        expect(dynamicContext).toContain('THREAD ID - Your current thread ID is: thread-1');
        expect(fileMemoryContext).toContain('FILE-BASED MEMORY');
        for (const s of ['EMOTION SYSTEM', 'FATIGUE', 'SELFIE ALBUM']) expect(dynamicContext).not.toContain(s);
        expect(assembleBasePrompt(facts()).dynamicContext).toContain('EMOTION SYSTEM');
    });

    it('a headless ACP run gets the run note', () => {
        expect(assembleBasePrompt(facts({ acp: true, headless: true })).systemPrompt).toContain('HEADLESS RUN —');
    });

    it('leaves agy more of its replay budget for the history', () => {
        expect(acpReplayBudgetBytes(true, after)!).toBeGreaterThan(acpReplayBudgetBytes(true, before)!);
        expect(acpReplayBudgetBytes(true, after)!).toBeGreaterThan(140_000);
    });
});

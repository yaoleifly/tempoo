import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
    CHECK_IN_PROMPT,
    CHECK_IN_PROMPT_BEFORE,
    CHECK_IN_SCHEDULE,
    FOLLOWUP_SOURCE,
    FOLLOWUP_TEXT,
    PersonalAgent,
    type PersonalHost,
    type PersonalNoticeMeta,
} from './personalAgent';
import { pickReplyTarget, repeatedReply, type PathRow } from './replyTarget';
import type { ChatMessageReplyTo, MessageReaction } from '../database-schema';
import { ackReactions } from '../../shared/lib/messageReactions';
import {
    classifyToolCall,
    codingCommandKind,
    conclusionOf,
    reportOf,
    mainThreadContextText,
    withoutPersonalVoice,
    finalReplyText,
    endedOnCompletion,
    decide,
    DEFAULT_PERSONAL_SETTINGS,
    escapeMarkdown,
    summarizeToolCall,
    fallbackTriage,
    inboundKey,
    normalizePersonalSettings,
    parseTriage,
} from './policy';

// ── policy ──────────────────────────────────────────────────────────────

describe('classifyToolCall', () => {
    it('marks sending as the user', () => {
        expect(classifyToolCall('Bash', { command: 'alma telegram send 123 "hi"' })).toContain('send');
        expect(classifyToolCall('Bash', { command: 'alma mail reply abc --body "ok"' })).toContain('send');
        expect(classifyToolCall('Bash', { command: 'gh pr create --title x' })).toContain('send');
        expect(classifyToolCall('Bash', { command: `osascript -e 'tell application "Messages" to send "hi" to buddy "x"'` })).toContain('send');
    });
    it('does not mark reading as sending', () => {
        expect(classifyToolCall('Bash', { command: 'alma mail list' })).not.toContain('send');
        expect(classifyToolCall('Bash', { command: 'ls -la' })).toEqual([]);
    });
    it('marks a purchase in the browser as spending', () => {
        expect(classifyToolCall('BrowserClick', { selector: 'button', text: 'Place order' })).toEqual(expect.arrayContaining(['spend', 'browser']));
        expect(classifyToolCall('BrowserRead', { url: 'https://example.com/checkout' })).toEqual(['browser']);
    });
    it('marks file changes and web reads', () => {
        expect(classifyToolCall('Write', { file_path: '/tmp/x', content: '' })).toEqual(['files']);
        expect(classifyToolCall('WebSearch', { query: 'x' })).toEqual(['web']);
        expect(classifyToolCall('Read', { file_path: '/tmp/x' })).toEqual([]);
    });
});

describe('codingCommandKind', () => {
    it('catches builds, git writes and releases', () => {
        expect(codingCommandKind('cd android-native && ./gradlew assembleRelease')).toBe('build');
        expect(codingCommandKind('xcodebuild -scheme Alma archive')).toBe('build');
        expect(codingCommandKind('npx electron-builder --mac')).toBe('build');
        expect(codingCommandKind('pnpm run build')).toBe('build');
        expect(codingCommandKind('git add -A && git commit -m "feat: sidebar"')).toBe('git');
        expect(codingCommandKind('git -C /tmp/wt push origin HEAD:main')).toBe('git');
        expect(codingCommandKind('git tag android-v1.98 && git push --tags')).toBe('git');
        expect(codingCommandKind('git rebase origin/main')).toBe('git');
        expect(codingCommandKind('git worktree add /tmp/alma-1.98 origin/main')).toBe('git');
        expect(codingCommandKind('gh release create android-v1.98 app.apk --notes "x"')).toBe('release');
        expect(codingCommandKind('FOO=1 npm version patch')).toBe('release');
    });
    it('lets reads through', () => {
        for (const c of [
            'git log --oneline -20',
            'git diff HEAD~1',
            'git status',
            'git tag -l "android-*"',
            'git show HEAD:package.json',
            'rg -n sidebar android-native',
            'ls -la',
            'cat package.json',
            'xcodebuild -version',
            'gh release list',
            'npm ls',
        ])
            expect(codingCommandKind(c), c).toBeNull();
    });
    it('ignores the words inside a task handed to herdr', () => {
        expect(
            codingCommandKind('alma herdr new --workspace alma --title "1.98" "build with ./gradlew assembleRelease, git commit, gh release create"')
        ).toBeNull();
        expect(codingCommandKind("alma herdr send --pane p1 'then git push and git tag v1'")).toBeNull();
        expect(codingCommandKind('alma herdr new --workspace a "$(cat <<\'EOF\'\ngit commit -m x\n./gradlew assembleRelease\nEOF\n)"')).toBeNull();
    });
});

describe('main conversation prompt', () => {
    // Companion persona off: no role-play or texting limits, the main role stays (Discord: flydreamu2).
    it('drops the texting voice when the companion persona is off', () => {
        const text = withoutPersonalVoice(mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, []));
        expect(text).not.toContain('[How to talk here]');
        expect(text.startsWith('[Main conversation]')).toBe(true);
    });

    it('says coding work goes to herdr', () => {
        const text = mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, []);
        expect(text).toMatch(/Coding work always goes to herdr/);
        expect(text).toMatch(/gradlew/);
        expect(text).toMatch(/gh release/);
        expect(text).toMatch(/worktree/);
    });

    it('sends to and stops a job it handed off instead of dispatching another', () => {
        for (const herdr of [true, false]) {
            const text = mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, [], { herdr });
            expect(text).toContain('`alma personal send <run id> "<message>"`');
            expect(text).toContain('`alma personal stop <run id>`');
            expect(text).toContain('`alma personal stop --all`');
            expect(text).toContain('do the whole job here, however long it is');
            expect(text).toContain('Never dispatch a new run to add to, ask about or stop one that exists.');
        }
    });

    // 2026-12-06: a pane id alone told the user nothing; every chat a reply mentions gets its card.
    it('gives every herdr chat it mentions a card, busy or not', () => {
        const text = mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, [], { herdr: true });
        expect(text).toContain('gets its card in that same turn, one per chat');
        expect(text).toContain('run `alma herdr card --pane <pane>`');
        expect(text).toContain('run it even while the chat is busy');
        expect(mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, [], { herdr: false })).not.toContain('alma herdr card');
    });

    it('does not route coding to herdr when herdr is not on this Mac', () => {
        const text = mainThreadContextText(DEFAULT_PERSONAL_SETTINGS, [], { herdr: false });
        expect(text).not.toMatch(/Coding work always goes to herdr/);
        expect(text).not.toMatch(/alma herdr new/);
        expect(text).toMatch(/do it yourself/);
    });
});

describe('decide', () => {
    it('takes the strictest rule', () => {
        const p = { ...DEFAULT_PERSONAL_SETTINGS.permissions, browser: 'allow' as const, spend: 'never' as const };
        expect(decide(['browser', 'spend'], p)).toEqual({ mode: 'never', category: 'spend' });
        expect(decide([], p).mode).toBe('allow');
    });
});

describe('settings', () => {
    it('fills defaults and drops junk', () => {
        const s = normalizePersonalSettings({ permissions: { send: 'never', web: 'bogus' }, dailyBudgetUsd: -3 });
        expect(s.permissions.send).toBe('never');
        expect(s.permissions.web).toBe('allow');
        expect(s.dailyBudgetUsd).toBe(DEFAULT_PERSONAL_SETTINGS.dailyBudgetUsd);
        expect(normalizePersonalSettings({ dailyBudgetUsd: null }).dailyBudgetUsd).toBeNull();
    });
});

describe('triage', () => {
    const candidates = [{ id: 't1', title: 'Trip planning' }];
    it('parses a JSON decision, even fenced', () => {
        const d = parseTriage(
            '```json\n{"action":"existing_thread","threadId":"t1","interrupt":true,"summary":"Hotel confirmed","reason":"trip"}\n```',
            candidates,
            true
        );
        expect(d).toMatchObject({ action: 'existing_thread', threadId: 't1', interrupt: true });
    });
    it('refuses an unknown thread', () => {
        const d = parseTriage('{"action":"existing_thread","threadId":"nope","interrupt":false,"summary":"x","reason":"y"}', candidates, true);
        expect(d?.action).not.toBe('existing_thread');
    });
    it('only notifies when handing off is off', () => {
        const d = parseTriage('{"action":"new_thread","interrupt":false,"summary":"x","reason":"y"}', candidates, false);
        expect(d?.action).toBe('notify');
    });
    it('falls back without a model', () => {
        expect(fallbackTriage({ source: 'email', from: 'news@shop.com', subject: 'Weekly deals', text: 'unsubscribe' }).action).toBe('ignore');
        expect(fallbackTriage({ source: 'email', from: 'amy@x.com', subject: 'Dinner?', text: 'Free tonight?' }).action).toBe('notify');
    });
    it('keeps an email conversation together', () => {
        expect(inboundKey({ source: 'email', from: 'A@x.com', subject: 'Re: Plans', text: '' })).toBe(
            inboundKey({ source: 'email', from: 'a@x.com', subject: 'Plans', text: '' })
        );
    });
});

describe('finalReplyText', () => {
    it('reports the answer, not the narration before the tools (Discord: tkai4405)', () => {
        const parts = [
            { type: 'step-start' },
            { type: 'text', text: "I'll look into this and get back to you." },
            { type: 'tool-bash', toolCallId: 't1', state: 'output-available' },
            { type: 'step-start' },
            { type: 'text', text: 'Found 3 flights under $900.\n\nDetails below.' },
        ];
        expect(conclusionOf(finalReplyText(parts))).toBe('Found 3 flights under $900.');
    });

    it('keeps all the text when the run ends on a tool call, and a text-only reply as it is', () => {
        expect(
            finalReplyText([
                { type: 'text', text: 'Checking.' },
                { type: 'dynamic-tool', toolCallId: 't' },
            ])
        ).toBe('Checking.');
        expect(
            finalReplyText([
                { type: 'reasoning', text: 'hmm' },
                { type: 'text', text: 'Done.' },
            ])
        ).toBe('Done.');
        expect(finalReplyText([])).toBe('');
    });

    it('reports the AttemptCompletion result, not the opening line, of a run that ends through it (X: Xezn_w)', () => {
        const parts = [
            { type: 'text', text: '好的，我来处理。' },
            { type: 'tool-Bash', toolCallId: 't1', state: 'output-available' },
            {
                type: 'tool-AttemptCompletion',
                toolCallId: 't2',
                state: 'output-available',
                input: { result: 'Fixed the build; PR #12 is merged.' },
                output: { result: 'Fixed the build; PR #12 is merged.' },
            },
        ];
        expect(finalReplyText(parts)).toBe('Fixed the build; PR #12 is merged.');
        // Only the input carries it (output not back yet / no result there).
        expect(
            finalReplyText([
                { type: 'text', text: 'On it.' },
                { type: 'tool-AttemptCompletion', toolCallId: 't', input: { result: 'Done: 3 flights.' } },
            ])
        ).toBe('Done: 3 flights.');
        // Text said after the completion is kept with it.
        expect(
            finalReplyText([
                { type: 'tool-AttemptCompletion', toolCallId: 't', output: { result: 'Done.' } },
                { type: 'text', text: 'Anything else?' },
            ])
        ).toBe('Done.\nAnything else?');
        // Junk parts are skipped, not thrown on.
        expect(finalReplyText([null, 'x', 5, { type: 'text', text: 'ok' }])).toBe('ok');
    });
});

describe('conclusionOf', () => {
    it('takes the first prose paragraph', () => {
        expect(conclusionOf('# Report\n\nFound 3 flights under $900.\n\n| a | b |')).toBe('Found 3 flights under $900.');
        expect(conclusionOf('')).toBe('');
    });
});

describe('reportOf', () => {
    it('keeps every paragraph of the conclusion, not just the first (Discord, 0.4.506)', () => {
        const text = '# 结论\n\n判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。';
        expect(reportOf(text)).toBe('判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。');
        expect(reportOf('')).toBe('');
        expect(reportOf(null)).toBe('');
    });

    it('cuts a long reply at a paragraph boundary, else a sentence, with an ellipsis', () => {
        const para = (n: number) => `Paragraph ${n} ` + 'word '.repeat(60).trim() + '.';
        const long = [1, 2, 3, 4, 5, 6, 7, 8].map(para).join('\n\n');
        const r = reportOf(long, 1500);
        expect(r.length).toBeLessThanOrEqual(1500);
        expect(r.endsWith('\n\n…')).toBe(true);
        expect(r.startsWith('Paragraph 1 ')).toBe(true);
        expect(r).not.toContain('Paragraph 8');
        const oneBlock = 'This is a sentence. '.repeat(100).trim();
        const s = reportOf(oneBlock, 500);
        expect(s.length).toBeLessThanOrEqual(500);
        expect(s.endsWith('sentence. …')).toBe(true);
        expect(reportOf('x'.repeat(2000), 100)).toHaveLength(100);
    });
});

// ── the agent ───────────────────────────────────────────────────────────

interface Posted {
    id: string;
    threadId: string;
    text: string;
    meta: PersonalNoticeMeta;
    replyTo?: ChatMessageReplyTo;
}

function makeHost(over: Partial<PersonalHost> = {}) {
    const threads = new Map<string, Record<string, unknown>>([['main', { title: 'Alma' }]]);
    const posted: Posted[] = [];
    const turns: { threadId: string; text: string; source: string; metadata?: Record<string, unknown> }[] = [];
    const pushes: string[] = [];
    let generating = new Set<string>();
    let n = 0;
    const host: PersonalHost = {
        threadExists: id => threads.has(id),
        threadMetadata: id => threads.get(id) ?? null,
        threadModel: () => 'p:model',
        defaultModel: () => 'p:model',
        isGenerating: id => generating.has(id),
        postNotice: (threadId, text, meta, replyTo) => {
            if (generating.has(threadId)) return null;
            const id = `m${++n}`;
            posted.push({ id, threadId, text, meta, ...(replyTo ? { replyTo } : {}) });
            return id;
        },
        updateNoticeMeta: (id, meta) => {
            const p = posted.find(x => x.id === id);
            if (p) p.meta = meta;
        },
        createThread: (title, _model, metadata) => {
            const id = `t${++n}`;
            threads.set(id, { title, ...metadata });
            return id;
        },
        startTurn: async (threadId, _model, text, source, metadata) => {
            turns.push({ threadId, text, source, metadata });
        },
        messageText: () => 'Booked nothing; found 3 options.\n\nDetails…',
        pushPhone: (_t, title) => pushes.push(title),
        costOf: () => 0.5,
        smallText: async () => null,
        recentThreads: () => [],
        broadcast: () => {},
        ...over,
    };
    return {
        host,
        threads,
        posted,
        turns,
        pushes,
        setGenerating: (ids: string[]) => (generating = new Set(ids)),
    };
}

describe('PersonalAgent', () => {
    let dir: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'personal-'));
        vi.useFakeTimers({ toFake: ['setTimeout'] });
    });
    afterEach(() => {
        vi.useRealTimers();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    function setup(over: Partial<PersonalHost> = {}) {
        const h = makeHost(over);
        const agent = new PersonalAgent(dir);
        agent.attach(h.host);
        agent.setMainThread('main');
        return { agent, ...h };
    }

    it('keeps the main conversations it replaced, newest first, and drops the one made main again (Lifesign)', () => {
        const { agent, threads } = setup();
        threads.set('second', { title: 'Second' });
        threads.set('third', { title: 'Third' });
        expect(agent.pastMainThreads()).toEqual([]);
        agent.setMainThread('second');
        agent.setMainThread('second'); // the same one again: nothing replaced
        agent.setMainThread('third');
        expect(agent.pastMainThreads().map(p => [p.threadId, p.title])).toEqual([
            ['second', 'Second'],
            ['main', 'Alma'],
        ]);
        expect(agent.pastMainThreads()[0].until).toMatch(/^\d{4}-\d\d-\d\dT/);
        // Back to the first one: it leaves the past, the one it replaces joins it.
        agent.setMainThread('main');
        expect(agent.pastMainThreads().map(p => p.threadId)).toEqual(['third', 'second']);
        // The list survives a restart; a deleted conversation ('second' is not on this host) is left out.
        const h = makeHost();
        h.threads.set('third', { title: 'Third' });
        const third = new PersonalAgent(dir);
        third.attach(h.host);
        expect(third.pastMainThreads().map(p => p.threadId)).toEqual(['third']);
    });

    it('turns a message sent to the busy main conversation into its own run', async () => {
        const { agent, turns } = setup();
        const run = await agent.dispatchWhileBusy('main', '查一下明天的天气', '/snap/main-1.md');
        expect(run).not.toBeNull();
        expect(run!.kind).toBe('dispatch');
        expect(turns[0].threadId).toBe(run!.threadId);
        expect(turns[0].text).toContain('查一下明天的天气');
        expect(turns[0].text).toContain('/snap/main-1.md');
        expect(await agent.dispatchWhileBusy('other', 'x')).toBeNull();
    });

    it('hands an explicit dispatch the conversation as a file, not pasted text', async () => {
        const exported: { threadId: string; name: string }[] = [];
        const { agent, turns } = setup({
            conversationFile: (threadId, name) => {
                exported.push({ threadId, name });
                return `/snap/${name}.md`;
            },
        });
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights SFO→HND', sourceThreadId: 'main' });
        expect(exported).toEqual([{ threadId: 'main', name: `main-${run.id}` }]);
        expect(run.contextFile).toBe(`/snap/main-${run.id}.md`);
        expect(turns[0].text).toContain('Find flights SFO→HND');
        expect(turns[0].text).toContain(`/snap/main-${run.id}.md`);
        // Busy and follow-up dispatches bring their own file; no second export.
        await agent.dispatchWhileBusy('main', 'x', '/snap/busy.md');
        expect(exported).toHaveLength(1);
    });

    it('still dispatches when the conversation cannot be exported', async () => {
        const { agent, turns } = setup({
            conversationFile: () => {
                throw new Error('disk full');
            },
        });
        const run = await agent.dispatch({ task: 'Do it' });
        expect(run.contextFile).toBeUndefined();
        expect(turns[0].text).not.toMatch(/saved at/);
        expect(await agent.dispatchWhileBusy('main', '   ', '')).toBeNull();
    });

    it("wraps what Alma adds to a dispatched task in <system-reminder>, so the run's thread shows only the task as words (X: Xezn_w)", async () => {
        const { agent, turns } = setup();
        await agent.dispatch({ title: 'Flights', task: 'Find flights to Tokyo' });
        expect(turns[0].text).toMatch(/^Find flights to Tokyo\n\n<system-reminder>\nDispatched from the user's main conversation\.[^]*\n<\/system-reminder>$/);
        expect(turns[0].text.replace(/<system-reminder>[^]*?<\/system-reminder>/g, '').trim()).toBe('Find flights to Tokyo');
        await agent.dispatchWhileBusy('main', '查一下明天的天气', '/tmp/snap/main-9.md');
        const busy = turns[1].text;
        expect(busy.startsWith('查一下明天的天气\n\n<system-reminder>\n')).toBe(true);
        expect(busy).toContain('/tmp/snap/main-9.md');
        expect(busy.replace(/<system-reminder>[^]*?<\/system-reminder>/g, '').trim()).toBe('查一下明天的天气');
    });

    it('hands a busy dispatch the conversation as a file path, not pasted text', async () => {
        const { agent, turns } = setup();
        await agent.dispatchWhileBusy('main', '那这个呢', '/tmp/snap/main-1.md');
        expect(turns[0].text).toContain('/tmp/snap/main-1.md');
        await agent.dispatchWhileBusy('main', '还有这个', null);
        expect(turns[1].text).not.toMatch(/main conversation so far/i);
    });

    it('follows up on a stopped herdr chat with its own run, and stays quiet when it answered for the user', async () => {
        const { agent, posted, turns } = setup({ messageText: () => '(no output)' });
        const stop = {
            watch: { paneId: 'w1:p2', threadId: 'main', task: 'Fix the login timeout', workspace: 'alma', agent: 'claude', stops: 1, startedAt: 0 },
            status: 'done',
            lastReply: 'I found two places that set it. Should I change both?',
            question: null,
            prompt: null,
        };
        const run = await agent.herdrStopped(stop, '/tmp/snap/main-2.md');
        expect(run).not.toBeNull();
        expect(turns[0].text).toContain('Should I change both?');
        expect(turns[0].text).toContain('alma herdr send --pane w1:p2');
        expect(turns[0].text).toContain('/tmp/snap/main-2.md');
        // No dispatch note: the brief says what to do.
        expect(turns[0].text).not.toContain('Dispatched from');
        // The whole brief is Alma's, so the thread shows it as a system note (X: Xezn_w).
        expect(turns[0].text).toMatch(/^<system-reminder>\n[^]*\n<\/system-reminder>$/);
        agent.onThreadEvent('generation_completed', { threadId: run!.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(agent.getRun(run!.id)).toMatchObject({ status: 'done', summary: 'Nothing to report' });
        expect(posted).toHaveLength(0);
        // Another conversation's chats are not this agent's to answer.
        expect(await agent.herdrStopped({ ...stop, watch: { ...stop.watch, threadId: 'other' } })).toBeNull();
    });

    it('fails a run whose turn a content filter cut, or that stopped on a tool call, and says why (Discord: 南京最清纯)', async () => {
        const { agent, posted } = setup();
        const watch = { paneId: 'w1:p2', threadId: 'main', task: 'Fix it', workspace: 'alma', workspaceId: 'w1', agent: 'claude', stops: 1, startedAt: 0 };
        const run = await agent.herdrStopped({ watch, status: 'done', lastReply: 'Done.', question: null, prompt: null });
        agent.onThreadEvent('generation_completed', { threadId: run!.threadId!, source: 'dispatch', assistantMessageId: 'a1', turnEndReason: 'content_filter' });
        expect(agent.getRun(run!.id)).toMatchObject({ status: 'failed', error: expect.stringContaining('content filter') });
        expect(posted.at(-1)?.text).toMatch(/content filter/);
        const other = await agent.herdrStopped({ watch: { ...watch, paneId: 'w1:p3' }, status: 'done', lastReply: 'Done.', question: null, prompt: null });
        agent.onThreadEvent('generation_completed', { threadId: other!.threadId!, source: 'dispatch', turnEndReason: 'tool-calls' });
        expect(agent.getRun(other!.id)).toMatchObject({ status: 'failed', error: expect.stringContaining('tool call') });
    });

    it('a run that ended through AttemptCompletion is done though its last step says tool_calls (Discord: iamguantik)', async () => {
        const parts = [
            { type: 'text', text: 'Looking.' },
            { type: 'tool-Bash', state: 'output-available', input: {}, output: 'ok' },
            { type: 'tool-AttemptCompletion', state: 'output-available', input: { result: 'Found 3 flights under $400.' }, output: { result: 'Found 3 flights under $400.' } },
        ];
        expect(endedOnCompletion(parts)).toBe(true);
        expect(endedOnCompletion(parts.slice(0, 2))).toBe(false);
        expect(endedOnCompletion([parts[2], parts[1]])).toBe(false);
        expect(endedOnCompletion([{ type: 'tool-AttemptCompletion', input: {} }])).toBe(false);
        const { agent, posted } = setup({ messageText: () => 'Found 3 flights under $400.', endedOnCompletion: () => true });
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1', turnEndReason: 'tool_calls' });
        expect(agent.getRun(run.id)).toMatchObject({ status: 'done' });
        expect(posted.at(-1)?.text).toMatch(/Found 3 flights/);
    });

    it("names the herdr chat on a follow-up's messages, so the phone can open the chat itself", async () => {
        const { agent, posted } = setup();
        const watch = { paneId: 'w1:p2', threadId: 'main', task: 'Fix it', workspace: 'alma', workspaceId: 'w1', agent: 'claude', stops: 1, startedAt: 0 };
        const run = await agent.herdrStopped({ watch, status: 'done', lastReply: 'Done.', question: null, prompt: null });
        expect(run?.herdr).toEqual({ paneId: 'w1:p2', workspaceId: 'w1' });
        agent.onThreadEvent('generation_completed', { threadId: run!.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(posted.at(-1)?.meta).toMatchObject({ runId: run!.id, threadId: run!.threadId, herdrPaneId: 'w1:p2', herdrWorkspaceId: 'w1' });
        // A watch saved before the workspace id was kept still names its pane.
        const old = await agent.herdrStopped({
            watch: { ...watch, paneId: 'p9', workspaceId: undefined },
            status: 'done',
            lastReply: 'x',
            question: null,
            prompt: null,
        });
        expect(old?.herdr).toEqual({ paneId: 'p9' });
        // Ordinary work names no chat.
        const plain = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        agent.onThreadEvent('generation_completed', { threadId: plain.threadId!, source: 'dispatch', assistantMessageId: 'a2' });
        expect(posted.at(-1)?.meta.runId).toBe(plain.id);
        expect(posted.at(-1)?.meta).not.toHaveProperty('herdrPaneId');
    });

    it('looks at every stop of one follow in one thread, in the project the follow named (Discord: lioders)', async () => {
        const { agent, turns, threads } = setup({ messageText: () => '(no output)' });
        const watch = {
            paneId: 'w1:p2',
            threadId: 'main',
            task: 'Fix it',
            workspace: 'alma',
            workspaceId: 'w1',
            agent: 'claude',
            stops: 1,
            startedAt: Date.now() - 1_000,
            projectId: 'proj-1',
        };
        const stop = { watch, status: 'done', lastReply: 'Committed on a branch.', question: null, prompt: null };
        const first = await agent.herdrStopped(stop);
        expect(threads.get(first!.threadId!)).toMatchObject({ projectId: 'proj-1' });
        agent.onThreadEvent('generation_completed', { threadId: first!.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(agent.getRun(first!.id)?.status).toBe('done');
        const second = await agent.herdrStopped({ ...stop, watch: { ...watch, stops: 2 }, lastReply: 'Merged.' });
        expect(second?.id).toBe(first!.id);
        expect(second?.threadId).toBe(first!.threadId);
        expect(agent.getRun(first!.id)?.status).toBe('running');
        expect(turns.at(-1)).toMatchObject({ threadId: first!.threadId, source: 'dispatch' });
        expect(turns.at(-1)?.text).toContain('Merged.');
        expect(threads.size).toBe(2);
        // Another pane, or a follow begun after that thread, gets a thread of its own.
        const other = await agent.herdrStopped({ ...stop, watch: { ...watch, paneId: 'w1:p3' } });
        expect(other?.threadId).not.toBe(first!.threadId);
        const later = await agent.herdrStopped({ ...stop, watch: { ...watch, startedAt: Date.now() + 60_000 } });
        expect(later?.threadId).not.toBe(first!.threadId);
    });

    it('when no run can follow up, the "it stopped" message still names the chat', async () => {
        const { agent, posted } = setup({
            createThread: () => {
                throw new Error('db gone');
            },
        });
        const watch = { paneId: 'w1:p2', threadId: 'main', task: 'Fix it', workspace: 'alma', workspaceId: 'w1', agent: 'claude', stops: 1, startedAt: 0 };
        expect(await agent.herdrStopped({ watch, status: 'done', lastReply: 'x', question: null, prompt: null })).toBeNull();
        expect(posted.at(-1)?.meta).toMatchObject({ type: 'message', herdrPaneId: 'w1:p2', herdrWorkspaceId: 'w1' });
        expect(posted.at(-1)?.meta.runId).toBeUndefined();
    });

    it('reports a dispatched job back to the main conversation', async () => {
        const { agent, posted, turns, pushes } = setup();
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        expect(turns[0]).toMatchObject({ threadId: run.threadId, source: 'dispatch' });
        // Finished means finished as the user counts it, not a branch or an open PR.
        expect(turns[0].text).toContain('an open PR');
        agent.onThreadEvent('generation_completed', {
            threadId: run.threadId!,
            source: 'dispatch',
            assistantMessageId: 'a1',
            model: 'model',
            providerId: 'p',
            usage: { inputTokens: 10 },
        });
        expect(agent.getRun(run.id)).toMatchObject({ status: 'done', costUsd: 0.5, summary: 'Booked nothing; found 3 options.\n\nDetails…' });
        // The result is just a message: no link in the text, no buttons. Its
        // metadata names the run's thread, which a client may offer as a
        // quiet session link under it (the phone's session chip).
        expect(posted).toHaveLength(1);
        expect(posted[0].threadId).toBe('main');
        expect(posted[0].text).not.toContain('alma://thread/');
        expect(posted[0].meta).toMatchObject({ type: 'message', runId: run.id, status: 'done', threadId: run.threadId });
        expect(pushes).toHaveLength(1);
        expect(agent.spentToday()).toBe(0.5);
    });

    it('waits for a busy main conversation before posting', async () => {
        const { agent, posted, setGenerating } = setup();
        const run = await agent.dispatch({ task: 'x' });
        expect(posted).toHaveLength(0);
        setGenerating(['main']);
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(posted).toHaveLength(0);
        setGenerating([]);
        vi.advanceTimersByTime(4100);
        expect(posted.map(p => p.meta.type)).toEqual(['message']);
    });

    it('posts no progress card; a milestone is a short text, now and then', async () => {
        const { agent, posted, pushes } = setup();
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        await agent.gate('WebSearch', { query: 'SFO HND' }, { threadId: run.threadId, source: 'dispatch' });
        expect(posted).toHaveLength(0);
        expect(agent.getRun(run.id)!.steps).toBe(1);

        agent.reportProgress(run.threadId!, '找到 12 个航班，\n 在比最便宜的 5 个');
        expect(posted).toHaveLength(1);
        expect(posted[0].text).toBe('找到 12 个航班， 在比最便宜的 5 个');
        expect(posted[0].meta).toMatchObject({ type: 'message', runId: run.id });
        expect(pushes).toHaveLength(0);
        // Not again within a few minutes.
        agent.reportProgress(run.threadId!, '还在比');
        expect(posted).toHaveLength(1);
        expect(() => agent.reportProgress('main', 'x')).toThrow();
    });

    it('a milestone still queued when the run ends is dropped', async () => {
        const { agent, posted, setGenerating } = setup();
        const run = await agent.dispatch({ title: 'Draft', task: 'Write it' });
        setGenerating(['main']);
        agent.reportProgress(run.threadId!, 'Outline done');
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        setGenerating([]);
        vi.advanceTimersByTime(4100);
        expect(posted.map(p => p.meta.type)).toEqual(['message']);
        expect(() => agent.reportProgress(run.threadId!, 'late')).toThrow(/not a running background run/);
    });

    it('says the result as a text, in the language the user writes in; no words posts no placeholder', async () => {
        const { agent, posted, pushes } = setup({ messageText: () => '', recentUserText: () => '帮我看看机票' });
        const run = await agent.dispatch({ title: '机票', task: 'x' });
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch' });
        // Done with nothing to say: no "「机票」弄好了。" stand-in.
        expect(posted).toHaveLength(0);
        expect(agent.getRun(run.id)?.status).toBe('done');
        const failed = await agent.dispatch({ title: 'Hotel', task: 'y' });
        agent.onThreadEvent('generation_error', { threadId: failed.threadId!, error: 'rate limited' });
        expect(posted[0].text).toMatch(/^「Hotel」没弄成：rate limited/);
        expect(posted[0].text).not.toContain('**');
        expect(pushes).toEqual(['Alma']);
    });

    it('an app set to English says a failure in English even when the main chat holds Chinese (Discord: humorce)', async () => {
        const { agent, posted } = setup({ recentUserText: () => '帮我看看机票', uiLanguage: () => 'en' });
        const failed = await agent.dispatch({ title: '机票', task: 'y' });
        agent.onThreadEvent('generation_error', { threadId: failed.threadId!, error: 'No model configured' });
        expect(posted[0].text).toMatch(/^I couldn't finish “机票”: No model configured/);
    });

    it('a user-stopped run ends instead of staying running, silently', async () => {
        const { agent, posted } = setup();
        const run = await agent.dispatch({ title: 'Draft', task: 'Write it' });
        agent.onThreadEvent('generation_stopped', { threadId: run.threadId! });
        expect(agent.getRun(run.id)?.status).toBe('failed');
        expect(agent.getRun(run.id)?.error).toBe('Stopped');
        expect(posted).toHaveLength(0);
    });

    it('sends to a running job as a steer, and a finished one picks the job up again on its thread', async () => {
        const { agent, posted, turns, setGenerating } = setup();
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        await expect(agent.send({ runId: run.id, text: '  ' })).rejects.toMatchObject({ status: 400 });
        await expect(agent.send({ runId: 'nope', text: 'x' })).rejects.toMatchObject({ status: 404 });

        setGenerating([run.threadId!]);
        const steer = await agent.send({ runId: run.id.slice(0, 4), text: 'Only nonstop ones' });
        expect(steer.steered).toBe(true);
        expect(turns[1]).toMatchObject({ threadId: run.threadId, source: 'dispatch', metadata: { personalRunId: run.id } });
        expect(turns[1].text).toMatch(
            /^<system-reminder>\nFrom the user's main conversation, about the job you are on\.[^]*<\/system-reminder>\n\nOnly nonstop ones$/
        );
        expect(turns[1].text).toContain('Only nonstop ones');
        setGenerating([]);
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(agent.getRun(run.id)?.status).toBe('done');
        expect(posted).toHaveLength(1);

        const again = await agent.send({ runId: run.id, text: 'Now check hotels too', sourceThreadId: 'main' });
        expect(again.steered).toBe(false);
        expect(again.run).toMatchObject({ id: run.id, status: 'running', resumed: true });
        expect(again.run.completedAt).toBeUndefined();
        expect(again.run.summary).toBeUndefined();
        expect(turns[2].threadId).toBe(run.threadId);
        expect(turns[2].text).toMatch(
            /^Now check hotels too\n\n<system-reminder>\nSent from the user's main conversation about this job\.[^]*<\/system-reminder>$/
        );
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a2' });
        expect(agent.getRun(run.id)?.status).toBe('done');
        expect(posted).toHaveLength(2);
        expect(posted[1].meta).toMatchObject({ runId: run.id, status: 'done' });
        // One job, one run: nothing new was dispatched.
        expect(agent.listRuns(50).filter(r => r.kind === 'dispatch')).toHaveLength(1);
    });

    it('stops a job, or every running one, without posting anything back', async () => {
        const stopped: string[] = [];
        const { agent, posted, setGenerating } = setup({ stopGeneration: id => stopped.push(id) });
        const a = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        const b = await agent.dispatch({ title: 'Hotels', task: 'Find hotels' });
        setGenerating([a.threadId!]);
        expect(agent.stop({ runId: a.id }).stopped.map(r => r.id)).toEqual([a.id]);
        expect(stopped).toEqual([a.threadId]);
        expect(agent.getRun(a.id)).toMatchObject({ status: 'failed', error: 'Stopped' });
        // The abort's own event and a late completion change nothing.
        agent.onThreadEvent('generation_stopped', { threadId: a.threadId! });
        agent.onThreadEvent('generation_completed', { threadId: a.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(agent.getRun(a.id)?.status).toBe('failed');
        expect(() => agent.stop({ runId: a.id })).toThrow(/is not running \(it is failed\)/);
        setGenerating([]);
        expect(agent.stop({ all: true }).stopped.map(r => r.id)).toEqual([b.id]);
        expect(agent.stop({ all: true }).stopped).toEqual([]);
        expect(posted).toHaveLength(0);
    });

    describe('"on it" ack reaction', () => {
        function ackSetup(over: Partial<PersonalHost> = {}, reactions: Record<string, MessageReaction[]> = {}) {
            const acks: { messageId: string; emoji: string }[] = [];
            const order: string[] = [];
            const s = setup({
                ackMessage: (messageId, emoji) => {
                    const next = ackReactions(reactions[messageId], emoji);
                    if (!next) return false;
                    reactions[messageId] = next;
                    acks.push({ messageId, emoji });
                    order.push(`ack:${messageId}`);
                    return true;
                },
                startTurn: async (_threadId, _model, _text, source) => {
                    order.push(`turn:${source}`);
                },
                ...over,
            });
            return { ...s, acks, order, reactions };
        }

        it('acks the user message once, at the first tool call of their turn', () => {
            const { agent, acks, reactions } = ackSetup();
            agent.noteToolCall({ threadId: 'main', userMessageId: 'u1' });
            agent.noteToolCall({ threadId: 'main', userMessageId: 'u1' });
            agent.noteToolCall({ threadId: 'main', userMessageId: 'u1', source: undefined });
            expect(acks).toEqual([{ messageId: 'u1', emoji: '👀' }]);
            expect(reactions.u1).toEqual([expect.objectContaining({ emoji: '👀', by: 'assistant' })]);
        });

        it('leaves a text-only reply alone (no tool call, no ack)', () => {
            const { acks } = ackSetup();
            // A turn that only answers in text never reaches noteToolCall.
            expect(acks).toEqual([]);
        });

        it('never acks background, follow-up or check-in turns, other threads, or turns with no new user message', () => {
            const { agent, acks } = ackSetup();
            for (const source of ['cron', 'dispatch', 'routed', 'heartbeat', FOLLOWUP_SOURCE, 'background-resume', 'steering-followup']) {
                agent.noteToolCall({ threadId: 'main', userMessageId: `u-${source}`, source });
            }
            agent.noteToolCall({ threadId: 'other', userMessageId: 'u-other' });
            agent.noteToolCall({ threadId: 'main' });
            expect(acks).toEqual([]);
        });

        it('never overwrites, adds to or repeats a reaction already on the message', () => {
            const { agent, acks, reactions } = ackSetup(
                {},
                {
                    u1: [{ emoji: '🔥', reactedAt: 'x' }],
                    u2: [{ emoji: '👀', reactedAt: 'x' }],
                }
            );
            agent.noteToolCall({ threadId: 'main', userMessageId: 'u1' });
            agent.noteToolCall({ threadId: 'main', userMessageId: 'u2' });
            expect(acks).toEqual([]);
            expect(reactions.u1).toEqual([{ emoji: '🔥', reactedAt: 'x' }]);
            expect(reactions.u2).toEqual([{ emoji: '👀', reactedAt: 'x' }]);
        });

        it('uses the configured emoji, and none when it is turned off', () => {
            // Agents in one test share a state dir: the default first.
            const custom = ackSetup();
            expect(custom.agent.settings().ackReaction).toBe('👀');
            custom.agent.updateSettings({ ackReaction: '🫡' });
            custom.agent.noteToolCall({ threadId: 'main', userMessageId: 'u1' });
            expect(custom.acks).toEqual([{ messageId: 'u1', emoji: '🫡' }]);
            for (const off of [null, '', '  ']) {
                const s = ackSetup();
                s.agent.updateSettings({ ackReaction: off as string | null });
                expect(s.agent.settings().ackReaction).toBeNull();
                s.agent.noteToolCall({ threadId: 'main', userMessageId: 'u1' });
                expect(s.acks).toEqual([]);
            }
        });

        it('busy main conversation: work is acked before it is dispatched, chat is not', async () => {
            const work = ackSetup({ smallText: async () => 'WORK\n好嘞，我另外查' });
            const side = await work.agent.sideReplyFor('u1', '帮我查下明天天气', '');
            expect(side).toEqual({ reply: '好嘞，我另外查', work: true });
            await work.agent.dispatchWhileBusy('main', '帮我查下明天天气', null, 'u1');
            expect(work.order).toEqual(['ack:u1', 'turn:dispatch']);

            const chat = ackSetup({ smallText: async () => 'CHAT\n去睡会儿吧' });
            expect(await chat.agent.sideReplyFor('u2', '我好困', '')).toEqual({ reply: '去睡会儿吧', work: false });
            expect(chat.acks).toEqual([]);
        });

        it('busy main conversation: a run with nothing else to show for it says at once that it has the message', async () => {
            // The side reply's words when there are any.
            const worded = ackSetup({ smallText: async () => 'WORK\n好嘞，我另外查' });
            const side = await worded.agent.sideReplyFor('u1', '帮我查下明天天气', '');
            expect(worded.agent.busyDispatchWords('u1', '帮我查下明天天气', side)).toBe('好嘞，我另外查');

            // No words, but the ack landed: the 👀 shows it was taken.
            const acked = ackSetup({ smallText: async () => null });
            expect(await acked.agent.sideReplyFor('u1', '帮我查下明天天气', '')).toBeNull();
            expect(acked.agent.acked('u1')).toBe(true);
            expect(acked.agent.busyDispatchWords('u1', '帮我查下明天天气', null)).toBeNull();

            // No words and the ack is off: never silence until the run is done.
            const quiet = ackSetup({ smallText: async () => null });
            quiet.agent.updateSettings({ ackReaction: null });
            expect(await quiet.agent.sideReplyFor('u1', 'https://x.com/a/status/1', '')).toBeNull();
            expect(quiet.acks).toEqual([]);
            expect(quiet.agent.acked('u1')).toBe(false);
            expect(quiet.agent.busyDispatchWords('u1', '帮我查下明天天气', null)).toContain('后台任务');
            expect(quiet.agent.busyDispatchWords('u1', 'check the weather', null)).toMatch(/separately/);

            // An ack that did not land (the message already had it) is no ack of ours.
            const failed = ackSetup({ smallText: async () => null }, { u1: [{ emoji: '👀', reactedAt: 'x' }] });
            await failed.agent.sideReplyFor('u1', 'x', '');
            expect(failed.agent.acked('u1')).toBe(false);
        });
    });

    it('answers a message sent while busy on the side, and says when it is work', async () => {
        let asked = { system: '', prompt: '' };
        const chat = setup({
            smallText: async (system: string, prompt: string) => {
                asked = { system, prompt };
                return 'CHAT\n才两个多小时？等这个跑完你先去眯一会儿';
            },
        });
        expect(await chat.agent.sideReply('我好困呀，我只睡了两个多小时', 'assistant: 要不要我等它跑完一起看？\nuser: 好')).toEqual({
            reply: '才两个多小时？等这个跑完你先去眯一会儿',
            work: false,
        });
        expect(asked.prompt).toContain('user: 好');
        expect(asked.prompt).toMatch(/我好困呀/);
        const work = setup({ smallText: async () => 'WORK\n好嘞，我另外查，查完跟你说' });
        expect(await work.agent.sideReply('帮我查下明天天气', '')).toEqual({ reply: '好嘞，我另外查，查完跟你说', work: true });
        // Discord: xsw — "可以" started the turn, "提个 issue。" 8 s later asks for the same thing:
        // SAME, so the turn in progress takes it and nothing runs it a second time.
        let sameAsked = { system: '', prompt: '' };
        const same = setup({
            smallText: async (system: string, prompt: string) => {
                sameAsked = { system, prompt };
                return 'SAME\n在提了';
            },
        });
        expect(await same.agent.sideReply('提个 issue。', 'assistant: 要不要我提个 issue？\nuser: 可以')).toEqual({ reply: '在提了', work: false, same: true });
        expect(sameAsked.system).toMatch(/CHAT, WORK or SAME/);
        expect(await setup().agent.sideReply('x', '')).toBeNull();
        expect(await setup({ smallText: async () => 'Sure! Here is a plan' }).agent.sideReply('x', '')).toBeNull();
        // The tool model failing, the main conversation's model answers.
        const models: (string | undefined)[] = [];
        const backup = setup({
            threadModel: () => 'main:model',
            smallText: async (_s: string, _p: string, model?: string) => {
                models.push(model);
                return model ? 'WORK\n有可能，我看下 TestFlight 那边' : null;
            },
        });
        expect(await backup.agent.sideReply('是不是没上传啊？', '')).toEqual({ reply: '有可能，我看下 TestFlight 那边', work: true });
        expect(models).toEqual([undefined, 'main:model']);
    });

    it('keeps its word: a reply that promises work gets a follow-up turn', async () => {
        const { agent, turns } = setup({ smallText: async () => 'YES', messageText: () => '好，我去查一下' });
        expect(await agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a1' })).toBe(true);
        expect(turns.at(-1)).toMatchObject({ threadId: 'main', text: FOLLOWUP_TEXT, source: FOLLOWUP_SOURCE, metadata: { personalNudge: true } });
        // Never a follow-up of a follow-up, nor of a background turn or another thread.
        expect(await agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a2', source: FOLLOWUP_SOURCE })).toBe(false);
        expect(await agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a2', source: 'cron' })).toBe(false);
        expect(await agent.maybeFollowUp({ threadId: 'other', assistantMessageId: 'a2' })).toBe(false);
    });

    it('does not follow up a promise kept by dispatching, a plain reply, or while the user talks', async () => {
        const no = setup({ smallText: async () => 'NO' });
        expect(await no.agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a1' })).toBe(false);
        const busy = setup({ smallText: async () => 'YES' });
        busy.setGenerating(['main']);
        expect(await busy.agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a1' })).toBe(false);
        busy.setGenerating([]);
        await busy.agent.dispatch({ task: 'the work' });
        expect(await busy.agent.maybeFollowUp({ threadId: 'main', assistantMessageId: 'a1' })).toBe(false);
        expect(busy.turns.every(t => t.source === 'dispatch')).toBe(true);
    });

    it('keeps one check-in routine for the main conversation while proactive is on', () => {
        const { agent } = setup();
        const jobs: { id: string; enabled: boolean; payload: Record<string, unknown> }[] = [];
        let n = 0;
        const cron = {
            listJobs: () => jobs.map(j => ({ ...j })),
            addJob: (o: { payload: Record<string, unknown>; enabled: boolean; schedule: string; executionMode: string }) => {
                const j = { id: `j${++n}`, enabled: o.enabled, payload: { ...o.payload }, schedule: o.schedule, mode: o.executionMode };
                jobs.push(j);
                return j;
            },
            updateJob: (id: string, patch: { payload: Record<string, unknown> }) => {
                const j = jobs.find(x => x.id === id)!;
                j.payload = { ...j.payload, ...patch.payload };
            },
            removeJob: (id: string) => {
                const i = jobs.findIndex(x => x.id === id);
                if (i >= 0) jobs.splice(i, 1);
                return i >= 0;
            },
        };
        agent.attachCron(cron);
        expect(jobs).toHaveLength(1);
        expect(jobs[0]).toMatchObject({ schedule: CHECK_IN_SCHEDULE, mode: 'main', payload: { threadId: 'main', personalCheckIn: true } });
        expect(String(jobs[0].payload.systemEvent)).toContain('(no output)');
        agent.attachCron(cron);
        expect(jobs).toHaveLength(1);

        // The text of an older version is brought up to date; the user's own stays.
        jobs[0].payload.systemEvent = CHECK_IN_PROMPT_BEFORE;
        agent.syncCheckIn();
        expect(jobs[0].payload).toMatchObject({ systemEvent: CHECK_IN_PROMPT, threadId: 'main', personalCheckIn: true });
        expect(CHECK_IN_PROMPT_BEFORE).not.toBe(CHECK_IN_PROMPT);
        jobs[0].payload.systemEvent = 'Only tell me about the weather.';
        agent.syncCheckIn();
        expect(jobs[0].payload.systemEvent).toBe('Only tell me about the weather.');

        agent.updateSettings({ proactive: false });
        expect(jobs).toHaveLength(0);
        agent.updateSettings({ proactive: true });
        expect(jobs).toHaveLength(1);

        // Deleted by the user from Routines: she stops texting first.
        jobs.length = 0;
        agent.syncCheckIn();
        expect(jobs).toHaveLength(0);
        expect(agent.settings().proactive).toBe(false);
    });

    it('keeps the check-in routine through a cron service in another process, one sync at a time', async () => {
        const { agent } = setup();
        const jobs: { id: string; enabled: boolean; payload: Record<string, unknown> }[] = [];
        const calls: string[] = [];
        let n = 0;
        // setTimeout is faked in this suite: each answer arrives a microtask later.
        const later = <T>(v: () => T) => Promise.resolve().then(v);
        const cron = {
            listJobs: () => (calls.push('list'), later(() => jobs.map(j => ({ ...j })))),
            addJob: (o: { payload: { systemEvent: string; threadId: string; personalCheckIn: boolean }; enabled: boolean }) => {
                calls.push('add');
                return later(() => {
                    const j = { id: `j${++n}`, enabled: o.enabled, payload: { ...o.payload } };
                    jobs.push(j);
                    return j;
                });
            },
            updateJob: (id: string, patch: { payload: { threadId?: string; systemEvent?: string } }) => {
                calls.push('update');
                return later(() => {
                    const j = jobs.find(x => x.id === id)!;
                    j.payload = { ...j.payload, ...patch.payload };
                    return j;
                });
            },
            removeJob: (id: string) => {
                calls.push('remove');
                return later(() => {
                    const i = jobs.findIndex(x => x.id === id);
                    if (i >= 0) jobs.splice(i, 1);
                    return i >= 0;
                });
            },
        };
        await agent.attachCronAsync(cron);
        expect(jobs).toHaveLength(1);
        expect(jobs[0].payload).toMatchObject({ threadId: 'main', personalCheckIn: true });

        agent.updateSettings({ proactive: false });
        await agent.attachCronAsync(cron);
        expect(jobs).toHaveLength(0);

        // Two syncs in a row run in order: never two adds from one stale list.
        calls.length = 0;
        agent.updateSettings({ proactive: true });
        agent.updateSettings({ proactive: true });
        await agent.attachCronAsync(cron);
        expect(jobs).toHaveLength(1);
        expect(calls).toEqual(['list', 'add', 'list', 'list']);

        // A failing call is logged, and the next sync still runs.
        const broken = { ...cron, listJobs: () => Promise.reject(new Error('down')) };
        await agent.attachCronAsync(broken);
        jobs.length = 0;
        await agent.attachCronAsync(cron);
        expect(agent.settings().proactive).toBe(false);
    });

    it('routes Mac notifications only when switched on, and drops the ignored ones from the list', async () => {
        const { agent, posted } = setup();
        const batch = { bundleId: 'com.tinyspeck.slackmacgap', app: 'Slack', subject: 'Slack: 2 notifications', text: 'Amy: lunch?\nBob: deploy is red' };
        await agent.onNotifications(batch);
        expect(agent.listRuns(10)).toHaveLength(0);

        agent.updateSettings({ routing: { ...agent.settings().routing, notifications: true } });
        // No model: the fallback ignores notifications (the user already saw them on the Mac).
        await agent.onNotifications(batch);
        expect(agent.listRuns(10)).toHaveLength(0);
        expect(posted).toHaveLength(0);
    });

    it('a notification that needs the user is noted under the app name', async () => {
        const decision = '{"action":"notify","interrupt":true,"summary":"Deploy on main is red","reason":"needs action"}';
        const { agent, posted, pushes } = setup({ smallText: async () => decision });
        agent.updateSettings({ routing: { ...agent.settings().routing, notifications: true } });
        await agent.onNotifications({ bundleId: 'com.github.GitHubClient', app: 'GitHub', subject: 'CI failed', text: 'main: build failed' });
        expect(agent.listRuns(5)[0]).toMatchObject({ kind: 'inbound', title: 'CI failed' });
        expect(posted[0].text).toContain('Deploy on main is red');
        expect(pushes[0]).toContain('GitHub');
        expect(agent.overview().notifications).toEqual({ status: 'off', apps: [] });
    });

    it('gates only background turns', async () => {
        const { agent } = setup();
        const send = { command: 'alma telegram send 1 "hi"' };
        expect(await agent.gate('Bash', send, { threadId: 'main', source: undefined })).toBeNull();
        const run = await agent.dispatch({ task: 'x' });
        const held = await agent.gate('Bash', send, { threadId: run.threadId, source: 'dispatch' });
        expect(held).toMatch(/Held for the user's approval/);
        expect(await agent.gate('Bash', { command: 'ls' }, { threadId: run.threadId, source: 'dispatch' })).toBeNull();
    });

    it('sends coding work from the main conversation and its runs to herdr', async () => {
        const { agent } = setup();
        for (const command of ['./gradlew assembleRelease', 'git commit -am "x"', 'gh release create v1 a.apk']) {
            expect(await agent.gate('Bash', { command }, { threadId: 'main', source: undefined }), command).toMatch(/goes to herdr[\s\S]*alma herdr new/);
        }
        for (const command of ['git log -5', 'git diff', 'rg foo', 'ls', 'cat x', 'alma herdr new --workspace w "git commit it"']) {
            expect(await agent.gate('Bash', { command }, { threadId: 'main', source: undefined }), command).toBeNull();
        }
        const run = await agent.dispatch({ task: 'x' });
        expect(await agent.gate('Bash', { command: 'git push' }, { threadId: run.threadId, source: 'dispatch' })).toMatch(/goes to herdr/);
        // The user said "you do it": one command, marked.
        expect(await agent.gate('Bash', { command: 'ALMA_USER_SAID_DIRECT=1 git push' }, { threadId: 'main', source: undefined })).toBeNull();
        // Other threads and the user's own routines are not the personal agent's.
        expect(await agent.gate('Bash', { command: 'git push' }, { threadId: 'elsewhere', source: undefined })).toBeNull();
        expect(await agent.gate('Bash', { command: 'git push' }, { threadId: 'elsewhere', source: 'cron' })).toBeNull();
    });

    it('lets coding work through when herdr is not available', async () => {
        const { agent } = setup({ herdrAvailable: () => false });
        expect(await agent.gate('Bash', { command: 'git commit -am "x"' }, { threadId: 'main', source: undefined })).toBeNull();
        expect(agent.contextFor('main', undefined)).not.toMatch(/Coding work always goes to herdr/);
    });

    it('holds, then resumes on approval and allows the step once', async () => {
        const { agent, posted, turns } = setup();
        const run = await agent.dispatch({ task: 'Text Amy' });
        const send = { command: 'alma telegram send 1 "hi"' };
        await agent.gate('Bash', send, { threadId: run.threadId, source: 'dispatch' });
        const [approval] = agent.pendingApprovals();
        expect(posted.find(p => p.meta.type === 'approval')?.meta.approvalId).toBe(approval.id);
        // The model stops; the run is waiting, not done.
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch' });
        expect(agent.getRun(run.id)?.status).toBe('waiting');
        // Same request again is not a second card.
        await agent.gate('Bash', send, { threadId: run.threadId, source: 'dispatch' });
        expect(posted.filter(p => p.meta.type === 'approval')).toHaveLength(1);

        await agent.decideApproval(approval.id, true);
        expect(posted.find(p => p.meta.type === 'approval')?.meta.status).toBe('approved');
        expect(turns.at(-1)).toMatchObject({ threadId: run.threadId, source: 'dispatch' });
        expect(await agent.gate('Bash', send, { threadId: run.threadId, source: 'dispatch' })).toBeNull();
        expect(await agent.gate('Bash', send, { threadId: run.threadId, source: 'dispatch' })).toMatch(/Held/);
    });

    describe('approval card', () => {
        // A PR body in a heredoc, carrying its own fence: the card used to
        // paste it whole into a ```text block — a screen tall, and the inner
        // ``` closed the outer fence early.
        const script = [
            "cd /tmp/alma-wt && cat > /tmp/pr-body.md <<'EOF'",
            '## 问题',
            '',
            '```',
            'No Picture yet',
            '```',
            '',
            '- '.repeat(300),
            'EOF',
            'gh issue comment 42 --body-file /tmp/pr-body.md',
        ].join('\n');

        it('says in one line what is held and keeps the whole call in the metadata', async () => {
            const { agent, posted } = setup();
            const run = await agent.dispatch({ task: 'Open the PR' });
            await agent.gate('Bash', { command: script, description: 'Open PR' }, { threadId: run.threadId, source: 'dispatch' });
            const card = posted.find(p => p.meta.type === 'approval')!;
            expect(card.text).not.toContain('```');
            expect(card.text).not.toContain('No Picture yet');
            expect(card.text.split('\n\n')[1]).toBe('Open PR');
            expect(card.text.split('\n').length).toBeLessThanOrEqual(5);
            expect(card.meta.action).toContain('No Picture yet');
            expect(card.meta.action!.startsWith('Open PR: cd /tmp/alma-wt')).toBe(true);

            const [approval] = agent.pendingApprovals();
            await agent.decideApproval(approval.id, false);
            expect(card.meta).toMatchObject({ status: 'denied', action: approval.action });
        });

        it('falls back to the first line of the command, clipped', async () => {
            const { agent, posted } = setup();
            const run = await agent.dispatch({ task: 'Open the PR' });
            const long = `alma telegram send 1 "${'很长的消息'.repeat(80)}"\nsecond line`;
            await agent.gate('Bash', { command: long }, { threadId: run.threadId, source: 'dispatch' });
            const summary = posted.find(p => p.meta.type === 'approval')!.text.split('\n\n')[1];
            expect(summary.startsWith('alma telegram send 1 "很长的消息')).toBe(true);
            expect(summary.length).toBeLessThanOrEqual(140);
            expect(summary).not.toContain('second line');
        });
    });

    it('summarizeToolCall: description, else the first non-empty line, one line', () => {
        expect(summarizeToolCall('Bash', { command: script(), description: '  Open\n PR  ' })).toBe('Open PR');
        expect(summarizeToolCall('Bash', { command: '\n  git push   origin main\nmore' })).toBe('git push origin main');
        expect(summarizeToolCall('Bash', { command: 'x'.repeat(500) })).toHaveLength(140);
        expect(summarizeToolCall('Send', { to: 'a', text: 'hi\nthere' })).toBe('Send {"to":"a","text":"hi\\nthere"}');
        function script() {
            return "cat <<'EOF'\n```\nEOF";
        }
    });

    it('escapeMarkdown keeps a summary one plain line', () => {
        expect(escapeMarkdown('run `ls` *now* [x](y) <b>')).toBe('run \\`ls\\` \\*now\\* \\[x\\](y) \\<b\\>');
        expect(escapeMarkdown('# not a heading')).toBe('\\# not a heading');
        expect(escapeMarkdown('- not a list')).toBe('\\- not a list');
        expect(escapeMarkdown('1. not a list')).toBe('1\\. not a list');
        expect(escapeMarkdown('Open PR: a-b.c')).toBe('Open PR: a-b.c');
    });

    it('a background run cannot approve itself', async () => {
        const { agent } = setup();
        const run = await agent.dispatch({ task: 'x' });
        expect(await agent.gate('Bash', { command: 'alma personal approve abc' }, { threadId: run.threadId, source: 'dispatch' })).toMatch(/only the user/);
    });

    it('never-rules block outright', async () => {
        const { agent } = setup();
        agent.updateSettings({ permissions: { ...DEFAULT_PERSONAL_SETTINGS.permissions, files: 'never' } });
        expect(await agent.gate('Write', { file_path: '/x' }, { threadId: 'any', source: 'cron' })).toMatch(/Blocked by the user's rules/);
    });

    it('stops background work at the daily budget', async () => {
        const { agent, posted } = setup({ costOf: () => 6 });
        const run = await agent.dispatch({ task: 'x' });
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', model: 'm', usage: { inputTokens: 1 } });
        expect(await agent.gate('Read', {}, { threadId: run.threadId, source: 'dispatch' })).toMatch(/daily budget/);
        await expect(agent.dispatch({ task: 'y' })).rejects.toThrow(/budget/);
        const obs = agent.cronObserver();
        expect(obs.beforeRun({ id: 'j', name: 'Daily brief' })).toMatch(/budget/);
        obs.onRunEnd({ id: 'j', name: 'Daily brief' }, 'r1', null, '[Skipped] Daily background budget');
        expect(agent.listRuns(5)[0]).toMatchObject({ kind: 'routine', status: 'skipped' });
        expect(posted.some(p => p.text.includes('background budget is used up'))).toBe(true);
    });

    it('reports routines, but not empty ones or ones in the main conversation', () => {
        const { agent, posted } = setup();
        const obs = agent.cronObserver();
        obs.onRunStart({ id: 'j', name: 'News' }, 'r1', 'c1');
        obs.onRunEnd({ id: 'j', name: 'News' }, 'r1', 'Three things happened today.', null, 'c1');
        obs.onRunStart({ id: 'j', name: 'News' }, 'r2', 'c2');
        obs.onRunEnd({ id: 'j', name: 'News' }, 'r2', '(no output)', null, 'c2');
        obs.onRunStart({ id: 'k', name: 'Check-in' }, 'r3', 'main');
        obs.onRunEnd({ id: 'k', name: 'Check-in' }, 'r3', 'Hi!', null, 'main');
        expect(posted.map(p => p.text)).toEqual([expect.stringContaining('Three things happened today.')]);
        expect(agent.listRuns(10).map(r => r.status)).toEqual(['done', 'done', 'done']);
    });

    it('posts a long report whole, marked with its routine, and keeps only the short summary on the run (Discord: Taichi94)', async () => {
        const long = Array.from({ length: 40 }, (_, i) => `第 ${i + 1} 段：${'今天的进展记录。'.repeat(8)}`).join('\n\n');
        expect(long.length).toBeGreaterThan(1500);
        const { agent, posted } = setup({ messageText: () => long });
        const obs = agent.cronObserver();
        obs.onRunStart({ id: 'j', name: 'Daily' }, 'r1', 'c1');
        obs.onRunEnd({ id: 'j', name: 'Daily' }, 'r1', long, null, 'c1');
        expect(posted).toHaveLength(1);
        expect(posted[0].text).toBe(long);
        expect(posted[0].meta).toMatchObject({ type: 'message', kind: 'routine', jobId: 'j', title: 'Daily', threadId: 'c1' });
        expect(agent.listRuns(1)[0].summary!.length).toBeLessThanOrEqual(1500);

        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
        expect(posted).toHaveLength(2);
        expect(posted[1].text).toBe(long);
        expect(posted[1].meta.jobId).toBeUndefined();
        expect(agent.getRun(run.id)!.summary!.length).toBeLessThanOrEqual(1500);
    });

    it.each([
        ['Your landlord wrote about the rent.', 'Your landlord wrote about the rent.'],
        ['nothing to report', null],
        [null, '3 new mails: landlord, newsletter, bank.'],
    ])('tells a routine run via the agent in its words, or not at all, even with Report results off (Discord: Aice): %j', async (said, want) => {
        const asked: string[] = [];
        const { agent, posted } = setup({
            smallText: async (_s, prompt) => {
                asked.push(prompt);
                return said;
            },
        });
        agent.updateSettings({ reportResults: false });
        const obs = agent.cronObserver();
        const job = { id: 'j', name: 'Mail check', payload: { agentTurn: 'Check my mail', viaAgent: true } };
        obs.onRunStart(job, 'r1', 'c1');
        obs.onRunEnd(job, 'r1', '3 new mails: landlord, newsletter, bank.', null, 'c1');
        await vi.waitFor(() => expect(agent.listRuns(1)[0].status).toBe('done'));
        expect(asked[0]).toContain('Check my mail');
        expect(posted.map(p => p.text)).toEqual(want ? [want] : []);
        expect(agent.listRuns(1)[0].summary).toBe(want ? '3 new mails: landlord, newsletter, bank.' : 'Nothing to report');

        // Without the flag, Report results off keeps it quiet and asks no one.
        obs.onRunEnd({ id: 'k', name: 'News' }, 'r2', 'Three things happened.', null, 'c2');
        expect(asked).toHaveLength(1);
        expect(posted).toHaveLength(want ? 1 : 0);
    });

    it.each([null, '', '   \n ', '（无输出）', '(无输出)', '"(no output)"', 'Checked the PR, nothing new.\n\n(无输出)'])(
        'posts nothing when a dispatch run ends with no words: %j',
        async text => {
            const { agent, posted } = setup({ messageText: () => text });
            const run = await agent.dispatch({ title: 'herdr · alma', task: 'Watch the chat' });
            agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
            expect(posted).toHaveLength(0);
            expect(agent.getRun(run.id)).toMatchObject({ status: 'done', summary: 'Nothing to report' });
        }
    );

    it('still reports a dispatch run that failed', async () => {
        const { agent, posted } = setup({ messageText: () => '' });
        const run = await agent.dispatch({ title: 'Flights', task: 'Find flights' });
        agent.onThreadEvent('generation_error', { threadId: run.threadId!, source: 'dispatch', error: 'Provider returned 529' });
        expect(posted).toHaveLength(1);
        expect(posted[0].text).toContain('Provider returned 529');
        expect(agent.getRun(run.id)?.status).toBe('failed');
    });

    it('posts nothing for a routine with no words, but still reports one that failed', () => {
        const { agent, posted } = setup();
        const obs = agent.cronObserver();
        for (const [i, result] of ([null, '', '  ', '（无输出）', '(出力なし)'] as const).entries()) {
            obs.onRunStart({ id: 'j', name: 'Slack 相关消息巡检' }, `q${i}`, `c${i}`);
            obs.onRunEnd({ id: 'j', name: 'Slack 相关消息巡检' }, `q${i}`, result, null, `c${i}`);
        }
        expect(posted).toHaveLength(0);
        obs.onRunStart({ id: 'j', name: 'Slack 相关消息巡检' }, 'qf', 'cf');
        obs.onRunEnd({ id: 'j', name: 'Slack 相关消息巡检' }, 'qf', null, 'Generation completed without a text result', 'cf');
        expect(posted).toHaveLength(1);
        expect(posted[0].text).toContain('Generation completed without a text result');
        expect(agent.listRuns(10)[0].status).toBe('failed');
    });

    it('routes an inbound message and keeps the conversation in one thread', async () => {
        const decision = '{"action":"new_thread","title":"Dinner with Amy","interrupt":true,"summary":"Amy asks about dinner","reason":"personal"}';
        const { agent, turns, posted, pushes } = setup({ smallText: async () => decision });
        const first = await agent.inbound({ source: 'email', from: 'amy@x.com', subject: 'Dinner?', text: 'Free tonight?' });
        expect(first.decision.action).toBe('new_thread');
        expect(turns[0].source).toBe('routed');
        expect(posted[0].text).toContain('Amy asks about dinner');
        expect(pushes).toHaveLength(1);
        const second = await agent.inbound({ source: 'email', from: 'amy@x.com', subject: 'Re: Dinner?', text: '7pm?' });
        expect(second.decision.action).toBe('existing_thread');
        expect(second.run.threadId).toBe(first.run.threadId);
    });

    it("reports an inbound run's whole conclusion, so a blocked run reads as blocked", async () => {
        const decision = '{"action":"new_thread","title":"Ship it","interrupt":true,"summary":"Ship request","reason":"work"}';
        const reply = 'Verdict: doable.\n\nBlocked: the project directory is missing, nothing dispatched.\n\nI need the project directory from you.';
        const { agent, posted } = setup({ smallText: async () => decision, messageText: () => reply });
        const { run } = await agent.inbound({ source: 'email', from: 'a@x.com', subject: 'Ship', text: 'Ship it' });
        agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'routed', assistantMessageId: 'a1', model: 'm', providerId: 'p' });
        expect(agent.getRun(run.id)?.summary).toBe(reply);
        const report = posted.find(p => p.meta.runId === run.id && p.meta.status === 'done');
        expect(report?.text).toBe(reply);
        expect(report?.meta.threadId).toBe(run.threadId);
    });

    it('ignores noise quietly', async () => {
        const { agent, posted } = setup({ smallText: async () => '{"action":"ignore","interrupt":false,"summary":"newsletter","reason":"marketing"}' });
        const { run } = await agent.inbound({ source: 'email', from: 'deals@shop.com', subject: 'Sale', text: '50% off' });
        expect(run.status).toBe('done');
        expect(posted).toHaveLength(0);
    });

    it('tells the main conversation its role, and background runs their rules', async () => {
        const { agent } = setup();
        expect(agent.contextFor('main', undefined)).toMatch(/alma personal dispatch/);
        expect(agent.contextFor('main', undefined)).toMatch(/Text like a person/);
        expect(agent.contextFor('main', FOLLOWUP_SOURCE)).toMatch(/Text like a person/);
        expect(agent.contextFor('main', 'cron')).toMatch(/Background run rules/);
        expect(agent.contextFor('other', undefined)).toBeNull();
        const run = await agent.dispatch({ task: 'x' });
        expect(agent.contextFor(run.threadId!, 'background-resume')).toMatch(/Background run rules/);
        expect(agent.ownsNotification(run.threadId!)).toBe(true);
        expect(agent.ownsNotification('main')).toBe(false);
    });

    it('ends at launch a run a restart cut off, whatever its age; one a turn still carries stays (SongRenShuo)', async () => {
        const { agent } = setup();
        const dead = await agent.dispatch({ task: 'dead' });
        const live = await agent.dispatch({ task: 'live' });
        expect(agent.listRuns(5).filter(r => r.status === 'running')).toHaveLength(2);
        const again = new PersonalAgent(dir);
        again.attach(makeHost({ isGenerating: id => id === live.threadId }).host);
        const runs = new Map(again.listRuns(5).map(r => [r.id, r]));
        expect(runs.get(dead.id)?.status).toBe('failed');
        expect(runs.get(dead.id)?.error).toBe('Interrupted (Alma quit while it ran)');
        expect(runs.get(live.id)?.status).toBe('running');
    });

    it('preserves a run claimed by startup recovery until completion or recovery abort', async () => {
        const { agent } = setup();
        const rec = await agent.dispatch({ task: 'recover me' });
        const aborted = await agent.dispatch({ task: 'abort me' });
        const dead = await agent.dispatch({ task: 'dead' });
        const recovering = new Set([rec.threadId!, aborted.threadId!]);
        const again = new PersonalAgent(dir);
        const { host, posted } = makeHost({
            isGenerating: () => false,
            isRecovering: id => recovering.has(id),
            threadMetadata: id => (id === rec.threadId || id === aborted.threadId ? { personalRun: {} } : null),
            messageText: () => 'Recovered result ready.',
        });
        again.attach(host);
        expect(again.getRun(rec.id)?.status).toBe('running');
        expect(again.getRun(aborted.id)?.status).toBe('running');
        expect(again.getRun(dead.id)?.status).toBe('failed');

        again.onThreadEvent('generation_completed', { threadId: rec.threadId!, source: 'recovery', assistantMessageId: 'a1' });
        expect(again.getRun(rec.id)?.status).toBe('done');
        expect(posted.some(p => p.text.includes('Recovered result ready.'))).toBe(true);

        recovering.delete(aborted.threadId!);
        again.onRecoveryAborted(aborted.threadId!);
        expect(again.getRun(aborted.id)?.status).toBe('failed');
        expect(again.getRun(aborted.id)?.error).toBe('Interrupted (Alma quit while it ran)');
    });

    it('keeps its state across restarts', async () => {
        const { agent } = setup();
        await agent.dispatch({ task: 'x' });
        const again = new PersonalAgent(dir);
        again.attach(makeHost().host);
        expect(again.listRuns(5)).toHaveLength(1);
        expect(again.settings().threadId).toBe('main');
    });

    // ── replies quote what the user asked (replyTarget.ts) ──────────────

    it('asks the host to read out replies to the user in the main conversation only', async () => {
        const voiced: string[] = [];
        const { agent } = setup({ voiceReply: (threadId, messageId) => voiced.push(`${threadId}/${messageId}`) });
        agent.onThreadEvent('generation_completed', { threadId: 'main', assistantMessageId: 'a1' });
        agent.onThreadEvent('generation_completed', { threadId: 'main', source: 'steering-followup', assistantMessageId: 'a2' });
        // A routine or a dispatched job's turn, another thread: not a reply to the user.
        agent.onThreadEvent('generation_completed', { threadId: 'main', source: 'cron', assistantMessageId: 'a3' });
        agent.onThreadEvent('generation_completed', { threadId: 'other', assistantMessageId: 'a4' });
        agent.onThreadEvent('generation_completed', { threadId: 'main' });
        expect(voiced).toEqual(['main/a1', 'main/a2']);
    });

    describe('replyTo', () => {
        const user = (id: string, text: string, metadata: Record<string, unknown> = {}): PathRow => ({
            id,
            message: { role: 'user', parts: [{ type: 'text', text }] },
            metadata,
        });
        const bot = (id: string, text = 'ok'): PathRow => ({ id, message: { role: 'assistant', parts: [{ type: 'text', text }] } });

        /** A host whose main conversation is `path`, answering replyTarget/setReplyTo like the server. */
        function withPath(path: PathRow[], over: Partial<PersonalHost> = {}) {
            const tagged: { messageId: string; replyTo: ChatMessageReplyTo }[] = [];
            const h = setup({
                replyTarget: (threadId, opts) => (threadId === 'main' ? pickReplyTarget(path, threadId, opts) : null),
                setReplyTo: (messageId, replyTo) => tagged.push({ messageId, replyTo }),
                ...over,
            });
            return { ...h, tagged, path };
        }

        it('a dispatched job’s result, milestone and approval quote the message that asked for it', async () => {
            const { agent, posted, path } = withPath([user('u1', 'Find me flights to Tokyo in May')]);
            const run = await agent.dispatch({ title: 'Flights', task: 'Find flights', sourceThreadId: 'main', sourceMessageId: 'a1' });
            expect(run.replyTo).toEqual({ messageId: 'u1', threadId: 'main', role: 'user', excerpt: 'Find me flights to Tokyo in May' });
            // Later rows don't change what it answers: the snapshot was taken at dispatch.
            path.push(bot('a1', 'On it'), user('u2', 'thanks'));
            agent.reportProgress(run.threadId!, 'Found 3 options under ¥80k');
            await agent.gate('Bash', { command: 'alma mail send x' }, { threadId: run.threadId, source: 'dispatch' });
            agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'r1' });
            expect(posted.length).toBeGreaterThanOrEqual(2);
            for (const p of posted) expect(p.replyTo?.messageId).toBe('u1');
        });

        it('a failed dispatch still says which task failed', async () => {
            const { agent, posted } = withPath([user('u1', 'Book the restaurant')]);
            const run = await agent.dispatch({ task: 'Book it', sourceThreadId: 'main' });
            agent.onThreadEvent('generation_error', { threadId: run.threadId!, error: 'provider down' });
            expect(posted).toHaveLength(1);
            expect(posted[0].replyTo?.messageId).toBe('u1');
        });

        it('a message sent while busy: its run’s result quotes exactly that message', async () => {
            const { agent, posted } = withPath([user('u1', 'first task'), bot('a1', '…streaming'), user('u2', '顺便查下明天天气')]);
            const run = await agent.dispatchWhileBusy('main', '顺便查下明天天气', null, 'u2');
            expect(run?.replyTo?.messageId).toBe('u2');
            agent.onThreadEvent('generation_completed', { threadId: run!.threadId!, source: 'dispatch', assistantMessageId: 'r1' });
            expect(posted.at(-1)?.replyTo?.messageId).toBe('u2');
        });

        it('a dispatch from another thread, or a herdr follow-up, quotes nothing', async () => {
            const { agent } = withPath([user('u1', 'x')]);
            const elsewhere = await agent.dispatch({ task: 'y', sourceThreadId: 'other' });
            expect(elsewhere.replyTo).toBeUndefined();
            const herdr = await agent.herdrStopped({
                watch: { paneId: 'p', threadId: 'main', task: 'Fix it', workspace: 'alma', agent: 'claude', stops: 1, startedAt: 0 },
                status: 'done',
                lastReply: 'done',
                question: null,
                prompt: null,
            });
            expect(herdr?.replyTo).toBeUndefined();
        });

        it('a routine’s result quotes the message that set it up; a check-in quotes nothing', () => {
            const { agent, posted } = withPath([]);
            const replyTo = { messageId: 'u1', threadId: 'main', role: 'user' as const, excerpt: 'every morning tell me the news' };
            const obs = agent.cronObserver();
            obs.onRunStart({ id: 'j', name: 'News' }, 'r1', 'c1');
            obs.onRunEnd({ id: 'j', name: 'News', payload: { replyTo } }, 'r1', 'Three things happened today.', null, 'c1');
            obs.onRunStart({ id: 'k', name: 'Check in' }, 'r2', 'c2');
            obs.onRunEnd({ id: 'k', name: 'Check in', payload: { replyTo, personalCheckIn: true } }, 'r2', 'Hey, how did it go?', null, 'c2');
            expect(posted[0].replyTo).toEqual(replyTo);
            expect(posted.slice(1).every(p => !p.replyTo)).toBe(true);
        });

        it('notices nobody asked for quote nothing (inbound mail, budget)', async () => {
            const { agent, posted } = withPath([user('u1', 'hello')], {
                smallText: async () => '{"action":"notify","interrupt":false,"summary":"Dinner tonight?","reason":"friend"}',
            });
            await agent.inbound({ source: 'email', from: 'amy@x.com', subject: 'Dinner?', text: 'Free tonight?' });
            agent.updateSettings({ dailyBudgetUsd: 0.01 });
            agent.onThreadEvent('generation_completed', { threadId: 'x', source: 'cron', model: 'm', usage: { inputTokens: 1 } });
            agent.beforeRoutine({ id: 'j', name: 'News' });
            expect(posted.length).toBeGreaterThan(0);
            expect(posted.every(p => !p.replyTo)).toBe(true);
        });

        it('a quote from another conversation is never posted into the main one', async () => {
            const { agent, posted } = withPath([]);
            const run = await agent.dispatch({
                task: 'x',
                replyTo: { messageId: 'u9', threadId: 'other', role: 'user', excerpt: 'elsewhere' },
            });
            agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'r1' });
            expect(posted).toHaveLength(1);
            expect(posted[0].replyTo).toBeUndefined();
        });

        it('an ordinary reply is tagged only when it does not sit right under the request', () => {
            const { agent, tagged, path } = withPath([user('u1', 'hi'), bot('a1')]);
            agent.onThreadEvent('generation_completed', { threadId: 'main', assistantMessageId: 'a1' });
            expect(tagged).toEqual([]);
            // A steer answered later, after a side reply landed in between.
            path.push(user('u2', 'and the weather?'), bot('s2', 'sunny'), bot('a2'));
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: 'steering-followup', assistantMessageId: 'a2' });
            expect(tagged).toEqual([{ messageId: 'a2', replyTo: expect.objectContaining({ messageId: 'u2', role: 'user' }) }]);
        });

        it('the follow-up that keeps a promise quotes the request, not the system nudge', () => {
            const { agent, tagged, path } = withPath([user('u1', '帮我订周五的餐厅'), bot('a0', '好，我去查一下')]);
            path.push(user('n1', '[System: do it]', { personalNudge: true }), bot('a1', '订好了'));
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: FOLLOWUP_SOURCE, assistantMessageId: 'a1' });
            expect(tagged[0]).toMatchObject({ messageId: 'a1', replyTo: { messageId: 'u1', excerpt: '帮我订周五的餐厅' } });
        });

        it('a nudged turn that restates the reply before it is hidden, not shown as a second bubble', async () => {
            const hidden: { messageId: string; ofId: string }[] = [];
            const answer = '现在那个 chat（w2:p21）还在写代码。等它提交，我直接合进 main 并发版，不再问你。';
            const { agent, tagged, path, turns } = withPath([user('u1', '为什么还不上线？'), bot('a0', answer)], {
                repeatOf: (_threadId, messageId) => repeatedReply(path, messageId),
                hideRepeat: (messageId, ofId) => hidden.push({ messageId, ofId }),
                smallText: async () => 'YES',
                messageText: id => (path.find(r => r.id === id) ? answer : null),
            });
            path.push(
                user('n1', '[System: do it]', { personalNudge: true }),
                bot('a1', '那个 chat（w2:p21）还在写代码，等它提交我就直接合进 main 并发版，不再来问你。')
            );
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: FOLLOWUP_SOURCE, assistantMessageId: 'a1' });
            expect(hidden).toEqual([{ messageId: 'a1', ofId: 'a0' }]);
            // Hidden: it quotes nothing and earns no follow-up turn of its own.
            expect(tagged).toEqual([]);
            await Promise.resolve();
            expect(turns).toEqual([]);
            // The push is skipped for it too.
            expect(agent.repeatOf('main', 'a1')).toBe('a0');
            expect(agent.repeatOf('other', 'a1')).toBeNull();
        });

        it('a nudged turn that has nothing new ("(no output)") is hidden too', () => {
            const hidden: string[] = [];
            const { agent, path } = withPath(
                [user('u1', '进度如何了？'), bot('a0', '已经合进 main 了（#462），现在在等 main 的 CI。CI 过了我就打 tag 发版。')],
                {
                    repeatOf: (_t, messageId) => repeatedReply(path, messageId),
                    hideRepeat: messageId => hidden.push(messageId),
                }
            );
            path.push(user('n1', '[System: do it]', { personalNudge: true }), bot('a1', '(no output)'));
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: FOLLOWUP_SOURCE, assistantMessageId: 'a1' });
            expect(hidden).toEqual(['a1']);
        });

        it('a user turn whose reply repeats the last one is hidden and earns no follow-up', async () => {
            const hidden: string[] = [];
            const answer = '我查了，确实还没做：iOS 那边的改动还在本地，没有推上去。我现在去推。';
            const { agent, path, turns, tagged } = withPath([user('u1', '推了吗？'), bot('a0', answer)], {
                repeatOf: (_t, messageId) => repeatedReply(path, messageId),
                hideRepeat: messageId => hidden.push(messageId),
                smallText: async () => 'YES',
                messageText: () => answer,
            });
            path.push(bot('a1', '确实还没做：iOS 那边的改动还在本地，没推上去，我现在去推。'));
            agent.onThreadEvent('generation_completed', { threadId: 'main', assistantMessageId: 'a1' });
            const settle = async () => {
                for (let i = 0; i < 10; i++) await Promise.resolve();
            };
            await settle();
            expect(hidden).toEqual(['a1']);
            expect(tagged).toEqual([]);
            expect(turns).toEqual([]);
            // Control: the same promise in a reply that is NOT a repeat does get its follow-up.
            path.push(user('u2', '那 Android 呢？'), bot('a2', 'Android 那边我也去看一下，马上回你。'));
            agent.onThreadEvent('generation_completed', { threadId: 'main', assistantMessageId: 'a2' });
            await settle();
            expect(hidden).toEqual(['a1']);
            expect(turns).toHaveLength(1);
        });

        it('the nudge tells the model not to restate itself when the work is already under way', () => {
            expect(FOLLOWUP_TEXT).toMatch(/do not restate your last message/);
            expect(FOLLOWUP_TEXT).toContain('(no output)');
        });

        it('turns nobody started (routines, runs, other threads) are never tagged', () => {
            const { agent, tagged, path } = withPath([user('u1', 'x'), bot('a0'), bot('a1')]);
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: 'cron', assistantMessageId: 'a1' });
            agent.onThreadEvent('generation_completed', { threadId: 'main', source: 'dispatch', assistantMessageId: 'a1' });
            agent.onThreadEvent('generation_completed', { threadId: 'other', assistantMessageId: 'a1' });
            expect(path).toHaveLength(3);
            expect(tagged).toEqual([]);
        });

        it('a host that cannot resolve a target never breaks a report', async () => {
            const { agent, posted } = setup({
                replyTarget: () => {
                    throw new Error('db gone');
                },
            });
            const run = await agent.dispatch({ task: 'x', sourceThreadId: 'main' });
            expect(run.replyTo).toBeUndefined();
            agent.onThreadEvent('generation_completed', { threadId: run.threadId!, source: 'dispatch', assistantMessageId: 'r1' });
            expect(posted).toHaveLength(1);
        });

        it('herdr follow-up always reports even with reportResults off, tracks reportStatus, and flushes when main finishes (Discord: 南京最清纯)', async () => {
            let busy = true;
            const { agent, posted } = setup({
                messageText: () => '已推送到 origin/main。',
                postNotice: (threadId, text, meta, replyTo) => {
                    if (busy) return null;
                    posted.push({ threadId, text, meta, replyTo });
                    return `n${posted.length}`;
                },
            });
            agent.updateSettings({ reportResults: false });
            const run = await agent.herdrStopped({
                watch: { paneId: 'hc:t6', threadId: 'main', task: 'push git', workspace: 'alma', workspaceId: 'ws1', agent: 'codex', stops: 1, startedAt: Date.now() },
                status: 'done',
                lastReply: 'pushed',
                question: null,
                prompt: null,
            });
            expect(run).not.toBeNull();
            agent.onThreadEvent('generation_completed', { threadId: run!.threadId!, source: 'dispatch', assistantMessageId: 'a1' });
            expect(agent.getRun(run!.id)).toMatchObject({ status: 'done', reportStatus: 'queued' });
            expect(posted).toHaveLength(0);

            busy = false;
            agent.onThreadEvent('generation_completed', { threadId: 'main', assistantMessageId: 'm1' });
            expect(agent.getRun(run!.id)).toMatchObject({ status: 'done', reportStatus: 'delivered', reportMessageId: 'n1' });
            expect(posted).toHaveLength(1);
            expect(posted[0].text).toContain('已推送到 origin/main');

            // Control: non-herdr dispatch with reportResults:false records why delivery was skipped.
            const plain = await agent.dispatch({ task: 'side work' });
            agent.onThreadEvent('generation_completed', { threadId: plain.threadId!, source: 'dispatch', assistantMessageId: 'a2' });
            expect(agent.getRun(plain.id)).toMatchObject({ status: 'done', reportStatus: 'skipped', reportSkipReason: 'report_results_off' });
            expect(posted).toHaveLength(1);
        });
    });
});

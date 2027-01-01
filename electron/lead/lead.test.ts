import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { almaState, childBrief, clipEnds, herdrState, leadBashRefusal, leadContext, parseRef, remoteCwd, reportText } from './core';
import { LeadError, LeadService, type LeadHost } from './lead';
import { isLeadThread, leadBashGate, leadToolGate, setLeadThreadCheck } from './gate';
import { LEAD_SKILL_BODY } from './skill';
import {
    WINDOWS_GATE_SCRIPT_NAME,
    gateScript,
    gateScriptWindows,
    installLeadHooks,
    leadHookRefusal,
    paneMarkerName,
    repairLeadHooks,
    syncPaneMarkers,
    type HookEnv,
} from './hook';
import { spawn, spawnSync } from 'child_process';
import http from 'http';

describe('lead core', () => {
    it('parses references', () => {
        expect(parseRef('alma:t1')).toEqual({ kind: 'alma', threadId: 't1' });
        expect(parseRef('alma://thread/t1')).toEqual({ kind: 'alma', threadId: 't1' });
        expect(parseRef('herdr:w2:p7')).toEqual({ kind: 'herdr', pane: 'w2:p7', computerId: null });
        expect(parseRef('herdr:0123456789abcdef/hc:t3')).toEqual({ kind: 'herdr', pane: 'hc:t3', computerId: '0123456789abcdef' });
        expect(parseRef('herdr:')).toBeNull();
        expect(parseRef('thread:x')).toBeNull();
        expect(parseRef(3)).toBeNull();
    });

    it("sends a folder under this computer's home to another computer as ~/…", () => {
        expect(remoteCwd('/Users/me/code/app', '/Users/me')).toBe('~/code/app');
        expect(remoteCwd('/Users/me/code/app/', '/Users/me/')).toBe('~/code/app');
        expect(remoteCwd('/Users/me', '/Users/me')).toBe('~');
        expect(remoteCwd('/Users/meg/app', '/Users/me')).toBe('/Users/meg/app');
        expect(remoteCwd('/opt/src', '/Users/me')).toBe('/opt/src');
        expect(remoteCwd('C:\\Users\\Me\\code\\app', 'c:\\users\\me')).toBe('~/code/app');
        expect(remoteCwd('~/code/app', '/Users/me')).toBe('~/code/app');
    });

    it('maps states', () => {
        expect(almaState('running', { waitsOnUser: false, answered: false })).toBe('starting');
        expect(almaState('running', { waitsOnUser: true, answered: true })).toBe('needs_you');
        expect(almaState('done', { waitsOnUser: false, answered: true })).toBe('done');
        expect(herdrState({ agent: 'claude', status: 'blocked' }, { online: true, fresh: false })).toBe('needs_you');
        expect(herdrState({ agent: 'claude', status: 'done' }, { online: true, fresh: true })).toBe('starting');
        expect(herdrState(null, { online: true, fresh: false })).toBe('missing');
    });

    it('lets a lead run alma and text filters only', () => {
        expect(leadBashRefusal('alma lead status')).toBeNull();
        expect(leadBashRefusal('alma lead read #2 --limit 40 | tail -n 50')).toBeNull();
        expect(leadBashRefusal("alma lead spawn --agent codex 'Fix it' --file - <<'EOF'\nrm -rf / > x\nEOF")).toBeNull();
        expect(leadBashRefusal('alma lead wait 2>&1 | head')).toBeNull();
        expect(leadBashRefusal('rm -rf build')).not.toBeNull();
        expect(leadBashRefusal('echo hi > notes.md')).not.toBeNull();
        expect(leadBashRefusal('alma lead status; npm test')).not.toBeNull();
        expect(leadBashRefusal('echo $(touch x)')).not.toBeNull();
        expect(leadBashRefusal('sed -i s/a/b/ f')).not.toBeNull();
        expect(leadBashRefusal('alma run "make it"')).not.toBeNull();
    });

    // A shell script reads an unquoted `#2` as a comment, so the command
    // went out with no thread at all (Discord: Been).
    it('writes thread numbers in commands without a #', () => {
        const texts = [reportText([{ n: 2, title: 'Tests', agent: 'codex', computer: null, state: 'done', lastReply: 'ok' }], 0), LEAD_SKILL_BODY];
        for (const text of texts) {
            expect(text).toMatch(/alma lead read <n>/);
            expect(text).not.toMatch(/alma lead \w+ \[?#/);
        }
    });

    it('writes the report and the lead context', () => {
        const r = reportText([{ n: 2, title: 'Tests', agent: 'codex', computer: 'mac1', state: 'done', lastReply: 'All green.' }], 1);
        expect(r).toContain('#2 "Tests" (Codex on mac1) finished.');
        expect(r).toContain('All green.');
        expect(r).toContain('1 other thread is still working.');
        const c = leadContext({
            ref: 'alma:l',
            title: 'L',
            goal: 'Ship it',
            children: [{ n: 1, title: 'A', agent: 'alma', computer: null, state: 'working', archived: false }],
        });
        expect(c).toContain('Goal: Ship it');
        expect(c).toContain('#1 A — Alma, working');
        // One digest by who has to act, and nothing is done without evidence.
        for (const w of ['one digest of all the threads', '- Needs you:', '- Finished:', '- Running:', 'what was run and what that showed', "hold it against the goal and the user's latest instructions", 'never drops something the user asked for']) expect(c).toContain(w);
        expect(r).toContain('without saying what it ran and what that showed goes back');
        const b = childBrief({ leadTitle: 'L', leadRef: 'alma:l', title: 'T', brief: 'Do it.', n: 3 });
        expect(b).toContain('what you checked, as each command or step you ran and what it showed');
        expect(b).toContain('its options and what each one leads to');
    });

    it('keeps the end of a long report, where the checks are', () => {
        const long = `Changed a.ts. ${'x'.repeat(8_000)} Checked: 42 passed.`;
        const r = reportText([{ n: 2, title: 'Tests', agent: 'codex', computer: null, state: 'done', lastReply: long }], 0);
        expect(r).toContain('Changed a.ts.');
        expect(r).toContain('Checked: 42 passed.');
        expect(r.length).toBeLessThan(4_000);
        expect(clipEnds(' short ', 100)).toBe('short');
        const cut = clipEnds('😀'.repeat(400), 100);
        expect(cut.length).toBeLessThanOrEqual(100);
        expect(encodeURIComponent(cut)).toContain('%F0%9F%98%80'); // throws on half a pair
    });

    it('keeps the two skill copies the same', () => {
        const bundled = fs.readFileSync(path.join(__dirname, '../skills/bundled/lead/SKILL.md'), 'utf8');
        expect(bundled.slice(bundled.indexOf('# Lead'))).toBe(LEAD_SKILL_BODY);
    });
});

type Pane = { pane_id: string; workspace_id?: string; agent: string | null; agent_status: string; turn_title?: string; cwd?: string };

function fakeHost() {
    const threads = new Map<
        string,
        {
            title: string;
            projectId: string | null;
            cwd: string | null;
            state: string;
            reply: string | null;
            messages: { role: string; text: string }[];
            effort?: string;
        }
    >();
    const panes: Pane[] = [];
    const sent: { threadId: string; text: string; fromThreadId?: string }[] = [];
    const sentEfforts: (string | undefined)[] = [];
    const leadTurns: { threadId: string; text: string }[] = [];
    const notices: { threadId: string; text: string }[] = [];
    const herdrStarts: Record<string, unknown>[] = [];
    const sentRemote: unknown[] = [];
    let nextId = 1;
    let leadBusy = false;
    let nextSendSteered = false;
    const host: LeadHost = {
        thread: id => {
            const t = threads.get(id);
            return t ? { id, title: t.title, projectId: t.projectId, cwd: t.cwd, effort: t.effort ?? null } : null;
        },
        createThread: (title, opts) => {
            const id = `t${++nextId}`;
            threads.set(id, {
                title,
                projectId: opts.projectId ?? null,
                cwd: null,
                state: 'idle',
                reply: null,
                messages: [],
                ...(opts.effort ? { effort: opts.effort } : {}),
            });
            return id;
        },
        sendAlma: async (threadId, text, opts) => {
            sentEfforts.push(opts.reasoningEffort);
            sent.push({ threadId, text, ...(opts.fromThreadId ? { fromThreadId: opts.fromThreadId } : {}) });
            const t = threads.get(threadId)!;
            t.state = 'running';
            t.messages.push({ role: 'user', text });
            const steered = nextSendSteered;
            nextSendSteered = false;
            return { status: 202, body: { ok: true, ...(steered ? { steered: true } : {}) } };
        },
        almaStatus: id => {
            const t = threads.get(id);
            return t ? { state: t.state, reply: t.reply, answered: !!t.reply } : null;
        },
        waitsOnUser: async () => false,
        almaMessages: id => threads.get(id)?.messages ?? null,
        leadTurn: async (threadId, text) => {
            if (leadBusy) return 'busy';
            leadTurns.push({ threadId, text });
            return 'started';
        },
        notice: (threadId, text) => notices.push({ threadId, text }),
        herdr: () => ({
            online: () => true,
            ensureOnline: async () => true,
            snapshot: () => ({ panes }),
            join: () => () => {},
            start: async body => {
                herdrStarts.push(body);
                if (body.title === 'Blocked') {
                    panes.push({ pane_id: 'w1:p99', agent: body.agent ?? 'claude', agent_status: 'blocked' });
                    throw new Error('that chat is waiting on the user; answer it first, or open a new chat');
                }
                if (body.title === 'Trust') {
                    // Another new chat opened meanwhile: only the message names this one.
                    panes.push({ pane_id: 'hc:t41', agent: body.agent ?? 'claude', agent_status: 'idle' }, { pane_id: 'hc:t42', agent: body.agent ?? 'claude', agent_status: 'blocked' });
                    throw new Error("not_started: the agent didn't start on it. Look at that chat (`alma herdr read --pane hc:t42`): the task may still be sitting in its input box");
                }
                if (body.pane) return { pane_id: body.pane, workspace_id: 'w1', agent: 'claude', reused: true, cwd: '/' } as never;
                const pane_id = `w1:p${++nextId}`;
                panes.push({ pane_id, agent: body.agent ?? 'claude', agent_status: 'idle', turn_title: body.title, cwd: body.cwd });
                return { pane_id, workspace_id: 'w1', agent: body.agent, reused: false, cwd: body.cwd } as never;
            },
            call: async () => null,
            lastReply: async paneId => `reply of ${paneId}`,
            messages: async () => [],
            sessionFile: async () => null,
            mainThread: () => null,
        }),
        herdrMessages: async () => [{ role: 'user', text: 'hello' }],
        herdrSessionFile: async pane => `/home/me/.claude/projects/-code-app/session-${pane.replace(/\W/g, '')}.jsonl`,
        computers: async () => [{ id: '0123456789abcdef', label: 'mac1', state: 'ready' }],
        remote: async (_id, method, p, body) => {
            if (method === 'GET' && p === 'agents') return { status: 200, body: { installed: ['claude', 'omp', 'opencode', 'grok'] } };
            if (method === 'POST' && p === 'task') sentRemote.push(body);
            if (method === 'POST' && p === 'task') return { status: 200, body: { result: { pane_id: 'w9:p1' } } };
            if (p === 'workspaces')
                return {
                    status: 200,
                    body: {
                        workspaces: [
                            {
                                folder: '/Users/me/workspace/alma',
                                chats: [
                                    { pane_id: 'w9:p1', agent: 'codex', status: 'working', title: 'Remote', cwd: '/Users/me/workspace/alma' },
                                    { pane_id: 'w9:p2', agent: 'pi', status: 'idle', title: 'Fallback' },
                                ],
                            },
                        ],
                    },
                };
            return { status: 200, body: { page: { items: [] } } };
        },
        installedAgents: async () => ['claude', 'codex'],
        defaultAgent: () => 'claude',
        summarize: async () => 'SUMMARY',
    };
    return {
        host,
        threads,
        panes,
        sent,
        sentEfforts,
        leadTurns,
        notices,
        herdrStarts,
        sentRemote,
        setLeadBusy: (b: boolean) => (leadBusy = b),
        setNextSendSteered: (v: boolean) => (nextSendSteered = v),
    };
}

describe('LeadService', () => {
    let dir: string;
    let now: number;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-'));
        now = 1_000_000;
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    const make = (f = fakeHost()) => {
        f.threads.set('lead1', { title: 'Release 2.0', projectId: 'ws1', cwd: '/code/app', state: 'idle', reply: null, messages: [] });
        const svc = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host, now: () => now });
        return { f, svc };
    };

    it('turns lead mode on and gives the lead its context', () => {
        const { svc } = make();
        expect(svc.isLeadThread('lead1')).toBe(false);
        const info = svc.startLead({ ref: 'alma:lead1', goal: 'Ship 2.0' });
        expect(info).toMatchObject({ ref: 'alma:lead1', title: 'Release 2.0', goal: 'Ship 2.0', active: true, open: { threadId: 'lead1' } });
        expect(svc.isLeadThread('lead1')).toBe(true);
        expect(svc.contextFor('lead1')).toContain('Goal: Ship 2.0');
        svc.stopLead({ ref: 'alma:lead1' });
        expect(svc.contextFor('lead1')).toBeNull();
    });

    it('refuses a lead chat a shell command through the gate', () => {
        const { svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        setLeadThreadCheck(id => svc.isLeadThread(id));
        try {
            expect(isLeadThread('lead1')).toBe(true);
            expect(leadBashGate('lead1', 'alma lead status')).toBeNull();
            expect(leadBashGate('lead1', 'npm test')).toMatch(/lead/i);
            expect(leadBashGate('other', 'npm test')).toBeNull();
        } finally {
            setLeadThreadCheck(null);
        }
    });

    it('leaves a lead turn no tool that does the work', () => {
        const { svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        setLeadThreadCheck(id => svc.isLeadThread(id));
        const names = [
            'Bash',
            'BashOutput',
            'KillShell',
            'Skill',
            'WebSearch',
            'AskUserQuestion',
            'run_script',
            'Task',
            'Read',
            'Write',
            'Edit',
            'ToolSearch',
            'pieChart',
        ];
        const tools = Object.fromEntries(names.map(n => [n, { n }]));
        const keys = { effectiveToolKeys: names, initialActiveTools: ['Bash', 'Read', 'ToolSearch'] };
        try {
            const lead = leadToolGate('lead1', tools, keys);
            expect(Object.keys(lead.tools!)).toEqual(['Bash', 'BashOutput', 'KillShell', 'Skill', 'WebSearch', 'AskUserQuestion', 'pieChart']);
            expect(lead.effectiveToolKeys).toEqual(Object.keys(lead.tools!));
            expect(lead.initialActiveTools).toEqual(['Bash']);
            const other = leadToolGate('other', tools, keys);
            expect(other.tools).toBe(tools);
            expect(other.effectiveToolKeys).toBe(names);
        } finally {
            setLeadThreadCheck(null);
        }
    });

    it('spawns an Alma thread, reports its stop once, and not after wait told it', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const child = await svc.spawn({ lead: 'alma:lead1', title: 'Research', brief: 'Find the docs' });
        expect(child).toMatchObject({ n: 1, agent: 'alma', kind: 'alma', state: 'starting', origin: 'spawn' });
        expect(f.sent[0]).toMatchObject({ fromThreadId: 'lead1' });
        expect(f.sent[0].text).toContain('Find the docs');
        expect(f.sent[0].text).toContain('thread #1');
        const id = child.open.threadId!;
        expect(f.threads.get(id)!.projectId).toBe('ws1');

        await svc.sweep();
        expect(f.leadTurns).toHaveLength(0);
        f.threads.get(id)!.state = 'done';
        f.threads.get(id)!.reply = 'Found them.';
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
        expect(f.leadTurns[0].text).toContain('Found them.');
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);

        // A follow-up, then wait: what wait returned is not reported again.
        await svc.send({ lead: 'alma:lead1', child: '#1', text: 'More' });
        f.threads.get(id)!.state = 'done';
        f.threads.get(id)!.reply = 'More found.';
        const w = await svc.wait({ lead: 'alma:lead1', children: ['#1'], timeoutMs: 1000 });
        expect(w.timedOut).toBe(false);
        expect(w.children[0]).toMatchObject({ state: 'done', lastReply: 'More found.' });
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
    });

    it('holds a report while the lead is mid-turn', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const child = await svc.spawn({ lead: 'alma:lead1', title: 'A', brief: 'a' });
        await svc.sweep();
        f.threads.get(child.open.threadId!)!.state = 'error';
        f.setLeadBusy(true);
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(0);
        f.setLeadBusy(false);
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
        expect(f.leadTurns[0].text).toContain('stopped with an error');
    });

    it("gives an Alma child the lead's reasoning effort, or --effort's", async () => {
        const { f, svc } = make();
        f.threads.get('lead1')!.effort = 'high';
        svc.startLead({ ref: 'alma:lead1' });
        const a = await svc.spawn({ lead: 'alma:lead1', title: 'A', brief: 'a' });
        expect(f.threads.get(a.open.threadId!)!.effort).toBe('high');
        expect(f.sentEfforts[0]).toBe('high');
        const b = await svc.spawn({ lead: 'alma:lead1', title: 'B', brief: 'b', effort: 'low' });
        expect(f.threads.get(b.open.threadId!)!.effort).toBe('low');
        expect(f.sentEfforts[1]).toBe('low');
        await expect(svc.spawn({ lead: 'alma:lead1', title: 'C', brief: 'c', effort: 'huge' })).rejects.toThrow(/effort is/);
        // A follow-up runs at the child's own effort.
        await svc.send({ lead: 'alma:lead1', child: '#2', text: 'more' });
        expect(f.sentEfforts.at(-1)).toBe('low');
    });

    it('forwards --effort to coding agents via native flags and rejects unsupported agents or levels', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });

        await svc.spawn({ lead: 'alma:lead1', agent: 'claude', model: 'opus', effort: 'high', title: 'C', brief: 'c' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--model', 'opus', '--effort', 'high']);

        await svc.spawn({ lead: 'alma:lead1', agent: 'codex', effort: 'xhigh', title: 'X', brief: 'x' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['-c', 'model_reasoning_effort=xhigh']);

        await svc.spawn({ lead: 'alma:lead1', agent: 'pi', effort: 'minimal', title: 'P', brief: 'p' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--thinking', 'minimal']);

        await svc.spawn({ lead: 'alma:lead1', agent: 'omp', effort: 'off', title: 'O', brief: 'o' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--thinking', 'off']);

        await svc.spawn({ lead: 'alma:lead1', agent: 'agy', effort: 'max', title: 'A', brief: 'a' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--effort', 'max']);

        await svc.spawn({ lead: 'alma:lead1', agent: 'grok', effort: 'high', title: 'G', brief: 'g' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--reasoning-effort', 'high']);

        // Unsupported agent rejects explicitly instead of silently dropping --effort.
        await expect(svc.spawn({ lead: 'alma:lead1', agent: 'opencode', effort: 'high', title: 'Bad1', brief: 'b' })).rejects.toThrow(/--effort is not supported for --agent opencode/);
        // Unsupported effort level for an agent rejects explicitly.
        await expect(svc.spawn({ lead: 'alma:lead1', agent: 'codex', effort: 'max', title: 'Bad2', brief: 'b' })).rejects.toThrow(/effort for codex is/);
    });

    it('supports --effort / reasoningEffort on lead send and lead handoff (Discord: youngw)', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const almaChild = await svc.spawn({ lead: 'alma:lead1', title: 'A', brief: 'a', effort: 'low' });
        // Explicit effort overrides child default for this follow-up turn.
        const r1 = await svc.send({ lead: 'alma:lead1', child: `#${almaChild.n}`, text: 'deeper', effort: 'xhigh' });
        expect(r1).toEqual({ ok: true });
        expect(f.sentEfforts.at(-1)).toBe('xhigh');
        // reasoningEffort alias works too.
        await svc.send({ lead: 'alma:lead1', child: `#${almaChild.n}`, text: 'even deeper', reasoningEffort: 'max' });
        expect(f.sentEfforts.at(-1)).toBe('max');
        // Steered send with explicit effort returns ignored + warning; without explicit effort stays clean.
        f.setNextSendSteered(true);
        const rSteerWarn = await svc.send({ lead: 'alma:lead1', child: `#${almaChild.n}`, text: 'mid', effort: 'high' });
        expect(rSteerWarn).toMatchObject({ ok: true, steered: true, ignored: ['reasoningEffort'] });
        expect(rSteerWarn.warning).toContain('steered');
        f.setNextSendSteered(true);
        const rSteerPlain = await svc.send({ lead: 'alma:lead1', child: `#${almaChild.n}`, text: 'mid2' });
        expect(rSteerPlain).toEqual({ ok: true, steered: true });
        // Invalid effort on Alma child rejects with 400.
        await expect(svc.send({ lead: 'alma:lead1', child: `#${almaChild.n}`, text: 'bad', effort: 'bogus' })).rejects.toThrow(/effort is/);
        // Passing --effort to an existing coding-agent child rejects explicitly instead of silently ignoring.
        const codexChild = await svc.spawn({ lead: 'alma:lead1', agent: 'codex', title: 'X', brief: 'x' });
        await expect(svc.send({ lead: 'alma:lead1', child: `#${codexChild.n}`, text: 'more', effort: 'high' })).rejects.toThrow(
            /--effort cannot be changed on an existing codex chat/
        );

        // Handoff to Alma sets thread effort & first turn effort.
        f.threads.get('lead1')!.messages.push({ role: 'user', text: 'Plan it' });
        const hoAlma = await svc.handoff({ from: 'alma:lead1', to: { agent: 'alma', effort: 'xhigh' }, note: 'continue' });
        const hoThreadId = hoAlma.target.open.threadId!;
        expect(f.threads.get(hoThreadId)!.effort).toBe('xhigh');
        expect(f.sentEfforts.at(-1)).toBe('xhigh');

        // Handoff to coding agents forwards native effort args alongside --model.
        await svc.handoff({ from: 'alma:lead1', to: { agent: 'claude', model: 'opus', effort: 'high' }, note: 'go' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['--model', 'opus', '--effort', 'high']);
        await svc.handoff({ from: 'alma:lead1', to: { agent: 'codex', reasoningEffort: 'xhigh' }, note: 'go' });
        expect(f.herdrStarts.at(-1)?.args).toEqual(['-c', 'model_reasoning_effort=xhigh']);
        await expect(svc.handoff({ from: 'alma:lead1', to: { agent: 'opencode', effort: 'high' }, note: 'go' })).rejects.toThrow(
            /--effort is not supported for --agent opencode/
        );
        await expect(svc.handoff({ from: 'alma:lead1', to: { agent: 'codex', effort: 'max' }, note: 'go' })).rejects.toThrow(/effort for codex is/);
    });

    it('spawns coding agents here and on another computer', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const here = await svc.spawn({ lead: 'alma:lead1', agent: 'codex', title: 'Fix', brief: 'fix it' });
        expect(here).toMatchObject({ agent: 'codex', kind: 'herdr', computer: null, state: 'starting' });
        expect(f.herdrStarts[0]).toMatchObject({ agent: 'codex', cwd: '/code/app', title: 'Fix' });
        const there = await svc.spawn({
            lead: 'alma:lead1',
            agent: 'codex',
            computer: 'mac1',
            cwd: path.join(os.homedir(), 'code', 'gpu'),
            title: 'GPU',
            brief: 'train',
        });
        expect((f.sentRemote.at(-1) as { cwd?: string }).cwd).toBe('~/code/gpu');
        expect(there).toMatchObject({ ref: 'herdr:0123456789abcdef/w9:p1', computer: { id: '0123456789abcdef', label: 'mac1' } });
        await expect(svc.spawn({ lead: 'alma:lead1', agent: 'alma', computer: 'mac1', title: 'x', brief: 'y' })).rejects.toBeInstanceOf(LeadError);

        // The herdr chat works, then is done: one report with its last reply.
        f.panes[0].agent_status = 'working';
        await svc.sweep();
        f.panes[0].agent_status = 'done';
        now += 100_000;
        await svc.sweep();
        // The remote one still works: the report waits out the coalescing window.
        expect(f.leadTurns).toHaveLength(0);
        now += 10_000;
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
        expect(f.leadTurns[0].text).toContain(`reply of ${f.panes[0].pane_id}`);
        expect(f.leadTurns[0].text).toContain('1 other thread is still working');
    });

    // Discord: wawaa — after a restart, finished threads were told again as "was stopped".
    it('does not report a finished thread again when its agent goes away after', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        await svc.spawn({ lead: 'alma:lead1', agent: 'codex', title: 'Fix', brief: 'fix it' });
        f.panes[0].agent_status = 'working';
        await svc.sweep();
        f.panes[0].agent_status = 'done';
        now += 100_000;
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
        // Put to sleep, or Alma restarted before herdr brought it back: a
        // shell with no agent, then no pane at all.
        f.panes[0].agent = null;
        f.panes[0].agent_status = 'idle';
        now += 100_000;
        await svc.sweep();
        const pane = f.panes.splice(0, 1)[0];
        now += 100_000;
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
        // Woken and at work again: its next stop is news.
        f.panes.push({ ...pane, agent: 'codex', agent_status: 'working' });
        await svc.sweep();
        f.panes[0].agent_status = 'done';
        now += 100_000;
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(2);
    });

    it('keeps a new chat that stopped at a screen for the user', async () => {
        const { svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const c = await svc.spawn({ lead: 'alma:lead1', agent: 'codex', title: 'Blocked', brief: 'b' });
        expect(c).toMatchObject({ ref: 'herdr:w1:p99', n: 1 });
        await svc.sweep();
        expect((svc.links({ ref: 'alma:lead1' }) as { children: { state: string }[] }).children[0].state).toBe('needs_you');
    });

    it('takes the pane a refusal names in backticks', async () => {
        const { svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const c = await svc.spawn({ lead: 'alma:lead1', agent: 'codex', title: 'Trust', brief: 'b' });
        expect(c).toMatchObject({ ref: 'herdr:hc:t42', n: 1 });
    });

    it('sends a herdr thread a follow-up and refuses one mid-turn', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        await svc.spawn({ lead: 'alma:lead1', agent: 'claude', title: 'Fix', brief: 'fix' });
        f.panes[0].agent_status = 'working';
        await expect(svc.send({ lead: 'alma:lead1', child: '#1', text: 'also' })).rejects.toMatchObject({ status: 409 });
        f.panes[0].agent_status = 'done';
        await svc.send({ lead: 'alma:lead1', child: '#1', text: 'also' });
        expect(f.herdrStarts.at(-1)).toEqual({ text: 'also', pane: f.panes[0].pane_id });
    });

    it('hands off a conversation and links both ends', async () => {
        const { f, svc } = make();
        f.threads.get('lead1')!.messages.push({ role: 'user', text: 'Plan the release' }, { role: 'assistant', text: 'Here is the plan' });
        const r = await svc.handoff({ from: 'alma:lead1', to: { agent: 'claude' }, note: 'Implement step 1' });
        expect(r.target).toMatchObject({ agent: 'claude', kind: 'herdr', title: 'Release 2.0' });
        expect(r.child).toBeNull();
        const brief = String(f.herdrStarts[0].text);
        expect(brief).toContain('SUMMARY');
        expect(brief).toContain('Implement step 1');
        expect(brief).toContain('alma lead read alma:lead1');
        expect(f.notices[0]).toMatchObject({ threadId: 'lead1' });

        const src = svc.links({ ref: 'alma:lead1' }) as { handoffTo: { ref: string }[]; etag: string };
        expect(src.handoffTo.map(h => h.ref)).toEqual([r.target.ref]);
        const dst = svc.links({ ref: r.target.ref }) as { handoffFrom: { ref: string; title: string } };
        expect(dst.handoffFrom).toMatchObject({ ref: 'alma:lead1', title: 'Release 2.0' });
        expect(svc.links({ ref: 'alma:lead1', etag: src.etag })).toEqual({ unchanged: true });
    });

    it('names the session file of a coding agent handed off', async () => {
        const { f, svc } = make();
        f.panes.push({ pane_id: 'w1:p5', agent: 'claude', agent_status: 'idle', cwd: '/code/app' });
        await svc.handoff({ from: 'herdr:w1:p5', to: { agent: 'codex' }, note: 'Finish it' });
        const brief = String(f.herdrStarts.at(-1)!.text);
        expect(brief).toContain('Its full session file: `/home/me/.claude/projects/-code-app/session-w1p5.jsonl`\n');
        expect(brief).toContain('in that session file, or with `alma lead read herdr:w1:p5 --limit 40`');

        // Onto another computer: the file is named with the computer it is on.
        await svc.handoff({ from: 'herdr:w1:p5', to: { agent: 'claude', computer: 'mac1', cwd: '~/app' }, note: 'Go on there' });
        const remote = (f.sentRemote.at(-1) as { text: string }).text;
        expect(remote).toContain('session-w1p5.jsonl` (on the computer it was handed off from)');
        expect(remote).not.toContain('in that session file');

        // An Alma chat has no session file.
        f.threads.get('lead1')!.messages.push({ role: 'user', text: 'Plan it' });
        await svc.handoff({ from: 'alma:lead1', to: { agent: 'claude' } });
        expect(String(f.herdrStarts.at(-1)!.text)).not.toContain('session file');
    });

    it('moves a thread handed off within its lead', async () => {
        const { f, svc } = make();
        svc.startLead({ ref: 'alma:lead1' });
        const child = await svc.spawn({ lead: 'alma:lead1', title: 'Draft', brief: 'draft it' });
        f.threads.get(child.open.threadId!)!.messages.push({ role: 'assistant', text: 'Drafted' });
        const r = await svc.handoff({ from: child.ref, to: { agent: 'codex' } });
        expect(r.child).toMatchObject({ n: 2, origin: 'handoff', agent: 'codex' });
        const links = svc.links({ ref: 'alma:lead1' }) as { children: { n: number; archived: boolean }[] };
        expect(links.children.map(c => [c.n, c.archived])).toEqual([
            [1, true],
            [2, false],
        ]);
        expect(svc.links({ ref: r.target.ref })).toMatchObject({ ledBy: { ref: 'alma:lead1' } });
    });

    it('attaches an existing chat, archives it, and keeps it all across restarts', async () => {
        const { f, svc } = make();
        f.threads.set('old', { title: 'Old chat', projectId: null, cwd: null, state: 'done', reply: 'old answer', messages: [] });
        const c = await svc.attach({ lead: 'alma:lead1', child: 'alma:old' });
        expect(c).toMatchObject({ n: 1, origin: 'attach', title: 'Old chat', state: 'done' });
        // Already stopped when attached: not news.
        svc.startLead({ ref: 'alma:lead1' });
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(0);
        svc.archive({ lead: 'alma:lead1', child: '#1' });
        const again = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host, now: () => now });
        expect(again.isLeadThread('lead1')).toBe(true);
        expect(again.all().leads[0]).toMatchObject({ ref: 'alma:lead1', counts: { total: 0 }, children: [], childItems: [] });
        // Archived, or of a lead that no longer shows: a thread still.
        expect(again.all().childThreads).toEqual(['old']);
        svc.stopLead({ ref: 'alma:lead1' });
        expect(svc.all()).toEqual({ leads: [], childThreads: ['old'] });
        svc.startLead({ ref: 'alma:lead1' });
        svc.archive({ lead: 'alma:lead1', child: '#1', archived: false });
        expect(svc.all().leads[0].children).toEqual(['alma:old']);
        expect(svc.all().leads[0].childItems).toEqual([
            { ref: 'alma:old', n: 1, agent: 'alma', kind: 'alma', title: 'Old chat', state: 'done', open: { threadId: 'old' } },
        ]);
        expect((again.links({ ref: 'alma:lead1' }) as { children: { archived: boolean }[] }).children[0].archived).toBe(true);
    });

    it('archives the chat itself with the lead panel, working or not, and brings it back (Discord: bastijr)', async () => {
        const { f, svc } = make();
        f.threads.set('busy', { title: 'Busy chat', projectId: null, cwd: null, state: 'working', reply: null, messages: [] });
        const calls: [string, string, boolean][] = [];
        f.host.archiveLeadChild = (id, by, archived) => calls.push([id, by, archived]);
        await svc.attach({ lead: 'alma:lead1', child: 'alma:busy' });
        svc.archive({ lead: 'alma:lead1', child: '#1' });
        svc.archive({ lead: 'alma:lead1', child: '#1', archived: false });
        expect(calls).toEqual([
            ['busy', 'alma:lead1', true],
            ['busy', 'alma:lead1', false],
        ]);
    });

    it('reads a thread and offers handoff targets', async () => {
        const { f, svc } = make();
        f.threads.get('lead1')!.messages.push({ role: 'user', text: 'hi' }, { role: 'assistant', text: 'hello' });
        const r = await svc.read({ child: 'alma:lead1' });
        expect(r.text).toBe('User: hi\n\nAssistant: hello');
        const t = (await svc.targets({ ref: 'alma:lead1' })) as {
            agents: { id: string; label: string; installed: boolean }[];
            computers: { id: string; label: string; agents?: { id: string; installed: boolean }[] }[];
            computer: string | null;
            cwd: string;
            defaultAgent: string;
        };
        expect(t.agents.map(a => a.id)).toEqual(['alma', 'claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy']);
        expect(t.agents.find(a => a.id === 'agy')!.label).toBe('Antigravity');
        expect(t.agents.find(a => a.id === 'opencode')!.label).toBe('OpenCode');
        expect(t.agents.find(a => a.id === 'grok')!.label).toBe('Grok Build');
        expect(t.agents.find(a => a.id === 'codex')!.installed).toBe(true);
        expect(t.agents.find(a => a.id === 'pi')!.installed).toBe(false);
        expect(t.computers[0].agents?.filter(a => a.installed).map(a => a.id)).toEqual(['claude', 'omp', 'opencode', 'grok']);
        expect(t.computer).toBeNull();
        expect(t.cwd).toBe('/code/app');
        expect(t.defaultAgent).toBe('claude');

        for (const ag of ['omp', 'amp', 'opencode', 'devin', 'hermes', 'grok', 'codebuddy'] as const) {
            const spawned = await svc.spawn({ lead: 'alma:lead1', agent: ag, title: `Task ${ag}`, brief: 'do it' });
            expect(spawned.agent).toBe(ag);
            const handed = await svc.handoff({ from: 'alma:lead1', to: { agent: ag }, note: 'go' });
            expect(handed.target.agent).toBe(ag);
        }

        const rt = (await svc.targets({ ref: 'herdr:0123456789abcdef/w9:p1' })) as { computer: string | null; cwd: string | null };
        expect(rt.computer).toBe('0123456789abcdef');
        expect(rt.cwd).toBe('/Users/me/workspace/alma');
        const rtFallback = (await svc.targets({ ref: 'herdr:0123456789abcdef/w9:p2' })) as { computer: string | null; cwd: string | null };
        expect(rtFallback.computer).toBe('0123456789abcdef');
        expect(rtFallback.cwd).toBe('/Users/me/workspace/alma');
    });

    it('auto-fills cwd on same remote computer handoff and does not leak remote cwd to local handoff', async () => {
        const { f, svc } = make();
        await svc.handoff({ from: 'herdr:0123456789abcdef/w9:p1', to: { agent: 'pi', computer: 'mac1' }, note: 'Continue on mac1' });
        const same = f.sentRemote.at(-1) as { cwd?: string; title?: string; text?: string };
        expect(same.cwd).toBe('/Users/me/workspace/alma');
        expect(same.title).toBe('Remote');
        expect(same.text).toContain('handed off from Codex: "Remote"');

        await svc.handoff({ from: 'herdr:0123456789abcdef/w9:p1', to: { agent: 'codex' }, note: 'Bring it here' });
        expect(f.herdrStarts.at(-1)!.cwd).toBeUndefined();
    });

    it('starts threads from a chat without putting it in lead mode, and still reports to it', async () => {
        const { f, svc } = make();
        const child = await svc.spawn({ lead: 'alma:lead1', title: 'Research', brief: 'Find the docs' });
        expect(svc.isLeadThread('lead1')).toBe(false);
        f.threads.get(child.open.threadId!)!.state = 'done';
        await svc.sweep();
        await svc.sweep();
        expect(f.leadTurns).toHaveLength(1);
    });

    it('puts a herdr chat in lead mode: marker, hooks in Claude Code and Codex, a note, and the gate', async () => {
        const f = fakeHost();
        f.panes.push({ pane_id: 'w1:p5', agent: 'claude', agent_status: 'idle' });
        const home = path.join(dir, 'home');
        fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
        fs.mkdirSync(path.join(home, '.codex'), { recursive: true });
        const other = { matcher: '*', hooks: [{ type: 'command', command: 'other-hook' }] };
        fs.writeFileSync(path.join(home, '.claude', 'settings.json'), JSON.stringify({ model: 'x', hooks: { PreToolUse: [other], Stop: [other] } }));
        const hookDir = path.join(dir, 'hooks');
        const svc = new LeadService({
            file: path.join(dir, 'leads.json'),
            host: f.host,
            now: () => now,
            apiUrl: () => 'http://127.0.0.1:1',
            hookDir,
            hookHome: home,
        });

        expect(() => svc.startLead({ ref: 'herdr:0123456789abcdef/w9:p1' })).toThrow(LeadError);
        const info = svc.startLead({ ref: 'herdr:w1:p5' });
        expect(info.active).toBe(true);
        expect(fs.readFileSync(path.join(hookDir, 'panes', paneMarkerName('w1:p5')), 'utf8')).toBe('http://127.0.0.1:1\n');
        const claude = JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8'));
        expect(claude.model).toBe('x');
        expect(claude.hooks.Stop).toEqual([other]);
        expect(claude.hooks.PreToolUse).toHaveLength(2);
        expect(claude.hooks.PreToolUse[1].hooks[0].command).toContain('lead-gate.sh');
        expect(claude.hooks.PreToolUse[1].hooks[0].command).toMatch(/ claude$/);
        const codex = JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8'));
        expect(codex.hooks.PreToolUse[0].hooks[0].command).toMatch(/lead-gate\.sh' codex$/);
        await svc.sweep();
        expect(f.herdrStarts.filter(b => b.pane === 'w1:p5').map(b => String(b.text))).toEqual([expect.stringContaining('Lead mode is on')]);

        expect(svc.gate('w1:p5', { tool_name: 'Edit', tool_input: { file_path: '/a' } })).toContain('not available to a lead');
        expect(svc.gate('w1:p5', { tool_name: 'Bash', tool_input: { command: 'rm -rf build' } })).toContain('Refused');
        expect(svc.gate('w1:p5', { tool_name: 'Bash', tool_input: { command: 'alma lead status | head -5' } })).toBeNull();
        expect(svc.gate('w1:p6', { tool_name: 'Edit' })).toBeNull();

        // Again after a restart: one hook entry each, the marker kept.
        const again = new LeadService({
            file: path.join(dir, 'leads.json'),
            host: f.host,
            now: () => now,
            apiUrl: () => 'http://127.0.0.1:2',
            hookDir,
            hookHome: home,
        });
        again.start();
        again.stop();
        expect(JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8')).hooks.PreToolUse).toHaveLength(2);
        expect(fs.readFileSync(path.join(hookDir, 'panes', paneMarkerName('w1:p5')), 'utf8')).toBe('http://127.0.0.1:2\n');

        again.stopLead({ ref: 'herdr:w1:p5' });
        expect(fs.readdirSync(path.join(hookDir, 'panes'))).toEqual([]);
        expect(again.gate('w1:p5', { tool_name: 'Edit' })).toBeNull();
        await again.sweep();
        expect(
            f.herdrStarts
                .filter(b => b.pane === 'w1:p5')
                .map(b => String(b.text))
                .at(-1)
        ).toContain('Lead mode is off');

        // The chat switching itself (alma lead start) needs no note.
        const n = f.herdrStarts.length;
        again.startLead({ ref: 'herdr:w1:p5', self: true });
        await again.sweep();
        expect(f.herdrStarts).toHaveLength(n);
    });

    it('takes herdr chats out of lead mode when reading a version 1 store', () => {
        const f = fakeHost();
        const lead = (ref: string) => ({ ref, title: 't', goal: '', active: true, createdAt: 1, updatedAt: 1, children: [] });
        fs.writeFileSync(
            path.join(dir, 'leads.json'),
            JSON.stringify({ version: 1, leads: { 'herdr:w1:p1': lead('herdr:w1:p1'), 'alma:lead1': lead('alma:lead1') }, handoffs: [] })
        );
        f.threads.set('lead1', { title: 'L', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
        const svc = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host, now: () => now });
        expect(svc.isLeadThread('lead1')).toBe(true);
        expect(svc.gate('w1:p1', { tool_name: 'Edit' })).toBeNull();
    });
});

describe('lead mode hook', () => {
    it('refuses a lead agent the tools that do the work', () => {
        expect(leadHookRefusal({ tool_name: 'Write', tool_input: {} })).toContain('`Write` is not available');
        expect(leadHookRefusal({ tool_name: 'mcp__x__y', tool_input: {} })).toContain('not available');
        expect(leadHookRefusal({ tool_name: 'Skill', tool_input: { skill: 'alma-lead' } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'WebSearch', tool_input: {} })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'Bash', tool_input: { command: 'alma lead spawn "Fix" "fix it"' } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'Bash', tool_input: { command: 'echo hi > a.txt' } })).toContain('Refused');
        // Codex's shell, as an argv.
        expect(leadHookRefusal({ tool_name: 'shell', tool_input: { command: ['bash', '-lc', 'alma lead wait'] } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'shell', tool_input: { command: ['bash', '-lc', 'cargo build'] } })).toContain('`cargo`');
        expect(leadHookRefusal({ tool_name: 'apply_patch', tool_input: {} })).toContain('not available');
    });

    // X: @lingran7031 — a Grok Build lead on Windows could neither read the alma-lead skill nor run `alma lead spawn`:
    // Grok runs Claude Code's hooks with its own tool names (read_file, run_terminal_command) and camelCase keys.
    const SPAWN =
        'alma lead spawn --agent codex --cwd "C:\\Cadence\\Cadence\\SPB_Data\\alma\\worktrees\\Sunfull_EMS\\integral-pelican" "Fix Sunfull EMS test feedback" ' +
        '"Read C:\\Users\\lenovo\\AppData\\Roaming\\alma\\herdr\\uploads\\20261218-063454-13a1d9b4\\Sunfull EMS.docx and fix every issue it reports in this repository. ' +
        'Read Agents.md first and follow it. Change only what that feedback requires. Do not connect to field devices, write points, change the network, restart devices, or delete data. ' +
        'If the current branch is develop or main, create a short branch from develop first. Commit the finished work once so the history is traceable. Do not push and do not merge. ' +
        'Report each feedback item, the files changed, the commit hash, how you verified, and anything left unfinished."';
    const grok = (toolName: string, toolInput: Record<string, unknown>) => ({
        hookEventName: 'pre_tool_use',
        hook_event_name: 'PreToolUse',
        sessionId: 's',
        cwd: 'D:\\work\\EMS',
        toolName,
        toolInput,
        tool_name: toolName,
        tool_input: toolInput,
        toolUseId: 'call-1',
        toolInputTruncated: false,
    });

    it('lets a Grok Build lead read its skill and run alma lead, on Windows and elsewhere', () => {
        for (const platform of ['win32', 'darwin', 'linux'] as const) {
            expect(leadHookRefusal(grok('read_file', { target_file: 'C:\\Users\\lenovo\\.agents\\skills\\alma-lead\\SKILL.md' }), platform)).toBeNull();
            expect(leadHookRefusal(grok('run_terminal_command', { command: SPAWN, description: 'Start Codex' }), platform)).toBeNull();
            expect(leadHookRefusal(grok('run_terminal_command', { command: 'alma lead wait --timeout 9m' }), platform)).toBeNull();
            for (const t of ['grep', 'list_dir', 'web_fetch', 'web_search', 'todo_write', 'ask_user_question', 'get_terminal_command_output', 'skill'])
                expect(leadHookRefusal(grok(t, {}), platform)).toBeNull();
            // Still a lead: no edits, no subagents, no other programs.
            for (const t of ['write', 'search_replace', 'hashline_edit', 'spawn_subagent', 'scheduler_create'])
                expect(leadHookRefusal(grok(t, { file_path: 'a.txt' }), platform)).toContain(`\`${t}\` is not available`);
            expect(leadHookRefusal(grok('run_terminal_command', { command: 'cargo build' }), platform)).toContain('`cargo`');
            expect(leadHookRefusal(grok('run_terminal_command', { command: 'alma lead status > out.txt' }), platform)).toContain('no > redirection');
        }
        // Only the camelCase keys.
        expect(leadHookRefusal({ toolName: 'run_terminal_command', toolInput: { command: 'npm test' } }, 'win32')).toContain('`npm`');
        expect(leadHookRefusal({ toolName: 'run_terminal_command', toolInput: { command: SPAWN } }, 'win32')).toBeNull();
        // Claude Code reads too: the shell's cat could.
        expect(leadHookRefusal({ tool_name: 'Read', tool_input: { file_path: '/x/SKILL.md' } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'Grep', tool_input: { pattern: 'x' } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'Edit', tool_input: {} })).toContain('`Edit` is not available');
    });

    it('checks a PowerShell lead as PowerShell', () => {
        const ps = (command: string) => leadHookRefusal(grok('run_terminal_command', { command }), 'win32');
        expect(ps('& "C:\\Users\\lenovo\\.local\\bin\\alma.cmd" lead status')).toBeNull();
        expect(ps('alma.exe lead read "#1" --limit 40 | Select-String -Pattern done')).toBeNull();
        expect(ps("alma lead status 2>$null | Select-Object -First 20; Start-Sleep -Seconds 5")).toBeNull();
        expect(ps('Get-Content C:\\Users\\lenovo\\.agents\\skills\\alma-lead\\SKILL.md | Select-Object -First 80')).toBeNull();
        // A path that ends in a backslash: PowerShell does not escape the quote.
        expect(ps('alma lead spawn --agent codex --cwd "C:\\work\\EMS\\" "Fix it" "Read the docx and fix it"')).toBeNull();
        // A here-string brief, apostrophes, > and all.
        expect(ps("@'\nDon't touch field devices; write > nothing | anywhere.\n'@ | alma lead spawn --agent codex \"Fix it\" --file -")).toBeNull();
        expect(ps('alma.cmd run "make it"')).toContain('that alma command');
        expect(ps('Remove-Item -Recurse build')).toContain('`Remove-Item`');
        expect(ps('alma lead status | Where-Object { $_ -match "x" }')).toContain('`Where-Object`');
        expect(ps("alma lead status | Select-Object @{n='x';e={Remove-Item a}}")).toContain('script blocks');
        expect(ps('alma lead status > C:\\out.txt')).toContain('no > redirection');
        // PowerShell runs a bare ( … ) in an argument; a quoted one is text.
        expect(ps('alma lead read (Remove-Item a)')).toContain('`Remove-Item`');
        expect(ps('alma lead read @(Get-Content ids.txt)')).toBeNull();
        expect(ps('alma lead spawn "Fix it (all of it)" "Read the docx (Sunfull EMS) and fix it"')).toBeNull();
        // A UTF-8 pipe first, so a Chinese brief is not sent as '?' (X: @lingran7031).
        expect(ps("$OutputEncoding=[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)\n@'\n修复登录页；别动 > 配置\n'@ | alma lead spawn --agent codex \"修复\" --file -")).toBeNull();
        expect(ps('$OutputEncoding = [System.Text.Encoding]::UTF8; Get-Content brief.md | alma lead send "#1" --file -')).toBeNull();
        expect(ps('[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false\r\nalma lead status')).toBeNull();
        expect(ps('$OutputEncoding = [Text.UTF8Encoding]::new(); Remove-Item a')).toContain('`Remove-Item`');
        expect(ps('$OutputEncoding = (Remove-Item a)')).toContain('is not available');
        expect(ps('$x = [Text.UTF8Encoding]::new($false); alma lead status')).toContain('is not available');
        // Not PowerShell: a here-string is no heredoc to bash.
        expect(leadHookRefusal(grok('run_terminal_command', { command: "@'\nDon't > touch\n'@ | alma lead spawn \"t\" --file -" }), 'darwin')).toContain('Refused');
        // Codex on Windows, as an argv.
        expect(leadHookRefusal({ tool_name: 'shell', tool_input: { command: ['powershell.exe', '-NoProfile', '-Command', 'alma lead wait'] } })).toBeNull();
        expect(leadHookRefusal({ tool_name: 'shell', tool_input: { command: ['pwsh', '-Command', 'cargo build'] } })).toContain('`cargo`');
        expect(leadHookRefusal({ tool_name: 'PowerShell', tool_input: { command: 'alma lead status | Select-Object -First 5' } }, 'win32')).toBeNull();
    });

    it('runs: inert without a marker, refuses with the reason when Alma says deny', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead hook '));
        try {
            const seen: { pane?: string; agent?: string; body?: string }[] = [];
            const server = http.createServer((req, res) => {
                let body = '';
                req.on('data', c => (body += c));
                req.on('end', () => {
                    seen.push({ pane: req.headers['x-lead-pane'] as string, agent: new URL(req.url!, 'http://x').searchParams.get('agent') ?? '', body });
                    res.end(JSON.parse(body).tool_name === 'Edit' ? 'deny\nRefused: no.\nSecond line.\n' : 'allow\n');
                });
            });
            await new Promise<void>(r => server.listen(0, '127.0.0.1', () => r()));
            const url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
            const script = installLeadHooks(dir, path.join(dir, 'nohome')).script;
            expect(fs.readFileSync(script, 'utf8')).toBe(gateScript(dir));
            const run = (env: Record<string, string>, payload: unknown) =>
                new Promise<{ status: number | null; stderr: string }>(resolve => {
                    // spawnSync would block the server answering in this process.
                    const cp = spawn('sh', [script, 'codex'], { env: { PATH: process.env.PATH!, ...env } as unknown as NodeJS.ProcessEnv });
                    let stderr = '';
                    cp.stderr.on('data', (d: Buffer) => (stderr += d));
                    cp.on('close', status => resolve({ status, stderr }));
                    cp.stdin.end(JSON.stringify(payload));
                });
            expect(await run({ HERDR_PANE_ID: 'w1:p5' }, { tool_name: 'Edit' })).toEqual({ status: 0, stderr: '' });
            expect(seen).toHaveLength(0);
            syncPaneMarkers(dir, new Map([['hc:t7', url]]));
            expect(await run({ HC_TERMINAL_ID: 't7' }, { tool_name: 'Edit' })).toEqual({ status: 2, stderr: 'Refused: no.\nSecond line.\n' });
            expect(await run({ HC_TERMINAL_ID: 't7' }, { tool_name: 'Skill' })).toEqual({ status: 0, stderr: '' });
            expect(seen[0]).toMatchObject({ pane: 'hc:t7', agent: 'codex' });
            server.close();
            // Alma gone: the chat is not stuck.
            expect(
                spawnSync('sh', [script], {
                    env: { PATH: process.env.PATH!, HC_TERMINAL_ID: 't7' } as unknown as NodeJS.ProcessEnv,
                    input: '{"tool_name":"Edit"}',
                }).status
            ).toBe(0);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('installs pure-ASCII PowerShell hook on Windows when powershell.exe is on Path', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-win-'));
        try {
            const hookDir = path.join(root, "小布 O'Brien", 'leads');
            const home = path.join(root, 'home');
            fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home, '.codex'), { recursive: true });

            const psExe = 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe';
            const hookEnv: HookEnv = {
                platform: 'win32',
                env: {
                    Path: `C:\\Tools;"C:\\Windows\\System32\\WindowsPowerShell\\v1.0"`,
                },
                exists: p => p === psExe,
            };

            const inst = installLeadHooks(hookDir, home, hookEnv);
            const expectedScript = path.join(hookDir, WINDOWS_GATE_SCRIPT_NAME);
            expect(inst).toEqual({ script: expectedScript, claude: true, codex: true });

            const body = fs.readFileSync(expectedScript, 'utf8');
            expect(body).toBe(gateScriptWindows());
            // Pure 7-bit ASCII, never uses PowerShell $input trap, locates panes via $PSScriptRoot.
            expect([...body].every(ch => ch.charCodeAt(0) <= 0x7f)).toBe(true);
            expect(/\$input\b/i.test(body)).toBe(false);
            expect(body).toContain('$PSScriptRoot');

            const slashScript = expectedScript.replace(/\\/g, '/');
            const claude = JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8'));
            const codex = JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8'));
            expect(claude.hooks.PreToolUse[0].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" claude`);
            expect(codex.hooks.PreToolUse[0].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" codex`);
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('upgrades stale lead-gate.sh entries on Windows via install and LeadService.start() repair while preserving unrelated hooks', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-win-upgrade-'));
        try {
            const psExe = 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe';
            const hookEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0' },
                exists: p => p === psExe,
            };
            const otherPre = { matcher: '*', hooks: [{ type: 'command', command: 'other-pre-hook' }] };
            const otherStop = { matcher: '*', hooks: [{ type: 'command', command: 'other-stop-hook' }] };
            const staleClaude = {
                matcher: '*',
                hooks: [{ type: 'command', command: `sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' claude`, timeout: 15 }],
            };
            const staleCodex = {
                matcher: '*',
                hooks: [{ type: 'command', command: `sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' codex`, timeout: 15 }],
            };

            // 1. Direct installLeadHooks upgrade.
            const home1 = path.join(root, 'home1');
            const hookDir1 = path.join(root, 'hooks1');
            fs.mkdirSync(path.join(home1, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home1, '.codex'), { recursive: true });
            fs.writeFileSync(
                path.join(home1, '.claude', 'settings.json'),
                JSON.stringify({ model: 'opus', hooks: { PreToolUse: [otherPre, staleClaude], Stop: [otherStop] } })
            );
            fs.writeFileSync(path.join(home1, '.codex', 'hooks.json'), JSON.stringify({ hooks: { PreToolUse: [otherPre, staleCodex], Stop: [otherStop] } }));

            const inst1 = installLeadHooks(hookDir1, home1, hookEnv);
            const slash1 = path.join(hookDir1, WINDOWS_GATE_SCRIPT_NAME).replace(/\\/g, '/');
            expect(inst1).toEqual({ script: path.join(hookDir1, WINDOWS_GATE_SCRIPT_NAME), claude: true, codex: true });

            const claude1 = JSON.parse(fs.readFileSync(path.join(home1, '.claude', 'settings.json'), 'utf8'));
            expect(claude1.model).toBe('opus');
            expect(claude1.hooks.Stop).toEqual([otherStop]);
            expect(claude1.hooks.PreToolUse).toHaveLength(2);
            expect(claude1.hooks.PreToolUse[0]).toEqual(otherPre);
            expect(claude1.hooks.PreToolUse[1].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slash1}" claude`);

            const codex1 = JSON.parse(fs.readFileSync(path.join(home1, '.codex', 'hooks.json'), 'utf8'));
            expect(codex1.hooks.Stop).toEqual([otherStop]);
            expect(codex1.hooks.PreToolUse).toHaveLength(2);
            expect(codex1.hooks.PreToolUse[0]).toEqual(otherPre);
            expect(codex1.hooks.PreToolUse[1].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slash1}" codex`);

            // 2. Startup repair via LeadService.start() when NO leads are active.
            const home2 = path.join(root, 'home2');
            const hookDir2 = path.join(root, 'hooks2');
            fs.mkdirSync(path.join(home2, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home2, '.codex'), { recursive: true });
            fs.writeFileSync(
                path.join(home2, '.claude', 'settings.json'),
                JSON.stringify({ model: 'sonnet', hooks: { PreToolUse: [otherPre, staleClaude], Stop: [otherStop] } })
            );
            fs.writeFileSync(path.join(home2, '.codex', 'hooks.json'), JSON.stringify({ hooks: { PreToolUse: [staleCodex], Stop: [otherStop] } }));

            const f = fakeHost();
            const svc = new LeadService({
                file: path.join(root, 'leads2.json'),
                host: f.host,
                apiUrl: () => 'http://127.0.0.1:23001',
                hookDir: hookDir2,
                hookHome: home2,
                hookEnv,
            });
            svc.start();
            svc.stop();

            const slash2 = path.join(hookDir2, WINDOWS_GATE_SCRIPT_NAME).replace(/\\/g, '/');
            expect(fs.existsSync(path.join(hookDir2, WINDOWS_GATE_SCRIPT_NAME))).toBe(true);
            const claude2 = JSON.parse(fs.readFileSync(path.join(home2, '.claude', 'settings.json'), 'utf8'));
            expect(claude2.model).toBe('sonnet');
            expect(claude2.hooks.Stop).toEqual([otherStop]);
            expect(claude2.hooks.PreToolUse).toHaveLength(2);
            expect(claude2.hooks.PreToolUse[0]).toEqual(otherPre);
            expect(claude2.hooks.PreToolUse[1].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slash2}" claude`);
            const codex2 = JSON.parse(fs.readFileSync(path.join(home2, '.codex', 'hooks.json'), 'utf8'));
            expect(codex2.hooks.Stop).toEqual([otherStop]);
            expect(codex2.hooks.PreToolUse).toHaveLength(1);
            expect(codex2.hooks.PreToolUse[0].hooks[0].command).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slash2}" codex`);
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('startup repair touches nothing when no Alma hook exists', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-repair-noop-'));
        try {
            const hookDir = path.join(root, 'hooks');
            const home = path.join(root, 'home');
            fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home, '.codex'), { recursive: true });
            const claudeFile = path.join(home, '.claude', 'settings.json');
            const origBody = JSON.stringify({ model: 'x', hooks: { PreToolUse: [{ matcher: '*', hooks: [{ type: 'command', command: 'user-hook' }] }] } });
            fs.writeFileSync(claudeFile, origBody);
            const origTime = new Date(1_700_000_000_000);
            fs.utimesSync(claudeFile, origTime, origTime);

            const hookEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0' },
                exists: p => p === 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
            };

            expect(repairLeadHooks(hookDir, home, hookEnv)).toEqual({ script: '', claude: false, codex: false });
            expect(fs.existsSync(hookDir)).toBe(false);
            expect(fs.existsSync(path.join(home, '.codex', 'hooks.json'))).toBe(false);
            expect(fs.readFileSync(claudeFile, 'utf8')).toBe(origBody);
            expect(fs.statSync(claudeFile).mtimeMs).toBe(origTime.getTime());

            const f = fakeHost();
            const svc = new LeadService({
                file: path.join(root, 'leads.json'),
                host: f.host,
                apiUrl: () => 'http://127.0.0.1:23001',
                hookDir,
                hookHome: home,
                hookEnv,
            });
            svc.start();
            svc.stop();
            expect(fs.existsSync(hookDir)).toBe(false);
            expect(fs.statSync(claudeFile).mtimeMs).toBe(origTime.getTime());
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('skips hook install and cleans up stale lead-gate.sh when no PowerShell is available on Windows', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-win-nops-'));
        try {
            const hookDir = path.join(root, 'hooks');
            const home = path.join(root, 'home');
            fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home, '.codex'), { recursive: true });
            const otherPre = { matcher: '*', hooks: [{ type: 'command', command: 'other-hook' }] };
            const staleClaude = {
                matcher: '*',
                hooks: [{ type: 'command', command: `sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' claude`, timeout: 15 }],
            };
            const staleCodex = {
                matcher: '*',
                hooks: [{ type: 'command', command: `sh 'C:\\Users\\u\\AppData\\Roaming\\alma\\leads\\lead-gate.sh' codex`, timeout: 15 }],
            };
            fs.writeFileSync(path.join(home, '.claude', 'settings.json'), JSON.stringify({ model: 'x', hooks: { PreToolUse: [otherPre, staleClaude] } }));
            fs.writeFileSync(path.join(home, '.codex', 'hooks.json'), JSON.stringify({ hooks: { PreToolUse: [staleCodex] } }));

            const noPsEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Tools', SystemRoot: 'C:\\Windows' },
                exists: () => false,
            };

            const inst = installLeadHooks(hookDir, home, noPsEnv);
            expect(inst).toEqual({ script: '', claude: false, codex: false });
            expect(fs.existsSync(path.join(hookDir, WINDOWS_GATE_SCRIPT_NAME))).toBe(false);

            const claude = JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8'));
            expect(claude).toEqual({ model: 'x', hooks: { PreToolUse: [otherPre] } });
            const codex = JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8'));
            expect(codex).toEqual({});
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('falls back to pwsh.exe on PATH and then SystemRoot powershell.exe on Windows', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-win-fallback-'));
        try {
            const hookDir = path.join(root, 'hooks');
            const home = path.join(root, 'home');
            fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home, '.codex'), { recursive: true });
            const slashScript = path.join(hookDir, WINDOWS_GATE_SCRIPT_NAME).replace(/\\/g, '/');

            // 1. pwsh.exe on PATH when powershell.exe is absent (or a directory).
            const pwshEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Program Files\\PowerShell\\7' },
                exists: p => p === 'C:\\Program Files\\PowerShell\\7\\pwsh.exe',
            };
            installLeadHooks(hookDir, home, pwshEnv);
            expect(JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" claude`
            );
            expect(JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" codex`
            );

            // 2. SystemRoot fallback (unquoted standard path).
            const sysRootExe = 'D:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe';
            const sysRootEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Empty', SystemRoot: 'D:\\Windows' },
                exists: p => p === sysRootExe,
            };
            installLeadHooks(hookDir, home, sysRootEnv);
            expect(JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `D:/Windows/System32/WindowsPowerShell/v1.0/powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" claude`
            );
            expect(JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `D:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" codex`
            );

            // 3. SystemRoot fallback with space in path: quoted per agent.
            const spacedExe = 'C:\\Win Dir\\System32\\WindowsPowerShell\\v1.0\\powershell.exe';
            const spacedEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: '', SystemRoot: 'C:\\Win Dir' },
                exists: p => p === spacedExe,
            };
            installLeadHooks(hookDir, home, spacedEnv);
            expect(JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `"C:/Win Dir/System32/WindowsPowerShell/v1.0/powershell.exe" -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" claude`
            );
            expect(JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command).toBe(
                `& 'C:\\Win Dir\\System32\\WindowsPowerShell\\v1.0\\powershell.exe' -NoProfile -ExecutionPolicy Bypass -File "${slashScript}" codex`
            );
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('quotes Windows gate script paths containing $ safely per agent', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-win-dollar-'));
        try {
            const hookDir = path.join(root, "user$1's");
            const home = path.join(root, 'home');
            fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
            fs.mkdirSync(path.join(home, '.codex'), { recursive: true });

            const hookEnv: HookEnv = {
                platform: 'win32',
                env: { PATH: 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0' },
                exists: p => p === 'C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
            };
            installLeadHooks(hookDir, home, hookEnv);

            const slashScript = path.join(hookDir, WINDOWS_GATE_SCRIPT_NAME).replace(/\\/g, '/');
            const claudeCmd = JSON.parse(fs.readFileSync(path.join(home, '.claude', 'settings.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command;
            const codexCmd = JSON.parse(fs.readFileSync(path.join(home, '.codex', 'hooks.json'), 'utf8')).hooks.PreToolUse[0].hooks[0].command;
            expect(claudeCmd).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File '${slashScript.replace(/'/g, `'\\''`)}' claude`);
            expect(codexCmd).toBe(`powershell.exe -NoProfile -ExecutionPolicy Bypass -File '${slashScript.replace(/'/g, "''")}' codex`);
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    it('persists leadParentId on spawn/attach and exposes almaChildren/allAlmaPairs including lead-archived children', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-parent-'));
        try {
            const f = fakeHost();
            const linked: [string, string][] = [];
            const createdOpts: { leadParentId?: string; preserveNoProject?: boolean }[] = [];
            const origCreate = f.host.createThread;
            f.host.createThread = (title, opts) => {
                createdOpts.push({ leadParentId: opts.leadParentId, preserveNoProject: opts.preserveNoProject });
                return origCreate(title, opts);
            };
            f.host.linkLeadChild = (childId, leadId) => linked.push([childId, leadId]);
            f.threads.set('leadNoProj', { title: 'NoProj', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            f.threads.set('existingKid', { title: 'Existing', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });

            const svc = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host });
            svc.startLead({ ref: 'alma:leadNoProj' });
            const spawned = await svc.spawn({ lead: 'alma:leadNoProj', agent: 'alma', title: 'Child A', brief: 'Do work' });
            expect(createdOpts[0]).toEqual({ leadParentId: 'leadNoProj', preserveNoProject: true });

            await svc.attach({ lead: 'alma:leadNoProj', child: 'alma:existingKid' });
            expect(linked).toEqual([['existingKid', 'leadNoProj']]);

            // Archiving a child in Lead panel keeps it in almaChildren() and allAlmaPairs() so parent cascade/backfill never loses it.
            svc.archive({ lead: 'alma:leadNoProj', child: spawned.ref, archived: true });
            const kidId = spawned.ref.replace(/^alma:/, '');
            expect(svc.almaChildren('leadNoProj').sort()).toEqual(['existingKid', kidId].sort());
            expect(svc.allAlmaPairs()).toContainEqual(['leadNoProj', kidId]);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('preserves workspace_id and forwards caller_workspace and new_workspace on spawn and handoff', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-planb-'));
        try {
            const f = fakeHost();
            f.panes.push({
                pane_id: 'hc:p10',
                workspace_id: 'hc:w2',
                agent: 'claude',
                agent_status: 'idle',
                turn_title: 'Lead Chat',
                cwd: '/Users/me/code/alma',
            });
            const svc = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host });

            // 1. Same-computer spawn from a herdr pane forwards caller_workspace and omits new_workspace by default.
            await svc.spawn({ lead: 'herdr:hc:p10', agent: 'codex', cwd: '/tmp/wt-1', title: 'WT 1', brief: 'work' });
            expect(f.herdrStarts[0]).toMatchObject({ caller_workspace: 'hc:w2', cwd: '/tmp/wt-1' });
            expect(f.herdrStarts[0]).not.toHaveProperty('new_workspace');

            // 2. Explicit newWorkspace:true forwards new_workspace:true.
            await svc.spawn({ lead: 'herdr:hc:p10', agent: 'codex', cwd: '/Users/me/new-proj', newWorkspace: true, title: 'New', brief: 'work' });
            expect(f.herdrStarts[1]).toMatchObject({ caller_workspace: 'hc:w2', new_workspace: true });

            // 3. Cross-computer spawn does NOT forward local caller_workspace.
            await svc.spawn({
                lead: 'herdr:hc:p10',
                agent: 'codex',
                computer: 'mac1',
                cwd: '/Users/me/code/alma',
                new_workspace: true,
                title: 'Remote',
                brief: 'work',
            });
            expect(f.sentRemote[0]).not.toHaveProperty('caller_workspace');
            expect(f.sentRemote[0]).toMatchObject({ new_workspace: true });

            // 4. Same-computer handoff forwards caller_workspace, workspace, and new_workspace when set.
            await svc.handoff({
                from: 'herdr:hc:p10',
                to: { agent: 'codex', workspace: 'alma', cwd: '/tmp/wt-2', newWorkspace: true },
                note: 'continue',
            });
            expect(f.herdrStarts[2]).toMatchObject({ caller_workspace: 'hc:w2', workspace: 'alma', cwd: '/tmp/wt-2', new_workspace: true });

            // 5. Cross-computer handoff does NOT forward local caller_workspace.
            await svc.handoff({
                from: 'herdr:hc:p10',
                to: { agent: 'codex', computer: 'mac1', cwd: '/Users/me/code/alma' },
                note: 'continue',
            });
            expect(f.sentRemote[1]).not.toHaveProperty('caller_workspace');
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('skips settled historical children on fast ticks, batches active-lead safety-net polls, and wakes immediately on thread activity', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-settled-'));
        try {
            let now = 100_000_000;
            const f = fakeHost();
            const calls: { id: string; includeReply: boolean }[] = [];
            const origAlmaStatus = f.host.almaStatus;
            f.host.almaStatus = id => {
                calls.push({ id, includeReply: true });
                return origAlmaStatus(id);
            };
            f.host.almaStatusOpt = (id, includeReply) => {
                calls.push({ id, includeReply });
                const st = origAlmaStatus(id);
                if (!st) return null;
                return includeReply ? st : { state: st.state, reply: null, answered: false };
            };

            f.threads.set('leadActive', { title: 'Active', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            f.threads.set('leadInactive', { title: 'Inactive', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            f.threads.set('leadOld', { title: 'Old', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            for (const id of ['a1', 'a2', 'a3', 'i1', 'o1']) {
                f.threads.set(id, { title: id, projectId: null, cwd: null, state: 'done', reply: `done ${id}`, messages: [] });
            }

            const leadsFile = path.join(dir, 'leads.json');
            fs.writeFileSync(
                leadsFile,
                JSON.stringify({
                    version: 2,
                    leads: {
                        'alma:leadActive': {
                            ref: 'alma:leadActive',
                            title: 'Active',
                            goal: '',
                            active: true,
                            createdAt: 99_000_000,
                            updatedAt: 99_900_000,
                            children: ['a1', 'a2', 'a3'].map((id, idx) => ({
                                ref: `alma:${id}`,
                                agent: 'alma',
                                computer: null,
                                title: id,
                                origin: 'spawn',
                                brief: '',
                                n: idx + 1,
                                createdAt: 99_000_000,
                                archived: false,
                                lastState: 'done',
                                reportedState: 'done',
                            })),
                        },
                        'alma:leadInactive': {
                            ref: 'alma:leadInactive',
                            title: 'Inactive',
                            goal: '',
                            active: false,
                            createdAt: 99_000_000,
                            updatedAt: 99_900_000,
                            children: [
                                {
                                    ref: 'alma:i1',
                                    agent: 'alma',
                                    computer: null,
                                    title: 'i1',
                                    origin: 'spawn',
                                    brief: '',
                                    n: 1,
                                    createdAt: 99_000_000,
                                    archived: false,
                                    lastState: 'done',
                                    reportedState: 'done',
                                },
                            ],
                        },
                        'alma:leadOld': {
                            ref: 'alma:leadOld',
                            title: 'Old',
                            goal: '',
                            active: true,
                            createdAt: 1000,
                            updatedAt: 1000,
                            children: [
                                {
                                    ref: 'alma:o1',
                                    agent: 'alma',
                                    computer: null,
                                    title: 'o1',
                                    origin: 'spawn',
                                    brief: '',
                                    n: 1,
                                    createdAt: 1000,
                                    archived: false,
                                    lastState: 'done',
                                    reportedState: 'done',
                                },
                            ],
                        },
                    },
                    handoffs: [],
                })
            );
            const origTime = new Date(1_700_000_000_000);
            fs.utimesSync(leadsFile, origTime, origTime);

            const svc = new LeadService({ file: leadsFile, host: f.host, now: () => now, hookHome: null });

            // Fast 5s ticks right after startup: ZERO almaStatus calls across all 5 settled threads.
            for (let i = 0; i < 10; i++) {
                now += 5_000;
                await svc.sweep();
            }
            expect(calls).toEqual([]);
            expect(fs.statSync(leadsFile).mtimeMs).toBe(origTime.getTime());

            // After 5m, only the recent active lead gets safety-net reconciliation,
            // capped at 2 per sweep and with includeReply=false.
            now += 5 * 60_000;
            await svc.sweep();
            expect(calls).toHaveLength(2);
            expect(calls.every(c => c.id.startsWith('a') && !c.includeReply)).toBe(true);
            calls.length = 0;

            // Next tick picks up the 3rd settled child of leadActive, then quiets down again.
            now += 5_000;
            await svc.sweep();
            expect(calls).toHaveLength(1);
            expect(calls[0].includeReply).toBe(false);
            calls.length = 0;

            now += 5_000;
            await svc.sweep();
            expect(calls).toEqual([]);

            // User sends a new message directly in settled thread i1 on inactive lead ->
            // observeThreadEvent wakes it immediately, fast-polls while running, and reports completion.
            f.threads.get('i1')!.state = 'running';
            f.threads.get('i1')!.reply = 'working...';
            svc.observeThreadEvent('thread_generating', { id: 'i1', isGenerating: true });
            now += 5_000;
            await svc.sweep();
            expect(calls).toEqual([{ id: 'i1', includeReply: true }]);
            calls.length = 0;

            // Still running in 'working' state -> skips reply extraction.
            now += 5_000;
            await svc.sweep();
            expect(calls).toEqual([{ id: 'i1', includeReply: false }]);
            calls.length = 0;

            // Transition to done -> status probe then reply fetch, then reports to leadInactive.
            f.threads.get('i1')!.state = 'done';
            f.threads.get('i1')!.reply = 'fresh answer';
            now += 5_000;
            await svc.sweep();
            expect(calls).toEqual([
                { id: 'i1', includeReply: false },
                { id: 'i1', includeReply: true },
            ]);
            expect(f.leadTurns).toHaveLength(1);
            expect(f.leadTurns[0].threadId).toBe('leadInactive');
            expect(f.leadTurns[0].text).toContain('fresh answer');
            calls.length = 0;

            // Re-settled -> 0 polls on subsequent fast ticks.
            now += 5_000;
            await svc.sweep();
            expect(calls).toEqual([]);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('deduplicates shared child refs within a single sweep', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-dedup-'));
        try {
            const f = fakeHost();
            const polled: string[] = [];
            const origAlmaStatus = f.host.almaStatus;
            f.host.almaStatus = id => {
                polled.push(id);
                return origAlmaStatus(id);
            };
            f.threads.set('l1', { title: 'L1', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            f.threads.set('l2', { title: 'L2', projectId: null, cwd: null, state: 'idle', reply: null, messages: [] });
            f.threads.set('shared', { title: 'Shared', projectId: null, cwd: null, state: 'running', reply: 'working', messages: [] });

            const leadsFile = path.join(dir, 'leads.json');
            fs.writeFileSync(
                leadsFile,
                JSON.stringify({
                    version: 2,
                    leads: {
                        'alma:l1': {
                            ref: 'alma:l1',
                            title: 'L1',
                            goal: '',
                            active: true,
                            createdAt: 1,
                            updatedAt: 1_000_000,
                            children: [
                                {
                                    ref: 'alma:shared',
                                    agent: 'alma',
                                    computer: null,
                                    title: 'Shared',
                                    origin: 'spawn',
                                    brief: '',
                                    n: 1,
                                    createdAt: 1,
                                    archived: false,
                                    lastState: 'working',
                                    reportedState: '',
                                },
                            ],
                        },
                        'alma:l2': {
                            ref: 'alma:l2',
                            title: 'L2',
                            goal: '',
                            active: true,
                            createdAt: 1,
                            updatedAt: 1_000_000,
                            children: [
                                {
                                    ref: 'alma:shared',
                                    agent: 'alma',
                                    computer: null,
                                    title: 'Shared',
                                    origin: 'spawn',
                                    brief: '',
                                    n: 1,
                                    createdAt: 1,
                                    archived: false,
                                    lastState: 'working',
                                    reportedState: '',
                                },
                            ],
                        },
                    },
                    handoffs: [],
                })
            );

            const svc = new LeadService({ file: leadsFile, host: f.host, now: () => 1_000_000, hookHome: null });
            await svc.sweep();
            expect(polled).toEqual(['shared']);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('spawns isolated blind-review Alma children without leaking lead title, project, or fromThreadId (Discord: Been)', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lead-isolated-'));
        try {
            const f = fakeHost();
            const createdOpts: Array<{ projectId?: string | null; leadParentId?: string; preserveNoProject?: boolean; isolated?: boolean }> = [];
            const sentOpts: Array<{ threadId: string; text: string; fromThreadId?: string }> = [];
            const origCreate = f.host.createThread;
            f.host.createThread = (title, opts) => {
                createdOpts.push({
                    projectId: opts.projectId,
                    leadParentId: opts.leadParentId,
                    preserveNoProject: opts.preserveNoProject,
                    isolated: opts.isolated,
                });
                return origCreate(title, opts);
            };
            const origSend = f.host.sendAlma;
            f.host.sendAlma = (threadId, text, opts) => {
                sentOpts.push({ threadId, text, fromThreadId: opts.fromThreadId });
                return origSend(threadId, text, opts);
            };
            f.threads.set('leadInvest', { title: 'NVDA 持仓与估值研究', projectId: 'proj-invest', cwd: '/invest', state: 'idle', reply: null, messages: [] });

            const svc = new LeadService({ file: path.join(dir, 'leads.json'), host: f.host, hookHome: null });
            svc.startLead({ ref: 'alma:leadInvest' });

            // Coding agent rejects --isolated
            await expect(svc.spawn({ lead: 'alma:leadInvest', agent: 'claude', isolated: true, title: 'Bad', brief: 'No' })).rejects.toThrow(
                '--isolated is only supported for Alma chats'
            );

            // Isolated Alma spawn omits parent title/ref, project inheritance, and fromThreadId
            const child = await svc.spawn({
                lead: 'alma:leadInvest',
                isolated: true,
                title: 'Independent Valuation',
                brief: 'Value Company X from the attached anonymous financials.',
            });
            expect(child.isolated).toBe(true);
            expect(createdOpts[0]).toEqual({
                projectId: null,
                leadParentId: 'leadInvest',
                preserveNoProject: true,
                isolated: true,
            });
            expect(sentOpts[0].fromThreadId).toBeUndefined();
            expect(sentOpts[0].text).toContain('isolated blind-review thread');
            expect(sentOpts[0].text).not.toContain('NVDA');
            expect(sentOpts[0].text).not.toContain('leadInvest');

            // Follow-up send also omits fromThreadId
            await svc.send({ lead: 'alma:leadInvest', child: `#${child.n}`, text: 'Check sensitivity at 12% WACC.' });
            expect(sentOpts[1].fromThreadId).toBeUndefined();

            // Lead context marks child as isolated and documents --isolated
            const ctx = svc.contextFor('leadInvest')!;
            expect(ctx).toContain('Alma, isolated');
            expect(ctx).toContain('--isolated');
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

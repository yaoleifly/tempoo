import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
    applyOutcome,
    carried,
    churnByDir,
    commanderBrief,
    emptyStats,
    nextCallsign,
    planSlots,
    rankOf,
    regionOf,
    staff,
    titleCase,
    type Op,
    type Scan,
    type Squad,
    type Unit,
} from './core';
import { LegionService, type LegionHost } from './legion';
import { LEGION_SKILL_BODY } from './skill';

const unit = (over: Partial<Unit>): Unit => ({
    id: over.callsign ?? 'u',
    callsign: 'alpha',
    role: 'eng',
    agent: 'claude',
    notes: [],
    stats: emptyStats(),
    createdAt: 0,
    ...over,
});

describe('legion core', () => {
    it('ranks by wins, and from Lieutenant up by success rate too', () => {
        expect(rankOf({ ops: 0, wins: 0, reworks: 0, minutes: 0 })).toBe(0);
        expect(rankOf({ ops: 1, wins: 1, reworks: 0, minutes: 0 })).toBe(1);
        expect(rankOf({ ops: 6, wins: 6, reworks: 0, minutes: 0 })).toBe(3);
        expect(rankOf({ ops: 10, wins: 10, reworks: 0, minutes: 0 })).toBe(4);
        // 10 wins of 20: stuck at Second Lieutenant.
        expect(rankOf({ ops: 20, wins: 10, reworks: 0, minutes: 0 })).toBe(3);
        expect(rankOf({ ops: 30, wins: 30, reworks: 0, minutes: 0 })).toBe(7);
    });

    it('hands out the first free NATO callsign, then numbered ones', () => {
        expect(nextCallsign([])).toBe('alpha');
        expect(nextCallsign(['alpha', 'Bravo'])).toBe('charlie');
        const all = ['alpha', 'bravo', 'charlie', 'delta', 'echo', 'foxtrot', 'golf', 'hotel', 'india', 'juliett', 'kilo', 'lima', 'mike'];
        const more = ['november', 'oscar', 'papa', 'quebec', 'romeo', 'sierra', 'tango', 'uniform', 'victor', 'whiskey', 'xray', 'yankee', 'zulu'];
        expect(nextCallsign([...all, ...more])).toBe('alpha-2');
    });

    it('reads manifests as regions with their test command', () => {
        expect(regionOf(new Set(['go.mod']))).toEqual({ kind: 'go', test: 'go test ./...' });
        expect(regionOf(new Set(['package.json', 'pnpm-lock.yaml']), { devDependencies: { vitest: '1' } })).toEqual({ kind: 'node', test: 'pnpm exec vitest run' });
        expect(regionOf(new Set(['package.json']), { scripts: { test: 'echo "Error: no test specified" && exit 1' } })).toEqual({ kind: 'node' });
        expect(regionOf(new Set(['package.json']), { scripts: { test: 'jest' } })).toEqual({ kind: 'node', test: 'npm test' });
        expect(regionOf(new Set(['gradlew', 'build.gradle.kts']))).toEqual({ kind: 'gradle', test: './gradlew test' });
        expect(regionOf(new Set(['project.yml']))).toEqual({ kind: 'xcode' });
        expect(regionOf(new Set(['README.md']))).toBeNull();
    });

    it('counts changed files per top-level folder', () => {
        const m = churnByDir('\nserver/a.go\nserver/b.go\n\napp/x.ts\nREADME.md\n');
        expect(m.get('server')).toBe(2);
        expect(m.get('app')).toBe(1);
        expect(m.get('')).toBe(1);
    });

    const scan: Scan = {
        name: 'shop',
        regions: [
            { dir: '', kind: 'node', test: 'pnpm test', churn: 3 },
            { dir: 'server', kind: 'go', test: 'go test ./...', churn: 40 },
            { dir: 'web', kind: 'node', test: 'pnpm test', churn: 25 },
            { dir: 'ios', kind: 'xcode', churn: 5 },
            { dir: 'old', kind: 'go', test: 'go test ./...', churn: 0 },
        ],
        agents: ['claude', 'codex'],
        computers: [],
    };

    it('standard: commander, scout, an engineer per busiest region, a reviewer on another agent', () => {
        const plan = planSlots(scan, 'standard');
        expect(plan.map(p => p.role)).toEqual(['cmd', 'sco', 'eng', 'eng', 'eng', 'rev']);
        expect(plan.filter(p => p.role === 'eng').map(p => p.area)).toEqual(['server', 'web', 'ios']);
        expect(plan.filter(p => p.role === 'eng').map(p => p.agent)).toEqual(['claude', 'codex', 'claude']);
        expect(plan.find(p => p.role === 'rev')!.agent).toBe('codex');
        expect(plan[0].agent).toBe('alma');
    });

    it('light and assault', () => {
        expect(planSlots(scan, 'light').map(p => p.role)).toEqual(['cmd', 'eng', 'rev']);
        const a = planSlots(scan, 'assault');
        expect(a.map(p => p.role)).toEqual(['cmd', 'eng', 'eng', 'eng', 'rev']);
        expect(a.filter(p => p.role === 'eng').every(p => p.area === '')).toBe(true);
    });

    it('with no coding agent installed, everyone is Alma', () => {
        const plan = planSlots({ ...scan, agents: [] }, 'light');
        expect(plan.every(p => p.agent === 'alma')).toBe(true);
    });

    it('staffs veterans first (best rank), recruits the rest', () => {
        const vet = unit({ id: 'v', callsign: 'bravo', role: 'eng', stats: { ops: 3, wins: 3, reworks: 0, minutes: 0 } });
        const green = unit({ id: 'g', callsign: 'charlie', role: 'eng' });
        const plan = planSlots(scan, 'light');
        let n = 0;
        const { slots, recruits } = staff(plan, [green, vet], (role, agent, callsign) => unit({ id: `r${n++}`, role, agent, callsign }));
        expect(slots[1].unitId).toBe('v');
        expect(recruits.map(r => r.role)).toEqual(['cmd', 'rev']);
        expect(recruits.map(r => r.callsign)).toEqual(['alpha', 'delta']);
    });

    it('applies an outcome and reports promotions', () => {
        const u = unit({ callsign: 'bravo' });
        const op = { reworks: { bravo: 1 } } as unknown as Op;
        expect(applyOutcome([u], op, true, 12)).toEqual({ bravo: 1 });
        expect(u.stats).toEqual({ ops: 1, wins: 1, reworks: 1, minutes: 12 });
    });

    it('briefs the commander with every member’s spawn line', () => {
        const cmd = unit({ id: 'a', callsign: 'alpha', role: 'cmd', agent: 'alma' });
        const eng = unit({ id: 'b', callsign: 'bravo', role: 'eng', agent: 'codex', model: 'gpt-5' });
        const text = commanderBrief({
            op: { id: 'op_1', squadId: 's', task: 'Add dark mode', lead: '', state: 'active', startedAt: 0, debriefs: [], reworks: {} },
            squad: {
                id: 's',
                name: 'shop squad',
                cwd: '/code/shop',
                formation: 'pincer',
                slots: [],
                orders: { budget: 5, timeLimit: 60, askOnlyForPermissions: true, worktrees: true, noPushMain: true },
                objectives: [{ cmd: 'go test ./...', dir: 'server' }],
                createdAt: 0,
                updatedAt: 0,
            },
            members: [
                { unit: cmd, slot: { unitId: 'a' } },
                { unit: eng, slot: { unitId: 'b', area: 'server' } },
            ],
        });
        expect(text).toContain('Task: Add dark mode');
        expect(text).toContain('<legion-op id="op_1">');
        expect(text).toContain('alma legion spawn <callsign>');
        expect(text).toContain('alma legion plan --file -');
        expect(text).toContain('Bravo — engineer, Codex · gpt-5, owns server');
        expect(text).toContain('`(cd server && go test ./...)`');
        expect(text).toContain('alma legion debrief');
        expect(text).not.toContain('Alpha —');
    });

    it('the bundled skill is the managed one', () => {
        const bundled = fs.readFileSync(path.join(__dirname, '../skills/bundled/legion/SKILL.md'), 'utf8');
        expect(bundled.slice(bundled.indexOf('# Legion'))).toBe(LEGION_SKILL_BODY);
    });
});

describe('LegionService', () => {
    let dir: string;
    let proj: string;
    let leads: { ref: string; goal: string }[];
    let sent: { threadId: string; text: string }[];
    let svc: LegionService;

    const host = (): LegionHost => ({
        project: id => (id === 'p1' ? { id: 'p1', name: 'shop', cwd: proj } : null),
        projectAt: cwd => (cwd === proj ? { id: 'p1', name: 'shop', cwd: proj } : null),
        installedAgents: async () => ['claude', 'codex'],
        computers: async () => [],
        createThread: () => 'T1',
        sendAlma: async (threadId, text) => {
            sent.push({ threadId, text });
            return { status: 200, body: {} };
        },
        startLead: b => {
            leads.push({ ref: b.ref, goal: b.goal });
            return { ref: b.ref, title: 'x' };
        },
    });

    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'legion-'));
        proj = path.join(dir, 'shop');
        fs.mkdirSync(path.join(proj, 'server'), { recursive: true });
        fs.mkdirSync(path.join(proj, 'web'), { recursive: true });
        fs.mkdirSync(path.join(proj, 'node_modules', 'x'), { recursive: true });
        fs.writeFileSync(path.join(proj, 'server', 'go.mod'), 'module x\n');
        fs.writeFileSync(path.join(proj, 'web', 'package.json'), JSON.stringify({ scripts: { test: 'vitest run' } }));
        fs.writeFileSync(path.join(proj, 'node_modules', 'x', 'package.json'), '{}');
        leads = [];
        sent = [];
        svc = new LegionService({ file: path.join(dir, 'legion.json'), host: host() });
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    it('scaffolds a squad from the project, and undo takes it and its recruits back', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        expect(s.name).toBe('shop squad');
        expect(s.formation).toBe('pincer');
        expect(s.slots.map(x => x.unit!.role)).toEqual(['cmd', 'sco', 'eng', 'eng', 'rev']);
        expect(s.slots.map(x => x.area).filter(Boolean).sort()).toEqual(['server', 'web']);
        expect(s.objectives).toEqual([
            { cmd: 'go test ./...', dir: 'server' },
            { cmd: 'npm test', dir: 'web' },
        ]);
        expect(s.slots.every(x => x.recruit)).toBe(true);
        expect(svc.roster().units).toHaveLength(5);
        // It survives a restart.
        const again = new LegionService({ file: path.join(dir, 'legion.json'), host: host() });
        expect(again.squads().squads).toHaveLength(1);

        const light = await svc.scaffold({ squad: s.id, template: 'light' });
        expect(light.formation).toBe('cover');
        expect(light.slots).toHaveLength(3);
        expect(svc.roster().units).toHaveLength(3);

        const r = svc.undo({ squad: s.id });
        expect(r.removed.sort()).toEqual(['alpha', 'bravo', 'charlie'].sort());
        expect(svc.squads().squads).toHaveLength(0);
        expect(svc.roster().units).toHaveLength(0);
    });

    it('a chat in another project does not get the only squad there is (X: @0x0000001b)', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        const other = path.join(dir, 'blog');
        const tree = path.join(dir, 'shop-fix');
        const gitDir = path.join(proj, '.git', 'worktrees', 'shop-fix');
        for (const d of [other, `${proj}-old`, path.join(tree, 'server'), gitDir]) fs.mkdirSync(d, { recursive: true });
        fs.writeFileSync(path.join(tree, '.git'), `gitdir: ${gitDir}\n`);
        for (const cwd of [other, `${proj}-old`, dir]) {
            expect(() => svc.squad({ cwd })).toThrow(`no squad for ${cwd}`);
            await expect(svc.deploy({ cwd, task: 'Write a post', lead: 'alma:t1' })).rejects.toThrow('shop squad');
        }
        expect(svc.ops().ops).toHaveLength(0);
        fs.symlinkSync(proj, path.join(dir, 'link'));
        // The folder, one in it, a link to it, a git worktree of it.
        for (const cwd of [proj, path.join(proj, 'server'), path.join(dir, 'link', 'web'), tree, path.join(tree, 'server')]) expect(svc.squad({ cwd }).id).toBe(s.id);
        // By name from anywhere, and the only one for a caller that is nowhere.
        expect(svc.squad({ cwd: other, squad: 'shop squad' }).id).toBe(s.id);
        expect(svc.squad({}).id).toBe(s.id);
        const b = await svc.scaffold({ cwd: other });
        expect(b.id).not.toBe(s.id);
        expect(svc.squad({ cwd: other }).id).toBe(b.id);
    });

    it('a second scaffold uses the first one’s units as veterans; undo keeps them', async () => {
        const a = await svc.scaffold({ cwd: proj, template: 'light' });
        svc.updateSquad({ squad: a.id, name: 'mine' });
        const b = await svc.scaffold({ cwd: proj, template: 'light' });
        expect(b.slots.every(x => !x.recruit)).toBe(true);
        expect(b.name).toBe('shop squad');
        svc.undo({ squad: b.id });
        expect(svc.roster().units).toHaveLength(3);
        expect(() => svc.undo({ squad: a.id })).toThrow(/fresh scaffold/);
    });

    it('the commander starts on its own thinking effort, in an Alma chat and in herdr (Discord: jym)', async () => {
        const made: { model?: string; effort?: string }[] = [];
        const told: ({ model?: string; reasoningEffort?: string } | undefined)[] = [];
        const herdr: { args?: string[]; reasoningEffort?: string }[] = [];
        const own = new LegionService({
            file: path.join(dir, 'legion.json'),
            host: {
                ...host(),
                createThread: (_t, opts) => {
                    made.push({ model: opts.model, effort: opts.effort });
                    return 'T1';
                },
                sendAlma: async (_id, _text, opts) => {
                    told.push(opts);
                    return { status: 200, body: {} };
                },
                startHerdr: async b => {
                    herdr.push({ args: b.args, reasoningEffort: b.reasoningEffort });
                    return 'p9';
                },
            },
        });
        const s = await own.scaffold({ projectId: 'p1', template: 'light' });
        const cmd = s.slots.find(sl => sl.unit?.role === 'cmd')!.unit!;
        own.updateUnit({ unit: cmd.callsign, agent: 'alma', model: 'magpie:opus', effort: 'xhigh' });
        const d = await own.deploy({ squad: s.id, task: 'Effort A' });
        expect(made).toEqual([{ model: 'magpie:opus', effort: 'xhigh' }]);
        expect(told).toEqual([{ model: 'magpie:opus', reasoningEffort: 'xhigh' }]);
        await own.debrief({ op: d.op.id, end: true });

        own.updateUnit({ unit: cmd.callsign, agent: 'claude', model: 'opus', effort: 'max' });
        await own.deploy({ squad: s.id, task: 'Effort B' });
        expect(herdr).toEqual([{ args: ['--model', 'opus'], reasoningEffort: 'max' }]);
    });

    it('takes a callsign in any language, not one a command would misread (X: KoKoQwQ46)', () => {
        expect(svc.recruit({ role: 'eng', agent: 'claude', callsign: ' 小明 ' }).callsign).toBe('小明');
        expect(svc.recruit({ role: 'eng', agent: 'claude', callsign: 'Éloïse-2' }).callsign).toBe('éloïse-2');
        expect(svc.updateUnit({ unit: 'éloïse-2', callsign: 'たろう' }).callsign).toBe('たろう');
        expect(() => svc.updateUnit({ unit: 'たろう', callsign: '小明' })).toThrow(/小明 is already on the roster/);
        for (const bad of ['小 明', '小/明', '小:明', '-明', '1号', '"明"', '明\n明', '明'.repeat(25)]) {
            expect(() => svc.recruit({ role: 'eng', agent: 'claude', callsign: bad })).toThrow(/a callsign is up to 24 letters/);
            expect(() => svc.updateUnit({ unit: 'たろう', callsign: bad })).toThrow(/a callsign is up to 24 letters/);
        }
    });

    it('deploys into a new commander chat and debriefs to a win with promotions', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        svc.updateSquad({ squad: s.id, objectives: ['true', { cmd: 'test -f go.mod', dir: 'server' }] });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        expect(d.lead).toBe('alma:T1');
        expect(leads).toEqual([{ ref: 'alma:T1', goal: 'Ship it' }]);
        expect(sent[0].text).toContain(`<legion-op id="${d.op.id}">`);
        await expect(svc.deploy({ squad: s.id, task: 'again' })).rejects.toThrow(/already in operation/);

        const r = await svc.debrief({ op: d.op.id, rework: 'bravo' });
        expect(r.runs.every(x => x.ok)).toBe(true);
        expect(r.op.state).toBe('won');
        expect(r.op.mvp).toBe('bravo');
        expect(r.text).toContain('won');
        expect(Object.values(r.op.promotions!)).toEqual([1, 1, 1]);
        expect(svc.roster().units.every(u => u.rankName === 'Corporal')).toBe(true);
    });

    it('a failing objective keeps the operation going; --end --lost loses it, --end alone stops it', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        svc.updateSquad({ squad: s.id, objectives: ['echo boom; exit 3'] });
        const d = await svc.deploy({ squad: s.id, task: 'Fix it', lead: 'herdr:hc:t1', self: true });
        expect(sent).toHaveLength(0);
        expect(d.brief).toContain('Task: Fix it');
        const r = await svc.debrief({ lead: 'herdr:hc:t1' });
        expect(r.op.state).toBe('active');
        expect(r.runs[0]).toMatchObject({ ok: false, code: 3 });
        expect(r.runs[0].tail).toContain('boom');
        expect(r.text).toContain('1 of 1 objectives failed');
        const end = await svc.debrief({ op: d.op.id, end: 'blocked on API keys', lost: true });
        expect(end.op.state).toBe('lost');
        expect(end.text).toContain('ended as lost');
        expect(svc.roster().units.every(u => u.stats.ops === 1 && u.stats.wins === 0)).toBe(true);
        const d2 = await svc.deploy({ squad: s.id, task: 'Try again', lead: 'herdr:hc:t1', self: true });
        const stop = await svc.debrief({ op: d2.op.id, end: 'plan changed' });
        expect(stop.op.state).toBe('ended');
        expect(stop.text).toContain('not counted as lost');
        expect(svc.roster().units.every(u => u.stats.ops === 1 && u.stats.wins === 0)).toBe(true);
    });

    it('keeps objectives inside the project', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        expect(() => svc.updateSquad({ squad: s.id, objectives: [{ cmd: 'ls', dir: '../x' }] })).toThrow(/inside the project/);
    });
});

describe('LegionService: the battle', () => {
    let dir: string;
    let proj: string;
    let svc: LegionService;
    let now: number;
    let children: { ref: string; n: number; title: string; state: string; lastReply: string | null }[];
    let spawned: Record<string, unknown>[];
    let sentTo: { child: string; text: string }[];
    let told: { ref: string; text: string }[];
    let busy: boolean;
    let pushes: { title: string; body: string }[];
    let costs: Record<string, number>;

    const host = (): LegionHost => ({
        project: id => (id === 'p1' ? { id: 'p1', name: 'shop', cwd: proj } : null),
        projectAt: cwd => (cwd === proj ? { id: 'p1', name: 'shop', cwd: proj } : null),
        installedAgents: async () => ['claude', 'codex'],
        computers: async () => [],
        createThread: () => 'T1',
        sendAlma: async () => ({ status: 200, body: {} }),
        startLead: b => ({ ref: b.ref, title: 'x' }),
        leadStatus: () => ({ children }),
        leadSpawn: async b => {
            spawned.push(b);
            const c = { ref: `herdr:p${children.length + 1}`, n: children.length + 1, title: String(b.title), state: 'starting', lastReply: null };
            children.push(c);
            return c;
        },
        leadSend: async b => {
            sentTo.push({ child: b.child, text: b.text });
            return { ok: true };
        },
        tell: async (ref, text) => {
            if (busy) return false;
            told.push({ ref, text });
            return true;
        },
        notify: n => pushes.push({ title: n.title, body: n.body }),
        costOf: async ref => costs[ref] ?? null,
        changes: async () => ({ files: 7, branches: ['legion/bravo'] }),
    });

    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'legion-b-'));
        proj = path.join(dir, 'shop');
        fs.mkdirSync(path.join(proj, 'server'), { recursive: true });
        fs.mkdirSync(path.join(proj, 'web'), { recursive: true });
        fs.writeFileSync(path.join(proj, 'server', 'go.mod'), 'module x\n');
        fs.writeFileSync(path.join(proj, 'web', 'package.json'), JSON.stringify({ scripts: { test: 'vitest run' } }));
        now = 1_000_000;
        children = [];
        spawned = [];
        sentTo = [];
        told = [];
        busy = false;
        pushes = [];
        costs = {};
        svc = new LegionService({ file: path.join(dir, 'legion.json'), host: host(), now: () => now, tickMs: 60_000 });
    });
    afterEach(() => {
        svc.stop();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    const plan = {
        rounds: [
            { title: 'Interfaces', tasks: [{ callsign: 'charlie', what: 'API types', area: 'server', est: 10 }] },
            { title: 'Build', tasks: [{ callsign: 'charlie', what: 'handlers', area: 'server' }, { callsign: 'delta', what: 'pages', area: 'web' }] },
        ],
        conflicts: [{ path: 'shared/types.ts', callsigns: ['charlie', 'delta'] }],
    };

    it('an operation from before the battle map gets one, its members holding their regions', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        svc.stop();
        const file = path.join(dir, 'legion.json');
        const saved = JSON.parse(fs.readFileSync(file, 'utf8'));
        delete saved.ops[0].board;
        saved.ops[0].members[0].area = 'web';
        fs.writeFileSync(file, JSON.stringify(saved));
        svc = new LegionService({ file, host: host(), now: () => now, tickMs: 60_000 });
        expect(svc.op({ op: d.op.id }).op.board).toBeUndefined();
        await svc.mapOld();
        const board = svc.op({ op: d.op.id }).op.board!;
        expect(board.regions.map(r => r.dir).sort()).toEqual(['server', 'web']);
        expect(board.regions.find(r => r.dir === 'web')!.owner).toBe(saved.ops[0].members[0].callsign);
        expect(JSON.parse(fs.readFileSync(file, 'utf8')).ops[0].board.regions).toHaveLength(2);
    });

    it('scout, plan, the user’s go, rounds, members watched, a won debrief with history and perks', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        svc.updateSquad({ squad: s.id, objectives: ['true'] });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        expect(d.op.phase).toBe('briefing');
        expect(d.op.members!.map(m => m.callsign)).toEqual(['bravo', 'charlie', 'delta', 'echo']);
        expect(d.op.board!.regions.map(r => r.dir).sort()).toEqual(['server', 'web']);
        expect(d.op.board!.regions.every(r => !r.scouted)).toBe(true);

        // Only the scout may start before the go.
        await expect(svc.spawn({ op: d.op.id, callsign: 'charlie', text: 'go' })).rejects.toThrow(/briefing is not confirmed/);
        const sc = await svc.spawn({ op: d.op.id, callsign: 'bravo', text: 'Map the code' });
        expect(sc).toMatchObject({ n: 1, callsign: 'bravo', title: 'Bravo: Map the code' });
        expect(spawned[0]).toMatchObject({ lead: 'alma:T1', agent: 'claude', cwd: proj, newWorkspace: true });
        svc.scouted({ op: d.op.id, files: 120, dirs: ['server'] });
        expect(svc.op({ op: d.op.id }).op.board!.regions.find(r => r.dir === 'server')!.scouted).toBe(true);

        const p = svc.plan({ op: d.op.id, plan: JSON.stringify(plan) });
        expect(p.wait).toBe(true);
        expect(p.op.rounds).toHaveLength(2);
        expect(p.op.estimate!.minutes).toBeGreaterThan(10);
        expect(pushes.at(-1)!.title).toBe('shop squad');
        expect(() => svc.round({ op: d.op.id })).toThrow(/briefing/);

        // The user picks an owner for the conflict and says go; the commander hears it.
        expect(() => svc.confirm({ op: d.op.id, choices: { c1: 'owner:zulu' } })).toThrow(/not a choice/);
        const go = svc.confirm({ op: d.op.id, choices: { c1: 'owner:charlie' } });
        expect(go.op.phase).toBe('battle');
        await svc.flushTells();
        expect(told.at(-1)!.text).toContain('GO');
        expect(told.at(-1)!.text).toContain('shared/types.ts: only Charlie changes it');

        expect(svc.round({ op: d.op.id })).toMatchObject({ round: 1, title: 'Interfaces' });
        await svc.spawn({ op: d.op.id, callsign: 'charlie', text: 'API types' });
        expect(String(spawned.at(-1)!.brief)).toContain('alma legion report "<one line>"');
        svc.report({ ref: 'herdr:p2', text: 'Halfway through API types', dir: 'server', progress: 0.5 });
        svc.report({ lead: 'herdr:p2', callsign: 'Charlie', text: 'Schema done' });
        svc.report({ op: d.op.id, ref: 'herdr:p2', text: 'Tests written' });
        expect(() => svc.report({ ref: 'herdr:p2', callsign: 'delta', text: 'spoof' })).toThrow(/report only for your own callsign/);
        expect(() => svc.report({ op: d.op.id, ref: 'herdr:p2', callsign: 'delta', text: 'spoof' })).toThrow(/report only for your own callsign/);
        expect(() => svc.take({ lead: 'herdr:p2', callsign: 'charlie', dir: 'server' })).toThrow(/which operation/);
        expect(svc.op({ op: d.op.id }).progress.charlie).toBe(0.5);
        svc.report({ op: d.op.id, ref: 'alma:T1', callsign: 'charlie', text: 'Commander relay' });
        expect(svc.op({ op: d.op.id }).op.feed?.at(-1)).toMatchObject({ kind: 'report', who: 'charlie', text: 'Commander relay' });
        await expect(svc.spawn({ op: d.op.id, callsign: 'charlie', text: 'again' })).rejects.toThrow(/already at work/);

        // Lead reports the children's states: working, then waiting on the user.
        children[1].state = 'working';
        now += 60_000;
        await svc.tick();
        let v = svc.op({ op: d.op.id });
        expect(v.op.members!.find(m => m.callsign === 'charlie')!.state).toBe('working');
        expect(v.op.board!.regions.find(r => r.dir === 'server')!.state).toBe('active');
        children[1].state = 'needs_you';
        children[1].lastReply = 'Which auth header?';
        now += 60_000;
        await svc.tick();
        v = svc.op({ op: d.op.id });
        const ask = v.op.asks!.find(a => a.auto)!;
        expect(ask).toMatchObject({ from: 'charlie', text: 'Which auth header?' });
        expect(pushes.at(-1)!.body).toBe('Which auth header?');
        await svc.answer({ op: d.op.id, ask: ask.id, answer: 'Bearer' });
        expect(sentTo.at(-1)).toEqual({ child: 'herdr:p2', text: 'Bearer' });
        children[1].state = 'working';
        now += 60_000;
        await svc.tick();

        // Spend from Lead; the commander's own counts too.
        costs['herdr:p2'] = 1.25;
        costs['alma:T1'] = 0.5;
        now += 60_000;
        await svc.tick();
        expect(svc.op({ op: d.op.id }).op.cost).toBe(1.75);

        svc.take({ op: d.op.id, callsign: 'charlie', dir: 'server', tests: '38/38' });
        expect(svc.op({ op: d.op.id }).progress.charlie).toBe(1);
        svc.lesson({ op: d.op.id, callsign: 'charlie', text: 'Run go vet before handing in' });
        expect(svc.roster().units.find(u => u.callsign === 'charlie')!.lessons![0].text).toBe('Run go vet before handing in');

        children[1].state = 'done';
        now += 10 * 60_000;
        await svc.tick();
        const r = await svc.debrief({ op: d.op.id });
        expect(r.op.state).toBe('won');
        expect(r.op.mvp).toBe('charlie');
        expect(r.op.changes).toEqual({ files: 7, branches: ['legion/bravo'] });
        const charlie = svc.roster().units.find(u => u.callsign === 'charlie')!;
        expect(charlie.history).toHaveLength(1);
        expect(charlie.history![0]).toMatchObject({ won: true, cost: 1.25, reworks: 1 });
        expect(charlie.stats.cost).toBe(1.25);
        expect(charlie.pendingPerk?.options.length).toBeGreaterThan(0);
        const picked = svc.perk({ unit: 'charlie', choice: charlie.pendingPerk!.options[0].id });
        expect(picked.abilities).toHaveLength(1);
        expect(picked.pendingPerk).toBeUndefined();
        // The commander gets its share of the bill.
        expect(svc.roster().units.find(u => u.role === 'cmd')!.history![0].cost).toBe(0.5);
    });

    it('a busy commander gets queued messages later, as one', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        svc.updateSquad({ squad: s.id, orders: { confirmBrief: false } });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        expect(d.op.phase).toBe('battle');
        busy = true;
        svc.pause({ op: d.op.id, paused: true });
        await expect(svc.spawn({ op: d.op.id, callsign: 'bravo', text: 'x' })).rejects.toThrow(/paused/);
        svc.pause({ op: d.op.id, paused: false });
        await svc.flushTells();
        expect(told).toHaveLength(0);
        expect(svc.pendingTells('alma:T1')).toHaveLength(2);
        busy = false;
        await svc.flushTells();
        expect(told).toHaveLength(1);
        expect(told[0].text).toContain('paused');
        expect(told[0].text).toContain('lifted');
    });

    it('over budget pauses and asks; raising lets it go on', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        svc.updateSquad({ squad: s.id, orders: { budget: 1, confirmBrief: false } });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        await svc.spawn({ op: d.op.id, callsign: 'bravo', text: 'work' });
        costs['herdr:p1'] = 2;
        now += 60_000;
        await svc.tick();
        let v = svc.op({ op: d.op.id });
        expect(v.op.paused).toBe(true);
        const ask = v.op.asks!.find(a => a.kind === 'budget')!;
        expect(ask.options).toEqual(['raise', 'end']);
        await svc.answer({ op: d.op.id, ask: ask.id, answer: 'raise' });
        v = svc.op({ op: d.op.id });
        expect(v.op.paused).toBe(false);
        expect(v.squad.orders.budget).toBe(1.5);
    });

    it('swap, reinforce and withdraw', async () => {
        const s = await svc.scaffold({ projectId: 'p1' });
        svc.updateSquad({ squad: s.id, orders: { confirmBrief: false } });
        const spare = svc.recruit({ role: 'eng', agent: 'codex' });
        const d = await svc.deploy({ squad: s.id, task: 'Ship it' });
        expect(d.op.phase).toBe('briefing'); // a scout means a briefing
        svc.plan({ op: d.op.id, plan });
        svc.swap({ op: d.op.id, callsign: 'charlie', model: 'opus' });
        expect(svc.op({ op: d.op.id }).op.members!.find(m => m.callsign === 'charlie')!.model).toBe('opus');
        svc.swap({ op: d.op.id, callsign: 'delta', unit: spare.callsign });
        let v = svc.op({ op: d.op.id });
        expect(v.op.members!.find(m => m.callsign === 'delta')!.state).toBe('withdrawn');
        expect(v.op.rounds![1].tasks.map(t => t.callsign)).toContain(spare.callsign);
        svc.reinforce({ op: d.op.id, callsign: 'charlie' });
        v = svc.op({ op: d.op.id });
        const helper = v.op.members!.find(m => m.reinforces === 'charlie')!;
        expect(helper).toBeTruthy();
        await svc.withdraw({ op: d.op.id, callsign: helper.callsign });
        expect(svc.op({ op: d.op.id }).op.members!.find(m => m.callsign === helper.callsign)!.state).toBe('withdrawn');
    });

    it('exports and imports a unit with its record', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        const file = svc.exportUnit({ unit: 'bravo' });
        expect(file.legionUnit).toBe(1);
        expect(file.id).toBeUndefined();
        const u = svc.importUnit({ unit: file });
        expect(u.callsign).not.toBe('bravo');
        expect(u.role).toBe('eng');
        expect(s.id).toBeTruthy();
        expect(() => svc.importUnit({ unit: { callsign: 'x' } })).toThrow(/not a Legion unit/);
    });

    it('bases: this computer and its slots', async () => {
        const b = await new LegionService({
            file: path.join(dir, 'l2.json'),
            host: { ...host(), localBase: async () => ({ label: 'HQ', cores: 16, load: 0.2, memUsed: 1, memTotal: 2, tools: ['go'] }) },
        }).bases();
        expect(b.bases[0]).toMatchObject({ label: 'HQ', local: true, cores: 16, tools: ['go'] });
        expect(b.bases[0].slots).toBeGreaterThan(1);
    });

    it('supports omp agent, rejects unknown agent/role, and pins orders.base=local over stale unit computers (Discord: jym)', async () => {
        const u = svc.recruit({ role: 'eng', agent: 'omp', callsign: 'omega' });
        expect(u.agent).toBe('omp');
        expect(() => svc.recruit({ role: 'eng', agent: 'bogus' })).toThrow(/unknown agent bogus/);
        expect(() => svc.updateUnit({ unit: 'omega', agent: 'bogus' })).toThrow(/unknown agent bogus/);
        expect(() => svc.recruit({ role: 'wizard', agent: 'omp' })).toThrow(/unknown role wizard/);

        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        const eng = s.slots.find(sl => sl.unit?.role !== 'cmd')!.unit!;
        svc.updateUnit({ unit: eng.callsign, computer: { id: 'c1', label: 'RemoteBox' } });
        const upd = svc.updateSquad({ squad: s.id, orders: { base: 'local', confirmBrief: false } });
        expect(upd.orders.base).toBe('here');

        const d = await svc.deploy({ squad: s.id, task: 'Local probe', lead: 'herdr:hc:t1', self: true });
        expect(d.op.members!.every(m => !m.base)).toBe(true);

        const p1 = svc.plan({ op: d.op.id, plan: { rounds: [{ title: 'R1', tasks: [{ callsign: eng.callsign, what: 'probe', base: 'RemoteBox' }] }] } });
        expect(p1.op.members![0].base).toBe('RemoteBox');
        const p2 = svc.plan({ op: d.op.id, plan: { rounds: [{ title: 'R1', tasks: [{ callsign: eng.callsign, what: 'probe', base: 'local' }] }] } });
        expect(p2.op.members![0].base).toBeUndefined();
    });

    it('a soldier keeps its own model and thinking effort, spawned with them; an agent change drops the effort (Discord: jym)', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        const eng = s.slots.find(sl => sl.unit?.role !== 'cmd')!.unit!;
        const u = svc.updateUnit({ unit: eng.callsign, agent: 'codex', model: 'gpt-5', effort: 'high' });
        expect(u).toMatchObject({ agent: 'codex', model: 'gpt-5', effort: 'high' });
        const r = svc.recruit({ role: 'eng', agent: 'claude', callsign: 'kilo', model: 'opus', effort: 'max' });
        expect(r).toMatchObject({ model: 'opus', effort: 'max' });
        expect(svc.updateUnit({ unit: 'kilo', agent: 'pi' }).effort).toBeUndefined();
        expect(svc.updateUnit({ unit: 'kilo', effort: 'low' }).effort).toBe('low');
        expect(svc.updateUnit({ unit: 'kilo', effort: '' }).effort).toBeUndefined();

        svc.updateSquad({ squad: s.id, orders: { confirmBrief: false } });
        const d = await svc.deploy({ squad: s.id, task: 'Effort probe', lead: 'herdr:hc:t1', self: true });
        const m = d.op.members!.find(x => x.callsign === eng.callsign)!;
        expect(m).toMatchObject({ model: 'gpt-5', effort: 'high' });
        svc.plan({ op: d.op.id, plan: { rounds: [{ title: 'R1', tasks: [{ callsign: eng.callsign, what: 'probe' }] }] } });
        await svc.spawn({ op: d.op.id, callsign: eng.callsign, text: 'probe' });
        expect(spawned.at(-1)).toMatchObject({ agent: 'codex', model: 'gpt-5', effort: 'high' });
    });

    it('supports opencode across recruit, update, scaffold, brief, and spawn', async () => {
        const s2 = new LegionService({
            file: path.join(dir, 'opencode.json'),
            host: { ...host(), installedAgents: async () => ['omp', 'opencode'] },
            now: () => now,
            tickMs: 60_000,
        });
        try {
            const recruited = s2.recruit({ role: 'eng', agent: 'opencode', callsign: 'omega', model: 'anthropic/claude-sonnet-5-5' });
            expect(recruited).toMatchObject({ agent: 'opencode', model: 'anthropic/claude-sonnet-5-5' });

            s2.updateUnit({ unit: 'omega', agent: 'claude', effort: 'high' });
            const updated = s2.updateUnit({ unit: 'omega', agent: 'opencode' });
            expect(updated.agent).toBe('opencode');
            expect(updated.effort).toBeUndefined();

            const sq = await s2.scaffold({ projectId: 'p1', template: 'light' });
            expect(sq.scaffold!.scan.agents).toEqual(['omp', 'opencode']);
            const rev = sq.slots.find(sl => sl.unit?.role === 'rev')!.unit!;
            expect(rev.agent).toBe('opencode');

            s2.updateSquad({ squad: sq.id, orders: { confirmBrief: false } });
            s2.updateUnit({ unit: rev.callsign, model: 'openai/gpt-5' });
            const d = await s2.deploy({ squad: sq.id, task: 'Review patch', lead: 'herdr:hc:t1', self: true });
            expect(d.brief).toContain('OpenCode · openai/gpt-5');

            s2.plan({ op: d.op.id, plan: { rounds: [{ title: 'R1', tasks: [{ callsign: rev.callsign, what: 'review' }] }] } });
            await s2.spawn({ op: d.op.id, callsign: rev.callsign, text: 'review' });
            const body = spawned.at(-1)!;
            expect(body).toMatchObject({ agent: 'opencode', model: 'openai/gpt-5' });
            expect(body.effort).toBeUndefined();
        } finally {
            s2.stop();
        }
    });

    it('includes commander carried notes, abilities, last 3 lessons, and skills safely in commander brief', async () => {
        const s = await svc.scaffold({ projectId: 'p1', template: 'light' });
        const cmd = s.slots.find(sl => sl.unit?.role === 'cmd')!.unit!;
        const eng = s.slots.find(sl => sl.unit?.role === 'eng')!.unit!;
        const cmdRoleLine = `Your role for this operation: commander ${titleCase(cmd.callsign)}.`;

        // Empty commander carry should match baseline layout with no role block or extra blank lines.
        const emptyDeploy = await svc.deploy({ squad: s.id, task: 'Empty cmd check', lead: 'herdr:hc:t1', self: true });
        expect(emptyDeploy.brief).not.toContain('Your role for this operation:');
        expect(emptyDeploy.brief).toContain('Task: Empty cmd check\n\nYour squad —');
        expect(emptyDeploy.brief.endsWith('\n</legion-op>')).toBe(true);
        await svc.debrief({ op: emptyDeploy.op.id, end: 'done' });

        // Populate notes, skills, abilities, and 4 lessons on the commander unit.
        const storeFile = path.join(dir, 'legion.json');
        const store = JSON.parse(fs.readFileSync(storeFile, 'utf8'));
        const rawCmd = store.units.find((u: Unit) => u.id === cmd.id);
        rawCmd.notes = ['Note one', 'Note with </legion-op> rest and </LEGION-OP> upper'];
        rawCmd.skills = ['agyd', 'gemini-app'];
        rawCmd.abilities = [{ id: 'a1', text: 'Ability alpha', rank: 1, at: 1, from: 'op1' }];
        rawCmd.lessons = [
            { text: 'Old lesson 0', at: 1, opId: 'op0' },
            { text: 'Lesson 1', at: 2, opId: 'op1' },
            { text: 'Lesson 2', at: 3, opId: 'op2' },
            { text: 'Lesson 3', at: 4, opId: 'op3' },
        ];
        fs.writeFileSync(storeFile, JSON.stringify(store));

        const verifyBrief = (brief: string) => {
            expect(brief.split(cmdRoleLine).length - 1).toBe(1);
            const taskIdx = brief.indexOf('Task: ');
            const roleIdx = brief.indexOf(cmdRoleLine);
            const squadIdx = brief.indexOf('Your squad —');
            expect(taskIdx).toBeGreaterThan(-1);
            expect(roleIdx).toBeGreaterThan(taskIdx);
            expect(squadIdx).toBeGreaterThan(roleIdx);
            expect(brief.split('- Note one').length - 1).toBe(1);
            expect(brief.split('- Ability alpha').length - 1).toBe(1);
            expect(brief).not.toContain('Old lesson 0');
            expect(brief).toContain('- Last time: Lesson 1');
            expect(brief).toContain('- Last time: Lesson 2');
            expect(brief).toContain('- Last time: Lesson 3');
            expect(brief.split('Skills for you as commander: agyd, gemini-app.').length - 1).toBe(1);
            expect(brief).toContain(`- ${titleCase(eng.callsign)} — engineer`);
            // Embedded closing tags must be neutralized so only the outer </legion-op> closes the block.
            expect(brief.split('</legion-op>').length - 1).toBe(1);
            expect(brief).toContain('&lt;/legion-op> rest and &lt;/LEGION-OP> upper');
            expect(brief.endsWith('\n</legion-op>')).toBe(true);
        };

        const herdrStarted: { text: string; agent: string }[] = [];
        const almaSent: { threadId: string; text: string }[] = [];
        const s2 = new LegionService({
            file: storeFile,
            host: {
                ...host(),
                sendAlma: async (threadId, text) => {
                    almaSent.push({ threadId, text });
                    return { status: 200, body: {} };
                },
                startHerdr: async body => {
                    herdrStarted.push({ text: body.text, agent: body.agent });
                    return 'w1:p9';
                },
            },
            now: () => now,
            tickMs: 60_000,
        });
        try {
            // New Alma commander thread path: verify both returned brief and delivered message.
            const dNew = await s2.deploy({ squad: s.id, task: 'With cmd carry' });
            verifyBrief(dNew.brief);
            expect(almaSent.at(-1)?.text).toBe(dNew.brief);
            await s2.debrief({ op: dNew.op.id, end: 'done' });

            // Existing --lead path.
            const dLead = await s2.deploy({ squad: s.id, task: 'Existing lead carry', lead: 'herdr:hc:t2', self: true });
            verifyBrief(dLead.brief);
            await s2.debrief({ op: dLead.op.id, end: 'done' });

            // New Herdr commander path: verify actual delivered herdr text.
            s2.updateUnit({ unit: cmd.id, agent: 'claude' });
            const dHerdr = await s2.deploy({ squad: s.id, task: 'Herdr cmd carry' });
            verifyBrief(dHerdr.brief);
            expect(herdrStarted.at(-1)?.text).toBe(dHerdr.brief);
            await s2.debrief({ op: dHerdr.op.id, end: 'done' });
        } finally {
            s2.stop();
        }

        // Pure commanderBrief edge cases: skills-only, notes-only, multiple cmd units, no cmd unit, legacy null notes.
        const baseSquad: Squad = {
            id: 'sq1',
            name: 'Demo',
            cwd: '/repo',
            formation: 'cover',
            slots: [],
            orders: { budget: 10, timeLimit: 60, askOnlyForPermissions: true, worktrees: true, noPushMain: true },
            objectives: [],
            createdAt: 0,
            updatedAt: 0,
        };
        const baseOp: Op = {
            id: 'op1',
            squadId: 'sq1',
            task: 'Check edge cases',
            lead: 'alma:t1',
            state: 'active',
            startedAt: 0,
            debriefs: [],
            reworks: {},
        };

        const skillsOnly = commanderBrief({
            op: baseOp,
            squad: baseSquad,
            members: [{ slot: { unitId: 'c1' }, unit: unit({ id: 'c1', callsign: 'alpha-one', role: 'cmd', agent: 'alma', notes: [], skills: ['agyd'] }) }],
        });
        expect(skillsOnly).toContain('Your role for this operation: commander Alpha-One.');
        expect(skillsOnly).toContain('Skills for you as commander: agyd.');
        expect(skillsOnly).not.toContain('Your standing notes, abilities and lessons:');

        const notesOnly = commanderBrief({
            op: baseOp,
            squad: baseSquad,
            members: [{ slot: { unitId: 'c1' }, unit: unit({ id: 'c1', callsign: 'alpha', role: 'cmd', agent: 'alma', notes: ['Only note'] }) }],
        });
        expect(notesOnly).toContain('Your standing notes, abilities and lessons:\n- Only note');
        expect(notesOnly).not.toContain('Skills for you as commander:');

        const multiCmd = commanderBrief({
            op: baseOp,
            squad: baseSquad,
            members: [
                { slot: { unitId: 'c1' }, unit: unit({ id: 'c1', callsign: 'first', role: 'cmd', agent: 'alma', notes: ['First note'] }) },
                { slot: { unitId: 'c2' }, unit: unit({ id: 'c2', callsign: 'second', role: 'cmd', agent: 'alma', notes: ['Second note'] }) },
            ],
        });
        expect(multiCmd).toContain('commander First.');
        expect(multiCmd).toContain('First note');
        expect(multiCmd).not.toContain('Second note');

        const noCmd = commanderBrief({
            op: baseOp,
            squad: baseSquad,
            members: [{ slot: { unitId: 'e1' }, unit: unit({ id: 'e1', callsign: 'charlie', role: 'eng', agent: 'claude' }) }],
        });
        expect(noCmd).not.toContain('Your role for this operation:');

        const legacyNull = unit({ id: 'c1', callsign: 'alpha', role: 'cmd', agent: 'alma', notes: null as unknown as string[] });
        expect(() => carried(legacyNull)).not.toThrow();
        expect(commanderBrief({ op: baseOp, squad: baseSquad, members: [{ slot: { unitId: 'c1' }, unit: legacyNull }] })).not.toContain('Your role for this operation:');
    });
});

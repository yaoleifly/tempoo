/**
 * Legion (docs/legion.md): the rules that need no I/O — ranks, callsigns,
 * the scaffold that turns a scanned project into a default squad, and the
 * texts a commander is handed. legion.ts holds the files, git and the lead.
 */

import type { Ability, Board, Conflict, Estimate, Member, Mvp, PerkOption, Round, Service } from './battle';

export type Role = 'cmd' | 'eng' | 'rev' | 'sco';
export type Agent = 'alma' | 'claude' | 'codex' | 'pi' | 'omp' | 'agy' | 'opencode';
export type Formation = 'relay' | 'pincer' | 'race' | 'cover';
export type Template = 'standard' | 'light' | 'assault';

export const ROLES: Role[] = ['cmd', 'eng', 'rev', 'sco'];
export const AGENTS: Agent[] = ['alma', 'claude', 'codex', 'pi', 'omp', 'agy', 'opencode'];
export const CODING_AGENTS: Agent[] = ['claude', 'codex', 'pi', 'omp', 'agy', 'opencode'];
export const FORMATIONS: Formation[] = ['relay', 'pincer', 'race', 'cover'];
export const TEMPLATES: Template[] = ['standard', 'light', 'assault'];
export const AGENT_LABELS: Record<Agent, string> = {
    alma: 'Alma',
    claude: 'Claude Code',
    codex: 'Codex',
    pi: 'pi',
    omp: 'omp',
    agy: 'agy',
    opencode: 'OpenCode',
};

export function isLocalBase(s: string): boolean {
    const t = s.trim().toLowerCase();
    return t === 'local' || t === 'this' || t === 'here';
}
export const ROLE_LABELS: Record<Role, string> = { cmd: 'commander', eng: 'engineer', rev: 'reviewer', sco: 'scout' };
export const FORMATION_OF: Record<Template, Formation> = { standard: 'pincer', light: 'cover', assault: 'race' };

export const CALLSIGNS = [
    'alpha', 'bravo', 'charlie', 'delta', 'echo', 'foxtrot', 'golf', 'hotel', 'india', 'juliett', 'kilo', 'lima', 'mike',
    'november', 'oscar', 'papa', 'quebec', 'romeo', 'sierra', 'tango', 'uniform', 'victor', 'whiskey', 'xray', 'yankee', 'zulu',
];

export const isRole = (v: unknown): v is Role => typeof v === 'string' && (ROLES as string[]).includes(v);
export const isAgent = (v: unknown): v is Agent => typeof v === 'string' && (AGENTS as string[]).includes(v);
export const isFormation = (v: unknown): v is Formation => typeof v === 'string' && (FORMATIONS as string[]).includes(v);
export const isTemplate = (v: unknown): v is Template => typeof v === 'string' && (TEMPLATES as string[]).includes(v);

export interface Stats {
    /** Operations it fought to the end. */
    ops: number;
    /** Of them, won: every objective green. */
    wins: number;
    /** Times its work was sent back. */
    reworks: number;
    /** Minutes in operations, summed. */
    minutes: number;
    /** Dollars in operations, summed. */
    cost?: number;
}

export interface Unit {
    id: string;
    /** Lowercase NATO word (or a name the user gave). */
    callsign: string;
    role: Role;
    agent: Agent;
    model?: string;
    /** Its thinking effort, in its agent's own terms (`alma lead spawn --effort`); unset is the agent's default. */
    effort?: string;
    /** A computer id from `alma herdr computers`; unset is this computer. */
    computer?: { id: string; label: string };
    /** Standing notes it carries into every operation. */
    notes: string[];
    stats: Stats;
    /** Skills it is equipped with (names from the skills folder), named in its brief. */
    skills?: string[];
    /** Abilities taken at promotions; carried into every brief. */
    abilities?: Ability[];
    /** What reworks taught it; carried into the next briefs. */
    lessons?: { text: string; at: number; opId: string }[];
    /** A promotion's choice of two abilities, waiting for the user. */
    pendingPerk?: { rank: number; opId: string; options: PerkOption[] };
    /** Its operations, newest last (at most 40). */
    history?: Service[];
    /** The conversation it was recruited from ("make this a unit"). */
    origin?: { ref: string; title: string };
    createdAt: number;
}

export interface Objective {
    /** A shell command; it passes when it exits 0. */
    cmd: string;
    /** Folder relative to the squad's, where it runs ('' = the squad's own). */
    dir: string;
}

export interface Orders {
    /** Dollars, told to the commander. */
    budget: number;
    /** Minutes. */
    timeLimit: number;
    /** The commander asks the user only for permissions and decisions. */
    askOnlyForPermissions: boolean;
    /** Each engineer works in a git worktree of its own. */
    worktrees: boolean;
    /** Nobody pushes to main. */
    noPushMain: boolean;
    // Advanced (folded in the UI).
    /** Where members run: 'auto' (toolchain, then load) 'here' (this computer) or a computer id. */
    base?: string;
    /** Times the reviewer may send one member's work back. */
    maxRework?: number;
    /** Over budget: pause the squad and ask, ask only, or carry on. */
    overBudget?: 'pause' | 'ask' | 'continue';
    /** What the commander reports: rounds and requests only, or everything. */
    reports?: 'rounds' | 'all';
    /** One member failing: the rest carry on, or everyone halts. */
    onFail?: 'continue' | 'halt';
    /** The user confirms the briefing before the squad moves. */
    confirmBrief?: boolean;
}

export interface Slot {
    unitId: string;
    /** What this unit owns in this squad: a folder, or a note like "same task · A". */
    area?: string;
    /** Why the scaffold picked it, for the squad card. */
    why?: string;
}

export interface Squad {
    id: string;
    name: string;
    cwd: string;
    projectId?: string | null;
    formation: Formation;
    slots: Slot[];
    orders: Orders;
    objectives: Objective[];
    /** The reviewer's sign-off is an objective too. */
    signoff?: boolean;
    /** Set while the squad is a fresh scaffold that can still be undone or re-templated. */
    scaffold?: { template: Template; recruits: string[]; scan: ScanSummary };
    createdAt: number;
    updatedAt: number;
}

/** ended: stopped by hand (debrief --end), neither won nor lost. */
export type OpState = 'active' | 'won' | 'lost' | 'ended';

export interface ObjectiveRun {
    cmd: string;
    dir: string;
    ok: boolean;
    code: number | null;
    ms: number;
    /** The output's tail. */
    tail: string;
}

export interface Op {
    id: string;
    squadId: string;
    task: string;
    /** The commanding conversation: `alma:<thread>` or `herdr:<pane>`. */
    lead: string;
    state: OpState;
    startedAt: number;
    endedAt?: number;
    /** Each debrief's objective runs, oldest first. */
    debriefs: { at: number; runs: ObjectiveRun[] }[];
    /** Per callsign: reworks recorded in this op. */
    reworks: Record<string, number>;
    /** Units promoted when it ended: callsign → new level. */
    promotions?: Record<string, number>;
    mvp?: string;
    summary?: string;
    // The battle (docs/legion.md "Operations"). Absent on operations from before.
    /** briefing: scout and plan, waiting for the user's go; battle: the rounds. */
    phase?: 'briefing' | 'battle';
    /** Only the scout goes: the operation ends at the briefing. */
    scoutOnly?: boolean;
    board?: Board;
    members?: Member[];
    rounds?: Round[];
    /** The round in progress (1-based); 0 before the first. */
    round?: number;
    conflicts?: Conflict[];
    asks?: Ask[];
    feed?: FeedItem[];
    paused?: boolean;
    estimate?: Estimate;
    /** Dollars so far, every member. */
    cost?: number;
    scouting?: { files: number; ms: number; at: number; by: string };
    mvpWhy?: Mvp['why'];
    /** What is left to land when it ended. */
    changes?: { files: number; branches: string[] };
    /** The reviewer signed off (an objective when the squad has signoff). */
    signedOff?: boolean;
    /** The user was asked about going over budget. */
    budgetAsked?: boolean;
    /** The commander's own spend. */
    leadCost?: number;
}

/** A question for the user: from the commander for a member, or a member waiting on the user. */
export interface Ask {
    id: string;
    /** Callsign. */
    from: string;
    text: string;
    /** Answers to pick; none = the user opens the conversation. */
    options: string[];
    at: number;
    answer?: string;
    answeredAt?: number;
    /** Raised by the member's own conversation waiting (not the commander). */
    auto?: boolean;
    /** budget: going over (options raise/end); rework: over the rework limit (once_more/withdraw). */
    kind?: string;
}

export type FeedKind = 'scout' | 'plan' | 'go' | 'round' | 'take' | 'report' | 'ask' | 'answer' | 'order' | 'state' | 'pause' | 'debrief' | 'swap' | 'reinforce' | 'withdraw' | 'rework' | 'spawn' | 'budget';

export interface FeedItem {
    at: number;
    kind: FeedKind;
    /** Callsign. */
    who?: string;
    /** What the commander or the user wrote; the UI words the rest from kind and data. */
    text: string;
    ask?: string;
    data?: Record<string, string | number>;
}

export const DEFAULT_ORDERS: Orders = {
    budget: 5,
    timeLimit: 60,
    askOnlyForPermissions: true,
    worktrees: true,
    noPushMain: true,
    base: 'auto',
    maxRework: 3,
    overBudget: 'pause',
    reports: 'rounds',
    onFail: 'continue',
    confirmBrief: true,
};

export const emptyStats = (): Stats => ({ ops: 0, wins: 0, reworks: 0, minutes: 0 });

// ── Ranks ────────────────────────────────────────────────────────────

/** Recruit … Colonel. Level i needs RANK_WINS[i] won operations. */
export const RANK_WINS = [0, 1, 3, 6, 10, 15, 22, 30];
export const RANK_NAMES = ['Recruit', 'Corporal', 'Sergeant', 'Second Lieutenant', 'Lieutenant', 'Captain', 'Major', 'Colonel'];
/** From Lieutenant up a unit also needs this success rate. */
export const RANK_RATE = 0.8;

export function rankOf(s: Stats): number {
    let lvl = 0;
    for (let i = 1; i < RANK_WINS.length; i++) {
        if (s.wins < RANK_WINS[i]) break;
        if (i >= 4 && rate(s) < RANK_RATE) break;
        lvl = i;
    }
    return lvl;
}

/** Wins over operations, 0 before the first. */
export const rate = (s: Stats) => (s.ops ? s.wins / s.ops : 0);

// ── Callsigns ────────────────────────────────────────────────────────

/** The first NATO word no unit has, then alpha-2, bravo-2 … */
export function nextCallsign(taken: Iterable<string>): string {
    const used = new Set([...taken].map(t => t.toLowerCase()));
    for (let round = 1; ; round++) {
        for (const w of CALLSIGNS) {
            const c = round === 1 ? w : `${w}-${round}`;
            if (!used.has(c)) return c;
        }
    }
}

// Letters of any language (a callsign is the user's to choose), but no space,
// slash or colon: it goes into commands, folder and branch names, and
// conflict choices.
export const CALLSIGN_RE = /^\p{L}[\p{L}\p{M}\p{N}-]{0,23}$/u;

export const titleCase = (s: string) => s.replace(/(^|-)(\p{Ll})/gu, (_, a: string, b: string) => a + b.toUpperCase());

// ── Scanning a project ───────────────────────────────────────────────

export type RegionKind = 'go' | 'node' | 'rust' | 'python' | 'xcode' | 'gradle' | 'make' | 'dir';

export interface Region {
    /** Relative to the project ('' = its root). */
    dir: string;
    kind: RegionKind;
    /** The command that tests it, when there is one. */
    test?: string;
    /** Files changed under it in the last 30 days. */
    churn: number;
}

export interface ScanSummary {
    name: string;
    regions: number;
    agents: Agent[];
    computers: number;
    objectives: number;
}

/** What legion.ts finds in a folder, the scaffold's input. */
export interface Scan {
    name: string;
    regions: Region[];
    /** Coding agents installed here. */
    agents: Agent[];
    computers: { id: string; label: string; state: string }[];
}

/** One manifest in a folder (files = the names in it) as a region kind and its test command. */
export function regionOf(files: Set<string>, pkg?: { scripts?: Record<string, string>; devDependencies?: Record<string, string>; dependencies?: Record<string, string> } | null): { kind: RegionKind; test?: string } | null {
    if (files.has('go.mod')) return { kind: 'go', test: 'go test ./...' };
    if (files.has('Cargo.toml')) return { kind: 'rust', test: 'cargo test' };
    if (files.has('gradlew') || files.has('build.gradle') || files.has('build.gradle.kts') || files.has('settings.gradle.kts'))
        return { kind: 'gradle', test: files.has('gradlew') ? './gradlew test' : 'gradle test' };
    if (files.has('project.yml') || [...files].some(f => f.endsWith('.xcodeproj') || f.endsWith('.xcworkspace')) || files.has('Package.swift'))
        return { kind: 'xcode', ...(files.has('Package.swift') ? { test: 'swift test' } : {}) };
    if (files.has('package.json')) {
        const pm = files.has('pnpm-lock.yaml') ? 'pnpm' : files.has('bun.lock') || files.has('bun.lockb') ? 'bun' : files.has('yarn.lock') ? 'yarn' : 'npm';
        const script = pkg?.scripts?.test;
        const real = script && !/no test specified/.test(script);
        const vitest = !!(pkg?.devDependencies?.vitest ?? pkg?.dependencies?.vitest);
        const test = real ? `${pm} test` : vitest ? `${pm === 'npm' ? 'npx' : `${pm} exec`} vitest run` : undefined;
        return { kind: 'node', ...(test ? { test } : {}) };
    }
    if (files.has('pyproject.toml') || files.has('setup.py')) return { kind: 'python', test: 'pytest' };
    if (files.has('Makefile')) return { kind: 'make' };
    return null;
}

/** Folders a scan never treats as a region. */
export const SKIP_DIRS = new Set(['node_modules', 'vendor', 'third_party', 'dist', 'build', 'out', 'target', 'Pods', 'DerivedData', 'coverage', 'tmp', 'docs', 'website', 'scripts', 'assets', 'public', 'bin']);

/** Files changed per top-level folder, from `git log --name-only` output. */
export function churnByDir(gitLog: string): Map<string, number> {
    const out = new Map<string, number>();
    for (const line of gitLog.split('\n')) {
        const f = line.trim();
        if (!f) continue;
        const slash = f.indexOf('/');
        const top = slash > 0 ? f.slice(0, slash) : '';
        out.set(top, (out.get(top) ?? 0) + 1);
    }
    return out;
}

// ── The scaffold ─────────────────────────────────────────────────────

export interface PlannedSlot {
    role: Role;
    agent: Agent;
    area?: string;
    why: string;
    /** Region kind, for picking a base. */
    kind?: RegionKind;
}

export const MAX_ENGINEERS = 3;

/** Engineers' regions: the busiest ones with something to build, at most MAX_ENGINEERS. */
export function engineerRegions(scan: Scan): Region[] {
    const real = scan.regions.filter(r => r.kind !== 'dir' || r.churn > 0);
    const sub = real.filter(r => r.dir !== '');
    const pool = sub.length >= 2 ? sub : real;
    return [...pool].sort((a, b) => b.churn - a.churn || a.dir.localeCompare(b.dir)).slice(0, MAX_ENGINEERS);
}

/** Coding agents to hand out, most preferred first; Alma when none is installed. */
export function agentPool(scan: Scan): Agent[] {
    const pool = CODING_AGENTS.filter(a => scan.agents.includes(a));
    return pool.length ? pool : ['alma'];
}

const regionWhy = (r: Region) => [r.dir || 'whole project', r.test].filter(Boolean).join(' · ');

/** The slots a template wants, before anyone fills them. */
export function planSlots(scan: Scan, template: Template): PlannedSlot[] {
    const pool = agentPool(scan);
    const eng = engineerRegions(scan);
    const at = (i: number) => pool[i % pool.length];
    const cmd: PlannedSlot = { role: 'cmd', agent: 'alma', why: 'splits the task, briefs the squad' };
    const testCount = scan.regions.filter(r => r.test).length;
    const reviewer = (firstEng: Agent): PlannedSlot => ({
        role: 'rev',
        // A different agent from the engineers' first, to cross-check.
        agent: pool.find(a => a !== firstEng) ?? firstEng,
        why: testCount ? `runs ${testCount === 1 ? 'the objective' : `${testCount} objectives`}, signs off or sends back` : 'reviews every diff, signs off or sends back',
    });
    if (template === 'light') {
        return [cmd, { role: 'eng', agent: at(0), area: '', why: 'whole project' }, reviewer(at(0))];
    }
    if (template === 'assault') {
        const engs: PlannedSlot[] = ['A', 'B', 'C'].map((k, i) => ({ role: 'eng', agent: at(i), area: '', why: `same task · ${k}` }));
        return [cmd, ...engs, { ...reviewer(engs[0].agent), why: 'picks the best of three' }];
    }
    const engs: PlannedSlot[] = (eng.length ? eng : [{ dir: '', kind: 'dir', churn: 0 } as Region]).map((r, i) => ({
        role: 'eng',
        agent: at(i),
        area: r.dir,
        why: regionWhy(r),
        kind: r.kind,
    }));
    const scout: PlannedSlot = { role: 'sco', agent: pool.includes('claude') ? 'claude' : at(0), why: 'reads first, maps the code' };
    return [cmd, scout, ...engs, reviewer(engs[0].agent)];
}

/** Every region's test, as the squad's objectives (root first). */
export function objectivesOf(scan: Scan): Objective[] {
    return scan.regions
        .filter(r => r.test)
        .sort((a, b) => (a.dir === '' ? -1 : b.dir === '' ? 1 : a.dir.localeCompare(b.dir)))
        .map(r => ({ cmd: r.test!, dir: r.dir }));
}

/**
 * Fills planned slots: a veteran of the role not already taken (best rank
 * first, then same agent) or else a fresh recruit. Returns the slots and the
 * recruits to add to the roster.
 */
export function staff(
    plan: PlannedSlot[],
    roster: Unit[],
    mk: (role: Role, agent: Agent, callsign: string) => Unit
): { slots: Slot[]; recruits: Unit[] } {
    const used = new Set<string>();
    const recruits: Unit[] = [];
    const slots: Slot[] = [];
    const taken = () => [...roster, ...recruits].map(u => u.callsign);
    for (const p of plan) {
        const vets = roster
            .filter(u => u.role === p.role && !used.has(u.id))
            .sort((a, b) => Number(b.agent === p.agent) - Number(a.agent === p.agent) || rankOf(b.stats) - rankOf(a.stats) || a.createdAt - b.createdAt);
        let u = vets[0];
        if (!u) {
            u = mk(p.role, p.agent, nextCallsign(taken()));
            recruits.push(u);
        }
        used.add(u.id);
        slots.push({ unitId: u.id, ...(p.area !== undefined ? { area: p.area } : {}), why: p.why });
    }
    return { slots, recruits };
}

/** A name for a scaffolded squad: "<project> squad", numbered when taken. */
export function squadName(project: string, taken: string[]): string {
    const base = `${project || 'new'} squad`;
    if (!taken.includes(base)) return base;
    for (let i = 2; ; i++) if (!taken.includes(`${base} ${i}`)) return `${base} ${i}`;
}

// ── Debrief ──────────────────────────────────────────────────────────

export const passed = (runs: ObjectiveRun[]) => runs.length > 0 && runs.every(r => r.ok);

/** Applies an ended op to its units' stats; returns who went up a rank (callsign → level). */
export function applyOutcome(units: Unit[], op: Op, won: boolean, minutes: number): Record<string, number> {
    const promoted: Record<string, number> = {};
    for (const u of units) {
        const before = rankOf(u.stats);
        // An operation stopped by hand is neither won nor lost: it leaves the win rate alone.
        if (op.state !== 'ended') u.stats.ops++;
        if (won) u.stats.wins++;
        u.stats.reworks += op.reworks[u.callsign] ?? 0;
        u.stats.minutes += minutes;
        const after = rankOf(u.stats);
        if (after > before) promoted[u.callsign] = after;
    }
    return promoted;
}

/** The engineer with no rework, else the fewest; ties to the first. */
export function mvpOf(units: Unit[], op: Op): string | undefined {
    const engs = units.filter(u => u.role === 'eng');
    if (!engs.length) return undefined;
    return [...engs].sort((a, b) => (op.reworks[a.callsign] ?? 0) - (op.reworks[b.callsign] ?? 0))[0].callsign;
}

// ── What the commander is handed ─────────────────────────────────────

const FORMATION_PLAY: Record<Formation, string> = {
    relay: 'Relay: one engineer at a time. Each starts when the one before has finished and been checked; hand the next one what the last one left.',
    pincer: 'Pincer: split the task by area and start every engineer at once, each on its own area. When they are all done, the reviewer checks the whole.',
    race: 'Race: give every engineer the same task at once, each in its own worktree. When they are done, the reviewer compares the attempts and you keep the best one.',
    cover: 'Cover: the engineer does one step, the reviewer checks it, then the next step. Never two steps unchecked.',
};

export interface CommandUnit {
    unit: Unit;
    slot: Slot;
}

const q = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/** The spawn line the commander runs for one unit. */
export function spawnLine(u: Unit, cwd: string, title: string): string {
    const parts = ['alma lead spawn', `--agent ${u.agent}`];
    if (u.model) parts.push(`--model ${q(u.model)}`);
    if (u.effort) parts.push(`--effort ${q(u.effort)}`);
    if (u.computer) parts.push(`--computer ${q(u.computer.label)}`);
    if (u.agent !== 'alma') parts.push(`--cwd ${q(cwd)}`);
    parts.push(q(title), '--file - <<\'EOF\'');
    return parts.join(' ');
}

export function objectiveLine(o: Objective): string {
    return o.dir ? `(cd ${o.dir} && ${o.cmd})` : o.cmd;
}

function neutralizeLegionTag(text: string): string {
    return text.replace(/<\/legion-op\b/gi, match => `&lt;${match.slice(1)}`);
}

/** What a unit carries into a thread it is started in: notes, abilities, lessons, skills. */
export function carried(u: Unit): string {
    const notes = Array.isArray(u.notes) ? u.notes : [];
    const abilities = Array.isArray(u.abilities) ? u.abilities : [];
    const lessons = Array.isArray(u.lessons) ? u.lessons : [];
    const skills = Array.isArray(u.skills) ? u.skills : [];
    const lines = [
        ...notes,
        ...abilities.map(a => a.text),
        ...lessons.slice(-3).map(l => `Last time: ${l.text}`),
    ];
    const out: string[] = [];
    if (lines.length) out.push(`You are ${titleCase(u.callsign)}. You carry:\n${lines.map(l => `- ${l}`).join('\n')}`);
    if (skills.length) out.push(`Use these skills: ${skills.join(', ')}.`);
    return out.join('\n\n');
}

function commanderCarried(u: Unit): string {
    const notes = Array.isArray(u.notes) ? u.notes : [];
    const abilities = Array.isArray(u.abilities) ? u.abilities : [];
    const lessons = Array.isArray(u.lessons) ? u.lessons : [];
    const skills = Array.isArray(u.skills) ? u.skills : [];
    const lines = [
        ...notes,
        ...abilities.map(a => a.text),
        ...lessons.slice(-3).map(l => `Last time: ${l.text}`),
    ].map(neutralizeLegionTag);
    const cleanSkills = skills.map(neutralizeLegionTag);
    if (!lines.length && !cleanSkills.length) return '';
    const out: string[] = [`Your role for this operation: commander ${titleCase(u.callsign)}.`];
    if (lines.length) out.push(`Your standing notes, abilities and lessons:\n${lines.map(l => `- ${l}`).join('\n')}`);
    if (cleanSkills.length) out.push(`Skills for you as commander: ${cleanSkills.join(', ')}.`);
    return out.join('\n\n');
}

/**
 * The commander's orders for one operation: the task, the squad and how to
 * start each member, the formation's play, the standing orders and how the
 * operation is judged.
 */
export function commanderBrief(i: { op: Op; squad: Squad; members: CommandUnit[] }): string {
    const { op, squad } = i;
    const o = { ...DEFAULT_ORDERS, ...squad.orders };
    const cmd = i.members.find(m => m.unit.role === 'cmd')?.unit;
    const cmdCarried = cmd ? commanderCarried(cmd) : '';
    const others = i.members.filter(m => m.unit.role !== 'cmd');
    const roster = others
        .map(m => {
            const u = m.unit;
            const where = u.computer ? ` on ${u.computer.label}` : '';
            const area = m.slot.area ? `, owns ${m.slot.area}` : m.slot.area === '' && u.role === 'eng' ? ', the whole project' : '';
            const carry = [
                ...u.notes,
                ...(u.abilities ?? []).map(a => a.text),
                ...(u.lessons ?? []).slice(-3).map(l => `lesson: ${l.text}`),
            ];
            const extra = [
                carry.length ? `\n    carries: ${carry.join(' / ')}` : '',
                u.skills?.length ? `\n    skills: ${u.skills.join(', ')} (name them in its brief)` : '',
            ].join('');
            return `- ${titleCase(u.callsign)} — ${ROLE_LABELS[u.role]}, ${AGENT_LABELS[u.agent]}${u.model ? ` · ${u.model}` : ''}${u.effort ? ` · ${u.effort} effort` : ''}${where}${area}${extra}`;
        })
        .join('\n');
    const scout = others.find(m => m.unit.role === 'sco');
    const rules = [
        o.worktrees ? 'Every engineer works in a git worktree of its own (`git worktree add ../<repo>-<callsign> -b legion/<callsign>`), never in the shared checkout; you land the branches.' : null,
        o.noPushMain ? 'Nobody pushes to main; you merge when the objectives are green.' : null,
        o.askOnlyForPermissions ? 'Ask the user only for permissions and decisions only they can make; decide everything else yourself.' : null,
        `Budget about $${o.budget}; time limit ${o.timeLimit} minutes.${o.overBudget === 'pause' ? ' Going over budget pauses the squad and asks the user.' : o.overBudget === 'ask' ? ' Ask the user before going over budget.' : ''}`,
        `The reviewer sends one member's work back at most ${o.maxRework} times; after that, ask the user.`,
        o.onFail === 'halt' ? 'If one member fails, halt everyone and tell the user.' : 'If one member fails, the others carry on.',
        o.reports === 'rounds' ? 'Tell the user only when a round ends and when you need them; the battle panel shows the rest.' : 'Tell the user about every step.',
    ].filter(Boolean);
    const objectives = [
        ...squad.objectives.map(x => `- \`${objectiveLine(x)}\``),
        ...(squad.signoff ? ['- the reviewer signs off (`alma legion debrief --signoff` once it has)'] : []),
    ];
    const steps = [
        scout
            ? `Scout. Start ${titleCase(scout.unit.callsign)} first: \`alma legion spawn ${scout.unit.callsign} "<what to map>" --file - <<'EOF'\` … \`EOF\`. It reads and reports; it changes nothing. When it reports, record what it read: \`alma legion scout --files <n> --dir <folder> --dir <folder> …\`.`
            : null,
        `Plan. File the rounds as JSON: \`alma legion plan --file - <<'EOF'\` {"rounds":[{"title":"Define the interfaces","tasks":[{"callsign":"<callsign>","what":"<its piece>","area":"<folder>","est":<minutes>}]}, …], "conflicts":[{"path":"<file or glob>","callsigns":["<a>","<b>"]}]} \`EOF\`. Name every file that several members will touch as a conflict.${o.confirmBrief ? ' The user sees the briefing and confirms it: wait for the message that says go (it carries their choice for each conflict).' : ''}${op.scoutOnly ? ' This operation is scouting only: once the plan is filed, stop; nobody else starts.' : ''}`,
        op.scoutOnly
            ? null
            : `Rounds. \`alma legion round\` starts the next round. Start each of its members with \`alma legion spawn <callsign> "<its piece>" --file - <<'EOF'\` … \`EOF\` (it uses that unit's agent, model and computer, and links the thread to the operation; titles are "<Callsign>: <its piece>"). Or in one call: \`alma legion go\` starts the next round and spawns all its members, each with its task's "brief" from the plan when it has one, else its "what" (\`alma legion go --plan - <<'EOF'\` … \`EOF\` files the plan first).`,
        op.scoutOnly
            ? null
            : 'As work lands: `alma legion take <callsign> <folder> --tests 38/38` when an area is changed and its tests pass; `alma legion report <callsign> "<one line>" [--dir <folder> --progress 0.5]` for progress worth telling.',
        'When only the user can decide: `alma legion ask <callsign> "<question>" --option "<a>" --option "<b>"`. The answer comes back to you as a message; keep the rest moving meanwhile.',
        'A rework: send it back (`alma lead send <n>`) and record it with `alma legion lesson <callsign> "<what to do differently>"`; the lesson goes with that unit into every later operation.',
        op.scoutOnly
            ? null
            : `Debrief. When the work is in, \`alma legion debrief\`. It runs the objectives and prints what failed. Send failures back to their owners, then debrief again. If the task cannot be done, \`alma legion debrief --end "<why>" --lost\` ends it as lost; if the user calls it off, \`--end "<why>"\` alone stops it, neither won nor lost. Then tell the user the result in two or three lines.`,
    ].filter(Boolean);
    return `<legion-op id="${op.id}">
You command the squad "${squad.name}" (formation: ${squad.formation}) in ${squad.cwd}.

Task: ${op.task}${cmdCarried ? `\n\n${cmdCarried}` : ''}

Your squad — each one runs with exactly its agent, model and computer:
${roster || '- (no members: do the task with lead threads of your own choosing)'}

How this squad fights — ${FORMATION_PLAY[squad.formation]}

How the operation runs (every \`alma legion\` command here applies to this operation):
${steps.map((x, n) => `${n + 1}. ${x}`).join('\n')}

Standing orders:
${rules.map(r => `- ${r}`).join('\n')}

Objectives — the operation is won only when these pass:
${objectives.length ? objectives.join('\n') : '- none set: the reviewer signs off instead (`alma legion debrief --signoff`)'}
</legion-op>`;
}

/** What a debrief prints. */
export function debriefText(op: Op, runs: ObjectiveRun[], promoted: Record<string, number>, mvp?: string): string {
    const lines = runs.map(r => `${r.ok ? '✓' : '✗'} ${objectiveLine(r)}${r.ok ? '' : ` (exit ${r.code ?? 'timeout'})`} · ${Math.round(r.ms / 1000)}s`);
    const failed = runs.filter(r => !r.ok);
    const head =
        op.state === 'won'
            ? `Operation ${op.id} won.`
            : op.state === 'lost'
              ? `Operation ${op.id} ended as lost.`
              : op.state === 'ended'
                ? `Operation ${op.id} ended by hand (not counted as lost).`
                : runs.length
                ? `Operation ${op.id}: ${failed.length} of ${runs.length} objectives failed.`
                : `Operation ${op.id}: no objectives to run.`;
    const tails = failed.map(r => `--- ${objectiveLine(r)} ---\n${r.tail}`).join('\n\n');
    const promo = Object.entries(promoted).map(([c, l]) => `${titleCase(c)} → ${RANK_NAMES[l]}`);
    return [
        head,
        lines.join('\n'),
        tails,
        mvp && op.state === 'won' ? `MVP: ${titleCase(mvp)}` : '',
        promo.length ? `Promoted: ${promo.join(', ')}` : '',
        op.state === 'active' && failed.length ? 'Send each failure back to its owner, then debrief again.' : '',
    ]
        .filter(Boolean)
        .join('\n\n');
}

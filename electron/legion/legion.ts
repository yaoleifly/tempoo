/**
 * Legion (docs/legion.md): a roster of named units that outlive any one
 * conversation, squads of them bound to a project, and operations — a squad
 * deployed on a task. An operation is a lead (electron/lead): the commander
 * is the lead conversation and starts every other member with
 * `alma lead spawn`; legion adds who to start, the orders, the objectives a
 * debrief runs, and the record (ranks) that carries over.
 */
import { spawn as spawnProc, execFile } from 'child_process';
import crypto from 'crypto';
import fs from 'fs';
import path from 'path';
import {
    AGENTS,
    applyOutcome,
    CALLSIGN_RE,
    churnByDir,
    commanderBrief,
    DEFAULT_ORDERS,
    debriefText,
    emptyStats,
    FORMATION_OF,
    isAgent,
    isFormation,
    isLocalBase,
    isRole,
    isTemplate,
    ROLES,
    mvpOf,
    nextCallsign,
    objectivesOf,
    passed,
    planSlots,
    rankOf,
    RANK_NAMES,
    regionOf,
    SKIP_DIRS,
    squadName,
    staff,
    titleCase,
    type Agent,
    type Objective,
    type ObjectiveRun,
    type Op,
    type Orders,
    type Region,
    type Role,
    type Scan,
    type Slot,
    type Squad,
    type Template,
    type Unit,
    type Ask,
    type FeedItem,
    type FeedKind,
    type Stats,
    AGENT_LABELS,
    objectiveLine,
} from './core';
import {
    conflictOrder,
    estimate,
    isConflictChoice,
    isLink,
    layoutBoard,
    median,
    minutesIn,
    mvpFrom,
    parsePlan,
    perkOptions,
    pickBase,
    PlanError,
    progressOf,
    regionFor,
    slotsFor,
    squadRecord,
    stepMember,
    supportOf,
    type Ability,
    type Base,
    type Member,
    type MemberState,
    type Service,
} from './battle';
import { noSquadHere, squadAt } from './place';

export class LegionError extends Error {
    constructor(
        readonly status: number,
        message: string
    ) {
        super(message);
    }
}

export interface LegionProject {
    id: string;
    name: string;
    cwd: string;
}

export interface LegionHost {
    /** A local Alma project by id. */
    project(id: string): LegionProject | null;
    /** The local Alma project at this folder, if any. */
    projectAt(cwd: string): LegionProject | null;
    installedAgents(): Promise<string[]>;
    computers(): Promise<{ id: string; label: string; state: string }[]>;
    /** A new Alma chat in a project; its thread id. */
    createThread(title: string, opts: { projectId?: string; model?: string; effort?: string }): string;
    sendAlma(threadId: string, text: string, opts?: { model?: string; reasoningEffort?: string }): Promise<{ status: number; body: unknown }>;
    /** Opens a herdr chat here with `text`; its pane id. `reasoningEffort` becomes the agent's own effort flag. */
    startHerdr?(body: { text: string; agent: string; title: string; cwd: string; args?: string[]; new_workspace?: boolean; reasoningEffort?: string }): Promise<string>;
    /** Lead mode on for a conversation (LeadService.startLead). */
    startLead(b: { ref: string; goal: string; title?: string; self?: boolean }): { ref: string; title: string };
    changed?(): void;
    // The battle. Each is optional so a bare host (tests, older wiring) still deploys and debriefs.
    /** The lead's threads (LeadService.status). */
    leadStatus?(ref: string): { children: { ref: string; n: number; title: string; state: string; lastReply: string | null }[] } | null;
    /** Starts a thread under a lead (LeadService.spawn). */
    leadSpawn?(b: Record<string, unknown>): Promise<{ ref: string; n: number; title: string; state: string }>;
    /** Sends to one of a lead's threads (LeadService.send). */
    leadSend?(b: { lead: string; child: string; text: string }): Promise<unknown>;
    /** A message to a conversation as the user would type it; false while it is busy (try again). */
    tell?(ref: string, text: string): Promise<boolean>;
    /** A push to the user's phone. */
    notify?(n: { ref: string; title: string; body: string; data?: Record<string, string> }): void;
    /** Dollars a conversation has spent since a time, when known. */
    costOf?(ref: string, since: number): Promise<number | null>;
    /** This computer as a base. */
    localBase?(): Promise<Pick<Base, 'cores' | 'load' | 'memUsed' | 'memTotal' | 'tools'> & { label: string }>;
    /** Another computer as a base, when its Alma tells. */
    remoteBase?(computerId: string): Promise<Partial<Base> | null>;
    /** Changed files and branches left to land in a folder (git). */
    changes?(cwd: string): Promise<{ files: number; branches: string[] }>;
}

export interface LegionServiceOptions {
    file: string;
    host: LegionHost;
    now?: () => number;
    /** How long one objective may run. */
    objectiveTimeoutMs?: number;
    /** How often active operations are checked. */
    tickMs?: number;
}

interface Store {
    version: 1;
    units: Unit[];
    squads: Squad[];
    ops: Op[];
}

const OBJECTIVE_TIMEOUT_MS = 15 * 60_000;
const TAIL = 4000;
const MAX_OPS = 200;

const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
const newId = (p: string) => `${p}_${crypto.randomBytes(5).toString('hex')}`;

export interface UnitView extends Unit {
    rank: number;
    rankName: string;
    /** Squads it serves in. */
    squads: string[];
    /** Its record at a glance. */
    record: { rate: number; reworkRate: number; medianMinutes: number; costPerOp: number };
    /** Who it fought beside. */
    support: { callsign: string; ops: number; wins: number; link: boolean }[];
    /** In an operation now. */
    busy: boolean;
}

export interface SquadView extends Omit<Squad, 'slots'> {
    slots: (Slot & { unit: UnitView | null; recruit: boolean })[];
    /** Its operation in progress. */
    activeOp: Op | null;
    lastOp: Op | null;
    record: { wins: number; losses: number; last: number | null };
    /** Support links between neighbouring slots: indexes i and i+1. */
    links: number[];
}

/** An operation with what a battle panel needs around it. */
export interface OpView {
    op: Op;
    squad: { id: string; name: string; formation: Squad['formation']; cwd: string; orders: Orders; signoff: boolean; objectives: Objective[] };
    /** Members' share of their cells taken, by callsign. */
    progress: Record<string, number>;
}

const TICK_MS = 4000;
const COST_MS = 30_000;
const FEED_MAX = 200;
const HISTORY_MAX = 40;

export class LegionService {
    private store: Store = { version: 1, units: [], squads: [], ops: [] };
    private timer: NodeJS.Timeout | null = null;
    private ticking = false;
    private mappedOld = false;
    private lastCost = 0;
    /** Messages for commanders that were busy: lead ref → texts. */
    private tells = new Map<string, string[]>();

    constructor(private readonly options: LegionServiceOptions) {
        this.load();
    }

    private get host() {
        return this.options.host;
    }
    private now() {
        return this.options.now?.() ?? Date.now();
    }

    // ── Store ────────────────────────────────────────────────────────

    private load(): void {
        try {
            const raw = JSON.parse(fs.readFileSync(this.options.file, 'utf8')) as Partial<Store>;
            if (raw && typeof raw === 'object')
                this.store = {
                    version: 1,
                    units: Array.isArray(raw.units) ? raw.units : [],
                    squads: Array.isArray(raw.squads) ? raw.squads : [],
                    ops: Array.isArray(raw.ops) ? raw.ops : [],
                };
        } catch (err) {
            if ((err as NodeJS.ErrnoException)?.code !== 'ENOENT') console.warn('[legion] load:', err instanceof Error ? err.message : err);
        }
    }

    private save(): void {
        try {
            fs.mkdirSync(path.dirname(this.options.file), { recursive: true });
            const tmp = `${this.options.file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(this.store, null, 1));
            fs.renameSync(tmp, this.options.file);
        } catch (err) {
            console.warn('[legion] save:', err instanceof Error ? err.message : err);
        }
        try {
            this.host.changed?.();
        } catch {
            /* a broadcast is best effort */
        }
    }

    // ── Views ────────────────────────────────────────────────────────

    private unitView(u: Unit): UnitView {
        const rank = rankOf(u.stats);
        const h = u.history ?? [];
        const st = u.stats;
        return {
            ...u,
            rank,
            rankName: RANK_NAMES[rank],
            squads: this.store.squads.filter(s => s.slots.some(x => x.unitId === u.id)).map(s => s.id),
            record: {
                rate: st.ops ? st.wins / st.ops : 0,
                reworkRate: st.ops ? st.reworks / st.ops : 0,
                medianMinutes: Math.round(median(h.map(x => x.minutes))),
                costPerOp: st.ops ? Math.round(((st.cost ?? 0) / st.ops) * 100) / 100 : 0,
            },
            support: supportOf(u).map(x => ({ ...x, link: isLink(x) })),
            busy: this.store.ops.some(o => o.state === 'active' && o.members?.some(m => m.unitId === u.id && m.state !== 'withdrawn')),
        };
    }

    private squadView(s: Squad): SquadView {
        const ops = this.store.ops.filter(o => o.squadId === s.id);
        const recruits = new Set(s.scaffold?.recruits ?? []);
        return {
            ...s,
            slots: s.slots.map(x => {
                const u = this.unit(x.unitId);
                return { ...x, unit: u ? this.unitView(u) : null, recruit: recruits.has(x.unitId) };
            }),
            activeOp: ops.find(o => o.state === 'active') ?? null,
            lastOp: ops.filter(o => o.state !== 'active').sort((a, b) => (b.endedAt ?? 0) - (a.endedAt ?? 0))[0] ?? null,
            record: squadRecord(ops, s),
            links: s.slots.flatMap((x, i) => {
                const a = this.unit(x.unitId);
                const b = s.slots[i + 1] && this.unit(s.slots[i + 1].unitId);
                if (!a || !b) return [];
                const sup = supportOf(a).find(y => y.callsign === b.callsign);
                return sup && isLink(sup) ? [i] : [];
            }),
        };
    }

    private unit(id: string): Unit | undefined {
        return this.store.units.find(u => u.id === id);
    }

    /** A unit by id or callsign. */
    private findUnit(v: unknown): Unit {
        const k = str(v)?.toLowerCase();
        const u = k ? this.store.units.find(x => x.id === k || x.callsign === k) : undefined;
        if (!u) throw new LegionError(404, `no unit ${k ?? ''}`.trim());
        return u;
    }

    /**
     * A squad by id or name; with none given, the one for `cwd`. The only
     * squad there is stands in for a caller that says nothing of where it is,
     * never for one in another project: a chat in B that ran `alma legion
     * deploy` became the commander of A's squad, its members at work in A's
     * folder and their reports in B's chat (X: @0x0000001b).
     */
    private findSquad(v: unknown, cwd?: string): Squad {
        const k = str(v);
        const all = this.store.squads;
        if (k) {
            const s = all.find(x => x.id === k) ?? all.find(x => x.name.toLowerCase() === k.toLowerCase());
            if (!s) throw new LegionError(404, `no squad ${k}`);
            return s;
        }
        if (cwd) {
            const s = squadAt(all, cwd);
            if (!s) throw new LegionError(404, noSquadHere(all, cwd));
            return s;
        }
        if (all.length === 1) return all[0];
        throw new LegionError(404, 'which squad? (pass --squad)');
    }

    private findOp(v: unknown, lead?: string): Op {
        const k = str(v);
        const o = k
            ? this.store.ops.find(x => x.id === k)
            : lead
              ? this.store.ops.filter(x => x.lead === lead).sort((a, b) => b.startedAt - a.startedAt)[0]
              : undefined;
        if (!o) throw new LegionError(404, k ? `no operation ${k}` : 'which operation? (pass --op)');
        return o;
    }

    roster(): { units: UnitView[] } {
        return { units: this.store.units.map(u => this.unitView(u)).sort((a, b) => b.rank - a.rank || a.createdAt - b.createdAt) };
    }

    squads(q: Record<string, unknown> = {}): { squads: SquadView[] } {
        const cwd = str(q.cwd);
        const projectId = str(q.projectId);
        let list = this.store.squads;
        if (projectId) list = list.filter(s => s.projectId === projectId);
        if (cwd) list = list.filter(s => s.cwd === cwd);
        return { squads: list.map(s => this.squadView(s)) };
    }

    squad(q: Record<string, unknown>): SquadView {
        return this.squadView(this.findSquad(q.squad ?? q.id, str(q.cwd)));
    }

    ops(q: Record<string, unknown> = {}): { ops: Op[] } {
        const squad = str(q.squad);
        const list = squad ? this.store.ops.filter(o => o.squadId === this.findSquad(squad).id) : this.store.ops;
        return { ops: [...list].sort((a, b) => b.startedAt - a.startedAt).slice(0, 50) };
    }

    // ── Scaffold ─────────────────────────────────────────────────────

    /** Where a body points: a project id, or a folder. */
    private where(b: Record<string, unknown>): { cwd: string; projectId: string | null; name: string } {
        const pid = str(b.projectId);
        if (pid) {
            const p = this.host.project(pid);
            if (!p) throw new LegionError(404, 'project not found');
            if (!p.cwd) throw new LegionError(400, 'this project has no folder on this computer');
            return { cwd: p.cwd, projectId: p.id, name: p.name };
        }
        const cwd = str(b.cwd);
        if (!cwd) throw new LegionError(400, 'cwd or projectId required');
        const abs = path.resolve(cwd);
        if (!fs.existsSync(abs) || !fs.statSync(abs).isDirectory()) throw new LegionError(400, `${abs} is not a folder`);
        const p = this.host.projectAt(abs);
        return { cwd: abs, projectId: p?.id ?? null, name: p?.name || path.basename(abs) };
    }

    /** Reads a folder: its regions (root and first level), their tests and how busy each was this month. */
    async scan(cwd: string, name: string): Promise<Scan> {
        const regions: Region[] = [];
        const churn = await gitChurn(cwd);
        const look = (dir: string): Region | null => {
            const abs = path.join(cwd, dir);
            let files: Set<string>;
            try {
                files = new Set(fs.readdirSync(abs));
            } catch {
                return null;
            }
            let pkg = null;
            if (files.has('package.json')) {
                try {
                    pkg = JSON.parse(fs.readFileSync(path.join(abs, 'package.json'), 'utf8'));
                } catch {
                    /* unreadable */
                }
            }
            const r = regionOf(files, pkg);
            return r ? { dir, kind: r.kind, ...(r.test ? { test: r.test } : {}), churn: dir ? (churn.get(dir) ?? 0) : 0 } : null;
        };
        const root = look('');
        if (root) regions.push(root);
        let entries: fs.Dirent[] = [];
        try {
            entries = fs.readdirSync(cwd, { withFileTypes: true });
        } catch {
            /* unreadable */
        }
        for (const e of entries) {
            if (!e.isDirectory() || e.name.startsWith('.') || SKIP_DIRS.has(e.name)) continue;
            const r = look(e.name);
            if (r) regions.push(r);
            else if ((churn.get(e.name) ?? 0) > 0) regions.push({ dir: e.name, kind: 'dir', churn: churn.get(e.name)! });
        }
        if (root && regions.length > 1) root.churn = churn.get('') ?? 0;
        const agents = (await this.host.installedAgents().catch(() => [] as string[])).filter(isAgent) as Agent[];
        const computers = await this.host.computers().catch(() => []);
        return { name, regions, agents, computers };
    }

    private newUnit(role: Role, agent: Agent, callsign: string): Unit {
        return { id: newId('u'), callsign, role, agent, notes: [], stats: emptyStats(), createdAt: this.now() };
    }

    /**
     * One click: reads the project and makes a squad for it — veterans where
     * the roster has them, recruits for the rest. With `squad` it re-templates
     * that fresh scaffold in place (its recruits are replaced).
     */
    async scaffold(b: Record<string, unknown>): Promise<SquadView> {
        const template: Template = isTemplate(b.template) ? b.template : 'standard';
        let squad: Squad | undefined;
        if (str(b.squad)) {
            squad = this.findSquad(b.squad);
            if (!squad.scaffold) throw new LegionError(409, 'this squad has been changed by hand; its template is fixed');
            if (this.activeOp(squad.id)) throw new LegionError(409, 'this squad is in an operation');
        }
        const at = squad ? { cwd: squad.cwd, projectId: squad.projectId ?? null, name: squad.scaffold!.scan.name } : this.where(b);
        const scan = await this.scan(at.cwd, at.name);
        if (squad) this.dropRecruits(squad);
        const plan = planSlots(scan, template);
        const { slots, recruits } = staff(plan, this.store.units, (r, a, c) => this.newUnit(r, a, c));
        this.store.units.push(...recruits);
        const objectives = objectivesOf(scan);
        const summary = { name: scan.name, regions: scan.regions.length, agents: scan.agents, computers: scan.computers.length, objectives: objectives.length };
        const now = this.now();
        if (squad) {
            Object.assign(squad, { formation: FORMATION_OF[template], slots, objectives, scaffold: { template, recruits: recruits.map(u => u.id), scan: summary }, updatedAt: now });
        } else {
            squad = {
                id: newId('sq'),
                name: str(b.name) ?? squadName(scan.name, this.store.squads.map(s => s.name)),
                cwd: at.cwd,
                projectId: at.projectId,
                formation: FORMATION_OF[template],
                slots,
                orders: { ...DEFAULT_ORDERS },
                objectives,
                scaffold: { template, recruits: recruits.map(u => u.id), scan: summary },
                createdAt: now,
                updatedAt: now,
            };
            this.store.squads.push(squad);
        }
        this.save();
        return this.squadView(squad);
    }

    /** Removes a scaffold's recruits that serve nowhere else and never fought. */
    private dropRecruits(s: Squad): void {
        const ids = new Set(s.scaffold?.recruits ?? []);
        this.store.units = this.store.units.filter(
            u => !ids.has(u.id) || u.stats.ops > 0 || this.store.squads.some(o => o.id !== s.id && o.slots.some(x => x.unitId === u.id))
        );
    }

    /** Undo a fresh scaffold: the squad and its recruits go; veterans stay on the roster. */
    undo(b: Record<string, unknown>): { ok: true; removed: string[] } {
        const s = this.findSquad(b.squad);
        if (!s.scaffold) throw new LegionError(409, 'only a fresh scaffold can be undone; use delete');
        if (this.activeOp(s.id)) throw new LegionError(409, 'this squad is in an operation');
        const before = new Set(this.store.units.map(u => u.callsign));
        this.dropRecruits(s);
        this.store.squads = this.store.squads.filter(x => x.id !== s.id);
        this.save();
        const after = new Set(this.store.units.map(u => u.callsign));
        return { ok: true, removed: [...before].filter(c => !after.has(c)) };
    }

    // ── Editing ──────────────────────────────────────────────────────

    private touched(s: Squad): void {
        // Once edited by hand, the squad is the user's: keep its recruits.
        delete s.scaffold;
        s.updatedAt = this.now();
    }

    createSquad(b: Record<string, unknown>): SquadView {
        const at = this.where(b);
        const now = this.now();
        const s: Squad = {
            id: newId('sq'),
            name: str(b.name) ?? squadName(at.name, this.store.squads.map(x => x.name)),
            cwd: at.cwd,
            projectId: at.projectId,
            formation: isFormation(b.formation) ? b.formation : 'relay',
            slots: [],
            orders: { ...DEFAULT_ORDERS },
            objectives: [],
            createdAt: now,
            updatedAt: now,
        };
        this.store.squads.push(s);
        this.save();
        return this.squadView(s);
    }

    updateSquad(b: Record<string, unknown>): SquadView {
        const s = this.findSquad(b.squad);
        if (str(b.name)) s.name = str(b.name)!.slice(0, 80);
        if (isFormation(b.formation)) s.formation = b.formation;
        if (b.orders && typeof b.orders === 'object') s.orders = ordersOf({ ...s.orders, ...(b.orders as object) });
        if (Array.isArray(b.objectives)) s.objectives = objectivesFrom(b.objectives);
        if (typeof b.signoff === 'boolean') s.signoff = b.signoff;
        if (Array.isArray(b.slots)) {
            const slots: Slot[] = [];
            for (const x of b.slots as Record<string, unknown>[]) {
                const u = this.findUnit(x?.unitId ?? x?.callsign);
                if (slots.some(y => y.unitId === u.id)) continue;
                slots.push({ unitId: u.id, ...(typeof x.area === 'string' ? { area: x.area.trim() } : {}) });
            }
            s.slots = slots;
        }
        this.touched(s);
        this.save();
        return this.squadView(s);
    }

    deleteSquad(b: Record<string, unknown>): { ok: true } {
        const s = this.findSquad(b.squad);
        if (this.activeOp(s.id)) throw new LegionError(409, 'this squad is in an operation');
        this.store.squads = this.store.squads.filter(x => x.id !== s.id);
        this.save();
        return { ok: true };
    }

    /** A new unit; with `squad`, it joins that squad too. */
    recruit(b: Record<string, unknown>): UnitView {
        const rawRole = str(b.role);
        if (rawRole && !isRole(rawRole)) throw new LegionError(400, `unknown role ${rawRole}; supported: ${ROLES.join(', ')}`);
        const role = rawRole && isRole(rawRole) ? rawRole : 'eng';
        const rawAgent = str(b.agent);
        if (rawAgent && !isAgent(rawAgent)) throw new LegionError(400, `unknown agent ${rawAgent}; supported: ${AGENTS.join(', ')}`);
        const agent = rawAgent && isAgent(rawAgent) ? rawAgent : role === 'cmd' ? 'alma' : 'claude';
        const taken = this.store.units.map(u => u.callsign);
        let callsign = str(b.callsign)?.toLowerCase() ?? nextCallsign(taken);
        if (!CALLSIGN_RE.test(callsign)) throw new LegionError(400, 'a callsign is up to 24 letters, digits and dashes, starting with a letter');
        if (taken.includes(callsign)) throw new LegionError(409, `${titleCase(callsign)} is already on the roster`);
        const u = this.newUnit(role, agent, callsign);
        if (str(b.model)) u.model = str(b.model);
        if (str(b.effort)) u.effort = str(b.effort);
        if (Array.isArray(b.notes)) u.notes = (b.notes as unknown[]).map(str).filter((x): x is string => !!x).slice(0, 12);
        if (Array.isArray(b.skills)) u.skills = (b.skills as unknown[]).map(str).filter((x): x is string => !!x).slice(0, 12);
        if (str(b.fromRef)) u.origin = { ref: str(b.fromRef)!, title: (str(b.fromTitle) ?? '').slice(0, 120) };
        if (b.computer && typeof b.computer === 'object') {
            const c = b.computer as { id?: unknown; label?: unknown };
            if (typeof c.id === 'string' && typeof c.label === 'string') u.computer = { id: c.id, label: c.label };
        }
        this.store.units.push(u);
        if (str(b.squad)) {
            const s = this.findSquad(b.squad);
            s.slots.push({ unitId: u.id, ...(typeof b.area === 'string' ? { area: b.area.trim() } : {}) });
            this.touched(s);
        }
        this.save();
        return this.unitView(u);
    }

    updateUnit(b: Record<string, unknown>): UnitView {
        const u = this.findUnit(b.unit);
        const rawRole = str(b.role);
        if (rawRole) {
            if (!isRole(rawRole)) throw new LegionError(400, `unknown role ${rawRole}; supported: ${ROLES.join(', ')}`);
            u.role = rawRole;
        }
        const rawAgent = str(b.agent);
        if (rawAgent) {
            if (!isAgent(rawAgent)) throw new LegionError(400, `unknown agent ${rawAgent}; supported: ${AGENTS.join(', ')}`);
            // Efforts are each agent's own words: another agent starts at its default.
            if (rawAgent !== u.agent && b.effort === undefined) delete u.effort;
            u.agent = rawAgent;
        }
        if (b.model !== undefined) {
            if (str(b.model)) u.model = str(b.model);
            else delete u.model;
        }
        if (b.effort !== undefined) {
            if (str(b.effort)) u.effort = str(b.effort);
            else delete u.effort;
        }
        if (b.computer !== undefined) {
            const c = b.computer as { id?: unknown; label?: unknown } | null;
            if (c && typeof c.id === 'string' && typeof c.label === 'string') u.computer = { id: c.id, label: c.label };
            else delete u.computer;
        }
        if (Array.isArray(b.notes)) u.notes = (b.notes as unknown[]).map(str).filter((x): x is string => !!x).slice(0, 12);
        if (Array.isArray(b.skills)) u.skills = (b.skills as unknown[]).map(str).filter((x): x is string => !!x).slice(0, 12);
        if (str(b.callsign)) {
            const c = str(b.callsign)!.toLowerCase();
            if (!CALLSIGN_RE.test(c)) throw new LegionError(400, 'a callsign is up to 24 letters, digits and dashes, starting with a letter');
            if (this.store.units.some(x => x.id !== u.id && x.callsign === c)) throw new LegionError(409, `${titleCase(c)} is already on the roster`);
            u.callsign = c;
        }
        for (const s of this.store.squads) if (s.slots.some(x => x.unitId === u.id) && s.scaffold) this.touched(s);
        this.save();
        return this.unitView(u);
    }

    /** Off the roster and out of every squad. */
    dismiss(b: Record<string, unknown>): { ok: true } {
        const u = this.findUnit(b.unit);
        for (const s of this.store.squads) {
            if (!s.slots.some(x => x.unitId === u.id)) continue;
            if (this.activeOp(s.id)) throw new LegionError(409, `${titleCase(u.callsign)} is in an operation`);
            s.slots = s.slots.filter(x => x.unitId !== u.id);
            this.touched(s);
        }
        this.store.units = this.store.units.filter(x => x.id !== u.id);
        this.save();
        return { ok: true };
    }

    // ── Operations ───────────────────────────────────────────────────

    private activeOp(squadId: string): Op | undefined {
        return this.store.ops.find(o => o.squadId === squadId && o.state === 'active');
    }

    private members(s: Squad) {
        return s.slots.flatMap(slot => {
            const unit = this.unit(slot.unitId);
            return unit ? [{ unit, slot }] : [];
        });
    }

    /**
     * Sends a squad on a task. With `lead` (a conversation's ref, from the
     * CLI) that conversation commands and gets the brief back to read; without
     * it a new chat is opened in the project for the commander and handed the
     * brief as its first message.
     */
    async deploy(b: Record<string, unknown>): Promise<{ op: Op; lead: string; brief: string; threadId?: string }> {
        const s = this.findSquad(b.squad, str(b.cwd));
        const task = str(b.task);
        if (!task) throw new LegionError(400, 'task required');
        const running = this.activeOp(s.id);
        if (running) throw new LegionError(409, `${s.name} is already in operation ${running.id}; debrief or end it first`);
        const members = this.members(s);
        const cmd = members.find(m => m.unit.role === 'cmd')?.unit;
        const orders = { ...DEFAULT_ORDERS, ...s.orders };
        const hasScout = members.some(m => m.unit.role === 'sco');
        const scan = await this.scan(s.cwd, s.name).catch(() => null);
        const board = layoutBoard(scan?.regions ?? [], s.objectives, !hasScout);
        const bases = orders.base === 'auto' && this.host.remoteBase ? await this.bases().then(r => r.bases).catch(() => [] as Base[]) : [];
        const taken = new Map<string, number>();
        const fighting = members
            .filter(m => m.unit.role !== 'cmd')
            .map(m => {
                let base: string | undefined;
                const forceLocal = orders.base === 'here';
                if (!forceLocal && !m.unit.computer && m.unit.agent !== 'alma') {
                    if (orders.base && orders.base !== 'auto') {
                        const low = orders.base.toLowerCase();
                        base = (scan?.computers ?? []).find(c => c.id === orders.base || c.label.toLowerCase() === low)?.label;
                    } else if (orders.base === 'auto' && bases.length > 1) {
                        const kind = board.regions.find(r => r.dir === m.slot.area)?.kind;
                        const pick = pickBase(kind, bases, taken);
                        if (pick) {
                            taken.set(pick.id, (taken.get(pick.id) ?? 0) + 1);
                            if (!pick.local) base = pick.label;
                        }
                    }
                }
                const mem = this.newMember(m.unit, m.slot, base);
                if (forceLocal) delete mem.base;
                return mem;
            });
        for (const m of fighting) {
            const r = m.area !== undefined ? board.regions.find(x => x.dir === m.area) : undefined;
            if (r && !r.owner) r.owner = m.callsign;
        }
        const scoutOnly = b.scoutOnly === true && hasScout;
        const op: Op = {
            id: newId('op'),
            squadId: s.id,
            task: task.slice(0, 4000),
            lead: '',
            state: 'active',
            startedAt: this.now(),
            debriefs: [],
            reworks: {},
            phase: hasScout || orders.confirmBrief !== false ? 'briefing' : 'battle',
            ...(scoutOnly ? { scoutOnly: true } : {}),
            board,
            members: fighting,
            rounds: [],
            round: 0,
            conflicts: [],
            asks: [],
            feed: [],
            cost: 0,
            estimate: estimate([{ title: '', tasks: fighting.filter(m => m.role !== 'sco').map(m => ({ callsign: m.callsign, what: '' })) }], fighting.map(m => this.unit(m.unitId)!).filter(Boolean)),
        };
        const brief = commanderBrief({ op, squad: s, members });
        const title = `${s.name}: ${task.split('\n')[0].slice(0, 60)}`;
        let lead = str(b.lead);
        let threadId: string | undefined;
        // The commander starts on its unit's model and thinking effort, as a member does (Discord: jym).
        const cmdEffort = cmd?.effort;
        if (lead) {
            this.host.startLead({ ref: lead, goal: task, self: b.self === true });
        } else if (!cmd || cmd.agent === 'alma') {
            threadId = this.host.createThread(title, { ...(s.projectId ? { projectId: s.projectId } : {}), ...(cmd?.model ? { model: cmd.model } : {}), ...(cmdEffort ? { effort: cmdEffort } : {}) });
            lead = `alma:${threadId}`;
            this.host.startLead({ ref: lead, goal: task, title });
        } else {
            if (!this.host.startHerdr) throw new LegionError(503, 'herdr is not available on this computer');
            const pane = await this.host.startHerdr({ text: brief, agent: cmd.agent, title, cwd: s.cwd, new_workspace: true, ...(cmd.model ? { args: ['--model', cmd.model] } : {}), ...(cmdEffort ? { reasoningEffort: cmdEffort } : {}) });
            lead = `herdr:${pane}`;
            this.host.startLead({ ref: lead, goal: task, title });
        }
        op.lead = lead;
        this.store.ops.push(op);
        if (this.store.ops.length > MAX_OPS) this.store.ops = this.store.ops.filter(o => o.state === 'active').concat(this.store.ops.filter(o => o.state !== 'active').slice(-MAX_OPS));
        this.save();
        this.start();
        if (threadId) {
            const r = await this.host.sendAlma(threadId, brief, cmd?.model || cmdEffort ? { ...(cmd?.model ? { model: cmd.model } : {}), ...(cmdEffort ? { reasoningEffort: cmdEffort } : {}) } : undefined);
            if (r.status >= 400) {
                const msg = (r.body as { error?: string })?.error ?? `HTTP ${r.status}`;
                throw new LegionError(r.status, `the commander's chat was made (${lead}) but did not start: ${msg}`);
            }
        } else if (lead && b.sendBrief === true && this.host.tell) {
            // From a chat's /legion: the brief goes into that chat.
            this.tells.set(lead, [...(this.tells.get(lead) ?? []), brief]);
            void this.flushTells();
            this.startTellRetry();
        }
        return { op, lead, brief, ...(threadId ? { threadId } : {}) };
    }

    /**
     * Runs the operation's objectives. All green → won (stats, ranks, MVP);
     * `end` ends it as lost; otherwise it stays active and the failures come
     * back. `rework` (callsigns) records work sent back.
     */
    async debrief(b: Record<string, unknown>): Promise<{ op: Op; runs: ObjectiveRun[]; text: string }> {
        const op = this.findOp(b.op, str(b.lead));
        if (op.state !== 'active') throw new LegionError(409, `operation ${op.id} has ended (${op.state})`);
        const s = this.store.squads.find(x => x.id === op.squadId);
        const rework = (Array.isArray(b.rework) ? b.rework : str(b.rework) ? [b.rework] : []).map(x => String(x).toLowerCase());
        const why = str(b.why);
        for (const c of rework) {
            const m = op.members?.find(x => x.callsign === c);
            if (m) this.rework(op, m, why);
            else op.reworks[c] = (op.reworks[c] ?? 0) + 1;
        }
        if (b.signoff === true) op.signedOff = true;
        const endWhy = typeof b.end === 'string' ? b.end.trim() || 'ended' : b.end === true ? 'ended' : null;
        // --lost with --end: given up on, a loss; --end alone: stopped by hand.
        const gaveUp = !!endWhy && b.lost === true;
        let runs: ObjectiveRun[] = [];
        if (!endWhy && s) {
            runs = [];
            for (const o of s.objectives) runs.push(await this.runObjective(s.cwd, o));
            op.debriefs.push({ at: this.now(), runs });
            // A green objective takes its region.
            for (const r of runs) {
                const reg = op.board?.regions.find(x => x.dir === r.dir);
                if (reg && r.ok) {
                    reg.state = 'taken';
                    reg.progress = 1;
                }
            }
        }
        const objectivesOk = s ? (s.objectives.length ? passed(runs) : !!op.signedOff) : false;
        const won = !endWhy && objectivesOk && (!s?.signoff || !!op.signedOff);
        let promoted: Record<string, number> = {};
        if (won || endWhy) {
            const now = this.now();
            // --end is the commander or the user stopping it, told apart from a loss, given up on with --lost (Discord: jym).
            op.state = won ? 'won' : gaveUp ? 'lost' : 'ended';
            op.endedAt = now;
            if (endWhy) op.summary = endWhy.slice(0, 2000);
            for (const m of op.members ?? []) {
                const open = m.segments[m.segments.length - 1];
                if (open && open.to === undefined) open.to = now;
            }
            const cur = op.rounds?.[(op.round ?? 0) - 1];
            if (cur && !cur.endedAt) cur.endedAt = now;
            const units = s ? this.members(s).map(m => m.unit) : [];
            // Members swapped in or sent as reinforcement fought too.
            for (const m of op.members ?? []) {
                const u = this.unit(m.unitId);
                if (u && !units.includes(u) && m.segments.length) units.push(u);
            }
            const minutes = Math.round((now - op.startedAt) / 60_000);
            promoted = applyOutcome(units, op, won, minutes);
            op.promotions = promoted;
            const memberCost = (op.members ?? []).reduce((n, m) => n + m.cost, 0);
            for (const u of units) {
                const m = op.members?.find(x => x.unitId === u.id);
                if (m?.state === 'withdrawn' && !m.segments.length) continue;
                const cost = m ? m.cost : u.role === 'cmd' ? Math.max(0, (op.cost ?? 0) - memberCost) : 0;
                const mins = m ? Math.round(minutesIn(m, now)) : minutes;
                // applyOutcome counted the whole operation; a member counts what it worked.
                if (m) u.stats.minutes += mins - minutes;
                u.stats.cost = round2((u.stats.cost ?? 0) + cost);
                const svc: Service = {
                    opId: op.id,
                    at: now,
                    won,
                    ...(op.state === 'ended' ? { ended: true } : {}),
                    minutes: mins,
                    cost: round2(cost),
                    reworks: op.reworks[u.callsign] ?? 0,
                    with: units.filter(x => x !== u).map(x => x.callsign),
                };
                u.history = [...(u.history ?? []), svc].slice(-HISTORY_MAX);
                if (promoted[u.callsign] !== undefined) {
                    const options = perkOptions(u, m, op, now);
                    if (options.length) u.pendingPerk = { rank: promoted[u.callsign], opId: op.id, options };
                }
            }
            if (won) {
                const mvp = op.members?.length ? mvpFrom(op.members, now) : undefined;
                op.mvp = mvp?.callsign ?? mvpOf(units, op);
                if (mvp) op.mvpWhy = mvp.why;
            }
            if (s && this.host.changes) op.changes = await this.host.changes(s.cwd).catch(() => undefined);
            this.feed(op, 'debrief', op.mvp, endWhy ?? '', { state: op.state });
            try {
                this.host.notify?.({
                    ref: op.lead,
                    title: s?.name ?? 'Legion',
                    body: `${won ? 'Won' : op.state === 'ended' ? 'Ended' : 'Lost'} · ${op.task.split('\n')[0].slice(0, 100)}`,
                    data: { legionOp: op.id },
                });
            } catch {
                /* best effort */
            }
            for (const [ref] of this.tells) if (ref === op.lead) this.tells.delete(ref);
        } else {
            this.feed(op, 'debrief', undefined, '', { failed: runs.filter(r => !r.ok).length, of: runs.length });
        }
        this.save();
        let text = debriefText(op, runs, promoted, op.mvp);
        if (!endWhy && s && !won) {
            if (!s.objectives.length && !op.signedOff) text += '\n\nThis squad has no objectives: debrief with --signoff once the reviewer has signed off.';
            else if (s.signoff && objectivesOk && !op.signedOff) text += '\n\nThe objectives pass; the reviewer signs off too: debrief with --signoff once it has.';
        }
        return { op, runs, text };
    }

    // ── The battle ───────────────────────────────────────────────────

    /** Starts watching active operations (members' states, spend). */
    start(): void {
        if (!this.mappedOld) {
            this.mappedOld = true;
            void this.mapOld();
        }
        if (this.timer || !this.host.leadStatus) return;
        if (!this.store.ops.some(o => o.state === 'active' && o.members)) return;
        this.timer = setInterval(() => void this.tick(), this.options.tickMs ?? TICK_MS);
        this.timer.unref?.();
    }

    stop(): void {
        if (this.timer) clearInterval(this.timer);
        this.timer = null;
    }

    /**
     * Gives each active operation without a map one. An operation sent out
     * before the battle map existed had none, or an empty one once a command
     * upgraded it, so its battle view drew no map. Its squad's folder is
     * scanned once and each member holds its slot's region as at deploy.
     */
    async mapOld(): Promise<void> {
        const unmapped = (op: Op) => op.state === 'active' && !op.board?.regions.length;
        let changed = false;
        for (const op of this.store.ops.filter(unmapped)) {
            const s = this.store.squads.find(x => x.id === op.squadId);
            if (!s?.cwd) continue;
            const scan = await this.scan(s.cwd, s.name).catch(() => null);
            const board = layoutBoard(scan?.regions ?? [], s.objectives, true);
            if (!board.regions.length || !unmapped(op)) continue;
            for (const m of op.members ?? []) {
                const r = m.area !== undefined ? board.regions.find(x => x.dir === m.area) : undefined;
                if (r && !r.owner) {
                    r.owner = m.callsign;
                    if (m.ref) r.state = 'active';
                }
            }
            op.board = board;
            changed = true;
        }
        if (changed) this.save();
    }

    /** One pass over active operations: members' states from Lead, spend, the budget, queued messages. */
    async tick(): Promise<void> {
        if (this.ticking) return;
        this.ticking = true;
        try {
            const now = this.now();
            let dirty = false;
            const costDue = now - this.lastCost >= COST_MS;
            if (costDue) this.lastCost = now;
            const active = this.store.ops.filter(o => o.state === 'active' && o.members);
            for (const op of active) {
                let st: ReturnType<NonNullable<LegionHost['leadStatus']>> = null;
                try {
                    st = this.host.leadStatus?.(op.lead) ?? null;
                } catch {
                    st = null;
                }
                for (const c of st?.children ?? []) {
                    const m =
                        op.members!.find(x => x.ref === c.ref) ??
                        op.members!.find(x => !x.ref && c.title.toLowerCase().startsWith(`${x.callsign}:`));
                    if (!m || m.state === 'withdrawn') continue;
                    if (m.ref !== c.ref) {
                        m.ref = c.ref;
                        m.n = c.n;
                        dirty = true;
                    }
                    const prev = m.state;
                    if (stepMember(m, memberState(c.state), now)) {
                        dirty = true;
                        this.onMemberState(op, m, prev, c.lastReply);
                    }
                }
                if (costDue && this.host.costOf) dirty = (await this.pollCost(op)) || dirty;
            }
            if (dirty) this.save();
            await this.flushTells();
            if (!active.length) this.stop();
        } finally {
            this.ticking = false;
        }
    }

    private async pollCost(op: Op): Promise<boolean> {
        let dirty = false;
        const c = async (ref: string) => {
            try {
                return await this.host.costOf!(ref, op.startedAt);
            } catch {
                return null;
            }
        };
        for (const m of op.members ?? []) {
            if (!m.ref) continue;
            const v = await c(m.ref);
            if (v !== null && Math.abs(v - m.cost) >= 0.005) {
                m.cost = round2(v);
                dirty = true;
            }
        }
        const lv = await c(op.lead);
        if (lv !== null && Math.abs(lv - (op.leadCost ?? 0)) >= 0.005) {
            op.leadCost = round2(lv);
            dirty = true;
        }
        const total = round2((op.leadCost ?? 0) + (op.members ?? []).reduce((n, m) => n + m.cost, 0));
        if (total !== op.cost) {
            op.cost = total;
            dirty = true;
        }
        const s = this.store.squads.find(x => x.id === op.squadId);
        const o = { ...DEFAULT_ORDERS, ...s?.orders };
        if (s && o.overBudget !== 'continue' && total > o.budget && !op.budgetAsked) {
            op.budgetAsked = true;
            if (o.overBudget === 'pause') this.setPaused(op, true, false);
            const cmd = this.commanderOf(op);
            this.addAsk(op, {
                from: cmd,
                text: `Over budget: $${total.toFixed(2)} of $${o.budget}.`,
                options: ['raise', 'end'],
                kind: 'budget',
            });
            dirty = true;
        }
        return dirty;
    }

    private commanderOf(op: Op): string {
        const s = this.store.squads.find(x => x.id === op.squadId);
        const cmd = s && this.members(s).find(m => m.unit.role === 'cmd');
        return cmd?.unit.callsign ?? 'commander';
    }

    private onMemberState(op: Op, m: Member, prev: MemberState, lastReply: string | null): void {
        const now = this.now();
        if (m.state === 'needs_you') {
            const text = (lastReply ?? '').trim().split('\n').filter(Boolean).slice(-3).join('\n').slice(0, 400);
            this.addAsk(op, { from: m.callsign, text, options: [], auto: true });
        } else if (prev === 'needs_you') {
            for (const a of op.asks ?? []) if (a.auto && a.from === m.callsign && !a.answeredAt) {
                a.answeredAt = now;
                a.answer = a.answer ?? '';
            }
        }
        for (const r of op.board?.regions ?? []) {
            if (r.owner !== m.callsign) continue;
            if ((m.state === 'working' || m.state === 'starting') && r.state === 'idle') r.state = 'active';
        }
        if (m.state === 'done' || m.state === 'error' || m.state === 'stopped' || m.state === 'missing') {
            this.feed(op, 'state', m.callsign, '', { state: m.state });
            if (m.state === 'error') {
                const s = this.store.squads.find(x => x.id === op.squadId);
                if (s?.orders.onFail === 'halt') {
                    this.setPaused(op, true, false);
                    this.tell(op, `${titleCase(m.callsign)} failed. Standing orders say halt: tell no member anything new; tell the user what failed and wait for them.`);
                }
            }
        }
    }

    private feed(op: Op, kind: FeedKind, who: string | undefined, text: string, data?: Record<string, string | number>, ask?: string): void {
        const f: FeedItem = { at: this.now(), kind, text: text.slice(0, 2000), ...(who ? { who } : {}), ...(data ? { data } : {}), ...(ask ? { ask } : {}) };
        op.feed = [...(op.feed ?? []), f].slice(-FEED_MAX);
    }

    private addAsk(op: Op, a: { from: string; text: string; options: string[]; auto?: boolean; kind?: string }): Ask {
        const ask: Ask = {
            id: newId('ask'),
            from: a.from,
            text: a.text.slice(0, 2000),
            options: a.options.slice(0, 6).map(x => x.slice(0, 200)),
            at: this.now(),
            ...(a.auto ? { auto: true } : {}),
            ...(a.kind ? { kind: a.kind } : {}),
        };
        op.asks = [...(op.asks ?? []).slice(-49), ask];
        this.feed(op, 'ask', a.from, ask.text, a.kind ? { kind: a.kind } : undefined, ask.id);
        const s = this.store.squads.find(x => x.id === op.squadId);
        try {
            this.host.notify?.({
                ref: op.lead,
                title: `${s?.name ?? 'Legion'} · ${titleCase(a.from)}`,
                body: a.kind === 'budget' ? ask.text : ask.text || `${titleCase(a.from)} is waiting for you`,
                data: { legionOp: op.id, legionAsk: ask.id },
            });
        } catch {
            /* a push is best effort */
        }
        return ask;
    }

    /** Queues a message for the commander; sent when its conversation is free. */
    private tell(op: Op, text: string): void {
        const q = this.tells.get(op.lead) ?? [];
        q.push(`<legion-op id="${op.id}">\n${text}\n</legion-op>`);
        this.tells.set(op.lead, q);
        void this.flushTells();
        if (!this.timer) {
            // A busy commander is retried on the next tick.
            this.startTellRetry();
        }
    }

    private tellTimer: NodeJS.Timeout | null = null;
    private startTellRetry(): void {
        if (this.tellTimer || !this.host.tell) return;
        this.tellTimer = setInterval(() => {
            if (!this.tells.size) {
                clearInterval(this.tellTimer!);
                this.tellTimer = null;
                return;
            }
            void this.flushTells();
        }, this.options.tickMs ?? TICK_MS);
        this.tellTimer.unref?.();
    }

    private flushing: Promise<void> | null = null;
    /** Sends queued messages; several for one commander go as one. */
    /** Sends what waits for each commander, one message per commander; a flush in flight is waited for, then run again. */
    async flushTells(): Promise<void> {
        if (!this.host.tell) return;
        if (this.flushing) {
            await this.flushing.catch(() => undefined);
            if (this.flushing) return this.flushing;
        }
        const run = async () => {
            for (const [ref, q] of [...this.tells]) {
                if (!q.length) {
                    this.tells.delete(ref);
                    continue;
                }
                const n = q.length;
                const ok = await this.host.tell!(ref, q.join('\n\n')).catch(() => false);
                if (ok) {
                    q.splice(0, n);
                    if (!q.length) this.tells.delete(ref);
                }
            }
        };
        this.flushing = run().finally(() => {
            this.flushing = null;
        });
        return this.flushing;
    }

    /** Messages waiting for a busy commander (tests, the battle panel). */
    pendingTells(lead: string): string[] {
        return [...(this.tells.get(lead) ?? [])];
    }

    /** The active operation a commander's command is for. */
    private commanding(b: Record<string, unknown>): Op {
        const op = this.findOp(b.op, str(b.lead));
        if (op.state !== 'active') throw new LegionError(409, `operation ${op.id} has ended (${op.state})`);
        if (!op.members) this.upgrade(op);
        return op;
    }

    /** The active operation for report, plus the calling member when sent from its own conversation. */
    private reporting(b: Record<string, unknown>): { op: Op; self?: Member } {
        const caller = str(b.ref) ?? str(b.lead);
        if (str(b.op)) {
            const op = this.commanding(b);
            const self = caller && op.lead !== caller ? op.members!.find(m => m.ref === caller) : undefined;
            return { op, self };
        }
        if (caller) {
            const newest = [...this.store.ops].sort(
                (a, b) => Number(b.state === 'active') - Number(a.state === 'active') || b.startedAt - a.startedAt,
            );
            for (const o of newest) {
                if (o.lead === caller) {
                    if (o.state !== 'active') throw new LegionError(409, `operation ${o.id} has ended (${o.state})`);
                    if (!o.members) this.upgrade(o);
                    return { op: o };
                }
                const m = o.members?.find(x => x.ref === caller);
                if (m) {
                    if (o.state !== 'active') throw new LegionError(409, `operation ${o.id} has ended (${o.state})`);
                    return { op: o, self: m };
                }
            }
        }
        return { op: this.commanding(b) };
    }

    /** Gives an operation from before the battle its members and board. */
    private upgrade(op: Op): void {
        const s = this.store.squads.find(x => x.id === op.squadId);
        op.members = s ? this.members(s).filter(m => m.unit.role !== 'cmd').map(m => this.newMember(m.unit, m.slot)) : [];
        op.board = op.board ?? { regions: [] };
        op.phase = op.phase ?? 'battle';
        op.round = op.round ?? 0;
    }

    private newMember(u: Unit, slot: Slot, base?: string): Member {
        return {
            callsign: u.callsign,
            unitId: u.id,
            role: u.role,
            agent: u.agent,
            ...(u.model ? { model: u.model } : {}),
            ...(u.effort ? { effort: u.effort } : {}),
            state: 'pending',
            ...(slot.area ? { area: slot.area } : {}),
            ...(base ? { base } : u.computer ? { base: u.computer.label } : {}),
            segments: [],
            cost: 0,
        };
    }

    private member(op: Op, callsign: unknown): Member {
        const c = str(callsign)?.toLowerCase();
        const m = c ? op.members!.find(x => x.callsign === c) : undefined;
        if (!m) throw new LegionError(404, `${c ? titleCase(c) : '(no callsign)'} is not in this operation (${op.members!.map(x => titleCase(x.callsign)).join(', ')})`);
        return m;
    }

    private bodyText(b: Record<string, unknown>): string {
        const t = typeof b.text === 'string' ? b.text.trim() : '';
        if (!t) throw new LegionError(400, 'text required');
        return t;
    }

    /** The commander starts a member: its agent, model and base, linked to the operation. */
    async spawn(b: Record<string, unknown>): Promise<{ ref: string; n: number; title: string; callsign: string }> {
        const op = this.commanding(b);
        const m = this.member(op, b.callsign);
        const text = this.bodyText(b);
        if (!this.host.leadSpawn) throw new LegionError(503, 'use alma lead spawn on this computer');
        if (m.state === 'withdrawn') throw new LegionError(409, `${titleCase(m.callsign)} was withdrawn by the user`);
        if (op.paused) throw new LegionError(409, 'the user paused the squad; wait for resume');
        if (op.phase === 'briefing' && m.role !== 'sco') throw new LegionError(409, 'the briefing is not confirmed yet: file the plan (alma legion plan) and wait for the user’s go');
        if (m.ref && ['starting', 'working', 'needs_you'].includes(m.state))
            throw new LegionError(409, `${titleCase(m.callsign)} is already at work as #${m.n}; send it more with alma lead send ${m.n}`);
        const s = this.store.squads.find(x => x.id === op.squadId);
        const u = this.unit(m.unitId);
        const what = (str(b.title) ?? text.split('\n')[0]).slice(0, 120);
        const title = `${titleCase(m.callsign)}: ${what}`;
        const extra = u ? carried(u) : '';
        const reportHint = 'Report notable progress directly to the battle panel from this session: `alma legion report "<one line>"` (optional: `--dir <folder> --progress 0..1`).';
        const brief = `${extra ? `${text}\n\n${extra}` : text}\n\n${reportHint}`;
        const child = await this.host.leadSpawn({
            lead: op.lead,
            title,
            brief,
            agent: m.agent,
            ...(m.model ? { model: m.model } : {}),
            ...(m.effort ? { effort: m.effort } : {}),
            ...(m.base && !isLocalBase(m.base) && m.agent !== 'alma' ? { computer: m.base } : {}),
            ...(m.agent !== 'alma' && s ? { cwd: s.cwd, newWorkspace: true } : {}),
            ...(s?.projectId && m.agent === 'alma' ? { projectId: s.projectId } : {}),
        });
        m.ref = child.ref;
        m.n = child.n;
        if (op.round) m.round = op.round;
        stepMember(m, 'starting', this.now());
        for (const r of op.board?.regions ?? []) if (r.owner === m.callsign && r.state === 'idle') r.state = 'active';
        this.feed(op, 'spawn', m.callsign, what, { n: child.n });
        this.save();
        this.start();
        return { ref: child.ref, n: child.n, title: child.title, callsign: m.callsign };
    }

    /** The scout's map: files read and folders covered. */
    scouted(b: Record<string, unknown>): OpView {
        const op = this.commanding(b);
        const files = Math.max(0, Math.round(Number(b.files) || 0));
        const dirs = (Array.isArray(b.dirs) ? b.dirs : str(b.dirs) ? [b.dirs] : []).map(x => String(x).replace(/^\.\/?/, '').replace(/\/+$/, ''));
        const sco = op.members!.find(m => m.role === 'sco');
        const from = sco?.segments[0]?.from ?? op.startedAt;
        const now = this.now();
        op.scouting = { files, ms: Math.max(0, now - from), at: now, by: sco?.callsign ?? this.commanderOf(op) };
        for (const r of op.board?.regions ?? []) if (!dirs.length || dirs.some(d => d === r.dir || d.startsWith(r.dir + '/') || r.dir.startsWith(d + '/'))) r.scouted = true;
        this.feed(op, 'scout', op.scouting.by, '', { files, ms: op.scouting.ms });
        this.save();
        return this.opView(op);
    }

    /** The commander's plan: rounds, conflicts, estimate. Waits for the user's go when the squad confirms briefings. */
    plan(b: Record<string, unknown>): OpView & { wait: boolean } {
        const op = this.commanding(b);
        let raw = b.plan;
        if (typeof raw === 'string') {
            try {
                raw = JSON.parse(raw);
            } catch (err) {
                throw new LegionError(400, `the plan is not JSON: ${err instanceof Error ? err.message : err}`);
            }
        }
        let parsed;
        try {
            parsed = parsePlan(raw, op.members!.map(m => m.callsign));
        } catch (err) {
            if (err instanceof PlanError) throw new LegionError(400, err.message);
            throw err;
        }
        const s = this.store.squads.find(x => x.id === op.squadId);
        op.rounds = parsed.rounds;
        op.conflicts = parsed.conflicts;
        const units = op.members!.map(m => this.unit(m.unitId)).filter((u): u is Unit => !!u);
        op.estimate = estimate(parsed.rounds, units, parsed.estimate);
        const first = new Map<string, number>();
        parsed.rounds.forEach((r, i) => r.tasks.forEach(t => first.has(t.callsign) || first.set(t.callsign, i + 1)));
        for (const r of parsed.rounds)
            for (const t of r.tasks) {
                const m = op.members!.find(x => x.callsign === t.callsign)!;
                if (t.area) {
                    if (!m.area) m.area = t.area;
                    const reg = op.board && regionFor(op.board, t.area);
                    if (reg && !reg.owner) reg.owner = t.callsign;
                }
                if (t.base && m.agent !== 'alma') {
                    if (isLocalBase(t.base)) delete m.base;
                    else m.base = t.base;
                }
            }
        for (const m of op.members!) if (first.has(m.callsign)) m.round = first.get(m.callsign);
        const wait = !!op.scoutOnly || (s?.orders.confirmBrief ?? DEFAULT_ORDERS.confirmBrief) !== false;
        if (!wait) op.phase = 'battle';
        this.feed(op, 'plan', this.commanderOf(op), '', { rounds: parsed.rounds.length, conflicts: parsed.conflicts.length });
        if (wait)
            try {
                this.host.notify?.({ ref: op.lead, title: s?.name ?? 'Legion', body: op.task.split('\n')[0].slice(0, 120), data: { legionOp: op.id, legionBrief: '1' } });
            } catch {
                /* best effort */
            }
        this.save();
        return { ...this.opView(op), wait };
    }

    /** The next round. */
    round(b: Record<string, unknown>): { round: number; title: string; tasks: { callsign: string; what: string; area?: string }[] } {
        const op = this.commanding(b);
        if (op.phase === 'briefing') throw new LegionError(409, 'the briefing is not confirmed yet; wait for the user’s go');
        const rounds = op.rounds ?? [];
        const now = this.now();
        const cur = op.round ?? 0;
        if (cur > 0 && rounds[cur - 1] && !rounds[cur - 1].endedAt) rounds[cur - 1].endedAt = now;
        if (cur >= rounds.length) {
            this.save();
            throw new LegionError(409, rounds.length ? 'that was the last round: debrief (alma legion debrief)' : 'no plan yet (alma legion plan)');
        }
        op.round = cur + 1;
        const r = rounds[cur];
        r.startedAt = now;
        this.feed(op, 'round', undefined, r.title, { round: op.round, of: rounds.length });
        this.save();
        return { round: op.round, title: r.title, tasks: r.tasks.map(t => ({ callsign: t.callsign, what: t.what, ...(t.area ? { area: t.area } : {}) })) };
    }

    /** An area changed and its tests pass. */
    take(b: Record<string, unknown>): OpView {
        const op = this.commanding(b);
        const m = this.member(op, b.callsign);
        const dir = str(b.dir) ?? m.area;
        if (!dir) throw new LegionError(400, 'which folder? (--dir)');
        const reg = op.board && regionFor(op.board, dir);
        if (!reg) throw new LegionError(404, `${dir} is not on the board`);
        reg.state = 'taken';
        reg.progress = 1;
        reg.owner = reg.owner ?? m.callsign;
        const tests = str(b.tests);
        if (tests) reg.tests = tests.slice(0, 20);
        this.feed(op, 'take', m.callsign, '', { dir: reg.dir, ...(tests ? { tests: reg.tests! } : {}) });
        this.save();
        return this.opView(op);
    }

    /** Progress worth telling. */
    report(b: Record<string, unknown>): OpView {
        const { op, self } = this.reporting(b);
        let m: Member;
        if (self) {
            const want = str(b.callsign)?.toLowerCase();
            if (want && want !== self.callsign) throw new LegionError(403, `as ${titleCase(self.callsign)}, report only for your own callsign`);
            m = self;
        } else {
            m = this.member(op, b.callsign);
        }
        const text = this.bodyText(b);
        const dir = str(b.dir);
        if (dir) {
            const reg = op.board && regionFor(op.board, dir);
            if (reg) {
                const p = Number(b.progress);
                if (Number.isFinite(p)) reg.progress = Math.max(0, Math.min(1, p > 1 ? p / 100 : p));
                if (reg.state === 'idle') reg.state = 'active';
                if (reg.progress >= 1) reg.state = 'taken';
                reg.owner = reg.owner ?? m.callsign;
            }
        }
        const c = Number(b.cost);
        if (Number.isFinite(c) && c >= 0 && c > m.cost) {
            m.cost = round2(c);
            op.cost = round2((op.leadCost ?? 0) + op.members!.reduce((n, x) => n + x.cost, 0));
        }
        this.feed(op, 'report', m.callsign, text);
        this.save();
        return this.opView(op);
    }

    /** A question only the user can answer; the answer goes back to the commander. */
    ask(b: Record<string, unknown>): { ask: string } {
        const op = this.commanding(b);
        const who = str(b.callsign)?.toLowerCase();
        const from = !who || who === 'me' ? this.commanderOf(op) : this.member(op, who).callsign;
        const text = this.bodyText(b);
        const options = (Array.isArray(b.options) ? b.options : []).map(x => String(x).trim()).filter(Boolean);
        const a = this.addAsk(op, { from, text, options });
        this.save();
        return { ask: a.id };
    }

    /** Work sent back, and what it taught: the lesson goes with the unit. */
    lesson(b: Record<string, unknown>): OpView {
        const op = this.commanding(b);
        const m = this.member(op, b.callsign);
        const text = this.bodyText(b);
        this.rework(op, m, text);
        this.save();
        return this.opView(op);
    }

    private rework(op: Op, m: Member, why?: string): void {
        op.reworks[m.callsign] = (op.reworks[m.callsign] ?? 0) + 1;
        m.reworking = true;
        m.reworked = true;
        const u = this.unit(m.unitId);
        if (u && why) u.lessons = [...(u.lessons ?? []), { text: why.slice(0, 300), at: this.now(), opId: op.id }].slice(-12);
        this.feed(op, 'rework', m.callsign, why ?? '', { times: op.reworks[m.callsign] });
        const s = this.store.squads.find(x => x.id === op.squadId);
        const max = s?.orders.maxRework ?? DEFAULT_ORDERS.maxRework!;
        if (op.reworks[m.callsign] > max)
            this.addAsk(op, { from: m.callsign, text: `Sent back ${op.reworks[m.callsign]} times (limit ${max}).`, options: ['once_more', 'withdraw'], kind: 'rework' });
    }

    // ── The user, from the battle panel ──────────────────────────────

    /** An operation by id, by its commander, or by a member's conversation. */
    op(q: Record<string, unknown>): OpView {
        const id = str(q.op ?? q.id);
        const lead = str(q.lead);
        const ref = str(q.ref);
        let op: Op | undefined;
        const newest = [...this.store.ops].sort((a, b) => Number(b.state === 'active') - Number(a.state === 'active') || b.startedAt - a.startedAt);
        if (id) op = this.store.ops.find(o => o.id === id);
        else if (lead) op = newest.find(o => o.lead === lead);
        else if (ref) op = newest.find(o => o.lead === ref || o.members?.some(m => m.ref === ref));
        if (!op) throw new LegionError(404, 'no operation here');
        return this.opView(op);
    }

    active(): { ops: OpView[] } {
        return { ops: this.store.ops.filter(o => o.state === 'active').sort((a, b) => a.startedAt - b.startedAt).map(o => this.opView(o)) };
    }

    private opView(op: Op): OpView {
        const s = this.store.squads.find(x => x.id === op.squadId);
        const progress: Record<string, number> = {};
        for (const m of op.members ?? []) progress[m.callsign] = progressOf(m, op.board);
        return {
            op,
            squad: s
                ? { id: s.id, name: s.name, formation: s.formation, cwd: s.cwd, orders: { ...DEFAULT_ORDERS, ...s.orders }, signoff: !!s.signoff, objectives: s.objectives }
                : { id: op.squadId, name: '', formation: 'relay', cwd: '', orders: { ...DEFAULT_ORDERS }, signoff: false, objectives: [] },
            progress,
        };
    }

    private userOp(b: Record<string, unknown>): Op {
        const op = this.findOp(b.op, str(b.lead));
        if (op.state !== 'active') throw new LegionError(409, 'this operation has ended');
        if (!op.members) this.upgrade(op);
        return op;
    }

    /** The user's go on the briefing, with a choice for each conflict. */
    confirm(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        const choices = (b.choices && typeof b.choices === 'object' ? b.choices : {}) as Record<string, unknown>;
        for (const c of op.conflicts ?? []) {
            const v = choices[c.id];
            if (v !== undefined) {
                if (!isConflictChoice(v, c)) throw new LegionError(400, `not a choice for ${c.path}: ${String(v)}`);
                c.choice = v;
            }
        }
        if (op.phase === 'battle' && !op.scoutOnly) return this.opView(op);
        op.phase = 'battle';
        op.scoutOnly = false;
        this.feed(op, 'go', undefined, '');
        const orders = (op.conflicts ?? []).map(c => `- ${conflictOrder(c)}`);
        this.tell(op, ['GO: the user confirmed the briefing. Start round 1 (`alma legion round`).', ...(orders.length ? ['Conflicts:', ...orders] : [])].join('\n'));
        this.save();
        return this.opView(op);
    }

    /** A choice for one conflict, at any time. */
    resolve(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        const c = (op.conflicts ?? []).find(x => x.id === str(b.conflict));
        if (!c) throw new LegionError(404, 'no such conflict');
        if (!isConflictChoice(b.choice, c)) throw new LegionError(400, `not a choice for ${c.path}`);
        c.choice = b.choice;
        if (op.phase === 'battle') this.tell(op, `The user decided a conflict: ${conflictOrder(c)}`);
        this.save();
        return this.opView(op);
    }

    /** The user's answer to an ask: to the waiting member, or to the commander. */
    async answer(b: Record<string, unknown>): Promise<OpView> {
        const op = this.userOp(b);
        const a = (op.asks ?? []).find(x => x.id === str(b.ask));
        if (!a) throw new LegionError(404, 'no such question');
        const answer = typeof b.answer === 'string' ? b.answer.trim().slice(0, 4000) : '';
        if (!answer) throw new LegionError(400, 'answer required');
        a.answer = answer;
        a.answeredAt = this.now();
        this.feed(op, 'answer', a.from, answer, undefined, a.id);
        const m = op.members!.find(x => x.callsign === a.from);
        if (a.kind === 'budget') {
            const s = this.store.squads.find(x => x.id === op.squadId);
            if (answer === 'raise' && s) {
                s.orders.budget = Math.round(s.orders.budget * 1.5 * 100) / 100;
                op.budgetAsked = false;
                this.setPaused(op, false, true);
            } else if (answer === 'end') {
                this.tell(op, 'The user ends the operation over budget: stop every member and run `alma legion debrief --end "over budget"`.');
            }
        } else if (a.kind === 'rework' && m) {
            if (answer === 'withdraw') this.withdrawMember(op, m);
            else this.tell(op, `The user allows ${titleCase(m.callsign)} one more rework.`);
        } else if (a.auto && m?.ref && this.host.leadSend) {
            await this.host.leadSend({ lead: op.lead, child: m.ref, text: answer });
        } else {
            this.tell(op, `${titleCase(a.from)} asked: ${a.text}\nThe user's answer: ${answer}`);
        }
        this.save();
        return this.opView(op);
    }

    /** The user's order to one member (or, for the commander's callsign, the commander). */
    async order(b: Record<string, unknown>): Promise<OpView> {
        const op = this.userOp(b);
        const text = this.bodyText(b);
        const c = str(b.callsign)?.toLowerCase();
        if (!c || c === this.commanderOf(op)) {
            this.tell(op, `From the user: ${text}`);
            this.feed(op, 'order', this.commanderOf(op), text);
        } else {
            const m = this.member(op, c);
            if (!m.ref || !this.host.leadSend) throw new LegionError(409, `${titleCase(m.callsign)} has not started yet`);
            await this.host.leadSend({ lead: op.lead, child: m.ref, text });
            this.feed(op, 'order', m.callsign, text);
            this.tell(op, `The user told ${titleCase(m.callsign)} directly: ${text}`);
        }
        this.save();
        return this.opView(op);
    }

    /** Another model for a member, or another unit in its place. */
    swap(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        const m = this.member(op, b.callsign);
        const model = str(b.model);
        if (str(b.unit)) {
            const u = this.findUnit(b.unit);
            if (op.members!.some(x => x.unitId === u.id && x.state !== 'withdrawn')) throw new LegionError(409, `${titleCase(u.callsign)} is already in this operation`);
            const n = this.newMember(u, { unitId: u.id, ...(m.area ? { area: m.area } : {}) }, m.base);
            n.round = m.round;
            this.withdrawMember(op, m, true);
            op.members!.push(n);
            for (const r of op.board?.regions ?? []) if (r.owner === m.callsign) r.owner = n.callsign;
            for (const r of op.rounds ?? []) for (const t of r.tasks) if (t.callsign === m.callsign) t.callsign = n.callsign;
            this.feed(op, 'swap', n.callsign, '', { for: m.callsign });
            this.tell(op, `The user swapped ${titleCase(m.callsign)} for ${titleCase(n.callsign)} (${AGENT_LABELS[n.agent]}${n.model ? ` · ${n.model}` : ''}). ${titleCase(m.callsign)} is out; start ${titleCase(n.callsign)} on its part with \`alma legion spawn ${n.callsign}\`, telling it what ${titleCase(m.callsign)} left.`);
        } else if (model) {
            m.model = model.slice(0, 80);
            this.feed(op, 'swap', m.callsign, '', { model: m.model });
            this.tell(op, `The user moved ${titleCase(m.callsign)} to model ${m.model}. ${m.ref ? `Its next start (\`alma legion spawn ${m.callsign}\`) uses it; let its current thread finish first.` : ''}`.trim());
        } else throw new LegionError(400, 'unit or model required');
        this.save();
        return this.opView(op);
    }

    /** A second unit beside a member that is behind. */
    reinforce(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        const m = this.member(op, b.callsign);
        let u: Unit | undefined;
        if (str(b.unit)) u = this.findUnit(b.unit);
        else {
            const busy = new Set(this.store.ops.filter(o => o.state === 'active').flatMap(o => (o.members ?? []).filter(x => x.state !== 'withdrawn').map(x => x.unitId)));
            u = this.store.units.filter(x => x.role === 'eng' && !busy.has(x.id)).sort((a, c) => rankOf(c.stats) - rankOf(a.stats))[0];
            if (!u) {
                u = this.newUnit('eng', m.agent === 'alma' ? 'claude' : m.agent, nextCallsign(this.store.units.map(x => x.callsign)));
                if (m.model) u.model = m.model;
                this.store.units.push(u);
            }
        }
        if (op.members!.some(x => x.unitId === u!.id && x.state !== 'withdrawn')) throw new LegionError(409, `${titleCase(u.callsign)} is already in this operation`);
        const n = this.newMember(u, { unitId: u.id, ...(m.area ? { area: m.area } : {}) }, m.base);
        n.reinforces = m.callsign;
        n.round = op.round || m.round;
        op.members!.push(n);
        this.feed(op, 'reinforce', n.callsign, '', { for: m.callsign });
        this.tell(op, `Reinforcement: the user sent ${titleCase(n.callsign)} (${AGENT_LABELS[n.agent]}) to help ${titleCase(m.callsign)}${m.area ? ` in ${m.area}` : ''}. Split what is left of its part and start ${titleCase(n.callsign)} with \`alma legion spawn ${n.callsign}\`.`);
        this.save();
        return this.opView(op);
    }

    /** Takes a member out of the operation. */
    async withdraw(b: Record<string, unknown>): Promise<OpView> {
        const op = this.userOp(b);
        const m = this.member(op, b.callsign);
        if (m.ref && ['starting', 'working', 'needs_you'].includes(m.state) && this.host.leadSend)
            await this.host.leadSend({ lead: op.lead, child: m.ref, text: 'Stop here: the user withdrew you from this operation. Leave your work as it is and do nothing more.' }).catch(() => undefined);
        this.withdrawMember(op, m);
        this.save();
        return this.opView(op);
    }

    private withdrawMember(op: Op, m: Member, quiet = false): void {
        stepMember(m, 'withdrawn', this.now());
        for (const a of op.asks ?? []) if (a.from === m.callsign && !a.answeredAt) a.answeredAt = this.now();
        if (quiet) return;
        this.feed(op, 'withdraw', m.callsign, '');
        this.tell(op, `The user withdrew ${titleCase(m.callsign)}: send it nothing more${m.area ? `; ${m.area} needs another owner or waits` : ''}.`);
    }

    /** Holds the whole squad, or lets it go on. */
    pause(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        this.setPaused(op, b.paused !== false, true);
        this.save();
        return this.opView(op);
    }

    private setPaused(op: Op, paused: boolean, tell: boolean): void {
        if (!!op.paused === paused) return;
        op.paused = paused;
        this.feed(op, 'pause', undefined, '', { paused: paused ? 1 : 0 });
        if (tell || paused)
            this.tell(
                op,
                paused
                    ? 'The squad is paused by the user: give no member anything new and start nobody; members at work finish their current step.'
                    : 'The user lifted the pause: carry on.'
            );
    }

    /** Again for one member: its failure goes back to it. */
    retry(b: Record<string, unknown>): OpView {
        const op = this.userOp(b);
        const m = this.member(op, b.callsign);
        const last = op.debriefs[op.debriefs.length - 1];
        const failed = (last?.runs ?? []).filter(r => !r.ok && (!m.area || r.dir === m.area || r.dir.startsWith(m.area + '/') || !r.dir));
        this.rework(op, m);
        this.tell(
            op,
            `The user wants ${titleCase(m.callsign)}'s part done again${failed.length ? `: ${failed.map(r => objectiveLine(r)).join(', ')} failed` : ''}. Send it back with what failed, then debrief again.`
        );
        this.save();
        return this.opView(op);
    }

    /** After an operation: land its branches, or a short retrospective. */
    followup(b: Record<string, unknown>): { ok: true } {
        const op = this.findOp(b.op, str(b.lead));
        const kind = b.kind === 'merge' ? 'merge' : b.kind === 'retro' ? 'retro' : null;
        if (!kind) throw new LegionError(400, 'kind is merge or retro');
        const branches = op.changes?.branches ?? [];
        this.tell(
            op,
            kind === 'merge'
                ? `The user asks you to land the squad's work${branches.length ? ` (${branches.join(', ')})` : ''}: rebase each onto main, run the objectives, merge, and remove the worktrees.`
                : 'The user asks for a retrospective: in five lines or fewer, what went well, what was sent back and why, and what each member should do differently next time. Record each lesson with `alma legion lesson <callsign> "<text>" --op ' + op.id + '`.'
        );
        return { ok: true };
    }

    /** A promotion's ability, picked by the user (or skipped). */
    perk(b: Record<string, unknown>): UnitView {
        const u = this.findUnit(b.unit);
        const p = u.pendingPerk;
        if (!p) throw new LegionError(409, `${titleCase(u.callsign)} has no ability to pick`);
        const pick = p.options.find(o => o.id === str(b.choice));
        if (!pick && b.choice !== 'skip') throw new LegionError(400, 'choice is one of the options or skip');
        if (pick) u.abilities = [...(u.abilities ?? []), { id: pick.id, text: pick.text, rank: p.rank, at: this.now(), from: pick.from }];
        delete u.pendingPerk;
        this.save();
        return this.unitView(u);
    }

    /** A unit as a file: its make-up and record, to take to another computer. */
    exportUnit(b: Record<string, unknown>): Record<string, unknown> {
        const u = this.findUnit(b.unit);
        const { id: _id, pendingPerk: _p, origin: _o, ...rest } = u;
        return { legionUnit: 1, ...rest };
    }

    importUnit(b: Record<string, unknown>): UnitView {
        const raw = (b.unit && typeof b.unit === 'object' ? b.unit : b) as Record<string, unknown>;
        if (raw.legionUnit !== 1) throw new LegionError(400, 'not a Legion unit file');
        const role = isRole(raw.role) ? raw.role : 'eng';
        const agent = isAgent(raw.agent) ? raw.agent : 'claude';
        const taken = this.store.units.map(u => u.callsign);
        let callsign = typeof raw.callsign === 'string' && CALLSIGN_RE.test(raw.callsign) ? raw.callsign : nextCallsign(taken);
        if (taken.includes(callsign)) callsign = nextCallsign(taken);
        const u = this.newUnit(role, agent, callsign);
        if (str(raw.model)) u.model = str(raw.model);
        if (str(raw.effort)) u.effort = str(raw.effort);
        const strs = (v: unknown, n: number) => (Array.isArray(v) ? v.map(str).filter((x): x is string => !!x).slice(0, n) : []);
        u.notes = strs(raw.notes, 12);
        if (Array.isArray(raw.skills)) u.skills = strs(raw.skills, 12);
        const st = raw.stats as Partial<Stats> | undefined;
        if (st && typeof st === 'object') {
            const n = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : 0);
            u.stats = { ops: n(st.ops), wins: Math.min(n(st.wins), n(st.ops)), reworks: n(st.reworks), minutes: n(st.minutes), cost: n(st.cost) };
        }
        if (Array.isArray(raw.abilities)) u.abilities = (raw.abilities as Ability[]).filter(a => a && typeof a.text === 'string').slice(0, 12);
        if (Array.isArray(raw.lessons)) u.lessons = (raw.lessons as Unit['lessons'] & object).filter(a => a && typeof a.text === 'string').slice(-12);
        if (Array.isArray(raw.history)) u.history = (raw.history as Service[]).filter(h => h && typeof h.opId === 'string').slice(-HISTORY_MAX);
        this.store.units.push(u);
        this.save();
        return this.unitView(u);
    }

    /** Where members can run: this computer and the paired ones, with their load and toolchains. */
    async bases(): Promise<{ bases: Base[]; weekCost: number; ops: { id: string; task: string; state: string; at: number; bases: string[]; cost: number }[] }> {
        const list: Base[] = [];
        const local = await this.host.localBase?.().catch(() => undefined);
        list.push({ label: 'This computer', ...(local ?? {}), id: '', state: 'online', local: true, slots: slotsFor(local?.cores), busy: 0 });
        const computers = await this.host.computers().catch(() => []);
        const remote = await Promise.all(
            computers.map(async c => {
                const r = await this.host.remoteBase?.(c.id).catch(() => null);
                return { ...(r ?? {}), id: c.id, label: c.label, local: false, state: r ? 'online' : 'unknown', slots: slotsFor(r?.cores), busy: 0 } as Base;
            })
        );
        list.push(...remote);
        // Slots held by our own members right now.
        for (const op of this.store.ops)
            if (op.state === 'active')
                for (const m of op.members ?? [])
                    if (['starting', 'working', 'needs_you'].includes(m.state)) {
                        const b = list.find(x => (m.base ? x.label === m.base || x.id === m.base : x.local));
                        if (b) b.busy++;
                    }
        const week = this.now() - 7 * 24 * 60 * 60_000;
        const recent = this.store.ops.filter(o => o.startedAt >= week);
        return {
            bases: list,
            weekCost: round2(recent.reduce((n, o) => n + (o.cost ?? 0), 0)),
            ops: [...this.store.ops]
                .sort((a, b) => b.startedAt - a.startedAt)
                .slice(0, 12)
                .map(o => ({
                    id: o.id,
                    task: o.task.split('\n')[0].slice(0, 120),
                    state: o.state,
                    at: o.startedAt,
                    bases: [...new Set((o.members ?? []).filter(m => m.ref).map(m => m.base ?? ''))],
                    cost: o.cost ?? 0,
                })),
        };
    }

    private runObjective(cwd: string, o: Objective): Promise<ObjectiveRun> {
        const dir = path.resolve(cwd, o.dir || '.');
        const started = Date.now();
        return new Promise(resolve => {
            let out = '';
            const keep = (d: Buffer) => {
                out = (out + d.toString()).slice(-TAIL * 2);
            };
            const isWin = process.platform === 'win32';
            const child = spawnProc(isWin ? 'cmd.exe' : process.env.SHELL || '/bin/sh', isWin ? ['/d', '/s', '/c', o.cmd] : ['-lc', o.cmd], {
                cwd: dir,
                env: { ...process.env, CI: '1' },
                stdio: ['ignore', 'pipe', 'pipe'],
                ...(isWin ? {} : { detached: true }),
            });
            child.stdout?.on('data', keep);
            child.stderr?.on('data', keep);
            let timedOut = false;
            const timer = setTimeout(() => {
                timedOut = true;
                try {
                    if (!isWin && child.pid) process.kill(-child.pid, 'SIGKILL');
                    else child.kill('SIGKILL');
                } catch {
                    /* gone */
                }
            }, this.options.objectiveTimeoutMs ?? OBJECTIVE_TIMEOUT_MS);
            const done = (code: number | null) => {
                clearTimeout(timer);
                resolve({ cmd: o.cmd, dir: o.dir, ok: code === 0 && !timedOut, code: timedOut ? null : code, ms: Date.now() - started, tail: out.slice(-TAIL).trim() });
            };
            child.on('error', err => {
                out += `\n${err.message}`;
                done(127);
            });
            child.on('close', code => done(code));
        });
    }
}

function ordersOf(o: Record<string, unknown>): Orders {
    const num = (v: unknown, d: number, max: number) => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.min(v, max) : d);
    const bool = (v: unknown, d: boolean) => (typeof v === 'boolean' ? v : d);
    const one = <T extends string>(v: unknown, all: readonly T[], d: T): T => (typeof v === 'string' && (all as readonly string[]).includes(v) ? (v as T) : d);
    const D = DEFAULT_ORDERS;
    return {
        budget: num(o.budget, D.budget, 10_000),
        timeLimit: Math.round(num(o.timeLimit, D.timeLimit, 7 * 24 * 60)),
        askOnlyForPermissions: bool(o.askOnlyForPermissions, D.askOnlyForPermissions),
        worktrees: bool(o.worktrees, D.worktrees),
        noPushMain: bool(o.noPushMain, D.noPushMain),
        // '' / 'local' / 'this' / 'here' all mean this computer (kept as 'here', not auto: yetone/alma-releases#951, Discord: jym).
        base:
            typeof o.base === 'string'
                ? (() => {
                      const v = o.base.trim().slice(0, 80);
                      if (!v || isLocalBase(v)) return 'here';
                      return v.toLowerCase() === 'auto' ? 'auto' : v;
                  })()
                : D.base,
        maxRework: typeof o.maxRework === 'number' && o.maxRework >= 0 ? Math.min(9, Math.round(o.maxRework)) : D.maxRework,
        overBudget: one(o.overBudget, ['pause', 'ask', 'continue'] as const, D.overBudget!),
        reports: one(o.reports, ['rounds', 'all'] as const, D.reports!),
        onFail: one(o.onFail, ['continue', 'halt'] as const, D.onFail!),
        confirmBrief: bool(o.confirmBrief, D.confirmBrief!),
    };
}

function objectivesFrom(list: unknown[]): Objective[] {
    const out: Objective[] = [];
    for (const x of list) {
        const o = typeof x === 'string' ? { cmd: x, dir: '' } : (x as Record<string, unknown>);
        const cmd = str(o?.cmd);
        if (!cmd) continue;
        const dir = (str(o.dir) ?? '').replace(/^\.(\/|$)/, '');
        if (dir.split(/[\\/]/).includes('..') || path.isAbsolute(dir)) throw new LegionError(400, `an objective's folder stays inside the project: ${dir}`);
        out.push({ cmd: cmd.slice(0, 500), dir });
    }
    return out.slice(0, 12);
}

/** Files changed per top-level folder in the last 30 days; empty outside git. */
function gitChurn(cwd: string): Promise<Map<string, number>> {
    return new Promise(resolve => {
        execFile(
            'git',
            ['log', '--since=30.days', '--name-only', '--pretty=format:', '--no-renames', '-n', '2000'],
            { cwd, maxBuffer: 16 * 1024 * 1024, timeout: 10_000 },
            (err, stdout) => resolve(err ? new Map() : churnByDir(String(stdout)))
        );
    });
}

const round2 = (n: number) => Math.round(n * 100) / 100;

/** A child's Lead state as a member's. */
function memberState(s: string): MemberState {
    return (['starting', 'working', 'needs_you', 'done', 'idle', 'error', 'stopped', 'missing'] as const).includes(s as never) ? (s as MemberState) : 'working';
}

/** What a unit carries into a thread it is started in: notes, abilities, lessons, skills. */
export function carried(u: Unit): string {
    const lines = [
        ...u.notes,
        ...(u.abilities ?? []).map(a => a.text),
        ...(u.lessons ?? []).slice(-3).map(l => `Last time: ${l.text}`),
    ];
    const out: string[] = [];
    if (lines.length) out.push(`You are ${titleCase(u.callsign)}. You carry:\n${lines.map(l => `- ${l}`).join('\n')}`);
    if (u.skills?.length) out.push(`Use these skills: ${u.skills.join(', ')}.`);
    return out.join('\n\n');
}

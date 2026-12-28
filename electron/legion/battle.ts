/**
 * Legion's operation rules that need no I/O (docs/legion.md): the hex board
 * a project becomes, the commander's plan (rounds, conflicts, estimate), each
 * member's timeline, the debrief's MVP and the abilities a promotion offers,
 * which base a unit goes to, and who has fought well together.
 */
import type { Agent, Op, Region, RegionKind, Role, Squad, Unit } from './core';
import { titleCase } from './core';

// ── The board ────────────────────────────────────────────────────────

/** Axial hex coordinates (pointy top). */
export interface Cell {
    q: number;
    r: number;
}

export type RegionState = 'idle' | 'active' | 'taken';

export interface BoardRegion {
    dir: string;
    kind: RegionKind;
    churn: number;
    cells: Cell[];
    /** Read by the scout; unscouted regions are drawn hatched. */
    scouted: boolean;
    /** The callsign that owns it in this operation. */
    owner?: string;
    state: RegionState;
    /** 0..1 of its cells taken. */
    progress: number;
    /** The objective that guards it (its flag). */
    objective?: string;
    /** "38/38" when the owner reported its tests. */
    tests?: string;
}

export interface Board {
    regions: BoardRegion[];
}

const DIRS: Cell[] = [
    { q: 1, r: 0 },
    { q: 1, r: -1 },
    { q: 0, r: -1 },
    { q: -1, r: 0 },
    { q: -1, r: 1 },
    { q: 0, r: 1 },
];

export const hexDist = (c: Cell) => (Math.abs(c.q) + Math.abs(c.r) + Math.abs(c.q + c.r)) / 2;
const key = (c: Cell) => `${c.q},${c.r}`;

/** Cells a region gets: busier folders are bigger, 1..7. */
export function cellsFor(churn: number): number {
    return 1 + Math.min(6, Math.floor(Math.log2(1 + Math.max(0, churn)) / 1.5));
}

/** Hexes in spiral order around the origin, ring by ring. */
function spiral(rings: number): Cell[] {
    const out: Cell[] = [{ q: 0, r: 0 }];
    for (let k = 1; k <= rings; k++) {
        let c = { q: DIRS[4].q * k, r: DIRS[4].r * k };
        for (let side = 0; side < 6; side++)
            for (let j = 0; j < k; j++) {
                out.push(c);
                c = { q: c.q + DIRS[side].q, r: c.r + DIRS[side].r };
            }
    }
    return out;
}

/**
 * Lays regions out as compact blobs of hexes, the busiest at the centre.
 * Deterministic: the same regions always make the same board.
 */
export function layoutBoard(regions: Region[], objectives: { cmd: string; dir: string }[] = [], scouted = true): Board {
    const real = regions.filter(r => r.dir !== '' || regions.length === 1);
    const order = [...real].sort((a, b) => b.churn - a.churn || a.dir.localeCompare(b.dir)).slice(0, 14);
    const total = order.reduce((n, r) => n + cellsFor(r.churn), 0);
    const sp = spiral(Math.ceil(Math.sqrt(total)) + 4);
    const rank = new Map(sp.map((c, i) => [key(c), i]));
    const used = new Set<string>();
    const out: BoardRegion[] = [];
    const score = (c: Cell) => rank.get(key(c)) ?? 1e9;
    for (const r of order) {
        const want = cellsFor(r.churn);
        const cells: Cell[] = [];
        // Seed: the first free hex in spiral order next to something placed (or the centre).
        const seed = sp.find(c => !used.has(key(c)) && (used.size === 0 || DIRS.some(d => used.has(key({ q: c.q + d.q, r: c.r + d.r })))));
        if (!seed) break;
        cells.push(seed);
        used.add(key(seed));
        while (cells.length < want) {
            let best: Cell | null = null;
            for (const c of cells)
                for (const d of DIRS) {
                    const n = { q: c.q + d.q, r: c.r + d.r };
                    if (used.has(key(n)) || !rank.has(key(n))) continue;
                    // Prefer hexes touching more of this region (round blobs), then nearer the centre.
                    const touch = DIRS.filter(e => cells.some(x => x.q === n.q + e.q && x.r === n.r + e.r)).length;
                    if (!best) best = n;
                    else {
                        const bt = DIRS.filter(e => cells.some(x => x.q === best!.q + e.q && x.r === best!.r + e.r)).length;
                        if (touch > bt || (touch === bt && score(n) < score(best))) best = n;
                    }
                }
            if (!best) break;
            cells.push(best);
            used.add(key(best));
        }
        const obj = objectives.find(o => o.dir === r.dir);
        out.push({ dir: r.dir, kind: r.kind, churn: r.churn, cells, scouted, state: 'idle', progress: 0, ...(obj ? { objective: obj.cmd } : {}) });
    }
    return { regions: out };
}

/** The board region a path falls in (longest folder match), if any. */
export function regionFor(board: Board, p: string): BoardRegion | undefined {
    const clean = p.replace(/^\.\/?/, '').replace(/\/+$/, '');
    return board.regions
        .filter(r => r.dir === '' || clean === r.dir || clean.startsWith(r.dir + '/'))
        .sort((a, b) => b.dir.length - a.dir.length)[0];
}

// ── Members and their timelines ──────────────────────────────────────

export type SegKind = 'work' | 'wait' | 'rework';

export interface Segment {
    kind: SegKind;
    from: number;
    to?: number;
}

export type MemberState = 'pending' | 'starting' | 'working' | 'needs_you' | 'done' | 'idle' | 'error' | 'stopped' | 'missing' | 'withdrawn';

export interface Member {
    callsign: string;
    unitId: string;
    role: Role;
    agent: Agent;
    model?: string;
    effort?: string;
    /** Its conversation once started (a lead child ref). */
    ref?: string;
    /** Its number under the lead (`#n`). */
    n?: number;
    state: MemberState;
    area?: string;
    /** The computer it runs on (label), unset = here. */
    base?: string;
    /** The round it fights in (1-based). */
    round?: number;
    segments: Segment[];
    /** Dollars so far. */
    cost: number;
    /** Sent back: its next work is rework. */
    reworking?: boolean;
    /** It was sent back at least once. */
    reworked?: boolean;
    /** Came as reinforcement for another member. */
    reinforces?: string;
}

const LIVE: Record<string, SegKind | null> = { starting: 'work', working: 'work', needs_you: 'wait' };

/** Moves a member to a new state at `now`, closing and opening timeline segments. */
export function stepMember(m: Member, state: MemberState, now: number): boolean {
    if (m.state === state) return false;
    const open = m.segments[m.segments.length - 1];
    const live = LIVE[state] ?? null;
    const kind: SegKind | null = live === 'work' && m.reworking ? 'rework' : live;
    if (open && open.to === undefined && open.kind !== kind) open.to = now;
    if (kind && (!open || open.to !== undefined || open.kind !== kind)) m.segments.push({ kind, from: now });
    // A finished rework clears the flag.
    if (!live && m.reworking && (state === 'done' || state === 'idle')) m.reworking = false;
    m.state = state;
    return true;
}

/** Minutes a member spent in segments of a kind (open ones up to `now`). */
export function minutesIn(m: Member, now: number, kinds: SegKind[] = ['work', 'rework']): number {
    return m.segments.filter(s => kinds.includes(s.kind)).reduce((n, s) => n + ((s.to ?? now) - s.from), 0) / 60_000;
}

/** A member's share of its regions taken (0..1); done members without regions count as 1. */
export function progressOf(m: Member, board: Board | undefined): number {
    const mine = board?.regions.filter(r => r.owner === m.callsign) ?? [];
    if (mine.length) return mine.reduce((n, r) => n + r.progress, 0) / mine.length;
    return m.state === 'done' ? 1 : 0;
}

// ── The plan ─────────────────────────────────────────────────────────

export interface PlanTask {
    callsign: string;
    what: string;
    area?: string;
    base?: string;
    /** Minutes. */
    est?: number;
}

export interface Round {
    title: string;
    tasks: PlanTask[];
    /** Times the reviewer may send work back in this round. */
    maxRework?: number;
    startedAt?: number;
    endedAt?: number;
}

export interface Conflict {
    id: string;
    /** A path or glob several members will touch. */
    path: string;
    callsigns: string[];
    /** `owner:<callsign>` (one member changes it), `first:<callsign>` (that member goes first), or `ignore`. */
    choice?: string;
}

export interface Estimate {
    minutes: number;
    cost: number;
    /** ± dollars. */
    spread: number;
}

export class PlanError extends Error {}

/**
 * Reads a commander's plan: `{rounds: [{title, tasks: [{callsign, what, area?, base?, est?}], maxRework?}], conflicts?: [{path, callsigns}], estimate?: {minutes, cost}}`.
 * Callsigns must be the squad's.
 */
export function parsePlan(raw: unknown, callsigns: string[]): { rounds: Round[]; conflicts: Conflict[]; estimate?: Partial<Estimate> } {
    const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
    const known = new Set(callsigns);
    const cs = (v: unknown) => {
        const c = String(v ?? '').trim().toLowerCase();
        if (!known.has(c)) throw new PlanError(`${c || '(none)'} is not in this squad (${callsigns.map(titleCase).join(', ')})`);
        return c;
    };
    const s = (v: unknown, n: number) => (typeof v === 'string' ? v.trim().slice(0, n) : '');
    if (!Array.isArray(o.rounds) || !o.rounds.length) throw new PlanError('a plan has rounds: [{title, tasks: [{callsign, what}]}]');
    const rounds: Round[] = (o.rounds as Record<string, unknown>[]).slice(0, 8).map((r, i) => {
        const tasks = (Array.isArray(r?.tasks) ? (r.tasks as Record<string, unknown>[]) : []).slice(0, 12).map(t => {
            const est = typeof t?.est === 'number' && t.est > 0 ? Math.round(t.est) : undefined;
            return {
                callsign: cs(t?.callsign),
                what: s(t?.what, 400),
                ...(s(t?.area, 200) ? { area: s(t.area, 200) } : {}),
                ...(s(t?.base, 80) ? { base: s(t.base, 80) } : {}),
                ...(est ? { est } : {}),
            };
        });
        const max = typeof r?.maxRework === 'number' && r.maxRework >= 0 ? Math.min(9, Math.round(r.maxRework)) : undefined;
        return { title: s(r?.title, 120) || `Round ${i + 1}`, tasks, ...(max !== undefined ? { maxRework: max } : {}) };
    });
    const conflicts: Conflict[] = (Array.isArray(o.conflicts) ? (o.conflicts as Record<string, unknown>[]) : []).slice(0, 8).flatMap((c, i) => {
        const p = s(c?.path, 200);
        const who = (Array.isArray(c?.callsigns) ? c.callsigns : []).map(cs);
        return p && who.length > 1 ? [{ id: `c${i + 1}`, path: p, callsigns: [...new Set(who)] }] : [];
    });
    const e = o.estimate as Record<string, unknown> | undefined;
    const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : undefined);
    const estimate = e && typeof e === 'object' ? { minutes: num(e.minutes), cost: num(e.cost) } : undefined;
    return { rounds, conflicts, ...(estimate ? { estimate } : {}) };
}

export function isConflictChoice(v: unknown, c: Conflict): v is string {
    if (v === 'ignore') return true;
    const m = typeof v === 'string' ? /^(owner|first):([\p{L}\p{M}\p{N}-]+)$/u.exec(v) : null;
    return !!m && c.callsigns.includes(m[2]);
}

/** What a conflict choice means, for the commander. */
export function conflictOrder(c: Conflict): string {
    const [how, who] = (c.choice ?? 'ignore').split(':');
    if (how === 'owner') return `${c.path}: only ${titleCase(who)} changes it; the others ask ${titleCase(who)} for what they need there.`;
    if (how === 'first') return `${c.path}: ${titleCase(who)} changes it first, in round 1; the others start on it after.`;
    return `${c.path}: left as it is; whoever lands second merges.`;
}

// ── Records ──────────────────────────────────────────────────────────

/** One operation in a unit's history. */
export interface Service {
    opId: string;
    at: number;
    won: boolean;
    /** Stopped by hand: neither won nor lost. */
    ended?: boolean;
    minutes: number;
    cost: number;
    reworks: number;
    /** Callsigns of the others in the squad. */
    with: string[];
}

export const median = (xs: number[]) => {
    if (!xs.length) return 0;
    const s = [...xs].sort((a, b) => a - b);
    const m = s.length >> 1;
    return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
};

const DEFAULT_MIN = 15;
const DEFAULT_COST = 0.6;

/** Minutes and dollars a unit usually takes (its median), or the defaults. */
export function usual(u: Unit): { minutes: number; cost: number } {
    const h = u.history ?? [];
    return h.length ? { minutes: median(h.map(x => x.minutes)), cost: median(h.map(x => x.cost)) || DEFAULT_COST } : { minutes: DEFAULT_MIN, cost: DEFAULT_COST };
}

/**
 * An operation's estimate: per round, the slowest task (parallel) — or the
 * units' usual times when the plan has none — and every member's usual cost.
 */
export function estimate(rounds: Round[], units: Unit[], given?: Partial<Estimate>): Estimate {
    const by = new Map(units.map(u => [u.callsign, u]));
    let minutes = 0;
    for (const r of rounds) minutes += Math.max(0, ...r.tasks.map(t => t.est ?? (by.get(t.callsign) ? usual(by.get(t.callsign)!).minutes : DEFAULT_MIN)));
    const inPlan = new Set(rounds.flatMap(r => r.tasks.map(t => t.callsign)));
    let cost = 0;
    for (const c of inPlan) cost += by.get(c) ? usual(by.get(c)!).cost : DEFAULT_COST;
    const m = given?.minutes ?? Math.round(minutes || DEFAULT_MIN);
    const c = given?.cost ?? Math.round(cost * 100) / 100;
    return { minutes: m, cost: c, spread: Math.round(c * 0.3 * 100) / 100 };
}

/** Who a unit fought beside: per callsign, operations together and how many were won. */
export function supportOf(u: Unit): { callsign: string; ops: number; wins: number }[] {
    const m = new Map<string, { ops: number; wins: number }>();
    for (const h of u.history ?? [])
        for (const c of h.with) {
            if (h.ended) continue;
            const e = m.get(c) ?? { ops: 0, wins: 0 };
            e.ops++;
            if (h.won) e.wins++;
            m.set(c, e);
        }
    return [...m.entries()].map(([callsign, e]) => ({ callsign, ...e })).sort((a, b) => b.ops - a.ops || b.wins - a.wins);
}

/** A support link: two units that won together often enough to work better side by side. */
export const isLink = (s: { ops: number; wins: number }) => s.ops >= 2 && s.wins / s.ops >= 0.75;

export interface Mvp {
    callsign: string;
    /** Why, from the record: first pass, fastest, cheapest. */
    why: ('first_pass' | 'fastest' | 'cheapest')[];
}

/**
 * The MVP from what happened: engineers that passed without rework first,
 * then the fastest, then the cheapest.
 */
export function mvpFrom(members: Member[], now: number): Mvp | undefined {
    const engs = members.filter(m => m.role === 'eng' && m.state !== 'withdrawn' && m.segments.length);
    if (!engs.length) return undefined;
    const mins = new Map(engs.map(m => [m.callsign, minutesIn(m, now)]));
    const fastest = Math.min(...mins.values());
    const cheapest = Math.min(...engs.map(m => m.cost));
    const sorted = [...engs].sort(
        (a, b) => Number(!!a.reworked) - Number(!!b.reworked) || mins.get(a.callsign)! - mins.get(b.callsign)! || a.cost - b.cost
    );
    const best = sorted[0];
    const why: Mvp['why'] = [];
    if (!best.reworked) why.push('first_pass');
    if (mins.get(best.callsign) === fastest && engs.length > 1) why.push('fastest');
    if (best.cost === cheapest && engs.length > 1 && cheapest > 0) why.push('cheapest');
    return { callsign: best.callsign, why };
}

// ── Abilities ────────────────────────────────────────────────────────

export interface Ability {
    id: string;
    text: string;
    /** The rank at which it was taken. */
    rank: number;
    at: number;
    /** Where it came from, e.g. the operation's date and task. */
    from: string;
}

export interface PerkOption {
    id: string;
    text: string;
    from: string;
}

/** What a promotion can teach, by role; each is a standing instruction carried into every brief. */
export const PERKS: Record<Role, { id: string; text: string; when?: 'rework' | 'fast' | 'wait' | 'clean' }[]> = {
    eng: [
        { id: 'tests-first', text: 'Runs its area’s tests before handing in, and says how many passed.', when: 'rework' },
        { id: 'small-diffs', text: 'Keeps each commit to one concern; no drive-by changes.', when: 'clean' },
        { id: 'read-neighbours', text: 'Reads the interfaces it calls before changing them.', when: 'rework' },
        { id: 'ask-with-options', text: 'When stuck, asks once with two options instead of stopping.', when: 'wait' },
        { id: 'steps', text: 'Splits the work into steps it can check one by one.', when: 'fast' },
        { id: 'notes', text: 'Leaves a three-line note of what changed and why.' },
        { id: 'migrations', text: 'Ships a migration with every schema change.' },
    ],
    rev: [
        { id: 'run-all', text: 'Runs every objective itself, not just the changed ones.' },
        { id: 'one-list', text: 'Sends back one list of everything wrong, not one issue at a time.', when: 'rework' },
        { id: 'diff-first', text: 'Reads the whole diff before running anything.', when: 'clean' },
        { id: 'edge-cases', text: 'Checks empty, huge and unicode input on every changed path.' },
    ],
    sco: [
        { id: 'map-tests', text: 'Lists each area’s test command and how long it takes.', when: 'fast' },
        { id: 'hot-files', text: 'Names the files several members will touch.', when: 'rework' },
        { id: 'entry-points', text: 'Starts the map from the entry points, not the folder tree.' },
    ],
    cmd: [
        { id: 'contracts-first', text: 'Fixes the shared interfaces in round 1, before anyone builds on them.', when: 'rework' },
        { id: 'fewer-asks', text: 'Batches questions for the user into one request.', when: 'wait' },
        { id: 'budget-check', text: 'Checks spend at every round and trims the plan before going over.' },
        { id: 'parallel', text: 'Starts every member that does not depend on another at once.', when: 'fast' },
    ],
};

/**
 * The two abilities a promotion offers: ones the unit does not have yet,
 * those that fit what happened in this operation first.
 */
export function perkOptions(u: Unit, member: Member | undefined, op: Op, now: number): PerkOption[] {
    const have = new Set((u.abilities ?? []).map(a => a.id));
    const pool = PERKS[u.role].filter(p => !have.has(p.id));
    const happened = new Set<string>();
    if (member?.reworked) happened.add('rework');
    else happened.add('clean');
    if (member && member.segments.some(s => s.kind === 'wait')) happened.add('wait');
    if (member && minutesIn(member, now) < usual(u).minutes) happened.add('fast');
    const sorted = [...pool].sort((a, b) => Number(!!b.when && happened.has(b.when)) - Number(!!a.when && happened.has(a.when)));
    const day = new Date(op.endedAt ?? now);
    const from = `${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')} · ${op.task.split('\n')[0].slice(0, 48)}`;
    return sorted.slice(0, 2).map(p => ({ id: p.id, text: p.text, from }));
}

// ── Bases ────────────────────────────────────────────────────────────

export interface Base {
    id: string;
    label: string;
    state: string;
    local: boolean;
    cores?: number;
    /** 0..1 */
    load?: number;
    memUsed?: number;
    memTotal?: number;
    /** Toolchains found there: go, node, xcode, gradle, rust, python. */
    tools?: string[];
    /** Agents it can run at once. */
    slots: number;
    /** Slots other sessions hold. */
    busy: number;
}

const TOOL_FOR: Partial<Record<RegionKind, string>> = { go: 'go', node: 'node', xcode: 'xcode', gradle: 'gradle', rust: 'rust', python: 'python' };

/** Concurrent agents a machine of this size runs well. */
export const slotsFor = (cores?: number) => Math.max(2, Math.min(8, Math.floor((cores ?? 8) / 2)));

/**
 * A base for work of a kind: one that has its toolchain first (Xcode work
 * only where Xcode is), then the idlest. Null when no base fits.
 */
export function pickBase(kind: RegionKind | undefined, bases: Base[], taken: Map<string, number> = new Map()): Base | null {
    const tool = kind ? TOOL_FOR[kind] : undefined;
    const up = bases.filter(b => b.state === 'online' || b.local);
    const fit = tool ? up.filter(b => !b.tools || b.tools.includes(tool)) : up;
    const known = tool ? fit.filter(b => b.tools?.includes(tool)) : fit;
    const pool = known.length ? known : tool === 'xcode' ? [] : fit;
    const free = (b: Base) => b.slots - b.busy - (taken.get(b.id) ?? 0);
    const idle = (b: Base) => (b.load ?? 0.5) - free(b) / Math.max(1, b.slots);
    return [...pool].filter(b => free(b) > 0).sort((a, b) => idle(a) - idle(b) || Number(b.local) - Number(a.local))[0] ?? null;
}

// ── Squad record ─────────────────────────────────────────────────────

export function squadRecord(ops: Op[], squad: Squad): { wins: number; losses: number; last: number | null } {
    const mine = ops.filter(o => o.squadId === squad.id && o.state !== 'active');
    return {
        wins: mine.filter(o => o.state === 'won').length,
        losses: mine.filter(o => o.state === 'lost').length,
        last: mine.reduce<number | null>((m, o) => Math.max(m ?? 0, o.endedAt ?? o.startedAt), null),
    };
}

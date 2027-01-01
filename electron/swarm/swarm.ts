/**
 * Swarms: a coordinator agent in a herdr chat splits a job among worker
 * agents, each in a chat of its own, and they talk on one board
 * (docs/swarm.md; the rules are in core.ts).
 *
 * Agents drive it with `alma swarm …` (the `swarm` skill, skill.ts); the
 * person watches and posts from the swarm panel. This file keeps each
 * swarm's files under <userData>/swarms/<id>/ (swarm.json, board.jsonl,
 * plan.json) and is the doorbell: a post that names a member is handed to
 * its chat when that chat is free, a worker whose turn ends silent is
 * nudged once, and a swarm where nobody works is reported to its
 * coordinator (the stall monitor).
 */
import fs from 'fs';
import path from 'path';
import { randomBytes } from 'crypto';
import { execFile } from 'child_process';
import type { BoardHerdrHost } from '../herdr';
import { probeCodexNoDaemon } from '../herdr/codex-no-daemon';
import {
    COORDINATOR,
    MAIN,
    MONITOR,
    YOU,
    edges,
    isDonePost,
    isSwarmDone,
    memberState,
    nudgeText,
    parseMentions,
    parseRefs,
    pendingFor,
    postLine,
    recipients,
    stallText,
    stallTick,
    validName,
    wakeText,
    workerPrompt,
    type Channel,
    type Member,
    type MemberState,
    type Post,
    type SwarmPlan,
    type SwarmState,
} from './core';

export class SwarmError extends Error {
    constructor(
        readonly status: number,
        readonly code: string,
        message: string
    ) {
        super(message);
    }
}

// --no-daemon for a Codex that has it (Discord: T_KMO): herdr/codex-no-daemon.ts.
export { probeCodexNoDaemon };

/** A member's launch flags: its model, and --no-daemon for a Codex that has it. */
export function memberArgs(agent: string | undefined, model: string | undefined, noDaemon: boolean): string[] | undefined {
    const args = [...(agent === 'codex' && noDaemon ? ['--no-daemon'] : []), ...(model ? ['--model', model] : [])];
    return args.length ? args : undefined;
}

/** The member's channels still open: #main and any not archived. */
function liveChannels(s: SwarmState, chans: string[]): string[] {
    return chans.filter(c => c === MAIN || s.channels.some(x => x.name === c && !x.archived));
}

interface SnapPane {
    pane_id: string;
    tab_id?: string;
    workspace_id?: string;
    agent?: string | null;
    agent_status?: string | null;
    cwd?: string | null;
    turn_title?: string | null;
    terminal_title_stripped?: string | null;
}

export interface SwarmServiceOptions {
    dir: string;
    herdr: () => BoardHerdrHost | null;
    branch?: (cwd: string, name: string) => Promise<string>;
    changed?: (id: string) => void;
    now?: () => number;
}

const AGENTS = ['claude', 'codex', 'pi', 'codebuddy'];
const TICK_MS = 5_000;
/** A stop held this long ends a turn: chats flip through states as they answer. */
const SETTLE_MS = 4_000;
/** A new member's chat is "starting", not "stopped", for this long. */
const START_GRACE_MS = 90_000;
const POSTS_MAX = 20_000;
const TEXT_MAX = 16_000;
const MEMBERS_MAX = 40;
const SNAPSHOT_POSTS = 600;

interface Live {
    /** When each member was last seen working (unset once its turn's end was handled). */
    working: Map<string, number>;
    /** When each member's chat was last seen not working. */
    stoppedAt: Map<string, number>;
    delivering: Set<string>;
    /** When each member's chat was asked to start. */
    startedAt: Map<string, number>;
    /** When a stopped member was last opened again. */
    revivedAt: Map<string, number>;
}

const newId = () => `sw_${randomBytes(5).toString('hex')}`;

export class SwarmService {
    private swarms = new Map<string, SwarmState>();
    private posts = new Map<string, Post[]>();
    private plans = new Map<string, SwarmPlan>();
    private live = new Map<string, Live>();
    private tick: NodeJS.Timeout | null = null;
    private leave: (() => void) | null = null;
    private kickTimer: NodeJS.Timeout | null = null;
    /** `alma swarm wait` calls, woken by a post. */
    private waiters = new Set<() => void>();

    constructor(private readonly options: SwarmServiceOptions) {
        this.load();
    }

    private now(): number {
        return this.options.now?.() ?? Date.now();
    }

    // ── Files ──────────────────────────────────────────────────────

    private dirOf(id: string): string {
        return path.join(this.options.dir, id);
    }

    private load(): void {
        let ids: string[] = [];
        try {
            ids = fs.readdirSync(this.options.dir).filter(n => n.startsWith('sw_'));
        } catch {
            return;
        }
        for (const id of ids) {
            try {
                const s = JSON.parse(fs.readFileSync(path.join(this.dirOf(id), 'swarm.json'), 'utf8')) as SwarmState;
                if (!s?.id || !s.members) continue;
                s.channels ??= [{ name: MAIN }];
                s.monitor ??= { alerts: 0 };
                this.swarms.set(s.id, s);
                const posts: Post[] = [];
                try {
                    for (const line of fs.readFileSync(path.join(this.dirOf(id), 'board.jsonl'), 'utf8').split('\n')) {
                        if (!line.trim()) continue;
                        try {
                            posts.push(JSON.parse(line) as Post);
                        } catch {
                            // a torn last line
                        }
                    }
                } catch {
                    // no posts yet
                }
                this.posts.set(s.id, posts);
                s.nextSeq = Math.max(s.nextSeq ?? 1, (posts.at(-1)?.seq ?? 0) + 1);
                try {
                    this.plans.set(s.id, JSON.parse(fs.readFileSync(path.join(this.dirOf(id), 'plan.json'), 'utf8')) as SwarmPlan);
                } catch {
                    // no plan
                }
            } catch (err) {
                console.warn('[swarm] load', id, err instanceof Error ? err.message : err);
            }
        }
    }

    private save(s: SwarmState): void {
        s.updatedAt = new Date(this.now()).toISOString();
        const dir = this.dirOf(s.id);
        fs.mkdirSync(dir, { recursive: true });
        const tmp = path.join(dir, `swarm.json.${process.pid}.tmp`);
        fs.writeFileSync(tmp, JSON.stringify(s, null, 2));
        fs.renameSync(tmp, path.join(dir, 'swarm.json'));
        this.changed(s.id);
    }

    private changed(id: string): void {
        try {
            this.options.changed?.(id);
        } catch {
            // a client gone
        }
    }

    private liveOf(id: string): Live {
        let l = this.live.get(id);
        if (!l) {
            l = { working: new Map(), stoppedAt: new Map(), delivering: new Set(), startedAt: new Map(), revivedAt: new Map() };
            this.live.set(id, l);
        }
        return l;
    }

    // ── herdr ──────────────────────────────────────────────────────

    private host(): BoardHerdrHost {
        const h = this.options.herdr();
        if (!h) throw new SwarmError(503, 'herdr_unavailable', 'herdr is not running here');
        return h;
    }

    /**
     * Closes a member's chat. A pane alone in its tab goes with the tab:
     * Herdr.app's core (Windows) answers only tab.close and workspace.close,
     * and pane.close there left every killed member's chat open (Discord: T_KMO).
     */
    private async closePane(h: BoardHerdrHost, pane: string): Promise<void> {
        const snap = this.panes();
        const tab = snap?.get(pane)?.tab_id;
        const alone = !!tab && ![...snap!.values()].some(p => p.tab_id === tab && p.pane_id !== pane);
        try {
            if (alone) await h.call('tab.close', { tab_id: tab });
            else await h.call('pane.close', { pane_id: pane });
        } catch (err) {
            // No longer swallowed: a chat left open says why in the log.
            console.warn('[swarm] close', pane, err instanceof Error ? err.message : err);
        }
    }

    private panes(): Map<string, SnapPane> | null {
        const h = this.options.herdr();
        if (!h?.online()) return null;
        const snap = h.snapshot() as { panes?: SnapPane[] } | null;
        if (!snap?.panes) return null;
        return new Map(snap.panes.map(p => [p.pane_id, p]));
    }

    private states(s: SwarmState, panes = this.panes()): Record<string, MemberState> {
        const l = this.liveOf(s.id);
        const out: Record<string, MemberState> = {};
        for (const m of Object.values(s.members)) {
            const started = l.startedAt.get(m.name) ?? Date.parse(m.joinedAt);
            const recent = this.now() - started < START_GRACE_MS || !m.paneId;
            out[m.name] = memberState(m, m.paneId ? panes?.get(m.paneId) : undefined, !!panes, recent);
        }
        return out;
    }

    start(): void {
        this.attach();
        this.tick = setInterval(() => {
            this.attach();
            this.sweep();
        }, TICK_MS);
        this.tick.unref?.();
    }

    stop(): void {
        this.leave?.();
        this.leave = null;
        if (this.tick) clearInterval(this.tick);
        if (this.kickTimer) clearTimeout(this.kickTimer);
    }

    private attach(): void {
        if (this.leave) return;
        const h = this.options.herdr();
        if (!h) return;
        this.leave = h.join(message => {
            if (message.type === 'status') this.kick();
        });
    }

    /** A sweep soon: after a post, or a chat's status change. */
    private kick(delay = 300): void {
        if (this.kickTimer) return;
        this.kickTimer = setTimeout(() => {
            this.kickTimer = null;
            this.sweep();
        }, delay);
        this.kickTimer.unref?.();
    }

    /** One pass over every open swarm: deliveries, turn ends, the monitor. */
    sweep(): void {
        const panes = this.panes();
        if (!panes) return;
        for (const s of this.swarms.values()) {
            if (s.done && this.now() - Date.parse(s.done.at) > 60 * 60_000) continue;
            try {
                this.sweepOne(s, panes);
            } catch (err) {
                console.warn('[swarm] sweep', s.id, err instanceof Error ? err.message : err);
            }
        }
    }

    private sweepOne(s: SwarmState, panes: Map<string, SnapPane>): void {
        const l = this.liveOf(s.id);
        const states = this.states(s, panes);
        const posts = this.posts.get(s.id) ?? [];
        const now = this.now();
        const pending: Record<string, number> = {};
        let dirty = false;
        for (const m of Object.values(s.members)) {
            if (m.killed) continue;
            const st = states[m.name];
            if (st === 'working' || st === 'blocked') {
                l.working.set(m.name, now);
                l.stoppedAt.delete(m.name);
            } else if (!l.stoppedAt.has(m.name)) l.stoppedAt.set(m.name, now);
            const todo = pendingFor(m, posts);
            pending[m.name] = todo.length;
            if (st === 'stopped' && todo.length && m.role === 'worker') {
                this.revive(s, m, todo, panes.has(m.paneId));
                continue;
            }
            if (st !== 'waiting') continue;
            const settled = now - (l.stoppedAt.get(m.name) ?? now) >= SETTLE_MS;
            if (!settled) continue;
            if (m.intro) {
                const intro = m.intro;
                m.intro = undefined;
                dirty = true;
                this.prompt(s, m, intro, () => {
                    m.intro = intro;
                    this.save(s);
                });
                continue;
            }
            if (todo.length) {
                this.deliver(s, m, todo);
                continue;
            }
            // A worker's turn ended (it was working, now held still) with nothing posted since it was woken.
            if (l.working.has(m.name)) {
                l.working.delete(m.name);
                const woke = m.wokeAt ?? m.brief ?? 0;
                const posted = posts.some(p => p.agent === m.name && p.seq > woke);
                if (m.role === 'worker' && !m.done && !posted && m.nudgedAt !== woke && !s.done) {
                    m.nudgedAt = woke;
                    dirty = true;
                    this.prompt(s, m, nudgeText(m, m.parent ?? COORDINATOR));
                }
            }
        }
        const t = stallTick({ states, pending, now, monitor: s.monitor, done: !!s.done });
        const mon = JSON.stringify(s.monitor) !== JSON.stringify(t.monitor);
        s.monitor = t.monitor;
        if (t.alert && s.members[COORDINATOR] && states[COORDINATOR] !== 'killed') {
            this.append(s, MONITOR, stallText(s, states, posts), { kind: 'stall' });
            return;
        }
        if (dirty || mon) this.save(s);
    }

    /** A post named a member whose chat is gone: it starts again in a new chat, with the board to catch up on. */
    private revive(s: SwarmState, m: Member, todo: Post[], paneLeft: boolean): void {
        const l = this.liveOf(s.id);
        const h = this.options.herdr();
        if (!h || l.delivering.has(m.name)) return;
        if (this.now() - (l.revivedAt.get(m.name) ?? 0) < 2 * 60_000) return;
        l.revivedAt.set(m.name, this.now());
        l.startedAt.set(m.name, this.now());
        l.delivering.add(m.name);
        const posts = this.posts.get(s.id) ?? [];
        const brief = m.brief ? posts.find(p => p.seq === m.brief)?.text.replace(/^@\S+\s*/, '') : undefined;
        const last = todo.at(-1)!.seq;
        const text =
            workerPrompt(s, m, m.brief ?? 0, brief ?? '(see the board)', m.parent ?? COORDINATOR) +
            `\n\nYour agent in this chat had exited, so this one picks up your piece. Catch up first with \`alma swarm read --since 0\`. What woke you:\n\n` +
            todo
                .slice(-8)
                .map(p => postLine(p, 3000))
                .join('\n\n');
        const before = m.lastReadSeq;
        m.lastReadSeq = Math.max(m.lastReadSeq, last);
        m.wokeAt = last;
        this.save(s);
        (m.agent === 'codex' ? probeCodexNoDaemon() : Promise.resolve(false))
            .then(noDaemon => {
                const args = memberArgs(m.agent, m.model, noDaemon);
                return h.start({
                    text,
                    ...(s.workspaceId ? { workspace: s.workspaceId } : {}),
                    ...((m.workdir ?? s.cwd) ? { cwd: (m.workdir ?? s.cwd)! } : {}),
                    ...(m.agent ? { agent: m.agent } : {}),
                    title: m.name,
                    ...(args ? { args } : {}),
                });
            })
            .then(r => {
                // The agent exited and left its shell: that pane goes, the new chat takes its place.
                if (paneLeft && m.paneId !== r.pane_id) void this.closePane(h, m.paneId);
                m.paneId = r.pane_id;
                this.save(s);
            })
            .catch(err => {
                console.warn('[swarm] revive', s.id, m.name, err instanceof Error ? err.message : err);
                m.lastReadSeq = before;
                this.save(s);
            })
            .finally(() => l.delivering.delete(m.name));
    }

    /** Hands a member the posts that ring it, in one message. */
    private deliver(s: SwarmState, m: Member, todo: Post[]): void {
        const l = this.liveOf(s.id);
        if (l.delivering.has(m.name)) return;
        const last = todo.at(-1)!.seq;
        // Keep a wake readable: the newest posts, and say how many more there were.
        const shown = todo.slice(-8);
        let text = wakeText(m, shown, s.title);
        if (todo.length > shown.length) text += `\n(${todo.length - shown.length} earlier posts for you: \`alma swarm read --since ${todo[0].seq - 1}\`)`;
        const before = { lastReadSeq: m.lastReadSeq, wokeAt: m.wokeAt };
        m.lastReadSeq = Math.max(m.lastReadSeq, last);
        m.wokeAt = last;
        this.save(s);
        this.prompt(s, m, text, () => {
            // Not delivered (busy, waiting on the user): hand it again on a later sweep.
            if (m.wokeAt !== last) return;
            m.lastReadSeq = before.lastReadSeq;
            m.wokeAt = before.wokeAt;
            this.save(s);
        });
    }

    private prompt(s: SwarmState, m: Member, text: string, failed?: () => void): void {
        const l = this.liveOf(s.id);
        const h = this.options.herdr();
        if (!h || !m.paneId) return;
        l.delivering.add(m.name);
        l.working.set(m.name, this.now());
        l.stoppedAt.delete(m.name);
        h.start({ text, pane: m.paneId })
            .catch(err => {
                console.warn('[swarm] deliver', s.id, m.name, err instanceof Error ? err.message : err);
                failed?.();
            })
            .finally(() => {
                setTimeout(() => l.delivering.delete(m.name), 3_000).unref?.();
            });
    }

    // ── The board ──────────────────────────────────────────────────

    private append(s: SwarmState, from: string, text: string, extra: { channel?: string; kind?: Post['kind'] } = {}): Post {
        const body = text.length > TEXT_MAX ? `${text.slice(0, TEXT_MAX - 1)}…` : text;
        const m = parseMentions(body);
        const channel = extra.channel && extra.channel !== MAIN ? extra.channel : undefined;
        const post: Post = {
            seq: s.nextSeq++,
            agent: from,
            text: body,
            time: new Date(this.now()).toISOString(),
            to: recipients(s, from, m),
            ...(m.all ? { all: true } : {}),
            ...(channel ? { channel } : {}),
            ...(extra.kind ? { kind: extra.kind } : {}),
        };
        if (!post.kind && isDonePost(body)) post.kind = 'done';
        const list = this.posts.get(s.id) ?? [];
        list.push(post);
        if (list.length > POSTS_MAX) list.splice(0, list.length - POSTS_MAX);
        this.posts.set(s.id, list);
        fs.mkdirSync(this.dirOf(s.id), { recursive: true });
        fs.appendFileSync(path.join(this.dirOf(s.id), 'board.jsonl'), JSON.stringify(post) + '\n');
        const writer = s.members[from];
        if (writer) {
            writer.lastReadSeq = Math.max(writer.lastReadSeq, post.seq);
            if (writer.role === 'worker' && post.kind === 'done') writer.done = true;
        }
        if (from === COORDINATOR && isSwarmDone(body) && !s.done) {
            s.done = { seq: post.seq, at: post.time, summary: body.replace(/^\s*\[done\]\s*/i, '').slice(0, 2000) };
        }
        // A post that names a finished member gives it new work.
        for (const n of post.to) if (s.members[n]?.done && from !== MONITOR) s.members[n].done = false;
        // New work on a finished swarm opens it again: the person's post, or the coordinator handing some out.
        if (s.done && post.seq > s.done.seq && post.to.length && (from === YOU || (from === COORDINATOR && !isSwarmDone(body)))) s.done = undefined;
        if (from !== MONITOR) s.monitor = { ...s.monitor, alerts: 0, quietSince: undefined };
        this.save(s);
        this.kick();
        for (const w of [...this.waiters]) w();
        return post;
    }

    // ── Who is calling ─────────────────────────────────────────────

    /** The swarm and member a pane belongs to (its latest swarm, if it was in more than one). */
    private memberOf(pane: string): { s: SwarmState; m: Member } | null {
        let best: { s: SwarmState; m: Member } | null = null;
        for (const s of this.swarms.values()) {
            for (const m of Object.values(s.members)) {
                if (m.paneId === pane && !m.killed && (!best || s.createdAt > best.s.createdAt)) best = { s, m };
            }
        }
        return best;
    }

    private caller(pane: unknown): { s: SwarmState; m: Member } {
        if (typeof pane !== 'string' || !pane.trim()) {
            throw new SwarmError(400, 'no_pane', 'run `alma swarm` inside a herdr chat (neither HERDR_PANE_ID nor HC_TERMINAL_ID is set)');
        }
        const found = this.memberOf(pane.trim());
        if (!found) throw new SwarmError(404, 'not_in_swarm', 'this chat is in no swarm; start one with `alma swarm add <name> --brief "…"`');
        return found;
    }

    /** The person, from the panel: by swarm id or any member's pane. */
    private forYou(body: Record<string, unknown>): SwarmState {
        const id = typeof body.id === 'string' ? body.id : undefined;
        if (id) {
            const s = this.swarms.get(id);
            if (!s) throw new SwarmError(404, 'not_found', `no swarm ${id}`);
            return s;
        }
        const pane = typeof body.pane === 'string' ? body.pane : undefined;
        const found = pane ? this.memberOf(pane) : null;
        if (!found) throw new SwarmError(404, 'not_found', 'no swarm for that chat');
        return found.s;
    }

    // ── Actions ────────────────────────────────────────────────────

    /**
     * Adds workers. A chat in no swarm that adds one becomes the coordinator
     * of a new swarm. `n` or `tasks` make a numbered group name-1…name-k,
     * each with the brief (and its own task).
     */
    async add(body: Record<string, unknown>): Promise<{ swarm: string; title: string; added: { name: string; pane: string }[]; errors: string[] }> {
        const host = this.host();
        const pane = typeof body.pane === 'string' ? body.pane.trim() : '';
        if (!pane) throw new SwarmError(400, 'no_pane', 'run `alma swarm add` inside a herdr chat (neither HERDR_PANE_ID nor HC_TERMINAL_ID is set)');
        const name = String(body.name ?? '')
            .trim()
            .toLowerCase();
        const bad = validName(name);
        if (bad) throw new SwarmError(400, 'bad_name', bad);
        const brief = typeof body.brief === 'string' ? body.brief.trim() : '';
        if (!brief) throw new SwarmError(400, 'no_brief', 'a worker needs a brief: --brief "<everything it needs to know>"');
        const tasks = Array.isArray(body.tasks) ? body.tasks.filter((t): t is string => typeof t === 'string' && !!t.trim()).map(t => t.trim()) : [];
        const n = tasks.length || Math.max(0, Math.min(12, Number(body.n) || 0));

        const snapPane = this.panes()?.get(pane);
        let found = this.memberOf(pane);
        if (!found) {
            if (!snapPane) throw new SwarmError(404, 'no_chat', `herdr has no chat ${pane}`);
            const now = new Date(this.now()).toISOString();
            const s: SwarmState = {
                id: newId(),
                title: typeof body.title === 'string' && body.title.trim() ? body.title.trim().slice(0, 80) : 'Swarm',
                createdAt: now,
                updatedAt: now,
                workspaceId: snapPane.workspace_id ?? '',
                cwd: snapPane.cwd ?? null,
                members: {
                    [COORDINATOR]: {
                        name: COORDINATOR,
                        role: 'coordinator',
                        paneId: pane,
                        agent: snapPane.agent ?? 'claude',
                        channels: [MAIN],
                        lastReadSeq: 0,
                        joinedAt: now,
                    },
                },
                channels: [{ name: MAIN }],
                monitor: { alerts: 0 },
                nextSeq: 1,
            };
            found = { s, m: s.members[COORDINATOR] };
        }
        const { s, m: adder } = found;
        const names = n ? Array.from({ length: n }, (_, i) => `${name}-${i + 1}`) : [name];
        for (const x of names) {
            if (s.members[x]) {
                throw new SwarmError(
                    409,
                    'name_taken',
                    s.members[x].killed ? `"${x}" was killed; names are not reused, pick another` : `there is already a @${x}`
                );
            }
        }
        if (Object.keys(s.members).length + names.length > MEMBERS_MAX) throw new SwarmError(400, 'too_many', `a swarm has at most ${MEMBERS_MAX} members`);
        if (Object.values(s.members).some(x => x.name === name || x.group === name)) throw new SwarmError(409, 'name_taken', `there is already a @${name}`);

        const wanted = typeof body.agent === 'string' && body.agent.trim() ? body.agent.trim() : undefined;
        if (wanted && !AGENTS.includes(wanted)) throw new SwarmError(400, 'bad_agent', `--agent is one of ${AGENTS.join(', ')}`);
        // Unset: the user's coding agent (Settings), which startHerdrTask picks.
        const agent = wanted ?? (AGENTS.includes(adder.agent) ? adder.agent : undefined);
        const model = typeof body.model === 'string' && body.model.trim() ? body.model.trim() : !wanted || wanted === adder.agent ? adder.model : undefined;
        const cwd = typeof body.cwd === 'string' && body.cwd.trim() ? body.cwd.trim() : (adder.workdir ?? s.cwd ?? undefined);
        const workspace = typeof body.workspace === 'string' && body.workspace ? body.workspace : 'inherit';
        if (!['inherit', 'share', 'branch'].includes(workspace)) throw new SwarmError(400, 'bad_workspace', '--workspace is inherit, share or branch');
        if (workspace !== 'inherit' && !cwd) throw new SwarmError(400, 'no_cwd', 'a separate working copy needs a folder; the coordinator has none');
        // A helper joins its adder's channels unless told otherwise; #main always.
        const asked = Array.isArray(body.channels) ? body.channels.map(c => String(c).replace(/^#/, '').toLowerCase()).filter(Boolean) : [];
        for (const c of asked)
            if (c !== MAIN && !s.channels.some(x => x.name === c && !x.archived)) throw new SwarmError(404, 'no_channel', `no channel #${c}; create it first`);
        const channels = [MAIN, ...(asked.length ? asked : liveChannels(s, adder.channels)).filter(c => c !== MAIN)];
        const home = channels.find(c => c !== MAIN);
        // Kept only once the request stands: a refused first `add` leaves no board behind.
        if (!this.swarms.has(s.id)) {
            this.swarms.set(s.id, s);
            this.posts.set(s.id, []);
            this.save(s);
        }
        const now = new Date(this.now()).toISOString();
        const l = this.liveOf(s.id);

        // The brief is public: one post, `@name <brief>`, before anyone starts.
        const briefPost = this.append(s, adder.name, `@${name} ${brief}`, { kind: 'brief', ...(home ? { channel: home } : {}) });
        const members: Member[] = names.map(x => ({
            name: x,
            role: 'worker',
            paneId: '',
            agent: agent ?? '',
            ...(model ? { model } : {}),
            parent: adder.name,
            ...(n ? { group: name } : {}),
            channels: [...channels],
            brief: briefPost.seq,
            lastReadSeq: briefPost.seq,
            wokeAt: briefPost.seq,
            joinedAt: now,
        }));
        for (const m of members) {
            s.members[m.name] = m;
            l.startedAt.set(m.name, this.now());
        }
        // The brief post was written before they existed: it names them now.
        briefPost.to = recipients(s, adder.name, parseMentions(briefPost.text));
        this.save(s);

        const results = await Promise.all(
            members.map(async (m, i) => {
                let intro = '';
                const own = tasks[i]
                    ? `${brief}\n\nYour own part (you are ${m.name} of ${names.length}): ${tasks[i]}`
                    : n
                      ? `${brief}\n\n(You are ${m.name}, one of ${names.length} doing this.)`
                      : brief;
                try {
                    let branch = `swarm/${m.name}`;
                    if (workspace !== 'inherit') {
                        const generated = `${branch}-${s.id.slice(3, 9)}`;
                        const copy = await this.workingCopy(s, m.name, cwd!, workspace as 'share' | 'branch', generated);
                        m.workdir = copy.dir;
                        if (copy.branch && copy.branch !== generated) branch = copy.branch;
                    }
                    const where = m.workdir
                        ? `\n\nYou work in your own ${workspace === 'share' ? 'git worktree' : 'clone'} of the repository, ${m.workdir} (branch ${branch}). Commit your change there; @${adder.name} lands it.`
                        : '';
                    intro = workerPrompt(s, m, briefPost.seq, own + where, adder.name);
                    const args = memberArgs(agent, model, agent === 'codex' ? await probeCodexNoDaemon() : false);
                    const r = await host.start({
                        text: intro,
                        ...(s.workspaceId ? { workspace: s.workspaceId } : {}),
                        ...((m.workdir ?? cwd) ? { cwd: (m.workdir ?? cwd)! } : {}),
                        ...(agent ? { agent } : {}),
                        title: m.name,
                        ...(args ? { args } : {}),
                    });
                    m.paneId = r.pane_id;
                    m.agent = r.agent || m.agent;
                    if (!s.workspaceId) s.workspaceId = r.workspace_id;
                    return { ok: true as const, name: m.name, pane: r.pane_id };
                } catch (err) {
                    const msg = err instanceof Error ? err.message : String(err);
                    // A chat that opened but stopped at its trust screen is still a member: its first
                    // message goes once the user answers the screen and the agent waits.
                    const paneMatch = /--pane ([^\s`]+)/.exec(msg);
                    if (paneMatch) {
                        m.paneId = paneMatch[1];
                        m.intro = intro;
                    } else m.killed = true;
                    return { ok: false as const, name: m.name, error: `${m.name}: ${msg}` };
                }
            })
        );
        this.save(s);
        const tasksOf = this.plans.get(s.id);
        if (tasks.length) {
            const plan = { ...(tasksOf ?? {}), tasks: { ...(tasksOf?.tasks ?? {}) } };
            names.forEach((x, i) => (plan.tasks![x] = tasks[i]));
            this.writePlan(s, plan);
        }
        return {
            swarm: s.id,
            title: s.title,
            added: results.filter(r => r.ok).map(r => ({ name: r.name, pane: (r as { pane: string }).pane })),
            errors: results.filter(r => !r.ok).map(r => (r as { error: string }).error),
        };
    }

    /** A worker's own copy of the repository: a git worktree (share) or a local clone (branch), under the swarm's folder. */
    private async workingCopy(s: SwarmState, name: string, cwd: string, kind: 'share' | 'branch', generated: string) {
        const git = (args: string[], dir: string) =>
            new Promise<string>((resolve, reject) =>
                execFile('git', args, { cwd: dir, timeout: 120_000 }, (err, out, errOut) =>
                    err ? reject(new SwarmError(400, 'git', (errOut || err.message).trim())) : resolve(out.trim())
                )
            );
        const root = await git(['rev-parse', '--show-toplevel'], cwd).catch(() => {
            throw new SwarmError(400, 'not_a_repo', `${cwd} is not in a git repository, so it has no working copy to share; leave --workspace off`);
        });
        const rel = path.relative(root, cwd);
        const dest = path.join(this.dirOf(s.id), 'work', name);
        const dir = path.join(dest, rel);
        if (fs.existsSync(dest)) return { dir, branch: await git(['symbolic-ref', '--short', 'HEAD'], dest).catch(() => '') };
        fs.mkdirSync(path.dirname(dest), { recursive: true });
        const branch = (await this.options.branch?.(root, generated)) ?? generated;
        if (kind === 'share') await git(['worktree', 'add', '-b', branch, dest, 'HEAD'], root);
        else {
            await git(['clone', '--local', '--no-hardlinks', root, dest], path.dirname(dest));
            await git(['checkout', '-b', branch], dest);
        }
        return { dir, branch };
    }

    /** `alma swarm wait`: until a post (one naming the caller, unless mentions is false) comes after `since`, or the timeout. */
    async wait(q: Record<string, unknown>): Promise<{ text: string; last: number; timedOut: boolean }> {
        const { s, m } = this.caller(q.pane);
        const since = Number(q.since ?? m.lastReadSeq);
        const mentionsOnly = !(q.mentions === false || q.mentions === '0' || q.mentions === 'false');
        // Under 300 s: Node's fetch (undici) gives up on a response whose
        // headers take 300 s, so `alma swarm wait` would die instead of timing out.
        const timeout = Math.min(Math.max(Number(q.timeout) || 240, 5), 280) * 1000;
        const hit = () =>
            (this.posts.get(s.id) ?? []).filter(
                p =>
                    p.seq > since &&
                    p.agent !== m.name &&
                    (mentionsOnly ? p.to.includes(m.name) : !p.channel || m.channels.includes(p.channel) || p.to.includes(m.name))
            );
        let found = hit();
        let timedOut = false;
        if (!found.length) {
            await new Promise<void>(resolve => {
                const done = () => {
                    clearTimeout(timer);
                    this.waiters.delete(check);
                    resolve();
                };
                const check = () => {
                    if (hit().length) done();
                };
                const timer = setTimeout(() => {
                    timedOut = true;
                    done();
                }, timeout);
                this.waiters.add(check);
            });
            found = hit();
        }
        const last = found.at(-1)?.seq ?? since;
        if (last > m.lastReadSeq) {
            m.lastReadSeq = last;
            this.save(s);
        }
        return { text: found.length ? found.map(p => postLine(p)).join('\n\n') : `(nothing after #${since})`, last, timedOut };
    }

    post(body: Record<string, unknown>): { post: Post } {
        const text = typeof body.text === 'string' ? body.text.trim() : '';
        if (!text) throw new SwarmError(400, 'empty', 'the post is empty');
        let s: SwarmState;
        let from: string;
        if (body.as === YOU) {
            s = this.forYou(body);
            from = YOU;
        } else {
            const c = this.caller(body.pane);
            s = c.s;
            from = c.m.name;
        }
        const channel = typeof body.channel === 'string' && body.channel.trim() ? body.channel.trim().replace(/^#/, '').toLowerCase() : undefined;
        if (channel && channel !== MAIN && !s.channels.some(c => c.name === channel && !c.archived)) {
            throw new SwarmError(404, 'no_channel', `no channel #${channel}; \`alma swarm channel create ${channel}\``);
        }
        return { post: this.append(s, from, text, { channel }) };
    }

    /** The board as text for an agent: what came after `since` (default: what it has not read), in its channels. */
    read(q: Record<string, unknown>): { text: string; last: number } {
        const { s, m } = this.caller(q.pane);
        const posts = this.posts.get(s.id) ?? [];
        const since = q.since !== undefined && q.since !== '' ? Number(q.since) : undefined;
        const mentions = q.mentions === true || q.mentions === '1' || q.mentions === 'true';
        let list = posts.filter(p => !p.channel || m.channels.includes(p.channel) || p.to.includes(m.name));
        list = since !== undefined && Number.isFinite(since) ? list.filter(p => p.seq > since) : list.slice(-40);
        if (mentions) list = list.filter(p => p.to.includes(m.name));
        const last = posts.at(-1)?.seq ?? 0;
        if (m.lastReadSeq < last) {
            m.lastReadSeq = last;
            this.save(s);
        }
        const head = `Swarm "${s.title}" — you are @${m.name}. ${this.statusLine(s)}`;
        return { text: [head, '', ...(list.length ? list.map(p => postLine(p)) : ['(nothing new)'])].join('\n'), last };
    }

    private statusLine(s: SwarmState): string {
        const states = this.states(s);
        const counts: Record<string, number> = {};
        for (const st of Object.values(states)) counts[st] = (counts[st] ?? 0) + 1;
        return Object.entries(counts)
            .map(([k, v]) => `${v} ${k}`)
            .join(', ');
    }

    status(q: Record<string, unknown>): { text: string } {
        const { s, m } = this.caller(q.pane);
        const states = this.states(s);
        const posts = this.posts.get(s.id) ?? [];
        const plan = this.plans.get(s.id);
        const rows = Object.values(s.members).map(x => {
            const n = posts.filter(p => p.agent === x.name).length;
            const tag = x.done ? 'done' : states[x.name];
            const piece = plan?.tasks?.[x.name] ? ` — ${plan.tasks[x.name]}` : '';
            // An archived channel is gone from the member's line too; its posts stay readable (Discord: T_KMO).
            const ch = liveChannels(s, x.channels)
                .filter(c => c !== MAIN)
                .map(c => '#' + c);
            return `@${x.name}${x.name === m.name ? ' (you)' : ''}: ${tag}, ${x.agent}${x.model ? ` ${x.model}` : ''}, ${n} posts${x.parent && x.parent !== COORDINATOR ? `, helper of @${x.parent}` : ''}${ch.length ? `, in ${ch.join(' ')}` : ''}${x.workdir ? `, works in ${x.workdir}` : ''}${piece}`;
        });
        const ch = s.channels.filter(c => !c.archived).map(c => `#${c.name}`);
        return {
            text: [
                `Swarm "${s.title}" (${s.id})${s.done ? ' — done' : ''}`,
                ...rows,
                `Channels: ${ch.join(' ')}`,
                `Board: ${posts.length} posts, last #${posts.at(-1)?.seq ?? 0}`,
            ].join('\n'),
        };
    }

    /** The coordinator kills anyone; a worker only its own helpers. The person kills anyone. */
    private mayManage(s: SwarmState, by: string, target: Member): boolean {
        if (by === COORDINATOR || by === YOU) return true;
        for (let cur: Member | undefined = target; cur?.parent; cur = s.members[cur.parent]) if (cur.parent === by) return true;
        return false;
    }

    async kill(body: Record<string, unknown>): Promise<{ killed: string[] }> {
        const { s, by } = this.actor(body);
        const name = String(body.name ?? '')
            .trim()
            .toLowerCase();
        const targets = Object.values(s.members).filter(m => !m.killed && (m.name === name || m.group === name));
        if (!targets.length) throw new SwarmError(404, 'no_member', `no live @${name}`);
        if (targets.some(t => t.role === 'coordinator')) throw new SwarmError(400, 'coordinator', 'the coordinator is not killed; close its chat instead');
        for (const t of targets) if (!this.mayManage(s, by, t)) throw new SwarmError(403, 'not_yours', `@${t.name} is not your helper`);
        const host = this.options.herdr();
        for (const t of targets) {
            t.killed = true;
            if (t.paneId && host) await this.closePane(host, t.paneId);
        }
        this.append(s, by, `Killed ${targets.map(t => t.name).join(', ')}.`, { kind: 'system' });
        return { killed: targets.map(t => t.name) };
    }

    /** Moves a live member to another model, keeping its conversation (`/model` in its chat). */
    async model(body: Record<string, unknown>): Promise<{ ok: true }> {
        const { s, by } = this.actor(body);
        const name = String(body.name ?? '')
            .trim()
            .toLowerCase();
        const model = String(body.model ?? '').trim();
        if (!model || !/^[\w./:@[\]-]+$/.test(model)) throw new SwarmError(400, 'bad_model', 'say which model: --model <name>');
        const t = s.members[name];
        if (!t || t.killed) throw new SwarmError(404, 'no_member', `no live @${name}`);
        if (t.name !== by && !this.mayManage(s, by, t)) throw new SwarmError(403, 'not_yours', `@${t.name} is not your helper`);
        if (t.agent === 'codex')
            throw new SwarmError(400, 'unsupported', 'Codex changes model only from its own /model menu; kill and add the member with --model instead');
        const states = this.states(s);
        if (states[name] === 'working') throw new SwarmError(409, 'busy', `@${name} is in the middle of a turn; try when it waits`);
        await this.host().start({ text: `/model ${model}`, pane: t.paneId });
        t.model = model;
        this.save(s);
        return { ok: true };
    }

    title(body: Record<string, unknown>): { title: string } {
        const { s, by } = this.actor(body);
        if (by !== COORDINATOR && by !== YOU) throw new SwarmError(403, 'coordinator_only', 'only the coordinator names the swarm');
        const t = String(body.title ?? '')
            .trim()
            .slice(0, 80);
        if (!t) throw new SwarmError(400, 'empty', 'the title is empty');
        s.title = t;
        this.save(s);
        return { title: t };
    }

    plan(body: Record<string, unknown>): { ok: true } {
        const { s, by } = this.actor(body);
        if (by !== COORDINATOR && by !== YOU) throw new SwarmError(403, 'coordinator_only', 'only the coordinator writes the plan');
        const raw = body.plan;
        const p = (typeof raw === 'string' ? JSON.parse(raw) : raw) as SwarmPlan;
        if (!p || typeof p !== 'object') throw new SwarmError(400, 'bad_plan', 'the plan is a JSON object {goal, tasks, threads}');
        const clean: SwarmPlan = {};
        if (p.goal && typeof p.goal === 'object')
            clean.goal = { title: String(p.goal.title ?? '').slice(0, 120) || undefined, line: String(p.goal.line ?? '').slice(0, 400) || undefined };
        if (p.tasks && typeof p.tasks === 'object')
            clean.tasks = Object.fromEntries(Object.entries(p.tasks).map(([k, v]) => [k.toLowerCase(), String(v).slice(0, 400)]));
        if (Array.isArray(p.threads))
            clean.threads = p.threads.slice(0, 12).map((t, i) => ({
                id: String(t?.id ?? `t${i + 1}`),
                title: String(t?.title ?? '').slice(0, 120),
                goal: String(t?.goal ?? '').slice(0, 400) || undefined,
                tasks: Array.isArray(t?.tasks) ? t.tasks.map(x => String(x).toLowerCase()) : [],
            }));
        this.writePlan(s, clean);
        if (clean.goal?.title && s.title === 'Swarm') {
            s.title = clean.goal.title.slice(0, 80);
            this.save(s);
        }
        return { ok: true };
    }

    private writePlan(s: SwarmState, p: SwarmPlan): void {
        this.plans.set(s.id, p);
        fs.mkdirSync(this.dirOf(s.id), { recursive: true });
        fs.writeFileSync(path.join(this.dirOf(s.id), 'plan.json'), JSON.stringify(p, null, 2));
        this.save(s);
    }

    channel(body: Record<string, unknown>): { channels: Channel[]; yours: string[] } {
        const { s, by } = this.actor(body);
        const op = String(body.op ?? 'list');
        const name = String(body.name ?? '')
            .trim()
            .replace(/^#/, '')
            .toLowerCase();
        const me = s.members[by];
        const need = () => {
            if (!/^[a-z][a-z0-9_-]{0,23}$/.test(name)) throw new SwarmError(400, 'bad_name', 'a channel name is lowercase letters, digits, - and _');
        };
        switch (op) {
            case 'list':
                break;
            case 'create':
                need();
                if (!s.channels.some(c => c.name === name)) s.channels.push({ name, createdBy: by });
                else s.channels.find(c => c.name === name)!.archived = false;
                if (me && !me.channels.includes(name)) me.channels.push(name);
                for (const who of Array.isArray(body.members) ? body.members : []) {
                    const m = s.members[String(who).toLowerCase()];
                    if (m && !m.channels.includes(name)) m.channels.push(name);
                }
                break;
            case 'subscribe':
            case 'unsubscribe': {
                need();
                if (name === MAIN) throw new SwarmError(400, 'main', 'everyone is always in #main');
                const who = typeof body.member === 'string' && body.member ? s.members[body.member.toLowerCase()] : me;
                if (!who) throw new SwarmError(404, 'no_member', 'no such member');
                if (!s.channels.some(c => c.name === name && !c.archived)) throw new SwarmError(404, 'no_channel', `no channel #${name}`);
                if (op === 'subscribe' && !who.channels.includes(name)) who.channels.push(name);
                if (op === 'unsubscribe') who.channels = who.channels.filter(c => c !== name);
                break;
            }
            case 'archive': {
                need();
                if (name === MAIN) throw new SwarmError(400, 'main', '#main stays');
                const c = s.channels.find(x => x.name === name);
                if (!c) throw new SwarmError(404, 'no_channel', `no channel #${name}`);
                c.archived = true;
                break;
            }
            default:
                throw new SwarmError(400, 'bad_op', 'channel ops: list, create, subscribe, unsubscribe, archive');
        }
        if (op !== 'list') this.save(s);
        return { channels: s.channels, yours: me ? liveChannels(s, me.channels) : [MAIN] };
    }

    /** The person ends a swarm from the panel: it is marked done; its chats stay open. */
    end(body: Record<string, unknown>): { ok: true } {
        const s = this.forYou(body);
        if (!s.done) this.append(s, YOU, '[done] Ended from the swarm panel.', { kind: 'system' });
        if (!s.done) {
            const last = this.posts.get(s.id)?.at(-1);
            s.done = { seq: last?.seq ?? 0, at: new Date(this.now()).toISOString(), summary: 'Ended from the swarm panel.' };
            this.save(s);
        }
        return { ok: true };
    }

    private actor(body: Record<string, unknown>): { s: SwarmState; by: string } {
        if (body.as === YOU) return { s: this.forYou(body), by: YOU };
        const c = this.caller(body.pane);
        return { s: c.s, by: c.m.name };
    }

    // ── For the apps ───────────────────────────────────────────────

    list(): {
        swarms: { id: string; title: string; done: boolean; updatedAt: string; panes: string[]; coordinatorPane: string; counts: Record<string, number> }[];
    } {
        const panes = this.panes();
        return {
            swarms: [...this.swarms.values()]
                .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
                .slice(0, 50)
                .map(s => {
                    const states = this.states(s, panes);
                    return {
                        id: s.id,
                        title: s.title,
                        done: !!s.done,
                        updatedAt: s.updatedAt,
                        panes: Object.values(s.members)
                            .filter(m => !m.killed && m.paneId)
                            .map(m => m.paneId),
                        coordinatorPane: s.members[COORDINATOR]?.paneId ?? '',
                        counts: this.counts(s, states),
                    };
                }),
        };
    }

    private counts(s: SwarmState, states: Record<string, MemberState>): Record<string, number> {
        const c = { members: 0, working: 0, waiting: 0, blocked: 0, starting: 0, stopped: 0, done: 0, workers: 0 };
        for (const m of Object.values(s.members)) {
            if (m.killed) continue;
            c.members++;
            if (m.role === 'worker') c.workers++;
            if (m.role === 'worker' && m.done) c.done++;
            const st = states[m.name];
            if (st in c) (c as Record<string, number>)[st]++;
        }
        return c;
    }

    /**
     * Everything the panel draws, for a swarm id or any member's pane:
     * members with their live state, the board's tail, the @mention graph,
     * the plan. `etag` unchanged → `{ unchanged: true }`.
     */
    snapshot(q: Record<string, unknown>): Record<string, unknown> {
        let s: SwarmState | undefined;
        if (typeof q.id === 'string' && q.id) s = this.swarms.get(q.id);
        else if (typeof q.pane === 'string' && q.pane) s = this.memberOf(q.pane)?.s;
        if (!s) return { swarm: null };
        const panes = this.panes();
        const states = this.states(s, panes);
        const posts = this.posts.get(s.id) ?? [];
        const etag = `${s.updatedAt}|${posts.at(-1)?.seq ?? 0}|${Object.entries(states)
            .map(([k, v]) => `${k}:${v}:${panes?.get(s!.members[k].paneId)?.turn_title ?? ''}`)
            .join(',')}`;
        if (q.etag === etag) return { unchanged: true, etag };
        const me = typeof q.pane === 'string' ? Object.values(s.members).find(m => m.paneId === q.pane)?.name : undefined;
        const tail = posts.slice(-SNAPSHOT_POSTS);
        const members = Object.values(s.members).map(m => {
            const pane = m.paneId ? panes?.get(m.paneId) : undefined;
            const mine = posts.filter(p => p.agent === m.name);
            const briefPost = m.brief ? posts.find(p => p.seq === m.brief) : undefined;
            return {
                name: m.name,
                role: m.role,
                pane: m.paneId,
                tab: pane?.tab_id ?? null,
                agent: m.agent,
                model: m.model ?? null,
                parent: m.parent ?? null,
                group: m.group ?? null,
                state: states[m.name],
                done: !!m.done,
                posts: mine.length,
                lastPostAt: mine.at(-1)?.time ?? null,
                activity: (pane?.turn_title || pane?.terminal_title_stripped || '').slice(0, 200) || null,
                unread: pendingFor(m, posts).length,
                brief: briefPost ? briefPost.text.replace(/^@\S+\s*/, '') : null,
                channels: liveChannels(s!, m.channels),
                workdir: m.workdir ?? null,
                joinedAt: m.joinedAt,
            };
        });
        return {
            etag,
            me: me ?? null,
            swarm: {
                id: s.id,
                title: s.title,
                createdAt: s.createdAt,
                updatedAt: s.updatedAt,
                workspaceId: s.workspaceId,
                done: s.done ?? null,
                counts: this.counts(s, states),
                stalls: s.monitor.alerts,
            },
            members,
            posts: tail.map(p => ({ ...p, refs: parseRefs(p.text) })),
            total: posts.length,
            edges: edges(posts),
            channels: s.channels,
            plan: this.plans.get(s.id) ?? null,
        };
    }
}

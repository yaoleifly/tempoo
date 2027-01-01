/**
 * POST /api/herdr/launch: a new chat's first message, from the phone, made
 * here from start to end. The phone used to drive it one call at a time
 * (tab.create, agent.start until the shell is up, agent.prompt until the
 * agent takes it), so a phone that went to its Home Screen, or lost its
 * link, in the seconds Claude takes to start left a tab with no agent, or
 * an agent that never got the message, and a page that said it failed.
 * Now the phone asks once, under an id of its own; the computer runs the
 * steps whatever happens to the phone, and the same id asked again is
 * answered with how the run is going, or how it ended. Steps go out as
 * worktree_progress under that id, as a worktree's do.
 *
 * The steps are the phone's (AgentsModel.newAgentTabAndPrompt), each the
 * call POST /api/herdr/rpc makes. Mirrors server-go/internal/herdr/launch.go.
 */
import { dialogShows, inputBoxShows } from '../../shared/lib/herdr/prompt';
import { cleanThreadGroup, type HerdrThreadGroup } from './groups';
import { applyPermissionMode, parsePermissionMode, supportsPermissionMode, writePiPermissionMode, type HerdrPermissionMode } from './permission-mode';
import { firstPaneId, withSkipPermissions } from './task';

/** The launch's prompt_error when the agent asks something before it takes a message (inputBox). */
export const AGENT_ASKS_FIRST = 'Antigravity asks something before it starts. Answer it, then send your message.';

export const LAUNCH_AGENTS = ['claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy'];

export interface LaunchCallError {
    code: string;
    message: string;
}

export interface LaunchDeps {
    /** One call as POST /api/herdr/rpc makes it. */
    call(method: string, params: Record<string, unknown>): Promise<{ result?: unknown; error?: LaunchCallError }>;
    notify(msg: Record<string, unknown>): void;
    sleep(ms: number): Promise<void>;
    randHex(): string;
    now(): number;
    /** How long a POST waits before answering "running": under the phone's 30 s timeout. */
    waitMs?: number;
    /** The phone's promptSettle. */
    settleMs?: number;
    /** How long a just-started agy has to draw its input box. */
    boxWaitMs?: number;
    /** Optional callback to assign the newly created tab to a thread group. */
    setTabGroup?(tabId: string, group: HerdrThreadGroup): void;
    /** Settings → General's global skipPermissions default. */
    skipPermissions?(): boolean;
}
export interface LaunchRequest {
    id: string;
    workspace: string;
    cwd?: string;
    worktree: boolean;
    agent?: string;
    agentName?: string;
    args: string[];
    permissionMode?: HerdrPermissionMode;
    prompt: string;
    group?: HerdrThreadGroup;
}
export type LaunchAnswer =
    | { state: 'running' }
    | { state: 'failed'; error: LaunchCallError }
    | { state: 'done'; pane_id?: string; prompt_error?: string; typed?: boolean };

interface Run {
    done: Promise<void>;
    at?: number;
    answer: LaunchAnswer;
}

const KEEP_MS = 12 * 60 * 60_000;

/** The body read as launch.go reads it: a string for an error. */
export function launchRequest(body: unknown): LaunchRequest | string {
    const b = (body && typeof body === 'object' && !Array.isArray(body) ? body : {}) as Record<string, unknown>;
    const str = (v: unknown) => (typeof v === 'string' ? v.trim() : '');
    const id = str(b.id);
    const workspace = str(b.workspace_id);
    if (!id || [...id].length > 64 || !workspace) return 'expected {id, workspace_id, prompt}';
    const agent = str(b.agent);
    if (agent && !LAUNCH_AGENTS.includes(agent)) return 'agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy';
    let permissionMode: HerdrPermissionMode | undefined;
    if (b.permission_mode !== undefined && b.permission_mode !== null) {
        permissionMode = parsePermissionMode(b.permission_mode);
        if (!permissionMode) return 'permission_mode must be ask or bypass';
    }
    const group = cleanThreadGroup(b.group) ?? undefined;
    return {
        id,
        workspace,
        cwd: str(b.cwd) || undefined,
        worktree: b.worktree === true,
        agent: agent || undefined,
        agentName: str(b.agent_name) || agent || undefined,
        args: Array.isArray(b.args) ? b.args.filter((a): a is string => typeof a === 'string') : [],
        ...(permissionMode ? { permissionMode } : {}),
        prompt: typeof b.prompt === 'string' ? b.prompt : '',
        ...(group ? { group } : {}),
    };
}

export class HerdrLaunches {
    private runs = new Map<string, Run>();

    constructor(private deps: LaunchDeps) {}

    /** Starts the run under req.id, or finds it; waits a while for its end. */
    async ask(req: LaunchRequest): Promise<LaunchAnswer> {
        const now = this.deps.now();
        for (const [k, r] of this.runs) if (r.at !== undefined && now - r.at > KEEP_MS) this.runs.delete(k);
        let run = this.runs.get(req.id);
        if (!run) {
            const r: Run = { answer: { state: 'running' }, done: Promise.resolve() };
            r.done = this.steps(req)
                .catch((err): LaunchAnswer => ({ state: 'failed', error: { code: 'herdr_unavailable', message: String(err) } }))
                .then(answer => {
                    r.answer = answer;
                    r.at = this.deps.now();
                });
            this.runs.set(req.id, r);
            run = r;
        }
        let timer: ReturnType<typeof setTimeout> | undefined;
        await Promise.race([run.done, new Promise<void>(resolve => (timer = setTimeout(resolve, this.deps.waitMs ?? 20_000)))]);
        clearTimeout(timer);
        return run.answer;
    }

    private async steps(req: LaunchRequest): Promise<LaunchAnswer> {
        const say = (step: string, detail = '') => this.deps.notify({ type: 'worktree_progress', id: req.id, step, detail });
        const params: Record<string, unknown> = { workspace_id: req.workspace, focus: false };
        if (req.cwd) params.cwd = req.cwd;
        if (req.worktree) params.worktree = { progress: req.id };
        else say('open');
        const made = await this.deps.call('tab.create', params);
        if (made.error) return { state: 'failed', error: made.error };
        const pane = firstPaneId(made.result);
        if (!pane) return { state: 'done' };
        if (req.group && this.deps.setTabGroup) {
            const tabId = firstTabId(made.result);
            if (tabId) this.deps.setTabGroup(tabId, req.group);
        }
        let target = pane;
        let promptError: string | undefined;
        let typed = false;
        if (req.agent) {
            say('agent', req.agentName ?? req.agent);
            let args = req.args;
            if (req.permissionMode) args = applyPermissionMode(req.agent, args, req.permissionMode);
            else if (this.deps.skipPermissions?.()) args = withSkipPermissions(req.agent, args) ?? [];
            if (req.agent === 'pi' && req.permissionMode) writePiPermissionMode(pane, req.permissionMode);
            const started = await this.start(pane, req.agent, args, req.permissionMode);
            if (started.failed) promptError = started.failed;
            else if (started.name) target = started.name;
        }
        if (!promptError && req.prompt) {
            say('send');
            if (req.agent === 'agy' && (await this.inputBox(pane))) {
                promptError = AGENT_ASKS_FIRST;
            } else {
                const sent = await this.prompt(pane, target, req.prompt);
                promptError = sent.failed;
                typed = sent.typed;
            }
        }
        return promptError ? { state: 'done', pane_id: pane, prompt_error: promptError, typed } : { state: 'done', pane_id: pane };
    }

    /** The phone's startAndWait(fallbackOnTimeout: false). */
    private async start(pane: string, agent: string, args: string[], permMode?: HerdrPermissionMode): Promise<{ name?: string; failed?: string }> {
        const name = `${agent}-${this.deps.randHex()}`;
        const params: Record<string, unknown> = { name, kind: agent, pane_id: pane };
        if (args.length) params.args = args;
        if (permMode && supportsPermissionMode(agent)) params.permission_mode = permMode;
        let last: LaunchCallError | undefined;
        for (let attempt = 0; attempt < 60; attempt++) {
            const out = await this.deps.call('agent.start', params);
            if (!out.error) return { name };
            const e = out.error;
            const shellNotReady = e.message.includes('not an available shell');
            if (shellNotReady && attempt < 59) {
                last = e;
                await this.deps.sleep(500);
                continue;
            }
            if (lacksMethod(e) || (shellNotReady && !e.message.includes('the shell asks'))) {
                last = e;
                break;
            }
            return { failed: e.message };
        }
        if (!last) return {};
        if (lacksMethod(last)) {
            // Without agent.start nobody can tell when the agent is up: the
            // tab opens with the message left to send.
            await this.deps.call('pane.send_text', { pane_id: pane, text: commandLine(agent, args) });
            await this.deps.call('pane.send_keys', { pane_id: pane, keys: ['enter'] });
        }
        return { failed: last.message };
    }

    /**
     * Waits for agy's input box in the pane. agy drops what is typed before
     * its TUI is up, and nothing else holds the message back until then:
     * herdr counts agy as started once the process runs, and agent.prompt's
     * wait for quiet output counts from the shell's start, so in a shell open
     * a while it doesn't wait at all (Discord: Cerk). No box by the end of
     * the wait: the message goes anyway.
     *
     * True when a dialog stands in the box's place on two reads in a row
     * (agy's "Do you trust the contents of this project?" in a folder new to
     * it): the message is held, since herdr-core refuses it while agy waits
     * ("t30 is blocked (permission)") and typed in it would answer the
     * question (Discord: HuanCheng Bai).
     */
    private async inputBox(pane: string): Promise<boolean> {
        const deadline = this.deps.now() + (this.deps.boxWaitMs ?? 15_000);
        let seen = 0;
        while (this.deps.now() < deadline) {
            const out = await this.deps.call('pane.read', { pane_id: pane, source: 'visible', format: 'text' });
            const text = (out.result as { read?: { text?: string } } | undefined)?.read?.text;
            if (!out.error && typeof text === 'string') {
                if (inputBoxShows(text)) return false;
                if (dialogShows(text)) {
                    if (++seen >= 2) return true;
                } else {
                    seen = 0;
                }
            }
            await this.deps.sleep(150);
        }
        return false;
    }

    /** The phone's promptStarted; typed: in the agent's box, Enter maybe not. */
    private async prompt(pane: string, target: string, text: string): Promise<{ failed?: string; typed: boolean }> {
        const deadline = this.deps.now() + (this.deps.settleMs ?? 30_000);
        for (;;) {
            const out = await this.deps.call('agent.prompt', { target, text });
            if (!out.error) return { typed: false };
            const e = out.error;
            const warming = e.code === 'agent_not_ready' || ((e.code === 'unavailable' || !e.code) && e.message.includes('still starting'));
            if (warming && this.deps.now() < deadline) {
                await this.deps.sleep(500);
                continue;
            }
            if (warming || /not an active named agent|unknown variant/.test(e.message)) {
                const pasted = await this.deps.call('pane.send_text', { pane_id: pane, text: `\x1b[200~${text}\x1b[201~` });
                if (pasted.error) return { failed: pasted.error.message, typed: false };
                await this.deps.sleep(150);
                const entered = await this.deps.call('pane.send_keys', { pane_id: pane, keys: ['enter'] });
                if (entered.error) return { failed: entered.error.message, typed: true };
                return { typed: false };
            }
            return { failed: e.message, typed: false };
        }
    }
}

function lacksMethod(e: LaunchCallError): boolean {
    return e.message.includes('unknown variant') || e.message.includes('not available from the phone');
}

function firstTabId(v: unknown): string | undefined {
    if (!v || typeof v !== 'object') return undefined;
    if (Array.isArray(v)) {
        for (const item of v) {
            const id = firstTabId(item);
            if (id) return id;
        }
        return undefined;
    }
    const rec = v as Record<string, unknown>;
    if (typeof rec.tab_id === 'string' && rec.tab_id) return rec.tab_id;
    for (const val of Object.values(rec)) {
        const id = firstTabId(val);
        if (id) return id;
    }
    return undefined;
}

/** The agent's command as typed into its shell (task.go commandLine). */
export function commandLine(agent: string, args: string[]): string {
    return [agent, ...args.map(a => (/^[\w./:=@-]+$/.test(a) ? a : `'${a.replace(/'/g, `'\\''`)}'`))].join(' ');
}

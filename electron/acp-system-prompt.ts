/**
 * Alma's system prompt, handed to an ACP agent the way the agent takes one.
 *
 * acp-ai-provider has no system prompt to give an ACP agent: it pastes it into
 * the first prompt of a session as user text ("System: …"). The agent then
 * answers with Alma's instructions quoted to it by the "user", later turns
 * never see a changed prompt (X: @Xezn_w), and the agent files the session
 * under that text: Codex titles every session Alma starts from its first
 * message, so the user's Codex app filled up with sessions named "Alma persona
 * and behavior rules", and Claude Code lists each one by it (X: @yuhaijun).
 *
 * The ways an agent takes a client's system prompt, appended to its own
 * (systemPromptChannel reads which from initialize's answer):
 *
 *   - 'acp': ACP's `systemPrompt: { mode: 'append', content: [text] }` on
 *     session/new, session/load and session/resume, offered as
 *     `agentCapabilities.sessionCapabilities.systemPrompt` (codex-acp, which
 *     makes it the thread's developer instructions, and Zed's
 *     claude-agent-acp);
 *   - 'agy': `_meta.antigravity.systemPrompt.append` on session/new and
 *     session/resume (`agy acp`, offered as
 *     `agentCapabilities._meta.antigravity.systemPrompt.append: true`);
 *   - 'claude': `_meta.systemPrompt.append` on session/new and session/resume
 *     (acp-extension-claude, which offers nothing: known by its agentInfo
 *     name). A resume of a session it holds open keeps that session as it is,
 *     so a changed prompt reaches it only in a session it opens again.
 *
 * For an agent that takes one:
 *
 *   - doStream takes the leading system messages out of the prompt, so no
 *     "System:" block goes out, and puts them in the session config, so a
 *     session/new carries them;
 *   - before each session/prompt, a session that holds another prompt (or
 *     none) gets the current one through session/resume with the same cwd and
 *     mcpServers. Codex reloads the thread for new instructions, so a changed
 *     prompt goes again only after RESEND_INTERVAL_MS (Alma's system prompt is
 *     the cache-stable part: per-turn context rides on the user message, which
 *     the agent gets every turn). agy reads the whole conversation again after
 *     one, so an open agy session keeps the prompt it has (GitHub #670,
 *     postmortem 727).
 *
 * An agent that takes none keeps the provider's inline "System:" text; so
 * does a session that holds none and could not be given one.
 */

export const RESEND_INTERVAL_MS = 15 * 60_000;

const STATE = Symbol.for('alma.acpSystemPromptAppend');
const PATCHED = Symbol.for('alma.acpSystemPromptAppend.connection');

type Rec = Record<string, unknown>;

/**
 * session/new's `_meta` for a Codex session kept in memory only, without a
 * record under ~/.codex/sessions. codex-acp offers it since 2.17
 * (sessionCapabilities._meta.ephemeral); an older one saves the session.
 */
export const CODEX_EPHEMERAL_META = { codex: { ephemeral: true } };

/** How the agent takes a client's system prompt (see above). */
export type SystemPromptChannel = 'acp' | 'agy' | 'claude';

interface PromptMessage {
    role?: string;
    content?: unknown;
}

interface AcpConnectionLike {
    initialize?: (params: unknown) => Promise<unknown>;
    newSession?: (params: Rec) => Promise<unknown>;
    unstable_resumeSession?: (params: Rec) => Promise<unknown>;
    setSessionConfigOption?: (params: Rec) => Promise<unknown>;
    extMethod?: (method: string, params: Rec) => Promise<unknown>;
    prompt?: (params: { sessionId?: string | null; prompt?: unknown[]; [key: string]: unknown }) => Promise<unknown>;
}

interface AcpModelLike {
    doStream: (options: { prompt?: unknown; [key: string]: unknown }) => Promise<unknown>;
    connectClient?: () => Promise<void>;
    connection?: AcpConnectionLike | null;
    config?: { session?: Rec };
    sessionId?: string | null;
    sessionResponse?: unknown;
    isFreshSession?: boolean;
    currentModelId?: string | null;
    currentModeId?: string | null;
    modelId?: string;
    modeId?: string;
    startSession?: () => Promise<void>;
}

interface SessionState {
    /** session/new's cwd, mcpServers, additionalDirectories, _meta and systemPrompt: a resume names them again. */
    params: Rec;
    applied?: { text: string; at: number };
    overrides: Map<string, Rec>;
}

export interface AcpPendingNotice {
    id: string;
    text: string;
}

export const ACP_BACKGROUND_NOTICE_PREFIX = '[Background update posted in this thread while idle — not typed by the user]';

const ACP_THREAD_NOTICE_PREFIX = '[Thread notice — posted by an outside process with `alma thread notify`, not typed by the user]';

interface State {
    /** How initialize said the agent takes it (null: none, or not seen). */
    channel: SystemPromptChannel | null;
    canResume: boolean;
    canClose: boolean;
    codexAgent: boolean;
    /** Codex can keep a session in memory only. */
    canEphemeral: boolean;
    /** The system prompt of the doStream about to call prompt(). */
    pending: string | null;
    /** Out-of-band notices (e.g. pn-* completion reports) to inject on reused sessions only. */
    pendingNotices: AcpPendingNotice[];
    /** Per-session set of notice IDs already delivered (via fresh replay or reused injection). */
    deliveredNotices: Map<string, Set<string>>;
    sessions: Map<string, SessionState>;
    /** Sessions that have had a prompt (the provider's inline "System:" goes with the first only). */
    prompted: Set<string>;
    now: () => number;
    resendIntervalMs: number;
    log: (message: string) => void;
}

export interface AcpSystemPromptOptions {
    now?: () => number;
    resendIntervalMs?: number;
    log?: (message: string) => void;
}

const isRec = (v: unknown): v is Rec => typeof v === 'object' && v !== null && !Array.isArray(v);

/** initialize's answer offers `_meta.antigravity.systemPrompt.append`. */
export function agentTakesSystemPromptAppend(initResult: unknown): boolean {
    const caps = isRec(initResult) ? initResult.agentCapabilities : undefined;
    const meta = isRec(caps) ? caps._meta : undefined;
    const ag = isRec(meta) ? meta.antigravity : undefined;
    const sp = isRec(ag) ? ag.systemPrompt : undefined;
    return isRec(sp) && sp.append === true;
}

/** The agents that read `_meta.systemPrompt.append` without offering it. */
const CLAUDE_META_AGENTS = new Set(['acp-extension-claude', '@zed-industries/claude-code-acp', 'claude-code-acp']);

/** How the agent takes a client's system prompt, from initialize's answer; null when it takes none. */
export function systemPromptChannel(initResult: unknown): SystemPromptChannel | null {
    const caps = isRec(initResult) ? initResult.agentCapabilities : undefined;
    const sc = isRec(caps) ? caps.sessionCapabilities : undefined;
    if (isRec(sc) && isRec(sc.systemPrompt)) return 'acp';
    if (agentTakesSystemPromptAppend(initResult)) return 'agy';
    const info = isRec(initResult) ? initResult.agentInfo : undefined;
    const name = isRec(info) && typeof info.name === 'string' ? info.name : '';
    return CLAUDE_META_AGENTS.has(name) ? 'claude' : null;
}

function agentCanResume(initResult: unknown): boolean {
    const caps = isRec(initResult) ? initResult.agentCapabilities : undefined;
    const sc = isRec(caps) ? caps.sessionCapabilities : undefined;
    return isRec(sc) && isRec(sc.resume);
}

/** `_meta` with `antigravity.systemPrompt.append` set to text, its other keys kept. */
export function withSystemPromptAppend(meta: unknown, text: string): Rec {
    const base = isRec(meta) ? meta : {};
    const ag = isRec(base.antigravity) ? base.antigravity : {};
    return { ...base, antigravity: { ...ag, systemPrompt: { append: text } } };
}

/** Session params (a copy) carrying text the channel's way, their other keys kept. */
export function withSystemPrompt(params: Rec | undefined, channel: SystemPromptChannel, text: string): Rec {
    const base = params ?? {};
    switch (channel) {
        case 'acp':
            return { ...base, systemPrompt: { mode: 'append', content: [{ type: 'text', text }] } };
        case 'agy':
            return { ...base, _meta: withSystemPromptAppend(base._meta, text) };
        case 'claude':
            return { ...base, _meta: { ...(isRec(base._meta) ? base._meta : {}), systemPrompt: { append: text } } };
    }
}

/** The system prompt session params carry the channel's way. */
function systemPromptOf(params: Rec | undefined, channel: SystemPromptChannel | null): string | undefined {
    if (!params || !channel) return undefined;
    if (channel === 'acp') {
        const sp = params.systemPrompt;
        const content = isRec(sp) && Array.isArray(sp.content) ? sp.content : undefined;
        const texts = content?.map(b => (isRec(b) && typeof b.text === 'string' ? b.text : '')).filter(Boolean);
        return texts?.length ? texts.join('\n\n') : undefined;
    }
    const meta = params._meta;
    const sp =
        channel === 'agy' ? (isRec(meta) && isRec(meta.antigravity) ? meta.antigravity.systemPrompt : undefined) : isRec(meta) ? meta.systemPrompt : undefined;
    return isRec(sp) && typeof sp.append === 'string' ? sp.append : undefined;
}

/**
 * The system prompt (the leading system messages, joined) and the prompt
 * without it. A system message further down (a legacy thread's) stays.
 */
export function splitLeadingSystem<T extends PromptMessage>(prompt: readonly T[]): { system: string; rest: T[] } {
    let i = 0;
    const parts: string[] = [];
    while (i < prompt.length && prompt[i]?.role === 'system' && typeof prompt[i].content === 'string') {
        const text = (prompt[i].content as string).trim();
        if (text) parts.push(text);
        i++;
    }
    return { system: parts.join('\n\n'), rest: prompt.slice(i) };
}

function stateOf(model: unknown): State | undefined {
    return (model as { [STATE]?: State } | null)?.[STATE];
}

function patchConnection(connection: AcpConnectionLike, state: State): void {
    const c = connection as AcpConnectionLike & { [PATCHED]?: boolean };
    if (c[PATCHED]) return;
    c[PATCHED] = true;
    if (typeof c.initialize === 'function') {
        const initialize = c.initialize.bind(c);
        c.initialize = async params => {
            const result = await initialize(params);
            state.channel = systemPromptChannel(result);
            state.canResume = agentCanResume(result);
            const caps = isRec(result) && isRec(result.agentCapabilities) ? result.agentCapabilities : undefined;
            const sc = isRec(caps?.sessionCapabilities) ? caps.sessionCapabilities : undefined;
            state.canClose = isRec(sc?.close);
            state.canEphemeral = isRec(sc?._meta) && isRec(sc._meta.ephemeral);
            const name = isRec(result) && isRec(result.agentInfo) ? result.agentInfo.name : undefined;
            state.codexAgent = typeof name === 'string' && ['@agentclientprotocol/codex-acp', '@zed-industries/codex-acp', 'codex-acp'].includes(name);
            return result;
        };
    }
    if (typeof c.newSession === 'function') {
        const newSession = c.newSession.bind(c);
        c.newSession = async params => {
            const result = await newSession(params);
            const sessionId = isRec(result) ? result.sessionId : undefined;
            if (typeof sessionId === 'string') {
                const { cwd, mcpServers, additionalDirectories, _meta, systemPrompt } = params ?? {};
                const text = systemPromptOf(params, state.channel);
                state.sessions.set(sessionId, {
                    overrides: new Map(),
                    params: {
                        cwd,
                        mcpServers,
                        ...(additionalDirectories ? { additionalDirectories } : {}),
                        ...(_meta ? { _meta } : {}),
                        ...(systemPrompt ? { systemPrompt } : {}),
                    },
                    ...(text ? { applied: { text, at: state.now() } } : {}),
                });
            }
            // Codex's legacy models use "model[effort]" ids; Alma's model
            // config option uses the base id. Keep the provider's bookkeeping
            // aligned with that option, avoiding an invalid legacy set_model.
            if (state.codexAgent && isRec(result) && isRec(result.models) && Array.isArray(result.configOptions)) {
                const model = result.configOptions.find(o => isRec(o) && (o.category === 'model' || o.id === 'model'));
                if (isRec(model) && typeof model.currentValue === 'string') {
                    return { ...result, models: { ...result.models, currentModelId: model.currentValue } };
                }
            }
            return result;
        };
    }
    if (typeof c.setSessionConfigOption === 'function') {
        const set = c.setSessionConfigOption.bind(c);
        c.setSessionConfigOption = async params => {
            const result = await set(params);
            const session = typeof params.sessionId === 'string' ? state.sessions.get(params.sessionId) : undefined;
            if (session && typeof params.configId === 'string' && 'value' in params) {
                session.overrides.set(params.configId, {
                    configId: params.configId,
                    value: params.value,
                    ...(typeof params.value === 'boolean' ? { type: 'boolean' } : {}),
                });
            }
            return result;
        };
    }
    if (typeof c.prompt === 'function') {
        const prompt = c.prompt.bind(c);
        c.prompt = params => {
            // Taken now: the provider calls prompt() inside its doStream.
            const text = state.pending;
            state.pending = null;
            const notices = state.pendingNotices;
            state.pendingNotices = [];
            const sessionId = params?.sessionId;
            if (typeof sessionId !== 'string') return prompt(params);
            const first = !state.prompted.has(sessionId);
            state.prompted.add(sessionId);
            const extraBlocks: Array<{ type: 'text'; text: string }> = [];
            if (notices.length > 0) {
                let seen = state.deliveredNotices.get(sessionId);
                if (first || !seen) {
                    seen = new Set();
                    state.deliveredNotices.set(sessionId, seen);
                }
                if (first) {
                    // Fresh session replays full history (which already includes these notices).
                    for (const n of notices) if (n.id) seen.add(n.id);
                } else {
                    for (const n of notices) {
                        if (!n.text) continue;
                        if (n.id && seen.has(n.id)) continue;
                        if (n.id) seen.add(n.id);
                        extraBlocks.push({ type: 'text', text: n.text });
                    }
                }
            }
            const withNotices = extraBlocks.length > 0 ? { ...params, prompt: [...extraBlocks, ...(params.prompt ?? [])] } : params;
            if (!text) return prompt(withNotices);
            // Not handed over: the first prompt carries it inline, as the provider's does.
            return ensureApplied(c, state, sessionId, text).then(held =>
                prompt(held || !first ? withNotices : { ...withNotices, prompt: [{ type: 'text', text: `System: ${text} ` }, ...(withNotices.prompt ?? [])] })
            );
        };
    }
}

/** A warm Codex session has no rollout yet, so resume cannot add its first
 * developer instructions. Replace only an unused, locally created session,
 * retaining its explicit options and the provider's normal model-pin hook. */
async function replaceUnpromptedCodexSession(model: AcpModelLike, state: State, text: string): Promise<void> {
    const id = model.sessionId;
    const session = id ? state.sessions.get(id) : undefined;
    if (
        !state.codexAgent ||
        state.channel !== 'acp' ||
        !id ||
        !session ||
        !model.isFreshSession ||
        state.prompted.has(id) ||
        !model.startSession ||
        !model.config
    )
        return;
    if (session.applied?.text === text) return;
    const old = {
        response: model.sessionResponse,
        currentModel: model.currentModelId,
        currentMode: model.currentModeId,
        modelId: model.modelId,
        modeId: model.modeId,
    };
    const initial = Array.isArray(model.config.session?.configOptions) ? model.config.session.configOptions : [];
    if (session.overrides.size) {
        const options = new Map(
            initial
                .filter(isRec)
                .filter(o => typeof o.configId === 'string')
                .map(o => [o.configId, o])
        );
        for (const [key, option] of session.overrides) options.set(key, option);
        model.config.session = { ...model.config.session, configOptions: [...options.values()] };
    }
    model.sessionId = null;
    model.sessionResponse = null;
    model.modelId = old.modelId || old.currentModel || undefined;
    model.modeId = old.modeId || old.currentMode || undefined;
    try {
        await model.startSession();
        if (!model.sessionId || model.sessionId === id) throw new Error('Codex did not create a new session for the system prompt');
    } catch (error) {
        const failed = model.sessionId;
        model.sessionId = id;
        model.sessionResponse = old.response;
        model.currentModelId = old.currentModel;
        model.currentModeId = old.currentMode;
        model.isFreshSession = true;
        if (failed && failed !== id) {
            state.sessions.delete(failed);
            await closeUnusedCodexSession(model.connection, state, failed);
        }
        throw error;
    } finally {
        model.modelId = old.modelId;
        model.modeId = old.modeId;
    }
    state.sessions.delete(id);
    await closeUnusedCodexSession(model.connection, state, id);
}

async function closeUnusedCodexSession(connection: AcpConnectionLike | null | undefined, state: State, id: string): Promise<void> {
    if (state.canClose && connection?.extMethod) {
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
            await Promise.race([
                connection.extMethod('session/close', { sessionId: id }),
                new Promise((_, reject) => {
                    timer = setTimeout(() => reject(new Error('Closing unused session timed out')), 3000);
                }),
            ]);
        } catch (error) {
            state.log(`[ACP] Could not close unused Codex session: ${error instanceof Error ? error.message : String(error)}`);
        } finally {
            clearTimeout(timer);
        }
    }
}

/** session/new's params asked for a session kept in memory only. */
function isEphemeral(params: Rec): boolean {
    const codex = isRec(params._meta) ? params._meta.codex : undefined;
    return isRec(codex) && codex.ephemeral === true;
}

/** The session holds a system prompt (true), sending the current one when it should. */
async function ensureApplied(connection: AcpConnectionLike, state: State, sessionId: string, text: string): Promise<boolean> {
    const session = state.sessions.get(sessionId);
    const channel = state.channel;
    if (!session || !channel) return false;
    const applied = session.applied;
    if (applied?.text === text) return true;
    // A change waits out the interval, or for agy's next session (see above).
    if (applied && (channel === 'agy' || state.now() - applied.at < state.resendIntervalMs)) return true;
    // acp-extension-claude keeps a session it holds open as it is; Codex refuses
    // a new system prompt for one it doesn't save.
    if (state.canEphemeral && isEphemeral(session.params)) return !!applied;
    if (channel === 'claude' || !state.canResume || typeof connection.unstable_resumeSession !== 'function') return !!applied;
    const params = withSystemPrompt(session.params, channel, text);
    try {
        await connection.unstable_resumeSession({ ...params, sessionId });
        session.params = params;
        session.applied = { text, at: state.now() };
        state.log(`[ACP] Handed the system prompt to the agent (${channel}, ${text.length} chars, session ${sessionId})`);
        return true;
    } catch (err) {
        state.log(`[ACP] Could not hand the system prompt to the agent: ${err instanceof Error ? err.message : String(err)}`);
        return !!applied;
    }
}

/**
 * Give an ACP model its system prompt the way its agent takes one (see
 * above). Idempotent. Install it before the first connect: initialize's
 * answer is read as the connection is made.
 */
export function installAcpSystemPrompt(model: unknown, options: AcpSystemPromptOptions = {}): boolean {
    const m = model as (AcpModelLike & { [STATE]?: State }) | null;
    if (!m || typeof m.doStream !== 'function' || m[STATE]) return !!m?.[STATE];
    const state: State = {
        channel: null,
        canResume: false,
        canClose: false,
        codexAgent: false,
        canEphemeral: false,
        pending: null,
        pendingNotices: [],
        deliveredNotices: new Map(),
        sessions: new Map(),
        prompted: new Set(),
        now: options.now ?? Date.now,
        resendIntervalMs: options.resendIntervalMs ?? RESEND_INTERVAL_MS,
        log: options.log ?? (msg => console.log(msg)),
    };
    m[STATE] = state;

    // The provider makes its connection and calls initialize() in one go, so
    // the connection is patched as it is set.
    let connection = m.connection ?? null;
    if (connection) patchConnection(connection, state);
    Object.defineProperty(m, 'connection', {
        configurable: true,
        enumerable: true,
        get: () => connection,
        set: (value: AcpConnectionLike | null) => {
            if (value !== connection) {
                state.channel = null;
                state.canResume = false;
                state.canClose = false;
                state.codexAgent = false;
                state.canEphemeral = false;
                state.sessions.clear();
                state.prompted.clear();
                state.deliveredNotices.clear();
            }
            connection = value;
            if (value) patchConnection(value, state);
        },
    });

    const doStream = m.doStream.bind(m);
    m.doStream = async options => {
        const prompt = Array.isArray(options?.prompt) ? (options.prompt as PromptMessage[]) : null;
        const { system, rest } = prompt ? splitLeadingSystem(prompt) : { system: '', rest: [] };
        if (!system) return doStream(options);
        if (typeof m.connectClient === 'function') await m.connectClient();
        const channel = state.channel;
        if (!channel) return doStream(options);
        if (m.config) m.config.session = withSystemPrompt(m.config.session, channel, system);
        state.pending = system;
        try {
            await replaceUnpromptedCodexSession(m, state, system);
            return await doStream({ ...options, prompt: rest });
        } finally {
            state.pending = null;
        }
    };
    return true;
}

/**
 * Queue out-of-band notices (e.g. pn-* completion reports) for the next prompt
 * call on an ACP model. Only unseen notices on a reused session are prepended.
 */
export function setAcpPendingNotices(model: unknown, notices: AcpPendingNotice[]): void {
    const state = stateOf(model);
    if (!state) return;
    state.pendingNotices = notices.length > 0 ? [...notices] : [];
}

/**
 * Extract contiguous out-of-band notices (pn-* personal/herdr reports and
 * thread notices) sitting immediately before the trailing user turn so a
 * reused Node ACP session (which only sends the single latest user message)
 * receives them in chronological order (Discord: lantian_x).
 */
export function extractTrailingAcpNotices(
    messages: ReadonlyArray<{ id?: string; role?: string; parts?: ReadonlyArray<{ type?: string; text?: unknown }>; metadata?: unknown }>
): AcpPendingNotice[] {
    let i = messages.length - 1;
    while (i >= 0 && messages[i]?.role === 'user') i--;
    if (i < 0) return [];
    const rev: AcpPendingNotice[] = [];
    for (; i >= 0; i--) {
        const m = messages[i];
        if (!m || m.role !== 'assistant') break;
        const meta = isRec(m.metadata) ? m.metadata : undefined;
        const id = typeof m.id === 'string' ? m.id : '';
        const isPersonal = meta?.personal != null || id.startsWith('pn-');
        const isThreadNotice = meta?.threadNotice === true;
        if (!isPersonal && !isThreadNotice) break;
        if (meta?.personalDuplicateOf) continue;
        if (isThreadNotice && !isPersonal && meta?.noContext === true) continue;
        const text = (m.parts ?? [])
            .map(p => (p?.type === 'text' && typeof p.text === 'string' && p.text.trim() ? p.text : ''))
            .filter(Boolean)
            .join('\n\n');
        if (!text) continue;
        const prefix = isThreadNotice && !isPersonal ? ACP_THREAD_NOTICE_PREFIX : ACP_BACKGROUND_NOTICE_PREFIX;
        rev.push({ id, text: `${prefix}\n\n${text}` });
    }
    rev.reverse();
    return rev;
}

/** For tests: what the model knows of a session's system prompt. */
export function appliedSystemPrompt(model: unknown, sessionId: string): string | undefined {
    return stateOf(model)?.sessions.get(sessionId)?.applied?.text;
}

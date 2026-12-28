/**
 * Apply the model picked in Alma's UI to a live ACP agent session.
 *
 * ACP has two ways to switch a session's model:
 *   - the legacy, unstable `session/set_model` (advertised via `models.availableModels`
 *     in the session/new response) — what `@mcpc-tech/acp-ai-provider`'s `setModel()` wraps;
 *   - a `session/set_config_option` select whose category is "model" (advertised via
 *     `configOptions` in the session/new response).
 *
 * Current Claude Code adapters (acp-extension-claude, Zed's claude-agent-acp) only implement
 * the config-option path: they no longer return `models` and no longer register a
 * `session/set_model` handler. Calling the provider's `setModel()` against them fails with
 * "Method not found", so the model picker silently did nothing and every prompt ran the
 * agent's default model. Worse, a model id handed to `languageModel(id)` is replayed through
 * `session/set_model` whenever the provider opens a new session (lazy reconnect, or the fresh
 * session it opens when client-side MCP tools are first attached), which then fails.
 *
 * So: prefer the advertised model config option, fall back to `session/set_model` only for
 * agents that still advertise the legacy `models` block, and re-apply the pinned model each
 * time the provider opens a new session.
 *
 * The agent's thinking depth (a "thought_level" config option) is applied the same way,
 * right after the model.
 */

interface AcpSelectValue {
    value?: unknown;
    options?: Array<{ value?: unknown }>;
}

export interface AcpConfigOption {
    id?: unknown;
    name?: unknown;
    category?: unknown;
    type?: unknown;
    currentValue?: unknown;
    options?: AcpSelectValue[];
}

export interface AcpSessionResponseLike {
    sessionId?: string;
    models?: { currentModelId?: string; availableModels?: Array<{ modelId?: string }> } | null;
    configOptions?: AcpConfigOption[] | null;
}

/** The parts of `ACPLanguageModel` (acp-ai-provider) this module relies on. */
export interface AcpLanguageModelLike {
    sessionId?: string | null;
    sessionResponse?: AcpSessionResponseLike | null;
    currentModelId?: string | null;
    connection?: {
        setSessionConfigOption?: (params: { sessionId: string; configId: string; value: string }) => Promise<unknown>;
    } | null;
    setModel?: (modelId: string) => Promise<void>;
    startSession?: (...args: unknown[]) => Promise<void>;
}

export type AcpModelApplyMethod = 'config_option' | 'set_model' | 'skipped';

/** The agent's model selector config option (category "model", or id "model"), if advertised. */
export function findModelConfigOption(sessionResponse: AcpSessionResponseLike | null | undefined): AcpConfigOption | undefined {
    const options = sessionResponse?.configOptions;
    if (!Array.isArray(options)) return undefined;
    const isSelect = (o: AcpConfigOption) => o && typeof o.id === 'string' && (o.type === undefined || o.type === 'select');
    return options.find(o => isSelect(o) && o.category === 'model') ?? options.find(o => isSelect(o) && o.id === 'model');
}

function optionValues(option: AcpConfigOption): string[] {
    return (option.options ?? [])
        .flatMap(o => (Array.isArray(o?.options) ? o.options : [o]))
        .map(o => o?.value)
        .filter((v): v is string => typeof v === 'string');
}

/** True when the session switches models via `session/set_config_option` rather than `session/set_model`. */
export function usesModelConfigOption(model: AcpLanguageModelLike): boolean {
    return findModelConfigOption(model.sessionResponse) !== undefined;
}

/** The model the agent reports as current for this session, if known. */
export function getAcpCurrentModel(model: AcpLanguageModelLike): string | undefined {
    const option = findModelConfigOption(model.sessionResponse);
    if (option && typeof option.currentValue === 'string') return option.currentValue;
    return model.sessionResponse?.models?.currentModelId ?? model.currentModelId ?? undefined;
}

/**
 * Push `modelId` to the agent's live session. Throws when the agent rejects it.
 * "default" means "let the agent choose": it is only sent when the agent lists a
 * "default" option of its own (Claude Code does), otherwise nothing is sent.
 */
export async function applyAcpSessionModel(model: AcpLanguageModelLike, modelId: string): Promise<AcpModelApplyMethod> {
    const option = findModelConfigOption(model.sessionResponse);
    if (option) {
        if (modelId === 'default' && !optionValues(option).includes('default')) return 'skipped';
        const connection = model.connection;
        const sessionId = model.sessionId;
        if (!connection || typeof connection.setSessionConfigOption !== 'function' || !sessionId) {
            throw new Error('ACP session/set_config_option unavailable: no live session connection');
        }
        const configId = option.id as string;
        const result = (await connection.setSessionConfigOption({ sessionId, configId, value: modelId })) as
            | { configOptions?: AcpConfigOption[] }
            | null
            | undefined;
        // Keep the cached session response in step with the agent, so later lookups
        // (current model, the option's id) see what the agent actually runs.
        if (model.sessionResponse) {
            if (Array.isArray(result?.configOptions)) {
                model.sessionResponse.configOptions = result.configOptions;
            } else {
                option.currentValue = modelId;
            }
        }
        model.currentModelId = getAcpCurrentModel(model) ?? modelId;
        return 'config_option';
    }

    const legacyModels = model.sessionResponse?.models?.availableModels;
    if (modelId === 'default' && !legacyModels?.some(m => m?.modelId === 'default')) return 'skipped';
    if (typeof model.setModel !== 'function') throw new Error('ACP language model has no setModel()');
    await model.setModel(modelId);
    return 'set_model';
}

// ---------------------------------------------------------------------------
// Thinking depth (reasoning effort)
//
// Agents that let the client pick how hard the model thinks advertise it as a
// select whose category is "thought_level":
//   - Claude Code adapters: id "effort", values "default" + the current model's
//     supported levels (low, medium, high, xhigh, max); absent for models without
//     effort support (e.g. haiku).
//   - codex-acp (Zed's Rust adapter and @agentclientprotocol/codex-acp): id
//     "reasoning_effort", values like none/minimal/low/medium/high/xhigh.
// The option belongs to the current model: the agent rebuilds it when the model
// changes, so the effort is always applied after the model.
// ---------------------------------------------------------------------------

/** Alma's reasoning levels besides Off, lowest first. */
export const ACP_ALMA_EFFORT_ORDER = ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'] as const;

const THOUGHT_LEVEL_IDS = ['reasoning_effort', 'effort', 'thought_level'];

/** The agent's thinking-depth selector (category "thought_level", or a known id), if advertised. */
export function findThoughtLevelConfigOption(sessionResponse: AcpSessionResponseLike | null | undefined): AcpConfigOption | undefined {
    const options = sessionResponse?.configOptions;
    if (!Array.isArray(options)) return undefined;
    const isSelect = (o: AcpConfigOption) => o && typeof o.id === 'string' && (o.type === undefined || o.type === 'select');
    return options.find(o => isSelect(o) && o.category === 'thought_level') ?? options.find(o => isSelect(o) && THOUGHT_LEVEL_IDS.includes(o.id as string));
}

/** The raw values of the agent's thinking-depth selector ([] when it advertises none). */
export function getAcpEffortValues(sessionResponse: AcpSessionResponseLike | null | undefined): string[] {
    const option = findThoughtLevelConfigOption(sessionResponse);
    return option ? optionValues(option) : [];
}

/** The agent's values that are also Alma levels, in Alma's order — what the Reasoning picker offers. */
export function acpAlmaEffortLevels(values: readonly string[]): string[] {
    return ACP_ALMA_EFFORT_ORDER.filter(level => values.includes(level));
}

/**
 * The agent value for Alma's `effort`, or undefined when nothing should be sent.
 * Off is the agent's "none" (Codex) or "default" (Claude Code: let the model decide).
 * A level the agent lacks becomes the nearest one above it, else the highest it has.
 */
export function resolveAcpEffortValue(effort: string, values: readonly string[]): string | undefined {
    if (effort === 'off') {
        if (values.includes('none')) return 'none';
        if (values.includes('default')) return 'default';
        return undefined;
    }
    if (values.includes(effort)) return effort;
    const levels = acpAlmaEffortLevels(values);
    if (levels.length === 0) return undefined;
    const rank = (ACP_ALMA_EFFORT_ORDER as readonly string[]).indexOf(effort);
    if (rank < 0) return undefined;
    const above = levels.find(level => (ACP_ALMA_EFFORT_ORDER as readonly string[]).indexOf(level) > rank);
    return above ?? levels[levels.length - 1];
}

export type AcpEffortApplyResult = 'config_option' | 'unchanged' | 'unsupported';

/**
 * Push Alma's reasoning `effort` to the agent's live session through its thought-level
 * config option. Nothing is sent when the agent advertises no such option, when the
 * level has no counterpart, or when the session already runs that value (a reused session).
 * Throws when the agent rejects it.
 */
export async function applyAcpSessionEffort(model: AcpLanguageModelLike, effort: string): Promise<AcpEffortApplyResult> {
    const option = findThoughtLevelConfigOption(model.sessionResponse);
    if (!option) return 'unsupported';
    const value = resolveAcpEffortValue(effort, optionValues(option));
    if (value === undefined) return 'unsupported';
    if (option.currentValue === value) return 'unchanged';
    const connection = model.connection;
    const sessionId = model.sessionId;
    if (!connection || typeof connection.setSessionConfigOption !== 'function' || !sessionId) {
        throw new Error('ACP session/set_config_option unavailable: no live session connection');
    }
    const result = (await connection.setSessionConfigOption({ sessionId, configId: option.id as string, value })) as
        | { configOptions?: AcpConfigOption[] }
        | null
        | undefined;
    if (model.sessionResponse) {
        if (Array.isArray(result?.configOptions)) {
            model.sessionResponse.configOptions = result.configOptions;
        } else {
            option.currentValue = value;
        }
    }
    return 'config_option';
}

// ---------------------------------------------------------------------------
// Fast (Codex's fast service tier)
//
// codex-acp (@agentclientprotocol/codex-acp, FastModeConfig.ts) advertises it as a
// select with id "fast-mode" and category "speed", only while the current model has a
// fast speed tier; each prompt then runs with serviceTier "fast". Its values are
// "off"/"on" up to 2.15, and "off"/"fast", with "ultrafast" for some models, since 2.16.
// (A client that declares boolean config options gets a boolean instead; Alma does not.)
// Like the effort, the option belongs to the model and is applied after it.
// ---------------------------------------------------------------------------

/** What turns the option on: "fast" (codex-acp 2.16 and newer) or "on"; undefined for one that is no Fast switch. */
function fastOnValue(option: AcpConfigOption): string | undefined {
    const values = optionValues(option);
    if (!values.includes('off')) return undefined;
    return ['fast', 'on'].find(v => values.includes(v));
}

/** The agent's Fast switch (a "speed" / "fast-mode" select offering off and fast, or on), if advertised. */
export function findFastConfigOption(sessionResponse: AcpSessionResponseLike | null | undefined): AcpConfigOption | undefined {
    const options = sessionResponse?.configOptions;
    if (!Array.isArray(options)) return undefined;
    return options.find(o => {
        if (!o || typeof o.id !== 'string' || (o.type !== undefined && o.type !== 'select')) return false;
        if (o.category !== 'speed' && o.id !== 'fast-mode') return false;
        return fastOnValue(o) !== undefined;
    });
}

/** Whether the agent offers Fast for the session's current model. */
export function acpSupportsFast(sessionResponse: AcpSessionResponseLike | null | undefined): boolean {
    return findFastConfigOption(sessionResponse) !== undefined;
}

/** Whether it offers Ultrafast above Fast (codex-acp 2.16 and newer, for some models and plans). */
export function acpSupportsUltrafast(sessionResponse: AcpSessionResponseLike | null | undefined): boolean {
    const option = findFastConfigOption(sessionResponse);
    return !!option && optionValues(option).includes('ultrafast');
}

/**
 * Turn the agent's Fast switch on or off for the live session; `ultra` raises Fast to
 * Ultrafast where the agent offers it, and is Fast where it doesn't. Nothing is sent when
 * the agent advertises no such option or the session already runs that value. Throws when
 * the agent rejects it.
 */
export async function applyAcpSessionFast(model: AcpLanguageModelLike, fast: boolean, ultra = false): Promise<AcpEffortApplyResult> {
    const option = findFastConfigOption(model.sessionResponse);
    if (!option) return 'unsupported';
    const on = ultra && optionValues(option).includes('ultrafast') ? 'ultrafast' : (fastOnValue(option) as string);
    const value = fast ? on : 'off';
    if (option.currentValue === value) return 'unchanged';
    const connection = model.connection;
    const sessionId = model.sessionId;
    if (!connection || typeof connection.setSessionConfigOption !== 'function' || !sessionId) {
        throw new Error('ACP session/set_config_option unavailable: no live session connection');
    }
    const result = (await connection.setSessionConfigOption({ sessionId, configId: option.id as string, value })) as
        | { configOptions?: AcpConfigOption[] }
        | null
        | undefined;
    if (model.sessionResponse) {
        if (Array.isArray(result?.configOptions)) {
            model.sessionResponse.configOptions = result.configOptions;
        } else {
            option.currentValue = value;
        }
    }
    return 'config_option';
}

interface PinState {
    modelId?: string;
    effort?: string;
    fast?: boolean;
    ultra?: boolean;
    appliedSessionId?: string | null;
}

const pins = new WeakMap<object, PinState>();

/** The pin for `model`, hooking the provider's `startSession()` on first use. */
function pinFor(model: AcpLanguageModelLike): PinState {
    let state = pins.get(model);
    if (state) return state;
    state = {};
    pins.set(model, state);
    const original = model.startSession;
    if (typeof original === 'function') {
        model.startSession = async (...args: unknown[]) => {
            await original.apply(model, args);
            const pin = pins.get(model);
            if (!pin || !model.sessionId || model.sessionId === pin.appliedSessionId) return;
            if (pin.modelId) {
                // The provider's own fresh-session path already applied a legacy set_model.
                if (!(!usesModelConfigOption(model) && model.currentModelId === pin.modelId)) {
                    try {
                        await applyAcpSessionModel(model, pin.modelId);
                    } catch (error) {
                        // Left unmarked: the next session start tries again.
                        console.warn(`[ACP] Could not re-apply model "${pin.modelId}" to new session ${model.sessionId}:`, error);
                        return;
                    }
                }
            }
            // After the model: the agent rebuilds its effort option for the model it runs.
            if (pin.effort) {
                try {
                    await applyAcpSessionEffort(model, pin.effort);
                } catch (error) {
                    console.warn(`[ACP] Could not re-apply effort "${pin.effort}" to new session ${model.sessionId}:`, error);
                }
            }
            if (typeof pin.fast === 'boolean') {
                try {
                    await applyAcpSessionFast(model, pin.fast, pin.ultra);
                } catch (error) {
                    console.warn(`[ACP] Could not re-apply Fast ${pin.fast} to new session ${model.sessionId}:`, error);
                }
            }
            pin.appliedSessionId = model.sessionId;
        };
    }
    return state;
}

/**
 * Remember `modelId` as this language model's model and apply it to the live session now.
 * The first call also hooks the provider's `startSession()`, so a session the provider
 * opens later (lazy reconnect, a fresh session for newly attached client tools) gets the
 * same model before its first prompt instead of silently falling back to the agent default.
 */
export async function syncAcpSessionModel(model: AcpLanguageModelLike, modelId: string): Promise<AcpModelApplyMethod> {
    const state = pinFor(model);
    state.modelId = modelId;
    try {
        return await applyAcpSessionModel(model, modelId);
    } finally {
        // Also on rejection: retrying the same id on every prompt cannot succeed.
        state.appliedSessionId = model.sessionId ?? null;
    }
}

/**
 * Remember Alma's reasoning `effort` for this language model (undefined: leave the agent's
 * own) and apply it to the live session now. Call after `syncAcpSessionModel`: the effort
 * option depends on the model. A session the provider opens later gets the model, then the
 * effort, through the same `startSession()` hook.
 */
export async function syncAcpSessionEffort(model: AcpLanguageModelLike, effort: string | undefined): Promise<AcpEffortApplyResult> {
    const state = pinFor(model);
    state.effort = effort;
    if (!effort || !model.sessionId) return 'unsupported';
    return applyAcpSessionEffort(model, effort);
}

/**
 * Set up the session a sub-agent runs in: its model, then the thinking depth asked for, the
 * way a chat's own turn does. A sub-agent used to hand the id to `languageModel(id)` and
 * never mention the depth, so a Task asking for "xhigh" ran at the agent's own default
 * (Discord: watsonldac). Neither failing stops the run; `notes` says what did not take.
 * `effort` comes back when the agent took it. Before a session is open both are only
 * remembered, for the one the first prompt opens.
 */
export async function syncAcpSubagentSession(
    model: AcpLanguageModelLike,
    want: { modelId: string; effort?: string | null }
): Promise<{ effort?: string; notes: string[] }> {
    const notes: string[] = [];
    const live = !!model.sessionId;
    const why = (error: unknown) => (error instanceof Error ? error.message : String(error));
    if (want.modelId !== 'default') {
        try {
            await syncAcpSessionModel(model, want.modelId);
        } catch (error) {
            if (live) notes.push(`Could not set model "${want.modelId}": ${why(error)}`);
        }
    }
    const effort = want.effort?.trim();
    if (!effort) return { notes };
    try {
        if ((await syncAcpSessionEffort(model, effort)) !== 'unsupported') return { effort, notes };
        if (live) notes.push(`This agent has no reasoning effort "${effort}" for this model`);
    } catch (error) {
        notes.push(`Could not set reasoning effort "${effort}": ${why(error)}`);
    }
    return { notes };
}

/**
 * Remember the chat's Fast choice for this language model (undefined: leave the agent's own)
 * and apply it now. Call after `syncAcpSessionEffort`; a session the provider opens later gets
 * it through the same `startSession()` hook.
 */
export async function syncAcpSessionFast(model: AcpLanguageModelLike, fast: boolean | undefined, ultra = false): Promise<AcpEffortApplyResult> {
    const state = pinFor(model);
    state.fast = fast;
    state.ultra = ultra;
    if (typeof fast !== 'boolean' || !model.sessionId) return 'unsupported';
    return applyAcpSessionFast(model, fast, ultra);
}

/** Capabilities to store on an ACP model whose agent advertises these effort values ({} when none map to Alma levels). */
export function acpEffortCapabilities(values: readonly string[]): { reasoning?: true; reasoningLevels?: string[]; acpEffortLevels?: string[] } {
    const levels = acpAlmaEffortLevels(values);
    if (levels.length === 0) return {};
    return { reasoning: true, reasoningLevels: levels, acpEffortLevels: [...values] };
}

/** Whether stored capabilities already record exactly these agent effort values. */
export function sameAcpEffortLevels(stored: readonly string[] | null | undefined, values: readonly string[]): boolean {
    const a = Array.isArray(stored) ? stored : [];
    return a.length === values.length && a.every((v, i) => v === values[i]);
}

export interface ProbedAcpModelCaps {
    effortValues: string[];
    fast: boolean;
    ultrafast: boolean;
}

/**
 * Probe each choice of the session's "model" config option on a throwaway discovery
 * session via `session/set_config_option`, so every model's thinking-depth levels and
 * Fast support are captured immediately on Fetch Models rather than only the default
 * model (e.g. `agy acp` per-model `thought_level`; Discord: tangcuyu).
 */
export async function probeAcpModelCapabilities(
    model: AcpLanguageModelLike | null | undefined,
    options?: { maxModels?: number; timeoutMs?: number }
): Promise<Map<string, ProbedAcpModelCaps>> {
    const result = new Map<string, ProbedAcpModelCaps>();
    const sessionResponse = model?.sessionResponse;
    const modelOpt = findModelConfigOption(sessionResponse);
    if (!modelOpt || typeof modelOpt.id !== 'string') return result;

    const record = (modelId: unknown, resp: AcpSessionResponseLike | null | undefined) => {
        if (typeof modelId !== 'string' || !modelId || !resp) return;
        result.set(modelId, {
            effortValues: getAcpEffortValues(resp),
            fast: acpSupportsFast(resp),
            ultrafast: acpSupportsUltrafast(resp),
        });
    };

    const current = typeof modelOpt.currentValue === 'string' ? modelOpt.currentValue : '';
    if (current) record(current, sessionResponse);

    const values = optionValues(modelOpt);
    if (values.length <= 1) return result;

    const connection = model?.connection;
    const sessionId = model?.sessionId;
    if (!connection || typeof connection.setSessionConfigOption !== 'function' || !sessionId) return result;

    const maxModels = options?.maxModels ?? 32;
    const timeoutMs = options?.timeoutMs ?? 5000;
    const deadline = Date.now() + timeoutMs;
    const seen = new Set<string>(current ? [current] : []);
    let probed = 0;

    for (const val of values) {
        if (!val || seen.has(val)) continue;
        seen.add(val);
        if (probed >= maxModels) break;
        const remaining = deadline - Date.now();
        if (remaining <= 0) break;
        probed++;
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
            const res = (await Promise.race([
                connection.setSessionConfigOption({ sessionId, configId: modelOpt.id, value: val }),
                new Promise<never>((_, reject) => {
                    timer = setTimeout(() => reject(Object.assign(new Error('probe timeout'), { probeTimeout: true })), remaining);
                }),
            ])) as { configOptions?: AcpConfigOption[] } | null | undefined;
            if (Array.isArray(res?.configOptions) && res.configOptions.length > 0) {
                record(val, { configOptions: res.configOptions });
            }
        } catch (err) {
            const e = err as { probeTimeout?: boolean; code?: unknown } | null | undefined;
            if (e?.probeTimeout || e?.code === -32601) break;
        } finally {
            if (timer) clearTimeout(timer);
        }
    }
    return result;
}

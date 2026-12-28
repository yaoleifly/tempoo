import { isImageOnlyModelName } from './image-model-name';

/**
 * Which model answers a turn nobody picked a model for — a team channel
 * @mention, a background-task resume. Interactive chats always send the
 * composer's model, so most people never set `chat.defaultModel`; a team
 * channel thread is created without a model, and before this chain the
 * organizer's Alma refused to answer at all ("No model configured for the
 * team channel") even with providers set up.
 *
 * Order (first usable wins):
 *   1. the thread's own model, also when no list has it right now but nobody
 *      switched it off (`mightStillAnswer`)
 *   2. settings.chat.defaultModel, by the same rule
 *   3. the model of this computer's most recently used other threads
 *   4. the first enabled model of the first enabled provider
 *   5. an unverifiable thread/default model, as a last resort — the turn then
 *      fails with the provider's own error instead of "no model".
 *
 * "Usable" = resolves to `providerId:modelId`, is in the enabled-model list
 * and passes `isAllowed` (project model boundary). Image-only models are never
 * picked by tiers 3–4: they can't hold a text conversation.
 */

export type AutomatedTurnModelSource = 'thread' | 'thread-unlisted' | 'default' | 'default-unlisted' | 'recent-thread' | 'first-enabled' | 'unverified';

export interface AutomatedTurnModelPick {
    model: string;
    source: AutomatedTurnModelSource;
}

export interface AutomatedTurnModelInputs {
    threadModel?: string | null;
    defaultModel?: string | null;
    /** Models of other recently updated threads, most recent first. Only read when tiers 1–2 fail. */
    recentThreadModels: () => Array<string | null | undefined>;
    /** Every enabled `providerId:modelId`, first enabled provider first. */
    enabledModels: () => Promise<string[]> | string[];
    /** `claude-opus-4-6` → `anthropic:claude-opus-4-6`, or null. */
    resolveUnprefixed: (modelId: string) => string | null;
    /** Extra gate, e.g. a restricted project's allow-list. */
    isAllowed?: (model: string) => boolean;
    /** A model outside `enabledModels` that nobody switched off, only the list lacks it. Default: never. */
    mightStillAnswer?: (model: string) => boolean;
}

function normalize(raw: string | null | undefined, resolveUnprefixed: (id: string) => string | null): string | null {
    if (typeof raw !== 'string') return null;
    const trimmed = raw.trim();
    if (!trimmed) return null;
    if (trimmed.includes(':')) return trimmed;
    return resolveUnprefixed(trimmed);
}

export async function pickAutomatedTurnModel(inputs: AutomatedTurnModelInputs): Promise<AutomatedTurnModelPick | null> {
    const { resolveUnprefixed, isAllowed = () => true, mightStillAnswer = () => false } = inputs;
    const enabled = await inputs.enabledModels();
    const enabledSet = new Set(enabled);
    const usable = (model: string | null): model is string => !!model && enabledSet.has(model) && isAllowed(model);
    const unlisted = (model: string | null): model is string => !!model && !enabledSet.has(model) && isAllowed(model) && mightStillAnswer(model);
    const textModel = (model: string) => !isImageOnlyModelName(model.slice(model.indexOf(':') + 1));

    const thread = normalize(inputs.threadModel, resolveUnprefixed);
    if (usable(thread)) return { model: thread, source: 'thread' };
    if (unlisted(thread)) return { model: thread, source: 'thread-unlisted' };

    const def = normalize(inputs.defaultModel, resolveUnprefixed);
    if (usable(def)) return { model: def, source: 'default' };
    if (unlisted(def)) return { model: def, source: 'default-unlisted' };

    for (const raw of inputs.recentThreadModels()) {
        const recent = normalize(raw, resolveUnprefixed);
        if (usable(recent) && textModel(recent)) return { model: recent, source: 'recent-thread' };
    }

    const first = enabled.find(m => usable(m) && textModel(m));
    if (first) return { model: first, source: 'first-enabled' };

    // Nothing verifiable. Keep the old behaviour for a model we just couldn't
    // enumerate (an exotic provider): try it and let the provider's error speak.
    const fallback = thread ?? def ?? inputs.threadModel?.trim() ?? inputs.defaultModel?.trim();
    if (fallback && isAllowed(fallback)) return { model: fallback, source: 'unverified' };
    return null;
}

/**
 * Whether a database provider's model that is not among the enabled ones may
 * still answer (Go: modelMayAnswer). A provider that is gone or off cannot, and
 * a model it offers that is not enabled was switched off by its person. One it
 * does not even offer is a list that came back short: nobody chose that.
 */
export function modelMightStillAnswer(
    provider: { enabled?: unknown; availableModels?: unknown } | null | undefined,
    modelId: string
): boolean {
    if (!provider?.enabled || !modelId) return false;
    const offered = Array.isArray(provider.availableModels) ? provider.availableModels : [];
    return !offered.some(m => (typeof m === 'string' ? m : (m as { id?: unknown } | null)?.id) === modelId);
}

/** What a team channel says when the organizer's computer has no model at all. */
export function noTeamModelNotice(deviceName: string): string {
    const name = deviceName.trim() || 'the organizer’s computer';
    return (
        `No AI model is set up on “${name}”, the computer that hosts this team channel and answers @alma in it. ` +
        `On “${name}”, add a provider with at least one enabled model in Settings → Providers, ` +
        `then start a new chat there with a model selected (that becomes its default model).`
    );
}

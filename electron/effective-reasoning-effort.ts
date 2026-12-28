/**
 * The reasoning effort a turn actually sends.
 *
 * Automated turns (background-resume, steering follow-up, cron) carry no
 * effort of their own. They used to fall straight to the project default or
 * `medium`, ignoring the level the user picked for the thread, so a model
 * whose API rejects `medium` (GLM: "use low, high or max") failed every
 * resumed turn. The thread's own choice now comes before those defaults, and
 * a level the model does not list is snapped to the nearest one it does.
 */
import type { ReasoningEffort } from './database-schema';
import { snapReasoningLevel } from '../shared/lib/reasoningLevelSnap';

export function resolveReasoningEffort(input: {
    supportsReasoning: boolean;
    requested?: ReasoningEffort | null;
    threadEffort?: ReasoningEffort | null;
    projectDefault?: ReasoningEffort | null;
    /** The levels the model declares, when known. */
    levels?: string[] | null;
}): ReasoningEffort {
    if (!input.supportsReasoning) return 'off';
    const effort = (input.requested ?? input.threadEffort ?? input.projectDefault ?? 'medium') as ReasoningEffort;
    if (effort === 'off' || !input.levels?.length) return effort;
    return snapReasoningLevel(effort, input.levels) as ReasoningEffort;
}

/**
 * Whether thinking was turned off for this turn. A model not marked as a
 * reasoning one counts only when off was really picked: a gateway often
 * doesn't say which of its models think, and nobody having picked anything is
 * no wish to stop them.
 */
export function saidOff(
    supportsReasoning: boolean,
    effort: ReasoningEffort,
    ...picks: (ReasoningEffort | null | undefined)[]
): boolean {
    if (supportsReasoning) return effort === 'off';
    return picks.find(p => p != null) === 'off';
}

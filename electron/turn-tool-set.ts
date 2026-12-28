/**
 * G7 step 4: the tool half of prepareTurnRequest, apart from the rest of the
 * request (no user row, no supersede, no activeGenerations entry).
 *
 * prepareTurnRequest runs its tool steps through these helpers: the catalog
 * (resolveTurnCatalog, less ToolSearch for tools picked by hand), then
 * gateTurnToolSet (the skill gate, the tool keys, the picked-tools gate). The
 * /turn/tool shell of a Go-entered turn (go-turn-bridge.ts) runs the same
 * steps with the keys Go sent, so a Node-only tool finds the same object.
 */
import { gateSkillTool, turnSkillAllow } from './turn-skill-gate';
import { dropToolSearch, gateChosenTools, toolsChosen } from './turn-tool-gate';
import type { TurnToolKeys } from './turn-tool-keys';

export interface TurnSkillGate {
    threadSkillIds: unknown;
    defaultSkillSelection: unknown;
    effectiveSkillIds: readonly string[];
}

/** The turn's tools picked by hand, or null (Auto, absent, or an ACP turn). */
export function turnChosenToolKeys(toolKeys: readonly string[] | null | undefined, acp: boolean): readonly string[] | null {
    return toolsChosen(toolKeys) && !acp ? toolKeys : null;
}

/** A resolved catalog for the turn: tools picked by hand have no ToolSearch (turn-tool-gate.ts). */
export function turnCatalogForChosen<T>(catalog: Record<string, T> | undefined, chosenToolKeys: readonly string[] | null): Record<string, T> | undefined {
    return chosenToolKeys ? dropToolSearch(catalog) : catalog;
}

export interface TurnToolSet<T> {
    selectedTools: Record<string, T> | undefined;
    skillAllow: string[] | null;
    /** The turn's keys and active list (absent for an ACP turn: prepare keeps its own). */
    keys?: TurnToolKeys;
}

/**
 * The skill gate, the tool keys and the picked-tools gate over a resolved
 * catalog, in prepareTurnRequest's order. `keys` gets the catalog's names
 * after the skill gate (null without a catalog).
 */
export async function gateTurnToolSet<T>(
    catalog: Record<string, T> | undefined,
    req: {
        skillGate: TurnSkillGate;
        chosenToolKeys: readonly string[] | null;
        skillRequiredTools: readonly string[];
        artifacts: boolean;
        acp: boolean;
        keys: (catalog: string[] | null) => Promise<TurnToolKeys> | TurnToolKeys;
    }
): Promise<TurnToolSet<T>> {
    // Skills turned off (cleared, or default "none"): no Skill tool either,
    // or ToolSearch / a by-name call still loads any skill (turn-skill-gate.ts).
    let selectedTools = gateSkillTool(catalog, req.skillGate);
    // ...and a chat that chose its skills loads only the turn's own through Skill (turn-skill-gate.ts).
    const skillAllow = turnSkillAllow(req.skillGate);
    if (req.acp) return { selectedTools, skillAllow };
    // The skills' tools join the turn's (skill-first: Bash + Skill, plus
    // each skill's allowedTools), unless the turn has no tools. selectedTools
    // stays the whole catalog: ToolSearch activates from it in prepareStep.
    const keys = await req.keys(selectedTools ? Object.keys(selectedTools) : null);
    let { effectiveToolKeys, initialActiveTools } = keys;
    // ...and nothing but them: not the tools an earlier ToolSearch found, nor any
    // other the model names (deferredToolsCalled loads from this catalog).
    if (req.chosenToolKeys && selectedTools && initialActiveTools) {
        ({ catalog: selectedTools, activeTools: initialActiveTools } = gateChosenTools(selectedTools, initialActiveTools, {
            toolKeys: req.chosenToolKeys,
            skillRequiredTools: req.skillRequiredTools,
            artifacts: req.artifacts,
        }));
        const gated = selectedTools;
        effectiveToolKeys = effectiveToolKeys.filter(name => name in gated);
    }
    const laterTools = req.chosenToolKeys ? undefined : keys.laterTools;
    return { selectedTools, skillAllow, keys: { effectiveToolKeys, initialActiveTools, ...(laterTools ? { laterTools } : {}) } };
}

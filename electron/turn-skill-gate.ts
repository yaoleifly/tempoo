/**
 * A chat whose skills the user turned off — the composer's skill menu
 * cleared ("清除全部"), or Settings → Chat → default skill selection
 * "none" for a chat that never chose — has no Skill tool in its turn
 * catalog. Listing no skills in <available_skills> was not enough: Skill
 * stayed in the catalog, so the model could still reach it through
 * ToolSearch, or call it by name and have it loaded for the next step
 * (deferredToolsCalled), and Skill runs any enabled skill (Discord:
 * Lifesign, "image-gen" with every skill cleared).
 *
 * A turn that lands on no skills for another reason (a cron thread, whose
 * auto selection is switched off; a project boundary) keeps the tool.
 */

/** A thread's skillIds when its skills are picked for each turn. */
export const AUTO_SKILL_SELECTION = '__auto_skill__';

/**
 * Whether the turn's skills are picked for it. `__auto__` is the tools'
 * marker: the desktop wrote it into skillIds until 0.4.3084, both for Auto
 * and for the "all" default, so those chats never had a skill picked
 * (postmortem 576).
 */
export function autoSkills(threadSkillIds: unknown, defaultSkillSelection: unknown): boolean {
    if (threadSkillIds === AUTO_SKILL_SELECTION) return true;
    if (threadSkillIds === '__auto__') return defaultSkillSelection !== 'all';
    return (threadSkillIds === undefined || threadSkillIds === null) && defaultSkillSelection === 'auto';
}

/** Whether the thread's own choice is "no skills". */
export function skillsChosenOff(threadSkillIds: unknown, defaultSkillSelection: unknown): boolean {
    if (Array.isArray(threadSkillIds)) return threadSkillIds.length === 0;
    return (threadSkillIds === undefined || threadSkillIds === null) && defaultSkillSelection === 'none';
}

/** The turn's catalog without the Skill tool when the chat has its skills off and the turn none. */
export function gateSkillTool<T>(
    catalog: Record<string, T> | undefined,
    req: { threadSkillIds: unknown; defaultSkillSelection: unknown; effectiveSkillIds: readonly string[] }
): Record<string, T> | undefined {
    if (!catalog || !('Skill' in catalog)) return catalog;
    if (req.effectiveSkillIds.length > 0 || !skillsChosenOff(req.threadSkillIds, req.defaultSkillSelection)) return catalog;
    // A copy: the catalog object may be shared (resolveTurnCatalog's sources).
    const { Skill: _skill, ...rest } = catalog;
    return rest;
}

/** The built-in names ToolSearch may offer: those of the turn's catalog, when it has one. */
export function searchableBuiltins(builtinNames: readonly string[], catalog: readonly string[] | null | undefined): string[] {
    const names = builtinNames.filter(name => name !== 'ToolSearch');
    if (!catalog) return names;
    const has = new Set(catalog);
    return names.filter(name => has.has(name));
}

/**
 * The skills the Skill tool may load this turn, by id, or null for any
 * enabled skill. A chat that chose its skills — a picked list, cleared, or
 * the "none" default — runs only the turn's own (that list plus the
 * always-inject skills). Gating the tool alone was not enough: an
 * always-inject skill keeps Skill in the catalog, and Skill loaded any
 * enabled skill by name, so image-gen still ran with every skill and tool
 * turned off (Discord: Lifesign). Auto selection keeps every enabled skill.
 */
export function turnSkillAllow(req: { threadSkillIds: unknown; defaultSkillSelection: unknown; effectiveSkillIds: readonly string[] }): string[] | null {
    const chose = (Array.isArray(req.threadSkillIds) && req.threadSkillIds.length > 0) || skillsChosenOff(req.threadSkillIds, req.defaultSkillSelection);
    return chose ? [...req.effectiveSkillIds] : null;
}

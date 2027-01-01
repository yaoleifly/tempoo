/**
 * Which skills a turn lists in <available_skills>, the text that lists them,
 * and the tools they need (Bash, Skill and each skill's allowed-tools).
 *
 * go-bridge(turnskills): the Go server reads the skills, the thread's earlier
 * picks and its channel mapping; POST /__alma_go/turn/skills answers
 * {"result": TurnSkills} or {"fallback": reason}, and on a fallback (or a
 * failed request) this file's own reading runs. Go only answers when its
 * enabled skills are this process's (enabledIds + unofferedIds).
 */
import { mergeAutoSelection } from './autoSelectionOrder';
import { channelMappingService } from './channels/channel-mapping';
import { databaseService } from './database-sqlite';
import { skillsManager, type Skill } from './skills/skillsManager';
import { skillsChosenOff } from './turn-skill-gate';

export interface TurnSkillsRequest {
    threadId: string;
    workspacePath?: string | null;
    hasThread: boolean;
    /** useAutoSkillSelection */
    auto: boolean;
    /** skillAnalysisResult?.skillIds */
    analysisSkillIds: string[] | null | undefined;
    /** shouldEnablePresentationSkill (only read in auto mode) */
    presentation: boolean;
    threadSkillIds: unknown;
    /** settings.chat.defaultSkillSelection, for a thread that never chose */
    defaultSkillSelection?: unknown;
    /** settings.chat.listUnpickedSkills === false: auto mode lists only its picks, no <other_skills> */
    hideOtherSkills?: boolean;
    /** getSkillAllowList */
    allow: Set<string> | null;
    forceNoTools: boolean;
    acp: boolean;
    /** The auto-selection candidates: enabled, offered, inside the allow list. */
    enabledSkills: Skill[];
}

export interface TurnSkills {
    skillIds: string[];
    /** Appended to the system prompt. */
    prompt: string;
    /**
     * Auto mode: the picks' <available_skills>, for the turn's context
     * (turnContext.ts). A thread's picks grow, and in the system prompt each
     * new one had the whole history billed again (Discord: xinmm). An
     * ACP agent's come here too, each with its path (postmortem 727). '' for
     * none.
     */
    picked: string;
    names: string[];
    alwaysInject: string[];
    requiredTools: string[];
    /** Tools in requiredTools introduced solely by auto-selected skills (not always-inject, group-chat, presentation, or explicit selection). */
    autoRequiredTools?: string[];
    /** Subset of autoRequiredTools required by this turn's newly auto-selected skills (analysisSkillIds). */
    pickedRequiredTools?: string[];
}

let goServer: { base: string; secret: string } | null = null;

export function useGoTurnSkills(base: string, secret: string): void {
    goServer = base && secret ? { base, secret } : null;
}

/** request build R7b3: what /turn/skills takes, or null when Go does not read the skills. */
export function turnSkillsGoBody(req: TurnSkillsRequest): Record<string, unknown> | null {
    if (!goServer) return null;
    const split = skillsManager.offerSplit();
    return {
        threadId: req.threadId,
        workspacePath: req.workspacePath || '',
        hasThread: req.hasThread,
        auto: req.auto,
        analysisSkillIds: req.analysisSkillIds ?? null,
        presentation: req.presentation,
        threadSkillIds: req.threadSkillIds ?? null,
        defaultSkillSelection: typeof req.defaultSkillSelection === 'string' ? req.defaultSkillSelection : '',
        hideOtherSkills: !!req.hideOtherSkills,
        allow: req.allow ? [...req.allow] : null,
        forceNoTools: req.forceNoTools,
        acp: req.acp,
        enabledIds: split.enabled,
        unofferedIds: split.unoffered,
    };
}

/** framed: Go's answer in a turn_prompt frame (R7b3), in place of the route. */
export async function buildTurnSkills(req: TurnSkillsRequest, framed?: { result?: TurnSkills; fallback?: string }): Promise<TurnSkills> {
    if (framed) {
        if (framed.result) {
            logTurnSkills(req, framed.result);
            return framed.result;
        }
        console.warn('[GoTurnSkills] fallback:', framed.fallback);
        const local = turnSkills(req);
        logTurnSkills(req, local);
        return local;
    }
    const server = goServer;
    if (server) {
        try {
            const body = turnSkillsGoBody(req);
            const res = await fetch(server.base + '/__alma_go/turn/skills', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify(body),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const out = (await res.json()) as { result?: TurnSkills; fallback?: string };
            if (out.result) {
                logTurnSkills(req, out.result);
                return out.result;
            }
            console.warn('[GoTurnSkills] fallback:', out.fallback);
        } catch (err) {
            console.warn('[GoTurnSkills] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    const result = turnSkills(req);
    logTurnSkills(req, result);
    return result;
}

function logTurnSkills(req: TurnSkillsRequest, r: TurnSkills): void {
    if (req.auto) console.log('[AutoSkillSelection] Accumulated skills for thread:', r.skillIds);
    if (r.alwaysInject.length > 0) console.log('[Skills] Always-inject skills:', r.alwaysInject.join(', '));
    if (req.forceNoTools) console.log('[Skills] Force-cleared all skills for image generation model');
    if (r.names.length > 0) console.log(`[Skills] ✨ Injected ${r.names.length} skill(s): ${r.names.join(', ')}`);
}

const GROUP_CHAT_SKILLS = ['telegram', 'send-file', 'web-search', 'web-fetch', 'selfie', 'image-gen'];

const ACP_SKILLS_TEXT = `\n\nThere is no Skill tool here. To use a skill from <available_skills>, read the SKILL.md file at the path listed for it and follow its instructions. Use exactly that file: do not search the disk for a skill by name, since other skills with the same name (e.g. under ~/.agents/skills) are different and do not apply.`;

/**
 * Auto selection lists the tool model's picks in <available_skills> in the
 * turn's context. The system prompt lists the always-inject ones and, the same
 * whatever is picked, every other enabled skill with the first line of their description cut to
 * 90 characters (the full ones are what the router keeps out of the prompt), so
 * a skill the tool model missed can still be loaded through Skill (which runs any enabled skill in auto mode). Without
 * them a message that plainly called for a skill got only the three
 * always-inject ones, and the model never knew the skill was there (Discord:
 * Appl). Names alone did not say what a skill was for, so a task that needed
 * one halfway through never reached for it until the user named it (Discord:
 * fan).
 */
export const OTHER_SKILLS_INTRO =
    'Also installed and enabled: whenever the task, or a step of it, needs one of these (also when the way you are trying does not work), load it with the Skill tool by name.';
export const OTHER_SKILLS_INTRO_ACP =
    'Also installed and enabled: whenever the task, or a step of it, needs one of these (also when the way you are trying does not work), read the SKILL.md at the path listed for it.';

function otherSkillsText(req: TurnSkillsRequest, ids: readonly string[]): string {
    if (!req.auto || req.forceNoTools || req.hideOtherSkills) return '';
    const listed = new Set(ids);
    const rest = req.enabledSkills.filter(s => !listed.has(s.id)).map(s => s.id);
    if (rest.length === 0) return '';
    const text = skillsManager.buildSkillsContext(rest, { withPaths: req.acp, brief: true });
    return text ? `\n\n<other_skills>\n${req.acp ? OTHER_SKILLS_INTRO_ACP : OTHER_SKILLS_INTRO}\n${text}\n</other_skills>` : '';
}

/** This process's own reading (the fallback). */
export function turnSkills(req: TurnSkillsRequest): TurnSkills {
    const { enabledSkills } = req;
    let ids: string[] = [];
    const eagerIds = new Set<string>();
    const currentAnalysisIds = new Set<string>();
    if (req.auto) {
        // Merge with previously accumulated skills from this thread's messages.
        // Earlier picks keep their place: this order is the order of
        // <available_skills> in the system prompt (see mergeAutoSelection).
        const earlierSkillIds: string[] = [];
        // Lightweight metadata query: no message content (base64 images).
        for (const msg of databaseService.getMessageMetadataByThreadId(req.threadId)) {
            const metadata = msg.metadata as { autoSelectedSkills?: string[] } | undefined;
            if (metadata?.autoSelectedSkills) {
                for (const skillId of metadata.autoSelectedSkills) {
                    if (enabledSkills.some(s => s.id === skillId)) earlierSkillIds.push(skillId);
                }
            }
        }
        for (const id of req.analysisSkillIds ?? []) currentAnalysisIds.add(id);
        ids = mergeAutoSelection(earlierSkillIds, req.analysisSkillIds);

        // Group chats always get the Telegram API, send-file and friends.
        const mapping = req.hasThread ? channelMappingService.getMappingByThreadId(req.threadId) : null;
        if (mapping?.chatId?.startsWith('-')) {
            for (const skillName of GROUP_CHAT_SKILLS) {
                const skill = enabledSkills.find(s => s.name === skillName);
                if (skill) {
                    eagerIds.add(skill.id);
                    if (!ids.includes(skill.id)) ids.push(skill.id);
                }
            }
        }

        // Presentation requests never depend on the tool model's choice alone.
        if (req.presentation) {
            const presentationSkill = enabledSkills.find(skill => skill.name.toLowerCase() === 'presentations');
            if (presentationSkill) {
                eagerIds.add(presentationSkill.id);
                if (!ids.includes(presentationSkill.id)) ids.push(presentationSkill.id);
            }
        }
    } else if (Array.isArray(req.threadSkillIds) && req.threadSkillIds.length > 0) {
        ids = [...(req.threadSkillIds as string[])];
    }

    // Project boundary: explicitly-selected skills outside the allow-list
    // are dropped too (thread-level selections predate the boundary).
    const allow = req.allow;
    if (allow) {
        ids = ids.filter(id => {
            const sk = skillsManager.getSkillById(id);
            return sk ? allow.has(sk.name.toLowerCase()) : false;
        });
    }

    // A chat whose skills the user turned off gets none, the always-inject
    // ones included: image-gen is always-inject, so "Generate an SVG of a
    // pelican" with every skill cleared still listed it (Discord: Lifesign).
    const off = !req.auto && skillsChosenOff(req.threadSkillIds, req.defaultSkillSelection);
    const alwaysInjectSkills = off ? [] : skillsManager.getAlwaysInjectSkills();
    for (const skill of alwaysInjectSkills) {
        eagerIds.add(skill.id);
        if (!ids.includes(skill.id)) ids.push(skill.id);
    }
    if (req.forceNoTools) ids = [];

    const out: TurnSkills = { skillIds: ids, prompt: '', picked: '', names: [], alwaysInject: alwaysInjectSkills.map(s => s.name), requiredTools: [] };
    if (ids.length === 0) {
        // Auto mode with no always-inject skills enabled and no picks yet:
        // still emit <other_skills> and the baseline Bash/Skill tools on turn 1
        // so the first auto-picked skill on a later turn does not mutate the
        // system prompt or tool list and drop the prompt cache.
        if (req.auto && !req.forceNoTools && enabledSkills.length > 0) {
            const other = otherSkillsText(req, []);
            if (other || req.acp) out.prompt = `${other}${req.acp ? ACP_SKILLS_TEXT : ''}`;
            out.requiredTools = ['Bash', 'Skill'];
        }
        return out;
    }

    const listed = (l: string[]): string => {
        const text = l.length > 0 ? skillsManager.buildSkillsContext(l, { withPaths: req.acp }) : '';
        return text ? `<available_skills>\n${text}\n</available_skills>` : '';
    };
    const always = new Set(alwaysInjectSkills.map(s => s.id));
    const inPrompt = req.auto ? [...always] : ids;
    if (inPrompt !== ids) out.picked = listed(ids.filter(id => !always.has(id)));
    const head = listed(inPrompt);
    const other = otherSkillsText(req, inPrompt);
    if (head || out.picked || other) {
        out.prompt = `${head && `\n\n${head}`}${other}${req.acp ? ACP_SKILLS_TEXT : ''}`;
        if (head || out.picked) out.names = skillsManager.getSkillsForThread(ids).map(s => s.name);
    } else if (req.auto && !req.forceNoTools && req.acp && enabledSkills.length > 0) {
        out.prompt = ACP_SKILLS_TEXT;
    }
    const required = new Set(['Bash', 'Skill']);
    const eagerTools = new Set(['Bash', 'Skill']);
    const currentAllowed = new Set<string>();
    for (const skillId of ids) {
        const skill = skillsManager.getSkillById(skillId);
        if (skill?.allowedTools) {
            const isEager = !req.auto || eagerIds.has(skillId);
            const isCurrent = req.auto && currentAnalysisIds.has(skillId);
            for (const tool of skill.allowedTools) {
                required.add(tool);
                if (isEager) eagerTools.add(tool);
                if (isCurrent) currentAllowed.add(tool);
            }
        }
    }
    out.requiredTools = [...required];
    if (req.auto) {
        const autoOnly = out.requiredTools.filter(t => !eagerTools.has(t));
        if (autoOnly.length > 0) {
            out.autoRequiredTools = autoOnly;
            const pickedOnly = autoOnly.filter(t => currentAllowed.has(t));
            if (pickedOnly.length > 0) out.pickedRequiredTools = pickedOnly;
        }
    }
    return out;
}

import { describe, expect, it } from 'vitest';
import { autoSkills, gateSkillTool, searchableBuiltins, skillsChosenOff, turnSkillAllow } from './turn-skill-gate';

const catalog = { Skill: 's', ToolSearch: 't', Bash: 'b', AskUserQuestion: 'a' };

describe('autoSkills', () => {
    it('picks for a chat on auto, and for one that never chose under the auto default', () => {
        for (const def of ['auto', 'all', 'none']) expect(autoSkills('__auto_skill__', def)).toBe(true);
        expect(autoSkills(null, 'auto')).toBe(true);
        expect(autoSkills(undefined, 'auto')).toBe(true);
        expect(autoSkills(null, 'none')).toBe(false);
        expect(autoSkills(null, 'all')).toBe(false);
        expect(autoSkills([], 'auto')).toBe(false);
        expect(autoSkills(['pdf'], 'auto')).toBe(false);
    });
    it("reads the tools' marker, which the desktop wrote into skillIds, as auto", () => {
        expect(autoSkills('__auto__', 'auto')).toBe(true);
        expect(autoSkills('__auto__', 'none')).toBe(true);
        expect(autoSkills('__auto__', 'all')).toBe(false); // written for the "all" default too
    });
});

describe('skillsChosenOff', () => {
    it('reads a cleared selection and the "none" default as off', () => {
        expect(skillsChosenOff([], 'auto')).toBe(true); // composer "清除全部"
        expect(skillsChosenOff(null, 'none')).toBe(true); // never chose, default "none"
        expect(skillsChosenOff(undefined, 'none')).toBe(true);
    });
    it('keeps auto, a picked list and a never-chosen chat on', () => {
        expect(skillsChosenOff('__auto_skill__', 'none')).toBe(false);
        expect(skillsChosenOff(['pdf'], 'none')).toBe(false);
        expect(skillsChosenOff(null, 'auto')).toBe(false);
        expect(skillsChosenOff(null, 'all')).toBe(false);
    });
});

describe('gateSkillTool (Discord: Lifesign — image-gen loaded with every skill cleared)', () => {
    it('drops Skill from the catalog when the skills are off and the turn has none', () => {
        const out = gateSkillTool(catalog, { threadSkillIds: [], defaultSkillSelection: 'auto', effectiveSkillIds: [] });
        expect(out && 'Skill' in out).toBe(false);
        expect(Object.keys(out!)).toEqual(['ToolSearch', 'Bash', 'AskUserQuestion']);
        // The shared catalog object is never mutated.
        expect('Skill' in catalog).toBe(true);
        expect(gateSkillTool(catalog, { threadSkillIds: null, defaultSkillSelection: 'none', effectiveSkillIds: [] })).not.toHaveProperty('Skill');
    });
    it('keeps Skill for an auto chat, a picked list, always-inject skills and a cron thread', () => {
        for (const req of [
            { threadSkillIds: '__auto_skill__', defaultSkillSelection: 'none', effectiveSkillIds: [] },
            { threadSkillIds: ['pdf'], defaultSkillSelection: 'auto', effectiveSkillIds: ['pdf'] },
            { threadSkillIds: [], defaultSkillSelection: 'auto', effectiveSkillIds: ['always'] },
            // Cron: auto selection switched off server-side, the chat never chose.
            { threadSkillIds: null, defaultSkillSelection: 'auto', effectiveSkillIds: [] },
        ]) {
            expect(gateSkillTool(catalog, req)).toBe(catalog);
        }
    });
    it('leaves a turn without tools alone', () => {
        expect(gateSkillTool(undefined, { threadSkillIds: [], defaultSkillSelection: 'none', effectiveSkillIds: [] })).toBeUndefined();
    });
});

describe('searchableBuiltins', () => {
    it('offers only the built-ins of the turn catalog, never ToolSearch', () => {
        const names = ['Bash', 'Skill', 'ToolSearch', 'Read'];
        expect(searchableBuiltins(names, null)).toEqual(['Bash', 'Skill', 'Read']);
        expect(searchableBuiltins(names, ['Bash', 'ToolSearch', 'Read'])).toEqual(['Bash', 'Read']);
    });
});

describe('turnSkillAllow', () => {
    it('limits a chat with its skills off to the always-inject ones the turn carries', () => {
        // Every skill cleared, but an always-inject skill keeps Skill in the catalog:
        // Skill must not load image-gen by name (Discord: Lifesign).
        expect(turnSkillAllow({ threadSkillIds: [], defaultSkillSelection: 'auto', effectiveSkillIds: ['ai-1'] })).toEqual(['ai-1']);
        expect(turnSkillAllow({ threadSkillIds: null, defaultSkillSelection: 'none', effectiveSkillIds: ['ai-1'] })).toEqual(['ai-1']);
        expect(turnSkillAllow({ threadSkillIds: [], defaultSkillSelection: 'auto', effectiveSkillIds: [] })).toEqual([]);
    });
    it("limits a picked list to the turn's skills", () => {
        expect(turnSkillAllow({ threadSkillIds: ['pdf'], defaultSkillSelection: 'auto', effectiveSkillIds: ['pdf', 'ai-1'] })).toEqual(['pdf', 'ai-1']);
    });
    it('leaves auto selection free to load any enabled skill', () => {
        expect(turnSkillAllow({ threadSkillIds: '__auto_skill__', defaultSkillSelection: 'none', effectiveSkillIds: ['pdf'] })).toBeNull();
        expect(turnSkillAllow({ threadSkillIds: null, defaultSkillSelection: 'auto', effectiveSkillIds: [] })).toBeNull();
    });
});

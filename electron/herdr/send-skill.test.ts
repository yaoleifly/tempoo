import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import {
    agentSkillDirs,
    agentSkillsOff,
    agentSkillsOn,
    agySkillDirs,
    autoResumeUsageLimitOn,
    herdrEnabledOn,
    installManagedSkill,
    installSendSkill,
    MARKER,
    recapsOn,
    removeManagedSkill,
    SEND_SKILL,
    SEND_SKILL_NAME,
} from './send-skill';

describe('send skill', () => {
    it('asks for a caption that says what the file is', () => {
        expect(SEND_SKILL).toMatch(/alma send file "[^"]+" "[^"]+"/);
        expect(SEND_SKILL).toContain('Say what the file is in the caption');
    });

    const home = () => fs.mkdtempSync(path.join(os.tmpdir(), 'send-skill-'));

    it('goes to the skills folder of each agent installed', () => {
        const h = home();
        fs.mkdirSync(path.join(h, '.claude'));
        fs.mkdirSync(path.join(h, '.codex'));
        expect(agentSkillDirs(h, {})).toEqual([path.join(h, '.claude', 'skills'), path.join(h, '.codex', 'skills')]);
    });

    it("keeps Alma's swarm out of ~/.agents/skills, where agy's own /swarm is (X: @blankrezzz)", () => {
        const h = home();
        fs.mkdirSync(path.join(h, '.claude'));
        fs.mkdirSync(path.join(h, '.agents'));
        const dirs = agentSkillDirs(h, {});
        const agents = path.join(h, '.agents', 'skills', 'alma-swarm', 'SKILL.md');
        fs.mkdirSync(path.dirname(agents), { recursive: true });
        fs.writeFileSync(agents, `old\n${MARKER}\n`);
        const text = `swarm\n${MARKER}\n`;
        expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([path.join(h, '.claude', 'skills', 'alma-swarm', 'SKILL.md')]);
        expect(fs.existsSync(path.dirname(agents))).toBe(false);
        // The user's own copy there stays; the other skills still go there.
        fs.mkdirSync(path.dirname(agents), { recursive: true });
        fs.writeFileSync(agents, 'my swarm\n');
        installManagedSkill('alma-swarm', text, dirs);
        expect(fs.readFileSync(agents, 'utf8')).toBe('my swarm\n');
        expect(installSendSkill(dirs)).toContain(path.join(h, '.agents', 'skills', SEND_SKILL_NAME, 'SKILL.md'));
    });

    // An agent folder that is ~/.agents/skills through a link (X: @InkCoalW).
    const linked = () => {
        const h = home();
        for (const d of ['.claude', '.agents', path.join('.pi', 'agent')]) fs.mkdirSync(path.join(h, d), { recursive: true });
        const agentsSkills = path.join(h, '.agents', 'skills');
        return { h, agentsSkills, agentsSwarm: path.join(agentsSkills, 'alma-swarm', 'SKILL.md'), claude: path.join(h, '.claude', 'skills', 'alma-swarm', 'SKILL.md') };
    };
    const text = `swarm\n${MARKER}\n`;

    it("keeps Alma's swarm out of ~/.agents/skills when pi's skills folder is a link to it", () => {
        const { h, agentsSkills, agentsSwarm, claude } = linked();
        fs.mkdirSync(path.dirname(agentsSwarm), { recursive: true });
        fs.writeFileSync(agentsSwarm, `old\n${MARKER}\n`);
        fs.symlinkSync(agentsSkills, path.join(h, '.pi', 'agent', 'skills'));
        const dirs = agentSkillDirs(h, {});
        expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([claude]);
        expect(fs.existsSync(agentsSwarm)).toBe(false);
        // The other skills still reach pi through it.
        installSendSkill(dirs);
        expect(fs.readFileSync(path.join(h, '.pi', 'agent', 'skills', SEND_SKILL_NAME, 'SKILL.md'), 'utf8')).toBe(SEND_SKILL);
    });

    it("keeps Alma's swarm out of ~/.agents/skills when it is Claude Code's skills folder under another name", () => {
        for (const agentsIsLink of [false, true]) {
            const { h, agentsSkills, agentsSwarm } = linked();
            const claudeSkills = path.join(h, '.claude', 'skills');
            if (agentsIsLink) {
                fs.mkdirSync(claudeSkills);
                fs.symlinkSync(claudeSkills, agentsSkills);
            } else {
                fs.mkdirSync(agentsSkills);
                fs.symlinkSync(agentsSkills, claudeSkills);
            }
            const dirs = agentSkillDirs(h, {});
            expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([path.join(h, '.pi', 'agent', 'skills', 'alma-swarm', 'SKILL.md')]);
            expect(fs.existsSync(agentsSwarm)).toBe(false);
            expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([]);
        }
    });

    it("gives Claude Code a copy of its own when its swarm is a link to Alma's copy in ~/.agents/skills", () => {
        const { h, agentsSwarm, claude } = linked();
        fs.mkdirSync(path.dirname(agentsSwarm), { recursive: true });
        fs.writeFileSync(agentsSwarm, `old\n${MARKER}\n`);
        fs.mkdirSync(path.join(h, '.claude', 'skills'));
        fs.symlinkSync(path.dirname(agentsSwarm), path.dirname(claude));
        // pi's is a link to where that copy was: nothing there now, it gets one too.
        fs.mkdirSync(path.join(h, '.pi', 'agent', 'skills'));
        const pi = path.join(h, '.pi', 'agent', 'skills', 'alma-swarm', 'SKILL.md');
        fs.symlinkSync(path.dirname(agentsSwarm), path.dirname(pi));
        const dirs = agentSkillDirs(h, {});
        expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([claude, pi]);
        expect(fs.existsSync(agentsSwarm)).toBe(false);
        for (const f of [claude, pi]) {
            expect(fs.lstatSync(path.dirname(f)).isSymbolicLink()).toBe(false);
            expect(fs.readFileSync(f, 'utf8')).toBe(text);
        }
    });

    it("keeps Alma's swarm out of agy's own skills folders", () => {
        const { h, claude } = linked();
        const pi = path.join(h, '.pi', 'agent', 'skills', 'alma-swarm', 'SKILL.md');
        const skill = (...sub: string[]) => path.join(h, '.gemini', ...sub, 'SKILL.md');
        const files = { copied: skill('skills', 'alma-swarm'), renamed: skill('antigravity-cli', 'skills', 'swarm'), own: skill('config', 'skills', 'swarm') };
        for (const f of Object.values(files)) fs.mkdirSync(path.dirname(f), { recursive: true });
        fs.writeFileSync(files.copied, text);
        fs.writeFileSync(files.renamed, text);
        fs.writeFileSync(files.own, "the user's swarm\n");
        const dirs = [...agentSkillDirs(h, {}), ...agySkillDirs(h)];
        expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([claude, pi]);
        expect([files.copied, files.renamed, files.own].map(f => fs.existsSync(f))).toEqual([false, false, true]);
        installSendSkill(dirs);
        expect(fs.existsSync(path.join(h, '.gemini', 'skills', SEND_SKILL_NAME))).toBe(false);
    });

    it("keeps Alma's swarm out of Claude Code's folder when agy's is a link to it", () => {
        const { h, claude } = linked();
        const pi = path.join(h, '.pi', 'agent', 'skills', 'alma-swarm', 'SKILL.md');
        const claudeSkills = path.join(h, '.claude', 'skills');
        fs.mkdirSync(claudeSkills);
        fs.mkdirSync(path.join(h, '.gemini'));
        fs.symlinkSync(claudeSkills, path.join(h, '.gemini', 'skills'));
        const dirs = [...agentSkillDirs(h, {}), ...agySkillDirs(h)];
        expect(installManagedSkill('alma-swarm', text, dirs)).toEqual([pi]);
        expect(fs.existsSync(claude)).toBe(false);
        installSendSkill(dirs);
        expect(fs.existsSync(path.join(claudeSkills, SEND_SKILL_NAME, 'SKILL.md'))).toBe(true);
    });

    it("leaves a link of the user's own into ~/.agents/skills alone", () => {
        const { h, agentsSwarm, claude } = linked();
        fs.mkdirSync(path.dirname(agentsSwarm), { recursive: true });
        fs.writeFileSync(agentsSwarm, 'my swarm\n');
        fs.mkdirSync(path.join(h, '.claude', 'skills'));
        fs.symlinkSync(path.dirname(agentsSwarm), path.dirname(claude));
        installManagedSkill('alma-swarm', text, agentSkillDirs(h, {}));
        expect(fs.readFileSync(agentsSwarm, 'utf8')).toBe('my swarm\n');
        expect(fs.lstatSync(path.dirname(claude)).isSymbolicLink()).toBe(true);
    });

    it("takes away only the link when ~/.agents/skills' swarm is a link to Claude Code's", () => {
        const { h, agentsSkills, claude } = linked();
        const dirs = agentSkillDirs(h, {});
        expect(installManagedSkill('alma-swarm', text, dirs)).toContain(claude);
        fs.mkdirSync(agentsSkills);
        fs.symlinkSync(path.dirname(claude), path.join(agentsSkills, 'alma-swarm'));
        installManagedSkill('alma-swarm', text, dirs);
        expect(fs.existsSync(path.join(agentsSkills, 'alma-swarm'))).toBe(false);
        expect(fs.readFileSync(claude, 'utf8')).toBe(text);
    });

    it('goes once to the agents that read ~/.agents/skills beside their own folder (Discord: cheng)', () => {
        const h = home();
        const agents = ['.claude', '.codex', '.agents', path.join('.pi', 'agent'), path.join('.omp', 'agent')];
        for (const d of agents) fs.mkdirSync(path.join(h, d), { recursive: true });
        const at = (d: string, name = SEND_SKILL_NAME) => path.join(h, d, 'skills', name, 'SKILL.md');
        const put = (f: string, body: string) => {
            fs.mkdirSync(path.dirname(f), { recursive: true });
            fs.writeFileSync(f, body);
        };
        const dirs = agentSkillDirs(h, {});
        for (const d of agents.slice(3)) put(at(d), `old\n${MARKER}\n`);
        put(at('.codex'), 'mine\n');
        expect(installSendSkill(dirs)).toEqual([at('.agents'), at('.claude')]);
        for (const d of agents.slice(3)) expect(fs.existsSync(path.dirname(at(d)))).toBe(false);
        expect(fs.readFileSync(at('.codex'), 'utf8')).toBe('mine\n');
        expect(installSendSkill(dirs)).toEqual([]);
        // The swarm stays out of ~/.agents/skills, so each has its own.
        expect(installManagedSkill('alma-swarm', text, dirs)).toHaveLength(4);
    });

    it('keeps the one copy of folders linked to each other', () => {
        for (const [target, link] of [
            ['.agents/skills', '.pi/agent/skills'],
            ['.pi/agent/skills', '.agents/skills'],
            [`.pi/agent/skills/${SEND_SKILL_NAME}`, `.agents/skills/${SEND_SKILL_NAME}`],
            ['.pi/agent/skills', '.claude/skills'],
        ]) {
            const { h } = linked();
            fs.mkdirSync(path.join(h, target), { recursive: true });
            fs.mkdirSync(path.dirname(path.join(h, link)), { recursive: true });
            fs.symlinkSync(path.join(h, target), path.join(h, link));
            const dirs = agentSkillDirs(h, {});
            for (let i = 0; i < 2; i++) {
                installSendSkill(dirs);
                for (const d of ['.claude', '.agents']) {
                    expect(fs.readFileSync(path.join(h, d, 'skills', SEND_SKILL_NAME, 'SKILL.md'), 'utf8')).toBe(SEND_SKILL);
                }
            }
        }
    });

    it('is written, kept up to date, and left alone once the user changed it', () => {
        const h = home();
        fs.mkdirSync(path.join(h, '.claude'));
        const dirs = agentSkillDirs(h, {});
        const file = path.join(h, '.claude', 'skills', SEND_SKILL_NAME, 'SKILL.md');
        expect(installSendSkill(dirs)).toEqual([file]);
        expect(fs.readFileSync(file, 'utf8')).toBe(SEND_SKILL);
        expect(installSendSkill(dirs)).toEqual([]);

        fs.writeFileSync(file, SEND_SKILL.replace('one short sentence', 'old'));
        expect(installSendSkill(dirs)).toEqual([file]);

        fs.writeFileSync(file, '---\nname: alma-send-file\n---\nmine');
        expect(installSendSkill(dirs)).toEqual([]);
        expect(fs.readFileSync(file, 'utf8')).toContain('mine');
    });

    it('is on unless Settings → General turned it off', () => {
        expect(agentSkillsOn({})).toBe(true);
        expect(agentSkillsOn(undefined)).toBe(true);
        expect(agentSkillsOn({ general: {} })).toBe(true);
        expect(agentSkillsOn({ general: { installAgentSkills: true } })).toBe(true);
        expect(agentSkillsOn({ general: { installAgentSkills: false } })).toBe(false);
    });

    it('turns skills off one by one (Discord: royce)', () => {
        expect(agentSkillsOff({})).toEqual([]);
        expect(agentSkillsOff(undefined)).toEqual([]);
        expect(agentSkillsOff({ general: { agentSkillsOff: 'alma-swarm' } })).toEqual([]);
        expect(agentSkillsOff({ general: { agentSkillsOff: ['alma-computer-use', 'nope', 3, 'alma-legion'] } })).toEqual(['alma-legion', 'alma-computer-use']);
    });

    it('Use Herdr is on unless Settings → General turned it off (Discord: OverStep)', () => {
        expect(herdrEnabledOn({})).toBe(true);
        expect(herdrEnabledOn(undefined)).toBe(true);
        expect(herdrEnabledOn({ general: { herdrEnabled: true } })).toBe(true);
        expect(herdrEnabledOn({ general: { herdrEnabled: false } })).toBe(false);
    });

    it('chat recaps are on unless Settings → General turned them off (Discord: Ian)', () => {
        expect(recapsOn({})).toBe(true);
        expect(recapsOn(undefined)).toBe(true);
        expect(recapsOn({ general: { herdrRecaps: true } })).toBe(true);
        expect(recapsOn({ general: { herdrRecaps: false } })).toBe(false);
    });

    it('auto-resume after usage limits is on unless Settings → General turned it off (Discord: chumyin)', () => {
        expect(autoResumeUsageLimitOn({})).toBe(true);
        expect(autoResumeUsageLimitOn(undefined)).toBe(true);
        expect(autoResumeUsageLimitOn({ general: { autoResumeUsageLimit: true } })).toBe(true);
        expect(autoResumeUsageLimitOn({ general: { autoResumeUsageLimit: false } })).toBe(false);
    });

    it("turned off, takes away the copies Alma wrote and leaves the user's own", () => {
        const h = home();
        fs.mkdirSync(path.join(h, '.claude'));
        fs.mkdirSync(path.join(h, '.codex'));
        const dirs = agentSkillDirs(h, {});
        const [claude, codex] = installSendSkill(dirs);
        fs.writeFileSync(codex, '---\nname: alma-send-file\n---\nmine');
        fs.writeFileSync(path.join(path.dirname(claude), 'notes.txt'), 'kept');

        expect(removeManagedSkill(SEND_SKILL_NAME, dirs)).toEqual([claude]);
        expect(fs.existsSync(claude)).toBe(false);
        expect(fs.existsSync(path.join(path.dirname(claude), 'notes.txt'))).toBe(true);
        expect(fs.readFileSync(codex, 'utf8')).toContain('mine');
        expect(removeManagedSkill(SEND_SKILL_NAME, dirs)).toEqual([]);

        fs.rmSync(path.join(path.dirname(claude), 'notes.txt'));
        installSendSkill(dirs);
        removeManagedSkill(SEND_SKILL_NAME, dirs);
        expect(fs.existsSync(path.dirname(claude))).toBe(false);
    });
});

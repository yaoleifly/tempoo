import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';
import * as path from 'path';

const { home, resources } = await vi.hoisted(async () => {
    const nodeFs = await import('fs');
    const nodeOs = await import('os');
    const nodePath = await import('path');
    const root = nodeFs.mkdtempSync(nodePath.join(nodeOs.tmpdir(), 'alma-skill-own-copy-'));
    const at = { home: nodePath.join(root, 'home'), resources: nodePath.join(root, 'app') };
    nodeFs.mkdirSync(at.home, { recursive: true });
    process.env.HOME = at.home;
    process.env.USERPROFILE = at.home;
    return at;
});
vi.mock('../headless/electron-shim', () => ({ app: { getPath: () => home, getAppPath: () => home, isPackaged: false } }));
vi.mock('../tool-model', () => ({ getEffectiveToolModel: vi.fn() }));
vi.mock('../model-utils', () => ({ parseModelString: vi.fn() }));
vi.mock('../ai-model', () => ({ getAIModelByProviderId: vi.fn() }));

import { saveExtractedSkill } from '../skill-extraction';
import { skillsManager } from './skillsManager';

const md = (name: string, description: string, body: string) => `---\nname: ${name}\ndescription: ${description}\n---\n${body}\n`;
const add = (root: string, name: string, description: string) => {
    fs.mkdirSync(path.join(root, name), { recursive: true });
    fs.writeFileSync(path.join(root, name, 'SKILL.md'), md(name, description, 'body'));
    return path.join(root, name);
};

// server-go/internal/skills/owncopy_test.go holds the same cases.
describe("the user's version of a built-in skill", () => {
    const bundled = path.join(resources, 'bundled-skills');
    const before = Object.getOwnPropertyDescriptor(process, 'resourcesPath');
    beforeAll(() => {
        Object.defineProperty(process, 'resourcesPath', { value: resources, configurable: true });
        skillsManager.setDisabledFoldersSource(() => []);
    });
    afterAll(() => {
        if (before) Object.defineProperty(process, 'resourcesPath', before);
        else delete (process as any).resourcesPath;
        fs.rmSync(path.dirname(home), { recursive: true, force: true });
    });

    it('is saved in the personal folder and used in place of the built-in one', async () => {
        const dir = add(bundled, 'deck', 'built in');
        fs.writeFileSync(path.join(dir, 'build.sh'), 'echo hi');
        await skillsManager.refresh();
        const own = path.join(skillsManager.getPersonalSkillsPath(), 'deck');
        expect(own.startsWith(home)).toBe(true);

        const saved = await saveExtractedSkill('deck', md('deck', 'taught', 'short slides'), dir);
        expect(saved).toMatchObject({ name: 'deck', description: 'taught', path: own, action: 'updated' });
        expect(fs.readFileSync(path.join(own, 'build.sh'), 'utf-8')).toBe('echo hi');
        expect(fs.readFileSync(path.join(dir, 'SKILL.md'), 'utf-8')).toBe(md('deck', 'built in', 'body'));
        expect(skillsManager.getAllSkills().filter(s => s.name === 'deck').map(s => s.path)).toEqual([own]);

        // The next lesson goes into the same copy.
        expect(await skillsManager.writableSkillDir(dir)).toEqual({ dir: own, made: false });
        expect(await skillsManager.writableSkillDir(own)).toEqual({ dir: own, made: false });
    });

    it('leaves nothing behind when the new text does not load', async () => {
        const dir = add(bundled, 'notes', 'built in');
        await skillsManager.refresh();
        expect(await saveExtractedSkill('notes', 'no frontmatter', dir)).toBeNull();
        expect(fs.existsSync(path.join(skillsManager.getPersonalSkillsPath(), 'notes'))).toBe(false);
        expect(skillsManager.getAllSkills().find(s => s.name === 'notes')?.path).toBe(dir);
    });

    it('never stands in for herdr, nor does an unmarked old copy for any', async () => {
        const herdr = add(bundled, 'herdr', 'built in');
        const chart = add(bundled, 'chart', 'built in');
        add(skillsManager.getPersonalSkillsPath(), 'chart', 'an old copy');
        await skillsManager.refresh();
        await expect(skillsManager.writableSkillDir(herdr)).rejects.toThrow('herdr');
        expect(skillsManager.getAllSkills().find(s => s.name === 'chart')?.path).toBe(chart);
        const { dir } = await skillsManager.writableSkillDir(chart);
        expect(path.basename(dir)).toBe('chart-2');
        expect(fs.readFileSync(path.join(skillsManager.getPersonalSkillsPath(), 'chart', 'SKILL.md'), 'utf-8')).toContain('an old copy');
    });
});

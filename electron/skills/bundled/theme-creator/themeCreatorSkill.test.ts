import { afterAll, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';

// Vitest hoists vi.hoisted() above static imports, so node builtins must be imported inside it.
const home = await vi.hoisted(async () => {
    const nodeFs = await import('fs');
    const nodeOs = await import('os');
    const nodePath = await import('path');
    return nodeFs.mkdtempSync(nodePath.join(nodeOs.tmpdir(), 'alma-theme-creator-skill-'));
});
vi.mock('../../../headless/electron-shim', () => ({ app: { getPath: () => home, getAppPath: () => home, isPackaged: false } }));

import { skillsManager } from '../../skillsManager';

describe('bundled theme-creator skill', () => {
    afterAll(() => fs.rmSync(home, { recursive: true, force: true }));

    it('is discovered by skillsManager as an enabled bundled skill with authoritative theme APIs and tokens', async () => {
        skillsManager.setDisabledFoldersSource(() => []);
        const skills = await skillsManager.refresh();
        const skill = skills.find(s => s.name === 'theme-creator');

        expect(skill).toBeDefined();
        expect(skill?.source).toBe('bundled');
        expect(skill?.enabled).toBe(true);
        expect(skill?.description).toBeTruthy();
        expect(skill?.fullContent).toContain('description-zh:');
        expect(skill?.fullContent).toContain('description-ja:');
        expect(skill?.allowedTools).toContain('Bash');

        const content = skill?.content ?? '';
        // Authoritative REST APIs
        expect(content).toContain('/api/custom-themes');
        expect(content).toContain('/api/themes');
        expect(content).toContain('/api/settings');

        // Exact settings keys and custom theme prefix
        expect(content).toContain('themeConfig');
        expect(content).toContain('darkTheme');
        expect(content).toContain('lightTheme');
        expect(content).toContain('custom:<name>');

        // Real base30 & base16 token keys and strict hex format guidance
        for (const token of [
            'white',
            'darker_black',
            'black',
            'black2',
            'one_bg',
            'one_bg2',
            'one_bg3',
            'grey',
            'grey_fg2',
            'blue',
            'green',
            'red',
            'purple',
            'chat_bubble_bg',
            'chat_bubble_fg',
            'inline_code_bg',
            'inline_code_fg',
            'base00',
            'base05',
            'base0D',
            'base0F',
        ]) {
            expect(content).toContain(token);
        }
        expect(content).toContain('#rrggbb');
    });
});

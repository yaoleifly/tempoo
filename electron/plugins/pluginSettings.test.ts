import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import type { PluginContext, SettingsChangeEvent } from './context';
import type { PluginInfo } from './types';

// What the user types on the plugin's settings page reaches the plugin that
// is running: settings.onDidChange told only of the plugin's own updates.
describe('settings.onDidChange', () => {
    const id = 'test.settings';
    const plugin = { id, name: 'Settings', author: 'Ann', manifest: { id }, settings: { url: 'a', list: [1] } } as unknown as PluginInfo;

    let dir = '';
    beforeAll(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-plugin-settings-'));
        process.env.ALMA_USER_DATA_DIR = dir;
    });
    afterAll(() => {
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('names each setting that changed', async () => {
        const { createPluginContext } = await import('./context');
        const { pluginManager } = await import('./pluginManager');
        const internals = pluginManager as unknown as { plugins: Map<string, PluginInfo>; pluginContexts: Map<string, PluginContext> };
        const context = createPluginContext({ plugin, checkPermission: () => true, getSettings: () => plugin.settings, saveSettings: async () => {} } as never);
        internals.plugins.set(id, plugin);
        internals.pluginContexts.set(id, context);
        const heard: SettingsChangeEvent[] = [];
        context.settings.onDidChange(() => {
            throw new Error('one listener fails');
        });
        const watch = context.settings.onDidChange(e => heard.push({ ...e, now: context.settings.get(e.key) } as SettingsChangeEvent));

        await pluginManager.updatePluginSettings(id, { url: 'b', list: [1], token: 's' });
        expect(heard).toEqual([
            { key: 'url', oldValue: 'a', newValue: 'b', now: 'b' },
            { key: 'token', oldValue: undefined, newValue: 's', now: 's' },
        ]);
        watch.dispose();
        await pluginManager.updatePluginSettings(id, { url: 'c' });
        expect(heard).toHaveLength(2);
    });
});

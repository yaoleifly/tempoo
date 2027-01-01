import { beforeEach, describe, expect, it, vi } from 'vitest';

const store = vi.hoisted(() => ({ settings: {} as unknown, threads: {} as Record<string, { title: string; metadata: unknown }> }));
vi.mock('./database-sqlite', () => ({
    databaseService: {
        getSettings: () => ({ settingsData: JSON.stringify(store.settings) }),
        getThreadById: (id: string) => store.threads[id],
    },
}));

import { codexEphemeral, codexEphemeralFromSettings } from './codex-ephemeral';

const codex = { acpCommand: 'codex-acp', acpArgs: null } as unknown as Parameters<typeof codexEphemeral>[0];

describe('Codex temporary mode by scene', () => {
    beforeEach(() => {
        store.settings = {};
        store.threads = {
            chat: { title: 'Fix the build', metadata: {} },
            bare: { title: 'No metadata', metadata: null },
            cron: { title: 'Morning news', metadata: { isCron: true } },
            oldcron: { title: '⏰ Cron: Morning news', metadata: null },
            beat: { title: 'Heartbeat', metadata: {} },
        };
    });

    it('reads the switch of each scene, off unless it is true', () => {
        expect(codexEphemeralFromSettings(null)).toEqual({ chats: false, scheduled: false });
        expect(codexEphemeralFromSettings({ chat: { codexEphemeralChats: true } })).toEqual({ chats: true, scheduled: false });
        expect(codexEphemeralFromSettings({ chat: { codexEphemeralScheduled: true } })).toEqual({ chats: false, scheduled: true });
        expect(codexEphemeralFromSettings({ chat: { codexEphemeralChats: 'true', codexEphemeralScheduled: 1 } })).toEqual({ chats: false, scheduled: false });
    });

    // The same table as server-go's TestCodexEphemeral.
    it.each([
        [{}, []],
        [{ chat: { codexEphemeralChats: true }, heartbeat: { threadId: 'beat' } }, ['chat', 'bare', 'gone']],
        [{ chat: { codexEphemeralScheduled: true }, heartbeat: { threadId: 'beat' } }, ['cron', 'oldcron', 'beat']],
        [{ chat: { codexEphemeralScheduled: true } }, ['cron', 'oldcron']],
        [{ chat: { codexEphemeralChats: true, codexEphemeralScheduled: true } }, ['chat', 'bare', 'cron', 'oldcron', 'beat', 'gone']],
    ])('goes by the thread: %j', (settings, on) => {
        store.settings = settings;
        const ids = ['chat', 'bare', 'cron', 'oldcron', 'beat', 'gone'];
        expect(ids.filter(id => codexEphemeral(codex, id))).toEqual(on);
        expect(ids.filter(id => codexEphemeral({ acpCommand: 'cursor-agent', acpArgs: null } as never, id))).toEqual([]);
    });
});

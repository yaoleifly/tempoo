import type { AddressInfo } from 'node:net';
import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { type B94PluginHost, pluginEntry, registerB94GoBridge } from './go-b94-bridge';
import type { PluginInfo, PluginUpdateInfo } from './plugins/types';

function plugin(id: string, enabled = true): PluginInfo {
    return {
        id,
        name: id,
        version: '1.0.0',
        description: '',
        author: 'a',
        type: 'tool',
        source: 'global',
        sourcePath: `/p/${id}`,
        manifest: {} as PluginInfo['manifest'],
        status: enabled ? 'enabled' : 'disabled',
        enabled,
        permissions: [{ pluginId: id, permission: 'network' as never, status: 'granted', grantedAt: 't0' }],
        settings: {},
        installedAt: 't0',
        updatedAt: 't0',
    } as PluginInfo;
}

describe('plugin host ops in go mode (B94)', () => {
    let base = '';
    let server: import('node:http').Server;
    const calls: string[] = [];
    const sent: Array<[string, string]> = [];
    const map = new Map<string, PluginInfo>();
    let known: PluginUpdateInfo[] = [];
    let failActivate = false;

    const host: B94PluginHost = {
        isInitialized: () => true,
        getAllPlugins: () => [...map.values()],
        getPluginById: id => map.get(id),
        setPluginSettings: (p, settings) => {
            p.settings = settings;
        },
        getKnownUpdates: () => known,
        setKnownUpdates: u => {
            known = u;
        },
        forgetPlugin: id => {
            map.delete(id);
            known = known.filter(u => u.pluginId !== id);
        },
        activatePlugin: async id => {
            calls.push(`activate ${id}`);
            if (failActivate) throw new Error('boom');
            map.get(id)!.status = 'enabled';
            return true;
        },
        deactivatePlugin: async id => {
            calls.push(`deactivate ${id}`);
            const p = map.get(id);
            if (p) {
                p.status = 'disabled';
                p.enabled = false;
            }
            return true;
        },
        loadPlugins: async () => {
            calls.push('load');
            if (!map.has('new')) map.set('new', plugin('new'));
            return [...map.values()];
        },
        refresh: async () => {
            calls.push('refresh');
            return [...map.values()];
        },
        checkForUpdates: async () => {
            calls.push('check');
            return [];
        },
    };

    beforeAll(async () => {
        map.set('a', plugin('a'));
        const app = express();
        app.use(express.json());
        registerB94GoBridge(app, req => req.headers['x-alma-go-secret'] === 's3cret', host, {
            plugins: type => sent.push(['plugins', type]),
            provider: type => sent.push(['provider', type]),
        });
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());

    const post = async (body: unknown, secret = 's3cret') => {
        const res = await fetch(`${base}/__alma_go/plugins`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });
        return { status: res.status, json: res.status === 200 ? await res.json() : undefined };
    };

    it('refuses a caller without the secret and an unknown op', async () => {
        expect((await post({ op: 'state' }, 'nope')).status).toBe(403);
        expect((await post({ op: 'toString' })).status).toBe(400);
        expect((await post({})).status).toBe(400);
    });

    it('pins the digest Go computes (server-go plugins TestDigestMatchesJSONStringify)', () => {
        const p = JSON.parse(
            '{"id":"@s/p","name":"<a&b> é🔧","version":"1.0.0","n":[1e21,0.1,-0,100,1.5e-7],"ctl":"\\u0007\\u2028\\"\\\\/","settings":{"2":true,"1":null,"z":{}},"perm":[]}'
        );
        expect(pluginEntry(p).digest).toBe('fbbbc9dd6895a2417b666c0ccc2fde63360584f730f705dd8cca64530a87fa0f');
    });

    it('reports state as entries', async () => {
        const { json } = await post({ op: 'state' });
        expect(json.initialized).toBe(true);
        expect(json.plugins).toEqual([pluginEntry(map.get('a')!)]);
        expect(Object.keys(json.plugins[0])).toEqual(['id', 'status', 'updatedAt', 'permissions', 'digest']);
    });

    it('disables and enables with the route broadcasts', async () => {
        sent.length = 0;
        let r = await post({ op: 'disable', id: 'a', updatedAt: 't1' });
        expect(r.json.found).toBe(true);
        expect(r.json.echo).toMatchObject({ enabled: false, status: 'disabled', updatedAt: 't1' });
        r = await post({ op: 'enable', id: 'a', updatedAt: 't2' });
        expect(r.json).toMatchObject({ found: true, ok: true, echo: { enabled: true, status: 'enabled' } });
        expect(sent).toEqual([
            ['plugins', 'plugin_disabled'],
            ['provider', 'provider_deleted'],
            ['plugins', 'plugin_enabled'],
            ['provider', 'provider_updated'],
        ]);
        expect((await post({ op: 'enable', id: 'x', updatedAt: 't' })).json).toEqual({ found: false });
    });

    it('answers a thrown error as {threw}', async () => {
        failActivate = true;
        expect((await post({ op: 'enable', id: 'a', updatedAt: 't3' })).json).toEqual({ threw: 'boom' });
        failActivate = false;
        expect((await post({ op: 'settings', id: 'x', settings: {} })).json).toEqual({ threw: 'Plugin not found: x' });
    });

    it('grants and denies permissions in memory', async () => {
        let r = await post({ op: 'permission', id: 'a', permission: 'network', status: 'denied' });
        expect(r.json.echo).toEqual([{ pluginId: 'a', permission: 'network', status: 'denied' }]);
        r = await post({ op: 'permission', id: 'a', permission: 'fs', status: 'granted', grantedAt: 't4' });
        expect(r.json.echo[1]).toEqual({ pluginId: 'a', permission: 'fs', status: 'granted', grantedAt: 't4' });
        expect(r.json.plugin).toEqual(pluginEntry(map.get('a')!));
    });

    it('loads with what install/update set, activates, forgets', async () => {
        calls.length = 0;
        sent.length = 0;
        known = [{ pluginId: 'new', currentVersion: '1', latestVersion: '2', updateSource: 'u' }];
        let r = await post({ op: 'load', id: 'new', installUrl: 'https://github.com/o/r', settings: { k: 1 } });
        expect(r.json.echo).toMatchObject({ installUrl: 'https://github.com/o/r', settings: { k: 1 } });
        r = await post({ op: 'activate', id: 'new', event: 'updated' });
        expect(known).toEqual([]);
        await post({ op: 'forget', id: 'new' });
        expect(map.has('new')).toBe(false);
        expect(calls).toEqual(['load', 'activate new']);
        expect(sent.map(s => s[1])).toEqual([
            'plugin_updated',
            'plugin_updates_available',
            'plugin_uninstalled',
            'plugin_updates_available',
            'provider_deleted',
        ]);
        expect((await post({ op: 'load', id: 'gone' })).json).toEqual({ found: false });
        map.delete('new');
    });

    it('takes and runs update checks', async () => {
        const u = [{ pluginId: 'a', currentVersion: '1', latestVersion: '2', updateSource: 'u' }];
        await post({ op: 'set-updates', updates: u });
        expect(known).toEqual(u);
        expect((await post({ op: 'check-updates' })).json).toEqual({ updates: [] });
    });

    it('takes the list an idle Go host kept without broadcasting it again (quiet)', async () => {
        const u = [{ pluginId: 'q', currentVersion: '1', latestVersion: '3', updateSource: 'u' }];
        sent.length = 0;
        await post({ op: 'set-updates', updates: u, quiet: true });
        expect(known).toEqual(u);
        expect(sent).toEqual([]);
        await post({ op: 'set-updates', updates: [] });
        expect(sent).toEqual([['plugins', 'plugin_updates_available']]);
    });
});

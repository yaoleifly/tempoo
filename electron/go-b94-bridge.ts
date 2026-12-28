// go-bridge(b94): plugin management under /api/plugins (server-go/PLAN.md
// "B94"). The Go server owns the data and the file work: manifests on disk,
// the plugins / plugin_permissions rows, registry and update checks,
// downloading, copying and deleting plugin files. Plugin code runs here, so
// Go tells the plugin host what to do through single-purpose ops; each op
// is one step of a pluginManager method (memory only — Go has written the
// database) plus the broadcasts the Express handler sends.
//
// Every plugin the host reports is an entry: what only the host knows
// (status, error, installUrl, updatedAt, permissions) and a digest of the
// whole PluginInfo, sha256(JSON.stringify(plugin)). Go builds the PluginInfo
// from disk and the database and answers only when the digests agree.

import { createHash } from 'node:crypto';
import type express from 'express';

import type { PluginInfo, PluginPermission, PluginPermissionRecord, PluginUpdateInfo } from './plugins/types';

export interface B94PluginHost {
    isInitialized(): boolean;
    getAllPlugins(): PluginInfo[];
    getPluginById(id: string): PluginInfo | undefined;
    setPluginSettings(plugin: PluginInfo, settings: Record<string, unknown>): void;
    getKnownUpdates(): PluginUpdateInfo[];
    setKnownUpdates(updates: PluginUpdateInfo[]): void;
    forgetPlugin(id: string): void;
    activatePlugin(id: string): Promise<boolean>;
    deactivatePlugin(id: string): Promise<boolean>;
    loadPlugins(): Promise<PluginInfo[]>;
    refresh(): Promise<PluginInfo[]>;
    checkForUpdates(): Promise<PluginUpdateInfo[]>;
}

export interface B94Broadcasts {
    plugins: (type: string, data: unknown) => void;
    provider: (type: string, data: unknown) => void;
}

export function pluginEntry(p: PluginInfo) {
    return {
        id: p.id,
        status: p.status,
        error: p.error,
        installUrl: p.installUrl,
        updatedAt: p.updatedAt,
        permissions: p.permissions,
        digest: createHash('sha256').update(JSON.stringify(p)).digest('hex'),
    };
}

type Args = Record<string, unknown>;

export function registerB94GoBridge(
    app: express.Express,
    authorized: (req: express.Request) => boolean,
    host: B94PluginHost,
    send: B94Broadcasts
): void {
    const ops: Record<string, (a: Args) => Promise<unknown> | unknown> = {
        state: () => ({
            initialized: host.isInitialized(),
            plugins: host.getAllPlugins().map(pluginEntry),
            knownUpdates: host.getKnownUpdates(),
        }),
        // enablePlugin after its save: the flag, activation, the broadcasts.
        enable: async a => {
            const p = host.getPluginById(String(a.id));
            if (!p) return { found: false };
            p.enabled = true;
            p.updatedAt = String(a.updatedAt);
            const ok = await host.activatePlugin(p.id);
            if (ok) {
                send.plugins('plugin_enabled', p);
                send.provider('provider_updated', {});
            }
            return { found: true, ok, plugin: pluginEntry(p), echo: p };
        },
        // disablePlugin with its save done by Go, and the route's broadcasts.
        disable: async a => {
            const p = host.getPluginById(String(a.id));
            if (!p) return { found: false };
            await host.deactivatePlugin(p.id);
            p.enabled = false;
            p.status = 'disabled';
            p.error = undefined;
            p.updatedAt = String(a.updatedAt);
            send.plugins('plugin_disabled', p);
            send.provider('provider_deleted', { id: p.id });
            return { found: true, plugin: pluginEntry(p), echo: p };
        },
        // installPlugin's "already installed" answer, broadcast by the route.
        notify: a => {
            const p = host.getPluginById(String(a.id));
            if (!p) throw new Error(`Plugin not found: ${String(a.id)}`);
            if (a.event === 'installed') {
                send.plugins('plugin_installed', p);
                send.provider('provider_updated', {});
            }
            return { plugin: pluginEntry(p), echo: p };
        },
        settings: a => {
            const p = host.getPluginById(String(a.id));
            if (!p) throw new Error(`Plugin not found: ${String(a.id)}`);
            host.setPluginSettings(p, a.settings as Record<string, unknown>);
            p.updatedAt = String(a.updatedAt);
            send.plugins('plugin_settings_updated', { id: p.id, settings: p.settings });
            return { plugin: pluginEntry(p), echo: p.settings };
        },
        // grantPermission / denyPermission on the in-memory records.
        permission: a => {
            const p = host.getPluginById(String(a.id));
            if (!p) throw new Error(`Plugin not found: ${String(a.id)}`);
            const permission = a.permission as PluginPermission;
            const existing = p.permissions.find(x => x.permission === permission);
            if (a.status === 'granted') {
                const grantedAt = String(a.grantedAt);
                if (existing) {
                    existing.status = 'granted';
                    existing.grantedAt = grantedAt;
                } else {
                    p.permissions.push({ pluginId: p.id, permission, status: 'granted', grantedAt });
                }
            } else if (existing) {
                existing.status = 'denied';
                existing.grantedAt = undefined;
            } else {
                p.permissions.push({ pluginId: p.id, permission, status: 'denied' });
            }
            send.plugins('plugin_permissions_updated', { id: p.id, permissions: p.permissions });
            return { plugin: pluginEntry(p), echo: p.permissions };
        },
        deactivate: async a => {
            const p = host.getPluginById(String(a.id));
            if (!p) return { found: false };
            await host.deactivatePlugin(p.id);
            return { found: true, plugin: pluginEntry(p) };
        },
        // uninstallPlugin's last step (Go removed the files and the rows)
        // and the route's broadcasts.
        forget: a => {
            const id = String(a.id);
            host.forgetPlugin(id);
            send.plugins('plugin_uninstalled', { id });
            send.plugins('plugin_updates_available', host.getKnownUpdates());
            send.provider('provider_deleted', { id });
            return {};
        },
        // loadPlugins, then what install/update set on the loaded object.
        load: async a => {
            await host.loadPlugins();
            const p = host.getPluginById(String(a.id));
            if (!p) return { found: false };
            if (typeof a.installUrl === 'string') p.installUrl = a.installUrl;
            if ('settings' in a) p.settings = a.settings as Record<string, unknown>;
            if ('permissions' in a) p.permissions = a.permissions as PluginPermissionRecord[];
            return { found: true, plugin: pluginEntry(p), echo: p };
        },
        // install/update's activation if enabled, and the route's broadcasts.
        activate: async a => {
            const p = host.getPluginById(String(a.id));
            if (!p) throw new Error(`Plugin not found: ${String(a.id)}`);
            if (p.enabled) await host.activatePlugin(p.id);
            if (a.event === 'installed') {
                send.plugins('plugin_installed', p);
                send.provider('provider_updated', {});
            } else if (a.event === 'updated') {
                host.setKnownUpdates(host.getKnownUpdates().filter(u => u.pluginId !== p.id));
                send.plugins('plugin_updated', p);
                send.plugins('plugin_updates_available', host.getKnownUpdates());
            }
            return { plugin: pluginEntry(p), echo: p };
        },
        refresh: async () => {
            const plugins = await host.refresh();
            send.plugins('plugins_refreshed', plugins);
            send.provider('provider_updated', {});
            return { plugins: plugins.map(pluginEntry), echo: plugins };
        },
        // quiet (G23 prime): the list an idle Go host kept, and broadcast.
        'set-updates': a => {
            const updates = a.updates as PluginUpdateInfo[];
            host.setKnownUpdates(updates);
            if (a.quiet !== true) send.plugins('plugin_updates_available', updates);
            return {};
        },
        // A scheduled check Go could not vouch for.
        'check-updates': async () => {
            const updates = await host.checkForUpdates();
            send.plugins('plugin_updates_available', updates);
            return { updates };
        },
    };

    app.post('/__alma_go/plugins', async (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const body = (req.body ?? {}) as Args;
        const op = typeof body.op === 'string' && Object.hasOwn(ops, body.op) ? ops[body.op] : undefined;
        if (!op) return res.status(400).end();
        try {
            res.json(await op(body));
        } catch (error) {
            res.json({ threw: error instanceof Error ? error.message : String(error) });
        }
    });
}

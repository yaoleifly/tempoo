// go-bridge(b33): what the Go server's hooks, bun and herdr routes keep in
// Node (server-go/PLAN.md "B33 design" §3–5): hooksManager's in-memory
// config and registered handlers, resolveBunPath, and the herdr hub call.
// Go validates and owns the rest. Every endpoint answers 200; an answer
// meant for the client comes as {status, body}, where body is the exact
// text Node's res.json would send, so lone surrogates and key order survive
// the trip.

import type express from 'express';
import { resolveBunPath } from './bunPath';
import { herdrGroupsForGo, herdrLaterForGo, herdrMutesForGo, herdrPaneCwdForGo, herdrPhoneRpcForGo, herdrPinsForGo } from './herdr';
import { hooksManager } from './hooks/hooksManager';

const message = (error: unknown) => (error instanceof Error ? error.message : String(error));

const asRecord = (v: unknown): Record<string, unknown> => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {});

const answer = (status: number, body: unknown) => ({ status, body: JSON.stringify(body) });

export function registerB33GoBridge(app: express.Express, authorized: (req: express.Request) => boolean): void {
    // GET /api/hooks and /api/hooks/path, PUT /api/hooks after Go wrote
    // hooks.json, POST /api/hooks/reload.
    app.post('/__alma_go/hooks', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { op, config } = asRecord(req.body);
        if (op === 'get') {
            try {
                return res.json(answer(200, { config: hooksManager.getConfig(), configPath: hooksManager.getConfigPath() }));
            } catch (error) {
                return res.json(answer(500, { error: `Failed to get hooks config: ${message(error)}` }));
            }
        }
        if (op === 'path') {
            try {
                return res.json(answer(200, { path: hooksManager.getConfigPath() }));
            } catch (error) {
                return res.json(answer(500, { error: `Failed to get hooks path: ${message(error)}` }));
            }
        }
        if (op === 'apply') {
            try {
                hooksManager.applyConfig(config as Parameters<typeof hooksManager.applyConfig>[0]);
                return res.json(answer(200, { config: hooksManager.getConfig() }));
            } catch (error) {
                return res.json(answer(500, { error: `Failed to update hooks config: ${message(error)}` }));
            }
        }
        if (op === 'reload') {
            try {
                hooksManager.reload();
                return res.json(answer(200, { config: hooksManager.getConfig() }));
            } catch (error) {
                return res.json(answer(500, { error: `Failed to reload hooks: ${message(error)}` }));
            }
        }
        res.status(400).json({ error: 'bad bridge request' });
    });

    // The bun binary the Go sandbox runs (and GET /api/bun/status reports).
    app.post('/__alma_go/bun/path', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        try {
            res.json({ path: resolveBunPath() });
        } catch (error) {
            res.status(500).json({ error: message(error) });
        }
    });

    // POST /api/herdr/rpc after Go's method checks. {found:false} before
    // the herdr routes are registered (Go then defers).
    app.post('/__alma_go/herdr/rpc', async (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { method, params } = asRecord(req.body);
        if (typeof method !== 'string' || !method) return res.status(400).json({ error: 'bad bridge request' });
        try {
            const out = await herdrPhoneRpcForGo(method, params);
            if (!out) return res.json({ found: false });
            res.json(answer(out.status, out.body));
            out.after?.();
        } catch (error) {
            res.status(500).json({ error: message(error) });
        }
    });

    // B62: a pane's folder for GET /api/herdr/commands and /api/herdr/files*
    // (the hub's snapshot is Node's). {found:false} before the herdr routes
    // are registered (Go then defers).
    app.post('/__alma_go/herdr/pane-cwd', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { pane } = asRecord(req.body);
        if (typeof pane !== 'string') return res.status(400).json({ error: 'bad bridge request' });
        const out = herdrPaneCwdForGo(pane);
        if (!out) return res.json({ found: false });
        res.json({ found: true, cwd: out.cwd });
    });

    // B77: the mute list Go just wrote, for the alerts Node still decides.
    app.post('/__alma_go/herdr/mutes', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { workspaces, tabs } = asRecord(req.body);
        const strings = (v: unknown): v is string[] => Array.isArray(v) && v.every(x => typeof x === 'string');
        if (!strings(workspaces) || !strings(tabs)) return res.status(400).json({ error: 'bad bridge request' });
        res.json({ found: herdrMutesForGo({ workspaces, tabs }) });
    });

    // The pin lists Go just wrote, for the clients on /ws/herdr.
    app.post('/__alma_go/herdr/pins', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { tabs, workspaces } = asRecord(req.body);
        const strings = (v: unknown): v is string[] => Array.isArray(v) && v.every(x => typeof x === 'string');
        if (!strings(tabs) || (workspaces !== undefined && !strings(workspaces))) return res.status(400).json({ error: 'bad bridge request' });
        res.json({ found: herdrPinsForGo(tabs, workspaces) });
    });

    // The thread groups map Go just wrote, for the clients on /ws/herdr.
    app.post('/__alma_go/herdr/groups', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { groups } = asRecord(req.body);
        if (!groups || typeof groups !== 'object' || Array.isArray(groups)) return res.status(400).json({ error: 'bad bridge request' });
        res.json({ found: herdrGroupsForGo(groups) });
    });

    // The later tabs map Go just wrote, for the clients on /ws/herdr.
    app.post('/__alma_go/herdr/later', (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const { tabs } = asRecord(req.body);
        if (!tabs || typeof tabs !== 'object' || Array.isArray(tabs)) return res.status(400).json({ error: 'bad bridge request' });
        res.json({ found: herdrLaterForGo(tabs) });
    });
}

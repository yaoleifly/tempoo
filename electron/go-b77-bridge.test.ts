import type { AddressInfo } from 'node:net';
import express from 'express';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

const { herdrMutesForGo } = vi.hoisted(() => ({ herdrMutesForGo: vi.fn(() => true) }));
vi.mock('./herdr', () => ({ herdrMutesForGo, herdrPinsForGo: vi.fn(), herdrGroupsForGo: vi.fn(), herdrLaterForGo: vi.fn(), herdrPaneCwdForGo: vi.fn(), herdrPhoneRpcForGo: vi.fn() }));
vi.mock('./hooks/hooksManager', () => ({ hooksManager: {} }));
vi.mock('./bunPath', () => ({ resolveBunPath: vi.fn() }));

import { registerB33GoBridge } from './go-b33-bridge';

describe('herdr mutes in go mode (B77)', () => {
    let base = '';
    let server: import('node:http').Server;

    beforeAll(async () => {
        const app = express();
        app.use(express.json());
        registerB33GoBridge(app, req => req.headers['x-alma-go-secret'] === 's3cret');
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());

    const post = (body: unknown, secret = 's3cret') =>
        fetch(`${base}/__alma_go/herdr/mutes`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });

    it('refuses a caller without the secret and a malformed list', async () => {
        expect((await post({ workspaces: [], tabs: [] }, 'nope')).status).toBe(403);
        expect((await post({ workspaces: ['a'] })).status).toBe(400);
        expect((await post({ workspaces: ['a', 1], tabs: [] })).status).toBe(400);
        expect(herdrMutesForGo).not.toHaveBeenCalled();
    });

    it('hands the list to the herdr service', async () => {
        expect(await (await post({ workspaces: ['w1'], tabs: ['t1', 't2'] })).json()).toEqual({ found: true });
        expect(herdrMutesForGo).toHaveBeenCalledWith({ workspaces: ['w1'], tabs: ['t1', 't2'] });
        herdrMutesForGo.mockReturnValueOnce(false);
        expect(await (await post({ workspaces: [], tabs: [] })).json()).toEqual({ found: false });
    });
});

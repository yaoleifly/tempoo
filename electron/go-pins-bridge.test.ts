import type { AddressInfo } from 'node:net';
import express from 'express';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

const { herdrPinsForGo, herdrGroupsForGo, herdrLaterForGo } = vi.hoisted(() => ({
    herdrPinsForGo: vi.fn(() => true),
    herdrGroupsForGo: vi.fn(() => true),
    herdrLaterForGo: vi.fn(() => true),
}));
vi.mock('./herdr', () => ({
    herdrPinsForGo,
    herdrGroupsForGo,
    herdrLaterForGo,
    herdrMutesForGo: vi.fn(),
    herdrPaneCwdForGo: vi.fn(),
    herdrPhoneRpcForGo: vi.fn(),
}));
vi.mock('./hooks/hooksManager', () => ({ hooksManager: {} }));
vi.mock('./bunPath', () => ({ resolveBunPath: vi.fn() }));

import { registerB33GoBridge } from './go-b33-bridge';

describe('herdr pins in go mode', () => {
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
        fetch(`${base}/__alma_go/herdr/pins`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });

    it('refuses a caller without the secret and a malformed list', async () => {
        expect((await post({ tabs: [] }, 'nope')).status).toBe(403);
        expect((await post({})).status).toBe(400);
        expect((await post({ tabs: ['a', 1] })).status).toBe(400);
        expect((await post({ tabs: [], workspaces: ['w1', 2] })).status).toBe(400);
        expect(herdrPinsForGo).not.toHaveBeenCalled();
    });

    it('hands the list to the herdr service', async () => {
        expect(await (await post({ tabs: ['t2', 't1'], workspaces: ['w2', 'w1'] })).json()).toEqual({ found: true });
        expect(herdrPinsForGo).toHaveBeenCalledWith(['t2', 't1'], ['w2', 'w1']);
        herdrPinsForGo.mockReturnValueOnce(false);
        expect(await (await post({ tabs: [] })).json()).toEqual({ found: false });
        expect(herdrPinsForGo).toHaveBeenLastCalledWith([], undefined);
    });

    const postGroups = (body: unknown, secret = 's3cret') =>
        fetch(`${base}/__alma_go/herdr/groups`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });

    it('forwards herdr groups to the herdr service and rejects malformed bodies', async () => {
        expect((await postGroups({ groups: {} }, 'nope')).status).toBe(403);
        expect((await postGroups({})).status).toBe(400);
        expect((await postGroups({ groups: ['bad'] })).status).toBe(400);
        expect(herdrGroupsForGo).not.toHaveBeenCalled();

        const payload = { 'w1:t1': { id: 'grp_a', name: 'Alpha' } };
        expect(await (await postGroups({ groups: payload })).json()).toEqual({ found: true });
        expect(herdrGroupsForGo).toHaveBeenCalledWith(payload);
        herdrGroupsForGo.mockReturnValueOnce(false);
        expect(await (await postGroups({ groups: {} })).json()).toEqual({ found: false });
    });

    const postLater = (body: unknown, secret = 's3cret') =>
        fetch(`${base}/__alma_go/herdr/later`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });

    it('forwards herdr later tabs to the herdr service and rejects malformed bodies', async () => {
        expect((await postLater({ tabs: {} }, 'nope')).status).toBe(403);
        expect((await postLater({})).status).toBe(400);
        expect((await postLater({ tabs: ['bad'] })).status).toBe(400);
        expect(herdrLaterForGo).not.toHaveBeenCalled();

        const payload = { 'w1:t1': 1_900_000_000_000 };
        expect(await (await postLater({ tabs: payload })).json()).toEqual({ found: true });
        expect(herdrLaterForGo).toHaveBeenCalledWith(payload);
        herdrLaterForGo.mockReturnValueOnce(false);
        expect(await (await postLater({ tabs: {} })).json()).toEqual({ found: false });
    });
});

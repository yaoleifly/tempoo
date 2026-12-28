import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterEach, describe, expect, it } from 'vitest';
import { useGoCallFrame } from './go-call-frame';
import { createSnapshotInGo, useGoSnapshot } from './go-snapshot';

async function fakeGo(status: number, answer: unknown) {
    let got: any;
    const server = http.createServer((rq, rs) => {
        let body = '';
        rq.on('data', c => (body += c));
        rq.on('end', () => {
            expect(rq.url).toBe('/__alma_go/turn/snapshot');
            expect(rq.headers['x-alma-go-secret']).toBe('sec');
            got = JSON.parse(body);
            rs.writeHead(status, { 'Content-Type': 'application/json' });
            rs.end(JSON.stringify(answer));
        });
    });
    await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
    useGoSnapshot(`http://127.0.0.1:${(server.address() as AddressInfo).port}`, 'sec');
    return { body: () => got, close: () => new Promise<void>(r => server.close(() => r())) };
}

afterEach(() => useGoSnapshot('', ''));

describe('go-snapshot (turn begin S2)', () => {
    it('is off without a server', async () => {
        expect(await createSnapshotInGo('/w', 'm')).toBeUndefined();
    });

    it("returns Go's snapshot", async () => {
        const go = await fakeGo(200, { snapshot: { id: 'abc', timestamp: 't', parentId: null } });
        try {
            expect(await createSnapshotInGo('/w', 'before response to user message: 1')).toEqual({ id: 'abc' });
            expect(go.body()).toEqual({ workspacePath: '/w', message: 'before response to user message: 1' });
        } finally {
            await go.close();
        }
    });

    it("throws Go's failure as the caller's own", async () => {
        const go = await fakeGo(200, { error: 'Workspace /w has more than 100000 files; snapshots are off for it' });
        try {
            await expect(createSnapshotInGo('/w', 'm')).rejects.toThrow('more than 100000 files');
        } finally {
            await go.close();
        }
    });

    it('leaves a folder alone that Go gave no answer about', async () => {
        useGoSnapshot('http://127.0.0.1:1', 'sec');
        useGoCallFrame(() => Promise.reject(new Error('go_call /__alma_go/turn/snapshot: no answer from Go')));
        try {
            await expect(createSnapshotInGo('/w', 'm')).rejects.toThrow('no answer from Go');
        } finally {
            useGoCallFrame(null);
        }
    });

    it('hands a fallback, a bad answer or a failed call back to the caller', async () => {
        for (const [status, answer] of [
            [200, { fallback: 'body' }],
            [200, {}],
            [500, { error: 'x' }],
        ] as const) {
            const go = await fakeGo(status, answer);
            try {
                expect(await createSnapshotInGo('/w', 'm')).toBeUndefined();
            } finally {
                await go.close();
            }
        }
    });
});

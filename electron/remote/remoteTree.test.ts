import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { gunzipSync } from 'node:zlib';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import type { FileTreeNode } from '../fileWatcher';

describe('remote sidebar tree protocol', () => {
    let dir: string, child: ChildProcessWithoutNullStreams;
    let seq = 0;
    const pending = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();
    const rpc = <T = unknown>(method: string, params: object) =>
        new Promise<T>((resolve, reject) => {
            const id = ++seq;
            pending.set(id, { resolve: value => resolve(value as T), reject });
            child.stdin.write(JSON.stringify({ id, method, params }) + '\n');
        });
    beforeAll(async () => {
        dir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-remote-tree-'));
        for (const name of ['a-big', 'z-sibling', '.alma-snapshots', '.git', '.hidden']) await fs.mkdir(path.join(dir, name));
        await Promise.all(Array.from({ length: 25 }, (_, i) => fs.writeFile(path.join(dir, 'a-big', `f${i}.txt`), 'test')));
        await fs.writeFile(path.join(dir, 'z-sibling', 'ok.txt'), 'hello');
        await fs.writeFile(path.join(dir, 'root.txt'), 'root');
        child = spawn(process.execPath, [path.resolve('electron/remote/alma-remote-daemon.mjs'), '--stdio']);
        child.stderr.resume();
        readline.createInterface({ input: child.stdout }).on('line', line => {
            const msg = JSON.parse(line),
                call = pending.get(msg.id);
            if (!call) return;
            pending.delete(msg.id);
            if (msg.error) call.reject(new Error(msg.error.message));
            else call.resolve(msg.result);
        });
        child.on('close', () => {
            for (const p of pending.values()) p.reject(new Error('helper closed'));
            pending.clear();
        });
    });
    afterAll(async () => {
        child?.kill();
        await fs.rm(dir, { recursive: true, force: true });
    });

    it('caps breadth-first without losing later top-level siblings, and omits optional per-file stats by default', async () => {
        const nodes = await rpc<FileTreeNode[]>('tree', { path: dir, maxEntries: 5, showHidden: true });
        const flat = (xs: FileTreeNode[]): FileTreeNode[] => xs.flatMap(n => [n, ...flat(n.children ?? [])]);
        const all = flat(nodes);
        expect(all).toHaveLength(5);
        expect(nodes.map(n => n.name)).toEqual(['.hidden', 'a-big', 'z-sibling', 'root.txt']);
        expect(all.some(n => n.name === '.alma-snapshots' || n.name === '.git')).toBe(false);
        expect(all.filter(n => n.type === 'file').every(n => n.size === undefined)).toBe(true);
    });
    it('honors shallow reads and explicit stat requests without changing the tree wire format', async () => {
        const nodes = await rpc<FileTreeNode[]>('tree', { path: dir, maxDepth: 1, skipFileStat: false });
        expect(nodes.map(n => n.name)).toEqual(['a-big', 'z-sibling', 'root.txt']);
        expect(nodes.filter(n => n.type === 'directory').every(n => n.children?.length === 0)).toBe(true);
        expect(nodes.find(n => n.name === 'root.txt')?.size).toBe(4);
    });
    it('returns within a small scan budget and continues answering later RPCs', async () => {
        const started = Date.now();
        expect(Array.isArray(await rpc('tree', { path: dir, timeBudgetMs: 0.001 }))).toBe(true);
        expect(Date.now() - started).toBeLessThan(1000);
        expect(await rpc('hello', {})).toMatchObject({ platform: process.platform });
        await expect(rpc('tree', { path: path.join(dir, 'missing') })).rejects.toThrow('ENOENT');
        expect(await rpc('hello', {})).toMatchObject({ platform: process.platform });
    });

    it('compresses the tree only when requested, keeping the existing node format', async () => {
        const packed = await rpc<{ encoding: string; b64: string }>('tree', { path: dir, compression: 'gzip' });
        expect(packed.encoding).toBe('gzip');
        const plain = gunzipSync(Buffer.from(packed.b64, 'base64')).toString('utf8');
        expect(JSON.parse(plain)).toEqual(await rpc('tree', { path: dir }));
        expect(packed.b64.length).toBeLessThan(plain.length);
    });
});

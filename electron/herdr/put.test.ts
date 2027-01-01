import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { HerdrRpcError } from './client';
import { placePut } from './index';

describe('placePut', () => {
    let root: string;
    let src: string;
    const noCore = () => Promise.reject(new Error('no core'));
    const part = (text: string) => {
        fs.writeFileSync(src, text);
        return src;
    };
    beforeEach(() => {
        root = fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-put-'));
        src = path.join(root, 'part');
    });
    afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

    it("lands in the pane's folder and keeps a name that is taken", async () => {
        const cwd = path.join(root, 'proj');
        fs.mkdirSync(cwd);
        fs.writeFileSync(path.join(cwd, 'a.pdf'), 'old');
        const r = await placePut({ file: part('new'), bytes: 3, name: 'a.pdf', pane: 'w1:p1', to: '', cwd, machine: null, coreCall: noCore });
        expect(r).toEqual({ path: path.join(cwd, 'a (1).pdf'), bytes: 3 });
        expect(fs.readFileSync(path.join(cwd, 'a.pdf'), 'utf8')).toBe('old');
        expect(fs.readFileSync(path.join(cwd, 'a (1).pdf'), 'utf8')).toBe('new');
        expect(fs.existsSync(src)).toBe(false);
    });

    it('takes --to from the pane folder, from ~, or absolute', async () => {
        const cwd = path.join(root, 'proj');
        const r1 = await placePut({ file: part('x'), bytes: 1, name: 'x.txt', pane: 'p', to: 'assets', cwd, machine: null, coreCall: noCore });
        expect('path' in r1 && r1.path).toBe(path.join(cwd, 'assets', 'x.txt'));
        const r2 = await placePut({ file: part('x'), bytes: 1, name: 'x.txt', pane: 'p', to: '~/in', cwd, machine: null, coreCall: noCore, home: root });
        expect('path' in r2 && r2.path).toBe(path.join(root, 'in', 'x.txt'));
        const abs = path.join(root, 'abs');
        const r3 = await placePut({ file: part('x'), bytes: 1, name: 'x.txt', pane: 'p', to: abs, cwd: null, machine: null, coreCall: noCore });
        expect('path' in r3 && r3.path).toBe(path.join(abs, 'x.txt'));
    });

    it('asks for --to when the pane has no folder', async () => {
        const r = await placePut({ file: part('x'), bytes: 1, name: 'x.txt', pane: 'p', to: '', cwd: null, machine: null, coreCall: noCore });
        expect('error' in r && r.error).toBe('no_folder');
        expect(fs.existsSync(src)).toBe(false);
    });

    it("writes through herdr-core's file.write for a pane on another machine", async () => {
        const calls: [string, Record<string, unknown>][] = [];
        const coreCall = async (method: string, params: Record<string, unknown>) => {
            calls.push([method, params]);
            if (method === 'file.read') {
                if (params.path === '/home/u/proj/a.txt') return { data: '' };
                throw new HerdrRpcError('not_found', 'no such file');
            }
            return { path: params.path };
        };
        const r = await placePut({ file: part('hi'), bytes: 2, name: 'a.txt', pane: 'hc:box/t3', to: '', cwd: '/home/u/proj', machine: 'box', coreCall });
        expect(r).toEqual({ path: '/home/u/proj/a (1).txt', bytes: 2, machine: 'box' });
        const write = calls.find(c => c[0] === 'file.write')!;
        expect(write[1]).toEqual({ on: 'box', path: '/home/u/proj/a (1).txt', data: Buffer.from('hi').toString('base64') });
    });

    it('streams a remote file over 8 MB in 4 MB chunks via machine.exec', async () => {
        const big = Buffer.alloc(9 * 1024 * 1024, 0x42);
        fs.writeFileSync(src, big);
        let chunks = 0;
        const coreCall = async (method: string, params: Record<string, unknown>) => {
            if (method === 'file.read') throw new HerdrRpcError('not_found', 'no such file');
            if (method === 'machine.exec') {
                if (typeof params.input === 'string' && params.input.length > 0) chunks++;
                return { code: 0, stdout: Buffer.from('/home/u/clip.mp4\n').toString('base64') };
            }
            throw new Error(`unexpected ${method}`);
        };
        const r = await placePut({ file: src, bytes: big.length, name: 'clip.mp4', pane: 'hc:box/t3', to: '', cwd: '/home/u', machine: 'box', coreCall });
        expect(r).toEqual({ path: '/home/u/clip.mp4', bytes: big.length, machine: 'box' });
        expect(chunks).toBe(3);
    });

    it('refuses a remote file over 512 MB', async () => {
        const r = await placePut({ file: part('x'), bytes: 513 * 1024 * 1024, name: 'huge.bin', pane: 'hc:box/t3', to: '', cwd: '/home/u', machine: 'box', coreCall: noCore });
        expect('error' in r && r.error).toBe('too_large');
    });
});

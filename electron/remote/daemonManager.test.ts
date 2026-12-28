import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { PassThrough, Writable } from 'node:stream';
import { gzipSync } from 'node:zlib';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { disposeRemoteDaemon, getRemoteDaemon } from './daemonManager';
import { buildSshArgs, execOnHost, resetControlMaster } from './remoteHostService';

vi.mock('node:child_process', () => ({ spawn: vi.fn() }));
vi.mock('./remoteHostService', () => ({
    sshBin: () => 'ssh',
    getRemoteHost: (id: string) => ({ id, name: id, sshTarget: id }),
    buildSshArgs: vi.fn(() => []),
    classifySshError: (s: string) => s,
    execOnHost: vi.fn(async () => ({ stdout: '__ALMA_PRESENT__', stderr: '', exitCode: 0 })),
    reportHostStatus: vi.fn(),
    resetControlMaster: vi.fn(async () => {}),
}));

class Helper extends EventEmitter {
    stdout = new PassThrough();
    stderr = new PassThrough();
    exitCode: number | null = null;
    killed = false;
    requests: { id: number; method: string }[] = [];
    stdin = new Writable({
        write: (chunk, _encoding, done) => {
            const req = JSON.parse(String(chunk));
            this.requests.push(req);
            if (req.method === 'hello') this.reply(req.id, { home: '/home/me', platform: 'linux' });
            done();
        },
    });
    reply(id: number, result: unknown) {
        this.stdout.write(JSON.stringify({ id, result }) + '\n');
    }
    ready() {
        this.stdout.write('{"event":"ready"}\n');
    }
    kill = vi.fn(() => {
        this.killed = true;
        return true;
    });
}

describe('remote file helper lifetime', () => {
    const helpers: Helper[] = [];
    beforeEach(() => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
        vi.clearAllMocks();
        helpers.length = 0;
        vi.mocked(spawn).mockImplementation(() => {
            const h = new Helper();
            helpers.push(h);
            queueMicrotask(() => h.ready());
            return h as unknown as ChildProcessWithoutNullStreams;
        });
    });
    afterEach(() => {
        disposeRemoteDaemon('one');
        disposeRemoteDaemon('two');
        vi.useRealTimers();
    });

    it('retires a timed-out helper and all its pending timers, leaving other hosts and replacement helpers alive', async () => {
        const one = getRemoteDaemon('one'),
            two = getRemoteDaemon('two');
        await one.call('hello');
        await two.call('hello');
        const old = helpers[0],
            other = helpers[1];
        const tree = one.call('tree', {}, 60_000).catch(e => e);
        const peer = one.call('readFile', {}, 120_000).catch(e => e);
        await vi.advanceTimersByTimeAsync(60_000);
        await expect(tree).resolves.toMatchObject({ message: expect.stringContaining('timed out (tree)') });
        await expect(peer).resolves.toMatchObject({ message: expect.stringContaining('timed out (tree)') });
        expect(old.kill).toHaveBeenCalledOnce();
        expect(other.kill).not.toHaveBeenCalled();
        expect(resetControlMaster).not.toHaveBeenCalled();
        await one.call('hello');
        const replacement = helpers[2];
        const read = one.call('stat', {}, 180_000);
        await vi.advanceTimersByTimeAsync(1);
        old.emit('close', 255);
        old.stderr.write('old connection failed');
        old.ready();
        old.reply(old.requests.at(-1)!.id, { stale: true });
        await vi.advanceTimersByTimeAsync(120_000);
        expect(replacement.kill).not.toHaveBeenCalled();
        replacement.reply(replacement.requests.at(-1)!.id, { size: 7 });
        await expect(read).resolves.toEqual({ size: 7 });
        await expect(two.call('hello')).resolves.toMatchObject({ platform: 'linux' });
        expect(resetControlMaster).not.toHaveBeenCalled();
    });

    it('retries a failed start on a connection of its own, leaving the shared one open', async () => {
        let first = true;
        vi.mocked(execOnHost).mockImplementation(async () => {
            if (first) {
                first = false;
                throw new Error('upload timed out');
            }
            return { stdout: '__ALMA_PRESENT__', stderr: '', exitCode: 0 };
        });
        await expect(getRemoteDaemon('one').call('hello')).resolves.toMatchObject({ home: '/home/me' });
        expect(execOnHost).toHaveBeenCalledTimes(2);
        // The first try shares the signed-in connection; only the retry signs in on its own.
        expect(vi.mocked(execOnHost).mock.calls.map(call => call[2])).toMatchObject([
            { independent: true, alone: false },
            { independent: true, alone: true },
        ]);
        expect(buildSshArgs).toHaveBeenCalledWith(expect.anything(), { independent: true, alone: true });
        expect(resetControlMaster).not.toHaveBeenCalled();
    });

    it('clears peers on an ordinary helper exit and recovers on the next file operation', async () => {
        const daemon = getRemoteDaemon('one');
        await daemon.call('hello');
        const pending = daemon.call('tree').catch(e => e);
        await vi.advanceTimersByTimeAsync(1);
        helpers[0].emit('close', 255);
        await expect(pending).resolves.toMatchObject({ message: expect.stringContaining('SSH connection') });
        await daemon.call('hello');
        expect(helpers).toHaveLength(2);
        await vi.advanceTimersByTimeAsync(61_000);
        expect(helpers[1].kill).not.toHaveBeenCalled();
        expect(resetControlMaster).not.toHaveBeenCalled();
    });

    it('decodes negotiated gzip trees, accepts old plain replies, and rejects corrupt data without losing the helper', async () => {
        const d = getRemoteDaemon('one');
        await d.call('hello');
        const h = helpers[0],
            nodes = [{ name: 'src', path: 'src', type: 'directory', children: [] }];
        for (const payload of [{ encoding: 'gzip', b64: gzipSync(JSON.stringify(nodes)).toString('base64') }, nodes]) {
            const tree = d.call('tree');
            await vi.advanceTimersByTimeAsync(1);
            h.reply(h.requests.at(-1)!.id, payload);
            await expect(tree).resolves.toEqual(nodes);
        }
        const corrupt = d.call('tree').catch(e => e);
        await vi.advanceTimersByTimeAsync(1);
        h.reply(h.requests.at(-1)!.id, { encoding: 'gzip', b64: 'broken' });
        expect(await corrupt).toBeInstanceOf(Error);
        await d.call('hello');
        expect(h.kill).not.toHaveBeenCalled();
    });
});

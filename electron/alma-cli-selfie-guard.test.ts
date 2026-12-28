import { execFile } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

async function runCli(args: string[], env: Record<string, string | undefined>) {
    const mergedEnv: Record<string, string | undefined> = { ...process.env, ...env };
    for (const [k, v] of Object.entries(mergedEnv)) {
        if (v === undefined) delete mergedEnv[k];
    }
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, ...args], { env: mergedEnv as NodeJS.ProcessEnv });
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stdout?: string; stderr?: string };
        return { code: e.code ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('alma send selfie album privacy guard', () => {
    let server: http.Server;
    let baseUrl: string;
    let tmpHome: string;
    let selfieFile: string;
    let dotDotSelfieFile: string;
    let linkedSelfieFile: string;
    let siblingFile: string;

    beforeAll(async () => {
        tmpHome = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-selfie-guard-'));
        const selfieDir = path.join(tmpHome, '.config', 'alma', 'selfies');
        const siblingDir = path.join(tmpHome, '.config', 'alma', 'selfies-public');
        const linkedDir = path.join(tmpHome, 'linked-selfies');
        fs.mkdirSync(selfieDir, { recursive: true });
        fs.mkdirSync(siblingDir, { recursive: true });
        selfieFile = path.join(selfieDir, 'private.png');
        dotDotSelfieFile = path.join(selfieDir, '..private.png');
        siblingFile = path.join(siblingDir, 'public.png');
        fs.writeFileSync(selfieFile, 'fake-png');
        fs.writeFileSync(dotDotSelfieFile, 'fake-png');
        fs.writeFileSync(siblingFile, 'fake-png');
        fs.symlinkSync(selfieDir, linkedDir, process.platform === 'win32' ? 'junction' : 'dir');
        linkedSelfieFile = path.join(linkedDir, 'private.png');

        server = http.createServer((req, res) => {
            res.setHeader('Content-Type', 'application/json');
            if (req.url === '/api/settings') {
                res.end(JSON.stringify({ telegram: { ownerId: '11111' } }));
                return;
            }
            res.end(JSON.stringify({ ok: true }));
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        const addr = server.address();
        if (!addr || typeof addr === 'string') throw new Error('no port');
        baseUrl = `http://127.0.0.1:${addr.port}`;
    });

    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
        fs.rmSync(tmpHome, { recursive: true, force: true });
    });

    const envForHome = () =>
        process.platform === 'win32'
            ? { ALMA_API_URL: baseUrl, HOME: undefined, USERPROFILE: tmpHome }
            : { ALMA_API_URL: baseUrl, HOME: tmpHome };

    it('blocks sending selfie album photos to non-owner chats even when HOME is unset on Windows', async () => {
        const target = process.platform === 'win32' ? selfieFile.toLowerCase() : selfieFile;
        const { code, stderr } = await runCli(['send', 'photo', '--chat', '99999', target], envForHome());
        expect(code).toBe(1);
        expect(stderr).toContain('BLOCKED: Cannot send selfie album photos to non-owner chats');
    });

    it('blocks ..-prefixed filenames inside the selfie album', async () => {
        const { code, stderr } = await runCli(['send', 'photo', '--chat', '99999', dotDotSelfieFile], envForHome());
        expect(code).toBe(1);
        expect(stderr).toContain('BLOCKED: Cannot send selfie album photos to non-owner chats');
    });

    it('blocks symlinked or junctioned paths pointing into the selfie album', async () => {
        const { code, stderr } = await runCli(['send', 'photo', '--chat', '99999', linkedSelfieFile], envForHome());
        expect(code).toBe(1);
        expect(stderr).toContain('BLOCKED: Cannot send selfie album photos to non-owner chats');
    });

    it('allows sending selfie album photos to the owner chat', async () => {
        const { code } = await runCli(['send', 'photo', '--chat', '11111', selfieFile], envForHome());
        expect(code).toBe(0);
    });

    it('does not block sibling directories sharing the selfies prefix', async () => {
        const { code } = await runCli(['send', 'photo', '--chat', '99999', siblingFile], envForHome());
        expect(code).toBe(0);
    });
});

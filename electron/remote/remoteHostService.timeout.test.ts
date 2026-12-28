import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { browseDirectory, browseScript, execOnHost, getHostStatus, sshTimeouts, testConnection, windowsProbe } from './remoteHostService';

const hosts = vi.hoisted(
    (): Record<string, { id: string; name: string; sshTarget: string; port: number | null; identityFile: string | null }> => ({
        slow: { id: 'slow', name: 'box', sshTarget: 'u@h-slow', port: 2222, identityFile: null },
        signin: { id: 'signin', name: 'box', sshTarget: 'u@h-signin', port: null, identityFile: null },
        win: { id: 'win', name: 'pc', sshTarget: 'me@h-win', port: null, identityFile: null },
        ok: { id: 'ok', name: 'mac', sshTarget: 'me@h-ok', port: null, identityFile: null },
    })
);
vi.mock('../database-sqlite', () => ({ databaseService: { getRemoteHostById: (id: string) => hosts[id] } }));

// A master is up while $FAKE_SSH_MASTER exists; *-slow never answers,
// *-signin signs in after 0.5s and then never answers, *-win is a Windows
// OpenSSH whose shell is cmd, *-ok runs the command here.
const fakeSsh = `#!/bin/sh
printf "%s\\n" "$*" >> "$FAKE_SSH_LOG"
case " $* " in
*" -O check "*) [ -f "$FAKE_SSH_MASTER" ] && exit 0; exit 255 ;;
*" -O exit "*) rm -f "$FAKE_SSH_MASTER"; exit 0 ;;
esac
tgt=; prev=
for a; do tgt=$prev; prev=$a; done
case "$tgt" in
*-ok) exec /bin/sh -c "$prev" ;;
*-slow) exec sleep 5 ;;
*-signin) sleep 0.5; : > "$FAKE_SSH_MASTER"; exec sleep 5 ;;
*-win)
	case "$prev" in powershell*) echo __ALMA_WIN__; exit 0 ;; esac
	echo "'sh' is not recognized as an internal or external command," >&2; exit 1 ;;
esac
exit 1
`;

// A run that has to sign in gets more time, and a timeout says where it got
// to and what to do (Discord: signalhill); a Windows host is named as one
// (Discord: tangcuyu).
describe.skipIf(process.platform === 'win32')('remote host ssh timeouts', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-ssh-'));
    const master = path.join(dir, 'master');
    const log = path.join(dir, 'log');
    const env = { ...process.env };
    const grace = sshTimeouts.signInGraceMs;
    const timeoutMs = 300;
    beforeAll(() => {
        fs.writeFileSync(path.join(dir, 'ssh'), fakeSsh, { mode: 0o755 });
        process.env.ALMA_SSH_BIN = path.join(dir, 'ssh');
        process.env.FAKE_SSH_LOG = log;
        process.env.FAKE_SSH_MASTER = master;
        process.env.ALMA_USER_DATA_DIR = path.join(dir, 'ud');
        sshTimeouts.signInGraceMs = 1500;
    });
    afterAll(() => {
        process.env = env;
        sshTimeouts.signInGraceMs = grace;
        fs.rmSync(dir, { recursive: true, force: true });
    });
    const timedOut = async (hostId: string) => {
        const start = Date.now();
        const error = await execOnHost(hostId, 'true', { timeoutMs }).then(
            () => null,
            (e: Error) => e
        );
        expect(error).toBeInstanceOf(Error);
        return { elapsed: Date.now() - start, message: error!.message };
    };
    const waitReset = async () => {
        for (let i = 0; i < 100 && fs.existsSync(master); i++) await new Promise(r => setTimeout(r, 20));
        expect(fs.existsSync(master)).toBe(false);
    };

    it('says sign-in did not finish when no connection came up', async () => {
        const { elapsed, message } = await timedOut('slow');
        expect(elapsed).toBeGreaterThanOrEqual(timeoutMs + 1500);
        expect(message).toContain("Connecting to box over SSH timed out after 2s: sign-in didn't finish");
        expect(message).toContain('Run `ssh -p 2222 u@h-slow` in a terminal');
        expect(message).toContain('UseDNS no');
        expect(getHostStatus('slow')).toMatchObject({ state: 'error', error: 'SSH sign-in timed out after 2s' });
    });

    it('blames the command once signed in, and resets the connection', async () => {
        expect((await timedOut('signin')).message).toContain("connected, but the command didn't finish");
        await waitReset();
        fs.writeFileSync(master, '');
        const { elapsed, message } = await timedOut('slow');
        expect(elapsed).toBeLessThan(timeoutMs + 750);
        expect(message).toContain("SSH command on box timed out after 0s: connected, but the command didn't finish. Alma has reset the connection");
        await waitReset();
    });

    it('names a Windows host instead of "Directory not found"', async () => {
        await expect(browseDirectory('win')).rejects.toThrow(/^pc is a Windows computer: SSH remote projects run sh scripts there/);
        const res = await testConnection('win');
        expect(res.ok).toBe(false);
        expect(res.error).toContain('pair it under Remote Access');
        expect(fs.readFileSync(log, 'utf8')).toContain(`me@h-win ${windowsProbe}`);
        expect(windowsProbe).toBe('powershell -NoProfile -NonInteractive -EncodedCommand VwByAGkAdABlAC0ATwB1AHQAcAB1AHQAIABfAF8AQQBMAE0AQQBfAFcASQBOAF8AXwA=');
    });

    it('lists a folder and tells a missing one by its marker', async () => {
        fs.mkdirSync(path.join(dir, 'p', 'sub'), { recursive: true });
        const res = await browseDirectory('ok', path.join(dir, 'p'));
        expect(res.entries).toEqual([{ name: 'sub', isDirectory: true }]);
        await expect(browseDirectory('ok', path.join(dir, 'nope'))).rejects.toThrow(`Directory not found on remote host: ${path.join(dir, 'nope')}`);
        expect(browseScript('~/a b')).toBe(
            `if cd "$HOME"/'a b' 2>/dev/null; then pwd; echo __ALMA_LS__; ls -1Ap 2>/dev/null; else echo __ALMA_NODIR__; exit 90; fi`
        );
    });

    it("a file helper's timeout leaves the shared connection open, and only its retry signs in alone", async () => {
        fs.writeFileSync(master, '');
        sshTimeouts.signInGraceMs = 0;
        try {
            for (const alone of [false, true]) {
                fs.writeFileSync(log, '');
                const err = await execOnHost('slow', 'true', { timeoutMs: 50, independent: true, alone }).catch(e => e as Error);
                expect(String(err)).toContain('timed out');
                expect(String(err)).not.toContain('reset the connection');
                expect(fs.existsSync(master)).toBe(true);
                const args = fs.readFileSync(log, 'utf8');
                expect(args.includes('ControlMaster=no -o ControlPath=none -p 2222')).toBe(alone);
                expect(args.includes('ControlMaster=auto')).toBe(!alone);
                expect(args).not.toContain('-O exit');
            }
        } finally {
            sshTimeouts.signInGraceMs = 1500;
        }
    });
});

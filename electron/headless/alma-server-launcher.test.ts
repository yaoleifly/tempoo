import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

// The package's launcher (bin/alma-server), run against fake copies of the
// server: each copy's runtime/node is a script that logs which copy ran and
// then does what the copy's `behave` file says.
const LAUNCHER = path.join(path.dirname(fileURLToPath(import.meta.url)), 'alma-server-launcher.sh');

const FAKE_NODE = `#!/bin/sh
root=$(cd "$(dirname "$0")/.." && pwd)
# Read before the log line: a test may remove the copy once it sees that line.
b=$(cat "$root/behave" 2>/dev/null || echo exit0)
echo "$(cat "$root/VERSION") home=$ALMA_SERVER_HOME versions=\${ALMA_SERVER_VERSIONS:-} supervised=\${ALMA_SERVER_SUPERVISED:-} args=$*" >>"$ALMA_TEST_LOG"
case $b in
    install) mv "$ALMA_TEST_PENDING"/* "$ALMA_SERVER_VERSIONS"/ && exit 75 ;;
    sleep)
        trap 'echo term >>"$ALMA_TEST_LOG"; exit 0' TERM
        echo up >>"$ALMA_TEST_LOG"
        while :; do sleep 0.05; done
        ;;
    exit*) exit "\${b#exit}" ;;
esac
`;

let tmp: string;
let log: string;
let pending: string;
let data: string;
let versions: string;
let pkg: string;

beforeEach(() => {
    tmp = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'alma-launcher-')));
    log = path.join(tmp, 'log');
    pending = path.join(tmp, 'pending');
    data = path.join(tmp, 'data');
    versions = path.join(data, 'server', 'versions');
    pkg = path.join(tmp, 'opt', 'alma-server');
    fs.mkdirSync(pending);
    fs.mkdirSync(versions, { recursive: true });
});
afterEach(() => {
    fs.rmSync(tmp, { recursive: true, force: true });
});

function copy(root: string, version: string, behave = 'exit0', extra: { ok?: boolean } = {}): string {
    fs.mkdirSync(path.join(root, 'bin'), { recursive: true });
    fs.mkdirSync(path.join(root, 'runtime'), { recursive: true });
    fs.mkdirSync(path.join(root, 'lib'), { recursive: true });
    fs.copyFileSync(LAUNCHER, path.join(root, 'bin', 'alma-server'));
    fs.chmodSync(path.join(root, 'bin', 'alma-server'), 0o755);
    fs.writeFileSync(path.join(root, 'runtime', 'node'), FAKE_NODE, { mode: 0o755 });
    fs.writeFileSync(path.join(root, 'lib', 'server.mjs'), '');
    fs.writeFileSync(path.join(root, 'VERSION'), `${version}\n`);
    fs.writeFileSync(path.join(root, 'behave'), behave);
    if (extra.ok) fs.writeFileSync(path.join(root, '.ok'), '');
    return root;
}

function launch(args: string[], env: Record<string, string> = {}, onLine?: (line: string, kill: (sig: NodeJS.Signals) => void) => void) {
    return new Promise<{ code: number | null; stderr: string; log: string[] }>((resolve, reject) => {
        const child = spawn(path.join(pkg, 'bin', 'alma-server'), args, {
            cwd: tmp,
            env: { PATH: process.env.PATH ?? '/usr/bin:/bin', HOME: tmp, ALMA_TEST_LOG: log, ALMA_TEST_PENDING: pending, ...env } as unknown as NodeJS.ProcessEnv,
            stdio: ['ignore', 'ignore', 'pipe'],
        });
        let stderr = '';
        child.stderr.on('data', c => (stderr += c));
        let seen = 0;
        const poll = onLine
            ? setInterval(() => {
                  const lines = readLog();
                  for (; seen < lines.length; seen++) onLine(lines[seen], sig => child.kill(sig));
              }, 50)
            : null;
        const timer = setTimeout(() => {
            child.kill('SIGKILL');
            reject(new Error(`launcher timed out; log: ${readLog().join('\n')}`));
        }, 25_000);
        child.on('exit', code => {
            clearTimeout(timer);
            if (poll) clearInterval(poll);
            resolve({ code, stderr, log: readLog() });
        });
    });
}

function readLog(): string[] {
    try {
        return fs.readFileSync(log, 'utf8').trim().split('\n').filter(Boolean);
    } catch {
        return [];
    }
}

const ran = (lines: string[]) => lines.filter(l => /^\d/.test(l)).map(l => l.split(' ')[0]);

describe('alma-server launcher', () => {
    it('runs the newest usable copy, by number, skipping bad and broken ones', async () => {
        copy(pkg, '0.4.1');
        copy(path.join(versions, '0.4.3'), '0.4.3');
        copy(path.join(versions, '0.4.10'), '0.4.10');
        copy(path.join(versions, '0.4.20'), '0.4.20');
        fs.writeFileSync(path.join(versions, '0.4.20.bad'), '');
        copy(path.join(versions, '0.4.30'), '0.4.29'); // VERSION is not its name
        copy(path.join(versions, '0.4.40'), '0.4.40');
        fs.rmSync(path.join(versions, '0.4.40', 'lib', 'server.mjs')); // half there
        fs.mkdirSync(path.join(versions, '.tmp-0.4.50-1-2'));

        const r = await launch(['--data-dir', data]);
        expect(r.code).toBe(0);
        expect(ran(r.log)).toEqual(['0.4.10']);
        // The copy knows it is one, the server where versions go; the
        // supervised flag is the launcher's alone.
        expect(r.log[0]).toContain(`home=${path.join(versions, '0.4.10')} versions=${versions} supervised= args=${path.join(versions, '0.4.10', 'lib', 'server.mjs')} --data-dir ${data}`);
    });

    it("lets a newer package (a new image) win over older downloads, and run other commands from the newest", async () => {
        copy(pkg, '0.5.0');
        copy(path.join(versions, '0.4.10'), '0.4.10');
        const r = await launch(['--version'], { ALMA_DATA_DIR: data });
        expect(r.code).toBe(0);
        expect(ran(r.log)).toEqual(['0.5.0']);
        // Not the server: nothing to supervise, no updater wiring.
        expect(r.log[0]).toContain('versions= ');
    });

    it('finds the data directory the server will use', async () => {
        copy(pkg, '0.4.1');
        const xdg = path.join(tmp, 'xdg');
        copy(path.join(xdg, 'alma', 'server', 'versions', '0.4.2'), '0.4.2');
        expect(ran((await launch(['pair'], { XDG_DATA_HOME: xdg })).log)).toEqual(['0.4.2']);
        fs.rmSync(log);
        expect(ran((await launch(['status', '--data-dir=data'])).log)).toEqual(['0.4.1']); // relative: <cwd>/data, no versions
        fs.rmSync(log);
        copy(path.join(versions, '0.4.3'), '0.4.3');
        expect(ran((await launch(['status', '--data-dir=data'])).log)).toEqual(['0.4.3']);
    });

    it('starts the newest copy again when the server exits with 75', async () => {
        copy(pkg, '0.4.1', 'install');
        copy(path.join(pending, '0.4.2'), '0.4.2', 'exit0');
        const r = await launch(['serve', '--data-dir', data]);
        expect(r.code).toBe(0);
        expect(ran(r.log)).toEqual(['0.4.1', '0.4.2']);
    }, 30_000);

    it('goes on with a downloaded copy when its own was removed under it', async () => {
        copy(pkg, '0.4.9', 'install');
        copy(path.join(pending, '0.4.2'), '0.4.2', 'exit0');
        const r = await launch(['serve', '--data-dir', data], {}, line => {
            if (line.startsWith('0.4.9')) fs.rmSync(pkg, { recursive: true, force: true });
        });
        expect(r.code).toBe(0);
        expect(ran(r.log)).toEqual(['0.4.9', '0.4.2']);
    }, 30_000);

    it('marks a new version that fails before it was up bad, and runs the previous one', async () => {
        copy(pkg, '0.4.1', 'exit0');
        copy(path.join(versions, '0.4.2'), '0.4.2', 'exit1');
        const r = await launch(['--data-dir', data]);
        expect(r.code).toBe(0);
        expect(ran(r.log)).toEqual(['0.4.2', '0.4.1']);
        expect(fs.existsSync(path.join(versions, '0.4.2.bad'))).toBe(true);
        expect(r.stderr).toContain('0.4.2 exited with status 1');
        // And never again.
        fs.rmSync(log);
        expect(ran((await launch(['--data-dir', data])).log)).toEqual(['0.4.1']);
    });

    it('does not blame the new version when the previous one fails the same way', async () => {
        copy(pkg, '0.4.1', 'exit2');
        copy(path.join(versions, '0.4.2'), '0.4.2', 'exit2');
        const r = await launch(['--data-dir', data]);
        expect(r.code).toBe(2);
        expect(ran(r.log)).toEqual(['0.4.2', '0.4.1']);
        expect(fs.existsSync(path.join(versions, '0.4.2.bad'))).toBe(false);
    });

    it("keeps a version that was up (.ok) and passes its exit status on", async () => {
        copy(pkg, '0.4.1');
        copy(path.join(versions, '0.4.2'), '0.4.2', 'exit3', { ok: true });
        const r = await launch(['--data-dir', data]);
        expect(r.code).toBe(3);
        expect(ran(r.log)).toEqual(['0.4.2']);
        expect(fs.existsSync(path.join(versions, '0.4.2.bad'))).toBe(false);
    });

    it('passes SIGTERM to the server and exits with its status', async () => {
        copy(pkg, '0.4.1', 'sleep');
        const r = await launch(['--data-dir', data], {}, (line, kill) => {
            if (line === 'up') kill('SIGTERM');
        });
        expect(r.code).toBe(0);
        expect(r.log).toContain('term');
        expect(ran(r.log)).toEqual(['0.4.1']);
    });
});

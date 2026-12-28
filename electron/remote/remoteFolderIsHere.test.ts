import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { agentLaunch } from '../acp-session-manager';
import { remoteFolderIsHere, sameFolderIdentity } from './remoteHostService';

const hosts = vi.hoisted((): Record<string, { id: string; name: string; sshTarget: string; port: number | null; identityFile: string | null }> => ({
    here: { id: 'here', name: 'box', sshTarget: 'u@h-here', port: null, identityFile: null },
    twin: { id: 'twin', name: 'twin', sshTarget: 'u@h-twin', port: null, identityFile: null },
    down: { id: 'down', name: 'down', sshTarget: 'u@h-down', port: null, identityFile: null },
}));
vi.mock('../database-sqlite', () => ({ databaseService: { getRemoteHostById: (id: string) => hosts[id], getWorkspaceByPath: () => ({ remoteHostId: 'here' }) } }));

// *-here is this machine, *-twin another one with a folder at the same path
// and even the same inode, *-down doesn't answer.
const fakeSsh = `#!/bin/sh
case " $* " in *" -O "*) exit 255 ;; esac
echo asked >> "$FAKE_SSH_LOG"
tgt=; prev=
for a; do tgt=$prev; prev=$a; done
case "$tgt" in
*-here) exec /bin/sh -c "$prev" ;;
*-twin) /bin/sh -c "$prev" | sed '1s/.*/00000000-0000-4000-8000-000000000000/' ;;
*) echo "Connection refused" >&2; exit 255 ;;
esac
`;

// An SSH host that is the machine Alma runs on: its workspaces' folders are
// right here, so a local agent can work in them (Discord: ajian).
describe.skipIf(process.platform === 'win32')('a remote folder that is here', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-here-'));
    const log = path.join(dir, 'log');
    const folder = path.join(dir, "it's a project");
    const env = { ...process.env };
    const asked = () => (fs.existsSync(log) ? fs.readFileSync(log, 'utf8').trim().split('\n').length : 0);
    beforeAll(() => {
        fs.mkdirSync(folder);
        fs.writeFileSync(path.join(dir, 'ssh'), fakeSsh, { mode: 0o755 });
        process.env.ALMA_SSH_BIN = path.join(dir, 'ssh');
        process.env.FAKE_SSH_LOG = log;
        process.env.ALMA_USER_DATA_DIR = path.join(dir, 'ud');
    });
    afterAll(() => {
        process.env = env;
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('is told by the machine and the folder, and asked once', async () => {
        expect(await remoteFolderIsHere('here', folder)).toBe(true);
        const n = asked();
        expect(await remoteFolderIsHere('here', folder)).toBe(true);
        expect(asked()).toBe(n);
    });

    it('is not one on another machine, nor on one that cannot be asked', async () => {
        expect(await remoteFolderIsHere('twin', folder)).toBe(false);
        expect(await remoteFolderIsHere('down', folder)).toBe(false);
    });

    it('does not ask the host about a path that is not here', async () => {
        const n = asked();
        expect(await remoteFolderIsHere('here', path.join(dir, 'missing'))).toBe(false);
        expect(await remoteFolderIsHere('here', path.join(dir, 'ssh'))).toBe(false);
        expect(await remoteFolderIsHere('here', '~/project')).toBe(false);
        expect(asked()).toBe(n);
    });

    // Let through but launched over ssh, the agent would still not be local.
    it('starts its agent here, not over ssh', () => {
        const config = { command: 'agent', args: ['--acp'], cwd: folder } as Parameters<typeof agentLaunch>[0];
        expect(agentLaunch({ ...config, folderHere: true })).toEqual({ command: 'agent', args: ['--acp'] });
        expect(agentLaunch(config).remote).toEqual({ command: 'agent', target: 'box' });
    });

    it('needs both answers whole', () => {
        const id = '6a1f0c0e-1111-4222-8333-444455556666';
        expect(sameFolderIdentity(`${id}\n1:2\n`, `${id}\n1:2\n`)).toBe(true);
        expect(sameFolderIdentity(`${id}\n1:2\n`, `${id}\n1:3\n`)).toBe(false);
        expect(sameFolderIdentity(`${id}\n`, `${id}\n`)).toBe(false);
        expect(sameFolderIdentity('1:2\n', '1:2\n')).toBe(false);
        expect(sameFolderIdentity('', '')).toBe(false);
    });
});

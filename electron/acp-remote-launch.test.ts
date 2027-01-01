import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { pinAgentSpawnCwd, remoteAcpAgentScript, remoteAcpEnvLine, remoteAcpExitHint, remoteAcpSshCommand } from './acp-remote-launch';

// The script as ssh's remote side runs it: `sh -c <script>`, under a HOME whose
// profile talks, as some do.
function runOnHost(script: string, input = '') {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'acp-host-'));
    fs.writeFileSync(path.join(home, '.profile'), 'echo "welcome from the profile"\nexport FROM_PROFILE=yes\n');
    const r = spawnSync('sh', ['-c', script], {
        input,
        encoding: 'utf8',
        env: { PATH: process.env.PATH, HOME: home } as unknown as NodeJS.ProcessEnv,
        cwd: os.tmpdir(),
    });
    return { ...r, home };
}

describe.skipIf(process.platform === 'win32')('an SSH project runs its agent on the host (Discord: tovelo)', () => {
    it("runs in the project's folder, the protocol stream untouched by the profile", () => {
        const project = fs.mkdtempSync(path.join(os.tmpdir(), 'acp-proj-'));
        const r = runOnHost(
            remoteAcpAgentScript(project, 'sh', ['-c', 'echo "{\\"cwd\\":\\"$(pwd -P)\\",\\"p\\":\\"$FROM_PROFILE\\"}"; cat']),
            '{"jsonrpc":"2.0"}\n'
        );
        expect(r.status).toBe(0);
        expect(r.stdout).toBe(`{"cwd":"${fs.realpathSync(project)}","p":"yes"}\n{"jsonrpc":"2.0"}\n`);
        expect(r.stderr).toContain('welcome from the profile');
    });

    it('passes the linked provider env and quotes what it is given', () => {
        const project = fs.mkdtempSync(path.join(os.tmpdir(), "it's a project "));
        const env = { KEY: "s3'cr et", LINES: 'a\\n: b\n\nc: $HOME\n', 'bad-name': 'x' };
        const script = remoteAcpAgentScript(project, 'sh', ['-c', 'printf "%s|%s|%s|" "$KEY" "$LINES" "$1"; cat', 'x', "a b'c"], env);
        const r = runOnHost(script, `${remoteAcpEnvLine(env)}{"jsonrpc":"2.0"}\n`);
        expect(r.stdout).toBe(`s3'cr et|a\\n: b\n\nc: $HOME\n|a b'c|{"jsonrpc":"2.0"}\n`);
    });

    // The command line is in every process list, here and on the host
    // (X: @AHkyQJpDsSME0iw).
    it('keeps the env out of the command line', () => {
        const env = { ANTHROPIC_AUTH_TOKEN: 'sk-made-up', NOTHING: undefined };
        expect(remoteAcpAgentScript('/srv/p', 'agent', [], env)).not.toMatch(/sk-made-up|ANTHROPIC/);
        expect(remoteAcpEnvLine(env)).toBe("export ANTHROPIC_AUTH_TOKEN='sk-made-up'\n");
        expect(remoteAcpEnvLine({ NOTHING: undefined, 'bad-name': 'x' })).toBe('');
        expect(remoteAcpEnvLine()).toBe('');
        // The same words as the Go server's (g279c2e_remote_test.go).
        expect(remoteAcpEnvLine({ A: "it's", B: 'x\ny' })).toBe(
            `alma_nl=$(printf '\\nx'); alma_nl=\${alma_nl%x}; export A='it'\\''s' B='x'"$alma_nl"'y'\n`
        );
    });

    it('a missing folder and a missing agent end with codes that are told apart', () => {
        expect(runOnHost(remoteAcpAgentScript('/nowhere/at/all', 'sh', [])).status).toBe(97);
        expect(runOnHost(remoteAcpAgentScript(os.tmpdir(), 'no-such-agent-here', ['acp'])).status).toBe(127);
        expect(remoteAcpExitHint(127, 'agy', 'wsl')).toMatch(/"agy" was not found on wsl/);
        expect(remoteAcpExitHint(97, 'agy', 'wsl')).toMatch(/not on wsl/);
        expect(remoteAcpExitHint(1, 'agy', 'wsl')).toBeUndefined();
    });

    it('a home-relative folder goes through $HOME', () => {
        const r = runOnHost('true');
        fs.mkdirSync(path.join(r.home, 'proj'));
        const ran = spawnSync('sh', ['-c', remoteAcpAgentScript('~/proj', 'sh', ['-c', 'pwd -P'])], {
            encoding: 'utf8',
            env: { PATH: process.env.PATH, HOME: r.home } as unknown as NodeJS.ProcessEnv,
        });
        expect(ran.stdout.trim()).toBe(fs.realpathSync(path.join(r.home, 'proj')));
    });

    it('is one argument for ssh', () => {
        expect(remoteAcpSshCommand("echo 'x'")).toBe(`sh -c 'echo '\\''x'\\'''`);
    });
});

describe('the ssh process starts in a folder here, the session keeps the host path', () => {
    it('swaps the cwd only for the spawn, on every connect', async () => {
        const seen: Array<string | undefined> = [];
        const model = {
            config: { session: { cwd: '/home/me/proj', mcpServers: [] as unknown[] } },
            async connectClient() {
                seen.push(this.config.session.cwd); // the SDK spawns here, before its first await
                await Promise.resolve();
                seen.push(this.config.session.cwd); // session/new reads it after
            },
        };
        pinAgentSpawnCwd({ languageModel: () => model }, '/Users/me');
        await model.connectClient();
        await model.connectClient();
        expect(seen).toEqual(['/Users/me', '/home/me/proj', '/Users/me', '/home/me/proj']);
        expect(model.config.session).toEqual({ cwd: '/home/me/proj', mcpServers: [] });
    });

    it.skipIf(process.platform === 'win32')('writes what comes first ahead of the protocol, on every connect', async () => {
        const model = {
            config: { session: { cwd: '/home/me/proj', mcpServers: [] as unknown[] } },
            agentProcess: null as ReturnType<typeof spawn> | null,
            async connectClient() {
                this.agentProcess = spawn('cat', [], { stdio: ['pipe', 'pipe', 'inherit'] });
                this.agentProcess.stdin!.write('{"id":1}\n'); // no sooner than the SDK could
                await Promise.resolve();
            },
        };
        pinAgentSpawnCwd({ languageModel: () => model }, '/Users/me', "export A='1'\n");
        for (let i = 0; i < 2; i++) {
            await model.connectClient();
            const child = model.agentProcess!;
            let out = '';
            child.stdout!.on('data', d => (out += d));
            child.stdin!.end();
            await new Promise(done => child.on('close', done));
            expect(out).toBe(`export A='1'\n{"id":1}\n`);
        }
    });

    it.skipIf(process.platform === 'win32')('the SDK starts an agent with its env, the protocol whole', async () => {
        const env = { KEY: 'made up' };
        const seen = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'acp-seen-')), 'seen');
        const agent = `process.stdin.once('data', d => {
            const m = JSON.parse(String(d));
            require('fs').writeFileSync(process.argv[1], process.env.KEY + '|' + m.method);
            console.log(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1, agentCapabilities: {} } }));
        })`;
        const { createACPProvider } = await import('@mcpc-tech/acp-ai-provider');
        const provider = createACPProvider({
            command: 'sh',
            args: ['-c', remoteAcpAgentScript(os.tmpdir(), process.execPath, ['-e', agent, seen], env)],
            session: { cwd: '/home/me/proj', mcpServers: [] },
        });
        pinAgentSpawnCwd(provider, os.tmpdir(), remoteAcpEnvLine(env));
        const model = provider.languageModel() as unknown as { connectClient(): Promise<void>; agentProcess: ReturnType<typeof spawn> };
        await model.connectClient();
        model.agentProcess.kill();
        expect(fs.readFileSync(seen, 'utf8')).toBe('made up|initialize');
    });

    it('leaves a provider it does not know alone', () => {
        expect(() => pinAgentSpawnCwd({}, '/x')).not.toThrow();
        expect(() => pinAgentSpawnCwd(null, '/x')).not.toThrow();
    });
});

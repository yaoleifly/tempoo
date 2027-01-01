import { mkdirSync, mkdtempSync, symlinkSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { BUILTIN_ACP_AGENTS, clearAcpProbeCaches, codexAcpAuthMethodId, codexAcpFlavor, codexKeyLaunch, resolveAcpLaunch } from './acp-launch';

// Codex ACP: the npx fallback ran a bare `@zed-industries/codex-acp`, so a
// stale 0.16.0 in ~/.alma/npm-cache/_npx kept running — deprecated, and
// exiting on start when ~/.codex/config.toml sets reasoning effort "max".

describe('codex-acp launch', () => {
    const savedPath = process.env.PATH;
    afterEach(() => {
        process.env.PATH = savedPath;
        clearAcpProbeCaches();
    });

    it.skipIf(process.platform === 'win32')('falls back to the maintained adapter at its latest release', () => {
        process.env.PATH = mkdtempSync(path.join(os.tmpdir(), 'acp-empty-'));
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@agentclientprotocol/codex-acp@latest']);
        expect(BUILTIN_ACP_AGENTS['codex-acp'].installHint).toBe('npm install -g @agentclientprotocol/codex-acp');
    });

    it.skipIf(process.platform === 'win32')("skips a global install of Zed's deprecated adapter, which has no Fast mode", () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-legacy-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@zed-industries', 'codex-acp', 'bin');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'codex-acp.js'), '#!/usr/bin/env node\n', { mode: 0o755 });
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'codex-acp.js'), path.join(root, 'bin', 'codex-acp'));
        process.env.PATH = path.join(root, 'bin');
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@agentclientprotocol/codex-acp@latest']);
    });

    it.skipIf(process.platform === 'win32')('keeps a global install of the maintained adapter', () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-current-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@agentclientprotocol', 'codex-acp', 'dist');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'index.js'), '#!/usr/bin/env node\n', { mode: 0o755 });
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'index.js'), path.join(root, 'bin', 'codex-acp'));
        process.env.PATH = path.join(root, 'bin');
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('local');
    });

    it('other agents keep their unversioned npx spec', () => {
        expect(BUILTIN_ACP_AGENTS['claude-code-acp'].npxVersion).toBeUndefined();
    });
});

describe('codexAcpFlavor', () => {
    const none = () => '';
    it('reads an npx launch from its package spec', () => {
        expect(codexAcpFlavor('npx', ['-y', '@agentclientprotocol/codex-acp@latest'], none)).toBe('current');
        expect(codexAcpFlavor('npx', ['-y', '@zed-industries/codex-acp'], none)).toBe('legacy');
        expect(codexAcpFlavor('cmd.exe', ['/d', '/s', '/c', 'npx.cmd', '-y', '@agentclientprotocol/codex-acp@latest'], none)).toBe('current');
        expect(codexAcpFlavor('npx', ['-y', 'acp-extension-claude'], none)).toBeNull();
    });

    it('reads an installed bin from where it points', () => {
        expect(
            codexAcpFlavor(
                '/usr/local/bin/codex-acp',
                [],
                () => '/usr/local/lib/node_modules/@agentclientprotocol/codex-acp/dist/index.js\n#!/usr/bin/env node'
            )
        ).toBe('current');
        expect(codexAcpFlavor('/usr/local/bin/codex-acp', [], () => '/usr/local/lib/node_modules/@zed-industries/codex-acp/bin/codex-acp.js')).toBe('legacy');
        expect(codexAcpFlavor('C:\\npm\\node_modules\\@zed-industries\\codex-acp\\node_modules\\x\\bin\\codex-acp.exe', [], none)).toBe('legacy');
        expect(codexAcpFlavor('/opt/bin/codex-acp', [], none)).toBeNull();
        expect(codexAcpFlavor('/opt/bin/other-agent', [], () => '@agentclientprotocol/codex-acp')).toBeNull();
    });

    it.skipIf(process.platform === 'win32')('follows a real global-install symlink', () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-flavor-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@agentclientprotocol', 'codex-acp', 'dist');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'index.js'), '#!/usr/bin/env node\n');
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'index.js'), path.join(root, 'bin', 'codex-acp'));
        expect(codexAcpFlavor(path.join(root, 'bin', 'codex-acp'))).toBe('current');
    });
});

describe('codexAcpAuthMethodId', () => {
    const npxNew = ['npx', ['-y', '@agentclientprotocol/codex-acp@latest']] as const;
    it("maps Zed's ids to the new adapter's", () => {
        expect(codexAcpAuthMethodId('openai-api-key', npxNew[0], [...npxNew[1]])).toBe('api-key');
        expect(codexAcpAuthMethodId('codex-api-key', npxNew[0], [...npxNew[1]])).toBe('api-key');
        expect(codexAcpAuthMethodId('chatgpt', npxNew[0], [...npxNew[1]])).toBe('chat-gpt');
    });

    it('leaves the old adapter, unknown launches and other ids alone', () => {
        expect(codexAcpAuthMethodId('openai-api-key', 'npx', ['-y', '@zed-industries/codex-acp'])).toBe('openai-api-key');
        expect(codexAcpAuthMethodId('openai-api-key', '/opt/bin/codex-acp', [], () => '')).toBe('openai-api-key');
        expect(codexAcpAuthMethodId('oauth-personal', npxNew[0], [...npxNew[1]])).toBe('oauth-personal');
        expect(codexAcpAuthMethodId(undefined, npxNew[0], [...npxNew[1]])).toBeUndefined();
    });
});

// server-go/internal/acpsession/codexkey_test.go has the same cases, with the same JSON.
describe('codexKeyLaunch', () => {
    const none = () => '';
    const npx = ['-y', '@agentclientprotocol/codex-acp@latest'];
    const proxy = 'http://localhost:23001/proxy/p1';
    const config =
        '{"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"http://localhost:23001/proxy/p1","env_key":"OPENAI_API_KEY","wire_api":"responses"}}}';
    const linked = { OPENAI_API_KEY: 'k-test', OPENAI_BASE_URL: proxy };
    let home: string;
    beforeEach(() => {
        for (const name of ['OPENAI_API_KEY', 'CODEX_API_KEY', 'OPENAI_BASE_URL', 'CODEX_CONFIG']) vi.stubEnv(name, '');
        home = mkdtempSync(path.join(os.tmpdir(), 'codex-home-'));
        vi.stubEnv('CODEX_HOME', home);
    });
    afterEach(() => vi.unstubAllEnvs());

    it("hands a linked provider over with the launch and never signs in over the user's Codex login", () => {
        const first = codexKeyLaunch(true, 'openai-api-key', 'npx', npx, linked, none);
        expect(first).toEqual({ args: npx, env: { ...linked, MODEL_PROVIDER: 'alma_linked', CODEX_CONFIG: config } });
        expect(first.authMethodId).toBeUndefined();
        expect(codexKeyLaunch(true, first.authMethodId, 'npx', first.args, first.env, none)).toEqual(first);
    });

    it("gives Zed's old adapter -c", () => {
        const { args, env } = codexKeyLaunch<Record<string, string>>(true, 'openai-api-key', 'npx', ['-y', '@zed-industries/codex-acp'], linked, none);
        expect(args.join(' ')).toBe(
            '-y @zed-industries/codex-acp -c model_provider=alma_linked' +
                ` -c model_providers.alma_linked.name=Alma -c model_providers.alma_linked.base_url=${proxy}` +
                ' -c model_providers.alma_linked.env_key=OPENAI_API_KEY -c model_providers.alma_linked.wire_api=responses'
        );
        expect(env?.CODEX_CONFIG).toBe(config);
    });

    it("keeps the user's own CODEX_CONFIG", () => {
        const own = '{"model_provider":"mine","model_reasoning_effort":"high","model_providers":{"mine":{"name":"M"}}}';
        const merged = codexKeyLaunch<Record<string, string>>(true, 'openai-api-key', 'npx', npx, { ...linked, CODEX_CONFIG: own }, none);
        expect(merged.env?.CODEX_CONFIG).toBe(
            '{"model_provider":"alma_linked","model_reasoning_effort":"high","model_providers":{"mine":{"name":"M"},"alma_linked":{"name":"Alma","base_url":"http://localhost:23001/proxy/p1","env_key":"OPENAI_API_KEY","wire_api":"responses"}}}'
        );
        expect(codexKeyLaunch(true, 'openai-api-key', 'npx', npx, { OPENAI_API_KEY: 'k', CODEX_CONFIG: '[1]' }, none).env).toEqual({
            OPENAI_API_KEY: 'k',
            CODEX_CONFIG: '[1]',
        });
    });

    it("signs in with the user's own key only where there is no ChatGPT login to lose", () => {
        const key: Record<string, string> = { CODEX_API_KEY: 'ck-test' };
        const run = () => codexKeyLaunch(false, 'codex-api-key', 'npx', npx, key, none);
        expect(run()).toEqual({ authMethodId: 'api-key', args: npx, env: key });
        for (const login of ['{"OPENAI_API_KEY":"k"}', 'not json']) {
            writeFileSync(path.join(home, 'auth.json'), login);
            expect(run().authMethodId).toBe('api-key');
        }
        writeFileSync(path.join(home, 'auth.json'), '{"OPENAI_API_KEY":null,"tokens":{"access_token":"x"}}');
        expect(run().authMethodId).toBeUndefined();
        expect(run().env?.CODEX_CONFIG).toBe(
            '{"model_provider":"alma_linked","model_providers":{"alma_linked":{"name":"Alma","base_url":"https://api.openai.com/v1","env_key":"CODEX_API_KEY","wire_api":"responses"}}}'
        );
        expect(codexKeyLaunch(false, 'openai-api-key', 'npx', npx, undefined, none)).toEqual({ args: npx, env: undefined });
    });

    it('leaves other methods and agents alone', () => {
        expect(codexKeyLaunch(false, 'chatgpt', 'npx', npx, undefined, none).authMethodId).toBe('chat-gpt');
        expect(codexKeyLaunch(false, 'openai-api-key', 'other-agent', [], undefined, none)).toEqual({ authMethodId: 'openai-api-key', args: [], env: undefined });
    });
});

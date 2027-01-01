import { mkdtempSync, writeFileSync, chmodSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { BUILTIN_ACP_AGENTS, acpAgentKeyEnv, buildAcpEnv, clearAcpProbeCaches, resolveAcpLaunch } from './acp-launch';
import { acpPermissionToolName } from './acp-permission-tool-name';

// CodeBuddy Code serves ACP itself: `codebuddy --acp` (X: @wsyfree).
describe('CodeBuddy ACP launch', () => {
    const savedPath = process.env.PATH;
    afterEach(() => {
        process.env.PATH = savedPath;
        clearAcpProbeCaches();
    });

    it.skipIf(process.platform === 'win32')('runs the newest @tencent-ai/codebuddy-code through npx when it is not installed', () => {
        process.env.PATH = mkdtempSync(path.join(os.tmpdir(), 'acp-empty-'));
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codebuddy');
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@tencent-ai/codebuddy-code@latest', '--acp']);
        expect(BUILTIN_ACP_AGENTS.codebuddy.installHint).toBe('npm install -g @tencent-ai/codebuddy-code');
    });

    it.skipIf(process.platform === 'win32')('runs the installed codebuddy with --acp', () => {
        const dir = mkdtempSync(path.join(os.tmpdir(), 'acp-codebuddy-'));
        const bin = path.join(dir, 'codebuddy');
        writeFileSync(bin, '#!/bin/sh\n');
        chmodSync(bin, 0o755);
        process.env.PATH = dir;
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codebuddy', ['--acp']);
        expect(launch.launcher).toBe('local');
        expect(launch.args).toEqual(['--acp']);
    });

    it('passes a key pasted on the provider as CODEBUDDY_API_KEY', () => {
        expect(acpAgentKeyEnv('codebuddy', ' ck-1 ')).toEqual({ CODEBUDDY_API_KEY: 'ck-1' });
        expect(buildAcpEnv('/usr/local/bin/codebuddy', acpAgentKeyEnv('codebuddy', 'ck-1'), ['--acp']).CODEBUDDY_API_KEY).toBe('ck-1');
        expect(acpAgentKeyEnv('codebuddy', '')).toBeUndefined();
    });
});

describe('the name a permission card gives a tool', () => {
    it('is the title, else CodeBuddy\'s own name, else the kind', () => {
        expect(acpPermissionToolName({ title: 'Bash', kind: 'execute' })).toBe('Bash');
        expect(acpPermissionToolName({ _meta: { 'codebuddy.ai/toolName': 'Write' } })).toBe('Write');
        expect(acpPermissionToolName({ kind: 'edit', _meta: { 'codebuddy.ai/toolName': 3 } })).toBe('edit');
        expect(acpPermissionToolName({ _meta: null })).toBe('Unknown Tool');
    });
});

import { mkdtempSync, writeFileSync, chmodSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { BUILTIN_ACP_AGENTS, acpAgentKeyEnv, acpAgentModelId, buildAcpEnv, clearAcpProbeCaches, isDshCommand, resolveAcpLaunch } from './acp-launch';

// DeepSeek Harness serves ACP itself: `dsh --profile acp` (Discord: ivan_lu).
describe('DeepSeek Harness ACP launch', () => {
    const savedPath = process.env.PATH;
    afterEach(() => {
        process.env.PATH = savedPath;
        clearAcpProbeCaches();
    });

    it.skipIf(process.platform === 'win32')('runs the newest @deepseek-ai/dsh through npx when it is not installed', () => {
        process.env.PATH = mkdtempSync(path.join(os.tmpdir(), 'acp-empty-'));
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('dsh', ['--profile', 'acp']);
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@deepseek-ai/dsh@latest', '--profile', 'acp']);
        expect(resolveAcpLaunch('dsh').args).toEqual(['-y', '@deepseek-ai/dsh@latest', '--profile', 'acp']);
        expect(BUILTIN_ACP_AGENTS.dsh.installHint).toBe('npm install -g @deepseek-ai/dsh');
    });

    it.skipIf(process.platform === 'win32')('runs the installed dsh bin with --profile acp', () => {
        const dir = mkdtempSync(path.join(os.tmpdir(), 'acp-dsh-'));
        const bin = path.join(dir, 'dsh');
        writeFileSync(bin, '#!/bin/sh\n');
        chmodSync(bin, 0o755);
        process.env.PATH = dir;
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('dsh', ['--profile', 'acp']);
        expect(launch.launcher).toBe('local');
        expect(launch.args).toEqual(['--profile', 'acp']);
    });

    it('passes a key pasted on the provider as DEEPSEEK_API_KEY', () => {
        expect(acpAgentKeyEnv('dsh', ' sk-ds ')).toEqual({ DEEPSEEK_API_KEY: 'sk-ds' });
        expect(buildAcpEnv('/usr/local/bin/dsh', acpAgentKeyEnv('dsh', 'sk-ds'), ['--profile', 'acp']).DEEPSEEK_API_KEY).toBe('sk-ds');
        expect(acpAgentKeyEnv('dsh', '')).toBeUndefined();
    });

    it('recognizes dsh commands across platforms so opaque tuple model IDs are kept verbatim', () => {
        expect(isDshCommand('dsh')).toBe(true);
        expect(isDshCommand('/opt/homebrew/bin/dsh')).toBe(true);
        expect(isDshCommand('C:\\Users\\me\\AppData\\Roaming\\npm\\dsh.cmd')).toBe(true);
        expect(isDshCommand('claude-code-acp')).toBe(false);
    });

    it('asks each agent for a model by the name it goes by there', () => {
        // Display names used as ids are cut to the id…
        expect(acpAgentModelId('claude-code-acp', 'Default (recommended)')).toBe('default');
        expect(acpAgentModelId('claude-code-acp', 'opus[1m]')).toBe('opus[1m]');
        // …and the agents whose own ids look like one keep them.
        expect(acpAgentModelId('/usr/local/bin/agy', 'Gemini 4 Neon (High)')).toBe('Gemini 4 Neon (High)');
        expect(acpAgentModelId('dsh', '["deepseek","V4 (chat)"]')).toBe('["deepseek","V4 (chat)"]');
        expect(acpAgentModelId('pi-acp', 'OpenRouter/x')).toBe('OpenRouter/x');
    });
});

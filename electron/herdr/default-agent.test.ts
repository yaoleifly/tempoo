import { describe, expect, it } from 'vitest';
import { defaultHerdrAgent, herdrAgentForAcpCommand, type CoderAgentProvider } from './default-agent';

const rows: Record<string, CoderAgentProvider> = {
    codex: { type: 'acp', name: 'Codex CLI (ACP)', acpCommand: 'codex-acp' },
    codexNpx: { type: 'acp', name: 'Codex', acpCommand: 'npx', acpArgs: ['-y', '@zed-industries/codex-acp@0.9.0'] },
    codexPath: { type: 'acp', name: 'Codex', acpCommand: 'C:\\Users\\me\\AppData\\Roaming\\npm\\codex-acp.cmd' },
    claude: { type: 'acp', name: 'Claude Code (ACP)', acpCommand: 'claude-code-acp' },
    pi: { type: 'acp', name: 'pi', acpCommand: '/usr/local/bin/pi-acp' },
    gemini: { type: 'acp', name: 'Gemini CLI', acpCommand: 'gemini', acpArgs: ['--experimental-acp'] },
    openai: { type: 'openai', name: 'OpenAI' },
};
const lookup = (id: string) => rows[id];

describe('defaultHerdrAgent', () => {
    it('is Claude Code when the setting is unset, Auto, Claude Code or Built-in', () => {
        for (const v of [undefined, null, '', '  ', '__auto__', '__claude_code__', '__builtin__']) {
            expect(defaultHerdrAgent(v, lookup)).toBe('claude');
        }
    });

    it('follows a Codex coding agent', () => {
        expect(defaultHerdrAgent('codex', lookup)).toBe('codex');
        expect(defaultHerdrAgent('codexNpx', lookup)).toBe('codex');
        expect(defaultHerdrAgent('codexPath', lookup)).toBe('codex');
    });

    it('follows Claude Code and pi over ACP', () => {
        expect(defaultHerdrAgent('claude', lookup)).toBe('claude');
        expect(defaultHerdrAgent('pi', lookup)).toBe('pi');
    });

    it('is Claude Code for an agent herdr has no name for, a non-ACP or missing provider, or a failing lookup', () => {
        expect(defaultHerdrAgent('gemini', lookup)).toBe('claude');
        expect(defaultHerdrAgent('openai', lookup)).toBe('claude');
        expect(defaultHerdrAgent('gone', lookup)).toBe('claude');
        expect(
            defaultHerdrAgent('codex', () => {
                throw new Error('db closed');
            })
        ).toBe('claude');
    });

    it('switching the setting back to Claude Code moves the default back', () => {
        expect(defaultHerdrAgent('codex', lookup)).toBe('codex');
        expect(defaultHerdrAgent('__claude_code__', lookup)).toBe('claude');
    });
});

describe('herdrAgentForAcpCommand', () => {
    it('reads the agent from the command or its npx package', () => {
        expect(herdrAgentForAcpCommand('codex-acp')).toBe('codex');
        expect(herdrAgentForAcpCommand('npx', ['-y', '@zed-industries/codex-acp'])).toBe('codex');
        expect(herdrAgentForAcpCommand('npx', ['-y', '@agentclientprotocol/codex-acp@latest'])).toBe('codex');
        expect(herdrAgentForAcpCommand('acp-extension-claude')).toBe('claude');
        expect(herdrAgentForAcpCommand('gemini', ['--experimental-acp'])).toBeNull();
        expect(herdrAgentForAcpCommand(null)).toBeNull();
    });
});

describe('defaultHerdrAgent on a Mac without Claude Code', () => {
    const only =
        (...have: string[]) =>
        (a: string) =>
            have.includes(a);

    it('Auto opens the agent that is installed: Codex, else pi', () => {
        expect(defaultHerdrAgent('__auto__', lookup, only('codex'))).toBe('codex');
        expect(defaultHerdrAgent(undefined, lookup, only('pi'))).toBe('pi');
        expect(defaultHerdrAgent(undefined, lookup, only('codex', 'pi'))).toBe('codex');
    });

    it('opens agy when it is the only agent here (Discord: 纷扰)', () => {
        expect(defaultHerdrAgent(undefined, lookup, only('agy'))).toBe('agy');
        expect(defaultHerdrAgent('__auto__', lookup, only('agy', 'pi'))).toBe('pi');
        expect(herdrAgentForAcpCommand('agy', ['acp'])).toBe('agy');
        expect(herdrAgentForAcpCommand('codebuddy', ['--acp'])).toBe('codebuddy');
        expect(herdrAgentForAcpCommand('npx', ['-y', '@tencent-ai/codebuddy-code@latest', '--acp'])).toBe('codebuddy');
    });

    it('keeps Claude Code when it is installed, when nothing is, or when it was picked', () => {
        expect(defaultHerdrAgent('__auto__', lookup, only('claude', 'codex'))).toBe('claude');
        expect(defaultHerdrAgent('__auto__', lookup, only())).toBe('claude');
        expect(defaultHerdrAgent('__claude_code__', lookup, only('codex'))).toBe('claude');
        expect(defaultHerdrAgent('claude', lookup, only('codex'))).toBe('claude');
    });

    it('an agent herdr has no name for falls back to the installed one', () => {
        expect(defaultHerdrAgent('gemini', lookup, only('codex'))).toBe('codex');
    });
});

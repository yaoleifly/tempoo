/**
 * The agent `alma herdr new` opens when the caller names none: the one the
 * user picked as their coding agent (Settings → `chat.coderAgentProviderId`),
 * so the herdr skill and the coder-agent dropdown never disagree. Claude Code
 * when that setting is unset, is Auto/Claude Code/Built-in, or names an agent
 * herdr can't run — or, when this Mac has no `claude` at all, the first of
 * Codex, pi and agy it has (a Codex-only user's new chat opened Claude Code,
 * which isn't there; Discord: lzyleo.; agy too, Discord: 纷扰).
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { TaskAgent } from './task';

/** The part of an ACP provider row that says which agent it runs. */
export interface CoderAgentProvider {
    type?: string | null;
    name?: string | null;
    acpCommand?: string | null;
    acpArgs?: string[] | null;
}

const base = (cmd: string) =>
    (cmd.trim().split(/[\\/]/).pop() ?? '')
        .replace(/\.(cmd|exe|ps1)$/i, '')
        .toLowerCase();

/** The herdr agent an ACP command runs (`codex-acp`, `npx -y @zed-industries/codex-acp`, `pi-acp`…), or null. */
export function herdrAgentForAcpCommand(command: string | null | undefined, args: string[] = []): TaskAgent | null {
    const words = [command ?? '', ...args].map(base).filter(Boolean);
    for (const w of words) {
        // `@zed-industries/codex-acp@1.2` → `codex-acp`
        const name = w.replace(/^@[^/]+\//, '').replace(/@[^@]*$/, '');
        if (name === 'codex' || name === 'codex-acp') return 'codex';
        if (name === 'claude' || name === 'claude-code-acp' || name === 'acp-extension-claude' || name === 'claude-agent-acp') return 'claude';
        if (name === 'pi' || name === 'pi-acp') return 'pi';
        if (name === 'agy') return 'agy';
        if (name === 'codebuddy' || name === 'codebuddy-code') return 'codebuddy';
    }
    return null;
}

/**
 * The default herdr agent for a `chat.coderAgentProviderId` value.
 * `provider` looks up an ACP provider row by id.
 */
export function defaultHerdrAgent(
    selection: string | null | undefined,
    provider: (id: string) => CoderAgentProvider | null | undefined,
    installed: (agent: TaskAgent) => boolean = () => true
): TaskAgent {
    const id = selection?.trim();
    if (id === '__claude_code__') return 'claude';
    if (!id || id === '__auto__' || id === '__builtin__') return installedAgent(installed);
    let row: CoderAgentProvider | null | undefined;
    try {
        row = provider(id);
    } catch {
        row = null;
    }
    if (!row || row.type !== 'acp') return installedAgent(installed);
    return herdrAgentForAcpCommand(row.acpCommand, row.acpArgs ?? []) ?? installedAgent(installed);
}

/** Claude Code, unless this Mac lacks it and has Codex, pi or agy. */
function installedAgent(installed: (agent: TaskAgent) => boolean): TaskAgent {
    try {
        if (installed('claude')) return 'claude';
        return (['codex', 'pi', 'agy'] as const).find(a => installed(a)) ?? 'claude';
    } catch {
        return 'claude';
    }
}

/** `<root>/<version>/bin` for each installed Node version (nvm, mise): npm-installed agents live there. */
function versionBins(root: string): string[] {
    try {
        return fs.readdirSync(root).map(v => path.join(root, v, 'bin'));
    } catch {
        return [];
    }
}

const onPathCache = new Map<string, { found: boolean; at: number }>();

/** Whether an agent's command is on PATH or in the folders installers use (a GUI launch has a short PATH). */
export function agentInstalled(agent: TaskAgent): boolean {
    const hit = onPathCache.get(agent);
    if (hit && Date.now() - hit.at < 60_000) return hit.found;
    const home = os.homedir();
    const dirs = [
        ...(process.env.PATH ?? process.env.Path ?? '').split(path.delimiter),
        path.join(home, '.local', 'bin'),
        path.join(home, '.claude', 'local'),
        path.join(home, 'bin'),
        '/usr/local/bin',
        '/opt/homebrew/bin',
        path.join(home, '.bun', 'bin'),
        path.join(home, '.npm-global', 'bin'),
        path.join(home, '.cargo', 'bin'),
        path.join(home, '.volta', 'bin'),
        ...versionBins(path.join(home, '.nvm', 'versions', 'node')),
        ...versionBins(path.join(home, '.local', 'share', 'mise', 'installs', 'node')),
    ].filter(Boolean);
    const names = process.platform === 'win32' ? [`${agent}.exe`, `${agent}.cmd`, `${agent}.ps1`, agent] : [agent];
    const found = dirs.some(d => names.some(n => fs.existsSync(path.join(d, n))));
    onPathCache.set(agent, { found, at: Date.now() });
    return found;
}

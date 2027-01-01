/**
 * Per-pane permission tier for interactive coding agents.
 * Mirrors server-go/internal/herdr/permission_mode.go.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { claudeSettingsLayers, managedSettingsPath } from './claude-models';

export type HerdrPermissionMode = 'ask' | 'bypass';
export type HerdrObservedPermissionMode = 'ask' | 'auto' | 'bypass';

export type PermissionModeAgent = 'claude' | 'codex' | 'agy' | 'pi' | 'omp' | 'opencode' | 'gemini' | 'grok' | 'devin' | 'amp' | 'codebuddy';

/** herdr-core terminal label recording a pi pane's permission tier ("ask" | "bypass"). */
export const PI_PERMISSION_LABEL = 'alma.permission_mode';

const SUPPORTED_AGENTS = new Set<string>(['claude', 'codex', 'agy', 'pi', 'omp', 'opencode', 'gemini', 'grok', 'devin', 'amp', 'codebuddy']);

/** Whether agent supports an interactive ask/bypass permission tier. */
export function supportsPermissionMode(agent: string | null | undefined): agent is PermissionModeAgent {
    return typeof agent === 'string' && SUPPORTED_AGENTS.has(agent);
}

/**
 * The agent's native permission behavior when started with no permission flags
 * outside Alma's control: pi executes tools unconditionally and omp's schema
 * default for tools.approvalMode is "yolo", while all other supported agents
 * prompt by default.
 */
export function defaultPermissionModeForAgent(agent: string | null | undefined): HerdrPermissionMode | undefined {
    if (!supportsPermissionMode(agent)) return undefined;
    return agent === 'pi' || agent === 'omp' ? 'bypass' : 'ask';
}

/** Normalizes a requested permission mode to 'ask' | 'bypass', or undefined for invalid input. */
export function parsePermissionMode(raw: unknown): HerdrPermissionMode | undefined {
    if (typeof raw !== 'string') return undefined;
    const v = raw.trim().toLowerCase();
    if (v === 'ask' || v === 'bypass') return v;
    return undefined;
}

/** Normalizes an observed pane permission mode to 'ask' | 'auto' | 'bypass', or undefined. */
export function parseObservedPermissionMode(raw: unknown): HerdrObservedPermissionMode | undefined {
    if (typeof raw !== 'string') return undefined;
    const v = raw.trim().toLowerCase();
    if (v === 'ask' || v === 'auto' || v === 'bypass') return v;
    return undefined;
}

function isClaudeBypassMode(v: string): boolean {
    const low = v.toLowerCase();
    return low === 'bypasspermissions' || low === 'dontask';
}

function isClaudeAutoMode(v: string): boolean {
    return v.toLowerCase() === 'auto';
}

/** Maps Claude Code's native permissionMode / permissions.defaultMode string to Alma's observed mode. */
export function claudePermissionModeFromRaw(raw: unknown): HerdrObservedPermissionMode | undefined {
    if (typeof raw !== 'string') return undefined;
    const v = raw.trim();
    if (!v) return undefined;
    if (isClaudeBypassMode(v)) return 'bypass';
    if (isClaudeAutoMode(v)) return 'auto';
    const low = v.toLowerCase();
    if (low === 'default' || low === 'plan' || low === 'acceptedits') return 'ask';
    return undefined;
}

/** Reads Claude Code's merged settings layers for permissions.defaultMode. */
export function claudeSettingsPermissionMode(
    configDir: string,
    projectDir: string | null = null,
    managed: string | null = managedSettingsPath()
): HerdrObservedPermissionMode | undefined {
    if (!configDir) return undefined;
    let raw = '';
    for (const layer of claudeSettingsLayers(configDir, projectDir, managed)) {
        const perms = layer.permissions;
        if (!perms || typeof perms !== 'object' || Array.isArray(perms)) continue;
        const dm = (perms as Record<string, unknown>).defaultMode;
        if (typeof dm === 'string' && dm.trim()) raw = dm;
    }
    return claudePermissionModeFromRaw(raw);
}

function isAgyBypassMode(v: string): boolean {
    return v.toLowerCase() === 'auto';
}

function isGrokBypassMode(v: string): boolean {
    const low = v.toLowerCase();
    return low === 'bypasspermissions' || low === 'dontask' || low === 'auto';
}

function parseCodexConfigOverride(kv: string): { key: string; val: string } | undefined {
    const eq = kv.indexOf('=');
    if (eq < 0) return undefined;
    const key = kv.slice(0, eq).trim().toLowerCase();
    if (!key) return undefined;
    let val = kv.slice(eq + 1).trim();
    if (val.length >= 2 && ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'")))) {
        val = val.slice(1, -1);
    }
    return { key, val };
}

function isCodexPermissionConfigKey(key: string): boolean {
    return key === 'approval_policy' || key === 'sandbox_mode' || key === 'features.guardian_approval';
}

function codexConfigOverride(args: readonly string[], i: number): { key: string; val: string; consume: number } | undefined {
    const a = args[i];
    if ((a === '-c' || a === '--config') && i + 1 < args.length) {
        const parsed = parseCodexConfigOverride(args[i + 1]);
        return { key: parsed?.key ?? '', val: parsed?.val ?? '', consume: 2 };
    }
    if (a.startsWith('-c=')) {
        const parsed = parseCodexConfigOverride(a.slice('-c='.length));
        return { key: parsed?.key ?? '', val: parsed?.val ?? '', consume: 1 };
    }
    if (a.startsWith('--config=')) {
        const parsed = parseCodexConfigOverride(a.slice('--config='.length));
        return { key: parsed?.key ?? '', val: parsed?.val ?? '', consume: 1 };
    }
    return undefined;
}

/** Whether args already contain an explicit permission/approval/sandbox CLI flag for agent. */
export function hasExplicitPermissionFlag(agent: string, args: readonly string[] | undefined): boolean {
    const list = args ?? [];
    let flags: string[];
    switch (agent) {
        case 'claude':
            flags = ['--dangerously-skip-permissions', '--permission-mode'];
            break;
        case 'codebuddy':
            flags = ['--dangerously-skip-permissions', '-y', '--permission-mode'];
            break;
        case 'codex':
            flags = ['--dangerously-bypass-approvals-and-sandbox', '--yolo', '--full-auto', '--approve-for-me', '-a', '--ask-for-approval', '-s', '--sandbox'];
            break;
        case 'agy':
            flags = ['--dangerously-skip-permissions', '--mode'];
            break;
        case 'omp':
            flags = ['--auto-approve', '--yolo', '--approval-mode'];
            break;
        case 'pi':
            flags = ['--approve', '-a', '--no-approve', '-na'];
            break;
        case 'opencode':
            flags = ['--auto'];
            break;
        case 'grok':
            flags = ['--always-approve', '--permission-mode'];
            break;
        case 'devin':
            flags = ['--permission-mode'];
            break;
        case 'amp':
            flags = ['--dangerously-allow-all'];
            break;
        case 'gemini':
            flags = ['-y', '--yolo', '--approval-mode'];
            break;
        case 'hermes':
            flags = ['--yolo'];
            break;
        default:
            return false;
    }
    for (let i = 0; i < list.length; i++) {
        const a = list[i];
        if (a === '--') break;
        if (agent === 'codex') {
            const cfg = codexConfigOverride(list, i);
            if (cfg) {
                if (isCodexPermissionConfigKey(cfg.key)) return true;
                i += cfg.consume - 1;
                continue;
            }
        }
        if (flags.some(k => a === k || a.startsWith(`${k}=`))) return true;
    }
    return false;
}

/** Infers 'ask', 'auto' (Claude Code), or 'bypass' from an agent's CLI flag list (without argv[0]). */
export function permissionModeFromArgs(agent: string | null | undefined, args: readonly string[] | undefined): HerdrObservedPermissionMode | undefined {
    if (!supportsPermissionMode(agent)) return undefined;
    const list = args ?? [];
    switch (agent) {
        case 'codebuddy':
        case 'claude': {
            let mode: HerdrObservedPermissionMode = 'ask';
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--dangerously-skip-permissions' || (a === '-y' && agent === 'codebuddy')) return 'bypass';
                if (a === '--permission-mode' && i + 1 < list.length) {
                    const v = list[i + 1];
                    if (isClaudeBypassMode(v)) return 'bypass';
                    mode = isClaudeAutoMode(v) ? 'auto' : 'ask';
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=')) {
                    const v = a.slice('--permission-mode='.length);
                    if (isClaudeBypassMode(v)) return 'bypass';
                    mode = isClaudeAutoMode(v) ? 'auto' : 'ask';
                }
            }
            return mode;
        }
        case 'codex':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--dangerously-bypass-approvals-and-sandbox' || a === '--yolo') return 'bypass';
                const cfg = codexConfigOverride(list, i);
                if (cfg) {
                    if (cfg.key === 'approval_policy' && cfg.val.toLowerCase() === 'never') return 'bypass';
                    i += cfg.consume - 1;
                    continue;
                }
                if ((a === '-a' || a === '--ask-for-approval') && i + 1 < list.length) {
                    if (list[i + 1].toLowerCase() === 'never') return 'bypass';
                    i++;
                    continue;
                }
                if (a.startsWith('-a=') && a.slice('-a='.length).toLowerCase() === 'never') return 'bypass';
                if (a.startsWith('--ask-for-approval=') && a.slice('--ask-for-approval='.length).toLowerCase() === 'never') return 'bypass';
            }
            return 'ask';
        case 'agy':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--dangerously-skip-permissions') return 'bypass';
                if (a === '--mode' && i + 1 < list.length) {
                    if (isAgyBypassMode(list[i + 1])) return 'bypass';
                    i++;
                    continue;
                }
                if (a.startsWith('--mode=')) {
                    if (isAgyBypassMode(a.slice('--mode='.length))) return 'bypass';
                }
            }
            return 'ask';
        case 'omp': {
            let mode: HerdrPermissionMode = 'bypass';
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--auto-approve' || a === '--yolo') return 'bypass';
                if (a === '--approval-mode' && i + 1 < list.length) {
                    mode = list[i + 1].toLowerCase() === 'yolo' ? 'bypass' : 'ask';
                    i++;
                    continue;
                }
                if (a.startsWith('--approval-mode=')) {
                    mode = a.slice('--approval-mode='.length).toLowerCase() === 'yolo' ? 'bypass' : 'ask';
                }
            }
            return mode;
        }
        case 'pi':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--approve' || a === '-a') return 'bypass';
                if (a === '--no-approve' || a === '-na') return 'ask';
            }
            return 'ask';
        case 'opencode':
            for (const a of list) {
                if (a === '--') break;
                if (a === '--auto') return 'bypass';
            }
            return 'ask';
        case 'grok':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--always-approve') return 'bypass';
                if (a === '--permission-mode' && i + 1 < list.length) {
                    if (isGrokBypassMode(list[i + 1])) return 'bypass';
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=')) {
                    if (isGrokBypassMode(a.slice('--permission-mode='.length))) return 'bypass';
                }
            }
            return 'ask';
        case 'devin':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '--permission-mode' && i + 1 < list.length) {
                    if (list[i + 1].toLowerCase() === 'dangerous') return 'bypass';
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=') && a.slice('--permission-mode='.length).toLowerCase() === 'dangerous') return 'bypass';
            }
            return 'ask';
        case 'amp':
            for (const a of list) {
                if (a === '--') break;
                if (a === '--dangerously-allow-all') return 'bypass';
            }
            return 'ask';
        case 'gemini':
            for (let i = 0; i < list.length; i++) {
                const a = list[i];
                if (a === '--') break;
                if (a === '-y' || a === '--yolo') return 'bypass';
                if (a === '--approval-mode' && i + 1 < list.length) {
                    if (list[i + 1].toLowerCase() === 'yolo') return 'bypass';
                    i++;
                    continue;
                }
                if (a.startsWith('--approval-mode=') && a.slice('--approval-mode='.length).toLowerCase() === 'yolo') return 'bypass';
            }
            return 'ask';
    }
}

/** Infers 'ask', 'auto' (Claude Code), or 'bypass' from a process's full argv (skipping argv[0] binary name). */
export function permissionModeFromArgv(agent: string | null | undefined, argv: readonly string[] | undefined): HerdrObservedPermissionMode | undefined {
    if (!supportsPermissionMode(agent)) return undefined;
    const list = argv ?? [];
    if (list.length > 0 && !list[0].startsWith('-')) {
        return permissionModeFromArgs(agent, list.slice(1));
    }
    return permissionModeFromArgs(agent, list);
}

/** Rewrites agent CLI flags to enforce mode ('ask' or 'bypass') while keeping unrelated flags. */
export function applyPermissionMode(agent: string, flags: readonly string[], mode: HerdrPermissionMode): string[] {
    if (!supportsPermissionMode(agent)) return [...flags];
    const out: string[] = [];
    switch (agent) {
        case 'codebuddy':
        case 'claude':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--dangerously-skip-permissions' || (a === '-y' && agent === 'codebuddy')) continue;
                if (a === '--permission-mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || isClaudeBypassMode(v) || isClaudeAutoMode(v)) {
                        i++;
                        continue;
                    }
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=')) {
                    const v = a.slice('--permission-mode='.length);
                    if (mode === 'bypass' || isClaudeBypassMode(v) || isClaudeAutoMode(v)) continue;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--dangerously-skip-permissions');
            return out;
        case 'codex':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--dangerously-bypass-approvals-and-sandbox' || a === '--yolo') continue;
                const cfg = codexConfigOverride(flags, i);
                if (cfg) {
                    if (
                        (mode === 'bypass' && isCodexPermissionConfigKey(cfg.key)) ||
                        (mode !== 'bypass' && cfg.key === 'approval_policy' && cfg.val.toLowerCase() === 'never')
                    ) {
                        i += cfg.consume - 1;
                        continue;
                    }
                    out.push(...flags.slice(i, i + cfg.consume));
                    i += cfg.consume - 1;
                    continue;
                }
                if (mode === 'bypass') {
                    if (a === '--full-auto' || a === '--approve-for-me') continue;
                    if ((a === '-a' || a === '--ask-for-approval' || a === '-s' || a === '--sandbox') && i + 1 < flags.length) {
                        i++;
                        continue;
                    }
                    if (a.startsWith('-a=') || a.startsWith('--ask-for-approval=') || a.startsWith('-s=') || a.startsWith('--sandbox=')) continue;
                } else {
                    if ((a === '-a' || a === '--ask-for-approval') && i + 1 < flags.length) {
                        if (flags[i + 1].toLowerCase() === 'never') {
                            i++;
                            continue;
                        }
                        out.push(a, flags[i + 1]);
                        i++;
                        continue;
                    }
                    if (a.startsWith('-a=') && a.slice('-a='.length).toLowerCase() === 'never') continue;
                    if (a.startsWith('--ask-for-approval=') && a.slice('--ask-for-approval='.length).toLowerCase() === 'never') continue;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--dangerously-bypass-approvals-and-sandbox');
            return out;
        case 'agy':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--dangerously-skip-permissions') continue;
                if (a === '--mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || isAgyBypassMode(v)) {
                        i++;
                        continue;
                    }
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--mode=')) {
                    const v = a.slice('--mode='.length);
                    if (mode === 'bypass' || isAgyBypassMode(v)) continue;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--dangerously-skip-permissions');
            return out;
        case 'omp': {
            let hasAskMode = false;
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--auto-approve' || a === '--yolo') continue;
                if (a === '--approval-mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || v.toLowerCase() === 'yolo') {
                        i++;
                        continue;
                    }
                    hasAskMode = true;
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--approval-mode=')) {
                    const v = a.slice('--approval-mode='.length);
                    if (mode === 'bypass' || v.toLowerCase() === 'yolo') continue;
                    hasAskMode = true;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--auto-approve');
            else if (!hasAskMode) out.unshift('--approval-mode', 'always-ask');
            return out;
        }
        case 'pi':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--approve' || a === '-a' || a === '--no-approve' || a === '-na') continue;
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--approve');
            return out;
        case 'opencode':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--auto') continue;
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--auto');
            return out;
        case 'grok':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--always-approve') continue;
                if (a === '--permission-mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || isGrokBypassMode(v)) {
                        i++;
                        continue;
                    }
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=')) {
                    const v = a.slice('--permission-mode='.length);
                    if (mode === 'bypass' || isGrokBypassMode(v)) continue;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--always-approve');
            return out;
        case 'devin': {
            let hasAskMode = false;
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--permission-mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || v.toLowerCase() === 'dangerous') {
                        i++;
                        continue;
                    }
                    hasAskMode = true;
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--permission-mode=')) {
                    const v = a.slice('--permission-mode='.length);
                    if (mode === 'bypass' || v.toLowerCase() === 'dangerous') continue;
                    hasAskMode = true;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--permission-mode', 'dangerous');
            else if (!hasAskMode) out.unshift('--permission-mode', 'auto');
            return out;
        }
        case 'amp':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '--dangerously-allow-all') continue;
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--dangerously-allow-all');
            return out;
        case 'gemini':
            for (let i = 0; i < flags.length; i++) {
                const a = flags[i];
                if (a === '--') {
                    out.push(...flags.slice(i));
                    break;
                }
                if (a === '-y' || a === '--yolo') continue;
                if (a === '--approval-mode' && i + 1 < flags.length) {
                    const v = flags[i + 1];
                    if (mode === 'bypass' || v.toLowerCase() === 'yolo') {
                        i++;
                        continue;
                    }
                    out.push(a, v);
                    i++;
                    continue;
                }
                if (a.startsWith('--approval-mode=')) {
                    const v = a.slice('--approval-mode='.length);
                    if (mode === 'bypass' || v.toLowerCase() === 'yolo') continue;
                }
                out.push(a);
            }
            if (mode === 'bypass') out.unshift('--yolo');
            return out;
    }
}

/** Directory where per-pane pi permission state files live (`~/.cache/alma/pi-permissions`). */
export function piPermissionsDir(home = os.homedir()): string {
    return path.join(home, '.cache', 'alma', 'pi-permissions');
}

function piPermissionKey(paneOrTerminalId: string): string {
    let id = paneOrTerminalId.trim();
    if (id.startsWith('hc:')) id = id.slice(3);
    // Remote herdr-core addresses ("box/t1") use terminal.label over hc.
    if (!id || id.includes('/')) return '';
    return id.replace(/[^A-Za-z0-9._-]/g, '_');
}

/** Persists a local pi pane's permission tier so alma-live.ts enforces it without custom CLI flags. */
export function writePiPermissionMode(paneOrTerminalId: string, mode: HerdrPermissionMode, home = os.homedir()): void {
    const key = piPermissionKey(paneOrTerminalId);
    if (!key) return;
    try {
        const dir = piPermissionsDir(home);
        fs.mkdirSync(dir, { recursive: true });
        const file = path.join(dir, `${key}.json`);
        const tmp = `${file}.tmp`;
        fs.writeFileSync(tmp, JSON.stringify({ v: 1, mode, at: Date.now() }), { mode: 0o600 });
        fs.renameSync(tmp, file);
    } catch {
        /* best effort */
    }
}

/** Reads a local pi pane's persisted permission tier, or undefined if unset. */
export function readPiPermissionMode(paneOrTerminalId: string, home = os.homedir()): HerdrPermissionMode | undefined {
    const key = piPermissionKey(paneOrTerminalId);
    if (!key) return undefined;
    try {
        const j = JSON.parse(fs.readFileSync(path.join(piPermissionsDir(home), `${key}.json`), 'utf8')) as { mode?: unknown };
        return parsePermissionMode(j?.mode);
    } catch {
        return undefined;
    }
}

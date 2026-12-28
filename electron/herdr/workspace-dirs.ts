import fs from 'fs';
import os from 'os';
import path from 'path';
import { folderFromInput } from './files';

/** How many more folders a workspace keeps at most. */
export const MAX_WORKSPACE_DIRS = 32;

/**
 * The folders a herdr workspace spans besides the one it was opened in: a
 * backend and a frontend repo, a shared library. herdr knows a workspace by
 * its panes' folders only, so they are kept here, in a file, and every agent
 * started in one of the workspace's panes is told about them (--add-dir).
 */
export class HerdrWorkspaceDirs {
    private dirs: Record<string, string[]>;

    constructor(private readonly file: string) {
        this.dirs = HerdrWorkspaceDirs.read(file);
    }

    get(workspaceId: string | undefined | null): string[] {
        return (workspaceId && this.dirs[workspaceId]) || [];
    }

    all(): Record<string, string[]> {
        return { ...this.dirs };
    }

    /** Whether any workspace has folders: when none does, agent.start is passed on untouched. */
    any(): boolean {
        return Object.keys(this.dirs).length > 0;
    }

    set(workspaceId: string, dirs: string[]): string[] {
        if (dirs.length) this.dirs[workspaceId] = dirs;
        else delete this.dirs[workspaceId];
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            fs.writeFileSync(this.file, JSON.stringify(this.dirs));
        } catch {
            /* kept for this run only */
        }
        return this.get(workspaceId);
    }

    private static read(file: string): Record<string, string[]> {
        try {
            const v: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
            const out: Record<string, string[]> = {};
            if (v && typeof v === 'object' && !Array.isArray(v)) {
                for (const [k, list] of Object.entries(v as Record<string, unknown>)) {
                    const dirs = Array.isArray(list) ? list.filter((x): x is string => typeof x === 'string' && !!x) : [];
                    if (dirs.length) out[k] = dirs;
                }
            }
            return out;
        } catch {
            return {};
        }
    }
}

/**
 * The folders another device asked for, as this computer names them (`~/x`
 * under home), without repeats or the workspace's own folder. A folder is
 * not looked for: a workspace may be in WSL or on another computer. Throws
 * on a path that is not absolute.
 */
export function normalizeWorkspaceDirs(input: unknown, mainFolder?: string | null, home = os.homedir(), p: typeof path = path): string[] {
    if (!Array.isArray(input)) throw new Error('dirs must be an array of folder paths');
    const key = (d: string) => {
        const t = d.length > 1 ? d.replace(/[\\/]+$/, '') : d;
        return p.sep === '\\' || process.platform === 'darwin' ? t.toLowerCase() : t;
    };
    const main = mainFolder ? key(mainFolder) : null;
    const out: string[] = [];
    for (const raw of input) {
        if (typeof raw !== 'string') throw new Error('dirs must be an array of folder paths');
        if (!raw.trim()) continue;
        const d = folderFromInput(raw, home, p);
        if (d === null) throw new Error(`Not an absolute path: ${raw}`);
        if (key(d) === main || out.some(o => key(o) === key(d))) continue;
        out.push(d);
    }
    if (out.length > MAX_WORKSPACE_DIRS) throw new Error(`A workspace can have at most ${MAX_WORKSPACE_DIRS} more folders`);
    return out;
}

/**
 * An agent's arguments with the workspace's folders added the way it takes
 * them: Claude Code, Antigravity and Oh My Pi after the rest (Claude's
 * --add-dir takes every word after it), Codex before the rest on a fresh
 * launch. Skip folders already named and agents without this option.
 */
export function withAddDirs(kind: string, args: string[], dirs: string[]): string[] {
    if (!['claude', 'codex', 'agy', 'omp'].includes(kind)) return args;
    // resumeArgs ends in `resume <id>`. Don't put back the folders it removed.
    if (kind === 'codex' && args.at(-2) === 'resume') return args;
    const extra = dirs.filter(d => !args.includes(d)).flatMap(d => ['--add-dir', d]);
    if (!extra.length) return args;
    return kind === 'codex' ? [...extra, ...args] : [...args, ...extra];
}

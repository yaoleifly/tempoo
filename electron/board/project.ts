/**
 * Boards kept in their project (docs/board.md, "Boards in a project").
 *
 * A board with `projectDir` lives in `<projectDir>/.alma/boards.json` as well as
 * in Alma's own boards.json. The project file holds what a team shares through
 * git — the board's name and settings (with its issue sync), its cards' ids,
 * titles, bodies, columns, order, agent/model, issues and times — written with sorted keys, boards and cards
 * sorted by id and two-space indents, so a change is a small diff. What only
 * this computer knows (the chats, last replies, errors, history, files, the
 * workspace/folder overrides, auto-run and follow) stays in Alma's own file.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';

/** Where a project keeps its boards, under its folder. */
export const PROJECT_BOARDS_FILE = path.join('.alma', 'boards.json');
export const PROJECT_FILE_VERSION = 1;

/** The board fields the project file shares (besides `id` and `cards`). */
export const SHARED_BOARD_FIELDS = ['name', 'agent', 'model', 'pause', 'archiveDone', 'worktrees', 'issues', 'projectSync', 'createdAt', 'updatedAt'] as const;
/** The card fields the project file shares (besides `id`). */
export const SHARED_CARD_FIELDS = ['title', 'body', 'column', 'order', 'agent', 'model', 'issue', 'item', 'createdAt', 'updatedAt', 'startedAt', 'finishedAt'] as const;

export const projectFile = (dir: string) => path.join(dir, PROJECT_BOARDS_FILE);

/** `v` with every object's keys sorted, all the way down. */
export function sortKeys(v: unknown): unknown {
    if (Array.isArray(v)) return v.map(sortKeys);
    if (v && typeof v === 'object') {
        const o = v as Record<string, unknown>;
        const out: Record<string, unknown> = {};
        for (const k of Object.keys(o).sort()) if (o[k] !== undefined) out[k] = sortKeys(o[k]);
        return out;
    }
    return v;
}

/** Ids in byte order (Go's sort.Strings): the same order on every computer, whatever its locale. */
export const byId = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

/** The project file's text for these board entries: sorted keys, boards by id, two-space indents, a final newline. */
export function renderProjectFile(boards: Record<string, unknown>[]): string {
    const list = [...boards].sort((a, b) => byId(String(a.id), String(b.id)));
    return `${JSON.stringify(sortKeys({ version: PROJECT_FILE_VERSION, boards: list }), null, 2)}\n`;
}

/** The board entries in a project file's text (entries without an id and a name are left out); null when it is not one. */
export function parseProjectFile(text: string): Record<string, unknown>[] | null {
    let raw: unknown;
    try {
        raw = JSON.parse(text);
    } catch {
        return null;
    }
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
    const boards = (raw as { boards?: unknown }).boards;
    if (!Array.isArray(boards)) return [];
    return boards.filter(
        (b): b is Record<string, unknown> =>
            !!b && typeof b === 'object' && !Array.isArray(b) && typeof (b as { id?: unknown }).id === 'string' && !!(b as { id: string }).id && typeof (b as { name?: unknown }).name === 'string' && !!(b as { name: string }).name
    );
}

/** A folder as given ("~/code/app/"), absolute and without a trailing slash; null when it is not an absolute path. */
export function folderPath(raw: string | undefined): string | null {
    if (!raw) return null;
    let p = raw.trim();
    if (p === '~' || p.startsWith('~/')) p = path.join(os.homedir(), p.slice(1));
    if (!path.isAbsolute(p)) return null;
    p = path.normalize(p);
    while (p.length > 1 && (p.endsWith('/') || p.endsWith('\\')) && !/^[A-Za-z]:[\\/]$/.test(p)) p = p.slice(0, -1);
    return p;
}

export function isDir(p: string): boolean {
    try {
        return fs.statSync(p).isDirectory();
    } catch {
        return false;
    }
}

/** What a file is now (its mtime and size), "" when it is not there: a change means it is read again. */
export function stampOf(file: string): string {
    try {
        const st = fs.statSync(file);
        return `${st.mtimeMs}:${st.size}`;
    } catch {
        return '';
    }
}

export interface WorkspaceFolder {
    id: string;
    label: string;
    folder: string | null;
    /** Its repo's main folder, which a worktree's folder is not. */
    repo: string | null;
}

/** herdr's workspaces and the folder each one's code is in (as herdr/task.ts folderOf: its configured folder or repo, else the folder most of its panes are in). */
export function workspaceFolders(snapshot: unknown): WorkspaceFolder[] {
    const s = (snapshot ?? {}) as {
        workspaces?: { workspace_id?: string; label?: string; folder?: string | null; worktree?: { checkout_path?: string; repo_root?: string } | null }[];
        panes?: { workspace_id?: string; cwd?: string | null }[];
    };
    const trim = (p: string) => (p.length > 1 ? p.replace(/\/+$/, '') || '/' : p);
    const panes = Array.isArray(s.panes) ? s.panes : [];
    return (Array.isArray(s.workspaces) ? s.workspaces : [])
        .filter(w => w && typeof w.workspace_id === 'string')
        .map(w => {
            const root = w.folder || w.worktree?.checkout_path || w.worktree?.repo_root;
            let folder: string | null = root ? trim(root) : null;
            if (!folder) {
                const counts = new Map<string, number>();
                for (const p of panes) if (p?.workspace_id === w.workspace_id && p.cwd) counts.set(trim(p.cwd), (counts.get(trim(p.cwd)) ?? 0) + 1);
                for (const [dir, n] of counts) if (folder === null || n > (counts.get(folder) ?? 0)) folder = dir;
            }
            return { id: w.workspace_id!, label: w.label || w.workspace_id!, folder, repo: w.worktree?.repo_root ? trim(w.worktree.repo_root) : null };
        });
}

/**
 * Where a board's chats run (server-go/internal/board/place.go is the same).
 *
 * A place is kept as a workspace's name, and names repeat and change: with
 * the name alone, a closed workspace's cards went to another one of that
 * name, or to the only one whose name held it. So the folder the workspace
 * had when it was picked is kept beside it (`workspaceFolder`), and it
 * decides which workspace is meant.
 */
import fs from 'fs';
import path from 'path';
import { folderPath, isDir, type WorkspaceFolder } from './project';

/** What a board or a card keeps of where it runs. */
export interface Placed {
    workspace?: string;
    workspaceFolder?: string;
    cwd?: string;
    projectDir?: string;
}

/** A herdr workspace (its name or id, or a path), the folder it had, and a folder of the place's own. */
export interface Place {
    workspace?: string;
    folder?: string;
    cwd?: string;
    /** Whose `workspaceFolder` is filled in once its workspace is found. */
    keep?: Placed;
}

/** What herdr is told; `fresh`: no open workspace was found, so it opens one at `cwd`. */
export interface Target {
    workspace?: string;
    cwd?: string;
    /** The workspace's name, for the chat. */
    name?: string;
    fresh?: boolean;
}

export interface PlaceError {
    error: string;
}

export const noPlace = (p: Place): boolean => !p.workspace && !p.cwd;

export function boardPlace(b: Placed | undefined): Place {
    if (!b) return {};
    // A board kept in a project has the folder its workspace had when it was put there.
    const folder = b.workspaceFolder ?? (b.workspace && !b.cwd ? b.projectDir : undefined);
    return { workspace: b.workspace, folder, cwd: b.cwd, keep: b };
}

/**
 * Where a card's chat runs: its own place whole, else its board's whole, never the workspace of one with the
 * folder of the other. A card with only a folder stays in its board's workspace while that holds it.
 */
export function placeOf(card: Placed, board: Placed | undefined, all: WorkspaceFolder[] = []): Place {
    if (!card.workspace && !card.cwd) return boardPlace(board);
    const own: Place = { workspace: card.workspace, folder: card.workspaceFolder, cwd: card.cwd, keep: card };
    if (own.workspace || !board?.workspace) return own;
    const p = boardPlace(board);
    const ws = findPlace(p, all);
    const folder = (ws && !('error' in ws) && ws.folder) || p.folder;
    if (folder && !holdsFolder(folder, own.cwd)) return own;
    return { ...p, cwd: own.cwd };
}

/** The open workspace a place means, undefined when it is not open, or why it can't be told. */
export function findPlace(p: Place, all: WorkspaceFolder[]): WorkspaceFolder | PlaceError | undefined {
    if (!p.workspace) return undefined;
    // herdr gives a closed workspace's id to a new one, so an id counts only while its folder agrees.
    const byId = all.find(w => w.id === p.workspace && (!p.folder || !w.folder || relatedFolders(p.folder, w.folder)));
    if (byId) return byId;
    const name = p.workspace.trim().toLowerCase();
    const named = all.filter(w => w.label.trim().toLowerCase() === name);
    if (p.folder) {
        return (
            named.find(w => sameFolder(p.folder, w.folder)) ??
            all.find(w => sameFolder(p.folder, w.folder)) ?? // renamed
            named.find(w => !w.folder || relatedFolders(p.folder, w.folder)) // its folder is unknown, or read off where its terminals are now
        );
    }
    if (!named.length) return undefined;
    if (named.slice(1).every(w => sameFolder(named[0].folder, w.folder))) return named[0];
    if (p.cwd) {
        let deepest: WorkspaceFolder | undefined;
        for (const w of named) if (holdsFolder(w.folder, p.cwd) && (!deepest || w.folder!.length > deepest.folder!.length)) deepest = w;
        return deepest;
    }
    return { error: `There are ${named.length} open workspaces called "${p.workspace}". Pick the one meant in the board’s settings (or the card’s).` };
}

export function targetOf(p: Place, all: WorkspaceFolder[]): Target | PlaceError {
    if (!p.workspace || folderPath(p.workspace)) return { workspace: p.workspace, cwd: p.cwd, name: p.workspace };
    if (!all.length) {
        // Not known here: herdr finds it, in the right folder.
        const cwd = p.cwd ?? p.folder;
        return { workspace: p.workspace, cwd, name: p.workspace, ...(cwd ? { fresh: true } : {}) };
    }
    const ws = findPlace(p, all);
    if (ws && 'error' in ws) return ws;
    if (ws) {
        const dir = folderPath(ws.folder ?? undefined);
        if (p.keep && !p.keep.workspaceFolder && dir) p.keep.workspaceFolder = dir;
        return { workspace: ws.id, cwd: p.cwd, name: ws.label };
    }
    if (!p.cwd && !p.folder) return { error: `The workspace "${p.workspace}" is not open any more. Pick another one, or a folder, in the board’s settings (or the card’s).` };
    const cwd = p.cwd ?? p.folder!;
    if (!p.cwd && !isDir(cwd)) return { error: `The workspace "${p.workspace}" is not open, and its folder ${cwd} is not there. Pick another one in the board’s settings (or the card’s).` };
    // A workspace opened there gets its name, unless herdr would take another open one for it: it also goes by a part of a name.
    const name = p.workspace.trim().toLowerCase();
    if (all.some(w => w.label.toLowerCase().includes(name) || holdsFolder(w.folder, cwd))) return { cwd, fresh: true };
    return { workspace: p.workspace, cwd, name: p.workspace, fresh: true };
}

/**
 * The ids of the open workspaces whose chats are a place's: its own one, those of its folder, and its repo's
 * worktrees. undefined is all of them: for no place, and when herdr's workspaces are not known here.
 */
export function spacesOf(p: Place, all: WorkspaceFolder[]): Set<string> | PlaceError | undefined {
    if (noPlace(p) || !all.length) return undefined;
    const ws = findPlace(p, all);
    if (ws && 'error' in ws) return ws;
    const root = ws?.folder || folderPath(p.cwd) || folderPath(p.workspace) || p.folder;
    if (!ws && !root) {
        const t = targetOf(p, all); // says that it is not open
        return 'error' in t ? t : new Set();
    }
    const repo = ws?.repo || root;
    const ids = new Set(ws ? [ws.id] : []);
    for (const w of all) if (holdsFolder(root, w.folder) || relatedFolders(root, w.folder) || sameFolder(repo, w.repo)) ids.add(w.id);
    return ids;
}

/**
 * Keeps the folder of the workspace that was just set on `o`: the one given (undefined: none was, null: cleared),
 * else that of the open workspace it names. `before` is the workspace it had.
 */
export function keepFolder(o: Placed, given: string | null | undefined, before: string | undefined, all: () => WorkspaceFolder[]): void {
    if (!o.workspace || folderPath(o.workspace)) {
        delete o.workspaceFolder;
        return;
    }
    const dir = folderPath(given ?? undefined);
    if (dir) {
        o.workspaceFolder = dir;
        return;
    }
    if (o.workspace === before && given !== null && o.workspaceFolder && isDir(o.workspaceFolder)) return;
    if (o.workspace !== before || given === null) delete o.workspaceFolder;
    const open = all();
    let ws = findPlace({ workspace: o.workspace, cwd: o.cwd }, open);
    if (!ws) {
        // Just typed: a part of the name will do.
        const part = open.filter(w => w.label.toLowerCase().includes(o.workspace!.toLowerCase()));
        if (part.length === 1) ws = part[0];
    }
    const found = ws && !('error' in ws) ? folderPath(ws.folder ?? undefined) : null;
    if (found) o.workspaceFolder = found;
}

// ── Folders ─────────────────────────────────────────────────────────

/** A folder too broad to be a project (a workspace opened at home or at `/`). */
export function broadFolder(dir: string): boolean {
    return dir === path.parse(dir).root || dir === folderPath(process.env.HOME || process.env.USERPROFILE || '');
}

type Dir = string | null | undefined;

const key = (p: Dir): string => {
    const dir = folderPath(p ?? undefined) ?? '';
    return process.platform === 'win32' ? dir.toLowerCase() : dir;
};

const real = (p: string): string => {
    try {
        return key(fs.realpathSync(p));
    } catch {
        return '';
    }
};

const holdsKey = (dir: string, p: string): boolean => !!dir && !!p && (dir === p || p.startsWith((dir.endsWith(path.sep) ? dir.slice(0, -1) : dir) + path.sep));

/** Whether p is dir or in it, links followed. */
export function holdsFolder(dir: Dir, p: Dir): boolean {
    const d = key(dir);
    const q = key(p);
    if (!d || !q) return false;
    return holdsKey(d, q) || holdsKey(real(d), real(q));
}

export const sameFolder = (a: Dir, b: Dir): boolean => holdsFolder(a, b) && holdsFolder(b, a);

/** Whether one of two folders is the other or holds it; home and / hold everything, so they are only themselves. */
function relatedFolders(a: Dir, b: Dir): boolean {
    if (sameFolder(a, b)) return true;
    const p = folderPath(a ?? undefined);
    const q = folderPath(b ?? undefined);
    return !!p && !!q && !broadFolder(p) && !broadFolder(q) && (holdsFolder(p, q) || holdsFolder(q, p));
}

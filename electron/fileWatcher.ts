import path from 'node:path';
import { isPathWithin } from './pathContainment';
import { isShadowRootName, resolveInsideWorkspace } from './workspaceShadow';
import fs from 'node:fs/promises';
import { readdirSync, statSync, watch as fsWatch, type Dirent, type FSWatcher } from 'node:fs';
import { EventEmitter } from 'node:events';
import { resolveHostIdForPath } from './remote/remoteHostService';
import { getRemoteDaemon } from './remote/daemonManager';

export type FileChangeEventType = 'add' | 'change' | 'unlink' | 'addDir' | 'unlinkDir';

export interface FileChangeEvent {
    type: FileChangeEventType;
    path: string; // Relative to workspace root
    timestamp: string;
}

export interface FileTreeNode {
    name: string;
    path: string; // Relative to workspace root
    type: 'file' | 'directory';
    children?: FileTreeNode[];
    size?: number;
    modifiedAt?: string;
}

type FileChangeCallback = (event: FileChangeEvent) => void;

// Directory names whose changes never refresh the tree. Matched against whole
// path segments: an earlier version tested bare substrings (`/out[/\\]?/`,
// `/build[/\\]?/`, `/vendor/`…), so a write under `outputs/`, `about/` or
// `layout/` was dropped, the tree stayed stale, and a file reference in the
// reply pointed at a file the sidebar had never heard of.
const IGNORED_DIR_NAMES = new Set([
    'node_modules',
    'dist',
    'build',
    'coverage',
    'vendor',
    '__pycache__',
    'venv',
    'target', // Rust/Cargo
    'out', // Common build output
]);

export function shouldIgnore(relativePath: string): boolean {
    for (const segment of relativePath.split(/[/\\]/)) {
        if (!segment) continue;
        // Dotfiles and dot-directories at any depth: .git, .cache, .next, .env, .venv, .vscode…
        if (segment.startsWith('.')) return true;
        if (IGNORED_DIR_NAMES.has(segment)) return true;
    }
    return false;
}

/**
 * Reports whether `p` is a Windows UNC / network share path (including WSL2 9p
 * paths like `\\wsl.localhost\<distro>\...` and `\\wsl$\<distro>\...`, extended
 * `\\?\UNC\...`, and `\\server\share\...`). Matches Go's `fswatch.IsUNCPath`.
 */
export function isUNCPath(p: string): boolean {
    if (!p || p.length < 3) return false;
    const lower = p.toLowerCase();
    if (lower.startsWith('\\\\?\\unc\\') || lower.startsWith('//?/unc/')) return true;
    if (lower.startsWith('\\\\wsl.localhost\\') || lower.startsWith('//wsl.localhost/') || lower.startsWith('\\\\wsl$\\') || lower.startsWith('//wsl$/')) {
        return true;
    }
    if (p.startsWith('\\\\') && p[2] !== '?' && p[2] !== '.' && p[2] !== '\\') {
        const rest = p.slice(2);
        const sep = rest.search(/[\\/]/);
        if (sep > 0) return true;
    }
    return false;
}

function isUnsupportedWatchError(error: unknown): boolean {
    if (!error || typeof error !== 'object') return false;
    const code = 'code' in error && typeof (error as { code?: unknown }).code === 'string' ? (error as { code: string }).code : '';
    if (code === 'EMFILE' || code === 'ENOSYS' || code === 'ENOTSUP' || code === 'EINVAL' || code === 'UNKNOWN') {
        return true;
    }
    const msg = 'message' in error && typeof (error as { message?: unknown }).message === 'string' ? (error as { message: string }).message.toLowerCase() : '';
    return msg.includes('incorrect function') || msg.includes('not supported');
}

// Pending per-path events above which a workspace switches to flood mode.
const FLOOD_PENDING_CAP = 500;
// Quiet period after the last event of a flood before the one coarse refresh.
const FLOOD_QUIET_MS = 1000;
// A flood that never goes quiet (a long build) still refreshes this often.
const FLOOD_MAX_WAIT_MS = 5000;

// Most directories one Linux workspace watch holds (one inotify watch each).
const LINUX_WATCH_DIR_CAP = 8192;

type TreeWatchListener = (eventType: string, filename: string) => void;

interface TreeWatch {
    close(): void;
    on(event: 'error', listener: (error: Error) => void): unknown;
}

/**
 * A recursive watch on Linux, built from one plain fs.watch per directory.
 * Node's own `recursive: true` on Linux is a JS emulation that does work in
 * proportion to the tree on every event: 3000 new files blocked the event
 * loop for 23 s on Ubuntu (WSL), so a build or an unzip froze the server.
 * Ignored directories (node_modules, .git, build output…) are never watched.
 * Emits 'error' only for the root; a subdirectory that fails is dropped.
 */
class LinuxTreeWatcher extends EventEmitter {
    private dirs = new Map<string, FSWatcher>();
    private closed = false;
    private capWarned = false;

    constructor(
        private root: string,
        private listener: TreeWatchListener
    ) {
        super();
        this.watchDir('', true);
    }

    private watchDir(rel: string, isRoot = false): void {
        if (this.closed || this.dirs.has(rel)) return;
        if (this.dirs.size >= LINUX_WATCH_DIR_CAP) {
            if (!this.capWarned) console.warn(`[FileWatcher] ${this.root}: over ${LINUX_WATCH_DIR_CAP} directories, deeper ones are not watched`);
            this.capWarned = true;
            return;
        }
        const abs = rel ? path.join(this.root, rel) : this.root;
        let watcher: FSWatcher;
        try {
            watcher = fsWatch(abs, { persistent: true }, (eventType, name) => this.onEvent(rel, eventType, name?.toString()));
        } catch (error) {
            if (isRoot) throw error;
            return;
        }
        watcher.on('error', error => {
            if (isRoot) this.emit('error', error);
            else this.dropDir(rel);
        });
        this.dirs.set(rel, watcher);
        let entries: Dirent[];
        try {
            entries = readdirSync(abs, { withFileTypes: true });
        } catch {
            return;
        }
        for (const entry of entries) {
            if (!entry.isDirectory()) continue;
            const child = rel ? `${rel}/${entry.name}` : entry.name;
            if (!shouldIgnore(child)) this.watchDir(child);
        }
    }

    private dropDir(rel: string): void {
        for (const [dir, watcher] of this.dirs) {
            if (dir === rel || dir.startsWith(`${rel}/`)) {
                watcher.close();
                this.dirs.delete(dir);
            }
        }
    }

    private onEvent(rel: string, eventType: string, name: string | undefined): void {
        if (this.closed || !name) return;
        const relPath = rel ? `${rel}/${name}` : name;
        this.listener(eventType, relPath);
        if (eventType !== 'rename' || shouldIgnore(relPath)) return;
        const stats = statSync(path.join(this.root, relPath), { throwIfNoEntry: false });
        if (stats?.isDirectory()) this.watchDir(relPath);
        else if (!stats) this.dropDir(relPath);
    }

    close(): void {
        this.closed = true;
        for (const watcher of this.dirs.values()) watcher.close();
        this.dirs.clear();
    }
}

/** fs.watch recursive: native on macOS (FSEvents) and Windows; per-directory on Linux. */
function watchTree(root: string, listener: TreeWatchListener): TreeWatch {
    if (process.platform === 'linux') return new LinuxTreeWatcher(root, listener);
    return fsWatch(root, { recursive: true, persistent: true }, (eventType, filename) => {
        if (filename) listener(eventType, filename.toString());
    });
}

class WorkspaceFileWatcher {
    private watchers = new Map<string, TreeWatch>();
    private callbacks = new Map<string, Set<FileChangeCallback>>();
    private watcherFailed = new Map<string, boolean>();
    private debounceTimers = new Map<string, NodeJS.Timeout>();
    // Per-workspace count of pending per-path timers, and the single coarse
    // timer that replaces them while a workspace is flooding.
    private pendingCounts = new Map<string, number>();
    private floodTimers = new Map<string, NodeJS.Timeout>();
    private floodStartedAt = new Map<string, number>();

    startWatching(workspaceId: string, workspacePath: string, callback: FileChangeCallback): void {
        // Add callback to the set for this workspace
        if (!this.callbacks.has(workspaceId)) {
            this.callbacks.set(workspaceId, new Set());
        }
        this.callbacks.get(workspaceId)!.add(callback);

        // If already watching this workspace, just add the callback
        if (this.watchers.has(workspaceId)) {
            return;
        }

        // If watcher previously failed for this workspace, don't retry automatically
        if (this.watcherFailed.get(workspaceId)) {
            console.log(`[FileWatcher] Skipping watcher for ${workspaceId} due to previous failure`);
            return;
        }

        // Windows ReadDirectoryChangesW does not support WSL2 9p / UNC paths
        // (fails with ERROR_INVALID_FUNCTION: "Incorrect function."). Skip
        // starting a recursive OS watcher cleanly with one informative log.
        if (isUNCPath(workspacePath)) {
            this.watcherFailed.set(workspaceId, true);
            console.log(
                `[FileWatcher] Skipping recursive OS file watcher for UNC/network path ${workspacePath} (workspace ${workspaceId}): unsupported by OS watcher`
            );
            return;
        }

        try {
            // One recursive watch for the whole tree (see watchTree).
            const watcher = watchTree(workspacePath, (eventType, filename) => {
                // Normalize path separators
                const relativePath = filename.replace(/\\/g, '/');

                // Skip ignored paths
                if (shouldIgnore(relativePath)) {
                    return;
                }

                markFileTreeDirty(workspacePath);

                // A flood (a build, an unzip, an agent writing tens of thousands
                // of files) must not become one timer, one stat, one log line and
                // one WebSocket message per file, each followed by a full tree
                // rebuild — that filled the main heap to the 4 GB ceiling and the
                // app vanished. Past the cap, per-path events are dropped and one
                // coarse "something changed" event fires once the burst is quiet.
                if (this.floodTimers.has(workspaceId) || (this.pendingCounts.get(workspaceId) ?? 0) >= FLOOD_PENDING_CAP) {
                    this.enterFlood(workspaceId);
                    return;
                }

                // Debounce rapid changes to the same file
                const debounceKey = `${workspaceId}:${relativePath}`;
                const existingTimer = this.debounceTimers.get(debounceKey);
                if (existingTimer) {
                    clearTimeout(existingTimer);
                } else {
                    this.pendingCounts.set(workspaceId, (this.pendingCounts.get(workspaceId) ?? 0) + 1);
                }

                this.debounceTimers.set(
                    debounceKey,
                    setTimeout(() => {
                        this.debounceTimers.delete(debounceKey);
                        this.decrementPending(workspaceId);
                        this.handleFileChange(workspaceId, workspacePath, relativePath, eventType);
                    }, 100)
                );
            });

            watcher.on('error', error => {
                if (isUnsupportedWatchError(error)) {
                    console.warn(`[FileWatcher] Disabling file watcher for workspace ${workspaceId}:`, error);
                    this.watcherFailed.set(workspaceId, true);
                    watcher.close();
                    this.watchers.delete(workspaceId);
                    return;
                }
                console.error(`[FileWatcher] Error for workspace ${workspaceId}:`, error);
            });

            this.watchers.set(workspaceId, watcher);
            console.log(`[FileWatcher] Started watching workspace ${workspaceId} at ${workspacePath} (single recursive watcher)`);
        } catch (error) {
            console.error(`[FileWatcher] Failed to start watcher for ${workspaceId}:`, error);
            this.watcherFailed.set(workspaceId, true);
        }
    }

    private decrementPending(workspaceId: string): void {
        const left = (this.pendingCounts.get(workspaceId) ?? 1) - 1;
        if (left > 0) this.pendingCounts.set(workspaceId, left);
        else this.pendingCounts.delete(workspaceId);
    }

    private enterFlood(workspaceId: string): void {
        const existing = this.floodTimers.get(workspaceId);
        if (existing) {
            // Past the max wait, let the pending refresh fire instead of pushing it back again.
            if (Date.now() - (this.floodStartedAt.get(workspaceId) ?? 0) >= FLOOD_MAX_WAIT_MS) return;
            clearTimeout(existing);
        } else {
            this.floodStartedAt.set(workspaceId, Date.now());
            console.warn(`[FileWatcher] ${workspaceId}: change flood, one coarse refresh once it settles`);
            this.clearPathTimers(workspaceId);
        }
        this.floodTimers.set(
            workspaceId,
            setTimeout(() => {
                this.floodTimers.delete(workspaceId);
                this.floodStartedAt.delete(workspaceId);
                // Empty path: "the tree changed, re-read it" — no single file to report.
                const event: FileChangeEvent = { type: 'change', path: '', timestamp: new Date().toISOString() };
                this.callbacks.get(workspaceId)?.forEach(cb => cb(event));
            }, FLOOD_QUIET_MS)
        );
    }

    private clearPathTimers(workspaceId: string): void {
        for (const [key, timer] of this.debounceTimers) {
            if (key.startsWith(`${workspaceId}:`)) {
                clearTimeout(timer);
                this.debounceTimers.delete(key);
            }
        }
        this.pendingCounts.delete(workspaceId);
    }

    private async handleFileChange(workspaceId: string, workspacePath: string, relativePath: string, eventType: string): Promise<void> {
        const fullPath = path.join(workspacePath, relativePath);

        // Determine the event type by checking if the file/dir exists
        let type: FileChangeEventType;
        try {
            const stats = await fs.stat(fullPath);
            if (eventType === 'rename') {
                // 'rename' can mean add or remove - check if exists
                type = stats.isDirectory() ? 'addDir' : 'add';
            } else {
                type = 'change';
            }
        } catch (error) {
            const code = (error as NodeJS.ErrnoException | null)?.code;
            // Only "not there" is a deletion (file or folder: we can't tell). A stat
            // that fails otherwise — Windows' EPERM/EBUSY on a file an atomic save is
            // replacing — is a change, or the client says a file that was just saved
            // was moved or deleted (Discord: WSFcloud).
            type = code === 'ENOENT' || code === 'ENOTDIR' ? 'unlink' : 'change';
        }

        console.log(`[FileWatcher] ${workspaceId}: ${type} - ${relativePath}`);

        const event: FileChangeEvent = {
            type,
            path: relativePath,
            timestamp: new Date().toISOString(),
        };

        const callbacks = this.callbacks.get(workspaceId);
        if (callbacks) {
            callbacks.forEach(cb => cb(event));
        }
    }

    removeCallback(workspaceId: string, callback: FileChangeCallback): void {
        const callbacks = this.callbacks.get(workspaceId);
        if (callbacks) {
            callbacks.delete(callback);
            // If no more callbacks, stop watching
            if (callbacks.size === 0) {
                this.stopWatching(workspaceId);
            }
        }
    }

    stopWatching(workspaceId: string): void {
        const watcher = this.watchers.get(workspaceId);
        if (watcher) {
            watcher.close();
            this.watchers.delete(workspaceId);
        }
        // Clear any pending debounce timers for this workspace
        this.clearPathTimers(workspaceId);
        const flood = this.floodTimers.get(workspaceId);
        if (flood) {
            clearTimeout(flood);
            this.floodTimers.delete(workspaceId);
        }
        this.floodStartedAt.delete(workspaceId);
        this.watcherFailed.delete(workspaceId);
        this.callbacks.delete(workspaceId);
        console.log(`[FileWatcher] Stopped watching workspace ${workspaceId}`);
    }

    isWatching(workspaceId: string): boolean {
        return this.watchers.has(workspaceId);
    }

    stopAll(): void {
        for (const [workspaceId] of this.watchers) {
            this.stopWatching(workspaceId);
        }
    }
}

export interface BuildFileTreeOptions {
    showHiddenFiles?: boolean;
    /** Most entries in the whole tree (default FILE_TREE_MAX_ENTRIES). */
    maxEntries?: number;
    /** Most levels read below the start (default all): 1 lists one folder,
     *  its subfolders' `children` left empty for a later read. */
    maxDepth?: number;
    /** Wall-clock budget in milliseconds; stops expanding deeper folders cleanly
     *  before hitting HTTP client deadlines (default 5s for UNC, 15s for local). */
    timeBudgetMs?: number;
    /** Skip per-file fs.stat() calls (default true for UNC/9p paths). */
    skipFileStat?: boolean;
    /** Bypass cached trees and force a fresh walk. */
    refresh?: boolean;
}

// A tree is serialised whole and shipped to the renderer, and every watcher
// burst rebuilds it. Uncapped, a workspace with ~56k generated files made each
// rebuild a huge node/string graph in the main process. Past the cap the tree
// is cut off: the sidebar is for browsing, not indexing.
export const FILE_TREE_MAX_ENTRIES = 20_000;
const UNC_TREE_BUDGET_MS = 5_000;
const LOCAL_TREE_BUDGET_MS = 15_000;
const UNC_TREE_FRESH_TTL_MS = 30_000;
const UNC_TREE_STALE_TTL_MS = 5 * 60_000;
const SLOW_TREE_FRESH_TTL_MS = 10_000;
const SLOW_TREE_THRESHOLD_MS = 250;
const TREE_CACHE_MAX = 64;

// Bumped by the watcher on every change under a workspace, so a shared build
// that started before a change is not handed to a caller asking after it.
const fileTreeGenerations = new Map<string, number>();

interface CachedTreeEntry {
    nodes: FileTreeNode[];
    generation: number;
    builtAt: number;
    unc: boolean;
}

const cachedFileTrees = new Map<string, CachedTreeEntry>();

export function markFileTreeDirty(workspacePath: string): void {
    fileTreeGenerations.set(workspacePath, (fileTreeGenerations.get(workspacePath) ?? 0) + 1);
}

export function invalidateFileTreeCache(workspacePath: string): void {
    markFileTreeDirty(workspacePath);
    const needle = `|${workspacePath}|`;
    for (const key of cachedFileTrees.keys()) {
        if (key.includes(needle)) cachedFileTrees.delete(key);
    }
}

const sharedTreeBuilds = new Map<string, { generation: number; promise: Promise<FileTreeNode[]> }>();

/**
 * buildFileTree, but at most one build per (workspace, options) runs at a time,
 * with TTL caching + stale-while-revalidate for UNC/WSL2 and slow workspaces.
 */
export function buildFileTreeShared(workspacePath: string, options: BuildFileTreeOptions = {}): Promise<FileTreeNode[]> {
    // The host is part of the key: one path on two hosts is two trees.
    const hostId = resolveHostIdForPath(workspacePath) ?? '';
    const key = `${hostId}|${workspacePath}|${options.showHiddenFiles ? 1 : 0}|${options.maxEntries ?? ''}|${options.maxDepth ?? ''}`;
    const generation = fileTreeGenerations.get(workspacePath) ?? 0;
    const unc = !hostId && isUNCPath(workspacePath);

    if (!options.refresh && !hostId) {
        const cached = cachedFileTrees.get(key);
        if (cached) {
            const age = Date.now() - cached.builtAt;
            if (cached.unc) {
                if (cached.generation === generation && age < UNC_TREE_FRESH_TTL_MS) {
                    return Promise.resolve(cached.nodes);
                }
                if (age < UNC_TREE_STALE_TTL_MS) {
                    // Serve stale UNC tree immediately and refresh in background.
                    const running = sharedTreeBuilds.get(key);
                    if (!running || running.generation !== generation) {
                        void startSharedBuild(key, workspacePath, generation, unc, options).catch(() => {});
                    }
                    return Promise.resolve(cached.nodes);
                }
            } else if (cached.generation === generation && age < SLOW_TREE_FRESH_TTL_MS) {
                return Promise.resolve(cached.nodes);
            }
        }
    }

    const running = sharedTreeBuilds.get(key);
    if (!options.refresh && running && running.generation === generation) return running.promise;

    return startSharedBuild(key, workspacePath, generation, unc, options);
}

function startSharedBuild(key: string, workspacePath: string, generation: number, unc: boolean, options: BuildFileTreeOptions): Promise<FileTreeNode[]> {
    const running = sharedTreeBuilds.get(key);
    const start = async () => {
        const startedAt = Date.now();
        const nodes = await buildFileTree(workspacePath, '', options);
        const dur = Date.now() - startedAt;
        if (unc || dur >= SLOW_TREE_THRESHOLD_MS) {
            if (!cachedFileTrees.has(key) && cachedFileTrees.size >= TREE_CACHE_MAX) {
                const oldest = cachedFileTrees.keys().next().value;
                if (oldest !== undefined) cachedFileTrees.delete(oldest);
            }
            cachedFileTrees.set(key, { nodes, generation, builtAt: Date.now(), unc });
        }
        return nodes;
    };
    const promise = running ? running.promise.then(start, start) : start();
    const entry = { generation, promise };
    sharedTreeBuilds.set(key, entry);
    const settle = () => {
        if (sharedTreeBuilds.get(key) === entry) sharedTreeBuilds.delete(key);
    };
    promise.then(settle, settle);
    return promise;
}

// Build file tree for a workspace directory
//
// Breadth-first: past the entry cap, what is cut is the deepest level, never
// a later sibling. Depth-first, one big early folder spent the whole cap and
// every top-level folder after it went missing (Discord: Ethan).
export async function buildFileTree(workspacePath: string, relativePath: string = '', options: BuildFileTreeOptions = {}): Promise<FileTreeNode[]> {
    const { showHiddenFiles = false } = options;
    const maxEntries = options.maxEntries ?? FILE_TREE_MAX_ENTRIES;

    // Remote workspace: the daemon walks the whole tree host-side in one round
    // trip.
    if (relativePath === '') {
        const hostId = resolveHostIdForPath(workspacePath);
        if (hostId) {
            return getRemoteDaemon(hostId).call<FileTreeNode[]>('tree', {
                path: workspacePath,
                showHidden: showHiddenFiles,
                maxEntries,
                maxDepth: options.maxDepth,
                timeBudgetMs: options.timeBudgetMs,
                skipFileStat: options.skipFileStat,
            });
        }
    }

    const unc = isUNCPath(workspacePath);
    const skipFileStat = options.skipFileStat ?? unc;
    const budgetMs = options.timeBudgetMs ?? (unc ? UNC_TREE_BUDGET_MS : LOCAL_TREE_BUDGET_MS);
    const deadline = Number.isFinite(budgetMs) && budgetMs > 0 ? Date.now() + budgetMs : Infinity;

    const root: FileTreeNode[] = [];
    let left = maxEntries;
    let level: { relativePath: string; nodes: FileTreeNode[] }[] = [{ relativePath, nodes: root }];
    let levelsLeft = options.maxDepth ?? Infinity;
    let budgetExceeded = false;
    while (level.length > 0 && left > 0 && levelsLeft-- > 0) {
        const next: typeof level = [];
        for (const dir of level) {
            if (left <= 0) break;
            if (dir.nodes !== root && Date.now() >= deadline) {
                budgetExceeded = true;
                break;
            }
            const fullPath = path.join(workspacePath, dir.relativePath);
            let entries: Dirent[];
            try {
                entries = await fs.readdir(fullPath, { withFileTypes: true });
            } catch (err) {
                // The root must exist; a subfolder that vanished or is unreadable is shown empty.
                if (dir.nodes === root) throw err;
                continue;
            }
            for (const entry of entries) {
                if (left <= 0) break;

                // Skip hidden files unless showHiddenFiles is enabled (before any stat/type checks).
                if (!showHiddenFiles && entry.name.startsWith('.')) {
                    continue;
                }

                // Always skip common build directories
                // `.alma-snapshots` is Alma's own object store (hundreds of thousands of
                // files in a busy workspace) and `.git` is git's: neither is the user's
                // tree, even with hidden files shown.
                if (
                    entry.name === 'node_modules' ||
                    entry.name === 'dist' ||
                    entry.name === 'build' ||
                    entry.name === '.next' ||
                    entry.name === '.cache' ||
                    entry.name === '.alma-snapshots' ||
                    entry.name === '.git'
                ) {
                    continue;
                }

                // Shadow trees left by the join() bug above: a mirror of the machine's
                // filesystem root sitting at the workspace root. Skipped rather than
                // deleted — they are on the user's disk, and removing files nobody
                // asked us to remove is a worse failure than showing none.
                if (entry.isDirectory() && isShadowRootName(entry.name, dir.relativePath === '' ? 0 : 1)) {
                    console.warn(
                        `[FileTree] Skipping shadow directory ${path.join(workspacePath, entry.name)} — an absolute path was folded into this workspace. Safe to delete.`
                    );
                    continue;
                }

                // Forward slashes on every OS, like the watcher's change events
                // and the remote daemon's tree: clients find a node by
                // `parent.path + '/'`, so a Windows `src\lib` made every folder
                // below the top level open empty (X: @LinChristi58144).
                const entryRelativePath = dir.relativePath ? `${dir.relativePath}/${entry.name}` : entry.name;

                if (entry.isDirectory()) {
                    left--;
                    const children: FileTreeNode[] = [];
                    dir.nodes.push({ name: entry.name, path: entryRelativePath, type: 'directory', children });
                    next.push({ relativePath: entryRelativePath, nodes: children });
                } else if (entry.isFile()) {
                    left--;
                    if (skipFileStat) {
                        dir.nodes.push({ name: entry.name, path: entryRelativePath, type: 'file' });
                    } else {
                        try {
                            const stats = await fs.stat(path.join(fullPath, entry.name));
                            dir.nodes.push({
                                name: entry.name,
                                path: entryRelativePath,
                                type: 'file',
                                size: stats.size,
                                modifiedAt: stats.mtime.toISOString(),
                            });
                        } catch {
                            // Skip files we can't stat
                            dir.nodes.push({ name: entry.name, path: entryRelativePath, type: 'file' });
                        }
                    }
                }
            }
            // Sort: directories first, then files, both alphabetically
            dir.nodes.sort((a, b) => {
                if (a.type !== b.type) {
                    return a.type === 'directory' ? -1 : 1;
                }
                return a.name.localeCompare(b.name);
            });
        }
        if (budgetExceeded) break;
        level = next;
    }
    if (budgetExceeded) {
        console.warn(`[FileTree] ${workspacePath}: time budget (${budgetMs}ms) reached, returning partial tree`);
    } else if (left <= 0) {
        console.warn(`[FileTree] ${workspacePath}: over ${maxEntries} entries, tree truncated`);
    }

    return root;
}

// Default text-preview size limit. Above this we refuse to read the whole file into a
// string (which would freeze the renderer when a huge — or binary — file is clicked by
// accident). The caller can opt in to a truncated read via `maxBytes`.
export const TEXT_PREVIEW_LIMIT = 2 * 1024 * 1024; // 2 MB
// Hard cap for a forced ("preview anyway") read — never load more than this even when the
// caller opts in, so a multi-GB file still can't lock up the UI.
export const TEXT_PREVIEW_HARD_CAP = 5 * 1024 * 1024; // 5 MB

export interface FileContentResult {
    content: string;
    language: string;
    /** Byte size of the file on disk. */
    size: number;
    /** True when the file exceeds the preview limit and was NOT read (content is empty). */
    tooLarge: boolean;
    /** True when only the leading slice of the file was read. */
    truncated: boolean;
}

// Get file content with language detection
export async function getFileContent(workspacePath: string, relativePath: string, options?: { maxBytes?: number }): Promise<FileContentResult> {
    // An absolute path is an explicitly-chosen external file (e.g. an agent output
    // written to /tmp). Read it directly, bypassing the workspace sandbox — this is a
    // single-user local app where the agent already has full filesystem access.
    // Remote workspace: stat + read through the per-host daemon, keeping the
    // same size-limit semantics as the local path.
    const remoteHostId = workspacePath ? resolveHostIdForPath(workspacePath) : null;
    if (remoteHostId) {
        const remotePath = path.posix.isAbsolute(relativePath) ? relativePath : path.posix.join(workspacePath, relativePath);
        if (!path.posix.isAbsolute(relativePath) && !isPathWithin(workspacePath, remotePath, path.posix)) {
            throw new Error('Path traversal detected');
        }
        const daemon = getRemoteDaemon(remoteHostId);
        const language = detectLanguage(relativePath);
        const stat = await daemon.call<{ type?: string; size: number }>('stat', { path: remotePath });
        if (stat.type === 'directory') {
            const err = new Error('EISDIR: illegal operation on a directory, read') as NodeJS.ErrnoException;
            err.code = 'EISDIR';
            throw err;
        }
        const size = stat.size;
        if (options?.maxBytes === undefined && size > TEXT_PREVIEW_LIMIT) {
            return { content: '', language, size, tooLarge: true, truncated: false };
        }
        const bytesToRead = options?.maxBytes === undefined ? size : Math.min(size, options.maxBytes, TEXT_PREVIEW_HARD_CAP);
        const file = await daemon.call<{ b64: string }>('readFile', { path: remotePath });
        const buffer = Buffer.from(file.b64, 'base64');
        if (bytesToRead >= size) {
            return { content: buffer.toString('utf8'), language, size, tooLarge: false, truncated: false };
        }
        return { content: buffer.subarray(0, bytesToRead).toString('utf8'), language, size, tooLarge: false, truncated: true };
    }

    const isAbsolute = path.isAbsolute(relativePath);
    const fullPath = isAbsolute ? relativePath : path.join(workspacePath, relativePath);

    if (!isAbsolute) {
        // Security check: ensure relative paths stay within the workspace
        const resolvedPath = path.resolve(fullPath);
        const resolvedWorkspace = path.resolve(workspacePath);
        if (!isPathWithin(resolvedWorkspace, resolvedPath)) {
            throw new Error('Path traversal detected');
        }
    }

    const language = detectLanguage(relativePath);
    const stats = await fs.stat(fullPath);
    if (stats.isDirectory()) {
        const err = new Error('EISDIR: illegal operation on a directory, read') as NodeJS.ErrnoException;
        err.code = 'EISDIR';
        throw err;
    }
    const size = stats.size;

    // No opt-in: refuse to read past the preview limit so an accidental click on a huge
    // (or binary) file can't freeze the renderer. Content comes back empty + tooLarge.
    if (options?.maxBytes === undefined) {
        if (size > TEXT_PREVIEW_LIMIT) {
            return { content: '', language, size, tooLarge: true, truncated: false };
        }
        const content = await fs.readFile(fullPath, 'utf8');
        return { content, language, size, tooLarge: false, truncated: false };
    }

    // Opt-in ("preview anyway"): read at most the hard cap, truncating beyond it.
    const bytesToRead = Math.min(size, options.maxBytes, TEXT_PREVIEW_HARD_CAP);
    if (bytesToRead >= size) {
        const content = await fs.readFile(fullPath, 'utf8');
        return { content, language, size, tooLarge: false, truncated: false };
    }
    const handle = await fs.open(fullPath, 'r');
    try {
        const buffer = Buffer.alloc(bytesToRead);
        const { bytesRead } = await handle.read(buffer, 0, bytesToRead, 0);
        const content = buffer.subarray(0, bytesRead).toString('utf8');
        return { content, language, size, tooLarge: false, truncated: true };
    } finally {
        await handle.close();
    }
}

// Detect language from file extension
function detectLanguage(filePath: string): string {
    const ext = path.extname(filePath).toLowerCase();
    const languageMap: Record<string, string> = {
        '.ts': 'typescript',
        '.tsx': 'tsx',
        '.js': 'javascript',
        '.jsx': 'jsx',
        '.json': 'json',
        '.html': 'html',
        '.htm': 'html',
        '.css': 'css',
        '.scss': 'scss',
        '.sass': 'sass',
        '.less': 'less',
        '.md': 'markdown',
        '.mdx': 'mdx',
        '.py': 'python',
        '.rb': 'ruby',
        '.go': 'go',
        '.rs': 'rust',
        '.java': 'java',
        '.kt': 'kotlin',
        '.swift': 'swift',
        '.c': 'c',
        '.cpp': 'cpp',
        '.h': 'c',
        '.hpp': 'cpp',
        '.cs': 'csharp',
        '.php': 'php',
        '.sql': 'sql',
        '.sh': 'bash',
        '.bash': 'bash',
        '.zsh': 'bash',
        '.yaml': 'yaml',
        '.yml': 'yaml',
        '.toml': 'toml',
        '.xml': 'xml',
        '.svg': 'svg',
        '.vue': 'vue',
        '.svelte': 'svelte',
    };

    return languageMap[ext] || 'plaintext';
}

/**
 * Overwrite a text file inside a workspace.
 *
 * Same boundary as every other workspace mutation here: the resolved path must
 * stay inside the workspace root, remote workspaces go through the daemon, and
 * nothing outside the root is reachable no matter what the caller sends.
 */
export async function writeTextFile(workspacePath: string, relativePath: string, content: string): Promise<{ bytes: number }> {
    const remoteHostId = resolveHostIdForPath(workspacePath);
    if (remoteHostId) {
        const daemon = getRemoteDaemon(remoteHostId);
        // Same rule as local: absolute stays absolute, so an external path is
        // rejected rather than mirrored under the remote workspace root.
        const remoteRoot = path.posix.resolve(workspacePath);
        const remotePath = path.posix.isAbsolute(relativePath) ? path.posix.resolve(relativePath) : path.posix.resolve(remoteRoot, relativePath);
        if (remotePath !== remoteRoot && !remotePath.startsWith(remoteRoot + '/')) {
            throw new Error('Path traversal detected');
        }
        await daemon.call('writeFile', { path: remotePath, b64: Buffer.from(content, 'utf-8').toString('base64'), mkdirp: true });
        return { bytes: Buffer.byteLength(content, 'utf-8') };
    }

    // Same rule as touchFile: an absolute argument stays absolute, so it fails
    // containment rather than being folded under the root by path.join().
    const fullPath = resolveInsideWorkspace(workspacePath, relativePath);
    if (fullPath === null) {
        throw new Error('Path traversal detected');
    }
    await fs.mkdir(path.dirname(fullPath), { recursive: true });
    await fs.writeFile(fullPath, content, 'utf-8');
    invalidateFileTreeCache(workspacePath);
    return { bytes: Buffer.byteLength(content, 'utf-8') };
}

// Create an empty file (touch). Parent directories are created unless
// `mkdirp: false`: the streaming Write placeholder passes that, because a
// Write may say create_directories:false and that flag is not known while
// the call streams — a placeholder that made the directory let such a Write
// succeed in a Node turn where the tool itself (and a Go turn) fails ENOENT.
export async function touchFile(workspacePath: string, relativePath: string, opts?: { mkdirp?: boolean }): Promise<{ created: boolean }> {
    const mkdirp = opts?.mkdirp ?? true;
    // Remote workspace: same semantics through the daemon (no overwrite).
    const remoteHostId = resolveHostIdForPath(workspacePath);
    if (remoteHostId) {
        const daemon = getRemoteDaemon(remoteHostId);
        // Absolute stays absolute here too, or an external path is mirrored
        // under the remote workspace root exactly as it was locally.
        const remoteRoot = path.posix.resolve(workspacePath);
        const remotePath = path.posix.isAbsolute(relativePath) ? path.posix.resolve(relativePath) : path.posix.resolve(remoteRoot, relativePath);
        if (remotePath !== remoteRoot && !remotePath.startsWith(remoteRoot + '/')) {
            throw new Error('Path traversal detected');
        }
        // One exclusive create (`wx` on the daemon side), not exists-then-write:
        // the streaming Write tracker calls this while the Write tool itself
        // may already be executing, and a separate exists check followed by a
        // plain writeFile truncated the freshly written file to zero bytes
        // (observed through the docker-exec shim: exists → Write's writeFile →
        // this writeFile('') in that order). The local branch below has used
        // an exclusive create for the same reason.
        const res = await daemon.call<{ created?: boolean }>('writeFile', { path: remotePath, b64: '', mkdirp, exclusive: true });
        return { created: res.created !== false };
    }

    // An absolute argument is its own location. path.join() would have folded
    // it into the workspace instead — and the containment check below would
    // then have passed, because the folded path really is inside. That is the
    // shadow-tree bug: one Write to an external path grew a mirror of the
    // machine's directory tree here, full of zero-byte files.
    const fullPath = resolveInsideWorkspace(workspacePath, relativePath);
    if (fullPath === null) {
        throw new Error('Path traversal detected');
    }

    // Check if file already exists
    try {
        await fs.access(fullPath);
        // File exists, don't overwrite
        return { created: false };
    } catch {
        // File doesn't exist, create it
    }

    // Create parent directories if needed
    const parentDir = path.dirname(fullPath);
    if (mkdirp) await fs.mkdir(parentDir, { recursive: true });

    // Create empty file atomically (wx = exclusive create, fails if file exists)
    try {
        await fs.writeFile(fullPath, '', { flag: 'wx' });
    } catch (err) {
        // EEXIST means file was created between access check and writeFile (race condition)
        // This is fine - the file exists, which is what we wanted
        if ((err as NodeJS.ErrnoException).code !== 'EEXIST') {
            throw err;
        }
        return { created: false };
    }

    invalidateFileTreeCache(workspacePath);
    return { created: true };
}

// Singleton instance
export const workspaceFileWatcher = new WorkspaceFileWatcher();

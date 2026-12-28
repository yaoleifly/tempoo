// Finds the squad a folder belongs to.

import fs from 'fs';
import path from 'path';

interface Placed {
    name: string;
    cwd: string;
}

const statOf = (p: string): fs.BigIntStats | null => {
    try {
        return fs.statSync(p, { bigint: true });
    } catch {
        return null;
    }
};

const parents = function* (dir: string): Generator<string> {
    for (let d = dir; ; ) {
        yield d;
        const up = path.dirname(d);
        if (up === d) return;
        d = up;
    }
};

/**
 * The squad of the folder nearest `cwd`: `cwd` or one above it, by its name
 * or by being the same folder under another (a link, a drive's other
 * spelling). A git worktree is its main checkout's project.
 */
export function squadAt<T extends Placed>(all: T[], cwd: string): T | undefined {
    if (!all.length) return undefined;
    const infos = all.map(x => statOf(x.cwd));
    const from = (dir: string): T | undefined => {
        for (const d of parents(dir)) {
            const named = all.find(x => x.cwd === d);
            if (named) return named;
            const st = statOf(d);
            const same = st ? all.find((_, i) => infos[i]?.ino === st.ino && infos[i]?.dev === st.dev) : undefined;
            if (same) return same;
        }
        return undefined;
    };
    const dir = path.resolve(cwd);
    let real = dir;
    try {
        real = fs.realpathSync(dir);
    } catch {
        // gone, or not readable: its name is all there is
    }
    const main = () => {
        const m = mainCheckout(real);
        return m ? from(m) : undefined;
    };
    return from(dir) ?? (real !== dir ? from(real) : undefined) ?? main();
}

/** The same folder in the main checkout of the git worktree `dir` is in; undefined when it isn't in one. */
export function mainCheckout(dir: string): string | undefined {
    for (const d of parents(dir)) {
        const dot = path.join(d, '.git');
        const st = statOf(dot);
        if (!st) continue;
        if (st.isDirectory()) return undefined;
        let raw: string;
        try {
            raw = fs.readFileSync(dot, 'utf8');
        } catch {
            return undefined;
        }
        const m = /^gitdir:\s*(.+?)\s*$/m.exec(raw);
        if (!m) return undefined;
        // <main>/.git/worktrees/<name>; a submodule's is under modules.
        const trees = path.dirname(path.resolve(d, m[1]));
        const git = path.dirname(trees);
        if (path.basename(trees) !== 'worktrees' || path.basename(git) !== '.git') return undefined;
        return path.join(path.dirname(git), path.relative(d, dir));
    }
    return undefined;
}

/** What to do in a folder without a squad, and which others there are. */
export function noSquadHere(all: Placed[], cwd: string): string {
    const msg = `no squad for ${cwd}. Make one there: alma legion init`;
    return all.length ? `${msg}. Or name another project's with --squad: ${all.map(x => `${x.name} (${x.cwd})`).join(', ')}` : msg;
}

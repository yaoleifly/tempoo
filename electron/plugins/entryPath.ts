import path from 'node:path';

/**
 * Where a file of a plugin's archive goes under `dir`. A name that would land
 * outside it is refused. A backslash is part of a name on macOS and Linux and
 * separates folders on Windows, so no name may hold one.
 */
export function pluginEntryPath(dir: string, name: string, p: Pick<typeof path, 'join' | 'relative' | 'isAbsolute'> = path): string {
    const to = p.join(dir, name);
    const rel = p.relative(dir, to);
    if (name.includes('\\') || name.split('/').includes('..') || p.isAbsolute(rel)) {
        throw new Error(`The plugin's archive has a file name that is not allowed: ${JSON.stringify(name)}`);
    }
    return to;
}

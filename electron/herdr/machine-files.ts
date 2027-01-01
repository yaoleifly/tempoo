/**
 * Another of hc's machines' folders and files, read there through
 * machine.exec (a POSIX shell): one line lists a folder, chunked range reads
 * stream arbitrarily large files (up to 512 MiB) within herdr-core's 8 MiB
 * MAX_STDOUT ceiling. The dock and inline video players of a chat whose pane
 * runs on that machine use these routes (GET/HEAD /api/herdr/machine/list
 * and /read in index.ts; Go: machine_files.go).
 */

import path from 'path';

/** Legacy single-exec cap kept for machineReadScript callers. */
export const MACHINE_READ_MAX = 8 << 20;
/** Largest file /api/herdr/machine/read serves (matches /api/herdr/sent). */
export const MACHINE_READ_LIMIT = 512 << 20;
/** Per-exec read slice (half of herdr-core's 8 MiB MAX_STDOUT). */
export const MACHINE_READ_CHUNK = 4 << 20;
/** Per-exec stdin write slice (half of herdr-core's 8 MiB MAX_STDIN). */
export const MACHINE_WRITE_CHUNK = 4 << 20;
/** Largest file written to an hc machine in chunks. */
export const MACHINE_WRITE_LIMIT = 512 << 20;

const MACHINE_MEDIA_TYPES: Record<string, string> = {
    '.mp4': 'video/mp4',
    '.m4v': 'video/x-m4v',
    '.mov': 'video/quicktime',
    '.webm': 'video/webm',
    '.ogv': 'video/ogg',
    '.mkv': 'video/x-matroska',
    '.avi': 'video/x-msvideo',
    '.mp3': 'audio/mpeg',
    '.m4a': 'audio/mp4',
    '.wav': 'audio/wav',
    '.ogg': 'audio/ogg',
    '.flac': 'audio/flac',
    '.aac': 'audio/aac',
    '.opus': 'audio/opus',
    '.pdf': 'application/pdf',
    '.png': 'image/png',
    '.jpg': 'image/jpeg',
    '.jpeg': 'image/jpeg',
    '.gif': 'image/gif',
    '.webp': 'image/webp',
    '.svg': 'image/svg+xml',
    '.avif': 'image/avif',
    '.bmp': 'image/bmp',
    '.ico': 'image/x-icon',
    '.heic': 'image/heic',
    '.docx': 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    '.xlsx': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    '.pptx': 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    '.zip': 'application/zip',
    '.txt': 'text/plain; charset=utf-8',
    '.md': 'text/markdown; charset=utf-8',
    '.json': 'application/json; charset=utf-8',
    '.html': 'text/html; charset=utf-8',
    '.htm': 'text/html; charset=utf-8',
    '.css': 'text/css; charset=utf-8',
    '.js': 'text/javascript; charset=utf-8',
};

export function machineContentType(p: string): string {
    const ext = path.posix.extname(p).toLowerCase();
    return MACHINE_MEDIA_TYPES[ext] ?? 'application/octet-stream';
}

export const machineShq = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;
const shq = machineShq;

/** Shell expression resolving a POSIX path (absolute literal, or relative under $HOME). */
export function machineShellPath(dest: string): string {
    if (path.posix.isAbsolute(dest)) return shq(dest);
    const clean = path.posix.normalize(dest).replace(/^\.\//, '');
    if (!clean || clean === '.') return '"$HOME"';
    return `"$HOME"/${shq(clean)}`;
}

/** Lists dir's entries, NUL-separated, each "d/" or "f/" then the name; exit 3 when dir can't be entered. */
export function machineListScript(dir: string): string {
    return (
        `cd -- ${shq(dir)} 2>/dev/null || exit 3\n` +
        `for f in * .[!.]* ..?*; do\n` +
        `  [ -e "$f" ] || [ -L "$f" ] || continue\n` +
        `  if [ -d "$f" ]; then printf 'd/%s\\0' "$f"; else printf 'f/%s\\0' "$f"; fi\n` +
        `done | head -c 1048576\n`
    );
}

/** Prints file p; exit 3 when it is not a file, 4 when it is larger than max. */
export function machineReadScript(p: string, max: number): string {
    const f = shq(p);
    return `[ -f ${f} ] || exit 3\n` + `n=$(wc -c < ${f} | tr -d ' ')\n` + `[ "$n" -le ${max} ] || exit 4\n` + `cat -- ${f}\n`;
}

/** Prints file p's byte size; exit 3 when it is not a regular file. */
export function machineStatScript(p: string): string {
    const f = shq(p);
    return `[ -f ${f} ] || exit 3\nwc -c < ${f} | tr -d ' \\t\\r\\n'\n`;
}

/** Prints "<size>\n" plus up to length bytes starting at offset; exit 3 missing, exit 5 offset >= size. */
export function machineStatRangeScript(p: string, offset: number, length: number): string {
    const f = shq(p);
    const lines = [`[ -f ${f} ] || exit 3`, `n=$(wc -c < ${f} | tr -d ' \\t\\r\\n')`, `printf '%s\\n' "$n"`];
    if (offset > 0) {
        lines.push(`[ "$n" -gt ${offset} ] || exit 5`);
    } else {
        lines.push(`[ "$n" -gt 0 ] || exit 0`);
    }
    if (length > 0) {
        lines.push(offset === 0 ? `head -c ${length} < ${f}` : `tail -c +${offset + 1} < ${f} | head -c ${length}`);
    }
    return lines.join('\n') + '\n';
}

/** Prints up to length bytes of p starting at offset; exit 3 when not a regular file. */
export function machineRangeScript(p: string, offset: number, length: number): string {
    const f = shq(p);
    if (length <= 0) return `[ -f ${f} ] || exit 3\n`;
    if (offset <= 0) return `[ -f ${f} ] || exit 3\nhead -c ${length} < ${f}\n`;
    return `[ -f ${f} ] || exit 3\ntail -c +${offset + 1} < ${f} | head -c ${length}\n`;
}

export function parseMachineStatOut(out: Buffer): { size: number; body: Buffer } | null {
    const nl = out.indexOf(0x0a);
    const head = (nl >= 0 ? out.subarray(0, nl) : out).toString('utf8').trim();
    if (!/^\d+$/.test(head)) return null;
    const size = Number(head);
    if (!Number.isSafeInteger(size) || size < 0) return null;
    return { size, body: nl >= 0 ? out.subarray(nl + 1) : Buffer.alloc(0) };
}

export type MachineByteRange =
    | { mode: 'none' }
    | { mode: 'invalid' }
    | { mode: 'suffix'; suffix: number }
    | { mode: 'span'; start: number; end?: number };

export function parseMachineByteRange(hdr: string | undefined): MachineByteRange {
    const s = (hdr ?? '').trim();
    if (!s || !/^bytes=/i.test(s)) return { mode: 'none' };
    const spec = s.slice(6).trim();
    if (spec.includes(',')) return { mode: 'none' };
    const dash = spec.indexOf('-');
    if (dash < 0 || spec.indexOf('-', dash + 1) >= 0) return { mode: 'invalid' };
    const lo = spec.slice(0, dash).trim();
    const hi = spec.slice(dash + 1).trim();
    if (!lo && !hi) return { mode: 'invalid' };
    if (!lo) {
        if (!/^\d+$/.test(hi)) return { mode: 'invalid' };
        const suffix = Number(hi);
        if (!Number.isSafeInteger(suffix) || suffix <= 0) return { mode: 'invalid' };
        return { mode: 'suffix', suffix };
    }
    if (!/^\d+$/.test(lo)) return { mode: 'invalid' };
    const start = Number(lo);
    if (!Number.isSafeInteger(start) || start < 0) return { mode: 'invalid' };
    if (!hi) return { mode: 'span', start };
    if (!/^\d+$/.test(hi)) return { mode: 'invalid' };
    const end = Number(hi);
    if (!Number.isSafeInteger(end) || end < start) return { mode: 'invalid' };
    return { mode: 'span', start, end };
}

export function resolveMachineByteRange(
    spec: MachineByteRange,
    totalSize: number
): { start: number; end: number; partial: boolean } | null {
    if (spec.mode === 'none') return { start: 0, end: totalSize - 1, partial: false };
    if (spec.mode === 'invalid') return null;
    if (spec.mode === 'suffix') {
        if (totalSize <= 0) return null;
        return { start: Math.max(0, totalSize - spec.suffix), end: totalSize - 1, partial: true };
    }
    if (totalSize <= 0 || spec.start >= totalSize) return null;
    const end = spec.end !== undefined ? Math.min(spec.end, totalSize - 1) : totalSize - 1;
    return { start: spec.start, end, partial: true };
}

export interface MachineEntry {
    name: string;
    dir: boolean;
}

/** machineListScript's output: folders first, then files, each by name. */
export function parseMachineList(out: Buffer): MachineEntry[] {
    const list: MachineEntry[] = [];
    for (const rec of out.toString('utf8').split('\0')) {
        if (rec.length < 3 || rec[1] !== '/') continue;
        list.push({ name: rec.slice(2), dir: rec[0] === 'd' });
    }
    const lower = (s: string) => s.toLowerCase();
    list.sort((a, b) => (a.dir !== b.dir ? (a.dir ? -1 : 1) : lower(a.name) < lower(b.name) ? -1 : lower(a.name) > lower(b.name) ? 1 : 0));
    return list;
}

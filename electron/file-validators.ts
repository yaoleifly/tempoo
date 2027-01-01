/**
 * What a file on this disk is served with so that a client which already has it
 * can ask "is mine still the one?" instead of taking all of it again.
 * Go's twin is server-go/internal/workspaces/validators.go: same tag, same answers.
 */
export interface FileFacts {
    size: bigint;
    mtimeNs: bigint;
}

type Headers = Record<string, string | string[] | undefined>;

const one = (v: string | string[] | undefined): string => (Array.isArray(v) ? v.join(',') : (v ?? '')).trim();

/** The ETag of a file: its size and the time it was last written, to the nanosecond. */
export function fileTag({ size, mtimeNs }: FileFacts): string {
    return `"${size.toString(16)}-${mtimeNs.toString(16)}"`;
}

const seconds = (mtimeNs: bigint): number => Number(mtimeNs / 1_000_000_000n);

/** `no-cache`: a copy may be kept but is asked about each time, so an edited file never shows its old self. */
export function validatorHeaders(file: FileFacts): Record<string, string> {
    return {
        ETag: fileTag(file),
        'Last-Modified': new Date(seconds(file.mtimeNs) * 1000).toUTCString(),
        'Cache-Control': 'private, no-cache',
    };
}

/** The client's copy is the file as it is now. */
export function notModified(headers: Headers, file: FileFacts): boolean {
    if (headers['if-none-match'] !== undefined) {
        const tag = fileTag(file);
        return one(headers['if-none-match'])
            .split(',')
            .map(t => t.trim())
            .some(t => t === '*' || t.replace(/^W\//, '') === tag);
    }
    const since = Date.parse(one(headers['if-modified-since']));
    return !Number.isNaN(since) && seconds(file.mtimeNs) * 1000 <= since;
}

/** The part asked for belongs to the file as it is now (If-Range); when it doesn't, the whole file is the answer. */
export function rangeStands(headers: Headers, file: FileFacts): boolean {
    const want = one(headers['if-range']);
    if (!want) return true;
    if (want.startsWith('"') || want.startsWith('W/')) return want === fileTag(file);
    return Date.parse(want) === seconds(file.mtimeNs) * 1000;
}

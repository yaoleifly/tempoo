// The files of plugin chats (#512). A plugin says what came with a message; the
// content is fetched only once the server wants the message, so nothing of a
// chat the user has not allowed is ever loaded or kept.
import { copyFile, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { isPublicPage, webToolFetch, type WebLookup } from '../tools/webGuard';

/** `voice` is a voice message; a song is a `file`. */
export type ChannelFileKind = 'image' | 'file' | 'voice' | 'video';

export interface ChannelAttachment {
    kind: ChannelFileKind;
    name?: string;
    mime?: string;
    size?: number;
    /** Where the content is, one of these: the bytes (or base64) … */
    data?: Uint8Array | string;
    /** … a function that gives them, called only when they are needed … */
    read?: () => Promise<Uint8Array | string> | Uint8Array | string;
    /** … a file on this computer … */
    path?: string;
    /** … or a public http(s) address. */
    url?: string;
}

/** A file Alma sends: it is on this computer until send() is done. */
export interface ChannelOutgoingAttachment {
    kind: ChannelFileKind;
    name: string;
    mime: string;
    size: number;
    path: string;
    read(): Promise<Uint8Array>;
}

const KINDS: readonly string[] = ['image', 'file', 'voice', 'video'];
const MAX_FILES = 10;
const MAX_BYTES = 25 * 1024 * 1024;
const WAIT = 60_000;
const TOO_LARGE = 'it is larger than 25 MB';

const text = (v: unknown): string => (typeof v === 'string' ? v : '');

/** What the server is told before it wants the content. */
export function describeFiles(list: unknown): Array<Record<string, unknown>> {
    if (list === undefined || list === null) return [];
    if (!Array.isArray(list)) throw new Error('attachments is a list');
    if (list.length > MAX_FILES) throw new Error(`A message takes ${MAX_FILES} attachments at most`);
    return list.map((a: ChannelAttachment) => {
        if (!KINDS.includes(a?.kind)) throw new Error(`An attachment's kind is one of ${KINDS.join(', ')}`);
        return { kind: a.kind, name: nameOf(a), mime: text(a.mime), size: Number.isFinite(a.size) ? a.size : 0 };
    });
}

function nameOf(a: ChannelAttachment): string {
    if (text(a.name)) return path.basename(text(a.name));
    if (text(a.path)) return path.basename(text(a.path));
    if (!text(a.url)) return '';
    try {
        const last = path.posix.basename(decodeURIComponent(new URL(text(a.url)).pathname));
        return path.extname(last) ? last : '';
    } catch {
        return '';
    }
}

/** Fetches the content into a folder of its own; what cannot be had says why. */
export async function fetchFiles(list: ChannelAttachment[], resolve?: WebLookup): Promise<{ dir: string; files: Array<Record<string, unknown>> }> {
    const dir = await mkdtemp(path.join(os.tmpdir(), 'alma-channel-'));
    const files = await Promise.all(
        describeFiles(list).map(async (told, i) => {
            try {
                return { ...told, ...(await fetchFile(list[i], path.join(dir, String(i)), told, resolve)) };
            } catch (error) {
                return { ...told, error: (error instanceof Error ? error.message : String(error)).slice(0, 200) };
            }
        })
    );
    return { dir, files };
}

export const dropFiles = (dir: string) => rm(dir, { recursive: true, force: true }).catch(() => undefined);

async function fetchFile(a: ChannelAttachment, to: string, told: Record<string, unknown>, resolve?: WebLookup) {
    let mime = String(told.mime);
    let bytes: Buffer;
    if (a.data !== undefined) {
        bytes = toBytes(a.data);
    } else if (typeof a.read === 'function') {
        bytes = toBytes(await inTime(Promise.resolve(a.read())));
    } else if (text(a.path)) {
        const info = await stat(text(a.path));
        if (!info.isFile()) throw new Error('it is not a file');
        if (info.size > MAX_BYTES) throw new Error(TOO_LARGE);
        const out = to + extension(String(told.name));
        await copyFile(text(a.path), out);
        return { path: out, size: info.size };
    } else if (text(a.url)) {
        const got = await download(text(a.url), resolve);
        bytes = got.bytes;
        mime ||= got.mime;
    } else {
        throw new Error('it came without content');
    }
    if (bytes.length > MAX_BYTES) throw new Error(TOO_LARGE);
    const out = to + (extension(String(told.name)) || (a.kind === 'voice' ? soundExtension(bytes) : ''));
    await writeFile(out, bytes);
    return { path: out, size: bytes.length, mime };
}

function toBytes(v: Uint8Array | string): Buffer {
    if (typeof v === 'string') return Buffer.from(v.replace(/^(data:[^,]*,|base64:\/\/)/, ''), 'base64');
    if (v instanceof Uint8Array) return Buffer.from(v.buffer, v.byteOffset, v.byteLength);
    throw new Error('its content is neither bytes nor base64');
}

function inTime<T>(work: Promise<T>): Promise<T> {
    let timer: NodeJS.Timeout;
    const late = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('it took over a minute')), WAIT);
    });
    return Promise.race([work, late]).finally(() => clearTimeout(timer));
}

// The address comes from whoever wrote the message: it may lead to the
// internet only, never to something on this computer or its network.
async function download(address: string, resolve?: WebLookup): Promise<{ bytes: Buffer; mime: string }> {
    const url = new URL(address);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') throw new Error('its address is not a web address');
    if (!(await isPublicPage(url, resolve))) throw new Error('its address is not on the internet');
    const res = await webToolFetch(address, { signal: AbortSignal.timeout(WAIT) }, resolve);
    if (!res.ok || !res.body) throw new Error(`its address answered ${res.status}`);
    const chunks: Uint8Array[] = [];
    let size = 0;
    const reader = res.body.getReader();
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.length;
        if (size > MAX_BYTES) {
            await reader.cancel().catch(() => undefined);
            throw new Error(TOO_LARGE);
        }
        chunks.push(value);
    }
    const mime = (res.headers.get('content-type') ?? '').split(';')[0].trim().toLowerCase();
    return { bytes: Buffer.concat(chunks), mime: mime === 'application/octet-stream' ? '' : mime };
}

const extension = (name: string) => /\.[A-Za-z0-9]{1,8}$/.exec(name)?.[0].toLowerCase() ?? '';

// Speech recognition goes by the file's ending.
function soundExtension(b: Buffer): string {
    const head = b.toString('latin1', 0, 12);
    if (head.startsWith('OggS')) return '.ogg';
    if (head.startsWith('RIFF')) return '.wav';
    if (head.startsWith('#!AMR')) return '.amr';
    if (head.slice(4, 8) === 'ftyp') return '.m4a';
    if (head.startsWith('ID3') || (b[0] === 0xff && (b[1] & 0xe0) === 0xe0)) return '.mp3';
    return '';
}

/** The files of a send() call, as the plugin gets them. */
export function outgoingFiles(list: unknown): ChannelOutgoingAttachment[] | undefined {
    if (!Array.isArray(list) || list.length === 0) return undefined;
    return list.map(f => ({
        kind: f.kind,
        name: text(f.name),
        mime: text(f.mime),
        size: Number(f.size) || 0,
        path: text(f.path),
        read: () => readFile(text(f.path)),
    }));
}

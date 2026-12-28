import crypto from 'crypto';
import fs from 'fs';
import path from 'path';

/**
 * Attachments that arrive as bytes, without a path on this Mac (the iOS app,
 * the web/relay clients, chat bridges), used to reach the model as an
 * "[Attachment … omitted]" placeholder whenever the provider couldn't take the
 * file type — yaml, xlsx, zip, a shell script… The desktop composer never had
 * that problem because it hands the model the file's PATH and lets the agent
 * read it with tools. These helpers give byte-only attachments the same
 * treatment: text is inlined, everything else is written to a real file
 * (original filename kept, so tools pick the right parser) and the model is
 * told where it is.
 */

const TEXT_MEDIA_TYPES = new Set([
    'application/json',
    'application/x-ndjson',
    'application/yaml',
    'application/x-yaml',
    'application/toml',
    'application/xml',
    'application/javascript',
    'application/x-javascript',
    'application/typescript',
    'application/x-typescript',
    'application/x-sh',
    'application/x-shellscript',
    'application/x-python',
    'application/x-python-script',
    'application/sql',
    'application/x-sql',
    'application/graphql',
    'application/x-tex',
    'application/x-subrip',
]);

// Extensions that are always text whatever MIME the client guessed — iOS maps
// `.ts` to video/mp2t and unknown code files to application/octet-stream.
const TEXT_EXTENSIONS = new Set([
    'txt',
    'md',
    'markdown',
    'csv',
    'tsv',
    'log',
    'json',
    'jsonl',
    'ndjson',
    'yaml',
    'yml',
    'toml',
    'ini',
    'cfg',
    'conf',
    'env',
    'xml',
    'html',
    'htm',
    'css',
    'scss',
    'less',
    'js',
    'mjs',
    'cjs',
    'jsx',
    'ts',
    'mts',
    'cts',
    'tsx',
    'vue',
    'svelte',
    'py',
    'rb',
    'go',
    'rs',
    'java',
    'kt',
    'kts',
    'swift',
    'c',
    'h',
    'cc',
    'cpp',
    'hpp',
    'cs',
    'm',
    'mm',
    'php',
    'lua',
    'pl',
    'r',
    'scala',
    'dart',
    'zig',
    'sh',
    'bash',
    'zsh',
    'fish',
    'ps1',
    'bat',
    'sql',
    'graphql',
    'gql',
    'proto',
    'tex',
    'srt',
    'vtt',
    'diff',
    'patch',
    'gradle',
    'properties',
    'dockerfile',
    'makefile',
    'gitignore',
]);

function extensionOf(filename: string | undefined): string {
    if (!filename) return '';
    const base = path.basename(filename).toLowerCase();
    const dot = base.lastIndexOf('.');
    // Dotless names like "Dockerfile"/"Makefile" count as their own extension.
    return dot >= 0 ? base.slice(dot + 1) : base;
}

/** True when the attachment's bytes should be decoded and inlined as text. */
export function isTextLikeAttachment(mediaType: string | undefined, filename?: string): boolean {
    if (isTextMediaType(mediaType)) return true;
    const mt = (mediaType || '').toLowerCase().split(';')[0].trim();
    // An image/audio/pdf/office type is never re-read as text on the strength of a name.
    if (mt.startsWith('image/') || mt.startsWith('audio/') || mt === 'application/pdf' || mt.includes('officedocument')) return false;
    return TEXT_EXTENSIONS.has(extensionOf(filename));
}

/** A filename that is safe to create on disk; falls back to `attachment.<ext>`. */
export function safeAttachmentFilename(filename: string | undefined, mediaType: string | undefined): string {
    const cleaned = path
        .basename(filename || '')
        .replace(/[/\\:*?"<>|]/g, '_')
        .replace(/\p{Cc}/gu, '_')
        .replace(/^\.+/, '')
        .trim()
        .slice(0, 180);
    if (cleaned) return cleaned;
    const sub = (mediaType || '')
        .split('/')[1]
        ?.replace(/[^a-z0-9]/gi, '')
        .slice(0, 8);
    return `attachment.${sub || 'bin'}`;
}

/**
 * Write the bytes to `<rootDir>/<content hash>/<filename>` and return the path.
 * Content-addressed, so replaying the same message every turn reuses one file.
 */
export async function materializeAttachment(rootDir: string, bytes: Buffer, filename: string | undefined, mediaType: string | undefined): Promise<string> {
    const hash = crypto.createHash('sha256').update(bytes).digest('hex').slice(0, 16);
    const dir = path.join(rootDir, hash);
    const filePath = path.join(dir, safeAttachmentFilename(filename, mediaType));
    try {
        const st = await fs.promises.stat(filePath);
        if (st.size === bytes.length) return filePath;
    } catch {
        // Not written yet — fall through and create it.
    }
    await fs.promises.mkdir(dir, { recursive: true });
    await fs.promises.writeFile(filePath, bytes);
    return filePath;
}

function formatSize(bytes: number): string {
    if (bytes >= 1_048_576) return `${(bytes / 1_048_576).toFixed(1)} MB`;
    return `${Math.max(1, Math.round(bytes / 1024))} KB`;
}

/** What the model sees in place of a file it can't take inline. */
export function savedAttachmentNote(filename: string | undefined, mediaType: string | undefined, bytes: number, filePath: string): string {
    const label = filename ? `"${filename}"` : 'file';
    return `[Attachment ${label} (${mediaType || 'unknown type'}, ${formatSize(bytes)}) was uploaded by the user and saved to: ${filePath}\nRead or process it from that path with your tools; when you hand this work to another agent (alma herdr new/send, alma personal dispatch), put this path in the task.]`;
}

/** A file the assistant sent, noted in its own message: a model turn takes pictures only. */
export function sentFileNote(filename: string | undefined, mediaType: string, bytes: number, filePath: string | undefined): string {
    return `[File sent to the user: ${filename ? `"${filename}"` : 'file'} (${mediaType}, ${formatSize(bytes)}).${filePath ? ` A copy is at: ${filePath}` : ''}]`;
}

/** True for a URL this Alma server itself serves (a stored attachment), which no provider can reach. */
export function isSameServerUrl(url: string, port: number): boolean {
    try {
        const parsed = new URL(url);
        return ['localhost', '127.0.0.1', '[::1]', '::1'].includes(parsed.hostname) && parsed.port === String(port);
    } catch {
        return false;
    }
}

/**
 * What the model sees in place of a history attachment whose file is gone. Its
 * stored URL points at this machine, so forwarding it made the provider fail
 * the whole turn with an empty response (Discord: Margma).
 */
export function missingAttachmentNote(filename: string | undefined, mediaType: string | undefined): string {
    const label = filename ? `"${filename}"` : 'file';
    return `[Attachment ${label} (${mediaType || 'unknown type'}) is no longer available: its file is missing from Alma's attachment storage. If it matters, ask the user to attach it again.]`;
}

/** True when the declared type alone says text (no filename guessing). */
export function isTextMediaType(mediaType: string | undefined): boolean {
    const mt = (mediaType || '').toLowerCase().split(';')[0].trim();
    return mt.startsWith('text/') || TEXT_MEDIA_TYPES.has(mt) || /\+(json|xml|yaml)$/.test(mt);
}

/**
 * Bytes that are plausibly text: valid UTF-8 and no NUL in the first 8 KB.
 * Guards the filename-based guess — a real MPEG-TS video named `x.ts` must not
 * be decoded into megabytes of garbage tokens.
 */
export function looksLikeText(bytes: Buffer): boolean {
    const head = bytes.subarray(0, 8192);
    if (head.includes(0)) return false;
    try {
        new TextDecoder('utf-8', { fatal: true }).decode(head.length < bytes.length ? trimPartialUtf8(head) : head);
        return true;
    } catch {
        // Invalid UTF-8 → binary.
        return false;
    }
}

// Drop a multi-byte sequence cut off by the 8 KB window so it isn't misread as invalid.
function trimPartialUtf8(buf: Buffer): Buffer {
    let end = buf.length;
    for (let i = 1; i <= 3 && end - i >= 0; i++) {
        const b = buf[end - i];
        if ((b & 0xc0) === 0x80) continue;
        if ((b & 0xc0) === 0xc0) end -= i;
        break;
    }
    return buf.subarray(0, end);
}

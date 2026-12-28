import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import {
    isSameServerUrl,
    isTextLikeAttachment,
    looksLikeText,
    materializeAttachment,
    missingAttachmentNote,
    safeAttachmentFilename,
    savedAttachmentNote,
    sentFileNote,
} from './attachmentFiles';

describe('byte-only attachments (Discord: iOS uploads the agent could not read)', () => {
    it('inlines text by type or by a code/text extension, never office/pdf/image by name', () => {
        expect(isTextLikeAttachment('application/x-yaml', 'config.yaml')).toBe(true);
        expect(isTextLikeAttachment('application/x-sh', 'run.sh')).toBe(true);
        expect(isTextLikeAttachment('video/mp2t', 'index.ts')).toBe(true);
        expect(isTextLikeAttachment('application/octet-stream', 'main.rs')).toBe(true);
        expect(isTextLikeAttachment('application/vnd.ms-excel', 'data.csv')).toBe(true);
        expect(isTextLikeAttachment('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', 'book.xlsx')).toBe(false);
        expect(isTextLikeAttachment('application/pdf', 'paper.txt')).toBe(false);
        expect(isTextLikeAttachment('application/zip', 'a.zip')).toBe(false);
    });

    it('rejects binary bytes behind a text-looking name', () => {
        expect(looksLikeText(Buffer.from('export const a = 1; // 中文'))).toBe(true);
        expect(looksLikeText(Buffer.from([0x47, 0x00, 0x11, 0x10]))).toBe(false);
        expect(looksLikeText(Buffer.from([0xff, 0xfe, 0x41]))).toBe(false);
        // A multi-byte char cut by the 8 KB window is still text.
        expect(looksLikeText(Buffer.from('a'.repeat(8191) + '中'.repeat(10)))).toBe(true);
    });

    it('saves under the original name, content-addressed and reusable', async () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-att-'));
        const bytes = Buffer.from('PK\x03\x04 sheet');
        const p1 = await materializeAttachment(root, bytes, '季度 报表.xlsx', 'application/vnd.ms-excel');
        const p2 = await materializeAttachment(root, bytes, '季度 报表.xlsx', 'application/vnd.ms-excel');
        expect(p1).toBe(p2);
        expect(path.basename(p1)).toBe('季度 报表.xlsx');
        expect(fs.readFileSync(p1).equals(bytes)).toBe(true);
        expect(savedAttachmentNote('季度 报表.xlsx', 'application/zip', bytes.length, p1)).toContain(p1);
        fs.rmSync(root, { recursive: true, force: true });
    });

    it('never lets a client-chosen name escape the directory', () => {
        expect(safeAttachmentFilename('../../etc/passwd', 'text/plain')).toBe('passwd');
        expect(safeAttachmentFilename('..', 'application/zip')).toBe('attachment.zip');
        expect(safeAttachmentFilename(undefined, undefined)).toBe('attachment.bin');
    });
});

describe('history attachments whose file is gone (Discord: Margma)', () => {
    it('recognises URLs only this Alma server can serve', () => {
        expect(isSameServerUrl('http://localhost:23001/api/gallery/cache/a.png', 23001)).toBe(true);
        expect(isSameServerUrl('http://127.0.0.1:23001/api/gallery/cache/a.png', 23001)).toBe(true);
        expect(isSameServerUrl('http://localhost:5173/a.png', 23001)).toBe(false);
        expect(isSameServerUrl('https://example.com/a.png', 23001)).toBe(false);
        expect(isSameServerUrl('not a url', 23001)).toBe(false);
    });

    it('tells the model the attachment is missing instead of forwarding a dead URL', () => {
        const note = missingAttachmentNote('shot.png', 'image/png');
        expect(note).toContain('"shot.png"');
        expect(note).toContain('no longer available');
    });

    // Go's sentFileNote (turns/history_files.go) says the same.
    it("tells of a file the assistant sent by its path", () => {
        expect(sentFileNote('cut.mp4', 'video/mp4', 3000, '/tmp/x-cut.mp4')).toBe('[File sent to the user: "cut.mp4" (video/mp4, 3 KB). A copy is at: /tmp/x-cut.mp4]');
        expect(sentFileNote(undefined, 'video/mp4', 46_267_427, undefined)).toBe('[File sent to the user: file (video/mp4, 44.1 MB).]');
    });
});

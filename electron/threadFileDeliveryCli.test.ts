import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { promises as fs } from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const run = promisify(execFile);
describe('actual CLI GUI document delivery routing', () => {
    let server: Server;
    let dir: string;
    let filename: string;
    let base: string;
    let responseStatus = 200;
    const requests: { url: string; body: unknown }[] = [];
    beforeAll(async () => {
        dir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-file-cli-'));
        filename = path.join(dir, '中文 & original.xlsx');
        await fs.writeFile(filename, Buffer.from([0, 255, 42]));
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const chunk of req) chunks.push(Buffer.from(chunk));
            requests.push({ url: req.url!, body: JSON.parse(Buffer.concat(chunks).toString()) });
            res.writeHead(responseStatus, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify(responseStatus === 200 ? { ok: true, messageId: 'live', injected: true } : { error: 'turn no longer active' }));
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
        await fs.rm(dir, { recursive: true, force: true });
    });
    const cli = (type: string, target: string[] = [], env: Record<string, string> = {}) =>
        run(process.execPath, [path.resolve('bin/alma'), 'send', type, ...target, filename, 'test return'], {
            env: {
                ...process.env,
                ALMA_API_URL: base,
                ALMA_CHAT_ID: '',
                ALMA_THREAD_ID: 'gui-thread',
                ALMA_MESSAGE_ID: 'live',
                ALMA_TOOL_CALL_ID: 'tool',
                ...env,
            },
        });

    it.each(['file', 'document', 'doc'])('routes %s originals to current GUI thread and carries live ownership', async type => {
        const { stdout } = await cli(type);
        expect(stdout).toContain(`Sent ${type} to thread gui-thread`);
        expect(requests.at(-1)).toEqual({
            url: '/api/threads/gui-thread/send-document',
            body: { filePath: filename, caption: 'test return', messageId: 'live', toolCallId: 'tool' },
        });
    });
    it('takes the caption as a flag too', async () => {
        await cli('file', ['--caption', 'the plan, final']);
        expect(requests.at(-1)?.body).toMatchObject({ filePath: filename, caption: 'the plan, final' });
    });
    it('prints the caption under the line that names the file in a herdr pane', async () => {
        const count = requests.length;
        const pane = { HERDR_ENV: '1', HERDR_PANE_ID: 'w1:p1', ALMA_THREAD_ID: '', ALMA_MESSAGE_ID: '', ALMA_TOOL_CALL_ID: '' };
        const said = `✅ Sent ${filename} to the user: it shows in their Alma chat as a file they can open.`;
        expect((await cli('file', [], pane)).stdout).toBe(`${said}\nCaption: test return\n`);
        // On one line whatever it was given, and no line for none.
        expect((await cli('file', ['--caption', '  two\n  lines '], pane)).stdout).toBe(`${said}\nCaption: two lines\n`);
        expect((await cli('file', ['--caption', ' '], pane)).stdout).toBe(`${said}\n`);
        const page = path.join(dir, 'sales.html');
        await fs.writeFile(page, '<p>1</p>');
        expect((await cli('widget', [page, 'Q3'], pane)).stdout).toBe(`✅ Sent ${page} to the user: their Alma chat draws it as a live widget.\nCaption: Q3 ${filename} test return\n`);
        expect(requests.length).toBe(count);
    });
    it('explicit thread overrides a channel environment without leaking files externally', async () => {
        await cli('file', ['--thread', 'other-gui'], { ALMA_CHAT_ID: 'external-chat' });
        expect(requests.at(-1)).toEqual({ url: '/api/threads/other-gui/send-document', body: { filePath: filename, caption: 'test return' } });
    });
    it('retains explicit channel routing without a GUI message identity', async () => {
        await cli('file', ['--chat', 'external-chat']);
        expect(requests.at(-1)).toEqual({ url: '/api/chat/external-chat/send-document', body: { filePath: filename, caption: 'test return' } });
    });
    it('says the channel failed and how to send to the conversation instead', async () => {
        responseStatus = 500;
        try {
            await expect(cli('photo', [], { ALMA_CHAT_ID: 'external-chat' })).rejects.toMatchObject({
                code: 1,
                stderr: expect.stringMatching(/the channel chat external-chat[\s\S]*alma send photo --thread gui-thread/),
            });
            expect(requests.at(-1)?.url).toBe('/api/chat/external-chat/send-photo');
            await expect(cli('photo')).rejects.toMatchObject({ code: 1, stderr: expect.not.stringContaining('instead:') });
        } finally {
            responseStatus = 200;
        }
    });
    it('does not claim positive delivery for rejected stale turns', async () => {
        responseStatus = 409;
        try {
            await expect(cli('file')).rejects.toMatchObject({ code: 1 });
        } finally {
            responseStatus = 200;
        }
    });
    it('sends a video to a GUI thread as a playable file part (Discord: NIZIX)', async () => {
        const { stdout } = await cli('video');
        expect(stdout).toContain('to thread gui-thread');
        expect(requests.at(-1)).toEqual({
            url: '/api/threads/gui-thread/send-photo',
            body: { filePath: filename, caption: 'test return', messageId: 'live', toolCallId: 'tool' },
        });
    });
    it('still refuses audio player delivery in a GUI thread', async () => {
        await expect(cli('audio')).rejects.toMatchObject({ code: 1 });
    });
    it('sends voice to a GUI thread as a voice capsule', async () => {
        const { stdout } = await cli('voice');
        expect(stdout).toContain('to thread gui-thread');
        expect(requests.at(-1)).toMatchObject({
            url: '/api/threads/gui-thread/send-voice',
            body: { filePath: filename, caption: 'test return' },
        });
    });
});

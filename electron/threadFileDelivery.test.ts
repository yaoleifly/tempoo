import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { promises as fs } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
    deliverEndResource,
    mergeEndResources,
    parseThreadFileDelivery,
    prepareThreadFileResource,
    resolveLiveThreadDeliveryState,
    resolveThreadFileMessage,
    ThreadFileDeliveryError,
} from './threadFileDelivery';

describe('GUI original file delivery', () => {
    let dir: string;
    let filename: string;
    const original = Buffer.from([0, 255, 13, 10, 0, 42]);
    beforeAll(async () => {
        dir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-thread-file-'));
        filename = path.join(dir, '中文 & original.xlsx');
        await fs.writeFile(filename, original);
    });
    afterAll(async () => {
        await fs.rm(dir, { recursive: true, force: true });
    });

    it('delivers binary/unknown formats as resources without model file/base64 parts or rewriting bytes', async () => {
        expect(await prepareThreadFileResource(filename, '  return original  ')).toEqual({
            type: 'file',
            path: filename,
            title: '中文 & original.xlsx',
            description: 'return original',
        });
        expect(await fs.readFile(filename)).toEqual(original);
    });
    it('rejects missing files and directories honestly', async () => {
        await expect(prepareThreadFileResource(path.join(dir, 'absent'))).rejects.toMatchObject({ status: 404 });
        await expect(prepareThreadFileResource(dir)).rejects.toMatchObject({ status: 400 });
    });
    it.each([
        null,
        {},
        { filePath: 1 },
        { filePath: ' ' },
        { filePath: 'bad\0path' },
        { filePath: 'x', caption: {} },
        { filePath: 'x', caption: 'x'.repeat(2001) },
        { filePath: 'x', messageId: null },
        { filePath: 'x', messageId: ' ' },
    ])('rejects malformed delivery before filesystem work: %j', body => {
        expect(() => parseThreadFileDelivery(body)).toThrow();
    });
    it('accepts optional caption and exact live turn id', () => {
        expect(parseThreadFileDelivery({ filePath: filename, messageId: 'live', caption: 'ok' })).toEqual({
            filePath: filename,
            messageId: 'live',
            caption: 'ok',
        });
    });
    it('attaches to the existing live turn without appending another active-path row', () => {
        expect(resolveThreadFileMessage('live', 'live', true)).toBe('live');
        expect(resolveThreadFileMessage(undefined, 'live', true)).toBe('live');
        expect(resolveThreadFileMessage(undefined, null, false)).toBeNull();
    });
    it.each([
        ['old', 'new', true],
        ['old', null, false],
        [undefined, null, true],
    ] as const)('does not deliver stale/unfinished ownership into a different bubble', (requested, live, generating) => {
        expect(() => resolveThreadFileMessage(requested, live, generating)).toThrowError('delivery');
    });
    it('keeps explicit receipt resources when slow extraction returns overlapping/different artifacts', () => {
        const explicit = { type: 'file' as const, path: filename, title: 'original', description: 'explicit receipt' };
        const additional = { type: 'website' as const, target: 'https://example.com' };
        expect(mergeEndResources([explicit], [{ type: 'file', path: filename, description: 'guessed' }, additional])).toEqual([explicit, additional]);
        expect(mergeEndResources([explicit], [])).toEqual([explicit]);
        expect(mergeEndResources(undefined, [explicit])).toEqual([explicit]);
    });
    it('takes the new caption of a file sent again, in its old place', () => {
        const file = { type: 'file' as const, path: filename, title: 'original', description: 'first draft' };
        const site = { type: 'website' as const, target: 'https://example.com' };
        const again = { ...file, description: 'final, signed' };
        expect(deliverEndResource([file, site], again)).toEqual([again, site]);
        // Sent again without one, it keeps what it had.
        expect(deliverEndResource([file, site], { type: 'file', path: filename, title: 'original' })).toEqual([file, site]);
        expect(deliverEndResource(undefined, file)).toEqual([file]);
    });
    it('honors bridge-authenticated Go live message id for deferred Node-less Go turns', () => {
        // Node-less Go turn active while mirror is caught up & running: resolves to Go's live id.
        const active = resolveLiveThreadDeliveryState({
            goLiveMessageId: 'th--go-live',
            mirror: { running: true, verdict: 'disagrees' },
            nodeGenerating: false,
            nodeInflightMessageId: null,
        });
        expect(active).toEqual({ generating: true, liveId: 'th--go-live' });
        expect(resolveThreadFileMessage('th--go-live', active.liveId, active.generating)).toBe('th--go-live');
        expect(() => resolveThreadFileMessage('th--stale', active.liveId, active.generating)).toThrow(ThreadFileDeliveryError);

        // Node just woke on demand (mirror lagging or absent): still trusts Go's live id.
        expect(
            resolveLiveThreadDeliveryState({
                goLiveMessageId: 'th--go-live',
                mirror: { running: false, verdict: 'lagging' },
                nodeGenerating: false,
                nodeInflightMessageId: null,
            })
        ).toEqual({ generating: true, liveId: 'th--go-live' });
        expect(
            resolveLiveThreadDeliveryState({
                goLiveMessageId: 'th--go-live',
                mirror: null,
                nodeGenerating: false,
                nodeInflightMessageId: null,
            })
        ).toEqual({ generating: true, liveId: 'th--go-live' });

        // Caught-up mirror says the Go turn ended/was stopped while e.g. TTS ran: rejects stale id.
        const ended = resolveLiveThreadDeliveryState({
            goLiveMessageId: 'th--go-live',
            mirror: { running: false, verdict: 'agrees' },
            nodeGenerating: false,
            nodeInflightMessageId: null,
        });
        expect(ended).toEqual({ generating: false, liveId: null });
        expect(() => resolveThreadFileMessage('th--go-live', ended.liveId, ended.generating)).toThrow('File delivery turn is no longer active');

        // Without Go live header (Node turn or Node-prepared Go turn): uses Node's inflight map.
        expect(
            resolveLiveThreadDeliveryState({
                goLiveMessageId: null,
                mirror: { running: true, verdict: 'agrees' },
                nodeGenerating: true,
                nodeInflightMessageId: 'th--node-live',
            })
        ).toEqual({ generating: true, liveId: 'th--node-live' });
        expect(
            resolveLiveThreadDeliveryState({
                goLiveMessageId: null,
                mirror: null,
                nodeGenerating: false,
                nodeInflightMessageId: 'th--leftover',
            })
        ).toEqual({ generating: false, liveId: null });
    });
});

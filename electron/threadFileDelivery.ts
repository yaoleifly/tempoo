import { promises as fs } from 'node:fs';
import path from 'node:path';
import type { AssistantEndResource } from './database-schema';

export class ThreadFileDeliveryError extends Error {
    constructor(
        public readonly status: number,
        message: string
    ) {
        super(message);
    }
}

export function parseThreadFileDelivery(body: unknown): { filePath: string; caption?: string; messageId?: string } {
    if (!body || typeof body !== 'object') throw new ThreadFileDeliveryError(400, 'Invalid file delivery request');
    const { filePath, caption, messageId } = body as Record<string, unknown>;
    if (typeof filePath !== 'string' || !filePath.trim() || filePath.includes('\0')) {
        throw new ThreadFileDeliveryError(400, 'filePath required');
    }
    if (caption !== undefined && (typeof caption !== 'string' || caption.length > 2000)) {
        throw new ThreadFileDeliveryError(400, 'caption must be a string of at most 2000 characters');
    }
    if (messageId !== undefined && (typeof messageId !== 'string' || !messageId.trim())) {
        throw new ThreadFileDeliveryError(400, 'Invalid messageId');
    }
    return { filePath, caption: caption as string | undefined, messageId: messageId as string | undefined };
}

/** Delivery is a lightweight resource, never a file/base64 part sent back to the model. */
export async function prepareThreadFileResource(filePath: string, caption?: string): Promise<AssistantEndResource> {
    const resolved = path.resolve(filePath);
    let stat;
    try {
        stat = await fs.stat(resolved);
    } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ENOENT') throw new ThreadFileDeliveryError(404, 'File not found');
        throw error;
    }
    if (!stat.isFile()) throw new ThreadFileDeliveryError(400, 'Not a file');
    return { type: 'file', path: resolved, title: path.basename(resolved), ...(caption?.trim() ? { description: caption.trim() } : {}) };
}

/** An obsolete tool cannot append a new bubble into a different/newer active path. */
export function resolveThreadFileMessage(requestedId: string | undefined, liveId: string | null, generating: boolean): string | null {
    if (requestedId && requestedId !== liveId) throw new ThreadFileDeliveryError(409, 'File delivery turn is no longer active');
    if (generating && !liveId) throw new ThreadFileDeliveryError(409, 'Assistant message is not ready for delivery');
    return liveId;
}

/**
 * Resolve live generation + message ownership for thread file/voice delivery.
 * When a Node-less Go turn defers to Node (e.g. on-device TTS or a relative
 * path), Go attaches the live turn's messageStorageId via a bridge-authenticated
 * header; Node honors it unless a caught-up Go registry mirror already reports
 * the turn has ended.
 */
export function resolveLiveThreadDeliveryState(opts: {
    goLiveMessageId: string | null;
    mirror: { running: boolean; verdict?: string } | null;
    nodeGenerating: boolean;
    nodeInflightMessageId: string | null;
}): { generating: boolean; liveId: string | null } {
    if (opts.goLiveMessageId) {
        if (opts.mirror && opts.mirror.verdict !== 'lagging' && !opts.mirror.running) {
            return { generating: false, liveId: null };
        }
        return { generating: true, liveId: opts.goLiveMessageId };
    }
    const generating = opts.mirror ? opts.mirror.running : opts.nodeGenerating;
    return { generating, liveId: generating ? opts.nodeInflightMessageId : null };
}

const endResourceKey = (resource: AssistantEndResource) => `${resource.type}:${resource.type === 'file' ? resource.path : resource.target}`;

/** Preserve explicit deliveries when slower semantic extraction completes after the turn. */
export function mergeEndResources(existing: AssistantEndResource[] = [], incoming: AssistantEndResource[] = []): AssistantEndResource[] {
    const seen = new Set<string>();
    return [...existing, ...incoming].filter(resource => {
        const key = endResourceKey(resource);
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
    });
}

/** An explicit delivery joins the message's files; one sent again with a caption takes the new one, in its old place. */
export function deliverEndResource(existing: AssistantEndResource[] = [], resource: AssistantEndResource): AssistantEndResource[] {
    const key = endResourceKey(resource);
    const current = resource.description ? existing.map(old => (endResourceKey(old) === key ? resource : old)) : existing;
    return mergeEndResources(current, [resource]);
}

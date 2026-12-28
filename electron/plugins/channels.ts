// Chats that a plugin carries into Alma (#382: QQ groups through OneBot).
// The plugin hands messages over and sends what it is given; who is answered, by which
// bot, in which conversation, is the Go server's (server-go/internal/
// pluginchannels), from what the user allowed in Settings.

import { describeFiles, dropFiles, fetchFiles, outgoingFiles } from './channel-files';
import type { ChannelAttachment, ChannelFileKind, ChannelOutgoingAttachment } from './channel-files';

export type { ChannelAttachment, ChannelFileKind, ChannelOutgoingAttachment };

export interface ChannelMessage {
    /** The message's id on its own network: the same id twice is answered once. */
    id: string | number;
    /** Which of the plugin's accounts got it, when it has several. */
    account?: string | number;
    chatId: string | number;
    chatName?: string;
    kind: 'private' | 'group';
    sender: { id: string | number; name?: string };
    /** May be left out when the message is only files. */
    text?: string;
    /** Group messages: does it name the bot (@)? */
    mentioned?: boolean;
    /** Pictures, files, voice messages and videos that came with it. */
    attachments?: ChannelAttachment[];
}

export interface ChannelOutgoing {
    account?: string;
    chatId: string;
    kind: 'private' | 'group';
    /** Empty when a file goes out alone. */
    text: string;
    /** The message this answers; only on the first part of a long answer. */
    replyTo?: string;
    /** Files to send, of the kinds the channel `accepts`; `text` is their caption. */
    attachments?: ChannelOutgoingAttachment[];
}

export interface ChannelDefinition {
    /** Unique within the plugin, e.g. "qq". */
    id: string;
    /** What the user sees in Settings. */
    name: string;
    /** Longest text the network takes, in UTF-16 units; 2000 by default. */
    maxLength?: number;
    /** What send() can carry besides text; nothing by default. */
    accepts?: ChannelFileKind[];
    /** Largest file the network takes, in bytes; 25 MB by default. */
    maxBytes?: number;
    send(message: ChannelOutgoing): Promise<void> | void;
}

/** What became of a message: `waiting` until the user allows its chat. */
export type ChannelResult = 'queued' | 'waiting' | 'ignored' | 'duplicate' | 'busy';

export interface PluginChannel {
    receive(message: ChannelMessage): Promise<ChannelResult>;
    dispose(): void;
}

/** Posts to the Go server; rejects with an error that carries `status`. */
export type ChannelBridge = (body: Record<string, unknown>) => Promise<unknown>;

interface Registered {
    pluginId: string;
    name: string;
    maxLength?: number;
    accepts?: ChannelFileKind[];
    maxBytes?: number;
    send: ChannelDefinition['send'];
}

const channels = new Map<string, Registered>();
let bridge: ChannelBridge | null = null;
// Registrations reach the server in the order they were made: a plugin that is
// switched off and on again must not end up unregistered.
let told: Promise<unknown> = Promise.resolve();

export function setChannelBridge(fn: ChannelBridge | null): void {
    bridge = fn;
}

function tell(key: string): Promise<void> {
    const next = told.then(async () => {
        if (!bridge) return;
        const c = channels.get(key);
        await bridge(
            c
                ? {
                      op: 'register',
                      channel: key,
                      plugin: c.pluginId,
                      name: c.name,
                      maxLength: c.maxLength,
                      accepts: c.accepts,
                      maxBytes: c.maxBytes,
                  }
                : { op: 'unregister', channel: key }
        );
    });
    told = next.catch(() => undefined);
    return next;
}

const text = (v: unknown): string => (typeof v === 'string' || typeof v === 'number' ? String(v) : '');

function wire(m: ChannelMessage): Record<string, unknown> {
    if (!m || typeof m !== 'object') throw new Error('receive() takes a message object');
    const attachments = describeFiles(m.attachments);
    return {
        id: text(m.id),
        account: text(m.account),
        chatId: text(m.chatId),
        chatName: text(m.chatName),
        kind: m.kind,
        sender: { id: text(m.sender?.id), name: text(m.sender?.name) },
        text: text(m.text),
        mentioned: m.mentioned === true,
        ...(attachments.length > 0 && { attachments }),
    };
}

export function registerPluginChannel(pluginId: string, def: ChannelDefinition): PluginChannel {
    if (!def || !/^[A-Za-z0-9_-]{1,64}$/.test(def.id ?? '')) throw new Error('A channel id is 1–64 letters, digits, "-" or "_"');
    if (typeof def.send !== 'function') throw new Error(`Channel ${def.id} has no send()`);
    const key = `plugin:${pluginId}:${def.id}`;
    if (channels.has(key)) throw new Error(`Channel ${def.id} is already registered`);
    const mine: Registered = {
        pluginId,
        name: text(def.name) || def.id,
        maxLength: def.maxLength,
        accepts: Array.isArray(def.accepts) ? def.accepts : undefined,
        maxBytes: def.maxBytes,
        send: message => def.send(message),
    };
    channels.set(key, mine);
    const warn = (error: unknown) => console.warn(`[PluginChannels] ${key}: the server was not told:`, error);
    tell(key).catch(warn);
    const post = async (message: Record<string, unknown>): Promise<ChannelResult | 'fetch'> => {
        const body = { op: 'receive', channel: key, message };
        for (let again = false; ; again = true) {
            await told;
            if (channels.get(key) !== mine) throw new Error(`Channel ${def.id} is closed`);
            if (!bridge) throw new Error('Alma cannot take channel messages here');
            try {
                const out = (await bridge(body)) as { result?: ChannelResult | 'fetch' };
                return out?.result ?? 'ignored';
            } catch (error) {
                // 410: the server started again and knows no channel yet.
                if (again || (error as { status?: number }).status !== 410) throw error;
                await tell(key);
            }
        }
    };
    const take = async (sent: Record<string, unknown>, files: ChannelAttachment[]): Promise<ChannelResult> => {
        const first = await post(sent);
        if (first !== 'fetch') return first;
        const got = await fetchFiles(files);
        let result: ChannelResult | 'fetch' = 'ignored';
        try {
            result = await post({ ...sent, ready: true, dir: got.dir, attachments: got.files });
        } finally {
            // A message that is queued takes its files along.
            if (result !== 'queued') await dropFiles(got.dir);
        }
        return result === 'fetch' ? 'ignored' : result;
    };
    // One chat's messages arrive in the order they were handed over: a question
    // must not overtake the picture it is about, which is still loading.
    const lines = new Map<string, Promise<unknown>>();
    return {
        async receive(message) {
            const sent = wire(message);
            const line = `${sent.account}/${sent.chatId}`;
            const work = (lines.get(line) ?? Promise.resolve()).then(() => take(sent, message.attachments ?? []));
            const done = work
                .catch(() => undefined)
                .then(() => {
                    if (lines.get(line) === done) lines.delete(line);
                });
            lines.set(line, done);
            return work;
        },
        dispose() {
            if (channels.get(key) !== mine) return;
            channels.delete(key);
            tell(key).catch(warn);
        },
    };
}

/** A plugin that is switched off keeps no channel, disposed by itself or not. */
export function closePluginChannels(pluginId: string): void {
    for (const [key, c] of [...channels]) {
        if (c.pluginId !== pluginId) continue;
        channels.delete(key);
        tell(key).catch(error => console.warn(`[PluginChannels] ${key}: the server was not told:`, error));
    }
}

/** The server's side: has the plugin send one message. */
export async function sendToPluginChannel(body: Record<string, unknown>): Promise<{ ok: boolean; error?: string }> {
    const c = channels.get(text(body.channel));
    if (!c) return { ok: false, error: 'the plugin is not running' };
    try {
        await c.send({
            account: text(body.account) || undefined,
            chatId: text(body.chatId),
            kind: body.kind === 'group' ? 'group' : 'private',
            text: text(body.text),
            replyTo: text(body.replyTo) || undefined,
            attachments: outgoingFiles(body.attachments),
        });
        return { ok: true };
    } catch (error) {
        return { ok: false, error: error instanceof Error ? error.message : String(error) };
    }
}

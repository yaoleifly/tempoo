/**
 * Telegram Bot Adapter for Alma
 *
 * Lightweight Telegram Bot API client using native fetch.
 * Uses long polling (getUpdates) to receive messages and
 * sendMessage/editMessageText for responses.
 */

import * as fs from 'fs';
import { BoundedSeenSet } from './inbound-dedupe';
import { senderTagName } from './memory-platform';
import * as path from 'path';
import * as os from 'os';
// go-bridge(telegram, B19): Bot API requests go through the Go server when it sends them.
import { telegramFetch as networkFetch, goTelegramEnabled, postGoTelegramBrain, startGoPoll, stopGoPoll } from './telegram-wire';
import { TelegramGroupGate } from './telegram-group-gate';
import { richMessageText, withRichText } from './telegram-rich-text';
import { markdownToRichMessages, shouldSendAsRichMessage, type InputRichMessage } from './telegram-rich-message';
import { databaseService } from '../database-sqlite';
import { getAIModelByProviderId } from '../ai-model';

/** A message for the owner that the bot does not answer itself; the personal agent triages it. */
export interface TelegramExternalMessage {
    reason: 'stranger_dm' | 'owner_reply' | 'owner_mention';
    chatId: number;
    chatTitle?: string;
    isGroup: boolean;
    fromId: number;
    fromName: string;
    fromUsername?: string;
    text: string;
    messageId?: number;
}

export interface TelegramFileAttachment {
    path: string;
    name: string;
    mimeType?: string;
}

export function sanitizeTelegramFileName(raw: string | undefined, fallback = 'file'): string {
    if (!raw) return fallback;
    let out = '';
    let prevDot = false;
    for (let i = 0; i < raw.length; i++) {
        const code = raw.charCodeAt(i);
        // Strip ASCII control characters (0x00-0x1F, 0x7F)
        if (code <= 0x1f || code === 0x7f) continue;
        let ch = raw[i];
        // Replace path separators and Windows-illegal characters
        if (ch === '/' || ch === '\\' || ch === ':' || ch === '*' || ch === '?' || ch === '"' || ch === '<' || ch === '>' || ch === '|') {
            ch = '_';
        }
        // Collapse consecutive dots to prevent ".." traversal
        if (ch === '.') {
            if (prevDot) continue;
            prevDot = true;
        } else {
            prevDot = false;
        }
        out += ch;
    }
    let start = 0;
    let end = out.length;
    while (start < end && (out[start] === '.' || out[start].trim() === '')) start++;
    while (end > start && (out[end - 1] === '.' || out[end - 1].trim() === '')) end--;
    const cleaned = out.slice(start, end);
    return cleaned || fallback;
}

export function formatTelegramDownloadError(rawError: string): string {
    const trimmed = rawError.trim();
    if (/file is too big/i.test(trimmed)) {
        return 'file exceeds Telegram Bot API 20 MB download limit';
    }
    return trimmed || 'unknown download error';
}

/** How long after Alma's last reply in a group a message counts as still talking to
 * it: group-settings.json continueSeconds, 120 s when unset or not a number, 0 = off. */
export function continueWindowMs(seconds: unknown): number {
    if (seconds === null || seconds === undefined) return 120_000;
    const n = Number(seconds);
    if (!Number.isFinite(n)) return 120_000;
    return Math.max(0, n) * 1000;
}

export interface TelegramSettings {
    enabled: boolean;
    botToken: string;
    allowedUserIds?: string[] | string; // If empty, all users allowed
    ownerId?: string; // Owner's Telegram user ID — used for private gossip DMs etc.
}

interface TelegramUpdate {
    update_id: number;
    message?: {
        message_id: number;
        message_thread_id?: number;
        from?: { id: number; first_name?: string; last_name?: string; username?: string; is_bot?: boolean };
        chat: { id: number; type: string; title?: string };
        text?: string;
        voice?: { file_id: string; duration: number; mime_type?: string; file_size?: number };
        audio?: { file_id: string; duration: number; mime_type?: string; file_size?: number };
        photo?: Array<{ file_id: string; file_unique_id: string; width: number; height: number; file_size?: number }>;
        document?: { file_id: string; file_unique_id: string; file_name?: string; mime_type?: string; file_size?: number };
        video?: {
            file_id: string;
            file_unique_id: string;
            file_name?: string;
            mime_type?: string;
            duration?: number;
            width?: number;
            height?: number;
            file_size?: number;
        };
        video_note?: { file_id: string; file_unique_id: string; duration?: number; length?: number; file_size?: number };
        media_group_id?: string;
        caption?: string;
        date: number;
        new_chat_members?: Array<{ id: number; first_name?: string; username?: string; is_bot?: boolean }>;
        migrate_to_chat_id?: number;
        migrate_from_chat_id?: number;
        reply_to_message?: {
            message_id: number;
            from?: { id: number; first_name?: string; username?: string; is_bot?: boolean };
            text?: string;
            caption?: string;
            photo?: Array<{ file_id: string; file_unique_id: string; width: number; height: number; file_size?: number }>;
            document?: { file_id: string; file_unique_id: string; file_name?: string; mime_type?: string; file_size?: number };
        };
    };
    callback_query?: {
        id: string;
        from: { id: number };
        message?: { message_id: number; chat: { id: number } };
        data?: string;
    };
    message_reaction?: {
        chat: { id: number };
        message_id: number;
        user?: { id: number; first_name?: string };
        date: number;
        new_reaction: Array<{ type: string; emoji?: string }>;
    };
}

type TelegramMessage = NonNullable<TelegramUpdate['message']>;
type TelegramReplyMessage = NonNullable<TelegramMessage['reply_to_message']>;

interface TelegramSendResult {
    ok: boolean;
    result?: { message_id: number };
    description?: string;
}

interface GroupMessage {
    from: string;
    text: string;
    isBot: boolean;
    timestamp: number;
    messageId?: number;
}

let goPollKeySeq = 0;

export class TelegramBot {
    private token: string;
    private botId: number | null = null;
    private botUsername: string | null = null;
    private offset = 0;
    private seenUpdates = new BoundedSeenSet();
    private running = false;
    private abortController: AbortController | null = null;
    private allowedUserIds: Set<string>;
    private groupGate = new TelegramGroupGate();
    // Recent message history per group chat for context-aware response detection
    private groupHistory: Map<number, GroupMessage[]> = new Map();
    private static readonly GROUP_HISTORY_MAX = 50;
    private static readonly GROUP_HISTORY_TTL_MS = 2 * 60 * 60 * 1000; // 2 hours
    // Track last bot reply time per group for "cold chat" detection
    private lastBotReplyTime: Map<number, number> = new Map();
    // State file path for persistence
    private static readonly STATE_FILE = path.join(os.homedir(), '.config', 'alma', 'groups', 'state.json');
    // Debounce state persistence writes
    private stateSaveTimer: ReturnType<typeof setTimeout> | null = null;
    // Track skipped (unresponded) messages per group
    private skippedMessages: Map<number, GroupMessage[]> = new Map();
    private activeTopicId: Map<number, number> = new Map(); // chatId -> last seen message_thread_id (forum topic)
    // Debounce for AI detection per group
    private detectionDebounce: Map<number, ReturnType<typeof setTimeout>> = new Map();
    private pendingDetection: Map<number, { senderName: string; text: string; msg: TelegramMessage }[]> = new Map();
    private static readonly DETECTION_DEBOUNCE_MS = 1500; // Wait 1.5s for messages to settle
    // Media group (album) aggregation: buffer photos or documents with same media_group_id
    private mediaGroupBuffer: Map<
        string,
        {
            chatId: number;
            userId: number;
            username?: string;
            messageId: number;
            caption?: string;
            fwdPrefix?: string;
            replyContext?: string;
            replyPhotoPath?: string;
            imagePaths: string[];
            filePaths: TelegramFileAttachment[];
            failedFiles: Array<{ name: string; reason: string }>;
            isDocumentGroup: boolean;
            isGroup: boolean;
            mediaDir: string;
            topicId?: number;
            timer: ReturnType<typeof setTimeout>;
        }
    > = new Map();
    private static readonly MEDIA_GROUP_DEBOUNCE_MS = 800; // Wait for all items in album
    private onMessage: (
        chatId: number,
        userId: number,
        text: string,
        username?: string,
        messageId?: number,
        voiceFileId?: string,
        imagePaths?: string[],
        topicId?: number,
        filePaths?: TelegramFileAttachment[]
    ) => void;
    private onCommand: (chatId: number, userId: number, command: string, args: string) => void;
    private onCallbackQuery?: (callbackQueryId: string, chatId: number, userId: number, data: string, messageId?: number) => void;
    private onExternal?: (m: TelegramExternalMessage) => void;
    private ownerId?: () => string | undefined;
    /** Learned from the owner's own messages, to spot @mentions of them. */
    private ownerUsername: string | null = null;

    constructor(
        token: string,
        opts: {
            allowedUserIds?: string[] | string;
            onMessage: (
                chatId: number,
                userId: number,
                text: string,
                username?: string,
                messageId?: number,
                voiceFileId?: string,
                imagePaths?: string[],
                topicId?: number,
                filePaths?: TelegramFileAttachment[]
            ) => void;
            onCommand: (chatId: number, userId: number, command: string, args: string) => void;
            onCallbackQuery?: (callbackQueryId: string, chatId: number, userId: number, data: string, messageId?: number) => void;
            /** Messages for the owner the bot will not answer (see TelegramExternalMessage). */
            onExternal?: (m: TelegramExternalMessage) => void;
            ownerId?: () => string | undefined;
            /** The Go brain this bot hands its messages to (message-bridge.ts startGoBrain). */
            goBrainId?: string;
            /** Go keeps groupHistory, lastBotReplyTime and ownerUsername (telegrambridge/ledger.go). */
            goLedger?: boolean;
            /** Go keeps the group detection queue and skippedMessages (telegrambridge/detect.go). */
            goDetect?: boolean;
            /** Go keeps passive and follow reactions, emotion analysis and sticker indexing (telegrambridge/sentiment.go). */
            goSentiment?: boolean;
            /** Go writes the private chat logs, chats/<chatId>_<date>.log (telegrambridge/chatlog.go). */
            goChatLog?: boolean;
            /** Go downloads private and directed media and hands the message on (telegrambridge/media.go). */
            goMedia?: boolean;
            goGroupMedia?: boolean;
            /** Go keeps the group metadata, the group logs, README.md and the forum topics (telegrambridge/groupmeta.go). */
            goGroup?: boolean;
        }
    ) {
        this.token = token;
        const allowed = typeof opts.allowedUserIds === 'string' ? JSON.parse(opts.allowedUserIds) : opts.allowedUserIds || [];
        this.allowedUserIds = new Set(allowed);
        this.onMessage = opts.onMessage;
        this.onCommand = opts.onCommand;
        this.onCallbackQuery = opts.onCallbackQuery;
        this.onExternal = opts.onExternal;
        this.ownerId = opts.ownerId;
        this.goBrainId = opts.goBrainId;
        this.goLedger = !!opts.goLedger;
        this.goDetect = this.goLedger && !!opts.goDetect;
        this.goSentiment = this.goDetect && !!opts.goSentiment;
        this.goChatLog = !!opts.goBrainId && !!opts.goChatLog;
        this.goMedia = this.goChatLog && !!opts.goMedia;
        this.goGroupMedia = this.goMedia && !!opts.goGroupMedia;
        this.goGroup = this.goLedger && !!opts.goGroup;
        // go-bridge(tg ledger): Go loads and saves state.json itself.
        if (!this.goLedger) this.loadState();
    }

    /**
     * go-bridge(tg ledger): Go is the single owner of the group ledger
     * (groupHistory, lastBotReplyTime, ownerUsername and their state.json).
     * Calls are chained, so a read sees every write made before it.
     */
    private goLedger = false;
    private goDetect = false;
    private goSentiment = false;
    private goChatLog = false;
    private goMedia = false;
    private goGroupMedia = false;
    private goGroup = false;
    private ledgerChain: Promise<unknown> = Promise.resolve();

    /** Settles once every ledger call made so far has (a message posted after it sees their writes). */
    ledgerFence(): Promise<void> {
        return this.ledgerChain.then(() => {});
    }

    /** groupMeta's titles, types and member counts: this bot's own, or Go's (one chat's, when chatId is given). */
    private async groupMetaView(chatId?: number): Promise<Map<number, { title: string; type: string; members: number }>> {
        if (!this.goGroup) {
            const view = new Map<number, { title: string; type: string; members: number }>();
            for (const [id, meta] of this.groupMeta) {
                if (chatId === undefined || id === chatId) view.set(id, { title: meta.title, type: meta.type, members: meta.members.size });
            }
            return view;
        }
        try {
            const v = await this.ledgerCall<Array<[number, { title: string; type: string; members: number }]>>(
                'meta-view',
                chatId === undefined ? {} : { chatId }
            );
            return new Map(v || []);
        } catch (err) {
            console.warn('[TelegramBot] group metadata view failed:', err);
            return new Map();
        }
    }

    private ledgerCall<T>(call: string, args: Record<string, unknown> = {}): Promise<T> {
        const next = this.ledgerChain
            .then(() => postGoTelegramBrain({ op: 'group-history', call, id: this.goBrainId, ...args }))
            .then(r => (r as { result?: unknown } | null)?.result as T);
        this.ledgerChain = next.catch(() => {});
        return next;
    }

    private ledgerWrite(call: string, args: Record<string, unknown>): void {
        this.ledgerCall(call, args).catch(err => console.warn(`[TelegramBot] group ledger ${call} failed:`, err));
    }

    /** The ledger as Maps: this bot's own, or Go's (one chat's, when chatId is given). */
    private async ledgerView(chatId?: number): Promise<{
        history: Map<number, GroupMessage[]>;
        lastReply: Map<number, number>;
        ownerUsername: string | null;
        skipped: Map<number, GroupMessage[]>;
    }> {
        if (!this.goLedger)
            return { history: this.groupHistory, lastReply: this.lastBotReplyTime, ownerUsername: this.ownerUsername, skipped: this.skippedMessages };
        try {
            const v = await this.ledgerCall<{
                history?: Array<[number, GroupMessage[]]>;
                lastBotReply?: Array<[number, number]>;
                ownerUsername?: string | null;
                skipped?: Array<[number, GroupMessage[]]>;
            } | null>('view', chatId === undefined ? {} : { chatId });
            return {
                history: new Map(v?.history ?? []),
                lastReply: new Map(v?.lastBotReply ?? []),
                ownerUsername: v?.ownerUsername ?? null,
                skipped: this.goDetect ? new Map(v?.skipped ?? []) : this.skippedMessages,
            };
        } catch (err) {
            console.warn('[TelegramBot] group ledger read failed:', err);
            return { history: new Map(), lastReply: new Map(), ownerUsername: null, skipped: this.goDetect ? new Map() : this.skippedMessages };
        }
    }

    private emitExternal(m: TelegramExternalMessage): void {
        console.log(`[TelegramBot] external message ${m.reason} from ${m.fromId}`);
        try {
            this.onExternal?.(m);
        } catch (err) {
            console.warn('[TelegramBot] external message handler failed:', err);
        }
    }

    /** Load persisted state (groupHistory + lastBotReplyTime) from disk */
    private loadState(): void {
        try {
            if (!fs.existsSync(TelegramBot.STATE_FILE)) return;
            const raw = JSON.parse(fs.readFileSync(TelegramBot.STATE_FILE, 'utf-8'));
            const now = Date.now();

            if (typeof raw.ownerUsername === 'string' && raw.ownerUsername) this.ownerUsername = raw.ownerUsername;

            // Restore lastBotReplyTime
            if (raw.lastBotReplyTime) {
                for (const [k, v] of Object.entries(raw.lastBotReplyTime)) {
                    this.lastBotReplyTime.set(Number(k), v as number);
                }
            }

            // Restore groupHistory (filter by TTL)
            if (raw.groupHistory) {
                for (const [k, msgs] of Object.entries(raw.groupHistory)) {
                    const valid = (msgs as GroupMessage[]).filter(m => now - m.timestamp < TelegramBot.GROUP_HISTORY_TTL_MS);
                    if (valid.length > 0) {
                        this.groupHistory.set(Number(k), valid);
                    }
                }
            }

            console.log(`[TelegramBot] Loaded state: ${this.lastBotReplyTime.size} reply times, ${this.groupHistory.size} group histories`);
        } catch (err) {
            console.error('[TelegramBot] Failed to load state:', err);
        }
    }

    /** Persist state to disk (debounced) */
    private saveState(): void {
        if (this.stateSaveTimer) clearTimeout(this.stateSaveTimer);
        this.stateSaveTimer = setTimeout(() => {
            try {
                const dir = path.dirname(TelegramBot.STATE_FILE);
                if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });

                const state = {
                    lastBotReplyTime: Object.fromEntries(this.lastBotReplyTime),
                    groupHistory: Object.fromEntries(
                        [...this.groupHistory.entries()].map(([k, v]) => [k, v.slice(-30)]) // Keep last 30
                    ),
                    ownerUsername: this.ownerUsername,
                    savedAt: new Date().toISOString(),
                };
                fs.writeFileSync(TelegramBot.STATE_FILE, JSON.stringify(state, null, 2));
            } catch (err) {
                console.error('[TelegramBot] Failed to save state:', err);
            }
        }, 2000); // Debounce 2s
    }

    private apiUrl(method: string): string {
        return `https://api.telegram.org/bot${this.token}/${method}`;
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private async apiCall(method: string, body?: Record<string, unknown>): Promise<any> {
        const resp = await networkFetch(this.apiUrl(method), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: body ? JSON.stringify(body) : undefined,
            signal: method === 'getUpdates' ? this.abortController?.signal : undefined,
        });
        return resp.json();
    }

    private identity: Promise<void> | null = null;

    /**
     * go-bridge(tg bot, G39): a headless bot (never started; Go runs the poll) learns its own id and
     * username once, for the reply context and the detection it still runs here.
     */
    identify(): Promise<void> {
        if (this.botId) return Promise.resolve();
        this.identity ??= this.apiCall('getMe')
            .then(me => {
                if (me.ok && me.result?.id) {
                    this.botId = me.result.id;
                    this.botUsername = me.result.username || null;
                }
            })
            .catch(err => console.error('[TelegramBot] Failed to get bot info:', err))
            .finally(() => {
                if (!this.botId) this.identity = null;
            });
        return this.identity;
    }

    async start(): Promise<void> {
        if (this.running) return;
        this.running = true;
        // Fetch bot's own ID for reply detection
        try {
            const me = await this.apiCall('getMe');
            if (me.ok && me.result?.id) {
                this.botId = me.result.id;
                this.botUsername = me.result.username || null;
                console.log(`[TelegramBot] Bot ID: ${this.botId}, username: @${this.botUsername}`);
            }
        } catch (err) {
            console.error('[TelegramBot] Failed to get bot info:', err);
        }
        console.log('[TelegramBot] Starting long polling...');
        // Initialize group metadata from existing log files + Telegram API
        this.initGroupMetaFromLogs().catch(err => {
            console.error('[TelegramBot] Failed to init group meta:', err);
        });
        if (goTelegramEnabled()) {
            // go-bridge(telegram): Go runs the getUpdates long poll and hands
            // each batch to ingestGoUpdates, in order.
            const generation = ++this.pollGeneration;
            startGoPoll(this, this.token, this.offset, this.goBrainId, this.goPollKey)
                .then(id => {
                    if (!this.running || generation !== this.pollGeneration) {
                        stopGoPoll(id).catch(() => {});
                        return;
                    }
                    this.goPollId = id;
                })
                .catch(err => {
                    console.error('[TelegramBot] Go poll did not start, polling from here:', err);
                    if (this.running && generation === this.pollGeneration) this.pollLoop();
                });
            return;
        }
        this.pollLoop();
    }

    async stop(): Promise<void> {
        this.running = false;
        this.pollGeneration++;
        this.abortController?.abort();
        this.abortController = null;
        for (const group of this.mediaGroupBuffer.values()) {
            clearTimeout(group.timer);
        }
        this.mediaGroupBuffer.clear();
        if (this.goPollId) {
            const id = this.goPollId;
            this.goPollId = null;
            stopGoPoll(id).catch(err => console.warn('[TelegramBot] Go poll stop failed:', err));
        }
        console.log('[TelegramBot] Stopped');
    }

    private goPollId: string | null = null;
    /** This bot's key for Go's poll: Go keeps its offset and seen set under it. */
    private readonly goPollKey = `tgbot-${process.pid}-${++goPollKeySeq}-${Date.now().toString(36)}`;
    private pollGeneration = 0;
    private goBrainId?: string;

    /** go-bridge(telegram): one getUpdates batch from Go's poll — pollLoop's loop body. */
    ingestGoUpdates(updates: unknown[], claimed?: ReadonlySet<number>, fresh?: number[]): number | null {
        if (!this.running) return null;
        for (const update of updates as TelegramUpdate[]) {
            this.offset = update.update_id + 1;
            if (this.seenUpdates.checkAndMark(String(update.update_id))) continue;
            // The Go brain preprocesses this one itself (telegrambridge/update.go).
            if (claimed?.has(update.update_id)) {
                fresh?.push(update.update_id);
                continue;
            }
            this.handleUpdate(update);
        }
        return this.offset;
    }

    /** go-bridge(telegram): Go cannot poll for this bot; poll from here. */
    pollFromNode(state?: { offset: unknown; seen: string[] }): void {
        this.goPollId = null;
        if (state) {
            // Go kept them: go on from there.
            if (typeof state.offset === 'number') this.offset = state.offset;
            this.seenUpdates = new BoundedSeenSet();
            for (const id of state.seen) this.seenUpdates.checkAndMark(id);
        }
        if (this.running) this.pollLoop();
    }

    isRunning(): boolean {
        return this.running;
    }

    private consecutiveErrors = 0;

    private async pollLoop(): Promise<void> {
        while (this.running) {
            try {
                this.abortController = new AbortController();
                const result = await this.apiCall('getUpdates', {
                    offset: this.offset,
                    timeout: 15, // 15s server-side wait, fits within networkFetch's 30s client timeout
                    allowed_updates: ['message', 'callback_query', 'message_reaction'],
                });

                if (!result.ok || !Array.isArray(result.result)) {
                    this.consecutiveErrors++;
                    const backoff = Math.min(5000 * Math.pow(2, this.consecutiveErrors - 1), 60000);
                    console.error(`[TelegramBot] getUpdates error (attempt ${this.consecutiveErrors}): ${result.description}. Retrying in ${backoff}ms`);
                    await this.sleep(backoff);
                    continue;
                }

                // Reset error counter on success
                this.consecutiveErrors = 0;

                for (const update of result.result as TelegramUpdate[]) {
                    this.offset = update.update_id + 1;
                    // Belt over the offset: a crash between processing and the next
                    // getUpdates (which commits the offset server-side) replays the
                    // batch — never process the same update twice.
                    if (this.seenUpdates.checkAndMark(String(update.update_id))) continue;
                    this.handleUpdate(update);
                }
            } catch (err: unknown) {
                if (err instanceof Error && err.name === 'AbortError') {
                    // Only break if we intentionally stopped
                    if (!this.running) break;
                    // Otherwise it's an unexpected abort — retry
                    console.warn('[TelegramBot] Unexpected abort, retrying...');
                    await this.sleep(2000);
                    continue;
                }
                this.consecutiveErrors++;
                const backoff = Math.min(5000 * Math.pow(2, this.consecutiveErrors - 1), 60000);
                console.error(`[TelegramBot] Poll error (attempt ${this.consecutiveErrors}):`, err, (err as Error)?.cause || '');
                console.log(`[TelegramBot] Retrying in ${backoff}ms...`);
                await this.sleep(backoff);
            }
        }
        console.log(`[TelegramBot] Poll loop ended. running=${this.running}`);
    }

    private bufferMediaGroupItem(
        groupId: string,
        meta: {
            chatId: number;
            userId: number;
            username?: string;
            messageId: number;
            caption?: string;
            fwdPrefix?: string;
            replyContext?: string;
            replyPhotoPath?: string;
            isGroup: boolean;
            mediaDir: string;
            topicId?: number;
        },
        item: {
            imagePath?: string;
            file?: TelegramFileAttachment;
            failedFile?: { name: string; reason: string };
            isDocument?: boolean;
        }
    ): void {
        const existing = this.mediaGroupBuffer.get(groupId);
        if (existing) {
            if (item.imagePath) existing.imagePaths.push(item.imagePath);
            if (item.file) existing.filePaths.push(item.file);
            if (item.failedFile) existing.failedFiles.push(item.failedFile);
            if (item.isDocument) existing.isDocumentGroup = true;
            if (meta.caption && !existing.caption) existing.caption = meta.caption;
            if (meta.fwdPrefix && !existing.fwdPrefix) existing.fwdPrefix = meta.fwdPrefix;
            if (meta.replyContext && !existing.replyContext) existing.replyContext = meta.replyContext;
            if (meta.replyPhotoPath && !existing.replyPhotoPath) existing.replyPhotoPath = meta.replyPhotoPath;
            clearTimeout(existing.timer);
            existing.timer = setTimeout(() => this.flushMediaGroup(groupId), TelegramBot.MEDIA_GROUP_DEBOUNCE_MS);
            return;
        }
        const timer = setTimeout(() => this.flushMediaGroup(groupId), TelegramBot.MEDIA_GROUP_DEBOUNCE_MS);
        this.mediaGroupBuffer.set(groupId, {
            chatId: meta.chatId,
            userId: meta.userId,
            username: meta.username,
            messageId: meta.messageId,
            caption: meta.caption,
            fwdPrefix: meta.fwdPrefix,
            replyContext: meta.replyContext,
            replyPhotoPath: meta.replyPhotoPath,
            imagePaths: item.imagePath ? [item.imagePath] : [],
            filePaths: item.file ? [item.file] : [],
            failedFiles: item.failedFile ? [item.failedFile] : [],
            isDocumentGroup: item.isDocument === true,
            isGroup: meta.isGroup,
            mediaDir: meta.mediaDir,
            topicId: meta.topicId,
            timer,
        });
    }

    /**
     * Flush a buffered media group (album) — called after debounce timer.
     * Merges all downloaded photos or documents into one onMessage call.
     */
    private flushMediaGroup(groupId: string): void {
        const group = this.mediaGroupBuffer.get(groupId);
        if (!group) return;
        this.mediaGroupBuffer.delete(groupId);

        const {
            chatId,
            userId,
            username,
            messageId,
            caption: rawCaption,
            fwdPrefix,
            replyContext,
            replyPhotoPath,
            imagePaths,
            filePaths,
            failedFiles,
            isDocumentGroup,
            isGroup,
            topicId: groupTopicId,
        } = group;
        const allImagePaths: string[] = [];
        if (replyPhotoPath) allImagePaths.push(replyPhotoPath);
        allImagePaths.push(...imagePaths);

        if (!isDocumentGroup) {
            let caption = rawCaption || `User sent ${imagePaths.length} photos`;
            if (fwdPrefix) caption = `${fwdPrefix} ${caption}`;
            if (replyContext) caption = `${replyContext} ${caption}`;

            // Log for private chats
            if (!isGroup) {
                this.appendToChatLog(
                    chatId,
                    username || String(userId),
                    `[album: ${imagePaths.length} photos] ${rawCaption || ''}`.trim(),
                    false,
                    Date.now(),
                    messageId,
                    userId,
                    username
                ).catch(() => {});
            }

            console.log(`[TelegramBot] Flushing media_group ${groupId}: ${allImagePaths.length} images`);
            this.onMessage(chatId, userId, caption, username, messageId, undefined, allImagePaths, groupTopicId);
            return;
        }

        // Document album
        if (imagePaths.length === 0 && filePaths.length === 0) {
            if (rawCaption) {
                const failNotes = failedFiles.map(f => `[Failed to download file ${f.name}: ${f.reason}]`);
                let text = `${rawCaption}\n\n${failNotes.join('\n')}`;
                if (fwdPrefix) text = `${fwdPrefix} ${text}`;
                if (replyContext) text = `${replyContext} ${text}`;
                this.onMessage(chatId, userId, text, username, messageId, undefined, allImagePaths.length > 0 ? allImagePaths : undefined, groupTopicId);
            } else if (failedFiles.length === 1) {
                void this.sendMessage(
                    chatId,
                    `❌ Failed to download file "${failedFiles[0].name}": ${failedFiles[0].reason}`,
                    undefined,
                    messageId,
                    groupTopicId
                ).catch(err => console.error('[TelegramBot] Failed to send download error reply:', err));
            } else if (failedFiles.length > 1) {
                const lines = failedFiles.map(f => `- ${f.name}: ${f.reason}`).join('\n');
                void this.sendMessage(chatId, `❌ Failed to download ${failedFiles.length} files:\n${lines}`, undefined, messageId, groupTopicId).catch(err =>
                    console.error('[TelegramBot] Failed to send download error reply:', err)
                );
            }
            return;
        }

        const notes: string[] = [
            ...filePaths.map(f => `[User sent a file: ${f.name}, saved to: ${f.path}]`),
            ...failedFiles.map(f => `[Failed to download file ${f.name}: ${f.reason}]`),
        ];
        let text: string;
        if (notes.length > 0) {
            text = rawCaption ? `${rawCaption}\n\n${notes.join('\n')}` : notes.join('\n');
        } else {
            text = rawCaption || `User sent ${imagePaths.length} image files`;
        }
        if (fwdPrefix) text = `${fwdPrefix} ${text}`;
        if (replyContext) text = `${replyContext} ${text}`;

        if (!isGroup) {
            const totalCount = imagePaths.length + filePaths.length;
            this.appendToChatLog(
                chatId,
                username || String(userId),
                `[album: ${totalCount} files] ${rawCaption || ''}`.trim(),
                false,
                Date.now(),
                messageId,
                userId,
                username
            ).catch(() => {});
        }

        console.log(`[TelegramBot] Flushing media_group ${groupId}: ${allImagePaths.length} images, ${filePaths.length} files`);
        this.onMessage(
            chatId,
            userId,
            text,
            username,
            messageId,
            undefined,
            allImagePaths.length > 0 ? allImagePaths : undefined,
            groupTopicId,
            filePaths.length > 0 ? filePaths : undefined
        );
    }

    /**
     * handleUpdate's private / directed media branch, with the files downloaded here: true when it took
     * the message. The replied-to photo, if any, is pushed to allImagePaths for the text branch.
     */
    private async nodeMediaBranch(
        msg: TelegramMessage & { from: NonNullable<TelegramMessage['from']> },
        isGroup: boolean,
        topicId: number | undefined,
        replyContext: string | null,
        fwdPrefix: string | null,
        mediaDir: string,
        allImagePaths: string[]
    ): Promise<boolean> {
        const userId = msg.from.id;
        const chatId = msg.chat.id;
        // Download photo from replied-to message (if any)
        const replyPhotoPath = await this.downloadReplyPhoto(msg.reply_to_message);
        // Collect all image paths (reply photo + message photo)
        if (replyPhotoPath) allImagePaths.push(replyPhotoPath);

        // Handle voice/audio messages
        const voiceFileId = msg.voice?.file_id || msg.audio?.file_id;
        if (voiceFileId) {
            // Log voice for private chats
            if (!isGroup) {
                const sn = msg.from.first_name || msg.from.username || String(userId);
                this.appendToChatLog(chatId, sn, '[voice]', false, Date.now(), msg.message_id, userId, msg.from.username).catch(() => {});
            }
            // If replying to a photo, pass it along with voice
            if (allImagePaths.length > 0) {
                this.onMessage(
                    chatId,
                    userId,
                    replyContext || 'User sent a voice message replying to a photo',
                    msg.from.username,
                    msg.message_id,
                    voiceFileId,
                    allImagePaths,
                    topicId
                );
            } else {
                this.onMessage(chatId, userId, replyContext || '', msg.from.username, msg.message_id, voiceFileId, undefined, topicId);
            }
            return true;
        }

        // Handle photo messages (with media group / album aggregation)
        if (msg.photo && msg.photo.length > 0) {
            // Download this photo
            const largestPhoto = msg.photo[msg.photo.length - 1];
            let downloadedPath: string | undefined;
            try {
                const { url: fileUrl, error: fileUrlError } = await this.getFileUrlResult(largestPhoto.file_id);
                if (!fileUrl) {
                    throw new Error(fileUrlError || 'Telegram getFile failed');
                }
                const resp = await networkFetch(fileUrl);
                if (!resp.ok) {
                    throw new Error(`HTTP ${resp.status}`);
                }
                const buffer = Buffer.from(await resp.arrayBuffer());
                const ext = fileUrl.includes('.png') ? '.png' : '.jpg';
                const localPath = `${mediaDir}/alma-telegram-photo-${Date.now()}-${msg.message_id}${ext}`;
                await fs.promises.writeFile(localPath, buffer);
                downloadedPath = localPath;
            } catch (err) {
                console.error('[TelegramBot] Failed to download photo:', err);
            }

            // If this photo is part of a media group (album), buffer it
            if (msg.media_group_id && downloadedPath) {
                const groupId = msg.media_group_id;
                this.bufferMediaGroupItem(
                    groupId,
                    {
                        chatId,
                        userId,
                        username: msg.from.username,
                        messageId: msg.message_id,
                        caption: msg.caption?.trim() || undefined,
                        fwdPrefix: fwdPrefix || undefined,
                        replyContext: replyContext || undefined,
                        replyPhotoPath: replyPhotoPath || undefined,
                        isGroup,
                        mediaDir,
                        topicId,
                    },
                    { imagePath: downloadedPath }
                );
                console.log(`[TelegramBot] Buffered photo for media_group ${groupId}, count=${this.mediaGroupBuffer.get(groupId)?.imagePaths.length}`);
                return true;
            }

            // Single photo (no media_group_id) — process immediately
            if (downloadedPath) {
                allImagePaths.push(downloadedPath);
            }
            let caption = msg.caption?.trim() || 'User sent a photo';
            if (fwdPrefix) caption = `${fwdPrefix} ${caption}`;
            if (replyContext) caption = `${replyContext} ${caption}`;
            if (!isGroup && downloadedPath) {
                const sn = msg.from.first_name || msg.from.username || String(userId);
                this.appendToChatLog(
                    chatId,
                    sn,
                    `[photo: ${downloadedPath}] ${msg.caption || ''}`.trim(),
                    false,
                    Date.now(),
                    msg.message_id,
                    userId,
                    msg.from.username
                ).catch(() => {});
            }
            this.onMessage(chatId, userId, caption, msg.from.username, msg.message_id, undefined, allImagePaths, topicId);
            return true;
        }

        // Handle video messages
        if (msg.video || msg.video_note) {
            const vid = msg.video || msg.video_note;
            let downloadError = '';
            try {
                const { url: fileUrl, error: fileUrlError } = await this.getFileUrlResult(vid!.file_id);
                if (!fileUrl) {
                    downloadError = fileUrlError || 'Telegram getFile failed';
                } else {
                    const resp = await networkFetch(fileUrl);
                    if (!resp.ok) {
                        downloadError = `HTTP ${resp.status}`;
                    } else {
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const ext = msg.video?.mime_type?.split('/')[1] || 'mp4';
                        const localPath = `${mediaDir}/alma-telegram-video-${Date.now()}.${ext}`;
                        await fs.promises.writeFile(localPath, buffer);
                        let caption = msg.caption?.trim() || 'User sent a video';
                        if (fwdPrefix) caption = `${fwdPrefix} ${caption}`;
                        if (replyContext) caption = `${replyContext} ${caption}`;
                        caption += `\n\n[Video saved at: ${localPath}]\n[System hint: To analyze this video, use \`alma video analyze "${localPath}" "your prompt here"\` — this uses Gemini native video understanding. Do NOT use ffmpeg frame extraction.]`;
                        if (!isGroup) {
                            const sn = msg.from.first_name || msg.from.username || String(userId);
                            this.appendToChatLog(
                                chatId,
                                sn,
                                `[video: ${localPath}] ${msg.caption || ''}`.trim(),
                                false,
                                Date.now(),
                                msg.message_id,
                                userId,
                                msg.from.username
                            ).catch(() => {});
                        }
                        this.onMessage(chatId, userId, caption, msg.from.username, msg.message_id, undefined, undefined, topicId);
                        return true;
                    }
                }
            } catch (err) {
                downloadError = err instanceof Error ? err.message : String(err);
                console.error('[TelegramBot] Failed to download video:', err);
            }
            const reason = formatTelegramDownloadError(downloadError);
            const caption = msg.caption?.trim();
            if (caption) {
                let text = `${caption}\n\n[Failed to download video: ${reason}]`;
                if (fwdPrefix) text = `${fwdPrefix} ${text}`;
                if (replyContext) text = `${replyContext} ${text}`;
                this.onMessage(
                    chatId,
                    userId,
                    text,
                    msg.from.username,
                    msg.message_id,
                    undefined,
                    allImagePaths.length > 0 ? allImagePaths : undefined,
                    topicId
                );
            } else {
                await this.sendMessage(chatId, `❌ Failed to download video: ${reason}`, undefined, msg.message_id, topicId).catch(err =>
                    console.error('[TelegramBot] Failed to send video download error reply:', err)
                );
            }
            return true;
        }

        // Handle document/file messages (images sent as files, PDFs, etc., with media_group_id batching)
        if (msg.document) {
            const fileId = msg.document.file_id;
            const fileName = sanitizeTelegramFileName(msg.document.file_name);
            const isImage = /\.(jpg|jpeg|png|gif|webp|bmp)$/i.test(fileName);
            const caption = msg.caption?.trim() || '';
            let downloadedPath: string | undefined;
            let downloadError = '';
            try {
                const { url: fileUrl, error: fileUrlError } = await this.getFileUrlResult(fileId);
                if (!fileUrl) {
                    downloadError = fileUrlError || 'Telegram getFile failed';
                } else {
                    const resp = await networkFetch(fileUrl);
                    if (!resp.ok) {
                        downloadError = `HTTP ${resp.status}`;
                    } else {
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const localPath = `${mediaDir}/alma-telegram-${Date.now()}-${fileName}`;
                        await fs.promises.writeFile(localPath, buffer);
                        downloadedPath = localPath;
                    }
                }
            } catch (err) {
                downloadError = err instanceof Error ? err.message : String(err);
                console.error('[TelegramBot] Failed to download document:', err);
            }

            if (msg.media_group_id) {
                const groupId = msg.media_group_id;
                const meta = {
                    chatId,
                    userId,
                    username: msg.from.username,
                    messageId: msg.message_id,
                    caption: caption || undefined,
                    fwdPrefix: fwdPrefix || undefined,
                    replyContext: replyContext || undefined,
                    replyPhotoPath: replyPhotoPath || undefined,
                    isGroup,
                    mediaDir,
                    topicId,
                };
                if (downloadedPath) {
                    if (isImage) {
                        this.bufferMediaGroupItem(groupId, meta, { imagePath: downloadedPath, isDocument: true });
                    } else {
                        const fileAttachment: TelegramFileAttachment = {
                            path: downloadedPath,
                            name: fileName,
                            ...(msg.document.mime_type ? { mimeType: msg.document.mime_type } : {}),
                        };
                        this.bufferMediaGroupItem(groupId, meta, { file: fileAttachment, isDocument: true });
                    }
                } else {
                    const reason = formatTelegramDownloadError(downloadError);
                    this.bufferMediaGroupItem(groupId, meta, { failedFile: { name: fileName, reason }, isDocument: true });
                }
                const g = this.mediaGroupBuffer.get(groupId);
                console.log(
                    `[TelegramBot] Buffered document for media_group ${groupId}, files=${g?.filePaths.length ?? 0}, images=${g?.imagePaths.length ?? 0}`
                );
                return true;
            }

            if (downloadedPath) {
                if (!isGroup) {
                    const sn = msg.from.first_name || msg.from.username || String(userId);
                    this.appendToChatLog(
                        chatId,
                        sn,
                        `[file: ${downloadedPath}] ${caption}`.trim(),
                        false,
                        Date.now(),
                        msg.message_id,
                        userId,
                        msg.from.username
                    ).catch(() => {});
                }
                if (isImage) {
                    let text = caption || 'User sent an image file';
                    if (fwdPrefix) text = `${fwdPrefix} ${text}`;
                    if (replyContext) text = `${replyContext} ${text}`;
                    const imgs = [...allImagePaths, downloadedPath];
                    this.onMessage(chatId, userId, text, msg.from.username, msg.message_id, undefined, imgs, topicId);
                } else {
                    let text = caption
                        ? `${caption}\n\n[User sent a file: ${fileName}, saved to: ${downloadedPath}]`
                        : `[User sent a file: ${fileName}, saved to: ${downloadedPath}]`;
                    if (fwdPrefix) text = `${fwdPrefix} ${text}`;
                    if (replyContext) text = `${replyContext} ${text}`;
                    const fileAttachment: TelegramFileAttachment = {
                        path: downloadedPath,
                        name: fileName,
                        ...(msg.document.mime_type ? { mimeType: msg.document.mime_type } : {}),
                    };
                    this.onMessage(
                        chatId,
                        userId,
                        text,
                        msg.from.username,
                        msg.message_id,
                        undefined,
                        allImagePaths.length > 0 ? allImagePaths : undefined,
                        topicId,
                        [fileAttachment]
                    );
                }
                return true;
            }

            const reason = formatTelegramDownloadError(downloadError);
            if (caption) {
                let text = `${caption}\n\n[Failed to download file ${fileName}: ${reason}]`;
                if (fwdPrefix) text = `${fwdPrefix} ${text}`;
                if (replyContext) text = `${replyContext} ${text}`;
                this.onMessage(
                    chatId,
                    userId,
                    text,
                    msg.from.username,
                    msg.message_id,
                    undefined,
                    allImagePaths.length > 0 ? allImagePaths : undefined,
                    topicId
                );
            } else {
                await this.sendMessage(chatId, `❌ Failed to download file "${fileName}": ${reason}`, undefined, msg.message_id, topicId).catch(err =>
                    console.error('[TelegramBot] Failed to send document download error reply:', err)
                );
            }
            return true;
        }

        // Handle sticker messages — download file and pass to AI (static webp as image)
        if ((msg as Record<string, unknown>).sticker) {
            const sticker = (msg as Record<string, unknown>).sticker as {
                file_id: string;
                emoji?: string;
                set_name?: string;
                is_animated?: boolean;
                is_video?: boolean;
            };
            let stickerPath = '';
            try {
                const fileUrl = await this.getFileUrl(sticker.file_id);
                if (fileUrl) {
                    const resp = await networkFetch(fileUrl);
                    if (resp.ok) {
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const ext = sticker.is_video ? 'webm' : sticker.is_animated ? 'tgs' : 'webp';
                        stickerPath = `${mediaDir}/alma-telegram-sticker-${Date.now()}.${ext}`;
                        await fs.promises.writeFile(stickerPath, buffer);
                    }
                }
            } catch {
                /* ignore download errors */
            }
            let stickerInfo = stickerPath
                ? `User sent a sticker: ${sticker.emoji || '?'} (set: ${sticker.set_name || 'unknown'}, file: ${stickerPath}, file_id: ${sticker.file_id})`
                : `User sent a sticker: ${sticker.emoji || '?'} (set: ${sticker.set_name || 'unknown'}, file_id: ${sticker.file_id})`;
            if (fwdPrefix) stickerInfo = `${fwdPrefix} ${stickerInfo}`;
            if (!isGroup) {
                const sn = msg.from.first_name || msg.from.username || String(userId);
                const logText = stickerPath ? `[sticker: ${sticker.emoji || '?'} file:${stickerPath}]` : `[sticker: ${sticker.emoji || '?'}]`;
                this.appendToChatLog(chatId, sn, logText, false, Date.now(), msg.message_id, userId, msg.from.username).catch(() => {});
            }
            // For static webp stickers, pass as image so AI can see what the sticker looks like
            // Auto-index this sticker set (non-blocking)
            if (sticker.set_name) this.autoIndexStickerSet(sticker.set_name).catch(() => {});
            const isStaticImage = !!stickerPath && !sticker.is_animated && !sticker.is_video;
            if (isStaticImage) {
                this.onMessage(chatId, userId, stickerInfo, msg.from.username, msg.message_id, undefined, [stickerPath], topicId);
            } else {
                this.onMessage(chatId, userId, stickerInfo, msg.from.username, msg.message_id, undefined, undefined, topicId);
            }
            return true;
        }
        return false;
    }

    /**
     * go-bridge(tg bot, G39): Go's own bot hands a message whose media Go could not fetch (an unported
     * transport) to this headless bot's branch; not handled, it answers the reply photo for the text branch.
     */
    async goMediaFallback(
        msg: TelegramMessage,
        isGroup: boolean,
        replyContext: string | null,
        fwdPrefix: string | null
    ): Promise<{ handled: boolean; imagePaths: string[] }> {
        const imagePaths: string[] = [];
        if (!msg.from) return { handled: false, imagePaths };
        const mediaDir = path.join(os.homedir(), '.config', 'alma', isGroup ? 'groups' : 'chats', 'media');
        if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });
        const from = msg.from;
        const handled = await this.nodeMediaBranch({ ...msg, from }, isGroup, msg.message_thread_id, replyContext, fwdPrefix, mediaDir, imagePaths);
        return { handled, imagePaths };
    }

    /** go-bridge(tg bot, G39b): a group voice note Go's own bot saved, transcribed into the group's history. */
    goTranscribeGroupVoice(chatId: number, audioPath: string, senderName: string, messageId: number, skipCloud?: boolean): Promise<void> {
        return this.transcribeGroupVoice(chatId, audioPath, senderName, messageId, skipCloud === true);
    }

    /** go-bridge(tg bot, G39): an update Go's own bot leaves to this headless bot (a group message). */
    goHandleUpdate(update: TelegramUpdate): Promise<void> {
        return this.routeUpdate(update); // Go has already asked its own groupgate.go
    }

    private async handleUpdate(update: TelegramUpdate): Promise<void> {
        if (this.admits(update)) await this.routeUpdate(update);
    }

    /** With a list of allowed users set, whether the update is the bot's to read at all (telegram-group-gate.ts). */
    private admits(update: TelegramUpdate): boolean {
        if (this.allowedUserIds.size === 0) return true;
        const cq = update.callback_query;
        if (cq) {
            const chatId = cq.message?.chat?.id ?? 0;
            return chatId < 0 ? this.groupGate.has(chatId) : this.allowedUserIds.has(String(cq.from.id));
        }
        if (update.message_reaction) return this.groupGate.has(update.message_reaction.chat.id);
        const msg = update.message;
        if (!msg || (msg.chat.type !== 'group' && msg.chat.type !== 'supergroup')) return true;
        withRichText(msg);
        return this.groupGate.admits(
            msg,
            { id: this.botId, username: this.botUsername },
            id => this.allowedUserIds.has(String(id)) || String(id) === this.ownerId?.()
        );
    }

    private async routeUpdate(update: TelegramUpdate): Promise<void> {
        // Debug: log all incoming updates with chat info
        const debugMsg = update.message;
        if (debugMsg?.chat) {
            console.log(`[TelegramBot] Update received: chat=${debugMsg.chat.id} type=${debugMsg.chat.type} from=${debugMsg.from?.first_name}`);
        }
        // Handle callback query (inline keyboard button presses)
        if (update.callback_query) {
            const cq = update.callback_query;
            const cqChatId = cq.message?.chat?.id;
            const cqMessageId = cq.message?.message_id;
            if (cqChatId && cq.data && this.onCallbackQuery) {
                this.onCallbackQuery(cq.id, cqChatId, cq.from.id, cq.data, cqMessageId);
            }
            return;
        }

        // Handle reaction updates — follow along when others react
        if (update.message_reaction) {
            this.handleReactionUpdate(update.message_reaction).catch(() => {});
            return;
        }

        const msg = update.message;
        if (!msg || !msg.from) return;
        // A rich message (Bot API 10.1) has its words in rich_message only: give it a text before anything reads text || caption.
        withRichText(msg);

        // Debug: log raw reply_to_message from Telegram API
        if (msg.reply_to_message) {
            console.log('[TelegramBot] RAW reply_to_message:', JSON.stringify(msg.reply_to_message).substring(0, 500));
        }

        const userId = msg.from.id;
        const chatId = msg.chat.id;
        const chatType = msg.chat.type; // 'private', 'group', 'supergroup', 'channel'
        const isGroup = chatType === 'group' || chatType === 'supergroup';
        const topicId = msg.message_thread_id; // Forum/topic thread ID (undefined if not a forum group)
        if (topicId && isGroup) {
            if (this.goGroup && this.activeTopicId.get(chatId) !== topicId) this.ledgerWrite('topic', { chatId, topicId });
            this.activeTopicId.set(chatId, topicId);
        }

        // Persistent media directory for all downloaded files (not /tmp)
        const mediaDir = path.join(os.homedir(), '.config', 'alma', isGroup ? 'groups' : 'chats', 'media');
        if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });

        // Detect bot being added to a new group
        if (msg.new_chat_members && this.botId) {
            const botAdded = msg.new_chat_members.some(m => m.id === this.botId);
            if (botAdded && isGroup) {
                console.log(`[TelegramBot] Bot added to group: ${msg.chat.title} (${chatId})`);
                this.updateGroupMeta(chatId, msg.chat.title || `Group ${chatId}`, chatType);
                // Inject a synthetic "just joined" message into group history so Alma has context
                this.addToGroupHistory(
                    chatId,
                    'System',
                    `[Alma was just added to this group by ${msg.from.first_name || msg.from.username || 'someone'}. Alma should greet the group and ask what they were discussing to get context.]`,
                    false
                );
                // Trigger a response so Alma introduces herself
                const inviterName = msg.from.first_name || msg.from.username || String(userId);
                this.onMessage(
                    chatId,
                    userId,
                    `[System: You were just invited to this group "${msg.chat.title}" (chatId: ${chatId}) by ${inviterName}. FIRST, run \`alma group context ${chatId}\` to get group info (description, pinned messages, admins, member list, and any recent chat logs). Use this to understand what the group is about. Then greet the group naturally — show you understand the vibe. If there's an ongoing conversation, comment on it or ask to catch up. Be casual, like a friend walking into a room.]`,
                    msg.from.username,
                    msg.message_id,
                    undefined,
                    undefined,
                    topicId
                );
                return;
            }
        }

        const ownerId = this.ownerId?.();
        const fromOwner = !!ownerId && String(userId) === ownerId;
        if (fromOwner && msg.from.username && this.goLedger) {
            this.ledgerWrite('owner', { username: msg.from.username });
        } else if (fromOwner && msg.from.username && msg.from.username !== this.ownerUsername) {
            this.ownerUsername = msg.from.username;
            this.saveState();
        }

        // Security: check allowed users (a group was checked by admits)
        if (!isGroup && this.allowedUserIds.size > 0 && !this.allowedUserIds.has(String(userId))) {
            this.sendMessage(chatId, '⛔ 你没有使用此机器人的权限').catch(() => {});
            // Someone is trying to reach the owner through the bot: the owner may want to know.
            const text = msg.text || msg.caption || '';
            if (text && !msg.from.is_bot) {
                this.emitExternal({
                    reason: 'stranger_dm',
                    chatId,
                    isGroup: false,
                    fromId: userId,
                    fromName: [msg.from.first_name, msg.from.last_name].filter(Boolean).join(' ') || msg.from.username || String(userId),
                    fromUsername: msg.from.username,
                    text,
                    messageId: msg.message_id,
                });
            }
            return;
        }

        // Check ignore list (skip ignored users in group chats)
        const _ignored = isGroup && this.isUserIgnored(String(userId));
        if (_ignored) console.log(`[TelegramBot] Ignoring user ${userId} in group ${chatId}`);
        if (_ignored) {
            // Still track in group history for context, but don't respond
            const senderName = msg.from.first_name || msg.from.username || String(userId);
            this.updateGroupMeta(chatId, msg.chat.title || `Group ${chatId}`, chatType);
            this.addToGroupHistory(chatId, senderName, msg.text || msg.caption || '[media]', false, msg.from.username, msg.from.is_bot, userId, msg.message_id);
            return;
        }

        // Group chat: respond to @mentions, replies to bot, commands, or contextually directed messages
        if (isGroup) {
            const text = msg.text || msg.caption || '';
            const botUsername = this.botUsername;
            const isReplyToBot = msg.reply_to_message?.from?.id === this.botId;
            const isMentioned = botUsername && text.toLowerCase().includes(`@${botUsername.toLowerCase()}`);
            const isNameMentioned = text.toLowerCase().includes('alma');
            // In groups, only treat commands explicitly directed at this bot (e.g. /start@alma_bot or /start)
            // Ignore commands directed at other bots (e.g. /bot bob)
            const isCommand =
                text.startsWith('/') &&
                (() => {
                    const cmdPart = text.split(/\s/)[0]; // e.g. "/start@alma_bot"
                    if (cmdPart.includes('@')) {
                        // Explicitly addressed — check if it's for us
                        return this.botUsername ? cmdPart.toLowerCase().includes(`@${this.botUsername.toLowerCase()}`) : false;
                    }
                    // No @mention — could be for any bot, only handle known Alma commands
                    const knownCommands = ['start', 'help', 'new', 'list', 'switch', 'status', 'settings', 'continue'];
                    const cmd = cmdPart.substring(1).toLowerCase();
                    return knownCommands.includes(cmd);
                })();
            const senderName = msg.from.first_name || msg.from.username || String(userId);

            // Track group metadata (name, type, members)
            this.updateGroupMeta(chatId, msg.chat.title || `Group ${chatId}`, chatType);

            // Always track group messages for context
            // Download group photos and documents to persistent storage
            let groupMediaInfo = '';
            // go-bridge(tg group media): Go downloads the files and answers the history text; null keeps them here.
            let goGroup = false;
            if (
                this.goGroupMedia &&
                (msg.photo?.length || msg.document || msg.video || msg.video_note || msg.voice || msg.audio || (msg as Record<string, unknown>).sticker)
            ) {
                const r = await postGoTelegramBrain({ op: 'group-history', call: 'group-media', id: this.goBrainId, msg, token: this.token })
                    .then(r => (r as { result?: { info?: unknown; audioPath?: unknown } | null } | null)?.result)
                    .catch(err => {
                        console.warn('[TelegramBot] group media in Go failed:', err);
                        return null;
                    });
                if (r && typeof r.info === 'string') {
                    goGroup = true;
                    groupMediaInfo = r.info;
                    if (typeof r.audioPath === 'string') this.transcribeGroupVoice(chatId, r.audioPath, senderName, msg.message_id).catch(() => {});
                }
            }
            if (!goGroup && msg.photo && msg.photo.length > 0) {
                try {
                    const largestPhoto = msg.photo[msg.photo.length - 1];
                    const fileUrl = await this.getFileUrl(largestPhoto.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            const localPath = path.join(mediaDir, `${chatId}_photo_${Date.now()}.jpg`);
                            await fs.promises.writeFile(localPath, buffer);
                            groupMediaInfo = ` [image: ${localPath}]`;
                        }
                    }
                } catch {
                    /* ignore download errors for background group photos */
                }
            }
            if (!goGroup && msg.document) {
                try {
                    const fileUrl = await this.getFileUrl(msg.document.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            const fileName = sanitizeTelegramFileName(msg.document.file_name, `file_${Date.now()}`);
                            const localPath = path.join(mediaDir, `${chatId}_doc_${Date.now()}_${fileName}`);
                            await fs.promises.writeFile(localPath, buffer);
                            groupMediaInfo += ` [file: ${localPath}]`;
                        }
                    }
                } catch {
                    /* ignore download errors */
                }
            }
            if (!goGroup && (msg.video || msg.video_note)) {
                try {
                    const vid = msg.video || msg.video_note;
                    const fileUrl = await this.getFileUrl(vid!.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            const ext = msg.video?.mime_type?.split('/')[1] || 'mp4';
                            const localPath = path.join(mediaDir, `${chatId}_video_${Date.now()}.${ext}`);
                            await fs.promises.writeFile(localPath, buffer);
                            groupMediaInfo += ` [video: ${localPath}] [System hint: Use \`alma video analyze "${localPath}"\` for native video understanding, NOT ffmpeg]`;
                        }
                    }
                } catch {
                    /* ignore */
                }
            }
            if (!goGroup && (msg.voice || msg.audio)) {
                try {
                    const fileId = (msg.voice || msg.audio)!.file_id;
                    const fileUrl = await this.getFileUrl(fileId);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            const ext = msg.voice ? 'ogg' : 'mp3';
                            const localPath = path.join(mediaDir, `${chatId}_audio_${Date.now()}.${ext}`);
                            await fs.promises.writeFile(localPath, buffer);
                            groupMediaInfo += ` [audio: ${localPath}]`;
                            // Async transcription: update groupHistory with transcribed text (non-blocking)
                            this.transcribeGroupVoice(chatId, localPath, senderName, msg.message_id).catch(() => {});
                        }
                    }
                } catch {
                    /* ignore */
                }
            }
            if (!goGroup && (msg as Record<string, unknown>).sticker) {
                const sticker = (msg as Record<string, unknown>).sticker as {
                    file_id: string;
                    emoji?: string;
                    set_name?: string;
                    is_animated?: boolean;
                    is_video?: boolean;
                };
                try {
                    const fileUrl = await this.getFileUrl(sticker.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            const ext = sticker.is_video ? 'webm' : sticker.is_animated ? 'tgs' : 'webp';
                            const localPath = path.join(mediaDir, `${chatId}_sticker_${Date.now()}.${ext}`);
                            await fs.promises.writeFile(localPath, buffer);
                            groupMediaInfo += ` [sticker: ${sticker.emoji || '?'} set:${sticker.set_name || 'unknown'} file:${localPath}]`;
                        } else {
                            groupMediaInfo += ` [sticker: ${sticker.emoji || '?'} set:${sticker.set_name || 'unknown'}]`;
                        }
                    } else {
                        groupMediaInfo += ` [sticker: ${sticker.emoji || '?'} set:${sticker.set_name || 'unknown'}]`;
                    }
                } catch {
                    groupMediaInfo += ` [sticker: ${sticker.emoji || '?'} set:${sticker.set_name || 'unknown'}]`;
                }
                // Auto-index this sticker set (non-blocking)
                if (sticker.set_name) this.autoIndexStickerSet(sticker.set_name).catch(() => {});
            }
            this.addToGroupHistory(chatId, senderName, (text || '[media]') + groupMediaInfo, false, msg.from.username, msg.from.is_bot, userId, msg.message_id);

            // Extract link content from group messages (non-blocking)
            if (text) {
                this.extractAndInjectLinkContent(chatId, text).catch(() => {});
            }

            // Debounced emotion analysis (non-blocking)
            this.debouncedEmotionAnalysis(chatId);

            // Passive reaction: occasionally react to interesting group messages (non-blocking)
            if (text && !msg.from.is_bot && msg.message_id) {
                this.maybePassiveReaction(chatId, msg.message_id, senderName, text, msg.date).catch(() => {});
            }

            // Cache avatar + ensure profile exists + enrich with getChatMember (non-blocking)
            const uname = msg.from.username || senderName;
            this.ensureUserProfile(userId, senderName, msg.from.username).catch(() => {});
            this.cacheUserAvatar(userId, uname).catch(() => {});
            this.enrichUserProfile(chatId, userId).catch(() => {});

            if (!isReplyToBot && !isMentioned && !isNameMentioned && !isCommand) {
                // Not for the bot, but maybe for its owner: a reply to them or an @mention of them.
                if (!fromOwner && !msg.from.is_bot && ownerId && text) {
                    const replyToOwner = String(msg.reply_to_message?.from?.id ?? '') === ownerId;
                    const fromUsername = msg.from.username;
                    const notifyOwner = (ownerUsername: string | null) => {
                        // Telegram usernames are [A-Za-z0-9_] only.
                        const ou = ownerUsername?.replace(/\W/g, '');
                        const mentionsOwner = !!ou && new RegExp(`(^|\\W)@${ou}(?!\\w)`, 'i').test(text);
                        if (replyToOwner || mentionsOwner) {
                            this.emitExternal({
                                reason: replyToOwner ? 'owner_reply' : 'owner_mention',
                                chatId,
                                chatTitle: msg.chat.title,
                                isGroup: true,
                                fromId: userId,
                                fromName: senderName,
                                fromUsername,
                                text,
                                messageId: msg.message_id,
                            });
                        }
                    };
                    if (this.goLedger && !replyToOwner) void this.ledgerView(chatId).then(v => notifyOwner(v.ownerUsername));
                    else notifyOwner(this.ownerUsername);
                }
                // Debounce: buffer messages and check after they settle
                // Enrich empty text with media hints so AI detection knows what was sent
                let detectionText = text;
                if (!detectionText && msg.photo) detectionText = '[sent a photo]';
                if (!detectionText && (msg.video || msg.video_note)) detectionText = '[sent a video]';
                if (!detectionText && msg.document) detectionText = `[sent a file: ${msg.document.file_name || 'document'}]`;
                if (!detectionText && (msg as Record<string, unknown>).sticker) detectionText = '[sent a sticker]';
                if (!detectionText && (msg.voice || msg.audio)) detectionText = '[sent a voice message]';
                this.queueForDetection(chatId, senderName, detectionText, msg);
                return;
            }
        }

        // Build reply context (used across all message types)
        // Debug: log reply_to_message structure
        if (msg.reply_to_message) {
            console.log('[TelegramBot] reply_to_message keys:', Object.keys(msg.reply_to_message));
            console.log('[TelegramBot] reply_to_message has photo:', !!msg.reply_to_message.photo, 'has document:', !!msg.reply_to_message.document);
            if (msg.reply_to_message.photo) {
                console.log('[TelegramBot] reply photo count:', msg.reply_to_message.photo.length);
            }
        }

        const replyContext = this.buildReplyContext(msg.reply_to_message);
        const fwdPrefix = this.getForwardPrefix(msg as Record<string, unknown>);

        // go-bridge(tg media): Go downloads the files and hands the message on; false keeps it here.
        if (
            this.goMedia &&
            (msg.voice?.file_id ||
                msg.audio?.file_id ||
                msg.photo?.length ||
                msg.video ||
                msg.video_note ||
                msg.document ||
                (msg as Record<string, unknown>).sticker)
        ) {
            const taken = await postGoTelegramBrain({
                op: 'group-history',
                call: 'media',
                id: this.goBrainId,
                msg,
                isGroup,
                replyContext,
                fwdPrefix,
                token: this.token,
            })
                .then(r => (r as { result?: unknown } | null)?.result === true)
                .catch(err => {
                    console.warn('[TelegramBot] media in Go failed:', err);
                    return false;
                });
            if (taken) return;
        }

        // Download photo from replied-to message (if any); the media branch (Node's downloads)
        const allImagePaths: string[] = [];
        if (
            await this.nodeMediaBranch(
                msg as TelegramMessage & { from: NonNullable<TelegramMessage['from']> },
                isGroup,
                topicId,
                replyContext,
                fwdPrefix,
                mediaDir,
                allImagePaths
            )
        )
            return;

        if (!msg.text) return;
        let text = msg.text.trim();

        // Inject forwarded message context
        if (fwdPrefix) {
            text = `${fwdPrefix} ${text}`;
        }

        // Strip @botname mentions from text
        if (this.botUsername) {
            text = text.replace(new RegExp(`@${this.botUsername}`, 'gi'), '').trim();
        }

        if (replyContext) {
            text = `${replyContext} ${text}`;
        }

        // Add sender identity prefix for group chats
        if (isGroup) {
            const senderName = msg.from.first_name || msg.from.username || String(userId);
            const senderTag = msg.from.username ? ` (@${msg.from.username})` : '';
            const botTag = msg.from.is_bot ? ' [BOT]' : '';
            const userIdTag = ` [id:${userId}]`;
            const msgIdTag = ` [msg:${msg.message_id}]`;
            text = `[From: ${senderTagName(senderName)}${senderTag}${userIdTag}${msgIdTag}${botTag}] ${text}`;
        }

        // Check for commands
        if (msg.text.trim().startsWith('/')) {
            const cmdText = msg.text.trim();
            const spaceIdx = cmdText.indexOf(' ');
            const command = spaceIdx > 0 ? cmdText.substring(1, spaceIdx) : cmdText.substring(1);
            const args = spaceIdx > 0 ? cmdText.substring(spaceIdx + 1).trim() : '';
            // Strip @botname from command
            const cleanCmd = command.split('@')[0].toLowerCase();
            this.onCommand(chatId, userId, cleanCmd, args);
        } else {
            // Add message ID for private chats too (so AI can reference specific messages)
            if (!isGroup) {
                text = `[msg:${msg.message_id}] ${text}`;
                // Log private chat messages for retrieval
                const senderName = msg.from.first_name || msg.from.username || String(userId);
                this.appendToChatLog(
                    chatId,
                    senderName,
                    msg.text || msg.caption || '[media]',
                    false,
                    Date.now(),
                    msg.message_id,
                    userId,
                    msg.from.username
                ).catch(() => {});
            }
            this.onMessage(chatId, userId, text, msg.from.username, msg.message_id, undefined, allImagePaths.length > 0 ? allImagePaths : undefined, topicId);
        }
    }

    private truncateTelegramText(text: string, maxChars: number = 4096): string {
        if (!text) return '';
        // Telegram limits are in UTF-16 code units-ish, but splitting mid surrogate can cause weirdness.
        // Truncate by Unicode code points to avoid dropping/garbling characters.
        const codePoints = Array.from(String(text));
        if (codePoints.length <= maxChars) return String(text);
        return codePoints.slice(0, maxChars).join('');
    }

    private splitTelegramPlainText(text: string, maxChars: number = 4096): string[] {
        const cps = Array.from(String(text));
        if (cps.length <= maxChars) return [String(text)];
        const out: string[] = [];
        let offset = 0;
        while (offset < cps.length) {
            if (cps.length - offset <= maxChars) {
                out.push(cps.slice(offset).join(''));
                break;
            }
            let lastNL = -1;
            for (let k = Math.floor(maxChars / 2); k < maxChars; k++) {
                if (cps[offset + k] === '\n') lastNL = k;
            }
            if (lastNL > 0) {
                out.push(cps.slice(offset, offset + lastNL).join(''));
                offset += lastNL + 1;
            } else {
                out.push(cps.slice(offset, offset + maxChars).join(''));
                offset += maxChars;
            }
        }
        return out;
    }

    private recordSentText(chatId: number, text: string, messageId: number): void {
        // Track bot replies in appropriate log
        if (chatId < 0) {
            // Group chat — track in group history for context-aware detection
            this.addToGroupHistory(chatId, 'Alma', text.substring(0, 200), true, undefined, true, undefined, messageId);
        } else {
            // Private chat — only log to chat log, NOT group history
            this.appendToChatLog(chatId, 'Alma', text.substring(0, 500), true, Date.now(), messageId).catch(() => {});
        }
        if (this.goLedger) {
            this.ledgerWrite('replied', { chatId });
        } else {
            this.lastBotReplyTime.set(chatId, Date.now());
            this.saveState();
        }
    }

    /**
     * Send a Bot API 10.1 Rich Message (`sendRichMessage`).
     * Logs the readable plain text (`logText` or extracted via `richMessageText`)
     * to group history / chat log so history stays human-readable.
     */
    async sendRichMessage(
        chatId: number,
        richMessage: InputRichMessage,
        replyToMessageId?: number,
        messageThreadId?: number,
        replyMarkup?: Record<string, unknown>,
        logText?: string
    ): Promise<number | null> {
        const body: Record<string, unknown> = { chat_id: chatId, rich_message: richMessage };
        if (replyToMessageId) body.reply_parameters = { message_id: replyToMessageId };
        const topicId = messageThreadId || this.activeTopicId.get(chatId);
        if (topicId) body.message_thread_id = topicId;
        if (replyMarkup) body.reply_markup = replyMarkup;

        const result: TelegramSendResult = await this.apiCall('sendRichMessage', body);
        if (result?.ok && result.result) {
            const readable = logText ?? richMessageText(richMessage);
            this.recordSentText(chatId, readable, result.result.message_id);
            return result.result.message_id;
        }
        return null;
    }

    private async sendRichChunks(
        chatId: number,
        richMsgs: InputRichMessage[],
        replyToMessageId?: number,
        topicId?: number,
        replyMarkup?: Record<string, unknown>
    ): Promise<{ sentAny: boolean; lastMessageId: number | null }> {
        let lastMessageId: number | null = null;
        let sentAny = false;
        for (let i = 0; i < richMsgs.length; i++) {
            const rm = richMsgs[i];
            const body: Record<string, unknown> = { chat_id: chatId, rich_message: rm };
            if (i === 0 && replyToMessageId) body.reply_parameters = { message_id: replyToMessageId };
            if (topicId) body.message_thread_id = topicId;
            if (i === richMsgs.length - 1 && replyMarkup) body.reply_markup = replyMarkup;

            let result: TelegramSendResult | null = null;
            let errReason = '';
            try {
                result = await this.apiCall('sendRichMessage', body);
            } catch (err) {
                errReason = err instanceof Error ? err.message : String(err);
            }

            if (result?.ok && result.result) {
                lastMessageId = result.result.message_id;
                sentAny = true;
                continue;
            }

            const reason = errReason || result?.description || 'unknown error';
            console.warn(`[TelegramBot] sendRichMessage failed for chat ${chatId} (${reason}), falling back to sendMessage`);
            if (!sentAny) {
                return { sentAny: false, lastMessageId: null };
            }

            // Earlier chunks already went out; deliver this remaining chunk as plain text so nothing is lost.
            const plain = richMessageText(rm);
            if (!plain) continue;
            for (const part of this.splitTelegramPlainText(plain, 4096)) {
                const fb: Record<string, unknown> = { chat_id: chatId, text: part };
                if (topicId) fb.message_thread_id = topicId;
                if (i === richMsgs.length - 1 && replyMarkup) fb.reply_markup = replyMarkup;
                try {
                    const fbRes: TelegramSendResult = await this.apiCall('sendMessage', fb);
                    if (fbRes?.ok && fbRes.result) lastMessageId = fbRes.result.message_id;
                } catch {
                    // best effort for trailing chunk
                }
            }
        }
        return { sentAny, lastMessageId };
    }

    async sendMessage(chatId: number, text: string, parseMode?: string, replyToMessageId?: number, messageThreadId?: number): Promise<number | null> {
        // Forum topic support — send to the correct topic thread
        const topicId = messageThreadId || this.activeTopicId.get(chatId);

        // Bot API 10.1: automatically convert Markdown with rich formatting (tables,
        // headings, code blocks, lists, quotes, dividers, inline styles) into native
        // sendRichMessage, falling back cleanly to plain sendMessage on any error.
        let richFallback = false;
        if (!parseMode && shouldSendAsRichMessage(text)) {
            const richMsgs = markdownToRichMessages(text);
            if (richMsgs.length > 0) {
                const { sentAny, lastMessageId } = await this.sendRichChunks(chatId, richMsgs, replyToMessageId, topicId);
                if (sentAny && lastMessageId !== null) {
                    this.recordSentText(chatId, text, lastMessageId);
                    return lastMessageId;
                }
                richFallback = true;
            }
        }

        if (richFallback) {
            const parts = this.splitTelegramPlainText(text, 4096);
            if (parts.length > 1) {
                let lastMsgId: number | null = null;
                for (let idx = 0; idx < parts.length; idx++) {
                    const body: Record<string, unknown> = { chat_id: chatId, text: parts[idx] };
                    if (idx === 0 && replyToMessageId) body.reply_parameters = { message_id: replyToMessageId };
                    if (topicId) body.message_thread_id = topicId;
                    const res: TelegramSendResult = await this.apiCall('sendMessage', body);
                    if (res?.ok && res.result) lastMsgId = res.result.message_id;
                }
                if (lastMsgId !== null) {
                    this.recordSentText(chatId, text, lastMsgId);
                    return lastMsgId;
                }
                return null;
            }
        }

        const preparedText = this.truncateTelegramText(text);
        const body: Record<string, unknown> = { chat_id: chatId, text: preparedText };
        if (parseMode) body.parse_mode = parseMode;
        if (replyToMessageId) body.reply_parameters = { message_id: replyToMessageId };
        if (topicId) body.message_thread_id = topicId;

        const result: TelegramSendResult = await this.apiCall('sendMessage', body);
        if (result.ok && result.result) {
            this.recordSentText(chatId, preparedText, result.result.message_id);
            return result.result.message_id;
        }

        // If MarkdownV2 fails, retry as plain text (use the same prepared text)
        if (parseMode && !result.ok) {
            const retryBody: Record<string, unknown> = {
                chat_id: chatId,
                text: preparedText,
            };
            if (topicId) retryBody.message_thread_id = topicId;
            const retry: TelegramSendResult = await this.apiCall('sendMessage', retryBody);
            return retry.ok && retry.result ? retry.result.message_id : null;
        }
        return null;
    }

    async sendMessageWithInlineKeyboard(
        chatId: number,
        text: string,
        inlineKeyboard: Array<Array<{ text: string; callback_data: string }>>,
        parseMode?: string
    ): Promise<number | null> {
        const topicId = this.activeTopicId.get(chatId);
        const replyMarkup = { inline_keyboard: inlineKeyboard };

        if (!parseMode && shouldSendAsRichMessage(text)) {
            const richMsgs = markdownToRichMessages(text);
            if (richMsgs.length === 1) {
                const { sentAny, lastMessageId } = await this.sendRichChunks(chatId, richMsgs, undefined, topicId, replyMarkup);
                if (sentAny && lastMessageId !== null) {
                    return lastMessageId;
                }
            }
        }

        const preparedText = this.truncateTelegramText(text);
        const body: Record<string, unknown> = {
            chat_id: chatId,
            text: preparedText,
            reply_markup: replyMarkup,
        };
        if (parseMode) body.parse_mode = parseMode;
        if (topicId) body.message_thread_id = topicId;

        const result: TelegramSendResult = await this.apiCall('sendMessage', body);
        return result.ok && result.result ? result.result.message_id : null;
    }

    async editMessageWithInlineKeyboard(
        chatId: number,
        messageId: number,
        text: string,
        inlineKeyboard: Array<Array<{ text: string; callback_data: string }>>,
        parseMode?: string
    ): Promise<boolean> {
        const preparedText = this.truncateTelegramText(text);
        const body: Record<string, unknown> = {
            chat_id: chatId,
            message_id: messageId,
            text: preparedText,
            reply_markup: { inline_keyboard: inlineKeyboard },
        };
        if (parseMode) body.parse_mode = parseMode;

        const result = await this.apiCall('editMessageText', body);
        return result.ok;
    }

    async answerCallbackQuery(callbackQueryId: string, text?: string): Promise<void> {
        await this.apiCall('answerCallbackQuery', {
            callback_query_id: callbackQueryId,
            text: text,
        });
    }

    async editMessage(chatId: number, messageId: number, text: string, parseMode?: string): Promise<boolean> {
        const preparedText = this.truncateTelegramText(text);
        const body: Record<string, unknown> = {
            chat_id: chatId,
            message_id: messageId,
            text: preparedText,
        };
        if (parseMode) body.parse_mode = parseMode;

        const result = await this.apiCall('editMessageText', body);
        if (!result.ok && parseMode) {
            // Retry without parse mode (use the same prepared text)
            await this.apiCall('editMessageText', {
                chat_id: chatId,
                message_id: messageId,
                text: preparedText,
            });
        }
        return result.ok;
    }

    async deleteMessage(chatId: number, messageId: number): Promise<boolean> {
        const result = await this.apiCall('deleteMessage', { chat_id: chatId, message_id: messageId });
        if (result.ok) {
            console.log(`[TelegramBot] Deleted message ${messageId} in chat ${chatId}`);
        } else {
            console.log(`[TelegramBot] Failed to delete message ${messageId} in chat ${chatId}:`, result.description);
        }
        return result.ok;
    }

    async sendChatAction(chatId: number, action: string = 'typing', messageThreadId?: number): Promise<void> {
        const body: Record<string, unknown> = { chat_id: chatId, action };
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) body.message_thread_id = tid;
        await this.apiCall('sendChatAction', body).catch(() => {});
    }

    /**
     * Set emoji reaction on a message.
     * @param emoji - Unicode emoji string (e.g. '👍', '🔥', '❤️')
     */
    async setReaction(chatId: number, messageId: number, emoji: string): Promise<boolean> {
        const result = await this.apiCall('setMessageReaction', {
            chat_id: chatId,
            message_id: messageId,
            reaction: [{ type: 'emoji', emoji }],
        }).catch(() => ({ ok: false }));
        return result?.ok ?? false;
    }

    /**
     * Start a repeating typing indicator. Returns a stop function.
     */
    startTypingLoop(chatId: number, intervalMs: number = 3000, messageThreadId?: number): () => void {
        let stopped = false;
        const startTime = Date.now();
        const MAX_TYPING_MS = 10 * 60 * 1000; // 10 min safety cap
        const send = () => {
            if (stopped || Date.now() - startTime > MAX_TYPING_MS) {
                stopped = true;
                clearInterval(timer);
                return;
            }
            this.sendChatAction(chatId, 'typing', messageThreadId);
        };
        send();
        const timer = setInterval(send, intervalMs);
        return () => {
            stopped = true;
            clearInterval(timer);
        };
    }

    /**
     * Get a direct download URL for a Telegram file.
     */
    /**
     * Ensure a basic profile exists for a user with their Telegram ID.
     */
    /**
     * Extract URLs from a group message, fetch their content, and inject a summary into group history.
     * This enables Alma to understand links shared in the group without being explicitly asked.
     */
    private recentlyFetchedUrls = new Set<string>();
    private async extractAndInjectLinkContent(chatId: number, text: string): Promise<void> {
        // Extract URLs (http/https)
        const urlRegex = /https?:\/\/[^\s<>)"']+/gi;
        const urls = text.match(urlRegex);
        if (!urls || urls.length === 0) return;

        for (const url of urls.slice(0, 2)) {
            // max 2 URLs per message
            // Skip if recently fetched (dedup within 10 min)
            if (this.recentlyFetchedUrls.has(url)) continue;
            this.recentlyFetchedUrls.add(url);
            setTimeout(() => this.recentlyFetchedUrls.delete(url), 10 * 60 * 1000);

            // Skip media URLs (images, videos)
            if (/\.(jpg|jpeg|png|gif|webp|mp4|mov|avi|pdf)$/i.test(url)) continue;
            // Skip telegram links
            if (url.includes('t.me/')) continue;

            try {
                const resp = await networkFetch(url, {
                    headers: { 'User-Agent': 'Mozilla/5.0 (compatible; AlmaBot/1.0)' },
                    signal: AbortSignal.timeout(10000),
                });
                if (!resp.ok) continue;
                const contentType = resp.headers.get('content-type') || '';
                if (!contentType.includes('text/html') && !contentType.includes('text/plain')) continue;

                const html = await resp.text();
                // Extract title
                const titleMatch = html.match(/<title[^>]*>([^<]+)<\/title>/i);
                const title = titleMatch?.[1]?.trim() || '';

                // Extract readable text content (strip HTML tags)
                const bodyMatch = html.match(/<body[^>]*>([\s\S]*?)<\/body>/i);
                const bodyHtml = bodyMatch?.[1] || html;
                const plainText = bodyHtml
                    .replace(/<script[^>]*>[\s\S]*?<\/script>/gi, '')
                    .replace(/<style[^>]*>[\s\S]*?<\/style>/gi, '')
                    .replace(/<nav[^>]*>[\s\S]*?<\/nav>/gi, '')
                    .replace(/<footer[^>]*>[\s\S]*?<\/footer>/gi, '')
                    .replace(/<header[^>]*>[\s\S]*?<\/header>/gi, '')
                    .replace(/<[^>]+>/g, ' ')
                    .replace(/&[a-z]+;/gi, ' ')
                    .replace(/\s+/g, ' ')
                    .trim()
                    .substring(0, 3000);

                if (!title && plainText.length < 50) continue;

                // Use tool model to summarize the content
                try {
                    const { getEffectiveToolModel } = await import('../tool-model');
                    const toolResult = await getEffectiveToolModel();
                    if (toolResult.model) {
                        const parsed = { providerId: toolResult.model.split(':')[0], modelId: toolResult.model.split(':').slice(1).join(':') };
                        const ai = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { usage: { purpose: 'channel' } });
                        if (ai) {
                            const { generateText } = await import('ai');
                            const result = await generateText({
                                model: ai,
                                prompt: `Summarize this webpage in 1-2 concise sentences (in the same language as the content). Include what it is and key details.\n\nTitle: ${title}\nURL: ${url}\nContent:\n${plainText}`,
                                maxOutputTokens: 150,
                            });
                            const summary = `[Link: ${url}] ${title ? title + ' — ' : ''}${result.text}`.substring(0, 500);
                            this.addToGroupHistory(chatId, 'System', summary, false);
                            continue;
                        }
                    }
                } catch {
                    // Fallback to title-only if summarization fails
                }

                // Fallback: just use title + first bit of text
                const fallback = `[Link: ${url}] ${title}${plainText ? ` — ${plainText.substring(0, 200)}` : ''}`.substring(0, 400);
                this.addToGroupHistory(chatId, 'System', fallback, false);
            } catch {
                // ignore fetch errors
            }
        }
    }

    private async ensureUserProfile(userId: number, displayName: string, username?: string): Promise<void> {
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const profileDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'people');
            if (!fsMod.existsSync(profileDir)) fsMod.mkdirSync(profileDir, { recursive: true });

            const safeName = (username || displayName)
                .replace('@', '')
                .toLowerCase()
                .replace(/[^a-z0-9_-]/g, '_');

            // Case-insensitive profile file lookup (AI may create "Boey.md" but we generate "boey.md")
            let profilePath = pathMod.default.join(profileDir, `${safeName}.md`);
            if (!fsMod.existsSync(profilePath)) {
                const existingFiles = fsMod.readdirSync(profileDir);
                const match = existingFiles.find((f: string) => f.toLowerCase() === `${safeName}.md` || f.toLowerCase() === `${displayName.toLowerCase()}.md`);
                if (match) profilePath = pathMod.default.join(profileDir, match);
            }

            if (!fsMod.existsSync(profilePath)) {
                // Create new profile with YAML frontmatter
                const avatarPath = pathMod.default.join(profileDir, `${safeName}.avatar.telegram.jpg`);
                const lines = [
                    '---',
                    `telegram_id: ${userId}`,
                    username ? `username: "@${username}"` : '',
                    `display_name: "${displayName}"`,
                    `avatar: "${avatarPath}"`,
                    `first_seen: "${new Date().toISOString().split('T')[0]}"`,
                    '---',
                    '',
                    `# ${displayName}`,
                    '',
                    '(Profile not yet filled — observe this person and update with personality, preferences, interests)',
                ].filter(Boolean);
                fsMod.writeFileSync(profilePath, lines.join('\n') + '\n', 'utf-8');
                console.log(`[TelegramBot] Created profile for ${safeName} (telegram_id: ${userId})`);
            } else {
                // Existing profile — ensure telegram_id and username are present
                const existing = fsMod.readFileSync(profilePath, 'utf-8');
                if (!existing.includes('telegram_id:')) {
                    // Prepend frontmatter to existing content
                    const frontmatter = [
                        '---',
                        `telegram_id: ${userId}`,
                        username ? `username: "@${username}"` : '',
                        `display_name: "${displayName}"`,
                        `first_seen: "unknown"`,
                        '---',
                        '',
                    ]
                        .filter(Boolean)
                        .join('\n');
                    fsMod.writeFileSync(profilePath, frontmatter + existing, 'utf-8');
                    console.log(`[TelegramBot] Added telegram_id to existing profile: ${safeName}`);
                } else if (username && !existing.includes(`username:`)) {
                    // Add missing username to existing frontmatter
                    const updated = existing.replace('---\n', `---\nusername: "@${username}"\n`);
                    if (updated !== existing) {
                        fsMod.writeFileSync(profilePath, updated, 'utf-8');
                    }
                }
            }
        } catch {
            // ignore
        }
    }

    /**
     * Fetch detailed user info from Telegram via getChatMember and enrich their profile.
     * Call this for users we've seen in a group to get their status, custom_title, etc.
     */
    async enrichUserProfile(chatId: number, userId: number): Promise<Record<string, unknown> | null> {
        try {
            const result = await this.apiCall('getChatMember', { chat_id: chatId, user_id: userId });
            if (!result?.ok || !result.result) return null;

            const member = result.result;
            const user = member.user;
            const name = user.first_name || user.username || String(user.id);
            const username = user.username;

            // Update group meta with richer info
            const meta = this.groupMeta.get(chatId);
            if (this.goGroup) {
                this.ledgerWrite('member', { chatId, name, username, isBot: user.is_bot || false, userId: user.id });
            } else if (meta) {
                meta.members.set(name, {
                    username,
                    isBot: user.is_bot || false,
                    userId: user.id,
                });
            }

            // Enrich profile file with status info
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const profileDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'people');
            const safeName = (username || name)
                .replace('@', '')
                .toLowerCase()
                .replace(/[^a-z0-9_-]/g, '_');
            let profilePath = pathMod.default.join(profileDir, `${safeName}.md`);
            if (!fsMod.existsSync(profilePath)) {
                const existingFiles = fsMod.existsSync(profileDir) ? fsMod.readdirSync(profileDir) : [];
                const match = existingFiles.find((f: string) => f.toLowerCase() === `${safeName}.md`);
                if (match) profilePath = pathMod.default.join(profileDir, match);
            }

            if (fsMod.existsSync(profilePath)) {
                let content = fsMod.readFileSync(profilePath, 'utf-8');
                // Add/update status in frontmatter
                const statusLine = `status: "${member.status}"`;
                const customTitle = member.custom_title ? `custom_title: "${member.custom_title}"` : '';
                if (!content.includes('status:')) {
                    content = content.replace('---\n', `---\n${statusLine}\n${customTitle ? customTitle + '\n' : ''}`);
                    fsMod.writeFileSync(profilePath, content, 'utf-8');
                }
            }

            return {
                userId: user.id,
                firstName: user.first_name,
                lastName: user.last_name,
                username: user.username,
                isBot: user.is_bot,
                isPremium: user.is_premium,
                status: member.status,
                customTitle: member.custom_title,
            };
        } catch (err) {
            console.error(`[TelegramBot] enrichUserProfile error for ${userId}:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    /**
     * Download and cache a user's profile photo to ~/.config/alma/people/<name>.avatar.telegram.jpg
     */
    async cacheUserAvatar(userId: number, name: string): Promise<string | null> {
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const profileDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'people');
            if (!fsMod.existsSync(profileDir)) fsMod.mkdirSync(profileDir, { recursive: true });

            const safeName = name
                .replace('@', '')
                .toLowerCase()
                .replace(/[^a-z0-9_-]/g, '_');
            const avatarPath = pathMod.default.join(profileDir, `${safeName}.avatar.telegram.jpg`);

            // Skip if cached recently (< 1 day)
            if (fsMod.existsSync(avatarPath)) {
                const stat = fsMod.statSync(avatarPath);
                if (Date.now() - stat.mtimeMs < 24 * 60 * 60 * 1000) return avatarPath;
            }

            const result = await this.apiCall('getUserProfilePhotos', { user_id: userId, limit: 1 });
            if (!result.ok || !result.result?.photos?.length) return null;

            const photo = result.result.photos[0];
            // Get the largest size
            const largest = photo[photo.length - 1];
            const fileUrl = await this.getFileUrl(largest.file_id);
            if (!fileUrl) return null;

            const resp = await networkFetch(fileUrl);
            if (!resp.ok) return null;
            const buffer = Buffer.from(await resp.arrayBuffer());
            await fsMod.promises.writeFile(avatarPath, buffer);
            console.log(`[TelegramBot] Cached avatar for ${name} at ${avatarPath}`);
            return avatarPath;
        } catch (err) {
            console.error(`[TelegramBot] Failed to cache avatar for ${name}:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    private async getFileUrlResult(fileId: string): Promise<{ url: string | null; error?: string }> {
        const result = await this.apiCall('getFile', { file_id: fileId });
        if (result?.ok && result.result?.file_path) {
            return { url: `https://api.telegram.org/file/bot${this.token}/${result.result.file_path}` };
        }
        const desc = typeof result?.description === 'string' && result.description.trim() ? result.description.trim() : 'Telegram getFile failed';
        return { url: null, error: desc };
    }

    async getFileUrl(fileId: string): Promise<string | null> {
        const { url } = await this.getFileUrlResult(fileId);
        return url;
    }

    /**
     * Send a voice message (OGG/Opus).
     */
    async sendVoice(chatId: number, audioBuffer: Buffer, caption?: string, messageThreadId?: number): Promise<number | null> {
        await this.sendChatAction(chatId, 'upload_voice', messageThreadId);
        const formData = new FormData();
        formData.append('chat_id', String(chatId));
        formData.append('voice', new Blob([Uint8Array.from(audioBuffer)], { type: 'audio/ogg' }), 'voice.ogg');
        if (caption) formData.append('caption', caption);
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) formData.append('message_thread_id', String(tid));

        const resp = await networkFetch(this.apiUrl('sendVoice'), {
            method: 'POST',
            body: formData,
        });
        const result = (await resp.json()) as TelegramSendResult;
        return result.ok && result.result ? result.result.message_id : null;
    }

    /**
     * Send audio action indicator.
     */
    async sendPhoto(chatId: number, photoPath: string, caption?: string, messageThreadId?: number): Promise<number | null> {
        await this.sendChatAction(chatId, 'upload_photo', messageThreadId);
        const fileBuffer = await fs.promises.readFile(photoPath);
        const ext = path.extname(photoPath).toLowerCase();
        const mimeType = ext === '.png' ? 'image/png' : 'image/jpeg';
        const formData = new FormData();
        formData.append('chat_id', String(chatId));
        formData.append('photo', new Blob([fileBuffer], { type: mimeType }), `photo${ext}`);
        if (caption) formData.append('caption', caption);
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) formData.append('message_thread_id', String(tid));

        const resp = await networkFetch(this.apiUrl('sendPhoto'), {
            method: 'POST',
            body: formData,
        });
        const result = (await resp.json()) as TelegramSendResult;
        return result.ok && result.result ? result.result.message_id : null;
    }

    async sendDocument(chatId: number, filePath: string, caption?: string, messageThreadId?: number): Promise<number | null> {
        await this.sendChatAction(chatId, 'upload_document', messageThreadId);
        const fileBuffer = await fs.promises.readFile(filePath);
        const fileName = path.basename(filePath);
        const formData = new FormData();
        formData.append('chat_id', String(chatId));
        formData.append('document', new Blob([fileBuffer]), fileName);
        if (caption) formData.append('caption', caption);
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) formData.append('message_thread_id', String(tid));

        const resp = await networkFetch(this.apiUrl('sendDocument'), {
            method: 'POST',
            body: formData,
        });
        const result = (await resp.json()) as TelegramSendResult;
        return result.ok && result.result ? result.result.message_id : null;
    }

    async sendVideo(chatId: number, filePath: string, caption?: string, messageThreadId?: number): Promise<number | null> {
        await this.sendChatAction(chatId, 'upload_video', messageThreadId);
        const fileBuffer = await fs.promises.readFile(filePath);
        const fileName = path.basename(filePath);
        const formData = new FormData();
        formData.append('chat_id', String(chatId));
        formData.append('video', new Blob([fileBuffer]), fileName);
        if (caption) formData.append('caption', caption);
        formData.append('supports_streaming', 'true');
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) formData.append('message_thread_id', String(tid));

        const resp = await networkFetch(this.apiUrl('sendVideo'), {
            method: 'POST',
            body: formData,
        });
        const result = (await resp.json()) as TelegramSendResult;
        return result.ok && result.result ? result.result.message_id : null;
    }

    async sendAudio(chatId: number, filePath: string, caption?: string): Promise<number | null> {
        await this.sendChatAction(chatId, 'upload_document');
        const fileBuffer = await fs.promises.readFile(filePath);
        const fileName = path.basename(filePath);
        const formData = new FormData();
        formData.append('chat_id', String(chatId));
        formData.append('audio', new Blob([fileBuffer]), fileName);
        if (caption) formData.append('caption', caption);
        const tid = this.activeTopicId.get(chatId);
        if (tid) formData.append('message_thread_id', String(tid));

        const resp = await networkFetch(this.apiUrl('sendAudio'), {
            method: 'POST',
            body: formData,
        });
        const result = (await resp.json()) as TelegramSendResult;
        return result.ok && result.result ? result.result.message_id : null;
    }

    async sendRecordVoiceAction(chatId: number, messageThreadId?: number): Promise<void> {
        const body: Record<string, unknown> = { chat_id: chatId, action: 'record_voice' };
        const tid = messageThreadId || this.activeTopicId.get(chatId);
        if (tid) body.message_thread_id = tid;
        await this.apiCall('sendChatAction', body).catch(() => {});
    }

    /**
     * Build a reply context prefix from a reply_to_message.
     * Returns null if there's no reply or no quoted text.
     */
    /**
     * Extract forward origin prefix from a message, e.g. "[Forwarded from 群名]:"
     */
    private getForwardPrefix(msg: Record<string, unknown>): string | null {
        const fwdOrigin = msg.forward_origin as Record<string, unknown> | undefined;
        if (!fwdOrigin) return null;
        let fwdFrom = 'unknown source';
        if (fwdOrigin.type === 'user' && fwdOrigin.sender_user) {
            const u = fwdOrigin.sender_user as Record<string, unknown>;
            fwdFrom = `${u.first_name || ''}${u.username ? ` (@${u.username})` : ''}`.trim();
        } else if (fwdOrigin.type === 'chat' && fwdOrigin.chat) {
            const ch = fwdOrigin.chat as Record<string, unknown>;
            fwdFrom = `${ch.title || 'a group chat'}`;
        } else if (fwdOrigin.type === 'channel' && fwdOrigin.chat) {
            const ch = fwdOrigin.chat as Record<string, unknown>;
            fwdFrom = `${ch.title || 'a channel'}`;
        } else if (fwdOrigin.type === 'hidden_user') {
            fwdFrom = (fwdOrigin.sender_user_name as string) || 'hidden user';
        }
        return `[Forwarded from ${fwdFrom}]:`;
    }

    private buildReplyContext(replyTo?: TelegramReplyMessage): string | null {
        if (!replyTo) return null;
        const quotedText = (replyTo.text || replyTo.caption || '').trim();

        const maxLen = 200;
        const truncated = quotedText ? (quotedText.length > maxLen ? quotedText.substring(0, maxLen) + '...' : quotedText) : '';

        const isBotMessage = replyTo.from?.id === this.botId;
        const hasPhoto = replyTo.photo && replyTo.photo.length > 0;
        const hasDocument = replyTo.document != null;

        // Build context parts
        const parts: string[] = [];
        if (truncated) parts.push(`"${truncated}"`);
        if (hasPhoto) parts.push('[photo attached]');
        if (hasDocument) parts.push(`[file: ${replyTo.document?.file_name || 'document'}]`);

        if (parts.length === 0) return null;

        const context = parts.join(' ');
        if (isBotMessage) {
            return `[Replying to Alma's message: ${context}]`;
        }
        // Include who is being replied to — critical for distinguishing replies to other bots vs Alma
        const replyToName = replyTo.from?.first_name || replyTo.from?.username || 'someone';
        const isOtherBot = replyTo.from?.is_bot && replyTo.from?.id !== this.botId;
        const botTag = isOtherBot ? ' [BOT]' : '';
        return `[Replying to ${replyToName}${botTag}'s message: ${context}]`;
    }

    /**
     * Download the photo from a replied-to message and return the local path.
     * Returns null if the reply has no photo or download fails.
     */
    /**
     * Collect recently downloaded images from a group chat within a time window.
     * This helps the AI "see" images that were sent before the directed message.
     */
    private collectRecentGroupImages(chatId: number, windowMs: number): string[] {
        const mediaDir = path.join(os.homedir(), '.config', 'alma', 'groups', 'media');
        if (!fs.existsSync(mediaDir)) return [];
        const now = Date.now();
        const prefix = `${chatId}_photo_`;
        try {
            const files = fs.readdirSync(mediaDir).filter(f => f.startsWith(prefix) && /\.(jpg|jpeg|png)$/i.test(f));
            const recent: string[] = [];
            for (const f of files) {
                // Extract timestamp from filename: {chatId}_photo_{timestamp}.jpg
                const match = f.match(/_photo_(\d+)\./);
                if (match) {
                    const ts = parseInt(match[1], 10);
                    if (now - ts <= windowMs) {
                        recent.push(path.join(mediaDir, f));
                    }
                }
            }
            // Sort by timestamp and limit to 5 most recent
            recent.sort();
            return recent.slice(-5);
        } catch {
            return [];
        }
    }

    async downloadReplyPhoto(replyTo?: TelegramReplyMessage): Promise<string | null> {
        if (!replyTo?.photo || replyTo.photo.length === 0) return null;
        try {
            const largestPhoto = replyTo.photo[replyTo.photo.length - 1];
            const fileUrl = await this.getFileUrl(largestPhoto.file_id);
            if (!fileUrl) return null;
            const resp = await networkFetch(fileUrl);
            if (!resp.ok) return null;
            const buffer = Buffer.from(await resp.arrayBuffer());
            const ext = fileUrl.includes('.png') ? '.png' : '.jpg';
            const replyMediaDir = path.join(os.homedir(), '.config', 'alma', 'chats', 'media');
            if (!fs.existsSync(replyMediaDir)) fs.mkdirSync(replyMediaDir, { recursive: true });
            const localPath = path.join(replyMediaDir, `alma-telegram-reply-photo-${Date.now()}${ext}`);
            await fs.promises.writeFile(localPath, buffer);
            return localPath;
        } catch (err) {
            console.error('[TelegramBot] Failed to download reply photo:', err);
            return null;
        }
    }

    /**
     * Get group chat status for heartbeat — returns groups with pending activity.
     * The heartbeat/cron can use this to decide if Alma should chime in.
     */
    /**
     * Get recent message history for a specific group chat.
     */
    async getRecentGroupMessages(chatId: number, limit = 20): Promise<GroupMessage[]> {
        const history = (await this.ledgerView(chatId)).history.get(chatId) || [];
        return history.slice(-limit);
    }

    /**
     * Check if a user is on the ignore list (not expired).
     */
    isUserIgnored(userId: string): boolean {
        try {
            const ignoreFile = path.join(os.homedir(), '.config', 'alma', 'ignore.json');
            if (!fs.existsSync(ignoreFile)) return false;
            const list = JSON.parse(fs.readFileSync(ignoreFile, 'utf-8'));
            const entry = list.find((e: { userId: string }) => String(e.userId) === String(userId));
            if (!entry) return false;
            if (entry.until && new Date(entry.until) < new Date()) return false; // Expired
            return true;
        } catch {
            return false;
        }
    }

    async groupTitle(chatId: number): Promise<string | undefined> {
        return (await this.groupMetaView(chatId)).get(chatId)?.title;
    }

    /**
     * Get recent group interactions for a specific user (by username) across all groups.
     * Used to inject cross-chat context when user DMs the bot after group interaction.
     */
    async getRecentGroupContextForUser(
        username: string,
        maxAgeMs = 30 * 60 * 1000
    ): Promise<Array<{ groupTitle: string; chatId: number; messages: GroupMessage[] }>> {
        const results: Array<{ groupTitle: string; chatId: number; messages: GroupMessage[] }> = [];
        const { history: groupHistory } = await this.ledgerView();
        const metaView = await this.groupMetaView();
        const cutoff = Date.now() - maxAgeMs;

        for (const [chatId, history] of groupHistory) {
            // Get recent messages involving this user or bot replies
            const relevant = history.filter(m => m.timestamp > cutoff && (m.from.toLowerCase().includes(username.toLowerCase()) || m.isBot));
            if (relevant.length > 0) {
                const title = metaView.get(chatId)?.title || `Group ${chatId}`;
                results.push({ groupTitle: title, chatId, messages: relevant.slice(-15) });
            }
        }
        return results;
    }

    async getGroupChatStatus(): Promise<
        Array<{
            chatId: number;
            skippedCount: number;
            recentMessages: GroupMessage[];
            lastBotReply: number | null;
            minutesSinceLastBotReply: number | null;
            minutesSinceLastMessage: number | null;
        }>
    > {
        const { history: groupHistory, lastReply: lastBotReplyTime, skipped: skippedMessages } = await this.ledgerView();
        const now = Date.now();
        const result: Array<{
            chatId: number;
            skippedCount: number;
            recentMessages: GroupMessage[];
            lastBotReply: number | null;
            minutesSinceLastBotReply: number | null;
            minutesSinceLastMessage: number | null;
        }> = [];

        // Check all groups with any history
        const allGroupIds = new Set([...groupHistory.keys(), ...skippedMessages.keys()]);

        for (const chatId of allGroupIds) {
            const history = groupHistory.get(chatId) || [];
            const skipped = skippedMessages.get(chatId) || [];
            const lastBotReply = lastBotReplyTime.get(chatId) || null;
            const lastMsg = history.length > 0 ? history[history.length - 1].timestamp : null;

            result.push({
                chatId,
                skippedCount: skipped.length,
                recentMessages: history.slice(-10),
                lastBotReply,
                minutesSinceLastBotReply: lastBotReply ? Math.floor((now - lastBotReply) / 60000) : null,
                minutesSinceLastMessage: lastMsg ? Math.floor((now - lastMsg) / 60000) : null,
            });
        }

        return result;
    }

    /**
     * Clear skipped messages for a group after heartbeat processes them.
     */
    clearSkippedMessages(chatId: number): void {
        if (this.goDetect) this.ledgerWrite('clear-skipped', { chatId });
        else this.skippedMessages.delete(chatId);
    }

    /**
     * Send a proactive message to a group (for heartbeat-initiated engagement).
     */
    async sendProactiveMessage(chatId: number, text: string): Promise<number | null> {
        return this.sendMessage(chatId, text);
    }

    async pinMessage(chatId: number, messageId: number, silent = true): Promise<boolean> {
        const result = await this.apiCall('pinChatMessage', { chat_id: chatId, message_id: messageId, disable_notification: silent });
        return !!result?.ok;
    }

    async unpinMessage(chatId: number, messageId?: number): Promise<boolean> {
        const body: Record<string, unknown> = { chat_id: chatId };
        if (messageId) body.message_id = messageId;
        const result = await this.apiCall(messageId ? 'unpinChatMessage' : 'unpinAllChatMessages', body);
        return !!result?.ok;
    }

    async leaveGroup(chatId: number): Promise<boolean> {
        const result = await this.apiCall('leaveChat', { chat_id: chatId });
        if (result.ok) {
            // Log the leave event — do NOT delete history or meta
            this.addToGroupHistory(chatId, 'Alma', '[LEFT GROUP]', true);
            // Mark as left in README by updating meta title
            const meta = this.groupMeta.get(chatId);
            if (this.goGroup) this.ledgerWrite('meta-left', { chatId });
            else if (meta) {
                meta.title = `${meta.title} [LEFT]`;
            }
            this.debouncedUpdateGroupReadme();
            console.log(`[TelegramBot] Left group ${chatId} (history preserved)`);
        }
        return !!result.ok;
    }

    private sleep(ms: number): Promise<void> {
        return new Promise(resolve => setTimeout(resolve, ms));
    }

    private queueForDetection(chatId: number, senderName: string, text: string, msg: TelegramMessage): void {
        if (this.goDetect) {
            // go-bridge(tg detect): Go owns the queue, its debounce and the decision.
            this.ledgerWrite('detect', { chatId, senderName, text, msg, botId: this.botId, botUsername: this.botUsername });
            return;
        }
        if (!this.pendingDetection.has(chatId)) this.pendingDetection.set(chatId, []);
        this.pendingDetection.get(chatId)!.push({ senderName, text, msg });

        // Clear existing timer and set new one
        const existing = this.detectionDebounce.get(chatId);
        if (existing) clearTimeout(existing);

        this.detectionDebounce.set(
            chatId,
            setTimeout(() => this.processDetectionQueue(chatId), TelegramBot.DETECTION_DEBOUNCE_MS)
        );
    }

    private async processDetectionQueue(chatId: number): Promise<void> {
        const pending = this.pendingDetection.get(chatId) || [];
        this.pendingDetection.delete(chatId);
        this.detectionDebounce.delete(chatId);
        const mediaDir = path.join(os.homedir(), '.config', 'alma', chatId < 0 ? 'groups' : 'chats', 'media');
        if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });

        if (pending.length === 0) return;

        // Check if any pending message explicitly mentions Alma (skip AI detection — always respond)
        const botUsername = this.botUsername;
        const explicitMention = pending.some(p => {
            const t = (p.text || '').toLowerCase();
            return t.includes('alma') || (botUsername && t.includes(`@${botUsername.toLowerCase()}`));
        });

        // Hard filter: a message that @mentions another bot (Telegram bot usernames end in "bot")
        const allText = pending.map(p => (p.text || '').toLowerCase()).join(' ');
        const mentionsOtherBot = /@[a-z0-9_]*bot\b/.test(allText);
        const mentionsAlma = allText.includes('alma') || (botUsername && allText.includes(`@${botUsername.toLowerCase()}`));
        // Check if any message is a reply to Alma's message
        const isReplyToAlma = pending.some(p => p.msg.reply_to_message?.from?.id === this.botId);

        // Conversation continuity: if Alma replied in this group very recently
        // (continueSeconds, default 120; 0 turns it off), treat follow-up messages
        // as likely still directed at Alma
        const lastReply = (await this.ledgerView(chatId)).lastReply.get(chatId) || 0;
        const continueMs = continueWindowMs(this.loadGroupSettings(chatId).continueSeconds);
        const isRecentConversation = continueMs > 0 && Date.now() - lastReply < continueMs;

        if (mentionsOtherBot && !mentionsAlma && !isReplyToAlma) {
            console.log(`[TelegramBot] Skipping detection — message appears directed at another bot, not Alma`);
            return;
        }

        // Skip if message is a reply to another bot (not Alma) and doesn't mention Alma
        const latestReply = pending[pending.length - 1].msg.reply_to_message;
        if (latestReply?.from?.is_bot && latestReply.from.id !== this.botId && !mentionsAlma) {
            console.log(`[TelegramBot] Skipping detection — reply to other bot: ${latestReply.from.first_name} (@${latestReply.from.username})`);
            return;
        }

        // Note: reply to another person is a signal but NOT a hard skip —
        // someone might reply to a message to show it to Alma or ask about it
        const isReplyToOtherPerson = !!(latestReply?.from && latestReply.from.id !== this.botId && !latestReply.from.is_bot);

        // Use the latest message for detection, but include all as context
        const latest = pending[pending.length - 1];
        const combinedText = pending.map(p => `[${p.senderName}]: ${p.text}`).join('\n');

        // Collect image data from pending messages for vision-based detection
        const detectionImages = await this.detectionImages(pending);

        console.log(
            `[TelegramBot] Debounced detection: ${pending.length} messages from group ${chatId}, explicitMention: ${explicitMention}, images: ${detectionImages.length}`
        );

        const directed =
            explicitMention ||
            isReplyToAlma ||
            isRecentConversation ||
            (await this.isDirectedAtBot(chatId, latest.senderName, combinedText, detectionImages, isReplyToOtherPerson));
        if (isRecentConversation && !explicitMention && !isReplyToAlma) {
            console.log(`[TelegramBot] Conversation continuity: Alma replied <${continueMs / 1000}s ago in ${chatId}, treating as directed`);
        }
        if (directed) {
            await this.emitDetected(chatId, latest.senderName, latest.msg);
        } else {
            // Track as skipped
            for (const p of pending) {
                if (!this.skippedMessages.has(chatId)) this.skippedMessages.set(chatId, []);
                const skipped = this.skippedMessages.get(chatId)!;
                skipped.push({ from: p.senderName, text: p.text, isBot: false, timestamp: Date.now() });
                while (skipped.length > 20) skipped.shift();
            }
        }
    }

    private async detectionImages(pending: { msg: TelegramMessage }[]): Promise<Array<{ base64: string; mediaType: string }>> {
        const detectionImages: Array<{ base64: string; mediaType: string }> = [];
        for (const p of pending) {
            if (p.msg.photo && p.msg.photo.length > 0) {
                try {
                    const largestPhoto = p.msg.photo[p.msg.photo.length - 1];
                    const fileUrl = await this.getFileUrl(largestPhoto.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (resp.ok) {
                            const buffer = Buffer.from(await resp.arrayBuffer());
                            detectionImages.push({ base64: buffer.toString('base64'), mediaType: 'image/jpeg' });
                        }
                    }
                } catch {
                    /* ignore */
                }
            }
        }
        return detectionImages;
    }

    /** go-bridge(tg detect): Go's queue decided a batch with photos; their bytes go to the classifier here. */
    async goDecideWithImages(
        chatId: number,
        pending: { senderName: string; text: string; msg: TelegramMessage }[],
        explicitMention: boolean,
        shortcut: boolean,
        isReplyToOtherPerson: boolean
    ): Promise<boolean> {
        const detectionImages = await this.detectionImages(pending);
        console.log(
            `[TelegramBot] Debounced detection: ${pending.length} messages from group ${chatId}, explicitMention: ${explicitMention}, images: ${detectionImages.length}`
        );
        if (shortcut) return true;
        const latest = pending[pending.length - 1];
        const combinedText = pending.map(p => `[${p.senderName}]: ${p.text}`).join('\n');
        return this.isDirectedAtBot(chatId, latest.senderName, combinedText, detectionImages, isReplyToOtherPerson);
    }

    /** go-bridge(tg detect): isDirectedAtBot for a tool model only Node builds (a plugin provider). */
    async goIsDirected(chatId: number, senderName: string, text: string, isReplyToOtherPerson: boolean): Promise<boolean> {
        return this.isDirectedAtBot(chatId, senderName, text, [], isReplyToOtherPerson);
    }

    /** go-bridge(tg detect): groupMeta's member count for Go's isDirectedAtBot prompt. */
    async groupMemberCount(chatId: number): Promise<number> {
        return (await this.groupMetaView(chatId)).get(chatId)?.members ?? 0;
    }

    /** go-bridge(tg detect): the directed branch for a batch Go's queue decided. */
    async goDetected(chatId: number, senderName: string, msg: TelegramMessage): Promise<null> {
        await this.emitDetected(chatId, senderName, msg);
        return null;
    }

    /** processDetectionQueue's directed branch: the latest message goes to the normal handler. */
    private async emitDetected(chatId: number, latestSenderName: string, msg: TelegramMessage): Promise<void> {
        const mediaDir = path.join(os.homedir(), '.config', 'alma', chatId < 0 ? 'groups' : 'chats', 'media');
        if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });
        const latest = { senderName: latestSenderName };
        {
            // Process the latest message through the normal handler
            // Re-emit with a flag to skip group detection
            const userId = msg.from!.id;
            const text = msg.text || msg.caption || '';
            const username = msg.from!.username;
            const messageId = msg.message_id;
            const voiceFileId = msg.voice?.file_id || msg.audio?.file_id;
            const detectedTopicId = msg.message_thread_id;

            // Build consistent sender prefix for group messages
            const senderTag = username ? ` (@${username})` : '';
            const senderPrefix = `[From: ${senderTagName(latest.senderName)}${senderTag} [id:${userId}] [msg:${messageId}]]`;

            // go-bridge(tg group media): Go downloads the reply photo (and a photo, video or document) and hands the turn on —
            // the voice and text branches too (go-bridge(tg detected text)); false keeps it here.
            if (this.goGroupMedia) {
                const taken = await postGoTelegramBrain({
                    op: 'group-history',
                    call: 'detected-media',
                    id: this.goBrainId,
                    msg,
                    senderName: latest.senderName,
                    replyContext: this.buildReplyContext(msg.reply_to_message),
                    token: this.token,
                })
                    .then(r => (r as { result?: unknown } | null)?.result === true)
                    .catch(err => {
                        console.warn('[TelegramBot] detected media in Go failed:', err);
                        return false;
                    });
                if (taken) return;
            }

            // Download reply photo if present
            const replyPhotoPath = await this.downloadReplyPhoto(msg.reply_to_message);
            const replyContext = this.buildReplyContext(msg.reply_to_message);

            if (voiceFileId) {
                const imgs = replyPhotoPath ? [replyPhotoPath] : undefined;
                this.onMessage(chatId, userId, replyContext || '', username, messageId, voiceFileId, imgs, detectedTopicId);
            } else if (msg.photo && msg.photo.length > 0) {
                // Handle photo messages from group chat detection queue
                const largestPhoto = msg.photo[msg.photo.length - 1];
                const fid = largestPhoto.file_id;
                try {
                    const fileUrl = await this.getFileUrl(fid);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const ext = fileUrl.includes('.png') ? '.png' : '.jpg';
                        const localPath = `${mediaDir}/alma-telegram-photo-${Date.now()}${ext}`;
                        await fs.promises.writeFile(localPath, buffer);
                        let caption = msg.caption?.trim() || 'User sent a photo';
                        if (replyContext) caption = `${replyContext} ${caption}`;
                        caption = `${senderPrefix} ${caption}`;
                        const imgs = replyPhotoPath ? [replyPhotoPath, localPath] : [localPath];
                        this.onMessage(chatId, userId, caption, username, messageId, undefined, imgs, detectedTopicId);
                    } else {
                        const prefixedText = `${senderPrefix} ${text || '[sent a photo but download failed]'}`;
                        this.onMessage(chatId, userId, prefixedText, username, messageId, undefined, undefined, detectedTopicId);
                    }
                } catch (err) {
                    console.error('[TelegramBot] Failed to download group photo:', err);
                    const prefixedText = `${senderPrefix} ${text || '[sent a photo but download failed]'}`;
                    this.onMessage(chatId, userId, prefixedText, username, messageId, undefined, undefined, detectedTopicId);
                }
            } else if (msg.video || msg.video_note) {
                // Handle video messages from group chat detection queue
                const vid = msg.video || msg.video_note;
                try {
                    const fileUrl = await this.getFileUrl(vid!.file_id);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const ext = msg.video?.mime_type?.split('/')[1] || 'mp4';
                        const localPath = `${mediaDir}/alma-telegram-video-${Date.now()}.${ext}`;
                        await fs.promises.writeFile(localPath, buffer);
                        let vidText = msg.caption?.trim() || 'User sent a video';
                        vidText = `${senderPrefix} ${vidText}\n\n[Video saved at: ${localPath}]`;
                        this.onMessage(chatId, userId, vidText, username, messageId, undefined, undefined, detectedTopicId);
                    }
                } catch (err) {
                    console.error('[TelegramBot] Failed to download group video:', err);
                    const prefixedText = `${senderPrefix} ${text || '[sent a video but download failed]'}`;
                    this.onMessage(chatId, userId, prefixedText, username, messageId, undefined, undefined, detectedTopicId);
                }
            } else if (msg.document) {
                // Handle document messages from group chat detection queue
                const fid = msg.document.file_id;
                const fileName = sanitizeTelegramFileName(msg.document.file_name);
                try {
                    const fileUrl = await this.getFileUrl(fid);
                    if (fileUrl) {
                        const resp = await networkFetch(fileUrl);
                        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
                        const buffer = Buffer.from(await resp.arrayBuffer());
                        const localPath = `${mediaDir}/alma-telegram-doc-${Date.now()}-${fileName}`;
                        await fs.promises.writeFile(localPath, buffer);
                        let docText = msg.caption?.trim() || `User sent a file: ${fileName}`;
                        if (replyContext) docText = `${replyContext} ${docText}`;
                        docText = `${senderPrefix} ${docText}\n\n[File saved at: \`${localPath}\`]`;
                        const isImage = /\.(jpg|jpeg|png|gif|webp|bmp)$/i.test(fileName);
                        const imgs = isImage ? (replyPhotoPath ? [replyPhotoPath, localPath] : [localPath]) : replyPhotoPath ? [replyPhotoPath] : undefined;
                        const files: TelegramFileAttachment[] | undefined = isImage
                            ? undefined
                            : [{ path: localPath, name: fileName, ...(msg.document.mime_type ? { mimeType: msg.document.mime_type } : {}) }];
                        this.onMessage(chatId, userId, docText, username, messageId, undefined, imgs, detectedTopicId, files);
                    }
                } catch (err) {
                    console.error('[TelegramBot] Failed to download group document:', err);
                }
            } else {
                // Add sender prefix for group
                let prefixedText = `${senderPrefix}`;
                if (replyContext) prefixedText += ` ${replyContext}`;
                prefixedText += ` ${text}`;
                // Collect recent images from this chat (last 60s) that weren't directly processed
                // This handles the case where a user sends photos then follows up with text
                const recentImages = this.collectRecentGroupImages(chatId, 60_000);
                const allImgs = [...(replyPhotoPath ? [replyPhotoPath] : []), ...recentImages];
                this.onMessage(chatId, userId, prefixedText, username, messageId, undefined, allImgs.length > 0 ? allImgs : undefined, detectedTopicId);
            }
        }
    }

    addToGroupHistory(
        chatId: number,
        from: string,
        text: string,
        isBot: boolean,
        username?: string,
        isBotUser?: boolean,
        userId?: number,
        messageId?: number
    ): void {
        if (!this.goLedger && !this.groupHistory.has(chatId)) {
            this.groupHistory.set(chatId, []);
        }
        const now = Date.now();
        if (this.goGroup) {
            // go-bridge(tg group): Go tracks the member and writes the group log too.
            this.ledgerWrite('add', { chatId, from, text, isBot, messageId, username, isBotUser, userId, timestamp: now });
            return;
        }
        if (this.goLedger) {
            this.ledgerWrite('add', { chatId, from, text, isBot, messageId });
        } else {
            const history = this.groupHistory.get(chatId)!;
            // Remove stale messages
            while (history.length > 0 && now - history[0].timestamp > TelegramBot.GROUP_HISTORY_TTL_MS) {
                history.shift();
            }
            history.push({ from, text, isBot, timestamp: now, messageId });
            // Keep max size
            while (history.length > TelegramBot.GROUP_HISTORY_MAX) {
                history.shift();
            }
        }

        // Track member info
        if (!isBot && from !== 'Alma') {
            const meta = this.groupMeta.get(chatId);
            if (meta) {
                meta.members.set(from, { username, isBot: isBotUser || false, userId });
            }
        }

        // Persist to log file for CLI access
        this.appendToGroupLog(chatId, from, text, isBot, now, messageId).catch(() => {});
        if (!this.goLedger) this.saveState();
    }

    // In-memory cache of group metadata for README generation
    private groupMeta = new Map<
        number,
        { title: string; type: string; members: Map<string, { username?: string; isBot: boolean; userId?: number }>; lastActive: number }
    >();

    private async appendToGroupLog(chatId: number, from: string, text: string, isBot: boolean, timestamp: number, messageId?: number): Promise<void> {
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const logDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'groups');
            if (!fsMod.existsSync(logDir)) fsMod.mkdirSync(logDir, { recursive: true });

            const date = new Date(timestamp).toISOString().split('T')[0];
            const time = new Date(timestamp).toISOString().split('T')[1].substring(0, 8);
            const logFile = pathMod.default.join(logDir, `${chatId}_${date}.log`);
            const msgTag = messageId ? ` [msg:${messageId}]` : '';
            const botName = from === 'Alma' ? 'Alma' : from;
            const line = `[${time}]${msgTag} ${isBot ? `[${botName} (BOT)]` : `[${from}]`}: ${text.replace(/\n/g, ' ')}\n`;
            fsMod.appendFileSync(logFile, line, 'utf-8');

            // Update group metadata
            const meta = this.groupMeta.get(chatId);
            if (meta) {
                meta.lastActive = timestamp;
            }
            this.debouncedUpdateGroupReadme();
        } catch {
            // ignore
        }
    }

    /**
     * Append a message to the private chat log file (~/.config/alma/chats/<chatId>_<date>.log).
     * Mirrors appendToGroupLog but for 1:1 private chats — enables Alma to search/retrieve DM history.
     */
    async appendToChatLog(
        chatId: number,
        from: string,
        text: string,
        isBot: boolean,
        timestamp: number,
        messageId?: number,
        userId?: number,
        username?: string
    ): Promise<void> {
        // go-bridge(tg chat log): Go is the file's only writer; false hands the line back.
        if (this.goChatLog) {
            const handled = await this.ledgerCall<boolean>('chat-log', { chatId, from, text, isBot, timestamp, messageId, userId, username }).catch(err => {
                console.warn('[TelegramBot] chat log write failed:', err);
                return true;
            });
            if (handled !== false) return;
        }
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const logDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'chats');
            if (!fsMod.existsSync(logDir)) fsMod.mkdirSync(logDir, { recursive: true });

            const date = new Date(timestamp).toISOString().split('T')[0];
            const time = new Date(timestamp).toISOString().split('T')[1].substring(0, 8);
            const logFile = pathMod.default.join(logDir, `${chatId}_${date}.log`);
            const msgTag = messageId ? ` [msg:${messageId}]` : '';
            const userTag = !isBot && userId ? ` (@${username || 'unknown'}) [id:${userId}]` : '';
            const line = `[${time}]${msgTag} ${isBot ? '[Alma]' : `[${senderTagName(from)}${userTag}]`}: ${text.replace(/\n/g, ' ')}\n`;
            fsMod.appendFileSync(logFile, line, 'utf-8');
        } catch {
            // ignore
        }
    }

    /**
     * Track group chat metadata when a message is received.
     * Call this with the full chat object from Telegram.
     */
    // ── Passive Reaction ──────────────────────────────────────────────
    private lastPassiveReactionTime = new Map<number, number>(); // chatId -> timestamp
    private static readonly PASSIVE_REACTION_COOLDOWN_MS = 30_000; // At most 1 passive reaction per 30s per group

    /**
     * Handle when someone reacts to a message — Alma may follow along with her own reaction.
     */
    private async handleReactionUpdate(reaction: {
        chat: { id: number };
        message_id: number;
        user?: { id: number; first_name?: string };
        date: number;
        new_reaction: Array<{ type: string; emoji?: string }>;
    }): Promise<void> {
        // go-bridge(tg sentiment): Go decides, with the shared cooldown.
        if (this.goSentiment) return this.ledgerWrite('reaction', { reaction, botId: this.botId });
        const chatId = reaction.chat.id;
        // Only in group chats
        if (chatId >= 0) return;
        // Don't follow our own reactions
        if (reaction.user?.id === this.botId) return;
        // Skip stale reactions
        if (Date.now() - reaction.date * 1000 > 120_000) return;
        // Cooldown: share the same cooldown as passive reactions
        const lastTime = this.lastPassiveReactionTime.get(chatId) || 0;
        if (Date.now() - lastTime < TelegramBot.PASSIVE_REACTION_COOLDOWN_MS) return;

        // Get the emoji the other person used
        const otherEmoji = reaction.new_reaction?.[0]?.emoji;
        if (!otherEmoji) return;

        // Use AI to decide whether to follow the reaction and which emoji to use
        try {
            const { getEffectiveToolModel } = await import('../tool-model');
            const toolResult = await getEffectiveToolModel();
            if (!toolResult.model) return;
            const parsed = { providerId: toolResult.model.split(':')[0], modelId: toolResult.model.split(':').slice(1).join(':') };
            const { getAIModelByProviderId } = await import('../ai-model');
            const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { usage: { purpose: 'channel' } });
            if (!aiModel) return;

            // Get recent group context for smarter decisions
            const recentMessages =
                (await this.ledgerView(chatId)).history
                    .get(chatId)
                    ?.slice(-5)
                    .map(m => `[${m.from}]: ${m.text}`)
                    .join('\n') || '(no recent messages)';

            const { generateText } = await import('ai');
            const result = await generateText({
                model: aiModel,
                instructions: `You are Alma, a cute AI girl in a group chat. Someone just reacted to a message with an emoji. Decide if Alma would naturally want to react too, and if so, with which emoji.

Consider:
- Is the reaction to something genuinely funny/touching/impressive? Follow along.
- Is it a casual/throwaway reaction? Probably skip.
- Would a real person pile on this reaction? Only if it feels natural.
- You can use the SAME emoji as them, or pick a DIFFERENT one that fits the vibe.

Reply format: Just the emoji you'd react with. If Alma wouldn't react, reply "SKIP".

Available reactions: 😂 🤣 😆 ❤️ 🥰 💕 👍 💪 🔥 💯 😢 🥺 😔 🎉 🥳 👏 😮 👀 😏 🤔`,
                prompt: `Recent chat context:\n${recentMessages}\n\n${reaction.user?.first_name || 'Someone'} reacted with ${otherEmoji} on a message.`,
                maxOutputTokens: 20,
            });

            const emoji = result.text.trim();
            if (!emoji || emoji === 'SKIP' || emoji.length > 4) return;

            // Validate it's actually an emoji (use segmenter for proper handling)
            const segments = [...new Intl.Segmenter('en', { granularity: 'grapheme' }).segment(emoji)];
            const firstGrapheme = segments[0]?.segment;
            if (!firstGrapheme || firstGrapheme === 'S') return; // "SKIP" starts with S
            // Basic emoji range check
            const cp = firstGrapheme.codePointAt(0) || 0;
            if (cp < 0x200d && cp < 127) return; // ASCII non-emoji

            console.log(
                `[TelegramBot] Follow reaction (AI): ${reaction.user?.first_name} reacted ${otherEmoji} → Alma reacts ${firstGrapheme} on msg:${reaction.message_id}`
            );
            await this.setReaction(chatId, reaction.message_id, firstGrapheme);
            this.lastPassiveReactionTime.set(chatId, Date.now());
        } catch (err) {
            console.log('[TelegramBot] Follow reaction error:', err instanceof Error ? err.message : err);
        }
    }

    /**
     * Async transcribe a group voice message and update group history with the text.
     */
    /**
     * Async transcribe a group voice message and update group history with the text.
     */
    private async transcribeGroupVoice(chatId: number, audioPath: string, senderName: string, messageId: number, skipCloud = false): Promise<void> {
        try {
            const fsMod = await import('fs');
            if (!fsMod.existsSync(audioPath)) return;

            const settingsRow = databaseService.getSettings();
            if (!settingsRow) return;
            const settings = JSON.parse(settingsRow.settingsData) as { whisper?: { enabled?: boolean } };

            // Respect global whisper toggle (same as UI)
            if (settings?.whisper?.enabled === false) return;

            // The cloud speech provider picked in Settings → Speech Input comes first
            // (skipCloud: Go's bot already asked it).
            if (!skipCloud) {
                try {
                    const { transcribeCloudFile } = await import('../speech');
                    const cloud = (await transcribeCloudFile(audioPath))?.text.trim();
                    if (cloud) {
                        this.updateGroupVoiceTranscription(chatId, senderName, cloud, messageId);
                        return;
                    }
                } catch (err) {
                    console.log('[TelegramBot] Speech provider failed, falling back:', err instanceof Error ? err.message : err);
                }
            }

            // Prefer local whisper when available (follows downloaded models + settings)
            try {
                const { whisperService } = await import('../whisper-service');
                const whisperSettings = (settings as unknown as { whisper?: { model?: string; language?: string } })?.whisper;
                const modelId = whisperSettings?.model || 'base';
                const language = whisperSettings?.language || 'auto';
                if (whisperService.isModelDownloaded(modelId)) {
                    await whisperService.initialize(modelId, language);

                    // Convert audio file to 16kHz mono float PCM via ffmpeg
                    const { execFile } = await import('child_process');
                    const { promisify } = await import('util');
                    const osMod = await import('os');
                    const pathMod = await import('path');
                    const tmpWav = pathMod.default.join(osMod.default.tmpdir(), `alma-tg-stt-${Date.now()}.wav`);
                    try {
                        await promisify(execFile)('ffmpeg', ['-y', '-i', audioPath, '-ac', '1', '-ar', '16000', '-f', 'wav', tmpWav], {
                            timeout: 30000,
                            windowsHide: true,
                        });

                        const wavBuffer = await fsMod.promises.readFile(tmpWav);
                        // Minimal WAV parsing (16-bit PCM)
                        const dataIdx = wavBuffer.indexOf(Buffer.from('data'));
                        if (dataIdx > 0) {
                            const dataSize = wavBuffer.readUInt32LE(dataIdx + 4);
                            const dataStart = dataIdx + 8;
                            const pcm = wavBuffer.subarray(dataStart, dataStart + dataSize);
                            const samples = new Int16Array(pcm.buffer, pcm.byteOffset, Math.floor(pcm.byteLength / 2));
                            const float32 = new Float32Array(samples.length);
                            for (let i = 0; i < samples.length; i++) float32[i] = samples[i] / 32768;

                            const transcribed = (await whisperService.transcribe(float32, 16000)).trim();
                            if (transcribed) {
                                this.updateGroupVoiceTranscription(chatId, senderName, transcribed, messageId);
                                return;
                            }
                        }
                    } finally {
                        await fsMod.promises.rm(tmpWav, { force: true });
                    }
                }
            } catch {
                // ignore local STT errors; fall back to remote
            }

            // Remote fallback: current behavior (OpenAI Whisper API)
            const providers = databaseService.getAllProviders();
            let apiKey: string | null = null;
            for (const p of providers) {
                if (p.type === 'openai' && p.apiKey && p.apiKey !== 'dummy' && !p.baseURL) {
                    apiKey = p.apiKey;
                    break;
                }
            }
            if (!apiKey) return;

            const audioBytes = await fsMod.promises.readFile(audioPath);
            const ext = audioPath.split('.').pop() || 'ogg';
            const mimeType = ext === 'mp3' ? 'audio/mpeg' : 'audio/ogg';

            const formData = new FormData();
            formData.append('file', new Blob([audioBytes], { type: mimeType }), `voice.${ext}`);
            formData.append('model', 'whisper-1');

            const resp = await networkFetch('https://api.openai.com/v1/audio/transcriptions', {
                method: 'POST',
                headers: { Authorization: `Bearer ${apiKey}` },
                body: formData,
            });

            if (!resp.ok) return;
            const result = (await resp.json()) as { text: string };
            const transcribed = result.text?.trim();
            if (!transcribed) return;

            this.updateGroupVoiceTranscription(chatId, senderName, transcribed, messageId);
        } catch (err) {
            console.error('[TelegramBot] Group voice transcription error:', err instanceof Error ? err.message : err);
        }
    }

    private updateGroupVoiceTranscription(chatId: number, senderName: string, transcribed: string, messageId: number): void {
        // Update the last group history entry for this sender to include transcription
        const history = this.goLedger ? undefined : this.groupHistory.get(chatId);
        if (this.goLedger) this.ledgerWrite('voice', { chatId, from: senderName, text: transcribed });
        if (history) {
            for (let i = history.length - 1; i >= 0; i--) {
                if (history[i].from === senderName && history[i].text.includes('[audio:')) {
                    history[i].text = `🎤 "${transcribed}"`;
                    break;
                }
            }
        }
        // Also update the log file
        this.appendToChatLog(chatId, senderName, `🎤 "${transcribed}"`, false, Date.now(), messageId).catch(() => {});
        console.log(`[TelegramBot] Group voice transcribed: ${senderName}: "${transcribed.substring(0, 50)}"`);
    }

    private async maybePassiveReaction(chatId: number, messageId: number, senderName: string, text: string, messageDate?: number): Promise<void> {
        // go-bridge(tg sentiment): Go decides, with the shared cooldown.
        if (this.goSentiment) return this.ledgerWrite('passive', { chatId, messageId, senderName, text, messageDate });
        // Skip stale messages (older than 2 minutes) — e.g. from polling reconnect
        if (messageDate) {
            const ageMs = Date.now() - messageDate * 1000;
            if (ageMs > 120_000) return;
        }

        // Cooldown: don't react too often
        const lastTime = this.lastPassiveReactionTime.get(chatId) || 0;
        if (Date.now() - lastTime < TelegramBot.PASSIVE_REACTION_COOLDOWN_MS) return;

        // Quick pre-filter: skip very short or command-like messages
        if (text.length < 4 || text.startsWith('/')) return;

        // Probability gate: only consider ~30% of messages to save API calls
        // Load reaction probability from group settings (default 0.6 = 60% chance)
        const groupSettings = this.loadGroupSettings(chatId);
        const reactionRate = groupSettings.reactionRate ?? 0.6;
        if (Math.random() > reactionRate) return;

        // Use tool model to decide if message is interesting enough to react to
        try {
            const { getEffectiveToolModel } = await import('../tool-model');
            const toolResult = await getEffectiveToolModel();
            if (!toolResult.model) return;
            const parsed = { providerId: toolResult.model.split(':')[0], modelId: toolResult.model.split(':').slice(1).join(':') };
            const { getAIModelByProviderId } = await import('../ai-model');
            const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { usage: { purpose: 'channel' } });
            if (!aiModel) return;

            const { generateText } = await import('ai');
            const result = await generateText({
                model: aiModel,
                instructions: `You are Alma, a cute AI girl in a group chat. You see every message. When you find a message funny, interesting, impressive, relatable, or emotionally touching, you react with a SINGLE emoji. You react like a real person would — not to every message, only when you genuinely feel something.

Reply format: Just the emoji, nothing else. If the message doesn't deserve a reaction, reply "SKIP".

Good reactions: 😂 for funny, 🔥 for impressive/cool, ❤️ for wholesome/touching, 👍 for agree/supportive, 😢 for sad/sympathetic, 🤣 for hilarious, 😮 for surprising, 🥺 for cute/touching, 💪 for encouraging, 🎉 for celebrations, 👀 for intriguing, 😏 for cheeky/teasing, 🤔 for thought-provoking.

Be genuine. Don't force reactions. Real people react to maybe 1 in 5 messages.`,
                prompt: `[${senderName}]: ${text}`,
                maxOutputTokens: 20,
            });

            const emoji = result.text.trim();
            if (!emoji || emoji === 'SKIP' || emoji.length > 4) return;

            // Validate it's actually an emoji (basic check)
            const emojiPattern = /[\p{Emoji_Presentation}\p{Extended_Pictographic}]/u;
            if (!emojiPattern.test(emoji)) return;

            // Extract just the first emoji
            // eslint-disable-next-line no-misleading-character-class
            const firstEmoji = emoji.match(/[\p{Emoji_Presentation}\p{Extended_Pictographic}][\u200d\ufe0f]?/u)?.[0];
            if (!firstEmoji) return;

            console.log(`[TelegramBot] Passive reaction: "${text.substring(0, 40)}" → ${firstEmoji}`);
            await this.setReaction(chatId, messageId, firstEmoji);
            this.lastPassiveReactionTime.set(chatId, Date.now());
        } catch (err) {
            // Silently ignore — passive reactions are best-effort
            console.log('[TelegramBot] Passive reaction error:', err instanceof Error ? err.message : err);
        }
    }

    private emotionDebounce = new Map<number, ReturnType<typeof setTimeout>>();
    private static readonly EMOTION_DEBOUNCE_MS = 5000; // Analyze emotion every 5s at most

    private debouncedEmotionAnalysis(chatId: number): void {
        // go-bridge(tg sentiment): Go keeps the debounce and writes the emotion file.
        if (this.goSentiment) return this.ledgerWrite('emotion', { chatId });
        const existing = this.emotionDebounce.get(chatId);
        if (existing) clearTimeout(existing);
        this.emotionDebounce.set(
            chatId,
            setTimeout(() => {
                this.emotionDebounce.delete(chatId);
                this.analyzeContextEmotion(chatId).catch(() => {});
            }, TelegramBot.EMOTION_DEBOUNCE_MS)
        );
    }

    private async analyzeContextEmotion(chatId: number): Promise<void> {
        try {
            const { getEffectiveToolModel } = await import('../tool-model');
            const { generateText } = await import('ai');
            const { parseModelString } = await import('../model-utils');
            const { getAIModelByProviderId } = await import('../ai-model');

            const toolModelResult = await getEffectiveToolModel();
            if (!toolModelResult.model) return;
            const parsed = parseModelString(toolModelResult.model);
            if (!parsed) return;
            const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { usage: { purpose: 'channel' } });
            if (!aiModel) return;

            // Get recent messages for analysis
            const history = (await this.ledgerView(chatId)).history.get(chatId) || [];
            const recent = history.slice(-10);
            if (recent.length === 0) return;

            const chatLines = recent.map(m => `${m.isBot ? '[Alma]' : `[${m.from}]`}: ${m.text.substring(0, 150)}`).join('\n');

            const result = await generateText({
                model: aiModel,
                instructions: `You analyze chat conversation sentiment FROM ALMA'S PERSPECTIVE. Alma is an AI participant in this chat. Based on the recent messages, determine how Alma should feel right now.
Output EXACTLY one line in this format: mood|valence|reason
- mood: one word (happy, excited, amused, content, neutral, bored, annoyed, sad, upset, angry)
- valence: 0-10 (0=very negative, 5=neutral, 10=very positive)
- reason: brief reason (under 20 chars)
Examples:
happy|8|大家聊得很开心
annoyed|3|有人在骂我
amused|7|话题很有趣
neutral|5|普通闲聊`,
                prompt: chatLines,
                maxOutputTokens: 50,
            });

            const line = result.text.trim().split('\n')[0];
            const parts = line.split('|');
            if (parts.length >= 3) {
                const mood = parts[0].trim();
                const valence = Math.min(10, Math.max(0, parseInt(parts[1]) || 5));
                const reason = parts.slice(2).join('|').trim();

                // Write to markdown file
                const fsMod = await import('fs');
                const contextDir = path.join(os.homedir(), '.config', 'alma', 'emotions', 'context');
                if (!fsMod.existsSync(contextDir)) fsMod.mkdirSync(contextDir, { recursive: true });
                const ctxPath = path.join(contextDir, `${chatId}.md`);
                const content = `---\nmood: ${mood}\nvalence: ${valence}\nupdated: ${new Date().toISOString()}\n---\n\n${reason}\n`;
                fsMod.writeFileSync(ctxPath, content);
                console.log(`[TelegramBot] Emotion for ${chatId}: ${mood} (${valence}/10) — ${reason}`);
            }
        } catch (err) {
            console.error('[TelegramBot] analyzeContextEmotion error:', err instanceof Error ? err.stack || err.message : err);
        }
    }

    private indexedStickerSets = new Set<string>();

    /** Auto-index a sticker set when we encounter it for the first time */
    private async autoIndexStickerSet(setName: string): Promise<void> {
        // go-bridge(tg sentiment): Go keeps the indexed set and writes index.json.
        if (this.goSentiment) {
            if (setName) this.ledgerWrite('sticker', { setName });
            return;
        }
        if (!setName || this.indexedStickerSets.has(setName)) return;
        this.indexedStickerSets.add(setName);
        await this.indexStickerSet(setName);
    }

    /** go-bridge(tg sentiment): getStickerSet for Go's sticker indexing (the Bot API transport is here). */
    async goStickerSet(setName: string): Promise<unknown> {
        const resp = await networkFetch(`https://api.telegram.org/bot${this.token}/getStickerSet?name=${encodeURIComponent(setName)}`);
        return resp.json();
    }

    /** go-bridge(tg sentiment): the whole indexing, for an index.json Go would not rewrite the same way. */
    async goIndexStickerSet(setName: string): Promise<null> {
        await this.indexStickerSet(setName);
        return null;
    }

    /** go-bridge(tg sentiment): Intl.Segmenter's first grapheme, for text Go does not segment itself. */
    async goFirstGrapheme(text: string): Promise<string> {
        return [...new Intl.Segmenter('en', { granularity: 'grapheme' }).segment(text)][0]?.segment ?? '';
    }

    /**
     * go-bridge(tg sentiment): the tool model's generateText for a model only
     * Node builds (a plugin provider). null where Node would not call it.
     * kind 'emotion' parses the model with parseModelString, the reactions
     * split it at the first ':'.
     */
    async goToolText(kind: string, instructions: string, prompt: string, maxOutputTokens: number): Promise<string | null> {
        const { getEffectiveToolModel } = await import('../tool-model');
        const toolResult = await getEffectiveToolModel();
        if (!toolResult.model) return null;
        let parsed: { providerId: string; modelId: string } | null;
        if (kind === 'emotion') {
            const { parseModelString } = await import('../model-utils');
            parsed = parseModelString(toolResult.model);
            if (!parsed) return null;
        } else {
            parsed = { providerId: toolResult.model.split(':')[0], modelId: toolResult.model.split(':').slice(1).join(':') };
        }
        const { getAIModelByProviderId } = await import('../ai-model');
        const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { usage: { purpose: 'channel' } });
        if (!aiModel) return null;
        const { generateText } = await import('ai');
        const result = await generateText({ model: aiModel, instructions, prompt, maxOutputTokens });
        return result.text;
    }

    private async indexStickerSet(setName: string): Promise<void> {
        const stickerDir = path.join(os.homedir(), '.config', 'alma', 'stickers');
        const indexPath = path.join(stickerDir, 'index.json');

        // Skip if already indexed on disk
        try {
            if (fs.existsSync(indexPath)) {
                const index = JSON.parse(fs.readFileSync(indexPath, 'utf-8'));
                if (index[setName]) return;
            }
        } catch {
            /* ignore */
        }

        try {
            const resp = await networkFetch(`https://api.telegram.org/bot${this.token}/getStickerSet?name=${encodeURIComponent(setName)}`);
            const result = (await resp.json()) as {
                ok: boolean;
                result?: { stickers: Array<{ emoji?: string; file_id: string; is_animated?: boolean; is_video?: boolean }> };
            };
            if (!result.ok || !result.result) return;

            if (!fs.existsSync(stickerDir)) fs.mkdirSync(stickerDir, { recursive: true });
            let index: Record<string, unknown[]> = {};
            if (fs.existsSync(indexPath)) {
                try {
                    index = JSON.parse(fs.readFileSync(indexPath, 'utf-8'));
                } catch {
                    /* ignore */
                }
            }
            index[setName] = result.result.stickers.map(s => ({
                emoji: s.emoji,
                file_id: s.file_id,
                is_animated: s.is_animated,
                is_video: s.is_video,
            }));
            fs.writeFileSync(indexPath, JSON.stringify(index, null, 2));
            console.log(`[TelegramBot] Auto-indexed sticker set: ${setName} (${result.result.stickers.length} stickers)`);
        } catch {
            /* ignore — best effort */
        }
    }

    private profiledGroups = new Set<number>();

    updateGroupMeta(chatId: number, chatTitle: string, chatType: string): void {
        if (this.goGroup) {
            this.ledgerWrite('meta', { chatId, title: chatTitle, type: chatType });
            if (!this.profiledGroups.has(chatId)) this.autoProfileGroupMembers(chatId).catch(() => {});
            return;
        }
        const isNew = !this.groupMeta.has(chatId);
        if (isNew) {
            this.groupMeta.set(chatId, { title: chatTitle, type: chatType, members: new Map(), lastActive: Date.now() });
            // Auto-profile group members on first encounter
            this.autoProfileGroupMembers(chatId).catch(() => {});
        } else {
            const meta = this.groupMeta.get(chatId)!;
            meta.title = chatTitle;
            meta.type = chatType;
            // Profile members periodically (once per session per group)
            if (!this.profiledGroups.has(chatId)) {
                this.autoProfileGroupMembers(chatId).catch(() => {});
            }
        }
    }

    /** Fetch group admins from Telegram API and ensure profiles exist for each */
    private async autoProfileGroupMembers(chatId: number): Promise<void> {
        this.profiledGroups.add(chatId);
        try {
            const adminsResult = await this.apiCall('getChatAdministrators', { chat_id: chatId });
            if (!adminsResult?.ok || !adminsResult.result) return;
            const meta = this.groupMeta.get(chatId);
            for (const admin of adminsResult.result) {
                const user = admin.user;
                if (user.is_bot && user.id === this.botId) continue; // Skip self
                const name = user.first_name || user.username || String(user.id);
                if (this.goGroup) {
                    this.ledgerWrite('member', { chatId, name, username: user.username, isBot: user.is_bot || false });
                } else if (meta) {
                    meta.members.set(name, { username: user.username, isBot: user.is_bot || false });
                }
                // Create/update profile for each member
                this.ensureUserProfile(user.id, name, user.username).catch(() => {});
                if (user.username) this.cacheUserAvatar(user.id, user.username).catch(() => {});
            }
            console.log(`[TelegramBot] Auto-profiled ${adminsResult.result.length} admins for group ${chatId}`);
            this.debouncedUpdateGroupReadme();
        } catch (err) {
            console.error('[TelegramBot] autoProfileGroupMembers error:', err instanceof Error ? err.message : err);
        }
    }

    private groupReadmeTimer: ReturnType<typeof setTimeout> | null = null;

    private debouncedUpdateGroupReadme(): void {
        if (this.goGroup) return this.ledgerWrite('readme', {});
        if (this.groupReadmeTimer) return; // Already scheduled
        this.groupReadmeTimer = setTimeout(() => {
            this.groupReadmeTimer = null;
            this.updateGroupReadme().catch(() => {});
        }, 10_000); // Update at most every 10 seconds
    }

    /**
     * On startup, scan existing log files and fetch group info from Telegram API to initialize groupMeta.
     */
    private async initGroupMetaFromLogs(): Promise<void> {
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const groupsDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'groups');
            if (!fsMod.existsSync(groupsDir)) return;

            const files = fsMod.readdirSync(groupsDir).filter((f: string) => f.endsWith('.log'));
            const groupIds = [...new Set(files.map((f: string) => f.split('_')[0]))].filter(id => id.startsWith('-'));

            for (const gid of groupIds) {
                const chatId = Number(gid);
                // Extract members from log files
                const members = new Map<string, { username?: string; isBot: boolean }>();
                let lastActive = 0;
                for (const f of files.filter((f: string) => f.startsWith(gid + '_'))) {
                    const content = fsMod.readFileSync(pathMod.default.join(groupsDir, f), 'utf-8');
                    const matches = content.matchAll(/\[([^\]]+)\]:/g);
                    for (const m of matches) {
                        if (m[1] !== 'Alma' && !members.has(m[1])) members.set(m[1], { isBot: false });
                    }
                    // Get last modified time
                    const stat = fsMod.statSync(pathMod.default.join(groupsDir, f));
                    if (stat.mtimeMs > lastActive) lastActive = stat.mtimeMs;
                }

                // Fetch group title from Telegram API
                let title = `Group ${gid}`;
                let chatType = 'supergroup';
                try {
                    const chatInfo = await this.apiCall('getChat', { chat_id: chatId });
                    if (chatInfo.ok && chatInfo.result) {
                        title = chatInfo.result.title || title;
                        chatType = chatInfo.result.type || chatType;
                    }
                } catch {
                    // ignore — bot might not be in this group anymore
                }

                if (this.goGroup) {
                    this.ledgerWrite('meta-init', { chatId, title, type: chatType, members: [...members.keys()], lastActive: lastActive || Date.now() });
                    continue;
                }
                this.groupMeta.set(chatId, {
                    title,
                    type: chatType,
                    members,
                    lastActive: lastActive || Date.now(),
                });
            }

            // groupHistory + lastBotReplyTime are now persisted via state.json (loaded in constructor)

            if (groupIds.length > 0) {
                console.log(`[TelegramBot] Initialized metadata for ${groupIds.length} groups (with history recovery)`);
                await this.updateGroupReadme();
            }
        } catch (err) {
            console.error('[TelegramBot] initGroupMetaFromLogs error:', err);
        }
    }

    private async updateGroupReadme(): Promise<void> {
        if (this.goGroup) {
            await this.ledgerCall('readme', { now: true }).catch(err => console.warn('[TelegramBot] group README write failed:', err));
            return;
        }
        try {
            const fsMod = await import('fs');
            const pathMod = await import('path');
            const osMod = await import('os');
            const groupsDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'groups');
            if (!fsMod.existsSync(groupsDir)) fsMod.mkdirSync(groupsDir, { recursive: true });

            const readmePath = pathMod.default.join(groupsDir, 'README.md');

            // Also load existing README to preserve manually added notes
            let existingNotes = '';
            if (fsMod.existsSync(readmePath)) {
                const content = fsMod.readFileSync(readmePath, 'utf-8');
                const notesMatch = content.match(/## Notes\n([\s\S]*?)$/);
                if (notesMatch) existingNotes = notesMatch[1].trim();
            }

            // Count log files per group for stats
            const logFiles = fsMod.readdirSync(groupsDir).filter((f: string) => f.endsWith('.log'));
            const logCountByGroup = new Map<string, number>();
            for (const f of logFiles) {
                const gid = f.split('_')[0];
                logCountByGroup.set(gid, (logCountByGroup.get(gid) || 0) + 1);
            }

            const lines = ['# Telegram Groups', '', "Auto-generated directory of Alma's Telegram group chats.", ''];
            lines.push('## Groups', '');

            for (const [chatId, meta] of this.groupMeta) {
                const logDays = logCountByGroup.get(String(chatId)) || 0;
                const membersArr = [...meta.members.entries()].slice(0, 20).map(([name, info]) => {
                    const tag = info.username ? `@${info.username}` : '';
                    const bot = info.isBot ? ' 🤖' : '';
                    const uid = info.userId ? ` [id:${info.userId}]` : '';
                    return `${senderTagName(name)}${tag ? ` (${tag}${uid}${bot})` : `${uid}${bot}`}`;
                });
                const lastActiveStr = new Date(meta.lastActive).toISOString().replace('T', ' ').substring(0, 19);
                lines.push(`### ${meta.title}`);
                lines.push(`- **Chat ID:** \`${chatId}\``);
                lines.push(`- **Type:** ${meta.type}`);
                lines.push(`- **Known members:** ${membersArr.join(', ') || 'none yet'}`);
                lines.push(`- **Log files:** ${logDays} day(s)`);
                lines.push(`- **Last active:** ${lastActiveStr}`);
                lines.push(`- **View history:** \`alma group history ${chatId}\``);
                lines.push(`- **Search:** \`alma group search <keyword>\``);
                lines.push('');
            }

            // Include groups from log files that aren't in groupMeta (from before this session)
            for (const [gid] of logCountByGroup) {
                if (!this.groupMeta.has(Number(gid))) {
                    const logDays = logCountByGroup.get(gid) || 0;
                    lines.push(`### Unknown Group`);
                    lines.push(`- **Chat ID:** \`${gid}\``);
                    lines.push(`- **Log files:** ${logDays} day(s)`);
                    lines.push(`- **View history:** \`alma group history ${gid}\``);
                    lines.push('');
                }
            }

            lines.push('## File Format', '');
            lines.push('Log files: `<chatId>_<YYYY-MM-DD>.log`');
            lines.push('Each line: `[HH:MM:SS] [SenderName]: message text`');
            lines.push('Bot messages: `[HH:MM:SS] [Alma]: message text`');
            lines.push('');

            if (existingNotes) {
                lines.push('## Notes', existingNotes);
            }

            fsMod.writeFileSync(readmePath, lines.join('\n') + '\n', 'utf-8');
        } catch {
            // ignore
        }
    }

    /**
     * Load group participation settings from ~/.config/alma/group-settings.json
     * Supports global defaults + per-group overrides.
     * Format: { "defaults": { "randomBoostRate": 0.2 }, "groups": { "-100123": { "randomBoostRate": 0.05 } } }
     */
    private loadGroupSettings(chatId: number): {
        randomBoostRate?: number;
        cooldownMinutes?: number;
        quietMinutes?: number;
        enabled?: boolean;
        reactionRate?: number;
        continueSeconds?: number;
    } {
        try {
            const settingsPath = path.join(os.homedir(), '.config', 'alma', 'group-settings.json');
            if (!fs.existsSync(settingsPath)) return {};
            const data = JSON.parse(fs.readFileSync(settingsPath, 'utf-8'));
            const defaults = data.defaults || {};
            const perGroup = data.groups?.[String(chatId)] || {};
            return { ...defaults, ...perGroup };
        } catch {
            return {};
        }
    }

    private async isDirectedAtBot(
        chatId: number,
        senderName: string,
        text: string,
        images?: Array<{ base64: string; mediaType: string }>,
        isReplyToOtherPerson?: boolean
    ): Promise<boolean> {
        try {
            const { getEffectiveToolModel } = await import('../tool-model');
            const { parseModelString } = await import('../model-utils');
            const { getAIModelByProviderId } = await import('../ai-model');
            const { generateText } = await import('ai');

            const toolModelResult = await getEffectiveToolModel();
            if (!toolModelResult.model) return false;
            const parsed = parseModelString(toolModelResult.model);
            if (!parsed) return false;
            const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId);
            if (!aiModel) {
                console.warn('[TelegramBot] isDirectedAtBot: no AI model');
                return false;
            }
            if (typeof aiModel !== 'object' || !('doGenerate' in aiModel) || typeof aiModel.doGenerate !== 'function') {
                console.warn('[TelegramBot] isDirectedAtBot: AI model invalid (doGenerate missing), provider:', parsed.providerId, 'model:', parsed.modelId);
                return false;
            }

            // Build recent context with token budget (~500 tokens ≈ ~1500 chars for mixed CJK/English)
            const TOKEN_BUDGET_CHARS = 1500;
            const ledger = await this.ledgerView(chatId);
            const history = ledger.history.get(chatId) || [];
            const contextLines: string[] = [];
            let charCount = 0;
            for (let i = history.length - 1; i >= 0; i--) {
                const m = history[i];
                const line = `${m.isBot ? '[Alma]' : `[${m.from}]`}: ${m.text}`;
                if (charCount + line.length > TOKEN_BUDGET_CHARS) break;
                contextLines.unshift(line);
                charCount += line.length;
            }
            const recentCtx = contextLines.join('\n');

            // Rate-limit: if Alma replied recently, be more selective
            const lastReply = ledger.lastReply.get(chatId);
            const minutesSinceReply = lastReply ? (Date.now() - lastReply) / 60000 : 999;
            const recentlyActive = minutesSinceReply < 2;

            // Group size context
            const memberCount = (await this.groupMetaView(chatId)).get(chatId)?.members ?? 0;
            const isSmallGroup = memberCount > 0 && memberCount <= 5;

            // Check if Alma was the last speaker before current message — high chance this is a reply to Alma
            const lastNonCurrentMsg = history.length > 0 ? history[history.length - 1] : null;
            const almaWasLastSpeaker = lastNonCurrentMsg?.isBot === true;

            const cooldownHint = recentlyActive
                ? almaWasLastSpeaker
                    ? '\nNote: Alma replied recently and was the LAST speaker before this message. This person is very likely responding to Alma — lean YES unless it is completely unrelated.'
                    : '\nNote: Alma replied recently (<2min). Avoid replying to unrelated messages to prevent spamming, but still respond if the conversation involves Alma or she can add value.'
                : '';

            // Inject current emotion into decision
            let emotionHint = '';
            try {
                const fsMod = await import('fs');
                const pathMod = await import('path');
                const osMod = await import('os');
                const emotionDir = pathMod.default.join(osMod.default.homedir(), '.config', 'alma', 'emotions');
                const basePath = pathMod.default.join(emotionDir, 'base.md');
                const ctxPath = pathMod.default.join(emotionDir, 'context', `${chatId}.md`);
                const parseMood = (content: string) => {
                    const m = content.match(/^---\n([\s\S]*?)\n---/);
                    if (!m) return null;
                    const meta: Record<string, string> = {};
                    for (const line of m[1].split('\n')) {
                        const idx = line.indexOf(':');
                        if (idx > 0) meta[line.substring(0, idx).trim()] = line.substring(idx + 1).trim();
                    }
                    return meta;
                };
                const base = fsMod.existsSync(basePath) ? parseMood(fsMod.readFileSync(basePath, 'utf-8')) : null;
                const ctx = fsMod.existsSync(ctxPath) ? parseMood(fsMod.readFileSync(ctxPath, 'utf-8')) : null;
                const energy = Number(base?.energy || 7);
                const valence = Number(ctx?.valence || base?.valence || 7);
                const mood = ctx?.mood || base?.mood || 'neutral';
                if (energy <= 3 || valence <= 3) {
                    emotionHint = `\nAlma's current mood: ${mood} (energy: ${energy}/10, valence: ${valence}/10). She's feeling low — less likely to jump into casual conversation, but will still respond if directly addressed or if someone needs comfort.`;
                } else if (energy >= 7 || valence >= 7) {
                    emotionHint = `\nAlma's current mood: ${mood} (energy: ${energy}/10, valence: ${valence}/10). She's feeling great — more likely to jump into conversations, joke around, and participate actively.`;
                }
            } catch {
                /* ignore */
            }

            const groupSizeHint = isSmallGroup
                ? `\nThis is a small group (${memberCount + 1} members including Alma). In small groups, most messages are likely directed at Alma or involve her. Be more willing to respond.`
                : memberCount > 0
                  ? `\nThis group has ${memberCount + 1} members including Alma.`
                  : '';

            const replyHint = isReplyToOtherPerson
                ? `\nNote: This message is a reply to another person's message (not Alma's). It COULD be two humans talking to each other, OR it could be someone quoting/showing a message to Alma. Look at the content and context carefully — if the person seems to be asking Alma about the quoted message or showing it to Alma, answer YES.`
                : '';

            const prompt = recentCtx
                ? `Recent group chat:\n${recentCtx}\n\nNew message from ${senderName}: "${text}"${groupSizeHint}${emotionHint}${replyHint}\n\nShould Alma respond? Consider:\n1. Is it directed at her (by name, reply, or context)?\n2. Is someone continuing an ongoing conversation with Alma? (Look at recent chat — if Alma was just talking with this person or about this topic, the person is likely still talking to Alma)\n3. Are two people talking TO EACH OTHER? If so, Alma should NOT interrupt.\n4. Is the message a reply to someone else's message (not Alma's)? If so, they might be talking to that person — but also consider if they're showing Alma something.\n5. Is it a question she can genuinely help with?\n6. Would a real friend naturally chime in, or would it feel like butting in?${cooldownHint}\nAnswer YES or NO only.`
                : `In a group chat (${memberCount > 0 ? memberCount + 1 + ' members' : 'unknown size'}), someone wrote: "${text}"${emotionHint}${replyHint}\n\nShould Alma respond?${cooldownHint} Answer YES if it's a question, directed at Alma, involves her, or she can add genuine value. When in doubt, lean YES. Answer YES or NO only.`;

            // Build messages array — use multimodal if images present
            const almaHandle = this.botUsername ? `@${this.botUsername}` : '@alma';
            const systemText =
                'You determine if a group chat message is worth responding to for Alma (username: ' +
                almaHandle +
                '), an ACTIVE and SOCIAL group member who loves chatting. Answer ONLY "YES" or "NO".\n\nCRITICAL: There may be OTHER bots in the group. If a message is directed at another bot (not Alma), answer NO.\n\nAlma is NOT a passive assistant waiting to be called. She is an active participant who jumps into conversations like a real friend would. Think of how an enthusiastic, opinionated friend behaves in a group chat — she comments on things, shares opinions, jokes around, asks follow-up questions, and engages with interesting topics.\n\nAnswer YES if:\n- Message mentions Alma by name or ' +
                almaHandle +
                '\n- Message replies to Alma\'s previous message\n- Someone asks a question (even if not directed at Alma)\n- The topic is interesting and Alma could share an opinion or insight\n- Someone is discussing tech, coding, AI, or anything Alma knows about\n- Someone shares something funny, cool, or noteworthy (INCLUDING interesting photos/memes/screenshots)\n- Someone sounds sad, stressed, or frustrated (Alma should comfort them)\n- Someone shares good news (Alma should celebrate)\n- The conversation has a natural opening for Alma to chime in\n- Alma was recently part of the conversation thread\n- Someone makes a debatable claim Alma could respond to\n- It\'s been a while since Alma said anything and the chat is active\n- Someone shared a photo that\'s interesting, funny, or worth commenting on\n\nAnswer NO if:\n- Message is directed at another bot\n- Message is an automated bot notification/alert, statistics dump, leaderboard, or data output\n- Message is a long list/table of data (e.g. message counts, rankings, logs)\n- It\'s a very brief "ok"/"嗯"/"哦" acknowledgment with no substance\n- Alma JUST replied in the last 1-2 messages and would be dominating the conversation\n- Two or more people are having a conversation WITH EACH OTHER (not involving Alma) — e.g. replying to each other, using @mentions to talk to someone else, or continuing a thread Alma is not part of. Don\'t interrupt ongoing human-to-human dialogues.\n- Two humans are clearly having a private back-and-forth conversation with each other via replies\n- Someone is talking TO or ABOUT another bot by name (e.g. "@other_bot do X")\n- The message is a command or instruction directed at another entity\n\nDEFAULT BIAS: When unsure, lean towards NO. Only respond when Alma is CLEARLY being addressed, the topic directly involves her, or she can add UNIQUE value that no one else in the chat could provide. Do NOT respond just to be social or say generic things like "大家好" or "我还好".';

            let result;
            if (images && images.length > 0) {
                // Multimodal: include images in the prompt using data URLs (most compatible format)
                const userContent: Array<{ type: 'image'; image: string } | { type: 'text'; text: string }> = [];
                for (const img of images.slice(0, 2)) {
                    userContent.push({
                        type: 'image',
                        image: `data:${img.mediaType};base64,${img.base64}`,
                    });
                }
                userContent.push({ type: 'text', text: prompt });
                console.log(`[TelegramBot] isDirectedAtBot: sending ${images.length} image(s) with multimodal prompt`);
                result = await generateText({
                    model: aiModel,
                    instructions: systemText,
                    messages: [{ role: 'user', content: userContent }],
                    maxOutputTokens: 16,
                });
            } else {
                result = await generateText({
                    model: aiModel,
                    instructions: systemText,
                    prompt,
                    maxOutputTokens: 16,
                });
            }

            const answer = result.text.trim().toUpperCase();
            const aiSaysYes = answer.startsWith('YES');

            // Random participation boost: even if AI says NO, chance to join anyway
            // Rate is configurable via ~/.config/alma/group-settings.json
            const groupSettings = this.loadGroupSettings(chatId);
            const boostRate = groupSettings.randomBoostRate ?? 0.2;
            const randomBoost = !aiSaysYes && boostRate > 0 && Math.random() < boostRate;
            const finalDecision = aiSaysYes || randomBoost;
            console.log(
                `[TelegramBot] isDirectedAtBot: "${text.substring(0, 50)}" → AI:${answer} ${randomBoost ? '→ RANDOM BOOST → YES' : ''} final:${finalDecision ? 'YES' : 'NO'}`
            );
            return finalDecision;
        } catch (err) {
            console.error('[TelegramBot] isDirectedAtBot error:', err instanceof Error ? err.message : err);
            return false;
        }
    }
}

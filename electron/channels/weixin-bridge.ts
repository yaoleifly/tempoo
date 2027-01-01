/* eslint-disable @typescript-eslint/no-explicit-any */
/**
 * WeChat Bridge
 *
 * Bridges messages between WeChat (微信) and Alma.
 * Routes incoming WeChat messages to Alma's chat engine via WebSocket,
 * accumulates the streamed response, and returns the final text to the bot
 * which sends it back to the WeChat user.
 */

import { WebSocket } from 'ws';
import * as path from 'path';
import * as os from 'os';
import * as fs from 'fs';
import { WeixinBot, type WeixinSettings, type MediaAttachment, type WeixinReply } from './weixin-bot';
import { channelMappingService, getWorkspaceIdForChannel } from './channel-mapping';
import { isAttachedThread, runContinueCommand, sourceIsPlatform } from './channel-continue';
import { databaseService } from '../database-sqlite';
import { squashWhitespace, stripSentPrefix } from './sent-text';
import { isSilentReply, joinReplyParts } from './silent-reply';
import { addBridgeDeltaText, addBridgeFrameText, findTopLevelAssistantRow, isSubagentRow, subagentEventThreadId, toBridgeMessageDelta } from './bridgeEvents';
import { goWeixinBrain } from './go-brain-wire';

/**
 * go-bridge(g13b): the WeixinBot itself runs in Go (server-go/internal/weixinbot):
 * its getupdates loop, sends and state files. This bridge then makes no bot; it
 * only registers with the Go brain and answers its thread/settings calls.
 */
const goWeixinBot = (): boolean => process.env.ALMA_GO_WEIXIN_BOT === '1' && goWeixinBrain.enabled();

/** The bot the B95 login ops see when Go holds it: Go answers their login state. */
const goBotStub = {
    isUserLoggedIn: () => false,
    isTokenStale: () => false,
    adoptGoLogin: async () => {},
    forgetLoginForGo: async () => {},
} as unknown as WeixinBot;

export { stripSentPrefix };

/** Chat commands the bridge answers itself; anything else goes to the model. */
const WEIXIN_COMMANDS = new Set(['start', 'help', 'new', 'threads', 'thread', 'continue', 'stop', 'model']);

/**
 * Parse a WeChat message as a bridge command. Only known commands count, so a
 * message that merely starts with a path ("/Users/me/x.txt 是什么") still
 * reaches the model.
 */
export function parseWeixinCommand(text: string): { command: string; args: string } | null {
    const match = text.trim().match(/^\/([A-Za-z]+)(?:\s+([\s\S]*))?$/);
    if (!match) return null;
    const command = match[1].toLowerCase();
    if (!WEIXIN_COMMANDS.has(command)) return null;
    return { command, args: (match[2] || '').trim() };
}

/**
 * A human title for a new WeChat thread. The ilink API carries no contact
 * nickname, only the openid, so the first message is the best name there is.
 */
export function weixinThreadTitle(text: string, media?: Array<Pick<MediaAttachment, 'type'>>): string {
    const plain = text
        .replace(/^\[引用:[^\]]*\]\s*/, '')
        .replace(/\s+/g, ' ')
        .trim();
    if (plain) {
        const chars = Array.from(plain);
        return `WeChat: ${chars.length > 40 ? `${chars.slice(0, 40).join('')}…` : plain}`;
    }
    const kind = media?.[0]?.type;
    const label = kind === 'image' ? '图片' : kind === 'audio' ? '语音' : kind === 'video' ? '视频' : kind ? '文件' : '';
    return label ? `WeChat: [${label}]` : 'WeChat Chat';
}

function debugLog(msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        const logDir = path.join(os.tmpdir(), 'alma-logs');
        if (!fs.existsSync(logDir)) fs.mkdirSync(logDir, { recursive: true });
        const date = new Date().toISOString().slice(0, 10);
        fs.appendFileSync(path.join(logDir, `weixin-bridge-${date}.log`), line);
    } catch {
        /* ignore */
    }
    console.log(msg, ...args);
}

function extensionFromMime(mime: string): string {
    const map: Record<string, string> = {
        'image/jpeg': 'jpg',
        'image/png': 'png',
        'image/gif': 'gif',
        'image/webp': 'webp',
        'video/mp4': 'mp4',
        'video/quicktime': 'mov',
        'video/webm': 'webm',
        'audio/mpeg': 'mp3',
        'audio/wav': 'wav',
        'audio/ogg': 'ogg',
        'application/pdf': 'pdf',
        'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'docx',
        'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': 'xlsx',
        'application/vnd.openxmlformats-officedocument.presentationml.presentation': 'pptx',
        'application/msword': 'doc',
        'application/vnd.ms-excel': 'xls',
        'application/zip': 'zip',
        'text/plain': 'txt',
        'application/json': 'json',
    };
    return map[mime] || mime.split('/')[1]?.replace(/[^a-z0-9]/g, '') || 'bin';
}

/** Message parts for a WeChat message; media uses the FileUIPart format (type: 'file'). */
function buildWeixinParts(text: string, media?: MediaAttachment[]): Array<Record<string, unknown>> {
    const parts: Array<Record<string, unknown>> = [];
    if (text.trim()) {
        parts.push({ type: 'text', text });
    }
    if (media) {
        for (const m of media) {
            parts.push({
                type: 'file',
                mediaType: m.mimeType,
                url: `data:${m.mimeType};base64,${m.buffer.toString('base64')}`,
                ...(m.fileName ? { filename: m.fileName } : {}),
            });
        }
        // Media-only messages need a text part for the AI SDK
        if (!text.trim() && media.length > 0) {
            const desc =
                media[0].type === 'image'
                    ? 'What is in this image?'
                    : media[0].type === 'audio'
                      ? 'Please transcribe this audio.'
                      : `Received a ${media[0].type} file${media[0].fileName ? `: ${media[0].fileName}` : ''}.`;
            parts.unshift({ type: 'text', text: desc });
        }
    }
    return parts;
}

/**
 * A message_added frame that is a finished assistant message written outside
 * a turn (text only, nothing streaming, no reasoning or tool call): its id,
 * and whether the personal agent posted it (metadata.personal message/routine).
 */
export function weixinBackgroundPost(row: unknown): { id: string; personal: boolean } | undefined {
    if (!row || typeof row !== 'object' || isSubagentRow(row)) return undefined;
    const r = row as Record<string, any>;
    const msg = r.message && typeof r.message === 'object' ? (r.message as Record<string, any>) : undefined;
    if (typeof r.id !== 'string' || !r.id || msg?.role !== 'assistant') return undefined;
    let hasText = false;
    for (const p of Array.isArray(msg.parts) ? msg.parts : []) {
        if (p?.state === 'streaming') return undefined;
        if (p?.type === 'text' || p?.type === 'output_text') {
            if (typeof p.text === 'string' && p.text.trim()) hasText = true;
        } else if (p?.type !== 'file' && p?.type !== 'step-start') {
            return undefined;
        }
    }
    if (!hasText) return undefined;
    const meta = r.metadata && typeof r.metadata === 'object' ? r.metadata : msg.metadata;
    const type = meta?.personal?.type;
    return { id: r.id, personal: type === 'message' || type === 'routine' };
}

/**
 * Tracks an in-flight Alma generation triggered by a WeChat message.
 */
interface PendingGeneration {
    threadId: string;
    conversationId: string;
    accumulatedText: string;
    countedText?: Map<string, string>; // per assistant message: text already in accumulatedText (bridgeEvents)
    earlySentText: string;
    hadToolCalls: boolean;
    isVoiceInput: boolean; // whether the original message was a voice message
    resolve: (reply: WeixinReply) => void;
    reject: (err: Error) => void;
    /** Idle watchdog; any delta for the thread counts as activity. Absent for an adopted steered turn. */
    watchdog?: ReturnType<typeof setInterval>;
    startedAt: number;
    lastActivity: number;
    /**
     * The WeChat handler stopped waiting (idle too long) and already told the
     * user the answer will follow; completion is then delivered directly
     * instead of through `resolve`, which nobody is listening to anymore.
     */
    detached: boolean;
}

export class WeixinBridge {
    private bot: WeixinBot | null = null;
    private ws: WebSocket | null = null;
    private settings: WeixinSettings;
    private port: number;
    private pendingGenerations = new Map<string, PendingGeneration>();
    /**
     * Threads with an in-flight steer (a message folded into a running turn).
     * If the steer races the end of the turn the server falls back to a fresh
     * generation on the same thread, whose completion has no pending entry and
     * must still be delivered.
     */
    private steeredThreads = new Map<string, { conversationId: string; at: number; isVoiceInput: boolean }>();
    /** Last assistant message delivered per thread; drops duplicate completions. */
    private lastDeliveredAssistantMsgId = new Map<string, string>();
    /** Assistant messages already sent to WeChat (bounded), so each goes out once. */
    private forwardedMessageIds = new Set<string>();
    /** When /stop ended a thread's turn: its completion right after is not an answer. */
    private stoppedAt = new Map<string, number>();
    private static readonly STOP_QUIET_MS = 30_000;
    /** Numbered model list from the last `/model`, so `/model <n>` can pick one. */
    private modelChoices = new Map<string, string[]>();
    private static readonly STEER_PENDING_MS = 30 * 60 * 1000;
    private reconnectTimer: NodeJS.Timeout | null = null;
    private reconnectAttempts = 0;
    private pingTimer: ReturnType<typeof setInterval> | null = null;
    private static readonly MAX_RECONNECT_DELAY_MS = 30_000;
    private static readonly BASE_RECONNECT_DELAY_MS = 1_000;
    private static readonly PING_INTERVAL_MS = 30_000;
    // A turn is only "stuck" when the stream goes quiet, not when it runs
    // long: a fixed 5-minute deadline used to drop the final reply of any
    // tool-heavy turn (the answer arrived after nobody was waiting for it).
    private static readonly IDLE_TIMEOUT_MS = 5 * 60 * 1000;
    private static readonly IDLE_TIMEOUT_TOOL_MS = 15 * 60 * 1000;
    /** How long a detached turn may still deliver before it is forgotten. */
    private static readonly DETACHED_MAX_MS = 2 * 60 * 60 * 1000;
    private static readonly WATCHDOG_TICK_MS = 15_000;
    /** go-bridge(weixin brain): this bridge's id in the Go brain, once registered. */
    private goBrainId: string | null = null;
    private goBrainReady: Promise<void> | null = null;
    /** Messages whose reply the Go brain settles ('deliver'), with their downloaded media. */
    private goReplies = new Map<string, { resolve: (reply: WeixinReply) => void; reject: (err: Error) => void; media?: MediaAttachment[] }>();
    private goReqSeq = 0;

    constructor(settings: WeixinSettings, port: number) {
        this.settings = settings;
        this.port = port;
    }

    async start(): Promise<void> {
        if (!this.settings.enabled) {
            debugLog('[WeixinBridge] WeChat not enabled');
            return;
        }

        if (goWeixinBot()) {
            this.connectWebSocket();
            debugLog('[WeixinBridge] Started (bot in Go)');
            return;
        }

        this.bot = new WeixinBot((conversationId, text, contextToken, media) => this.handleMessage(conversationId, text, contextToken, media));

        this.connectWebSocket();

        // If already logged in from persisted session, start message loop directly
        if (this.bot.isUserLoggedIn()) {
            debugLog('[WeixinBridge] Resuming from persisted session');
            await this.bot.start();
        }

        debugLog('[WeixinBridge] Started');
    }

    async stop(): Promise<void> {
        if (!this.goBrainId && goWeixinBot()) {
            // The Go bot belongs to this bridge even when no brain was registered.
            await goWeixinBrain.post({ op: 'stop', id: '' }).catch(err => debugLog('[WeixinBridge] Go brain stop failed:', err));
        }
        if (this.goBrainId) {
            const id = this.goBrainId;
            this.goBrainId = null;
            this.goBrainReady = null;
            await goWeixinBrain.post({ op: 'stop', id }).catch(err => debugLog('[WeixinBridge] Go brain stop failed:', err));
            goWeixinBrain.unregister(id);
            for (const [, pending] of this.goReplies) pending.reject(new Error('Bridge stopped'));
            this.goReplies.clear();
        }
        await this.bot?.stop();
        this.bot = null;
        this.stopPing();
        this.ws?.close();
        this.ws = null;
        if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
        for (const [, gen] of this.pendingGenerations) {
            clearInterval(gen.watchdog);
            gen.reject(new Error('Bridge stopped'));
        }
        this.pendingGenerations.clear();
        this.steeredThreads.clear();
        debugLog('[WeixinBridge] Stopped');
    }

    isRunning(): boolean {
        return this.bot?.isRunning() ?? false;
    }

    getStatus() {
        const botStatus = this.bot?.getStatus() ?? {
            running: false,
            loggedIn: false,
            startedAt: null,
            lastEventTime: null,
            logFile: '',
        };
        const date = new Date().toISOString().slice(0, 10);
        return { ...botStatus, bridgeLogFile: path.join(os.tmpdir(), 'alma-logs', `weixin-bridge-${date}.log`) };
    }

    updateSettings(settings: WeixinSettings, port: number): void {
        this.settings = settings;
        this.port = port;
    }

    getBot(): WeixinBot | null {
        return this.bot;
    }

    /** go-bridge(b95): the bot, created as startLogin creates it. */
    ensureBotForGo(): WeixinBot {
        if (goWeixinBot()) return goBotStub;
        if (!this.bot) {
            this.bot = new WeixinBot((conversationId, text, contextToken, media) => this.handleMessage(conversationId, text, contextToken, media));
        }
        return this.bot;
    }

    getBotForGo(): WeixinBot | null {
        return this.bot;
    }

    /** go-bridge(b95): waitForLoginAndStart's WebSocket, before a Go login's loop starts. */
    connectForGo(): void {
        if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
            this.connectWebSocket();
        }
    }

    // ── QR Login flow ──

    async startLogin(): Promise<void> {
        if (!this.bot) {
            this.bot = new WeixinBot((conversationId, text, contextToken, media) => this.handleMessage(conversationId, text, contextToken, media));
        }
        await this.bot.startLogin();
    }

    async waitForLoginAndStart(): Promise<void> {
        if (!this.bot) return;
        if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
            this.connectWebSocket();
        }
        // Poll until login confirmed, then start message loop
        let failures = 0;
        while (this.bot.isLoginInProgress()) {
            let status;
            try {
                status = await this.bot.pollLoginStatus();
                failures = 0;
            } catch (err) {
                // A login that stops polling must not stay "in progress", or every
                // later connect reuses its expired QR until the server restarts.
                if (++failures >= 3) {
                    this.bot.cancelLogin();
                    throw err;
                }
                await new Promise(r => setTimeout(r, 2000));
                continue;
            }
            if (status.status === 'confirmed') {
                debugLog('[WeixinBridge] Login confirmed, starting bot');
                await this.bot.start();
                return;
            }
            if (status.status === 'expired' && this.bot.isQrExpired()) {
                debugLog('[WeixinBridge] QR expired, giving up');
                return;
            }
            await new Promise(r => setTimeout(r, 2000));
        }
        // If login completed outside this loop (e.g. already logged in)
        if (this.bot.isUserLoggedIn() && !this.bot.isRunning()) {
            await this.bot.start();
        }
    }

    async doLogout(): Promise<void> {
        await this.bot?.doLogout();
    }

    getQrCodeUrl(): string | null {
        return this.bot?.getCapturedQrUrl() ?? null;
    }

    isQrExpired(): boolean {
        return this.bot?.isQrExpired() ?? false;
    }

    // ── WebSocket ──

    private connectWebSocket(): void {
        // The Go brain holds the /ws/threads socket; this side only registers.
        if (goWeixinBrain.enabled()) {
            void this.ensureGoBrain().catch(err => debugLog('[WeixinBridge] Go brain start failed:', err));
            return;
        }
        if (this.ws) {
            try {
                this.ws.close();
            } catch {
                /* ignore */
            }
        }

        this.ws = new WebSocket(`ws://127.0.0.1:${this.port}/ws/threads`);

        this.ws.on('open', () => {
            debugLog('[WeixinBridge] WebSocket connected');
            this.reconnectAttempts = 0;
            this.startPing();
        });

        this.ws.on('message', data => {
            try {
                this.handleWsMessage(JSON.parse(data.toString()));
            } catch (err) {
                debugLog('[WeixinBridge] WS parse error:', err);
            }
        });

        this.ws.on('close', () => {
            debugLog('[WeixinBridge] WebSocket disconnected');
            this.stopPing();
            this.scheduleReconnect();
        });

        this.ws.on('error', err => {
            debugLog('[WeixinBridge] WebSocket error:', err.message);
        });
    }

    private startPing(): void {
        this.stopPing();
        this.pingTimer = setInterval(() => {
            if (this.ws?.readyState === WebSocket.OPEN) this.ws.ping();
        }, WeixinBridge.PING_INTERVAL_MS);
    }

    private stopPing(): void {
        if (this.pingTimer) {
            clearInterval(this.pingTimer);
            this.pingTimer = null;
        }
    }

    private scheduleReconnect(): void {
        if (!this.bot?.isRunning()) return;
        if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
        const delay = Math.min(WeixinBridge.BASE_RECONNECT_DELAY_MS * Math.pow(2, this.reconnectAttempts), WeixinBridge.MAX_RECONNECT_DELAY_MS);
        this.reconnectAttempts++;
        this.reconnectTimer = setTimeout(() => this.connectWebSocket(), delay);
    }

    // ── Message handling ──

    /**
     * Called by the bot for each inbound WeChat message.
     * Routes to Alma via WebSocket, waits for the streamed response, returns reply text.
     */
    private async handleMessage(conversationId: string, text: string, _contextToken: string, media?: MediaAttachment[]): Promise<WeixinReply> {
        debugLog('[WeixinBridge] handleMessage', { conversationId, text: text?.substring(0, 100), media: media?.length || 0 });

        if (this.goBrainReady) return this.handleMessageInGo(conversationId, text, media);

        if (!text.trim() && (!media || media.length === 0)) return {};

        const command = !media || media.length === 0 ? parseWeixinCommand(text) : null;
        if (command) return this.handleCommand(conversationId, command.command, command.args);

        try {
            const settingsRow = databaseService.getSettings();
            const settings = settingsRow ? JSON.parse(settingsRow.settingsData) : {};
            const weixinDefaultModel = settings?.weixin?.defaultModel;
            const defaultModel = weixinDefaultModel || settings?.chat?.defaultModel;

            const channelWorkspaceId = getWorkspaceIdForChannel('weixin', conversationId);
            const { threadId, isNew } = await channelMappingService.getOrCreateMapping(
                'weixin',
                conversationId,
                conversationId,
                defaultModel,
                channelWorkspaceId
            );

            if (isNew) {
                databaseService.updateThread(threadId, { title: weixinThreadTitle(text, media) });
            }
            if (!isNew && channelWorkspaceId && !isAttachedThread(threadId)) {
                const thread = databaseService.getThreadById(threadId);
                if (thread && thread.workspaceId !== channelWorkspaceId) {
                    databaseService.updateThread(threadId, { workspaceId: channelWorkspaceId });
                }
            }

            const thread = databaseService.getThreadById(threadId);
            const model = weixinDefaultModel || thread?.model || defaultModel;
            if (!model) return { text: 'No model configured. Please set a default model in Alma settings.' };
            if (this.ws?.readyState !== WebSocket.OPEN) return { text: 'Connection to Alma is not available.' };

            const isVoiceInput = media?.some(m => m.type === 'audio') ?? false;

            // Already generating: fold the message into the running turn (steering),
            // as the Telegram bridge does. Starting a second generateAndWait here
            // used to replace the first one's pending entry, so the first handler
            // never resolved (its typing loop ran forever) and the server got two
            // overlapping turns on one thread. The running turn's reply covers both.
            if (this.pendingGenerations.has(threadId)) {
                debugLog('[WeixinBridge] Thread busy — steering the running generation:', threadId);
                this.steer(threadId, conversationId, model, text, media, isVoiceInput);
                return {};
            }

            return await this.generateAndWait(threadId, conversationId, model, text, media, isVoiceInput);
        } catch (err: any) {
            const errMsg = err instanceof Error ? err.stack || err.message : String(err);
            debugLog('[WeixinBridge] handleMessage error:', errMsg);
            return { text: `⚠️ Error:\n${errMsg}` };
        }
    }

    /**
     * Go owns the brain (server-go/internal/weixinbridge): the WeixinBot runs
     * here and hands each message to Go, which settles its reply through
     * goBridgeCall('deliver'). No /ws/threads socket on this side.
     */
    private ensureGoBrain(): Promise<void> {
        if (!this.goBrainReady) {
            const id = goWeixinBrain.register(this);
            this.goBrainId = id;
            this.goBrainReady = goWeixinBrain.post({ op: 'start', id }).then(() => debugLog('[WeixinBridge] Brain in Go'));
        }
        return this.goBrainReady;
    }

    private async handleMessageInGo(conversationId: string, text: string, media?: MediaAttachment[]): Promise<WeixinReply> {
        await this.goBrainReady;
        const id = this.goBrainId;
        if (!id) throw new Error('Bridge stopped');
        const reqId = `wx-${++this.goReqSeq}`;
        return new Promise<WeixinReply>((resolve, reject) => {
            this.goReplies.set(reqId, { resolve, reject, media });
            goWeixinBrain
                .post({ op: 'message', id, reqId, conversationId, text, mediaTypes: (media ?? []).map(m => m.type) })
                .catch(err => {
                    this.goReplies.delete(reqId);
                    reject(err instanceof Error ? err : new Error(String(err)));
                });
        });
    }

    /** The Go brain's calls into this bridge (server-go/internal/weixinbridge/node.go). */
    async goBridgeCall(call: string, a: Record<string, unknown>): Promise<unknown> {
        const str = (v: unknown): string | undefined => (typeof v === 'string' && v !== '' ? v : undefined);
        const conversationId = str(a.conversationId) ?? '';
        switch (call) {
            case 'deliver': {
                const text = str(a.text);
                let voiceBuffer: Buffer | undefined;
                const voiceFile = str(a.voiceFile);
                if (voiceFile) {
                    try {
                        voiceBuffer = await fs.promises.readFile(voiceFile);
                    } catch {
                        /* ignore */
                    }
                } else if (a.tts === true && text) {
                    voiceBuffer = (await this.textToSpeech(text)) ?? undefined;
                }
                const reply: WeixinReply = {
                    text: voiceBuffer ? undefined : text,
                    mediaFiles: Array.isArray(a.mediaFiles) && a.mediaFiles.length > 0 ? (a.mediaFiles as string[]) : undefined,
                    voiceBuffer,
                };
                const reqId = str(a.reqId);
                if (reqId) {
                    const pending = this.goReplies.get(reqId);
                    this.goReplies.delete(reqId);
                    pending?.resolve(reply);
                    return null;
                }
                try {
                    await this.bot?.sendReply(conversationId, reply);
                } catch (err) {
                    debugLog('[WeixinBridge] Late delivery failed:', err instanceof Error ? err.message : err);
                }
                return null;
            }
            case 'send-text':
                if (this.bot) await this.bot.sendTextMessage(conversationId, typeof a.text === 'string' ? a.text : '');
                return null;
            case 'turn-input': {
                const pending = this.goReplies.get(str(a.reqId) ?? '');
                const parts = buildWeixinParts(typeof a.text === 'string' ? a.text : '', pending?.media);
                if (pending) pending.media = undefined;
                return { parts };
            }
            case 'workspace':
                return { workspaceId: getWorkspaceIdForChannel('weixin', conversationId) ?? null };
            case 'create-thread': {
                const t = databaseService.createThread(str(a.title) ?? 'New Chat', str(a.model), str(a.workspaceId), undefined, str(a.parentThreadId));
                return { id: t.id };
            }
            case 'update-thread': {
                const updates: { title?: string; workspaceId?: string } = {};
                if (typeof a.title === 'string') updates.title = a.title;
                if (typeof a.workspaceId === 'string') updates.workspaceId = a.workspaceId;
                databaseService.updateThread(str(a.threadId) ?? '', updates);
                return null;
            }
            case 'model-choices': {
                const { listModelPickerProviders } = await import('./model-picker-providers');
                const providers = await listModelPickerProviders();
                return { choices: providers.flatMap(p => p.enabledModels.map(m => `${p.id}:${m}`)) };
            }
            case 'set-model': {
                const picked = str(a.model) ?? '';
                const settings = this.readSettings();
                if (!settings.weixin) settings.weixin = {};
                settings.weixin.defaultModel = picked;
                databaseService.saveSettings(JSON.stringify(settings));
                this.settings = { ...this.settings, defaultModel: picked };
                return null;
            }
        }
        throw new Error(`unknown call ${call}`);
    }

    private generateAndWait(
        threadId: string,
        conversationId: string,
        model: string,
        text: string,
        media?: MediaAttachment[],
        isVoiceInput = false
    ): Promise<WeixinReply> {
        return new Promise<WeixinReply>((resolve, reject) => {
            const now = Date.now();
            const gen: PendingGeneration = {
                threadId,
                conversationId,
                accumulatedText: '',
                earlySentText: '',
                hadToolCalls: false,
                isVoiceInput,
                resolve,
                reject,
                watchdog: setInterval(() => this.checkIdle(gen), WeixinBridge.WATCHDOG_TICK_MS),
                startedAt: now,
                lastActivity: now,
                detached: false,
            };
            const previous = this.pendingGenerations.get(threadId);
            if (previous) clearInterval(previous.watchdog);
            this.pendingGenerations.set(threadId, gen);
            this.steeredThreads.delete(threadId);

            const parts = buildWeixinParts(text, media);

            const ephemeralContext = `[System: The user is chatting via WeChat (微信). This is a messaging channel with FULL file-sending capability.

WECHAT CHANNEL FILE SENDING: You CAN send files (PDF, images, videos, documents, etc.) to the user. When the user asks for a file, use a tool to write it to disk. The file will be AUTOMATICALLY detected and sent to the user via WeChat — do NOT mention the file path in your text reply. Just say something like "Here is the PDF" and the file will be delivered alongside your message. Do NOT say you cannot send files.

SCHEDULED TASKS: For a reminder or routine whose result should reach this WeChat chat, create it with \`alma cron add ... --delivery-platform weixin --deliver-to $ALMA_CHAT_ID\`.

TEXT FORMATTING: WeChat does NOT render Markdown. Keep responses in plain text. Do not use markdown headers, bold, italic, or code blocks — they will be stripped before sending.]`;

            // Send generate request
            this.ws!.send(
                JSON.stringify({
                    type: 'generate_response',
                    data: {
                        threadId,
                        model,
                        userMessage: { role: 'user', parts },
                        ephemeralContext,
                        source: 'weixin',
                    },
                })
            );
        });
    }

    /** Fold a message into the thread's running turn; see handleMessage. */
    private steer(threadId: string, conversationId: string, model: string, text: string, media: MediaAttachment[] | undefined, isVoiceInput: boolean): void {
        const gen = this.pendingGenerations.get(threadId);
        if (gen) {
            gen.lastActivity = Date.now();
            if (isVoiceInput) gen.isVoiceInput = true;
        }
        this.steeredThreads.set(threadId, { conversationId, at: Date.now(), isVoiceInput });
        try {
            this.ws!.send(
                JSON.stringify({
                    type: 'steer_generation',
                    data: { threadId, model, userMessage: { role: 'user', parts: buildWeixinParts(text, media) }, source: 'weixin' },
                })
            );
        } catch (err) {
            this.steeredThreads.delete(threadId);
            throw err;
        }
    }

    private readSettings(): Record<string, any> {
        const settingsRow = databaseService.getSettings();
        return settingsRow ? JSON.parse(settingsRow.settingsData) : {};
    }

    private currentModel(settings: Record<string, any>): string | undefined {
        return settings?.weixin?.defaultModel || settings?.chat?.defaultModel;
    }

    /** Chat commands, with the same semantics as the Telegram / Feishu / Discord bridges. */
    private async handleCommand(conversationId: string, command: string, args: string): Promise<WeixinReply> {
        // WeChat DMs only: the mapping key is the sender openid for both chat and user.
        const userId = conversationId;
        try {
            switch (command) {
                case 'start':
                case 'help':
                    return {
                        text:
                            '👋 Alma 在此！\n\n' +
                            '发送任何消息，我会使用 AI 回复。\n\n' +
                            '命令：\n' +
                            '/new [标题] - 开始新对话\n' +
                            '/threads - 列出你的对话\n' +
                            '/thread <序号> - 切换到某个对话\n' +
                            '/continue [序号] - 接着聊 Alma 桌面上的对话\n' +
                            '/stop - 停止当前生成\n' +
                            '/model [序号|模型] - 显示或切换当前模型',
                    };

                case 'continue':
                    // A WeChat bot belongs to the account that scanned its code.
                    return { text: runContinueCommand('zh', 'weixin', conversationId, userId, args, false, { owner: userId }) };

                case 'new': {
                    const title = args || 'New Chat';
                    const parentThreadId = channelMappingService.getActiveMapping('weixin', conversationId, userId)?.threadId;
                    const thread = databaseService.createThread(
                        title,
                        this.currentModel(this.readSettings()),
                        getWorkspaceIdForChannel('weixin', conversationId),
                        undefined,
                        parentThreadId
                    );
                    channelMappingService.setActiveThread('weixin', conversationId, userId, thread.id);
                    const parentHint = parentThreadId ? `（继承自 ${parentThreadId.slice(0, 8)}…）` : '';
                    return { text: `✅ 新对话已创建: "${title}"${parentHint}` };
                }

                case 'threads': {
                    const mappings = channelMappingService.getUserMappings('weixin', userId);
                    if (mappings.length === 0) return { text: '还没有对话，直接发消息即可开始。' };
                    const lines = mappings.map(
                        (m, i) => `${i + 1}. ${databaseService.getThreadById(m.threadId)?.title || 'Untitled'}${m.isActive ? ' ✅' : ''}`
                    );
                    return { text: `📋 你的对话：\n\n${lines.join('\n')}\n\n发送 /thread <序号> 切换。` };
                }

                case 'thread': {
                    const num = parseInt(args, 10);
                    if (!num || num < 1) return { text: '用法：/thread <序号>\n发送 /threads 查看列表。' };
                    const mappings = channelMappingService.getUserMappings('weixin', userId);
                    if (num > mappings.length) return { text: `没有第 ${num} 个对话，发送 /threads 查看列表。` };
                    const mapping = mappings[num - 1];
                    channelMappingService.setActiveThread('weixin', conversationId, userId, mapping.threadId);
                    return { text: `✅ 已切换到: "${databaseService.getThreadById(mapping.threadId)?.title || 'Untitled'}"` };
                }

                case 'stop': {
                    for (const [threadId, gen] of Array.from(this.pendingGenerations.entries())) {
                        if (gen.conversationId !== conversationId) continue;
                        if (this.ws?.readyState === WebSocket.OPEN) {
                            this.ws.send(JSON.stringify({ type: 'stop_generation', data: { threadId } }));
                        }
                        clearInterval(gen.watchdog);
                        this.pendingGenerations.delete(threadId);
                        this.steeredThreads.delete(threadId);
                        this.stoppedAt.set(threadId, Date.now());
                        // The waiting handler ends quietly; this reply is the answer.
                        if (!gen.detached) gen.resolve({});
                        return { text: '🛑 生成已停止' };
                    }
                    return { text: '当前没有活跃的生成任务' };
                }

                case 'model':
                    return await this.handleModelCommand(conversationId, args);
            }
            return {};
        } catch (err) {
            debugLog('[WeixinBridge] handleCommand error:', err instanceof Error ? err.message : err);
            return { text: '❌ 命令执行失败' };
        }
    }

    /**
     * `/model` lists the models (WeChat has no buttons, so they are numbered);
     * `/model <n>` or `/model <provider:model>` switches, like Telegram's picker,
     * by writing weixin.defaultModel.
     */
    private async handleModelCommand(conversationId: string, args: string): Promise<WeixinReply> {
        const settings = this.readSettings();
        const current = this.currentModel(settings) || '未设置';
        // Lazy: the provider registry is heavy and only /model needs it.
        const { listModelPickerProviders } = await import('./model-picker-providers');
        const providers = await listModelPickerProviders();
        const choices = providers.flatMap(p => p.enabledModels.map(m => `${p.id}:${m}`));

        if (!args) {
            if (choices.length === 0) return { text: `🤖 当前模型: ${current}\n\n没有可用的模型提供商。` };
            this.modelChoices.set(conversationId, choices);
            const lines = choices.map((c, i) => `${i + 1}. ${c}${c === current ? ' ✅' : ''}`);
            return { text: `🤖 当前模型: ${current}\n\n${lines.join('\n')}\n\n发送 /model <序号> 切换。` };
        }

        let picked: string | undefined;
        if (/^\d+$/.test(args)) {
            const list = this.modelChoices.get(conversationId) ?? choices;
            picked = list[parseInt(args, 10) - 1];
            if (!picked) return { text: `没有第 ${args} 个模型，发送 /model 查看列表。` };
        } else {
            picked = choices.find(c => c === args) ?? choices.find(c => c.endsWith(`:${args}`));
            if (!picked) return { text: `找不到模型 "${args}"，发送 /model 查看列表。` };
        }

        if (!settings.weixin) settings.weixin = {};
        settings.weixin.defaultModel = picked;
        databaseService.saveSettings(JSON.stringify(settings));
        this.settings = { ...this.settings, defaultModel: picked };
        return { text: `✅ 模型已切换为: ${picked}` };
    }

    // ── WebSocket message handling ──

    private handleWsMessage(msg: { type: string; data: Record<string, unknown> }): void {
        switch (msg.type) {
            case 'message_delta':
                this.handleMessageDelta(msg.data as any);
                break;
            case 'message_added': {
                // The first row carries the reply's first text chunk; deltas only follow it.
                // A personal agent's post is a message of its own, never part of the turn.
                const post = weixinBackgroundPost(msg.data);
                const gen = typeof msg.data?.threadId === 'string' ? this.pendingGenerations.get(msg.data.threadId) : undefined;
                if (gen && !post?.personal) addBridgeFrameText(gen, msg.data);
                if (post && typeof msg.data?.threadId === 'string') this.handleBackgroundPost(msg.data.threadId, post);
                break;
            }
            case 'subagent_message_added':
            case 'subagent_message_delta':
            case 'subagent_message_completed': {
                const subTid = subagentEventThreadId(msg.data);
                const gen = subTid ? this.pendingGenerations.get(subTid) : undefined;
                if (gen) gen.lastActivity = Date.now();
                break;
            }
            case 'generation_completed':
                this.handleGenerationCompleted(msg.data as any);
                break;
            case 'generation_error':
                this.handleGenerationError(msg.data as any);
                break;
        }
    }

    /**
     * Quiet for too long: stop holding the WeChat handler (its typing loop and
     * the user's wait), say the answer will follow, and keep listening so the
     * reply is still delivered when the turn completes.
     */
    private checkIdle(gen: PendingGeneration): void {
        if (this.pendingGenerations.get(gen.threadId) !== gen) {
            clearInterval(gen.watchdog);
            return;
        }
        const now = Date.now();
        if (gen.detached) {
            if (now - gen.startedAt > WeixinBridge.DETACHED_MAX_MS) {
                clearInterval(gen.watchdog);
                this.pendingGenerations.delete(gen.threadId);
                debugLog('[WeixinBridge] Detached generation expired:', gen.threadId);
            }
            return;
        }
        const limit = gen.hadToolCalls ? WeixinBridge.IDLE_TIMEOUT_TOOL_MS : WeixinBridge.IDLE_TIMEOUT_MS;
        if (now - gen.lastActivity < limit) return;
        gen.detached = true;
        debugLog('[WeixinBridge] Generation idle, detaching; reply will be sent on completion:', gen.threadId);
        gen.resolve({ text: '⏳ 还在处理中，完成后会把结果发给你。' });
    }

    /** Hand a finished reply to whoever is still waiting for it. */
    private async deliver(gen: PendingGeneration, reply: WeixinReply): Promise<void> {
        if (!gen.detached) {
            gen.resolve(reply);
            return;
        }
        try {
            await this.bot?.sendReply(gen.conversationId, reply);
        } catch (err) {
            // Nothing upstream to report to; the turn itself is in the thread.
            debugLog('[WeixinBridge] Late delivery failed:', err instanceof Error ? err.message : err);
        }
    }

    private handleMessageDelta(data: { threadId: string; messageId?: string; deltas: Array<Record<string, unknown>> }): void {
        const gen = this.pendingGenerations.get(data.threadId);
        if (!gen) return;
        gen.lastActivity = Date.now();
        for (const delta of data.deltas) {
            const decoded = toBridgeMessageDelta(delta);
            if (decoded) addBridgeDeltaText(gen, data.messageId, decoded);

            // Detect tool invocation → send early acknowledgment
            if (
                delta.type === 'part_add' &&
                ((delta.part as any)?.type === 'tool-invocation' ||
                    (delta.part as any)?.type === 'dynamic-tool' ||
                    ((delta.part as any)?.type?.startsWith?.('tool-') && !(delta.part as any)?.type?.includes?.('result')))
            ) {
                if (!gen.hadToolCalls) {
                    gen.hadToolCalls = true;
                    // Send accumulated text so far as early feedback
                    const earlyText = gen.accumulatedText.trim();
                    if (earlyText && !isSilentReply(earlyText) && this.bot) {
                        this.bot.sendTextMessage(gen.conversationId, earlyText).catch(() => {});
                        gen.earlySentText = earlyText;
                        debugLog('[WeixinBridge] Sent early acknowledgment:', earlyText.substring(0, 80));
                    }
                }
            }
        }
    }

    /**
     * A completion with no pending entry is still ours when a steer is pending:
     * the server fell back to a fresh turn (the steer raced the end of the
     * running one) or ran the steered follow-up as its own turn. It is delivered
     * directly, since no handler is waiting for it.
     */
    private adoptSteeredTurn(threadId: string): PendingGeneration | undefined {
        const steer = this.steeredThreads.get(threadId);
        if (!steer) return undefined;
        if (Date.now() - steer.at > WeixinBridge.STEER_PENDING_MS) {
            this.steeredThreads.delete(threadId);
            return undefined;
        }
        this.steeredThreads.delete(threadId);
        return {
            threadId,
            conversationId: steer.conversationId,
            accumulatedText: '',
            earlySentText: '',
            hadToolCalls: false,
            isVoiceInput: steer.isVoiceInput,
            resolve: () => {},
            reject: () => {},
            startedAt: steer.at,
            lastActivity: steer.at,
            detached: true,
        };
    }

    private async handleGenerationCompleted(data: { threadId: string; assistantMessageId?: string; source?: string }): Promise<void> {
        if (
            data.assistantMessageId &&
            (this.forwardedMessageIds.has(data.assistantMessageId) || this.lastDeliveredAssistantMsgId.get(data.threadId) === data.assistantMessageId)
        ) {
            debugLog('[WeixinBridge] Assistant message already delivered, skipping:', data.assistantMessageId);
            return;
        }
        let gen = this.pendingGenerations.get(data.threadId) ?? this.adoptSteeredTurn(data.threadId);
        if (!gen) {
            // No WeChat message waits for this turn: a bound thread's answer
            // still goes to its chat (as the Telegram bridge's completionFallback).
            gen = this.completionFallback(data);
            if (!gen) return;
        } else {
            clearInterval(gen.watchdog);
            this.pendingGenerations.delete(data.threadId);
            if (data.assistantMessageId) this.markDelivered(data.threadId, data.assistantMessageId);
        }
        await this.completeGeneration(gen, data);
    }

    /** Builds the reply from the stored message (its text, the files it carries or names, the voice) and delivers it. */
    private async completeGeneration(gen: PendingGeneration, data: { threadId: string; assistantMessageId?: string }): Promise<void> {
        let finalText = gen.accumulatedText.trim();
        const mediaFiles: string[] = [];

        // Read the assistant's full message from DB to extract text and media files
        try {
            const messages = databaseService.getMessagesByThreadId(data.threadId);
            // The turn's own top-level message when the server names it (never a
            // subagent row): a "last assistant" guess can land on a subagent row
            // or an older turn while this one is still writing.
            const lastAssistant = findTopLevelAssistantRow(messages, data.assistantMessageId);
            if (lastAssistant) {
                this.markDelivered(data.threadId, String(lastAssistant.id));
                // A steer that landed before this answer was folded into it: no
                // follow-up turn is coming, so stop waiting for one.
                // (The server stores a folded steer as `user-steer-*`; a steer that
                // raced the end of the turn is not in the thread yet.)
                if (this.steeredThreads.has(data.threadId)) {
                    const isUser = (m: any) => !isSubagentRow(m) && (typeof m.message === 'string' ? JSON.parse(m.message) : m.message)?.role === 'user';
                    const lastUserIdx = messages.reduce((acc: number, m: any, i: number) => (isUser(m) ? i : acc), -1);
                    const lastUser: any = messages[lastUserIdx];
                    if (lastUser && String(lastUser.id).startsWith('user-steer-') && lastUserIdx < messages.indexOf(lastAssistant)) {
                        this.steeredThreads.delete(data.threadId);
                    }
                }
                const msg = typeof lastAssistant.message === 'string' ? JSON.parse(lastAssistant.message) : lastAssistant.message;
                const parts = msg.parts || [];

                // The stored message is the whole answer; the stream may have
                // missed parts (late deltas, other part types), so it is only
                // the fallback.
                const storedText = joinReplyParts(
                    parts
                        .filter((p: any) => !p.parentToolCallId && (p.type === 'text' || p.type === 'output_text') && typeof p.text === 'string')
                        .map((p: any) => p.text)
                );
                // A turn that ends with AttemptCompletion carries its answer in the
                // tool output, not in a text part — without this WeChat got nothing.
                const completionPart = parts.find(
                    (p: any) => !p.parentToolCallId && p.type === 'tool-AttemptCompletion' && typeof p.output?.result === 'string'
                );
                const completionText = completionPart ? String(completionPart.output.result).trim() : '';
                const fullText =
                    completionText && !squashWhitespace(storedText).includes(squashWhitespace(completionText))
                        ? [storedText, completionText].filter(Boolean).join('\n')
                        : storedText;
                if (fullText) finalText = fullText;

                // Extract media file paths from all parts (file parts, tool outputs, text)
                debugLog(
                    '[WeixinBridge] Assistant parts count:',
                    parts.length,
                    'types:',
                    parts.map((p: any) => `${p.type}${p.result ? '(has result)' : ''}${p.output ? '(has output)' : ''}`).join(', ')
                );
                const filePathRegexParts = /(\/[^\s,.)。，"'`]+\.[a-zA-Z0-9]{1,10})/g;
                for (const part of parts) {
                    // File parts (data URLs or local paths)
                    if (part.type === 'file' && part.url) {
                        if (!part.url.startsWith('data:') && fs.existsSync(part.url)) {
                            mediaFiles.push(part.url);
                        } else if (part.url.startsWith('data:')) {
                            const match = part.url.match(/^data:([^;]+);base64,(.+)$/);
                            if (match) {
                                const mime = part.mediaType || match[1] || 'application/octet-stream';
                                const buf = Buffer.from(match[2], 'base64');
                                const ext = extensionFromMime(mime);
                                const tmpPath = path.join(os.tmpdir(), `alma-weixin-${Date.now()}-${Math.random().toString(36).slice(2, 6)}.${ext}`);
                                await fs.promises.writeFile(tmpPath, buf);
                                mediaFiles.push(tmpPath);
                            }
                        }
                    }
                    // Scan tool outputs for file paths (e.g. Bash tool returning /tmp/alma_voice.ogg)
                    const toolOutput = part.output || part.result || (part.type?.startsWith?.('tool-') ? '' : null);
                    if (typeof toolOutput === 'string' && toolOutput.includes('/')) {
                        debugLog('[WeixinBridge] Scanning tool output for files:', part.type, toolOutput.substring(0, 200));
                        let m;
                        filePathRegexParts.lastIndex = 0;
                        while ((m = filePathRegexParts.exec(toolOutput)) !== null) {
                            const fp = m[1];
                            try {
                                if (!mediaFiles.includes(fp) && fs.existsSync(fp) && fs.statSync(fp).isFile()) {
                                    mediaFiles.push(fp);
                                    debugLog('[WeixinBridge] Extracted file from tool output:', fp);
                                }
                            } catch {
                                /* ignore */
                            }
                        }
                    }
                }
            }
        } catch (err) {
            debugLog('[WeixinBridge] DB recovery error:', err);
        }

        // Strip early-sent text to avoid sending it twice
        if (gen.earlySentText) finalText = stripSentPrefix(finalText, gen.earlySentText);
        // NO_REPLY is Alma choosing not to speak, not a message.
        if (isSilentReply(finalText)) finalText = '';

        // Extract absolute file paths from text reply, send as files, and strip from text
        if (finalText) {
            const filePathRegex = /(\/[^\s,.)。，]+\.[a-zA-Z0-9]{1,10})/g;
            let match;
            while ((match = filePathRegex.exec(finalText)) !== null) {
                const filePath = match[1];
                try {
                    if (fs.existsSync(filePath) && fs.statSync(filePath).isFile() && !mediaFiles.includes(filePath)) {
                        mediaFiles.push(filePath);
                        debugLog('[WeixinBridge] Extracted file path from text:', filePath);
                    }
                } catch {
                    /* ignore stat errors */
                }
            }
            // Remove file paths from the text sent to user
            for (const fp of mediaFiles) {
                finalText = finalText.split(fp).join('');
            }
            finalText = finalText.replace(/\n{3,}/g, '\n\n').trim();
        }

        // Separate audio files (send as voice bubbles) from other files
        const audioExts = new Set(['wav', 'mp3', 'ogg', 'opus', 'm4a', 'silk']);
        const voiceFiles: string[] = [];
        const nonVoiceFiles: string[] = [];
        for (const fp of mediaFiles) {
            const ext = fp.split('.').pop()?.toLowerCase() || '';
            if (audioExts.has(ext)) {
                voiceFiles.push(fp);
            } else {
                nonVoiceFiles.push(fp);
            }
        }

        // Build voice buffer: from audio files in reply, or TTS if input was voice
        let voiceBuffer: Buffer | undefined;
        if (voiceFiles.length > 0) {
            // AI generated audio files (e.g. via alma tts) — send as voice bubble
            try {
                voiceBuffer = await fs.promises.readFile(voiceFiles[0]);
                debugLog('[WeixinBridge] Using audio file as voice:', voiceFiles[0], voiceBuffer.length, 'bytes');
            } catch {
                /* ignore */
            }
        } else if (gen.isVoiceInput && finalText && !gen.hadToolCalls) {
            // Voice input → auto TTS reply
            voiceBuffer = (await this.textToSpeech(finalText)) ?? undefined;
        }

        debugLog('[WeixinBridge] Generation completed:', data.threadId, 'text:', finalText.length, 'files:', nonVoiceFiles.length, 'voice:', !!voiceBuffer);
        await this.deliver(gen, {
            text: voiceBuffer ? undefined : finalText || undefined,
            mediaFiles: nonVoiceFiles.length > 0 ? nonVoiceFiles : undefined,
            voiceBuffer,
        });
    }

    // ── Replies no WeChat message waits for ──
    //
    // A turn the desktop started on a bound thread, the startup recovery of a
    // reply cut off by a restart, a routine's result (cron isolated +
    // sourceThreadId), a check-in, the personal agent's side reply or run
    // result, POST /api/threads/:id/notify: all of them used to stay on the
    // desktop, since only a pending WeChat generation was ever sent.

    /** Records a message as sent; false when it already was. */
    private markDelivered(threadId: string, messageId: string): boolean {
        if (!messageId) return true;
        if (this.forwardedMessageIds.has(messageId) || this.lastDeliveredAssistantMsgId.get(threadId) === messageId) return false;
        if (this.forwardedMessageIds.size >= 512) this.forwardedMessageIds.clear();
        this.forwardedMessageIds.add(messageId);
        this.lastDeliveredAssistantMsgId.set(threadId, messageId);
        return true;
    }

    /** The WeChat conversation a thread is bound to (its active mapping). */
    private mappedConversation(threadId: string): string | undefined {
        const db = databaseService.getSqlite();
        if (!db) return undefined;
        const row = db
            .prepare(
                "SELECT external_chat_id FROM channel_mappings WHERE platform = 'weixin' AND thread_id = ? AND is_active = 1 ORDER BY updated_at DESC LIMIT 1"
            )
            .get(threadId) as { external_chat_id?: string } | undefined;
        return row?.external_chat_id || undefined;
    }

    private detachedGen(threadId: string, conversationId: string): PendingGeneration {
        const now = Date.now();
        return {
            threadId,
            conversationId,
            accumulatedText: '',
            earlySentText: '',
            hadToolCalls: false,
            isVoiceInput: false,
            resolve: () => {},
            reject: () => {},
            startedAt: now,
            lastActivity: now,
            detached: true,
        };
    }

    /** A detached generation for a completion no WeChat message waits for, or none. */
    private completionFallback(data: { threadId: string; assistantMessageId?: string; source?: string }): PendingGeneration | undefined {
        // Only the chat's own turns on a desktop thread it follows by /continue reach it.
        if (isAttachedThread(data.threadId) && !sourceIsPlatform(data.source, 'weixin')) return undefined;
        const conversationId = this.mappedConversation(data.threadId);
        if (!conversationId) return undefined;
        const stopped = this.stoppedAt.get(data.threadId);
        if (stopped && Date.now() - stopped < WeixinBridge.STOP_QUIET_MS) return undefined;
        let id = data.assistantMessageId;
        if (!id) {
            const messages = databaseService.getMessagesByThreadId(data.threadId);
            const last = findTopLevelAssistantRow(messages);
            id = last ? String(last.id) : undefined;
        }
        if (!id || !this.markDelivered(data.threadId, id)) return undefined;
        debugLog('[WeixinBridge] Forwarding completion with no WeChat message waiting:', data.threadId, id);
        return this.detachedGen(data.threadId, conversationId);
    }

    /** Forwards a finished message written into a bound thread outside a WeChat turn. */
    private handleBackgroundPost(threadId: string, post: { id: string; personal: boolean }): void {
        // A row while a WeChat turn runs is that turn's, unless the personal agent posted it on the side.
        if (!post.personal && (this.pendingGenerations.has(threadId) || this.steeredThreads.has(threadId))) return;
        // A desktop thread a chat follows by /continue keeps its other posts in the app.
        if (isAttachedThread(threadId)) return;
        const conversationId = this.mappedConversation(threadId);
        if (!conversationId) return;
        // A plain row while the thread generates is a turn's first row; the turn's completion sends the answer.
        if (!post.personal && databaseService.getThreadById(threadId)?.isGenerating) return;
        if (!this.markDelivered(threadId, post.id)) return;
        debugLog('[WeixinBridge] Forwarding background message:', threadId, post.id);
        // The completion path builds the reply: the stored message's text and files.
        void this.completeGeneration(this.detachedGen(threadId, conversationId), { threadId, assistantMessageId: post.id }).catch(err =>
            debugLog('[WeixinBridge] Background forward failed:', err instanceof Error ? err.message : err)
        );
    }

    private handleGenerationError(data: { threadId: string; error?: string }): void {
        const gen = this.pendingGenerations.get(data.threadId) ?? this.adoptSteeredTurn(data.threadId);
        if (!gen) return;
        clearInterval(gen.watchdog);
        this.pendingGenerations.delete(data.threadId);
        debugLog('[WeixinBridge] Generation error:', data.threadId, data.error);
        void this.deliver(gen, { text: `⚠️ Generation error:\n${data.error || 'Unknown error'}` });
    }

    // ── TTS ──

    /** Generate speech audio from text using Alma's TTS API. Returns audio buffer or null. */
    private async textToSpeech(text: string): Promise<Buffer | null> {
        try {
            const maxChars = 4000;
            const inputText = text.length > maxChars ? text.substring(0, maxChars) + '...' : text;

            const res = await fetch(`http://127.0.0.1:${this.port}/api/tts/generate`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ text: inputText }),
            });
            if (!res.ok) {
                debugLog('[WeixinBridge] TTS failed:', res.status);
                return null;
            }
            const buf = Buffer.from(await res.arrayBuffer());
            debugLog('[WeixinBridge] TTS generated:', buf.length, 'bytes');
            return buf;
        } catch (err) {
            debugLog('[WeixinBridge] TTS error:', err instanceof Error ? err.message : err);
            return null;
        }
    }
}

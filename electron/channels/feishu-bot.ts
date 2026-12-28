/* eslint-disable @typescript-eslint/no-explicit-any */
/**
 * Feishu (飞书/Lark) Bot Adapter for Alma
 *
 * All transport goes through the official lark-cli (github.com/larksuite/cli):
 * - Events: `lark-cli event consume im.message.receive_v1` (NDJSON stream over
 *   the CLI's WebSocket event bus daemon — no public IP or webhook required)
 * - API calls: `lark-cli api ...` / `lark-cli im +...` (token management,
 *   refresh and Feishu-vs-Lark domain routing are handled by the CLI)
 *
 * Credentials are provisioned by scanning a single QR code (see
 * lark-cli-manager.ts); no app_id/app_secret is stored in Alma.
 * Feishu (CN) and Lark (international) run as independent bot instances,
 * each scoped to its own lark-cli profile.
 */

import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import { spawn, execFile, ChildProcess } from 'child_process';
import { promisify } from 'util';
import { senderTagName } from './memory-platform';
import { getLarkCliManager, type LarkCliManager, type FeishuBrand } from './lark-cli-manager';

const execFileAsync = promisify(execFile);

export interface FeishuSettings {
    enabled: boolean;
    /** Brand of the connected tenant: feishu (CN) or lark (international) */
    brand?: FeishuBrand;
    /** @deprecated Legacy manual credentials — connection now uses lark-cli QR flow */
    appId?: string;
    /** @deprecated Legacy manual credentials — connection now uses lark-cli QR flow */
    appSecret?: string;
    /** @deprecated Not needed in WebSocket mode */
    verificationToken?: string;
    /** @deprecated Not needed in WebSocket mode */
    encryptKey?: string;
    defaultModel?: string;
    /**
     * A group message that @s Alma is answered in a topic (话题) opened on
     * it, each its own Alma conversation, instead of a reply in the group's
     * stream (Discord: closedai777).
     */
    replyInThread?: boolean;
    /**
     * Only answer who is on the lists below: a direct message from a user in
     * allowedUserIds, a group message in a chat in allowedChatIds. Everything
     * else is dropped unread (Discord: closedai777).
     */
    allowlistOnly?: boolean;
    /** Users (open_id, ou_…) whose direct messages are answered under allowlistOnly. */
    allowedUserIds?: string[];
    /** Groups (chat_id, oc_…) whose messages are answered under allowlistOnly. */
    allowedChatIds?: string[];
    /**
     * Groups (chat_id, oc_…) where every message is answered, @ or not; the
     * rest still need the bot @-mentioned. The allowlist still decides who is
     * answered at all (Discord: immaculate_moose_46947).
     */
    noMentionChatIds?: string[];
}

/**
 * Whether a message may reach Alma under the brand's allowlist: always with
 * allowlistOnly off; with it on, a direct message only from a listed user and
 * a group message only in a listed group.
 */
export function feishuAllowlistAllows(
    s: Partial<FeishuSettings> | undefined,
    isGroup: boolean,
    chatId: string,
    userId: string
): boolean {
    if (s?.allowlistOnly !== true) return true;
    const list = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
    return isGroup ? list(s.allowedChatIds).includes(chatId) : list(s.allowedUserIds).includes(userId);
}

/** Whether a group answers every message without the bot being @-mentioned. */
export function feishuAnswersUnaddressed(s: Partial<FeishuSettings> | undefined, chatId: string): boolean {
    const l = s?.noMentionChatIds;
    return Array.isArray(l) && l.includes(chatId);
}

/** A message the allowlist turned away, shown in Settings to add its sender or group. */
export interface FeishuBlocked {
    kind: 'user' | 'group';
    /** open_id for a user, chat_id for a group */
    id: string;
    preview: string;
    at: number;
}

interface GroupMessage {
    from: string;
    text: string;
    isBot: boolean;
    timestamp: number;
    messageId?: string;
    username?: string;
    userId?: string;
}

function fileLog(logName: string, msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        const logDir = path.join(os.tmpdir(), 'alma-logs');
        if (!fs.existsSync(logDir)) fs.mkdirSync(logDir, { recursive: true });
        const date = new Date().toISOString().slice(0, 10);
        const logFile = path.join(logDir, `${logName}-${date}.log`);
        fs.appendFileSync(logFile, line);
    } catch {
        /* ignore */
    }
    console.log(msg, ...args);
}

/** Feishu answered and refused the request, so nothing was delivered. */
export class LarkApiRejectedError extends Error {}

/**
 * `unknown` covers a lark-cli timeout or an unreadable response: the message
 * may already be in the chat, so resending it would post a duplicate.
 */
export type FeishuSendOutcome = {
    messageId: string | null;
    delivery: 'sent' | 'failed' | 'unknown';
    /** The topic the reply landed in, when it was sent in one. */
    threadId?: string;
};

/**
 * The topic (话题 / thread) a group message belongs to: Feishu's `thread_id`,
 * set on every message of a topic (a topic group's posts, and replies made
 * "in thread" in a plain group). A quote reply in a plain group has
 * `root_id`/`parent_id` but no `thread_id`: it stays in the group's
 * conversation.
 */
export function feishuTopicId(message: { thread_id?: unknown } | null | undefined): string | undefined {
    const id = message?.thread_id;
    return typeof id === 'string' && id ? id : undefined;
}

/**
 * The channel-mapping key for a message: the user in a DM, the topic in a
 * group topic, and the group as a whole for its plain messages. Each topic
 * is its own Alma thread, so concurrent topics never share one context.
 */
export function feishuMappingUserId(isGroup: boolean, userId: string, topicId?: string): string {
    if (!isGroup) return userId;
    return topicId ? `group:topic:${topicId}` : 'group';
}

/**
 * The mapping key of a plain group message answered in a new topic
 * (`replyInThread`): its own conversation until the reply's topic id is
 * known, when the topic's key is bound to the same Alma thread.
 */
export function feishuNewTopicMappingUserId(messageId: string): string {
    return `group:msg:${messageId}`;
}

/** How a group message's text carries @所有人. */
const FEISHU_AT_ALL = '@_all';

export class FeishuBot {
    private readonly brand: FeishuBrand;
    private readonly manager: LarkCliManager;
    private readonly logName: string;
    private readonly stateFile: string;
    private readonly logTag: string;
    private botOpenId: string | null = null;
    private running = false;
    private startedAt: number | null = null;
    private lastEventTime: number | null = null;
    private consumerProcess: ChildProcess | null = null;
    private consumerRestartTimer: ReturnType<typeof setTimeout> | null = null;
    private consumerRestartDelayMs = 5_000;
    private healthCheckTimer: ReturnType<typeof setInterval> | null = null;
    private consecutiveHealthFailures = 0;
    private lastConnectivityProbeTime = 0;
    private static readonly HEALTH_CHECK_INTERVAL_MS = 60_000;
    private static readonly MAX_SILENCE_MS = 5 * 60 * 1000;
    // The connectivity probe is a real OpenAPI call that counts against the
    // Feishu tenant's monthly quota — while idle-but-healthy, probe sparingly.
    private static readonly IDLE_PROBE_INTERVAL_MS = 30 * 60 * 1000;
    private static readonly MAX_CONSUMER_RESTART_DELAY_MS = 60_000;
    private groupHistory: Map<string, GroupMessage[]> = new Map();
    private lastBotReplyTime: Map<string, number> = new Map();
    private skippedMessages: Map<string, GroupMessage[]> = new Map();
    private processedEvents: Set<string> = new Set(); // 去重
    private blocked: FeishuBlocked[] = [];
    private static readonly BLOCKED_MAX = 10;
    private allows?: (isGroup: boolean, chatId: string, userId: string) => boolean;
    private unaddressed?: (chatId: string) => boolean;
    private static readonly GROUP_HISTORY_MAX = 50;
    private static readonly GROUP_HISTORY_TTL_MS = 2 * 60 * 60 * 1000;
    private stateSaveTimer: ReturnType<typeof setTimeout> | null = null;

    private onMessage: (
        chatId: string,
        userId: string,
        text: string,
        username?: string,
        messageId?: string,
        imagePaths?: string[],
        isGroup?: boolean,
        replyToMessageId?: string,
        topicId?: string
    ) => void;
    private onCommand: (chatId: string, userId: string, command: string, args: string, isGroup?: boolean) => void;

    constructor(
        settings: FeishuSettings,
        opts: {
            onMessage: (
                chatId: string,
                userId: string,
                text: string,
                username?: string,
                messageId?: string,
                imagePaths?: string[],
                isGroup?: boolean,
                replyToMessageId?: string,
                topicId?: string
            ) => void;
            onCommand: (chatId: string, userId: string, command: string, args: string, isGroup?: boolean) => void;
            /** go-bridge(fs ledger): Go keeps groupHistory, lastBotReplyTime and <brand>-state.json (feishubridge/ledger.go). */
            goLedger?: (call: string, args: Record<string, unknown>) => Promise<unknown>;
            /** The allowlist, read when each message arrives (feishuAllowlistAllows over the current settings). */
            allows?: (isGroup: boolean, chatId: string, userId: string) => boolean;
            /** A group answered without an @ (feishuAnswersUnaddressed over the current settings). */
            unaddressed?: (chatId: string) => boolean;
        }
    ) {
        this.brand = settings.brand === 'lark' ? 'lark' : 'feishu';
        this.manager = getLarkCliManager(this.brand);
        this.logName = this.brand === 'lark' ? 'lark-bot' : 'feishu-bot';
        this.logTag = this.brand === 'lark' ? '[LarkBot]' : '[FeishuBot]';
        this.stateFile = path.join(os.homedir(), '.config', 'alma', 'groups', `${this.brand}-state.json`);
        this.onMessage = opts.onMessage;
        this.onCommand = opts.onCommand;
        this.goLedger = opts.goLedger;
        this.allows = opts.allows;
        this.unaddressed = opts.unaddressed;
        // go-bridge(fs ledger): Go loads and saves the state file itself.
        if (!this.goLedger) this.loadState();
    }

    /**
     * go-bridge(fs ledger): Go is the single owner of the group ledger
     * (groupHistory, lastBotReplyTime and their state file). Calls are
     * chained, so a read sees every write made before it.
     */
    private goLedger?: (call: string, args: Record<string, unknown>) => Promise<unknown>;
    private ledgerChain: Promise<unknown> = Promise.resolve();

    /** Settles once every ledger call made so far has (a message posted after it sees their writes). */
    ledgerFence(): Promise<void> {
        return this.ledgerChain.then(() => {});
    }

    private ledgerCall<T>(call: string, args: Record<string, unknown> = {}): Promise<T> {
        const goLedger = this.goLedger!;
        const next = this.ledgerChain.then(() => goLedger(call, args)).then(r => r as T);
        this.ledgerChain = next.catch(() => {});
        return next;
    }

    private ledgerWrite(call: string, args: Record<string, unknown>): void {
        this.ledgerCall(call, args).catch(err => this.log(`${this.logTag} group ledger ${call} failed:`, err instanceof Error ? err.message : err));
    }

    /** The ledger as Maps: this bot's own, or Go's (one chat's, when chatId is given). */
    private async ledgerView(chatId?: string): Promise<{ history: Map<string, GroupMessage[]>; lastReply: Map<string, number> }> {
        if (!this.goLedger) return { history: this.groupHistory, lastReply: this.lastBotReplyTime };
        try {
            const v = await this.ledgerCall<{ history?: Array<[string, GroupMessage[]]>; lastBotReply?: Array<[string, number]> } | null>(
                'view',
                chatId === undefined ? {} : { chatId }
            );
            return { history: new Map(v?.history ?? []), lastReply: new Map(v?.lastBotReply ?? []) };
        } catch (err) {
            this.log(`${this.logTag} group ledger view failed:`, err instanceof Error ? err.message : err);
            return { history: new Map(), lastReply: new Map() };
        }
    }

    private log = (msg: string, ...args: unknown[]) => fileLog(this.logName, msg, ...args);

    getBrand(): FeishuBrand {
        return this.brand;
    }

    // ── lark-cli helpers ──

    /** Run `lark-cli api METHOD PATH` as bot identity and return the response data. */
    private async api(
        method: string,
        apiPath: string,
        opts: { params?: any; data?: any; cwd?: string; output?: string; timeoutMs?: number } = {}
    ): Promise<any> {
        const args = ['api', method, apiPath, '--as', 'bot'];
        if (opts.params) args.push('--params', JSON.stringify(opts.params));
        if (opts.data) args.push('--data', JSON.stringify(opts.data));
        if (opts.output) args.push('--output', opts.output);
        const res = await this.manager.run(args, { cwd: opts.cwd, timeoutMs: opts.timeoutMs ?? 60_000 });
        if (opts.output) {
            if (res.code !== 0) throw new Error(`lark-cli api ${method} ${apiPath} failed: ${(res.stderr || res.stdout).slice(0, 300)}`);
            return null;
        }
        return this.parseApiResult(res.code, res.stdout, res.stderr, `api ${method} ${apiPath}`);
    }

    /** Run a lark-cli shortcut command (e.g. `im +messages-send ...`) and return the response data. */
    private async shortcut(args: string[], opts: { cwd?: string; timeoutMs?: number } = {}): Promise<any> {
        const res = await this.manager.run(args, { cwd: opts.cwd, timeoutMs: opts.timeoutMs ?? 120_000 });
        return this.parseApiResult(res.code, res.stdout, res.stderr, args.slice(0, 2).join(' '));
    }

    private parseApiResult(code: number, stdout: string, stderr: string, label: string): any {
        const parsed = this.manager.parseJson(stdout) ?? this.manager.parseJson(stderr);
        if (parsed && parsed.ok === false) {
            const msg = parsed.error?.message || JSON.stringify(parsed.error || parsed).slice(0, 300);
            throw new LarkApiRejectedError(`lark-cli ${label} failed: ${msg}`);
        }
        if (parsed && typeof parsed.code === 'number' && parsed.code !== 0) {
            throw new LarkApiRejectedError(`lark-cli ${label} API error ${parsed.code}: ${parsed.msg || ''}`);
        }
        if (code !== 0) {
            throw new Error(`lark-cli ${label} exited ${code}: ${(stderr || stdout).slice(0, 300)}`);
        }
        if (parsed && parsed.data !== undefined) return parsed.data;
        return parsed;
    }

    // ── Event Handler ──

    private async handleConsumeEvent(ev: any): Promise<void> {
        this.lastEventTime = Date.now();

        const messageId: string | undefined = ev.message_id || ev.id;
        if (!messageId) return;

        const eventId: string = ev.event_id || `${messageId}_${ev.timestamp || ''}`;
        if (this.processedEvents.has(eventId)) {
            this.log(`${this.logTag} Duplicate event ignored:`, eventId);
            return;
        }
        this.processedEvents.add(eventId);
        if (this.processedEvents.size > 1000) {
            const arr = Array.from(this.processedEvents);
            this.processedEvents = new Set(arr.slice(-500));
        }

        // The consume stream is flattened/lossy (no mentions, parent_id or raw
        // content) — fetch the full message for fidelity.
        let event: any | null = null;
        try {
            const data = await this.api('GET', `/open-apis/im/v1/messages/${messageId}`);
            const item = data?.items?.[0];
            if (item) {
                event = {
                    sender: {
                        sender_type: item.sender?.sender_type,
                        sender_id: { open_id: item.sender?.id || ev.sender_id || '' },
                    },
                    message: {
                        message_id: item.message_id || messageId,
                        chat_id: item.chat_id || ev.chat_id,
                        chat_type: ev.chat_type,
                        message_type: item.msg_type || ev.message_type,
                        content: item.body?.content ?? '',
                        mentions: (item.mentions || []).map((m: any) => ({
                            key: m.key,
                            id: { open_id: m.id },
                            name: m.name,
                        })),
                        parent_id: item.parent_id,
                        root_id: item.root_id,
                        thread_id: item.thread_id || ev.thread_id,
                    },
                };
            }
        } catch (err) {
            this.log(`${this.logTag} Failed to fetch full message, using flattened event:`, err instanceof Error ? err.message : err);
        }

        if (!event) {
            // Fallback: build a minimal event from the flattened payload
            event = {
                sender: { sender_type: 'user', sender_id: { open_id: ev.sender_id || '' } },
                message: {
                    message_id: messageId,
                    chat_id: ev.chat_id,
                    chat_type: ev.chat_type,
                    message_type: ev.message_type,
                    content: ev.content ?? '',
                    mentions: [],
                    thread_id: ev.thread_id,
                },
            };
        }

        await this.handleMessageEvent(event);
    }

    private async handleMessageEvent(event: any): Promise<void> {
        this.lastEventTime = Date.now();

        const sender = event.sender;
        const message = event.message;

        if (!sender || !message) return;

        this.log(
            `${this.logTag} Received message: type=${message.message_type}, chatType=${message.chat_type}, chatId=${message.chat_id}, content=${message.content?.substring(0, 200)}`
        );

        // 忽略机器人自己的消息
        if (sender.sender_type === 'app') return;

        const userId = sender.sender_id?.open_id || '';
        const chatId = message.chat_id;
        const chatType = message.chat_type; // 'p2p' | 'group'
        const messageId = message.message_id;
        const messageType = message.message_type;
        const isGroup = chatType === 'group';

        // The allowlist turns a message away before anything of it is
        // downloaded or kept in the group's history.
        if (this.allows && !this.allows(isGroup, chatId, userId)) {
            this.noteBlocked(isGroup ? 'group' : 'user', isGroup ? chatId : userId, message);
            this.log(`${this.logTag} Not on the allowlist, ignored: ${isGroup ? `group ${chatId}` : `user ${userId}`}`);
            return;
        }

        let text = '';
        const imagePaths: string[] = [];

        // 解析消息内容
        try {
            const content = JSON.parse(message.content || '{}');

            if (messageType === 'text') {
                text = content.text || '';
            } else if (messageType === 'image') {
                // 下载图片
                const imageKey = content.image_key;
                this.log(`${this.logTag} Image message received, image_key=${imageKey}`);
                if (imageKey) {
                    const localPath = await this.downloadImage(imageKey, messageId);
                    this.log(`${this.logTag} Image downloaded: ${localPath}`);
                    if (localPath) imagePaths.push(localPath);
                }
                text = '[图片]';
            } else if (messageType === 'file') {
                // 用户发来的文件：下载到本地，让 Alma 能用工具读取/分析
                const fileKey = content.file_key;
                const origName = content.file_name || 'file';
                this.log(`${this.logTag} File message received, file_key=${fileKey}, name=${origName}`);
                const extFromName = origName.includes('.') ? origName.split('.').pop()!.toLowerCase() : '';
                const ext = extFromName && /^[a-z0-9]{1,8}$/.test(extFromName) ? extFromName : 'bin';
                let localPath: string | null = null;
                if (fileKey) {
                    localPath = await this.downloadMessageResource(fileKey, messageId, 'file', ext);
                    this.log(`${this.logTag} File downloaded: ${localPath}`);
                }
                if (localPath) {
                    text = `[用户发来一个文件「${origName}」，已保存到本地: ${localPath}（可用工具读取/分析其内容）]`;
                } else {
                    text = `[文件: ${origName}]`;
                }
            } else if (messageType === 'audio') {
                // 语音消息：下载 opus 音频并转写
                const fileKey = content.file_key;
                this.log(`${this.logTag} Audio message received, file_key=${fileKey}, duration=${content.duration}`);
                let localPath: string | null = null;
                let transcript: string | null = null;
                if (fileKey) {
                    localPath = await this.downloadMessageResource(fileKey, messageId, 'file', 'opus');
                    if (localPath) {
                        transcript = await this.transcribeAudio(localPath);
                        this.log(`${this.logTag} Audio transcription: ${transcript ? transcript.slice(0, 100) : '(failed)'}`);
                    }
                }
                if (transcript) {
                    text = `[语音] ${transcript}`;
                } else if (localPath) {
                    text = `[用户发来一条语音消息，音频已保存到本地: ${localPath}（whisper 转写不可用，可用工具自行转写分析）]`;
                } else {
                    text = '[语音消息（音频下载失败）]';
                }
            } else if (messageType === 'post') {
                // 富文本消息，提取文本和图片
                const postContent = this.extractPostContent(content);
                text = postContent.text;
                for (const imgKey of postContent.imageKeys) {
                    this.log(`${this.logTag} Post image found, image_key=${imgKey}`);
                    const localPath = await this.downloadImage(imgKey, messageId);
                    this.log(`${this.logTag} Post image downloaded: ${localPath}`);
                    if (localPath) imagePaths.push(localPath);
                }
                if (!text && imagePaths.length > 0) text = '[图片]';
            } else {
                text = `[${messageType}]`;
            }
        } catch {
            text = message.content || '';
        }

        // 群聊：检查是否 @了机器人
        if (isGroup) {
            const mentions = message.mentions || [];
            const isMentioned = mentions.some((m: any) => m.id?.open_id === this.botOpenId || m.name === 'Alma');
            const isNameMentioned = text.toLowerCase().includes('alma');
            // @所有人 arrives as the bare "@_all" placeholder with no entry in
            // mentions; it addresses everyone in the group, the bot included.
            const isAllMentioned = text.includes(FEISHU_AT_ALL);

            // 去除 @mention 标记
            for (const mention of mentions) {
                text = text.replace(mention.key, '').trim();
            }
            if (isAllMentioned) text = text.split(FEISHU_AT_ALL).join('').trim();

            const senderName = mentions.find((m: any) => m.id?.open_id === userId)?.name || userId;

            // 记录群聊历史
            this.addToGroupHistory(chatId, senderName, text || '[media]', false, undefined, userId, messageId);

            if (!isMentioned && !isNameMentioned && !isAllMentioned && !this.unaddressed?.(chatId)) {
                // 未被 @ 且未提到名字，不响应 — track as skipped for heartbeat patrol
                if (!this.skippedMessages.has(chatId)) this.skippedMessages.set(chatId, []);
                const skippedList = this.skippedMessages.get(chatId)!;
                skippedList.push({ from: senderName, text: text || '[media]', isBot: false, timestamp: Date.now() });
                while (skippedList.length > 20) skippedList.shift();
                return;
            }

            // 添加发送者标识
            const userIdTag = ` [id:${userId}]`;
            const msgIdTag = ` [msg:${messageId}]`;
            text = `[From: ${senderTagName(senderName)}${userIdTag}${msgIdTag}] ${text}`;
        } else {
            text = `[msg:${messageId}] ${text}`;
        }

        // 处理命令
        if (text.startsWith('/') || text.startsWith('!')) {
            const cmdText = text.replace(/^\[.*?\]\s*/, '').trim(); // 移除前缀
            if (cmdText.startsWith('/') || cmdText.startsWith('!')) {
                const rest = cmdText.substring(1);
                const spaceIdx = rest.indexOf(' ');
                const command = spaceIdx > 0 ? rest.substring(0, spaceIdx) : rest;
                const args = spaceIdx > 0 ? rest.substring(spaceIdx + 1).trim() : '';
                this.onCommand(chatId, userId, command.toLowerCase(), args, isGroup);
                return;
            }
        }

        // Reply context: if the user is replying to a message, include the replied message id
        const replyToMessageId = message.parent_id || message.root_id;

        // If replying, try to include the quoted message content in the prompt
        if (replyToMessageId) {
            const history = (await this.ledgerView(chatId)).history.get(chatId) || [];
            const replied = history.find(m => m.messageId === replyToMessageId);
            if (replied?.text) {
                text = `${text}\n\n[Replying to ${replied.from}'s message: "${replied.text}"]`;
            }
        }

        this.onMessage(
            chatId,
            userId,
            text,
            undefined,
            messageId,
            imagePaths.length > 0 ? imagePaths : undefined,
            isGroup,
            replyToMessageId,
            isGroup ? feishuTopicId(message) : undefined
        );
    }

    private extractPostContent(content: any): { text: string; imageKeys: string[] } {
        // 富文本 post 格式: { title, content: [[{tag, text}, ...], ...] }
        const parts: string[] = [];
        const imageKeys: string[] = [];
        if (content.title) parts.push(content.title);
        if (Array.isArray(content.content)) {
            for (const line of content.content) {
                if (Array.isArray(line)) {
                    for (const item of line) {
                        if (item.tag === 'text' && item.text) parts.push(item.text);
                        else if (item.tag === 'at' && item.user_id === 'all') parts.push(FEISHU_AT_ALL);
                        else if (item.tag === 'at' && item.user_name) parts.push(`@${item.user_name}`);
                        else if (item.tag === 'a' && item.text) parts.push(item.text);
                        else if (item.tag === 'img' && item.image_key) imageKeys.push(item.image_key);
                    }
                }
            }
        }
        return { text: parts.join(' ').trim(), imageKeys };
    }

    // ── Media Download ──

    /** Download a message resource (image/file/audio) to the media dir via lark-cli. */
    private async downloadMessageResource(fileKey: string, messageId: string | undefined, type: 'image' | 'file', ext: string): Promise<string | null> {
        try {
            const mediaDir = path.join(os.homedir(), '.config', 'alma', 'groups', 'media');
            if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });
            const fileName = `${this.brand}_${Date.now()}_${fileKey}.${ext}`;
            const localPath = path.join(mediaDir, fileName);

            // For user-sent resources, use the message-resource download (relative
            // output path required by lark-cli — run with cwd = mediaDir)
            if (messageId) {
                try {
                    await this.shortcut(
                        [
                            'im',
                            '+messages-resources-download',
                            '--message-id',
                            messageId,
                            '--file-key',
                            fileKey,
                            '--type',
                            type,
                            '--output',
                            fileName,
                            '--as',
                            'bot',
                        ],
                        { cwd: mediaDir }
                    );
                    if (fs.existsSync(localPath)) return localPath;
                } catch (err) {
                    this.log(`${this.logTag} message-resource download failed:`, err instanceof Error ? err.message : err);
                }
            }

            if (type === 'image') {
                // Fallback: image API (only works for bot-uploaded images)
                await this.api('GET', `/open-apis/im/v1/images/${fileKey}`, { cwd: mediaDir, output: fileName });
                return fs.existsSync(localPath) ? localPath : null;
            }
            return null;
        } catch (err) {
            this.log(`${this.logTag} Resource download error:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    private async downloadImage(imageKey: string, messageId?: string): Promise<string | null> {
        return this.downloadMessageResource(imageKey, messageId, 'image', 'jpg');
    }

    // ── Voice Transcription ──

    /**
     * Transcribe an audio file: local whisper first (respects downloaded models
     * and the global whisper toggle), then OpenAI Whisper API as fallback.
     * Mirrors telegram-bot's voice transcription.
     */
    private async transcribeAudio(audioPath: string): Promise<string | null> {
        try {
            if (!fs.existsSync(audioPath)) return null;

            const { databaseService } = await import('../database-sqlite');
            const settingsRow = databaseService.getSettings();
            const settings = settingsRow
                ? (JSON.parse(settingsRow.settingsData) as { whisper?: { enabled?: boolean; model?: string; language?: string } })
                : {};
            // Note: deliberately NOT gated on settings.whisper.enabled — that toggle
            // governs desktop voice *input*. A channel voice message has no other
            // way to be understood; without inline transcription the agent falls
            // into a slow transcode-it-myself tool spiral.

            const cloud = await transcribeFeishuAudioCloud(audioPath, this.log);
            if (cloud) return cloud;

            // Local whisper
            try {
                const transcribed = await transcribeFeishuAudioLocal(audioPath, settings?.whisper?.model || 'base', settings?.whisper?.language || 'auto');
                if (transcribed) return transcribed;
            } catch (err) {
                this.log(`${this.logTag} Local STT failed, trying remote:`, err instanceof Error ? err.message : err);
            }

            // Remote fallback: OpenAI Whisper API
            const { databaseService: db } = await import('../database-sqlite');
            const providers = db.getAllProviders();
            let apiKey: string | null = null;
            for (const p of providers) {
                if (p.type === 'openai' && p.apiKey && p.apiKey !== 'dummy' && !p.baseURL) {
                    apiKey = p.apiKey;
                    break;
                }
            }
            if (!apiKey) return null;

            const { networkFetch } = await import('../network');
            const audioBytes = await fs.promises.readFile(audioPath);
            const formData = new FormData();
            formData.append('file', new Blob([audioBytes], { type: 'audio/ogg' }), 'voice.opus');
            formData.append('model', 'whisper-1');

            const resp = await networkFetch('https://api.openai.com/v1/audio/transcriptions', {
                method: 'POST',
                headers: { Authorization: `Bearer ${apiKey}` },
                body: formData,
            });
            if (!resp.ok) return null;
            const result = (await resp.json()) as { text?: string };
            return result.text?.trim() || null;
        } catch (err) {
            this.log(`${this.logTag} transcribeAudio error:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    // ── Send Methods ──

    // Feishu rejects text messages over ~150KB ("The length of the message
    // content reaches its limit") — split long replies into chunks.
    private static readonly MAX_TEXT_CHUNK_CHARS = 20_000;

    private splitTextForSend(text: string): string[] {
        const max = FeishuBot.MAX_TEXT_CHUNK_CHARS;
        if (text.length <= max) return [text];
        const chunks: string[] = [];
        let rest = text;
        while (rest.length > max) {
            // Prefer breaking at a newline near the limit so content stays readable
            let cut = rest.lastIndexOf('\n', max);
            if (cut < max * 0.5) cut = max;
            chunks.push(rest.slice(0, cut));
            rest = rest.slice(cut);
        }
        if (rest.trim().length > 0) chunks.push(rest);
        return chunks;
    }

    async sendMessage(chatId: string, text: string, replyToMessageId?: string, inTopic?: boolean): Promise<string | null> {
        return (await this.sendMessageWithOutcome(chatId, text, replyToMessageId, inTopic)).messageId;
    }

    /**
     * One chunk as a post of one md element, which Feishu / Lark render (code
     * blocks, bold, lists, links): sent as text, a reply's Markdown showed
     * its raw marks (Discord: closedai777). Text when it is too big for a
     * post (30 KB) or the post is refused.
     */
    private async sendChunk(chatId: string, replyTo: string | undefined, chunk: string, inThread?: boolean): Promise<any> {
        const send = (msgType: string, content: string) =>
            replyTo
                ? this.api('POST', `/open-apis/im/v1/messages/${replyTo}/reply`, {
                      data: { msg_type: msgType, content, ...(inThread ? { reply_in_thread: true } : {}) },
                  })
                : this.api('POST', '/open-apis/im/v1/messages', {
                      params: { receive_id_type: 'chat_id' },
                      data: { receive_id: chatId, msg_type: msgType, content },
                  });
        const md = feishuMarkdownPost(chunk);
        if (md) {
            try {
                return await send('post', md);
            } catch (err) {
                if (!(err instanceof LarkApiRejectedError)) throw err;
                this.log(`${this.logTag} sendMessage: post refused, sent as text:`, err.message);
            }
        }
        return send('text', JSON.stringify({ text: chunk }));
    }

    /**
     * `inTopic`: the reply belongs to a topic (thread), so every chunk is sent
     * as a reply to `replyToMessageId` in its thread — a plain message would
     * land in the group's main stream, or open a new topic in a topic group;
     * to a plain group message, it opens a topic on it.
     */
    async sendMessageWithOutcome(chatId: string, text: string, replyToMessageId?: string, inTopic?: boolean): Promise<FeishuSendOutcome> {
        const chunks = this.splitTextForSend(text);
        let sentMessageId: string | null = null;
        let threadId: string | undefined;
        let sentChunks = 0;
        try {
            for (let i = 0; i < chunks.length; i++) {
                let data: any;
                // Only the first chunk is sent as a reply; the rest follow as plain
                // messages, except in a topic, where they all stay in it.
                data = await this.sendChunk(chatId, replyToMessageId && (i === 0 || inTopic) ? replyToMessageId : undefined, chunks[i], inTopic);
                sentChunks++;
                sentMessageId = data?.message_id || sentMessageId;
                threadId = feishuTopicId(data) || threadId;
            }
        } catch (err) {
            this.log(`${this.logTag} sendMessage error:`, err instanceof Error ? err.message : err);
            const failed = sentChunks === 0 && err instanceof LarkApiRejectedError;
            return { messageId: sentMessageId, delivery: failed ? 'failed' : 'unknown', threadId };
        }

        try {
            this.recordGoReply(chatId, text, sentMessageId);
        } catch (err) {
            this.log(`${this.logTag} sendMessage bookkeeping error:`, err instanceof Error ? err.message : err);
        }
        return { messageId: sentMessageId, delivery: 'sent', threadId };
    }

    /** go-bridge(b95): sendMessageWithOutcome's bookkeeping for a send the Go server made. */
    recordGoReply(chatId: string, text: string, messageId: string | null): void {
        if (this.goLedger) return this.ledgerWrite('reply', { chatId, text: text.substring(0, 200), messageId: messageId || undefined });
        this.addToGroupHistory(chatId, 'Alma', text.substring(0, 200), true, undefined, undefined, messageId || undefined);
        this.lastBotReplyTime.set(chatId, Date.now());
        this.saveState();
    }

    /** go-bridge(b95): the lark-cli profile the bot's own commands run under. */
    getProfileArgs(): string[] {
        return this.manager.profileArgs();
    }

    /**
     * lark-cli's send of a local image or file (`flag` --image/--file), as a
     * reply to `replyToMessageId` when given: a topic's attachments must be
     * replies to a message in it, or they land in the group (opening a new
     * topic in a topic group); `inTopic` keeps it in the thread. Paths are
     * cwd-relative, so it runs in the file's directory.
     */
    private sendMedia(chatId: string, filePath: string, flag: '--image' | '--file', replyToMessageId?: string, inTopic?: boolean): Promise<any> {
        const target = replyToMessageId
            ? ['+messages-reply', '--message-id', replyToMessageId, ...(inTopic ? ['--reply-in-thread'] : [])]
            : ['+messages-send', '--chat-id', chatId];
        return this.shortcut(['im', ...target, flag, path.basename(filePath), '--as', 'bot'], { cwd: path.dirname(filePath) });
    }

    async sendPhoto(chatId: string, filePath: string, caption?: string, replyToMessageId?: string, inTopic?: boolean): Promise<string | null> {
        try {
            const data = await this.sendMedia(chatId, filePath, '--image', replyToMessageId, inTopic);

            // 如果有 caption，额外发送文字消息
            if (caption) {
                await this.sendMessage(chatId, caption, replyToMessageId, inTopic);
            }

            this.addToGroupHistory(chatId, 'Alma', caption || '[photo]', true);
            return data?.message_id || null;
        } catch (err) {
            this.log(`${this.logTag} sendPhoto error:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    async sendFile(chatId: string, filePath: string, caption?: string, replyToMessageId?: string, inTopic?: boolean): Promise<string | null> {
        const fileName = path.basename(filePath);
        try {
            const data = await this.sendMedia(chatId, filePath, '--file', replyToMessageId, inTopic);

            if (caption) {
                await this.sendMessage(chatId, caption, replyToMessageId, inTopic);
            }

            this.addToGroupHistory(chatId, 'Alma', caption || `[file: ${fileName}]`, true);
            this.log(`${this.logTag} File sent: ${fileName}`);
            return data?.message_id || null;
        } catch (err) {
            this.log(`${this.logTag} sendFile error:`, err instanceof Error ? err.message : err);
            // Fallback to text message with filename
            return this.sendMessage(chatId, caption ? `${caption}\n📎 ${fileName}` : `📎 ${fileName}`, replyToMessageId, inTopic);
        }
    }

    async setReaction(messageId: string, emojiType: string): Promise<boolean> {
        return (await this.addReaction(messageId, emojiType)) !== null;
    }

    /** Add an emoji reaction to a message; returns the reaction_id (needed for removal). */
    async addReaction(messageId: string, emojiType: string): Promise<string | null> {
        try {
            const data = await this.api('POST', `/open-apis/im/v1/messages/${messageId}/reactions`, {
                data: { reaction_type: { emoji_type: emojiType } },
            });
            return data?.reaction_id || null;
        } catch (err) {
            this.log(`${this.logTag} addReaction error:`, err instanceof Error ? err.message : err);
            return null;
        }
    }

    async removeReaction(messageId: string, reactionId: string): Promise<void> {
        try {
            await this.api('DELETE', `/open-apis/im/v1/messages/${messageId}/reactions/${reactionId}`);
        } catch (err) {
            this.log(`${this.logTag} removeReaction error:`, err instanceof Error ? err.message : err);
        }
    }

    // ── Group History ──

    addToGroupHistory(chatId: string, senderName: string, text: string, isBot: boolean, username?: string, userId?: string, messageId?: string): void {
        if (this.goLedger) {
            this.ledgerWrite('add', { chatId, from: senderName, text: text.substring(0, 500), isBot, messageId, username, userId });
            return;
        }
        const history = this.groupHistory.get(chatId) || [];
        history.push({
            from: senderName,
            text: text.substring(0, 500),
            isBot,
            timestamp: Date.now(),
            messageId,
            username,
            userId,
        });

        const now = Date.now();
        const filtered = history.filter(m => now - m.timestamp < FeishuBot.GROUP_HISTORY_TTL_MS).slice(-FeishuBot.GROUP_HISTORY_MAX);
        this.groupHistory.set(chatId, filtered);
        this.saveState();
    }

    async getRecentGroupMessages(chatId: string, limit = 20): Promise<GroupMessage[]> {
        const history = (await this.ledgerView(chatId)).history.get(chatId) || [];
        return history.slice(-limit);
    }

    async getGroupChatStatus(): Promise<
        Array<{
            chatId: string;
            platform: FeishuBrand;
            skippedCount: number;
            recentMessages: GroupMessage[];
            lastBotReply: number | null;
            minutesSinceLastBotReply: number | null;
            minutesSinceLastMessage: number | null;
        }>
    > {
        const { history: groupHistory, lastReply: lastBotReplyTime } = await this.ledgerView();
        const now = Date.now();
        const result: Array<{
            chatId: string;
            platform: FeishuBrand;
            skippedCount: number;
            recentMessages: GroupMessage[];
            lastBotReply: number | null;
            minutesSinceLastBotReply: number | null;
            minutesSinceLastMessage: number | null;
        }> = [];

        const allChatIds = new Set([...Array.from(groupHistory.keys()), ...Array.from(this.skippedMessages.keys())]);

        for (const channelId of Array.from(allChatIds)) {
            const history = groupHistory.get(channelId) || [];
            const skipped = this.skippedMessages.get(channelId) || [];
            const lastBotReply = lastBotReplyTime.get(channelId) || null;
            const lastMsg = history.length > 0 ? history[history.length - 1].timestamp : null;

            result.push({
                chatId: channelId,
                platform: this.brand,
                skippedCount: skipped.length,
                recentMessages: history.slice(-10),
                lastBotReply,
                minutesSinceLastBotReply: lastBotReply ? Math.floor((now - lastBotReply) / 60000) : null,
                minutesSinceLastMessage: lastMsg ? Math.floor((now - lastMsg) / 60000) : null,
            });
        }
        return result;
    }

    clearSkippedMessages(chatId: string): void {
        this.skippedMessages.delete(chatId);
    }

    // ── State Persistence ──

    private loadState(): void {
        try {
            if (!fs.existsSync(this.stateFile)) return;
            const raw = JSON.parse(fs.readFileSync(this.stateFile, 'utf-8'));
            const now = Date.now();

            if (raw.lastBotReplyTime) {
                for (const [k, v] of Object.entries(raw.lastBotReplyTime)) {
                    this.lastBotReplyTime.set(k, v as number);
                }
            }

            if (raw.groupHistory) {
                for (const [k, msgs] of Object.entries(raw.groupHistory)) {
                    const valid = (msgs as GroupMessage[]).filter(m => now - m.timestamp < FeishuBot.GROUP_HISTORY_TTL_MS);
                    if (valid.length > 0) {
                        this.groupHistory.set(k, valid);
                    }
                }
            }
            this.log(`${this.logTag} Loaded state: ${this.lastBotReplyTime.size} reply times, ${this.groupHistory.size} histories`);
        } catch (err) {
            this.log(`${this.logTag} Failed to load state:`, err);
        }
    }

    private saveState(): void {
        if (this.stateSaveTimer) clearTimeout(this.stateSaveTimer);
        this.stateSaveTimer = setTimeout(() => {
            try {
                const dir = path.dirname(this.stateFile);
                if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });

                const state = {
                    lastBotReplyTime: Object.fromEntries(this.lastBotReplyTime),
                    groupHistory: Object.fromEntries(Array.from(this.groupHistory.entries()).map(([k, v]) => [k, v.slice(-30)])),
                    savedAt: new Date().toISOString(),
                };
                fs.writeFileSync(this.stateFile, JSON.stringify(state, null, 2));
            } catch (err) {
                this.log(`${this.logTag} Failed to save state:`, err);
            }
        }, 2000);
    }

    // ── Event Consumer (lark-cli event bus) ──

    private startEventConsumer(): void {
        if (!this.running) return;
        const cli = this.manager.findCli();
        if (!cli) {
            this.log(`${this.logTag} lark-cli not found, cannot consume events`);
            return;
        }

        void this.stopEventConsumer();

        const child = spawn(cli, [...this.manager.profileArgs(), 'event', 'consume', 'im.message.receive_v1', '--as', 'bot', '--quiet'], {
            env: (() => {
                const env = { ...process.env };
                delete env.OPENCLAW_HOME;
                delete env.HERMES_HOME;
                return env;
            })(),
            stdio: ['pipe', 'pipe', 'pipe'],
        });
        this.consumerProcess = child;

        let lineBuffer = '';
        child.stdout?.on('data', (d: Buffer) => {
            lineBuffer += d.toString();
            let idx: number;
            while ((idx = lineBuffer.indexOf('\n')) >= 0) {
                const line = lineBuffer.slice(0, idx).trim();
                lineBuffer = lineBuffer.slice(idx + 1);
                if (!line) continue;
                try {
                    const ev = JSON.parse(line);
                    // Healthy stream — reset restart backoff
                    this.consumerRestartDelayMs = 5_000;
                    this.handleConsumeEvent(ev).catch(err => this.log(`${this.logTag} Event handling error:`, err instanceof Error ? err.message : err));
                } catch {
                    this.log(`${this.logTag} Non-JSON consumer line:`, line.slice(0, 200));
                }
            }
        });
        child.stderr?.on('data', (d: Buffer) => {
            const msg = d.toString().trim();
            if (msg) this.log(`${this.logTag} consumer stderr:`, msg.slice(0, 500));
        });

        child.on('error', err => {
            this.log(`${this.logTag} consumer spawn error:`, err.message);
            this.scheduleConsumerRestart();
        });
        child.on('exit', code => {
            if (this.consumerProcess === child) this.consumerProcess = null;
            this.log(`${this.logTag} Event consumer exited with code ${code}`);
            this.scheduleConsumerRestart();
        });

        this.log(`${this.logTag} Event consumer started (im.message.receive_v1)`);
    }

    private scheduleConsumerRestart(): void {
        if (!this.running) return;
        if (this.consumerRestartTimer) return;
        const delay = this.consumerRestartDelayMs;
        this.consumerRestartDelayMs = Math.min(this.consumerRestartDelayMs * 2, FeishuBot.MAX_CONSUMER_RESTART_DELAY_MS);
        this.log(`${this.logTag} Restarting event consumer in ${delay}ms`);
        this.consumerRestartTimer = setTimeout(() => {
            this.consumerRestartTimer = null;
            this.startEventConsumer();
        }, delay);
    }

    /** Kills the consumer child; resolves once it has exited (at most ~3.5s). */
    private stopEventConsumer(): Promise<void> {
        if (this.consumerRestartTimer) {
            clearTimeout(this.consumerRestartTimer);
            this.consumerRestartTimer = null;
        }
        if (this.consumerProcess) {
            const proc = this.consumerProcess;
            this.consumerProcess = null;
            // Detach handlers first so a lingering process can't keep feeding
            // events into this bot (a leaked consumer means duplicate replies)
            try {
                proc.stdout?.removeAllListeners();
                proc.stderr?.removeAllListeners();
                proc.removeAllListeners();
            } catch {
                /* ignore */
            }
            try {
                proc.kill('SIGTERM');
            } catch {
                /* ignore */
            }
            // Escalate to SIGKILL if it ignores SIGTERM
            const killTimer = setTimeout(() => {
                try {
                    if (proc.exitCode === null) proc.kill('SIGKILL');
                } catch {
                    /* ignore */
                }
            }, 3000);
            killTimer.unref?.();
            return new Promise<void>(resolve => {
                const giveUp = setTimeout(resolve, 3500);
                giveUp.unref?.();
                proc.on('exit', () => {
                    clearTimeout(killTimer);
                    clearTimeout(giveUp);
                    resolve();
                });
                if (proc.exitCode !== null || proc.signalCode !== null) resolve();
            });
        }
        return Promise.resolve();
    }

    // ── Health Check ──

    private startHealthCheck(): void {
        if (this.healthCheckTimer) clearInterval(this.healthCheckTimer);
        this.consecutiveHealthFailures = 0;

        this.healthCheckTimer = setInterval(async () => {
            if (!this.running) return;

            // Consumer process died and restart loop stalled? Kick it.
            if (!this.consumerProcess && !this.consumerRestartTimer) {
                this.log(`${this.logTag} Event consumer not running, restarting...`);
                this.startEventConsumer();
                return;
            }

            const now = Date.now();
            const silenceMs = this.lastEventTime ? now - this.lastEventTime : now - (this.startedAt || now);

            // If we've received events recently, connection is alive
            if (silenceMs < FeishuBot.MAX_SILENCE_MS) {
                this.consecutiveHealthFailures = 0;
                return;
            }

            // Long silence — verify connectivity with a lightweight API call.
            // An idle bot sits in "long silence" forever (a passed probe doesn't
            // reset the silence clock), so gate the probe on its own interval or
            // it burns ~1440 quota'd API calls/day. Once a probe fails, retry
            // every tick so the 3-strikes consumer restart still lands in ~3 min.
            if (this.consecutiveHealthFailures === 0 && now - this.lastConnectivityProbeTime < FeishuBot.IDLE_PROBE_INTERVAL_MS) {
                return;
            }
            this.lastConnectivityProbeTime = now;
            this.log(`${this.logTag} No events for ${Math.round(silenceMs / 1000)}s, checking connectivity...`);
            try {
                const data = await this.api('GET', '/open-apis/bot/v3/info', { timeoutMs: 20_000 });
                if (data?.bot || data) {
                    this.consecutiveHealthFailures = 0;
                    this.log(`${this.logTag} Health check passed (API reachable, connection likely idle)`);
                    return;
                }
                this.consecutiveHealthFailures++;
            } catch (err) {
                this.consecutiveHealthFailures++;
                this.log(`${this.logTag} Health check failed: ${err instanceof Error ? err.message : err}, failures=${this.consecutiveHealthFailures}`);
            }

            // After 3 consecutive failures, restart the event consumer
            if (this.consecutiveHealthFailures >= 3) {
                this.log(`${this.logTag} 3 consecutive health check failures, restarting event consumer...`);
                this.consecutiveHealthFailures = 0;
                this.startEventConsumer();
            }
        }, FeishuBot.HEALTH_CHECK_INTERVAL_MS);
    }

    // ── Lifecycle ──

    async start(): Promise<void> {
        if (this.running && this.consumerProcess) return;
        this.running = true;
        this.startedAt = Date.now();

        // 获取机器人自身信息（也验证 lark-cli 连接是否就绪）
        try {
            const data = await this.api('GET', '/open-apis/bot/v3/info', { timeoutMs: 30_000 });
            const bot = data?.bot || data;
            if (bot?.open_id) {
                this.botOpenId = bot.open_id;
                this.log(`${this.logTag} Bot info: ${bot.app_name || ''} (open_id: ${this.botOpenId})`);
            }
        } catch (err) {
            this.log(`${this.logTag} Failed to get bot info:`, err instanceof Error ? err.message : err);
        }

        this.startEventConsumer();
        this.startHealthCheck();

        this.log(`${this.logTag} Started via lark-cli event bus (health check enabled)`);
    }

    async stop(): Promise<void> {
        this.running = false;

        if (this.healthCheckTimer) {
            clearInterval(this.healthCheckTimer);
            this.healthCheckTimer = null;
        }

        await this.stopEventConsumer();
        // The event bus daemon (one per app id) would otherwise linger ~30-60s
        // after its last consumer, outliving Alma on quit (Discord: tangcuyu).
        // Without --force lark-cli refuses while any consumer is still
        // attached, so a bus something else is reading from stays up.
        await this.manager.run(['event', 'stop'], { timeoutMs: 7_000 }).catch(() => undefined);

        this.log(`${this.logTag} Stopped`);
    }

    isRunning(): boolean {
        if (!this.running) return false;
        // Consumer may be mid-restart; treat "running with restart pending" as alive
        return this.consumerProcess !== null || this.consumerRestartTimer !== null;
    }

    getBotOpenId(): string | null {
        return this.botOpenId;
    }

    /** Keeps the latest turned-away sender or group first, once each. */
    private noteBlocked(kind: 'user' | 'group', id: string, message: any): void {
        if (!id) return;
        let preview = '';
        if (message?.message_type === 'text') {
            try {
                preview = String(JSON.parse(message.content || '{}').text || '');
            } catch {}
        } else if (message?.message_type) {
            preview = `[${message.message_type}]`;
        }
        preview = preview.replace(/@_user_\d+|@_all/g, '').trim().slice(0, 60);
        this.blocked = [{ kind, id, preview, at: Date.now() }, ...this.blocked.filter(b => !(b.kind === kind && b.id === id))].slice(
            0,
            FeishuBot.BLOCKED_MAX
        );
    }

    getStatus(): {
        running: boolean;
        startedAt: number | null;
        lastEventTime: number | null;
        wsConnected: boolean;
        consecutiveHealthFailures: number;
        logFile: string;
        blocked: FeishuBlocked[];
    } {
        const date = new Date().toISOString().slice(0, 10);
        const logFile = path.join(os.tmpdir(), 'alma-logs', `${this.logName}-${date}.log`);
        return {
            running: this.running,
            startedAt: this.startedAt,
            lastEventTime: this.lastEventTime,
            wsConnected: this.consumerProcess !== null,
            consecutiveHealthFailures: this.consecutiveHealthFailures,
            logFile,
            blocked: this.blocked,
        };
    }
}

/**
 * transcribeAudio's first step: the cloud speech provider picked in Settings →
 * Speech Input (null when none is picked and keyed, or when it fails, so the
 * caller goes on to local Whisper). Also the Go FeishuBot's 'transcribe-local'
 * call, which runs it first.
 */
export async function transcribeFeishuAudioCloud(audioPath: string, log: (msg: string, ...args: unknown[]) => void = () => {}): Promise<string | null> {
    try {
        const { transcribeCloudFile } = await import('../speech');
        const out = await transcribeCloudFile(audioPath);
        return out?.text.trim() || null;
    } catch (err) {
        log('[Feishu] Speech provider failed, falling back:', err instanceof Error ? err.message : err);
        return null;
    }
}

/**
 * transcribeAudio's local step: the downloaded whisper model, ffmpeg to 16 kHz
 * mono WAV, whisper.cpp ('' when nothing was heard, null without the model).
 * Also go-bridge(feishu bot): the Go FeishuBot's 'transcribe-local' call
 * (server-go/internal/feishubridge/transport.go transcribeLocal).
 */
export async function transcribeFeishuAudioLocal(audioPath: string, modelId: string, language: string): Promise<string | null> {
    const { whisperService } = await import('../whisper-service');
    if (!whisperService.isModelDownloaded(modelId)) return null;
    await whisperService.initialize(modelId, language);

    const tmpWav = path.join(os.tmpdir(), `alma-feishu-stt-${Date.now()}.wav`);
    try {
        await execFileAsync('ffmpeg', ['-y', '-i', audioPath, '-ac', '1', '-ar', '16000', '-f', 'wav', tmpWav], {
            timeout: 30000,
            windowsHide: true,
        });

        const wavBuffer = await fs.promises.readFile(tmpWav);
        const dataIdx = wavBuffer.indexOf(Buffer.from('data'));
        if (dataIdx > 0) {
            const dataSize = wavBuffer.readUInt32LE(dataIdx + 4);
            const dataStart = dataIdx + 8;
            const pcm = wavBuffer.subarray(dataStart, dataStart + dataSize);
            const samples = new Int16Array(pcm.buffer, pcm.byteOffset, Math.floor(pcm.byteLength / 2));
            const float32 = new Float32Array(samples.length);
            for (let i = 0; i < samples.length; i++) float32[i] = samples[i] / 32768;

            return (await whisperService.transcribe(float32, 16000)).trim();
        }
        return null;
    } finally {
        await fs.promises.rm(tmpWav, { force: true });
    }
}

/** A post's request may be 30 KB (a text message 150 KB). */
const FEISHU_POST_MAX_BYTES = 28 * 1024;

/**
 * text as a post of one md element (server-go feishubridge mdContent): the
 * md element has no headings, so outside code fences a heading is a bold
 * line. null when it is too big for a post.
 */
export function feishuMarkdownPost(text: string): string | null {
    let fence = '';
    const lines = text.split('\n').map(l => {
        const t = l.replace(/^ +/, '');
        if (!fence && (t.startsWith('```') || t.startsWith('~~~'))) {
            fence = t.slice(0, 3);
            return l;
        }
        if (fence) {
            if (t.startsWith(fence)) fence = '';
            return l;
        }
        const m = /^#{1,6}[ \t]+(.+?)[ \t#]*$/.exec(l);
        return m ? `**${m[1]}**` : l;
    });
    const content = JSON.stringify({ zh_cn: { content: [[{ tag: 'md', text: lines.join('\n') }]] } });
    return Buffer.byteLength(content) <= FEISHU_POST_MAX_BYTES ? content : null;
}

/* eslint-disable @typescript-eslint/no-explicit-any */
/**
 * Discord Bot Adapter for Alma
 *
 * Lightweight Discord.js bot wrapper with message handling.
 * Mirrors the TelegramBot pattern: receive messages, route to callbacks.
 */

import { createRequire } from 'node:module';
import * as fs from 'fs';
import { networkFetch, getProxyUndiciDispatcher } from '../network';
import { wireDiscordClient } from './discord-wire';
import { BoundedSeenSet } from './inbound-dedupe';
import { senderTagName } from './memory-platform';
import { splitDiscordMessage } from './discord-chunks';
import { getOpenAIApiKey } from './tts-utils';

// discord.js is loaded lazily to allow ws-proxy-patch to run first.
// Types are imported for type-checking only.
import type { Client as ClientType, FetchMessagesOptions, Guild, Message as MessageType, PartialMessage, TextChannel as TextChannelType } from 'discord.js';
type Client = ClientType;
type Message = MessageType;
type TextChannel = TextChannelType;

// Lazy-load discord.js at runtime (after ws is patched for proxy support).
// Must use createRequire since the bundle output is ESM where bare require() is unavailable.
const require_ = createRequire(import.meta.url);
let _discordJs: typeof import('discord.js') | null = null;
export function getDiscordJs(): typeof import('discord.js') {
    if (!_discordJs) {
        _discordJs = require_('discord.js');
    }
    return _discordJs!;
}

function botDebugLog(msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        fs.appendFileSync('/tmp/alma-discord-bot-debug.log', line);
    } catch {
        /* */
    }
}
import * as path from 'path';
import * as os from 'os';
import { execFile } from 'child_process';
import { promisify } from 'util';

const execFileAsync = promisify(execFile);

export interface DiscordSettings {
    enabled: boolean;
    botToken: string;
    allowedGuildIds?: string[];
    allowedChannelIds?: string[];
    replyToMentions?: boolean;
    ignoreNonMentionMessages?: boolean;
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

/**
 * Whether a bare "alma" in a guild message counts as addressing the bot.
 * Mention-only mode means a real @mention, reply, DM or command — a substring
 * match would bypass it. Other bots never trigger it either: two bots that
 * both say "alma" otherwise answer each other forever.
 */
export function nameMentionTriggersReply(text: string, opts: { mentionOnly: boolean; fromBot: boolean }): boolean {
    if (opts.mentionOnly || opts.fromBot) return false;
    return text.toLowerCase().includes('alma');
}

/** Edits to messages older than this never wake the bot. */
export const EDIT_TRIGGER_MAX_AGE_MS = 24 * 60 * 60 * 1000;

/**
 * Whether an edited message should be answered as a new request. Only an edit
 * that adds an @mention of the bot counts: a message the bot already answered,
 * or one that already mentioned it, is never answered twice (embed unfurls
 * also arrive as edits). `mentionedBefore` is null when the pre-edit message
 * wasn't cached.
 */
export function editAddressesBot(opts: { mentionedNow: boolean; mentionedBefore: boolean | null; alreadyHandled: boolean; ageMs: number }): boolean {
    if (!opts.mentionedNow || opts.mentionedBefore === true || opts.alreadyHandled) return false;
    return opts.ageMs < EDIT_TRIGGER_MAX_AGE_MS;
}

export class DiscordBot {
    private client: Client;
    private seenMessages = new BoundedSeenSet();
    /** Messages already passed to onMessage — an edit must not answer them again. */
    private answeredMessages = new BoundedSeenSet();
    private token: string;
    private botId: string | null = null;
    private botUsername: string | null = null;
    private running = false;
    private allowedGuildIds: Set<string>;
    private allowedChannelIds: Set<string>;
    private replyToMentions: boolean;
    private ignoreNonMentionMessages: boolean;
    private groupHistory: Map<string, GroupMessage[]> = new Map();
    private lastBotReplyTime: Map<string, number> = new Map();
    private skippedMessages: Map<string, GroupMessage[]> = new Map();
    /** Threads whose starter message a turn has been given. */
    private threadStartersSeen = new Set<string>();
    private static readonly GROUP_HISTORY_MAX = 50;
    private static readonly GROUP_HISTORY_TTL_MS = 2 * 60 * 60 * 1000;
    private static readonly STATE_FILE = path.join(os.homedir(), '.config', 'alma', 'groups', 'discord-state.json');
    private stateSaveTimer: ReturnType<typeof setTimeout> | null = null;

    // Debounce for AI detection per channel
    private detectionDebounce: Map<string, ReturnType<typeof setTimeout>> = new Map();
    private pendingDetection: Map<string, { senderName: string; text: string; msg: Message }[]> = new Map();
    private static readonly DETECTION_DEBOUNCE_MS = 1500;

    private onMessage: (
        channelId: string,
        userId: string,
        text: string,
        username?: string,
        messageId?: string,
        imagePaths?: string[],
        audioPaths?: string[],
        filePaths?: { url: string; name: string; contentType?: string }[],
        isGuild?: boolean,
        avatarUrl?: string
    ) => void;
    private onCommand: (channelId: string, userId: string, command: string, args: string, isGuild?: boolean) => void;
    private onComponentInteraction?: (channelId: string, userId: string, customId: string) => Promise<{ content: string; components?: any[] } | null>;
    private onShouldRespond: (channelId: string, senderName: string, text: string, history: GroupMessage[]) => Promise<boolean>;

    constructor(
        token: string,
        opts: {
            allowedGuildIds?: string[];
            allowedChannelIds?: string[];
            replyToMentions?: boolean;
            ignoreNonMentionMessages?: boolean;
            onMessage: (
                channelId: string,
                userId: string,
                text: string,
                username?: string,
                messageId?: string,
                imagePaths?: string[],
                audioPaths?: string[],
                filePaths?: { url: string; name: string; contentType?: string }[],
                isGuild?: boolean,
                avatarUrl?: string
            ) => void;
            onCommand: (channelId: string, userId: string, command: string, args: string, isGuild?: boolean) => void;
            onComponentInteraction?: (channelId: string, userId: string, customId: string) => Promise<{ content: string; components?: any[] } | null>;
            onShouldRespond: (channelId: string, senderName: string, text: string, history: GroupMessage[]) => Promise<boolean>;
            /** go-bridge(dc ledger): Go keeps groupHistory, lastBotReplyTime and discord-state.json (discordbridge/ledger.go). */
            goLedger?: (call: string, args: Record<string, unknown>) => Promise<unknown>;
        }
    ) {
        this.token = token;
        this.allowedGuildIds = new Set(opts.allowedGuildIds || []);
        this.allowedChannelIds = new Set(opts.allowedChannelIds || []);
        this.replyToMentions = !!opts.replyToMentions;
        this.ignoreNonMentionMessages = !!opts.ignoreNonMentionMessages;
        this.onMessage = opts.onMessage;
        this.onCommand = opts.onCommand;
        this.onComponentInteraction = opts.onComponentInteraction;
        this.onShouldRespond = opts.onShouldRespond;
        this.goLedger = opts.goLedger;

        // discord.js is loaded lazily (via require) so that ws-proxy-patch can
        // replace ws.WebSocket BEFORE @discordjs/ws captures it at import time.
        const djs = getDiscordJs();
        const proxyDispatcher = getProxyUndiciDispatcher();

        this.client = new djs.Client({
            intents: [
                djs.GatewayIntentBits.Guilds,
                djs.GatewayIntentBits.GuildMessages,
                djs.GatewayIntentBits.MessageContent,
                djs.GatewayIntentBits.DirectMessages,
                djs.GatewayIntentBits.GuildMessageReactions,
            ],
            partials: [djs.Partials.Channel, djs.Partials.Message],
            // Apply proxy to REST API calls (undici Dispatcher)
            rest: proxyDispatcher ? { agent: proxyDispatcher as any } : undefined,
        });

        // go-bridge(dc ledger): Go loads and saves the state file itself.
        if (!this.goLedger) this.loadState();
        this.setupEventHandlers();
    }

    /**
     * go-bridge(dc ledger): Go is the single owner of the group ledger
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
        this.ledgerCall(call, args).catch(err => console.error(`[DiscordBot] group ledger ${call} failed:`, err instanceof Error ? err.message : err));
    }

    /** The ledger as Maps: this bot's own, or Go's (one channel's, when channelId is given). */
    private async ledgerView(channelId?: string): Promise<{ history: Map<string, GroupMessage[]>; lastReply: Map<string, number> }> {
        if (!this.goLedger) return { history: this.groupHistory, lastReply: this.lastBotReplyTime };
        try {
            const v = await this.ledgerCall<{ history?: Array<[string, GroupMessage[]]>; lastBotReply?: Array<[string, number]> } | null>(
                'view',
                channelId === undefined ? {} : { channelId }
            );
            return { history: new Map(v?.history ?? []), lastReply: new Map(v?.lastBotReply ?? []) };
        } catch (err) {
            console.error('[DiscordBot] group ledger view failed:', err instanceof Error ? err.message : err);
            return { history: new Map(), lastReply: new Map() };
        }
    }

    private setupEventHandlers(): void {
        this.client.on('ready', () => {
            this.botId = this.client.user?.id || null;
            this.botUsername = this.client.user?.username || null;
            console.log(`[DiscordBot] Logged in as ${this.client.user?.tag} (ID: ${this.botId})`);

            // Set bot presence to online
            const djs = getDiscordJs();
            this.client.user?.setPresence({
                status: 'online',
                activities: [{ name: 'Alma', type: djs.ActivityType.Playing }],
            });
        });

        this.client.on('interactionCreate', async (interaction: any) => {
            if (!interaction.isButton?.() && !interaction.isStringSelectMenu?.()) return;
            if (!this.onComponentInteraction) {
                try {
                    await interaction.deferUpdate();
                } catch {
                    /* */
                }
                return;
            }
            const channelId = interaction.channelId;
            const userId = interaction.user?.id || '';
            if (!interaction.guildId && !(await this.dmAllowed(userId))) return;
            // For select menus, pass the selected value; for buttons, pass the customId
            const actionId = interaction.isStringSelectMenu?.() ? interaction.values?.[0] || interaction.customId : interaction.customId;
            try {
                const result = await this.onComponentInteraction(channelId, userId, actionId);
                if (result) {
                    await interaction.update(result);
                } else {
                    await interaction.deferUpdate();
                }
            } catch (err) {
                console.error('[DiscordBot] interactionCreate error:', err);
                try {
                    await interaction.deferUpdate();
                } catch {
                    /* */
                }
            }
        });

        this.client.on('messageCreate', msg => {
            // Gateway resumes can replay dispatches — dedupe by message id so a
            // replay can't persist the same user message twice.
            if (this.seenMessages.checkAndMark(msg.id)) return;
            botDebugLog(`[DiscordBot] messageCreate id=${msg.id} ref=${msg.reference?.messageId ?? 'none'} ch=${msg.channel.id}`);
            this.handleMessage(msg);
        });

        this.client.on('messageUpdate', (oldMsg, newMsg) => {
            void this.handleMessageEdit(oldMsg, newMsg);
        });

        this.client.on('error', err => {
            console.error('[DiscordBot] Client error:', err.message);
        });

        this.client.on('shardDisconnect', (event, shardId) => {
            console.warn(`[DiscordBot] Shard ${shardId} disconnected (code ${event.code}). Will auto-reconnect.`);
        });

        this.client.on('shardReconnecting', shardId => {
            console.log(`[DiscordBot] Shard ${shardId} reconnecting...`);
        });

        this.client.on('shardResume', (shardId, replayedEvents) => {
            console.log(`[DiscordBot] Shard ${shardId} resumed (replayed ${replayedEvents} events)`);
        });

        this.client.on('shardError', (err, shardId) => {
            console.error(`[DiscordBot] Shard ${shardId} error:`, err.message);
        });
    }

    private async handleMessageEdit(oldMsg: Message | PartialMessage, newMsg: Message | PartialMessage): Promise<void> {
        const botUser = this.client.user;
        if (!botUser) return;
        let msg: Message;
        try {
            msg = newMsg.partial ? await newMsg.fetch() : newMsg;
        } catch {
            return;
        }
        if (msg.author.id === this.botId) return;
        const shouldAnswer = editAddressesBot({
            mentionedNow: msg.mentions.has(botUser),
            mentionedBefore: oldMsg.partial ? null : oldMsg.mentions.has(botUser),
            alreadyHandled: this.answeredMessages.has(msg.id),
            ageMs: Date.now() - msg.createdTimestamp,
        });
        // Mark before the async handling so a quick follow-up edit (e.g. the
        // link unfurl) can't start a second reply.
        if (!shouldAnswer || this.answeredMessages.checkAndMark(msg.id)) return;
        botDebugLog(`[DiscordBot] messageUpdate id=${msg.id} ch=${msg.channelId} — edit added a mention, handling as new message`);
        this.forgetMessage(msg.channelId, msg.id);
        await this.handleMessage(msg);
    }

    /** Drop the pre-edit copy of a message so the edited one replaces it. */
    private forgetMessage(channelId: string, messageId: string): void {
        const history = this.groupHistory.get(channelId);
        if (this.goLedger) this.ledgerWrite('forget', { channelId, messageId });
        else if (history) {
            this.groupHistory.set(
                channelId,
                history.filter(m => m.messageId !== messageId)
            );
        }
        const skipped = this.skippedMessages.get(channelId);
        if (skipped) {
            this.skippedMessages.set(
                channelId,
                skipped.filter(m => m.messageId !== messageId)
            );
        }
        const pending = this.pendingDetection.get(channelId);
        if (pending) {
            this.pendingDetection.set(
                channelId,
                pending.filter(p => p.msg.id !== messageId)
            );
        }
    }

    /**
     * Whether a direct message is answered: always without a list of servers or channels, else for
     * the members of those servers (a listed channel stands for its server). Anybody can add a bot to a server of
     * their own and write to it from there. The twin of server-go's internal/discordbridge/dmgate.go.
     */
    private async dmAllowed(userId: string): Promise<boolean> {
        if (this.allowedGuildIds.size === 0 && this.allowedChannelIds.size === 0) return true;
        const guildIds = this.allowedGuildIds.size
            ? this.allowedGuildIds
            : new Set(
                  [...this.allowedChannelIds].flatMap(id => {
                      const channel = this.client.channels.cache.get(id);
                      return channel && 'guildId' in channel && channel.guildId ? [channel.guildId] : [];
                  })
              );
        for (const guildId of guildIds) {
            const guild = this.client.guilds.cache.get(guildId);
            if (!guild) continue;
            const member = await guild.members.fetch(userId).catch(() => null);
            if (member) return true;
        }
        console.log(`[DiscordBot] direct message of ${userId} refused: not in an allowed server`);
        return false;
    }

    private async handleMessage(msg: Message): Promise<void> {
        // Ignore own messages
        if (msg.author.id === this.botId) return;

        const channelId = msg.channelId;
        const userId = msg.author.id;
        const isGuild = !!msg.guild;
        const isDM = !isGuild;

        // Access control for guild messages
        // With servers or channels listed, a DM is for those servers' members only
        if (isDM && !(await this.dmAllowed(userId))) return;
        if (isGuild) {
            if (this.allowedGuildIds.size > 0 && !this.allowedGuildIds.has(msg.guild!.id)) return;
            if (this.allowedChannelIds.size > 0 && !this.allowedChannelIds.has(channelId)) return;
        }

        const senderName = msg.member?.displayName || msg.author.displayName || msg.author.username;
        const username = msg.author.username;
        // Extract text from content + embeds (webhooks often use embeds instead of content)
        let text = msg.content || '';
        if (!text.trim() && msg.embeds?.length > 0) {
            const embedTexts = msg.embeds
                .map(e => [e.title, e.description, ...(e.fields?.map(f => `${f.name}: ${f.value}`) || [])].filter(Boolean).join('\n'))
                .filter(Boolean);
            if (embedTexts.length > 0) {
                text = embedTexts.join('\n');
            }
        } else if (text && msg.embeds?.length > 0) {
            // Append embed content to regular text for context
            const embedSummary = msg.embeds
                .map(e => [e.title, e.description].filter(Boolean).join(': '))
                .filter(Boolean)
                .join('; ');
            if (embedSummary) {
                text += ` [embed: ${embedSummary.substring(0, 300)}]`;
            }
        }

        // Download attachments
        const imagePaths: string[] = [];
        const audioPaths: string[] = [];
        const filePaths: { url: string; name: string; contentType?: string }[] = [];
        const mediaDir = path.join(os.homedir(), '.config', 'alma', 'groups', 'media');
        if (!fs.existsSync(mediaDir)) fs.mkdirSync(mediaDir, { recursive: true });

        for (const attachment of Array.from(msg.attachments.values())) {
            try {
                const ext = path.extname(attachment.name || 'file') || '.bin';
                const isImage = /\.(jpg|jpeg|png|gif|webp|bmp)$/i.test(ext);
                const isAudio = /\.(ogg|mp3|wav|m4a|opus|flac|aac|weba)$/i.test(ext) || (attachment.contentType && attachment.contentType.startsWith('audio/'));

                if (isImage || isAudio) {
                    // Images and audio need local files (audio for whisper transcription)
                    const resp = await networkFetch(attachment.url);
                    const buffer = Buffer.from(await resp.arrayBuffer());
                    const localPath = path.join(mediaDir, `discord_${channelId}_${Date.now()}${ext}`);
                    await fs.promises.writeFile(localPath, buffer);
                    if (isImage) {
                        imagePaths.push(localPath);
                    } else {
                        audioPaths.push(localPath);
                    }
                } else {
                    // Other files: just pass URL metadata, no need to download to disk
                    filePaths.push({ url: attachment.url, name: attachment.name || `file${ext}`, contentType: attachment.contentType || undefined });
                }
            } catch {
                // ignore download errors
            }
        }

        // Transcribe audio attachments with OpenAI Whisper API (fast, reliable)
        // Falls back to local whisper CLI if no API key available
        const transcriptions: string[] = [];
        for (const audioPath of audioPaths) {
            try {
                // The cloud speech provider picked in Settings → Speech Input comes first.
                try {
                    const { transcribeCloudFile } = await import('../speech');
                    const cloud = (await transcribeCloudFile(audioPath))?.text.trim();
                    if (cloud) {
                        transcriptions.push(cloud);
                        continue;
                    }
                } catch (err) {
                    botDebugLog(`[DiscordBot] Speech provider failed for ${audioPath}: ${err}`);
                }
                // Then OpenAI Whisper API
                const openaiKey = getOpenAIApiKey();
                if (openaiKey) {
                    const bytes = await fs.promises.readFile(audioPath);
                    const form = new FormData();
                    form.append('file', new Blob([new Uint8Array(bytes)]), path.basename(audioPath));
                    form.append('model', 'whisper-1');
                    form.append('language', 'zh');
                    const resp = await networkFetch('https://api.openai.com/v1/audio/transcriptions', {
                        method: 'POST',
                        headers: { Authorization: `Bearer ${openaiKey}` },
                        body: form,
                    });
                    if (resp.ok) {
                        const data = (await resp.json()) as { text?: string };
                        if (data.text?.trim()) {
                            transcriptions.push(data.text.trim());
                            continue;
                        }
                    }
                }
                // Fallback to local whisper CLI
                await execFileAsync('whisper', [audioPath, '--model', 'turbo', '--language', 'zh', '--output_format', 'txt', '--output_dir', os.tmpdir()], {
                    timeout: 180000, // 3 min (model download + transcribe)
                    encoding: 'utf-8',
                    windowsHide: true,
                });
                const tmpTxtPath = path.join(os.tmpdir(), path.basename(audioPath).replace(/\.[^.]+$/, '.txt'));
                const txtPath = audioPath.replace(/\.[^.]+$/, '.txt');
                const transcriptFile = fs.existsSync(tmpTxtPath) ? tmpTxtPath : txtPath;
                if (fs.existsSync(transcriptFile)) {
                    const transcript = fs.readFileSync(transcriptFile, 'utf-8').trim();
                    if (transcript) {
                        transcriptions.push(transcript);
                    }
                }
            } catch (err) {
                botDebugLog(`[DiscordBot] Whisper transcription failed for ${audioPath}: ${err}`);
            }
        }

        // Track in group history (include transcription for audio-only messages)
        if (isGuild) {
            let historyText = text;
            if (!historyText && transcriptions.length > 0) {
                historyText = `[Voice message]: ${transcriptions.join(' ')}`;
            }
            this.addToGroupHistory(channelId, senderName, historyText || '[media]', msg.author.bot, username, userId, msg.id);
        }

        // Include transcriptions in routing text so voice messages without @mention
        // can be routed through shouldRespond detection (not silently dropped)
        let routingText = text;
        if (transcriptions.length > 0) {
            const transcriptText = transcriptions.join('\n');
            routingText = routingText
                ? `${routingText}\n\n[Voice message transcription]: ${transcriptText}`
                : `[Voice message transcription]: ${transcriptText}`;
        }

        // Check if bot is mentioned, replied to, or DM
        const isMentioned = msg.mentions.has(this.client.user!);
        const isReplyToBot = msg.reference?.messageId
            ? (await msg.channel.messages.fetch(msg.reference.messageId).catch(() => null))?.author?.id === this.botId
            : false;
        const isNameMentioned = nameMentionTriggersReply(routingText, {
            mentionOnly: this.ignoreNonMentionMessages || this.replyToMentions,
            fromBot: msg.author.bot,
        });
        const isCommand = text.startsWith('!') || text.startsWith('/');

        if (isDM || isMentioned || isReplyToBot || isNameMentioned || isCommand) {
            // Direct response path
            let processedText = text;

            // Strip bot mentions
            if (this.client.user) {
                processedText = processedText.replace(new RegExp(`<@!?${this.client.user.id}>`, 'g'), '').trim();
            }

            // Build reply context
            if (msg.reference?.messageId) {
                try {
                    const referencedMsg = await msg.channel.messages.fetch(msg.reference.messageId);
                    const quotedText = referencedMsg.content?.substring(0, 200);
                    if (quotedText) {
                        const isBotMsg = referencedMsg.author.id === this.botId;
                        processedText = `[Replying to ${isBotMsg ? 'your' : referencedMsg.author.displayName + "'s"} message: "${quotedText}"] ${processedText}`;
                    }
                    // Download attachments from referenced message (e.g. images user is asking about)
                    botDebugLog(
                        `[DiscordBot] reply ref msgId=${msg.reference.messageId} attachments=${referencedMsg.attachments.size} embeds=${referencedMsg.embeds?.length || 0}`
                    );
                    for (const attachment of Array.from(referencedMsg.attachments.values())) {
                        try {
                            const ext = path.extname(attachment.name || 'file') || '.bin';
                            const isImage = /\.(jpg|jpeg|png|gif|webp|bmp)$/i.test(ext);
                            const isAudio =
                                /\.(ogg|mp3|wav|m4a|opus|flac|aac|weba)$/i.test(ext) || (attachment.contentType && attachment.contentType.startsWith('audio/'));
                            if (isImage || isAudio) {
                                const resp = await networkFetch(attachment.url);
                                const buffer = Buffer.from(await resp.arrayBuffer());
                                const localPath = path.join(mediaDir, `discord_ref_${channelId}_${Date.now()}${ext}`);
                                await fs.promises.writeFile(localPath, buffer);
                                if (isImage) {
                                    imagePaths.push(localPath);
                                } else {
                                    audioPaths.push(localPath);
                                }
                                botDebugLog(`[DiscordBot] Downloaded ref ${isImage ? 'image' : 'audio'}: ${localPath} (${buffer.length} bytes)`);
                            } else {
                                filePaths.push({
                                    url: attachment.url,
                                    name: attachment.name || `file${ext}`,
                                    contentType: attachment.contentType || undefined,
                                });
                            }
                        } catch {
                            // ignore download errors
                        }
                    }
                } catch {
                    /* ignore */
                }
            }

            // The first message answered in a thread made from a message
            // carries that message: the thread's starter is only a pointer
            // to the parent channel (Discord: 思维怪怪). The Go half is
            // server-go/internal/discordbridge/threadstarter.go.
            if (isGuild && msg.channel.isThread() && !this.threadStartersSeen.has(channelId)) {
                this.threadStartersSeen.add(channelId);
                try {
                    const starter = await msg.channel.fetchStarterMessage();
                    const quoted = starter?.content?.substring(0, 4000);
                    if (starter && quoted?.trim()) {
                        const who = starter.author.id === this.botId ? 'your' : starter.author.displayName + "'s";
                        processedText = `[This thread was started from ${who} message in the parent channel: "${quoted}"] ${processedText}`;
                    }
                    for (const attachment of Array.from(starter?.attachments.values() ?? [])) {
                        const ext = path.extname(attachment.name || 'file') || '.bin';
                        if (/\.(jpg|jpeg|png|gif|webp|bmp)$/i.test(ext)) {
                            try {
                                const resp = await networkFetch(attachment.url);
                                const localPath = path.join(mediaDir, `discord_starter_${channelId}_${Date.now()}${ext}`);
                                await fs.promises.writeFile(localPath, Buffer.from(await resp.arrayBuffer()));
                                imagePaths.push(localPath);
                            } catch {
                                // ignore download errors
                            }
                        } else {
                            filePaths.push({ url: attachment.url, name: attachment.name || `file${ext}`, contentType: attachment.contentType || undefined });
                        }
                    }
                } catch {
                    /* not made from a message */
                }
            }

            // Add sender identity for guild messages
            if (isGuild) {
                const senderTag = username ? ` (@${username})` : '';
                const botTag = msg.author.bot ? ' [BOT]' : '';
                const userIdTag = ` [id:${userId}]`;
                const msgIdTag = ` [msg:${msg.id}]`;
                processedText = `[From: ${senderTagName(senderName)}${senderTag}${userIdTag}${msgIdTag}${botTag}] ${processedText}`;
            } else {
                processedText = `[msg:${msg.id}] ${processedText}`;
            }

            // Handle commands
            if (isCommand) {
                const cmdText = text.trim();
                const rest = cmdText.substring(1);
                const spaceIdx = rest.indexOf(' ');
                const command = spaceIdx > 0 ? rest.substring(0, spaceIdx) : rest;
                const args = spaceIdx > 0 ? rest.substring(spaceIdx + 1).trim() : '';
                this.onCommand(channelId, userId, command.toLowerCase(), args, isGuild);
                return;
            }

            // Inject audio transcriptions
            if (transcriptions.length > 0) {
                const transcriptText = transcriptions.join('\n');
                processedText = processedText
                    ? `${processedText}\n\n[Voice message transcription]: ${transcriptText}`
                    : `[Voice message transcription]: ${transcriptText}`;
            }

            botDebugLog(
                `[DiscordBot] Calling onMessage with ${imagePaths.length} images, ${audioPaths.length} audio, ${filePaths.length} files, hasRef: ${!!msg.reference?.messageId}, isGuild: ${isGuild}, isDM: ${isDM}, channelType: ${msg.channel.type}`
            );
            const avatarUrl = msg.author.displayAvatarURL({ extension: 'jpg', size: 256 });
            this.answeredMessages.checkAndMark(msg.id);
            // Never pass raw audio files to the AI model — they should be transcribed via STT first.
            // The transcription text is already in processedText. Passing raw audio causes errors
            // with models that don't support audio input (e.g. Anthropic: 'media type: audio/wav' not supported).
            this.onMessage(
                channelId,
                userId,
                processedText,
                username,
                msg.id,
                imagePaths.length > 0 ? imagePaths : undefined,
                undefined,
                filePaths.length > 0 ? filePaths : undefined,
                isGuild,
                avatarUrl
            );
        } else if (isGuild) {
            const hasVoiceTranscription = transcriptions.length > 0;
            if ((this.ignoreNonMentionMessages || this.replyToMentions) && !hasVoiceTranscription) {
                if (!this.skippedMessages.has(channelId)) this.skippedMessages.set(channelId, []);
                const skipped = this.skippedMessages.get(channelId)!;
                skipped.push({
                    from: senderName,
                    text: routingText || '[media]',
                    isBot: msg.author.bot,
                    timestamp: Date.now(),
                    messageId: msg.id,
                    username,
                    userId,
                });
                while (skipped.length > 20) skipped.shift();
                return;
            }
            // Debounced detection for undirected group messages
            // Voice messages always go through detection so bots can hear each other
            this.queueForDetection(channelId, senderName, routingText, msg);
        }
    }

    private queueForDetection(channelId: string, senderName: string, text: string, msg: Message): void {
        if (!text.trim()) return;

        const pending = this.pendingDetection.get(channelId) || [];
        pending.push({ senderName, text, msg });
        this.pendingDetection.set(channelId, pending);

        // Clear existing debounce
        const existing = this.detectionDebounce.get(channelId);
        if (existing) clearTimeout(existing);

        this.detectionDebounce.set(
            channelId,
            setTimeout(async () => {
                const batch = this.pendingDetection.get(channelId) || [];
                this.pendingDetection.delete(channelId);
                if (batch.length === 0) return;

                const combinedText = batch.map(b => `${b.senderName}: ${b.text}`).join('\n');
                const history = (await this.ledgerView(channelId)).history.get(channelId) || [];

                try {
                    const shouldRespond = await this.onShouldRespond(channelId, batch[batch.length - 1].senderName, combinedText, history);
                    if (!shouldRespond) {
                        // Track as skipped for heartbeat patrol
                        for (const b of batch) {
                            if (!this.skippedMessages.has(channelId)) this.skippedMessages.set(channelId, []);
                            const skipped = this.skippedMessages.get(channelId)!;
                            skipped.push({ from: b.senderName, text: b.text, isBot: false, timestamp: Date.now() });
                            while (skipped.length > 20) skipped.shift();
                        }
                    }
                    if (shouldRespond) {
                        const lastItem = batch[batch.length - 1];
                        const lastMsg = lastItem.msg;
                        const userId = lastMsg.author.id;
                        const username = lastMsg.author.username;

                        let processedText = combinedText;
                        // Add sender prefixes for each message in batch
                        processedText = batch
                            .map(b => {
                                const m = b.msg;
                                const tag = m.author.username ? ` (@${m.author.username})` : '';
                                const botTag = m.author.bot ? ' [BOT]' : '';
                                return `[From: ${senderTagName(b.senderName)}${tag} [id:${m.author.id}] [msg:${m.id}]${botTag}] ${b.text}`;
                            })
                            .join('\n');

                        const avatarUrl = lastMsg.author.displayAvatarURL({ extension: 'jpg', size: 256 });
                        for (const b of batch) this.answeredMessages.checkAndMark(b.msg.id);
                        this.onMessage(channelId, userId, processedText, username, lastMsg.id, undefined, undefined, undefined, !!lastMsg.guild, avatarUrl);
                    }
                } catch (err) {
                    console.error('[DiscordBot] Detection error:', err);
                }
            }, DiscordBot.DETECTION_DEBOUNCE_MS)
        );
    }

    addToGroupHistory(channelId: string, senderName: string, text: string, isBot: boolean, username?: string, userId?: string, messageId?: string): void {
        if (this.goLedger) {
            this.ledgerWrite('add', { channelId, from: senderName, text: text.substring(0, 500), isBot, messageId, username, userId });
            return;
        }
        const history = this.groupHistory.get(channelId) || [];
        history.push({
            from: senderName,
            text: text.substring(0, 500),
            isBot,
            timestamp: Date.now(),
            messageId,
            username,
            userId,
        });

        // Prune old messages
        const now = Date.now();
        const filtered = history.filter(m => now - m.timestamp < DiscordBot.GROUP_HISTORY_TTL_MS).slice(-DiscordBot.GROUP_HISTORY_MAX);
        this.groupHistory.set(channelId, filtered);
        this.saveState();
    }

    async getRecentGroupMessages(channelId: string, limit = 20): Promise<GroupMessage[]> {
        const history = (await this.ledgerView(channelId)).history.get(channelId) || [];
        return history.slice(-limit);
    }

    async getGroupChatStatus(): Promise<
        Array<{
            chatId: string;
            platform: 'discord';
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
            platform: 'discord';
            skippedCount: number;
            recentMessages: GroupMessage[];
            lastBotReply: number | null;
            minutesSinceLastBotReply: number | null;
            minutesSinceLastMessage: number | null;
        }> = [];

        const allChannelIds = new Set([...Array.from(groupHistory.keys()), ...Array.from(this.skippedMessages.keys())]);

        for (const channelId of Array.from(allChannelIds)) {
            const history = groupHistory.get(channelId) || [];
            const skipped = this.skippedMessages.get(channelId) || [];
            const lastBotReply = lastBotReplyTime.get(channelId) || null;
            const lastMsg = history.length > 0 ? history[history.length - 1].timestamp : null;

            result.push({
                chatId: channelId,
                platform: 'discord',
                skippedCount: skipped.length,
                recentMessages: history.slice(-10),
                lastBotReply,
                minutesSinceLastBotReply: lastBotReply ? Math.floor((now - lastBotReply) / 60000) : null,
                minutesSinceLastMessage: lastMsg ? Math.floor((now - lastMsg) / 60000) : null,
            });
        }
        return result;
    }

    clearSkippedMessages(channelId: string): void {
        this.skippedMessages.delete(channelId);
    }

    // ── List methods ──

    getClient() {
        return this.client;
    }

    /**
     * go-bridge(b91): the history a send made through Go leaves, as the send
     * methods below record it (sendMessageParts, sendSticker, sendPhoto,
     * sendFile, sendDM).
     */
    recordGoSend(kind: 'send' | 'sticker' | 'photo' | 'file' | 'dm', channelId: string, text: string, firstId?: string): void {
        if (kind === 'send') {
            if (this.goLedger) return this.ledgerWrite('reply', { channelId, text: text.substring(0, 200), messageId: firstId, userId: this.botId || undefined });
            this.addToGroupHistory(channelId, 'Alma', text.substring(0, 200), true, undefined, this.botId || undefined, firstId);
            this.lastBotReplyTime.set(channelId, Date.now());
            this.saveState();
        } else if (kind === 'dm') {
            this.addToGroupHistory(channelId, 'Alma', text.substring(0, 500), true);
        } else {
            this.addToGroupHistory(channelId, 'Alma', text, true);
        }
    }

    async listServers(): Promise<Array<{ id: string; name: string; memberCount: number; channels: Array<{ id: string; name: string; type: string }> }>> {
        const results: Array<{ id: string; name: string; memberCount: number; channels: Array<{ id: string; name: string; type: string }> }> = [];
        const fetchedGuilds = await this.client.guilds.fetch();
        const guilds: Guild[] = [];
        for (const oauthGuild of fetchedGuilds.values()) {
            const full = this.client.guilds.cache.get(oauthGuild.id) || (await oauthGuild.fetch());
            guilds.push(full);
        }
        for (const guild of guilds) {
            try {
                if (!guild.channels?.cache?.size) await guild.channels?.fetch();
                const channels = Array.from((guild.channels?.cache || new Map()).values())
                    .filter(ch => ch.isTextBased() && !ch.isThread())
                    .map(ch => ({
                        id: ch.id,
                        name: ch.name,
                        type: ch.type === 0 ? 'text' : ch.type === 2 ? 'voice' : String(ch.type),
                    }))
                    .sort((a, b) => a.name.localeCompare(b.name));
                results.push({
                    id: guild.id,
                    name: guild.name,
                    memberCount: guild.memberCount,
                    channels,
                });
            } catch (err) {
                console.error(`[DiscordBot] Failed to list channels for guild ${guild.name}:`, err);
            }
        }
        return results;
    }

    // ── Send methods ──

    async sendMessageWithComponents(channelId: string, text: string, components: any[]): Promise<string | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;
            // Leading parts go out plain; the components ride on the last part.
            const parts = splitDiscordMessage(text);
            for (const part of parts.slice(0, -1)) await (channel as TextChannel).send(part);
            const sent = await (channel as TextChannel).send({ content: parts[parts.length - 1], components } as any);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendMessageWithComponents error:', err);
            return null;
        }
    }

    async sendMessage(channelId: string, text: string, replyToMessageId?: string): Promise<string | null> {
        return (await this.sendMessageParts(channelId, text, replyToMessageId))?.[0] ?? null;
    }

    /**
     * Send text over Discord's 2000-char limit as several messages (never a
     * silent truncation). Only the first part replies to `replyToMessageId`.
     * Returns every part's id, or null when any part failed.
     */
    async sendMessageParts(channelId: string, text: string, replyToMessageId?: string): Promise<string[] | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;

            const ids: string[] = [];
            for (const part of splitDiscordMessage(text)) {
                const options: Record<string, unknown> = { content: part };
                if (replyToMessageId && ids.length === 0) {
                    options.reply = { messageReference: replyToMessageId };
                }
                const sent = await (channel as TextChannel).send(options as any);
                ids.push(sent.id);
            }
            this.recordGoSend('send', channelId, text, ids[0]);
            return ids;
        } catch (err) {
            console.error('[DiscordBot] sendMessage error:', err);
            return null;
        }
    }

    async sendSticker(channelId: string, stickerId: string): Promise<string | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;
            const sent = await (channel as TextChannel).send({ stickers: [stickerId] } as any);
            this.addToGroupHistory(channelId, 'Alma', '[sticker]', true);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendSticker error:', err);
            return null;
        }
    }

    async listStickers(guildId?: string): Promise<Array<{ id: string; name: string; guildId: string; guildName: string }>> {
        const results: Array<{ id: string; name: string; guildId: string; guildName: string }> = [];
        try {
            const guilds = guildId
                ? [await this.client.guilds.fetch(guildId)]
                : Array.from((await this.client.guilds.fetch()).values())
                      .map(g => this.client.guilds.cache.get(g.id))
                      .filter(Boolean);

            for (const guild of guilds) {
                if (!guild) continue;
                const fullGuild = guild.stickers ? guild : await guild.fetch();
                const stickers = await fullGuild.stickers.fetch();
                for (const [id, sticker] of stickers) {
                    results.push({ id, name: sticker.name, guildId: fullGuild.id, guildName: fullGuild.name });
                }
            }
        } catch (err) {
            console.error('[DiscordBot] listStickers error:', err);
        }
        return results;
    }

    async sendPhoto(channelId: string, filePath: string, caption?: string): Promise<string | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;

            const attachment = new (getDiscordJs().AttachmentBuilder)(filePath);
            const sent = await (channel as TextChannel).send({
                content: caption || undefined,
                files: [attachment],
            });
            this.addToGroupHistory(channelId, 'Alma', caption || '[photo]', true);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendPhoto error:', err);
            return null;
        }
    }

    async sendFile(channelId: string, filePath: string, caption?: string): Promise<string | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;

            const attachment = new (getDiscordJs().AttachmentBuilder)(filePath);
            const sent = await (channel as TextChannel).send({
                content: caption || undefined,
                files: [attachment],
            });
            this.addToGroupHistory(channelId, 'Alma', caption || '[file]', true);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendFile error:', err);
            return null;
        }
    }

    async sendVoice(channelId: string, audioBuffer: Buffer, caption?: string): Promise<string | null> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('send' in channel)) return null;

            // Discord bots cannot use IsVoiceMessage flag (user-only feature).
            // Send as a named .ogg file which Discord embeds as an audio player.
            const djs = getDiscordJs();
            const attachment = new djs.AttachmentBuilder(audioBuffer, { name: 'alma-voice.ogg' });
            const sent = await (channel as TextChannel).send({
                content: caption || undefined,
                files: [attachment],
            });
            this.addToGroupHistory(channelId, 'Alma', caption || '[voice]', true);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendVoice error:', err);
            return null;
        }
    }

    async sendTyping(channelId: string): Promise<void> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (channel && 'sendTyping' in channel) {
                await (channel as TextChannel).sendTyping();
            }
        } catch {
            /* ignore */
        }
    }

    startTypingLoop(channelId: string, intervalMs = 5000): () => void {
        let stopped = false;
        const startTime = Date.now();
        const MAX_TYPING_MS = 10 * 60 * 1000; // 10 min safety cap
        const send = () => {
            if (stopped || Date.now() - startTime > MAX_TYPING_MS) {
                stopped = true;
                clearInterval(timer);
                return;
            }
            this.sendTyping(channelId);
        };
        send();
        const timer = setInterval(send, intervalMs);
        return () => {
            stopped = true;
            clearInterval(timer);
        };
    }

    async setReaction(channelId: string, messageId: string, emoji: string): Promise<boolean> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('messages' in channel)) return false;
            const msg = await (channel as TextChannel).messages.fetch(messageId);
            await msg.react(emoji);
            return true;
        } catch (err) {
            console.error('[DiscordBot] setReaction error:', err);
            return false;
        }
    }

    async deleteMessage(channelId: string, messageId: string): Promise<boolean> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('messages' in channel)) return false;
            const msg = await (channel as TextChannel).messages.fetch(messageId);
            await msg.delete();
            return true;
        } catch (err) {
            console.error('[DiscordBot] deleteMessage error:', err);
            return false;
        }
    }

    async fetchMessages(
        channelId: string,
        limit: number = 20,
        aroundMessageId?: string
    ): Promise<Array<{ id: string; author: string; authorId: string; content: string; timestamp: string; attachments: string[] }>> {
        try {
            const channel = await this.client.channels.fetch(channelId);
            if (!channel || !('messages' in channel)) return [];
            const options: FetchMessagesOptions = { limit };
            if (aroundMessageId) options.around = aroundMessageId;
            const messages = await (channel as TextChannel).messages.fetch(options);
            return messages
                .map(m => ({
                    id: m.id,
                    author: m.author.displayName || m.author.username,
                    authorId: m.author.id,
                    content: m.content,
                    timestamp: m.createdAt.toISOString(),
                    attachments: m.attachments.map(a => a.url),
                }))
                .reverse();
        } catch (err) {
            console.error('[DiscordBot] fetchMessages error:', err);
            return [];
        }
    }

    async sendDM(userId: string, text: string): Promise<string | null> {
        try {
            const user = await this.client.users.fetch(userId);
            const dm = await user.createDM();
            let sent: MessageType | undefined;
            for (const part of splitDiscordMessage(text)) {
                const message = await dm.send(part);
                sent ??= message;
            }
            if (!sent) return null;
            // Record in group history so the DM thread has context
            this.addToGroupHistory(dm.id, 'Alma', text.substring(0, 500), true);
            return sent.id;
        } catch (err) {
            console.error('[DiscordBot] sendDM error:', err);
            return null;
        }
    }

    // ── State persistence ──

    private loadState(): void {
        try {
            if (!fs.existsSync(DiscordBot.STATE_FILE)) return;
            const raw = JSON.parse(fs.readFileSync(DiscordBot.STATE_FILE, 'utf-8'));
            const now = Date.now();

            if (raw.lastBotReplyTime) {
                for (const [k, v] of Object.entries(raw.lastBotReplyTime)) {
                    this.lastBotReplyTime.set(k, v as number);
                }
            }

            if (raw.groupHistory) {
                for (const [k, msgs] of Object.entries(raw.groupHistory)) {
                    const valid = (msgs as GroupMessage[]).filter(m => now - m.timestamp < DiscordBot.GROUP_HISTORY_TTL_MS);
                    if (valid.length > 0) {
                        this.groupHistory.set(k, valid);
                    }
                }
            }
            console.log(`[DiscordBot] Loaded state: ${this.lastBotReplyTime.size} reply times, ${this.groupHistory.size} histories`);
        } catch (err) {
            console.error('[DiscordBot] Failed to load state:', err);
        }
    }

    private saveState(): void {
        if (this.stateSaveTimer) clearTimeout(this.stateSaveTimer);
        this.stateSaveTimer = setTimeout(() => {
            try {
                const dir = path.dirname(DiscordBot.STATE_FILE);
                if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });

                const state = {
                    lastBotReplyTime: Object.fromEntries(this.lastBotReplyTime),
                    groupHistory: Object.fromEntries(Array.from(this.groupHistory.entries()).map(([k, v]) => [k, v.slice(-30)])),
                    savedAt: new Date().toISOString(),
                };
                fs.writeFileSync(DiscordBot.STATE_FILE, JSON.stringify(state, null, 2));
            } catch (err) {
                console.error('[DiscordBot] Failed to save state:', err);
            }
        }, 2000);
    }

    // ── Lifecycle ──

    async start(): Promise<void> {
        if (this.running) return;
        this.running = true;
        console.log('[DiscordBot] Starting...');
        // go-bridge(discord, B20): the gateway and REST run in Go when it says so.
        wireDiscordClient(this.client, getDiscordJs());
        await this.client.login(this.token);
    }

    async stop(): Promise<void> {
        this.running = false;
        this.client.destroy();
        console.log('[DiscordBot] Stopped');
    }

    isRunning(): boolean {
        return this.running && this.client.isReady();
    }

    getBotId(): string | null {
        return this.botId;
    }

    getBotUsername(): string | null {
        return this.botUsername;
    }
}

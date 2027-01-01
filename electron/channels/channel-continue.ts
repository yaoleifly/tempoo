/**
 * /continue for the bots (server-go/internal/channelcontinue mirrors it): a
 * Telegram, Feishu/Lark, Discord or WeChat chat picks up a conversation the
 * user had in the Alma app, so switching apps does not mean starting over.
 *
 * The chat's mapping to that thread is marked `attached`: the thread stays a
 * desktop thread (in the sidebar, live in the window, its toasts and memory
 * namespace its own), and only the turns sent from the chat are channel
 * turns, told by their source.
 */

import { databaseService } from '../database-sqlite';

/** How many recent desktop threads `/continue <n>` picks from. */
export const CONTINUE_CHOICES = 5;

export type ContinueLang = 'zh' | 'en';

export interface ContinueThread {
    id: string;
    title: string;
    /** The chat is attached to it now. */
    current: boolean;
}

type Db = {
    prepare: (sql: string) => { get: (...a: unknown[]) => unknown; all: (...a: unknown[]) => unknown[]; run: (...a: unknown[]) => { changes: number | bigint } };
};

function sqlite(): Db | null {
    return (databaseService.getSqlite() as unknown as Db | null) ?? null;
}

/** The /continue line of a bot's /help. */
export function continueHelpLine(lang: ContinueLang): string {
    return lang === 'en' ? '/continue [number] - Continue a conversation from the Alma app' : '/continue [序号] - 接着聊 Alma 桌面上的对话';
}

function truthy(v: unknown): boolean {
    return v !== undefined && v !== null && v !== false && v !== 0 && v !== '';
}

/**
 * What keeps a thread out of the desktop list or marks it as the system's:
 * cron runs, team channels, room lanes, personal-agent runs, lead children and archived threads.
 */
function hidden(title: string, meta: Record<string, unknown> | null): boolean {
    if (title.startsWith('⏰ Cron:')) return true;
    if (!meta) return false;
    for (const k of ['isCron', 'cronFor', 'teamChannel', 'botLane', 'personalRun', 'leadParentId']) {
        if (truthy(meta[k])) return true;
    }
    return meta.gtdStatus === 'archived';
}

/**
 * The desktop threads, most recently active first: made and used in the app
 * (at least one message), not a channel's own thread, not incognito, a prompt
 * app's, archived or the system's.
 */
export function recentDesktopThreads(platform: string, chatId: string, userId: string, limit = CONTINUE_CHOICES): ContinueThread[] {
    const db = sqlite();
    if (!db) throw new Error('Database not initialized');
    const cur = db
        .prepare('SELECT thread_id FROM channel_mappings WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND is_active = 1')
        .get(platform, String(chatId), String(userId)) as { thread_id: string } | undefined;
    const rows = db
        .prepare(
            `SELECT t.id, t.title, t.metadata FROM chat_threads t
             WHERE t.prompt_app_id IS NULL AND COALESCE(t.is_incognito, 0) = 0
               AND NOT EXISTS (SELECT 1 FROM channel_mappings cm WHERE cm.thread_id = t.id AND COALESCE(cm.attached, 0) = 0)
               AND EXISTS (SELECT 1 FROM chat_messages m WHERE m.thread_id = t.id)
             ORDER BY t.updated_at DESC LIMIT 200`
        )
        .all() as Array<{ id: string; title: string; metadata: string | null }>;
    const out: ContinueThread[] = [];
    for (const r of rows) {
        if (out.length >= limit) break;
        let meta: Record<string, unknown> | null = null;
        try {
            const v = r.metadata ? JSON.parse(r.metadata) : null;
            if (v && typeof v === 'object') meta = v;
        } catch {
            /* unreadable metadata hides nothing */
        }
        if (hidden(r.title, meta)) continue;
        out.push({ id: r.id, title: r.title, current: r.id === cur?.thread_id });
    }
    return out;
}

/** Points the chat (this sender's mapping key) at threadId, as setActiveChannelMapping does, with the mapping marked attached. */
export function attachChannelToThread(platform: string, chatId: string, userId: string, threadId: string): void {
    const db = sqlite();
    if (!db) throw new Error('Database not initialized');
    const now = new Date().toISOString();
    const key = [platform, String(chatId), String(userId)];
    db.prepare('UPDATE channel_mappings SET is_active = 0, updated_at = ? WHERE platform = ? AND external_chat_id = ? AND external_user_id = ?').run(now, ...key);
    const res = db
        .prepare('UPDATE channel_mappings SET is_active = 1, attached = 1, updated_at = ? WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND thread_id = ?')
        .run(now, ...key, threadId);
    if (Number(res.changes) === 0) {
        db.prepare(
            'INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, attached, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, ?, ?)'
        ).run(databaseService.generateId(), ...key, threadId, now, now);
    }
}

/**
 * Whether a chat follows threadId by /continue: the thread is the app's, so a
 * bot leaves its workspace and model alone and does not fork it when busy.
 */
export function isAttachedThread(threadId: string | undefined): boolean {
    if (!threadId) return false;
    try {
        const db = sqlite();
        return !!db?.prepare('SELECT 1 FROM channel_mappings WHERE thread_id = ? AND attached = 1 LIMIT 1').get(threadId);
    } catch {
        return false;
    }
}

/** Whether a turn's source is this bot's: an attached thread's replies reach the chat only for the chat's own turns. */
export function sourceIsPlatform(source: unknown, platform: string): boolean {
    if (typeof source !== 'string' || !source) return false;
    if (platform === 'telegram') return source === 'telegram' || source === 'telegram-group';
    if (platform === 'feishu' || platform === 'lark') return source === 'feishu' || source === 'lark';
    return source === platform;
}

const GIST_MAX = 100;

/** The first non-empty line, light Markdown dropped, clamped. */
function oneLine(s: string): string {
    for (const raw of s.split('\n')) {
        const l = raw
            .trim()
            .replace(/^[#>*\-` ]+/, '')
            .trim()
            .replaceAll('**', '');
        if (!l) continue;
        const r = Array.from(l);
        return r.length > GIST_MAX ? r.slice(0, GIST_MAX).join('').trim() + '…' : l;
    }
    return '';
}

/** One line of the thread's last exchange: the start of the last top-level assistant text, else of the last user message. */
export function lastExchangeGist(threadId: string): string {
    const db = sqlite();
    if (!db) return '';
    const rows = db
        .prepare('SELECT message FROM chat_messages WHERE thread_id = ? AND parent_tool_call_id IS NULL ORDER BY created_at DESC, rowid DESC LIMIT 40')
        .all(threadId) as Array<{ message: string }>;
    let user = '';
    for (const r of rows) {
        let m: { role?: unknown; parts?: unknown };
        try {
            m = JSON.parse(r.message);
        } catch {
            continue;
        }
        if (!m || typeof m !== 'object' || !Array.isArray(m.parts)) continue;
        const texts: string[] = [];
        for (const p of m.parts as Array<Record<string, unknown>>) {
            if (p && p.type === 'text' && !p.parentToolCallId && typeof p.text === 'string' && p.text.trim()) texts.push(p.text);
        }
        const line = oneLine(texts.join('\n'));
        if (!line) continue;
        if (m.role === 'assistant') return line;
        if (m.role === 'user' && !user) user = line;
    }
    return user;
}

function titleOf(t: ContinueThread): string {
    return t.title.trim() ? t.title : 'Untitled';
}

function attachedText(lang: ContinueLang, t: ContinueThread, gist: string, more: boolean): string {
    if (lang === 'en') {
        let s = `✅ Continuing "${titleOf(t)}" from the Alma app.`;
        if (gist) s += `\nLast: ${gist}`;
        if (more) s += '\nAnother one: /continue list';
        return s;
    }
    let s = `✅ 已接上桌面对话: "${titleOf(t)}"`;
    if (gist) s += `\n上次：${gist}`;
    if (more) s += '\n换一个：/continue list';
    return s;
}

function listText(lang: ContinueLang, list: ContinueThread[]): string {
    const lines = list.map((t, i) => `${i + 1}. ${titleOf(t)}${t.current ? ' ✅' : ''}`).join('\n');
    return lang === 'en'
        ? `Recent conversations in the Alma app:\n\n${lines}\n\nSend /continue <number> to pick one.`
        : `Alma 桌面上最近的对话：\n\n${lines}\n\n发送 /continue <序号> 接着聊。`;
}

/** What a bot knows about the people who write to it. */
export interface ContinueWho {
    /** The owner's user id on this platform; empty when Alma was never told it. */
    owner?: string;
    /** The name USER.md keeps it under. */
    key?: string;
    /** The writer got here through a list of people the user keeps. */
    listed?: boolean;
}

/**
 * Whether userId may open the desktop's conversations: the owner; where Alma
 * does not know the owner, the people on the user's list, else the first
 * person who ever wrote to this bot directly.
 */
function mayContinue(platform: string, userId: string, who: ContinueWho): boolean {
    if (who.owner) return String(userId) === who.owner;
    if (who.listed) return true;
    const db = sqlite();
    if (!db) throw new Error('Database not initialized');
    const first = db
        .prepare("SELECT external_user_id FROM channel_mappings WHERE platform = ? AND external_user_id != 'group' ORDER BY created_at, rowid LIMIT 1")
        .get(platform) as { external_user_id: string } | undefined;
    return !first || first.external_user_id === String(userId);
}

function ownerOnlyText(lang: ContinueLang, key: string | undefined, userId: string): string {
    if (lang === 'en') {
        const s = "/continue opens the owner's conversations in the Alma app, so only the owner can use it.";
        return key ? `${s}\nIf that is you, ask Alma on your computer to add this to USER.md: ${key}: "${userId}"` : s;
    }
    const s = '/continue 会打开主人在 Alma 桌面上的对话，只有主人能用。';
    return key ? `${s}\n如果你就是主人，在电脑上让 Alma 把这一行写进 USER.md：${key}: "${userId}"` : s;
}

/**
 * /continue [n] for one chat: attaches the chat and returns the reply. A group is
 * refused: it would see the user's desktop history; who says whose direct message it is.
 */
export function runContinueCommand(
    lang: ContinueLang,
    platform: string,
    chatId: string,
    userId: string,
    args: string,
    isGroup: boolean,
    who: ContinueWho = {}
): string {
    if (isGroup) {
        return lang === 'en'
            ? '/continue works in a direct message with the bot, so your Alma conversations stay private.'
            : '/continue 只能在和机器人的私聊里用，桌面上的对话不会发到群里。';
    }
    if (!mayContinue(platform, userId, who)) return ownerOnlyText(lang, who.key, userId);
    const list = recentDesktopThreads(platform, chatId, userId, CONTINUE_CHOICES);
    if (list.length === 0) return lang === 'en' ? 'No conversations in the Alma app to continue yet.' : 'Alma 桌面上还没有可以接着聊的对话。';
    const arg = (args || '').trim();
    let pick = 1;
    if (arg) {
        const n = /^\d+$/.test(arg) ? Number(arg) : NaN;
        if (!Number.isInteger(n) || n < 1 || n > list.length) return listText(lang, list);
        pick = n;
    }
    const t = list[pick - 1];
    attachChannelToThread(platform, chatId, userId, t.id);
    return attachedText(lang, t, lastExchangeGist(t.id), list.length > 1 && !arg);
}

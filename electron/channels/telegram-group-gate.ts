import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';

/**
 * The groups the Telegram bot serves while a list of allowed users is set: those the owner or a listed user
 * let it in to, by inviting it or by addressing it there (an @mention, a reply to it). Anybody can add a bot to
 * a group, so being in one says nothing about who asked for it. The twin of server-go's
 * internal/telegrambridge/groupgate.go, on the same file: {"seeded": bool, "groups": [-100…]}.
 */
export class TelegramGroupGate {
    private ids: number[] | null = null;
    private seeded = false;

    constructor(private readonly file = path.join(os.homedir(), '.config', 'alma', 'groups', 'allowed.json')) {}

    private load(): number[] {
        if (this.ids) return this.ids;
        this.ids = [];
        try {
            const raw = JSON.parse(fs.readFileSync(this.file, 'utf-8'));
            this.seeded = raw?.seeded === true;
            if (Array.isArray(raw?.groups)) this.ids = raw.groups.filter((id: unknown) => typeof id === 'number');
        } catch {}
        return this.ids!;
    }

    has(chatId: number): boolean {
        return this.load().includes(chatId);
    }

    set(chatId: number, open: boolean): void {
        const ids = this.load();
        if (ids.includes(chatId) === open) return;
        this.ids = open ? [...ids, chatId] : ids.filter(id => id !== chatId);
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            fs.writeFileSync(`${this.file}.tmp`, JSON.stringify({ seeded: this.seeded, groups: this.ids }), { mode: 0o600 });
            fs.renameSync(`${this.file}.tmp`, this.file);
        } catch (err) {
            console.error('[TelegramBot] group list not saved:', err);
        }
    }

    /** Whether a group message is the bot's to read at all. */
    admits(msg: GateMessage, bot: { id?: number | null; username?: string | null }, trusted: (userId: number) => boolean): boolean {
        const chatId = msg.chat.id;
        const from = msg.from?.id ?? 0;
        // An invite decides it anew: a group left and joined again is the last inviter's.
        if (bot.id && msg.new_chat_members?.some(m => m.id === bot.id)) this.set(chatId, trusted(from));
        // A group that becomes a supergroup gets another id.
        if (msg.migrate_to_chat_id && this.has(chatId)) this.set(msg.migrate_to_chat_id, true);
        if (msg.migrate_from_chat_id && this.has(msg.migrate_from_chat_id)) this.set(chatId, true);
        if (this.has(chatId)) return true;
        const text = (msg.text || msg.caption || '').toLowerCase();
        const addressed =
            (!!bot.id && msg.reply_to_message?.from?.id === bot.id) ||
            (!!bot.username && text.includes(`@${bot.username.toLowerCase()}`));
        if (!addressed || !trusted(from)) return false;
        this.set(chatId, true);
        return true;
    }
}

export interface GateMessage {
    chat: { id: number };
    from?: { id: number };
    text?: string;
    caption?: string;
    new_chat_members?: { id: number }[];
    reply_to_message?: { from?: { id: number } };
    migrate_to_chat_id?: number;
    migrate_from_chat_id?: number;
}

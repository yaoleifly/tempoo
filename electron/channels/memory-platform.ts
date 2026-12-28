import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';

/**
 * The platform of a memory namespace ("platform:userId") when the chat has no
 * channel mapping to name it, from the shape of the [id:N] tag alone. The
 * Bots & Rooms Discord bots tag their messages but map no chat, and every
 * such id was filed under Telegram (Discord: 慕慕珍珍). A Discord id is a
 * snowflake of 17 digits or more; a Telegram user id is far shorter.
 */
export function memoryPlatformForId(mappedPlatform: string | undefined, id: string): string {
    if (mappedPlatform) return mappedPlatform;
    return /^\d{17,}$/.test(id) ? 'discord' : 'telegram';
}

/**
 * A display name safe to write into a message's "[From: name (@user) [id:N]
 * [msg:M]]" tag. Anyone may pick their own name, and "Ann [id:42]" read as
 * user 42. Mirrors SenderName in server-go/internal/memplatform/sendername.go.
 */
export function senderTagName(name: string): string {
    return name.replace(/\[/g, '(').replace(/\]/g, ')').replace(/[\r\n]/g, ' ');
}

const almaConfigDir = () => path.join(os.homedir(), '.config', 'alma');

function frontMatter(file: string): string | undefined {
    try {
        return fs.readFileSync(file, 'utf-8').match(/^---\n([\s\S]*?)\n---/)?.[1];
    } catch {
        return undefined;
    }
}

function platformIds(fm: string): string[] {
    const ids: string[] = [];
    const telegram = fm.match(/telegram_id:\s*"?(\d+)"?/);
    const discord = fm.match(/discord_id:\s*"?(\d+)"?/);
    if (telegram) ids.push(`telegram:${telegram[1]}`);
    if (discord) ids.push(`discord:${discord[1]}`);
    return ids;
}

/**
 * Resolve all platform:userId aliases for the same person by scanning people profiles.
 * E.g. if someone.md has telegram_id:12345 and discord_id:67890,
 * given "telegram:12345" returns ["telegram:12345", "discord:67890"].
 */
export function linkedUserIds(primaryUserId: string): string[] {
    try {
        const peopleDir = path.join(almaConfigDir(), 'people');
        if (!fs.existsSync(peopleDir)) return [primaryUserId];
        for (const file of fs.readdirSync(peopleDir).filter(f => f.endsWith('.md'))) {
            const fm = frontMatter(path.join(peopleDir, file));
            const ids = fm ? platformIds(fm) : [];
            if (ids.includes(primaryUserId) && ids.length > 1) return ids;
        }
    } catch {
        /* ignore */
    }
    return [primaryUserId];
}

/**
 * The owner's user ids ("platform:id"): USER.md's, and Settings → Telegram's
 * owner where it has none. Mirrors ownerIDs in
 * server-go/internal/memories/owner.go.
 */
export function ownerUserIds(telegramOwnerId?: string | number): string[] {
    const fm = frontMatter(path.join(almaConfigDir(), 'USER.md')) ?? '';
    const ids = platformIds(fm);
    const feishu = fm.match(/feishu_id:\s*"?([^"\s]+)"?/);
    if (feishu) ids.push(`feishu:${feishu[1]}`);
    if (telegramOwnerId && !ids.some(id => id.startsWith('telegram:'))) ids.push(`telegram:${telegramOwnerId}`);
    return ids;
}

/**
 * Whether the people of a channel turn may not change the owner's memories,
 * which are those of no user. Mirrors guest in
 * server-go/internal/memories/owner.go, where the why is.
 */
export function isMemoryGuest(users: string[], owners: string[], group: boolean): boolean {
    return users.some(u => {
        if (linkedUserIds(u).some(id => owners.includes(id))) return false;
        const platform = `${u.split(':')[0]}:`;
        return group || owners.some(id => id.startsWith(platform));
    });
}

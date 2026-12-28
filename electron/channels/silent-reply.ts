import { ALMA_NOTIFICATION_CLOSE, ALMA_NOTIFICATION_OPEN } from '../alma-notification-channel';

const SILENT_REPLY_RE = /^[\s"'`*_~([（【]*(?:(?:NO_REPLY|SILENT_REPLY)[\s"'`*_~([（【)\]）】。.]*)+$/i;

const CHANNEL_SOURCES: Record<string, true> = {
    feishu: true,
    lark: true,
    telegram: true,
    'telegram-group': true,
    discord: true,
    weixin: true,
    dingtalk: true,
    raft: true,
};

/**
 * Whether `text` is an explicit intentional-silence sentinel (`NO_REPLY` or
 * `SILENT_REPLY`, optionally wrapped in quotes, brackets, or light markdown,
 * once or several times over) that channel bridges must suppress instead of
 * posting.
 */
export function isSilentReply(text: string | null | undefined): boolean {
    if (typeof text !== 'string') return false;
    const trimmed = text.trim();
    if (!trimmed) return false;
    return SILENT_REPLY_RE.test(trimmed);
}

/**
 * The parts of a reply while a turn streams it. A bridge keeps the reply as one
 * string, so a part that says nothing but the sentinel has to be known by where
 * it starts: three of them went to a group as "NO_REPLYNO_REPLYNO_REPLY", and
 * one in front of an answer went out with it (Discord: doraemon).
 */
export class ReplyPart {
    /** The reply ahead of the part being written, and that part. */
    private before = '';
    private text = '';
    private message: string | undefined;

    /**
     * `reply` with `piece`, more of the given message, at its end; `starts` says
     * that it opens a new part. A part that is only the sentinel stays out of the
     * reply, unless there is nothing else in it: then the reply is that sentinel,
     * and `isSilentReply` knows it.
     */
    add(reply: string, message: string | undefined, piece: string, starts: boolean): string {
        if (reply !== this.reply()) {
            // The bridge has put another text in its place.
            this.before = reply;
            this.text = '';
        }
        if (starts || message !== this.message) {
            this.before = this.reply();
            this.text = '';
            if (isSilentReply(this.before)) this.before = '';
        }
        this.message = message;
        this.text += piece;
        return this.reply();
    }

    private reply(): string {
        return this.before.trim() && isSilentReply(this.text) ? this.before : this.before + this.text;
    }
}

/**
 * A stored reply's text: its parts joined by a newline and trimmed, without
 * those that are only the sentinel. One that says nothing else is the sentinel.
 */
export function joinReplyParts(texts: readonly string[]): string {
    const kept = texts.filter(text => !isSilentReply(text));
    return kept.join('\n').trim() || (texts.find(isSilentReply) ?? '').trim();
}

/**
 * Whether a `generation_error` message came from `LLM_EMPTY_STREAM` exhaustion
 * (suppressed in group chats so routine chatter never triggers error spam).
 */
export function isEmptyStreamError(rawError: string | null | undefined): boolean {
    if (typeof rawError !== 'string') return false;
    const lower = rawError.trim().toLowerCase();
    if (!lower) return false;
    return lower.includes('llm_empty_stream') || lower.includes('llm returned empty response');
}

/**
 * Whether a turn `source` originates from an external messaging channel bridge
 * where the model may intentionally stay silent.
 */
export function isChannelSource(source: string | null | undefined): boolean {
    return typeof source === 'string' && Object.prototype.hasOwnProperty.call(CHANNEL_SOURCES, source);
}

function hasClosedNotificationTag(text: string | null | undefined): boolean {
    if (typeof text !== 'string') return false;
    const openIdx = text.indexOf(ALMA_NOTIFICATION_OPEN);
    if (openIdx === -1) return false;
    return text.indexOf(ALMA_NOTIFICATION_CLOSE, openIdx + ALMA_NOTIFICATION_OPEN.length) !== -1;
}

/**
 * Whether a channel turn ended cleanly (`finishReason === 'stop'`) after
 * emitting only a stripped `<alma_notification>` block and no visible reply
 * text. That is intentional voluntary silence, not an upstream
 * `LLM_EMPTY_STREAM` failure.
 */
export function isSilentNotificationOnlyTurn(params: {
    finishReason?: string | null;
    outputTokens?: number | null;
    rawStepText?: string | null;
    notificationOverview?: string | null;
    isChannel: boolean;
}): boolean {
    if (!params.isChannel) return false;
    if (params.finishReason !== 'stop') return false;
    if (!params.notificationOverview && !hasClosedNotificationTag(params.rawStepText)) return false;
    if (typeof params.outputTokens === 'number' && params.outputTokens === 0) return false;
    return true;
}

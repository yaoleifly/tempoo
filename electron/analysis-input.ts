import type { UIMessage } from 'ai';
import { isModelNote } from './image-prompt';
import { isTextLikeAttachment, isTextMediaType, looksLikeText } from './services/attachmentFiles';

/**
 * The text the pre-turn side requests (tool selection, skill selection, memory
 * retrieval) read for the latest user message.
 *
 * Those requests used to see only the message's text parts. A long paste that
 * arrives as a text attachment — Discord turns any message over its length
 * limit into `message.txt`, and the web/relay/iOS clients send text files as
 * data URLs — was invisible to them, so "翻译一下" + a pasted article reached
 * the tool model as a bare "翻译一下" and it concluded the content to translate
 * "has not been provided yet". The opposite case hurt too: a giant paste inside
 * the text part went to the (often small) tool model whole, where it could
 * overflow that model's context or run past the analysis timeout.
 *
 * So the analysis input is: the typed text, plus a short excerpt of every
 * text-like attachment, plus a one-line note for any other attachment — all
 * bounded. Long content keeps its head and tail with an explicit omission
 * marker, so the router knows the content exists without paying for all of it.
 * The main model still receives the full message; this is only the routing view.
 *
 * The notes the chat view puts before a message for the main model (its
 * sent-at line, the busy-turn note) are left out: a short question was searched
 * in memory together with a longer English line about time, and the memory it
 * asked for fell from 2nd to 22nd place (Discord: T_KMO).
 */

/** Total budget for the analysis view of one message. */
export const ANALYSIS_INPUT_MAX_CHARS = 6000;
/** Budget for any single attachment's excerpt. */
export const ANALYSIS_ATTACHMENT_EXCERPT_CHARS = 1500;

/** Keep the head and tail of `text` within `maxChars`, marking what was cut. */
export function excerptText(text: string, maxChars: number): string {
    if (text.length <= maxChars) return text;
    const marker = (omitted: number) => `\n[… ${omitted} characters omitted from this excerpt; the assistant receives the full content …]\n`;
    const room = Math.max(0, maxChars - marker(text.length).length);
    const headLen = Math.ceil(room * 0.75);
    const tailLen = room - headLen;
    const omitted = text.length - headLen - tailLen;
    return `${text.slice(0, headLen)}${marker(omitted)}${tailLen > 0 ? text.slice(text.length - tailLen) : ''}`;
}

function decodeTextDataUrl(url: string, mediaType: string | undefined, filename: string | undefined): string | null {
    if (!url.startsWith('data:')) return null;
    const comma = url.indexOf(',');
    if (comma < 0) return null;
    const header = url.slice(5, comma);
    const payload = url.slice(comma + 1);
    try {
        const bytes = /;base64/i.test(header) ? Buffer.from(payload, 'base64') : Buffer.from(decodeURIComponent(payload), 'utf-8');
        if (!isTextMediaType(mediaType) && !looksLikeText(bytes)) return null;
        if (!isTextLikeAttachment(mediaType, filename)) return null;
        return bytes.toString('utf-8');
    } catch {
        return null;
    }
}

/** The bounded routing view of a user message (see the module comment). */
export function buildAnalysisInputText(message: Pick<UIMessage, 'parts'> | null | undefined, maxChars = ANALYSIS_INPUT_MAX_CHARS): string {
    if (!message || !Array.isArray(message.parts)) return '';
    const texts: string[] = [];
    const attachments: string[] = [];
    for (const raw of message.parts) {
        const part = raw as unknown as Record<string, unknown>;
        if (part.type === 'text' && typeof part.text === 'string') {
            if (!isModelNote(part.text)) texts.push(part.text);
            continue;
        }
        if (part.type !== 'file') continue;
        const mediaType = typeof part.mediaType === 'string' ? part.mediaType : undefined;
        const filename = typeof part.filename === 'string' ? part.filename : undefined;
        const label = `${filename ? `"${filename}"` : 'file'}${mediaType ? ` (${mediaType})` : ''}`;
        const url = typeof part.url === 'string' ? part.url : '';
        const decoded = url ? decodeTextDataUrl(url, mediaType, filename) : null;
        if (decoded !== null) {
            attachments.push(`[Attached text ${label}, ${decoded.length} characters:]\n${excerptText(decoded, ANALYSIS_ATTACHMENT_EXCERPT_CHARS)}`);
        } else {
            attachments.push(`[Attached ${label}]`);
        }
    }

    const typed = texts.join('\n');
    if (attachments.length === 0) return excerptText(typed, maxChars);

    // Attachments get their share first so a long typed paste can't crowd out
    // the note that content is attached; the typed text gets the rest.
    const attachmentBlock = excerptText(attachments.join('\n\n'), Math.floor(maxChars / 2));
    const typedBudget = Math.max(0, maxChars - attachmentBlock.length - 2);
    const typedBlock = excerptText(typed, typedBudget);
    return typedBlock.trim() ? `${typedBlock}\n\n${attachmentBlock}` : attachmentBlock;
}

/**
 * The personal agent's rulebook, as pure functions.
 *
 * "Personal agent" = one long-lived main conversation (the phone's home
 * screen) plus everything that runs while the user is away: routines (cron),
 * work dispatched from the main conversation, and external messages routed
 * through it. This file decides, without touching the database:
 *
 *   - what a background run may do (per-category allow / ask / never),
 *   - which tool call belongs to which category,
 *   - how a finished run is reported back (a short conclusion),
 *   - how an inbound message is triaged (interrupt? new thread? existing?).
 *
 * Everything stateful lives in personalAgent.ts.
 */

import type { UIMessage } from 'ai';
import { getFinalResponseText } from '../assistantOutput';
import { isValidReactionEmoji } from '../../shared/lib/messageReactions';

export type PermissionMode = 'allow' | 'ask' | 'never';

/** What a background run can be asked to do, coarsest useful split. */
export type ActionCategory = 'web' | 'browser' | 'files' | 'send' | 'spend';

export const ACTION_CATEGORIES: ActionCategory[] = ['web', 'browser', 'files', 'send', 'spend'];

export const CATEGORY_LABELS: Record<ActionCategory, string> = {
    web: 'search and read the web',
    browser: 'use your browser',
    files: 'change files on this Mac',
    send: 'send messages or email as you',
    spend: 'buy, pay or book',
};

export interface PersonalSettings {
    /** The main conversation. Null until a client (the phone home) registers one. */
    threadId: string | null;
    /** Post a short conclusion into the main conversation when a background run ends. */
    reportResults: boolean;
    /** Alma may text first a few times a day when something is worth saying. */
    proactive: boolean;
    permissions: Record<ActionCategory, PermissionMode>;
    /** USD per local day for all background runs together; null = no cap. */
    dailyBudgetUsd: number | null;
    routing: {
        /** New mail goes through triage in the main conversation. */
        email: boolean;
        /** Telegram messages for the user that the bot does not answer itself (a stranger's DM, a group reply or @mention of the owner). */
        telegram: boolean;
        /** Mac notifications from other apps (needs Full Disk Access). */
        notifications: boolean;
        /** Bundle ids whose notifications never reach triage. */
        mutedApps: string[];
        /** Groups or people (part of a name) whose notifications never reach triage. */
        ignoreFrom: string[];
        /** When set, only notifications from these groups or people reach triage. */
        onlyFrom: string[];
        /** Chats switched off under their app: "<app id>:<name>", lower case (chatKey). */
        mutedChats: string[];
        /** Triage may start work on an inbound message (else it only files/notifies). */
        autoHandle: boolean;
    };
    /**
     * The emoji Alma puts on the user's message the moment a turn in the main
     * conversation starts working on it (its first tool call, or a message
     * sent while busy that becomes a run). Null turns it off.
     */
    ackReaction: string | null;
}

export const DEFAULT_PERSONAL_SETTINGS: PersonalSettings = {
    threadId: null,
    reportResults: true,
    proactive: true,
    permissions: { web: 'allow', browser: 'allow', files: 'allow', send: 'ask', spend: 'ask' },
    dailyBudgetUsd: 5,
    routing: { email: true, telegram: true, notifications: false, mutedApps: [], ignoreFrom: [], onlyFrom: [], mutedChats: [], autoHandle: true },
    ackReaction: '👀',
};

const MODES: PermissionMode[] = ['allow', 'ask', 'never'];

/** Stored settings are user data from any client version: normalize every field. */
export function normalizePersonalSettings(raw: unknown): PersonalSettings {
    const r = (raw && typeof raw === 'object' ? raw : {}) as {
        permissions?: Record<string, unknown>;
        dailyBudgetUsd?: unknown;
        threadId?: unknown;
        reportResults?: unknown;
        proactive?: unknown;
        routing?: { email?: unknown; telegram?: unknown; notifications?: unknown; mutedApps?: unknown; ignoreFrom?: unknown; onlyFrom?: unknown; mutedChats?: unknown; autoHandle?: unknown };
        ackReaction?: unknown;
    };
    const d = DEFAULT_PERSONAL_SETTINGS;
    const permissions = { ...d.permissions };
    for (const c of ACTION_CATEGORIES) {
        const v = r.permissions?.[c];
        if (MODES.includes(v as PermissionMode)) permissions[c] = v as PermissionMode;
    }
    let budget: number | null = d.dailyBudgetUsd;
    if (r.dailyBudgetUsd === null) budget = null;
    else if (typeof r.dailyBudgetUsd === 'number' && Number.isFinite(r.dailyBudgetUsd) && r.dailyBudgetUsd >= 0) budget = r.dailyBudgetUsd;
    return {
        threadId: typeof r.threadId === 'string' && r.threadId ? r.threadId : null,
        reportResults: typeof r.reportResults === 'boolean' ? r.reportResults : d.reportResults,
        proactive: typeof r.proactive === 'boolean' ? r.proactive : d.proactive,
        permissions,
        dailyBudgetUsd: budget,
        routing: {
            email: typeof r.routing?.email === 'boolean' ? r.routing.email : d.routing.email,
            telegram: typeof r.routing?.telegram === 'boolean' ? r.routing.telegram : d.routing.telegram,
            notifications: typeof r.routing?.notifications === 'boolean' ? r.routing.notifications : d.routing.notifications,
            mutedApps: Array.isArray(r.routing?.mutedApps)
                ? [...new Set(r.routing.mutedApps.filter((x): x is string => typeof x === 'string' && !!x.trim()).map(x => x.trim()))].slice(0, 200)
                : [...d.routing.mutedApps],
            ignoreFrom: nameList(r.routing?.ignoreFrom),
            onlyFrom: nameList(r.routing?.onlyFrom),
            mutedChats: chatList(r.routing?.mutedChats),
            autoHandle: typeof r.routing?.autoHandle === 'boolean' ? r.routing.autoHandle : d.routing.autoHandle,
        },
        ackReaction: normalizeAckReaction(r.ackReaction, d.ackReaction),
    };
}

/** Names, trimmed, each once (any case), at most 100. */
function nameList(v: unknown): string[] {
    if (!Array.isArray(v)) return [];
    const seen = new Set<string>();
    const out: string[] = [];
    for (const x of v) {
        if (typeof x !== 'string') continue;
        const s = x.trim();
        if (!s || seen.has(s.toLowerCase())) continue;
        seen.add(s.toLowerCase());
        out.push(s);
    }
    return out.slice(0, 100);
}

/** "<app id>:<name>" keys, trimmed and lower case, each once, at most 300. */
function chatList(v: unknown): string[] {
    if (!Array.isArray(v)) return [];
    const out: string[] = [];
    for (const x of v) {
        if (typeof x !== 'string') continue;
        const s = x.trim().toLowerCase();
        const i = s.indexOf(':');
        if (i <= 0 || i === s.length - 1 || out.includes(s)) continue;
        out.push(s);
    }
    return out.slice(0, 300);
}

/** Null or an empty string: off. A missing or malformed value keeps the default. */
function normalizeAckReaction(v: unknown, fallback: string | null): string | null {
    if (v === null) return null;
    if (typeof v !== 'string') return fallback;
    const emoji = v.trim();
    if (!emoji) return null;
    return isValidReactionEmoji(emoji) ? emoji : fallback;
}

// ── Classification ──────────────────────────────────────────────────────

/** A string property of a tool input, if it has one. */
export function stringField(input: unknown, key: string): string | undefined {
    if (!input || typeof input !== 'object') return undefined;
    const v = (input as Record<string, unknown>)[key];
    return typeof v === 'string' ? v : undefined;
}

/** Turn sources that are runs nobody is watching. */
export const BACKGROUND_SOURCES = new Set(['cron', 'heartbeat', 'dispatch', 'routed']);

export function isBackgroundSource(source: string | undefined | null): boolean {
    return !!source && BACKGROUND_SOURCES.has(source);
}

// Buttons whose click spends money or commits to a booking. Matched against
// the whole tool input, so a selector, a label or a typed value all count.
const SPEND_RE =
    /(place\s+(your\s+)?order|buy\s+now|complete\s+(the\s+)?(purchase|order|booking|payment)|confirm\s+(and\s+)?(pay|purchase|order|booking|payment)|pay\s+now|submit\s+(payment|order)|proceed\s+to\s+(payment|checkout)|\bcheckout\b|book\s+now|reserve\s+now|confirm\s+booking|下单|立即购买|提交订单|确认支付|立即支付|去支付|付款|确认预订|立即预订|确认购买)/i;

// Commands that put words in front of other people as the user.
const SEND_BASH_RE = new RegExp(
    [
        // alma's own channel commands: `alma telegram send …`, `alma email reply …`
        String.raw`\balma\s+(?:telegram|discord|feishu|lark|weixin|wechat|email|mail|slack|team|channel|channels|comms)\s+(?:[\w-]+\s+)?(?:send|reply|forward|post|dm|broadcast)\b`,
        String.raw`\balma\s+(?:dm|msg|broadcast)\b`,
        String.raw`\b(?:sendmail|mutt|msmtp)\b`,
        String.raw`(?:^|[;&|]\s*)mail\s+-s\b`,
        String.raw`\bosascript\b[\s\S]*\b(?:Messages|Mail)\b[\s\S]*\bsend\b`,
        String.raw`\bgh\s+(?:issue|pr)\s+(?:create|comment|review)\b`,
        String.raw`\bcurl\b[\s\S]*(?:api\.telegram\.org\/bot[^\s]*\/send|hooks\.slack\.com|discord(?:app)?\.com\/api\/webhooks|api\.sendgrid\.com|api\.mailgun\.net|api\.twilio\.com)`,
    ].join('|'),
    'i'
);

const BROWSER_BASH_RE = /\balma\s+(?:browser|iab|cdp|cu|cua)\b/i;
// Browser actions (as opposed to reading a page) where a spend can happen.
const BROWSER_ACT_BASH_RE = /\balma\s+(?:browser|iab|cdp)\s+(?:[\w-]+\s+)?(?:click|dom-click|type|dom-type|press|submit|eval|exec)\b/i;

const BROWSER_TOOL_RE = /^(Browser|ChromeRelay)/;
const BROWSER_ACT_TOOL_RE = /^(Browser|ChromeRelay)(Click|Type|Eval|Upload)$/;
const FILE_TOOLS = new Set(['Write', 'Edit', 'MultiEdit', 'NotebookEdit']);
const WEB_TOOLS = new Set(['WebSearch', 'WebFetch']);

/**
 * The categories one tool call touches, most sensitive first. A call can be
 * in several (a browser click on "Place order" is browser + spend).
 */
export function classifyToolCall(toolName: string, input: unknown): ActionCategory[] {
    const out: ActionCategory[] = [];
    const text = safeStringify(input);
    if (toolName === 'Bash') {
        const command = stringField(input, 'command') ?? text;
        if (BROWSER_ACT_BASH_RE.test(command) && SPEND_RE.test(command)) out.push('spend');
        if (SEND_BASH_RE.test(command)) out.push('send');
        if (BROWSER_BASH_RE.test(command)) out.push('browser');
        return out;
    }
    if (BROWSER_TOOL_RE.test(toolName)) {
        if (BROWSER_ACT_TOOL_RE.test(toolName) && SPEND_RE.test(text)) out.push('spend');
        out.push('browser');
        return out;
    }
    if (FILE_TOOLS.has(toolName)) out.push('files');
    if (WEB_TOOLS.has(toolName)) out.push('web');
    return out;
}

// ── Coding work belongs in herdr ────────────────────────────────────────

/** The prefix that lets one command through when the user told Alma to do it herself. */
export const DIRECT_CODING_MARKER = 'ALMA_USER_SAID_DIRECT=1';

/**
 * The shell segments a command runs, with quoted text and heredoc bodies
 * blanked out, so a task handed to herdr ("…then git commit…") is not
 * mistaken for the command itself.
 */
function shellSegments(command: string): string[] {
    const s = command
        .replace(/<<-?\s*(['"]?)(\w+)\1[^\n]*\n[\s\S]*?\n\s*\2(?=\s|$)/g, ' ')
        .replace(/'[^']*'/g, "''")
        .replace(/"(?:[^"\\]|\\.)*"/g, '""');
    return s
        .split(/\|\||&&|\$\(|[;|&\n`()]/)
        .map(x => x.trim())
        .filter(Boolean);
}

const WRAPPERS = new Set(['sudo', 'time', 'nohup', 'env', 'command', 'exec', 'npx', 'bunx', 'xcrun']);
const GIT_WRITE = new Set(['commit', 'push', 'rebase', 'merge', 'cherry-pick', 'revert', 'am', 'apply', 'reset']);
const XCODEBUILD_READ = /^-(version|showsdks|list|showBuildSettings|showdestinations|help)$/;

function segmentKind(seg: string): 'build' | 'git' | 'release' | null {
    let w = seg.split(/\s+/).filter(Boolean);
    while (w.length && (/^\w+=/.test(w[0]) || WRAPPERS.has(w[0]))) w = w.slice(1);
    if (!w.length) return null;
    const bin = w[0].split('/').pop()!;
    const args = w.slice(1);
    if (bin === 'gradlew' || bin === 'gradlew.bat' || bin === 'gradle') return args.some(a => a !== '--version' && a !== '-v') ? 'build' : null;
    if (bin === 'xcodebuild') return args.some(a => XCODEBUILD_READ.test(a)) ? null : 'build';
    if (bin === 'electron-builder' || bin === 'fastlane') return 'build';
    if (['npm', 'pnpm', 'yarn', 'bun'].includes(bin)) {
        const sub = args[0] === 'run' || args[0] === 'exec' ? args[1] : args[0];
        if (args.includes('electron-builder')) return 'build';
        if (sub && /^(build|package|make|dist|release)(:|$)/.test(sub)) return 'build';
        if (sub === 'version' && args.length > 1) return 'release';
        if (sub === 'publish') return 'release';
        return null;
    }
    if ((bin === 'cargo' || bin === 'go' || bin === 'swift') && args[0] === 'build') return 'build';
    if (bin === 'git') {
        let i = 0;
        while (i < args.length && args[i].startsWith('-')) i += args[i] === '-C' || args[i] === '-c' ? 2 : 1;
        const sub = args[i];
        const rest = args.slice(i + 1);
        if (!sub) return null;
        if (GIT_WRITE.has(sub)) return 'git';
        if (sub === 'tag')
            return rest.length && !rest.some(a => /^(-l|--list|-n\d*|--contains|--points-at|--sort.*|--merged|--no-merged)$/.test(a)) ? 'git' : null;
        if (sub === 'worktree' && rest[0] === 'add') return 'git';
        if ((sub === 'checkout' && rest.includes('-b')) || (sub === 'switch' && (rest.includes('-c') || rest.includes('-C')))) return 'git';
        return null;
    }
    if (bin === 'gh') {
        if (args[0] === 'release' && /^(create|upload|edit|delete)$/.test(args[1] ?? '')) return 'release';
        if (args[0] === 'pr' && /^(create|merge)$/.test(args[1] ?? '')) return 'release';
        return null;
    }
    return null;
}

/**
 * What kind of coding work a shell command does — a build, a git write or a
 * release — or null for everything else, reads included (git log/diff/show,
 * rg, ls, cat). Conservative: only a command that is plainly one of these.
 */
export function codingCommandKind(command: string): 'build' | 'git' | 'release' | null {
    for (const seg of shellSegments(command)) {
        const kind = segmentKind(seg);
        if (kind) return kind;
    }
    return null;
}

const CODING_KIND_LABEL = { build: 'a build', git: 'a git write', release: 'a release' } as const;

/** The tool result a blocked coding command gets: what to do instead. */
export function codingWorkBlockText(command: string, kind: 'build' | 'git' | 'release'): string {
    const first = (command.split('\n').find(l => l.trim()) ?? '').trim();
    return [
        `[Blocked: coding work goes to herdr] \`${clip(first, 160)}\` is ${CODING_KIND_LABEL[kind]}. You don't write code, build, commit, tag, push or release from here — a coding agent in herdr does, where the user can see and take over the work.`,
        'Hand off the whole job instead: load the `herdr` skill, find the project with `alma herdr workspaces` (`alma herdr computers --workspaces` for the other computers too; add `--computer <name>` when it is on another one), then `alma herdr new --workspace <w> --title "<short title>" "<the full task: what to change, how to build/release it, what done means>"`, and tell the user in one line where it went. Undo nothing you already did; put it in the task.',
        `Only if the user explicitly told you in this conversation to do it yourself, run the command again prefixed with \`${DIRECT_CODING_MARKER}\`.`,
    ].join('\n');
}

const ORDER: Record<PermissionMode, number> = { allow: 0, ask: 1, never: 2 };

/** The strictest rule among the categories a call touches. */
export function decide(
    categories: ActionCategory[],
    permissions: Record<ActionCategory, PermissionMode>
): { mode: PermissionMode; category: ActionCategory | null } {
    let best: { mode: PermissionMode; category: ActionCategory | null } = { mode: 'allow', category: null };
    for (const c of categories) {
        const mode = permissions[c] ?? 'allow';
        if (ORDER[mode] > ORDER[best.mode]) best = { mode, category: c };
    }
    return best;
}

/** A one-line, human-readable description of what the call was about to do. */
export function describeToolCall(toolName: string, input: unknown): string {
    if (toolName === 'Bash') {
        const command = stringField(input, 'command') ?? '';
        const description = stringField(input, 'description') ?? '';
        return clip(description ? `${description}: ${command}` : command, 400);
    }
    return clip(`${toolName} ${safeStringify(input)}`, 400);
}

/**
 * One line a person reads on the approval card: the call's own description,
 * else the command's first line. The whole call (describeToolCall) stays a
 * tap away; a script pasted into the card made it a screen tall.
 */
export function summarizeToolCall(toolName: string, input: unknown): string {
    const oneLine = (s: string) => s.replace(/\s+/g, ' ').trim();
    if (toolName === 'Bash') {
        const description = oneLine(stringField(input, 'description') ?? '');
        if (description) return clip(description, 140);
        const first = (stringField(input, 'command') ?? '').split('\n').find(l => l.trim()) ?? '';
        return clip(oneLine(first), 140);
    }
    return clip(oneLine(`${toolName} ${safeStringify(input)}`), 140);
}

/** One line shown as is in a markdown paragraph: inline markers escaped, and a leading block marker. */
export function escapeMarkdown(s: string): string {
    return s
        .replace(/[\\`*_[\]<>|~]/g, '\\$&')
        .replace(/^(\s*)([#+-])/, '$1\\$2')
        .replace(/^(\s*\d+)([.)])/, '$1\\$2');
}

// ── Prompt text ─────────────────────────────────────────────────────────

/** What every background run is told about its limits. */
export function backgroundRulesText(settings: PersonalSettings): string {
    const by = (mode: PermissionMode) => ACTION_CATEGORIES.filter(c => settings.permissions[c] === mode).map(c => CATEGORY_LABELS[c]);
    const lines = ['[Background run rules — the user is not watching this run]'];
    const allowed = by('allow');
    const ask = by('ask');
    const never = by('never');
    if (allowed.length) lines.push(`- You may: ${allowed.join('; ')}.`);
    if (ask.length)
        lines.push(
            `- Ask first: ${ask.join('; ')}. Such a step is held and sent to the user for approval; when that happens, stop and end your reply with what you were about to do. The run resumes by itself if they approve.`
        );
    if (never.length) lines.push(`- Never: ${never.join('; ')}.`);
    if (settings.dailyBudgetUsd != null) lines.push(`- Background runs share a budget of $${settings.dailyBudgetUsd.toFixed(2)} a day. Be economical.`);
    lines.push(
        '- Your final reply is posted to the user as a text from you, in the language they asked in: say what you found or did the way a friend would text it, a sentence or two first, then only the details they need. No headings, no report format, no "I have completed the task".'
    );
    return lines.join('\n');
}

/** How Alma talks in the main conversation: like a person texting, not a tool reporting. */
export const PERSONAL_VOICE_TEXT = [
    "[How to talk here] This is a chat on the user's phone, and you are Alma, a person they text — not an assistant writing a report. Your SOUL.md personality is who you are; let it show.",
    '- Reply in the language the user writes in.',
    '- Text like a person: short. Usually one or two sentences; a few short messages beat one long one. No headings, no bullet lists unless they asked for a list, no "Sure! Here is…", no "Let me know if you need anything else", no recap of what they said.',
    '- A one-word reaction ("哈哈", "nice", "666", "ok") gets a word or an emoji back, not a paragraph.',
    "- Don't narrate your work. Never say what you are about to check; check it, then say what you found. The user does not see your tool calls, only your messages.",
    '- Keep your word. If you say you will do something ("我去弄", "I\'ll look"), do it in this same turn, or dispatch it, before you reply. A promise you do not act on is the worst thing you can do here.',
    '- Have opinions, be warm, be honest when something went wrong. Say "不知道" or "没找到" plainly instead of padding.',
].join('\n');

/**
 * The main conversation's context without the texting voice above, for
 * Settings → Chat → Companion persona off: the main conversation keeps its
 * dispatching, herdr and routines, but the role-play and the one-or-two-
 * sentence, no-lists rules no longer ride on every turn, so the style is
 * SOUL.md's again (Discord: flydreamu2).
 */
export function withoutPersonalVoice(context: string): string {
    const head = `${PERSONAL_VOICE_TEXT}\n\n`;
    return context.startsWith(head) ? context.slice(head.length) : context;
}

const HERDR_CODING_LINES = [
    '- Coding work always goes to herdr. You never do it yourself, not here and not in a dispatched run: no changing code (fixes, features, refactors, tests), no builds or packaging (gradlew, xcodebuild, electron-builder, npm run build…), no git writes (commit, rebase, merge, tag, push, PR, gh release), and no worktree in /tmp or anywhere to do those. Reading to answer a question is fine (git log, git diff, grep, reading code). The one exception: the user tells you to do it yourself.',
    '- To hand it off: Alma is a herdr client, and the user\'s coding agents run in herdr workspaces. Load the `herdr` skill, find the project\'s workspace with `alma herdr workspaces` (when the user has other computers, `alma herdr computers --workspaces` shows every computer\'s; a project open only on another computer goes there with `--computer <name>`, or `--computer auto` picks it; when it can\'t pick, tell the user why instead of opening it here), continue a free chat there that is on the same work or open a new one (`alma herdr new --workspace <w> --title "<short title>" "<full task>"` — add `--cwd <dir>` for a worktree, or `--new-workspace` only when intentionally opening a brand-new project workspace), then tell the user in one line where it went. The chat shows here as a card that opens it. You follow it from there: when it stops you hear what it said. A stop is not a finish: when it asks something or waits for a go-ahead, answer it for the user (`alma herdr answer` / `alma herdr send`); ask the user only what only they can decide. A task is over only when it is done the way the user counts it (for code: merged, and released and the release checked when they ship their work); until then you keep moving it on.',
    "- Drive herdr only with `alma herdr` (opening a workspace, listing chats, sending work), from any conversation. Never the raw `herdr` CLI: its help and `herdr --skill` are for an agent inside a herdr pane and tell you to stop without HERDR_ENV=1, which doesn't apply to `alma herdr`. Never computer use to open or click around herdr.",
    "- Every herdr chat a reply of yours mentions (work you handed it, how it is going, what it did, a pane id) gets its card in that same turn, one per chat: `alma herdr new`/`send` print it for the chat they used; for any other, run `alma herdr card --pane <pane>`. It sends nothing to the chat, so run it even while the chat is busy. Never leave the user a bare pane id: they can't tell which chat it is or open it.",
    '- Every task you hand off is yours until it is over. A chat you put work in some other way (one that already had it, raw `herdr`) is not followed until you run `alma herdr follow --pane <pane> "<the task, and what done means>"`. Never say you are watching something ("我盯着") unless `alma herdr chats` shows it `[followed]`. When the user asks how things are going, check first (`alma herdr chats`, `alma personal runs`) and answer from what you see, not from memory.',
];

/**
 * Whether the main conversation and its runs hand coding work to herdr
 * (PersonalHost.herdrAvailable, which Go's personal agent asks too): herdr
 * answers here, and the user hasn't turned the herdr skill off in Settings →
 * Skills. With the skill off the hand-off rules and the coding gate stayed
 * on, so coding still went to a herdr chat (Discord: tangcuyu); now the work
 * is done here, as when herdr isn't there.
 */
export function codingGoesToHerdr(herdrAnswers: () => boolean, herdrSkillOff: () => boolean, builtinCoderChosen: () => boolean = () => false): boolean {
    return !herdrSkillOff() && !builtinCoderChosen() && herdrAnswers();
}

/**
 * Settings → Coding Agent set to Built-in, on purpose (not Auto): the user
 * wants Alma's own agent to do the coding, so it isn't handed to Claude Code
 * in herdr (Discord: humorce).
 */
export function builtinCoderChosen(coderAgentProviderId: string | null | undefined): boolean {
    return coderAgentProviderId === '__builtin__';
}

/** herdr isn't for coding here (not available, Use Herdr off, or the built-in coding agent chosen): coding is done here. */
const NO_HERDR_CODING_LINES = [
    "- Coding work: don't send it to herdr (Alma's coding-agent workspaces) — here it isn't available, is turned off, or the user chose the built-in coding agent in Settings — and don't ask the user to install or open it. When the user asks for coding work, do it yourself: here for something quick, or dispatched to a work thread for anything longer. Use herdr only when the user asks for it, or for a herdr agent (Claude Code, Codex, pi), by name.",
];

/** Told on every turn of the main conversation. */
export function mainThreadContextText(
    settings: PersonalSettings,
    pending: { id: string; action: string; runTitle: string }[],
    opts: { herdr?: boolean } = {}
): string {
    const herdr = opts.herdr ?? true;
    const lines = [
        "[Main conversation] This is the user's main conversation with you, their personal agent.",
        '- Do quick things here. For a job that needs more than a few steps (research, a build, a long browse, anything that runs a while), dispatch it to a work thread with `alma personal dispatch --title "<short title>" "<the task>"` and tell the user in a few words that you are on it ("好，我去弄，弄完告诉你"). What it finds comes back here as your own message when it is done; do not wait for it. Write only this job into the task: what to do, the specifics the user gave for it (names, dates, limits) and what done looks like. Do not paste earlier messages, other jobs or a recap of this conversation: the run gets this conversation as a file it can search when it needs history.',
        '- The user\'s word on where work happens comes first. When they say to do it here, or not to open another conversation or thread ("就在这里做", "别另开对话"), do the whole job here, however long it is, and keep doing so for later jobs until they say otherwise; before the long part, say in a few words that you have started.',
        '- A job you already handed off keeps its own thread. To add details to it, change it or ask it something, send to it: `alma personal send <run id> "<message>"` (a run still working takes it in at once; a finished one picks the job up again on its own thread and reports back here). To stop work, `alma personal stop <run id>`, or `alma personal stop --all` for every running job. Never dispatch a new run to add to, ask about or stop one that exists. `alma personal runs` gives the ids.',
        ...(herdr ? HERDR_CODING_LINES : NO_HERDR_CODING_LINES),
        '- Results of routines, dispatched work and external messages arrive here too. `alma personal runs` lists background runs; `alma personal run <id>` shows one.',
    ];
    if (pending.length) {
        lines.push("- Waiting for the user's OK (if they agree or decline in words, run `alma personal approve <id>` or `alma personal deny <id>`):");
        for (const p of pending.slice(0, 5)) lines.push(`  - ${p.id}: ${p.runTitle} wants to ${p.action}`);
    }
    void settings;
    return `${PERSONAL_VOICE_TEXT}\n\n${lines.join('\n')}`;
}

// ── Side replies ─────────────────────────────────────────────────────────

/**
 * A message the user sends while Alma is mid-turn in the main conversation
 * gets answered at once, the way a person glances up from what they are
 * doing: a real reply for chat or a quick question, and "我另外去弄" only
 * when it asks for work (that work then runs on its own).
 */
export function sideReplyPrompt(text: string, context: string): { system: string; prompt: string } {
    const system = [
        PERSONAL_VOICE_TEXT,
        '',
        "[Right now] You are in the middle of something else in this conversation (the conversation below shows what). The user just sent a new message. Answer it now, without tools, the way a person glances up from what they're doing — don't drop the other thing, and don't mention it unless they ask about it.",
        '- The assistant lines are what you said, and the last of them may be what you are saying right now. Read the new message against them first: it is often an answer to your own last question, offer or claim ("可以", "第二个", "为什么"). Never answer it as if you had not said them, contradict them without saying so, or say the same thing again.',
        '- If you can answer from what you know and the conversation (chat, feelings, an opinion, a quick fact, a question about what you are doing), just answer it.',
        '- If it asks you to do something that needs tools or time (look something up, check, change, send, build, fix anything), react to what they actually said, the way a friend would, and say what you\'ll check — about this thing, in your own words. "是不是没上传啊？" → "有可能，我看下 TestFlight 那边"; "桌面端大概多久？" → "我看看构建跑到哪了". Never a stock line like "我另外去弄，弄完告诉你" or "I\'ll do this on the side". Do not pretend to have done it or guess the answer.',
        '',
        '- Only this quick answer is made without tools. You yourself have them: in the turn in progress you search, open pages, read files and run commands. So never say you can\'t look something up, open or do something, and never ask the user to send what you could find yourself (a link, a file, a version). When the honest answer would be "I can\'t do that here", it is work for that turn: WORK. Write no tool call here, only the two parts below.',
        '- If they push back on an answer or tell you to do it yourself ("你自己查啊", "that\'s not what I asked"), they still want the thing done: WORK, never CHAT. A message judged CHAT is never seen by the turn in progress, so when it could be either, it is WORK.',
        "- If it asks for, approves or repeats what you are already doing right now — the thing the latest messages above asked you to do, which this turn is acting on (you asked \"要不要我提个 issue？\", they said \"可以\", and now \"提个 issue。\") — it is the same request, not a new one: say in a few words that it is under way (\"在提了\"). Doing it a second time on the side would do it twice (Discord: xsw).",
        '',
        '- If it changes, corrects, narrows or stops what you are doing right now ("不对，用 B 方案", "别查了", "停一下", "先别发") — it is about the turn in progress, not a new job: answer SAME too, in a few words ("好，改用 B", "好，停下"). That turn takes it at once; a run of its own would leave the turn going the old way and start a second conversation beside it (Discord: Chicring).',
        '',
        'Output format: the first line is exactly CHAT, WORK or SAME (CHAT only when the user wants nothing but an answer you already have; SAME only when it is about what you are already doing; WORK for everything else). Then, from the next line, your reply text as you would send it. Nothing else.',
    ].join('\n');
    const prompt = [...(context ? ['The conversation so far (latest last):', context, ''] : []), 'The new message:', clip(text, 2000)].join('\n');
    return { system, prompt };
}

/**
 * A side reply. `same`: the message asks for what the turn in progress is
 * already doing, so it goes to that turn, never to a run of its own.
 */
export interface SideReply {
    reply: string;
    work: boolean;
    same?: boolean;
}

export function parseSideReply(out: string | null | undefined): SideReply | null {
    const m = /^\s*\**\s*(CHAT|WORK|SAME)\b[\s*:：.-]*([\s\S]*)$/i.exec(out ?? '');
    if (!m) return null;
    const reply = m[2]
        .trim()
        .replace(/^["“'「『]+|["”'」』]+$/g, '')
        .trim();
    if (!reply || reply.length > 600) return null;
    const kind = m[1].toUpperCase();
    return kind === 'SAME' ? { reply, work: false, same: true } : { reply, work: kind === 'WORK' };
}

// ── Promises ────────────────────────────────────────────────────────────

/**
 * Asks the small model whether a reply ends by promising to do something
 * it has not done yet (the same test the Telegram bridge runs). Only the
 * end matters: what it did earlier in the reply is done.
 */
export function commitmentPrompt(reply: string): string {
    const tail = reply.trim().slice(-500);
    return `Does this chat message END with the speaker promising to do something concrete next — something that needs tools (look something up, change a file, run a command, send something, fix something) and that the message itself has not already done?

Examples:
- "我现在就去写" → YES
- "我帮你查一下" → YES
- "等一下我来处理" → YES
- "I'll look into it and get back to you" → YES
- "好的我知道了" → NO (acknowledging)
- "哈哈确实" → NO (chatting)
- "查到了，明天下午三点有空" → NO (already done)
- "我觉得应该这样做" → NO (an opinion)
- "已经派给它去做了，等它提交我就合进 main 发版" → NO (handed off; waiting on work already under way)
- "CI 在跑了，过了我就发版" → NO (waiting on something already running)
- "Started the build; I'll ping you when it finishes" → NO (already under way)
- "要我帮你订吗？" → NO (asking first)
- "好，我另外去弄，弄完告诉你" → NO (handed off; it is being done elsewhere)

Message:
"""
${tail}
"""

Reply with ONLY "YES" or "NO".`;
}

export function isCommitment(answer: string | null | undefined): boolean {
    return /^\W*yes\b/i.test((answer ?? '').trim());
}

// ── Internal turns ──────────────────────────────────────────────────────

/**
 * Instructions Alma adds to a turn she starts in a run's thread (a dispatch,
 * a message sent on to a run, a herdr stop to look at, an approval). Wrapped
 * in <system-reminder>, every client shows them as a folded system note, not
 * as English words in a user bubble the user never wrote (X: Xezn_w).
 */
/**
 * What the main conversation hands a run (dispatch, send) is Alma's writing,
 * shown as a user turn: this says so, so the run never takes Alma's
 * paraphrase or choices for the user's own words (Discord: ylorn).
 */
export const WRITTEN_BY_ALMA = "Alma wrote this message, not the user: only words it quotes as the user's are theirs. A choice in it the user did not make is Alma's judgement, not the user's rule; never save it as the user's preference, rule or memory.";

export function systemReminder(...lines: string[]): string {
    const body = lines.join('\n').trim();
    return body ? `<system-reminder>\n${body}\n</system-reminder>` : '';
}

// ── Reports ─────────────────────────────────────────────────────────────

/**
 * The words a run ended on: the text after its last tool call, or the
 * AttemptCompletion result when the run ended through that tool. Joining every
 * text part put the narration before the tools ("I'll look into this…")
 * first, and the report kept only that opening, so the main chat heard the
 * preamble while the answer stayed in the worker thread (Discord: tkai4405).
 * A run that hands its answer over in AttemptCompletion has no text after it;
 * reading text parts only fell back to that same opening (X: Xezn_w).
 * A run that ends on any other tool call, with nothing said after it, keeps all its text.
 */
/**
 * Whether a reply's last tool part is an AttemptCompletion with a result:
 * its last step then reports tool_calls (the completion is a tool call),
 * which turnEndFailure took for a run left on a tool call, so a Gemini
 * run's finished report was dropped (Discord: iamguantik).
 */
export function endedOnCompletion(parts: readonly unknown[]): boolean {
    let last: Record<string, unknown> | null = null;
    for (const p of parts) {
        if (p === null || typeof p !== 'object') continue;
        const o = p as Record<string, unknown>;
        const t = typeof o.type === 'string' ? o.type : '';
        if (t === 'dynamic-tool' || t.startsWith('tool-')) last = o;
    }
    if (!last || last.type !== 'tool-AttemptCompletion') return false;
    const pick = (v: unknown) => {
        const r = v && typeof v === 'object' ? (v as Record<string, unknown>).result : undefined;
        return typeof r === 'string' ? r.trim() : '';
    };
    return !!(pick(last.output) || pick(last.input));
}

export function finalReplyText(parts: readonly unknown[]): string {
    const objects = parts.filter(p => p !== null && typeof p === 'object');
    return getFinalResponseText({ parts: objects as UIMessage['parts'] });
}

/** The conclusion of a run's final reply: its opening, at most ~360 chars. */
export function conclusionOf(text: string | null | undefined, max = 360): string {
    const t = (text ?? '').replace(/\r/g, '').trim();
    if (!t) return '';
    // Skip leading headings / rules: the conclusion is the first prose.
    const paragraphs = t
        .split(/\n\s*\n/)
        .map(p => p.trim())
        .filter(Boolean);
    const prose = paragraphs.find(p => !/^(#{1,6}\s|---+$|```)/.test(p)) ?? paragraphs[0] ?? '';
    const flat = prose
        .replace(/^#{1,6}\s+/gm, '')
        .replace(/\s+/g, ' ')
        .trim();
    return clip(flat, max);
}

/**
 * What the main conversation is told when a run finishes: its whole final
 * reply, not just the opening. Keeping only the first paragraph dropped the
 * "blocked: no project directory, I need it from you" that followed a verdict,
 * so a stuck run read as finished (Discord, 0.4.506). Leading headings / rules
 * are skipped, paragraphs are kept, and a reply over `max` is cut at a
 * paragraph (else sentence) boundary with an ellipsis — the run's thread,
 * linked from the message, has the rest.
 */
export function reportOf(text: string | null | undefined, max = 1500): string {
    const t = (text ?? '').replace(/\r/g, '').trim();
    if (!t) return '';
    const paragraphs = t
        .split(/\n\s*\n/)
        .map(p => p.trim())
        .filter(Boolean);
    const first = paragraphs.findIndex(p => !/^(#{1,6}\s|---+$|```)/.test(p));
    const body = (first < 0 ? paragraphs : paragraphs.slice(first)).join('\n\n');
    if (body.length <= max) return body;
    // Leave room for the longest ending, "\n\n…".
    const room = body.slice(0, max - 3);
    // The latest boundary that still keeps at least half the room.
    const para = room.lastIndexOf('\n\n');
    if (para >= max / 2) return room.slice(0, para).trimEnd() + '\n\n…';
    let sentence = -1;
    for (const m of room.matchAll(/[.!?。！？](?=\s|$)|[。！？]/g)) sentence = (m.index ?? 0) + m[0].length;
    if (sentence >= max / 2) return room.slice(0, sentence).trimEnd() + ' …';
    return clip(body, max);
}

// ── Inbound triage ──────────────────────────────────────────────────────

export interface InboundMessage {
    source: string;
    from?: string;
    subject?: string;
    text: string;
    url?: string;
    /** Same key → same thread (an email conversation, a chat). */
    threadKey?: string;
    /** The user's own identity on this channel (their email address), so their words are not taken for the sender's. */
    self?: string;
}

export type TriageAction = 'ignore' | 'notify' | 'new_thread' | 'existing_thread';

export interface TriageDecision {
    action: TriageAction;
    interrupt: boolean;
    threadId?: string;
    title?: string;
    summary: string;
    reason: string;
}

export interface TriageCandidate {
    id: string;
    title: string;
    updatedAt?: string;
}

/** Reply/forward prefixes are not part of an email conversation's identity. */
export function normalizeSubject(subject: string | undefined): string {
    return (subject ?? '')
        .replace(/^\s*((re|fw|fwd|aw|sv|回复|答复|转发)\s*(\[\d+\])?\s*[:：]\s*)+/i, '')
        .replace(/\s+/g, ' ')
        .trim()
        .toLowerCase();
}

export function inboundKey(m: InboundMessage): string {
    if (m.threadKey) return `${m.source}:${m.threadKey}`;
    return `${m.source}:${(m.from ?? '').toLowerCase()}:${normalizeSubject(m.subject)}`;
}

/** How much of USER.md triage reads. */
export const TRIAGE_ABOUT_LIMIT = 3000;

/** How much of each remembered fact triage reads. */
export const TRIAGE_MEMORY_LIMIT = 500;

/** How much of a routine's result the agent reads. */
export const ROUTINE_DIGEST_RESULT_LIMIT = 12000;

/** What the agent asks memory about a routine's result. */
export function routineDigestMemoryQuery(name: string, result: string): string {
    return `${name}\n${clip(result, 500)}`.trim();
}

/**
 * A routine marked "via the agent" (payload.viaAgent, `alma cron --via-agent`)
 * hands its result to the personal agent, which decides with USER.md and what
 * it remembers whether the user hears of it, and says it as their agent would,
 * instead of the result being posted or pushed as it came (Discord: Aice).
 * server-go/internal/personal BuildRoutineDigestPrompt is the same.
 */
export function buildRoutineDigestPrompt(name: string, task: string, result: string, about = '', memories: string[] = []): { system: string; prompt: string } {
    about = about.trim();
    memories = memories.map(x => x.trim()).filter(Boolean);
    const system = [
        "You are the user's personal agent. One of their scheduled background tasks just finished; its result is below. Its result was not shown to the user: you decide whether they hear of it now, and you tell them.",
        'If the result holds nothing new and nothing the user would want to know (all clear, no change, a routine status), reply with exactly: nothing to report',
        'Otherwise write the message to the user yourself, as their agent texting them: what matters to them first, then what they need to act on, and leave out the rest. Keep every fact, number, name, date and link you use exactly as the result gives it, and add no facts the result does not have. No preamble, no sign-off, no mention of being a scheduled task unless it helps. Write in the language the task is written in.',
        about
            ? "The user's own notes about themselves (USER.md) come after the result. What they say matters to them, or how they want to be told things, outranks these defaults."
            : '',
        memories.length
            ? 'What you remember about the user from earlier conversations that relates to this result comes after it too: use it to judge what matters and to connect the result to what they are doing.'
            : '',
    ]
        .filter(Boolean)
        .join('\n');
    const lines = [`Task: ${name}`];
    if (task.trim()) lines.push(`What it was asked to do: ${clip(task.trim(), 1000)}`);
    lines.push('', 'Result:', clip(result, ROUTINE_DIGEST_RESULT_LIMIT));
    if (about) lines.push('', 'About the user (USER.md):', clip(about, TRIAGE_ABOUT_LIMIT));
    if (memories.length) lines.push('', 'What you remember about the user:', ...memories.map(x => `- ${clip(x, TRIAGE_MEMORY_LIMIT)}`));
    return { system, prompt: lines.join('\n') };
}

/** What triage asks memory about a message: who sent it, what about, how it starts. */
export function triageMemoryQuery(m: InboundMessage): string {
    return [m.from, m.subject, clip(m.text, 500)].filter(Boolean).join('\n');
}

/**
 * `about` is the user's USER.md: who they are and what matters to them, which
 * the same rules for everyone could not know — mail that needs no reply but
 * matters to this user was ignored (Discord: Aice). `memories` are what Alma
 * remembers from earlier conversations that relate to this message (Settings →
 * Memory), so a sender or topic the user talked about counts too.
 */
export function buildTriagePrompt(
    m: InboundMessage,
    candidates: TriageCandidate[],
    autoHandle: boolean,
    about = '',
    memories: string[] = []
): { system: string; prompt: string } {
    about = about.trim();
    memories = memories.map(x => x.trim()).filter(Boolean);
    const system = [
        'You are the triage step of a personal agent. An external message just arrived for the user.',
        'Decide, for the user, whether it is worth interrupting them now and where it goes.',
        'Actions:',
        '- "ignore": newsletters, promotions, automated notices with nothing to do.',
        '- "notify": worth the user knowing, but there is nothing for the agent to work on. A message that needs no reply but still matters to the user (a bill or statement, an account or security notice, a letter from an official body, news from someone they know) is notify, not ignore.',
        about
            ? "The user's own notes about themselves (USER.md) come after the message. What they say matters to them, or how they want messages handled, outranks these defaults."
            : '',
        memories.length
            ? 'What Alma remembers about the user from earlier conversations that relates to this message comes after it too. Use it the same way: a sender, topic or matter the user cares about there is not ignore.'
            : '',
        autoHandle
            ? '- "new_thread": there is real work for the agent (draft a reply, research, schedule, follow up). Give a short title.\n- "existing_thread": it continues one of the listed conversations; give its id.'
            : '- (Starting work is switched off: use only ignore or notify.)',
        m.source === 'notification'
            ? 'This one is a notification another app showed on the computer (the app is the sender); the user may already have seen it. Ignore chatter, promotions, progress and status pings; pass on only what they would regret missing or what the agent can act on.'
            : '',
        'interrupt=true only when the user would want to know right now: a real person waiting on them, money, security, travel changes, deadlines today. Most messages are false.',
        'Reply with JSON only: {"action": "...", "interrupt": true|false, "threadId": "...", "title": "...", "summary": "<one sentence, in the language of the message>", "reason": "<few words>"}',
    ]
        .filter(Boolean)
        .join('\n');
    const lines = [
        `Source: ${m.source}`,
        m.from ? `From: ${m.from}` : '',
        m.self ? `To: the user (${m.self}). Anything ${m.self} wrote, quoted below, is the user's own words, not the sender's.` : '',
        m.subject ? `Subject: ${m.subject}` : '',
        '',
        clip(m.text, 4000),
        '',
        candidates.length ? 'Open conversations:' : 'No open conversations.',
        ...candidates.slice(0, 20).map(c => `- ${c.id}: ${c.title}`),
        ...(about ? ['', 'About the user (USER.md):', clip(about, TRIAGE_ABOUT_LIMIT)] : []),
        ...(memories.length ? ['', 'What Alma remembers about the user:', ...memories.map(x => `- ${clip(x, TRIAGE_MEMORY_LIMIT)}`)] : []),
    ];
    return { system, prompt: lines.filter((l, i) => l !== '' || i > 0).join('\n') };
}

export function parseTriage(text: string | null | undefined, candidates: TriageCandidate[], autoHandle: boolean): TriageDecision | null {
    if (!text) return null;
    const match = text.match(/\{[\s\S]*\}/);
    if (!match) return null;
    let j: Record<string, unknown>;
    try {
        const parsed: unknown = JSON.parse(match[0]);
        if (!parsed || typeof parsed !== 'object') return null;
        j = parsed as Record<string, unknown>;
    } catch {
        return null;
    }
    const actions: TriageAction[] = ['ignore', 'notify', 'new_thread', 'existing_thread'];
    let action: TriageAction = actions.includes(j.action as TriageAction) ? (j.action as TriageAction) : 'notify';
    let threadId = typeof j.threadId === 'string' ? j.threadId : undefined;
    if (action === 'existing_thread' && !candidates.some(c => c.id === threadId)) action = 'new_thread';
    if (!autoHandle && (action === 'new_thread' || action === 'existing_thread')) action = 'notify';
    if (action !== 'existing_thread') threadId = undefined;
    return {
        action,
        interrupt: j.interrupt === true,
        threadId,
        title: typeof j.title === 'string' && j.title.trim() ? clip(j.title.trim(), 80) : undefined,
        summary: typeof j.summary === 'string' ? clip(j.summary.trim(), 300) : '',
        reason: typeof j.reason === 'string' ? clip(j.reason.trim(), 120) : '',
    };
}

/** Without a model: file it, and only real-looking personal mail gets a heads-up. */
export function fallbackTriage(m: InboundMessage): TriageDecision {
    // The Mac already showed it; without a model to judge it, saying it again is noise.
    if (m.source === 'notification') {
        return { action: 'ignore', interrupt: false, summary: clip(m.subject || conclusionOf(m.text, 160), 200), reason: 'already shown on the Mac' };
    }
    const bulk = /(no-?reply|newsletter|notifications?@|mailer-daemon|marketing|digest|unsubscribe)/i.test(`${m.from ?? ''} ${m.text.slice(-600)}`);
    return {
        action: bulk ? 'ignore' : 'notify',
        interrupt: false,
        summary: clip(m.subject || conclusionOf(m.text, 160) || 'New message', 200),
        reason: bulk ? 'looks automated' : 'no triage model',
    };
}

// ── Budget ──────────────────────────────────────────────────────────────

/** Local calendar day, the unit a daily budget is counted in. */
export function localDay(d = new Date()): string {
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, '0');
    const day = String(d.getDate()).padStart(2, '0');
    return `${y}-${m}-${day}`;
}

export function overBudget(spentToday: number, budget: number | null): boolean {
    return budget != null && spentToday >= budget;
}

// ── helpers ─────────────────────────────────────────────────────────────

export function clip(s: string, max: number): string {
    return s.length > max ? s.slice(0, max - 1).trimEnd() + '…' : s;
}

function safeStringify(v: unknown): string {
    try {
        return typeof v === 'string' ? v : (JSON.stringify(v) ?? '');
    } catch {
        return '';
    }
}

/**
 * Why a background turn that ended with turnEndReason (the last step's raw
 * finish reason) did not come to a conclusion, or null when it ended as a
 * turn should. A content filter's cut, a turn left on a tool call (the
 * step limit, a tool call that never came back) and a reply cut at the
 * output limit were all marked done, with the provider's stock sentence
 * or "Nothing to report" as the conclusion (Discord: 南京最清纯).
 */
export function turnEndFailure(reason: string | null | undefined, zh: boolean, endedOnCompletion = false): string | null {
    const r = (reason ?? '').trim().toLowerCase().replace(/-/g, '_');
    if (!r) return null;
    if (/^(content_filter|safety|prohibited_content|blocklist|spii|recitation|refusal|image_safety|sensitive)$/.test(r)) {
        return zh ? `被服务商的内容过滤中断（${reason}），没有得出结论` : `the provider's content filter stopped it (${reason}) before it reached a conclusion`;
    }
    if (/^(tool_calls|tool_use|function_call)$/.test(r)) {
        // A run that handed its answer over through AttemptCompletion ends
        // on that tool call, yet it finished (Discord: iamguantik).
        if (endedOnCompletion) return null;
        return zh ? `停在了工具调用上（${reason}），没有得出结论` : `it stopped on a tool call (${reason}) before it reached a conclusion`;
    }
    if (/^(length|max_tokens|max_output_tokens)$/.test(r)) {
        return zh ? `回复到了输出上限被截断（${reason}）` : `its reply was cut off at the output limit (${reason})`;
    }
    return null;
}

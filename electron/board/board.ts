/**
 * Boards: coding tasks on a kanban board, each started in its own herdr
 * chat and moved by what that chat does (docs/board.md).
 *
 * The person writes cards, moves them and accepts the results; this file
 * opens the chats and keeps the board current:
 *   - a card moved into `doing` with no live chat is started;
 *   - its chat starts working → `doing`; it stops (held SETTLE_MS) → `review`,
 *     with the chat's last words; a closed chat in `doing` → `review` too;
 *   - a board with `parallel` > 0 (new boards: DEFAULT_PARALLEL) keeps that
 *     many cards in `doing`, starting the top `todo` card whenever there is room,
 *     except in its `pause` hours (local time), when it starts none.
 * State is a JSON file of its own; herdr is reached through BoardHerdrHost.
 */
import fs from 'fs';
import path from 'path';
import { randomBytes } from 'crypto';
import type { BoardHerdrHost } from '../herdr';
import { boardPlace, broadFolder, findPlace, keepFolder, noPlace, placeOf, spacesOf, targetOf } from './place';
import { byId, folderPath, isDir, parseProjectFile, projectFile, renderProjectFile, stampOf, workspaceFolders, type WorkspaceFolder } from './project';
import {
    ISSUE_SKIP_MAX,
    ISSUE_SYNC_MS,
    IssueCli,
    issueCardId,
    issueKey,
    issueRefFrom,
    issueRemote,
    issueSig,
    issueSummary,
    issueSyncFrom,
    runCli,
    sameJson,
    sameRepo,
    type CliRunner,
    type IssueRef,
    type IssueRemote,
    type IssueSync,
    type RemoteIssue,
} from './issues';
import {
    PROJECT_COLUMNS,
    PROJECT_SKIP_MAX,
    ProjectCli,
    columnFor,
    draftKey,
    itemKey,
    itemRefFrom,
    itemSig,
    optionFor,
    parseProjectRef,
    projectLinkFrom,
    reconcileItem,
    sameProject,
    statusNorm,
    type ItemRef,
    type ProjectLink,
    type ProjectOption,
    type RemoteItem,
    type ProjectSummary,
    type RemoteProject,
} from './projects';

export const COLUMNS = ['todo', 'doing', 'review', 'done'] as const;
export type Column = (typeof COLUMNS)[number];
export type BoardAgent = 'claude' | 'codex' | 'pi' | 'agy';
const AGENTS: readonly string[] = ['claude', 'codex', 'pi', 'agy'];
/** Auto-run is on for a new board: clients show it as a switch, not a count, so this is the cap. */
export const DEFAULT_PARALLEL = 5;

export interface Board {
    id: string;
    name: string;
    workspace?: string;
    /** The folder `workspace` had when it was picked: it tells which workspace is meant (place.ts). */
    workspaceFolder?: string;
    cwd?: string;
    agent?: BoardAgent;
    /** The model its chats' agent starts on (`--model`); only for cards that keep the board's agent. */
    model?: string;
    /** How many cards auto-run keeps in `doing` (DEFAULT_PARALLEL for a new board); 0 = cards start only by hand. */
    parallel: number;
    /** Auto-run starts no card in these hours of the server's local day, e.g. "14:00-18:00, 20:00-02:00": a provider's peak, billed higher. */
    pause?: string;
    /** The personal agent follows the chats this board starts. */
    follow: boolean;
    /** A card moved to Done (accepted) has its chat archived: its tab closes, and it waits in Past chats. */
    archiveDone?: boolean;
    /** Each card starts in a git worktree and branch of its own, made from the board's folder. */
    worktrees?: boolean;
    /** The project folder whose `.alma/boards.json` keeps the board too (project.ts); absent = only Alma's own file. */
    projectDir?: string;
    /** Its repo's issues come in as cards, and cards reaching Done close them (issues.ts); absent = off. */
    issues?: IssueSync;
    /** Why the last issue sync failed, with the command that fixes it. */
    issuesError?: string;
    /** The GitHub Project or Gitea project board its columns follow (projects.ts); absent = off. */
    projectSync?: ProjectLink;
    /** Why the last project sync failed, with the command that fixes it. */
    projectSyncError?: string;
    /** The chat last sent to fill the board in from the agents' work (`gather`); this computer's only. */
    gather?: { paneId: string; at: string };
    createdAt: string;
    updatedAt: string;
}

export interface CardChat {
    paneId: string;
    workspaceId: string;
    workspace: string;
    agent: string;
}

/** One thing that happened to a card: `alma board card` shows them, so its chat can find its way back. */
export interface CardEvent {
    at: string;
    /** created | moved | started | sent | attached | detached | archived | issue | error */
    event: string;
    from?: Column;
    to?: Column;
    /** The chat it started in (started). */
    paneId?: string;
    /** What was sent, the error, or why it moved (clipped). */
    note?: string;
}

/** A file the person added to a card; `path` is absolute, on the computer this server (and so the card's herdr chat) runs on. */
export interface CardAttachment {
    id: string;
    name: string;
    path: string;
    kind: 'image' | 'file';
    bytes: number;
    mime?: string;
    addedAt: string;
}

export interface Card {
    id: string;
    boardId: string;
    title: string;
    body: string;
    column: Column;
    order: number;
    workspace?: string;
    /** As the board's. */
    workspaceFolder?: string;
    cwd?: string;
    agent?: BoardAgent;
    /** The model its chat's agent starts on (`--model`), over the board's. */
    model?: string;
    /** Optional reasoning effort level for its chat's agent, e.g. low, medium, high, xhigh, max. */
    reasoningEffort?: string;
    chat?: CardChat;
    lastReply?: string;
    error?: string;
    createdAt: string;
    updatedAt: string;
    startedAt?: string;
    finishedAt?: string;
    /** Newest last, at most HISTORY_MAX; only `card()` hands it out. */
    history?: CardEvent[];
    /** Files added to the card, oldest first (a card from before attachments has none). */
    attachments?: CardAttachment[];
    /** The GitHub or Gitea issue the card stands for. */
    issue?: IssueRef;
    /** The item of the board's project the card stands for. */
    item?: ItemRef;
    /** Put on the board from an agent chat that was already running (`gather`), not started by it. */
    tracked?: boolean;
}

/** A card as clients get it: its chat's live status, and whether it waits on the person. */
export interface CardView extends Omit<Card, 'chat'> {
    chat?: CardChat & { status: string; title?: string };
    needsYou: boolean;
}

export interface BoardView extends Board {
    counts: Record<Column | 'needsYou', number>;
    /** The GitHub or Gitea repo of the board's folder, whose issues it can sync; absent when it has none. */
    issueRemote?: IssueRemote;
}

export class BoardError extends Error {
    constructor(
        readonly status: number,
        readonly code: string,
        message: string
    ) {
        super(message);
    }
}

/** A stop must hold this long to move a card: a chat flips through states as it answers. */
export const SETTLE_MS = 4_000;
/** A chat in `doing` missing from this many snapshots in a row was closed. */
const GONE_TICKS = 2;
const TICK_MS = 10_000;
const REPLY_MAX = 1_500;
const TITLE_MAX = 200;
/** A card named from its details: the tool model gets this long, and their first line is clipped to NAME_FALLBACK_MAX. */
const NAME_TIMEOUT_MS = 20_000;
const NAME_FALLBACK_MAX = 60;
const HISTORY_MAX = 40;
const MODEL_MAX = 100;
const BODY_MAX = 20_000;
const REMOTE_TTL_MS = 30_000;
const NO_REMOTE = "this board's folder has no GitHub or Gitea remote (see `git remote -v`)";

interface SnapPane {
    pane_id: string;
    workspace_id?: string;
    agent?: string | null;
    agent_status?: string | null;
    turn_title?: string | null;
    terminal_title_stripped?: string | null;
}

/** A card holds at most this many files, each at most ATTACH_MAX_BYTES (the upload route's limit too). */
export const ATTACH_MAX = 30;
export const ATTACH_MAX_BYTES = 50 * 1024 * 1024;
/** An upload no card claimed within this long is dropped. */
const STAGING_TTL_MS = 24 * 60 * 60 * 1000;

const IMAGE_TYPES: Record<string, string> = {
    png: 'image/png',
    jpg: 'image/jpeg',
    jpeg: 'image/jpeg',
    gif: 'image/gif',
    webp: 'image/webp',
    heic: 'image/heic',
    heif: 'image/heif',
    bmp: 'image/bmp',
    tif: 'image/tiff',
    tiff: 'image/tiff',
    svg: 'image/svg+xml',
};
const FILE_TYPES: Record<string, string> = {
    pdf: 'application/pdf',
    txt: 'text/plain; charset=utf-8',
    md: 'text/markdown; charset=utf-8',
    log: 'text/plain; charset=utf-8',
    csv: 'text/csv; charset=utf-8',
    json: 'application/json',
    html: 'text/html; charset=utf-8',
    zip: 'application/zip',
    mp4: 'video/mp4',
    mov: 'video/quicktime',
    mp3: 'audio/mpeg',
    wav: 'audio/wav',
};

/** What an image's first bytes say it is (a pasted screenshot comes with no name to tell). */
export function sniffImage(head: Buffer): string | null {
    if (head.length >= 8 && head.readUInt32BE(0) === 0x89504e47) return 'png';
    if (head.length >= 3 && head[0] === 0xff && head[1] === 0xd8 && head[2] === 0xff) return 'jpg';
    const ascii = (a: number, b: number) => head.subarray(a, b).toString('latin1');
    if (head.length >= 6 && (ascii(0, 6) === 'GIF87a' || ascii(0, 6) === 'GIF89a')) return 'gif';
    if (head.length >= 12 && ascii(0, 4) === 'RIFF' && ascii(8, 12) === 'WEBP') return 'webp';
    if (head.length >= 12 && ascii(4, 8) === 'ftyp' && /^(heic|heix|hevc|mif1|msf1)$/.test(ascii(8, 12))) return 'heic';
    return null;
}

const extOf = (name: string) => path.extname(name).slice(1).toLowerCase();

/** A file name that stays one plain name in the card's folder: no folders, no control characters, an image's extension when it lacks one. */
export function attachmentName(raw: unknown, sniffed: string | null): string {
    let name = typeof raw === 'string' ? raw : '';
    name = name.replace(/\\/g, '/');
    name = name.slice(name.lastIndexOf('/') + 1);
    name = name.replace(/[\x00-\x1f\x7f]/g, '').trim();
    if (!name || name === '.' || name === '..') name = sniffed ? 'image' : 'file';
    if (sniffed && !IMAGE_TYPES[extOf(name)]) name = `${name}.${sniffed}`;
    if (name.length > 120) {
        const ext = path.extname(name).slice(0, 16);
        name = `${name.slice(0, 120 - ext.length)}${ext}`;
    }
    return name;
}

/** `name` in `dir` unless one is there already: then "name-2.ext", "name-3.ext", … */
function freeName(dir: string, name: string): string {
    if (!fs.existsSync(path.join(dir, name))) return name;
    const ext = path.extname(name);
    const stem = name.slice(0, name.length - ext.length);
    for (let i = 2; ; i++) {
        const n = `${stem}-${i}${ext}`;
        if (!fs.existsSync(path.join(dir, n))) return n;
    }
}

function moveFile(from: string, to: string): void {
    try {
        fs.renameSync(from, to);
    } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== 'EXDEV') throw err;
        fs.copyFileSync(from, to);
        fs.rmSync(from, { force: true });
    }
}

function idList(v: unknown, field: string): string[] {
    if (v === undefined || v === null) return [];
    if (!Array.isArray(v) || v.some(x => typeof x !== 'string')) throw new BoardError(400, 'bad_request', `${field} is a list of attachment ids`);
    return [...new Set((v as string[]).map(x => x.trim()).filter(Boolean))];
}

const newId = (prefix: string) => `${prefix}_${randomBytes(4).readUInt32BE(0).toString(36).padStart(6, '0').slice(-6)}`;
const nowIso = () => new Date().toISOString();
const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n - 1)}…` : s);
/** An item's title and body as its card has them. */
const itemText = (i: RemoteItem) => ({ title: clip(i.title.trim(), TITLE_MAX) || (i.number ? `#${i.number}` : 'Untitled'), body: clip(i.body, BODY_MAX) });

/** Why a board's columns cannot follow a project's statuses (a mapping naming what the project lacks, or nothing matching); null when they can. */
function mapProblem(board: Board, link: ProjectLink, project: RemoteProject): string | null {
    const what = link.provider === 'github' ? `field "${link.field || 'Status'}"` : 'the project';
    const names = project.options.map(o => `"${o.name}"`).join(', ') || 'none';
    for (const c of PROJECT_COLUMNS) {
        const named = link.map?.[c];
        if (named && !optionFor(project.options, c, link.map)) return `${what} has no option "${named}" for ${c} (it has ${names}): fix it with \`alma board set ${board.id} --project-map ${c}=<option>\``;
    }
    if (PROJECT_COLUMNS.some(c => optionFor(project.options, c, link.map))) return null;
    return `no option of ${what} matches a column (it has ${names}): map them with \`alma board set ${board.id} --project-map todo=<option>,doing=<option>,done=<option>\``;
}

/** An issue's title and body as its card has them. */
const issueText = (i: RemoteIssue) => ({ title: clip(i.title.trim(), TITLE_MAX) || `#${i.number}`, body: clip(i.body, BODY_MAX) });

function text(v: unknown, field: string, max = 20_000): string | undefined {
    if (v === undefined) return undefined;
    if (typeof v !== 'string') throw new BoardError(400, 'bad_request', `${field} is a string`);
    return v.length > max ? v.slice(0, max) : v;
}

/** An optional place/agent field: a string sets it, "" or null clears it. */
function optional(v: unknown, field: string): string | null | undefined {
    if (v === undefined) return undefined;
    if (v === null || v === '') return null;
    if (typeof v !== 'string') throw new BoardError(400, 'bad_request', `${field} is a string`);
    return v.trim() || null;
}

function agentOf(v: unknown): BoardAgent | null | undefined {
    const a = optional(v, 'agent');
    if (a && !AGENTS.includes(a)) throw new BoardError(400, 'bad_request', 'agent is claude, codex, pi or agy');
    return a as BoardAgent | null | undefined;
}

/** An agent as a project file has it: one Alma knows, else none (a file is read, never refused). */
function agentFrom(v: unknown): BoardAgent | undefined {
    return typeof v === 'string' && (AGENTS as readonly string[]).includes(v) ? (v as BoardAgent) : undefined;
}

/** A model name for the agent's `--model`: one word ("opus", "gpt-5.5"), "" or null clears it. */
function modelOf(v: unknown): string | null | undefined {
    const m = optional(v, 'model');
    if (m && (m.length > MODEL_MAX || /\s/.test(m))) throw new BoardError(400, 'bad_request', 'model is one name, such as opus or gpt-5.5');
    return m;
}

/** An optional reasoning effort level ("low", "high", "xhigh", …); "" or null clears it. */
function reasoningEffortOf(v: unknown): string | null | undefined {
    const e = optional(v, 'reasoningEffort');
    if (!e) return e;
    const low = e.toLowerCase();
    if (low.length > MODEL_MAX || /\s/.test(low)) throw new BoardError(400, 'bad_request', 'reasoningEffort is one level, such as low, medium or high');
    return low;
}

/** The model a card's new chat starts on: the card's, else the board's while the card runs the board's agent. */
export function cardModel(card: Pick<Card, 'agent' | 'model'>, board?: Pick<Board, 'agent' | 'model'>): string | undefined {
    if (card.model) return card.model;
    if (card.agent && card.agent !== board?.agent) return undefined;
    return board?.model;
}

function flagOf(v: unknown, field: string): boolean | undefined {
    if (v === undefined) return undefined;
    if (typeof v !== 'boolean') throw new BoardError(400, 'bad_request', `${field} is true or false`);
    return v;
}

/** What Alma knows of a project's boards file: as it last read or wrote it. */
interface ProjectState {
    /** stampOf() when read or written: a different one means someone else changed it. */
    stamp: string;
    /** The file as this service would write it now: a save writes only when that changes. */
    text: string;
    /** Boards in the file that this service keeps elsewhere (another checkout of the same repo): written back untouched. */
    foreign: Map<string, Record<string, unknown>>;
    /** The file is there but is not JSON (a merge conflict, a half edit): it is neither read nor written until it is fixed. */
    broken?: boolean;
}

function columnOf(v: unknown): Column | undefined {
    if (v === undefined) return undefined;
    if (typeof v !== 'string' || !(COLUMNS as readonly string[]).includes(v)) throw new BoardError(400, 'bad_request', `column is one of ${COLUMNS.join(', ')}`);
    return v as Column;
}

function setOptional<T extends object>(o: T, key: keyof T, v: string | null | undefined): void {
    if (v === undefined) return;
    if (v === null) delete o[key];
    else (o as Record<keyof T, unknown>)[key] = v;
}

/** "2.4 MB": a size as people read it. */
export function sizeText(bytes: number): string {
    if (bytes < 1024) return `${bytes} B`;
    const units = ['KB', 'MB', 'GB'];
    let n = bytes / 1024;
    let i = 0;
    while (n >= 1024 && i < units.length - 1) {
        n /= 1024;
        i++;
    }
    return `${n >= 10 ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
}

/** The card's files, one per line by absolute path: the chat runs on this computer, so it opens them where they are. */
export function attachmentsText(attachments: readonly Pick<CardAttachment, 'name' | 'path' | 'kind' | 'bytes'>[] | undefined): string {
    if (!attachments?.length) return '';
    const lines = attachments.map(a => `- \`${a.path}\` (${a.kind === 'image' ? 'image' : 'file'}, ${sizeText(a.bytes)})`);
    return `Attached files (${attachments.length}) — open each by its absolute path${attachments.some(a => a.kind === 'image') ? '; look at the images' : ''}:\n${lines.join('\n')}`;
}

/** The card itself, as the person wrote it, with the files they attached. */
export function taskText(card: Pick<Card, 'title' | 'body'> & { attachments?: Card['attachments'] }): string {
    const body = card.body.trim();
    const files = attachmentsText(card.attachments);
    return [card.title.trim(), body, files].filter(Boolean).join('\n\n');
}

/**
 * Where a card's chat stands: it opens the block Alma adds under the person's task.
 * Clients show the text before it as the message and fold the block away.
 */
export const BOARD_CONTEXT_MARKER = '\n\n---\n[Board context]';
const COLUMN_NAMES: Record<Column, string> = { todo: 'To do', doing: 'In progress', review: 'Review', done: 'Done' };
/** "In progress (doing), column 2 of 4 (To do → In progress → Review → Done)": a column by name and by place. */
export function columnPlace(column: Column): string {
    return `${COLUMN_NAMES[column]} (${column}), column ${COLUMNS.indexOf(column) + 1} of ${COLUMNS.length} (${COLUMNS.map(c => COLUMN_NAMES[c]).join(' → ')})`;
}
const SIBLINGS_MAX = 15;

/**
 * What a card's chat is told: the card as the person wrote it, then — apart, under BOARD_CONTEXT_MARKER —
 * which board and column it is on, the cards beside it, where it runs and the `alma board` commands it may use.
 * `cards` is the board's cards (this one included); `column` is where the card stands once its chat starts.
 */
export function cardPrompt(
    card: Pick<Card, 'id' | 'title' | 'body' | 'workspace' | 'workspaceFolder' | 'cwd' | 'agent' | 'model' | 'attachments'>,
    board: Pick<Board, 'id' | 'name' | 'workspace' | 'workspaceFolder' | 'projectDir' | 'cwd' | 'agent' | 'model' | 'parallel'>,
    cards: Pick<Card, 'id' | 'title' | 'column'>[],
    column: Column,
    run: { workspace?: string; cwd?: string; agent?: string; model?: string; worktree?: boolean } = {}
): string {
    const q = (s: string) => `"${s.replace(/\s+/g, ' ').trim()}"`;
    const lines = [
        'Added by Alma; the task is everything above the line.',
        `You are the chat of card ${card.id} ${q(card.title)} on the board ${q(board.name)} (${board.id}); when this chat started, the card stood in ${columnPlace(column)}.`,
        `The card moves while you work — Alma moves it to Review when this chat stops, and the user moves cards too — so when asked where it is now, run \`alma board card\` first and answer from that.`,
    ];
    const at = placeOf(card, board);
    const workspace = run.workspace ?? at.workspace;
    const cwd = run.cwd ?? at.cwd;
    const agent = run.agent ?? card.agent ?? board.agent;
    const model = run.model ?? cardModel(card, board);
    const where = [workspace && `workspace ${workspace}`, cwd && `folder ${cwd}`, agent && `agent ${agent}`, model && `model ${model}`].filter(Boolean);
    if (where.length) lines.push(`It runs in: ${where.join(', ')}.`);
    if (run.worktree)
        lines.push(
            'This chat has a git worktree and branch of its own, made from that folder for this card: work and commit in the folder you are in, not in the one named above, and say in your last message which branch the change is on.'
        );
    const others = cards.filter(c => c.id !== card.id && c.column !== 'done');
    if (others.length) {
        lines.push('Other open cards on this board:');
        for (const col of ['todo', 'doing', 'review'] as const) {
            const these = others.filter(c => c.column === col);
            if (!these.length) continue;
            const shown = these.slice(0, SIBLINGS_MAX).map(c => `${c.id} ${q(clip(c.title, 80))}`);
            if (these.length > shown.length) shown.push(`… ${these.length - shown.length} more`);
            lines.push(`- ${COLUMN_NAMES[col]}: ${shown.join('; ')}`);
        }
    } else lines.push('No other open cards on this board.');
    lines.push(
        'The board, through the `alma board` CLI (run it in your shell; if `alma` is not found, `~/.local/bin/alma`):',
        `- \`alma board card ${card.id}\` — this card: its board, column, chat and history (\`alma board card\` alone works from this chat too)`,
        `- \`alma board show ${board.id}\` — the whole board`,
        `- \`alma board move ${card.id} review\` — when your work is done, move this card to Review (Alma also does it when this chat stops)`,
        `- \`alma board add ${board.id} "<title>" --body "<what to do, and what done means>"\` — split off a sub-task as its own card${board.parallel > 0 ? ' (auto-run is on: it may start at once in a chat of its own)' : ''}`,
        '- `alma board edit <card> --body "…"`, `alma board send <card> "<more work>"` — other cards; leave Done to the user.'
    );
    return `${taskText(card)}${BOARD_CONTEXT_MARKER} ${lines.join('\n')}`;
}

/** A follow-up for a card's live chat: the note, then one line of board context under the same marker. */
export function sendText(card: Pick<Card, 'id' | 'title'>, board: Pick<Board, 'id' | 'name'> | undefined, note: string): string {
    const on = board ? ` on the board "${board.name}" (${board.id})` : '';
    return `${note}${BOARD_CONTEXT_MARKER} Card ${card.id} "${card.title}"${on} is back in ${columnPlace('doing')}. \`alma board card ${card.id}\` shows where it is now; \`alma board move ${card.id} review\` when done.`;
}

/** The title of the chat `gather` sends (herdr's tab). */
export function gatherTitle(board: Pick<Board, 'name'>): string {
    return clip(`Sync “${board.name}” from agents`, 60);
}

/**
 * What the chat `gather` sends is told: the cards Alma put on the board for the agent chats (each with its chat),
 * to read each chat and write on its card what it is doing. Alma already placed the cards; the chat only words them.
 */
export function gatherPrompt(board: Pick<Board, 'id' | 'name'>, cards: { id: string; paneId: string; agent: string; status: string }[]): string {
    return [
        `Fill in the board "${board.name.replace(/\s+/g, ' ').trim()}" (${board.id}) with what every coding agent on this computer is working on.`,
        '',
        'Alma has put each agent chat on the board as one card, in the column of its state (In progress: working, or waiting on the user; Review: stopped). Make each of these cards say what its chat is doing:',
        ...cards.map(c => `- ${c.id}  chat ${c.paneId} (${c.agent}, ${c.status})`),
        '',
        'For each card: read its chat with `alma herdr read --pane <chat> --lines 200`, then run',
        '`alma board edit <card> --title "<its task, 3-8 words>" --body "<2-4 short lines: what it is doing, where it stands, what it waits on>"`.',
        'Write both in the language the user writes to that chat in. (If `alma` is not found, it is `~/.local/bin/alma`.)',
        '',
        'Only edit these cards: do not add, move or delete cards, and send nothing to the chats. Running this again edits the same cards. When done, answer with one line: how many cards you filled in.',
    ].join('\n');
}

export interface BoardServiceOptions {
    /** The JSON file boards live in; null keeps them in memory (tests). */
    file: string | null;
    /**
     * Where cards' files go: `<dir>/<boardId>/attachments/<cardId>/<name>`, uploads waiting for their card in
     * `<dir>/.staging/<id>/`. Defaults to `boards/` beside `file`; null (with no file) = attachments refused.
     */
    attachmentsDir?: string | null;
    herdr: () => BoardHerdrHost | null;
    /** Names a card from its details (the tool model), or null; a card added with no title gets it. */
    nameCard?: (details: string) => Promise<string | null>;
    /** A board (or, with no id, the list) changed: clients refetch. */
    changed: (boardId?: string) => void;
    now?: () => number;
    /** Runs gh / gt / tea for issue sync (tests give a fake). */
    runCli?: CliRunner;
}

export class BoardService {
    private boards: Board[] = [];
    private cards: Card[] = [];
    private readonly settle = new Map<string, NodeJS.Timeout>();
    private readonly missing = new Map<string, number>();
    private readonly starting = new Set<string>();
    private readonly autoRunning = new Set<string>();
    private leave: (() => void) | null = null;
    private tick: NodeJS.Timeout | null = null;
    /** Each board's last-seen chat statuses and titles: a turn title changes with no status change, and the board shows it. */
    private seen = new Map<string, string>();

    private readonly filesDir: string | null;
    /** Project boards files by project folder. */
    private readonly projects = new Map<string, ProjectState>();
    /** Boards and cards kept in a project whose file no longer has them (a pull, a branch switch): hidden, their local state kept until they come back. */
    private readonly absent = new Set<string>();
    private readonly issueCli: IssueCli;
    /** When each board's issues were last synced (ms), and the syncs running. */
    private readonly issueRuns = new Map<string, number>();
    private readonly issueBusy = new Map<string, Promise<void>>();
    /** Cards whose issue is being closed or opened now. */
    private readonly finishing = new Set<string>();
    /** When a linked card missing from the open list was last looked up (ms): the least recent go first. */
    private readonly viewed = new Map<string, number>();
    private readonly projectCli: ProjectCli;
    /** When each board's project was last synced (ms), the syncs running, and boards whose cards moved during one. */
    private readonly projectRuns = new Map<string, number>();
    private readonly projectBusy = new Map<string, Promise<void>>();
    private readonly projectAgain = new Set<string>();
    /** A project sync is moving cards: those moves are the project's, not the person's. */
    private fromProject = false;
    /** Each folder's repo, as last read (remoteOf). */
    private readonly remotes = new Map<string, { at: number; remote: IssueRemote | null }>();

    constructor(private readonly options: BoardServiceOptions) {
        this.issueCli = new IssueCli(options.runCli ?? runCli);
        this.projectCli = new ProjectCli(options.runCli ?? runCli, this.issueCli);
        this.filesDir = options.attachmentsDir !== undefined ? options.attachmentsDir : options.file ? path.join(path.dirname(options.file), 'boards') : null;
        this.load();
        this.syncProjects();
        this.pruneStaging();
    }

    /** Follows herdr: chats' status changes move their cards. */
    start(): void {
        this.attach();
        this.tick = setInterval(() => {
            this.attach();
            this.sweep();
        }, TICK_MS);
        this.tick.unref?.();
    }

    stop(): void {
        this.leave?.();
        this.leave = null;
        if (this.tick) clearInterval(this.tick);
        for (const t of this.settle.values()) clearTimeout(t);
        this.settle.clear();
    }

    private attach(): void {
        if (this.leave) return;
        const host = this.options.herdr();
        if (!host) return;
        this.leave = host.join(message => {
            if (message.type === 'status') this.statusChanged(message.change.pane_id, message.change.from, message.change.to);
            else if (message.type === 'snapshot') this.announceChatChanges();
        });
    }

    // ── Reading ────────────────────────────────────────────────────

    list(): BoardView[] {
        this.syncProjects();
        const panes = this.panes();
        return this.boards.filter(b => !this.absent.has(b.id)).map(b => this.boardView(b, panes));
    }

    get(idOrName: string): { board: BoardView; cards: CardView[] } {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        const panes = this.panes();
        return {
            board: this.boardView(board, panes),
            cards: this.cardsOf(board.id).map(c => {
                const { history: _history, ...v } = this.cardView(c, panes);
                return v;
            }),
        };
    }

    card(id: string): CardView {
        return this.cardView(this.findCard(id), this.panes());
    }

    /** A card with its board: what `alma board card` shows. */
    cardWithBoard(id: string): { card: CardView; board: BoardView } {
        this.syncProjects();
        const card = this.findCard(id);
        const panes = this.panes();
        const board = this.boards.find(b => b.id === card.boardId)!;
        return { card: this.cardView(card, panes), board: this.boardView(board, panes) };
    }

    /** The card whose chat is herdr pane `paneId` (the latest started, when a pane ran several), with its board; nulls when none. */
    byPane(paneId: string): { card: CardView | null; board: BoardView | null } {
        this.syncProjects();
        const id = paneId.trim();
        const card = this.cards
            .filter(c => c.chat?.paneId === id && this.shown(c))
            .sort((a, b) => (b.startedAt ?? '').localeCompare(a.startedAt ?? ''))[0];
        return card ? this.cardWithBoard(card.id) : { card: null, board: null };
    }

    findBoard(idOrName: string): Board {
        const q = idOrName.trim();
        const lower = q.toLowerCase();
        const boards = this.boards.filter(x => !this.absent.has(x.id));
        const b = boards.find(x => x.id === q) ?? boards.find(x => x.name.toLowerCase() === lower);
        if (!b) {
            // A card id where a board was asked for: say which command shows it (Discord: pseudoyu).
            if (this.cards.some(c => c.id === q && this.shown(c))) throw new BoardError(404, 'not_found', `${q} is a card, not a board; run \`alma board card ${q}\``);
            throw new BoardError(404, 'not_found', `no board "${q}"; run \`alma board\``);
        }
        return b;
    }

    private findCard(id: string): Card {
        const c = this.cards.find(x => x.id === id.trim() && this.shown(x));
        if (!c) throw new BoardError(404, 'not_found', `no card ${id}; run \`alma board show <board>\``);
        return c;
    }

    private cardsOf(boardId: string, column?: Column): Card[] {
        return this.cards
            .filter(c => c.boardId === boardId && (!column || c.column === column) && this.shown(c))
            .sort((a, b) => COLUMNS.indexOf(a.column) - COLUMNS.indexOf(b.column) || a.order - b.order);
    }

    private panes(): Map<string, SnapPane> | null {
        const host = this.options.herdr();
        if (!host?.online()) return null;
        const snap = host.snapshot() as { panes?: SnapPane[] } | null;
        if (!snap?.panes) return null;
        return new Map(snap.panes.map(p => [p.pane_id, p]));
    }

    private cardView(c: Card, panes: Map<string, SnapPane> | null): CardView {
        const { chat, ...fields } = c;
        const rest = { ...fields, attachments: c.attachments ?? [] };
        if (!chat) return { ...rest, needsYou: false };
        // herdr down: the chat's state is unknown, not gone.
        const pane = panes?.get(chat.paneId);
        const status = !panes ? 'unknown' : !pane ? 'gone' : pane.agent ? pane.agent_status || 'unknown' : 'gone';
        const title = pane?.turn_title || pane?.terminal_title_stripped || undefined;
        return {
            ...rest,
            chat: { ...chat, status, ...(title ? { title } : {}) },
            needsYou: status === 'blocked' && c.column === 'doing',
        };
    }

    private boardView(b: Board, panes: Map<string, SnapPane> | null): BoardView {
        const counts = { todo: 0, doing: 0, review: 0, done: 0, needsYou: 0 };
        for (const c of this.cards) {
            if (c.boardId !== b.id || !this.shown(c)) continue;
            counts[c.column]++;
            if (this.cardView(c, panes).needsYou) counts.needsYou++;
        }
        const remote = b.issues ? { provider: b.issues.provider, host: b.issues.host, repo: b.issues.repo } : this.remoteOf(b);
        if (remote) return { ...b, counts, issueRemote: remote };
        return { ...b, counts };
    }

    // ── Boards ─────────────────────────────────────────────────────

    createBoard(input: Record<string, unknown>): BoardView {
        this.syncProjects();
        const name = text(input.name, 'name', TITLE_MAX)?.trim();
        if (!name) throw new BoardError(400, 'bad_request', 'a board needs a name');
        if (this.boards.some(b => !this.absent.has(b.id) && b.name.toLowerCase() === name.toLowerCase())) throw new BoardError(400, 'exists', `there is already a board "${name}"`);
        const project = flagOf(input.project, 'project');
        const at = nowIso();
        const board: Board = { id: newId('b'), name, parallel: DEFAULT_PARALLEL, follow: false, createdAt: at, updatedAt: at };
        this.applyBoard(board, input);
        let dir: string | undefined;
        if (project) {
            const found = this.projectDirOf(board);
            if (typeof found !== 'string') throw new BoardError(400, 'bad_request', found.error);
            dir = found;
            this.bindProject(board, dir);
        }
        this.boards.push(board);
        const failed = this.save().get(dir ?? '');
        if (dir && failed) {
            this.boards = this.boards.filter(b => b !== board);
            this.projects.delete(dir);
            this.save();
            throw new BoardError(400, 'project_unwritable', failed);
        }
        this.options.changed();
        if (board.issues) void this.issueSync(board.id);
        if (board.projectSync) void this.projectRun(board.id);
        return this.boardView(board, this.panes());
    }

    updateBoard(idOrName: string, input: Record<string, unknown>): BoardView {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        const name = text(input.name, 'name', TITLE_MAX)?.trim();
        if (input.name !== undefined && !name) throw new BoardError(400, 'bad_request', 'a board needs a name');
        if (name && this.boards.some(b => b !== board && !this.absent.has(b.id) && b.name.toLowerCase() === name.toLowerCase()))
            throw new BoardError(400, 'exists', `there is already a board "${name}"`);
        const project = flagOf(input.project, 'project');
        const before = { ...board };
        const restore = () => {
            for (const k of Object.keys(board)) delete (board as unknown as Record<string, unknown>)[k];
            Object.assign(board, before);
        };
        if (name) board.name = name;
        this.applyBoard(board, input);
        // Into the project, out of it, or (kept in one) to the project of the board's new place.
        let dir = board.projectDir;
        if (project === false) dir = undefined;
        else if (project === true || (dir && (board.cwd !== before.cwd || board.workspace !== before.workspace || board.workspaceFolder !== before.workspaceFolder))) {
            const found = this.projectDirOf(board);
            if (typeof found === 'string') dir = found;
            else if (project) {
                restore();
                throw new BoardError(400, 'bad_request', found.error);
            }
        }
        board.updatedAt = nowIso();
        if (dir !== before.projectDir) {
            if (dir) this.bindProject(board, dir);
            else this.unbindProject(board);
        }
        const failed = dir && dir !== before.projectDir ? this.save().get(dir) : (this.save(), undefined);
        if (failed) {
            // Its project could not take it: it stays where it was, with its cards.
            restore();
            this.projects.delete(dir!);
            this.save();
            throw new BoardError(400, 'project_unwritable', failed);
        }
        if (dir !== before.projectDir) this.options.changed();
        this.options.changed(board.id);
        void this.autoRun(board.id);
        if (input.issues !== undefined && board.issues) void this.issueSync(board.id);
        if (input.projectSync !== undefined && board.projectSync) void this.projectRun(board.id);
        return this.boardView(board, this.panes());
    }

    /** herdr's workspaces and their folders. */
    private workspaces(): WorkspaceFolder[] {
        return workspaceFolders(this.options.herdr()?.snapshot());
    }

    private applyBoard(board: Board, input: Record<string, unknown>): void {
        const workspace = board.workspace;
        // The folder its workspace had when it was put in its project.
        if (!board.workspaceFolder && !board.cwd && board.projectDir && board.workspace && !folderPath(board.workspace)) board.workspaceFolder = board.projectDir;
        setOptional(board, 'workspace', optional(input.workspace, 'workspace'));
        setOptional(board, 'cwd', optional(input.cwd, 'cwd'));
        setOptional(board, 'agent', agentOf(input.agent));
        setOptional(board, 'model', modelOf(input.model));
        keepFolder(board, optional(input.workspaceFolder, 'workspaceFolder'), workspace, () => this.workspaces());
        if (input.parallel !== undefined) {
            const n = Number(input.parallel);
            if (!Number.isInteger(n) || n < 0 || n > 20) throw new BoardError(400, 'bad_request', 'parallel is a whole number from 0 to 20');
            board.parallel = n;
        }
        if (input.follow !== undefined) {
            if (typeof input.follow !== 'boolean') throw new BoardError(400, 'bad_request', 'follow is true or false');
            board.follow = input.follow;
        }
        if (input.archiveDone !== undefined) {
            if (typeof input.archiveDone !== 'boolean') throw new BoardError(400, 'bad_request', 'archiveDone is true or false');
            board.archiveDone = input.archiveDone;
        }
        if (input.worktrees !== undefined) {
            if (typeof input.worktrees !== 'boolean') throw new BoardError(400, 'bad_request', 'worktrees is true or false');
            board.worktrees = input.worktrees;
        }
        if (input.pause !== undefined && input.pause !== null) {
            if (typeof input.pause !== 'string') throw new BoardError(400, 'bad_request', 'pause is hours like "14:00-18:00, 20:00-02:00"');
            const ranges = parsePause(input.pause);
            if (!ranges) throw new BoardError(400, 'bad_request', `pause "${clip(input.pause, 80)}" is not hours like "14:00-18:00, 20:00-02:00"`);
            setOptional(board, 'pause', ranges.length ? ranges.map(formatRange).join(', ') : null);
        }
        if (input.issues !== undefined) this.applyIssues(board, input.issues);
        if (input.projectSync !== undefined) this.applyProjectSync(board, input.projectSync);
    }

    /**
     * Links a board to a project ({ owner, number, repo, title, field, map }, or
     * a reference such as "acme/5" or the project's address) or unlinks it
     * (false). Linking another project drops the cards' items of the old one.
     */
    private applyProjectSync(board: Board, v: unknown): void {
        const drop = () => {
            for (const c of this.cards) if (c.boardId === board.id) delete c.item;
        };
        if (v === false || v === null) {
            if (board.projectSync) drop();
            delete board.projectSync;
            delete board.projectSyncError;
            return;
        }
        if (typeof v === 'number') v = String(v);
        if (typeof v === 'string') {
            const ref = parseProjectRef(v);
            if (!ref) throw new BoardError(400, 'bad_request', `"${clip(v, 120)}" is not a project: give its number, owner/number, owner/repo/number or its address`);
            v = ref;
        }
        if (!v || typeof v !== 'object' || Array.isArray(v)) throw new BoardError(400, 'bad_request', 'projectSync is { owner, number, field, map } or false');
        const o = v as Record<string, unknown>;
        const cur = board.projectSync;
        const remote = board.issues ?? this.remoteOf(board);
        if (!cur && !remote) throw new BoardError(400, 'no_remote', NO_REMOTE);
        const provider = cur?.provider ?? remote!.provider;
        const host = cur?.host ?? remote!.host;
        const name = (x: unknown, what: string) => {
            if (typeof x !== 'string' || !/^[^/\s]+$/.test(x.trim())) throw new BoardError(400, 'bad_request', `projectSync.${what} is a user or organization name`);
            return x.trim();
        };
        const owner = o.owner !== undefined && o.owner !== null && o.owner !== '' ? name(o.owner, 'owner') : (cur?.owner ?? remote!.repo.split('/')[0]);
        let number = cur?.number;
        if (o.number !== undefined) {
            const n = Number(o.number);
            if (!Number.isInteger(n) || n <= 0) throw new BoardError(400, 'bad_request', "projectSync.number is the project's number");
            number = n;
        }
        if (!number) throw new BoardError(400, 'bad_request', "projectSync.number is the project's number");
        const next: ProjectLink = { provider, host, owner, number };
        let repo = o.repo !== undefined ? o.repo : cur && cur.owner === owner && cur.number === number ? cur.repo : undefined;
        if (repo !== undefined && repo !== null && repo !== '') {
            if (typeof repo !== 'string' || !/^[^/\s]+\/[^/\s]+$/.test(repo)) throw new BoardError(400, 'bad_request', 'projectSync.repo is owner/repo');
            if (provider === 'gitea') next.repo = repo;
        }
        const same = sameProject(cur, next);
        const title = o.title !== undefined ? o.title : same ? cur?.title : undefined;
        if (typeof title === 'string' && title.trim()) next.title = clip(title.trim(), 200);
        const field = o.field !== undefined ? o.field : cur?.field;
        if (field !== undefined && field !== null && typeof field !== 'string') throw new BoardError(400, 'bad_request', 'projectSync.field is the name of a single-select field');
        if (typeof field === 'string' && field.trim() && provider === 'github') next.field = clip(field.trim(), 100);
        let map: Record<string, string> = { ...(cur?.map ?? {}) };
        if (o.map === null) map = {};
        else if (o.map !== undefined) {
            if (!o.map || typeof o.map !== 'object' || Array.isArray(o.map)) throw new BoardError(400, 'bad_request', 'projectSync.map is { todo, doing, review, done } option names');
            for (const [k, x] of Object.entries(o.map as Record<string, unknown>)) {
                if (!(PROJECT_COLUMNS as readonly string[]).includes(k)) throw new BoardError(400, 'bad_request', `projectSync.map has no column "${clip(k, 40)}": columns are ${PROJECT_COLUMNS.join(', ')}`);
                if (x === null || x === '') delete map[k];
                else if (typeof x === 'string' && x.trim()) map[k] = clip(x.trim(), 100);
                else throw new BoardError(400, 'bad_request', `projectSync.map.${k} is an option name`);
            }
        }
        // In column order, as projectLinkFrom reads it back.
        if (Object.keys(map).length) next.map = Object.fromEntries(PROJECT_COLUMNS.filter(c => map[c]).map(c => [c, map[c]]));
        if (same && cur?.skip?.length) next.skip = cur.skip;
        if (cur && !same) drop();
        if (!same || !sameJson(cur, next)) delete board.projectSyncError;
        board.projectSync = next;
    }

    /** Turns a board's issue sync on (true, or { label, close }) or off (false). */
    private applyIssues(board: Board, v: unknown): void {
        if (v === false || v === null) {
            delete board.issues;
            delete board.issuesError;
            return;
        }
        if (v !== true && (!v || typeof v !== 'object' || Array.isArray(v))) throw new BoardError(400, 'bad_request', 'issues is true, false or { label, close }');
        const o = (v === true ? {} : v) as Record<string, unknown>;
        if (o.label !== undefined && o.label !== null && typeof o.label !== 'string') throw new BoardError(400, 'bad_request', 'issues.label is a label name');
        if (o.close !== undefined && typeof o.close !== 'boolean') throw new BoardError(400, 'bad_request', 'issues.close is true or false');
        let sync = board.issues;
        if (!sync) {
            const remote = this.remoteOf(board);
            if (!remote) throw new BoardError(400, 'no_remote', NO_REMOTE);
            sync = { ...remote };
        }
        const next: IssueSync = { ...sync };
        if (o.label !== undefined) {
            const label = typeof o.label === 'string' ? o.label.trim().slice(0, 100) : '';
            if (label) next.label = label;
            else delete next.label;
        }
        if (o.close === true) delete next.close;
        else if (o.close === false) next.close = false;
        board.issues = next;
    }

    deleteBoard(idOrName: string): void {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        this.boards = this.boards.filter(b => b !== board);
        this.cards = this.cards.filter(c => c.boardId !== board.id);
        if (this.filesDir) {
            this.removeDir(path.join(this.filesDir, board.id));
            this.removeDir(path.join(this.filesDir, '.thumbs', board.id));
        }
        this.save();
        this.options.changed();
        this.options.changed(board.id);
    }

    // ── Cards ──────────────────────────────────────────────────────

    async addCard(boardIdOrName: string, input: Record<string, unknown>, from?: { threadId?: string }): Promise<{ card: CardView; error?: string }> {
        this.syncProjects();
        const board = this.findBoard(boardIdOrName);
        let title = text(input.title, 'title', TITLE_MAX)?.trim();
        const details = text(input.body, 'body') ?? '';
        // Only details: the card is named from them (Discord: edc).
        if (!title && details.trim()) title = await this.nameCard(details);
        if (!title) throw new BoardError(400, 'bad_request', 'a card needs a title, or details to name it from');
        const column = columnOf(input.column) ?? 'todo';
        const at = nowIso();
        const card: Card = {
            id: newId('c'),
            boardId: board.id,
            title,
            body: details,
            column: column === 'doing' ? 'todo' : column,
            order: this.cardsOf(board.id, column === 'doing' ? 'todo' : column).length,
            createdAt: at,
            updatedAt: at,
        };
        const placed = card.workspace;
        setOptional(card, 'workspace', optional(input.workspace, 'workspace'));
        setOptional(card, 'cwd', optional(input.cwd, 'cwd'));
        keepFolder(card, optional(input.workspaceFolder, 'workspaceFolder'), placed, () => this.workspaces());
        setOptional(card, 'agent', agentOf(input.agent));
        setOptional(card, 'model', modelOf(input.model));
        setOptional(card, 'reasoningEffort', reasoningEffortOf(input.reasoningEffort));
        this.log(card, { event: 'created', to: card.column });
        this.claim(card, this.staged(card, idList(input.attach, 'attach')));
        this.cards.push(card);
        this.save();
        this.options.changed(board.id);
        // Added straight to In progress: it starts now.
        const error = column === 'doing' ? await this.startCard(card, {}, from) : undefined;
        if (!error) void this.autoRun(board.id);
        return { card: this.card(card.id), ...(error ? { error } : {}) };
    }

    /** A title for a card given only details: the tool model's (options.nameCard), else their first line. */
    private async nameCard(details: string): Promise<string> {
        const line = details.trim().split('\n')[0].trim();
        const first = line.length > NAME_FALLBACK_MAX ? `${line.slice(0, NAME_FALLBACK_MAX - 1).trimEnd()}…` : line;
        if (!this.options.nameCard) return first;
        try {
            const named = await Promise.race([
                this.options.nameCard(details),
                new Promise<null>(r => setTimeout(() => r(null), NAME_TIMEOUT_MS).unref?.()),
            ]);
            const t = named?.replace(/\s+/g, ' ').trim();
            return t && t.length <= TITLE_MAX ? t : first;
        } catch (err) {
            console.warn('[Board] naming a card:', err instanceof Error ? err.message : err);
            return first;
        }
    }

    async updateCard(id: string, input: Record<string, unknown>, from?: { threadId?: string }): Promise<{ card: CardView; error?: string }> {
        this.syncProjects();
        const card = this.findCard(id);
        const title = text(input.title, 'title', TITLE_MAX)?.trim();
        if (input.title !== undefined && !title) throw new BoardError(400, 'bad_request', 'a card needs a title');
        const column = columnOf(input.column);
        let index: number | undefined;
        if (input.index !== undefined) {
            index = Number(input.index);
            if (!Number.isInteger(index) || index < 0) throw new BoardError(400, 'bad_request', 'index is a whole number from 0');
        }
        const detach = idList(input.detach, 'detach');
        const staged = this.staged(card, idList(input.attach, 'attach'), card.attachments?.filter(a => detach.includes(a.id)).length);
        this.detach(card, detach);
        this.claim(card, staged);
        if (title) card.title = title;
        const body = text(input.body, 'body');
        if (body !== undefined) card.body = body;
        const placed = card.workspace;
        setOptional(card, 'workspace', optional(input.workspace, 'workspace'));
        setOptional(card, 'cwd', optional(input.cwd, 'cwd'));
        keepFolder(card, optional(input.workspaceFolder, 'workspaceFolder'), placed, () => this.workspaces());
        setOptional(card, 'agent', agentOf(input.agent));
        setOptional(card, 'model', modelOf(input.model));
        setOptional(card, 'reasoningEffort', reasoningEffortOf(input.reasoningEffort));
        // Edited or moved by the person: an old start error is theirs to retry.
        delete card.error;
        card.updatedAt = nowIso();
        const was = card.column;
        if (column !== undefined || index !== undefined) this.place(card, column ?? card.column, index);
        if (column === 'done' && was !== 'done') card.finishedAt = card.updatedAt;
        let error: string | undefined;
        const live = this.liveChat(card);
        if (column === 'doing' && was !== 'doing' && !live) {
            // Moved into In progress with no chat working on it: start one.
            error = await this.startCard(card, {}, from);
        } else {
            this.save();
            this.options.changed(card.boardId);
        }
        if (column === 'done' && was !== 'done') {
            void this.archiveChat(card);
            void this.finishIssue(card.id);
        }
        void this.autoRun(card.boardId);
        return { card: this.card(card.id), ...(error ? { error } : {}) };
    }

    /** On a board that archives accepted cards' chats: archives this card's chat, unless it is working on something else again (or the board never started it). */
    private async archiveChat(card: Card): Promise<void> {
        const board = this.boards.find(b => b.id === card.boardId);
        const paneId = card.chat?.paneId;
        const host = this.options.herdr();
        if (!board?.archiveDone || !paneId || !host?.archive || card.tracked) return;
        // The same chat carrying on another card stays open.
        if (this.cards.some(c => c !== card && c.chat?.paneId === paneId && c.column !== 'done')) return;
        try {
            await host.archive(paneId);
            this.log(card, { event: 'archived', paneId });
        } catch (err) {
            this.log(card, { event: 'error', note: `archiving its chat: ${err instanceof Error ? err.message : String(err)}` });
        }
        this.save();
        this.options.changed(card.boardId);
    }

    deleteCard(id: string): void {
        this.syncProjects();
        const card = this.findCard(id);
        const board = this.boards.find(b => b.id === card.boardId);
        // Its item is not taken again.
        if (board?.projectSync && card.item) {
            const skip = [...new Set([...(board.projectSync.skip ?? []), card.item.id])].sort().slice(-PROJECT_SKIP_MAX);
            board.projectSync = { ...board.projectSync, skip };
        }
        // Its issue, still open, is not taken again.
        if (board?.issues && card.issue && !card.issue.closed && sameRepo(card.issue, board.issues)) {
            const skip = [...new Set([...(board.issues.skip ?? []), card.issue.number])].sort((a, b) => a - b).slice(-ISSUE_SKIP_MAX);
            board.issues = { ...board.issues, skip };
        }
        this.cards = this.cards.filter(c => c !== card);
        this.removeDir(this.cardDir(card));
        this.removeDir(this.thumbDir(card));
        this.renumber(card.boardId, card.column);
        this.save();
        this.options.changed(card.boardId);
        void this.autoRun(card.boardId);
    }

    /** Starts a card now: a new chat, or free chat `pane` continued. */
    async runCard(id: string, input: Record<string, unknown>, from?: { threadId?: string }): Promise<{ card: CardView; error?: string }> {
        this.syncProjects();
        const card = this.findCard(id);
        const pane = optional(input.pane, 'pane') ?? undefined;
        const error = await this.startCard(card, { pane }, from);
        void this.autoRun(card.boardId);
        return { card: this.card(card.id), ...(error ? { error } : {}) };
    }

    /** More work for a card's chat ("not yet: …"); the card goes back to In progress. */
    async sendCard(id: string, input: Record<string, unknown>, from?: { threadId?: string }): Promise<{ card: CardView; error?: string }> {
        this.syncProjects();
        const card = this.findCard(id);
        const note = text(input.text, 'text')?.trim();
        if (!note) throw new BoardError(400, 'bad_request', 'say what to send');
        const host = this.options.herdr();
        if (!host) throw new BoardError(502, 'herdr_unavailable', 'herdr is not set up on this computer');
        const live = this.liveChat(card);
        if (!card.chat || !live) {
            // Its chat is gone: a new one gets the card with the note.
            card.body = card.body.trim() ? `${card.body.trim()}\n\n${note}` : note;
            const error = await this.startCard(card, {}, from);
            return { card: this.card(card.id), ...(error ? { error } : {}) };
        }
        await host.start({ text: sendText(card, this.boards.find(b => b.id === card.boardId), note), pane: card.chat.paneId, thread_id: this.followThread(card, from) }, this.followTask(card, note));
        this.log(card, { event: 'sent', note });
        this.place(card, 'doing');
        delete card.error;
        delete card.finishedAt;
        card.updatedAt = nowIso();
        this.save();
        this.options.changed(card.boardId);
        return { card: this.card(card.id) };
    }

    // ── From the agents ────────────────────────────────────────────

    /**
     * Fills the board in from every agent chat on this computer: each chat no card holds yet becomes a card here,
     * in the column of its state (working or waiting on the user → In progress, else Review), followed like a
     * card's own chat from then on; then a chat is sent to read the chats and word their cards (`gatherPrompt`).
     * Again later: no chat gets a second card, and the chat sent before is used again (left alone while it works).
     */
    async gather(idOrName: string, from?: { threadId?: string }): Promise<{ board: BoardView; added: number; cards: string[]; paneId?: string; error?: string }> {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        const host = this.options.herdr();
        if (!host) throw new BoardError(502, 'herdr_unavailable', 'herdr is not set up on this computer');
        await host.ensureOnline();
        if (!host.online()) throw new BoardError(502, 'herdr_unavailable', 'herdr is not running');
        const snap = (host.snapshot() ?? {}) as { panes?: SnapPane[]; workspaces?: { workspace_id: string; label?: string }[] };
        const labels = new Map((snap.workspaces ?? []).map(w => [w.workspace_id, w.label || w.workspace_id]));
        const held = new Set(this.cards.flatMap(c => (c.chat ? [c.chat.paneId] : [])));
        const senders = new Set(this.boards.flatMap(b => (b.gather ? [b.gather.paneId] : [])));
        const panes = [...(snap.panes ?? [])].filter(p => p.agent).sort((a, b) => byId(a.pane_id, b.pane_id));
        const here = spacesOf(boardPlace(board), this.workspaces());
        const wrong = here && 'error' in here ? here.error : undefined;
        let added = 0;
        for (const p of panes) {
            if (held.has(p.pane_id) || senders.has(p.pane_id) || (here && ('error' in here || !here.has(p.workspace_id ?? '')))) continue;
            const status = p.agent_status || 'unknown';
            const column: Column = status === 'working' || status === 'blocked' ? 'doing' : 'review';
            const workspaceId = p.workspace_id ?? '';
            const workspace = labels.get(workspaceId) ?? workspaceId;
            const at = nowIso();
            const card: Card = {
                id: newId('c'),
                boardId: board.id,
                title: clip((p.turn_title || p.terminal_title_stripped || `${p.agent} in ${workspace || 'herdr'}`).replace(/\s+/g, ' ').trim(), TITLE_MAX),
                body: '',
                column,
                order: this.cardsOf(board.id, column).length,
                chat: { paneId: p.pane_id, workspaceId, workspace, agent: p.agent! },
                tracked: true,
                createdAt: at,
                updatedAt: at,
                startedAt: at,
            };
            if (column === 'review') card.finishedAt = at;
            this.log(card, { event: 'created', to: column, paneId: p.pane_id, note: `from its ${p.agent} chat` });
            this.cards.push(card);
            held.add(p.pane_id);
            added++;
        }
        if (added) {
            this.save();
            this.options.changed(board.id);
        }
        const live = new Map(panes.map(p => [p.pane_id, p]));
        const mine = this.cardsOf(board.id).filter(c => c.tracked && c.chat && live.has(c.chat.paneId));
        const cards = mine.map(c => ({ id: c.id, paneId: c.chat!.paneId, agent: c.chat!.agent, status: live.get(c.chat!.paneId)!.agent_status || 'unknown' }));
        const done = (more: { paneId?: string; error?: string } = {}) => ({ board: this.boardView(board, this.panes()), added, cards: cards.map(c => c.id), ...more });
        if (!cards.length) return done(wrong ? { error: wrong } : {});
        // The chat sent before, still open: busy, it is left to finish; else it is sent the board again.
        const before = board.gather ? live.get(board.gather.paneId) : undefined;
        if (before && (before.agent_status === 'working' || before.agent_status === 'blocked')) return done({ paneId: before.pane_id });
        if (!before && noPlace(boardPlace(board))) return done({ error: 'Say where it runs: set the board’s workspace or folder.' });
        const model = before ? undefined : board.model;
        const to = before ? {} : targetOf(boardPlace(board), this.workspaces());
        if ('error' in to) return done({ error: to.error });
        try {
            const result = await host.start({
                text: gatherPrompt(board, cards),
                ...(before ? { pane: before.pane_id } : { workspace: to.workspace, cwd: to.cwd, ...(to.fresh ? { new_workspace: true } : {}), agent: board.agent, title: gatherTitle(board) }),
                ...(model ? { args: ['--model', model] } : {}),
                thread_id: from?.threadId,
            });
            if (!this.boards.includes(board)) return done({ paneId: result.pane_id });
            board.gather = { paneId: result.pane_id, at: nowIso() };
            this.save();
            this.options.changed(board.id);
            return done({ paneId: result.pane_id });
        } catch (err) {
            return done({ error: err instanceof Error ? err.message : String(err) });
        }
    }

    // ── Starting ───────────────────────────────────────────────────

    /** The card's chat while it still exists, from the latest snapshot; undefined when gone (or herdr is down). */
    private liveChat(card: Card): SnapPane | undefined {
        if (!card.chat) return undefined;
        const pane = this.panes()?.get(card.chat.paneId);
        return pane?.agent ? pane : undefined;
    }

    /** The conversation that follows this card's chat: the asker's (the personal agent's run), else the main one for a followed board. */
    private followThread(card: Card, from?: { threadId?: string }): string | undefined {
        if (from?.threadId) return from.threadId;
        const board = this.boards.find(b => b.id === card.boardId);
        return board?.follow ? (this.options.herdr()?.mainThread() ?? undefined) : undefined;
    }

    private followTask(card: Card, task: string): string {
        const board = this.boards.find(b => b.id === card.boardId);
        return `${task}\n\n(Card ${card.id} on the board “${board?.name ?? card.boardId}”. It moves to Review by itself when the chat stops; when the work is done the way the user counts it, \`alma board move ${card.id} done\`.)`;
    }

    /** Opens the card's chat and sends it the card; returns the error that stopped it, if one did. */
    private async startCard(card: Card, opts: { pane?: string }, from?: { threadId?: string }): Promise<string | undefined> {
        if (this.starting.has(card.id)) return undefined;
        const board = this.boards.find(b => b.id === card.boardId);
        const host = this.options.herdr();
        const fail = (message: string) => {
            card.error = message;
            this.log(card, { event: 'error', note: message });
            if (card.column === 'doing') this.place(card, 'todo', 0);
            card.updatedAt = nowIso();
            this.save();
            this.options.changed(card.boardId);
            return message;
        };
        if (!host) return fail('herdr is not set up on this computer');
        if (!opts.pane && noPlace(placeOf(card, board))) return fail('Say where it runs: set the board’s workspace or folder (or the card’s).');
        this.starting.add(card.id);
        try {
            await host.ensureOnline();
            if (!host.online()) return fail('herdr is not running');
            const all = opts.pane ? [] : this.workspaces();
            const to = opts.pane ? {} : targetOf(placeOf(card, board, all), all);
            if ('error' in to) return fail(to.error);
            const task = taskText(card);
            const agent = card.agent ?? board?.agent;
            // A chat that is already open (--pane) keeps the model it runs on.
            const model = opts.pane ? undefined : cardModel(card, board);
            const reasoningEffort = opts.pane ? undefined : card.reasoningEffort;
            const worktree = !opts.pane && !!board?.worktrees;
            const prompt = board
                ? cardPrompt(card, board, this.cardsOf(board.id), 'doing', opts.pane ? { model: '' } : { workspace: to.name ?? '', cwd: to.cwd ?? '', agent, model, worktree })
                : task;
            const result = await host.start(
                {
                    text: prompt,
                    pane: opts.pane,
                    workspace: to.workspace,
                    cwd: to.cwd,
                    ...(opts.pane ? {} : { new_workspace: true }),
                    ...(worktree ? { worktree: true } : {}),
                    agent,
                    ...(model ? { args: ['--model', model] } : {}),
                    ...(reasoningEffort ? { reasoningEffort } : {}),
                    title: clip(card.title, 60),
                    thread_id: this.followThread(card, from),
                },
                this.followTask(card, task)
            );
            card.chat = { paneId: result.pane_id, workspaceId: result.workspace_id, workspace: result.workspace, agent: result.agent };
            if (card.column !== 'doing') this.place(card, 'doing');
            this.log(card, { event: 'started', paneId: result.pane_id, note: `${result.agent} in ${result.workspace}${result.branch ? ` (${result.branch})` : ''}` });
            delete card.error;
            delete card.lastReply;
            delete card.finishedAt;
            card.startedAt = card.updatedAt = nowIso();
            this.missing.delete(card.id);
            this.save();
            this.options.changed(card.boardId);
            return undefined;
        } catch (err) {
            return fail(err instanceof Error ? err.message : String(err));
        } finally {
            this.starting.delete(card.id);
        }
    }

    /** Fills a board's free In-progress slots from the top of To do. */
    async autoRun(boardId: string): Promise<void> {
        const board = this.boards.find(b => b.id === boardId);
        if (!board || board.parallel <= 0 || this.absent.has(boardId) || this.autoRunning.has(boardId)) return;
        const host = this.options.herdr();
        if (!host?.online()) return;
        this.autoRunning.add(boardId);
        try {
            for (;;) {
                if (!this.boards.includes(board) || board.parallel <= 0 || this.absent.has(boardId)) return;
                // Peak hours: nothing new starts; the tick tries again once they are over.
                if (pausedAt(board.pause, new Date(this.options.now?.() ?? Date.now()))) return;
                const busy = new Set(this.cardsOf(boardId, 'doing').map(c => c.id));
                for (const id of this.starting) if (this.cards.find(c => c.id === id)?.boardId === boardId) busy.add(id);
                const doing = busy.size;
                if (doing >= board.parallel) return;
                // A card that failed to start waits for the person (edit or move clears it).
                const next = this.cardsOf(boardId, 'todo').find(c => !c.error && !this.starting.has(c.id));
                if (!next) return;
                await this.startCard(next, {});
            }
        } finally {
            this.autoRunning.delete(boardId);
        }
    }

    // ── Following the chats ───────────────────────────────────────

    statusChanged(paneId: string, from: string, to: string): void {
        const cards = this.cards.filter(c => c.chat?.paneId === paneId && this.shown(c));
        if (!cards.length) return;
        const pending = this.settle.get(paneId);
        if (pending) clearTimeout(pending);
        this.settle.delete(paneId);
        if (to === 'working') {
            for (const c of cards) {
                if (c.column !== 'review') continue;
                this.place(c, 'doing');
                delete c.finishedAt;
                c.updatedAt = nowIso();
            }
            this.save();
        } else if (from === 'working' && (to === 'done' || to === 'idle')) {
            const timer = setTimeout(() => {
                this.settle.delete(paneId);
                void this.chatStopped(paneId, to);
            }, SETTLE_MS);
            timer.unref?.();
            this.settle.set(paneId, timer);
        }
        // Status alone (working ↔ blocked) changes what the card shows.
        for (const b of new Set(cards.map(c => c.boardId))) this.options.changed(b);
    }

    /** A card's chat stopped and held still: its card goes to Review with the chat's last words. */
    async chatStopped(paneId: string, status: string): Promise<void> {
        const pane = this.panes()?.get(paneId);
        if (pane && pane.agent_status !== status) return;
        const host = this.options.herdr();
        const reply = host ? await host.lastReply(paneId).catch(() => null) : null;
        const boards = new Set<string>();
        for (const c of this.cards) {
            if (c.chat?.paneId !== paneId || c.column !== 'doing' || !this.shown(c)) continue;
            this.toReview(c, reply);
            boards.add(c.boardId);
        }
        if (!boards.size) return;
        this.save();
        for (const b of boards) {
            this.options.changed(b);
            void this.autoRun(b);
        }
    }

    private toReview(c: Card, reply: string | null): void {
        this.place(c, 'review');
        if (reply) c.lastReply = clip(reply.trim(), REPLY_MAX);
        c.finishedAt = c.updatedAt = nowIso();
    }

    /** In-progress cards whose chat was closed go to Review; boards with room start more. */
    sweep(): void {
        // A pull or a teammate's edit shows up within a tick.
        this.syncProjects();
        this.syncIssuesDue();
        this.projectsDue();
        const panes = this.panes();
        if (!panes) return;
        const boards = new Set<string>();
        for (const c of this.cards) {
            if (c.column !== 'doing' || !c.chat || this.starting.has(c.id)) continue;
            const pane = panes.get(c.chat.paneId);
            if (pane?.agent) {
                this.missing.delete(c.id);
                continue;
            }
            const n = (this.missing.get(c.id) ?? 0) + 1;
            this.missing.set(c.id, n);
            if (n < GONE_TICKS) continue;
            this.missing.delete(c.id);
            this.toReview(c, null);
            boards.add(c.boardId);
        }
        if (boards.size) this.save();
        for (const b of boards) this.options.changed(b);
        for (const b of this.boards) if (b.parallel > 0) void this.autoRun(b.id);
        this.announceChatChanges();
    }

    // ── Issues (issues.ts) ─────────────────────────────────────────

    private now(): number {
        return this.options.now?.() ?? Date.now();
    }

    /** The folder whose git remote has a board's issues: its project, else its folder or its workspace's. */
    private issueDir(board: Board): string | undefined {
        if (board.projectDir) return board.projectDir;
        const dir = this.projectDirOf(board);
        return typeof dir === 'string' ? dir : undefined;
    }

    /** The repo of a board's folder (read again after REMOTE_TTL_MS: every board view asks). */
    private remoteOf(board: Board): IssueRemote | null {
        const dir = this.issueDir(board);
        if (!dir) return null;
        const now = this.now();
        const hit = this.remotes.get(dir);
        if (hit && now - hit.at < REMOTE_TTL_MS) return hit.remote;
        const remote = issueRemote(dir);
        this.remotes.set(dir, { at: now, remote });
        return remote;
    }

    /** Syncs the issues of each board whose last sync is ISSUE_SYNC_MS old. */
    private syncIssuesDue(): void {
        const now = this.now();
        for (const b of this.boards) {
            if (!b.issues || this.absent.has(b.id) || this.issueBusy.has(b.id)) continue;
            const last = this.issueRuns.get(b.id);
            if (last !== undefined && now - last < ISSUE_SYNC_MS) continue;
            void this.issueSync(b.id);
        }
    }

    /** Syncs a board's issues now (`alma board sync`, a client's refresh): the board as it is after. */
    async syncIssues(idOrName: string): Promise<BoardView> {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        if (!board.issues) throw new BoardError(400, 'bad_request', `board "${board.name}" does not sync issues; turn it on with \`alma board set ${board.id} --issues on\``);
        await this.issueSync(board.id);
        return this.boardView(this.findBoard(board.id), this.panes());
    }

    /** One sync of a board's issues at a time: a second ask waits for the one running. */
    private issueSync(boardId: string): Promise<void> {
        const running = this.issueBusy.get(boardId);
        if (running) return running;
        this.issueRuns.set(boardId, this.now());
        const run = this.runIssueSync(boardId)
            .catch(err => console.warn('[board] syncing issues:', err instanceof Error ? err.message : err))
            .finally(() => this.issueBusy.delete(boardId));
        this.issueBusy.set(boardId, run);
        return run;
    }

    /** The board, while it still syncs `repo`'s issues (a CLI call takes a while). */
    private syncing(boardId: string, repo: IssueRemote): Board | undefined {
        const b = this.boards.find(x => x.id === boardId);
        return b?.issues && !this.absent.has(b.id) && b.issues.provider === repo.provider && sameRepo(b.issues, repo) ? b : undefined;
    }

    /**
     * Open issues come in as To do cards (none twice); a card takes its issue's
     * edits unless it was edited here; an issue closed moves its card to Done,
     * one reopened brings it back; a Done card whose issue is still open has it
     * closed.
     */
    private async runIssueSync(boardId: string): Promise<void> {
        let board = this.boards.find(b => b.id === boardId);
        const sync = board?.issues;
        if (!board || !sync || this.absent.has(boardId)) return;
        const cwd = this.issueDir(board);
        const listed = await this.issueCli.list(sync, { state: 'open', label: sync.label, cwd });
        board = this.syncing(boardId, sync);
        if (!board) return;
        if ('error' in listed) return this.issueFailed(board, listed.error, false);
        let changed = this.takeOpenIssues(board, listed.issues);
        const open = new Set(listed.issues.map(i => i.number));
        const missing = this.cards
            .filter(c => c.boardId === boardId && this.shown(c) && c.issue && !c.issue.closed && sameRepo(c.issue, sync) && !open.has(c.issue.number))
            .sort((a, b) => (this.viewed.get(a.id) ?? 0) - (this.viewed.get(b.id) ?? 0) || byId(a.id, b.id));
        if (missing.length) {
            const at = this.now();
            for (const c of missing) this.viewed.set(c.id, at);
            const seen = await this.issueCli.check(
                sync,
                missing.map(c => c.issue!.number),
                cwd
            );
            board = this.syncing(boardId, sync);
            if (!board) return;
            if ('error' in seen) return this.issueFailed(board, seen.error, changed);
            for (const i of seen.issues) {
                if (i.open) open.add(i.number);
                changed = this.takeIssue(board, i) || changed;
            }
        }
        // Done, its issue still open: closing it failed before, or was not tried.
        if (board.issues!.close !== false) {
            for (const c of this.cards) {
                if (c.boardId === boardId && this.shown(c) && c.column === 'done' && c.issue && !c.issue.closed && open.has(c.issue.number) && sameRepo(c.issue, sync)) void this.finishIssue(c.id);
            }
        }
        if (board.issuesError !== undefined) {
            delete board.issuesError;
            changed = true;
        }
        if (changed) {
            this.save();
            this.options.changed(boardId);
        }
    }

    private issueFailed(board: Board, error: string, changed: boolean): void {
        if (board.issuesError !== error) {
            board.issuesError = error;
            changed = true;
        }
        if (!changed) return;
        this.save();
        this.options.changed(board.id);
    }

    /** Takes the open issues: new ones as To do cards, the oldest first; edits and reopenings for the cards there are. */
    private takeOpenIssues(board: Board, issues: RemoteIssue[]): boolean {
        const sync = board.issues!;
        let changed = this.dedupeIssueCards(board);
        // A card a project file no longer shows still holds its issue.
        const known = new Set(this.cards.filter(c => c.boardId === board.id && c.issue).map(c => issueKey(c.issue!)));
        const skip = new Set(sync.skip ?? []);
        for (const i of [...issues].sort((a, b) => a.number - b.number)) {
            const key = issueKey({ ...sync, number: i.number });
            if (known.has(key) || skip.has(i.number)) continue;
            known.add(key);
            this.addIssueCard(board, i, key);
            changed = true;
        }
        for (const i of issues) changed = this.takeIssue(board, i) || changed;
        return changed;
    }

    private addIssueCard(board: Board, i: RemoteIssue, key: string): void {
        const sync = board.issues!;
        let id = issueCardId(board.id, key);
        if (this.cards.some(c => c.id === id)) id = newId('c');
        const { title, body } = issueText(i);
        const at = nowIso();
        const card: Card = {
            id,
            boardId: board.id,
            title,
            body,
            column: 'todo',
            order: this.cardsOf(board.id, 'todo').length,
            createdAt: at,
            updatedAt: at,
            issue: { provider: sync.provider, host: sync.host, repo: sync.repo, number: i.number, url: i.url, sig: issueSig(title, body) },
        };
        this.log(card, { event: 'created', to: 'todo', note: `from issue #${i.number}` });
        this.cards.push(card);
    }

    /**
     * One card per issue: two teammates who linked the same issue to cards of
     * their own keep the one that was started, else the lowest id — decided by
     * what the project file shares, so every computer keeps the same. The others
     * go, or, holding a chat or files here, keep them and lose the link.
     */
    private dedupeIssueCards(board: Board): boolean {
        const groups = new Map<string, Card[]>();
        for (const c of this.cards) {
            if (c.boardId !== board.id || !c.issue || !this.shown(c)) continue;
            const k = issueKey(c.issue);
            groups.set(k, [...(groups.get(k) ?? []), c]);
        }
        let changed = false;
        for (const list of groups.values()) {
            if (list.length < 2) continue;
            list.sort((a, b) => Number(!a.startedAt) - Number(!b.startedAt) || byId(a.id, b.id));
            for (const c of list.slice(1)) {
                changed = true;
                if (c.chat || c.attachments?.length) {
                    delete c.issue;
                    c.updatedAt = nowIso();
                    continue;
                }
                this.cards = this.cards.filter(x => x !== c);
                this.renumber(board.id, c.column);
            }
        }
        return changed;
    }

    /** What an issue says now, for the card that stands for it; true when the card changed. */
    private takeIssue(board: Board, i: RemoteIssue): boolean {
        const sync = board.issues!;
        let changed = false;
        for (const c of this.cards) {
            if (c.boardId !== board.id || !this.shown(c) || !c.issue || c.issue.number !== i.number || !sameRepo(c.issue, sync)) continue;
            if (i.url && c.issue.url !== i.url) {
                c.issue = { ...c.issue, url: i.url };
                changed = true;
            }
            if (!i.open) {
                if (c.issue.closed) continue;
                c.issue = { ...c.issue, closed: true };
                this.log(c, { event: 'issue', note: `#${i.number} was closed` });
                if (c.column !== 'done') {
                    this.place(c, 'done');
                    c.finishedAt = c.updatedAt = nowIso();
                    void this.archiveChat(c);
                }
                changed = true;
                continue;
            }
            if (c.issue.closed) {
                const { closed: _closed, ...ref } = c.issue;
                c.issue = ref;
                this.log(c, { event: 'issue', note: `#${i.number} was reopened` });
                if (c.column === 'done') {
                    this.place(c, 'todo');
                    c.updatedAt = nowIso();
                }
                changed = true;
            }
            const { title, body } = issueText(i);
            const sig = issueSig(title, body);
            if (c.title === title && c.body === body) {
                if (c.issue.sig !== sig) {
                    c.issue = { ...c.issue, sig };
                    changed = true;
                }
            } else if (issueSig(c.title, c.body) === c.issue.sig) {
                // Not edited here since it last took the issue's text: it takes the new.
                c.title = title;
                c.body = body;
                c.issue = { ...c.issue, sig };
                c.updatedAt = nowIso();
                changed = true;
            }
        }
        return changed;
    }

    /** A card reached Done: its issue gets a short summary and is closed (unless the board says not to). */
    private async finishIssue(cardId: string): Promise<void> {
        const card = this.cards.find(c => c.id === cardId);
        const board = card && this.boards.find(b => b.id === card.boardId);
        const sync = board?.issues;
        if (!card?.issue || card.issue.closed || !board || !sync || sync.close === false || !sameRepo(card.issue, sync) || this.finishing.has(cardId)) return;
        this.finishing.add(cardId);
        try {
            const ref = card.issue;
            const r = await this.issueCli.close(ref, ref.number, issueSummary(board.name, card.lastReply), this.issueDir(board));
            const c = this.cards.find(x => x.id === cardId);
            if (!c?.issue || c.issue.number !== ref.number || !sameRepo(c.issue, ref)) return;
            if ('error' in r) {
                c.error = r.error;
                this.log(c, { event: 'error', note: `closing issue #${ref.number}: ${r.error}` });
            } else {
                c.issue = { ...c.issue, closed: true };
                delete c.error;
                this.log(c, { event: 'issue', note: `closed #${ref.number}` });
            }
            this.save();
            this.options.changed(c.boardId);
        } finally {
            this.finishing.delete(cardId);
        }
    }

    /** Opens an issue from a card (its title and body) and links the two. */
    async createIssue(id: string): Promise<{ card: CardView }> {
        this.syncProjects();
        const card = this.findCard(id);
        if (card.issue) throw new BoardError(409, 'exists', `${card.id} is already issue #${card.issue.number} (${card.issue.url})`);
        const board = this.boards.find(b => b.id === card.boardId)!;
        const remote = board.issues ?? this.remoteOf(board);
        if (!remote) throw new BoardError(400, 'no_remote', NO_REMOTE);
        if (this.finishing.has(id)) throw new BoardError(409, 'busy', `an issue for ${card.id} is being opened`);
        this.finishing.add(id);
        try {
            const r = await this.issueCli.create(remote, card.title, card.body, board.issues?.label, this.issueDir(board));
            if ('error' in r) throw new BoardError(400, 'issue_failed', r.error);
            const c = this.findCard(id);
            c.issue = { provider: remote.provider, host: remote.host, repo: remote.repo, number: r.number, url: r.url, sig: issueSig(c.title, c.body) };
            this.log(c, { event: 'issue', note: `opened #${r.number}` });
            this.save();
            this.options.changed(c.boardId);
            return { card: this.card(id) };
        } finally {
            this.finishing.delete(id);
        }
    }

    // ── Projects (projects.ts) ─────────────────────────────────────

    /** Syncs the project of each board whose last project sync is ISSUE_SYNC_MS old. */
    private projectsDue(): void {
        const now = this.now();
        for (const b of this.boards) {
            if (!b.projectSync || this.absent.has(b.id) || this.projectBusy.has(b.id)) continue;
            const last = this.projectRuns.get(b.id);
            if (last !== undefined && now - last < ISSUE_SYNC_MS) continue;
            void this.projectRun(b.id);
        }
    }

    /** Syncs a board with its project now (`alma board sync`, a client's refresh): the board as it is after. */
    async syncWithProject(idOrName: string): Promise<BoardView> {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        if (!board.projectSync) throw new BoardError(400, 'bad_request', `board "${board.name}" does not sync with a project; link one with \`alma board set ${board.id} --sync-project <number>\``);
        await this.projectRun(board.id);
        // A card moved while it ran is sent by the run after.
        while (this.projectBusy.has(board.id)) await this.projectBusy.get(board.id);
        return this.boardView(this.findBoard(board.id), this.panes());
    }

    /** One project sync per board at a time; an ask while one runs runs once more after it. */
    private projectRun(boardId: string): Promise<void> {
        const running = this.projectBusy.get(boardId);
        if (running) {
            this.projectAgain.add(boardId);
            return running;
        }
        this.projectRuns.set(boardId, this.now());
        const run = this.runProjectSync(boardId)
            .catch(err => console.warn('[board] syncing a project:', err instanceof Error ? err.message : err))
            .finally(() => {
                this.projectBusy.delete(boardId);
                if (this.projectAgain.delete(boardId)) void this.projectRun(boardId);
            });
        this.projectBusy.set(boardId, run);
        return run;
    }

    /** The board, while it is still linked to `link`'s project (a CLI call takes a while). */
    private linked(boardId: string, link: ProjectLink): Board | undefined {
        const b = this.boards.find(x => x.id === boardId);
        return b && !this.absent.has(b.id) && sameProject(b.projectSync, link) ? b : undefined;
    }

    /**
     * The project's items come in as cards (an issue's is the card issue sync
     * makes for it, never a second); each card and its item then agree on a
     * column (reconcileItem): an item moved there moves its card, a card moved
     * here sets its item's status. A card whose item left the project keeps
     * its place and loses the link.
     */
    private async runProjectSync(boardId: string): Promise<void> {
        let board = this.boards.find(b => b.id === boardId);
        const link = board?.projectSync;
        if (!board || !link || this.absent.has(boardId)) return;
        const cwd = this.issueDir(board);
        const read = await this.projectCli.read(link, cwd);
        board = this.linked(boardId, link);
        if (!board) return;
        if ('error' in read) return this.projectFailed(board, read.error);
        const project = read.project;
        const unmatched = mapProblem(board, link, project);
        if (unmatched) return this.projectFailed(board, unmatched);
        const map = link.map;
        let changed = this.dedupeIssueCards(board);
        const pushes: { cardId: string; itemId: string; option: ProjectOption }[] = [];
        const seen = new Set<string>();
        const skip = new Set(link.skip ?? []);
        this.fromProject = true;
        try {
            for (const item of project.items) {
                if (seen.has(item.id)) continue;
                seen.add(item.id);
                const found = this.itemCard(board, link, item);
                // A card a project file no longer shows still holds its item.
                if (found === 'hidden') continue;
                if (!found) {
                    if (skip.has(item.id)) continue;
                    this.addItemCard(board, link, item, project);
                    changed = true;
                    continue;
                }
                const c = found;
                if (c.item?.id !== item.id) {
                    c.item = { id: item.id };
                    changed = true;
                }
                const key = item.kind === 'issue' ? itemKey(link.host, item) : undefined;
                if (key && !c.issue) {
                    c.issue = { provider: link.provider, host: link.host, repo: item.repo!, number: item.number!, url: item.url ?? '', sig: issueSig(c.title, c.body), ...(item.closed ? { closed: true } : {}) };
                    changed = true;
                }
                changed = this.takeItemText(c, item) || changed;
                const ref = c.item!;
                const r = reconcileItem(c.column, ref, item, project.options, map);
                const status = item.status ?? '';
                if (r.act === 'push') {
                    pushes.push({ cardId: c.id, itemId: item.id, option: r.option });
                    continue;
                }
                if (r.act === 'hold') continue;
                if (r.act === 'move') {
                    const was = c.column;
                    this.place(c, r.column);
                    c.updatedAt = nowIso();
                    this.log(c, { event: 'project', note: `its item moved to ${status}` });
                    if (r.column === 'done' && was !== 'done') {
                        c.finishedAt = c.updatedAt;
                        void this.archiveChat(c);
                    }
                    changed = true;
                }
                if (ref.status !== status) {
                    c.item = { ...c.item!, status };
                    changed = true;
                }
            }
            // Gone from the project (removed there, or archived): the card stays, unlinked.
            if (project.complete) {
                for (const c of this.cards) {
                    if (c.boardId !== boardId || !this.shown(c) || !c.item || seen.has(c.item.id)) continue;
                    delete c.item;
                    this.log(c, { event: 'project', note: 'its item left the project' });
                    changed = true;
                }
            }
        } finally {
            this.fromProject = false;
        }
        if (board.projectSyncError !== undefined) {
            delete board.projectSyncError;
            changed = true;
        }
        if (changed) {
            this.save();
            this.options.changed(boardId);
        }
        for (const p of pushes) {
            const r = await this.projectCli.move(link, project, p.itemId, p.option, cwd);
            board = this.linked(boardId, link);
            if (!board) return;
            if ('error' in r) return this.projectFailed(board, r.error);
            const c = this.cards.find(x => x.id === p.cardId && x.item?.id === p.itemId);
            // Moved again since: the next run sends that.
            if (!c || statusNorm(optionFor(project.options, c.column, map)?.name) !== statusNorm(p.option.name)) continue;
            c.item = { ...c.item!, status: p.option.name };
            this.log(c, { event: 'project', note: `set its item to ${p.option.name}` });
            this.save();
            this.options.changed(boardId);
        }
    }

    private projectFailed(board: Board, error: string): void {
        if (board.projectSyncError === error) return;
        board.projectSyncError = error;
        this.save();
        this.options.changed(board.id);
    }

    /** The card of an item: the one linked to it, else its issue's card, else the card its id would make; 'hidden' when that card is out of its project file. */
    private itemCard(board: Board, link: ProjectLink, item: RemoteItem): Card | 'hidden' | undefined {
        const mine = this.cards.filter(c => c.boardId === board.id);
        const pick = (c: Card | undefined) => (c ? (this.shown(c) ? c : 'hidden') : undefined);
        const linked = mine.find(c => c.item?.id === item.id);
        if (linked) return pick(linked);
        const key = itemKey(link.host, item);
        if (key && item.kind === 'issue') {
            const byIssue = mine.filter(c => c.issue && issueKey(c.issue) === key).sort((a, b) => Number(!!a.item) - Number(!!b.item) || byId(a.id, b.id))[0];
            if (byIssue) return pick(byIssue);
        }
        const id = issueCardId(board.id, key ?? draftKey(item.id));
        return pick(mine.find(c => c.id === id && !c.item));
    }

    private addItemCard(board: Board, link: ProjectLink, item: RemoteItem, project: RemoteProject): void {
        const key = itemKey(link.host, item);
        let id = issueCardId(board.id, key ?? draftKey(item.id));
        if (this.cards.some(c => c.id === id)) id = newId('c');
        const { title, body } = itemText(item);
        const column = columnFor(project.options, item.status, link.map) ?? 'todo';
        const at = nowIso();
        const card: Card = {
            id,
            boardId: board.id,
            title,
            body,
            column,
            order: this.cardsOf(board.id, column).length,
            createdAt: at,
            updatedAt: at,
            ...(column === 'done' ? { finishedAt: at } : {}),
            item: { id: item.id, status: item.status ?? '', sig: itemSig(title, body) },
        };
        if (key && item.kind === 'issue') {
            card.issue = { provider: link.provider, host: link.host, repo: item.repo!, number: item.number!, url: item.url ?? '', sig: issueSig(title, body), ...(item.closed ? { closed: true } : {}) };
        }
        const from = item.number ? `${item.repo}#${item.number}` : 'a draft';
        this.log(card, { event: 'created', to: column, note: `from project item ${from}` });
        this.cards.push(card);
    }

    /** An item's title and body, for its card unless the card was edited here since it last took them. */
    private takeItemText(c: Card, item: RemoteItem): boolean {
        const { title, body } = itemText(item);
        const sig = itemSig(title, body);
        const ref = c.item!;
        if (c.title === title && c.body === body) {
            if (ref.sig === sig) return false;
            c.item = { ...ref, sig };
            return true;
        }
        if (!ref.sig || ref.sig === sig || itemSig(c.title, c.body) !== ref.sig) return false;
        c.title = title;
        c.body = body;
        c.item = { ...ref, sig };
        c.updatedAt = nowIso();
        return true;
    }

    /** The projects a board can follow: its repo owner's (or `owner`'s). */
    async listProjects(idOrName: string, owner?: unknown): Promise<{ projects: ProjectSummary[] }> {
        this.syncProjects();
        const board = this.findBoard(idOrName);
        const remote = board.issues ?? this.remoteOf(board);
        if (!remote) throw new BoardError(400, 'no_remote', NO_REMOTE);
        const who = typeof owner === 'string' && owner.trim() ? owner.trim() : remote.repo.split('/')[0];
        if (!/^[^/\s]+$/.test(who)) throw new BoardError(400, 'bad_request', 'owner is a user or organization name');
        const r = await this.projectCli.list(remote, who, this.issueDir(board));
        if ('error' in r) throw new BoardError(400, 'project_failed', r.error);
        return { projects: r.projects };
    }

    /**
     * Puts a card in its board's project at its column's status: as its issue
     * when it has one, else as a draft (GitHub) or, on Gitea, which has no
     * drafts, as an issue opened for it first.
     */
    async addToProject(id: string): Promise<{ card: CardView }> {
        this.syncProjects();
        let card = this.findCard(id);
        const board = this.boards.find(b => b.id === card.boardId)!;
        const link = board.projectSync;
        if (!link) throw new BoardError(400, 'bad_request', `board "${board.name}" does not sync with a project; link one with \`alma board set ${board.id} --sync-project <number>\``);
        if (card.item) throw new BoardError(409, 'exists', `${card.id} is already in the project`);
        if (!card.issue && link.provider === 'gitea') {
            await this.createIssue(id);
            card = this.findCard(id);
        }
        if (this.finishing.has(id)) throw new BoardError(409, 'busy', `${card.id} is being added`);
        this.finishing.add(id);
        try {
            const cwd = this.issueDir(board);
            const read = await this.projectCli.read(link, cwd, false);
            if ('error' in read) throw new BoardError(400, 'project_failed', read.error);
            const c = this.findCard(id);
            const option = optionFor(read.project.options, c.column, link.map);
            const issue = c.issue;
            const r = await this.projectCli.add(
                link,
                read.project,
                issue ? { url: issue.url || `https://${issue.host}/${issue.repo}/issues/${issue.number}`, repo: issue.repo, number: issue.number, title: c.title, body: c.body } : { title: c.title, body: c.body },
                option,
                cwd
            );
            if ('error' in r) throw new BoardError(400, 'project_failed', r.error);
            const after = this.findCard(id);
            after.item = { id: r.id, ...(option ? { status: option.name } : {}), sig: itemSig(after.title, after.body) };
            this.log(after, { event: 'project', note: option ? `added to the project as ${option.name}` : 'added to the project' });
            this.save();
            this.options.changed(after.boardId);
            return { card: this.card(id) };
        } finally {
            this.finishing.delete(id);
        }
    }

    /** Sends `changed` for each board whose cards' chats show a different status or title than last time. */
    announceChatChanges(): void {
        const panes = this.panes();
        if (!panes) return;
        const sig = new Map<string, string>();
        for (const c of this.cards) {
            if (!c.chat) continue;
            const v = this.cardView(c, panes).chat!;
            sig.set(c.boardId, `${sig.get(c.boardId) ?? ''}${c.id}:${v.status}:${v.title ?? ''};`);
        }
        for (const [boardId, s] of sig) {
            const before = this.seen.get(boardId);
            this.seen.set(boardId, s);
            if (before !== undefined && before !== s) this.options.changed(boardId);
        }
        for (const id of [...this.seen.keys()]) if (!sig.has(id)) this.seen.delete(id);
    }

    private log(card: Card, e: Omit<CardEvent, 'at'>): void {
        const h = (card.history ??= []);
        h.push({ at: nowIso(), ...e, ...(e.note ? { note: clip(e.note.replace(/\s+/g, ' ').trim(), 200) } : {}) });
        if (h.length > HISTORY_MAX) h.splice(0, h.length - HISTORY_MAX);
    }

    // ── Attachments ────────────────────────────────────────────────

    private dirs(): string {
        if (!this.filesDir) throw new BoardError(400, 'unsupported', 'this Alma keeps no files for cards');
        return this.filesDir;
    }

    private cardDir(card: Pick<Card, 'id' | 'boardId'>): string | null {
        return this.filesDir ? path.join(this.filesDir, card.boardId, 'attachments', card.id) : null;
    }

    private thumbDir(card: Pick<Card, 'id' | 'boardId'>): string | null {
        return this.filesDir ? path.join(this.filesDir, '.thumbs', card.boardId, card.id) : null;
    }

    private removeDir(dir: string | null): void {
        if (!dir) return;
        try {
            fs.rmSync(dir, { recursive: true, force: true });
        } catch (err) {
            console.warn('[board] removing files failed:', err instanceof Error ? err.message : err);
        }
    }

    /** An upload waiting for its card (`attach: [id]` on a card's POST or PATCH claims it): files arrive before the card that runs them. */
    stageAttachment(rawName: unknown, data: Buffer, mime?: string): Omit<CardAttachment, 'path'> {
        const root = this.dirs();
        if (!data.length) throw new BoardError(400, 'bad_request', 'the file is empty');
        if (data.length > ATTACH_MAX_BYTES) throw new BoardError(413, 'too_large', `a file is at most ${sizeText(ATTACH_MAX_BYTES)}`);
        this.pruneStaging();
        const sniffed = sniffImage(data.subarray(0, 16));
        const name = attachmentName(rawName, sniffed);
        const ext = extOf(name);
        const kind: CardAttachment['kind'] = sniffed || IMAGE_TYPES[ext] ? 'image' : 'file';
        const type = (sniffed && IMAGE_TYPES[sniffed]) || IMAGE_TYPES[ext] || FILE_TYPES[ext] || (mime && /^[\w.+-]+\/[\w.+-]+/.test(mime) ? mime.split(';')[0] : undefined);
        const id = newId('a');
        const dir = path.join(root, '.staging', id);
        fs.mkdirSync(path.join(dir, 'f'), { recursive: true });
        fs.writeFileSync(path.join(dir, 'f', name), data);
        const meta = { id, name, kind, bytes: data.length, ...(type ? { mime: type } : {}), addedAt: nowIso() };
        fs.writeFileSync(path.join(dir, 'meta.json'), JSON.stringify(meta));
        return meta;
    }

    /** Staged uploads `ids`, every one found (or a 400) before anything moves; `leaving` = files the same edit removes. */
    private staged(card: Card, ids: string[], leaving = 0): { dir: string; meta: Omit<CardAttachment, 'path'> }[] {
        if (!ids.length) return [];
        const root = this.dirs();
        if ((card.attachments?.length ?? 0) - leaving + ids.length > ATTACH_MAX) throw new BoardError(400, 'too_many', `a card holds at most ${ATTACH_MAX} files`);
        return ids.map(id => {
            if (!/^a_[0-9a-z]+$/.test(id)) throw new BoardError(400, 'bad_request', `no uploaded file ${id}`);
            const dir = path.join(root, '.staging', id);
            try {
                const meta = JSON.parse(fs.readFileSync(path.join(dir, 'meta.json'), 'utf8')) as Omit<CardAttachment, 'path'>;
                if (!fs.existsSync(path.join(dir, 'f', meta.name))) throw new Error('gone');
                return { dir, meta };
            } catch {
                throw new BoardError(400, 'bad_request', `no uploaded file ${id} (upload it again)`);
            }
        });
    }

    /** Moves staged uploads into the card's folder. */
    private claim(card: Card, staged: { dir: string; meta: Omit<CardAttachment, 'path'> }[]): void {
        if (!staged.length) return;
        const target = this.cardDir(card)!;
        fs.mkdirSync(target, { recursive: true });
        const added: CardAttachment[] = [];
        for (const { dir, meta } of staged) {
            const name = freeName(target, meta.name);
            const to = path.join(target, name);
            moveFile(path.join(dir, 'f', meta.name), to);
            this.removeDir(dir);
            added.push({ ...meta, name, path: to, bytes: fs.statSync(to).size, addedAt: nowIso() });
        }
        card.attachments = [...(card.attachments ?? []), ...added];
        this.log(card, { event: 'attached', note: added.map(a => a.name).join(', ') });
    }

    private detach(card: Card, ids: string[]): void {
        if (!ids.length || !card.attachments?.length) return;
        const gone = card.attachments.filter(a => ids.includes(a.id));
        if (!gone.length) return;
        const dir = this.cardDir(card);
        for (const a of gone) {
            // Only files in the card's own folder are ours to delete.
            if (dir && path.dirname(a.path) === dir) fs.rmSync(a.path, { force: true });
        }
        this.removeDir(this.thumbDir(card));
        card.attachments = card.attachments.filter(a => !ids.includes(a.id));
        if (!card.attachments.length) delete card.attachments;
        this.log(card, { event: 'detached', note: gone.map(a => a.name).join(', ') });
    }

    /** One of a card's files, still on disk. */
    attachment(cardId: string, attachmentId: string): CardAttachment {
        const card = this.findCard(cardId);
        const a = card.attachments?.find(x => x.id === attachmentId.trim());
        if (!a || !fs.existsSync(a.path)) throw new BoardError(404, 'not_found', `card ${card.id} has no file ${attachmentId}`);
        return a;
    }

    /** Where a small JPEG of a card's image goes (`size` px on its long side), for clients to show on the card. */
    thumbPath(cardId: string, attachmentId: string, size: number): string | null {
        const card = this.findCard(cardId);
        const dir = this.thumbDir(card);
        return dir ? path.join(dir, `${attachmentId}-${size}.jpg`) : null;
    }

    /** Drops uploads no card claimed within STAGING_TTL_MS. */
    private pruneStaging(): void {
        if (!this.filesDir) return;
        const root = path.join(this.filesDir, '.staging');
        let entries: string[];
        try {
            entries = fs.readdirSync(root);
        } catch {
            return;
        }
        const cutoff = (this.options.now?.() ?? Date.now()) - STAGING_TTL_MS;
        for (const e of entries) {
            try {
                if (fs.statSync(path.join(root, e)).mtimeMs < cutoff) fs.rmSync(path.join(root, e), { recursive: true, force: true });
            } catch {}
        }
    }

    // ── Order ──────────────────────────────────────────────────────

    /** Puts a card at `index` of `column` (the bottom when moved there without one) and renumbers both columns. */
    private place(card: Card, column: Column, index?: number): void {
        const from = card.column;
        const others = this.cardsOf(card.boardId, column).filter(c => c !== card);
        const at = index === undefined ? (from === column ? Math.min(card.order, others.length) : others.length) : Math.min(index, others.length);
        others.splice(at, 0, card);
        card.column = column;
        others.forEach((c, i) => (c.order = i));
        if (from !== column) {
            this.renumber(card.boardId, from);
            this.log(card, { event: 'moved', from, to: column });
            // Moved here (by the person, or its chat's work): its item follows.
            if (card.item && !this.fromProject) {
                card.item = { ...card.item, movedAt: nowIso() };
                if (this.boards.find(b => b.id === card.boardId)?.projectSync) queueMicrotask(() => void this.projectRun(card.boardId));
            }
        }
    }

    private renumber(boardId: string, column: Column): void {
        this.cardsOf(boardId, column).forEach((c, i) => (c.order = i));
    }

    // ── Boards in a project ────────────────────────────────────────

    /** Neither the card nor its board is gone from its project's file. */
    private shown(c: Card): boolean {
        return !this.absent.has(c.id) && !this.absent.has(c.boardId);
    }

    /** The folder a board's project file goes in: its folder, else its herdr workspace's; or why there is none. */
    private projectDirOf(board: Board): string | { error: string } {
        let dir = folderPath(board.cwd);
        if (!dir && board.workspace) {
            dir = folderPath(board.workspace) ?? folderPath(board.workspaceFolder);
            if (!dir) {
                const ws = findPlace({ workspace: board.workspace }, this.workspaces());
                if (ws && 'error' in ws) return ws;
                dir = folderPath(ws?.folder ?? undefined);
            }
        }
        if (!dir) return { error: 'a board kept in its project needs a folder, or a herdr workspace with one' };
        if (!isDir(dir)) return { error: `${dir} is not a folder on this computer` };
        if (broadFolder(dir)) return { error: `${dir} is not a project folder` };
        return dir;
    }

    /** Keeps a board in `dir`'s project file from the next save on, with the boards already there. */
    private bindProject(board: Board, dir: string): void {
        this.syncDir(dir);
        this.projects.get(dir)?.foreign.delete(board.id);
        board.projectDir = dir;
    }

    /** Takes a board out of its project: every card it shows stays, in Alma's own file. */
    private unbindProject(board: Board): void {
        delete board.projectDir;
        // Cards its project no longer has would come back with nothing to hide them.
        for (const c of this.cards.filter(c => c.boardId === board.id && this.absent.has(c.id))) {
            this.removeDir(this.cardDir(c));
            this.removeDir(this.thumbDir(c));
            this.absent.delete(c.id);
        }
        this.cards = this.cards.filter(c => c.boardId !== board.id || this.shown(c));
    }

    /** The folders whose project files may hold boards: those boards are kept in, then herdr's workspaces', then boards' own. */
    private projectDirs(): string[] {
        const dirs = new Set<string>();
        for (const b of this.boards) if (b.projectDir) dirs.add(b.projectDir);
        const add = (raw: string | null | undefined) => {
            const dir = folderPath(raw ?? undefined);
            if (dir && !broadFolder(dir)) dirs.add(dir);
        };
        for (const w of workspaceFolders(this.options.herdr()?.snapshot())) add(w.folder);
        for (const b of this.boards) add(b.cwd);
        return [...dirs];
    }

    /** Reads the project files that changed since they were last read or written (a pull, a teammate's edit, a branch switch). */
    private syncProjects(): void {
        const touched = new Set<string>();
        let listed = false;
        for (const dir of this.projectDirs()) {
            const r = this.syncDir(dir);
            if (!r) continue;
            for (const id of r.touched) touched.add(id);
            listed ||= r.listed;
        }
        if (!touched.size && !listed) return;
        this.save();
        if (listed) this.options.changed();
        for (const id of touched) this.options.changed(id);
    }

    /**
     * Reads `dir`'s project file when it changed. The file wins for what it
     * shares; a board or card it no longer has is hidden, its chats and history
     * kept, until it is back. A board new to Alma joins, kept in `dir`. Null when
     * nothing was read.
     */
    private syncDir(dir: string): { touched: Set<string>; listed: boolean } | null {
        const file = projectFile(dir);
        const stamp = stampOf(file);
        const state = this.projects.get(dir);
        if (state && state.stamp === stamp) return null;
        // An unmounted drive or a folder gone: its boards stay as they were.
        if (!isDir(dir)) return null;
        let entries: Record<string, unknown>[] | null = [];
        if (stamp) {
            try {
                entries = parseProjectFile(fs.readFileSync(file, 'utf8'));
            } catch {
                return null;
            }
        }
        if (!entries) {
            if (!state?.broken) console.warn(`[board] ${file} is not a boards file; it is left alone until it is fixed`);
            this.projects.set(dir, { stamp, text: state?.text ?? '', foreign: state?.foreign ?? new Map(), broken: true });
            return null;
        }
        const touched = new Set<string>();
        let listed = false;
        const foreign = new Map<string, Record<string, unknown>>();
        const present = new Set<string>();
        for (const e of entries) {
            const id = e.id as string;
            let board = this.boards.find(b => b.id === id);
            // Kept elsewhere (another checkout of this repo) or only in Alma's own file: written back as it is.
            if (board && board.projectDir !== dir) {
                foreign.set(id, e);
                continue;
            }
            if (present.has(id)) continue;
            present.add(id);
            if (!board) {
                const at = nowIso();
                board = { id, name: String(e.name), parallel: 0, follow: false, cwd: dir, projectDir: dir, createdAt: at, updatedAt: at };
                this.boards.push(board);
                listed = true;
            } else if (this.absent.delete(id)) listed = true;
            if (this.mergeBoard(board, e)) touched.add(id);
        }
        for (const b of this.boards) {
            if (b.projectDir !== dir || present.has(b.id) || this.absent.has(b.id)) continue;
            this.absent.add(b.id);
            listed = true;
            touched.add(b.id);
        }
        const next: ProjectState = { stamp, text: '', foreign };
        this.projects.set(dir, next);
        next.text = this.renderProject(dir);
        return { touched, listed };
    }

    /** Takes what a project file shares for `board` and its cards; true when anything changed. */
    private mergeBoard(board: Board, e: Record<string, unknown>): boolean {
        let changed = false;
        const put = <T extends object>(o: T, key: string, v: unknown) => {
            const r = o as Record<string, unknown>;
            if (v === undefined) {
                if (key in r) {
                    delete r[key];
                    changed = true;
                }
            } else if (r[key] !== v) {
                r[key] = v;
                changed = true;
            }
        };
        const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v : undefined);
        const keep = (o: object, key: string, v: unknown) => {
            if (typeof v === 'string' && v) put(o, key, v);
        };
        const putJson = (o: object, key: string, v: unknown) => {
            const r = o as Record<string, unknown>;
            if (sameJson(r[key], v)) return;
            if (v === undefined) delete r[key];
            else r[key] = v;
            changed = true;
        };
        put(board, 'name', clip(String(e.name).trim(), TITLE_MAX) || board.name);
        put(board, 'agent', agentFrom(e.agent));
        put(board, 'model', str(e.model));
        const pause = typeof e.pause === 'string' ? parsePause(e.pause) : null;
        put(board, 'pause', pause?.length ? pause.map(formatRange).join(', ') : undefined);
        put(board, 'archiveDone', typeof e.archiveDone === 'boolean' ? e.archiveDone : undefined);
        put(board, 'worktrees', typeof e.worktrees === 'boolean' ? e.worktrees : undefined);
        putJson(board, 'issues', issueSyncFrom(e.issues));
        if (!board.issues) delete board.issuesError;
        putJson(board, 'projectSync', projectLinkFrom(e.projectSync));
        if (!board.projectSync) delete board.projectSyncError;
        keep(board, 'createdAt', e.createdAt);
        keep(board, 'updatedAt', e.updatedAt);

        const seen = new Set<string>();
        for (const raw of Array.isArray(e.cards) ? e.cards : []) {
            if (!raw || typeof raw !== 'object' || Array.isArray(raw)) continue;
            const ce = raw as Record<string, unknown>;
            const id = ce.id;
            const title = typeof ce.title === 'string' ? clip(ce.title.trim(), TITLE_MAX) : '';
            if (typeof id !== 'string' || !id || !title || seen.has(id)) continue;
            let card = this.cards.find(c => c.id === id);
            if (card && card.boardId !== board.id) continue;
            seen.add(id);
            if (!card) {
                const at = nowIso();
                card = { id, boardId: board.id, title, body: '', column: 'todo', order: 0, createdAt: at, updatedAt: at };
                this.cards.push(card);
                changed = true;
            } else if (this.absent.delete(id)) changed = true;
            put(card, 'title', title);
            put(card, 'body', typeof ce.body === 'string' ? ce.body : '');
            if ((COLUMNS as readonly unknown[]).includes(ce.column)) put(card, 'column', ce.column);
            if (typeof ce.order === 'number' && Number.isInteger(ce.order) && ce.order >= 0) put(card, 'order', ce.order);
            put(card, 'agent', agentFrom(ce.agent));
            put(card, 'model', str(ce.model));
            put(card, 'reasoningEffort', str(ce.reasoningEffort)?.trim().toLowerCase());
            putJson(card, 'issue', issueRefFrom(ce.issue));
            putJson(card, 'item', itemRefFrom(ce.item));
            keep(card, 'createdAt', ce.createdAt);
            keep(card, 'updatedAt', ce.updatedAt);
            put(card, 'startedAt', str(ce.startedAt));
            put(card, 'finishedAt', str(ce.finishedAt));
        }
        for (const c of this.cards) {
            if (c.boardId !== board.id || seen.has(c.id) || this.absent.has(c.id)) continue;
            this.absent.add(c.id);
            changed = true;
        }
        return changed;
    }

    /** `dir`'s project file as it should be now: the boards kept in it and the ones kept elsewhere, as they were; "" for none. */
    private renderProject(dir: string): string {
        const entries: Record<string, unknown>[] = [];
        const own = new Set<string>();
        for (const b of this.boards) {
            if (b.projectDir !== dir || this.absent.has(b.id)) continue;
            own.add(b.id);
            const cards = this.cards
                .filter(c => c.boardId === b.id && this.shown(c))
                .sort((x, y) => byId(x.id, y.id))
                .map(c => ({
                    id: c.id,
                    title: c.title,
                    body: c.body,
                    column: c.column,
                    order: c.order,
                    agent: c.agent,
                    model: c.model,
                    reasoningEffort: c.reasoningEffort,
                    issue: c.issue,
                    item: c.item,
                    createdAt: c.createdAt,
                    updatedAt: c.updatedAt,
                    startedAt: c.startedAt,
                    finishedAt: c.finishedAt,
                }));
            entries.push({ id: b.id, name: b.name, agent: b.agent, model: b.model, pause: b.pause, archiveDone: b.archiveDone, worktrees: b.worktrees, issues: b.issues, projectSync: b.projectSync, createdAt: b.createdAt, updatedAt: b.updatedAt, cards });
        }
        for (const [id, e] of this.projects.get(dir)?.foreign ?? []) if (!own.has(id)) entries.push(e);
        return entries.length ? renderProjectFile(entries) : '';
    }

    /** Writes the project files whose boards changed; the folders it could not write, with why. */
    private saveProjects(): Map<string, string> {
        const failed = new Map<string, string>();
        const dirs = new Set([...this.projects.keys(), ...this.boards.flatMap(b => (b.projectDir ? [b.projectDir] : []))]);
        for (const dir of dirs) {
            const file = projectFile(dir);
            const state = this.projects.get(dir);
            if (state?.broken) {
                if (this.boards.some(b => b.projectDir === dir)) failed.set(dir, `${file} is not a boards file`);
                continue;
            }
            const text = this.renderProject(dir);
            if (text === (state?.text ?? '')) continue;
            if (!isDir(dir)) {
                failed.set(dir, `${dir} is not a folder on this computer`);
                continue;
            }
            try {
                if (text) {
                    fs.mkdirSync(path.dirname(file), { recursive: true });
                    const tmp = `${file}.${process.pid}.tmp`;
                    fs.writeFileSync(tmp, text);
                    fs.renameSync(tmp, file);
                } else {
                    fs.rmSync(file, { force: true });
                    try {
                        fs.rmdirSync(path.dirname(file));
                    } catch {
                        // .alma holds more than boards.
                    }
                }
                this.projects.set(dir, { stamp: stampOf(file), text, foreign: state?.foreign ?? new Map() });
            } catch (err) {
                const why = err instanceof Error ? err.message : String(err);
                console.warn(`[board] writing ${file} failed:`, why);
                failed.set(dir, `could not write ${file}: ${why}`);
            }
        }
        return failed;
    }

    // ── Storage ────────────────────────────────────────────────────

    private load(): void {
        const file = this.options.file;
        if (!file) return;
        try {
            const raw = JSON.parse(fs.readFileSync(file, 'utf8')) as { boards?: Board[]; cards?: Card[] };
            this.boards = Array.isArray(raw.boards) ? raw.boards.filter(b => b?.id && b.name) : [];
            const ids = new Set(this.boards.map(b => b.id));
            this.cards = Array.isArray(raw.cards) ? raw.cards.filter(c => c?.id && ids.has(c.boardId) && (COLUMNS as readonly string[]).includes(c.column)) : [];
            for (const c of this.cards) {
                if (c.attachments === undefined) continue;
                c.attachments = Array.isArray(c.attachments) ? c.attachments.filter(a => a?.id && a.name && a.path) : [];
                if (!c.attachments.length) delete c.attachments;
            }
        } catch (err) {
            if ((err as NodeJS.ErrnoException).code !== 'ENOENT') console.warn('[board] reading boards failed:', err instanceof Error ? err.message : err);
        }
    }

    /** Writes Alma's own file (every board and card, with what only this computer knows) and the project files; the project folders it could not write. */
    private save(): Map<string, string> {
        const file = this.options.file;
        if (file) {
            try {
                fs.mkdirSync(path.dirname(file), { recursive: true });
                const tmp = `${file}.${process.pid}.tmp`;
                fs.writeFileSync(tmp, JSON.stringify({ boards: this.boards, cards: this.cards }, null, 1));
                fs.renameSync(tmp, file);
            } catch (err) {
                console.warn('[board] saving boards failed:', err instanceof Error ? err.message : err);
            }
        }
        return this.saveProjects();
    }
}

// ── Pause hours ──────────────────────────────────────────────────

/** A range of minutes into the day, [from, to); to < from runs past midnight. */
type MinuteRange = [number, number];

const RANGE_RE = /^(\d{1,2})(?:[:：](\d{2}))?\s*[-–—~～到至]\s*(\d{1,2})(?:[:：](\d{2}))?$/;

/**
 * Reads pause hours: ranges like "14:00-18:00" or "20-2", split by commas,
 * semicolons or spaces between ranges; "" is none. Null when one is not a range.
 */
export function parsePause(raw: string): MinuteRange[] | null {
    const parts = raw
        .split(/[,，;；、\n]+/)
        .map(p => p.trim())
        .filter(Boolean)
        .flatMap(p => p.split(/\s+(?=\d{1,2}(?:[:：]\d{2})?\s*[-–—~～到至])/));
    const out: MinuteRange[] = [];
    for (const part of parts) {
        const m = RANGE_RE.exec(part.trim());
        if (!m) return null;
        const [h1, m1, h2, m2] = [Number(m[1]), Number(m[2] ?? 0), Number(m[3]), Number(m[4] ?? 0)];
        if (h1 > 24 || h2 > 24 || m1 > 59 || m2 > 59) return null;
        const from = (h1 * 60 + m1) % 1440;
        const to = (h2 * 60 + m2) % 1440;
        if (from === to) return null;
        out.push([from, to]);
    }
    return out.length > 24 ? null : out;
}

function formatRange([from, to]: MinuteRange): string {
    const hm = (n: number) => `${String(Math.floor(n / 60)).padStart(2, '0')}:${String(n % 60).padStart(2, '0')}`;
    return `${hm(from)}-${hm(to)}`;
}

/** Whether `at` (local time) falls in the pause hours. */
export function pausedAt(pause: string | undefined, at: Date): boolean {
    if (!pause) return false;
    const ranges = parsePause(pause);
    if (!ranges) return false;
    const now = at.getHours() * 60 + at.getMinutes();
    return ranges.some(([from, to]) => (from < to ? now >= from && now < to : now >= from || now < to));
}

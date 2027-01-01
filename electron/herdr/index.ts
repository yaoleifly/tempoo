// herdr on the phone. herdr (a terminal multiplexer for coding agents) runs
// on this Mac; the phone reaches it through Alma's own server, so the relay,
// E2E encryption, pairing of several Macs and APNs all come for free. This
// module is the whole Mac side: herdr's socket API behind /api/herdr/*,
// live topology on /ws/herdr, Claude Code transcripts as chat pages on
// /api/herdr/chat and /ws/herdr/chat, a pane's screen as it changes on
// /ws/herdr/screen, and a push when an agent needs you.

import { appendAttachmentPaths, type SavedAttachment } from '../services/turnAttachments';
import { execFile, execFileSync } from 'child_process';
import crypto from 'crypto';
import express, { type Application, type Request, type Response } from 'express';
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { WebSocket } from 'ws';
import { buildFileTree, buildFileTreeShared, getFileContent } from '../fileWatcher';
import { HerdrClient, HerdrRpcError, herdrSocketCandidates, herdrSocketPath } from './client';
import { HerdrSendScheduler, parseSchedSendAt } from './sched-send';
import { ChatTextIndex, type ChatContentHit } from './content-search';
import { HerdrCoreClient, herdrCoreSocketCandidates, type HerdrCoreHold } from './core-client';
import { ParkedHolds, ViewHold, type TakenHold } from './hold-park';
import { fromCoreId, isCoreId } from './core-snapshot';
import { machineOf } from './core-machine';
import { HerdrCoreIds, meshOf } from './core-ids';
import { agyTurn, claudeTurn, codexTurn, goalPromptOpen, piTurn, piTurnRuns, tailLines, transcriptBusy, waitsOnPerson, type Turn } from './core-status';
import { hasLivePendingSubagents, parsePendingSubagents, type PendingSubagent } from './subagents-active';
import { SUBMIT_SETTLE_MS, ensureSubmitted, hasSlashArg, piComposerHolds } from './submit';
import { HerdrCoreSource, isCoreCall } from './core-source';
import { DEFAULT_AGENT, HerdrAgentSetup } from './agent-setup';
import { coreEnv, HerdrCoreSetup, type HerdrSetupState } from './core-setup';
import { ClaudeModelConfigReader, type ClaudeModelConfig } from './claude-models';
import { ClaudeSessionFinder, claudeConfigDirs, claudeSessionReport, samePath } from './claude-session';
import { CodexSessionFinder, codexHomes, type CodexSessionMiss } from './codex-session';
import { agyPastSessions, claudePastSessions, codexPastSessions, isPastId, pastChats } from './past-sessions';
import { isPiAgent, ompSessionAsPi, ompTitle, PiSessionFinder, piReportSeq, piSessionReport, piSessionTitle, heldPiSession, parseLsofFiles } from './pi-session';
import { agyHistoryCopy, isAgyHistoryCopy } from './agy-history';
import { OpencodeTabStarts, opencodeHistoryCopy, opencodeSessionsFor, opencodeSessionsNamed, opencodeTitleMatches, type OpencodeSessionCandidate } from './opencode-history';
import { grokHistoryCopy, grokSessionTitle, grokSessionsFor } from './grok-history';
import { AgySessions, agyConversations, agyDataDirs, agyIndexEntry, agySessionTitle, findAgyTranscript } from './agy-session';
import { listFolders, makeFolder, paneFilePath, withTypedFolder, wslFolderHere, wslGuestFolder } from './files';
import { HerdrWorkspaceDirs, normalizeWorkspaceDirs, withAddDirs } from './workspace-dirs';
import type { GitPrefs } from '../gitPrefs';
import { GitRepoCache, HerdrWorktreeSettings, makeWorktree, normalizeBase, WorktreeError } from './worktree';
import { macDisplayName } from '../mobile-identity';
import { sysInfo } from '../legion/sysinfo';
import { listAgentCommands, listClaudeAgents, listCodexSkills, wslCommandRoots } from './commands';
import { agentLaunch, effortLaunchArgs, warmAgentModels } from './agent-models';
import { HERDR_AGENT_KINDS, forgetInstalledAgents, installedAgentKinds, installedAgentKindsInWsl, wslDistroOfWorkspace } from './installed-agents';
import { HerdrHub, type HerdrHubMessage, type HerdrStatusChange } from './hub';
import { HerdrLaunches, launchRequest } from './launch';
import { HerdrLiveActivity, type HerdrActivityPush } from './live-activity';
import { HerdrMutes, type HerdrMuteList } from './mutes';
import { HerdrPins } from './pins';
import { cleanThreadGroup, HerdrGroups } from './groups';
import { HerdrLater } from './later';
import { deleteSessionRecord, hasSessionRecord } from './delete-chat';
import { HerdrArchive, resumableAgentOf, type ArchivedChat, type ArchivePane, type ArchiveSettings } from './archive';
import { HerdrPRs } from './prs';
import { HerdrLandedCache } from './landed';
import { HerdrCustomIcons } from './custom-icons';
import { HerdrProjectIcons, localFiles, machineFiles, type PaneSpace } from './project-icon';
import {
    MACHINE_READ_CHUNK,
    MACHINE_READ_LIMIT,
    MACHINE_WRITE_CHUNK,
    MACHINE_WRITE_LIMIT,
    machineContentType,
    machineListScript,
    machineRangeScript,
    machineShellPath,
    machineShq,
    machineStatRangeScript,
    machineStatScript,
    parseMachineByteRange,
    parseMachineList,
    parseMachineStatOut,
    resolveMachineByteRange,
} from './machine-files';
import { isResumable, launchOf, resumeArgs, restartAgent, sleepAgent, startSession, type RestartDeps, type RestartResult, type ResumableAgent } from './restart';
import {
    claudePermissionModeFromRaw,
    defaultPermissionModeForAgent,
    parsePermissionMode,
    readPiPermissionMode,
    supportsPermissionMode,
    type HerdrObservedPermissionMode,
    type HerdrPermissionMode,
} from './permission-mode';
import {
    codexScreenShowsNewSession,
    isBareShellScreen,
    isBillingQuotaWithoutReset,
    parseScreenDisconnected,
    parseScreenUsageLimit,
    resumeBackoffSchedule,
    sameDisconnected,
    sameUsageLimit,
    transcriptUsageLimit,
    usageLimitIncidentKey,
    type DisconnectedInfo,
    type UsageLimitInfo,
    type UsageLimitWindowKind,
} from './pane-health';
import { OngoingScan, agyLoop, agyScreenCrons, ongoingKind, piGoalBetweenRounds, PI_GOAL_GAP_MS, type OngoingDetail, type OngoingLoop } from './keep-going';
import { HerdrReplies, type RepliesWriter } from './replies';
import { HerdrRecaps, RECAP_HEAD_BYTES, RECAP_HEAD_ITEMS, RECAP_TAIL_ITEMS, type HerdrRecap, type RecapSkip, type RecapWriter } from './recap';
import { checkpointFor, HerdrCheckpoints, type CheckpointChanges } from './checkpoints';
import { agyRewindKeys, agyRowMatches, agySelectedRow, checkpointWindow, chatTurns, forkClaude, forkCodex, forkPi, forkPiTail, rewindPoints, type RewindMode, type RewindPoint } from './rewind';
import { legacyCount, migrate, migrationPlan, settledPlan, type MigrateDeps, type MigrateSkipped, type MigrateState, type MoveWorkspace } from './migrate';
import { AgentExits, backgroundWork, claimSweep, followKeepsAwake, herdrSharedDir, HerdrSleep, parsePs, pickSleepable, pidAlive, sideFolderMtime, sleepLimit, wakeTarget } from './sleep';
import { alertText, type AlertSnapshot } from './alert-text';
import { askTitle, PaneTurnTitles, readLatestTurn, TurnTitles, type TurnSummarizer } from './turn-title';
import { alertAsk, permissionPrompt } from './prompt';
import { HerdrScreenStream, screenReleaseRequest, screenSizeRequest } from './screen';
import { launchUrl, openableUrl, openUrlHere } from './open-url';
import { forgetOpened, markOpened, pruneOpened, readOpened, SPAWNED_FILE, SPAWNED_MAX } from './opened';
import { coreFirst, homeWorkspace, listWorkspaces, sendTask, taskLine, type TaskAgent, type TaskResult } from './task';
import { keepWorkspaceParams } from './keep-workspace';
import { agentSkillDirs, agySkillDirs, installManagedSkill, installSendSkill, removeManagedSkill, SEND_SKILL_NAME } from './send-skill';
import { PiLiveFollow, piSessionIdOf, readPiPidSession, syncPiLiveExtensions } from './pi-live';
import { SWARM_SKILL, SWARM_SKILL_NAME } from '../swarm/skill';
import { LEAD_SKILL, LEAD_SKILL_NAME } from '../lead/skill';
import { LEGION_SKILL, LEGION_SKILL_NAME } from '../legion/skill';
import { CU_SKILL, CU_SKILL_NAME } from './cu-skill';
import { probeCodexNoDaemon } from './codex-no-daemon';
import {
    HerdrTaskWatches,
    HerdrTransportRetries,
    MAX_TRANSPORT_RETRIES,
    SETTLE_MS,
    STALL_MS,
    answerSteps,
    followedChats,
    isStop,
    lastReply,
    pendingQuestion,
    waitsOnAnswer,
    waitsOnItself,
    type FollowedHerdrChat,
    type HerdrTaskStop,
    type HerdrTaskWatch,
    type HerdrWatchOptions,
} from './watch';
import { inputBoxShows, parsePrompt } from '../../shared/lib/herdr/prompt';
import { snapshotSender } from './snapshotDelta';
import { PhoneAlertGate } from './phone-alert-gate';
import {
    HerdrImageStore,
    HerdrTranscript,
    extractTodosFromItems,
    findClaudeSubagent,
    findPiSubagent,
    settleBackgroundSubagents,
    findClaudeTranscript,
    claudeProcessConfigDirsAsync,
    findCodexTranscript,
    findPiTranscript,
    type AgyPendingFull,
    type HerdrAgentSettings,
    type HerdrChatItem,
} from './transcript';

/**
 * Methods the phone may call. A list of what is allowed rather than what
 * is not, so a method a newer herdr adds (to stop its server, install code
 * on this Mac, hold a socket open) stays off the phone until it is named
 * here. Reads (`*.list`, `*.get`) are always fine.
 */
const ALLOWED_METHODS = new Set([
    'ping',
    'agent.prompt',
    'agent.start',
    'pane.read',
    'pane.layout',
    'pane.send_keys',
    'pane.send_text',
    'tab.create',
    'tab.close',
    'tab.move',
    'tab.rename',
    'workspace.create',
    'workspace.close',
    'workspace.move',
    'workspace.rename',
]);

/** The id of the workspace workspace.create made, as Herdr Core and the old herdr answer it. */
export function workspaceIdOf(result: unknown): string | null {
    const r = result as { workspace?: { workspace_id?: unknown }; workspace_id?: unknown } | null;
    const id = r?.workspace?.workspace_id ?? r?.workspace_id;
    return typeof id === 'string' && id ? id : null;
}

export function phoneMayCall(method: string): boolean {
    return ALLOWED_METHODS.has(method) || /^[a-z_]+\.(list|get)$/.test(method);
}

const UPLOAD_TYPES: Record<string, string> = {
    'image/png': '.png',
    'image/jpeg': '.jpg',
    'image/heic': '.heic',
    'image/gif': '.gif',
    'image/webp': '.webp',
};

/** A file name from the phone, made safe to write: no folders, no leading dot. */
export function uploadName(value: unknown): string | undefined {
    if (typeof value !== 'string') return undefined;
    const name = path
        .basename(value.replace(/\\/g, '/'))
        // eslint-disable-next-line no-control-regex -- control characters are what it strips
        .replace(/[\u0000-\u001f<>:"|?*]/g, '_')
        .replace(/^\.+/, '')
        .trim()
        .slice(0, 120);
    return name || undefined;
}

/**
 * One piece of a file too big for a single request: the relay caps a message
 * at 32 MiB, so a video comes over in parts, appended in order under the
 * upload's id. Returns the bytes held so far, or an error when a part is out
 * of order (the phone starts over) or the id is not one the phone made.
 */
export function appendUploadPart(
    dataDir: string,
    id: unknown,
    offset: number,
    body: Buffer
): { file: string; size: number } | { error: string; status: number } {
    if (typeof id !== 'string' || !/^[A-Za-z0-9-]{8,64}$/.test(id)) return { error: 'bad upload id', status: 400 };
    if (!Number.isSafeInteger(offset) || offset < 0) return { error: 'bad offset', status: 400 };
    const dir = path.join(dataDir, 'uploads', '.partial');
    const file = path.join(dir, id);
    fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
    if (offset === 0) {
        // An upload the phone gave up on is left behind; a day on, it goes.
        for (const old of fs.readdirSync(dir)) {
            try {
                const p = path.join(dir, old);
                if (Date.now() - fs.statSync(p).mtimeMs > 86_400_000) fs.rmSync(p, { force: true });
            } catch {
                /* gone already */
            }
        }
        fs.writeFileSync(file, body, { mode: 0o600 });
        return { file, size: body.length };
    }
    let size: number;
    try {
        size = fs.statSync(file).size;
    } catch {
        return { error: 'unknown upload', status: 409 };
    }
    if (size !== offset) return { error: `expected offset ${size}`, status: 409 };
    fs.appendFileSync(file, body);
    return { file, size: size + body.length };
}

/** How long a file from the phone is kept for the agent it went to. */
export const UPLOAD_KEEP_MS = 14 * 86_400_000;
let uploadsPrunedAt = 0;

/**
 * Takes away what the phone sent more than UPLOAD_KEEP_MS ago: each image
 * or file there is read by the agent when it is sent, and they otherwise
 * piled up for good (Discord: yukiho). `.partial` keeps its own day.
 * At most once an hour, unless `force`.
 */
export function pruneUploads(dataDir: string, now = Date.now(), force = false): number {
    if (!force && now - uploadsPrunedAt < 3_600_000) return 0;
    uploadsPrunedAt = now;
    const dir = path.join(dataDir, 'uploads');
    let names: string[];
    try {
        names = fs.readdirSync(dir);
    } catch {
        return 0;
    }
    let removed = 0;
    for (const name of names) {
        if (name === '.partial') continue;
        const p = path.join(dir, name);
        try {
            if (now - fs.lstatSync(p).mtimeMs > UPLOAD_KEEP_MS) {
                fs.rmSync(p, { recursive: true, force: true });
                removed++;
            }
        } catch {
            /* gone already */
        }
    }
    return removed;
}

/**
 * Where `alma herdr put` leaves a file it got whole (`file`, removed after):
 * in the pane's folder, or `to` (absolute, `~/...`, or from the pane's
 * folder), keeping the name ("a (1).pdf" when it is taken). A pane on
 * another of herdr-core's machines gets it through herdr-core's file.write.
 */
export async function placePut(o: {
    file: string;
    bytes: number;
    name: string;
    pane: string;
    to: string;
    cwd: string | null;
    machine: string | null;
    coreCall: (method: string, params: Record<string, unknown>, timeoutMs?: number) => Promise<unknown>;
    home?: string;
}): Promise<{ path: string; bytes: number; machine?: string } | { error: string; status: number; message: string }> {
    const drop = () => fs.rmSync(o.file, { force: true });
    const { machine } = o;
    const to = o.to.trim();
    // Paths are the pane machine's; herdr-core's machines are Unix ones, and
    // a relative path starts at that machine's home.
    const P = machine ? path.posix : path;
    const home = machine ? '' : (o.home ?? os.homedir());
    let dir: string;
    if (to === '~' || to.startsWith('~/')) dir = P.join(home, to.slice(2)) || '.';
    else if (to && P.isAbsolute(to)) dir = to;
    else if (o.cwd) dir = P.join(o.cwd, to);
    else {
        drop();
        return { error: 'no_folder', status: 409, message: `herdr doesn't say which folder ${o.pane} is in; pass an absolute folder with --to` };
    }
    const ext = path.extname(o.name);
    const stem = o.name.slice(0, o.name.length - ext.length);
    const nameAt = (i: number) => (i ? `${stem} (${i})${ext}` : o.name);
    try {
        if (!machine) {
            fs.mkdirSync(dir, { recursive: true });
            let i = 0;
            while (fs.existsSync(path.join(dir, nameAt(i)))) i++;
            const dest = path.join(dir, nameAt(i));
            try {
                fs.renameSync(o.file, dest);
            } catch (err) {
                if ((err as NodeJS.ErrnoException).code !== 'EXDEV') throw err;
                fs.copyFileSync(o.file, dest, fs.constants.COPYFILE_EXCL);
                drop();
            }
            fs.chmodSync(dest, 0o644);
            return { path: dest, bytes: o.bytes };
        }
        if (o.bytes > MACHINE_WRITE_LIMIT) {
            drop();
            return { error: 'too_large', status: 413, message: `${o.pane} is on ${machine}, which takes a file of at most 512 MB` };
        }
        const taken = (p: string) =>
            o.coreCall('file.read', { on: machine, path: p, limit: 1 }, 15_000).then(
                () => true,
                (err: unknown) => !(err instanceof HerdrRpcError && err.code === 'not_found')
            );
        let i = 0;
        while (i < 50 && (await taken(P.join(dir, nameAt(i))))) i++;
        const dest = P.join(dir, nameAt(i));
        if (o.bytes <= MACHINE_WRITE_CHUNK) {
            const data = fs.readFileSync(o.file).toString('base64');
            drop();
            const r = (await o.coreCall('file.write', { on: machine, path: dest, data }, 60_000)) as { path?: string } | null;
            return { path: r?.path || dest, bytes: o.bytes, machine };
        }
        const outPath = await writeRemoteMachineFile(o.coreCall, machine, dest, '', '644', o.file);
        drop();
        return { path: outPath, bytes: o.bytes, machine };
    } catch (err) {
        drop();
        if (err instanceof HerdrRpcError) return { error: err.code, status: 502, message: err.message };
        return { error: 'write_failed', status: 500, message: err instanceof Error ? err.message : String(err) };
    }
}

type CoreCallFn = (method: string, params: Record<string, unknown>, timeoutMs: number) => Promise<unknown>;

async function runMachineExecInput(
    coreCall: CoreCallFn,
    machine: string,
    line: string,
    input: Buffer | null,
    timeoutS: number
): Promise<{ code: number | null; stdout: Buffer }> {
    const params: Record<string, unknown> = { on: machine, line, timeout: timeoutS };
    if (input && input.length > 0) params.input = input.toString('base64');
    const r = (await coreCall('machine.exec', params, (timeoutS + 5) * 1000)) as { code?: number | null; stdout?: string } | null;
    return { code: r?.code ?? null, stdout: Buffer.from(r?.stdout ?? '', 'base64') };
}

async function writeRemoteMachineFile(
    coreCall: CoreCallFn,
    machine: string,
    dest: string,
    dirMode: string,
    fileMode: string,
    localFile: string
): Promise<string> {
    const tag = crypto.randomBytes(6).toString('hex');
    const dir = path.posix.dirname(dest);
    const base = path.posix.basename(dest);
    const tmpDest = path.posix.join(dir, `.alma-part-${tag}-${base}`);
    const dirExpr = machineShellPath(dir);
    const tmpExpr = machineShellPath(tmpDest);
    const destExpr = machineShellPath(dest);
    const cleanup = () => runMachineExecInput(coreCall, machine, `rm -f -- ${tmpExpr}\n`, null, 15).catch(() => undefined);

    const fd = fs.openSync(localFile, 'r');
    const buf = Buffer.allocUnsafe(MACHINE_WRITE_CHUNK);
    let first = true;
    try {
        for (;;) {
            const n = fs.readSync(fd, buf, 0, buf.length, null);
            if (n === 0 && !first) break;
            const line = first
                ? `d=${dirExpr}; t=${tmpExpr}; mkdir -p -- "$d"${dirMode ? ` && chmod ${dirMode} "$d"` : ''} && cat > "$t"\n`
                : `cat >> ${tmpExpr}\n`;
            first = false;
            const res = await runMachineExecInput(coreCall, machine, line, buf.subarray(0, n), 60);
            if (res.code !== 0) throw new Error(`could not write chunk to ${machine}`);
            if (n < buf.length) break;
        }
        const finLine = `t=${tmpExpr}; dst=${destExpr};${fileMode ? ` chmod ${fileMode} "$t" &&` : ''} mv -f -- "$t" "$dst" && printf '%s\\n' "$dst"\n`;
        const fin = await runMachineExecInput(coreCall, machine, finLine, null, 30);
        if (fin.code !== 0) throw new Error(`could not finalize file on ${machine}`);
        const resolved = fin.stdout.toString('utf8').trim();
        return resolved || dest;
    } catch (err) {
        await cleanup();
        throw err;
    } finally {
        fs.closeSync(fd);
    }
}

function remoteUploadSetup(stamp: string, name: string, ext: string, tag: string): string {
    const rootExpr =
        'if [ "$(uname -s)" = "Darwin" ]; then root="$HOME/Library/Application Support/alma/herdr/uploads"; ' +
        'else root="${XDG_DATA_HOME:-$HOME/.local/share}/alma/herdr/uploads"; fi';
    if (name) {
        return `${rootExpr}; d="$root/${stamp}"; dst="$d/"${machineShq(name)}; t="$d/.part-${tag}"`;
    }
    return `${rootExpr}; d="$root"; dst="$d/${stamp}${ext}"; t="$d/.part-${tag}"`;
}

async function uploadRemoteMachineBuffer(
    coreCall: CoreCallFn,
    machine: string,
    stamp: string,
    name: string,
    ext: string,
    body: Buffer
): Promise<string> {
    const tag = crypto.randomBytes(6).toString('hex');
    const setup = remoteUploadSetup(stamp, name, ext, tag);
    const cleanup = () => runMachineExecInput(coreCall, machine, `${setup}; rm -f -- "$t"\n`, null, 15).catch(() => undefined);
    try {
        for (let off = 0; off < body.length || off === 0; off += MACHINE_WRITE_CHUNK) {
            const chunk = body.subarray(off, off + MACHINE_WRITE_CHUNK);
            const line = off === 0 ? `${setup}; mkdir -p -- "$d" && chmod 700 "$d" && cat > "$t"\n` : `${setup}; cat >> "$t"\n`;
            const res = await runMachineExecInput(coreCall, machine, line, chunk, 60);
            if (res.code !== 0) throw new Error(`could not upload to ${machine}`);
            if (off + MACHINE_WRITE_CHUNK >= body.length) break;
        }
        const fin = await runMachineExecInput(coreCall, machine, `${setup}; chmod 600 "$t" && mv -f -- "$t" "$dst" && printf '%s\\n' "$dst"\n`, null, 30);
        if (fin.code !== 0) throw new Error(`could not finalize upload on ${machine}`);
        const resolved = fin.stdout.toString('utf8').trim();
        if (!resolved) throw new Error('empty remote upload path');
        return resolved;
    } catch (err) {
        await cleanup();
        throw err;
    }
}

async function uploadRemoteMachineFromFile(
    coreCall: CoreCallFn,
    machine: string,
    stamp: string,
    name: string,
    ext: string,
    localFile: string
): Promise<string> {
    const tag = crypto.randomBytes(6).toString('hex');
    const setup = remoteUploadSetup(stamp, name, ext, tag);
    const cleanup = () => runMachineExecInput(coreCall, machine, `${setup}; rm -f -- "$t"\n`, null, 15).catch(() => undefined);
    const fd = fs.openSync(localFile, 'r');
    const buf = Buffer.allocUnsafe(MACHINE_WRITE_CHUNK);
    let first = true;
    try {
        for (;;) {
            const n = fs.readSync(fd, buf, 0, buf.length, null);
            if (n === 0 && !first) break;
            const line = first ? `${setup}; mkdir -p -- "$d" && chmod 700 "$d" && cat > "$t"\n` : `${setup}; cat >> "$t"\n`;
            first = false;
            const res = await runMachineExecInput(coreCall, machine, line, buf.subarray(0, n), 60);
            if (res.code !== 0) throw new Error(`could not upload to ${machine}`);
            if (n < buf.length) break;
        }
        const fin = await runMachineExecInput(coreCall, machine, `${setup}; chmod 600 "$t" && mv -f -- "$t" "$dst" && printf '%s\\n' "$dst"\n`, null, 30);
        if (fin.code !== 0) throw new Error(`could not finalize upload on ${machine}`);
        const resolved = fin.stdout.toString('utf8').trim();
        if (!resolved) throw new Error('empty remote upload path');
        return resolved;
    } catch (err) {
        await cleanup();
        throw err;
    } finally {
        fs.closeSync(fd);
    }
}

const FILE_TYPES: Record<string, string> = {
    '.png': 'image/png',
    '.jpg': 'image/jpeg',
    '.jpeg': 'image/jpeg',
    '.gif': 'image/gif',
    '.webp': 'image/webp',
    '.heic': 'image/heic',
    '.bmp': 'image/bmp',
    '.tiff': 'image/tiff',
    '.svg': 'image/svg+xml',
};

/**
 * The login shell's herdr variables. herdr started from a terminal sees the
 * shell's `XDG_CONFIG_HOME` and `HERDR_SESSION`; Alma opened from the Dock
 * doesn't, so it asks the shell once, in the background.
 */
let loginShellEnv: NodeJS.ProcessEnv | null = null;
let loginShellAsked = false;
function readLoginShellEnv(): void {
    if (loginShellAsked || process.platform === 'win32') return;
    loginShellAsked = true;
    const names = ['XDG_CONFIG_HOME', 'HERDR_SESSION', 'HERDR_SOCKET_PATH', 'HC_SOCKET', 'HC_SESSION', 'XDG_STATE_HOME', 'XDG_RUNTIME_DIR'];
    const script = names.map(n => `printf '%s=%s\\n' ${n} "$${n}"`).join('; ');
    // detached: no controlling terminal, so an interactive shell isn't stopped (SIGTTOU) when Alma was started in one.
    execFile(
        process.env.SHELL || '/bin/zsh',
        ['-ilc', `echo __ALMA_ENV__; ${script}`],
        { timeout: 15_000, killSignal: 'SIGKILL', detached: true },
        (err, stdout) => {
            if (err) return;
            const env: NodeJS.ProcessEnv = {};
            for (const line of stdout.split('__ALMA_ENV__').pop()!.split('\n')) {
                const eq = line.indexOf('=');
                const value = line.slice(eq + 1).trim();
                // A relative path would resolve against Alma's directory, not the shell's.
                if (eq > 0 && value && (/^(HERDR|HC)_SESSION=/.test(line) ? /^[\w.-]+$/.test(value) : path.isAbsolute(value))) env[line.slice(0, eq)] = value;
            }
            if (Object.keys(env).length) loginShellEnv = env;
        }
    );
}

const STREAM_POLL_MS = 350;
/** How long the sleep sweep leaves a chat it found busy before trying it again. */
export const SLEEP_BUSY_RETRY_MS = 10 * 60_000;
/** How often (in stream ticks) an agy chat looks at agy's index for a rewind: about every 2 s. */
const AGY_INDEX_TICKS = 6;
/** Background subagents' meta files are read every this many stream ticks (about two seconds). */
const AGENT_CHECK_TICKS = 6;
/** How many stream polls apart a chat's model config is looked at again (about ten seconds). */
const MODEL_CHECK_TICKS = 30;
const PING_MS = 20_000;
/**
 * A quiet chat stream says it is still there this often. Over the relay the
 * socket's ping is answered by the tunnel next to this Mac, not by the
 * phone, and the phone's own heartbeat only reaches the relay: a stream
 * whose far side the relay lost stayed open on both ends, silent, and the
 * chat stopped showing new messages until it was reopened. The phone
 * treats a stream that has said nothing for a while as dead.
 */
const CHAT_TICK_MS = 10_000;

/**
 * How long after someone typed into a pane an agent leaving it counts as
 * their quit (`/quit`, Ctrl-D): the shell stays, not an asleep chat (atTerminal).
 */
export const TYPED_QUIT_MS = 60_000;

/** The models a Claude session is configured with (see claude-models.ts), shared by the chat routes. */
const claudeModels = new ClaudeModelConfigReader();

/**
 * A session's settings with its model config as `models`, for the phone's
 * picker to name what each alias runs and offer the user's own models. An
 * older phone ignores the field; a session with nothing configured has none.
 */
async function settingsWithModels(transcript: HerdrTranscript, sessionId: string): Promise<HerdrAgentSettings & { models?: ClaudeModelConfig }> {
    const settings = transcript.agentSettings();
    if (transcript.format !== 'claude') return settings;
    const models = await claudeModels.get(transcript.path, sessionId, settings.cwd).catch(() => null);
    return models ? { ...settings, models } : settings;
}

export interface HerdrOptions {
    /** Where images and uploads live, e.g. `<userData>/herdr`. */
    dataDir: string;
    /**
     * Called when an agent starts waiting on the user or finishes, once a
     * phone has used this feature. The caller decides whether the phone
     * should buzz (it stays quiet while someone is at the desk).
     */
    onAgentNeedsYou?: (alert: HerdrAgentAlert) => void;
    /** Sends an update for the phone's Live Activity (APNs `liveactivity`). */
    onLiveActivity?: (push: HerdrActivityPush) => void;
    /** Names a turn for its notification (the tool model); without it the terminal title is used. */
    summarizeTurn?: TurnSummarizer;
    /** Writes a chat's recap for when the user comes back to it (the tool model; recap.ts); without it there are none. */
    writeRecap?: RecapWriter;
    /** Settings → General → "Recap a chat when you come back to it" (general.herdrRecaps, recapsOn); off, none are written or shown. */
    recapsOn?: () => boolean;
    /** Settings → General → "New workspaces open in" (general.herdrNewWorkspacesOnTui, newWorkspacesOnTui): on, the herdr TUI while it runs. */
    newWorkspacesOnTui?: () => boolean;
    /** Settings → Projects → "Worktree folder" on this computer (worktrees-dir.ts worktreesDirOverride); '' or none: the script's ~/alma/worktrees. */
    worktreesDir?: () => string;
    gitPrefs?: () => GitPrefs;
    /** Writes the replies a finished turn suggests (the tool model; replies.ts); without it clients fall back to their own. */
    writeReplies?: RepliesWriter;
    /** Settings → Chat → Auto suggestions (chat.autoSuggestions.enabled, repliesOn); off, no replies are suggested. */
    repliesOn?: () => boolean;
    /**
     * The conversation that follows the tasks this one hands to herdr until
     * they are really over (the personal agent's main conversation, for its
     * own turns and for the work it dispatched), or null.
     */
    followerOf?: (threadId: string) => string | null;
    /** A followed task's chat stopped: finished, or waiting on an answer. */
    onTaskStopped?: (stop: HerdrTaskStop) => void;
    /** The Alma project (workspace) id a `--project` id or name names, or null when none does. */
    projectOf?: (idOrName: string) => string | null;
    /**
     * The files the user sent in the turn handing a task over (thread, and a
     * message of that turn), saved on this Mac; their paths go into the task.
     */
    turnAttachments?: (threadId: string, messageId?: string) => Promise<SavedAttachment[]>;
    /**
     * The followed chats changed: one was followed or let go, or one's status
     * moved. Debounced; the running-tasks list refetches on it.
     */
    onFollowedChange?: () => void;
    /**
     * The agent a new chat opens when the caller names none: the user's
     * coding agent setting (see default-agent.ts). Claude Code without it.
     */
    defaultAgent?: () => TaskAgent;
    /** Settings → General: Alma writes its skills into the coding agents' folders (send-skill.ts) unless this says no. */
    agentSkills?: () => boolean;
    /** Settings → General: the skills turned off one by one (send-skill.ts agentSkillsOff). */
    agentSkillsOff?: () => string[];
    /** Settings → General: agents the server starts skip permission prompts (task.ts withSkipPermissions). */
    skipPermissions?: () => boolean;
    /** Resolves and optionally schedules background step-group summaries for Herdr chats. */
    resolveStepSummaries?: (
        paneId: string,
        sessionId: string,
        groups: Array<{
            segmentKey: string;
            firstItemId?: string;
            tools: Array<{ id?: string; name: string; summary?: string; arg?: string; isError?: boolean }>;
            thinking?: string[];
            context?: string;
        }>,
        generate: boolean
    ) => Promise<{ summaries: Record<string, unknown>; pending: string[] }>;
    /** Settings → General → Use Herdr: off, Herdr Core is not started with Alma (Discord: OverStep). */
    herdrEnabled?: () => boolean;
    /** Settings → General → Resume after usage limits (general.autoResumeUsageLimit), on unless turned off. */
    autoResumeOn?: () => boolean;
    /** The personal agent's main conversation: it follows the chats of boards set to `follow`. */
    mainThread?: () => string | null;
}

export interface HerdrAgentAlert {
    paneId: string;
    title: string;
    body: string;
    /**
     * What the phone may answer from the notification: `blocked` on a
     * yes/no question (with the screen it was read from), `done` for a
     * reply to a finished agent.
     */
    actions?: 'blocked' | 'done';
    screen?: string;
    /** A herdr-core terminal: its key across the computers of an hc mesh (core-ids.ts meshOf). */
    mesh?: { core: string; key: string; own: boolean };
}

interface PaneSession {
    pane_id: string;
    cwd?: string | null;
    foreground_cwd?: string | null;
    agent?: string | null;
    agent_session?: { agent?: string; kind?: string; value?: string } | null;
    terminal_title_stripped?: string | null;
}

/** The files these processes hold open, by pid: lsof, or /proc on Linux. */
async function openFilesOf(pids: number[]): Promise<Map<number, string[]>> {
    if (process.platform === 'linux') {
        const out = new Map<number, string[]>();
        for (const pid of pids) {
            try {
                const dir = `/proc/${pid}/fd`;
                out.set(
                    pid,
                    fs.readdirSync(dir).flatMap(fd => {
                        try {
                            return [fs.readlinkSync(path.join(dir, fd))];
                        } catch {
                            return [];
                        }
                    })
                );
            } catch {
                /* gone */
            }
        }
        return out;
    }
    const text = await new Promise<string>(resolve =>
        execFile('lsof', ['-nP', '-Fpn', '-p', pids.join(',')], { maxBuffer: 16 * 1024 * 1024, timeout: 5_000 }, (_err, stdout) => resolve(stdout ?? ''))
    );
    return parseLsofFiles(text);
}

export interface HerdrRewindInfo {
    supported: boolean;
    reason?: string;
    /** The conversation can go back (the agent can be reopened on a cut session, or rewinds itself). */
    conversation: boolean;
    /** Alma has snapshots of this chat's worktree. */
    code: boolean;
    agent?: string;
    /** `modes`: what this message can be rewound by, best first. */
    points: { id: string; text: string; time?: string; images?: RewindPoint['images']; code: boolean; modes: RewindMode[] }[];
}

export interface HerdrRewindResult {
    ok: true;
    /** The message rewound to, for the composer. */
    text: string;
    images?: RewindPoint['images'];
    conversation: boolean;
    code: boolean;
    session_id?: string;
    /** Files the code rewind changed. */
    files?: number;
}

export interface HerdrBranchResult {
    ok: true;
    pane_id: string;
    session_id?: string;
    /** For a user-message branch (`mode: 'before'`), its text for the new chat's composer. */
    text?: string;
}

export class HerdrService {
    readonly client: HerdrClient;
    /** herdr-core, which the new Herdr.app runs on; its IDs start with `hc:`. */
    readonly core: HerdrCoreSource | null;
    /** The core each terminal lives on, sent as its pane's `machine_id` (core-ids.ts). */
    private readonly coreIds: HerdrCoreIds | null;
    readonly hub: HerdrHub;
    /** Installing and starting Herdr Core; null under a test's named herdr session. */
    readonly setup: HerdrCoreSetup | null;
    /** Coding agents Alma installs for the user (agent-setup.ts): null in a session. */
    readonly agentSetup: HerdrAgentSetup | null;
    private onboarding: Promise<boolean> | null = null;
    readonly images: HerdrImageStore;
    readonly mutes: HerdrMutes;
    /** The more folders each workspace spans (workspace-dirs.ts). */
    readonly workspaceDirs: HerdrWorkspaceDirs;
    /** The icons people chose for their workspaces (custom-icons.ts). */
    readonly customIcons: HerdrCustomIcons;
    /** Per workspace: whether its new chats get a worktree of their own, and from which branch (worktree.ts). */
    readonly worktrees: HerdrWorktreeSettings;
    private readonly gitRepos: GitRepoCache;
    readonly pins: HerdrPins;
    readonly groups: HerdrGroups;
    readonly later: HerdrLater;
    /** Chats the user archived, kept to open again (archive.ts). */
    readonly archive: HerdrArchive;
    /** When each pane's chat was last used in this run: a turn, a look, a keystroke. */
    private lastUsed = new Map<string, number>();
    /**
     * The agent and session each pane ran at the last snapshot: one started,
     * resumed or switched since is in use from then on, not idle since its
     * session file last changed. Empty until the first snapshot with panes,
     * whose agents were already running and are taken as they are.
     */
    private agentSeen = new Map<string, string>();
    private agentSeenReady = false;
    /** The words of each chat, for searchChats. */
    private chatText = new ChatTextIndex();
    /** Each pane's session file's last write, and when that was looked up (lastActiveMinute). */
    private writtenAt = new Map<string, { at: number; checked: number; key: string }>();
    /** When each pane's session began (sessionStart), by pane, for the session it had. */
    private startedAt = new Map<string, { key: string; at: number | undefined }>();
    /** Chat and screen streams open on each pane: someone has it in view. */
    private viewers = new Map<string, number>();
    /** Desktop terminal views open on each pane (a screen stream that sized it). */
    private terminalViews = new Map<string, number>();
    /** When someone last typed into each pane (pane.send_text, send_keys …). */
    private typedAt = new Map<string, number>();
    /** The sizes of terminal views that closed, held on (hold-park.ts). */
    private parkedHolds = new ParkedHolds();
    /** Panes being archived: the snapshot still shows them until the tab is gone. */
    private closing = new Set<string>();
    /** Chats the old idle sweep archived, tried once this run (restoreAutoArchived). */
    private restoreTried = new Set<string>();
    private restoring = false;
    /** Panes the sleep sweep found waiting on the person's answer. */
    private awaitingAnswer = new Set<string>();
    /** Panes the sleep sweep found with a loop or goal of their own still going (keep-going.ts). */
    private goingOn = new Set<string>();
    /**
     * Panes the sleep sweep last couldn't put asleep (work left in the
     * background, a session herdr has wrong or doesn't name), and when: tried
     * again after SLEEP_BUSY_RETRY_MS, so the oldest of them don't take every
     * turn and keep the ones behind them awake (Discord: JackL).
     */
    private sleepBusy = new Map<string, number>();
    private readonly ongoing = new OngoingScan();
    /** Each chat's recaps, for when the user comes back to it (recap.ts). */
    private readonly recaps: HerdrRecaps;
    readonly replies: HerdrReplies;
    /** Chats whose agent was quit to free the computer; the tab stays (sleep.ts). */
    readonly sleep: HerdrSleep;
    /** What the servers on this herdr share (sleeping chats, the sweep claim); null under a test's session. */
    private readonly sharedDir: string | null;
    /** Panes going to sleep and waking up now. */
    private sleepOps = new Map<string, Promise<void>>();
    private waking = new Map<string, Promise<void>>();
    /** When a sleeping pane was last missing from the snapshot. */
    private sleepMissing = new Map<string, number>();
    private sleepSweeping = false;
    /** Agents that quit outside a sweep are shown asleep too (AgentExits). */
    private readonly exits: AgentExits;
    private exitsChecking = false;
    /** Panes whose agent is being restarted on purpose (/api/herdr/restart-agent). */
    readonly restarting = new Set<string>();
    /** Cached usage-limit / disconnected state per pane (Discord: Taichi94). */
    private readonly paneHealthCache = new Map<
        string,
        {
            at: number;
            sig: string;
            limit: UsageLimitInfo | null;
            disc: DisconnectedInfo | null;
            bareShell?: boolean;
            codexLeftSess?: string;
            trFile?: string;
            trMtime?: number;
            trSize?: number;
            trLimit?: UsageLimitInfo | null;
        }
    >();
    /** Scheduled auto-resume sends and snoozes for Herdr panes. */
    private readonly scheduledResumes = new Map<
        string,
        {
            send_at: number;
            text: string;
            auto: boolean;
            reason: 'usage_limit' | 'manual';
            incident_key: string;
            snoozed_at: number;
            window_kind?: UsageLimitWindowKind;
            timer: NodeJS.Timeout;
        }
    >();
    private readonly dismissedResumeIncidents = new Map<string, { key: string; at: number }>();
    private readonly firedResumeIncidents = new Map<string, { key: string; at: number }>();
    private readonly autoResumeRuns = new Map<string, { count: number; at: number }>();
    private readonly scheduledResumesFile: string | null;
    /** The user's scheduled sends, one per chat (sched-send.ts). */
    readonly schedSends: HerdrSendScheduler;
    /** Snapshots of the worktrees agents work in, for rewinding code (checkpoints.ts). */
    readonly checkpoints: HerdrCheckpoints;
    /** One rewind per pane at a time. */
    private readonly rewinding = new Map<string, Promise<HerdrRewindResult>>();
    /** The move into Herdr Core under way or last done (migrate.ts). */
    private migration: MigrateState | null = null;
    private migrationRun: Promise<MigrateState> | null = null;
    /** The `migrate` message last sent, to send it only when it changes. */
    private migrateSent = '';
    /**
     * The user asked to move into Herdr Core: the chats that were at work
     * then move once each settles (migrateSettled). Kept across restarts in
     * this file while the old herdr holds chats; null under a test's session.
     */
    private readonly migrateAutoFile: string | null;
    private migrateAuto = false;
    /** Chats that couldn't move, by pane: not tried again by themselves. */
    private migrateGaveUp = new Map<string, MigrateSkipped>();
    /** Chats `alma herdr new` opened for a task (opened.ts; Go's task route adds to it too): their agents quit sooner once it is over. */
    readonly spawnedFile: string;
    /** When a spawned chat was last missing from the snapshot. */
    private spawnedMissing = new Map<string, number>();
    readonly activity: HerdrLiveActivity;
    private codexSessions = new CodexSessionFinder();
    private claudeSessions = new ClaudeSessionFinder({
        configDirs: () => this.claudeConfigDirs(),
        paneProcesses: async paneId => {
            const r = (await this.client.call('pane.process_info', { pane_id: paneId }, 2_000)) as {
                process_info?: { foreground_processes?: { pid?: unknown }[] };
            };
            return (r?.process_info?.foreground_processes ?? []).map(p => Number(p.pid)).filter(pid => Number.isInteger(pid) && pid > 0);
        },
        transcriptWritten: (id, cwd, dirs) => {
            const file = findClaudeTranscript(id, cwd, os.homedir(), dirs);
            try {
                return file ? fs.statSync(file).mtimeMs : null;
            } catch {
                return null;
            }
        },
    });
    /** The panes of the last snapshot, for the Claude finder's next look. */
    private claudePanes: PaneSession[] = [];
    private claudeLook: { running: boolean; again: boolean; timer: NodeJS.Timeout | null } = { running: false, again: false, timer: null };
    private claudeDirsCache: { at: number; dirs: string[] } | null = null;
    private piSessions = new PiSessionFinder();
    private namedPi = new Map<string, string>();
    /** The seq of Alma's last report naming each pane's pi session (see piReportSeq). */
    private piSeq = new Map<string, number>();
    /** Each agy pane's conversation, from the lock file its process holds (agy-session.ts). */
    // On Windows the pane's agy is found among the processes hc sees under its terminal.
    private readonly agy = new AgySessions(
        () => this.hub.redecorate(),
        () => agyConversations(() => this.core?.agentProcesses('agy') ?? new Map())
    );
    private phoneSeenFile: string;
    private phoneSeen: boolean;
    private readonly phoneAlerts = new PhoneAlertGate();
    private readonly turnTitles: TurnTitles | null;
    /**
     * Each agent pane's latest turn, named, sent as the pane's `turn_title`:
     * the phone's agent list shows it under the tab, where the terminal title
     * still says what the session's first message asked. Kept with the
     * session it names, so a pane whose session changed doesn't keep it.
     */
    private readonly paneTurns = new PaneTurnTitles();
    /** Tasks the personal agent handed over, followed until they are over (watch.ts). */
    readonly watches: HerdrTaskWatches;
    private readonly stopTimers = new Map<string, NodeJS.Timeout>();
    /** Followed chats that stopped on a dropped connection, sent "继续" after a wait (watch.ts HerdrTransportRetries). */
    private readonly transportRetries = new HerdrTransportRetries();
    private readonly transportRetryTimers = new Map<string, NodeJS.Timeout>();
    private followedTimer: NodeJS.Timeout | null = null;
    /** When each pane's OpenCode started: its session is one worked on since (opencode-history.ts). */
    private readonly opencodeStarts = new OpencodeTabStarts();
    /** `away`: a session of another folder than the pane's. */
    private readonly opencodeClaims = new Map<string, { cwdKey: string; sessionId: string; away?: boolean }>();
    private readonly grokStarts = new OpencodeTabStarts(Date.now(), 15_000, 2_000, 'grok');
    private readonly grokClaims = new Map<string, { cwdKey: string; sessionId: string }>();
    private sessionRepairTriedAt = 0;
    private seenOnlineState = false;
    private wasOnline = false;
    constructor(private readonly options: HerdrOptions) {
        // ALMA_HERDR_SESSION points at a named herdr session (tests use one
        // so they never touch the user's real agents).
        const session = process.env.ALMA_HERDR_SESSION;
        this.client = new HerdrClient(() =>
            session ? [herdrSocketPath(session)] : herdrSocketCandidates(loginShellEnv ? [process.env, loginShellEnv] : [process.env])
        );
        this.core = session
            ? null
            : new HerdrCoreSource(new HerdrCoreClient(() => herdrCoreSocketCandidates(loginShellEnv ? [process.env, loginShellEnv] : [process.env])), {
                  mirrorDir: path.join(options.dataDir, 'machines'),
                  beforeLocalShell: process.platform === 'darwin' ? () => this.ensureLocalGuiSession() : undefined,
              });
        if (!session) readLoginShellEnv();
        this.hub = new HerdrHub(this.client, this.core);
        const core = this.core;
        this.coreIds = core ? new HerdrCoreIds((method, params, ms) => core.client.call(method, params, ms), () => this.hub.redecorate()) : null;
        this.setup = session ? null : new HerdrCoreSetup({
                  onChange: () => {
                      this.hub.announce();
                      this.announceMigrate();
                  },
              });
        this.agentSetup = session
            ? null
            : new HerdrAgentSetup({
                  env: coreEnv(process.env),
                  installed: () => {
                      forgetInstalledAgents();
                      return installedAgentKinds();
                  },
                  onInstalled: () => forgetInstalledAgents(),
                  onChange: () => this.hub.announce(),
              });
        if (this.setup) this.hub.setSetup(() => this.setupState());
        this.images = new HerdrImageStore(path.join(options.dataDir, 'images'));
        this.checkpoints = new HerdrCheckpoints(path.join(options.dataDir, 'checkpoints'));
        this.recaps = new HerdrRecaps(options.writeRecap ?? null, path.join(options.dataDir, 'recaps.json'));
        this.replies = new HerdrReplies(options.writeReplies ?? null, options.repliesOn);
        this.turnTitles = options.summarizeTurn ? new TurnTitles(options.summarizeTurn, undefined, path.join(options.dataDir, 'turn-titles.json')) : null;
        this.mutes = new HerdrMutes(path.join(options.dataDir, 'muted-workspaces.json'));
        this.workspaceDirs = new HerdrWorkspaceDirs(path.join(options.dataDir, 'workspace-dirs.json'));
        this.customIcons = new HerdrCustomIcons(path.join(options.dataDir, 'workspace-custom-icons.json'));
        this.worktrees = new HerdrWorktreeSettings(path.join(options.dataDir, 'worktree-settings.json'));
        this.gitRepos = new GitRepoCache(
            () => this.hub.redecorate(),
            () => this.core?.machineExec ?? null
        );
        this.hub.setWorkspaceExtras((id, panes) => {
            const more: Record<string, unknown> = {};
            const dirs = this.workspaceDirs.get(id);
            if (dirs.length) more.extra_dirs = dirs;
            // In a git repository: the clients offer a worktree for its new chats.
            const folder = this.workspaceFolder(id, panes);
            if (folder && this.gitRepos.isRepo(folder.cwd, folder.machine)) {
                more.git_repo = true;
                more.worktree_setting = this.worktrees.get(id, folder.cwd) ?? { on: false, base: null };
            }
            return Object.keys(more).length ? more : undefined;
        });
        this.pins = new HerdrPins(path.join(options.dataDir, 'pinned-tabs.json'));
        this.groups = new HerdrGroups(path.join(options.dataDir, 'thread-groups.json'));
        this.later = new HerdrLater(path.join(options.dataDir, 'later-tabs.json'), () => Date.now(), tabs => {
            this.hub.notify({ type: 'later', tabs });
        });
        this.archive = new HerdrArchive(path.join(options.dataDir, 'archived-tabs.json'));
        // Chats the old idle sweep archived come back, asleep (restoreAutoArchived).
        if (!session) setInterval(() => void this.restoreAutoArchived(), 60_000).unref();
        // Shared by every server on this herdr (sleep.ts herdrSharedDir).
        this.sharedDir = session ? null : (process.env.ALMA_HERDR_SHARED_DIR || herdrSharedDir());
        this.sleep = new HerdrSleep(this.sharedDir ? path.join(this.sharedDir, 'sleeping.json') : null, this.sharedDir ? [path.join(options.dataDir, 'sleeping.json')] : []);
        this.spawnedFile = path.join(options.dataDir, SPAWNED_FILE);
        this.migrateAutoFile = session ? null : path.join(options.dataDir, 'herdr-migrate-auto');
        this.migrateAuto = !!this.migrateAutoFile && fs.existsSync(this.migrateAutoFile);
        if (!session)
            setInterval(() => {
                void this.foldSameNamed();
                void this.migrateSettled();
            }, 60_000).unref();
        if (!session && process.env.ALMA_HERDR_SLEEP !== '0') setInterval(() => void this.sweepSleep(), 60_000).unref();
        this.exits = new AgentExits(session ? null : path.join(options.dataDir, 'agents-seen.json'));
        if (!session && process.env.ALMA_HERDR_SLEEP !== '0') setInterval(() => void this.noteAgentExits(), 5_000).unref();
        this.watches = new HerdrTaskWatches(options.onTaskStopped ? path.join(options.dataDir, 'task-watches.json') : null, Date.now, () =>
            this.followedChanged()
        );
        // A followed chat that stops and then sits still is checked on: the
        // follow-up may have expected it to go on, or nobody answered it.
        if (options.onTaskStopped) setInterval(() => void this.checkIdle(), 5 * 60_000).unref();
        this.phoneSeenFile = path.join(options.dataDir, 'phone-seen');
        this.phoneSeen = fs.existsSync(this.phoneSeenFile);
        this.scheduledResumesFile = options.dataDir ? path.join(options.dataDir, 'scheduled-resumes.json') : null;
        this.loadScheduledResumes();
        this.schedSends = new HerdrSendScheduler({
            send: (paneId, text) => this.call('agent.prompt', { target: paneId, text }, 15_000),
            // A due send waits while the agent works or waits on the user (its
            // question would take the text as an answer), and while herdr is
            // offline; an unknown pane is tried, and gives up after its tries.
            hold: paneId => {
                if (!this.hub.isOnline()) return true;
                const p = this.paneSession(paneId) as (PaneSession & { agent_status?: string }) | null;
                return p?.agent_status === 'working' || p?.agent_status === 'blocked';
            },
            redecorate: () => this.hub.redecorate(),
            file: options.dataDir ? path.join(options.dataDir, 'scheduled-sends.json') : null,
        });
        this.schedSends.load();
        this.activity = new HerdrLiveActivity(path.join(options.dataDir, 'live-activity.json'), push => options.onLiveActivity?.(push));
        this.hub.setPaneExtras((id, rawPane) => {
            // A sleeping chat shows its agent and session as they were.
            const zz = this.sleep.overlay(id, rawPane as { agent?: string | null });
            if (zz.woke) this.sleep.wake(id);
            let pane: Record<string, unknown> & { agent?: string | null } = zz.overlay ? { ...rawPane, ...zz.overlay } : rawPane;
            // The session a pi or omp holds open, where herdr was told another (heldPiSession).
            const held = isPiAgent(pane.agent) ? this.heldPi.get(id) : undefined;
            const heldSession =
                held && held.id !== (pane as unknown as PaneSession).agent_session?.value ? { source: 'alma:held', agent: pane.agent!, kind: 'id', value: held.id } : null;
            if (heldSession) pane = { ...pane, agent_session: heldSession };
            // A chat just woken keeps its session and title until its agent reports them.
            const carried = this.sleep.carry(id, pane as Parameters<HerdrSleep['carry']>[1], !isPiAgent(pane.agent) || !!held);
            if (carried) pane = { ...pane, ...carried };
            const p = pane as unknown as PaneSession & { agent_status?: string | null };
            const claudeAsks = this.asksPerson(p);
            // pi says it is working while its approval ("→ Yes / No") is up.
            const piAsks = this.piAsksOnScreen(id, p);
            // agy reports its session to herdr only through herdr's optional
            // hook, and that report outlives the conversation (it is kept
            // across restarts and a /new). The lock its process holds now is
            // the truth; a guess from the pane's folder only fills a gap.
            const found = pane.agent === 'agy' ? this.agy.get(id) : undefined;
            const agy = found && (found.sure || !(pane as unknown as PaneSession).agent_session?.value) ? found.id : undefined;
            // OpenCode without herdr's plugin reports no session: match by
            // terminal title (`OC | …`), existing claim, or an unambiguous
            // unclaimed session in the pane's folder since it started.
            const ocSince = this.opencodeStarts.since(id, pane.agent);
            const ocCwd = ((pane as { foreground_cwd?: string | null }).foreground_cwd || (pane as { cwd?: string | null }).cwd) ?? '';
            const ocTitle = typeof (pane as { terminal_title_stripped?: unknown }).terminal_title_stripped === 'string'
                ? (pane as { terminal_title_stripped: string }).terminal_title_stripped
                : '';
            const oc =
                pane.agent === 'opencode' && !this.remoteAddress(id) && !(pane as unknown as PaneSession).agent_session?.value
                    ? this.resolveOpencodeSession(id, ocCwd, ocTitle, ocSince)
                    : null;
            // without the hook is found by its folder, as OpenCode's is.
            const grokSince = this.grokStarts.since(id, pane.agent);
            let grok: string | null = null;
            if (pane.agent === 'grok') {
                const grokAddr = this.remoteAddress(id);
                if (!(pane as unknown as PaneSession).agent_session?.value) {
                    const grokCwd = ((pane as { foreground_cwd?: string | null }).foreground_cwd || (pane as { cwd?: string | null }).cwd) ?? '';
                    grok = grokAddr
                        ? (this.core?.remoteGrokSession(grokAddr, grokCwd, grokSince) ?? null)
                        : this.resolveGrokSession(id, grokCwd, grokSince);
                }
            }
            // agy's question (its ask_question tool) is in its transcript
            // only; neither herdr knows it (see agyAsks).
            const agyNow = this.agyTurnOf(id, p, agy ?? p.agent_session?.value);
            const agyAsking = agyNow.asks;
            // A blocked agy whose transcript has it at work on its next step,
            // no call of its waiting, asks nothing: herdr read its screen
            // wrong (the message sent last above its input box, X: @Orz_C).
            // A dialog Alma read off agy's screen after its turn (the quota
            // limit's) is up whatever the transcript says (core-source.ts).
            const agyBusy = !agyAsking && agyNow.busy && p.agent_status === 'blocked' && !(p as { screen_ask?: boolean }).screen_ask;
            // A blocked agy with no call of its waiting whose screen ends in
            // its input box asks nothing either: a dialog takes the input
            // box's place. herdr calls agy blocked when its last answer ends
            // in a numbered list, and the phone showed the list as choices
            // to pick (X: @Orz_C).
            const agyIdle = !agyAsking && !agyBusy && !agyNow.pending && this.agyBoxOnScreen(id, p);
            const asks = (claudeAsks || piAsks || agyAsking) && p.agent_status !== 'blocked';
            // herdr may have dropped pi's or omp's own "working" (see piTurnRuns);
            // and omp in goal mode is only between rounds (piGoalBetweenRounds).
            const mainRuns = !asks && (agyBusy || this.piRunsByTranscript(id, p) || this.piGoalGoesOn(id, p));
            // What a blocked agent waits for: an answer to its question, or
            // leave to go on. herdr-core panes say so in their snapshot,
            // except for agy's question, which hc doesn't know either.
            const kind = agyAsking
                ? 'ask'
                : !isCoreId(id) && !agyBusy && !agyIdle && (asks || p.agent_status === 'blocked')
                  ? claudeAsks
                      ? 'ask'
                      : 'approve'
                  : undefined;
            // omp's chat opens as pi's (see ompSessionAsPi).
            const omp = agy ? null : ompSessionAsPi((pane as unknown as PaneSession).agent_session);
            // omp/pi/agy's own session title from disk, falling back to omp's
            // terminal title as pi's, which the clients read (X: @Orz_C).
            const raw = pane as { terminal_title_stripped?: string | null; cwd?: string | null; foreground_cwd?: string | null };
            const sessionName = this.sessionTitle(id, p, agy ?? (pane as unknown as PaneSession).agent_session?.value ?? grok ?? undefined);
            const titleOverride =
                sessionName ?? (pane.agent === 'omp' ? ompTitle(raw.terminal_title_stripped, raw.foreground_cwd || raw.cwd) : null);
            const title = this.paneTurns.get(id, agy ?? (pane as unknown as PaneSession).agent_session?.value);
            const active = this.lastActiveMinute(id);
            // The core the terminal lives on: a phone paired with several
            // computers of one hc mesh lists it once (core-ids.ts, X: @Orz_C).
            const machineId = isCoreId(id) ? (this.coreIds?.of(fromCoreId(id)) ?? null) : null;
            const health = this.paneHealthOf(id, pane);
            const sleeping = Boolean((pane as { sleeping?: unknown }).sleeping);
            const staleBlocked = !health.disc && !health.limit && !sleeping && p.agent_status === 'blocked' && health.bareShell;
            const subRuns =
                !asks &&
                !mainRuns &&
                !sleeping &&
                !staleBlocked &&
                typeof pane.agent === 'string' &&
                pane.agent !== '' &&
                !health.disc &&
                !health.limit &&
                p.agent_status !== 'working' &&
                (p.agent_status !== 'blocked' || agyIdle) &&
                this.subagentsRunning(id, p, agy ?? p.agent_session?.value);
            const runs = mainRuns || subRuns;
            let schedResume =
                !health.disc && health.limit && p.agent_status !== 'working' && !runs && !asks
                    ? this.observeUsageLimit(id, health.limit)
                    : null;
            if (!schedResume) schedResume = this.scheduledResumeOf(id);
            const schedSend = this.schedSends.get(id);
            const permMode = this.panePermissionMode(id, { ...p, sleeping });
            if (!title && !asks && !runs && !agyIdle && !staleBlocked && !heldSession && !kind && !agy && !omp && !oc && !grok && titleOverride === null && !zz.overlay && active === undefined && !machineId && !health.limit && !health.disc && !schedResume && !schedSend && !permMode)
                return undefined;
            return {
                ...(zz.overlay ?? {}),
                ...(machineId ? { machine_id: machineId } : {}),
                ...(heldSession ? { agent_session: heldSession } : {}),
                ...(active !== undefined ? { last_active: active } : {}),
                ...(titleOverride !== null && titleOverride !== raw.terminal_title_stripped ? { terminal_title_stripped: titleOverride } : {}),
                ...(title ? { turn_title: title } : {}),
                ...(asks && !staleBlocked ? { agent_status: 'blocked' } : {}),
                ...(runs ? { agent_status: 'working' } : {}),
                ...(agyIdle && !subRuns ? { agent_status: 'idle' } : {}),
                ...(kind && !staleBlocked ? { blocked_kind: kind } : {}),
                ...(staleBlocked && !runs ? { agent_status: 'idle', blocked_kind: null } : {}),
                ...(agy ? { agent_session: { agent: 'agy', kind: 'id', value: agy } } : {}),
                ...(omp ? { agent_session: omp } : {}),
                ...(oc ? { agent_session: { agent: 'opencode', kind: 'id', value: oc } } : {}),
                ...(grok ? { agent_session: { agent: 'grok', kind: 'id', value: grok } } : {}),
                ...(health.disc
                    ? {
                          sleeping: undefined,
                          ...(health.disc.agent ? { agent: health.disc.agent } : {}),
                          ...(health.disc.session_id && !(pane as unknown as PaneSession).agent_session?.value
                              ? { agent_session: { agent: health.disc.agent, kind: 'id', value: health.disc.session_id } }
                              : {}),
                          agent_status: 'blocked',
                          blocked_kind: 'disconnected',
                          disconnected: health.disc,
                      }
                    : health.limit && p.agent_status !== 'working' && !runs && !asks
                      ? {
                            agent_status: 'blocked',
                            blocked_kind: 'usage_limit',
                            usage_limit: health.limit,
                        }
                      : {}),
                ...(schedResume ? { scheduled_resume: schedResume } : {}),
                ...(schedSend ? { scheduled_send: schedSend } : {}),
                ...(permMode ? { permission_mode: permMode } : {}),
            };
        });
        this.hub.join(message => {
            if (message.type === 'herdr') this.onHerdrState(message.online === true);
            if (message.type === 'status') {
                this.used(message.change.pane_id);
                this.statusChanged(message.change);
                if (message.change.to === 'working') this.cancelScheduledResumeBecauseWorking(message.change.pane_id);
            }
            if (message.type === 'snapshot') {
                this.announceMigrate();
                this.noteUse(message.snapshot);
                this.nameNewPanes(message.snapshot);
                this.phoneAlerts.seen(
                    ((message.snapshot as { panes?: { pane_id: string }[] } | null)?.panes ?? []).map(p => p.pane_id),
                    Date.now()
                );
                this.activity.update(message.snapshot);
                this.nameCodexSessions(message.snapshot);
                this.nameClaudeSessions(message.snapshot);
                this.namePiSessions(message.snapshot);
                void this.checkHeldPi(message.snapshot);
                this.agy.panes(
                    ((message.snapshot as { panes?: PaneSession[] } | null)?.panes ?? [])
                        .filter(p => p.agent === 'agy' && !this.remoteAddress(p.pane_id))
                        .map(p => ({ id: p.pane_id, cwd: p.foreground_cwd || p.cwd, session: p.agent_session?.value }))
                );
            }
        });
        this.hub.start();
        // Herdr Core installed but not running: started once with Alma.
        // Stopped later, it starts again when coding work needs it.
        if (this.setup && process.env.ALMA_HERDR_AUTOSTART !== '0' && this.herdrWanted()) {
            void this.hub.check().then(online => {
                if (!online && this.setup!.binary()) void this.ensureOnline();
                // A core left from before a logout (bare uid) or started over SSH in Background
                // (no macOS Keychain / Claude Code auth) is restarted from Alma's Aqua session.
                else if (online && this.hub.backends().core) void this.repairCoreSession();
            });
        }
    }

    private onHerdrState(nowOnline: boolean): void {
        const becameOnline = this.seenOnlineState && !this.wasOnline && nowOnline;
        this.seenOnlineState = true;
        this.wasOnline = nowOnline;
        if (becameOnline && this.setup && process.env.ALMA_HERDR_AUTOSTART !== '0' && this.herdrWanted() && this.hub.backends().core) {
            void this.repairCoreSession();
        }
    }

    private async repairCoreSession(): Promise<boolean> {
        if (!this.setup) return false;
        const repaired = await this.setup.repairLostSession();
        if (repaired) {
            this.sessionRepairTriedAt = 0;
            this.hub.kick();
        }
        return repaired;
    }

    private async ensureLocalGuiSession(): Promise<void> {
        if (!this.setup || !this.core) return;
        await this.setup.waitPending();
        const res = (await this.core.client.call('hello', {}, 2_000).catch(() => null)) as { login_session?: { gui?: boolean } } | null;
        if (res?.login_session?.gui !== false) return;
        const now = Date.now();
        if (this.sessionRepairTriedAt > 0 && now - this.sessionRepairTriedAt < 60_000) return;
        this.sessionRepairTriedAt = now;
        await this.repairCoreSession();
    }

    /**
     * Matches an OpenCode pane to its session without cross-talk when several
     * local OpenCode panes share a folder:
     * 1. Unique `OC | <title>` match against unclaimed sessions, of this folder first, then of any other.
     * 2. Solo pane in the folder claims the newest unclaimed session >= since.
     * 3. A pane with an existing claim keeps it even after another OpenCode tab opens.
     * 4. An unsettled pane in a shared folder claims the newest unclaimed session >= since
     *    when no other unsettled peer in the same folder could also match it.
     */
    private resolveOpencodeSession(paneId: string, cwd: string, title: string, since: number): string | null {
        if (!cwd) return null;
        const wantKey = samePath(cwd);
        const snap = (this.hub.rawSnapshot() ?? this.hub.currentSnapshot()) as { panes?: PaneSession[] } | null;
        const peers: { id: string; title: string; rawSess: string }[] = [];
        const liveSameAgent = new Map<string, string>();
        const authTaken = new Set<string>();
        if (snap?.panes) {
            for (const p of snap.panes) {
                if (!p.pane_id || this.remoteAddress(p.pane_id)) continue;
                const rawSess = p.agent_session?.value ?? '';
                if (p.pane_id !== paneId && rawSess) authTaken.add(rawSess);
                if (p.agent !== 'opencode') continue;
                const f = p.foreground_cwd || p.cwd || '';
                const fk = samePath(f);
                liveSameAgent.set(p.pane_id, fk);
                if (p.pane_id !== paneId && f && fk === wantKey) {
                    peers.push({ id: p.pane_id, title: p.terminal_title_stripped ?? '', rawSess });
                }
            }
            for (const [pid, cl] of this.opencodeClaims) {
                const fk = liveSameAgent.get(pid);
                if (fk === undefined || fk !== cl.cwdKey) this.opencodeClaims.delete(pid);
            }
        }
        const taken = new Set<string>(authTaken);
        for (const [pid, cl] of this.opencodeClaims) {
            if (pid !== paneId && cl.sessionId) taken.add(cl.sessionId);
        }
        const rawPrev = this.opencodeClaims.get(paneId);
        const prev = rawPrev && rawPrev.cwdKey === wantKey ? rawPrev : undefined;
        const cands = opencodeSessionsFor(cwd, 0);
        const prevExists = !!prev?.away || !cands.length || cands.some(c => c.id === prev?.sessionId);

        // The session a title names: of this folder, else of any other
        // (`opencode -s`, /open and the session list show those too; X:
        // @elespitter). Several in other folders and none to tell by: no
        // session rather than a wrong one.
        const named = (list: OpencodeSessionCandidate[], away: boolean): { id: string | null; hits: number } => {
            const hits = list.filter(c => (!taken.has(c.id) || c.id === prev?.sessionId) && opencodeTitleMatches(title, c.title));
            if (hits.length > 1 && prev && hits.some(c => c.id === prev.sessionId)) return { id: prev.sessionId, hits: hits.length };
            const left = hits.length > 1 ? hits.filter(c => c.timeUpdated >= since) : hits;
            if (left.length !== 1) return { id: null, hits: hits.length };
            this.opencodeClaims.set(paneId, { cwdKey: wantKey, sessionId: left[0].id, away });
            return { id: left[0].id, hits: hits.length };
        };
        const here = named(cands, false);
        if (here.id) return here.id;
        if (!here.hits) {
            const elsewhere = named(opencodeSessionsNamed(title), true);
            if (elsewhere.hits) return elsewhere.id;
        }

        if (peers.length === 0) {
            const best = cands.find(c => !taken.has(c.id) && c.timeUpdated >= since);
            if (best) {
                this.opencodeClaims.set(paneId, { cwdKey: wantKey, sessionId: best.id });
                return best.id;
            }
            if (prev && !authTaken.has(prev.sessionId) && prevExists) {
                return prev.sessionId;
            }
            return null;
        }

        if (prev && !authTaken.has(prev.sessionId) && prevExists) {
            return prev.sessionId;
        }

        const best = cands.find(c => !taken.has(c.id) && c.timeUpdated >= since);
        if (!best) return null;
        const now = Date.now();
        for (const peer of peers) {
            if (peer.rawSess) continue;
            const cl = this.opencodeClaims.get(peer.id);
            if (cl && cl.cwdKey === wantKey && cl.sessionId) continue;
            if (peer.title.trim().startsWith('OC | ') && !opencodeTitleMatches(peer.title, best.title)) continue;
            if (best.timeUpdated >= this.opencodeStarts.since(peer.id, 'opencode', now)) return null;
        }
        this.opencodeClaims.set(paneId, { cwdKey: wantKey, sessionId: best.id });
        return best.id;
    }
    /**
     * Matches a local Grok Build pane (whose Grok reports no session to
     * herdr) to its session in its folder, as resolveOpencodeSession does
     * OpenCode's. A lead and the Grok thread it starts work in one folder
     * (its worktree), and two Grok panes in a folder used to give neither a
     * session: the lead's chat said Alma can't tell which Grok session it is
     * while its terminal showed the whole conversation (X: @lingran7031).
     * 1. Alone in its folder, a pane follows the newest unclaimed session
     *    written since its Grok began (a /new too).
     * 2. A pane that has one keeps it when another Grok opens in its folder.
     * 3. A pane without one, in a shared folder, takes the newest unclaimed
     *    session written since it began when no other pane without one could
     *    have written it.
     */
    private resolveGrokSession(paneId: string, cwd: string, since: number): string | null {
        if (!cwd) return null;
        const wantKey = samePath(cwd);
        const snap = (this.hub.rawSnapshot() ?? this.hub.currentSnapshot()) as { panes?: PaneSession[] } | null;
        const peers: { id: string; rawSess: string }[] = [];
        const liveSameAgent = new Map<string, string>();
        const authTaken = new Set<string>();
        if (snap?.panes) {
            for (const p of snap.panes) {
                if (!p.pane_id || this.remoteAddress(p.pane_id)) continue;
                const rawSess = p.agent_session?.value ?? '';
                if (p.pane_id !== paneId && rawSess) authTaken.add(rawSess);
                if (p.agent !== 'grok') continue;
                const f = p.foreground_cwd || p.cwd || '';
                const fk = samePath(f);
                liveSameAgent.set(p.pane_id, fk);
                if (p.pane_id !== paneId && f && fk === wantKey) peers.push({ id: p.pane_id, rawSess });
            }
            for (const [pid, cl] of this.grokClaims) {
                const fk = liveSameAgent.get(pid);
                if (fk === undefined || fk !== cl.cwdKey) this.grokClaims.delete(pid);
            }
        }
        const taken = new Set<string>(authTaken);
        for (const [pid, cl] of this.grokClaims) {
            if (pid !== paneId && cl.sessionId) taken.add(cl.sessionId);
        }
        const rawPrev = this.grokClaims.get(paneId);
        const prev = rawPrev && rawPrev.cwdKey === wantKey ? rawPrev : undefined;
        const now = Date.now();
        const cands = grokSessionsFor(cwd, undefined, now);
        const keep = () => !!prev?.sessionId && !authTaken.has(prev.sessionId) && (cands.length === 0 || cands.some(c => c.id === prev.sessionId));
        const best = cands.find(c => !taken.has(c.id) && c.written >= since);

        // 1. Alone in the folder.
        if (peers.length === 0) {
            if (best) {
                this.grokClaims.set(paneId, { cwdKey: wantKey, sessionId: best.id });
                return best.id;
            }
            return keep() ? prev!.sessionId : null;
        }
        // 2. Shared, and this pane has its session.
        if (keep()) return prev!.sessionId;
        // 3. Shared, unsettled.
        if (!best) return null;
        for (const peer of peers) {
            if (peer.rawSess) continue;
            const cl = this.grokClaims.get(peer.id);
            if (cl && cl.cwdKey === wantKey && cl.sessionId) continue;
            if (best.written >= this.grokStarts.since(peer.id, 'grok', now)) return null;
        }
        this.grokClaims.set(paneId, { cwdKey: wantKey, sessionId: best.id });
        return best.id;
    }

    /** Settings → General → New workspaces open in the herdr TUI, off unless it says so (or can't be read). */
    tuiFirst(): boolean {
        try {
            return this.options.newWorkspacesOnTui?.() ?? false;
        } catch {
            return false;
        }
    }

    /** Settings → General → Use Herdr, on unless it says no (or can't be read). */
    herdrWanted(): boolean {
        try {
            return this.options.herdrEnabled?.() ?? true;
        } catch {
            return true;
        }
    }

    /**
     * Whether herdr answers, starting Herdr Core first when it is installed
     * but not running, and waiting for it to come up.
     */
    async ensureOnline(): Promise<boolean> {
        if (this.hub.isOnline() || (await this.hub.check())) return true;
        if (!this.setup?.binary()) return false;
        if (!(await this.setup.start())) return false;
        return this.waitOnline();
    }

    /** Herdr Core's setup with the agents being installed, as /ws/herdr and the setup routes send it. */
    setupState(): HerdrSetupState {
        const st: HerdrSetupState = this.setup?.state() ?? { phase: 'unsupported' };
        if (!this.agentSetup) return st;
        const agents = this.agentSetup.states();
        return { ...st, ...(agents.length ? { agents } : {}), installable: this.agentSetup.installable() };
    }

    /**
     * Everything a first look at the agents needs, for someone who has
     * never set any of it up: Herdr Core installed and started, and the
     * coding agents asked for (by default Claude Code, when the computer
     * has none) installed beside it with their own installers. The two go
     * at once; the agents one after another. True when all of it worked.
     */
    onboard(agents?: string[]): Promise<boolean> {
        if (this.onboarding) return this.onboarding;
        this.onboarding = (async () => {
            const have = await installedAgentKinds().catch(() => null);
            const asked = agents ?? (have?.length ? [] : [DEFAULT_AGENT]);
            const wanted = asked.filter(k => !have?.includes(k) && !!this.agentSetup?.recipe(k));
            this.agentSetup?.queue(wanted);
            const core = (async () => {
                if (this.hub.isOnline() || (await this.hub.check())) return true;
                if (!this.setup) return false;
                return this.setup.binary() ? this.ensureOnline() : (await this.setup.install()) && (await this.waitOnline());
            })();
            const tools = (async () => {
                let ok = true;
                for (const kind of wanted) ok = (await this.agentSetup!.install(kind)) && ok;
                return ok;
            })();
            const [coreOk, toolsOk] = await Promise.all([core, tools]);
            return coreOk && toolsOk;
        })().finally(() => {
            this.onboarding = null;
        });
        return this.onboarding;
    }

    /** Waits up to 15s for herdr to answer, after Herdr Core was started or installed. */
    async waitOnline(): Promise<boolean> {
        for (let i = 0; i < 30; i++) {
            if (await this.hub.check()) return true;
            await new Promise(r => setTimeout(r, 500));
        }
        return false;
    }

    /**
     * The phone opened the agents screen. From then on agents that need the
     * user are pushed; before that the user may never have heard of this
     * feature, and an older app would not know what to do with the tap.
     */
    markPhoneSeen(): void {
        if (this.phoneSeen) return;
        this.phoneSeen = true;
        try {
            fs.mkdirSync(this.options.dataDir, { recursive: true });
            fs.writeFileSync(this.phoneSeenFile, new Date().toISOString());
        } catch {
            /* the flag only lasts this run */
        }
    }

    /**
     * Calls whichever herdr has the pane, tab or workspace: herdr-core's IDs
     * start with `hc:`. A new workspace goes to Herdr Core whenever it runs
     * (the old herdr is being moved out of), to the old herdr only when Herdr
     * Core is down or `backend: 'herdr'` asks for it.
     */
    call(method: string, params: unknown, timeoutMs = 10_000): Promise<unknown> {
        // Typing into a sleeping chat wakes its agent first (sleep.ts).
        const target = wakeTarget(method, params);
        if (target && this.sleep.has(target)) return this.wakePane(target).then(() => this.callAwake(method, params, timeoutMs));
        const out = this.callDirect(method, params, timeoutMs);
        // A sleeping pane reads as its agent's, as in the snapshot.
        if (method === 'pane.get' && this.sleep.list().length) {
            return out.then(r => {
                const pane = (r as { pane?: { pane_id?: string; agent?: string | null } } | null)?.pane;
                const zz = pane?.pane_id ? this.sleep.overlay(pane.pane_id, pane) : null;
                return zz?.overlay ? { ...(r as object), pane: { ...pane, ...zz.overlay } } : r;
            });
        }
        return out;
    }

    /** call() without waking anything: what sleeping and waking use themselves. */
    private callDirect(method: string, params: unknown, timeoutMs = 10_000): Promise<unknown> {
        const { backend, ...p } = (params ?? {}) as Record<string, unknown>;
        // A chat in a worktree of its own: git makes it here, and the tab or
        // workspace opens in it (worktree.ts).
        if ((method === 'tab.create' || method === 'workspace.create') && 'worktree' in p) {
            const { worktree, ...rest } = p;
            const again = { ...rest, ...(backend === undefined ? {} : { backend }) };
            if (worktree === true || (worktree && typeof worktree === 'object')) return this.withWorktree(method, again, worktree, timeoutMs);
            return this.callDirect(method, again, timeoutMs);
        }
        // A workspace's more folders: asked for with the workspace, kept
        // here, and handed to each agent started in it (workspace-dirs.ts).
        if (method === 'workspace.create' && 'extra_dirs' in p) {
            const { extra_dirs, ...rest } = p;
            let dirs: string[];
            try {
                dirs = normalizeWorkspaceDirs(extra_dirs, typeof rest.cwd === 'string' ? rest.cwd : null);
            } catch (err) {
                return Promise.reject(new HerdrRpcError('invalid_params', err instanceof Error ? err.message : String(err)));
            }
            return this.callDirect(method, { ...rest, ...(backend === undefined ? {} : { backend }) }, timeoutMs).then(r => {
                const id = workspaceIdOf(r);
                if (id && dirs.length) {
                    this.workspaceDirs.set(id, dirs);
                    this.hub.redecorate();
                }
                return r;
            });
        }
        if (method === 'agent.start' && this.workspaceDirs.any() && typeof p.pane_id === 'string' && typeof p.kind === 'string') {
            const kind = p.kind;
            const args = Array.isArray(p.args) ? p.args.map(String) : [];
            return this.workspaceOfPane(p.pane_id).then(ws => {
                const withDirs = withAddDirs(kind, args, this.workspaceDirs.get(ws));
                const q = withDirs === args ? params : { ...(params as object), args: withDirs };
                return this.toBackend(method, q, timeoutMs);
            });
        }
        if (method === 'workspace.close' && typeof p.workspace_id === 'string' && this.workspaceDirs.get(p.workspace_id).length) {
            const id = p.workspace_id;
            return this.toBackend(method, params, timeoutMs).then(r => {
                this.workspaceDirs.set(id, []);
                return r;
            });
        }
        return this.toBackend(method, params, timeoutMs);
    }

    /** A workspace's folder: its configured folder (or worktree root), else its first pane's, and the machine it is on (null: this one). */
    workspaceFolder(workspaceId: string, panes?: readonly Record<string, unknown>[]): { cwd: string; machine: string | null } | null {
        const snap = (this.hub.rawSnapshot() ?? this.hub.currentSnapshot()) as {
            workspaces?: Record<string, unknown>[];
            panes?: Record<string, unknown>[];
        } | null;
        const list = panes ?? snap?.panes ?? [];
        const ws = snap?.workspaces?.find(x => x.workspace_id === workspaceId);
        const wt = ws?.worktree as { checkout_path?: unknown; repo_root?: unknown } | null | undefined;
        const configured =
            (typeof ws?.folder === 'string' && ws.folder) ||
            (typeof wt?.checkout_path === 'string' && wt.checkout_path) ||
            (typeof wt?.repo_root === 'string' && wt.repo_root) ||
            null;
        const wsMachine = typeof ws?.machine === 'string' && ws.machine ? ws.machine : null;
        if (configured) {
            if (wsMachine) return { cwd: configured, machine: wsMachine };
            if (wslGuestFolder(configured)) return { cwd: configured, machine: null };
            const p = list.find(x => x.workspace_id === workspaceId && typeof x.pane_id === 'string');
            const address = typeof p?.pane_id === 'string' ? this.remoteAddress(p.pane_id) : null;
            return { cwd: configured, machine: address ? machineOf(address) : null };
        }
        const p = list.find(x => x.workspace_id === workspaceId && typeof x.cwd === 'string' && x.cwd);
        if (!p) return null;
        const address = typeof p.pane_id === 'string' ? this.remoteAddress(p.pane_id) : null;
        return { cwd: p.cwd as string, machine: wsMachine ?? (address ? machineOf(address) : null) };
    }

    /**
     * tab.create / workspace.create asked for with `worktree`: a worktree is
     * made from the workspace's base branch (or `worktree.base`), the tab
     * opens in the same folder of it, and the workspace remembers the choice.
     * The answer carries `worktree: {path, branch}`.
     */
    private async withWorktree(method: string, params: Record<string, unknown>, ask: unknown, timeoutMs: number): Promise<unknown> {
        const wsId = method === 'tab.create' && typeof params.workspace_id === 'string' ? params.workspace_id : null;
        const folder = wsId ? this.workspaceFolder(wsId) : null;
        const cwd = typeof params.cwd === 'string' && params.cwd ? params.cwd : folder?.cwd;
        if (!cwd) throw new HerdrRpcError('invalid_params', 'A worktree needs the folder of a git repository.');
        const kept = this.worktrees.get(wsId, folder?.cwd ?? cwd);
        let base: string | null;
        let made: Awaited<ReturnType<typeof makeWorktree>>;
        // The client's id for this worktree: each step goes to it over /ws/herdr.
        const progress = ask && typeof ask === 'object' && typeof (ask as { progress?: unknown }).progress === 'string' ? (ask as { progress: string }).progress.slice(0, 64) : '';
        const say = (step: string, detail = '') => {
            if (progress) this.hub.notify({ type: 'worktree_progress', id: progress, step, detail });
        };
        try {
            const asked = ask && typeof ask === 'object' && 'base' in ask ? (ask as { base: unknown }).base : undefined;
            base = asked === undefined ? (kept?.base ?? null) : normalizeBase(asked);
            const machine = wsId ? (folder?.machine ?? null) : null;
            made = await makeWorktree({
                cwd,
                base,
                machine,
                git: this.options.gitPrefs?.(),
                worktreesDir: machine ? null : (this.options.worktreesDir?.() ?? null),
                exec: this.core?.machineExec ?? null,
                onStep: progress ? s => say(s.step, s.detail) : undefined,
            });
        } catch (err) {
            if (err instanceof WorktreeError) throw new HerdrRpcError(err.code === 'invalid_params' ? 'invalid_params' : 'worktree_failed', err.message);
            throw err;
        }
        const label = method === 'workspace.create' && !(typeof params.label === 'string' && params.label.trim()) ? path.basename(cwd.replace(/[\\/]+$/, '')) : null;
        say('open', made.branch);
        const r = await this.callDirect(method, { ...params, cwd: made.cwd, ...(label ? { label } : {}) }, timeoutMs);
        const id = method === 'workspace.create' ? workspaceIdOf(r) : wsId;
        // once: this chat's own, nothing about the chats to come (a board's card).
        const once = !!ask && typeof ask === 'object' && (ask as { once?: unknown }).once === true;
        if (id && !once) {
            this.worktrees.set(id, { on: true, base }, method === 'workspace.create' ? cwd : (folder?.cwd ?? cwd));
            this.hub.redecorate();
        }
        console.log(`[herdr] ${method} in worktree ${made.path} (${made.branch})`);
        return r && typeof r === 'object' ? { ...(r as object), worktree: { path: made.path, branch: made.branch } } : r;
    }

    /** The workspace a pane is in: from the snapshot, or herdr's answer for a pane too new for it. */
    private async workspaceOfPane(paneId: string): Promise<string | null> {
        const panes = (this.hub.currentSnapshot() as { panes?: { pane_id: string; workspace_id?: string }[] } | null)?.panes ?? [];
        const known = panes.find(x => x.pane_id === paneId)?.workspace_id;
        if (known) return known;
        try {
            const r = (await this.toBackend('pane.get', { pane_id: paneId }, 5_000)) as { pane?: { workspace_id?: unknown } } | null;
            return typeof r?.pane?.workspace_id === 'string' ? r.pane.workspace_id : null;
        } catch {
            return null;
        }
    }

    private toBackend(method: string, params: unknown, timeoutMs = 10_000): Promise<unknown> {
        const { backend, ...p } = (params ?? {}) as Record<string, unknown>;
        if (this.core) {
            const on = this.hub.backends();
            const toCore =
                isCoreCall(p, name => this.core!.hasAgent(name)) ||
                (method === 'workspace.create' && (backend === 'hc' || (on.core && backend !== 'herdr' && !(on.herdr && this.tuiFirst())))) ||
                (method === 'ping' && (backend === 'hc' || (!on.herdr && on.core)));
            if (toCore) return this.core.call(method, p, timeoutMs);
        }
        delete p.parent_pane; // Herdr Core's alone
        const ready = method === 'agent.prompt' ? this.closeGoalPrompt(p, timeoutMs) : null;
        const out = ready ? ready.then(() => this.client.call(method, p, timeoutMs)) : this.client.call(method, p, timeoutMs);
        return method === 'agent.prompt' ? out.then(r => this.promptWent(r, String(p.text ?? ''), timeoutMs)) : out;
    }

    /** Codex's "Resume paused goal?" on an old herdr's pane closed with Esc before a message goes in, as Herdr Core's agent.prompt does (X: @Tomyu_2034). */
    private async closeGoalPrompt(p: Record<string, unknown>, timeoutMs: number): Promise<void> {
        const target = typeof p.target === 'string' ? p.target : '';
        const panes = (this.hub.currentSnapshot() as { panes?: { pane_id: string; agent?: string; display_agent?: string }[] } | null)?.panes ?? [];
        const pane = panes.find(x => x.pane_id === target);
        if (!target.startsWith('codex-') && pane?.agent !== 'codex' && pane?.display_agent !== 'codex') return;
        const r = (await this.client.call('agent.read', { target, source: 'visible', format: 'text' }, timeoutMs).catch(() => null)) as {
            read?: { text?: unknown };
        } | null;
        if (typeof r?.read?.text !== 'string' || !goalPromptOpen(r.read.text)) return;
        await this.client.call('agent.send_keys', { target, keys: ['esc'] }, timeoutMs).then(
            () => new Promise(done => setTimeout(done, 400)),
            () => undefined
        );
    }

    /**
     * The old herdr presses Enter 300 ms after the paste and says it was
     * sent, whether or not the agent took it: in a Claude or Codex whose
     * input box still holds the message, press Enter again (submit.ts, as Herdr
     * Core's agent.prompt does).
     */
    private async promptWent(result: unknown, text: string, timeoutMs: number): Promise<unknown> {
        const agent = (result as { agent?: { pane_id?: unknown; agent?: unknown; display_agent?: unknown } } | null)?.agent;
        const pane = typeof agent?.pane_id === 'string' ? agent.pane_id : '';
        const isPi = (a: unknown) => a === 'pi' || a === 'omp';
        if (pane && (isPi(agent?.agent) || isPi(agent?.display_agent)) && hasSlashArg(text)) {
            for (let attempt = 0; attempt < 2; attempt++) {
                await new Promise(r => setTimeout(r, 250));
                const r = (await this.client
                    .call('pane.read', { pane_id: pane, source: 'visible', format: 'text' }, timeoutMs)
                    .catch(() => null)) as { read?: { text?: string } } | null;
                const screen = r?.read?.text;
                if (typeof screen !== 'string' || !piComposerHolds(screen, text)) break;
                await this.client.call('pane.send_keys', { pane_id: pane, keys: ['enter'] }, timeoutMs).catch(() => undefined);
            }
            return result;
        }
        // Codex too: a long paste it folds into `[Pasted Content N chars]`
        // can swallow that Enter, and the message sat in its box until Send
        // was pressed in its terminal (Discord: arche).
        const known = (a: unknown) => a === 'claude' || a === 'codex';
        if (!pane || (!known(agent?.agent) && !known(agent?.display_agent))) return result;
        await ensureSubmitted(
            {
                read: async () => {
                    const r = (await this.client.call('pane.read', { pane_id: pane, source: 'visible', format: 'text' }, timeoutMs)) as {
                        read?: { text?: string };
                    } | null;
                    return r?.read?.text ?? null;
                },
                enter: async () => void (await this.client.call('pane.send_keys', { pane_id: pane, keys: ['enter'] }, timeoutMs)),
                sleep: ms => new Promise(r => setTimeout(r, ms)),
            },
            text,
            SUBMIT_SETTLE_MS
        );
        return result;
    }

    /** Tells herdr the sessions of Codex panes its hook left unnamed. */
    private nameCodexSessions(snapshot: unknown): void {
        // Herdr.app's panes find their own; only their claims count here.
        const panes = ((snapshot as { panes?: PaneSession[] } | null)?.panes ?? []).filter(p => !isCoreId(p.pane_id) || p.agent_session?.value);
        // The old herdr's panes are named by its hook, which Codex 0.165+ runs from its daemon.
        const old = (id: string) => !isCoreId(id);
        for (const { paneId, sessionId } of this.codexSessions.find(panes, old, old)) {
            const params = { pane_id: paneId, source: 'herdr:codex', agent: 'codex', seq: Date.now() * 1_000_000, agent_session_id: sessionId };
            this.client.call('pane.report_agent_session', params, 2_000).catch(err => console.warn(`[herdr] naming ${paneId}'s Codex session failed: ${err}`));
        }
    }

    /** Tells herdr the sessions of Claude panes its hook left unnamed or named wrong (see claude-session.ts). */
    private nameClaudeSessions(snapshot: unknown): void {
        this.claudePanes = ((snapshot as { panes?: PaneSession[] } | null)?.panes ?? []).filter(p => !isCoreId(p.pane_id));
        void this.lookForClaudeSessions();
    }

    private async lookForClaudeSessions(): Promise<void> {
        const look = this.claudeLook;
        if (look.running) {
            look.again = true;
            return;
        }
        if (look.timer) clearTimeout(look.timer);
        look.timer = null;
        if (!this.claudePanes.some(p => p.agent === 'claude')) return;
        look.running = true;
        try {
            for (const { paneId, sessionId } of await this.claudeSessions.find(this.claudePanes)) {
                this.client
                    .call('pane.report_agent_session', claudeSessionReport(paneId, sessionId), 2_000)
                    .catch(err => console.warn(`[herdr] naming ${paneId}'s Claude session failed: ${err}`));
            }
        } catch (err) {
            console.warn(`[herdr] looking for Claude sessions failed: ${err}`);
        } finally {
            look.running = false;
        }
        if (look.again) {
            look.again = false;
            void this.lookForClaudeSessions();
            return;
        }
        // A /clear changes no snapshot field the hub compares: look again now and then.
        look.timer = setTimeout(() => void this.lookForClaudeSessions(), 10_000);
        look.timer.unref?.();
    }

    /** Claude's config folders, with those of running Claudes looked up at most every half minute. */
    private async claudeConfigDirs(): Promise<string[]> {
        const now = Date.now();
        if (!this.claudeDirsCache || now - this.claudeDirsCache.at > 30_000) {
            this.claudeDirsCache = { at: now, dirs: claudeConfigDirs(os.homedir(), await claudeProcessConfigDirsAsync().catch(() => [])) };
        }
        return this.claudeDirsCache.dirs;
    }

    /**
     * The same folders for a synchronous lookup: the half-minute cache,
     * refreshed in the background once stale. `ps -E` over every running
     * Claude can take seconds; run per pane (asksPerson maps over all of
     * them) it held the server's event loop for minutes at startup. It runs
     * inline only once, before anything is cached.
     */
    private claudeConfigDirsNow(): string[] {
        if (!this.claudeDirsCache) {
            // Serve default config dirs immediately and warm process-level dirs off-loop.
            this.claudeDirsCache = { at: Date.now(), dirs: claudeConfigDirs(os.homedir(), []) };
            void claudeProcessConfigDirsAsync().then(
                dirs => (this.claudeDirsCache = { at: Date.now(), dirs: claudeConfigDirs(os.homedir(), dirs) }),
                () => {}
            );
        } else if (Date.now() - this.claudeDirsCache.at > 30_000) {
            this.claudeDirsCache.at = Date.now(); // one refresh at a time
            void claudeProcessConfigDirsAsync().then(
                dirs => (this.claudeDirsCache = { at: Date.now(), dirs: claudeConfigDirs(os.homedir(), dirs) }),
                () => {}
            );
        }
        return this.claudeDirsCache.dirs;
    }

    /** Tells herdr the sessions of pi panes without herdr's pi extension (see pi-session.ts). */
    private namePiSessions(snapshot: unknown): void {
        // A session Alma named is looked at again: a pi that began a newer one
        // since (or had written none yet when first seen) moves to it. It is
        // still that pane's, so no other pi takes it meanwhile.
        const panes = ((snapshot as { panes?: PaneSession[] } | null)?.panes ?? [])
            .filter(p => !isCoreId(p.pane_id))
            .map(p =>
                isPiAgent(p.agent) && p.agent_session?.value && this.namedPi.get(p.pane_id) === p.agent_session.value
                    ? { ...p, agent_session: null, alma_named: p.agent_session.value }
                    : p
            );
        for (const id of this.namedPi.keys())
            if (!panes.some(p => p.pane_id === id && isPiAgent(p.agent))) {
                this.namedPi.delete(id);
                this.piSeq.delete(id);
            }
        for (const { paneId, sessionId, agent } of this.piSessions.find(panes)) {
            if (this.namedPi.get(paneId) === sessionId) continue;
            this.namedPi.set(paneId, sessionId);
            const seq = piReportSeq(this.piSessions.seenAt(paneId) ?? Date.now(), this.piSeq.get(paneId));
            this.piSeq.set(paneId, seq);
            this.client
                .call('pane.report_agent_session', piSessionReport(paneId, sessionId, seq, agent), 2_000)
                .catch(err => console.warn(`[herdr] naming ${paneId}'s pi session failed: ${err}`));
        }
    }

    /** The chats the personal agent follows, as the running-tasks list shows them (none while herdr is down). */
    followed(): FollowedHerdrChat[] {
        return followedChats(this.watches.all(), this.hub.currentSnapshot(), this.hub.isOnline());
    }

    /** A chat flips through states as it answers: one broadcast for a burst. */
    private followedChanged(): void {
        if (!this.options.onFollowedChange || this.followedTimer) return;
        this.followedTimer = setTimeout(() => {
            this.followedTimer = null;
            this.options.onFollowedChange?.();
        }, 1_000);
        this.followedTimer.unref?.();
    }

    private statusChanged(change: HerdrStatusChange): void {
        if (change.from !== change.to && this.watches.get(change.pane_id)) this.followedChanged();
        // A new turn (or one stopped on the user) renames the pane on the Live Activity.
        // Starting work, give the agent a moment to write the user's message down.
        if (change.to === 'working') this.nameTurnForActivity(change.pane_id, 1_500);
        else if (change.to === 'blocked') this.nameTurnForActivity(change.pane_id, 0);
        // The list's line follows the turn: named as it starts, again once it ends.
        this.namePaneTurn(change.pane_id, change.to === 'working' ? 1_500 : 0);
        this.checkpointAt(change);
        this.followTask(change);
        const pushable = this.phoneAlerts.allow(change, Date.now()); // phone-alert-gate.ts
        if (!this.phoneSeen || !this.options.onAgentNeedsYou) return;
        if (!pushable) return;
        if (this.mutes.has(change.workspace_id, change.tab_id)) return;
        if (this.isPaneSnoozed(change.pane_id)) return;
        const send = this.options.onAgentNeedsYou;
        // Every computer of an hc mesh sees this terminal: the phone takes
        // it from the one it lives on, as one notification (X: @Orz_C).
        const id = change.pane_id;
        const mesh = isCoreId(id) ? meshOf(fromCoreId(id), this.coreIds?.of(fromCoreId(id)) ?? null) : null;
        void this.alert(change, mesh ? a => send({ ...a, mesh }) : send);
    }

    /**
     * A followed task's chat that stops is looked at once it has held still
     * a moment (it flips through states as it answers), then handed to the
     * personal agent with what it said and what waits on its screen.
     */
    private followTask(change: HerdrStatusChange): void {
        const onStop = this.options.onTaskStopped;
        if (!onStop || !this.watches.get(change.pane_id)) return;
        if (change.to === 'working') {
            this.watches.active(change.pane_id);
            // Moved on already (by the user, or a retry sent before): no "继续" on top of it.
            const retry = this.transportRetryTimers.get(change.pane_id);
            if (retry) {
                clearTimeout(retry);
                this.transportRetryTimers.delete(change.pane_id);
                this.logTransportRetry(change.pane_id, { attempt: this.transportRetries.attempts(change.pane_id), outcome: 'cancelled: working again' });
            }
        }
        const pending = this.stopTimers.get(change.pane_id);
        if (pending) clearTimeout(pending);
        this.stopTimers.delete(change.pane_id);
        if (!isStop(change.from, change.to)) return;
        this.stopTimers.set(
            change.pane_id,
            setTimeout(() => {
                this.stopTimers.delete(change.pane_id);
                void this.taskStopped(change.pane_id, change.to).then(stop => stop && onStop(stop));
            }, SETTLE_MS)
        );
    }

    /**
     * A followed chat whose working folder was deleted has nothing left to
     * check: following it only sends the agent hunting through old session
     * logs. The watch ends; true when it did.
     */
    private workspaceGone(paneId: string): boolean {
        const p = this.paneSession(paneId);
        const cwd = p?.foreground_cwd || p?.cwd;
        // A folder on another machine (a WSL distro, ssh) is none here, and
        // that is no sign that it was deleted.
        if (!cwd || machineOf(fromCoreId(paneId)) || !path.isAbsolute(cwd) || /^[\\/]{2}wsl(\.localhost|\$)[\\/]/i.test(cwd)) return false;
        if (fs.existsSync(cwd)) return false;
        console.log(`[HerdrFollow] ${paneId}: its folder is gone, no longer followed`);
        this.watches.unwatch(paneId);
        return true;
    }

    private paneStatus(paneId: string): string | null {
        const pane = (this.hub.currentSnapshot() as { panes?: { pane_id: string; agent_status?: string | null }[] } | null)?.panes?.find(
            p => p.pane_id === paneId
        );
        return pane ? pane.agent_status || 'unknown' : null;
    }

    private async taskStopped(paneId: string, status: string): Promise<HerdrTaskStop | null> {
        if (this.paneStatus(paneId) !== status) return null;
        if (this.workspaceGone(paneId)) return null;
        if (!this.watches.get(paneId)) return null;
        // A turn cut off by a dropped connection is sent "继续" again, a little
        // later each time, before anyone is told: the personal agent hears of
        // it only once the retries are used up.
        let transportError: HerdrTaskStop['transportError'];
        if (status !== 'blocked') {
            const step = this.transportRetries.onStop(paneId, await this.lastReplyOf(paneId));
            if (step && 'retry' in step) {
                this.scheduleTransportRetry(paneId, step.retry.error, step.retry.attempt, step.retry.delayMs);
                return null;
            }
            if (step) {
                transportError = step.giveUp;
                this.logTransportRetry(paneId, { attempt: step.giveUp.retries, error: step.giveUp.error, outcome: 'gave up: the user is told' });
            }
        }
        const watch = this.watches.stopped(paneId);
        if (!watch) return null;
        const stop = await this.stopOf(watch, status);
        return transportError ? { ...stop, transportError } : stop;
    }

    private scheduleTransportRetry(paneId: string, error: string, attempt: number, delayMs: number): void {
        const pending = this.transportRetryTimers.get(paneId);
        if (pending) clearTimeout(pending);
        this.logTransportRetry(paneId, { attempt, delayMs, error, outcome: 'scheduled' });
        this.transportRetryTimers.set(
            paneId,
            setTimeout(() => {
                this.transportRetryTimers.delete(paneId);
                void this.sendTransportRetry(paneId, attempt);
            }, delayMs)
        );
    }

    /** Sends "继续" to a chat that stopped on a transport error, as `alma herdr send --pane <pane> "继续"` does. */
    private async sendTransportRetry(paneId: string, attempt: number): Promise<void> {
        if (!this.watches.get(paneId)) return this.logTransportRetry(paneId, { attempt, outcome: 'skipped: no longer followed' });
        const status = this.paneStatus(paneId);
        if (status === null || status === 'working' || status === 'blocked') {
            if (status !== 'working') this.transportRetries.reset(paneId);
            return this.logTransportRetry(paneId, { attempt, outcome: `skipped: ${status ?? 'closed'}` });
        }
        try {
            await sendTask(
                {
                    call: (m, p, t) => this.call(m, p, t),
                    snapshot: () => this.hub.currentSnapshot(),
                    sleep: ms =>
                        new Promise(r => {
                            this.hub.kick();
                            setTimeout(r, ms);
                        }),
                    opened: id => markOpened(path.join(this.options.dataDir, 'opened-workspaces.json'), id),
                },
                { text: '继续', pane: paneId }
            );
            this.hub.kick();
            this.logTransportRetry(paneId, { attempt, outcome: 'sent' });
        } catch (err) {
            this.logTransportRetry(paneId, { attempt, outcome: `send failed: ${err instanceof Error ? err.message : String(err)}` });
            // Counts as a try: the next one waits longer, and the last hands it on.
            const onStop = this.options.onTaskStopped;
            void this.taskStopped(paneId, status).then(stop => stop && onStop?.(stop));
        }
    }

    /** Each retry, in the log and in transport-retries.jsonl, so how often connections drop can be read later. */
    private logTransportRetry(paneId: string, entry: { attempt: number; delayMs?: number; error?: string; outcome: string }): void {
        const watch = this.watches.get(paneId);
        const line = { at: new Date().toISOString(), pane: paneId, workspace: watch?.workspace ?? null, ...entry };
        console.log(
            `[HerdrRetry] ${paneId} attempt ${entry.attempt}/${MAX_TRANSPORT_RETRIES}${entry.delayMs !== undefined ? ` in ${entry.delayMs / 1_000}s` : ''}: ${entry.outcome}${entry.error ? ` (${entry.error.slice(0, 120)})` : ''}`
        );
        try {
            fs.appendFileSync(path.join(this.options.dataDir, 'transport-retries.jsonl'), `${JSON.stringify(line)}\n`);
        } catch {
            /* the console line still tells */
        }
    }

    /** Followed chats that stopped and sat still since: each is checked on once per idle stretch. */
    private async checkIdle(): Promise<void> {
        const onStop = this.options.onTaskStopped;
        if (!onStop || !this.hub.isOnline() || !this.hub.currentSnapshot()) return;
        for (const w of this.watches.idle()) {
            const status = this.paneStatus(w.paneId);
            if (status === null) {
                this.watches.unwatch(w.paneId); // the chat closed
                continue;
            }
            if (status === 'working') {
                this.watches.active(w.paneId);
                continue;
            }
            if (this.workspaceGone(w.paneId)) continue;
            // Waiting on a background job or a wakeup of its own: it moves itself on.
            if (await this.waitsOnItself(w.paneId)) {
                this.watches.postpone(w.paneId);
                continue;
            }
            const minutes = Math.round((Date.now() - (w.activeAt ?? w.startedAt)) / 60_000);
            const watch = this.watches.checkedOn(w.paneId);
            if (!watch) continue;
            onStop({ ...(await this.stopOf(watch, status)), idleMinutes: Math.max(minutes, Math.round((watch.nudgeMs ?? STALL_MS) / 60_000)) });
        }
    }

    /**
     * Chats found waiting on an answer stay out of the sleep sweep until it comes, so the next idle ones are picked in their place.
     */
    private async recheckAwaitingAnswer(): Promise<void> {
        for (const id of [...this.awaitingAnswer]) if (!(await this.waitsOnAnswer(id))) this.awaitingAnswer.delete(id);
    }

    /** Chats found with a loop or goal still going stay awake until it is over, like those waiting on an answer. */
    private async recheckGoingOn(): Promise<void> {
        for (const id of [...this.goingOn]) if (!(await this.goesOn(id))) this.goingOn.delete(id);
    }

    /** The goal and loop of each chat on this machine, by pane, for their Goal chips (keep-going.ts). */
    async ongoingDetails(only?: string): Promise<Record<string, OngoingDetail>> {
        const snap = this.hub.currentSnapshot() as { panes?: PaneSession[] } | null;
        const out: Record<string, OngoingDetail> = {};
        for (const p of snap?.panes ?? []) {
            if ((only && p.pane_id !== only) || this.remoteAddress(p.pane_id)) continue;
            const agent = p.agent_session?.agent ?? p.agent ?? '';
            if (agent === 'agy') {
                const loop = await this.agyOngoing(p, false).catch(() => null);
                if (loop) out[p.pane_id] = { goal: null, loop };
                continue;
            }
            const kind = ongoingKind(agent);
            if (!kind) continue;
            try {
                await this.prepareTranscript(p.pane_id);
                const found = this.transcriptFor(p.pane_id);
                if ('error' in found || found.transcript.format !== kind) continue;
                const d = this.ongoing.detail(kind, found.transcript.path, found.sessionId);
                if (d) out[p.pane_id] = d;
            } catch {
                /* that chat has none to show */
            }
        }
        return out;
    }

    /**
     * A chat's recaps (recap.ts), and with `write` a new one first when it is
     * due: its agent quiet a while and something new since the last one.
     */
    async recapsFor(
        paneId: string,
        write: boolean
    ): Promise<{ session_id: string; recaps: HerdrRecap[]; made?: boolean; reason?: RecapSkip } | { error: string }> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found) return { error: found.error };
        const branch = found.transcript.agyBranch();
        const session = branch ? `${found.sessionId}~${branch}` : found.sessionId;
        if (this.options.recapsOn && !this.options.recapsOn()) return { session_id: session, recaps: [], made: false, reason: 'off' };
        if (!write) return { session_id: session, recaps: this.recaps.of(session) };
        let lastActivity = 0;
        try {
            lastActivity = fs.statSync(found.transcript.path).mtimeMs;
        } catch {
            /* a transcript that isn't one file: its items' times say it */
        }
        const items = found.transcript.readBefore(-1, RECAP_TAIL_ITEMS).items;
        // What the session is for is in its first messages, long gone from the tail.
        const head = () => found.transcript.readHead(RECAP_HEAD_ITEMS, RECAP_HEAD_BYTES);
        const done = await this.recaps.ensure(session, items, { now: Date.now(), lastActivity, status: this.paneStatus(paneId), head });
        return { session_id: session, recaps: this.recaps.of(session), ...done };
    }

    /** What agy's task panels last said, by pane: how many cron jobs run (agyScreenCrons). */
    private readonly agyCronScreens = new Map<string, { at: number; crons: Promise<number | null> }>();

    /**
     * An agy chat's cron job that fires next (keep-going.ts agyLoop): its
     * transcript says which it started and which ended, its screen how many
     * still run. `whole`: a long transcript is read whole first.
     */
    private async agyOngoing(p: PaneSession, whole: boolean): Promise<OngoingLoop | null> {
        const session = this.agy.get(p.pane_id)?.id ?? p.agent_session?.value;
        const file = session ? findAgyTranscript(session) : null;
        if (!file) return null;
        const crons = whole ? await this.ongoing.agyCronsWhole(file) : this.ongoing.agyCrons(file);
        if (!crons.length) return null;
        const now = Date.now();
        let seen = this.agyCronScreens.get(p.pane_id);
        if (!seen || seen.at <= now - 5_000) {
            seen = {
                at: now,
                crons: this.call('pane.read', { pane_id: p.pane_id, source: 'visible', format: 'text' }, 3_000)
                    .then(r => {
                        const text = (r as { read?: { text?: string } }).read?.text;
                        return text ? agyScreenCrons(text) : null;
                    })
                    .catch(() => null),
            };
            this.agyCronScreens.set(p.pane_id, seen);
            for (const [id, e] of this.agyCronScreens) if (e.at <= now - 60_000) this.agyCronScreens.delete(id);
        }
        return agyLoop(crons, await seen.crons, now);
    }

    /** Whether the pane's agent has a loop still scheduled or a goal not yet reached (keep-going.ts). */
    private async goesOn(paneId: string): Promise<boolean> {
        const p = this.paneSession(paneId);
        const agent = p?.agent_session?.agent ?? p?.agent ?? '';
        // Quitting agy ends its cron jobs.
        if (agent === 'agy' && p) return (await this.agyOngoing(p, true).catch(() => null)) !== null;
        const kind = ongoingKind(agent);
        if (!kind) return false;
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found || found.transcript.format !== kind) return false;
        try {
            return (await this.ongoing.ofWhole(kind, found.transcript.path, found.sessionId)) !== null;
        } catch {
            return false;
        }
    }

    private async waitsOnAnswer(paneId: string): Promise<boolean> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found) return false;
        try {
            return waitsOnAnswer(found.transcript.readBefore(-1, 60).items);
        } catch {
            return false;
        }
    }

    private async waitsOnItself(paneId: string): Promise<boolean> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found) return false;
        try {
            return waitsOnItself(found.transcript.readBefore(-1, 60).items, Date.now());
        } catch {
            return false;
        }
    }

    private async stopOf(watch: HerdrTaskWatch, status: string): Promise<HerdrTaskStop> {
        const paneId = watch.paneId;
        let items: HerdrChatItem[] = [];
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if (!('error' in found)) {
            try {
                items = found.transcript.readBefore(-1, 60).items;
            } catch {
                /* the screen still tells */
            }
        }
        const question = pendingQuestion(items);
        let prompt = null;
        if (status === 'blocked' || question) {
            const screen = await this.call('pane.read', { pane_id: paneId, source: 'visible', format: 'text' }, 3_000)
                .then(r => (r as { read?: { text?: string } }).read?.text ?? '')
                .catch(() => '');
            prompt = parsePrompt(screen);
        }
        return { watch, status, lastReply: lastReply(items), question, prompt };
    }

    /** A chat's final words in its latest turn (the boards' cards keep them), or null. */
    async lastReplyOf(paneId: string): Promise<string | null> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found) return null;
        try {
            return lastReply(found.transcript.readBefore(-1, 60).items);
        } catch {
            return null;
        }
    }

    /** A chat's latest conversation lines (user and assistant), oldest first, or null. */
    async messagesOf(paneId: string, limit: number): Promise<{ role: string; text: string }[] | null> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        if ('error' in found) return null;
        try {
            return found.transcript
                .readBefore(-1, Math.min(limit * 4, 400))
                .items.filter(i => (i.kind === 'user' || i.kind === 'assistant') && i.text?.trim())
                .map(i => ({ role: i.kind, text: i.text! }))
                .slice(-limit);
        } catch {
            return null;
        }
    }

    /** The session file a chat is read from (a computer's over ssh: its copy here), or null. */
    async sessionFileOf(paneId: string): Promise<string | null> {
        await this.prepareTranscript(paneId);
        const found = this.transcriptFor(paneId);
        return 'error' in found ? null : found.transcript.path;
    }

    private async alert(change: HerdrStatusChange, send: (alert: HerdrAgentAlert) => void): Promise<void> {
        const turnTitle = this.turnTitle(change.pane_id);
        if (change.to === 'done') {
            const title = await turnTitle;
            const snap = this.hub.currentSnapshot() as AlertSnapshot | null;
            send({ paneId: change.pane_id, ...alertText(change, snap, 'Finished', title), actions: 'done' });
            return;
        }
        // An agy its transcript has at work asks nothing (agyTurnOf).
        const pane = this.paneSession(change.pane_id);
        if (pane?.agent === 'agy') {
            const t = this.agyTurnOf(change.pane_id, pane, this.agy.get(change.pane_id)?.id ?? pane.agent_session?.value);
            if (!t.asks && t.busy) return;
            // Nor does one whose screen ends in its input box (agyBoxOnScreen):
            // its turn is over, so it is told as finished.
            if (change.to === 'blocked' && !t.asks && !t.pending) {
                const text = await this.call('pane.read', { pane_id: change.pane_id, source: 'visible', format: 'text' }, 2_000)
                    .then(r => (r as { read?: { text?: string } }).read?.text ?? '')
                    .catch(() => '');
                if (inputBoxShows(text)) {
                    const title = await turnTitle;
                    const snap = this.hub.currentSnapshot() as AlertSnapshot | null;
                    send({ paneId: change.pane_id, ...alertText(change, snap, 'Finished', title), actions: 'done' });
                    return;
                }
            }
        }
        if (this.isPaneSnoozed(change.pane_id)) return;
        // A yes/no question can be answered from the lock screen.
        const [screenText, title] = await Promise.all([
            this.call('pane.read', { pane_id: change.pane_id, source: 'visible', format: 'text' }, 2_000)
                .then(r => (r as { read?: { text?: string } }).read?.text ?? '')
                .catch(() => null),
            turnTitle,
        ]);
        if (screenText !== null) {
            const lim = parseScreenUsageLimit(screenText, Date.now());
            if (lim && this.observeUsageLimit(change.pane_id, lim)) {
                this.hub.redecorate();
                return;
            }
        }
        if (this.isPaneSnoozed(change.pane_id)) return;
        const prompt = screenText !== null ? permissionPrompt(screenText) : null;
        const snap = this.hub.currentSnapshot() as AlertSnapshot | null;
        const what = (screenText !== null && alertAsk(screenText)) || (prompt ? prompt.question : 'Needs your input');
        send({
            paneId: change.pane_id,
            ...alertText(change, snap, what, title),
            ...(prompt ? { actions: 'blocked' as const, screen: prompt.screen } : {}),
        });
    }

    /** Names the latest turn of agent panes seen for the first time; forgets panes that closed. */
    private nameNewPanes(snapshot: unknown): void {
        if (!this.turnTitles) return;
        // A pane in another session than before is named again: its title
        // was the other session's.
        const panes = (snapshot as { panes?: PaneSession[] } | null)?.panes ?? [];
        for (const id of this.paneTurns.seen(panes)) this.namePaneTurn(id, 0);
    }

    private namePaneTurn(paneId: string, delayMs: number, attempt = 0): void {
        if (!this.turnTitles) return;
        const retries = [3_000, 6_000, 12_000, 20_000];
        setTimeout(() => {
            // Background: waits behind notifications for as long as the queue takes.
            // No tool model to name it: the user's own ask, rather than "Tab 2".
            void this.namedTurn(paneId, Infinity, true).then(named => {
                if (named && this.paneTurns.set(paneId, named.session, named.title)) this.hub.redecorate();
                else if (!named && attempt < retries.length && this.paneTurns.has(paneId) && this.paneSession(paneId)?.agent_status === 'working') {
                    this.namePaneTurn(paneId, retries[attempt], attempt + 1);
                }
            });
        }, delayMs);
    }

    /** Names the panes the Live Activity lists (they may have been at work before it began). */
    nameActivityTurns(snapshot: unknown): void {
        const panes = (snapshot as { panes?: { pane_id: string; agent_status?: string | null }[] } | null)?.panes ?? [];
        for (const p of panes) if (p.agent_status === 'working' || p.agent_status === 'blocked') this.nameTurnForActivity(p.pane_id, 0);
    }

    private nameTurnForActivity(paneId: string, delayMs: number): void {
        if (!this.turnTitles || !this.activity.active) return;
        setTimeout(() => {
            // Nothing waits on this one: the model may take its time.
            void this.turnTitle(paneId, Infinity).then(title => {
                if (title) this.activity.setTurnTitle(paneId, title);
            });
        }, delayMs);
    }

    /** The name of the latest turn in a pane's session (see turn-title.ts), or null to keep the terminal title. */
    private async turnTitle(paneId: string, timeoutMs?: number): Promise<string | null> {
        return (await this.namedTurn(paneId, timeoutMs))?.title ?? null;
    }

    /** The name of the latest turn in a pane's session, with that session's ID. */
    private async namedTurn(paneId: string, timeoutMs?: number, orAsk = false): Promise<{ title: string; session: string } | null> {
        if (!this.turnTitles) return null;
        try {
            await this.prepareTranscript(paneId);
            const found = this.transcriptFor(paneId);
            if ('error' in found) return null;
            const turn = readLatestTurn(found.transcript);
            const named = turn ? await this.turnTitles.titleOf(found.sessionId, turn, timeoutMs) : null;
            const title = named ?? (orAsk && turn ? askTitle(turn.asked) : null);
            return title ? { title, session: found.sessionId } : null;
        } catch (err) {
            console.warn(`[herdr] naming ${paneId}'s turn failed: ${err}`);
            return null;
        }
    }

    /** Claude Code transcripts by session ID; a miss is looked for again after a while. */
    private claudeFiles = new Map<string, { file: string | null; at: number }>();
    /** What each transcript's end said, until the file changes. */
    private claudeTurns = new Map<string, { mtime: number; asks: boolean }>();

    /** What pi panes' screens last said: whether they ask to allow something. */
    private readonly piScreens = new Map<string, { at: number; asks: boolean }>();

    /**
     * Whether a pi herdr reports working shows its approval list on screen.
     * The screen is read in the background, at most every 2 s; a change
     * sends the snapshot again.
     */
    private piAsksOnScreen(id: string, p: PaneSession & { agent_status?: string | null }): boolean {
        if (isCoreId(id) || !isPiAgent(p.agent) || p.agent_status !== 'working') {
            this.piScreens.delete(id);
            return false;
        }
        const now = Date.now();
        const seen = this.piScreens.get(id);
        if (!seen || seen.at <= now - 2_000) {
            this.piScreens.set(id, { at: now, asks: seen?.asks ?? false });
            this.call('pane.read', { pane_id: id, source: 'visible', format: 'text' }, 3_000)
                .then(r => {
                    const asks = waitsOnPerson((r as { read?: { text?: string } }).read?.text ?? '');
                    const e = this.piScreens.get(id);
                    if (!e) return;
                    // herdr sends nothing new while pi waits, so look again until it stops working.
                    setTimeout(() => this.hub.redecorate(), 2_000).unref?.();
                    if (e.asks === asks) return;
                    e.asks = asks;
                    this.hub.redecorate();
                })
                .catch(() => {});
        }
        return seen?.asks ?? false;
    }

    private panePermHints = new Map<string, { mode: HerdrPermissionMode; file: string; minOffset: number }>();
    private claudePermBase = new Map<string, { file: string; size: number }>();
    private claudePermCache = new Map<string, { mtime: number; size: number; mode: HerdrObservedPermissionMode | undefined; lineStart: number }>();

    private claudeTranscriptState(paneId: string, pane?: (Partial<PaneSession> & { sleeping?: unknown }) | null, remote?: boolean): { file: string; size: number } | null {
        if (!pane || pane.agent !== 'claude' || pane.sleeping) return null;
        const s = pane.agent_session;
        if (s?.kind !== 'id' || !s.value) return null;
        if (remote ?? Boolean(this.remoteAddress(paneId))) return null;
        const now = Date.now();
        let known = this.claudeFiles.get(s.value);
        if (!known || (!known.file && now - known.at > 30_000) || (known.file && !fs.existsSync(known.file))) {
            const cwd = pane.foreground_cwd || pane.cwd || undefined;
            known = { file: findClaudeTranscript(s.value, cwd) ?? findClaudeTranscript(s.value, cwd, undefined, this.claudeConfigDirsNow()), at: now };
            this.claudeFiles.set(s.value, known);
        }
        if (!known.file) return null;
        try {
            return { file: known.file, size: fs.statSync(known.file).size };
        } catch {
            return null;
        }
    }

    private readClaudeTranscriptPermissionMode(file: string): { mode: HerdrObservedPermissionMode | undefined; lineStart: number; size: number } | null {
        let st: fs.Stats;
        try {
            st = fs.statSync(file);
        } catch {
            return null;
        }
        const cached = this.claudePermCache.get(file);
        if (cached && cached.mtime === st.mtimeMs && cached.size === st.size) {
            return { mode: cached.mode, lineStart: cached.lineStart, size: st.size };
        }
        const tailBytes = 256 * 1024;
        const start = Math.max(0, st.size - tailBytes);
        const buf = Buffer.alloc(st.size - start);
        let fd: number | undefined;
        try {
            fd = fs.openSync(file, 'r');
            const n = fs.readSync(fd, buf, 0, buf.length, start);
            const slice = n < buf.length ? buf.subarray(0, n) : buf;
            let mode: HerdrObservedPermissionMode | undefined;
            let lineStart = -1;
            let end = slice.length;
            while (end > 0) {
                const nl = slice.lastIndexOf(0x0a, end - 1);
                const lineBegin = nl + 1;
                if (start > 0 && nl < 0) break;
                const rawLine = slice.subarray(lineBegin, end).toString('utf8').trim();
                end = nl > 0 ? nl : 0;
                if (!rawLine || !rawLine.includes('"permissionMode"')) continue;
                try {
                    const e = JSON.parse(rawLine) as { type?: unknown; isSidechain?: unknown; permissionMode?: unknown };
                    if (e.isSidechain) continue;
                    if (e.type !== 'permission-mode' && e.type !== 'user') continue;
                    const parsed = claudePermissionModeFromRaw(e.permissionMode);
                    if (parsed) {
                        mode = parsed;
                        lineStart = start + lineBegin;
                        break;
                    }
                } catch {
                    // ignore malformed partial line
                }
            }
            this.claudePermCache.set(file, { mtime: st.mtimeMs, size: st.size, mode, lineStart });
            return { mode, lineStart, size: st.size };
        } catch {
            return null;
        } finally {
            if (fd !== undefined) {
                try {
                    fs.closeSync(fd);
                } catch {}
            }
        }
    }

    setPanePermHint(paneId: string, mode: HerdrPermissionMode): void {
        if (!paneId) return;
        const panes = (this.hub.currentSnapshot() as { panes?: PaneSession[] } | null)?.panes;
        const pane = panes?.find(p => p.pane_id === paneId) ?? null;
        const tr = this.claudeTranscriptState(paneId, pane);
        this.panePermHints.set(paneId, { mode, file: tr?.file ?? '', minOffset: tr ? tr.size : -1 });
        this.claudePermBase.delete(paneId);
        if (this.core && isCoreId(paneId)) {
            this.core.setStartedPermissionMode(fromCoreId(paneId), mode);
        }
    }

    claudeSettingsPerm(paneId: string, cwd: string): HerdrObservedPermissionMode | undefined {
        if (!this.core || this.remoteAddress(paneId)) return undefined;
        return this.core.claudeSettingsPerm(cwd);
    }

    panePermissionMode(paneId: string, pane: Partial<PaneSession> & { sleeping?: unknown }): HerdrObservedPermissionMode | undefined {
        const asleep = this.sleep.permissionMode(paneId);
        if (asleep) return asleep;
        const agent = pane.agent;
        if (!supportsPermissionMode(agent)) return undefined;
        const coreMode = this.core && isCoreId(paneId) ? this.core.permissionMode(paneId) : undefined;
        let hint = this.panePermHints.get(paneId);
        let baseMode: HerdrObservedPermissionMode | undefined = coreMode ?? hint?.mode;
        if (!baseMode && agent === 'pi') {
            baseMode = readPiPermissionMode(paneId);
        }
        let remote: boolean | undefined;
        const isRemote = () => (remote ??= Boolean(this.remoteAddress(paneId)));
        if (!baseMode && agent === 'claude' && this.core && !isRemote()) {
            baseMode = this.core.claudeSettingsPerm(pane.foreground_cwd || pane.cwd || '');
        }
        if (!baseMode) baseMode = defaultPermissionModeForAgent(agent);

        if (agent === 'claude' && !pane.sleeping) {
            const s = pane.agent_session;
            const st = s?.kind === 'id' && s.value ? this.claudeTranscriptState(paneId, pane, isRemote()) : null;
            if (st) {
                const tr = this.readClaudeTranscriptPermissionMode(st.file);
                if (tr) {
                    if (hint) {
                        if (hint.minOffset < 0) {
                            hint = { ...hint, file: st.file, minOffset: tr.size };
                            this.panePermHints.set(paneId, hint);
                        }
                        if (hint.file === st.file) {
                            if (tr.mode && tr.lineStart >= hint.minOffset) return tr.mode;
                            return baseMode;
                        }
                        this.panePermHints.delete(paneId);
                    }
                    if (tr.mode) {
                        if (baseMode === 'ask') {
                            if (tr.mode === 'auto' || tr.mode === 'bypass') return tr.mode;
                        } else {
                            let base = this.claudePermBase.get(paneId);
                            if (!base || base.file !== st.file) {
                                base = { file: st.file, size: tr.size };
                                this.claudePermBase.set(paneId, base);
                            }
                            if (tr.lineStart >= base.size || tr.mode === 'bypass') return tr.mode;
                        }
                    }
                }
            }
        }
        return baseMode;
    }

    /** Decorated session id from the latest hub snapshot (covers opencode, grok, agy, etc.). */
    sessionInSnapshot(paneId: string): string | undefined {
        const panes = (this.hub.currentSnapshot() as { panes?: { pane_id: string; agent_session?: { value?: string } | null }[] } | null)?.panes;
        const found = panes?.find(p => p.pane_id === paneId);
        const val = found?.agent_session?.value;
        return typeof val === 'string' && val ? val : undefined;
    }

    clearPaneHealth(paneId: string): void {
        this.paneHealthCache.delete(paneId);
    }

    private isPaneSnoozed(paneId: string): boolean {
        const e = this.scheduledResumes.get(paneId);
        return Boolean(e && e.send_at > Date.now());
    }
    scheduledResumeOf(
        paneId: string
    ): { send_at: number; text: string; auto?: boolean; reason: 'usage_limit' | 'manual'; snoozed_at?: number; window_kind?: UsageLimitWindowKind } | null {
        const e = this.scheduledResumes.get(paneId);
        if (!e) return null;
        return {
            send_at: e.send_at,
            text: e.text,
            ...(e.auto ? { auto: true } : {}),
            reason: e.reason,
            ...(e.snoozed_at ? { snoozed_at: e.snoozed_at } : {}),
            ...(e.window_kind ? { window_kind: e.window_kind } : {}),
        };
    }

    private autoResumeEnabled(): boolean {
        try {
            return this.options.autoResumeOn?.() ?? true;
        } catch {
            return true;
        }
    }

    private pruneResumeState(now: number): boolean {
        const cutoff = now - 35 * 24 * 3_600_000;
        let pruned = false;
        for (const [k, v] of this.dismissedResumeIncidents) {
            if (!v.key || v.at <= 0 || v.at <= cutoff) {
                this.dismissedResumeIncidents.delete(k);
                pruned = true;
            }
        }
        for (const [k, v] of this.firedResumeIncidents) {
            if (!v.key || v.at <= 0 || v.at <= cutoff) {
                this.firedResumeIncidents.delete(k);
                pruned = true;
            }
        }
        for (const [k, v] of this.autoResumeRuns) {
            if (v.count <= 0 || v.at <= 0 || v.at <= cutoff) {
                this.autoResumeRuns.delete(k);
                pruned = true;
            }
        }
        return pruned;
    }

    private saveScheduledResumes(): void {
        if (!this.scheduledResumesFile) return;
        this.pruneResumeState(Date.now());
        const items = [...this.scheduledResumes.entries()].map(([pane_id, e]) => ({
            pane_id,
            send_at: e.send_at,
            text: e.text,
            auto: e.auto,
            reason: e.reason,
            incident_key: e.incident_key,
            snoozed_at: e.snoozed_at,
            ...(e.window_kind ? { window_kind: e.window_kind } : {}),
        }));
        const doc: Record<string, unknown> = { items };
        if (this.dismissedResumeIncidents.size) doc.dismissed = Object.fromEntries(this.dismissedResumeIncidents);
        if (this.firedResumeIncidents.size) doc.fired = Object.fromEntries(this.firedResumeIncidents);
        if (this.autoResumeRuns.size) doc.auto_runs = Object.fromEntries(this.autoResumeRuns);
        try {
            fs.mkdirSync(path.dirname(this.scheduledResumesFile), { recursive: true });
            const tmp = `${this.scheduledResumesFile}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(doc), 'utf8');
            fs.renameSync(tmp, this.scheduledResumesFile);
        } catch {
            /* persistence is best-effort */
        }
    }

    private loadScheduledResumes(): void {
        if (!this.scheduledResumesFile || !fs.existsSync(this.scheduledResumesFile)) return;
        try {
            const raw = JSON.parse(fs.readFileSync(this.scheduledResumesFile, 'utf8')) as {
                items?: Array<{
                    pane_id?: string;
                    send_at?: number;
                    text?: string;
                    auto?: boolean;
                    reason?: string;
                    incident_key?: string;
                    snoozed_at?: number;
                    window_kind?: UsageLimitWindowKind;
                }>;
                dismissed?: Record<string, { key?: string; at?: number }>;
                fired?: Record<string, { key?: string; at?: number }>;
                auto_runs?: Record<string, { count?: number; at?: number }>;
            };
            const now = Date.now();
            const staleGraceMs = 12 * 3_600_000;
            const cutoff = now - 35 * 24 * 3_600_000;
            let dirty = false;
            for (const it of raw.items ?? []) {
                if (!it.pane_id || typeof it.send_at !== 'number' || it.send_at <= 0) continue;
                if (it.send_at <= now - staleGraceMs) {
                    dirty = true;
                    continue;
                }
                const reason: 'usage_limit' | 'manual' = it.reason === 'manual' ? 'manual' : 'usage_limit';
                const text = typeof it.text === 'string' ? it.text : reason === 'manual' ? '' : 'Continue';
                const delay = Math.min(Math.max(it.send_at - now, 5_000), 0x7fffffff);
                this.armScheduledResumeEntry(
                    it.pane_id,
                    {
                        send_at: it.send_at,
                        text,
                        auto: !!it.auto,
                        reason,
                        incident_key: typeof it.incident_key === 'string' ? it.incident_key : '',
                        snoozed_at: typeof it.snoozed_at === 'number' ? it.snoozed_at : now,
                        ...(it.window_kind ? { window_kind: it.window_kind } : {}),
                    },
                    delay
                );
            }
            for (const [k, v] of Object.entries(raw.dismissed ?? {})) {
                if (!k || typeof v?.key !== 'string' || !v.key || typeof v.at !== 'number' || v.at <= cutoff) {
                    dirty = true;
                    continue;
                }
                this.dismissedResumeIncidents.set(k, { key: v.key, at: v.at });
            }
            for (const [k, v] of Object.entries(raw.fired ?? {})) {
                if (!k || typeof v?.key !== 'string' || !v.key || typeof v.at !== 'number' || v.at <= cutoff) {
                    dirty = true;
                    continue;
                }
                this.firedResumeIncidents.set(k, { key: v.key, at: v.at });
            }
            for (const [k, v] of Object.entries(raw.auto_runs ?? {})) {
                if (!k || typeof v?.count !== 'number' || v.count <= 0 || typeof v.at !== 'number' || v.at <= cutoff) {
                    dirty = true;
                    continue;
                }
                this.autoResumeRuns.set(k, { count: v.count, at: v.at });
            }
            if (dirty) this.saveScheduledResumes();
        } catch {
            /* ignore corrupt resume file */
        }
    }

    private armScheduledResumeEntry(
        paneId: string,
        data: {
            send_at: number;
            text: string;
            auto: boolean;
            reason: 'usage_limit' | 'manual';
            incident_key: string;
            snoozed_at: number;
            window_kind?: UsageLimitWindowKind;
        },
        delayMs: number
    ): void {
        const prev = this.scheduledResumes.get(paneId);
        if (prev) clearTimeout(prev.timer);
        const clamped = Math.min(Math.max(delayMs, 1_000), 0x7fffffff);
        const entry = {
            ...data,
            timer: setTimeout(() => {
                this.fireScheduledResume(paneId, entry);
            }, clamped),
        };
        entry.timer.unref?.();
        this.scheduledResumes.set(paneId, entry);
    }

    private fireScheduledResume(
        paneId: string,
        entry: {
            send_at: number;
            text: string;
            auto: boolean;
            reason: 'usage_limit' | 'manual';
            incident_key: string;
            snoozed_at: number;
            window_kind?: UsageLimitWindowKind;
            timer: NodeJS.Timeout;
        }
    ): void {
        const cur = this.scheduledResumes.get(paneId);
        if (!cur || cur !== entry) return;
        const now = Date.now();
        const remaining = entry.send_at - now;
        if (remaining > 1_000) {
            this.armScheduledResumeEntry(
                paneId,
                {
                    send_at: entry.send_at,
                    text: entry.text,
                    auto: entry.auto,
                    reason: entry.reason,
                    incident_key: entry.incident_key,
                    snoozed_at: entry.snoozed_at,
                    ...(entry.window_kind ? { window_kind: entry.window_kind } : {}),
                },
                Math.min(remaining, 0x7fffffff)
            );
            return;
        }
        this.scheduledResumes.delete(paneId);
        if (entry.incident_key) this.firedResumeIncidents.set(paneId, { key: entry.incident_key, at: now });
        if (entry.auto) {
            const prev = this.autoResumeRuns.get(paneId);
            const count = prev && now - prev.at < 35 * 24 * 3_600_000 ? prev.count : 0;
            this.autoResumeRuns.set(paneId, { count: count + 1, at: now });
        }
        this.saveScheduledResumes();
        this.clearPaneHealth(paneId);
        this.hub.redecorate();
        if (entry.reason === 'manual' && !entry.text) return;
        const pane = this.paneSession(paneId) as (PaneSession & { agent_status?: string }) | null;
        if (pane?.agent_status === 'working') return;
        if (entry.text) {
            void this.call('agent.prompt', { target: paneId, text: entry.text }, 15_000).catch(err => {
                console.warn(`[herdr] scheduled resume ${paneId} failed:`, err instanceof Error ? err.message : String(err));
            });
        }
    }

    scheduleResume(
        paneId: string,
        sendAt: number,
        text = 'Continue',
        opts?: { auto?: boolean; reason?: 'usage_limit' | 'manual'; incidentKey?: string; windowKind?: UsageLimitWindowKind }
    ): { send_at: number; text: string; auto?: boolean; reason: 'usage_limit' | 'manual'; snoozed_at?: number; window_kind?: UsageLimitWindowKind } {
        const reason: 'usage_limit' | 'manual' = opts?.reason === 'manual' ? 'manual' : 'usage_limit';
        const effectiveText = reason === 'manual' ? text : text || 'Continue';
        const now = Date.now();
        const target = Math.max(sendAt, now + 1_000);
        const delay = Math.min(target - now, 0x7fffffff);
        if (!opts?.auto) {
            this.dismissedResumeIncidents.delete(paneId);
            this.firedResumeIncidents.delete(paneId);
            this.autoResumeRuns.delete(paneId);
        }
        this.armScheduledResumeEntry(
            paneId,
            {
                send_at: target,
                text: effectiveText,
                auto: !!opts?.auto,
                reason,
                incident_key: opts?.incidentKey ?? '',
                snoozed_at: now,
                ...(opts?.windowKind ? { window_kind: opts.windowKind } : {}),
            },
            delay
        );
        this.saveScheduledResumes();
        this.hub.redecorate();
        return this.scheduledResumeOf(paneId)!;
    }

    observeUsageLimit(
        paneId: string,
        info: UsageLimitInfo | null | undefined
    ): { send_at: number; text: string; auto?: boolean; reason: 'usage_limit' | 'manual'; snoozed_at?: number; window_kind?: UsageLimitWindowKind } | null {
        if (!paneId || !info) return null;
        if (!this.autoResumeEnabled() || isBillingQuotaWithoutReset(info)) return this.scheduledResumeOf(paneId);
        const existing = this.scheduledResumeOf(paneId);
        if (existing) return existing;
        const now = Date.now();
        const stateTtlMs = 35 * 24 * 3_600_000;
        const incKey = usageLimitIncidentKey(info);
        if (incKey) {
            const dis = this.dismissedResumeIncidents.get(paneId);
            if (dis && dis.key === incKey && now - dis.at < stateTtlMs) return null;
            const fir = this.firedResumeIncidents.get(paneId);
            if (fir && fir.key === incKey && now - fir.at < stateTtlMs) return null;
        }
        const marginMs = 30_000;
        const expiredGraceMs = 60_000;
        const maxWaitMs = 35 * 24 * 3_600_000;
        let sendAt: number;
        if (info.reset_at && info.reset_at > now && info.reset_at - now <= maxWaitMs) {
            sendAt = info.reset_at + marginMs;
        } else if (info.reset_at && info.reset_at > 0 && info.reset_at <= now - expiredGraceMs) {
            return null;
        } else if (info.reset_at && info.reset_at > now - expiredGraceMs && info.reset_at <= now) {
            sendAt = now + marginMs;
        } else {
            const ar = this.autoResumeRuns.get(paneId);
            const runs = ar && now - ar.at < stateTtlMs ? ar.count : 0;
            if (runs >= 3) return null;
            const backoffs = resumeBackoffSchedule(info.window_kind);
            sendAt = now + backoffs[Math.min(runs, backoffs.length - 1)];
        }
        const delay = Math.min(Math.max(sendAt - now, 1_000), 0x7fffffff);
        this.armScheduledResumeEntry(
            paneId,
            {
                send_at: sendAt,
                text: 'Continue',
                auto: true,
                reason: 'usage_limit',
                incident_key: incKey,
                snoozed_at: now,
                ...(info.window_kind ? { window_kind: info.window_kind } : {}),
            },
            delay
        );
        this.saveScheduledResumes();
        console.log(`[herdr] auto-snoozed ${paneId} until ${new Date(sendAt).toISOString()} (incident=${incKey})`);
        return this.scheduledResumeOf(paneId);
    }

    cancelScheduledResume(paneId: string): boolean {
        const prev = this.scheduledResumes.get(paneId);
        if (!prev) return false;
        clearTimeout(prev.timer);
        if (prev.incident_key) this.dismissedResumeIncidents.set(paneId, { key: prev.incident_key, at: Date.now() });
        this.firedResumeIncidents.delete(paneId);
        this.autoResumeRuns.delete(paneId);
        this.scheduledResumes.delete(paneId);
        this.saveScheduledResumes();
        this.hub.redecorate();
        return true;
    }

    cancelScheduledResumeBecauseWorking(paneId: string): boolean {
        const now = Date.now();
        const prev = this.scheduledResumes.get(paneId);
        const lastFireAt = Math.max(this.firedResumeIncidents.get(paneId)?.at ?? 0, this.autoResumeRuns.get(paneId)?.at ?? 0);
        const rapidBounce = lastFireAt > 0 && now >= lastFireAt && now - lastFireAt < 60_000;
        let changed = !!prev;
        if (!rapidBounce) {
            changed = this.dismissedResumeIncidents.delete(paneId) || changed;
            changed = this.firedResumeIncidents.delete(paneId) || changed;
            changed = this.autoResumeRuns.delete(paneId) || changed;
        }
        if (prev) {
            clearTimeout(prev.timer);
            this.scheduledResumes.delete(paneId);
        }
        if (changed) this.saveScheduledResumes();
        if (prev) this.hub.redecorate();
        return !!prev;
    }

    async resumeNow(paneId: string, text?: string, sendPrompt = true): Promise<{ hadSchedule: boolean }> {
        const prev = this.scheduledResumes.get(paneId);
        const hadSchedule = !!prev;
        let changed = hadSchedule;
        if (prev) {
            clearTimeout(prev.timer);
            if (prev.incident_key) this.dismissedResumeIncidents.set(paneId, { key: prev.incident_key, at: Date.now() });
            this.scheduledResumes.delete(paneId);
        }
        changed = this.firedResumeIncidents.delete(paneId) || changed;
        changed = this.autoResumeRuns.delete(paneId) || changed;
        if (changed) this.saveScheduledResumes();
        this.clearPaneHealth(paneId);
        this.hub.redecorate();
        if (!sendPrompt) return { hadSchedule };
        const prompt = (text && text.trim()) || prev?.text || 'Continue';
        await this.call('agent.prompt', { target: paneId, text: prompt }, 15_000);
        return { hadSchedule };
    }

    private paneHealthOf(
        id: string,
        pane: Record<string, unknown> & { agent?: string | null }
    ): { limit: UsageLimitInfo | null; disc: DisconnectedInfo | null; bareShell: boolean } {
        const status = typeof pane.agent_status === 'string' ? pane.agent_status : '';
        if (status === 'working' || pane.sleeping === true) {
            const prev = this.paneHealthCache.get(id);
            if (prev && (prev.limit || prev.disc || prev.trLimit || prev.bareShell)) {
                prev.limit = null;
                prev.disc = null;
                prev.trLimit = null;
                prev.bareShell = false;
            }
            return { limit: null, disc: null, bareShell: false };
        }
        const agent = typeof pane.agent === 'string' ? pane.agent : '';
        const sessObj = pane.agent_session && typeof pane.agent_session === 'object' ? (pane.agent_session as Record<string, unknown>) : null;
        const sessVal = typeof sessObj?.value === 'string' ? sessObj.value : '';
        const title = typeof pane.terminal_title_stripped === 'string' ? pane.terminal_title_stripped : '';
        const sig = `${agent}|${status}|${sessVal}|${title}`;
        const now = Date.now();

        let entry = this.paneHealthCache.get(id);
        if (!entry) {
            entry = { at: 0, sig: '', limit: null, disc: null };
            this.paneHealthCache.set(id, entry);
        }

        let trLimit: UsageLimitInfo | null = null;
        if ((agent === 'claude' || agent === 'codex' || agent === 'pi' || agent === 'omp') && !this.remoteAddress(id)) {
            const found = this.transcriptFor(id);
            const file = 'transcript' in found ? found.transcript.path : '';
            if (file) {
                try {
                    const st = fs.statSync(file);
                    if (entry.trFile === file && entry.trMtime === st.mtimeMs && entry.trSize === st.size) {
                        trLimit = entry.trLimit ?? null;
                    } else {
                        const lines = tailLines(file, 64 * 1024);
                        trLimit = transcriptUsageLimit(agent, lines, now);
                        entry.trFile = file;
                        entry.trMtime = st.mtimeMs;
                        entry.trSize = st.size;
                        entry.trLimit = trLimit;
                    }
                } catch {
                    /* transcript vanished or unreadable */
                }
            }
        }

        if (entry.sig !== sig || now - entry.at >= 4_000) {
            entry.at = now;
            entry.sig = sig;
            this.call('pane.read', { pane_id: id, source: 'visible', format: 'text' }, 3_000)
                .then(r => {
                    const readObj = r && typeof r === 'object' && 'read' in r ? (r as { read?: { text?: unknown } }).read : undefined;
                    const text = typeof readObj?.text === 'string' ? readObj.text : '';
                    const disc = parseScreenDisconnected(text);
                    const lim = !disc && agent ? parseScreenUsageLimit(text, Date.now()) : null;
                    const bareShell = !disc && !lim && isBareShellScreen(text);
                    const codexNew = agent === 'codex' && sessVal !== '' && !disc && codexScreenShowsNewSession(text);
                    const cur = this.paneHealthCache.get(id);
                    if (!cur) return;
                    let notifyCodexNew = false;
                    if (codexNew) {
                        if (cur.codexLeftSess !== sessVal) {
                            cur.codexLeftSess = sessVal;
                            notifyCodexNew = true;
                        }
                    } else {
                        cur.codexLeftSess = '';
                    }
                    if (!sameUsageLimit(cur.limit, lim) || !sameDisconnected(cur.disc, disc) || Boolean(cur.bareShell) !== bareShell) {
                        cur.limit = lim;
                        cur.disc = disc;
                        cur.bareShell = bareShell;
                        this.hub.redecorate();
                    }
                    if (notifyCodexNew) {
                        if (isCoreId(id) && this.core) {
                            this.core.clearCodexSession(fromCoreId(id), sessVal);
                        } else {
                            this.codexSessions.noteLeft(id, sessVal);
                        }
                        this.hub.kick();
                    }
                })
                .catch(() => {});
        }

        if (entry.disc) return { limit: null, disc: entry.disc, bareShell: false };
        return { limit: trLimit ?? entry.limit, disc: null, bareShell: Boolean(entry.bareShell) };
    }

    /** What blocked agy panes' screens last said: whether they end in agy's input box. */
    private readonly agyScreens = new Map<string, { at: number; box: boolean }>();

    /**
     * Whether an agy herdr calls blocked shows its input box at the bottom
     * of its screen, so no approval or question is up: one takes the input
     * box's place (inputBoxShows). herdr reads agy's screen with rules of its
     * own, and a finished answer that ends in "1. … 2. …" reads as a choice
     * to it. The screen is read in the background, at most every 2 s; a
     * change sends the snapshot again.
     */
    private agyBoxOnScreen(id: string, p: PaneSession & { agent_status?: string | null }): boolean {
        if (isCoreId(id) || p.agent !== 'agy' || p.agent_status !== 'blocked') {
            this.agyScreens.delete(id);
            return false;
        }
        const now = Date.now();
        const seen = this.agyScreens.get(id);
        if (!seen || seen.at <= now - 2_000) {
            this.agyScreens.set(id, { at: now, box: seen?.box ?? false });
            this.call('pane.read', { pane_id: id, source: 'visible', format: 'text' }, 3_000)
                .then(r => {
                    const box = inputBoxShows((r as { read?: { text?: string } }).read?.text ?? '');
                    const e = this.agyScreens.get(id);
                    if (!e) return;
                    // herdr sends nothing new while agy stays blocked, so look again until it isn't.
                    setTimeout(() => this.hub.redecorate(), 2_000).unref?.();
                    if (e.box === box) return;
                    e.box = box;
                    this.hub.redecorate();
                })
                .catch(() => {});
        }
        return seen?.box ?? false;
    }

    /** The session file each local pi or omp pane's agent holds open (heldPiSession). */
    private readonly heldPi = new Map<string, { id: string; file: string }>();
    private heldPiAt = 0;
    private heldPiBusy = false;

    /**
     * Looks, at most every 10 s, at which session file each local pi and
     * omp pane's agent holds open, and sends the snapshot again when one
     * differs from what was known.
     */
    private async checkHeldPi(snapshot: unknown): Promise<void> {
        if (process.platform === 'win32' || this.heldPiBusy || Date.now() - this.heldPiAt < 10_000) return;
        this.heldPiBusy = true;
        this.heldPiAt = Date.now();
        try {
            const panes = ((snapshot as { panes?: PaneSession[] } | null)?.panes ?? []).filter(p => isPiAgent(p.agent) && !this.remoteAddress(p.pane_id));
            const pids = new Map<string, number[]>();
            for (const p of panes) {
                const info = (await this.callDirect('pane.process_info', { pane_id: p.pane_id }, 2_000).catch(() => null)) as {
                    process_info?: { foreground_processes?: { pid?: unknown }[] };
                } | null;
                const fg = (info?.process_info?.foreground_processes ?? []).map(f => Number(f.pid)).filter(n => Number.isInteger(n) && n > 0);
                if (fg.length) pids.set(p.pane_id, fg);
            }
            const all = [...new Set([...pids.values()].flat())];
            const open = all.length ? await openFilesOf(all) : new Map<number, string[]>();
            let changed = false;
            const seen = new Set<string>();
            for (const [paneId, fg] of pids) {
                const termId = isCoreId(paneId) ? fromCoreId(paneId) : paneId;
                let found: { id: string; file: string } | null = null;
                for (const pid of fg) {
                    const ext = readPiPidSession(pid, { terminalId: termId });
                    if (ext) {
                        found = { id: ext.sessionId, file: ext.sessionFile ?? '' };
                        break;
                    }
                }
                found ??= heldPiSession(fg.flatMap(pid => open.get(pid) ?? []));
                if (!found) continue;
                seen.add(paneId);
                if (this.heldPi.get(paneId)?.id !== found.id) {
                    this.heldPi.set(paneId, found);
                    changed = true;
                }
            }
            for (const id of [...this.heldPi.keys()]) {
                if (!seen.has(id)) {
                    this.heldPi.delete(id);
                    changed = true;
                }
            }
            if (changed) this.hub.redecorate();
        } finally {
            this.heldPiBusy = false;
        }
    }

    /** omp and pi panes' goal mode as their transcripts last said, for piGoalGoesOn. */
    private readonly piGoals = new Map<string, { session: string; file: string | null; at: number; mtime: number; goal: boolean; again?: boolean }>();

    /**
     * Whether an omp or pi pane herdr calls idle or done is only between two
     * rounds of a goal that goes on (keep-going piGoalBetweenRounds): omp
     * starts the next round by itself, so the chat stays at work, and no
     * "Finished" goes out for each round (X: @Orz_C). While it is, the
     * snapshot is looked at again once the gap is over, so a goal omp
     * stopped going on with shows done then.
     */
    private piGoalGoesOn(id: string, p: PaneSession & { agent_status?: string | null }): boolean {
        const s = p.agent_session;
        if (this.remoteAddress(id) || !isPiAgent(p.agent) || !s?.value || !s.kind || (p.agent_status !== 'idle' && p.agent_status !== 'done')) {
            this.piGoals.delete(id);
            return false;
        }
        const now = Date.now();
        let e = this.piGoals.get(id);
        if (!e || e.session !== s.value || (!e.file && now - e.at > 30_000)) {
            e = { session: s.value, file: findPiTranscript(s.kind, s.value), at: now, mtime: 0, goal: false };
            this.piGoals.set(id, e);
        }
        if (!e.file) return false;
        let st: fs.Stats;
        try {
            st = fs.statSync(e.file);
        } catch {
            e.file = null;
            return false;
        }
        if (st.mtimeMs !== e.mtime) {
            e.mtime = st.mtimeMs;
            try {
                e.goal = this.ongoing.of('pi', e.file, s.value, now) === 'goal';
            } catch {
                e.goal = false;
            }
        }
        const on = piGoalBetweenRounds(e.goal, e.mtime, now);
        if (on && !e.again) {
            e.again = true;
            const entry = e;
            setTimeout(
                () => {
                    entry.again = false;
                    this.hub.redecorate();
                },
                Math.max(1_000, e.mtime + PI_GOAL_GAP_MS - now + 250)
            ).unref?.();
        }
        return on;
    }

    /** pi and omp panes' transcripts as last read, for piRunsByTranscript. */
    private readonly piTurns = new Map<string, { session: string; file: string | null; at: number; mtime: number; size: number; turn: Turn | null; again?: boolean }>();

    /**
     * Whether a pi or omp pane herdr calls idle or done is in the middle of
     * a turn by its transcript (core-status piTurnRuns). While it is, the
     * snapshot is looked at again every few seconds, so the end shows.
     */
    private piRunsByTranscript(id: string, p: PaneSession & { agent_status?: string | null }): boolean {
        const s = p.agent_session;
        if (isCoreId(id) || this.remoteAddress(id) || !isPiAgent(p.agent) || !s?.value || !s.kind || (p.agent_status && p.agent_status !== 'idle' && p.agent_status !== 'done')) {
            this.piTurns.delete(id);
            return false;
        }
        const now = Date.now();
        let e = this.piTurns.get(id);
        if (!e || e.session !== s.value || (!e.file && now - e.at > 30_000)) {
            e = { session: s.value, file: findPiTranscript(s.kind, s.value), at: now, mtime: 0, size: -1, turn: null };
            this.piTurns.set(id, e);
        }
        if (!e.file) return false;
        let st: fs.Stats;
        try {
            st = fs.statSync(e.file);
        } catch {
            e.file = null;
            return false;
        }
        if (st.mtimeMs !== e.mtime || st.size !== e.size) {
            e.mtime = st.mtimeMs;
            e.size = st.size;
            e.turn = piTurn(tailLines(e.file));
        }
        const runs = piTurnRuns(e.turn, e.mtime, now);
        if (runs && !e.again) {
            e.again = true;
            const entry = e;
            setTimeout(() => {
                entry.again = false;
                this.hub.redecorate();
            }, 3_000).unref?.();
        }
        return runs;
    }

    /**
     * Whether a Claude Code pane waits on an AskUserQuestion still unanswered
     * in its transcript. herdr calls such a turn done (the question is a
     * tool call, not a permission prompt it knows), so the phone never
     * showed it; a pane herdr calls blocked may be asking too, not
     * waiting for leave. herdr-core panes are corrected in HerdrCoreSource.
     */
    private asksPerson(p: PaneSession & { agent_status?: string | null }): boolean {
        if (isCoreId(p.pane_id) || p.agent !== 'claude') return false;
        const s = p.agent_session;
        if (s?.kind !== 'id' || !s.value) return false;
        const now = Date.now();
        let known = this.claudeFiles.get(s.value);
        if (!known || (!known.file && now - known.at > 30_000) || (known.file && !fs.existsSync(known.file))) {
            const cwd = p.foreground_cwd || p.cwd || undefined;
            known = { file: findClaudeTranscript(s.value, cwd) ?? findClaudeTranscript(s.value, cwd, undefined, this.claudeConfigDirsNow()), at: now };
            this.claudeFiles.set(s.value, known);
        }
        if (!known.file) return false;
        let mtime: number;
        try {
            mtime = fs.statSync(known.file).mtimeMs;
        } catch {
            return false;
        }
        const seen = this.claudeTurns.get(known.file);
        if (seen?.mtime === mtime) return seen.asks;
        const asks = claudeTurn(tailLines(known.file))?.asks === true;
        this.claudeTurns.set(known.file, { mtime, asks });
        return asks;
    }

    /** agy transcripts as last read, by pane, for agyTurnOf. */
    private readonly agyTurns = new Map<string, { session: string; file: string | null; at: number; mtime: number; size: number; turn: Turn | null }>();

    /** pi/omp transcript paths cached by pane for sessionTitle. */
    private readonly piTitleFiles = new Map<string, { session: string; file: string | null; at: number }>();

    /**
     * The session's own title from its agent's metadata on disk — agy's
     * conversation_summaries.db / metadata cache, or pi/omp's .jsonl session
     * title — null when unknown or remote (X: @Orz_C).
     */
    private sessionTitle(id: string, p: PaneSession, session: string | undefined): string | null {
        if (p.agent !== 'agy' && p.agent !== 'grok' && !isPiAgent(p.agent)) return null;
        if (this.remoteAddress(id)) return null;
        if (p.agent === 'agy') {
            if (!session) return null;
            return agySessionTitle(session);
        }
        if (p.agent === 'grok') {
            if (!session) return null;
            return grokSessionTitle(session);
        }
        if (!isPiAgent(p.agent)) return null;
        const s = p.agent_session;
        if (!s?.value || !s.kind) return null;
        const now = Date.now();
        let e = this.piTitleFiles.get(id);
        if (!e || e.session !== s.value || (!e.file && now - e.at > 2_000)) {
            e = { session: s.value, file: findPiTranscript(s.kind, s.value), at: now };
            this.piTitleFiles.set(id, e);
        }
        if (!e.file) return null;
        const title = piSessionTitle(e.file);
        if (!title && !fs.existsSync(e.file)) e.file = null;
        return title;
    }

    /**
     * What an agy pane on this computer's transcript says (agyTurn): a
     * question of its own it waits on, or work on its next step that no
     * screen asks anything in. The transcript is read again only when it
     * changes; the hub's poll looks every 2 s.
     */
    private agyTurnOf(id: string, p: PaneSession, session: string | undefined): { asks: boolean; busy: boolean; pending: boolean } {
        const none = { asks: false, busy: false, pending: false };
        if (p.agent !== 'agy' || !session || this.remoteAddress(id)) {
            this.agyTurns.delete(id);
            return none;
        }
        const now = Date.now();
        let e = this.agyTurns.get(id);
        // A conversation's transcript appears with its first step.
        if (!e || e.session !== session || (!e.file && now - e.at > 5_000)) {
            e = { session, file: findAgyTranscript(session), at: now, mtime: 0, size: -1, turn: null };
            this.agyTurns.set(id, e);
        }
        if (!e.file) return none;
        let st: fs.Stats;
        try {
            st = fs.statSync(e.file);
        } catch {
            e.file = null;
            return none;
        }
        if (st.mtimeMs !== e.mtime || st.size !== e.size) {
            e.mtime = st.mtimeMs;
            e.size = st.size;
            e.turn = agyTurn(tailLines(e.file));
        }
        // A call of its waiting (an approval, a question) is on screen until answered.
        return { asks: e.turn?.asks === true, busy: transcriptBusy(e.turn, e.mtime, now), pending: e.turn?.toolPending === true && now - e.mtime < 10 * 60_000 };
    }

    /** Cached subagent transcript checks per pane, for subagentsRunning. */
    private readonly subagentChecks = new Map<
        string,
        { agent: string; session: string; file: string | null; at: number; mtime: number; size: number; pending: PendingSubagent[]; checkedAt: number; active: boolean; again?: boolean }
    >();

    /**
     * Whether an idle/done local agent pane still has active background
     * subagents or teammates working in its session transcript.
     */
    private subagentsRunning(id: string, p: PaneSession & { agent_status?: string | null; sleeping?: boolean }, session: string | undefined): boolean {
        const agent = p.agent ?? '';
        if (this.remoteAddress(id) || p.sleeping) {
            this.subagentChecks.delete(id);
            return false;
        }
        if (agent !== 'claude' && agent !== 'codex' && agent !== 'pi' && agent !== 'omp' && agent !== 'agy') {
            this.subagentChecks.delete(id);
            return false;
        }
        if (!session) {
            this.subagentChecks.delete(id);
            return false;
        }
        const kind = p.agent_session?.kind ?? '';
        if (isPiAgent(agent) && !kind) {
            this.subagentChecks.delete(id);
            return false;
        }
        const now = Date.now();
        const retryMs = agent === 'agy' ? 5_000 : 30_000;
        let e = this.subagentChecks.get(id);
        const findFile = (): string | null => {
            if (agent === 'claude') {
                const known = this.claudeFiles.get(session);
                if (known && ((known.file && fs.existsSync(known.file)) || (!known.file && now - known.at <= 30_000))) {
                    return known.file;
                }
                const cwd = p.foreground_cwd || p.cwd || undefined;
                const file = findClaudeTranscript(session, cwd) ?? findClaudeTranscript(session, cwd, undefined, this.claudeConfigDirsNow());
                this.claudeFiles.set(session, { file, at: now });
                return file;
            }
            if (agent === 'codex') {
                return findCodexTranscript(session);
            }
            if (isPiAgent(agent)) {
                return findPiTranscript(kind, session);
            }
            if (agent === 'agy') {
                const at = this.agyTurns.get(id);
                if (at && at.session === session && at.file && fs.existsSync(at.file)) return at.file;
                return findAgyTranscript(session);
            }
            return null;
        };
        if (!e || e.agent !== agent || e.session !== session || (!e.file && now - e.at > retryMs)) {
            e = { agent, session, file: findFile(), at: now, mtime: 0, size: -1, pending: [], checkedAt: 0, active: false };
            this.subagentChecks.set(id, e);
        }
        if (!e.file) return false;
        let st: fs.Stats;
        try {
            st = fs.statSync(e.file);
        } catch {
            e.file = null;
            e.pending = [];
            e.active = false;
            return false;
        }
        const fileChanged = st.mtimeMs !== e.mtime || st.size !== e.size;
        if (fileChanged) {
            e.mtime = st.mtimeMs;
            e.size = st.size;
            e.pending = parsePendingSubagents(agent, tailLines(e.file), st.mtimeMs);
        }
        if (e.pending.length === 0) {
            e.active = false;
            return false;
        }
        if (fileChanged || now - e.checkedAt >= 2_000) {
            e.checkedAt = now;
            e.active = hasLivePendingSubagents(agent, e.file, e.pending, now, {
                agyDirs: () => agyDataDirs(),
                codexHomes: () => codexHomes(),
                isSubagentTranscriptDone: (subAgent, subFile) => {
                    const turn = subAgent === 'agy' ? agyTurn(tailLines(subFile)) : codexTurn(tailLines(subFile));
                    return turn?.state === 'done';
                },
            });
        }
        if (e.active && !e.again) {
            e.again = true;
            const entry = e;
            setTimeout(() => {
                entry.again = false;
                this.hub.redecorate();
            }, 3_000).unref?.();
        }
        return e.active;
    }

    /** The agent session a pane is in, as the snapshot says: no file lookups. */
    sessionOf(paneId: string): string | null {
        return this.paneSession(paneId)?.agent_session?.value ?? null;
    }

    /** Whether the snapshot has the pane at all, with or without a session. */
    hasPane(paneId: string): boolean {
        return !!this.paneSession(paneId);
    }

    /** Whether a Codex pane explicitly left `sessionId` (e.g. via `/new` or `/clear`). */
    codexLeftSession(paneId: string, sessionId: string): boolean {
        if (!paneId) return false;
        if (isCoreId(paneId) && this.core) {
            return this.core.codexLeftSession(fromCoreId(paneId), sessionId);
        }
        return this.codexSessions.leftSession(paneId, sessionId);
    }

    /** The folder a pane's agent works in, as herdr reports it. */
    cwdOf(paneId: string): string | null {
        return this.paneSession(paneId)?.cwd || null;
    }

    /** The herdr-core machine a pane is on (`hc machine ls`), when it isn't this one. */
    paneMachine(paneId: string): string | null {
        const address = this.remoteAddress(paneId);
        return address ? machineOf(address) : null;
    }

    /** One of herdr-core's own calls, for its file primitives (`file.write`, `file.read`). */
    coreCall(method: string, params: Record<string, unknown>, timeoutMs = 10_000): Promise<unknown> {
        if (!this.core) return Promise.reject(new HerdrRpcError('herdr_unavailable', 'herdr-core is not running'));
        return this.core.client.call(method, params, timeoutMs);
    }

    /**
     * Every pane on this machine with its folder; another computer's panes
     * are left out. since and active are when its chat began and last moved
     * (ms), when known: GET /api/herdr/landed counts a shared folder's
     * uncommitted changes only on the chats that could have made them.
     */
    localPaneCwds(): { pane: string; cwd: string; since?: number; active?: number }[] {
        const snap = this.hub.currentSnapshot() as { panes?: PaneSession[] } | null;
        return (snap?.panes ?? [])
            .filter(p => p.cwd && !this.remoteAddress(p.pane_id))
            .map(p => {
                const since = this.sessionStart(p.pane_id);
                const active = this.lastActiveMinute(p.pane_id);
                return { pane: p.pane_id, cwd: p.cwd as string, ...(since ? { since } : {}), ...(active ? { active } : {}) };
            });
    }

    /**
     * When the chat in a pane began: its session file's birth, for the
     * agents whose file is their own (not a copy Alma made of it). Looked up
     * once a session.
     */
    private sessionStart(paneId: string): number | undefined {
        const s = this.paneSession(paneId)?.agent_session;
        const key = s?.value ? `${s.agent ?? ''}:${s.value}` : '';
        if (!key) return undefined;
        const hit = this.startedAt.get(paneId);
        if (hit && hit.key === key) return hit.at;
        let at: number | undefined;
        if (s?.agent === 'claude' || s?.agent === 'codex' || isPiAgent(s?.agent)) {
            const found = this.transcriptFor(paneId);
            if (!('error' in found)) {
                try {
                    const st = fs.statSync(found.transcript.path);
                    if (st.birthtimeMs > 0 && st.birthtimeMs <= st.mtimeMs) at = Math.floor(st.birthtimeMs);
                } catch {
                    // Gone since: no time.
                }
            }
        }
        this.startedAt.set(paneId, { key, at });
        return at;
    }

    /** The folders each workspace's logo is looked for in: its configured folder, else its panes'. */
    paneSpaces(): PaneSpace[] {
        const snap = this.hub.currentSnapshot() as {
            workspaces?: { workspace_id?: string; folder?: string | null; machine?: string | null; worktree?: { checkout_path?: string; repo_root?: string } | null }[];
            panes?: (PaneSession & { workspace_id?: string })[];
        } | null;
        const panes = snap?.panes ?? [];
        const configured = new Set<string>();
        const out: PaneSpace[] = [];
        for (const ws of snap?.workspaces ?? []) {
            if (!ws?.workspace_id) continue;
            const folder =
                (typeof ws.folder === 'string' && ws.folder) ||
                ws.worktree?.checkout_path ||
                ws.worktree?.repo_root ||
                '';
            if (!folder) continue;
            configured.add(ws.workspace_id);
            let machine: string | null = typeof ws.machine === 'string' && ws.machine ? ws.machine : null;
            if (!machine && !wslGuestFolder(folder)) {
                const p = panes.find(x => x.workspace_id === ws.workspace_id && typeof x.pane_id === 'string');
                const address = p?.pane_id ? this.remoteAddress(p.pane_id) : null;
                machine = address ? machineOf(address) : null;
            }
            out.push({ workspace: ws.workspace_id, cwd: folder, machine });
        }
        for (const p of panes) {
            if (!p.cwd || !p.workspace_id || configured.has(p.workspace_id)) continue;
            const address = this.remoteAddress(p.pane_id);
            out.push({ workspace: p.workspace_id, cwd: p.cwd, machine: address ? machineOf(address) : null });
        }
        return out;
    }

    /** cwdOf for a pane on this machine only. */
    localCwdOf(paneId: string): string | null {
        return this.remoteAddress(paneId) ? null : this.cwdOf(paneId);
    }

    /** Someone used the chat in a pane: typed into it, answered it, opened it. */
    used(paneId: unknown): void {
        if (typeof paneId === 'string' && paneId) this.lastUsed.set(paneId, Date.now());
    }

    /** Someone typed into a pane: what they quit there next is theirs (atTerminal). */
    typed(paneId: unknown): void {
        if (typeof paneId === 'string' && paneId) this.typedAt.set(paneId, Date.now());
    }

    /** A desktop's terminal view opened on a pane; call what it returns when it closes. */
    viewingTerminal(paneId: string): () => void {
        this.terminalViews.set(paneId, (this.terminalViews.get(paneId) ?? 0) + 1);
        let open = true;
        return () => {
            if (!open) return;
            open = false;
            // A quit typed just before the view closed still counts (typedAt).
            this.typed(paneId);
            const n = (this.terminalViews.get(paneId) ?? 1) - 1;
            if (n > 0) this.terminalViews.set(paneId, n);
            else this.terminalViews.delete(paneId);
        };
    }

    /**
     * Whether the person is at a pane's terminal: its terminal is open on a
     * desktop, or they typed into it in the last TYPED_QUIT_MS. An agent
     * that leaves such a pane was quit by them, and the shell stays a shell.
     */
    atTerminal(paneId: string, now = Date.now()): boolean {
        if (this.terminalViews.has(paneId)) return true;
        const at = this.typedAt.get(paneId);
        return at !== undefined && now - at <= TYPED_QUIT_MS;
    }

    /** A chat or screen stream opened on a pane; call what it returns when it closes. */
    viewing(paneId: string): () => void {
        this.used(paneId);
        this.viewers.set(paneId, (this.viewers.get(paneId) ?? 0) + 1);
        let open = true;
        return () => {
            if (!open) return;
            open = false;
            this.used(paneId);
            const n = (this.viewers.get(paneId) ?? 1) - 1;
            if (n > 0) this.viewers.set(paneId, n);
            else this.viewers.delete(paneId);
        };
    }

    /**
     * Holds a herdr-core pane at the size of a view showing it (a desktop's
     * terminal view), a parked one again if the pane had one; null for a pane of the old
     * herdr, whose own window sizes its panes.
     */
    holdSize(paneId: string, cols: number, rows: number): TakenHold | null {
        if (!this.core || !isCoreId(paneId)) return null;
        const parked = this.parkedHolds.take(paneId);
        if (parked) {
            const before = parked.size;
            parked.resize(cols, rows);
            return { hold: parked, before };
        }
        return { hold: this.core.client.hold(fromCoreId(paneId), { cols, rows }), before: null };
    }

    /** A view's hold once the view closed: the pane stays at its size (hold-park.ts). */
    parkHold(paneId: string, hold: HerdrCoreHold): void {
        this.parkedHolds.park(paneId, hold);
    }

    /**
     * A new snapshot: chats working, waiting on the person, in focus or in
     * view are in use now. A session open again (resumed by hand) leaves the
     * archive.
     */
    private noteUse(snapshot: unknown): void {
        const panes = (snapshot as { panes?: ArchivePane[] } | null)?.panes ?? [];
        const now = Date.now();
        const ids = new Set<string>();
        const open: { agent: string; session: string }[] = [];
        for (const p of panes) {
            ids.add(p.pane_id);
            if (p.agent_status === 'working' || p.agent_status === 'blocked' || p.focused || this.viewers.has(p.pane_id)) this.lastUsed.set(p.pane_id, now);
            // An agent started or resumed by hand (in Herdr, where no pane is
            // ever focused for Alma) is in use now, whatever its session
            // file's age: it isn't put back to sleep before a word is typed.
            const ran = p.agent ? `${p.agent}\n${p.agent_session?.value ?? ''}` : '';
            if (ran && this.agentSeenReady && this.agentSeen.get(p.pane_id) !== ran) this.lastUsed.set(p.pane_id, now);
            if (ran) this.agentSeen.set(p.pane_id, ran);
            else this.agentSeen.delete(p.pane_id);
            const agent = resumableAgentOf(p);
            if (agent && p.agent_session?.value && !this.closing.has(p.pane_id)) open.push({ agent, session: p.agent_session.value });
        }
        for (const id of this.lastUsed.keys()) if (!ids.has(id)) this.lastUsed.delete(id);
        if (panes.length) {
            for (const id of this.agentSeen.keys()) if (!ids.has(id)) this.agentSeen.delete(id);
            this.agentSeenReady = true;
        }
        for (const [id, at] of this.typedAt) if (!ids.has(id) || now - at > TYPED_QUIT_MS) this.typedAt.delete(id);
        if (panes.length) this.pruneSleep(ids);
        for (const id of this.writtenAt.keys()) if (!ids.has(id)) this.writtenAt.delete(id);
        for (const id of this.startedAt.keys()) if (!ids.has(id)) this.startedAt.delete(id);
        if (this.archive.forgetSessions(open)) this.archiveChanged();
    }

    /**
     * When the chat in a pane last moved, for the lists that sort and group
     * chats by time: its agent or its person wrote to its session file
     * (someone using it, before there is one). To the minute, so a working chat doesn't make every snapshot a
     * new one; the session file is looked up at most once a minute.
     */
    private lastActiveMinute(paneId: string): number | undefined {
        const now = Date.now();
        const key = this.paneSession(paneId)?.agent_session?.value ?? '';
        let w = this.writtenAt.get(paneId);
        if (!w || w.key !== key || now - w.checked > 60_000) {
            let at = 0;
            const found = this.transcriptFor(paneId);
            if (!('error' in found)) {
                try {
                    at = fs.statSync(found.transcript.path).mtimeMs;
                } catch {
                    // Gone since: no time from the file.
                }
            }
            w = { at, checked: now, key };
            this.writtenAt.set(paneId, w);
        }
        // The session file is the chat's last word; opening or focusing a
        // chat moves no time (Discord: Cerk). Use only stands in while
        // there is no file yet.
        const t = w.at > 0 ? w.at : (this.lastUsed.get(paneId) ?? 0);
        return t > 0 ? Math.floor(t / 60_000) * 60_000 : undefined;
    }

    /**
     * The chats on this machine whose words (the user's or the agent's)
     * hold every word of the query, the newest match of each. Recent
     * messages only: a session's last few hundred. Yields between chats,
     * since the first search reads every session file.
     */
    async searchChats(query: string, limit = 60): Promise<ChatContentHit[]> {
        const panes = ((this.hub.currentSnapshot() as { panes?: PaneSession[] } | null)?.panes ?? []).filter(p => p.agent && !this.remoteAddress(p.pane_id));
        const hits: ChatContentHit[] = [];
        const paths = new Set<string>();
        for (const p of panes) {
            const found = this.transcriptFor(p.pane_id);
            if ('error' in found) continue;
            let stat: fs.Stats;
            try {
                stat = fs.statSync(found.transcript.path);
            } catch {
                continue;
            }
            paths.add(found.transcript.path);
            const snippet = this.chatText.find(found.transcript.path, stat.mtimeMs, stat.size, () => found.transcript.readBefore(-1, 300).items, query);
            if (snippet) hits.push({ pane: p.pane_id, snippet });
            if (hits.length >= limit) break;
            await new Promise(resolve => setImmediate(resolve));
        }
        if (hits.length < limit) this.chatText.keep(paths);
        return hits;
    }

    /** Tells every client how many chats are archived. */
    archiveChanged(): void {
        this.pastCache = null;
        this.hub.notify({ type: 'archived', count: this.archivedCount() });
    }

    private pastCache: { at: number; chats: ArchivedChat[] } | null = null;
    /** Past sessions just opened again: off the list until their tab's snapshot holds them. */
    private reopenedPast = new Map<string, number>();

    notePastReopened(chat: ArchivedChat): void {
        this.reopenedPast.set(`${chat.agent}\n${chat.session}`, Date.now());
        this.pastCache = null;
    }

    /**
     * The sessions on disk for the workspaces' folders that no tab holds and
     * that aren't on the list (past-sessions.ts), cached for half a minute.
     * Only this computer's folders: a remote workspace's sessions are on its host.
     */
    pastChats(): ArchivedChat[] {
        const now = Date.now();
        if (this.pastCache && now - this.pastCache.at < 30_000) return this.pastCache.chats;
        let chats: ArchivedChat[] = [];
        try {
            const snap = this.hub.currentSnapshot();
            const skip = this.archive.knownSessions();
            for (const [key, at] of this.reopenedPast) {
                if (now - at > 120_000) this.reopenedPast.delete(key);
                else skip.add(key);
            }
            for (const p of (snap as { panes?: ArchivePane[] } | null)?.panes ?? []) {
                const agent = resumableAgentOf(p);
                if (agent && p.agent_session?.value) skip.add(`${agent}\n${p.agent_session.value}`);
            }
            const workspaces = listWorkspaces(snap)
                .filter(w => !!w.folder && path.isAbsolute(w.folder) && fs.existsSync(w.folder))
                .map(w => ({ workspace_id: w.workspace_id, workspace: w.label, folder: w.folder as string }));
            const dirs = this.claudeConfigDirsNow();
            chats = pastChats(
                workspaces,
                {
                    claude: f => claudePastSessions(dirs, f, now),
                    codex: fs_ => codexPastSessions(codexHomes(), fs_, now),
                    agy: fs_ => agyPastSessions(agyDataDirs(), fs_, now),
                },
                skip
            );
        } catch (err) {
            console.warn(`[herdr] past sessions: ${err instanceof Error ? err.message : err}`);
        }
        this.pastCache = { at: now, chats };
        return chats;
    }

    /** What the archived list holds: the archived chats and the past sessions. */
    archivedCount(): number {
        return this.archive.count() + this.pastChats().length;
    }

    /**
     * When a pane's chat was last used: this run's own record, or the last
     * write to its session file, whichever is later. Null when the session
     * file can't be found: then nobody could open it again either.
     */
    private lastActive(p: ArchivePane): number | null {
        const found = this.transcriptFor(p.pane_id);
        if ('error' in found) return null;
        try {
            const file = found.transcript.path;
            // A subagent may still write beside the session after the main turn ended.
            return Math.max(this.lastUsed.get(p.pane_id) ?? 0, fs.statSync(file).mtimeMs, sideFolderMtime(file));
        } catch {
            return null;
        }
    }

    /**
     * Opens again every chat the old idle sweep archived (archive.ts: Alma
     * no longer archives by itself), each in a new tab of its workspace,
     * asleep: the tab is back in the list, and its agent starts only when
     * someone types into it (wakePane), so no process comes back with it.
     * Each is tried once a run; one that can't open (its folder is gone)
     * stays on the archived list, to reopen by hand. Returns how many came back.
     */
    async restoreAutoArchived(): Promise<number> {
        const todo = this.archive.list().filter(c => c.reason === 'auto' && !this.restoreTried.has(c.id));
        if (!todo.length || this.restoring || !this.hub.isOnline() || !this.maySweep()) return 0;
        const snap = this.hub.currentSnapshot() as { panes?: ArchivePane[] } | null;
        // No panes yet: herdr is starting, and every workspace would look gone.
        if (!snap?.panes?.length) return 0;
        this.restoring = true;
        let n = 0;
        try {
            for (const chat of todo) {
                this.restoreTried.add(chat.id);
                try {
                    await this.openAsleep(chat);
                    n++;
                } catch (err) {
                    console.warn(`[herdr] restore archived ${chat.id}:`, err instanceof Error ? err.message : err);
                }
            }
            if (n) console.log(`[herdr] reopened ${n} auto-archived chat${n === 1 ? '' : 's'}, asleep`);
            return n;
        } finally {
            this.restoring = false;
            if (n) this.archiveChanged();
        }
    }

    /** An archived chat in a new tab with only a shell, asleep on its session (restoreAutoArchived). */
    private async openAsleep(chat: ArchivedChat): Promise<void> {
        const panes = ((this.hub.currentSnapshot() as { panes?: ArchivePane[] } | null)?.panes ?? []).filter(p => !this.remoteAddress(p.pane_id));
        // Open again already (by hand, or asleep in some tab): only the list entry goes.
        const open = panes.some(p => p.agent_session?.value === chat.session) || this.sleep.list().some(e => e.agent_session.value === chat.session);
        if (!open) {
            const where = chat.cwd || chat.folder || undefined;
            const ws = homeWorkspace(this.hub.currentSnapshot(), chat.workspace_id, where);
            const result = await sendTask(
                {
                    call: (m, p, t) => this.callDirect(m, p, t),
                    snapshot: () => this.hub.currentSnapshot(),
                    sleep: ms =>
                        new Promise(r => {
                            this.hub.kick();
                            setTimeout(r, ms);
                        }),
                    hostDir: wslFolderHere,
                },
                // A tab herdr only numbered ("9") gets a new number, not the old one.
                { text: '', workspace: ws?.workspace_id ?? (chat.workspace || undefined), cwd: where, title: chat.tab && !/^\d+$/.test(chat.tab.trim()) ? chat.tab : undefined, noAgent: true, newWorkspace: true }
            );
            if (!result.tab_id) throw new HerdrRpcError('open_failed', 'the new tab never showed up');
            this.sleep.add({
                pane_id: result.pane_id,
                tab_id: result.tab_id,
                workspace_id: result.workspace_id,
                agent: chat.agent,
                agent_session: { agent: chat.agent, kind: chat.session.startsWith('/') ? 'path' : 'id', value: chat.session },
                args: chat.args,
                cwd: chat.cwd,
                terminal_title: chat.title || null,
                slept_at: Date.now(),
                asleep: true,
            });
            this.hub.kick();
        }
        this.archive.remove(chat.id);
    }

    /**
     * Closes a chat's tab and keeps what opens it again: its agent, session,
     * flags and folder. Only ever the user's doing (Archive in a chat's menu).
     */
    async archivePane(paneId: string): Promise<ArchivedChat> {
        const p = this.paneSession(paneId) as (PaneSession & ArchivePane & { turn_title?: string | null; terminal_title_stripped?: string | null }) | null;
        if (!p) throw new HerdrRpcError('not_found', `no herdr chat ${paneId}`);
        const agent = resumableAgentOf(p);
        const session = p.agent_session?.value;
        if (!agent || !isResumable(agent))
            throw new HerdrRpcError('unsupported_agent', `${p.agent ?? 'a shell'} can't be opened again later, so it can't be archived`);
        if (!session) throw new HerdrRpcError('no_agent_session', 'the agent has no session to open again');
        if (this.elsewhere(paneId)) throw new HerdrRpcError('unsupported', 'chats on another computer stay open');
        const snap = this.hub.currentSnapshot();
        const ws = listWorkspaces(snap).find(w => w.workspace_id === p.workspace_id);
        const tab = ((snap as { tabs?: { tab_id: string; label?: string | null }[] } | null)?.tabs ?? []).find(t => t.tab_id === p.tab_id);
        // A sleeping chat's pane holds a shell: its launch was kept when it went to sleep.
        const slept = this.sleep.get(paneId);
        const launch = slept?.asleep ? { flags: slept.args, cwd: slept.cwd } : await launchOf((m, q, t) => this.call(m, q, t), paneId, agent);
        this.closing.add(paneId);
        const entry = this.archive.add({
            archived_at: Date.now(),
            reason: 'manual',
            workspace_id: p.workspace_id,
            workspace: ws?.label ?? '',
            folder: ws?.folder ?? null,
            tab: tab?.label ?? '',
            title: p.turn_title || p.terminal_title_stripped || '',
            agent,
            session,
            cwd: launch.cwd || p.foreground_cwd || p.cwd || null,
            args: launch.flags,
            last_active_at: this.lastActive(p),
        });
        try {
            await this.keepWorkspace(p.tab_id);
            await this.call('tab.close', { tab_id: p.tab_id });
        } catch (err) {
            this.archive.remove(entry.id);
            throw err;
        } finally {
            setTimeout(() => this.closing.delete(paneId), 30_000).unref();
        }
        this.lastUsed.delete(paneId);
        this.hub.kick();
        this.archiveChanged();
        return entry;
    }

    /**
     * Opens a terminal in `tabId`'s workspace when that tab is its last, so
     * closing it leaves the workspace on the list (keep-workspace.ts).
     */
    private async keepWorkspace(tabId: string, far = false): Promise<void> {
        const snap = this.hub.currentSnapshot();
        const keep = keepWorkspaceParams(snap, tabId, null);
        if (!keep) return;
        const folder = listWorkspaces(snap).find(w => w.workspace_id === keep.workspace_id)?.folder;
        if (folder) keep.cwd = (!far && wslFolderHere(folder)) || folder;
        await this.call('tab.create', keep);
    }

    /**
     * Deletes a chat (Delete… in its menu; Discord: flydreamu2, #898): its
     * pane closes (the tab with it when it was the tab's only one), and Alma
     * forgets it: off the sleeping list and the archive, and out of the past
     * sessions for good. With `sessionRecord`, the agent's own record of the
     * session goes too (delete-chat.ts), once the agent has quit.
     */
    async deletePane(paneId: string, sessionRecord: boolean): Promise<{ removed: string[] }> {
        const p = this.paneSession(paneId) as (PaneSession & { tab_id: string }) | null;
        if (!p) throw new HerdrRpcError('not_found', `no herdr chat ${paneId}`);
        // Its agent runs on another computer: it closes there, the folder kept
        // open is that computer's, and its session's record isn't in this one's.
        const far = !!this.elsewhere(paneId);
        const agent = p.agent === 'omp' ? 'omp' : (p.agent_session?.agent ?? p.agent ?? null);
        const session = p.agent_session?.value || this.sleep.get(paneId)?.agent_session.value || '';
        const snap = this.hub.currentSnapshot() as { panes?: (PaneSession & { tab_id: string })[] } | null;
        const others = (snap?.panes ?? []).filter(q => q.tab_id === p.tab_id && q.pane_id !== paneId);
        this.closing.add(paneId);
        try {
            if (!others.length) await this.keepWorkspace(p.tab_id, far);
            await this.call(others.length ? 'pane.close' : 'tab.close', others.length ? { pane_id: paneId } : { tab_id: p.tab_id });
        } finally {
            setTimeout(() => this.closing.delete(paneId), 30_000).unref();
        }
        this.sleep.remove(paneId);
        this.lastUsed.delete(paneId);
        if (!others.length && this.pins.list().includes(p.tab_id)) this.pins.set(p.tab_id, false);
        if (!others.length && this.groups.get(p.tab_id)) {
            const list = this.groups.set(p.tab_id, null);
            this.hub.notify({ type: 'groups', groups: list });
        }
        if (!others.length && p.tab_id in this.later.list()) {
            const tabs = this.later.set(p.tab_id, null);
            this.hub.notify({ type: 'later', tabs });
        }
        if (agent && session) {
            for (const c of this.archive.list()) if (c.agent === agent && c.session === session) this.archive.remove(c.id);
            this.archive.hide(agent, session);
        }
        this.hub.kick();
        this.archiveChanged();
        let removed: string[] = [];
        if (sessionRecord && !far && session && hasSessionRecord(agent)) {
            // The agent writes its session as it quits: wait for it to be gone.
            await new Promise(r => setTimeout(r, 1_500));
            removed = deleteSessionRecord(agent, session, { claude: await this.claudeConfigDirs(), agy: agyDataDirs(), home: os.homedir() });
            console.log(`[herdr] deleted ${agent} session ${session}: ${removed.length} path(s)`);
        }
        return { removed };
    }

    /**
     * Whether this server sweeps (sleep, restore) the herdr it shares with
     * any other (claimSweep): a sandbox on another data folder never puts
     * the person's chats to sleep or reopens them while their Alma runs.
     */
    private maySweep(): boolean {
        if (!this.sharedDir) return true;
        return claimSweep(path.join(this.sharedDir, 'sweep.json'), { pid: process.pid, primary: !process.env.ALMA_DATA_DIR }, Date.now(), pidAlive);
    }

    /** The conversation a pane's agy holds now, from its lock (see agy-session.ts). */
    agySessionOf(paneId: string): string | undefined {
        return this.agy.get(paneId)?.id;
    }

    private directDeps(): RestartDeps {
        return {
            call: (m, p, t) => this.callDirect(m, p, t),
            kill: (pid, signal) => process.kill(pid, signal),
            sleep: ms => new Promise(r => setTimeout(r, ms)),
            log: m => console.log(`[herdr] ${m}`),
            sessionOf: id => this.agySessionOf(id),
        };
    }

    /**
     * Puts the chats nobody has used for a while to sleep: their agents quit
     * and their tabs stay (sleep.ts). A chat Alma opened for a task goes
     * soon after the task is over (sleepLimit); ones someone has open, a
     * task follows that is still moving, or another computer runs stay
     * awake. Returns how many went to sleep.
     */
    async sweepSleep(): Promise<number> {
        // Claimed even when sleeping is off: the sweep is this Alma's, so
        // another Alma on the same herdr (a second data folder, a sandbox)
        // never takes it over and sleeps the chats by its own setting.
        if (this.sleepSweeping || !this.hub.isOnline() || !this.maySweep()) return 0;
        const prefs = this.archive.settings();
        if (!prefs.sleep_enabled && !prefs.reap_enabled) return 0;
        this.sleepSweeping = true;
        try {
            await this.recheckAwaitingAnswer();
            await this.recheckGoingOn();
            const snapshot = this.hub.currentSnapshot();
            const now = Date.now();
            for (const [id, at] of this.sleepBusy) if (now - at >= SLEEP_BUSY_RETRY_MS) this.sleepBusy.delete(id);
            const rule = {
                sleepMs: prefs.sleep_enabled ? prefs.sleep_minutes * 60_000 : null,
                reapMs: prefs.reap_enabled ? prefs.reap_minutes * 60_000 : null,
                spawned: new Set(this.spawnedChats(snapshot, now)),
                followed: (id: string) => !!this.watches.get(id),
            };
            const picks = pickSleepable(snapshot, {
                idleMs: rule.sleepMs ?? Infinity,
                idleMsOf: p => sleepLimit(p.pane_id, rule),
                now,
                perSweep: 4,
                lastActive: p => this.lastActive(p),
                keep: p =>
                    followKeepsAwake(this.watches.get(p.pane_id), now) ||
                    !!this.remoteAddress(p.pane_id) ||
                    this.viewers.has(p.pane_id) ||
                    this.closing.has(p.pane_id) ||
                    this.waking.has(p.pane_id) ||
                    this.sleep.has(p.pane_id) ||
                    this.awaitingAnswer.has(p.pane_id) ||
                    this.goingOn.has(p.pane_id) ||
                    this.sleepBusy.has(p.pane_id),
            });
            let n = 0;
            for (const c of picks) {
                // Quitting the agent would cancel the question it asked.
                if (await this.waitsOnAnswer(c.pane.pane_id)) {
                    this.awaitingAnswer.add(c.pane.pane_id);
                    continue;
                }
                // Quitting it would end its loop (a session cron, a wakeup) or stall its goal.
                if (await this.goesOn(c.pane.pane_id)) {
                    this.goingOn.add(c.pane.pane_id);
                    continue;
                }
                try {
                    await this.sleepPane(c.pane.pane_id);
                    this.sleepBusy.delete(c.pane.pane_id);
                    n++;
                } catch (err) {
                    // Whatever kept it awake, it keeps its turn from the others:
                    // four chats that could never sleep took all four of every sweep.
                    this.sleepBusy.set(c.pane.pane_id, now);
                    if (err instanceof HerdrRpcError && err.code === 'busy') {
                        console.log(`[herdr] ${c.pane.pane_id} stays awake for now: ${err.message}`);
                        continue;
                    }
                    console.warn(`[herdr] sleep ${c.pane.pane_id}:`, err instanceof Error ? err.message : err);
                }
            }
            if (n) console.log(`[herdr] put ${n} idle chat${n === 1 ? '' : 's'} to sleep`);
            return n;
        } finally {
            this.sleepSweeping = false;
        }
    }

    /**
     * The chats `alma herdr new` opened for a task that are still open.
     * One gone from the snapshot for five minutes (its tab closed) is
     * forgotten, so a pane id herdr hands out again later isn't taken for it.
     */
    private spawnedChats(snapshot: unknown, now: number): string[] {
        const panes = (snapshot as { panes?: { pane_id: string }[] } | null)?.panes ?? [];
        // No panes at all: herdr is starting or restarting, not every tab closed.
        if (!panes.length) return readOpened(this.spawnedFile);
        const ids = new Set(panes.map(p => p.pane_id));
        for (const id of this.spawnedMissing.keys()) if (ids.has(id)) this.spawnedMissing.delete(id);
        try {
            return pruneOpened(this.spawnedFile, id => {
                if (ids.has(id)) return false;
                const since = this.spawnedMissing.get(id);
                if (since === undefined) this.spawnedMissing.set(id, now);
                else if (now - since > 5 * 60_000) {
                    this.spawnedMissing.delete(id);
                    return true;
                }
                return false;
            });
        } catch (err) {
            console.warn('[herdr] spawned chats:', err instanceof Error ? err.message : err);
            return readOpened(this.spawnedFile);
        }
    }

    /**
     * What the pane's agent left running in the background (sleep.ts
     * backgroundWork): a shell, a server, a subagent. Quitting it would
     * end them, so the chat stays awake. Where the processes can't be
     * listed (Windows) nothing is known to run.
     */
    private async backgroundOf(paneId: string): Promise<{ pid: number; command: string }[]> {
        if (process.platform === 'win32') return [];
        const info = (await this.callDirect('pane.process_info', { pane_id: paneId }, 3_000).catch(() => null)) as {
            process_info?: { foreground_processes?: { pid?: unknown }[] };
        } | null;
        const fg = (info?.process_info?.foreground_processes ?? []).map(p => Number(p.pid)).filter(pid => Number.isInteger(pid) && pid > 0);
        if (!fg.length) return [];
        const out = await new Promise<string>(resolve =>
            execFile('ps', ['-axo', 'pid=,ppid=,etime=,command='], { maxBuffer: 16 * 1024 * 1024, timeout: 5_000 }, (err, stdout) =>
                resolve(err ? '' : stdout)
            )
        );
        return backgroundWork(parsePs(out), fg);
    }

    /**
     * A chat whose agent quit by itself (it exited or crashed, or was told
     * to quit in its terminal) is put asleep as if a sweep had done it:
     * the clients go on showing its chat, not the shell left in its pane,
     * and the next message opens its session again (AgentExits).
     */
    async noteAgentExits(): Promise<number> {
        if (this.exitsChecking || !this.hub.isOnline()) return 0;
        // Only the Alma that sweeps watches for exits: observe() forgets the
        // panes it reports, so an exit seen while another Alma held the
        // sweep was lost and its chat never put asleep (Discord: sukkk).
        // Claimed before the setting is read, as in sweepSleep.
        if (!this.maySweep()) return 0;
        const prefs = this.archive.settings();
        if (!prefs.sleep_enabled && !prefs.reap_enabled) return 0;
        this.exitsChecking = true;
        try {
            const panes = ((this.hub.currentSnapshot() as { panes?: Parameters<AgentExits['observe']>[0] } | null)?.panes ?? []).filter(
                p => !this.remoteAddress(p.pane_id)
            );
            const { exited, needLaunch } = this.exits.observe(
                panes,
                Date.now(),
                id => this.sleep.has(id) || this.sleepOps.has(id) || this.waking.has(id) || this.closing.has(id) || this.restarting.has(id),
                id => this.atTerminal(id)
            );
            for (const n of needLaunch) {
                const seen = this.exits.get(n.pane_id);
                if (!seen || !isResumable(seen.agent)) continue;
                const launch = await launchOf((m, q, t) => this.callDirect(m, q, t), n.pane_id, seen.agent).catch(() => null);
                if (launch) this.exits.setLaunch(n.pane_id, n.session, launch);
            }
            if (!exited.length) return 0;
            for (const e of exited) {
                if (this.sleep.has(e.pane_id)) continue;
                this.sleep.add(e);
                console.log(`[herdr] ${e.pane_id}'s ${e.agent} quit by itself; asleep on ${e.agent_session.value}`);
            }
            this.hub.kick();
            return exited.length;
        } finally {
            this.exitsChecking = false;
        }
    }

    /** Herdr Core as a move into it sees it: `running`, or its setup phase. */
    coreStatus(): string {
        if (!this.core || !this.setup) return 'unsupported';
        if (this.hub.backends().core) return 'running';
        return this.setup.state().phase;
    }

    migrateMessage(): HerdrHubMessage {
        const snap = this.hub.isOnline() ? this.hub.currentSnapshot() : null;
        const here = new Set(((snap as { panes?: { pane_id: string }[] } | null)?.panes ?? []).map(p => p.pane_id));
        const stuck = [...this.migrateGaveUp.values()].filter(s => here.has(s.pane_id));
        return {
            type: 'migrate',
            legacy: snap ? legacyCount(snap) : 0,
            core: this.coreStatus(),
            ...(this.migration ? { state: this.migration } : {}),
            ...(this.migrateAuto ? { auto: true } : {}),
            ...(stuck.length ? { stuck } : {}),
        };
    }

    private setMigrateAuto(on: boolean): void {
        if (this.migrateAuto === on) return;
        this.migrateAuto = on;
        if (this.migrateAutoFile) {
            try {
                if (on) fs.writeFileSync(this.migrateAutoFile, '');
                else fs.rmSync(this.migrateAutoFile, { force: true });
            } catch (err) {
                console.warn(`[herdr] ${this.migrateAutoFile}: ${err instanceof Error ? err.message : err}`);
            }
        }
        this.announceMigrate();
    }

    /** Herdr Core's workspaces of one name made one (core-source.ts foldSameNamed). */
    async foldSameNamed(): Promise<number> {
        if (!this.core || this.migrationRun || !this.hub.backends().core) return 0;
        const gone = await this.core.foldSameNamed().catch(() => 0);
        if (gone) console.log(`[herdr] folded ${gone} Herdr Core workspaces into one of the same name`);
        return gone;
    }

    /**
     * Once the user asked to move into Herdr Core, the old herdr's chats
     * that were at work then move by themselves, each once it has settled:
     * not at work, not open in a view or in herdr's focus, and neither used
     * nor written to for five minutes. Every minute; returns how many moved.
     */
    async migrateSettled(): Promise<number> {
        // New workspaces open in the herdr TUI (Settings → General): its chats stay there.
        if (!this.migrateAuto || this.tuiFirst() || this.migrationRun || !this.hub.isOnline() || !this.hub.backends().core) return 0;
        const snap = this.hub.currentSnapshot();
        if (!legacyCount(snap)) {
            this.setMigrateAuto(false);
            return 0;
        }
        const panes = new Map(((snap as { panes?: ArchivePane[] } | null)?.panes ?? []).map(p => [p.pane_id, p]));
        const plan = settledPlan(migrationPlan(snap), {
            now: Date.now(),
            quietMs: 5 * 60_000,
            lastActive: id => {
                const p = panes.get(id);
                if (!p) return null;
                return Math.max(this.lastUsed.get(id) ?? 0, (p.agent && this.lastActive(p)) || 0);
            },
            inUse: id => !!panes.get(id)?.focused || this.viewers.has(id) || this.restarting.has(id) || this.sleepOps.has(id) || this.waking.has(id),
            gaveUp: new Set(this.migrateGaveUp.keys()),
        });
        if (!plan.length || !this.maySweep()) return 0;
        const done = await this.migrateToCore(plan).catch(() => null);
        return done?.moved ?? 0;
    }

    /** Sends `migrate` when what it says has changed. */
    announceMigrate(): void {
        const m = this.migrateMessage();
        const json = JSON.stringify(m);
        if (json === this.migrateSent) return;
        this.migrateSent = json;
        this.hub.notify(m);
    }

    /**
     * Moves the old herdr's chats into Herdr Core (migrate.ts), installing
     * or starting Herdr Core first when it isn't running. One move at a
     * time; asked again while one runs, it is that one.
     */
    migrateToCore(only?: MoveWorkspace[]): Promise<MigrateState> {
        if (this.migrationRun) return this.migrationRun;
        // Asked by the user: what is at work now moves once it settles.
        if (!only) {
            this.migrateGaveUp.clear();
            this.setMigrateAuto(true);
        }
        const run = (async (): Promise<MigrateState> => {
            const plan = only ?? migrationPlan(this.hub.currentSnapshot());
            const begin: MigrateState = { running: true, total: plan.reduce((n, w) => n + w.panes.length, 0), done: 0, moved: 0, skipped: [] };
            this.migration = begin;
            this.announceMigrate();
            try {
                if (!this.core || !this.setup) throw new HerdrRpcError('unsupported', 'Herdr Core is not available here');
                if (!this.hub.backends().core) {
                    const ok = this.setup.binary() ? await this.setup.start() : await this.setup.install();
                    if (!ok || !(await this.waitCore())) throw new HerdrRpcError('herdr_unavailable', this.setup.state().error || "Herdr Core didn't start");
                }
                const done = await migrate(
                    this.moveDeps(state => {
                        this.migration = state;
                        this.announceMigrate();
                    }),
                    plan
                );
                for (const sk of done.skipped) if (sk.reason === 'unsupported' || sk.reason === 'failed') this.migrateGaveUp.set(sk.pane_id, sk);
                if (!legacyCount(this.hub.currentSnapshot())) this.setMigrateAuto(false);
                return done;
            } catch (err) {
                this.migration = { ...(this.migration ?? begin), running: false, current: undefined, error: err instanceof Error ? err.message : String(err), finished_at: Date.now() };
                this.announceMigrate();
                throw err;
            }
        })().finally(() => {
            this.migrationRun = null;
            void this.foldSameNamed();
            this.hub.kick();
        });
        this.migrationRun = run;
        return run;
    }

    /** What migrate() moves chats with; `progress` hears how it goes. */
    private moveDeps(progress: (s: MigrateState) => void): MigrateDeps {
        return {
            ...this.directDeps(),
            snapshot: () => this.hub.currentSnapshot(),
            kick: () => this.hub.kick(),
            asleep: id => {
                const e = this.sleep.get(id);
                if (!e?.asleep || !e.agent_session.value || !isResumable(e.agent)) return null;
                return { agent: e.agent, session: e.agent_session.value, flags: e.args, cwd: e.cwd };
            },
            forgetAsleep: id => void this.sleep.remove(id),
            background: async id => (await this.backgroundOf(id)).map(p => p.command),
            holding: (id, on) => {
                if (on) this.restarting.add(id);
                else this.restarting.delete(id);
            },
            moved: m => {
                this.lastUsed.delete(m.from_pane);
                this.hub.notify({ type: 'moved', moved: m });
            },
            progress,
        };
    }

    /**
     * Moves Herdr Core chats back into the herdr TUI, each agent opening its
     * session again there (Discord: xy). The automatic move into Herdr Core
     * stops, or it would take them straight back.
     */
    moveToTui(paneIds: string[]): Promise<MigrateState> {
        if (this.migrationRun) return Promise.reject(new HerdrRpcError('busy', 'a move is already running'));
        if (!this.hub.backends().herdr) return Promise.reject(new HerdrRpcError('herdr_unavailable', 'the herdr TUI is not running'));
        const plan = migrationPlan(this.hub.currentSnapshot(), { core: true, only: new Set(paneIds) });
        if (!plan.length) return Promise.reject(new HerdrRpcError('not_found', 'no Herdr Core chat to move'));
        this.setMigrateAuto(false);
        const run = migrate(this.moveDeps(() => {}), plan, 'herdr').finally(() => {
            this.migrationRun = null;
            this.hub.kick();
        });
        this.migrationRun = run;
        return run;
    }

    /** Waits up to 15s for Herdr Core to answer. */
    private async waitCore(): Promise<boolean> {
        for (let i = 0; i < 30; i++) {
            if ((await this.hub.check()) && this.hub.backends().core) return true;
            await new Promise(r => setTimeout(r, 500));
        }
        return false;
    }

    /** Quits a chat's agent and keeps its tab; the first input wakes it (wakePane). */
    async sleepPane(paneId: string): Promise<void> {
        if (this.sleep.has(paneId) || this.waking.has(paneId)) return;
        if (this.remoteAddress(paneId)) throw new HerdrRpcError('unsupported', 'chats on another computer stay awake');
        const shown = this.paneSession(paneId) as (PaneSession & ArchivePane & { terminal_title_stripped?: string | null }) | null;
        if (!shown) throw new HerdrRpcError('not_found', `no herdr chat ${paneId}`);
        if (shown.agent_status === 'working' || shown.agent_status === 'blocked') throw new HerdrRpcError('busy', 'the chat is in use');
        // herdr has another session than the one the agent holds: resumed, it would open the wrong one.
        if ((shown.agent_session as { source?: string } | null | undefined)?.source === 'alma:held') throw new HerdrRpcError('busy', "herdr has the agent's session wrong");
        const left = await this.backgroundOf(paneId);
        if (left.length) throw new HerdrRpcError('busy', `the agent still runs ${left.map(p => p.command.slice(0, 60)).join('; ')}`);
        const deps = this.directDeps();
        const op = (async () => {
            await sleepAgent(deps, paneId, launch =>
                this.sleep.add({
                    pane_id: paneId,
                    tab_id: shown.tab_id,
                    workspace_id: shown.workspace_id,
                    agent: launch.agent,
                    agent_session: launch.agent_session,
                    args: launch.flags,
                    cwd: launch.cwd,
                    terminal_title: shown.terminal_title_stripped || null,
                    slept_at: Date.now(),
                    asleep: false,
                })
            );
            // herdr sees the shell a moment after the agent exits.
            for (let waited = 0; ; waited += 250) {
                const now = ((await this.callDirect('pane.get', { pane_id: paneId })) as { pane?: { agent?: string | null } })?.pane;
                if (!now?.agent) break;
                if (waited >= 8_000) throw new HerdrRpcError('quit_timeout', "the agent didn't quit");
                await deps.sleep(250);
            }
            this.sleep.markAsleep(paneId);
            console.log(`[herdr] ${paneId} is asleep`);
        })();
        this.sleepOps.set(paneId, op);
        try {
            await op;
        } catch (err) {
            this.sleep.remove(paneId);
            throw err;
        } finally {
            this.sleepOps.delete(paneId);
            this.hub.kick();
        }
    }

    /**
     * Opens a sleeping chat's session again in its pane and waits until the
     * agent takes input. One wake per pane at a time.
     */
    wakePane(paneId: string): Promise<void> {
        let run = this.waking.get(paneId);
        if (!run) {
            run = (async () => {
                await this.sleepOps.get(paneId)?.catch(() => {});
                const e = this.sleep.get(paneId);
                if (!e?.asleep || !e.agent_session.value) return;
                const deps = this.directDeps();
                const now = ((await this.callDirect('pane.get', { pane_id: paneId })) as { pane?: { agent?: string | null } })?.pane;
                if (!now?.agent) {
                    console.log(`[herdr] waking ${paneId}: ${e.agent} ${e.agent_session.value}`);
                    await startSession(deps, paneId, {
                        agent: e.agent as ResumableAgent,
                        session: e.agent_session.value,
                        flags: e.args,
                        cwd: e.cwd,
                        ...(e.permission_mode ? { permissionMode: e.permission_mode } : {}),
                    });
                    // agent.start returns once the agent is up; wait, briefly, for the
                    // snapshot to say it is waiting for input.
                    for (let waited = 0; waited < 15_000; waited += 500) {
                        this.hub.kick();
                        await deps.sleep(500);
                        const panes = (this.hub.currentSnapshot() as { panes?: { pane_id: string; agent?: string | null; agent_status?: string | null; sleeping?: boolean }[] } | null)?.panes ?? [];
                        const p = panes.find(x => x.pane_id === paneId);
                        if (p?.agent && !p.sleeping && (p.agent_status === 'idle' || p.agent_status === 'done')) break;
                    }
                }
                this.sleep.wake(paneId);
                this.lastUsed.set(paneId, Date.now());
            })().finally(() => {
                this.waking.delete(paneId);
                this.hub.kick();
            });
            this.waking.set(paneId, run);
        }
        return run;
    }

    /** A call into a pane just woken: its agent may still say it isn't ready. */
    private async callAwake(method: string, params: unknown, timeoutMs: number): Promise<unknown> {
        for (let waited = 0; ; waited += 500) {
            try {
                return await this.callDirect(method, params, timeoutMs);
            } catch (err) {
                if (!(err instanceof HerdrRpcError && err.code === 'agent_not_ready') || waited >= 30_000) throw err;
                await new Promise(r => setTimeout(r, 500));
            }
        }
    }

    /** Forgets sleeping chats whose tab has been gone a while (closed). */
    private pruneSleep(ids: Set<string>): void {
        const now = Date.now();
        for (const e of this.sleep.list()) {
            if (ids.has(e.pane_id)) {
                this.sleepMissing.delete(e.pane_id);
                continue;
            }
            const since = this.sleepMissing.get(e.pane_id);
            if (since === undefined) this.sleepMissing.set(e.pane_id, now);
            else if (now - since > 5 * 60_000) {
                this.sleep.remove(e.pane_id);
                this.sleepMissing.delete(e.pane_id);
            }
        }
    }

    private paneSession(paneId: string): PaneSession | null {
        const snap = this.hub.currentSnapshot() as { panes?: PaneSession[] } | null;
        return snap?.panes?.find(p => p.pane_id === paneId) ?? null;
    }

    /** The copies of remote panes' transcripts, from the last prepareTranscript of each, by pane. */
    private remoteFiles = new Map<string, { key: string; file: string | null; error: string | null; home: string | null }>();

    /** The machine a herdr-core pane is on, when it isn't this one. */
    private remoteAddress(paneId: string): string | null {
        if (!this.core || !isCoreId(paneId)) return null;
        const address = fromCoreId(paneId);
        return machineOf(address) ? address : null;
    }

    /**
     * remoteAddress, but a pane in a WSL distro is this computer's: its
     * tab closes here and opens again in the same folder, which a tab in
     * \\wsl.localhost runs in the distro (Discord: Ray).
     */
    private elsewhere(paneId: string): string | null {
        const address = this.remoteAddress(paneId);
        return address && this.core?.isWslMachine(machineOf(address) ?? '') ? null : address;
    }

    /**
     * Brings the local copy of a remote pane's transcript up to date (see
     * core-machine.ts); transcriptFor then reads it. Nothing to do for a
     * pane on this machine.
     */
    async prepareTranscript(paneId: string): Promise<void> {
        const address = this.remoteAddress(paneId);
        if (!address) {
            // An OpenCode session's copy, brought up to what its database has now.
            const s = this.paneSession(paneId)?.agent_session;
            if (s?.agent === 'opencode' && s.kind === 'id' && s.value) opencodeHistoryCopy(s.value);
            if (s?.agent === 'grok' && s.kind === 'id' && s.value) grokHistoryCopy(s.value);
            return;
        }
        const s = this.paneSession(paneId)?.agent_session;
        if (!s?.value || s.kind !== 'id' || (s.agent !== 'codex' && s.agent !== 'claude' && s.agent !== 'agy' && s.agent !== 'grok' && !isPiAgent(s.agent))) {
            this.remoteFiles.delete(paneId);
            return;
        }
        const r = await this.core!.remoteTranscript(address, s.agent, s.value);
        const key = `${s.agent}:${s.value}`;
        this.remoteFiles.set(paneId, 'file' in r ? { key, file: r.file, error: null, home: r.home } : { key, file: null, error: r.error, home: null });
    }

    /** The home folder of the machine a pane's agent runs on, for the chat to shorten paths with. */
    homeFor(paneId: string): string {
        return (this.remoteAddress(paneId) && this.remoteFiles.get(paneId)?.home) || os.homedir();
    }

    /** A remote pane's transcript: the copy prepareTranscript made. */
    private remoteTranscriptFor(
        paneId: string,
        address: string,
        s: PaneSession['agent_session']
    ): { transcript: HerdrTranscript; sessionId: string } | { error: string } {
        if (!s?.value || !s.kind) return { error: this.core?.machineUnreadable(address) ? 'remote_unavailable' : 'no_agent_session' };
        if (s.kind !== 'id' || (s.agent !== 'codex' && s.agent !== 'claude' && s.agent !== 'agy' && s.agent !== 'grok' && !isPiAgent(s.agent))) return { error: 'remote_unavailable' };
        const known = this.remoteFiles.get(paneId);
        if (!known || known.key !== `${s.agent}:${s.value}`) return { error: 'transcript_not_found' };
        if (!known.file) return { error: known.error ?? 'transcript_not_found' };
        const format = s.agent === 'codex' ? 'codex' : s.agent === 'agy' ? 'agy' : s.agent === 'grok' ? 'grok' : isPiAgent(s.agent) ? 'pi' : undefined;
        return { transcript: new HerdrTranscript(known.file, this.images, false, format), sessionId: s.value };
    }

    /** The transcript of the agent in a pane: Claude Code's, pi's or Codex's session file. */
    transcriptFor(paneId: string): { transcript: HerdrTranscript; sessionId: string } | { error: string; detail?: CodexSessionMiss } {
        const p = this.paneSession(paneId);
        if (!p) return { error: 'pane_not_found' };
        const s = p.agent_session;
        const remote = this.remoteAddress(paneId);
        if (remote) return this.remoteTranscriptFor(paneId, remote, s);
        if (!s?.value || !s.kind) {
            // What was looked at, so the empty chat can say more than "not yet".
            // Herdr Core's terminals are looked at by its own finder.
            const detail = p.agent !== 'codex' ? null : isCoreId(paneId) ? (this.core?.explainCodex(fromCoreId(paneId)) ?? null) : this.codexSessions.explain(paneId);
            return detail ? { error: 'no_agent_session', detail } : { error: 'no_agent_session' };
        }
        if (isPiAgent(s.agent)) {
            const file = findPiTranscript(s.kind, s.value);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'pi'), sessionId: s.value };
        }
        if (s.kind !== 'id') return { error: 'no_agent_session' };
        if (s.agent === 'agy') {
            // Begun in the Antigravity app and not moved on since: no transcript yet, only agy's database.
            const file = findAgyTranscript(s.value) ?? agyHistoryCopy(s.value, agyDataDirs());
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'agy'), sessionId: s.value };
        }
        if (s.agent === 'opencode') {
            // OpenCode keeps its sessions in a database: a copy in Claude Code's lines.
            const file = opencodeHistoryCopy(s.value);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'opencode'), sessionId: s.value };
        }
        if (s.agent === 'grok') {
            // Grok Build's chat_history.jsonl in OpenAI's chat shape: a copy in Claude Code's lines.
            const file = grokHistoryCopy(s.value);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'grok'), sessionId: s.value };
        }
        if (s.agent === 'codex') {
            const file = findCodexTranscript(s.value);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'codex'), sessionId: s.value };
        }
        if (s.agent !== 'claude') return { error: 'unsupported_agent' };
        const file =
            findClaudeTranscript(s.value, p.cwd ?? undefined) ?? findClaudeTranscript(s.value, p.cwd ?? undefined, undefined, this.claudeConfigDirsNow());
        if (!file) return { error: 'transcript_not_found' };
        return { transcript: new HerdrTranscript(file, this.images), sessionId: s.value };
    }

    /** Looks up a local archived chat's transcript file directly without spawning a pane or CLI. */
    transcriptForSession(
        agent: string,
        session: string,
        cwd?: string
    ): { transcript: HerdrTranscript; sessionId: string } | { error: string } {
        if (!session) return { error: 'no_agent_session' };
        if (isPiAgent(agent)) {
            const kind = path.isAbsolute(session) ? 'path' : 'id';
            const file = findPiTranscript(kind, session);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'pi'), sessionId: session };
        }
        if (agent === 'agy') {
            const file = findAgyTranscript(session) ?? agyHistoryCopy(session, agyDataDirs());
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'agy'), sessionId: session };
        }
        if (agent === 'opencode') {
            const file = opencodeHistoryCopy(session);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'opencode'), sessionId: session };
        }
        if (agent === 'grok') {
            const file = grokHistoryCopy(session);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'grok'), sessionId: session };
        }
        if (agent === 'codex') {
            const file = findCodexTranscript(session);
            if (!file) return { error: 'transcript_not_found' };
            return { transcript: new HerdrTranscript(file, this.images, false, 'codex'), sessionId: session };
        }
        if (agent !== 'claude') return { error: 'unsupported_agent' };
        const file = findClaudeTranscript(session, cwd) ?? findClaudeTranscript(session, cwd, undefined, this.claudeConfigDirsNow());
        if (!file) return { error: 'transcript_not_found' };
        return { transcript: new HerdrTranscript(file, this.images), sessionId: session };
    }

    /**
     * Snapshots a local chat's worktree as a turn starts and as it ends, so
     * its code can be rewound to where it stood before any message.
     */
    private checkpointAt(change: HerdrStatusChange): void {
        const start = change.to === 'working' && change.from !== 'working' && change.from !== 'blocked';
        const end = (change.to === 'idle' || change.to === 'done') && (change.from === 'working' || change.from === 'blocked');
        if (!start && !end) return;
        if (this.remoteAddress(change.pane_id)) return;
        const p = this.paneSession(change.pane_id);
        const cwd = p?.foreground_cwd || p?.cwd;
        if (!cwd || !p?.agent) return;
        this.checkpoints.snapshot(cwd).catch(err => console.warn(`[herdr] checkpoint of ${cwd} failed: ${err instanceof Error ? err.message : err}`));
    }

    /** The agent kind a pane's rewind goes by: omp's sessions read as pi's. */
    private rewindAgent(p: PaneSession): string | null {
        return p.agent === 'omp' ? 'omp' : (p.agent_session?.agent ?? p.agent ?? null);
    }

    /** What a chat can be rewound to (GET /api/herdr/rewind/points). */
    async rewindInfo(paneId: string): Promise<HerdrRewindInfo> {
        const p = this.paneSession(paneId);
        if (!p) return { supported: false, reason: 'pane_not_found', conversation: false, code: false, points: [] };
        if (this.remoteAddress(paneId)) return { supported: false, reason: 'remote', conversation: false, code: false, points: [] };
        const agent = this.rewindAgent(p);
        const conversation = isResumable(agent) || agent === 'agy';
        const t = this.transcriptFor(paneId);
        if ('error' in t) return { supported: false, reason: t.error, conversation, code: false, points: [] };
        const cwd = p.foreground_cwd || p.cwd || null;
        const [points, list] = await Promise.all([Promise.resolve().then(() => rewindPoints(t.transcript)), cwd ? this.checkpoints.list(cwd) : []]);
        const agy = agent === 'agy';
        const out = points.map(pt => {
            const w = checkpointWindow(pt);
            const code = !!checkpointFor(list, w.after, w.before);
            // agy puts back the files it changed itself, so it always rewinds both;
            // its conversation alone needs a snapshot of the code to keep.
            const modes: RewindMode[] = agy
                ? ['both', ...(list.length ? (['conversation'] as const) : []), ...(code ? (['code'] as const) : [])]
                : [...(conversation && code ? (['both'] as const) : []), ...(conversation ? (['conversation'] as const) : []), ...(code ? (['code'] as const) : [])];
            return { id: pt.id, text: pt.text, time: pt.time, images: pt.images, code, modes };
        });
        return { supported: conversation || out.some(x => x.code), conversation, code: list.length > 0, agent: agent ?? undefined, points: out };
    }

    /** What rewinding the code to before a message would change (GET /api/herdr/rewind/preview). */
    async rewindPreview(paneId: string, messageId: string): Promise<CheckpointChanges | null> {
        const found = this.rewindTarget(paneId, messageId);
        if (!found.cwd) return null;
        const w = checkpointWindow(found.point);
        const cp = checkpointFor(await this.checkpoints.list(found.cwd), w.after, w.before);
        return cp ? this.checkpoints.changes(found.cwd, cp.tree) : null;
    }

    private rewindTarget(paneId: string, messageId: string) {
        const p = this.paneSession(paneId);
        if (!p) throw new HerdrRpcError('pane_not_found', 'no such pane');
        if (this.remoteAddress(paneId)) throw new HerdrRpcError('unsupported', "chats on another computer can't be rewound yet");
        const t = this.transcriptFor(paneId);
        if ('error' in t) throw new HerdrRpcError(t.error, 'the chat has no session to rewind');
        const points = rewindPoints(t.transcript);
        const index = points.findIndex(x => x.id === messageId);
        if (index < 0) throw new HerdrRpcError('message_not_found', 'that message is not in the chat any more');
        return { p, agent: this.rewindAgent(p), transcript: t.transcript, points, index, point: points[index], cwd: p.foreground_cwd || p.cwd || null };
    }

    /**
     * Rewinds a chat to before one of the user's messages
     * (POST /api/herdr/rewind): the conversation, the code, or both. The
     * conversation goes on in a new session cut before the message; the
     * message comes back for the composer.
     */
    rewind(paneId: string, messageId: string, mode: RewindMode): Promise<HerdrRewindResult> {
        let run = this.rewinding.get(paneId);
        if (run) return run;
        run = this.rewindNow(paneId, messageId, mode).finally(() => {
            this.rewinding.delete(paneId);
            this.restarting.delete(paneId);
            this.hub.kick();
        });
        this.rewinding.set(paneId, run);
        return run;
    }

    private async rewindNow(paneId: string, messageId: string, mode: RewindMode): Promise<HerdrRewindResult> {
        const found = this.rewindTarget(paneId, messageId);
        const { agent, point, cwd } = found;
        const log = (m: string) => console.log(`[herdr] rewind ${paneId}: ${m}`);
        const wantCode = mode !== 'conversation';
        const wantChat = mode !== 'code';
        if (this.paneStatus(paneId) === 'working') throw new HerdrRpcError('agent_busy', `${agent ?? 'the agent'} is working; stop it first`);
        let tree: string | null = null;
        if (wantCode) {
            const w = checkpointWindow(point);
            tree = cwd ? (checkpointFor(await this.checkpoints.list(cwd), w.after, w.before)?.tree ?? null) : null;
            // agy puts its own edits back; a snapshot only adds what it didn't track.
            if (!tree && !(agent === 'agy' && wantChat)) throw new HerdrRpcError('no_checkpoint', 'no snapshot of the code from then');
        }
        if (wantChat && !(isResumable(agent) || agent === 'agy')) throw new HerdrRpcError('unsupported_agent', `${agent ?? 'this agent'} can't be rewound`);
        const result: HerdrRewindResult = { ok: true, text: point.text, images: point.images, conversation: wantChat, code: wantCode };

        if (!wantChat) {
            const r = await this.checkpoints.restore(cwd!, tree!);
            log(`code back to ${tree} (${r.changes.files} files)`);
            return { ...result, files: r.changes.files };
        }

        if (this.sleep.has(paneId)) await this.wakePane(paneId);

        if (agent === 'agy') {
            // agy rewinds its own conversation, and puts back the files it changed since.
            const keep = mode === 'conversation' && cwd ? await this.checkpoints.snapshot(cwd) : null;
            if (mode === 'conversation' && !keep) throw new HerdrRpcError('unsupported', "agy can only rewind its conversation together with its files here");
            await this.agyRewind(paneId, found.points.length - found.index, point.text);
            if (keep) await this.checkpoints.restore(cwd!, keep.tree);
            else if (tree && cwd) await this.checkpoints.restore(cwd, tree);
            log(`agy rewound ${found.points.length - found.index} back (${mode})`);
            return result;
        }

        const file = found.transcript.path;
        const fork = found.transcript.format === 'codex' ? forkCodex(file, point.at) : found.transcript.format === 'pi' ? forkPi(file, point.id) : forkClaude(file, point.at);
        log(`${agent} forked ${path.basename(file)} → ${path.basename(fork.file)}`);
        const deps: RestartDeps = {
            call: (m, q, t) => this.call(m, q, t),
            kill: (pid, signal) => process.kill(pid, signal),
            sleep: ms => new Promise(r => setTimeout(r, ms)),
            log,
            sessionOf: id => this.agySessionOf(id),
        };
        this.restarting.add(paneId);
        let launch: Awaited<ReturnType<typeof sleepAgent>>;
        try {
            launch = await sleepAgent(deps, paneId);
        } catch (err) {
            fs.rmSync(fork.file, { force: true });
            throw err;
        }
        let files: number | undefined;
        if (tree && cwd) files = (await this.checkpoints.restore(cwd, tree)).changes.files;
        // Below the seq the new pi's extension starts at, above the old one's.
        const launchedAt = Date.now();
        await startSession(deps, paneId, { ...launch, session: fork.session });
        // The chat follows the new session now, not once the agent's hook says so.
        const report =
            agent === 'claude'
                ? claudeSessionReport(paneId, fork.sessionId)
                : agent === 'codex'
                  ? { pane_id: paneId, source: 'herdr:codex', agent: 'codex', seq: Date.now() * 1_000_000, agent_session_id: fork.sessionId }
                  : piSessionReport(paneId, fork.sessionId, launchedAt * 1000, agent === 'omp' ? 'omp' : 'pi');
        await this.call('pane.report_agent_session', report, 2_000).catch(err => log(`naming the new session failed: ${err}`));
        log(`${agent} reopened at ${fork.sessionId}${files !== undefined ? `, ${files} files back` : ''}`);
        return { ...result, session_id: fork.sessionId, files };
    }

    /**
     * Branches a chat into a new tab at a message boundary (POST /api/herdr/branch),
     * leaving the original pane untouched. `mode: 'after'` (default) keeps turns
     * through `messageId` (or the whole session when empty / last turn); `mode: 'before'`
     * cuts just before user message `messageId` and returns its text for the composer.
     */
    async branch(paneId: string, messageId: string, mode: 'after' | 'before' = 'after'): Promise<HerdrBranchResult> {
        const p = this.paneSession(paneId);
        if (!p) throw new HerdrRpcError('pane_not_found', 'no such pane');
        if (this.remoteAddress(paneId)) throw new HerdrRpcError('unsupported', "chats on another computer can't be branched yet");
        const agent = this.rewindAgent(p);
        if (!agent || !isResumable(agent) || agent === 'agy') {
            throw new HerdrRpcError('unsupported_agent', `${agent ?? 'this agent'} can't be branched`);
        }
        const t = this.transcriptFor(paneId);
        if ('error' in t) throw new HerdrRpcError(t.error, 'the chat has no session to branch');
        const points = rewindPoints(t.transcript);
        let cutBefore: RewindPoint | null = null;
        let fresh = false;
        let text: string | undefined;
        if (mode === 'before') {
            const idx = points.findIndex(x => x.id === messageId);
            if (idx < 0) throw new HerdrRpcError('message_not_found', 'that message is not in the chat any more');
            text = points[idx].text;
            if (idx === 0) fresh = true;
            else cutBefore = points[idx];
        } else if (messageId) {
            const idx = points.findIndex(x => x.id === messageId);
            if (idx >= 0) {
                if (idx + 1 < points.length) cutBefore = points[idx + 1];
            } else {
                const items = t.transcript.readBefore(-1, Number.MAX_SAFE_INTEGER).items;
                const pos = items.findIndex(x => x.id === messageId);
                if (pos < 0) throw new HerdrRpcError('message_not_found', 'that message is not in the chat any more');
                const nextUser = items.slice(pos + 1).find(x => x.kind === 'user' && !x.queued);
                if (nextUser) cutBefore = points.find(x => x.id === nextUser.id) ?? null;
            }
        }
        const log = (m: string) => console.log(`[herdr] branch ${paneId}: ${m}`);
        const { flags, cwd: liveCwd } = await launchOf((m, q, ms) => this.call(m, q, ms), paneId, agent);
        const cwd = liveCwd || p.foreground_cwd || p.cwd || null;
        const wsId = (p as PaneSession & { workspace_id?: string }).workspace_id ?? (await this.workspaceOfPane(paneId));
        if (!wsId) throw new HerdrRpcError('branch_failed', 'no workspace for this chat');

        const file = t.transcript.path;
        let fork: { session: string; sessionId: string; file: string } | null = null;
        if (!fresh) {
            if (t.transcript.format === 'pi') {
                fork = cutBefore ? forkPi(file, cutBefore.id) : forkPiTail(file);
            } else {
                const cutAt = cutBefore ? cutBefore.at : fs.statSync(file).size;
                fork = t.transcript.format === 'codex' ? forkCodex(file, cutAt) : forkClaude(file, cutAt);
            }
            log(`${agent} forked ${path.basename(file)} → ${path.basename(fork.file)}`);
        }
        let newPane = '';
        try {
            const tabRes = (await this.call('tab.create', { workspace_id: wsId, ...(cwd ? { cwd } : {}), focus: false }, 15_000)) as {
                pane_id?: string;
                tab_id?: string;
                pane?: { pane_id?: string; tab_id?: string };
                tab?: { tab_id?: string; panes?: { pane_id?: string }[]; pane_id?: string };
            };
            newPane = tabRes?.pane_id || tabRes?.pane?.pane_id || tabRes?.tab?.pane_id || tabRes?.tab?.panes?.[0]?.pane_id || '';
            const newTab = tabRes?.tab_id || tabRes?.pane?.tab_id || tabRes?.tab?.tab_id || '';
            if (!newPane) throw new HerdrRpcError('branch_failed', 'could not open a new tab for the branch');
            const launchedAt = Date.now();
            const args = fork ? resumeArgs(agent, flags, fork.session) : flags;
            const startParams = {
                name: `${agent}-${crypto.randomBytes(4).toString('hex')}`,
                kind: agent,
                pane_id: newPane,
                ...(args.length ? { args } : {}),
                timeout_ms: 15_000,
            };
            let started = false;
            let lastErr: unknown;
            for (let attempt = 0; attempt < 30; attempt++) {
                try {
                    await this.call('agent.start', startParams, 25_000);
                    started = true;
                    break;
                } catch (err) {
                    lastErr = err;
                    const msg = err instanceof Error ? err.message : String(err);
                    if (/not an available shell/i.test(msg) && attempt < 29) {
                        await new Promise(r => setTimeout(r, 500));
                        continue;
                    }
                    throw err;
                }
            }
            if (!started) throw lastErr ?? new HerdrRpcError('start_failed', 'agent did not start');
            if (fork) {
                const report =
                    agent === 'claude'
                        ? claudeSessionReport(newPane, fork.sessionId)
                        : agent === 'codex'
                          ? { pane_id: newPane, source: 'herdr:codex', agent: 'codex', seq: Date.now() * 1_000_000, agent_session_id: fork.sessionId }
                          : piSessionReport(newPane, fork.sessionId, launchedAt * 1000, agent === 'omp' ? 'omp' : 'pi');
                await this.call('pane.report_agent_session', report, 2_000).catch(err => log(`naming the branched session failed: ${err}`));
            }
            const srcTabId = (p as PaneSession & { tab_id?: string }).tab_id;
            if (srcTabId && newTab) {
                const srcGroup = this.groups.get(srcTabId);
                if (srcGroup) {
                    const nextGroups = this.groups.set(newTab, srcGroup);
                    this.hub.notify({ type: 'groups', groups: nextGroups });
                }
            }
            this.hub.kick();
            log(`${agent} branched into ${newPane}${fork ? ` (${fork.sessionId})` : ' (fresh)'}`);
            return {
                ok: true,
                pane_id: newPane,
                ...(newTab ? { tab_id: newTab } : {}),
                ...(fork ? { session_id: fork.sessionId } : {}),
                ...(text !== undefined ? { text } : {}),
            };
        } catch (err) {
            if (fork) fs.rmSync(fork.file, { force: true });
            if (newPane) await this.call('pane.close', { pane_id: newPane }, 5_000).catch(() => {});
            throw err;
        }
    }

    /** Drives agy's own /rewind to the message `back` from the end, checking the row it lands on. */
    private async agyRewind(paneId: string, back: number, text: string): Promise<void> {
        const send = (keys: string[]) => this.call('pane.send_keys', { pane_id: paneId, keys });
        const pause = (ms: number) => new Promise(r => setTimeout(r, ms));
        const screen = async () =>
            String(((await this.call('pane.read', { pane_id: paneId, source: 'visible' })) as { read?: { text?: string } })?.read?.text ?? '');
        await send(['ctrl+u']);
        await this.call('pane.send_text', { pane_id: paneId, text: '/rewind' });
        await pause(300);
        await send(['enter']);
        let row: string | null = null;
        for (let waited = 0; waited < 4_000 && row === null; waited += 250) {
            await pause(250);
            row = agySelectedRow(await screen());
        }
        if (row === null) throw new HerdrRpcError('rewind_failed', "agy's rewind list didn't open");
        await send(agyRewindKeys(back));
        await pause(300);
        row = agySelectedRow(await screen());
        if (!row || !agyRowMatches(row, text)) {
            await send(['escape']);
            throw new HerdrRpcError('rewind_failed', "agy's rewind list doesn't show that message where expected");
        }
        await send(['enter']);
        await pause(800);
        // The composer gets the message; agy's own input box stays empty.
        await send(['ctrl+u']);
    }
}

/**
 * Where an agent's screenshots can be: the home folder (not ~/Library,
 * which holds other apps' data such as Messages attachments) and the
 * temporary folders. `p` is already resolved, so a link can't lead out.
 */
export function imagePathAllowed(p: string, home = os.homedir(), tmp = os.tmpdir(), extraAllowed: string[] = []): boolean {
    const real = (dir: string) => {
        try {
            return fs.realpathSync(dir);
        } catch {
            return dir;
        }
    };
    const inside = (dir: string) => p.startsWith(dir.endsWith(path.sep) ? dir : dir + path.sep);
    if (extraAllowed.some(dir => dir && inside(real(dir)))) return true;
    const h = real(home);
    if (inside(h)) return !inside(path.join(h, 'Library'));
    return [tmp, '/tmp', '/private/tmp', '/private/var/folders'].map(real).some(inside);
}

let service: HerdrService | null = null;
let serviceOptions: HerdrOptions | null = null;
let servicesOpenedFile: string | null = null;

/** The chats the personal agent follows, for /api/personal/runs; none when herdr isn't set up or running. */
/**
 * Whether coding work can go to herdr on this Mac: Use Herdr is on, and it
 * answers, or Herdr Core is installed and `alma herdr` starts it. Otherwise
 * coding work isn't routed to it.
 */
export function herdrAvailable(): boolean {
    if (!service) return goHerdrState()?.available ?? false;
    // Settings → General → Use Herdr off: a herdr still running (the user's
    // own, for pi) kept taking coding work (Discord: humorce).
    if (!service.herdrWanted()) return false;
    if (service.hub.isOnline()) return true;
    // A core that failed to start last time: the work is done here instead.
    return !!service.setup?.binary() && !service.setup.state().error;
}

/** herdr agents at work on this machine (the self-updater's restart waits for them). */
export function herdrWorkingAgents(): number {
    if (!service) return goHerdrState()?.working ?? 0;
    const panes = (service?.hub.currentSnapshot() as { panes?: { agent_status?: string | null }[] } | null)?.panes;
    return Array.isArray(panes) ? panes.filter(p => p?.agent_status === 'working').length : 0;
}

interface GoHerdrState {
    available: boolean;
    working: number;
}

/** How often Go is asked, and how old a copy may be before a read asks again. */
const GO_HERDR_STATE_MS = 5_000;

let goHerdr: { ask: () => Promise<unknown>; state: GoHerdrState | null; at: number; asking: boolean } | null = null;
let goHerdrTimer: ReturnType<typeof setInterval> | null = null;

/**
 * G144: herdr on the Go server (ALMA_GO_HERDR=1) leaves this process no
 * service, so herdrAvailable() (the herdr and board skills' offer gates)
 * said no and herdrWorkingAgents() (the self-updater's wait) none. They
 * read what Go last said (server-go g144_herdrstate.go), asked every few
 * seconds and again when a read finds it old. null stops asking.
 */
export function setGoHerdrState(ask: (() => Promise<unknown>) | null): void {
    if (goHerdrTimer) clearInterval(goHerdrTimer);
    goHerdrTimer = null;
    goHerdr = ask ? { ask, state: null, at: 0, asking: false } : null;
    if (!goHerdr) return;
    refreshGoHerdr();
    goHerdrTimer = setInterval(refreshGoHerdr, GO_HERDR_STATE_MS);
    goHerdrTimer.unref?.();
}

function refreshGoHerdr(): void {
    const g = goHerdr;
    if (!g || g.asking) return;
    g.asking = true;
    g.ask()
        .then(v => {
            const o = v as Partial<GoHerdrState> | null;
            if (o && typeof o.available === 'boolean' && typeof o.working === 'number') {
                g.state = { available: o.available, working: o.working };
                g.at = Date.now();
            }
        })
        .catch(() => {})
        .finally(() => {
            g.asking = false;
        });
}

/** A socket to Go's /ws/herdr, as the ws package's WebSocket has it. */
export interface GoHerdrSocket {
    on(event: 'message', listener: (data: unknown) => void): unknown;
    on(event: 'close', listener: () => void): unknown;
    on(event: 'error', listener: (err: Error) => void): unknown;
    close(): void;
}

/** Waits between Go's /ws/herdr closing and the next try, growing to the last. */
const GO_BOARD_RETRY_MS = [1_000, 2_000, 5_000, 10_000, 30_000];

let goHerdrOptions: HerdrOptions | null = null;
interface GoBoard {
    connect: () => GoHerdrSocket;
    ws: GoHerdrSocket | null;
    online: boolean;
    snapshot: unknown;
    listeners: Set<(message: HerdrHubMessage) => void>;
    retry: ReturnType<typeof setTimeout> | null;
    failures: number;
    host: BoardHerdrHost;
}
let goBoard: GoBoard | null = null;

/**
 * G145: boardHerdrHost() with herdr on the Go server (ALMA_GO_HERDR=1).
 * The boards, swarms and leads found no host, so none of them could start
 * or follow a chat. Their calls go to Go (`ask`, server-go
 * herdr/board_bridge.go); what the hub says (online, snapshots, status
 * changes) comes on Go's /ws/herdr (`connect`), kept open while set. null
 * stops.
 */
export function setGoHerdrBoard(o: { ask: (body: Record<string, unknown>) => Promise<unknown>; connect: () => GoHerdrSocket } | null): void {
    const old = goBoard;
    goBoard = null;
    if (old?.retry) clearTimeout(old.retry);
    try {
        old?.ws?.close();
    } catch {
        /* closing */
    }
    if (!o) return;
    const value = async (body: Record<string, unknown>): Promise<unknown> => {
        const r = (await o.ask(body)) as { value?: unknown; error?: { rpc?: boolean; code?: unknown; message?: unknown } } | null;
        if (r?.error) {
            const message = typeof r.error.message === 'string' ? r.error.message : String(r.error.message);
            throw r.error.rpc ? new HerdrRpcError(String(r.error.code), message) : new Error(message);
        }
        return r?.value ?? null;
    };
    const orNull = <T>(p: Promise<unknown>): Promise<T | null> => p.then(v => (v ?? null) as T | null).catch(() => null);
    const g: GoBoard = {
        connect: o.connect,
        ws: null,
        online: false,
        snapshot: null,
        listeners: new Set(),
        retry: null,
        failures: 0,
        host: {
            online: () => g.online,
            ensureOnline: () => value({ op: 'ensureOnline' }).then(v => v === true, () => false),
            snapshot: () => g.snapshot,
            join: listener => {
                g.listeners.add(listener);
                return () => g.listeners.delete(listener);
            },
            start: (body, followTask) => value({ op: 'start', body, ...(followTask !== undefined ? { followTask } : {}) }) as Promise<TaskResult>,
            call: (method, params, timeoutMs) => value({ op: 'call', method, params, ...(timeoutMs !== undefined ? { timeoutMs } : {}) }),
            lastReply: pane => orNull<string>(value({ op: 'lastReply', pane })),
            messages: (pane, limit) => orNull<{ role: string; text: string }[]>(value({ op: 'messages', pane, limit })),
            sessionFile: pane => orNull<string>(value({ op: 'sessionFile', pane })),
            mainThread: () => goHerdrOptions?.mainThread?.() ?? null,
        },
    };
    goBoard = g;
    connectGoBoard(g);
}

function connectGoBoard(g: GoBoard): void {
    g.retry = null;
    if (goBoard !== g) return;
    let ws: GoHerdrSocket;
    try {
        ws = g.connect();
    } catch (err) {
        console.warn('[herdr] Go herdr events:', err instanceof Error ? err.message : err);
        retryGoBoard(g);
        return;
    }
    g.ws = ws;
    ws.on('message', data => {
        if (goBoard !== g || g.ws !== ws) return;
        let message: HerdrHubMessage;
        try {
            message = JSON.parse(String(data)) as HerdrHubMessage;
        } catch {
            return;
        }
        g.failures = 0;
        if (message.type === 'herdr') g.online = message.online === true;
        else if (message.type === 'snapshot') g.snapshot = message.snapshot;
        for (const l of [...g.listeners]) {
            try {
                l(message);
            } catch (err) {
                console.warn('[herdr] Go herdr event listener:', err instanceof Error ? err.message : err);
            }
        }
    });
    ws.on('error', () => {});
    ws.on('close', () => {
        if (goBoard !== g || g.ws !== ws) return;
        g.ws = null;
        g.online = false;
        retryGoBoard(g);
    });
}

function retryGoBoard(g: GoBoard): void {
    if (goBoard !== g || g.retry) return;
    const wait = GO_BOARD_RETRY_MS[Math.min(g.failures, GO_BOARD_RETRY_MS.length - 1)];
    g.failures++;
    g.retry = setTimeout(() => connectGoBoard(g), wait);
    g.retry.unref?.();
}

/** Go's herdr state, null with herdr here or before Go's first answer. */
function goHerdrState(): GoHerdrState | null {
    const g = goHerdr;
    if (!g) return null;
    if (Date.now() - g.at > GO_HERDR_STATE_MS) refreshGoHerdr();
    return g.state;
}

/**
 * Why a herdr chat is not followed for the conversation that handed it over,
 * or null when it is. A command run without ALMA_THREAD_ID (an ACP agent's,
 * before Alma put it in their env) looked like a conversation that does not
 * follow chats, and `alma herdr new` said nothing about it (Discord: jplay0647).
 */
export function followRefusal(thread: string | undefined, follower: string | null): { code: 'missing_thread' | 'not_followed'; message: string } | null {
    if (!thread)
        return {
            code: 'missing_thread',
            message: 'missing ALMA_THREAD_ID: this command was not run from an Alma conversation, so no conversation can follow the chat',
        };
    if (!follower) return { code: 'not_followed', message: `only the personal agent's conversations follow herdr chats (this is ${thread})` };
    return null;
}

/** The fewest minutes `--nudge-after` takes: idle chats are looked at every five. */
const MIN_NUDGE_MINUTES = 5;

/**
 * The options `alma herdr follow` gives a watch: how long a stopped chat sits
 * still before it is checked on, at most how many check-ons, and the project
 * its follow-ups' threads go in (Discord: lioders).
 */
export function followOptions(
    b: Record<string, unknown>,
    projectOf?: (idOrName: string) => string | null
): HerdrWatchOptions | { error: { code: string; message: string } } {
    const bad = (message: string) => ({ error: { code: 'bad_request', message } });
    const out: HerdrWatchOptions = {};
    if (b.nudge_after !== undefined && b.nudge_after !== null && b.nudge_after !== '') {
        const m = Number(b.nudge_after);
        if (!Number.isFinite(m) || m < MIN_NUDGE_MINUTES) return bad(`--nudge-after takes minutes, at least ${MIN_NUDGE_MINUTES}`);
        out.nudgeMs = Math.round(m * 60_000);
    }
    if (b.max_nudges !== undefined && b.max_nudges !== null && b.max_nudges !== '') {
        const n = Number(b.max_nudges);
        if (!Number.isInteger(n) || n < 0) return bad('--max-nudges takes a whole number, 0 for never');
        out.maxNudges = n;
    }
    const project = typeof b.project === 'string' ? b.project.trim() : '';
    if (project) {
        const id = projectOf?.(project) ?? null;
        if (!id) return { error: { code: 'project_not_found', message: `no project "${project}"` } };
        out.projectId = id;
    }
    return out;
}

export function followedHerdrChats(): FollowedHerdrChat[] {
    try {
        return service?.followed() ?? [];
    } catch (err) {
        console.warn('[herdr] listing followed chats failed:', err);
        return [];
    }
}

const wslHomes = new Map<string, string | null>();

/** A WSL distro's user's home, asked once (Windows only); null when it won't say. */
function wslHomeOf(distro: string): string | null {
    if (!wslHomes.has(distro)) {
        let home: string | null = null;
        try {
            const out = execFileSync('wsl.exe', ['-d', distro, '-e', 'sh', '-c', 'printf %s "$HOME"'], { timeout: 5000, windowsHide: true, encoding: 'utf8' });
            home = out.trim().startsWith('/') ? out.trim() : null;
        } catch {}
        wslHomes.set(distro, home);
    }
    return wslHomes.get(distro) ?? null;
}

function clampInt(raw: unknown, fallback: number, lo: number, hi: number): number {
    const n = Number.parseInt(String(raw ?? ''), 10);
    return Number.isFinite(n) ? Math.min(hi, Math.max(lo, n)) : fallback;
}

/**
 * POST /api/herdr/rpc after its method checks: the call, its answer (status
 * and body), and what runs once that answer is sent. Shared with the Go
 * server's bridge (go-b33-bridge.ts), so the two cannot drift.
 */
async function herdrPhoneCall(svc: HerdrService, method: string, params: unknown): Promise<{ status: number; body: unknown; after?: () => void }> {
    try {
        // agent.wait and prompt --wait can block for minutes; the phone's
        // own timeout decides.
        const result = await svc.call(method, withTypedFolder(method, params) ?? {}, 10 * 60_000);
        return {
            status: 200,
            body: { result: result ?? null },
            after: () => {
                if (!/\.(read|get|list)$/.test(method)) svc.hub.kick();
                // Typed into a pane someone is watching: show the echo now, not at the next tick.
                if (INPUT_METHODS.has(method)) {
                    const pane = (params as { pane_id?: unknown } | null | undefined)?.pane_id;
                    svc.used(pane);
                    svc.typed(pane);
                    nudgeScreens(pane);
                }
            },
        };
    } catch (err) {
        const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
        return { status: e.code === 'herdr_unavailable' ? 502 : 200, body: { error: { code: e.code, message: e.message } } };
    }
}

/** go-bridge(b33): the Go server's POST /api/herdr/rpc, after Go checked the method. */
export async function herdrPhoneRpcForGo(method: string, params: unknown): Promise<{ status: number; body: unknown; after?: () => void } | null> {
    if (!service) return null;
    return herdrPhoneCall(service, method, params);
}

/**
 * go-bridge(b62): the folder of a pane, for the Go server's commands and
 * files routes; null before the herdr routes are registered.
 */
export function herdrPaneCwdForGo(pane: string): { cwd: string | null } | null {
    if (!service) return null;
    return { cwd: service.cwdOf(pane) };
}

/**
 * go-bridge(b83): which session file the agent in a pane writes, for the Go
 * GET /api/herdr/chat and /api/herdr/subagent (finding it needs the hub's
 * snapshot, which is Node's). Null before the herdr routes are registered.
 */
export function herdrTranscriptForGo(pane: string): { error: string } | { path: string; format: string; sessionId: string } | null {
    if (!service) return null;
    const found = service.transcriptFor(pane);
    // What a Codex pane's lookup tried is Node's to say: the Go routes hand
    // that request back, so the empty chat still gets it.
    if ('error' in found) return found.detail ? null : { error: found.error };
    return { path: found.transcript.path, format: found.transcript.format, sessionId: found.sessionId };
}

/**
 * go-bridge(b77): the mute list the Go server wrote; false before the herdr
 * routes are registered (the service reads the file when it starts).
 */
export function herdrMutesForGo(list: HerdrMuteList): boolean {
    if (!service) return false;
    service.mutes.replace(list);
    return true;
}

/**
 * go-bridge: the pin lists the Go server wrote, sent on to every client on
 * /ws/herdr; false before the herdr routes are registered (the service
 * reads the files when it starts).
 */
export function herdrPinsForGo(tabs: string[], workspaces?: string[]): boolean {
    if (!service) return false;
    service.pins.replace(tabs, workspaces);
    service.hub.notify({ type: 'pins', tabs: service.pins.list(), workspaces: service.pins.listWorkspaces() });
    return true;
}

/**
 * go-bridge: the thread groups map the Go server wrote, sent on to every client
 * on /ws/herdr.
 */
export function herdrGroupsForGo(groups: unknown): boolean {
    if (!service) return false;
    service.groups.replace(groups);
    service.hub.notify({ type: 'groups', groups: service.groups.list() });
    return true;
}

/**
 * go-bridge: the later tabs map the Go server wrote, sent on to every client
 * on /ws/herdr.
 */
export function herdrLaterForGo(tabs: unknown): boolean {
    if (!service) return false;
    service.later.replace(tabs);
    service.hub.notify({ type: 'later', tabs: service.later.list() });
    return true;
}

/** open-url's page in this computer's Chrome (B100): null when the Chrome
 *  Relay is not connected. chrome-live keeps the tab for a viewer of
 *  /ws/chrome; herdr on Go asks here too (go-bridge(herdr-chrome-open)). */
export async function chromeOpenHere(url: string): Promise<{ tabId: unknown } | null> {
    const { chromeRelayManager } = await import('../tools/chromeRelayManager');
    if (!chromeRelayManager.isConnected()) return null;
    const { openChromeTab } = await import('../chrome-live');
    return { tabId: await openChromeTab(chromeRelayManager, url) };
}

/**
 * go-bridge(b88): the herdr service state the Go server's info, workspaces,
 * live-activity, task, follow, answer and restart-agent routes read and
 * change (server-go/PLAN.md "B88"): the hub (online, snapshot, call, kick),
 * the followed chats, the Live Activity registration and the conversation
 * options. Go runs the routes' logic. Null before the herdr routes are
 * registered.
 */
export function herdrB88ForGo() {
    const svc = service;
    const options = serviceOptions;
    if (!svc || !options) return null;
    return {
        online: () => svc.hub.isOnline(),
        whyOffline: () => svc.hub.whyOffline() ?? null,
        host: () => macDisplayName(),
        snapshot: () => svc.hub.currentSnapshot(),
        followed: () => svc.watches.all().map(w => w.paneId),
        call: (method: string, params: unknown, timeoutMs?: number) => svc.call(method, params, timeoutMs),
        kick: () => svc.hub.kick(),
        /** POST /api/herdr/restart-agent in Go: the pane's agent exit is the restart's, not one to note (noteAgentExits). */
        restarting: (pane: string, on: boolean) => {
            if (on) svc.restarting.add(pane);
            else svc.restarting.delete(pane);
        },
        /** GET /api/herdr/prs and POST /api/herdr/pr/merge (Go's herdr/prs.go): this computer's panes and their folders. */
        localPanes: () => svc.localPaneCwds(),
        localCwdOf: (pane: string) => svc.localCwdOf(pane),
        watch: (w: Omit<HerdrTaskWatch, 'stops' | 'startedAt' | 'activeAt' | 'stalled'>) => svc.watches.watch(w),
        unwatch: (pane: string) => svc.watches.unwatch(pane),
        /** Whether chats are followed at all (onTaskStopped), and who follows for `thread`. */
        follows: () => !!options.onTaskStopped,
        followerOf: (thread: string) => (options.onTaskStopped ? (options.followerOf?.(thread) ?? null) : null),
        turnAttachments: options.turnAttachments ?? null,
        registerActivity: (token: string, environment: 'development' | 'production') => {
            svc.activity.register({ token, environment }, svc.hub.currentSnapshot());
            svc.nameActivityTurns(svc.hub.currentSnapshot());
        },
        unregisterActivity: (token: string | undefined) => svc.activity.unregister(token),
        /** Herdr Core's setup (B100): null in a session without one. */
        setup: svc.setup
            ? {
                  state: () => svc.setupState(),
                  install: async () => (await svc.setup!.install()) && (await svc.waitOnline()),
                  start: () => svc.ensureOnline(),
              }
            : null,
        /** This computer's windows for open-url (B100), front first; null without the screen helper. */
        windows: async () => {
            const { computerUseManager } = await import('../tools/computerUseManager');
            return computerUseManager.isAvailable() ? (await computerUseManager.screenWindows({ icons: false, thumb_width: 0 })).windows : null;
        },
        /** open-url's page in this computer's Chrome (B100): null when the Chrome Relay is not connected. */
        chromeOpen: chromeOpenHere,
    };
}

export type HerdrB88Ops = NonNullable<ReturnType<typeof herdrB88ForGo>>;

/**
 * Hands a task to a herdr chat (POST /api/herdr/task, and the boards'
 * cards): continues free chat `pane`, or opens a new one in `workspace` /
 * `cwd`. A task from a conversation the personal agent follows is followed
 * until it is over; `followTask` is what that watch is told the task is.
 */
async function startHerdrTask(
    svc: HerdrService,
    options: HerdrOptions,
    openedFile: string,
    b: Record<string, unknown>,
    followTask?: string
): Promise<{ result: TaskResult; line: string; followed: boolean; notFollowed?: { code: string; message: string } }> {
    const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
    const agent = str(b.agent);
    const resolvedAgent = (agent as TaskAgent | undefined) ?? defaultAgentOf(options);
    const pane = str(b.pane);
    const cwd = str(b.cwd);
    let args = Array.isArray(b.args) && b.args.every(a => typeof a === 'string') ? (b.args as string[]) : undefined;
    const effort = str(b.reasoningEffort) ?? str(b.reasoning_effort);
    if (!pane && effort) {
        const cacheFile = options.dataDir ? path.join(options.dataDir, 'agent-models-cache.json') : undefined;
        const extra = effortLaunchArgs(resolvedAgent, effort, {
            args,
            roots: { cwd: cwd && path.isAbsolute(cwd) ? cwd : undefined, cacheFile },
        });
        if (extra.length) args = [...(args ?? []), ...extra];
    }
    // The images (and other files) the user sent with this request: the
    // agent must get their paths, or it never knows they exist. herdr
    // runs on this Mac, so a local path is one it can Read.
    let text = typeof b.text === 'string' ? b.text : '';
    const fromThread = str(b.thread_id);
    if (text.trim() && fromThread && options.turnAttachments) {
        try {
            text = appendAttachmentPaths(text, await options.turnAttachments(fromThread, str(b.message_id)));
        } catch (err) {
            console.warn('[herdr] task attachments:', err instanceof Error ? err.message : err);
        }
    }
    const result = await sendTask(
        {
            call: (m, p, t) => svc.call(m, p, t),
            snapshot: () => svc.hub.currentSnapshot(),
            sleep: ms =>
                new Promise(r => {
                    svc.hub.kick();
                    setTimeout(r, ms);
                }),
            opened: id => markOpened(openedFile, id),
            codexNoDaemon: probeCodexNoDaemon,
            skipPermissions: () => options.skipPermissions?.() ?? false,
            isDir: p => {
                try {
                    return fs.statSync(p).isDirectory();
                } catch {
                    return false;
                }
            },
            hostDir: wslFolderHere,
        },
        {
            text,
            pane,
            workspace: str(b.workspace),
            cwd,
            agent: resolvedAgent,
            title: str(b.title),
            ...(args ? { args } : {}),
            ...(b.new_workspace === true || b.newWorkspace === true ? { newWorkspace: true } : {}),
            ...(b.worktree === true ? { worktree: true } : {}),
            ...(str(b.caller_workspace) ?? str(b.callerWorkspace) ? { callerWorkspace: str(b.caller_workspace) ?? str(b.callerWorkspace) } : {}),
            ...(str(b.caller_pane) ?? str(b.callerPane) ? { callerPane: str(b.caller_pane) ?? str(b.callerPane) } : {}),
            ...(str(b.parent_pane) ? { parentPane: str(b.parent_pane)!.replace(/^herdr:/, '') } : {}),
        }
    );
    const thread = str(b.thread_id);
    // An empty new chat has no task to follow.
    const follower = thread && text.trim() && options.onTaskStopped ? (options.followerOf?.(thread) ?? null) : null;
    if (follower)
        svc.watches.watch({
            paneId: result.pane_id,
            threadId: follower,
            task: followTask ?? text,
            workspace: result.workspace,
            workspaceId: result.workspace_id,
            agent: result.agent,
        });
    svc.hub.kick();
    // Not following a task it was handed: say why, so the caller can tell the user.
    const notFollowed = text.trim() && options.onTaskStopped ? followRefusal(thread, follower) : null;
    return { result, line: taskLine(result), followed: !!follower, ...(notFollowed ? { notFollowed } : {}) };
}

/** What the boards (electron/board) need of herdr; null before the herdr routes are registered. */
export interface BoardHerdrHost {
    online(): boolean;
    ensureOnline(): Promise<boolean>;
    snapshot(): unknown;
    /** Status changes and snapshots, as the hub sends them. */
    join(listener: (message: HerdrHubMessage) => void): () => void;
    /** Starts a task (see startHerdrTask); throws HerdrRpcError. */
    start(
        body: {
            text: string;
            pane?: string;
            workspace?: string;
            cwd?: string;
            agent?: string;
            title?: string;
            thread_id?: string;
            args?: string[];
            reasoningEffort?: string;
            new_workspace?: boolean;
            newWorkspace?: boolean;
            caller_workspace?: string;
            caller_pane?: string;
            no_group?: boolean;
        },
        followTask?: string
    ): Promise<TaskResult>;
    /** One herdr socket call (the swarm closes and renames its members' tabs). */
    call(method: string, params: unknown, timeoutMs?: number): Promise<unknown>;
    /** A chat's final words in its latest turn, or null. */
    lastReply(paneId: string): Promise<string | null>;
    /** A chat's latest user and assistant lines, oldest first, or null. */
    messages(paneId: string, limit: number): Promise<{ role: string; text: string }[] | null>;
    /** The session file (session.jsonl) a chat is read from, or null. */
    sessionFile(paneId: string): Promise<string | null>;
    /** The personal agent's main conversation (the follower of a board's chats), or null. */
    mainThread(): string | null;
    /** Archives a chat (its tab closes; Past chats can open it again). */
    archive?(paneId: string): Promise<unknown>;
}

export function boardHerdrHost(): BoardHerdrHost | null {
    const svc = service;
    const options = serviceOptions;
    const openedFile = servicesOpenedFile;
    if (!svc) return goBoard?.host ?? null;
    if (!options || !openedFile) return null;
    return {
        online: () => svc.hub.isOnline(),
        ensureOnline: () => svc.ensureOnline(),
        snapshot: () => svc.hub.currentSnapshot(),
        join: listener => svc.hub.join(listener).leave,
        start: async (body, followTask) => (await startHerdrTask(svc, options, openedFile, body, followTask)).result,
        lastReply: paneId => svc.lastReplyOf(paneId),
        messages: (paneId, limit) => svc.messagesOf(paneId, limit),
        sessionFile: paneId => svc.sessionFileOf(paneId),
        call: (method, params, timeoutMs) => svc.call(method, params, timeoutMs),
        mainThread: () => options.mainThread?.() ?? null,
        archive: paneId => svc.archivePane(paneId),
    };
}

/** The agent for a new chat when the request names none; a failing setting read means Claude Code. */
export function defaultAgentOf(options: Pick<HerdrOptions, 'defaultAgent'>): TaskAgent {
    try {
        return options.defaultAgent?.() ?? 'claude';
    } catch (err) {
        console.warn('[herdr] default agent:', err instanceof Error ? err.message : err);
        return 'claude';
    }
}

/**
 * Writes Alma's skills (alma-send-file, alma-swarm) into the coding agents'
 * skills folders, or with `on` false takes away the copies Alma wrote; a
 * copy the user made their own stays either way. A skill in `off` (turned
 * off on its own, send-skill.ts agentSkillsOff) is taken away too.
 */
export function syncAgentSkills(on: boolean, dirs?: string[], off: readonly string[] = []): string[] {
    // pi/omp's extension that shows replies as they are written (pi-live.ts), with the skills' setting; not when a test names the folders.
    const pi = dirs ? [] : syncPiLiveExtensions(on);
    const done = syncSkills(on, dirs ?? [...agentSkillDirs(), ...agySkillDirs()], off);
    return [...done, ...pi];
}

function syncSkills(on: boolean, dirs: string[], off: readonly string[]): string[] {
    // alma-computer-use only where Alma's helper runs (macOS).
    const cu = process.platform === 'darwin';
    const skills: [string, () => string[]][] = [
        [SEND_SKILL_NAME, () => installSendSkill(dirs)],
        [SWARM_SKILL_NAME, () => installManagedSkill(SWARM_SKILL_NAME, SWARM_SKILL, dirs)],
        [LEAD_SKILL_NAME, () => installManagedSkill(LEAD_SKILL_NAME, LEAD_SKILL, dirs)],
        [LEGION_SKILL_NAME, () => installManagedSkill(LEGION_SKILL_NAME, LEGION_SKILL, dirs)],
        [CU_SKILL_NAME, () => (cu ? installManagedSkill(CU_SKILL_NAME, CU_SKILL, dirs) : [])],
    ];
    return skills.flatMap(([name, install]) => (on && !off.includes(name) ? install() : on && name === CU_SKILL_NAME && !cu ? [] : removeManagedSkill(name, dirs)));
}

export function registerHerdrRoutes(app: Application, options: HerdrOptions): void {
    // G136: Go's runtime owns herdr (server-go g136_herdrgo.go), so no second service reads it.
    if (process.env.ALMA_GO_HERDR === '1') {
        goHerdrOptions = options;
        return;
    }
    const svc = (service = new HerdrService(options));
    serviceOptions = options;
    // send-skill.ts: agents in herdr panes learn `alma send file`, unless the user turned it off.
    setTimeout(() => {
        let on = true;
        let off: string[] = [];
        try {
            on = options.agentSkills?.() ?? true;
            off = options.agentSkillsOff?.() ?? [];
        } catch (err) {
            console.warn('[herdr] agent skills setting:', err instanceof Error ? err.message : err);
        }
        if (on) syncAgentSkills(true, undefined, off);
    }, 0);
    const prs = new HerdrPRs();
    const landed = new HerdrLandedCache();
    // A pane on another of hc's machines: its folder is read there (machine.exec).
    const projectIcons = new HerdrProjectIcons(undefined, machine => (!machine ? localFiles : svc.core ? machineFiles(svc.core.machineExec, machine) : null));
    // Workspaces `alma herdr new` opened itself (Go's task route adds to it too).
    const openedFile = path.join(options.dataDir, 'opened-workspaces.json');
    servicesOpenedFile = openedFile;

    app.get('/api/herdr/info', async (_req: Request, res: Response) => {
        const info: Record<string, unknown> = { online: svc.hub.isOnline(), host: macDisplayName() };
        if (!svc.hub.isOnline()) info.offline_reason = svc.hub.whyOffline();
        try {
            info.herdr = await svc.call('ping', {}, 3_000);
        } catch (err) {
            info.herdr_error = err instanceof Error ? err.message : String(err);
        }
        res.json(info);
    });

    // Herdr Core: where setting it up stands, installing it (the user's
    // click), and starting it.
    app.get('/api/herdr/setup', (_req: Request, res: Response) => {
        res.json({ online: svc.hub.isOnline(), ...(svc.setup?.state() ?? { phase: 'unsupported' }) });
    });

    app.post('/api/herdr/setup/install', async (_req: Request, res: Response) => {
        if (!svc.setup) return res.status(400).json({ error: { code: 'unsupported', message: 'not available in this session' } });
        const ok = (await svc.setup.install()) && (await svc.waitOnline());
        res.status(ok ? 200 : 502).json({ online: svc.hub.isOnline(), ...svc.setup.state() });
    });

    app.post('/api/herdr/setup/start', async (_req: Request, res: Response) => {
        if (!svc.setup) return res.status(400).json({ error: { code: 'unsupported', message: 'not available in this session' } });
        const ok = await svc.ensureOnline();
        res.status(ok ? 200 : 502).json({ online: svc.hub.isOnline(), ...svc.setup.state() });
    });

    // A first look at the agents on a computer with nothing set up:
    // Herdr Core and a coding agent, installed and started in one go
    // (onboard). Progress and failures go out on /ws/herdr as `setup`.
    // {agents?: [kind…]}: the agents to install; by default Claude Code
    // when the computer has none.
    app.post('/api/herdr/setup/onboard', async (req: Request, res: Response) => {
        if (!svc.setup || !svc.agentSetup) return res.status(400).json({ error: { code: 'unsupported', message: 'not available in this session' } });
        const raw = (req.body as { agents?: unknown } | undefined)?.agents;
        const agents = Array.isArray(raw) ? raw.filter((k): k is string => typeof k === 'string') : undefined;
        const ok = await svc.onboard(agents);
        res.status(ok ? 200 : 502).json({ online: svc.hub.isOnline(), ...svc.setupState() });
    });

    // One coding agent installed with its vendor's installer (agent-setup.ts),
    // or a finished/failed one taken off the list (dismiss).
    app.post('/api/herdr/agents/install', async (req: Request, res: Response) => {
        if (!svc.agentSetup) return res.status(400).json({ error: { code: 'unsupported', message: 'not available in this session' } });
        const kind = String((req.body as { kind?: unknown } | undefined)?.kind ?? '');
        if (!svc.agentSetup.recipe(kind)) return res.status(400).json({ error: { code: 'unsupported', message: `Alma can't install "${kind}" on this computer` } });
        const ok = await svc.agentSetup.install(kind);
        const state = svc.agentSetup.states().find(s => s.kind === kind);
        res.status(ok ? 200 : 502).json({ ok, agent: state });
    });

    app.post('/api/herdr/agents/dismiss', (req: Request, res: Response) => {
        if (!svc.agentSetup) return res.status(400).json({ error: { code: 'unsupported', message: 'not available in this session' } });
        svc.agentSetup.dismiss(String((req.body as { kind?: unknown } | undefined)?.kind ?? ''));
        res.json({ ok: true });
    });

    // Archived chats (archive.ts): tabs the user archived, kept to open
    // again. The count goes out on /ws/herdr as `archived`.
    const herdrError = (res: Response, err: unknown) => {
        const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
        res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
    };
    app.get('/api/herdr/archive', (_req: Request, res: Response) => {
        // `enabled: false`: apps from before auto-archive was removed read a
        // missing switch as on.
        res.json({ settings: { ...svc.archive.settings(), enabled: false }, chats: [...svc.archive.list(), ...svc.pastChats()] });
    });

    // Read-only preview of an archived chat's transcript on disk without
    // starting a terminal or changing archived status.
    const findArchivedTranscript = (req: Request, res: Response): { transcript: HerdrTranscript; sessionId: string } | null => {
        const id = String(req.query.id ?? '');
        const chat = id ? (svc.archive.get(id) ?? (isPastId(id) ? svc.pastChats().find(c => c.id === id) : undefined)) : undefined;
        if (!chat) {
            res.status(404).json({ error: { code: 'not_found', message: 'no such archived chat' } });
            return null;
        }
        const where = chat.cwd || chat.folder || undefined;
        const found = svc.transcriptForSession(chat.agent, chat.session, where);
        if ('error' in found) {
            res.json({ error: { code: found.error, message: 'no chat transcript for this archived chat' } });
            return null;
        }
        return found;
    };

    app.get('/api/herdr/archive/chat', (req: Request, res: Response) => {
        const found = findArchivedTranscript(req, res);
        if (!found) return;
        const before = req.query.before !== undefined ? Number.parseInt(String(req.query.before), 10) : -1;
        try {
            if (found.transcript.format === 'agy') found.transcript.agyIndexed(agyIndexEntry(found.transcript.path));
            const page = found.transcript.readBefore(Number.isFinite(before) ? before : -1, clampInt(req.query.limit, 60, 1, 400));
            if (found.transcript.format === 'claude') settleBackgroundSubagents(found.transcript.path, page.items);
            const settings = found.transcript.agentSettings();
            const branch = found.transcript.agyBranch();
            res.json({
                session_id: branch ? `${found.sessionId}~${branch}` : found.sessionId,
                page,
                settings,
                home: os.homedir(),
                file: found.transcript.path,
            });
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    app.get('/api/herdr/archive/subagent', (req: Request, res: Response) => {
        const found = findArchivedTranscript(req, res);
        if (!found) return;
        const pi = found.transcript.format === 'pi';
        const tool = String(req.query.tool ?? '');
        const agent = pi ? findPiSubagent(found.transcript.path, tool) : findClaudeSubagent(found.transcript.path, tool);
        if (!agent) return res.json({ error: { code: 'subagent_not_found', message: 'no transcript for this subagent' } });
        const before = req.query.before !== undefined ? Number.parseInt(String(req.query.before), 10) : -1;
        try {
            const sub = pi ? new HerdrTranscript(agent.file, svc.images, false, 'pi') : new HerdrTranscript(agent.file, svc.images, true);
            const page = sub.readBefore(Number.isFinite(before) ? before : -1, clampInt(req.query.limit, 200, 1, 400));
            res.json({ agent: { type: agent.agentType, description: agent.description, finished: agent.finished }, page });
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    app.put('/api/herdr/archive/settings', (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        const change: Partial<ArchiveSettings> = {};
        // enabled / max_tabs / idle_hours (auto-archive, removed) are ignored.
        if (typeof b.sleep_enabled === 'boolean') change.sleep_enabled = b.sleep_enabled;
        if (typeof b.sleep_minutes === 'number') change.sleep_minutes = b.sleep_minutes;
        if (typeof b.reap_enabled === 'boolean') change.reap_enabled = b.reap_enabled;
        if (typeof b.reap_minutes === 'number') change.reap_minutes = b.reap_minutes;
        // A time picked for idle chats is task chats' too (Discord: ylorn); reap_minutes given with it wins.
        else if (typeof b.sleep_minutes === 'number') change.reap_minutes = b.sleep_minutes;
        res.json({ settings: { ...svc.archive.setSettings(change), enabled: false } });
        void svc.sweepSleep();
    });

    // Sleeping chats (sleep.ts): {pane} quits its agent now and keeps the tab; wake starts it again.
    app.get('/api/herdr/sleeping', (_req: Request, res: Response) => {
        res.json({ panes: svc.sleep.list().filter(p => p.asleep) });
    });
    app.post('/api/herdr/sleep', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane === 'string' ? req.body.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane}' } });
        try {
            await svc.sleepPane(pane);
            res.json({ ok: true });
        } catch (err) {
            herdrError(res, err);
        }
    });
    app.post('/api/herdr/wake', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane === 'string' ? req.body.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane}' } });
        try {
            await svc.wakePane(pane);
            res.json({ ok: true });
        } catch (err) {
            herdrError(res, err);
        }
    });

    // Archives a chat by hand: {pane}.
    app.post('/api/herdr/archive', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane === 'string' ? req.body.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane}' } });
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            res.json({ chat: await svc.archivePane(pane) });
        } catch (err) {
            herdrError(res, err);
        }
    });

    // Deletes a chat: {pane, session_record?} (deletePane).
    app.post('/api/herdr/delete', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane === 'string' ? req.body.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane}' } });
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            res.json({ ok: true, ...(await svc.deletePane(pane, req.body?.session_record === true)) });
        } catch (err) {
            herdrError(res, err);
        }
    });

    // Opens an archived chat again: its session, in a new tab of its
    // workspace (opened again for its folder when it is gone): {id}.
    app.post('/api/herdr/archive/reopen', async (req: Request, res: Response) => {
        const id = typeof req.body?.id === 'string' ? req.body.id : '';
        const chat = id ? (svc.archive.get(id) ?? (isPastId(id) ? svc.pastChats().find(c => c.id === id) : undefined)) : undefined;
        if (!chat) return res.status(404).json({ error: { code: 'not_found', message: 'no such archived chat' } });
        if (!isResumable(chat.agent)) return res.json({ error: { code: 'unsupported_agent', message: `${chat.agent} can't be opened again` } });
        if (!(await svc.ensureOnline()))
            return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            const where = chat.cwd || chat.folder || undefined;
            const ws = homeWorkspace(svc.hub.currentSnapshot(), chat.workspace_id, where);
            const result = await sendTask(
                {
                    call: (m, p, t) => svc.call(m, p, t),
                    snapshot: () => svc.hub.currentSnapshot(),
                    sleep: ms =>
                        new Promise(r => {
                            svc.hub.kick();
                            setTimeout(r, ms);
                        }),
                    opened: wid => markOpened(openedFile, wid),
                    codexNoDaemon: probeCodexNoDaemon,
                    skipPermissions: () => options.skipPermissions?.() ?? false,
                    hostDir: wslFolderHere,
                },
                {
                    text: '',
                    workspace: ws?.workspace_id ?? (chat.workspace || undefined),
                    cwd: where,
                    agent: chat.agent as TaskAgent,
                    title: chat.tab || undefined,
                    args: resumeArgs(chat.agent, chat.args, chat.session),
                    newWorkspace: true,
                }
            );
            if (isPastId(chat.id)) svc.notePastReopened(chat);
            else svc.archive.remove(chat.id);
            svc.archiveChanged();
            svc.used(result.pane_id);
            res.json({ ok: true, id: chat.id, pane_id: result.pane_id, tab_id: result.tab_id, workspace_id: result.workspace_id, workspace: result.workspace });
        } catch (err) {
            herdrError(res, err);
        }
    });

    // Forgets an archived chat (its session stays on disk).
    app.delete('/api/herdr/archive/:id', (req: Request, res: Response) => {
        const id = String(req.params.id);
        const past = isPastId(id) ? svc.pastChats().find(c => c.id === id) : undefined;
        if (past) svc.archive.hide(past.agent, past.session);
        const removed = svc.archive.remove(id) || !!past;
        if (removed) svc.archiveChanged();
        res.json({ ok: removed });
    });

    // Moving the old herdr's chats into Herdr Core (migrate.ts): where it
    // stands, and starting it. The move runs on; /ws/herdr says how it goes.
    app.get('/api/herdr/migrate', (_req: Request, res: Response) => {
        res.json(svc.migrateMessage());
    });

    app.post('/api/herdr/migrate', (_req: Request, res: Response) => {
        if (svc.coreStatus() === 'unsupported') return res.status(400).json({ error: { code: 'unsupported', message: 'Herdr Core is not available here' } });
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        svc.migrateToCore().catch(err => console.warn(`[herdr] moving into Herdr Core failed: ${err instanceof Error ? err.message : err}`));
        res.json(svc.migrateMessage());
    });

    // Herdr Core chats back into the herdr TUI, by pane: { pane_ids }.
    // Answers once they moved, with the panes that stayed and why.
    app.post('/api/herdr/move-to-tui', async (req: Request, res: Response) => {
        const ids = Array.isArray(req.body?.pane_ids) ? req.body.pane_ids.filter((x: unknown): x is string => typeof x === 'string' && !!x) : [];
        if (!ids.length) return res.status(400).json({ error: { code: 'bad_request', message: 'pane_ids is required' } });
        try {
            const done = await svc.moveToTui(ids);
            res.json({ moved: done.moved, skipped: done.skipped });
        } catch (err) {
            const code = err instanceof HerdrRpcError ? err.code : 'failed';
            const status = code === 'not_found' ? 404 : code === 'busy' ? 409 : code === 'herdr_unavailable' ? 502 : 500;
            res.status(status).json({ error: { code, message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // Workspaces and tabs whose agents don't buzz the phone.
    app.get('/api/herdr/mutes', (_req: Request, res: Response) => {
        res.json(svc.mutes.list());
    });

    app.put('/api/herdr/mutes', (req: Request, res: Response) => {
        const muted = req.body?.muted !== false;
        const { workspace, tab } = req.body ?? {};
        if (typeof tab === 'string' && tab) return res.json(svc.mutes.setTab(tab, muted));
        if (typeof workspace === 'string' && workspace) return res.json(svc.mutes.set(workspace, muted));
        res.status(400).json({ error: { code: 'bad_request', message: 'workspace or tab is required' } });
    });

    // The more folders a workspace spans, handed to every agent started in
    // it (--add-dir); the snapshot's workspaces carry them as extra_dirs.
    app.get('/api/herdr/workspace-dirs', (_req: Request, res: Response) => {
        res.json({ workspaces: svc.workspaceDirs.all() });
    });

    app.put('/api/herdr/workspace-dirs', (req: Request, res: Response) => {
        const { workspace, dirs } = req.body ?? {};
        if (typeof workspace !== 'string' || !workspace) return res.status(400).json({ error: { code: 'bad_request', message: 'workspace is required' } });
        const ws = listWorkspaces(svc.hub.currentSnapshot()).find(w => w.workspace_id === workspace);
        let list: string[];
        try {
            list = normalizeWorkspaceDirs(dirs, ws?.folder ?? null);
        } catch (err) {
            return res.status(400).json({ error: { code: 'bad_request', message: err instanceof Error ? err.message : String(err) } });
        }
        list = svc.workspaceDirs.set(workspace, list);
        svc.hub.redecorate();
        res.json({ workspace, dirs: list });
    });

    // Whether a workspace's new chats get a worktree of their own, and the
    // branch they start from; the snapshot's workspaces carry it as
    // worktree_setting (with git_repo).
    app.get('/api/herdr/worktree-settings', (req: Request, res: Response) => {
        const workspace = typeof req.query.workspace === 'string' ? req.query.workspace : '';
        if (!workspace) return res.status(400).json({ error: { code: 'bad_request', message: 'workspace is required' } });
        const folder = svc.workspaceFolder(workspace);
        res.json({ workspace, ...(svc.worktrees.get(workspace, folder?.cwd) ?? { on: false, base: null }) });
    });

    app.put('/api/herdr/worktree-settings', (req: Request, res: Response) => {
        const { workspace, on, base } = req.body ?? {};
        if (typeof workspace !== 'string' || !workspace) return res.status(400).json({ error: { code: 'bad_request', message: 'workspace is required' } });
        let patch: { on?: boolean; base?: string | null };
        try {
            patch = { ...(typeof on === 'boolean' ? { on } : {}), ...(base === undefined ? {} : { base: normalizeBase(base) }) };
        } catch (err) {
            return res.status(400).json({ error: { code: 'bad_request', message: err instanceof Error ? err.message : String(err) } });
        }
        const set = svc.worktrees.set(workspace, patch, svc.workspaceFolder(workspace)?.cwd);
        svc.hub.redecorate();
        res.json({ workspace, ...set });
    });

    // The chats and workspaces pinned to the top of the agents list, shared by
    // every client of this computer; each change goes out on /ws/herdr.
    app.get('/api/herdr/pins', (_req: Request, res: Response) => {
        res.json({ tabs: svc.pins.list(), workspaces: svc.pins.listWorkspaces() });
    });

    app.put('/api/herdr/pins', (req: Request, res: Response) => {
        const { tab, tabs, workspace, workspaces } = req.body ?? {};
        const pinned = req.body?.pinned !== false;
        let touched = false;
        if (typeof tab === 'string' && tab) {
            svc.pins.set(tab, pinned);
            touched = true;
        } else if (Array.isArray(tabs)) {
            svc.pins.setAll(tabs);
            touched = true;
        }
        if (typeof workspace === 'string' && workspace) {
            svc.pins.setWorkspace(workspace, pinned);
            touched = true;
        } else if (Array.isArray(workspaces)) {
            svc.pins.setAllWorkspaces(workspaces);
            touched = true;
        }
        if (!touched) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'tab, tabs, workspace, or workspaces is required' } });
        }
        const out = { tabs: svc.pins.list(), workspaces: svc.pins.listWorkspaces() };
        svc.hub.notify({ type: 'pins', ...out });
        res.json(out);
    });

    // User- or agent-defined thread groups on this computer, shared by every
    // client; each change goes out on /ws/herdr.
    app.get('/api/herdr/groups', (_req: Request, res: Response) => {
        res.json({ groups: svc.groups.list() });
    });

    app.put('/api/herdr/groups', (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        if ('groups' in b) {
            if (!b.groups || typeof b.groups !== 'object' || Array.isArray(b.groups)) {
                return res.status(400).json({ error: { code: 'bad_request', message: 'groups must be an object' } });
            }
            const next = svc.groups.setAll(b.groups);
            svc.hub.notify({ type: 'groups', groups: next });
            return res.json({ groups: next });
        }
        if ('rename' in b) {
            const g = cleanThreadGroup(b.rename);
            if (!g) return res.status(400).json({ error: { code: 'bad_request', message: 'rename requires valid {id, name}' } });
            const next = svc.groups.rename(g.id, g.name);
            svc.hub.notify({ type: 'groups', groups: next });
            return res.json({ groups: next });
        }
        if ('dissolve' in b) {
            const gid = typeof b.dissolve === 'string' ? b.dissolve.trim() : '';
            if (!gid) return res.status(400).json({ error: { code: 'bad_request', message: 'dissolve requires a group id' } });
            const next = svc.groups.dissolve(gid);
            svc.hub.notify({ type: 'groups', groups: next });
            return res.json({ groups: next });
        }
        let targetTabs: string[] = [];
        if ('tabs' in b) {
            if (!Array.isArray(b.tabs)) return res.status(400).json({ error: { code: 'bad_request', message: 'tabs must be an array of strings' } });
            targetTabs = b.tabs.filter((x): x is string => typeof x === 'string' && x.trim().length > 0).map(x => x.trim());
            if (!targetTabs.length) return res.status(400).json({ error: { code: 'bad_request', message: 'tabs must not be empty' } });
        } else if (typeof b.tab === 'string' && b.tab.trim()) {
            targetTabs = [b.tab.trim()];
        } else if (typeof b.pane === 'string' && b.pane.trim()) {
            const pane = b.pane.trim();
            const snapPane = svc.hub.currentSnapshot()?.panes.find(x => x.pane_id === pane);
            if (!snapPane?.tab_id) return res.status(404).json({ error: { code: 'not_found', message: `no herdr pane ${pane}` } });
            targetTabs = [snapPane.tab_id];
        } else {
            return res.status(400).json({ error: { code: 'bad_request', message: 'tab, pane, tabs, rename, dissolve, or groups is required' } });
        }
        if (!('group' in b)) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'group is required (object or null)' } });
        }
        if (b.group === null) {
            const next = svc.groups.setMany(targetTabs, null);
            svc.hub.notify({ type: 'groups', groups: next });
            return res.json({ groups: next });
        }
        const g = cleanThreadGroup(b.group);
        if (!g) return res.status(400).json({ error: { code: 'bad_request', message: 'group must be null or {id, name}' } });
        const next = svc.groups.setMany(targetTabs, g);
        svc.hub.notify({ type: 'groups', groups: next });
        return res.json({ groups: next });
    });

    // Chats put off until later on this computer, shared across desktop, iOS,
    // and Android; each change (and expiry) goes out on /ws/herdr.
    app.get('/api/herdr/later', (_req: Request, res: Response) => {
        res.json({ tabs: svc.later.list() });
    });

    app.put('/api/herdr/later', (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        if ('tabs' in b) {
            if (!b.tabs || typeof b.tabs !== 'object' || Array.isArray(b.tabs)) {
                return res.status(400).json({ error: { code: 'bad_request', message: 'tabs must be an object' } });
            }
            const tabs = svc.later.setAll(b.tabs);
            svc.hub.notify({ type: 'later', tabs });
            return res.json({ tabs });
        }
        const tab = typeof b.tab === 'string' ? b.tab.trim() : '';
        if (!tab) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'tab or tabs is required' } });
        }
        const until = b.until;
        if (until !== undefined && until !== null && until !== false && (typeof until !== 'number' || !Number.isFinite(until))) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'until must be a unix ms number or null' } });
        }
        const tabs = svc.later.set(tab, until as number | null | false | undefined);
        svc.hub.notify({ type: 'later', tabs });
        res.json({ tabs });
    });

    // The phone's Live Activity: its push token, while the activity lasts.
    app.put('/api/herdr/live-activity', (req: Request, res: Response) => {
        const token = typeof req.body?.token === 'string' ? req.body.token.toLowerCase() : '';
        if (!/^[0-9a-f]{64,200}$/.test(token)) return res.status(400).json({ error: { code: 'bad_request', message: 'token is required' } });
        const environment = req.body?.environment === 'development' ? 'development' : 'production';
        svc.activity.register({ token, environment }, svc.hub.currentSnapshot());
        svc.nameActivityTurns(svc.hub.currentSnapshot());
        res.json({ ok: true });
    });

    app.delete('/api/herdr/live-activity', (req: Request, res: Response) => {
        svc.activity.unregister(typeof req.query.token === 'string' ? req.query.token.toLowerCase() : undefined);
        res.json({ ok: true });
    });

    app.post('/api/herdr/rpc', async (req: Request, res: Response) => {
        const method = typeof req.body?.method === 'string' ? req.body.method : '';
        if (!method) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {method, params}' } });
        if (!phoneMayCall(method)) {
            return res.status(403).json({ error: { code: 'forbidden', message: `${method} is not available from the phone` } });
        }
        const out = await herdrPhoneCall(svc, method, req.body?.params);
        res.status(out.status).json(out.body);
        out.after?.();
    });

    // A new chat's tab, agent and first message, made here whatever happens
    // to the phone that asked (launch.ts); the same id asked again answers
    // how it is going.
    const launches = new HerdrLaunches({
        call: async (method, params) => {
            const out = await herdrPhoneCall(svc, method, params);
            out.after?.();
            return out.body as { result?: unknown; error?: { code: string; message: string } };
        },
        notify: msg => svc.hub.notify(msg as unknown as HerdrHubMessage),
        sleep: ms => new Promise(r => setTimeout(r, ms)),
        randHex: () => crypto.randomBytes(4).toString('hex'),
        now: () => Date.now(),
        setTabGroup: (tabId, group) => {
            const next = svc.groups.set(tabId, group);
            svc.hub.notify({ type: 'groups', groups: next });
        },
        skipPermissions: () => options.skipPermissions?.() ?? false,
    });
    app.post('/api/herdr/launch', async (req: Request, res: Response) => {
        const launch = launchRequest(req.body);
        if (typeof launch === 'string') return res.status(400).json({ error: { code: 'bad_request', message: launch } });
        res.json(await launches.ask(launch));
    });

    // A link from a conversation on this computer, opened here for someone
    // watching from another one (their Remote Screen then shows the window).
    app.post('/api/herdr/open-url', async (req: Request, res: Response) => {
        const url = openableUrl(req.body?.url);
        if (!url) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {url} with an http(s) link' } });
        // A viewer that shows Chrome tabs (/ws/chrome) gets the page in this
        // computer's Chrome through the Chrome Relay extension when it is
        // connected: no screen permission, only the page, on any OS.
        if (req.body?.chrome === true) {
            try {
                const { chromeRelayManager } = await import('../tools/chromeRelayManager');
                if (chromeRelayManager.isConnected()) {
                    const { openChromeTab } = await import('../chrome-live');
                    return res.json({ ok: true, chrome: { tabId: await openChromeTab(chromeRelayManager, url) } });
                }
            } catch (err) {
                console.warn('[herdr] open-url in Chrome failed, opening it the usual way:', err instanceof Error ? err.message : err);
            }
        }
        try {
            const opened = await openUrlHere(url, {
                platform: process.platform,
                launch: u => launchUrl(u),
                windows: async () => {
                    // Loaded here: the helper's module pulls in Electron, which herdr's tests do without.
                    const { computerUseManager } = await import('../tools/computerUseManager');
                    return computerUseManager.isAvailable() ? (await computerUseManager.screenWindows({ icons: false, thumb_width: 0 })).windows : null;
                },
                sleep: ms => new Promise(r => setTimeout(r, ms)),
                now: () => Date.now(),
            });
            res.json({ ok: true, ...opened });
        } catch (err) {
            res.status(500).json({ error: { code: 'open_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // Coding work from Alma's own conversations (`alma herdr`): the
    // workspaces and their chats, and a task sent to one.
    app.get('/api/herdr/workspaces', async (_req: Request, res: Response) => {
        await svc.ensureOnline();
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        const followed = new Set(svc.watches.all().map(w => w.paneId));
        const workspaces = coreFirst(listWorkspaces(svc.hub.currentSnapshot())).map(w => ({
            ...w,
            chats: w.chats.map(c => (followed.has(c.pane_id) ? { ...c, followed: true } : c)),
        }));
        res.json({ workspaces });
    });

    app.post('/api/herdr/task', async (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
        const agent = str(b.agent);
        if (agent && !(HERDR_AGENT_KINDS as readonly string[]).includes(agent)) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy' } });
        }
        await svc.ensureOnline();
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            const r = await startHerdrTask(svc, options, openedFile, b);
            // A chat opened for a task (not one opened empty, for the user) is Alma's own: its agent quits soon after the task is over.
            if (!r.result.reused && typeof b.text === 'string' && b.text.trim()) {
                try {
                    markOpened(svc.spawnedFile, r.result.pane_id, SPAWNED_MAX);
                } catch (err) {
                    console.warn('[herdr] remember spawned chat:', err instanceof Error ? err.message : err);
                }
            }
            if (!r.result.reused && r.result.tab_id) {
                const reqGroup = cleanThreadGroup(b.group);
                let targetGroup = reqGroup;
                const callerPane = typeof b.caller_pane === 'string' ? b.caller_pane.trim() : '';
                if (!targetGroup && b.no_group !== true && callerPane) {
                    const snap = svc.hub.currentSnapshot() as { panes?: { pane_id?: string; tab_id?: string }[] } | null;
                    const cp = snap?.panes?.find(x => x.pane_id === callerPane);
                    if (cp?.tab_id) targetGroup = svc.groups.get(cp.tab_id);
                }
                if (targetGroup) {
                    const nextGroups = svc.groups.set(r.result.tab_id, targetGroup);
                    svc.hub.notify({ type: 'groups', groups: nextGroups });
                }
            }
            res.json(r);
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    // Closes a chat (`alma herdr close`): its tab, and the workspace too when
    // `alma herdr new` opened that workspace and no other chat is left in it.
    app.post('/api/herdr/close', async (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        const pane = typeof b.pane === 'string' ? b.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane}' } });
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            const ws = listWorkspaces(svc.hub.currentSnapshot()).find(w => w.chats.some(c => c.pane_id === pane));
            const chat = ws?.chats.find(c => c.pane_id === pane);
            if (!ws || !chat) return res.json({ error: { code: 'not_found', message: `no herdr chat ${pane}; run \`alma herdr chats\`` } });
            const others = ws.chats.filter(c => c.tab_id !== chat.tab_id);
            const ours = readOpened(openedFile).includes(ws.workspace_id);
            if (ours && !others.length) {
                await svc.call('workspace.close', { workspace_id: ws.workspace_id });
                forgetOpened(openedFile, ws.workspace_id);
            } else await svc.call('tab.close', { tab_id: chat.tab_id });
            svc.hub.kick();
            res.json({
                ok: true,
                pane_id: pane,
                workspace_id: ws.workspace_id,
                workspace: ws.label,
                closed_workspace: ours && !others.length,
                // Why the workspace stays, when it does.
                kept: ours && !others.length ? null : ours ? 'other_chats' : 'not_opened_by_new',
            });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    // Follows a chat the personal agent did not start through `alma herdr`
    // (an existing one, one from before), or stops following one that is over.
    app.post('/api/herdr/follow', (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        const pane = typeof b.pane === 'string' ? b.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane, task?, stop?, thread_id}' } });
        if (b.stop === true) {
            svc.watches.unwatch(pane);
            return res.json({ ok: true, followed: false });
        }
        const thread = typeof b.thread_id === 'string' ? b.thread_id : '';
        const follower = thread && options.onTaskStopped ? (options.followerOf?.(thread) ?? null) : null;
        const refusal = followRefusal(thread, follower);
        if (refusal || !follower) return res.json({ error: refusal });
        const task = typeof b.task === 'string' ? b.task.trim() : '';
        if (!task) return res.status(400).json({ error: { code: 'bad_request', message: 'say what the chat is doing and what done means' } });
        const snap = svc.hub.currentSnapshot() as {
            panes?: { pane_id: string; workspace_id: string; agent?: string | null }[];
            workspaces?: { workspace_id: string; label?: string }[];
        } | null;
        const p = snap?.panes?.find(x => x.pane_id === pane);
        if (!p) return res.json({ error: { code: 'pane_not_found', message: `no chat ${pane}; see alma herdr chats` } });
        const ws = snap?.workspaces?.find(w => w.workspace_id === p.workspace_id);
        const opts = followOptions(b, options.projectOf);
        if ('error' in opts) return res.json({ error: opts.error });
        svc.watches.watch({
            paneId: pane,
            threadId: follower,
            task,
            workspace: ws?.label || p.workspace_id,
            workspaceId: p.workspace_id,
            agent: p.agent || 'agent',
            ...opts,
        });
        res.json({ ok: true, followed: true });
    });

    // Answers the choice waiting on a chat's screen (`alma herdr answer`), as the prompt banner does.
    app.post('/api/herdr/answer', async (req: Request, res: Response) => {
        const b = (req.body ?? {}) as Record<string, unknown>;
        const pane = typeof b.pane === 'string' ? b.pane.trim() : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane, option?, text?, submit?}' } });
        if (!svc.hub.isOnline()) return res.status(502).json({ error: { code: 'herdr_unavailable', message: svc.hub.whyOffline() || 'herdr is not running' } });
        try {
            const screen = async () =>
                ((await svc.call('pane.read', { pane_id: pane, source: 'visible', format: 'text' }, 3_000)) as { read?: { text?: string } }).read?.text ?? '';
            const read = async () => parsePrompt(await screen());
            const shows = async (words: string) => {
                for (let i = 0; i < 12; i++) {
                    if ((await screen()).includes(words)) return true;
                    await new Promise(r => setTimeout(r, 150));
                }
                return false;
            };
            const prompt = await read();
            if (!prompt) {
                return res.json({
                    error: {
                        code: 'no_prompt',
                        message: `no choice is waiting on ${pane}'s screen; to answer what it asked in its reply, use alma herdr send`,
                    },
                });
            }
            const option = typeof b.option === 'number' ? b.option : Number.parseInt(String(b.option ?? ''), 10);
            const steps = answerSteps(prompt, {
                option: Number.isFinite(option) ? option : undefined,
                text: typeof b.text === 'string' ? b.text : undefined,
                submit: b.submit === true,
            });
            if (typeof steps === 'string') return res.json({ error: { code: 'bad_answer', message: steps }, prompt });
            for (const step of steps) {
                if ('until' in step) {
                    if (await shows(step.until)) continue;
                    return res.json({ error: { code: 'bad_answer', message: 'the write-in field did not open, so nothing was typed' }, prompt });
                }
                if ('keys' in step) {
                    if (step.keys.length) await svc.call('pane.send_keys', { pane_id: pane, keys: step.keys });
                } else await svc.call('pane.send_text', { pane_id: pane, text: step.text });
                await new Promise(r => setTimeout(r, 150));
            }
            await new Promise(r => setTimeout(r, 400));
            svc.hub.kick();
            // What waits now, if anything: a multiple-choice question stays until Submit.
            res.json({ ok: true, chosen: prompt.options[(Number.isFinite(option) ? option : 0) - 1]?.label ?? null, next: await read().catch(() => null) });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    // One restart per pane; asking again while it runs gets the same answer.
    const restarting = new Map<string, Promise<RestartResult>>();
    app.post('/api/herdr/restart-agent', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        const thenPrompt = typeof req.body?.then_prompt === 'string' && req.body.then_prompt.trim() ? req.body.then_prompt : undefined;
        const fallbackAgent = typeof req.body?.agent === 'string' && req.body.agent.trim() ? req.body.agent.trim() : undefined;
        const fallbackSession = typeof req.body?.session_id === 'string' && req.body.session_id.trim() ? req.body.session_id.trim() : undefined;
        let permissionMode: HerdrPermissionMode | undefined;
        if (req.body?.permission_mode !== undefined && req.body?.permission_mode !== null) {
            permissionMode = parsePermissionMode(req.body.permission_mode);
            if (!permissionMode) return res.status(400).json({ error: { code: 'bad_request', message: 'permission_mode must be ask or bypass' } });
        }
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, then_prompt?}' } });
        let run = restarting.get(pane);
        if (!run) {
            svc.clearPaneHealth(pane);
            svc.sleep.wake(pane);
            run = restartAgent(
                {
                    call: (m, p, t) => svc.call(m, p, t),
                    kill: (pid, signal) => process.kill(pid, signal),
                    sleep: ms => new Promise(r => setTimeout(r, ms)),
                    log: m => console.log(`[herdr] ${m}`),
                    sessionOf: id => svc.agySessionOf(id),
                    claudeSettingsPerm: cwd => svc.claudeSettingsPerm(pane, cwd),
                },
                pane,
                thenPrompt,
                fallbackAgent || fallbackSession || permissionMode
                    ? { agent: fallbackAgent, sessionId: fallbackSession, permissionMode }
                    : undefined
            ).then(result => {
                if (permissionMode) svc.setPanePermHint(pane, permissionMode);
                return result;
            }).finally(() => {
                restarting.delete(pane);
                svc.restarting.delete(pane);
                svc.hub.kick();
            });
            svc.restarting.add(pane);
            restarting.set(pane, run);
        }
        try {
            res.json({ result: await run });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            console.warn(`[herdr] restart ${pane} failed: ${e.code} ${e.message}`);
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    app.post('/api/herdr/permission-mode', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        const mode = parsePermissionMode(req.body?.mode);
        const fallbackAgent = typeof req.body?.agent === 'string' && req.body.agent.trim() ? req.body.agent.trim() : undefined;
        const fallbackSession =
            (typeof req.body?.session_id === 'string' && req.body.session_id.trim() ? req.body.session_id.trim() : undefined) ?? svc.sessionInSnapshot(pane);
        if (!pane || !mode) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, mode: "ask" | "bypass"}' } });
        try {
            if (svc.sleep.setPermissionMode(pane, mode)) {
                svc.setPanePermHint(pane, mode);
                svc.hub.redecorate();
                svc.hub.kick();
                return res.json({ result: { permission_mode: mode, sleeping: true } });
            }
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            return res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
        let run = restarting.get(pane);
        if (!run) {
            svc.clearPaneHealth(pane);
            run = restartAgent(
                {
                    call: (m, p, t) => svc.call(m, p, t),
                    kill: (pid, signal) => process.kill(pid, signal),
                    sleep: ms => new Promise(r => setTimeout(r, ms)),
                    log: m => console.log(`[herdr] ${m}`),
                    sessionOf: id => svc.agySessionOf(id),
                    claudeSettingsPerm: cwd => svc.claudeSettingsPerm(pane, cwd),
                },
                pane,
                undefined,
                { agent: fallbackAgent, sessionId: fallbackSession, permissionMode: mode }
            ).then(result => {
                svc.setPanePermHint(pane, mode);
                return result;
            }).finally(() => {
                restarting.delete(pane);
                svc.restarting.delete(pane);
                svc.hub.kick();
            });
            svc.restarting.add(pane);
            restarting.set(pane, run);
        }
        try {
            const r = await run;
            res.json({ result: { session_id: r.session_id, permission_mode: mode } });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            console.warn(`[herdr] permission-mode ${pane} (${mode}) failed: ${e.code} ${e.message}`);
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });
    app.post('/api/herdr/schedule-resume', (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        const sendAt = typeof req.body?.send_at === 'number' ? req.body.send_at : 0;
        const reason: 'usage_limit' | 'manual' = req.body?.reason === 'manual' ? 'manual' : 'usage_limit';
        const rawText = typeof req.body?.text === 'string' ? req.body.text.trim() : '';
        const text = rawText || (reason === 'manual' ? '' : 'Continue');
        if (!pane || !Number.isFinite(sendAt) || sendAt <= 0) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, send_at, text?, reason?}' } });
        }
        const result = svc.scheduleResume(pane, sendAt, text, { reason });
        res.json({ result });
    });

    const cancelResumeHandler = (req: Request, res: Response) => {
        const pane =
            (typeof req.query.pane_id === 'string' && req.query.pane_id) ||
            (typeof req.query.pane === 'string' && req.query.pane) ||
            (typeof req.body?.pane_id === 'string' && req.body.pane_id) ||
            '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected ?pane_id= or {pane_id}' } });
        res.json({ cancelled: svc.cancelScheduledResume(pane) });
    };
    app.delete('/api/herdr/schedule-resume', cancelResumeHandler);
    app.post('/api/herdr/cancel-resume', cancelResumeHandler);

    // A chat's scheduled send (sched-send.ts), as /api/threads/:id/scheduled-send.
    // An `at` already past goes out as soon as the agent is idle: Send Now.
    const schedSendPane = (req: Request): string =>
        (typeof req.body?.pane_id === 'string' && req.body.pane_id) ||
        (typeof req.query.pane_id === 'string' && req.query.pane_id) ||
        (typeof req.query.pane === 'string' && req.query.pane) ||
        '';
    app.get('/api/herdr/scheduled-send', (req: Request, res: Response) => {
        const pane = schedSendPane(req);
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected ?pane_id=' } });
        res.json({ result: svc.schedSends.get(pane) });
    });
    app.put('/api/herdr/scheduled-send', (req: Request, res: Response) => {
        const pane = schedSendPane(req);
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, text, at}' } });
        const at = parseSchedSendAt(req.body?.at);
        if (at === null) return res.status(400).json({ error: { code: 'bad_request', message: 'at must be a time (ms epoch or ISO 8601)' } });
        const r = svc.schedSends.set(pane, req.body?.text, at);
        if ('error' in r) return res.status(400).json({ error: { code: 'bad_request', message: r.error } });
        res.json({ result: r.send });
    });
    app.delete('/api/herdr/scheduled-send', (req: Request, res: Response) => {
        const pane = schedSendPane(req);
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected ?pane_id= or {pane_id}' } });
        res.json({ cancelled: svc.schedSends.cancel(pane) });
    });

    app.post('/api/herdr/resume-now', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, text?, send?}' } });
        const text = typeof req.body?.text === 'string' ? req.body.text.trim() : undefined;
        const sendPrompt = req.body?.send !== false;
        try {
            const { hadSchedule } = await svc.resumeNow(pane, text, sendPrompt);
            res.json({ resumed: true, had_schedule: hadSchedule });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('herdr_unavailable', String(err));
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    // Rewinding a chat to before one of the user's messages, as Claude Code's /rewind (rewind.ts).
    app.get('/api/herdr/rewind/points', async (req: Request, res: Response) => {
        const pane = String(req.query.pane ?? '');
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected ?pane=' } });
        try {
            await svc.prepareTranscript(pane);
            res.json(await svc.rewindInfo(pane));
        } catch (err) {
            res.json({ supported: false, reason: 'failed', conversation: false, code: false, points: [], error: { code: 'failed', message: String(err) } });
        }
    });
    app.get('/api/herdr/rewind/preview', async (req: Request, res: Response) => {
        const pane = String(req.query.pane ?? '');
        const message = String(req.query.message ?? '');
        if (!pane || !message) return res.status(400).json({ error: { code: 'bad_request', message: 'expected ?pane=&message=' } });
        try {
            res.json({ changes: await svc.rewindPreview(pane, message) });
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('failed', String(err));
            res.json({ changes: null, error: { code: e.code, message: e.message } });
        }
    });
    app.post('/api/herdr/rewind', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        const message = typeof req.body?.message_id === 'string' ? req.body.message_id : '';
        const mode = req.body?.mode === 'conversation' || req.body?.mode === 'code' ? req.body.mode : 'both';
        if (!pane || !message) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, message_id, mode?}' } });
        try {
            res.json(await svc.rewind(pane, message, mode));
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('rewind_failed', err instanceof Error ? err.message : String(err));
            console.warn(`[herdr] rewind ${pane} failed: ${e.code} ${e.message}`);
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });
    app.post('/api/herdr/branch', async (req: Request, res: Response) => {
        const pane = typeof req.body?.pane_id === 'string' ? req.body.pane_id : '';
        const message = typeof req.body?.message_id === 'string' ? req.body.message_id : '';
        const mode = req.body?.mode === 'before' ? 'before' : 'after';
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {pane_id, message_id?, mode?}' } });
        try {
            await svc.prepareTranscript(pane);
            res.json(await svc.branch(pane, message, mode));
        } catch (err) {
            const e = err instanceof HerdrRpcError ? err : new HerdrRpcError('branch_failed', err instanceof Error ? err.message : String(err));
            console.warn(`[herdr] branch ${pane} failed: ${e.code} ${e.message}`);
            res.status(e.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: e.code, message: e.message } });
        }
    });

    // The chats whose messages hold every word of `q` (searchChats).
    app.get('/api/herdr/search', async (req: Request, res: Response) => {
        const q = String(req.query.q ?? '').trim();
        if (q.length < 2) return res.json({ hits: [] });
        try {
            res.json({ hits: await svc.searchChats(q.slice(0, 200)) });
        } catch (err) {
            res.json({ hits: [], error: { code: 'search_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    app.get('/api/herdr/chat', async (req: Request, res: Response) => {
        const pane = String(req.query.pane ?? '');
        await svc.prepareTranscript(pane);
        const found = svc.transcriptFor(pane);
        if ('error' in found)
            return res.json({
                error: { code: found.error, message: 'no chat transcript for this pane', ...(found.detail ? { detail: found.detail } : {}) },
            });
        const before = req.query.before !== undefined ? Number.parseInt(String(req.query.before), 10) : -1;
        try {
            // A client that already holds the chat up to `since` gets all that
            // came after it, not just the latest page: one page alone dropped
            // the messages between when more than a page arrived while it was
            // away. Too much, or an offset from another file, and it gets the
            // latest page and starts over from it.
            const since = req.query.since !== undefined ? Number.parseInt(String(req.query.since), 10) : NaN;
            // An agy rewind that only its index shows yet (Discord: OLIVERRRR).
            if (found.transcript.format === 'agy') found.transcript.agyIndexed(agyIndexEntry(found.transcript.path));
            const page =
                (req.query.before === undefined && Number.isFinite(since) ? found.transcript.readSince(since, 2000) : null) ??
                found.transcript.readBefore(Number.isFinite(before) ? before : -1, clampInt(req.query.limit, 60, 1, 400));
            if (found.transcript.format === 'claude') settleBackgroundSubagents(found.transcript.path, page.items);
            // Messages the user sent while Claude was working that it has not taken in yet.
            const queued = found.transcript.pendingQueue();
            const todos = found.transcript.latestTodos();
            const settings = await settingsWithModels(found.transcript, found.sessionId);
            // A rewound agy conversation is another branch: a client holding
            // the abandoned one takes this page in place of what it has.
            const branch = found.transcript.agyBranch();
            res.json({
                session_id: branch ? `${found.sessionId}~${branch}` : found.sessionId,
                page,
                queued,
                todos,
                settings,
                home: svc.homeFor(pane),
                file: found.transcript.path,
            });
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // Every message the user sent in a pane's session, for the chat's
    // message rail: the chat page holds only what was read so far.
    app.get('/api/herdr/chat/turns', async (req: Request, res: Response) => {
        const pane = String(req.query.pane ?? '');
        await svc.prepareTranscript(pane);
        const found = svc.transcriptFor(pane);
        if ('error' in found) return res.json({ error: { code: found.error, message: 'no chat transcript for this pane' } });
        try {
            const branch = found.transcript.agyBranch();
            res.json({ session_id: branch ? `${found.sessionId}~${branch}` : found.sessionId, turns: chatTurns(found.transcript) });
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // This computer as a Legion base: size, load, toolchains (electron/legion/sysinfo).
    app.get('/api/herdr/sysinfo', async (_req: Request, res: Response) => {
        try {
            res.json(await sysInfo(macDisplayName()));
        } catch (err) {
            res.json({ error: { code: 'sysinfo_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // The transcript of a subagent (an Agent/Task tool call) in a pane's session.
    app.get('/api/herdr/subagent', async (req: Request, res: Response) => {
        const pane = String(req.query.pane ?? '');
        await svc.prepareTranscript(pane);
        const found = svc.transcriptFor(pane);
        if ('error' in found) return res.json({ error: { code: found.error, message: 'no chat transcript for this pane' } });
        // pi's subagents (pi-subagents) are pi sessions of their own; Claude Code's are sidechain files.
        const pi = found.transcript.format === 'pi';
        const tool = String(req.query.tool ?? '');
        const agent = pi ? findPiSubagent(found.transcript.path, tool) : findClaudeSubagent(found.transcript.path, tool);
        if (!agent) return res.json({ error: { code: 'subagent_not_found', message: 'no transcript for this subagent' } });
        const before = req.query.before !== undefined ? Number.parseInt(String(req.query.before), 10) : -1;
        try {
            const sub = pi ? new HerdrTranscript(agent.file, svc.images, false, 'pi') : new HerdrTranscript(agent.file, svc.images, true);
            const page = sub.readBefore(
                Number.isFinite(before) ? before : -1,
                clampInt(req.query.limit, 200, 1, 400)
            );
            res.json({ agent: { type: agent.agentType, description: agent.description, finished: agent.finished }, page });
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    app.get('/api/herdr/image/:name', (req: Request, res: Response) => {
        const file = svc.images.file(String(req.params.name));
        if (!file || !fs.existsSync(file)) return res.status(404).end();
        res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
        // The data folder may be below a dot folder (~/.local/share/alma).
        res.sendFile(file, { dotfiles: 'allow' });
    });

    // The subfolders of a folder on this computer, for choosing where a new
    // workspace opens from another device (`?path=`, empty for home).
    const dirsError = (res: Response, err: unknown) => {
        const e = err as NodeJS.ErrnoException & { status?: number };
        const byCode: Record<string, number> = { ENOENT: 404, ENOTDIR: 404, EACCES: 403, EPERM: 403, EEXIST: 409 };
        res.status(e.status ?? byCode[e.code ?? ''] ?? 500).json({ error: e.message, code: e.code });
    };
    app.get('/api/herdr/dirs', async (req: Request, res: Response) => {
        try {
            res.json(await listFolders(String(req.query.path ?? ''), { hidden: req.query.hidden === 'true' }));
        } catch (err) {
            dirsError(res, err);
        }
    });

    // A new folder there ({path, name}), as a file dialog's New Folder.
    app.post('/api/herdr/dirs', async (req: Request, res: Response) => {
        try {
            res.json({ path: await makeFolder(String(req.body?.path ?? ''), String(req.body?.name ?? '')) });
        } catch (err) {
            dirsError(res, err);
        }
    });

    // An image the agent mentions by absolute path, so the chat can show
    // screenshots it saved. Only image types are served.
    app.get('/api/herdr/file', (req: Request, res: Response) => {
        let p = String(req.query.path ?? '');
        if (p.startsWith('~/')) p = path.join(os.homedir(), p.slice(2));
        if (!path.isAbsolute(p)) return res.status(400).send('absolute path required');
        p = path.normalize(p);
        const type = FILE_TYPES[path.extname(p).toLowerCase()];
        if (!type) return res.status(403).send('only images are served');
        try {
            p = fs.realpathSync(p);
        } catch {
            return res.status(404).end();
        }
        const uploadsDir = path.join(options.dataDir, 'uploads');
        if (!imagePathAllowed(p, os.homedir(), os.tmpdir(), [uploadsDir])) return res.status(403).send('not a place agents keep images');
        let st: fs.Stats;
        try {
            st = fs.statSync(p);
        } catch {
            return res.status(404).end();
        }
        if (!st.isFile() || st.size > 50 * 1024 * 1024) return res.status(404).end();
        res.setHeader('Content-Type', type);
        res.setHeader('Cache-Control', 'private, max-age=60');
        fs.createReadStream(p).pipe(res);
    });

    // The agents a new tab can start on this computer (installed-agents.ts),
    // for the New Tab menus; null when it can't tell, and they list all.
    // With ?workspace=, a workspace inside WSL lists the distro's agents;
    // with ?folder= (a board's place), a folder inside WSL does.
    app.get('/api/herdr/agents', async (req: Request, res: Response) => {
        const ws = String(req.query.workspace ?? '');
        const folder = String(req.query.folder ?? '');
        const distro =
            process.platform !== 'win32'
                ? null
                : ws
                  ? wslDistroOfWorkspace(svc.hub.currentSnapshot(), ws, wslFolderHere)
                  : folder
                    ? (wslGuestFolder(folder)?.distro ?? null)
                    : null;
        if (distro) {
            const inWsl = await installedAgentKindsInWsl(distro);
            if (inWsl) return res.json({ installed: inWsl, wsl: distro });
        }
        const installed = await installedAgentKinds();
        if (installed?.length && options.dataDir) warmAgentModels(installed, path.join(options.dataDir, 'agent-models-cache.json'));
        res.json({ installed, ...(svc.agentSetup ? { installable: svc.agentSetup.installable() } : {}) });
    });

    // The models an agent can start on here (agent-models.ts), for a board's
    // Model list (empty when the agent has none, Discord: Lifesign) and a new
    // chat's model and thinking pickers: the levels it takes and the
    // arguments that start it on them.
    // `current` is what the agent's own config starts it on, read with the
    // chat's folder (cwd=, absolute) for its project settings.
    app.get('/api/herdr/models', async (req: Request, res: Response) => {
        const asked = String(req.query.cwd ?? '');
        const cwd = path.isAbsolute(asked) ? asked : null;
        const fast = req.query.fast === '1' || req.query.fast === 'true';
        const cacheFile = options.dataDir ? path.join(options.dataDir, 'agent-models-cache.json') : undefined;
        const agent = String(req.query.agent ?? '') || defaultAgentOf(options);
        const result = await agentLaunch(agent, { cwd, fast, cacheFile });
        if (options.skipPermissions && supportsPermissionMode(agent)) {
            res.json({ ...result, defaultPermissionMode: options.skipPermissions() ? 'bypass' : 'ask' });
            return;
        }
        res.json(result);
    });

    // The agent's own slash commands and skills on this computer, for the
    // composer's "/" list. Names and descriptions only.
    app.get('/api/herdr/commands', (req: Request, res: Response) => {
        const agent = String(req.query.agent ?? '');
        if (!['claude', 'codex', 'pi', 'omp'].includes(agent)) return res.json({ commands: [] });
        const paneCwd = svc.cwdOf(String(req.query.pane ?? ''));
        const askedCwd = String(req.query.cwd ?? '');
        const cwd = paneCwd || (path.isAbsolute(askedCwd) ? askedCwd : null);
        // An agent inside WSL keeps its commands in the distro's home.
        const wsl = process.platform === 'win32' ? wslCommandRoots(cwd, wslFolderHere, wslHomeOf) : null;
        const roots = wsl ?? {
            home: os.homedir(),
            cwd,
            claudeConfigDir: process.env.CLAUDE_CONFIG_DIR,
            codexHome: process.env.CODEX_HOME,
        };
        // kind=mentions: codex's "$" list, its skills (Discord: xsw); Claude
        // Code's "@" one, its subagents (X: @Michael25651150).
        if (req.query.kind === 'mentions')
            return res.json({ commands: agent === 'codex' ? listCodexSkills(roots) : agent === 'claude' ? listClaudeAgents(roots) : [] });
        const commands = listAgentCommands(agent, roots);
        res.json({ commands });
    });

    // The pull request each agent's folder is on (prs.ts), by pane id, for
    // the badge on its row; and merging it from there.
    app.get('/api/herdr/prs', async (_req: Request, res: Response) => {
        try {
            res.json({ prs: await prs.forPanes(svc.localPaneCwds()) });
        } catch (err) {
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // Whether each agent's folder has landed in the remote's default branch
    // (landed.ts), by pane id: the sidebar marks a chat whose changes were
    // never committed or merged.
    app.get('/api/herdr/landed', async (_req: Request, res: Response) => {
        try {
            res.json({ landed: await landed.forPanes(svc.localPaneCwds()) });
        } catch (err) {
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // Each workspace's own logo, found in the folder its panes are in
    // (project-icon.ts): the Agents screen's cards show it in place of the
    // name's first letter. { icons: { [workspace_id]: data:image/png URL },
    // custom: [workspace_id] }, a workspace with no logo left out. An icon
    // someone chose (custom-icons.ts) wins over the one found; `custom`
    // names those, for the menu's Reset Icon.
    app.get('/api/herdr/workspace-icons', async (_req: Request, res: Response) => {
        try {
            const custom = svc.customIcons.all();
            res.json({ icons: { ...(await projectIcons.forPanes(svc.paneSpaces())), ...custom }, custom: Object.keys(custom) });
        } catch (err) {
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // PUT {workspace, image: data: URL | null}: the icon a workspace's card
    // shows, drawn into a small square PNG; null goes back to the one found.
    app.put('/api/herdr/workspace-icons', async (req: Request, res: Response) => {
        const { workspace, image } = req.body ?? {};
        if (typeof workspace !== 'string' || !workspace) return res.status(400).json({ error: { code: 'bad_request', message: 'workspace is required' } });
        if (image != null && typeof image !== 'string')
            return res.status(400).json({ error: { code: 'bad_request', message: 'image must be a data: URL or null' } });
        try {
            res.json({ icon: await svc.customIcons.set(workspace, image ?? null) });
        } catch (err) {
            res.status(400).json({ error: { code: 'bad_request', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // The folders and files of another of hc's machines (`hc machine add`),
    // read there through machine.exec, for the dock of a chat whose pane runs
    // on it: that folder is not on this disk, and the same path here is
    // another computer's files (Discord: yuan2514). machine-files.ts.
    const machineArgs = (req: Request, res: Response, key: 'dir' | 'path') => {
        const machine = typeof req.query.machine === 'string' ? req.query.machine : '';
        const p = typeof req.query[key] === 'string' ? (req.query[key] as string) : '';
        if (!machine || !p.startsWith('/')) {
            res.status(400).json({ error: { code: 'bad_request', message: `machine and an absolute ${key} are required` } });
            return null;
        }
        const exec = svc.core?.machineExec;
        if (!exec) {
            res.status(503).json({ error: { code: 'unavailable', message: 'herdr-core is not running' } });
            return null;
        }
        return { exec, machine, p };
    };
    app.get('/api/herdr/machine/list', async (req: Request, res: Response) => {
        const a = machineArgs(req, res, 'dir');
        if (!a) return;
        try {
            const r = await a.exec(a.machine, machineListScript(a.p), 20);
            if (r.code === 3) return res.status(404).json({ error: { code: 'not_found', message: 'no such folder' } });
            res.json({ entries: parseMachineList(r.stdout) });
        } catch (err) {
            res.status(502).json({ error: { code: 'unavailable', message: err instanceof Error ? err.message : String(err) } });
        }
    });
    app.get('/api/herdr/machine/read', async (req: Request, res: Response) => {
        const a = machineArgs(req, res, 'path');
        if (!a) return;
        const spec = parseMachineByteRange(typeof req.headers.range === 'string' ? req.headers.range : undefined);
        const ct = machineContentType(a.p);
        let closed = false;
        req.on('close', () => {
            closed = true;
        });
        const send416 = (totalSize: number) => {
            res.setHeader('Accept-Ranges', 'bytes');
            res.setHeader('Content-Range', `bytes */${totalSize}`);
            res.status(416).end();
        };
        const streamBody = async (totalSize: number, start: number, end: number, partial: boolean, firstChunk: Buffer) => {
            const length = end >= start ? end - start + 1 : 0;
            res.setHeader('Content-Type', ct);
            res.setHeader('Accept-Ranges', 'bytes');
            res.setHeader('Cache-Control', 'private, no-cache');
            res.setHeader('Content-Length', String(length));
            if (partial) {
                res.setHeader('Content-Range', `bytes ${start}-${end}/${totalSize}`);
                res.status(206);
            } else {
                res.status(200);
            }
            if (length <= 0) {
                res.end();
                return;
            }
            const head = firstChunk.length > length ? firstChunk.subarray(0, length) : firstChunk;
            let pos = start;
            if (head.length > 0) {
                res.write(head);
                pos += head.length;
            }
            while (pos <= end && !closed && !res.writableEnded) {
                const want = Math.min(MACHINE_READ_CHUNK, end - pos + 1);
                const r = await a.exec(a.machine, machineRangeScript(a.p, pos, want), 60);
                if (r.code !== 0 || r.stdout.length === 0) break;
                const chunk = r.stdout.length > want ? r.stdout.subarray(0, want) : r.stdout;
                res.write(chunk);
                pos += chunk.length;
            }
            if (!res.writableEnded) res.end();
        };
        try {
            if (req.method === 'HEAD' || spec.mode === 'invalid' || spec.mode === 'suffix') {
                const r = await a.exec(a.machine, machineStatScript(a.p), 30);
                if (r.code === 3) return res.status(404).json({ error: { code: 'not_found', message: 'no such file' } });
                if (r.code !== 0) return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
                const parsed = parseMachineStatOut(r.stdout);
                if (!parsed) return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
                if (parsed.size > MACHINE_READ_LIMIT) return res.status(413).json({ error: { code: 'too_large', message: 'the file is too large' } });
                const resolved = resolveMachineByteRange(spec, parsed.size);
                if (!resolved) return send416(parsed.size);
                const length = resolved.end >= resolved.start ? resolved.end - resolved.start + 1 : 0;
                if (req.method === 'HEAD') {
                    res.setHeader('Content-Type', ct);
                    res.setHeader('Accept-Ranges', 'bytes');
                    res.setHeader('Cache-Control', 'private, no-cache');
                    res.setHeader('Content-Length', String(length));
                    if (resolved.partial) {
                        res.setHeader('Content-Range', `bytes ${resolved.start}-${resolved.end}/${parsed.size}`);
                        res.status(206).end();
                    } else {
                        res.status(200).end();
                    }
                    return;
                }
                const firstWant = Math.min(MACHINE_READ_CHUNK, length);
                const cr = await a.exec(a.machine, machineRangeScript(a.p, resolved.start, firstWant), 60);
                if (cr.code === 3) return res.status(404).json({ error: { code: 'not_found', message: 'no such file' } });
                if (cr.code !== 0) return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
                await streamBody(parsed.size, resolved.start, resolved.end, resolved.partial, cr.stdout);
                return;
            }
            const initStart = spec.mode === 'span' ? spec.start : 0;
            const initWant =
                spec.mode === 'span' && spec.end !== undefined ? Math.min(spec.end - spec.start + 1, MACHINE_READ_CHUNK) : MACHINE_READ_CHUNK;
            const r = await a.exec(a.machine, machineStatRangeScript(a.p, initStart, initWant), 60);
            if (r.code === 3) return res.status(404).json({ error: { code: 'not_found', message: 'no such file' } });
            if (r.code === 5) {
                const parsed = parseMachineStatOut(r.stdout);
                if (parsed) {
                    if (parsed.size > MACHINE_READ_LIMIT) return res.status(413).json({ error: { code: 'too_large', message: 'the file is too large' } });
                    return send416(parsed.size);
                }
                return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
            }
            if (r.code !== 0) return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
            const parsed = parseMachineStatOut(r.stdout);
            if (!parsed) return res.status(502).json({ error: { code: 'unavailable', message: 'could not read the file' } });
            if (parsed.size > MACHINE_READ_LIMIT) return res.status(413).json({ error: { code: 'too_large', message: 'the file is too large' } });
            const resolved = resolveMachineByteRange(spec, parsed.size);
            if (!resolved) return send416(parsed.size);
            await streamBody(parsed.size, resolved.start, resolved.end, resolved.partial, parsed.body);
        } catch (err) {
            if (!res.headersSent) {
                res.status(502).json({ error: { code: 'unavailable', message: err instanceof Error ? err.message : String(err) } });
            } else if (!res.writableEnded) {
                res.end();
            }
        }
    });

    // Each chat's goal and loop, as its agent keeps them (keep-going.ts), by
    // pane id: the chip in its header and the mark on its row.
    app.get('/api/herdr/ongoing', async (req: Request, res: Response) => {
        try {
            const pane = typeof req.query.pane === 'string' && req.query.pane ? req.query.pane : undefined;
            res.json({ ongoing: await svc.ongoingDetails(pane), now: Date.now() });
        } catch (err) {
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    // A chat's recaps (recap.ts): GET reads them; POST, sent when a chat
    // comes into view, writes one first when its agent has been quiet a
    // while. Each hangs after the chat item named by `after`.
    const recapRoute = (write: boolean) => async (req: Request, res: Response) => {
        const pane = String((write ? req.body?.pane_id : req.query.pane) ?? '');
        if (!pane) return res.status(400).json({ error: { code: 'bad_request', message: write ? 'expected {pane_id}' : 'expected ?pane=' } });
        try {
            const out = await svc.recapsFor(pane, write);
            if ('error' in out) return res.json({ error: { code: out.error, message: 'no chat transcript for this pane' } });
            res.json(out);
        } catch (err) {
            res.json({ error: { code: 'read_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    };
    app.get('/api/herdr/recap', recapRoute(false));
    app.post('/api/herdr/recap', recapRoute(true));

    // The replies a finished turn suggests over the composer (replies.ts).
    app.post('/api/herdr/replies', async (req: Request, res: Response) => {
        const reply = typeof req.body?.reply === 'string' ? req.body.reply : '';
        const ask = typeof req.body?.ask === 'string' ? req.body.ask : '';
        if (!reply.trim()) return res.status(400).json({ error: { code: 'bad_request', message: 'expected {reply}' } });
        res.json(await svc.replies.repliesFor(ask, reply));
    });

    app.post('/api/herdr/step-summaries', async (req: Request, res: Response) => {
        const body = (req.body ?? {}) as Record<string, unknown>;
        if (!Array.isArray(body.groups)) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'groups[] is required' } });
        }
        if (!options.resolveStepSummaries) {
            return res.json({ summaries: {}, pending: [] });
        }
        const paneId = typeof body.pane_id === 'string' ? body.pane_id : '';
        const sessionId = typeof body.session_id === 'string' ? body.session_id : '';
        const generate = typeof body.generate === 'boolean' ? body.generate : true;
        const groups = body.groups
            .slice(0, 100)
            .map((item: unknown) => {
                if (!item || typeof item !== 'object') return null;
                const g = item as Record<string, unknown>;
                const rawTools = Array.isArray(g.tools) ? g.tools : [];
                const tools = rawTools
                    .map((ti: unknown) => {
                        if (!ti || typeof ti !== 'object') return null;
                        const t = ti as Record<string, unknown>;
                        const name = typeof t.name === 'string' ? t.name : '';
                        const summary = typeof t.summary === 'string' ? t.summary : undefined;
                        const arg = typeof t.arg === 'string' ? t.arg : undefined;
                        if (!name && !summary && !arg) return null;
                        return {
                            id: typeof t.id === 'string' ? t.id : undefined,
                            name,
                            summary,
                            arg,
                            isError: t.is_error === true,
                        };
                    })
                    .filter((t): t is NonNullable<typeof t> => t !== null);
                const segmentKey = typeof g.segment_key === 'string' ? g.segment_key.trim() : '';
                if (!segmentKey) return null;
                const thinking = Array.isArray(g.thinking)
                    ? g.thinking.filter((x): x is string => typeof x === 'string' && x.trim().length > 0)
                    : undefined;
                return {
                    segmentKey,
                    firstItemId: typeof g.first_item_id === 'string' ? g.first_item_id : undefined,
                    tools,
                    thinking,
                    context: typeof g.context === 'string' ? g.context : undefined,
                };
            })
            .filter((g): g is NonNullable<typeof g> => g !== null);
        try {
            const out = await options.resolveStepSummaries(paneId, sessionId, groups, generate);
            res.json(out);
        } catch (err) {
            res.status(500).json({ error: { code: 'summary_failed', message: err instanceof Error ? err.message : String(err) } });
        }
    });

    app.post('/api/herdr/pr/merge', async (req: Request, res: Response) => {
        const { pane, number } = (req.body ?? {}) as { pane?: unknown; number?: unknown };
        if (typeof pane !== 'string' || typeof number !== 'number' || !Number.isInteger(number) || number <= 0) {
            return res.status(400).json({ error: { code: 'bad_request', message: 'pane and number are required' } });
        }
        const cwd = svc.localCwdOf(pane);
        if (!cwd) return res.status(404).json({ error: { code: 'not_found', message: 'no folder for this pane' } });
        res.json(await prs.merge(cwd, number));
    });

    // The pane's folder for the phone to browse, read-only. Paths are
    // relative to it and never lead out (see paneFilePath).
    const paneRoot = (req: Request, res: Response): string | null => {
        const cwd = svc.cwdOf(String(req.query.pane ?? ''));
        if (!cwd) {
            res.status(404).json({ error: 'no folder for this pane' });
            return null;
        }
        return cwd;
    };

    app.get('/api/herdr/files', async (req: Request, res: Response) => {
        const root = paneRoot(req, res);
        if (!root) return;
        const real = paneFilePath(root, '');
        if (!real) return res.status(404).json({ error: 'folder not found' });
        const showHiddenFiles = req.query.showHiddenFiles === 'true';
        try {
            // `dir`: that one folder's entries, read as the phone opens it.
            // The whole tree (up to 20,000 entries in one answer) froze a
            // phone browsing a big workspace (Discord: xsw). Its subfolders
            // come with empty `children`; the answer echoes `dir`, which an
            // older Alma's doesn't, so a phone knows a whole tree came back.
            if (typeof req.query.dir === 'string') {
                const dir = req.query.dir.replace(/\\/g, '/').replace(/^\/+|\/+$/g, '');
                const folder = paneFilePath(root, dir);
                if (!folder || !fs.statSync(folder).isDirectory()) return res.status(404).json({ error: 'folder not found' });
                const files = await buildFileTree(real, dir, { showHiddenFiles, maxDepth: 1 });
                return res.json({ files, root, dir });
            }
            const files = await buildFileTreeShared(real, { showHiddenFiles });
            res.json({ files, root });
        } catch (err) {
            res.status(500).json({ error: err instanceof Error ? err.message : String(err) });
        }
    });

    app.get('/api/herdr/files/content', async (req: Request, res: Response) => {
        const root = paneRoot(req, res);
        if (!root) return;
        const file = paneFilePath(root, String(req.query.path ?? ''));
        if (!file) return res.status(404).json({ error: 'File not found' });
        const maxBytes = Number.parseInt(String(req.query.maxBytes ?? ''), 10);
        try {
            // Absolute: already resolved and checked above.
            res.json(await getFileContent('', file, { maxBytes: Number.isFinite(maxBytes) ? maxBytes : undefined }));
        } catch (err) {
            if ((err as { code?: string })?.code === 'EISDIR') return res.status(400).json({ error: 'Path is a directory' });
            res.status(500).json({ error: err instanceof Error ? err.message : String(err) });
        }
    });

    app.get('/api/herdr/files/binary', (req: Request, res: Response) => {
        const root = paneRoot(req, res);
        if (!root) return;
        const file = paneFilePath(root, String(req.query.path ?? ''));
        let st: fs.Stats | null = null;
        try {
            st = file ? fs.statSync(file) : null;
        } catch {
            /* gone since */
        }
        if (!file || !st?.isFile()) return res.status(404).json({ error: 'File not found' });
        if (st.size > 50 * 1024 * 1024) return res.status(413).json({ error: 'Too large to preview' });
        res.sendFile(file, { dotfiles: 'allow', headers: { 'Cache-Control': 'no-store' } });
    });

    // `alma herdr put`: a file into a pane's folder (or `to`, a folder from
    // it), on the pane's own machine, keeping its name ("a (1).pdf" when it
    // is taken). JSON with the bytes in base64, so it goes through another
    // computer's tunnel like any herdr call; a big one comes in parts
    // (`upload`, `offset`, the last with `done`), as /api/herdr/upload's do.
    app.post('/api/herdr/put', async (req: Request, res: Response) => {
        const fail = (status: number, code: string, message: string) => res.status(status).json({ error: { code, message } });
        const b = (req.body ?? {}) as Record<string, unknown>;
        const pane = typeof b.pane === 'string' ? b.pane.trim() : '';
        const name = uploadName(b.name);
        if (!pane || !name || typeof b.data !== 'string') return fail(400, 'bad_request', 'expected {pane, name, data: base64}');
        if (!svc.hasPane(pane)) return fail(404, 'pane_not_found', `pane ${pane} is not open`);
        const single = b.upload === undefined;
        const part = appendUploadPart(
            options.dataDir,
            single ? `put-${crypto.randomBytes(8).toString('hex')}` : b.upload,
            single ? 0 : Number(b.offset),
            Buffer.from(b.data, 'base64')
        );
        if ('error' in part) return fail(part.status, 'bad_part', part.error);
        if (!single && b.done !== true) return res.json({ received: part.size });
        const r = await placePut({
            file: part.file,
            bytes: part.size,
            name,
            pane,
            to: typeof b.to === 'string' ? b.to : '',
            cwd: svc.cwdOf(pane),
            machine: svc.paneMachine(pane),
            coreCall: (method, params, timeoutMs) => svc.coreCall(method, params, timeoutMs),
        });
        if ('error' in r) return fail(r.status, r.error, r.message);
        res.json(r);
    });

    // An image or file from the phone. Its path goes into the prompt; Claude
    // Code attaches image paths it is given and reads any other file. A file
    // keeps its name (`?name=`), in a folder of its own. A big one comes in
    // parts (`?upload=<id>&offset=<n>`, the last with `&done=1`); each part
    // before the last answers with the bytes held so far.
    app.post('/api/herdr/upload', express.raw({ type: () => true, limit: '30mb' }), async (req: Request, res: Response) => {
        try {
            pruneUploads(options.dataDir);
        } catch {
            /* best effort */
        }
        const name = uploadName(req.query.name);
        const machine = typeof req.query.machine === 'string' ? req.query.machine.trim() : '';
        const coreCall = (method: string, params: Record<string, unknown>, timeoutMs: number) => svc.coreCall(method, params, timeoutMs);
        if (req.query.upload !== undefined) {
            if (!name) return res.status(400).send('a file in parts needs a name');
            if (!Buffer.isBuffer(req.body)) return res.status(400).send('empty upload');
            let part: ReturnType<typeof appendUploadPart>;
            try {
                part = appendUploadPart(options.dataDir, req.query.upload, Number(req.query.offset), req.body);
            } catch (err) {
                return res.status(500).send(err instanceof Error ? err.message : String(err));
            }
            if ('error' in part) return res.status(part.status).json({ error: part.error });
            if (req.query.done !== '1') return res.json({ received: part.size });
            const stamp = new Date().toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15);
            const base = `${stamp}-${crypto.randomBytes(4).toString('hex')}`;
            if (machine) {
                try {
                    const remotePath = await uploadRemoteMachineFromFile(coreCall, machine, base, name, '', part.file);
                    try {
                        fs.unlinkSync(part.file);
                    } catch {
                        /* gone */
                    }
                    return res.json({ path: remotePath });
                } catch (err) {
                    try {
                        fs.unlinkSync(part.file);
                    } catch {
                        /* gone */
                    }
                    return res.status(500).send(err instanceof Error ? err.message : String(err));
                }
            }
            const dir = path.join(options.dataDir, 'uploads', base);
            const file = path.join(dir, name);
            try {
                fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
                fs.renameSync(part.file, file);
            } catch (err) {
                return res.status(500).send(err instanceof Error ? err.message : String(err));
            }
            return res.json({ path: file });
        }
        const ext =
            UPLOAD_TYPES[
                String(req.headers['content-type'] ?? '')
                    .split(';')[0]
                    .trim()
            ];
        if (!ext && !name) return res.status(415).send('unsupported image type');
        if (!Buffer.isBuffer(req.body) || req.body.length === 0) return res.status(400).send('empty upload');
        const stamp = new Date().toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15);
        const base = `${stamp}-${crypto.randomBytes(4).toString('hex')}`;
        if (machine) {
            try {
                const remotePath = await uploadRemoteMachineBuffer(coreCall, machine, base, name ?? '', ext ?? '', req.body);
                return res.json({ path: remotePath });
            } catch (err) {
                return res.status(500).send(err instanceof Error ? err.message : String(err));
            }
        }
        const dir = name ? path.join(options.dataDir, 'uploads', base) : path.join(options.dataDir, 'uploads');
        const file = path.join(dir, name ?? `${base}${ext}`);
        try {
            fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
            fs.writeFileSync(file, req.body, { mode: 0o600, flag: 'wx' });
        } catch (err) {
            return res.status(500).send(err instanceof Error ? err.message : String(err));
        }
        res.json({ path: file });
    });
}

/**
 * Serves the herdr sockets; returns false for any other path so the caller
 * goes on. `/ws/herdr` carries topology and status; `/ws/herdr/chat`
 * follows one pane's transcript; `/ws/herdr/screen` pushes one pane's screen.
 */
export function handleHerdrSocket(ws: WebSocket, url: URL): boolean {
    if (url.pathname === '/ws/herdr') {
        if (!service) return closeUnavailable(ws);
        serveEvents(service, ws, url.searchParams.get('client') !== 'desktop', url.searchParams.get('delta') === '1');
        return true;
    }
    if (url.pathname === '/ws/herdr/chat') {
        if (!service) return closeUnavailable(ws);
        void serveChatStream(service, ws, url);
        return true;
    }
    if (url.pathname === '/ws/herdr/screen') {
        if (!service) return closeUnavailable(ws);
        serveScreenStream(service, ws, url);
        return true;
    }
    return false;
}

function closeUnavailable(ws: WebSocket): true {
    ws.close(1011, 'herdr is not available');
    return true;
}

function keepAlive(ws: WebSocket): () => void {
    let alive = true;
    ws.on('pong', () => (alive = true));
    const timer = setInterval(() => {
        if (!alive) return ws.terminate();
        alive = false;
        try {
            ws.ping();
        } catch {
            /* closing */
        }
    }, PING_MS);
    return () => clearInterval(timer);
}

function serveEvents(svc: HerdrService, ws: WebSocket, phone: boolean, deltas: boolean): void {
    // Another computer's Alma watching is no sign the phone app knows the feature.
    if (phone) svc.markPhoneSeen();
    const sendJson = (message: unknown): boolean => {
        // A phone that can't keep up only misses intermediate states; the
        // next snapshot it receives is complete.
        if (ws.readyState !== ws.OPEN || ws.bufferedAmount >= 4 * 1024 * 1024) return false;
        ws.send(JSON.stringify(message));
        return true;
    };
    // With ?delta=1 snapshots after the first go out as what changed (./snapshotDelta.ts).
    // For non-delta clients, deduplicate consecutive identical snapshot JSON payloads per socket.
    let lastSnapshotHash: string | null = null;
    const sendDeduped = (message: HerdrHubMessage): void => {
        if (message.type === 'snapshot' && process.env.ALMA_NO_WS_SNAPSHOT_DEDUP !== '1') {
            if (ws.readyState !== ws.OPEN || ws.bufferedAmount >= 4 * 1024 * 1024) return;
            const raw = JSON.stringify(message);
            const hash = crypto.createHash('sha256').update(raw).digest('base64');
            if (hash === lastSnapshotHash) return;
            lastSnapshotHash = hash;
            ws.send(raw);
            return;
        }
        void sendJson(message);
    };
    const send: (message: HerdrHubMessage) => void = deltas ? snapshotSender(sendJson) : sendDeduped;
    const { initial, leave } = svc.hub.join(send);
    initial.forEach(send);
    send({ type: 'pins', tabs: svc.pins.list(), workspaces: svc.pins.listWorkspaces() });
    send({ type: 'groups', groups: svc.groups.list() });
    send({ type: 'later', tabs: svc.later.list() });
    send({ type: 'archived', count: svc.archivedCount() });
    send(svc.migrateMessage());
    svc.hub.kick();
    const stopPing = keepAlive(ws);
    ws.on('close', () => {
        leave();
        stopPing();
    });
}

/**
 * Whether a chat stream following `followed` has to start over: the pane is
 * in another session, or, for pi, in none: a pi run anew in the pane has no
 * session until its first message, and the stream went on showing the one
 * before it while the terminal showed the new pi empty. (A Claude or Codex
 * pane's session can be unknown for a moment, as across /clear; that keeps
 * the stream.)
 */
export function chatSessionLeft(
    format: string,
    followed: string,
    current: string | null,
    paneKnown: boolean,
    explicitlyLeft = false
): boolean {
    if (current) return current !== followed;
    if (!paneKnown) return false;
    return format === 'pi' || (format === 'codex' && explicitlyLeft);
}

// Follows a transcript and pushes items as Claude Code appends them. When the
// pane starts another session (for example after /clear) it says so and the
// phone reloads.
/** A pi or omp session file on this computer (its own folder, not a copy of another machine's): its message being written. */
function piLiveFollowFor(transcript: HerdrTranscript): PiLiveFollow | null {
    if (transcript.format !== 'pi') return null;
    const home = os.homedir();
    const roots = [
        path.join(home, '.pi', 'agent', 'sessions') + path.sep,
        path.join(home, '.omp', 'agent', 'sessions') + path.sep,
        path.join(home, '.omp', 'profiles') + path.sep,
    ];
    const id = piSessionIdOf(transcript.path);
    return id && roots.some(r => transcript.path.startsWith(r)) ? new PiLiveFollow(transcript.path, id) : null;
}

async function serveChatStream(svc: HerdrService, ws: WebSocket, url: URL): Promise<void> {
    const pane = url.searchParams.get('pane') ?? '';
    await svc.prepareTranscript(pane);
    if (ws.readyState !== ws.OPEN) return;
    const found = svc.transcriptFor(pane);
    if ('error' in found) {
        ws.close(4404, found.error);
        return;
    }
    const { transcript, sessionId } = found;
    // Open on a client: not idle, so it stays awake (sleep.ts).
    ws.on('close', svc.viewing(pane));
    let offset = Math.max(0, Number.parseInt(url.searchParams.get('from') ?? '0', 10) || 0);
    // An offset past the end is another file's (a client still holding the
    // session it was in before). Reading this one from the top would push its
    // whole history as new, below the latest messages; the client has just
    // loaded the latest page, so follow from the end.
    const fileStat = () => {
        try {
            const st = fs.statSync(transcript.path);
            return { size: st.size, ino: st.ino };
        } catch {
            return null;
        }
    };
    const initStat = fileStat();
    const startIno = initStat && initStat.ino > 0 ? initStat.ino : 0;
    if (initStat !== null && offset > initStat.size) offset = initStat.size;
    const tools = new Map<string, HerdrChatItem>();
    // Background subagents still running, watched until their meta file says they finished.
    const agents = new Map<string, HerdrChatItem>();
    const watchAgents = (items: HerdrChatItem[]) => {
        if (transcript.format !== 'claude') return;
        for (const item of items) if (item.tool?.background && !item.tool.done) agents.set(item.tool.id, item);
    };
    const piLive = piLiveFollowFor(transcript);
    // Seed recent tool calls so results that arrive later find their call, and
    // mark finished pi messages so a stale pi-live file never replays them even
    // past TAIL_BYTES (e.g. after a multi-MB screenshot toolResult).
    if (offset > 0) {
        try {
            const seed = transcript.readBefore(offset, 40).items;
            for (const item of seed) {
                if (item.tool && !item.tool.done) tools.set(item.tool.id, item);
            }
            transcript.keepSaid(tools, seed);
            watchAgents(seed);
            piLive?.finished(seed);
        } catch {
            /* the stream still works, results just show as new calls */
        }
    }
    let lastSent = Date.now();
    const send = (message: unknown) => {
        if (ws.readyState !== ws.OPEN) return;
        ws.send(JSON.stringify(message));
        lastSent = Date.now();
    };
    // Messages typed while the agent works wait in Claude Code's queue; the
    // file only changes when one is added or taken, so it is replayed then.
    let queued = '';
    let todosSent = '';
    let settings = '';
    let queueChecked = -1;
    const sendTodosFrom = (items: HerdrChatItem[]) => {
        const todos = extractTodosFromItems(items);
        if (todos === null) return;
        const next = JSON.stringify(todos);
        if (next !== todosSent) {
            todosSent = next;
            send({ type: 'todos', todos });
        }
    };
    const sendQueue = () => {
        if (queueChecked === offset) return;
        queueChecked = offset;
        try {
            const next = JSON.stringify(transcript.pendingQueue());
            if (next !== queued) {
                queued = next;
                send({ type: 'queued', queued: JSON.parse(next) });
            }
            // A reply or a /model or /effort changes what the picker shows.
            sendSettings();
        } catch {
            /* the next change retries */
        }
    };
    // The model config changes with no line in the transcript (a settings
    // file edited, a Claude restarted with other variables): it is looked at
    // every few seconds and sent with the settings when it moves.
    let models = '';
    const sendSettings = () => {
        const current = transcript.agentSettings();
        const now = JSON.stringify(models ? { ...current, models: JSON.parse(models) } : current);
        if (now !== settings) {
            settings = now;
            send({ type: 'settings', settings: JSON.parse(now) });
        }
    };
    let modelsAsking = false;
    const checkModels = () => {
        if (transcript.format !== 'claude' || modelsAsking) return;
        modelsAsking = true;
        void claudeModels
            .get(transcript.path, sessionId, transcript.agentSettings().cwd)
            .then(config => {
                const next = config ? JSON.stringify(config) : '';
                if (next === models) return;
                models = next;
                // Only once the client has had settings at all: the first ones come with the queue.
                if (settings) sendSettings();
            })
            .catch(() => {})
            .finally(() => (modelsAsking = false));
    };
    checkModels();
    let agentTicks = 0;
    let modelTicks = 0;
    let pathTicks = 0;
    // An agy conversation that is rewound keeps its transcript, and its later
    // steps start again from an earlier index: the client reloads to drop the
    // abandoned branch (Discord: OLIVERRRR).
    const agy = transcript.format === 'agy';
    let branch = '';
    let agyCount: number | undefined;
    let agyTicks = 0;
    let agyCopyTicks = 0;
    let agyPending: AgyPendingFull[] = [];
    const agyAddPending = (items: AgyPendingFull[]) => {
        for (const it of items) {
            const idx = agyPending.findIndex(p => p.offset === it.offset);
            if (idx >= 0) agyPending[idx] = it;
            else {
                agyPending.push(it);
                if (agyPending.length > 32) agyPending.splice(0, agyPending.length - 32);
            }
        }
    };
    const agyRewound = (): boolean => {
        try {
            if (++agyTicks % AGY_INDEX_TICKS === 0) {
                const index = agyIndexEntry(transcript.path);
                transcript.agyIndexed(index, agyCount);
                if (index) agyCount = index.count;
            }
            return transcript.agyBranch() !== branch;
        } catch {
            return false;
        }
    };
    if (agy) {
        try {
            const index = agyIndexEntry(transcript.path);
            transcript.agyIndexed(index);
            if (index) agyCount = index.count;
            // Rewound between the client's page and this stream: the page is the old branch.
            branch = transcript.agyRewindAfter(offset) && offset > 0 ? '?' : transcript.agyBranch();
            if (offset > 0) agyAddPending(transcript.agyPendingIn(0, offset));
        } catch {
            /* read on the first tick */
        }
    }
    const timer = setInterval(() => {
        // An agent on another machine: its copy here is brought up to date for the next tick.
        void svc.prepareTranscript(pane);
        // The snapshot names the session; finding its file means scanning
        // folders, which is left to the phone's reload.
        const current = svc.sessionOf(pane);
        const left = transcript.format === 'codex' && svc.codexLeftSession(pane, sessionId);
        if (chatSessionLeft(transcript.format, sessionId, current, svc.hasPane(pane), left)) {
            send({ type: 'session_changed', session_id: current });
            ws.close(1000, 'session changed');
            return;
        }
        // The file was replaced under us (shorter, inode replaced, or resolved
        // transcript file moved): the client starts over rather than taking the
        // new file's history as new items or tailing a dead file.
        const now = fileStat();
        const replacedIno = now !== null && startIno > 0 && now.ino > 0 && now.ino !== startIno;
        const pathMoved =
            ++pathTicks % AGENT_CHECK_TICKS === 0 &&
            (() => {
                const cur = svc.transcriptFor(pane);
                return !('error' in cur) && cur.sessionId === sessionId && cur.transcript.path !== transcript.path;
            })();
        // A copy of an agy conversation's database stands in until agy writes its own transcript.
        const ownFile = agy && isAgyHistoryCopy(transcript.path) && ++agyCopyTicks % AGY_INDEX_TICKS === 0 && findAgyTranscript(sessionId) !== null;
        if ((now !== null && now.size < offset) || replacedIno || pathMoved || (agy && agyRewound()) || ownFile) {
            send({ type: 'session_changed', session_id: sessionId });
            ws.close(1000, 'transcript replaced');
            return;
        }
        try {
            const prevOffset = offset;
            const read = transcript.readFrom(offset, tools);
            if (read.offset < offset) {
                send({ type: 'session_changed', session_id: sessionId });
                ws.close(1000, 'transcript replaced');
                return;
            }
            if (read.items.length > 0 || read.offset !== offset) {
                offset = read.offset;
                if (agy && offset > prevOffset) agyAddPending(transcript.agyPendingIn(prevOffset, offset));
                watchAgents(read.items);
                piLive?.finished(read.items);
                send({ type: 'items', items: read.items, end: offset });
                sendTodosFrom(read.items);
            }
            if (agy && agyPending.length > 0) {
                const { upgraded, remaining } = transcript.agyUpgradePending(agyPending, tools);
                agyPending = remaining;
                if (upgraded.length > 0) {
                    send({ type: 'items', items: upgraded, end: offset });
                    sendTodosFrom(upgraded);
                }
            }
            // pi's reply while it is written, which its session file has only once it is done (pi-live.ts).
            const live = piLive?.next(m => transcript.parsePiLive(m));
            if (live) {
                send({ type: 'items', items: live, end: offset });
                sendTodosFrom(live);
            }
            sendQueue();
            // agy's model, level and mode move with no line in the transcript
            // (/model, /effort, Shift+Tab): its log says, looked at every few ticks.
            if (agy && settings && agyTicks % AGY_INDEX_TICKS === 0) sendSettings();
            if (++modelTicks % MODEL_CHECK_TICKS === 0) checkModels();
            if (agents.size > 0 && ++agentTicks % AGENT_CHECK_TICKS === 0) {
                const settled = settleBackgroundSubagents(transcript.path, agents.values());
                for (const item of settled) {
                    agents.delete(item.tool!.id);
                    const call = tools.get(item.tool!.id);
                    if (call?.tool) call.tool.done = true;
                }
                if (settled.length > 0) send({ type: 'items', items: settled, end: offset });
            }
        } catch {
            /* the file may be mid-rotation; try again next tick */
        }
        if (Date.now() - lastSent >= CHAT_TICK_MS) send({ type: 'tick', end: offset });
        // Forget finished calls so the map stays small on long sessions.
        if (tools.size > 200) for (const [k, v] of tools) if (v.tool?.done) tools.delete(k);
    }, STREAM_POLL_MS);
    // Say so at once: a client only trusts the silence to mean a dead link
    // once it knows this Mac ticks, and a link lost before the first tick
    // used to leave it waiting on a stream that would never speak again.
    send({ type: 'tick', end: offset });
    // Push any in-flight pi reply immediately instead of waiting STREAM_POLL_MS.
    try {
        const initialLive = piLive?.next(m => transcript.parsePiLive(m));
        if (initialLive) {
            send({ type: 'items', items: initialLive, end: offset });
            sendTodosFrom(initialLive);
        }
    } catch {
        /* the next tick retries */
    }
    const sink = { pane, sessionId, send };
    chatSummarySinks.add(sink);
    const stopPing = keepAlive(ws);
    ws.on('close', () => {
        chatSummarySinks.delete(sink);
        clearInterval(timer);
        stopPing();
    });
}

const chatSummarySinks = new Set<{ pane: string; sessionId: string; send: (message: unknown) => void }>();

/** Pushes an async step-group summary update to open /ws/herdr/chat streams watching the pane or session. */
export function broadcastHerdrStepSummary(paneId: string | undefined, sessionId: string | undefined, segmentKey: string, summaries: unknown): void {
    if (!segmentKey || !summaries) return;
    const msg = { type: 'step_summary', segment_key: segmentKey, summaries };
    for (const sink of chatSummarySinks) {
        if ((paneId && sink.pane === paneId) || (sessionId && sink.sessionId === sessionId)) {
            sink.send(msg);
        }
    }
}

/** The screen streams open now, by pane, so input to a pane can hurry its own. */
const screenStreams = new Map<string, Set<HerdrScreenStream>>();
const INPUT_METHODS = new Set(['pane.send_text', 'pane.send_keys', 'pane.send_input', 'agent.send_keys']);

function nudgeScreens(pane: unknown): void {
    if (typeof pane !== 'string') return;
    for (const stream of screenStreams.get(pane) ?? []) stream.nudge();
}

// Pushes a pane's screen whenever it changes, with the payload pane.read
// returns, so the phone stops polling it over the relay.
function serveScreenStream(svc: HerdrService, ws: WebSocket, url: URL): void {
    const pane = url.searchParams.get('pane') ?? '';
    if (!pane) {
        ws.close(4400, 'pane required');
        return;
    }
    const stream = new HerdrScreenStream(
        svc,
        pane,
        message => {
            // A phone that can't keep up skips frames; the next one is whole.
            if (ws.readyState !== ws.OPEN || ws.bufferedAmount >= 1024 * 1024) return false;
            ws.send(JSON.stringify(message));
            return true;
        },
        end => {
            if (ws.readyState === ws.OPEN) ws.send(JSON.stringify(end));
            ws.close(4404, end.reason);
        }
    );
    stream.start();
    ws.on('close', svc.viewing(pane));
    // A desktop's terminal view sends the grid it has room for: a herdr-core
    // pane is held at that size while the view is open, and after it closes
    // until another view takes it (hold-park.ts), so a full-screen program's
    // last row is on screen. The phone watches, and asks for the rows above
    // its keyboard only while that is up (ViewHold).
    const hold = new ViewHold(
        (cols, rows) => svc.holdSize(pane, cols, rows),
        h => svc.parkHold(pane, h)
    );
    let terminal: (() => void) | null = null;
    ws.on('message', (data: unknown, isBinary: boolean) => {
        if (isBinary) return;
        const text = String(data);
        if (screenReleaseRequest(text)) {
            hold.release();
            stream.resized();
            return;
        }
        const size = screenSizeRequest(text);
        if (!size) return;
        terminal ??= svc.viewingTerminal(pane);
        if (hold.ask(size.cols, size.rows, size.typing)) stream.resized();
    });
    const streams = screenStreams.get(pane) ?? new Set<HerdrScreenStream>();
    streams.add(stream);
    screenStreams.set(pane, streams);
    const stopPing = keepAlive(ws);
    ws.on('close', () => {
        hold.release();
        terminal?.();
        stream.stop();
        streams.delete(stream);
        if (!streams.size && screenStreams.get(pane) === streams) screenStreams.delete(pane);
        stopPing();
    });
}

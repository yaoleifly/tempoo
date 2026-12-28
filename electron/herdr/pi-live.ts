// pi's session identity and reply while it streams.
//
// pi does not report which session it is in to herdr-core (and renames its
// process to plain `pi`, hiding `--session` / `-c`), and writes a reply into
// its session file only once the whole message is done (thinking, text and
// tool calls together). The Alma-managed pi extension below solves both:
//   1. Session identity: writes `~/.cache/alma/pi-sessions/<pid>.json` (atomic
//      rename, removed on session_shutdown) and, when `HC_TERMINAL_ID` and
//      `HC_TERMINAL_SOCKET` are set, labels the herdr-core terminal with
//      `alma.session=pi:id:<id>` and `alma.session.by=pi-ext:<pid>`. Matching
//      by foreground pid guarantees multiple pis in one folder, woken chats,
//      `/new`, `/resume`, `/fork`, and nested pis never drop or swap sessions.
//   2. Live streaming: on each `message_update` (at most every EVERY_MS) puts
//      the partial assistant message in `~/.cache/alma/pi-live/<session id>.json`,
//      flushes the final snapshot on assistant `message_end` (which pi emits
//      before appending to the `.jsonl` file), and removes it on
//      `tool_execution_start`, `turn_end`, `agent_end`, or `session_shutdown`.
//      The chat stream (index.ts) shows it with the ids the finished message
//      gets (transcript.ts, piMessageId), so the finished one takes its place.

import fs from 'fs';
import os from 'os';
import path from 'path';

export const PI_LIVE_EXTENSION_NAME = 'alma-live.ts';
export const PI_LIVE_MARKER = '// alma-managed-extension: Alma keeps this file up to date. Copy it under another name to keep your changes.';
/** Prefix on `alma.session.by` written by `alma-live.ts` (`pi-ext:<pid>`). */
export const PI_EXT_LABEL_PREFIX = 'pi-ext:';

const VALID_ID = /^[A-Za-z0-9._-]+$/;
/** Stale `<pid>.json` files older than this whose pid is gone are pruned. */
const PRUNE_AGE_MS = 24 * 60 * 60 * 1000;

/** Where the extension leaves the message being written, one file per session. */
export function piLiveDir(home = os.homedir()): string {
    return path.join(home, '.cache', 'alma', 'pi-live');
}

/** Where the extension writes each live pi TUI process's current session, one file per pid. */
export function piSessionsDir(home = os.homedir()): string {
    return path.join(home, '.cache', 'alma', 'pi-sessions');
}

/** `alma.session.by` value for a pi session reported directly by process `pid`. */
export function piExtLabel(pid: number): string {
    return `${PI_EXT_LABEL_PREFIX}${pid}`;
}

/** The pid from `pi-ext:<pid>`, or null for any other label. */
export function piExtPidOf(label: string | undefined | null): number | null {
    if (!label || !label.startsWith(PI_EXT_LABEL_PREFIX)) return null;
    const raw = label.slice(PI_EXT_LABEL_PREFIX.length);
    if (!/^[1-9]\d*$/.test(raw)) return null;
    const n = Number(raw);
    return Number.isSafeInteger(n) && n > 0 ? n : null;
}

export const PI_LIVE_EXTENSION = `${PI_LIVE_MARKER}
//
// Alma shows a herdr pane's pi conversation as a chat, read from pi's
// session file. This tells Alma which session this pi TUI process is in
// (even with many pis in one folder, or across wake / /new / /resume / /fork),
// and hands Alma each assistant reply while pi writes it.
// @ts-nocheck

import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";

const DIR = path.join(os.homedir(), ".cache", "alma", "pi-live");
const SESS_DIR = path.join(os.homedir(), ".cache", "alma", "pi-sessions");
const PERM_DIR = path.join(os.homedir(), ".cache", "alma", "pi-permissions");
const EVERY_MS = 120;
const PIPE_RE = /^[\\\\/]{2}[.?][\\\\/]pipe[\\\\/]/i;
const ID_RE = /^[A-Za-z0-9._-]+$/;
const PERM_SAFE_RE = /[^A-Za-z0-9._-]/g;
const READONLY_TOOLS = new Set(["read", "grep", "find", "ls"]);
const OMP_PATH_RE = /(?:^|[\\\\/])\\.omp[\\\\/]/i;
const SELF_OMP = (() => {
  try {
    return typeof import.meta.url === "string" && OMP_PATH_RE.test(import.meta.url);
  } catch {
    return false;
  }
})();

export default function (pi) {
  // A herdr pane: HERDR_ENV in herdr's command line, HC_TERMINAL_ID in
  // herdr-core (Herdr.app), which sets no HERDR_ENV.
  const hcTerminal = process.env.HC_TERMINAL_ID || "";
  const hcSocket = process.env.HC_TERMINAL_SOCKET || "";
  const herdrPane = process.env.HERDR_ENV === "1" ? process.env.HERDR_PANE_ID || "" : "";
  if (process.env.HERDR_ENV !== "1" && !hcTerminal) return;
  const terminalId = hcTerminal || herdrPane;
  const pidFile = path.join(SESS_DIR, process.pid + ".json");
  const permKey = terminalId ? terminalId.replace(PERM_SAFE_RE, "_") : "";
  const permFile = permKey ? path.join(PERM_DIR, permKey + ".json") : "";
  let tui = false;
  let sessionBypass = false;
  let file = "";
  let pending = null;
  let timer;
  let last = 0;
  let boundId = "";
  let boundFile = "";
  let seq = 0;
  const agentOf = (sessionFile) => (OMP_PATH_RE.test(sessionFile || "") || SELF_OMP ? "omp" : "pi");
  const persistSession = (ctx) => {
    try {
      const p = ctx?.sessionManager?.ensureOnDisk?.();
      if (p && typeof p.catch === "function") p.catch(() => {});
    } catch {}
  };

  const idOf = (ctx) => {
    try {
      const id = ctx?.sessionManager?.getSessionId?.();
      return typeof id === "string" && ID_RE.test(id) ? id : "";
    } catch {
      return "";
    }
  };
  const sessionFileOf = (ctx) => {
    try {
      const sf = ctx?.sessionManager?.getSessionFile?.();
      if (typeof sf !== "string" || !sf) return "";
      return path.posix.isAbsolute(sf) || path.win32.isAbsolute(sf) ? sf : path.resolve(sf);
    } catch {
      return "";
    }
  };
  const cwdOf = (ctx) => {
    try {
      const c = ctx?.sessionManager?.getCwd?.();
      return typeof c === "string" ? c : "";
    } catch {
      return "";
    }
  };
  const fileOf = (ctx) => {
    const id = idOf(ctx);
    return id ? path.join(DIR, id + ".json") : "";
  };
  const hcEndpoint = () => (process.platform === "win32" && !PIPE_RE.test(hcSocket) ? "\\\\\\\\.\\\\pipe\\\\" + hcSocket : hcSocket);
  const sendTerminalLabels = (labels) => {
    if (!hcTerminal || !hcSocket) return;
    const payload = JSON.stringify({
      id: "alma-pi:" + process.pid + ":" + ++seq,
      jsonrpc: "2.0",
      method: "terminal.label",
      params: { terminal: hcTerminal, labels },
    }) + "\\n";
    try {
      let done = false;
      const sock = net.createConnection(hcEndpoint());
      let to;
      const finish = () => {
        if (done) return;
        done = true;
        if (to) clearTimeout(to);
        sock.destroy();
      };
      sock.unref?.();
      sock.on("error", finish);
      sock.on("end", finish);
      sock.on("data", finish);
      sock.on("connect", () => {
        try {
          sock.write(payload);
        } catch {
          finish();
        }
      });
      to = setTimeout(finish, 1500);
      to.unref?.();
    } catch {}
  };
  const labelTerminal = (id, agent) => {
    if (!id) return;
    sendTerminalLabels({
      "alma.session": (agent || "pi") + ":id:" + id,
      "alma.session.by": "pi-ext:" + process.pid,
    });
  };
  const readLocalPerm = () => {
    if (!permFile) return "";
    try {
      const j = JSON.parse(fs.readFileSync(permFile, "utf8"));
      return j && (j.mode === "ask" || j.mode === "bypass") ? j.mode : "";
    } catch {
      return "";
    }
  };
  const writeLocalPerm = (mode) => {
    if (!permFile || (mode !== "ask" && mode !== "bypass")) return;
    try {
      fs.mkdirSync(PERM_DIR, { recursive: true });
      const tmp = permFile + "." + process.pid + "." + ++seq + ".tmp";
      fs.writeFileSync(tmp, JSON.stringify({ v: 1, mode, at: Date.now() }), { mode: 0o600 });
      fs.renameSync(tmp, permFile);
    } catch {}
  };
  const readRemoteLabelPerm = () => {
    if (!hcTerminal || !hcSocket) return Promise.resolve("");
    return new Promise((resolve) => {
      let settled = false;
      let buf = "";
      let to;
      let sock;
      const finish = (val) => {
        if (settled) return;
        settled = true;
        if (to) clearTimeout(to);
        try {
          sock?.destroy();
        } catch {}
        resolve(val);
      };
      try {
        sock = net.createConnection(hcEndpoint());
        sock.unref?.();
        sock.on("error", () => finish(""));
        sock.on("end", () => finish(""));
        sock.on("data", (chunk) => {
          buf += chunk.toString("utf8");
          const nl = buf.indexOf("\\n");
          if (nl < 0) return;
          try {
            const msg = JSON.parse(buf.slice(0, nl));
            const m = msg?.result?.labels?.["alma.permission_mode"];
            finish(m === "ask" || m === "bypass" ? m : "");
          } catch {
            finish("");
          }
        });
        sock.on("connect", () => {
          try {
            sock.write(
              JSON.stringify({
                id: "alma-pi:" + process.pid + ":" + ++seq,
                jsonrpc: "2.0",
                method: "terminal.get",
                params: { terminal: hcTerminal },
              }) + "\\n"
            );
          } catch {
            finish("");
          }
        });
        to = setTimeout(() => finish(""), 400);
        to.unref?.();
      } catch {
        finish("");
      }
    });
  };
  const effectivePermMode = async () => {
    if (sessionBypass) return "bypass";
    const local = readLocalPerm();
    if (local) return local;
    const label = await readRemoteLabelPerm();
    return label || "bypass";
  };
  const formatToolPrompt = (event) => {
    const name = typeof event?.toolName === "string" ? event.toolName : "tool";
    const input = event && typeof event.input === "object" && event.input ? event.input : {};
    let detail = "";
    if (typeof input.command === "string" && input.command.trim()) detail = input.command.trim();
    else if (typeof input.path === "string" && input.path.trim()) detail = input.path.trim();
    else if (typeof input.file_path === "string" && input.file_path.trim()) detail = input.file_path.trim();
    if (detail.length > 240) detail = detail.slice(0, 237) + "...";
    return detail ? "Allow " + name + "?\\n\\n  " + detail : "Allow " + name + "?";
  };
  const syncSession = (ctx, force) => {
    if (!tui) return;
    const id = idOf(ctx);
    if (!id) return;
    const sessionFile = sessionFileOf(ctx);
    const changed = id !== boundId || sessionFile !== boundFile;
    if (!force && !changed && fs.existsSync(pidFile)) return;
    const idChanged = id !== boundId;
    boundId = id;
    boundFile = sessionFile;
    try {
      fs.mkdirSync(SESS_DIR, { recursive: true });
      const tmp = pidFile + "." + ++seq + ".tmp";
      fs.writeFileSync(
        tmp,
        JSON.stringify({
          v: 1,
          pid: process.pid,
          sessionId: id,
          sessionFile,
          cwd: cwdOf(ctx),
          terminalId,
          at: Date.now(),
        })
      );
      fs.renameSync(tmp, pidFile);
    } catch {}
    if (force || idChanged) labelTerminal(id, agentOf(sessionFile));
  };
  const clearSession = () => {
    const prev = boundId;
    boundId = "";
    boundFile = "";
    if (!prev) return;
    try {
      const cur = JSON.parse(fs.readFileSync(pidFile, "utf8"));
      if (cur && cur.pid === process.pid && cur.sessionId === prev) fs.unlinkSync(pidFile);
    } catch {}
  };
  const write = () => {
    timer = undefined;
    const message = pending;
    pending = null;
    if (!message || !file) return;
    last = Date.now();
    try {
      fs.mkdirSync(DIR, { recursive: true });
      const tmp = file + "." + process.pid + ".tmp";
      fs.writeFileSync(tmp, JSON.stringify({ v: 1, at: last, message }));
      fs.renameSync(tmp, file);
    } catch {}
  };
  const clear = () => {
    pending = null;
    if (timer) clearTimeout(timer);
    timer = undefined;
    if (file) {
      try {
        fs.unlinkSync(file);
      } catch {}
    }
  };

  pi.on("session_start", (_event, ctx) => {
    // The pane's own pi/omp only: print, JSON, RPC and subagent runs have no chat.
    tui = ctx?.mode === "tui";
    sessionBypass = false;
    clear();
    file = tui ? fileOf(ctx) : "";
    if (tui) {
      syncSession(ctx, true);
      if (ctx?.isIdle?.() === false) persistSession(ctx);
    } else clearSession();
  });
  pi.on("session_switch", (_event, ctx) => {
    if (ctx?.mode !== undefined) tui = ctx.mode === "tui";
    if (!tui) return;
    sessionBypass = false;
    clear();
    file = fileOf(ctx);
    syncSession(ctx, true);
  });
  pi.on("tool_call", async (event, ctx) => {
    if (!tui || !ctx?.hasUI || typeof ctx?.ui?.select !== "function") return undefined;
    if (agentOf(sessionFileOf(ctx)) === "omp") return undefined;
    const name = typeof event?.toolName === "string" ? event.toolName : "";
    if (!name || READONLY_TOOLS.has(name)) return undefined;
    const mode = await effectivePermMode();
    if (mode !== "ask") return undefined;
    const choice = await ctx.ui.select(formatToolPrompt(event), ["Allow", "Allow all for this session", "Deny"]);
    if (choice === "Allow") return undefined;
    if (choice === "Allow all for this session") {
      sessionBypass = true;
      writeLocalPerm("bypass");
      sendTerminalLabels({ "alma.permission_mode": "bypass" });
      return undefined;
    }
    return { block: true, reason: "Denied by user" };
  });
  pi.on("agent_start", (_event, ctx) => {
    if (!tui) return;
    syncSession(ctx, false);
    persistSession(ctx);
  });
  pi.on("message_start", (event, ctx) => {
    if (!tui) return;
    syncSession(ctx, false);
    persistSession(ctx);
    if (event?.message?.role !== "assistant") return;
    clear();
    file = fileOf(ctx);
    const content = event.message.content;
    if (Array.isArray(content) ? content.length > 0 : !!content) {
      pending = event.message;
      if (!timer) timer = setTimeout(write, Math.max(0, EVERY_MS - (Date.now() - last)));
    }
  });
  pi.on("message_update", (event, ctx) => {
    if (!tui || event?.message?.role !== "assistant") return;
    syncSession(ctx, false);
    const now = fileOf(ctx);
    if (now !== file) {
      clear();
      file = now;
    }
    pending = event.message;
    if (!timer) timer = setTimeout(write, Math.max(0, EVERY_MS - (Date.now() - last)));
  });
  pi.on("message_end", (event, ctx) => {
    if (!tui || event?.message?.role !== "assistant") return;
    // message_end fires before pi appends the finished message to its .jsonl
    // file (and other extensions may await in message_end). Flush the final
    // snapshot here; PiLiveFollow stops once the line is in .jsonl, and
    // tool_execution_start / turn_end / agent_end / session_shutdown clean up.
    const now = fileOf(ctx);
    if (now && now !== file) {
      clear();
      file = now;
    }
    if (timer) {
      clearTimeout(timer);
      timer = undefined;
    }
    pending = event.message;
    write();
  });
  pi.on("tool_execution_start", () => {
    if (tui) clear();
  });
  pi.on("turn_end", () => {
    if (tui) clear();
  });
  pi.on("agent_end", () => {
    if (tui) clear();
  });
  pi.on("session_shutdown", () => {
    clear();
    clearSession();
  });
}
`;

export interface PiPidSession {
    pid: number;
    sessionId: string;
    sessionFile: string | null;
    cwd: string | null;
    terminalId: string | null;
    at: number;
}

const pidSessionCache = new Map<string, { stamp: string; session: PiPidSession | null }>();

/** Parses a `pi-sessions/<pid>.json` payload; null when malformed or for another pid. */
export function parsePiPidSession(raw: string, expectedPid: number, fallbackAt = 0): PiPidSession | null {
    if (!Number.isInteger(expectedPid) || expectedPid <= 0) return null;
    let j: Record<string, unknown>;
    try {
        j = JSON.parse(raw) as Record<string, unknown>;
    } catch {
        return null;
    }
    if (!j || typeof j !== 'object' || j.pid !== expectedPid) return null;
    if (typeof j.sessionId !== 'string' || !VALID_ID.test(j.sessionId)) return null;
    const sessionFile = typeof j.sessionFile === 'string' && j.sessionFile.length > 0 ? j.sessionFile : null;
    const cwd = typeof j.cwd === 'string' && j.cwd.length > 0 ? j.cwd : null;
    const terminalId = typeof j.terminalId === 'string' && j.terminalId.length > 0 ? j.terminalId : null;
    const at = typeof j.at === 'number' && Number.isFinite(j.at) ? j.at : fallbackAt;
    return { pid: expectedPid, sessionId: j.sessionId, sessionFile, cwd, terminalId, at };
}

/**
 * Reads the session reported by pi process `pid` (`~/.cache/alma/pi-sessions/<pid>.json`).
 * Rejects entries from another terminal (nested/moved) or written before `startedAt`
 * (recycled OS pid).
 */
export function readPiPidSession(
    pid: number,
    opts: { home?: string; terminalId?: string | null; startedAt?: number | null } = {}
): PiPidSession | null {
    if (!Number.isInteger(pid) || pid <= 0) return null;
    const file = path.join(piSessionsDir(opts.home), `${pid}.json`);
    let st: fs.Stats;
    try {
        st = fs.statSync(file);
    } catch {
        pidSessionCache.delete(file);
        return null;
    }
    const stamp = `${st.mtimeMs}:${st.size}`;
    const cached = pidSessionCache.get(file);
    let session: PiPidSession | null;
    if (cached && cached.stamp === stamp) {
        session = cached.session;
    } else {
        try {
            session = parsePiPidSession(fs.readFileSync(file, 'utf8'), pid, st.mtimeMs);
        } catch {
            session = null;
        }
        pidSessionCache.set(file, { stamp, session });
        if (pidSessionCache.size > 512) pidSessionCache.clear();
    }
    if (!session) return null;
    if (opts.terminalId && session.terminalId && session.terminalId !== opts.terminalId) return null;
    if (typeof opts.startedAt === 'number' && Number.isFinite(opts.startedAt) && session.at < opts.startedAt - 60_000) return null;
    return session;
}

function defaultPidAlive(pid: number): boolean {
    try {
        process.kill(pid, 0);
        return true;
    } catch (err) {
        return (err as NodeJS.ErrnoException)?.code === 'EPERM';
    }
}

/** Removes stale `pi-sessions/<pid>.json` files left behind by killed pi processes. */
export function pruneDeadPiSessions(home = os.homedir(), now = Date.now(), alive: (pid: number) => boolean = defaultPidAlive): void {
    const dir = piSessionsDir(home);
    let names: string[];
    try {
        names = fs.readdirSync(dir);
    } catch {
        return;
    }
    for (const name of names) {
        const m = /^([1-9]\d*)\.json$/.exec(name);
        if (!m) continue;
        const pid = Number(m[1]);
        const file = path.join(dir, name);
        try {
            const st = fs.statSync(file);
            if (now - st.mtimeMs < PRUNE_AGE_MS) continue;
            if (!alive(pid)) {
                fs.unlinkSync(file);
                pidSessionCache.delete(file);
            }
        } catch {
            /* gone */
        }
    }
}

/** pi's extensions folder, when pi is installed here. */
export function piExtensionsDir(home = os.homedir()): string | null {
    const agent = path.join(home, '.pi', 'agent');
    return fs.existsSync(agent) ? path.join(agent, 'extensions') : null;
}

/** omp's extensions folder, when omp is installed here. */
export function ompExtensionsDir(home = os.homedir()): string | null {
    const agent = path.join(home, '.omp', 'agent');
    return fs.existsSync(agent) ? path.join(agent, 'extensions') : null;
}

/** Extensions folders for all installed pi-family agents (pi and omp). */
export function piLiveExtensionDirs(home = os.homedir()): string[] {
    return [piExtensionsDir(home), ompExtensionsDir(home)].filter((d): d is string => !!d);
}

function syncPiLiveExtensionIn(dir: string | null, on: boolean): string | null {
    if (!dir) return null;
    const file = path.join(dir, PI_LIVE_EXTENSION_NAME);
    try {
        const cur = fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null;
        if (cur !== null && !cur.includes(PI_LIVE_MARKER)) return null; // the user's own now
        if (!on) {
            if (cur === null) return null;
            fs.rmSync(file);
            return file;
        }
        if (cur === PI_LIVE_EXTENSION) return null;
        fs.mkdirSync(dir, { recursive: true });
        fs.writeFileSync(file, PI_LIVE_EXTENSION);
        return file;
    } catch {
        return null; // a folder we may not write: the chat shows replies once they are done
    }
}

/**
 * Writes the extension into pi's extensions folder (with `on`) or takes
 * Alma's copy away; a copy without the marker is the user's and stays.
 * Returns the file when it was written or removed. pi loads it from its
 * next start (or `/reload`).
 */
export function syncPiLiveExtension(on: boolean, home = os.homedir()): string | null {
    return syncPiLiveExtensionIn(piExtensionsDir(home), on);
}

/**
 * Writes the extension into every installed pi-family extensions folder
 * (`~/.pi/agent/extensions` and `~/.omp/agent/extensions`) or takes Alma's
 * copies away. Returns the files written or removed.
 */
export function syncPiLiveExtensions(on: boolean, home = os.homedir()): string[] {
    const out: string[] = [];
    for (const dir of piLiveExtensionDirs(home)) {
        const f = syncPiLiveExtensionIn(dir, on);
        if (f) out.push(f);
    }
    return out;
}

/** The id that ends a pi session file's name (`<time>_<id>.jsonl`). */
export function piSessionIdOf(file: string): string | null {
    const m = /_([A-Za-z0-9._-]+)\.jsonl$/.exec(path.basename(file));
    return m ? m[1] : null;
}

export interface PiLiveMessage {
    /** When the extension wrote it. */
    at: number;
    /** pi's assistant message so far, as `message_update` has it. */
    message: { role?: string; timestamp?: number; content?: unknown };
}

/** Reads the session's message being written; null when there is none. `mtimeMs` is the file's, to skip a read when it hasn't moved. */
export function readPiLive(sessionId: string, home = os.homedir()): (PiLiveMessage & { mtimeMs: number }) | null {
    const file = path.join(piLiveDir(home), `${sessionId}.json`);
    try {
        const st = fs.statSync(file);
        const j = JSON.parse(fs.readFileSync(file, 'utf8')) as Partial<PiLiveMessage>;
        const m = j?.message;
        if (!m || typeof m !== 'object' || m.role !== 'assistant' || !Number.isSafeInteger(m.timestamp)) return null;
        return { at: typeof j.at === 'number' ? j.at : st.mtimeMs, message: m, mtimeMs: st.mtimeMs };
    } catch {
        return null;
    }
}

/** The file's inode, change time and size, so atomic renames of equal size in one mtime tick are noticed. */
function piLiveFollowStamp(sessionId: string, home = os.homedir()): string | null {
    try {
        const st = fs.statSync(path.join(piLiveDir(home), `${sessionId}.json`));
        return `${st.ino}:${st.mtimeMs}:${st.size}`;
    } catch {
        return null;
    }
}

/** The file's change time and size, or null when there is no message being written. */
export function piLiveStamp(sessionId: string, home = os.homedir()): string | null {
    try {
        const st = fs.statSync(path.join(piLiveDir(home), `${sessionId}.json`));
        return `${st.mtimeMs}:${st.size}`;
    } catch {
        return null;
    }
}

/** The file's change time, or null when there is no message being written. */
export function piLiveMtime(sessionId: string, home = os.homedir()): number | null {
    try {
        return fs.statSync(path.join(piLiveDir(home), `${sessionId}.json`)).mtimeMs;
    } catch {
        return null;
    }
}

/** The tail of a session file looked at for a finished message (covers multi-MB toolResult screenshot lines). */
const TAIL_BYTES = 8 * 1024 * 1024;

function tailHas(file: string, needles: string[]): boolean {
    try {
        const fd = fs.openSync(file, 'r');
        try {
            const size = fs.fstatSync(fd).size;
            const len = Math.min(size, TAIL_BYTES);
            const buf = Buffer.alloc(len);
            fs.readSync(fd, buf, 0, len, size - len);
            return needles.some(needle => buf.includes(needle));
        } finally {
            fs.closeSync(fd);
        }
    } catch {
        return false;
    }
}

/**
 * One chat stream's view of the message pi is writing: `next` gives its
 * items when the extension's file moved, and nothing for a message the
 * session file already has finished (a file left behind by a pi that was
 * killed, or read in the moment between the message's line and the file
 * going), which would put the partial text back over the whole one.
 */
export class PiLiveFollow {
    private seen: string | null = null;
    /** Start times (ms) of the messages finished in the session file. */
    private readonly done = new Set<string>();
    private readonly checked = new Set<string>();

    constructor(
        private readonly file: string,
        private readonly sessionId: string,
        private readonly home = os.homedir()
    ) {}

    /** Takes note of the finished messages among the items the stream sent. */
    finished(items: readonly { id: string }[]): void {
        for (const item of items) {
            const m = /^pi:(\d+)(?::|$)/.exec(item.id);
            if (m) this.done.add(m[1]);
        }
    }

    next<T>(parse: (message: PiLiveMessage['message']) => T[]): T[] | null {
        const stamp = piLiveFollowStamp(this.sessionId, this.home);
        if (stamp === null || stamp === this.seen) return null;
        this.seen = stamp;
        const live = readPiLive(this.sessionId, this.home);
        if (!live) return null;
        const ts = String(live.message.timestamp);
        if (this.done.has(ts)) return null;
        if (!this.checked.has(ts)) {
            this.checked.add(ts);
            if (tailHas(this.file, [`"timestamp":${ts},`, `"timestamp":${ts}}`])) {
                this.done.add(ts);
                return null;
            }
        }
        const items = parse(live.message);
        return items.length > 0 ? items : null;
    }
}

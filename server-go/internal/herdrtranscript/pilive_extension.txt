// alma-managed-extension: Alma keeps this file up to date. Copy it under another name to keep your changes.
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
const PIPE_RE = /^[\\/]{2}[.?][\\/]pipe[\\/]/i;
const ID_RE = /^[A-Za-z0-9._-]+$/;
const PERM_SAFE_RE = /[^A-Za-z0-9._-]/g;
const READONLY_TOOLS = new Set(["read", "grep", "find", "ls"]);
const OMP_PATH_RE = /(?:^|[\\/])\.omp[\\/]/i;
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
  const hcEndpoint = () => (process.platform === "win32" && !PIPE_RE.test(hcSocket) ? "\\\\.\\pipe\\" + hcSocket : hcSocket);
  const sendTerminalLabels = (labels) => {
    if (!hcTerminal || !hcSocket) return;
    const payload = JSON.stringify({
      id: "alma-pi:" + process.pid + ":" + ++seq,
      jsonrpc: "2.0",
      method: "terminal.label",
      params: { terminal: hcTerminal, labels },
    }) + "\n";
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
          const nl = buf.indexOf("\n");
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
              }) + "\n"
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
    return detail ? "Allow " + name + "?\n\n  " + detail : "Allow " + name + "?";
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

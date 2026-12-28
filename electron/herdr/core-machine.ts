import crypto from 'crypto';
import fs from 'fs';
import path from 'path';
import {
    CodexSessionFinder,
    parseCodexCommand,
    parseLsofRollouts,
    parseRolloutMeta,
    type CodexProcess,
    type Rollout,
    type RolloutFiles,
} from './codex-session';
import { AGY_COMMAND, presenceConversation } from './agy-session';
import { isPiAgent, ompSessionDirName, piArgvResumeId, piResumes, piSessionDirName, piSessionFileName } from './pi-session';
import { parsePiPidSession, piExtLabel } from './pi-live';
import { grokHistoryCopyDir, grokProjectOf, grokSameDir } from './grok-history';

/**
 * herdr-core's other machines, as Alma reads them.
 *
 * hc lists the terminals of every machine it is connected to (`box/t7`), but
 * an agent's session files are on that machine's disk and its processes in
 * that machine's process list. Read here, a Codex in a remote terminal never
 * had its thread found, so the phone's chat said "No conversation yet" over
 * an agent that had been talking for an hour. The machine is read through hc
 * instead: one `machine.exec` look at its Codex processes, its recent
 * rollouts, its Claude session files and its pi/omp sessions every few
 * seconds, and the transcript itself copied here a piece at a time, so the
 * chat reads it as it reads a local one.
 */

/** The machine of a terminal address (`box/t7` → `box`); null for this machine's own. */
export function machineOf(address: string): string | null {
    const m = /^([^/]+)\/(.+)$/.exec(address);
    return m ? m[1] : null;
}

/** A terminal ID as a process on `machine` knows it (HC_TERMINAL_ID=t7), as this machine's hc addresses it. */
export function remoteAddress(machine: string, id: string): string {
    return id.includes('/') ? id : `${machine}/${id}`;
}

/** Runs a shell line on a machine: its exit code and what it wrote. */
export type MachineExec = (machine: string, line: string, timeoutS: number) => Promise<{ code: number | null; stdout: Buffer }>;

const shq = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/** How long one look at a machine is reused. */
const LOOK_TTL_MS = 5_000;
/** Rollouts written within this many days are listed. */
const LOOK_DAYS = 7;
/** pi/omp sessions written within this many days are listed: `pi -c` takes up the last one, however old. */
const PI_LOOK_DAYS = 30;
/** A pi's session file is named for a moment a little before its process is seen to start. */
const PI_START_SLACK_MS = 2_000;
/** How long after it starts a session file pi begins is still its first. */
const PI_BOOT_MS = 30_000;
/** How long a found transcript path is trusted before looking for a newer one (a resumed Codex goes on in a new file). */
const PATH_TTL_MS = 60_000;
/** How much of a transcript one copy takes. */
const CHUNK = 4 * 1024 * 1024;
/** How often a transcript is copied again at most. */
const SYNC_MS = 800;

/**
 * The look at a machine, as one POSIX sh script. Every line it prints starts
 * with what it is:
 *   now <epoch s> / home <dir>
 *   P <pid> <etime> <command line and environment>   a Codex process
 *   L <lsof -Fpn line>                                what Codex processes have open
 *   F <mtime s> <size> <path>                         a recent rollout
 *   C\t<pid>\t<config dir>\t<sessions/<pid>.json>     a Claude's session file
 *   real <dir> / tmp <dir>                            home's and the temp folder's real paths (omp names folders by them)
 *   E <pid> <etime>                                   how long a pi/omp process has run
 *   I\t<pid>\t<pi-sessions/<pid>.json>                a pi process's alma-live.ts session file
 *   S <mtime s> <size> <path>                         a recent pi/omp session file
 *   A <pid> <command line and environment>            an agy process
 *   K <pid> <mtime s> <path>                          a presence lock an agy process holds
 *   G <mtime s> <size> <path>                         a recent Grok Build session's chat
 */
export function lookScript(claudePids: number[], piPids: number[] = [], agy = false, grok = false): string {
    const ok = (pids: number[]) => pids.filter(p => Number.isInteger(p) && p > 0);
    const claude = ok(claudePids).join(' ');
    const piList = ok(piPids);
    const pi = piList.join(',');
    const piSpace = piList.join(' ');
    return `export LC_ALL=C
echo "now $(date +%s)"
echo "home $HOME"
os=$(uname)
${
    pi
        ? `echo "real $(cd "$HOME" 2>/dev/null && pwd -P)"
echo "tmp $(cd "\${TMPDIR:-/tmp}" 2>/dev/null && pwd -P)"
ps -o pid=,etime= -p ${pi} 2>/dev/null | sed 's/^ */E /'
for p in ${piSpace}; do
  f="$HOME/.cache/alma/pi-sessions/$p.json"
  [ -r "$f" ] && printf 'I\\t%s\\t%s\\n' "$p" "$(tr '\\r\\n' '  ' < "$f" 2>/dev/null)"
done
for d in "$HOME/.pi/agent/sessions" "$HOME/.omp/agent/sessions"; do
  [ -d "$d" ] || continue
  if [ "$os" = Darwin ]; then
    find "$d" -name '*.jsonl' -mtime -${PI_LOOK_DAYS} -exec stat -f 'S %m %z %N' {} + 2>/dev/null
  else
    find "$d" -name '*.jsonl' -mtime -${PI_LOOK_DAYS} -exec stat -c 'S %Y %s %n' {} + 2>/dev/null
  fi
done
`
        : grok
          ? `echo "real $(cd "$HOME" 2>/dev/null && pwd -P)"
echo "tmp $(cd "\${TMPDIR:-/tmp}" 2>/dev/null && pwd -P)"
`
          : ''
}${
        grok
            ? `gd="\${GROK_HOME:-$HOME/.grok}/sessions"
if [ -d "$gd" ]; then
  if [ "$os" = Darwin ]; then
    find "$gd" -name 'chat_history.jsonl' -mtime -${PI_LOOK_DAYS} -exec stat -f 'G %m %z %N' {} + 2>/dev/null
  else
    find "$gd" -name 'chat_history.jsonl' -mtime -${PI_LOOK_DAYS} -exec stat -c 'G %Y %s %n' {} + 2>/dev/null
  fi
fi
gt="\${GROK_HOME:-$HOME/.grok}/agent-host/projects"
if [ -d "$gt" ]; then
  if [ "$os" = Darwin ]; then
    find "$gt" -path '*/agent-transcripts/*/*.jsonl' ! -path '*/subagents/*' -mtime -${PI_LOOK_DAYS} -exec stat -f 'G %m %z %N' {} + 2>/dev/null
  else
    find "$gt" -path '*/agent-transcripts/*/*.jsonl' ! -path '*/subagents/*' -mtime -${PI_LOOK_DAYS} -exec stat -c 'G %Y %s %n' {} + 2>/dev/null
  fi
fi
`
            : ''
    }${
        agy
            ? `apids=$(pgrep -f '${AGY_COMMAND}' 2>/dev/null | tr '\\n' ' ')
if [ "$os" = Darwin ]; then
  set -- "$HOME"/.gemini/*/presence/*.lock
  [ -e "$1" ] && apids="$apids $(lsof -t -- "$@" 2>/dev/null | tr '\\n' ' ')"
fi
for p in $(echo $apids | tr ' ' '\\n' | sort -u); do
  if [ "$os" = Darwin ]; then
    echo "A $p $(ps -ww -E -o command= -p "$p" 2>/dev/null | tr '\\n' ' ')"
    lsof -a -p "$p" -Fn 2>/dev/null | grep '^n.*/presence/[^/]*\\.lock$' | cut -c2- | while IFS= read -r f; do echo "K $p $(stat -f %m "$f" 2>/dev/null) $f"; done
  else
    echo "A $p $(tr '\\0\\n' '  ' < /proc/$p/environ 2>/dev/null)"
    for f in /proc/$p/fd/*; do
      t=$(readlink "$f" 2>/dev/null) || continue
      case "$t" in */presence/*.lock) echo "K $p $(stat -c %Y "$t" 2>/dev/null) $t" ;; esac
    done
  fi
done
`
            : ''
    }pids=$(pgrep codex 2>/dev/null | tr '\\n' ' ')
if [ -n "$pids" ]; then
  if [ "$os" = Darwin ]; then
    csv=$(echo $pids | tr ' ' ',')
    ps -ww -E -o pid=,etime=,command= -p "$csv" 2>/dev/null | sed 's/^/P /'
    lsof -a -p "$csv" -d 0-999 -Fpn 2>/dev/null | sed 's/^/L /'
  else
    for p in $pids; do
      e=$(ps -o etime= -p "$p" 2>/dev/null | tr -d ' ')
      [ -n "$e" ] || continue
      c=$( (tr '\\0\\n' '  ' < /proc/$p/cmdline; tr '\\0\\n' '  ' < /proc/$p/environ) 2>/dev/null)
      echo "P $p $e $c"
      echo "L p$p"
      for f in /proc/$p/fd/*; do
        t=$(readlink "$f" 2>/dev/null) || continue
        case "$t" in */sessions/*/rollout-*.jsonl) echo "L n$t" ;; esac
      done
    done
  fi
fi
d="$HOME/.codex/sessions"
if [ -d "$d" ]; then
  if [ "$os" = Darwin ]; then
    find "$d" -name 'rollout-*.jsonl' -mtime -${LOOK_DAYS} -exec stat -f 'F %m %z %N' {} + 2>/dev/null
  else
    find "$d" -name 'rollout-*.jsonl' -mtime -${LOOK_DAYS} -exec stat -c 'F %Y %s %n' {} + 2>/dev/null
  fi
fi
for p in ${claude}; do
  for c in "\${CLAUDE_CONFIG_DIR:-}" "$HOME/.claude"; do
    if [ -n "$c" ] && [ -f "$c/sessions/$p.json" ]; then
      printf 'C\\t%s\\t%s\\t' "$p" "$c"; tr '\\n\\t' '  ' < "$c/sessions/$p.json"; echo
      break
    fi
  done
done
`;
}

export interface ClaudeRemoteSession {
    id: string;
    cwd: string | null;
    dir: string;
}

export interface MachineLook {
    /** Its clock minus this one's, in ms. */
    skew: number;
    home: string;
    codex: CodexProcess[];
    files: Map<string, { mtimeMs: number; size: number }>;
    claude: Map<number, ClaudeRemoteSession>;
    /** home's and the temp folder's real paths; empty when not asked. */
    realHome: string;
    tmp: string;
    /** When each pi/omp process asked about started, on the machine's clock. */
    piStarts: Map<number, number>;
    /** Each pi process's session reported by alma-live.ts on the machine, by pid. */
    piSessions: Map<number, { id: string; terminalId: string | null; at: number }>;
    /** pi/omp session files, on the machine's clock. */
    piFiles: Map<string, { mtimeMs: number; size: number }>;
    /** Each terminal (this hc's address) an agy process runs in → the conversation it has open, and the app data folder it is in. */
    agy: Map<string, { id: string; root: string }>;
    /** The terminals an agy process was found in, with a conversation open or not yet. */
    agyPanes: Set<string>;
    /** Recent Grok Build chat_history.jsonl files, on the machine's clock. */
    grokFiles: Map<string, { mtimeMs: number; size: number }>;
}

/** A pane on the machine that runs pi or omp, as the snapshot has it. */
export interface RemotePiPane {
    pane_id: string;
    agent?: string | null;
    cwd?: string | null;
    pid?: number | null;
    argv?: readonly string[] | null;
    agent_session?: { value?: string } | null;
    /** The session Alma started this pi on (a sleeping chat woken), which its command line no longer says. */
    launched?: string | null;
    /** Authoritative session id reported by alma-live.ts for this foreground pid. */
    ext?: string | null;
}

/** `ps -o etime=`'s `[[dd-]hh:]mm:ss`, in ms; null when it isn't that. */
function etimeMs(raw: string): number | null {
    const m = raw.trim().match(/^(?:(\d+)-)?(?:(\d+):)?(\d+):(\d+)$/);
    if (!m) return null;
    const [, d, h, min, sec] = m.map(x => Number(x ?? 0));
    return (((d * 24 + h) * 60 + min) * 60 + sec) * 1000;
}

/**
 * What lookScript printed on `machine`, read at `localNow`. A Codex
 * process's start is its machine's clock minus how long it has run, and its
 * pane is this hc's address for it. `isSide` says whether a rollout is a side
 * thread once its first line is known.
 */
export function parseLook(text: string, machine: string, localNow: number, isSide: (file: string) => boolean = () => false): MachineLook {
    let remoteNow = localNow;
    let home = '';
    const procs: { pid: string; age: number; command: string }[] = [];
    const lsof: string[] = [];
    const files = new Map<string, { mtimeMs: number; size: number }>();
    const claude = new Map<number, ClaudeRemoteSession>();
    let realHome = '';
    let tmp = '';
    const piAges = new Map<number, number>();
    const piSessions = new Map<number, { id: string; terminalId: string | null; at: number }>();
    const piFiles = new Map<string, { mtimeMs: number; size: number }>();
    const grokFiles = new Map<string, { mtimeMs: number; size: number }>();
    const agyPids = new Map<string, string>();
    const agyLocks: { pid: string; at: number; file: string }[] = [];
    for (const line of text.split('\n')) {
        if (line.startsWith('real ')) realHome = line.slice(5);
        else if (line.startsWith('tmp ')) tmp = line.slice(4);
        else if (line.startsWith('E ')) {
            const m = /^E (\d+)\s+(\S+)/.exec(line);
            const age = m ? etimeMs(m[2]) : null;
            if (m && age !== null) piAges.set(Number(m[1]), age);
        } else if (line.startsWith('S ')) {
            const m = /^S (\d+) (\d+) (.+)$/.exec(line);
            if (m) piFiles.set(m[3], { mtimeMs: Number(m[1]) * 1000, size: Number(m[2]) });
        } else if (line.startsWith('G ')) {
            const m = /^G (\d+) (\d+) (.+)$/.exec(line);
            if (m) grokFiles.set(m[3], { mtimeMs: Number(m[1]) * 1000, size: Number(m[2]) });
        } else if (line.startsWith('A ')) {
            const m = /^A (\d+) ?(.*)$/.exec(line);
            const id = m ? /(?:^|\s)HC_TERMINAL_ID=(\S+)/.exec(m[2])?.[1] : undefined;
            if (m && id) agyPids.set(m[1], remoteAddress(machine, id));
        } else if (line.startsWith('K ')) {
            const m = /^K (\d+) (\d*) (.+)$/.exec(line);
            if (m) agyLocks.push({ pid: m[1], at: Number(m[2] || 0), file: m[3] });
        } else if (line.startsWith('now ')) {
            const s = Number(line.slice(4));
            if (Number.isFinite(s) && s > 0) remoteNow = s * 1000;
        } else if (line.startsWith('home ')) home = line.slice(5);
        else if (line.startsWith('P ')) {
            const m = /^P\s+(\d+)\s+(\S+)\s(.*)$/.exec(line);
            const age = m ? etimeMs(m[2]) : null;
            if (m && age !== null) procs.push({ pid: m[1], age, command: m[3] });
        } else if (line.startsWith('L ')) lsof.push(line.slice(2));
        else if (line.startsWith('F ')) {
            const m = /^F (\d+) (\d+) (.+)$/.exec(line);
            if (m) files.set(m[3], { mtimeMs: Number(m[1]) * 1000, size: Number(m[2]) });
        } else if (line.startsWith('I\t')) {
            const first = line.indexOf('\t', 2);
            if (first > 2) {
                const pid = Number(line.slice(2, first));
                const parsed = parsePiPidSession(line.slice(first + 1), pid, remoteNow);
                if (parsed) piSessions.set(pid, { id: parsed.sessionId, terminalId: parsed.terminalId, at: parsed.at });
            }
        } else if (line.startsWith('C\t')) {
            const [, pid, dir, json] = line.split('\t');
            try {
                const j = JSON.parse(json) as { sessionId?: unknown; cwd?: unknown };
                if (typeof j.sessionId === 'string' && /^[\w-]{8,}$/.test(j.sessionId))
                    claude.set(Number(pid), { id: j.sessionId, cwd: typeof j.cwd === 'string' ? j.cwd : null, dir });
            } catch {
                /* being rewritten */
            }
        }
    }
    // lsof names an open file by its real path, the listing by $HOME's: a
    // home through a symlink (/tmp on macOS, a moved /home) gave a rollout
    // under two names, and the open one matched nothing listed. A rollout's
    // name carries its thread's id, so the listed file of that name is it.
    const listed = new Map<string, string>();
    for (const file of files.keys()) listed.set(path.posix.basename(file), file);
    const named = lsof.map(l => {
        if (!l.startsWith('n')) return l;
        const file = l.slice(1);
        return files.has(file) ? l : `n${listed.get(path.posix.basename(file)) ?? file}`;
    });
    const rollouts = parseLsofRollouts(named.join('\n'), isSide);
    const codex: CodexProcess[] = [];
    for (const p of procs) {
        const parsed = parseCodexCommand(p.command);
        if (!parsed) continue;
        const rollout = rollouts.get(p.pid);
        codex.push({ ...parsed, paneId: remoteAddress(machine, parsed.paneId), started: remoteNow - p.age, ...(rollout ? { rollout } : {}) });
    }
    const piStarts = new Map([...piAges].map(([pid, age]) => [pid, remoteNow - age]));
    // An agy holding several locks (it moved on without letting the first go) is in the one written last.
    const agy = new Map<string, { id: string; root: string; at: number }>();
    for (const l of agyLocks) {
        const address = agyPids.get(l.pid);
        const id = presenceConversation(l.file);
        if (!address || !id) continue;
        const had = agy.get(address);
        if (!had || l.at > had.at) agy.set(address, { id, root: path.posix.dirname(path.posix.dirname(l.file)), at: l.at });
    }
    return {
        skew: remoteNow - localNow,
        home,
        codex,
        files,
        claude,
        realHome,
        tmp,
        piStarts,
        piSessions,
        piFiles,
        agy: new Map([...agy].map(([a, v]) => [a, { id: v.id, root: v.root }])),
        agyPanes: new Set(agyPids.values()),
        grokFiles,
    };
}

/** The listing a look gives, as a folder tree for CodexSessionFinder. */
export function lookFiles(look: () => MachineLook | null, meta: (file: string) => Rollout | null | undefined): RolloutFiles {
    return {
        join: (...parts) => path.posix.join(...parts),
        list: dir => {
            const prefix = dir.endsWith('/') ? dir : `${dir}/`;
            const out = new Set<string>();
            for (const file of look()?.files.keys() ?? []) if (file.startsWith(prefix)) out.add(file.slice(prefix.length).split('/')[0]);
            return [...out];
        },
        stat: file => look()?.files.get(file) ?? null,
        meta,
    };
}

/**
 * Copies a growing text file from a machine to a local one, whole lines
 * only, from where the copy ends. A file shorter than its copy was replaced:
 * it is copied again from the top.
 */
export async function syncCopy(exec: MachineExec, machine: string, remote: string, local: string): Promise<void> {
    fs.mkdirSync(path.dirname(local), { recursive: true });
    for (let round = 0; round < 16; round++) {
        let have = 0;
        try {
            have = fs.statSync(local).size;
        } catch {
            /* none yet */
        }
        const line = `f=${shq(remote)}; s=$(wc -c < "$f") || exit 3; echo $s; tail -c +${have + 1} "$f" | head -c ${CHUNK}`;
        const r = await exec(machine, line, 30);
        if (r.code !== 0) throw new Error(`copy of ${remote} failed (${r.code})`);
        const nl = r.stdout.indexOf(0x0a);
        const size = Number(r.stdout.subarray(0, nl).toString('utf8').trim());
        if (nl < 0 || !Number.isFinite(size)) throw new Error(`copy of ${remote}: no size`);
        if (size < have) {
            fs.writeFileSync(local, '');
            continue;
        }
        const data = r.stdout.subarray(nl + 1);
        const end = data.lastIndexOf(0x0a);
        if (end >= 0) fs.appendFileSync(local, data.subarray(0, end + 1));
        else if (have === 0) fs.writeFileSync(local, '');
        // Caught up, or the rest is a line still being written.
        if (data.length < CHUNK || end < 0) return;
    }
}

/** Where a remote transcript is copied to. */
export function mirrorPath(dir: string, machine: string, remote: string): string {
    const hash = crypto.createHash('sha1').update(remote).digest('hex').slice(0, 12);
    const safe = machine.replace(/[^\w.-]/g, '_');
    return path.join(dir, safe, `${hash}-${path.posix.basename(remote)}`);
}

/** One machine hc is connected to. */
export class RemoteMachine {
    private look: MachineLook | null = null;
    private lookedAt = 0;
    private looking: Promise<void> | null = null;
    /** Whether the last look failed: hc can't run a program there (Windows, or an hc too old). */
    unreadable = false;
    /** Each rollout's first line once read; null when it can't be. */
    private metas = new Map<string, Rollout | null>();
    private metaAsked = new Set<string>();
    private paths = new Map<string, { file: string | null; at: number }>();
    private syncs = new Map<string, { at: number; run: Promise<void> | null }>();
    readonly codex: CodexSessionFinder;

    constructor(
        readonly name: string,
        private readonly exec: MachineExec,
        private readonly mirrorDir: string,
        private readonly now = () => Date.now()
    ) {
        const files = lookFiles(
            () => this.look,
            file => this.meta(file)
        );
        this.codex = new CodexSessionFinder(
            '',
            () => this.now() + (this.look?.skew ?? 0),
            () => this.look?.codex ?? [],
            () => null,
            {
                ...files,
                // The finder joins its home in: the machine's, once known.
                join: (...parts) => (parts[0] === '' ? path.posix.join(this.look?.home || '/', ...parts.slice(1)) : path.posix.join(...parts)),
            }
        );
    }

    get home(): string | null {
        return this.look?.home || null;
    }

    get looked(): boolean {
        return !!this.look;
    }

    claudeSession(pid: number): ClaudeRemoteSession | null {
        return this.look?.claude.get(pid) ?? null;
    }

    /** The session a remote pi process reported via alma-live.ts, validated against terminal id and pid start time. */
    piSession(pid: number, localTerminalId?: string): string | null {
        const s = this.look?.piSessions.get(pid);
        if (!s) return null;
        if (localTerminalId && s.terminalId && s.terminalId !== localTerminalId) return null;
        const start = this.look?.piStarts.get(pid);
        if (start !== undefined && s.at < start - 60_000) return null;
        return s.id;
    }

    /** The conversation the agy in a terminal (this hc's address) has open, from the last look. */
    agySession(address: string): string | null {
        return this.look?.agy.get(address)?.id ?? null;
    }

    /** The newest Grok Build session written in `cwd` (at or after `sinceLocal` in local ms) on this machine. */
    grokSession(cwd: string, sinceLocal = 0): string | null {
        const l = this.look;
        if (!l || !cwd || !l.grokFiles.size) return null;
        const since = sinceLocal > 0 ? sinceLocal + l.skew : 0;
        const cwds = [cwd];
        const addAlt = (from: string, to: string) => {
            if (!from || !to || from === to) return;
            const f = from.replace(/\/+$/, '');
            const t = to.replace(/\/+$/, '');
            if (cwd === f) cwds.push(t);
            else if (cwd.startsWith(`${f}/`)) cwds.push(`${t}${cwd.slice(f.length)}`);
        };
        addAlt(l.home, l.realHome);
        addAlt(l.realHome, l.home);
        addAlt('/tmp', l.tmp);
        addAlt(l.tmp, '/tmp');
        addAlt('/var', '/private/var');
        addAlt('/private/var', '/var');
        let best: { id: string; t: number } | null = null;
        for (const [file, st] of l.grokFiles) {
            const sessDir = path.posix.dirname(file);
            const id = path.posix.basename(sessDir);
            if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id)) continue;
            const project = path.posix.dirname(sessDir);
            if (path.posix.basename(project) === 'agent-transcripts') {
                // The new place (grok-history.ts, grokProjectOf).
                const name = path.posix.basename(path.posix.dirname(project));
                if (path.posix.basename(file) !== `${id}.jsonl` || !cwds.some(cand => grokProjectOf(name, cand, 'linux'))) continue;
            } else {
                let dir = '';
                try {
                    dir = decodeURIComponent(path.posix.basename(project));
                } catch {
                    continue;
                }
                if (!dir || !cwds.some(cand => grokSameDir(dir, cand, 'linux'))) continue;
            }
            if (st.mtimeMs >= since && (!best || st.mtimeMs > best.t)) best = { id, t: st.mtimeMs };
        }
        return best?.id ?? null;
    }

    /** When Alma first saw each pi pane, on the machine's clock: when its process's start is unknown. */
    private piSeen = new Map<string, number>();
    /** When Alma first looked at the machine's pi panes, on its clock. */
    private piWatchFrom: number | null = null;

    /**
     * The session each pi/omp pane on the machine is in, from that machine's
     * session files, as `<agent>:id:<id>`; '' takes a label that no longer
     * holds off. Only changes are given. pi names a session's file for the
     * folder and the moment it began: a pi alone in its folder is in the
     * session written to last since it started (any, for `pi -c`); with two
     * in a folder, each in one begun as it started, or later and not as the
     * other did.
     */
    piFind(panes: RemotePiPane[], heldBy: (kind: string, id: string) => string | undefined = () => undefined): { paneId: string; value: string; by?: string }[] {
        const look = this.look;
        const mine = panes.filter(p => isPiAgent(p.agent) && p.cwd);
        for (const id of this.piSeen.keys()) if (!mine.some(p => p.pane_id === id)) this.piSeen.delete(id);
        if (!look || !mine.length) return [];
        const now = this.now() + look.skew;
        if (this.piWatchFrom === null) this.piWatchFrom = now;
        const watched = this.piWatchFrom - PI_START_SLACK_MS;
        const kindOf = (p: RemotePiPane) => (p.agent === 'omp' ? 'omp' : 'pi');
        const dirOf = (p: RemotePiPane) =>
            kindOf(p) === 'omp'
                ? path.posix.join(look.home, '.omp/agent/sessions', ompSessionDirName(p.cwd!, look.realHome || look.home, look.tmp || '/tmp', path.posix))
                : path.posix.join(look.home, '.pi/agent/sessions', piSessionDirName(p.cwd!));
        const filesIn = (dir: string) => {
            const out: { id: string; at: number; mtime: number }[] = [];
            for (const [file, s] of look.piFiles) {
                if (path.posix.dirname(file) !== dir) continue;
                const f = piSessionFileName(path.posix.basename(file));
                if (f) out.push({ id: f.id, at: f.at, mtime: s.mtimeMs });
            }
            return out;
        };
        const startOf = (p: RemotePiPane) => (p.pid && look.piStarts.get(p.pid)) || null;
        for (const p of mine) if (!this.piSeen.has(p.pane_id)) this.piSeen.set(p.pane_id, now);
        const out: { paneId: string; value: string; by?: string }[] = [];
        const extByPane = new Map<string, string>();
        for (const p of mine) {
            if (!p.pid) continue;
            const localId = p.pane_id.includes('/') ? p.pane_id.slice(p.pane_id.indexOf('/') + 1) : p.pane_id;
            const ext = p.ext || this.piSession(p.pid, localId);
            if (!ext) continue;
            extByPane.set(p.pane_id, ext);
            if (p.agent_session?.value !== ext) out.push({ paneId: p.pane_id, value: `${kindOf(p)}:id:${ext}`, by: piExtLabel(p.pid) });
        }
        const claimed = new Set(panes.map(p => extByPane.get(p.pane_id) ?? p.agent_session?.value).filter(Boolean));
        const ownerOfFor = (group: RemotePiPane[], at: number) => {
            let owner: { pane: RemotePiPane; start: number } | null = null;
            for (const q of group) {
                const s = startOf(q);
                if (s !== null && s - PI_START_SLACK_MS <= at && at <= s + PI_BOOT_MS && (!owner || s > owner.start)) owner = { pane: q, start: s };
            }
            return owner?.pane ?? null;
        };
        // Whether pane q's pi was running when a session was begun at `at`:
        // from its process's start, or a minute before Alma saw one come up;
        // one there before Alma looked, its start not known, may have begun any.
        const ranAt = (q: RemotePiPane, at: number) => {
            const s = startOf(q);
            if (s !== null) return at >= s - PI_START_SLACK_MS;
            const seen = this.piSeen.get(q.pane_id)!;
            return seen <= this.piWatchFrom! || at >= seen - 60_000;
        };
        // Pre-pass: yield guessed labels owned by another live pi pane's boot.
        const stolen = new Set<string>();
        for (const p of mine) {
            if (extByPane.has(p.pane_id)) continue;
            const had = p.agent_session?.value || undefined;
            const pinned = p.launched || piArgvResumeId(kindOf(p), p.argv);
            if (!had || pinned === had) continue;
            const group = mine.filter(q => q.cwd === p.cwd && kindOf(q) === kindOf(p));
            if (group.length < 2) continue;
            const hadFile = filesIn(dirOf(p)).find(f => f.id === had);
            if (!hadFile) continue;
            const owner = ownerOfFor(group, hadFile.at);
            if (!owner || owner === p) continue;
            const ownerExt = extByPane.get(owner.pane_id);
            if (ownerExt && ownerExt !== had) continue;
            const myStart = startOf(p);
            const iCouldOwn = myStart !== null && myStart - PI_START_SLACK_MS <= hadFile.at && hadFile.at <= myStart + PI_BOOT_MS;
            if (!iCouldOwn) {
                stolen.add(p.pane_id);
                claimed.delete(had);
            }
        }
        for (const p of mine) {
            if (extByPane.has(p.pane_id)) continue;
            const dir = dirOf(p);
            const files = filesIn(dir);
            const originalHad = p.agent_session?.value || undefined;
            const had = stolen.has(p.pane_id) ? undefined : originalHad;
            const others = mine.filter(q => q !== p && q.cwd === p.cwd && kindOf(q) === kindOf(p));
            const start = startOf(p);
            const since = start !== null ? start - PI_START_SLACK_MS : this.piSeen.get(p.pane_id)! - 60_000;
            const resumes = piResumes(p.argv);
            // The pane whose pi started last before a session began, within its boot.
            const ownerOf = (at: number) => ownerOfFor([p, ...others], at);
            const hadFile = had ? files.find(f => f.id === had) : undefined;
            // A session no pi here began as it started may be this one's, but
            // not when another pi here was running then: it may be that one's
            // `/new`. The first pi's next session went to the idle second,
            // whose chat showed the first's talk (X: @Orz_C).
            const ownsFile = (f: { id: string; at: number }) => {
                const owner = ownerOf(f.at);
                return owner ? owner === p : f.id === had || !others.some(q => ranAt(q, f.at));
            };
            // A pi that has a session moves on only to one of its own: not one
            // another pane was in, though that pane has closed or its pi quit
            // (alone in the folder then, it took that talk as its `/new`), nor,
            // unless it began as this pi started, one not written to since
            // Alma has been watching (an earlier pi's, after a restart), nor
            // one begun before `had` itself was last written to.
            const foreign = (f: { id: string; at: number; mtime: number }) => {
                if (!had || f.id === had) return false;
                const holder = heldBy(kindOf(p), f.id);
                if (holder !== undefined) return holder !== p.pane_id;
                if (hadFile && f.at < hadFile.mtime - PI_START_SLACK_MS) return true;
                return ownerOf(f.at) !== p && f.at < watched && f.mtime < watched;
            };
            const free = files.filter(f => f.id === had || (!claimed.has(f.id) && !foreign(f)));
            // Started here (or with `--session` / `--resume <id>`) on a session,
            // it is in that one, written since or not, until it begins a later one (`/new`).
            const pinned = p.launched || piArgvResumeId(kindOf(p), p.argv);
            if (pinned && (!had || had === pinned)) {
                const from = files.find(f => f.id === pinned)?.at ?? -Infinity;
                const later = free.filter(f => f.at > from && f.at >= since && (!others.length || ownsFile(f)));
                const id = later.reduce<(typeof later)[number] | null>((a, f) => (!a || f.mtime > a.mtime ? f : a), null)?.id ?? pinned;
                claimed.add(id);
                if (id !== originalHad) out.push({ paneId: p.pane_id, value: `${kindOf(p)}:id:${id}` });
                continue;
            }
            const fits = others.length
                ? free.filter(f => f.at >= since && ownsFile(f))
                : free.filter(f => resumes || start === null || f.at >= since || f.mtime >= since);
            const pick = fits.reduce<(typeof fits)[number] | null>((a, f) => (!a || f.mtime > a.mtime ? f : a), null);
            const id = pick?.id ?? (hadFile && (resumes || start === null || hadFile.mtime >= since || hadFile.at >= since) ? had : undefined);
            if (id) claimed.add(id);
            if (id === originalHad) continue;
            out.push({ paneId: p.pane_id, value: id ? `${kindOf(p)}:id:${id}` : '' });
        }
        return out;
    }

    /** Looks at the machine again when the last look is a few seconds old. */
    refresh(claudePids: number[] = [], piPids: number[] = [], agy = false, grok = false): Promise<void> {
        const t = this.now();
        if (this.looking) return this.looking;
        if (t - this.lookedAt < LOOK_TTL_MS) return Promise.resolve();
        this.lookedAt = t;
        this.looking = this.exec(this.name, lookScript(claudePids, piPids, agy, grok), 15)
            .then(r => {
                const text = r.stdout.toString('utf8');
                if (!/^now \d+/m.test(text)) throw new Error('no answer');
                this.look = parseLook(text, this.name, this.now(), file => !!this.meta(file)?.side);
                this.unreadable = false;
                return this.readMetas();
            })
            .catch(() => {
                this.unreadable = true;
            })
            .finally(() => (this.looking = null));
        return this.looking;
    }

    private meta(file: string): Rollout | null | undefined {
        if (this.metas.has(file)) return this.metas.get(file)!;
        this.metaAsked.add(file);
        return undefined;
    }

    /** Reads the first line of rollouts the finder asked about, and of those the Codex processes have open. */
    private async readMetas(): Promise<void> {
        const want = new Set([...this.metaAsked, ...(this.look?.codex ?? []).map(p => p.rollout).filter((f): f is string => !!f)]);
        this.metaAsked.clear();
        // Newest first: those are the ones a pane is waiting for.
        const list = [...want].filter(f => !this.metas.has(f)).sort((a, b) => path.posix.basename(b).localeCompare(path.posix.basename(a)));
        let got = 0;
        for (const file of list.slice(0, 24)) {
            try {
                const r = await this.exec(this.name, `head -n 1 ${shq(file)}`, 15);
                const text = r.stdout.toString('utf8');
                // Codex writes the first line in pieces: one not yet whole is asked for again.
                if (r.code !== 0 || !text.endsWith('\n')) continue;
                this.metas.set(file, parseRolloutMeta(text.slice(0, -1)));
                got++;
            } catch {
                return;
            }
        }
        if (this.metas.size > 4_000) this.metas.clear();
        // The processes' open rollouts were left out while their first lines were unknown.
        if (got && this.look) this.lookedAt = 0;
    }

    /** The path of an agent session's transcript on the machine, or null when it has none. */
    async transcriptPath(agent: string, sessionId: string, claudeDir?: string | null): Promise<string | null> {
        if (!/^[0-9a-fA-F-]{1,80}$/.test(sessionId)) return null;
        const key = `${agent}:${sessionId}`;
        const known = this.paths.get(key);
        if (known && this.now() - known.at < PATH_TTL_MS && (known.file || this.now() - known.at < 10_000)) return known.file;
        let line: string;
        if (agent === 'codex') {
            line = `find "$HOME/.codex/sessions" -type f \\( -name 'rollout-*-${sessionId}.jsonl' -o -name 'rollout-*-${sessionId}_*' -o -name 'rollout-*_${sessionId}.jsonl' \\) 2>/dev/null`;
        } else if (agent === 'pi' || agent === 'omp') {
            // omp's sessions are pi's, under its own folder.
            line = `find "$HOME/.pi/agent/sessions" "$HOME/.omp/agent/sessions" -type f -name '*_${sessionId}.jsonl' 2>/dev/null`;
        } else if (agent === 'claude') {
            const dirs = [claudeDir ? shq(claudeDir) : '', '"${CLAUDE_CONFIG_DIR:-$HOME/.claude}"', '"$HOME/.claude"'].filter(Boolean).join(' ');
            line = `for c in ${dirs}; do ls "$c"/projects/*/${sessionId}.jsonl 2>/dev/null; done`;
        } else if (agent === 'agy') {
            // In the app data folder its process holds the lock in, or any ~/.gemini/<name>.
            const roots = [...new Set([...(this.look?.agy.values() ?? [])].map(a => a.root))].map(shq).join(' ');
            line = `for r in ${roots} "$HOME"/.gemini/*; do ls "$r/brain/${sessionId.toLowerCase()}/.system_generated/logs/transcript.jsonl" 2>/dev/null; done`;
        } else if (agent === 'grok') {
            line = `for g in "\${GROK_HOME:-}" "$HOME/.grok"; do [ -n "$g" ] && ls "$g"/sessions/*/${sessionId}/chat_history.jsonl "$g"/agent-host/projects/*/agent-transcripts/${sessionId}/${sessionId}.jsonl 2>/dev/null; done`;
        } else return null;
        // The one written last.
        const r = await this.exec(this.name, `set -- $(${line}); [ $# -gt 0 ] && ls -t "$@" 2>/dev/null | head -n 1 | sed 's/^/N /'`, 20);
        const newest = /^N (.+)$/m.exec(r.stdout.toString('utf8'))?.[1] ?? null;
        const file = newest && newest.endsWith('.jsonl') && newest.toLowerCase().includes(sessionId.toLowerCase()) ? newest : null;
        this.paths.set(key, { file, at: this.now() });
        return file;
    }

    /**
     * The local copy of a transcript on the machine, brought up to date
     * (at most every SYNC_MS); null when the session has no file there.
     */
    async mirror(agent: string, sessionId: string, claudeDir?: string | null): Promise<string | null> {
        const remote = await this.transcriptPath(agent, sessionId, claudeDir);
        if (!remote) return null;
        if (agent === 'grok') return this.mirrorGrok(sessionId, remote);
        if (agent === 'agy') return this.mirrorAgy(remote);
        const local = mirrorPath(this.mirrorDir, this.name, remote);
        const s = this.syncs.get(local) ?? { at: 0, run: null };
        this.syncs.set(local, s);
        if (!s.run && this.now() - s.at >= SYNC_MS) {
            s.at = this.now();
            s.run = syncCopy(this.exec, this.name, remote, local)
                .catch(() => {})
                .finally(() => (s.run = null));
        }
        if (s.run) await s.run;
        return fs.existsSync(local) ? local : null;
    }

    private async mirrorAgy(remoteTranscript: string): Promise<string | null> {
        const remoteDir = path.posix.dirname(remoteTranscript);
        const localDir = mirrorPath(this.mirrorDir, this.name, remoteDir);
        const localTranscript = path.join(localDir, 'transcript.jsonl');
        const localFull = path.join(localDir, 'transcript_full.jsonl');
        const remoteFull = path.posix.join(remoteDir, 'transcript_full.jsonl');
        const s = this.syncs.get(localTranscript) ?? { at: 0, run: null };
        this.syncs.set(localTranscript, s);
        if (!s.run && this.now() - s.at >= SYNC_MS) {
            s.at = this.now();
            s.run = (async () => {
                // Sync transcript_full.jsonl first so a concurrent reader never sees
                // a newly mirrored compact step before its untruncated copy arrives.
                await syncCopy(this.exec, this.name, remoteFull, localFull).catch(() => {});
                await syncCopy(this.exec, this.name, remoteTranscript, localTranscript).catch(() => {});
            })().finally(() => (s.run = null));
        }
        if (s.run) await s.run;
        return fs.existsSync(localTranscript) ? localTranscript : null;
    }

    private async mirrorGrok(sessionId: string, remoteChat: string): Promise<string | null> {
        const remoteDir = path.posix.dirname(remoteChat);
        const localDir = mirrorPath(this.mirrorDir, this.name, remoteDir);
        const localChat = path.join(localDir, path.posix.basename(remoteChat));
        const localRewind = path.join(localDir, 'rewind_points.jsonl');
        const remoteRewind = path.posix.join(remoteDir, 'rewind_points.jsonl');
        const s = this.syncs.get(localChat) ?? { at: 0, run: null };
        this.syncs.set(localChat, s);
        if (!s.run && this.now() - s.at >= SYNC_MS) {
            s.at = this.now();
            s.run = (async () => {
                await syncCopy(this.exec, this.name, remoteChat, localChat).catch(() => {});
                if (path.posix.basename(remoteChat) === 'chat_history.jsonl') await syncCopy(this.exec, this.name, remoteRewind, localRewind).catch(() => {});
            })().finally(() => (s.run = null));
        }
        if (s.run) await s.run;
        if (!fs.existsSync(localChat)) return null;
        return grokHistoryCopyDir(sessionId, localDir, path.join(path.dirname(localDir), 'grok-converted'));
    }
}

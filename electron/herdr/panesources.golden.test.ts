/**
 * The differential golden for the readers behind the snapshot's pane
 * extras put together as HerdrService does (index.ts setPaneExtras and the
 * hub listener's checkHeldPi and agy.panes;
 * server-go/internal/herdr/panesources.go): every case in
 * testdata/panesources-cases.json fed to the real service's hub as raw
 * snapshots, with herdr's pane.read and pane.process_info, lsof, agy's
 * look and index, transcriptFor and the Claude config folders answered as
 * the case says, files in a sandbox HOME, a mocked clock and platform and
 * fake timers. The rest of the hub listener (naming sessions, the live
 * activity, noteUse) is stubbed out. `HERDR_GOLDEN_UPDATE=1` writes
 * panesources-golden.jsonl; otherwise the output must equal it. The Go
 * test (TestPaneSourcesGolden) compares its own output to the same file,
 * byte for byte.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

const lsof: { answer: ((args: string[]) => string) | null } = vi.hoisted(() => ({ answer: null }));

vi.mock('child_process', async importOriginal => {
    const real = await importOriginal<typeof import('child_process')>();
    const execFile = (cmd: string, args: string[], _opts: unknown, cb: (err: Error | null, stdout: string) => void) => {
        // No process is run in this test: lsof answers as the case says, anything else fails.
        if (cmd !== 'lsof' || !lsof.answer) {
            setImmediate(() => cb(new Error('no process is run in this test'), ''));
            return;
        }
        const out = lsof.answer(args);
        setImmediate(() => cb(null, out));
    };
    return { ...real, default: { ...real, execFile }, execFile };
});

import { HerdrService } from './index';

const TESTDATA = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata');
const GOLDEN = path.join(TESTDATA, 'panesources-golden.jsonl');

type Json = any;

const ENV_KEYS = [
    'HOME',
    'SHELL',
    'CLAUDE_CONFIG_DIR',
    'ANTIGRAVITY_GEMINI_DIR',
    'ANTIGRAVITY_APP_DATA_DIR',
    'JETSKI_APP_DATA_DIR',
    'ALMA_HERDR_SESSION',
    'ALMA_HERDR_AUTOSTART',
    'ALMA_HERDR_SLEEP',
    'ALMA_HERDR_SHARED_DIR',
    'ALMA_WORKTREES_DIR',
    'XDG_CONFIG_HOME',
    'XDG_STATE_HOME',
    'XDG_DATA_HOME',
    'XDG_CACHE_HOME',
    'GROK_HOME',
    'XDG_RUNTIME_DIR',
    'HERDR_SESSION',
    'HERDR_SOCKET_PATH',
    'HC_SOCKET',
    'HC_SESSION',
];
const saved: Record<string, string | undefined> = {};

beforeAll(() => {
    for (const k of ENV_KEYS) saved[k] = process.env[k];
    for (const k of ENV_KEYS) delete process.env[k];
    process.env.SHELL = '/usr/bin/false'; // no login shell's variables
    process.env.ALMA_HERDR_AUTOSTART = '0';
    process.env.ALMA_HERDR_SLEEP = '0'; // no sweeps of their own
});

afterAll(() => {
    for (const k of ENV_KEYS) {
        if (saved[k] === undefined) delete process.env[k];
        else process.env[k] = saved[k];
    }
});

/** A fake's answer: {$throw: {message}} throws, {$seq: [...]} answers in turn (the last again), else the value. */
function answerer(table: Record<string, Json> | undefined) {
    const turns: Record<string, number> = {};
    return (key: string): unknown => {
        let a = table?.[key];
        if (a === undefined) return { ok: true };
        if (a && typeof a === 'object' && Array.isArray(a.$seq)) {
            const n = turns[key] ?? 0;
            turns[key] = n + 1;
            a = a.$seq[Math.min(n, a.$seq.length - 1)];
        }
        if (a && typeof a === 'object' && a.$throw) throw new Error(a.$throw.message);
        return a;
    };
}

const flush = async () => {
    for (let i = 0; i < 12; i++) await new Promise(r => setImmediate(r));
};

/** v with every "@DIR@" in its strings as dir. */
function withDir(v: Json, dir: string): Json {
    return JSON.parse(JSON.stringify(v ?? null).split('@DIR@').join(dir.replace(/\\/g, '\\\\')));
}

async function runCase(c: Json, dir: string): Promise<unknown> {
    let clock = 1_000_000_000_000;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    process.env.HOME = path.join(dir, 'home');
    process.env.ALMA_WORKTREES_DIR = path.join(dir, 'worktrees');
    process.env.ALMA_HERDR_SHARED_DIR = path.join(dir, 'shared');
    if (c.claudeEnv) process.env.CLAUDE_CONFIG_DIR = path.join(dir, c.claudeEnv);
    fs.mkdirSync(process.env.HOME, { recursive: true });
    const dataDir = path.join(dir, 'data');
    fs.mkdirSync(dataDir, { recursive: true });
    const svc = new HerdrService({ dataDir });
    const s = svc as unknown as Record<string, any>;
    s.hub.stop();
    let calls: unknown[] = [];
    const env: Json = withDir({ ...(c.env ?? {}) }, dir);
    const rec = (r: unknown[]) => void calls.push(r);
    const read = answerer(withDir(c.read, dir));
    const procs = answerer(withDir(c.procs, dir));
    s.call = async (method: string, params: { pane_id: string }, timeoutMs: number) => {
        rec([method, params, timeoutMs]);
        return read(params.pane_id);
    };
    s.callDirect = async (method: string, params: { pane_id: string }, timeoutMs: number) => {
        rec([method, params, timeoutMs]);
        return procs(params.pane_id);
    };
    lsof.answer = args => {
        rec(['lsof', args]);
        return String(env.lsof ?? '');
    };
    s.core = c.core ? { agentProcesses: () => new Map() } : null;
    s.coreIds = null;
    // Read files and screens of their own, and have tests of their own.
    s.panePermissionMode = () => undefined;
    s.paneHealthOf = () => ({ limit: null, disc: null, bareShell: false });
    s.claudeConfigDirsNow = () => {
        rec(['claudeDirs']);
        return ((env.claudeDirs ?? []) as string[]).map(d => path.join(dir, d));
    };
    s.transcriptFor = (id: string) => {
        rec(['transcript', id]);
        const f = env.transcripts?.[id];
        return typeof f === 'string' ? { transcript: { path: path.join(dir, f) }, sessionId: '' } : { error: 'no_agent_session' };
    };
    // The rest of the hub listener is other slices' work.
    for (const k of ['restoreAutoArchived', 'foldSameNamed', 'migrateSettled', 'sweepSleep', 'noteAgentExits', 'checkIdle'])
        s[k] = async () => undefined;
    for (const k of ['announceMigrate', 'noteUse', 'nameNewPanes', 'nameCodexSessions', 'nameClaudeSessions', 'namePiSessions', 'used', 'statusChanged'])
        s[k] = () => undefined;
    s.activity = { update: () => undefined };
    const AgySessions = s.agy.constructor;
    s.agy = new AgySessions(
        () => s.hub.redecorate(),
        async () => {
            rec(['agyLook']);
            return { conversations: new Map(Object.entries(env.agyLook?.conversations ?? {})), panes: new Set(env.agyLook?.panes ?? []) };
        },
        4_000,
        () => {
            rec(['agyRecent']);
            return env.agyRecent ?? [];
        }
    );
    let snapshots = 0;
    let statuses: unknown[] = [];
    s.hub.join((m: Json) => {
        if (m.type === 'snapshot') snapshots++;
        if (m.type === 'status') statuses.push(m.change);
    });
    s.hub.online = true;
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });

    const write = (files: Record<string, string[]>, ago: number) => {
        for (const [rel, lines] of Object.entries(files)) {
            const file = path.join(dir, rel);
            fs.mkdirSync(path.dirname(file), { recursive: true });
            fs.writeFileSync(file, lines.map(l => l.split('@DIR@').join(dir) + '\n').join(''));
            const t = (clock - ago) / 1000;
            fs.utimesSync(file, t, t);
        }
    };
    if (c.files) write(c.files, c.ago ?? 0);

    const steps: unknown[] = [];
    try {
        for (const st of (c.steps ?? []) as Json[]) {
            if (typeof st.now === 'number') {
                clock = st.now;
                continue;
            }
            if (st.set) {
                Object.assign(env, withDir(st.set, dir));
                continue;
            }
            if (st.write) {
                write(st.write, st.ago ?? 0);
                continue;
            }
            if (st.rm) {
                for (const rel of st.rm as string[]) fs.rmSync(path.join(dir, rel), { force: true });
                continue;
            }
            if (st.used) {
                for (const [id, at] of Object.entries(st.used)) s.lastUsed.set(id, at);
                continue;
            }
            if (st.title) {
                s.paneTurns.set(st.title[0], st.title[1], st.title[2]);
                continue;
            }
            calls = [];
            snapshots = 0;
            statuses = [];
            if (st.snap !== undefined) {
                s.hub.apply(withDir(st.snap, dir));
            } else if (st.redecorate) {
                s.hub.redecorate();
            } else if (typeof st.advance === 'number') {
                vi.advanceTimersByTime(st.advance);
            } else {
                throw new Error(`unknown step ${JSON.stringify(st)}`);
            }
            await flush();
            const sorted = calls.map(x => JSON.stringify(x)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
            steps.push(JSON.parse(JSON.stringify({ snapshots, statuses, snapshot: s.hub.currentSnapshot() ?? null, calls: sorted })));
        }
    } finally {
        vi.clearAllTimers();
        vi.useRealTimers();
        now.mockRestore();
        lsof.answer = null;
        delete process.env.CLAUDE_CONFIG_DIR;
    }
    return { steps };
}

describe('pane sources golden', () => {
    it('matches panesources-golden.jsonl', async () => {
        const platform = Object.getOwnPropertyDescriptor(process, 'platform')!;
        Object.defineProperty(process, 'platform', { value: 'darwin' });
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'panesources-cases.json'), 'utf8')).cases as Json[];
        const root = fs.realpathSync(fs.mkdtempSync(path.join(fs.realpathSync(os.tmpdir()), 'panesources-')));
        const lines: string[] = [];
        try {
            for (let i = 0; i < cases.length; i++) {
                const dir = path.join(root, 'c' + i);
                fs.mkdirSync(dir);
                const out = await runCase(cases[i], dir);
                const esc = JSON.stringify(dir).slice(1, -1);
                lines.push(JSON.stringify({ name: cases[i].name, out }).split(esc).join('@DIR@'));
            }
        } finally {
            Object.defineProperty(process, 'platform', platform);
            fs.rmSync(root, { recursive: true, force: true });
        }
        if (process.env.HERDR_GOLDEN_UPDATE === '1') {
            fs.writeFileSync(GOLDEN, lines.join('\n') + '\n');
            return;
        }
        const want = fs.readFileSync(GOLDEN, 'utf8').trimEnd().split('\n');
        expect(lines.length).toBe(want.length);
        for (let i = 0; i < lines.length; i++) expect(lines[i], cases[i].name).toBe(want[i]);
    });
});

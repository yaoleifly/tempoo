/**
 * The differential golden for the snapshot's pane extras (index.ts
 * setPaneExtras; core-ids.ts HerdrCoreIds;
 * server-go/internal/herdr/paneextras.go, coreids.go): every case in
 * testdata/paneextras-cases.json run step by step against a service whose
 * transcript, screen, agy, OpenCode, Grok, turn title, last use and held pi
 * readers are stubs answering from the case's `env` (a `set` step changes
 * it), with the shared sleeping.json in a temp folder, a sandbox HOME, a
 * mocked clock, and herdr-core's hello and machine.list answered by a fake
 * as the case's `core` says. `HERDR_GOLDEN_UPDATE=1` writes
 * paneextras-golden.jsonl; otherwise the output must equal it. The Go test
 * (TestPaneExtrasGolden) compares its own output to the same file, byte
 * for byte.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { HerdrCoreIds } from './core-ids';
import { HerdrService } from './index';

const TESTDATA = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata');
const GOLDEN = path.join(TESTDATA, 'paneextras-golden.jsonl');

type Json = any;

const ENV_KEYS = [
    'HOME',
    'SHELL',
    'ALMA_HERDR_SESSION',
    'ALMA_HERDR_AUTOSTART',
    'ALMA_HERDR_SLEEP',
    'ALMA_HERDR_SHARED_DIR',
    'ALMA_WORKTREES_DIR',
    'XDG_CONFIG_HOME',
    'XDG_STATE_HOME',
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
    return (method: string): unknown => {
        let a = table?.[method];
        if (a === undefined) return { ok: true };
        if (a && typeof a === 'object' && Array.isArray(a.$seq)) {
            const n = turns[method] ?? 0;
            turns[method] = n + 1;
            a = a.$seq[Math.min(n, a.$seq.length - 1)];
        }
        if (a && typeof a === 'object' && a.$throw) throw new Error(a.$throw.message);
        return a;
    };
}

function filesOf(dir: string): Record<string, string> {
    const out: Record<string, string> = {};
    if (!fs.existsSync(dir)) return out;
    for (const n of fs.readdirSync(dir).sort()) out[n] = fs.readFileSync(path.join(dir, n), 'utf8');
    return out;
}

const flush = async () => {
    for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r));
};

async function runCase(c: Json, dir: string): Promise<unknown> {
    let clock = 1_000_000_000_000;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    const logs: string[] = [];
    const log = vi.spyOn(console, 'log').mockImplementation((...a: unknown[]) => void logs.push(a.map(String).join(' ')));
    const warn = vi.spyOn(console, 'warn').mockImplementation((...a: unknown[]) => void logs.push(a.map(String).join(' ')));
    process.env.HOME = path.join(dir, 'home');
    process.env.ALMA_WORKTREES_DIR = path.join(dir, 'worktrees');
    const shared = path.join(dir, 'shared');
    process.env.ALMA_HERDR_SHARED_DIR = shared;
    fs.mkdirSync(process.env.HOME, { recursive: true });
    fs.mkdirSync(shared, { recursive: true });
    const dataDir = path.join(dir, 'data');
    fs.mkdirSync(dataDir, { recursive: true });
    if (c.sleeping !== undefined) fs.writeFileSync(path.join(shared, 'sleeping.json'), c.sleeping);
    const svc = new HerdrService({ dataDir });
    const s = svc as unknown as Record<string, any>;
    s.hub.stop();
    logs.length = 0;
    let calls: unknown[] = [];
    let core: unknown[] = [];
    let redecorates = 0;
    const env: Json = { ...(c.env ?? {}) };
    const has = (k: string, id: string) => ((env[k] ?? []) as string[]).includes(id);
    const rec = (r: unknown[]) => void calls.push(r);
    s.asksPerson = (p: { pane_id: string }) => {
        rec(['asksPerson', p]);
        return has('asks', p.pane_id);
    };
    s.piAsksOnScreen = (id: string) => {
        rec(['piAsks', id]);
        return has('piAsks', id);
    };
    s.agy.get = (id: string) => {
        rec(['agy', id]);
        return env.agy?.[id];
    };
    s.opencodeStarts.since = (id: string, agent: string | null | undefined) => {
        rec(['ocSince', id, agent ?? null]);
        return env.ocSince?.[id] ?? 0;
    };
    s.grokStarts.since = (id: string, agent: string | null | undefined) => {
        rec(['grokSince', id, agent ?? null]);
        return env.grokSince?.[id] ?? 0;
    };
    s.resolveOpencodeSession = (_id: string, cwd: string, _title: string, since: number) => {
        rec(['ocSession', cwd, since]);
        return env.oc?.[cwd] ?? null;
    };
    s.resolveGrokSession = (_id: string, cwd: string, since: number) => {
        rec(['grokSession', cwd, since]);
        return env.grok?.[cwd] ?? null;
    };
    s.remoteAddress = (id: string) => {
        rec(['remote', id]);
        return has('remote', id) ? id.slice(3) : null;
    };
    s.agyTurnOf = (id: string, _p: unknown, session: string | undefined) => {
        rec(['agyTurn', id, session ?? null]);
        return { asks: false, busy: false, pending: false, ...(env.agyTurn?.[id] ?? {}) };
    };
    s.agyBoxOnScreen = (id: string) => {
        rec(['agyBox', id]);
        return has('agyBox', id);
    };
    s.piRunsByTranscript = (id: string) => {
        rec(['piRuns', id]);
        return has('piRuns', id);
    };
    s.piGoalGoesOn = (id: string) => has('piGoal', id);
    s.panePermissionMode = (id: string) => env.perm?.[id];
    s.paneHealthOf = () => ({ limit: null, disc: null, bareShell: false });
    s.subagentsRunning = (id: string) => has('subagents', id);
    s.sessionTitle = () => null;
    s.paneTurns.get = (id: string, session: string | null | undefined) => {
        rec(['turn', id, session ?? null]);
        const t = env.turns?.[id];
        return t && session && t.session === session ? t.title : undefined;
    };
    s.lastActiveMinute = (id: string) => {
        rec(['active', id]);
        return env.active?.[id];
    };
    const sets = () => {
        s.heldPi = new Map(Object.entries(env.held ?? {}).map(([k, v]) => [k, { id: v, file: '/held/' + k }]));
    };
    sets();
    const ask = answerer(c.core);
    s.coreIds =
        c.core === undefined
            ? null
            : new HerdrCoreIds(
                  async (m, p, ms) => {
                      core.push([m, p, ms]);
                      return ask(m);
                  },
                  () => void redecorates++,
                  () => clock
              );
    const extras = s.hub.paneExtras as (id: string, pane: Record<string, unknown>) => Record<string, unknown> | undefined;
    const out: unknown[] = [];
    try {
        for (const st of c.steps) {
            if (st.now !== undefined) {
                clock = st.now;
                continue;
            }
            if (st.set !== undefined) {
                Object.assign(env, st.set);
                sets();
                continue;
            }
            calls = [];
            core = [];
            let step: Record<string, unknown>;
            if (st.pane) step = { out: extras(st.pane.pane_id, st.pane) ?? null };
            else if (st.list) step = {};
            else throw new Error('unknown step ' + JSON.stringify(st));
            await flush();
            step.calls = calls;
            step.core = core;
            step.redecorates = redecorates;
            step.sleeping = svc.sleep.list();
            out.push(JSON.parse(JSON.stringify(step)));
        }
        return { steps: out, logs, shared: filesOf(shared) };
    } finally {
        warn.mockRestore();
        log.mockRestore();
        now.mockRestore();
    }
}

describe.skipIf(process.platform === 'win32')('HerdrService pane extras golden', () => {
    const cases = (JSON.parse(fs.readFileSync(path.join(TESTDATA, 'paneextras-cases.json'), 'utf8')) as { cases: Json[] }).cases;
    const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'paneextras-golden-')));
    const lines: string[] = [];
    cases.forEach((c, i) => {
        it(c.name, async () => {
            const dir = path.join(root, 'c' + i);
            fs.mkdirSync(dir);
            const out = await runCase(c, dir);
            const esc = JSON.stringify(dir).slice(1, -1);
            lines[i] = JSON.stringify({ name: c.name, out }).split(esc).join('@DIR@');
        });
    });
    afterAll(() => {
        fs.rmSync(root, { recursive: true, force: true });
        const text = lines.join('\n') + '\n';
        if (process.env.HERDR_GOLDEN_UPDATE === '1') fs.writeFileSync(GOLDEN, text);
        else expect(text).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });
});

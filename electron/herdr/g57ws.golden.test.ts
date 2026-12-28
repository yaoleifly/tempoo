/**
 * The differential golden for /ws/herdr while the lazy Node child is idle
 * (server-go/internal/herdr/g57idle.go): for every case in
 * testdata/g57ws-cases.json, a HerdrService on a machine with no herdr (an
 * empty HOME) is built over a data folder holding the case's files, and
 * what serveEvents sends a client on connect, once the hub has read herdr,
 * is one JSON line. `HERDR_GOLDEN_UPDATE=1` writes g57ws-golden.jsonl;
 * otherwise the output must equal it. The Go test (TestG57IdleEventsGolden)
 * compares IdleEvents to the same file, byte for byte.
 */
import fs from 'fs';
import path from 'path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { HerdrService } from './index';
import type { HerdrHubMessage } from './hub';

const TESTDATA = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata');
const GOLDEN = path.join(TESTDATA, 'g57ws-golden.jsonl');

interface Case {
    name: string;
    files: Record<string, string>;
}

const ENV_KEYS = ['HOME', 'SHELL', 'ALMA_HERDR_SESSION', 'ALMA_HERDR_AUTOSTART', 'XDG_CONFIG_HOME', 'XDG_STATE_HOME', 'XDG_RUNTIME_DIR', 'HERDR_SESSION', 'HERDR_SOCKET_PATH', 'HC_SOCKET', 'HC_SESSION', 'PATH'];
const saved: Record<string, string | undefined> = {};
let root = '';

beforeAll(() => {
    for (const k of ENV_KEYS) saved[k] = process.env[k];
    // A short HOME: a socket path past sun_path's 104 bytes fails otherwise.
    root = fs.mkdtempSync('/tmp/g57h');
    for (const k of ENV_KEYS) delete process.env[k];
    process.env.HOME = path.join(root, 'home');
    process.env.PATH = path.join(root, 'home', 'bin');
    process.env.SHELL = '/usr/bin/false'; // no login shell's variables
    process.env.ALMA_HERDR_AUTOSTART = '0';
    fs.mkdirSync(process.env.HOME, { recursive: true });
});

afterAll(() => {
    for (const k of ENV_KEYS) {
        if (saved[k] === undefined) delete process.env[k];
        else process.env[k] = saved[k];
    }
    fs.rmSync(root, { recursive: true, force: true });
});

async function connect(c: Case, i: number): Promise<HerdrHubMessage[]> {
    const dataDir = path.join(root, `data${i}`, 'herdr');
    fs.mkdirSync(dataDir, { recursive: true });
    for (const [name, body] of Object.entries(c.files)) fs.writeFileSync(path.join(dataDir, name), body);
    const svc = new HerdrService({ dataDir });
    try {
        expect(await svc.hub.check()).toBe(false);
        // serveEvents, as it sends on connect.
        const sent: HerdrHubMessage[] = [];
        const { initial, leave } = svc.hub.join(m => sent.push(m));
        const out = [...initial];
        out.push({ type: 'pins', tabs: svc.pins.list(), workspaces: svc.pins.listWorkspaces() });
        out.push({ type: 'groups', groups: svc.groups.list() });
        out.push({ type: 'later', tabs: svc.later.list() });
        out.push({ type: 'archived', count: svc.archivedCount() });
        out.push(svc.migrateMessage());
        leave();
        return out;
    } finally {
        svc.hub.stop();
    }
}

describe('g57 golden: /ws/herdr on connect, offline', () => {
    it('matches g57ws-golden.jsonl', async () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'g57ws-cases.json'), 'utf8')) as Case[];
        const lines: string[] = [];
        for (const [i, c] of cases.entries()) {
            const msgs = (await connect(c, i)).map(m => JSON.parse(JSON.stringify(m)) as unknown);
            lines.push(JSON.stringify({ name: c.name, out: msgs }));
        }
        const text = lines.join('\n') + '\n';
        if (process.env.HERDR_GOLDEN_UPDATE === '1') fs.writeFileSync(GOLDEN, text);
        expect(text).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });

    it('marks the phone seen', () => {
        const dataDir = path.join(root, 'phone', 'herdr');
        const svc = new HerdrService({ dataDir });
        try {
            svc.markPhoneSeen();
            expect(fs.readFileSync(path.join(dataDir, 'phone-seen'), 'utf8')).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$/);
        } finally {
            svc.hub.stop();
        }
    });
});

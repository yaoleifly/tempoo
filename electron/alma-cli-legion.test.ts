import { execFile } from 'node:child_process';
import { createServer, type Server } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

let server: Server | null = null;
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
});

const opencodeUnit = {
    id: 'u_oc',
    callsign: 'omega',
    role: 'eng',
    agent: 'opencode',
    model: 'openai/gpt-5',
    rankName: 'Recruit',
    stats: { ops: 0, wins: 0, reworks: 0, minutes: 0 },
};

async function fakeLegion(): Promise<{ url: string; bodies: Record<string, unknown>[] }> {
    const bodies: Record<string, unknown>[] = [];
    server = createServer(async (req, res) => {
        const p = new URL(req.url ?? '/', 'http://x').pathname;
        let raw = '';
        for await (const chunk of req) raw += chunk;
        if (raw) bodies.push(JSON.parse(raw));
        res.setHeader('Content-Type', 'application/json');
        if (p === '/api/legion/roster') return res.end(JSON.stringify({ units: [opencodeUnit] }));
        if (p === '/api/legion/unit/recruit') return res.end(JSON.stringify(opencodeUnit));
        if (p === '/api/legion/stop') return res.end(JSON.stringify({ paused: true, pausedWhy: 'stop' }));
        if (p === '/api/legion/pause') return res.end(JSON.stringify({ paused: false, say: 'Stopped in the middle of their step: Bravo.' }));
        res.statusCode = 404;
        res.end(JSON.stringify({ error: `unexpected ${p}` }));
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const addr = server.address();
    if (!addr || typeof addr === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${addr.port}`, bodies };
}

async function runLegion(url: string, ...args: string[]) {
    const env: NodeJS.ProcessEnv = { ...process.env, ALMA_API_URL: url, ALMA_THREAD_ID: 'th_lead' };
    delete env.HERDR_PANE_ID;
    delete env.HC_TERMINAL_ID;
    const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, 'legion', ...args], { env });
    return { stdout, stderr };
}

describe('alma legion opencode CLI output', () => {
    it('renders OpenCode in roster and recruit output', async () => {
        const alma = await fakeLegion();
        const roster = await runLegion(alma.url, 'roster');
        expect(roster.stdout).toContain('OpenCode · openai/gpt-5');

        const recruited = await runLegion(alma.url, 'recruit', '--role', 'eng', '--agent', 'opencode', '--callsign', 'omega', '--model', 'openai/gpt-5');
        expect(recruited.stdout).toContain('Recruited Omega');
        expect(recruited.stdout).toContain('OpenCode · openai/gpt-5');
        expect(alma.bodies[0]).toMatchObject({ role: 'eng', agent: 'opencode', callsign: 'omega', model: 'openai/gpt-5' });
    });
});

// X: @GoodMan_Lee: stopping meant finding every thread still at work.
describe('alma legion stop', () => {
    it('stops the whole operation, and resume says who was cut short', async () => {
        const alma = await fakeLegion();
        const stop = await runLegion(alma.url, 'stop');
        expect(stop.stdout).toContain('alma legion resume');
        // `self` tells the server that the turn it runs in is the commander's.
        expect(alma.bodies[0]).toEqual({ lead: 'alma:th_lead', self: 'alma:th_lead' });
        const resume = await runLegion(alma.url, 'resume');
        expect(resume.stdout.trim()).toBe('Stopped in the middle of their step: Bravo.');
        expect(alma.bodies[1]).toEqual({ lead: 'alma:th_lead', self: 'alma:th_lead', paused: false });
    });
});

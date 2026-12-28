import { execFile } from 'node:child_process';
import { createServer } from 'node:http';
import { promisify } from 'node:util';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const run = promisify(execFile);

describe('alma room lead requests', () => {
    const server = createServer(async (req, res) => {
        const legacy = req.url === '/api/rooms/legacy/members';
        let body = '';
        for await (const chunk of req) body += chunk;
        const role = legacy ? JSON.parse(body).role : 'member';
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ title: 'Team', threadId: 'team', mode: legacy ? 'lead' : 'group', members: [{ slug: 'dev', role }] }));
    });
    beforeAll(async () => {
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    });
    afterAll(() => server.close());

    function room(...args: string[]) {
        const address = server.address();
        if (!address || typeof address === 'string') throw new Error('Missing test server port');
        return run(process.execPath, ['bin/alma', 'room', ...args], {
            env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${address.port}` },
        });
    }

    it('explains the member role in group rooms without changing stdout', async () => {
        const { stdout, stderr } = await room('members', 'add', '--room', 'team', 'dev', '--role', 'lead');
        expect(stdout.trim()).toBe('Members of "Team": @dev(member)');
        expect(stderr).toMatch(/group rooms.*lead.*member/i);
    });

    it('explains that group rooms ignore --lead on creation', async () => {
        const { stdout, stderr } = await room('create', 'Team', '--bots', 'dev', '--lead', 'dev');
        expect(stdout).toContain('Created room "Team"');
        expect(stderr).toMatch(/group rooms.*--lead.*--bots/i);
    });

    it('stays quiet for ordinary group members', async () => {
        const { stderr } = await room('members', 'add', '--room', 'team', 'dev');
        expect(stderr).toBe('');
    });

    it('still assigns a lead in legacy rooms without warning', async () => {
        const { stdout, stderr } = await room('members', 'add', '--room', 'legacy', 'dev', '--role', 'lead');
        expect(stdout).toContain('@dev(lead)');
        expect(stderr).toBe('');
    });
});

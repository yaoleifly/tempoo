import { execFile } from 'node:child_process';
import fs from 'node:fs';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

// `alma skill create` and `alma skill uninstall` run locally with no agent
// approval and join args[2] straight onto ~/.config/alma/skills. A skill name
// must be a single folder name, never a path that escapes skillsDir.
const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');
const SKILL_MD = '---\nname: demo-skill\ndescription: A test skill\n---\n\nInstructions.\n';

const tempDirs: string[] = [];
let apiServer: Server;
let apiUrl = '';

beforeAll(async () => {
    apiServer = createServer((req, res) => {
        req.resume();
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end('{}');
    });
    await new Promise<void>(resolve => apiServer.listen(0, '127.0.0.1', resolve));
    apiUrl = `http://127.0.0.1:${(apiServer.address() as AddressInfo).port}`;
});

afterAll(async () => {
    await new Promise<void>(resolve => apiServer.close(() => resolve()));
});

afterEach(() => {
    while (tempDirs.length) {
        const d = tempDirs.pop()!;
        fs.rmSync(d, { recursive: true, force: true });
    }
});

function makeTempDir(prefix: string): string {
    const d = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
    tempDirs.push(d);
    return d;
}

function sandbox() {
    const home = makeTempDir('alma-skill-home-');
    const srcDir = makeTempDir('alma-skill-src-');
    const file = path.join(srcDir, 'SKILL.md');
    fs.writeFileSync(file, SKILL_MD);
    const skillsDir = path.join(home, '.config', 'alma', 'skills');
    fs.mkdirSync(path.join(home, '.config', 'alma'), { recursive: true });
    fs.writeFileSync(path.join(home, '.config', 'alma', 'keep.txt'), 'precious config');
    fs.writeFileSync(path.join(home, 'keep-in-home.txt'), 'precious home file');
    return { home, skillsDir, file };
}

async function runCli(home: string, args: string[], input?: string) {
    const env = { ...process.env, HOME: home, USERPROFILE: home, ALMA_API_URL: apiUrl };
    try {
        const p = execFileAsync(process.execPath, [cliPath, ...args], { env, timeout: 10_000 });
        if (input !== undefined) {
            p.child.stdin?.end(input);
        }
        const { stdout, stderr } = await p;
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number | string; stdout?: string; stderr?: string };
        return { code: e.code ?? -1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('alma skill create / uninstall path safety', () => {
    it('creates and uninstalls a normal skill name inside ~/.config/alma/skills', async () => {
        const { home, skillsDir, file } = sandbox();
        const created = await runCli(home, ['skill', 'create', 'demo-skill', '--file', file]);
        expect(created.code, created.stderr).toBe(0);
        expect(fs.existsSync(path.join(skillsDir, 'demo-skill', 'SKILL.md'))).toBe(true);

        // Stdin form works for a valid name too.
        const second = await runCli(home, ['skill', 'create', 'skill_2.v1', '--file', '-'], SKILL_MD);
        expect(second.code, second.stderr).toBe(0);
        expect(fs.existsSync(path.join(skillsDir, 'skill_2.v1', 'SKILL.md'))).toBe(true);

        const removed = await runCli(home, ['skill', 'uninstall', 'demo-skill']);
        expect(removed.code, removed.stderr).toBe(0);
        expect(fs.existsSync(path.join(skillsDir, 'demo-skill'))).toBe(false);
        expect(fs.existsSync(path.join(home, '.config', 'alma', 'keep.txt'))).toBe(true);
        expect(fs.existsSync(path.join(home, 'keep-in-home.txt'))).toBe(true);
    });

    it('takes names in any script and with spaces', async () => {
        for (const name of ['我的技能', 'My Skill']) {
            const { home, skillsDir, file } = sandbox();
            const created = await runCli(home, ['skill', 'create', name, '--file', file]);
            expect(created.code, created.stderr).toBe(0);
            expect(fs.existsSync(path.join(skillsDir, name, 'SKILL.md'))).toBe(true);
            const removed = await runCli(home, ['skill', 'uninstall', name]);
            expect(removed.code, removed.stderr).toBe(0);
            expect(fs.existsSync(path.join(skillsDir, name))).toBe(false);
        }
    });

    it('uninstall rejects traversal and path names without deleting anything', async () => {
        const payloads = ['..', '../..', '../../..', '.', 'sub/dir', '..\\..', 'a\\..\\..', 'name..evil', 'trailing.', 'C:evil'];
        for (const bad of payloads) {
            const { home, skillsDir, file } = sandbox();
            const created = await runCli(home, ['skill', 'create', 'real-skill', '--file', file]);
            expect(created.code).toBe(0);

            const r = await runCli(home, ['skill', 'uninstall', bad]);
            expect(r.code, `uninstall ${JSON.stringify(bad)} must fail (stdout=${r.stdout})`).not.toBe(0);
            expect(r.stderr).toMatch(/invalid skill name/i);
            expect(fs.existsSync(home)).toBe(true);
            expect(fs.existsSync(path.join(home, 'keep-in-home.txt'))).toBe(true);
            expect(fs.existsSync(path.join(home, '.config', 'alma', 'keep.txt'))).toBe(true);
            expect(fs.existsSync(path.join(skillsDir, 'real-skill', 'SKILL.md'))).toBe(true);
        }
    });

    it('uninstall rejects absolute paths pointing at a victim directory', async () => {
        const victim = makeTempDir('alma-skill-victim-');
        fs.writeFileSync(path.join(victim, 'important.txt'), 'do not delete');
        const { home } = sandbox();

        const r = await runCli(home, ['skill', 'uninstall', victim]);
        expect(r.code, `uninstall ${victim} must fail (stdout=${r.stdout})`).not.toBe(0);
        expect(r.stderr).toMatch(/invalid skill name/i);
        expect(fs.existsSync(path.join(victim, 'important.txt'))).toBe(true);
        expect(fs.existsSync(home)).toBe(true);
    });

    it('create rejects traversal and path names before writing SKILL.md anywhere', async () => {
        const payloads = ['..', '.', '../../escaped', 'sub/dir', 'sub\\dir', 'C:escape', 'evil..name'];
        for (const bad of payloads) {
            const { home, skillsDir, file } = sandbox();
            const r = await runCli(home, ['skill', 'create', bad, '--file', file]);
            expect(r.code, `create ${JSON.stringify(bad)} must fail (stdout=${r.stdout})`).not.toBe(0);
            expect(r.stderr).toMatch(/invalid skill name/i);
            expect(fs.existsSync(path.join(home, '.config', 'alma', 'keep.txt'))).toBe(true);
            // Nothing was written outside skillsDir (and no nested path inside it either).
            const entries = fs.existsSync(skillsDir) ? fs.readdirSync(skillsDir) : [];
            expect(entries).toEqual([]);
        }
    });
});

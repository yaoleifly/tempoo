/**
 * The cases are shared with Go (server-go/internal/workspaces/agentsmd_test.go):
 * both render exactly these texts.
 */
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { afterAll, describe, expect, it } from 'vitest';
import { renderAgentsMd } from './agentsMd';

type Piece = string | [string, number];
interface Case {
    name: string;
    root: string;
    unix?: boolean;
    files: Record<string, Piece | { hex: string }>;
    links?: Record<string, string>;
    shared?: string[];
    want: Piece[];
}

const fixture = JSON.parse(
    fs.readFileSync(path.join(__dirname, '../server-go/internal/workspaces/testdata/agentsmd.json'), 'utf8')
) as { intro: string; cases: Case[] };

const text = (p: Piece) => (typeof p === 'string' ? p : p[0].repeat(p[1]));
const made: string[] = [];
afterAll(() => made.forEach(dir => fs.rmSync(dir, { recursive: true, force: true })));

describe('renderAgentsMd', () => {
    for (const c of fixture.cases) {
        it.skipIf(c.unix && process.platform === 'win32')(c.name, () => {
            const root = fs.mkdtempSync(path.join(os.tmpdir(), 'agents-md-'));
            made.push(root);
            fs.mkdirSync(path.join(root, c.root), { recursive: true });
            for (const [name, body] of Object.entries(c.files)) {
                const p = path.join(root, name);
                fs.mkdirSync(path.dirname(p), { recursive: true });
                fs.writeFileSync(p, typeof body === 'object' && 'hex' in body ? Buffer.from(body.hex, 'hex') : text(body));
            }
            for (const [name, to] of Object.entries(c.links ?? {})) fs.symlinkSync(to, path.join(root, name));
            for (const dir of c.shared ?? []) fs.chmodSync(path.join(root, dir), 0o1777);
            const want = c.want
                .map(text)
                .join('')
                .replace('$INTRO', () => fixture.intro)
                .replace(/\$ROOT(\/[\w./-]+)/g, (_, rest: string) => path.join(root, rest));
            const got = renderAgentsMd(root + path.sep + c.root.replaceAll('/', path.sep));
            expect(got === want ? '' : got.slice(0, 1500)).toBe(got === want ? '' : want.slice(0, 1500));
            expect(got.length).toBe(want.length);
        });
    }

    it('takes only a full path', () => {
        expect(renderAgentsMd('')).toBe('');
        expect(renderAgentsMd(null)).toBe('');
        expect(renderAgentsMd('electron')).toBe('');
    });
});

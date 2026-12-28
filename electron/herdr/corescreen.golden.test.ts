/**
 * The differential golden for G71's Go port of core-screen.ts
 * (server-go/internal/herdr/corescreen.go): every case in
 * testdata/corescreen-cases.json is a list of steps (a redraw rendered,
 * a captured fixture rendered, cell widths, the width of every code point
 * as ranges), one JSON line each. `HERDR_GOLDEN_UPDATE=1` writes
 * corescreen-golden.jsonl; otherwise the output must equal it. The Go test
 * (TestCoreScreenGolden) compares its own output to the same file.
 */
import fs from 'fs';
import path from 'path';
import { afterAll, describe, expect, it } from 'vitest';
import { cellWidth, renderRepaintScreen } from './core-screen';

const TESTDATA = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata');
const GOLDEN = path.join(TESTDATA, 'corescreen-golden.jsonl');
const FIXTURES = path.join(__dirname, '__fixtures__');

/**
 * The golden's widths and Go's screenWidths are Unicode 16's. These are the
 * characters Unicode 17 (Node 22.23) adds to them, by range.
 */
const UNICODE_17: [number, number, number][] = [
    [0x1acf, 0x1add, 0],
    [0x1ae0, 0x1aeb, 0],
    [0x10efa, 0x10efb, 0],
    [0x11b60, 0x11b67, 0],
    [0x1e6e3, 0x1e6e3, 0],
    [0x1e6e6, 0x1e6e6, 0],
    [0x1e6ee, 0x1e6ef, 0],
    [0x1e6f5, 0x1e6f5, 0],
    [0x1f6d8, 0x1f6d8, 2],
    [0x1fa8a, 0x1fa8a, 2],
    [0x1fa8e, 0x1fa8e, 2],
    [0x1fac8, 0x1fac8, 2],
    [0x1facd, 0x1facd, 2],
    [0x1faea, 0x1faea, 2],
    [0x1faef, 0x1faef, 2],
];
const newer = Number(process.versions.unicode) >= 17 ? UNICODE_17 : [];

type Case = { name: string; steps: Record<string, any>[] };

function render(data: string, cols: number, rows?: number, height?: number) {
    try {
        return renderRepaintScreen(data, cols, rows, height);
    } catch {
        return { error: true };
    }
}

function run(c: Case): unknown[] {
    const out: unknown[] = [];
    for (const step of c.steps) {
        const [kind, v] = Object.entries(step)[0];
        switch (kind) {
            case 'screen': {
                const data = Array.isArray(v.data) ? v.data.join('') : v.data;
                out.push(render(data, v.cols, v.rows ?? undefined, v.height ?? undefined));
                break;
            }
            case 'fixture': {
                const f = JSON.parse(fs.readFileSync(path.join(FIXTURES, v.file), 'utf8')) as { cols: number; rows: number; repaint: string };
                out.push(v.history ? render(f.repaint, f.cols, undefined, f.rows) : render(f.repaint, f.cols, f.rows));
                break;
            }
            case 'width':
                out.push((v as number[]).map(cp => cellWidth(cp)));
                break;
            case 'widths': {
                const ranges: [number, number, number][] = [];
                for (let cp = 0; cp <= 0x10ffff; cp++) {
                    const w = cellWidth(cp);
                    if (w === 1 || newer.some(([from, to, now]) => cp >= from && cp <= to && w === now)) continue;
                    const last = ranges[ranges.length - 1];
                    if (last && last[1] === cp - 1 && last[2] === w) last[1] = cp;
                    else ranges.push([cp, cp, w]);
                }
                out.push(ranges);
                break;
            }
            default:
                throw new Error('unknown step ' + kind);
        }
    }
    return out;
}

describe('core-screen golden', () => {
    const cases = (JSON.parse(fs.readFileSync(path.join(TESTDATA, 'corescreen-cases.json'), 'utf8')) as { cases: Case[] }).cases;
    const lines: string[] = [];
    cases.forEach((c, i) => {
        it(c.name, () => {
            lines[i] = JSON.stringify({ name: c.name, out: run(c) });
        });
    });
    afterAll(() => {
        const out = lines.join('\n') + '\n';
        if (process.env.HERDR_GOLDEN_UPDATE === '1') fs.writeFileSync(GOLDEN, out);
        else expect(out).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });
});

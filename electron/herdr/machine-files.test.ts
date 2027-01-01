import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import {
    machineContentType,
    machineListScript,
    machineRangeScript,
    machineReadScript,
    machineStatRangeScript,
    machineStatScript,
    parseMachineByteRange,
    parseMachineList,
    parseMachineStatOut,
    resolveMachineByteRange,
} from './machine-files';

function sh(line: string): { code: number; out: Buffer } {
    try {
        return { code: 0, out: execFileSync('/bin/sh', ['-c', line]) };
    } catch (e) {
        const err = e as { status: number; stdout: Buffer };
        return { code: err.status, out: err.stdout };
    }
}

describe('machine files', () => {
    it('lists a folder folders first, hidden and odd names intact, and reads a file', () => {
        const d = fs.mkdtempSync(path.join(os.tmpdir(), 'mf-'));
        for (const f of ['b.txt', 'A.md', '.env', "it's a file"]) fs.writeFileSync(path.join(d, f), `hello ${f}`);
        fs.mkdirSync(path.join(d, 'src'));
        const r = sh(machineListScript(d));
        expect(r.code).toBe(0);
        expect(parseMachineList(r.out)).toEqual([
            { name: 'src', dir: true },
            { name: '.env', dir: false },
            { name: 'A.md', dir: false },
            { name: 'b.txt', dir: false },
            { name: "it's a file", dir: false },
        ]);
        expect(sh(machineListScript(path.join(d, 'nope'))).code).toBe(3);
        const f = sh(machineReadScript(path.join(d, "it's a file"), 100));
        expect(f.code).toBe(0);
        expect(f.out.toString()).toBe("hello it's a file");
        expect(sh(machineReadScript(path.join(d, 'b.txt'), 3)).code).toBe(4);
        expect(sh(machineReadScript(path.join(d, 'src'), 100)).code).toBe(3);
        fs.rmSync(d, { recursive: true, force: true });
    });

    it('stats and slices byte ranges with exact MIME types', () => {
        const d = fs.mkdtempSync(path.join(os.tmpdir(), 'mf-range-'));
        const clip = path.join(d, 'promo.mp4');
        fs.writeFileSync(clip, Buffer.from('0123456789abcdef'));

        expect(machineContentType(clip)).toBe('video/mp4');
        expect(machineContentType('/a/b/clip.MOV')).toBe('video/quicktime');
        expect(machineContentType('/a/b/doc.pdf')).toBe('application/pdf');

        const st = sh(machineStatScript(clip));
        expect(st.code).toBe(0);
        expect(parseMachineStatOut(st.out)?.size).toBe(16);

        const sr0 = sh(machineStatRangeScript(clip, 0, 4));
        expect(sr0.code).toBe(0);
        expect(parseMachineStatOut(sr0.out)).toEqual({ size: 16, body: Buffer.from('0123') });

        const srMid = sh(machineStatRangeScript(clip, 6, 4));
        expect(srMid.code).toBe(0);
        expect(parseMachineStatOut(srMid.out)).toEqual({ size: 16, body: Buffer.from('6789') });

        const srOob = sh(machineStatRangeScript(clip, 16, 4));
        expect(srOob.code).toBe(5);
        expect(parseMachineStatOut(srOob.out)?.size).toBe(16);

        const rng = sh(machineRangeScript(clip, 10, 6));
        expect(rng.code).toBe(0);
        expect(rng.out.toString()).toBe('abcdef');

        expect(resolveMachineByteRange(parseMachineByteRange('bytes=0-1'), 16)).toEqual({ start: 0, end: 1, partial: true });
        expect(resolveMachineByteRange(parseMachineByteRange('bytes=-4'), 16)).toEqual({ start: 12, end: 15, partial: true });
        expect(resolveMachineByteRange(parseMachineByteRange('bytes=20-'), 16)).toBeNull();

        fs.rmSync(d, { recursive: true, force: true });
    });
});

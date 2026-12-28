/**
 * Pins scripts/fix-node-pty.mjs and its install hooks.
 *
 * node-pty@1.1.0-beta43's npm tarball ships prebuilds/darwin-<arch>/spawn-helper as
 * 0644. Package stores extract that untouched, and node-pty exec()s it for
 * every terminal, so a fresh install failed with "posix_spawnp failed" until
 * someone ran a one-off chmod. The fake node_modules below asserts the
 * install/rebuild hook restores the bit (and stays idempotent / silent when
 * node-pty is absent).
 */
import { execFileSync } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const script = path.join(repoRoot, 'scripts/fix-node-pty.mjs');
const dirs: string[] = [];

function tempNodeModules(): string {
    const dir = mkdtempSync(path.join(tmpdir(), 'alma-fix-node-pty-'));
    dirs.push(dir);
    return dir;
}

function writeFile(file: string, mode = 0o644): void {
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, 'x');
    chmodSync(file, mode);
}

function modeOf(file: string): number {
    return statSync(file).mode & 0o777;
}

function run(nodeModules: string): string {
    return execFileSync(process.execPath, [script, nodeModules], { encoding: 'utf8' });
}

afterEach(() => {
    for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

describe('fix-node-pty', () => {
    it.skipIf(process.platform === 'win32')('restores the exec bit on every node-pty spawn-helper', () => {
        const nm = tempNodeModules();
        const helpers = [
            'node-pty/prebuilds/darwin-arm64/spawn-helper',
            'node-pty/prebuilds/darwin-x64/spawn-helper',
            'node-pty/build/Release/spawn-helper',
        ].map(rel => {
            const file = path.join(nm, rel);
            writeFile(file);
            return file;
        });
        const sibling = path.join(nm, 'node-pty/prebuilds/darwin-arm64/pty.node');
        writeFile(sibling);

        const output = run(nm);
        for (const helper of helpers) {
            expect(modeOf(helper) & 0o111).toBe(0o111);
            expect(modeOf(helper)).toBe(0o755);
            expect(output).toContain(path.relative(nm, helper));
        }
        expect(modeOf(sibling)).toBe(0o644);

        // Second run is a no-op (already executable, nothing announced).
        expect(run(nm)).toBe('');
        for (const helper of helpers) expect(modeOf(helper)).toBe(0o755);
    });

    it('does nothing when node-pty is absent', () => {
        expect(run(tempNodeModules())).toBe('');
    });

    it('is wired into install, rebuild and server build', () => {
        const pkg = JSON.parse(readFileSync(path.join(repoRoot, 'package.json'), 'utf8')) as { scripts: Record<string, string> };
        for (const name of ['postinstall', 'rebuild:node', 'build:server']) {
            expect(pkg.scripts[name], name).toContain('scripts/fix-node-pty.mjs');
        }
    });

    it.skipIf(process.platform !== 'darwin')("leaves this checkout's installed spawn-helper executable", () => {
        const prebuilds = path.join(repoRoot, 'node_modules/node-pty/prebuilds');
        const helpers = readdirSync(prebuilds)
            .map(name => path.join(prebuilds, name, 'spawn-helper'))
            .filter(file => existsSync(file));
        expect(helpers.length).toBeGreaterThan(0);
        for (const helper of helpers) expect(modeOf(helper) & 0o111, helper).toBe(0o111);
    });
});

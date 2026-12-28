#!/usr/bin/env node
/**
 * Give node-pty's Darwin spawn-helper its exec bit.
 *
 * node-pty@1.1.0-beta43 publishes prebuilds/darwin-<arch>/spawn-helper as
 * 0644. Package stores extract that mode untouched, while node-pty exec()s
 * the helper for every terminal, so a fresh install fails every terminal
 * with "posix_spawnp failed" unless someone ran a one-off chmod.
 *
 * Runs from postinstall, rebuild:node and build:server (and packaging's
 * almapack stage.go does the same for the bundled server), so the bit is
 * restored whenever node_modules is (re)populated. Idempotent: only missing
 * exec bits are added; a checkout without node-pty is a no-op.
 *
 * Usage: node scripts/fix-node-pty.mjs [node_modules-dir]
 */
import { chmodSync, readdirSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const nodeModules = path.resolve(process.argv[2] || path.join(repoRoot, 'node_modules'));

function isFile(file) {
    try {
        return statSync(file).isFile();
    } catch {
        return false;
    }
}

function spawnHelpers() {
    const pty = path.join(nodeModules, 'node-pty');
    const helpers = [];
    const prebuilds = path.join(pty, 'prebuilds');
    try {
        for (const entry of readdirSync(prebuilds, { withFileTypes: true })) {
            if (!entry.isDirectory()) continue;
            const helper = path.join(prebuilds, entry.name, 'spawn-helper');
            if (isFile(helper)) helpers.push(helper);
        }
    } catch {
        // node-pty is not installed here (or was pruned): nothing to fix.
    }
    const built = path.join(pty, 'build', 'Release', 'spawn-helper');
    if (isFile(built)) helpers.push(built);
    return helpers;
}

let failed = false;
for (const helper of spawnHelpers()) {
    try {
        const mode = statSync(helper).mode & 0o777;
        if ((mode & 0o111) === 0o111) continue;
        chmodSync(helper, mode | 0o111);
        console.log(`[fix-node-pty] chmod +x ${path.relative(nodeModules, helper)}`);
    } catch (err) {
        failed = true;
        console.error(`[fix-node-pty] ${helper}: ${err.message}`);
    }
}
if (failed) process.exitCode = 1;

#!/usr/bin/env tsx
/**
 * Package the headless server (`alma-server`) as a self-contained Linux
 * tarball: the Node runtime running this script, the server/TUI bundles, the
 * native modules they load at runtime (installed fresh for THAT Node, never
 * the Electron-ABI builds in the repo's node_modules), the bundled tools
 * (bun, uv, rtk, lark-cli, skills, `alma` CLI) and the web UI.
 *
 *   alma-server-<version>-linux-<arch>/
 *     bin/alma-server      launcher (symlink it into PATH; electron/headless/alma-server-launcher.sh)
 *     go/alma-server       the Go server, in front of Node (server-go)
 *     runtime/node         Node.js
 *     lib/                 server.mjs, tui.mjs, *.worker.js, node_modules/
 *     resources/           laid out like Electron's Resources dir
 *     resources/web/       browser UI
 *
 * Run it on the target platform (the CI runner of that arch, or a container):
 *
 *   pnpm build:server && pnpm build:tui && pnpm build:web && pnpm download-vendors
 *   pnpm package:server            → dist-electron/alma-server-<version>-linux-<arch>.tar.gz
 *
 * Options: --out <dir> (default dist-electron), --skip-tarball (stage only).
 */

import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { SERVER_WORKERS } from './server-workers';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const args = process.argv.slice(2);
const argValue = (flag: string) => {
    const i = args.indexOf(flag);
    return i >= 0 ? args[i + 1] : undefined;
};
const outDir = path.resolve(root, argValue('--out') || 'dist-electron');
const skipTarball = args.includes('--skip-tarball');

if (process.platform !== 'linux') {
    console.error(`alma-server packages are built on Linux (this is ${process.platform}); use a Linux runner or container.`);
    process.exit(1);
}
const arch = process.arch === 'x64' || process.arch === 'arm64' ? process.arch : null;
if (!arch) {
    console.error(`Unsupported architecture: ${process.arch}`);
    process.exit(1);
}

const { version } = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8')) as { version: string };
const name = `alma-server-${version}-linux-${arch}`;
const stage = path.join(outDir, name);

/** Packages the bundle imports at runtime (see the externals in scripts/build-server.ts). */
const RUNTIME_PACKAGES = [
    // Imported at startup: the server does not load without them.
    'better-sqlite3',
    'node-pty',
    '@napi-rs/canvas',
    'jieba-wasm',
    'font-list',
    // Loaded through createRequire(), which esbuild leaves unbundled.
    'ws',
    'turndown',
    'turndown-plugin-gfm',
    'discord.js',
    // Its source is read through require.resolve and injected into pages
    // (alma browser read, readability-source).
    '@mozilla/readability',
    // Memory vector search (resolved with require.resolve, platform package pulled in by npm).
    'sqlite-vec',
    // Faster WebSocket frames; `ws` falls back without them.
    'bufferutil',
    'utf-8-validate',
    // Local memory embeddings (dynamically imported by local-embedding-service.ts);
    // brings onnxruntime-node and sharp.
    '@huggingface/transformers',
];

/** Loads @huggingface/transformers and the natives it brings, as the local embedding service does. */
const TRANSFORMERS_CHECK =
    "require('onnxruntime-node').listSupportedBackends();require('sharp');import('@huggingface/transformers').then(m=>{if(typeof m.pipeline!=='function')throw new Error('no pipeline export')}).catch(e=>{console.error(e);process.exit(1)})";

function requireFile(file: string, hint: string): string {
    const full = path.join(root, file);
    if (!fs.existsSync(full)) {
        console.error(`Missing ${file}: run \`${hint}\` first.`);
        process.exit(1);
    }
    return full;
}

function installedVersion(pkg: string): string {
    const manifest = path.join(root, 'node_modules', pkg, 'package.json');
    if (!fs.existsSync(manifest)) {
        console.error(`${pkg} is not installed in the repo; run \`pnpm install\` first.`);
        process.exit(1);
    }
    return (JSON.parse(fs.readFileSync(manifest, 'utf8')) as { version: string }).version;
}

function copy(from: string, to: string) {
    fs.mkdirSync(path.dirname(to), { recursive: true });
    fs.cpSync(from, to, { recursive: true, dereference: true, preserveTimestamps: true });
}

const serverBundle = requireFile('bin/server.mjs', 'pnpm build:server');
const tuiBundle = requireFile('bin/tui.mjs', 'pnpm build:tui');
const workers = SERVER_WORKERS.map(worker => requireFile(worker.outfile, 'pnpm build:server'));
const webDist = requireFile('desktop-native/build/web/index.html', 'pnpm build:web');
const vendorTools = ['bun', 'uv', 'rtk', 'lark-cli'].map(tool => ({
    tool,
    dir: requireFile(`vendor/${tool}/linux-${arch}`, 'pnpm download-vendors'),
}));

console.log(`Staging ${name} with Node ${process.version}`);
fs.rmSync(stage, { recursive: true, force: true });
fs.mkdirSync(stage, { recursive: true });

// Runtime: the Node running this script, so the native modules installed
// below are built for exactly the ABI that will load them.
copy(process.execPath, path.join(stage, 'runtime', 'node'));
fs.chmodSync(path.join(stage, 'runtime', 'node'), 0o755);

// Bundles + native modules.
const lib = path.join(stage, 'lib');
copy(serverBundle, path.join(lib, 'server.mjs'));
copy(tuiBundle, path.join(lib, 'tui.mjs'));
for (const worker of workers) copy(worker, path.join(lib, path.basename(worker)));
const dependencies = Object.fromEntries(RUNTIME_PACKAGES.map(pkg => [pkg, installedVersion(pkg)]));
fs.writeFileSync(path.join(lib, 'package.json'), JSON.stringify({ name: 'alma-server-runtime', version, private: true, dependencies }, null, 2) + '\n');
const npmCli = path.join(path.dirname(process.execPath), '..', 'lib', 'node_modules', 'npm', 'bin', 'npm-cli.js');
const npm = fs.existsSync(npmCli) ? [process.execPath, npmCli] : ['npm'];
console.log(
    `Installing runtime packages: ${Object.entries(dependencies)
        .map(([pkg, v]) => `${pkg}@${v}`)
        .join(', ')}`
);
execFileSync(npm[0], [...npm.slice(1), 'install', '--omit=dev', '--no-audit', '--no-fund', '--no-package-lock', '--loglevel=error'], {
    cwd: lib,
    stdio: 'inherit',
    // onnxruntime-node's postinstall otherwise downloads its CUDA provider on linux/x64.
    env: { ...process.env, ONNXRUNTIME_NODE_INSTALL_CUDA: 'skip' },
});
// The install manifest goes; what stays tells Node the worker bundles are ESM.
fs.writeFileSync(path.join(lib, 'package.json'), '{ "type": "module" }\n');
// transformers' Node build never loads onnxruntime-web (its browser backend),
// nor its own browser builds, wasm and source maps.
fs.rmSync(path.join(lib, 'node_modules', 'onnxruntime-web'), { recursive: true, force: true });
const tfDist = path.join(lib, 'node_modules', '@huggingface', 'transformers', 'dist');
for (const file of fs.existsSync(tfDist) ? fs.readdirSync(tfDist) : []) {
    if (!file.startsWith('transformers.node.') || file.endsWith('.map')) fs.rmSync(path.join(tfDist, file), { recursive: true, force: true });
}
// onnxruntime-node ships every platform's binaries (bin/napi-v3/<platform>/<arch>); keep this one's.
const ortBin = path.join(lib, 'node_modules', 'onnxruntime-node', 'bin', 'napi-v3');
for (const platform of fs.existsSync(ortBin) ? fs.readdirSync(ortBin) : []) {
    for (const cpu of fs.readdirSync(path.join(ortBin, platform))) {
        if (platform !== 'linux' || cpu !== arch) fs.rmSync(path.join(ortBin, platform, cpu), { recursive: true, force: true });
    }
}

// Prove the natives load under the bundled runtime before shipping them.
execFileSync(
    path.join(stage, 'runtime', 'node'),
    [
        '-e',
        "const D=require('better-sqlite3');new D(':memory:').prepare('select 1').get();require('node-pty');require('@napi-rs/canvas');require('sqlite-vec').getLoadablePath();",
    ],
    { cwd: lib, stdio: 'inherit' }
);
execFileSync(path.join(stage, 'runtime', 'node'), ['-e', TRANSFORMERS_CHECK], { cwd: lib, stdio: 'inherit' });
// The worker bundles beside server.mjs parse as ESM under that runtime.
for (const worker of workers) {
    execFileSync(path.join(stage, 'runtime', 'node'), ['--check', path.join(lib, path.basename(worker))], { cwd: lib, stdio: 'inherit' });
}

// Resources, laid out like the desktop app's Resources dir.
const resources = path.join(stage, 'resources');
copy(path.join(root, 'electron/skills/bundled'), path.join(resources, 'bundled-skills'));
copy(path.join(root, 'bin/alma'), path.join(resources, 'cli', 'alma'));
copy(path.join(root, 'electron/tts'), path.join(resources, 'tts'));
copy(path.join(root, 'electron/chrome-extension'), path.join(resources, 'chrome-extension'));
for (const { tool, dir } of vendorTools) copy(dir, path.join(resources, tool));
copy(path.dirname(webDist), path.join(resources, 'web'));

// The Go server (server-go's cmd/alma-server) in front of Node, which it
// runs as its child. Pure Go (SQLite through WebAssembly): CGO_ENABLED=0.
const goServer = path.join(stage, 'go', 'alma-server');
fs.mkdirSync(path.dirname(goServer), { recursive: true });
const goLdflags = version && !/[\s'"]/.test(version) ? `-s -w -X main.buildVersion=${version}` : '-s -w';
execFileSync('go', ['build', '-trimpath', `-ldflags=${goLdflags}`, '-o', goServer, './cmd/alma-server'], {
    cwd: path.join(root, 'server-go'),
    env: { ...process.env, CGO_ENABLED: '0', GOOS: 'linux', GOARCH: arch === 'x64' ? 'amd64' : 'arm64' },
    stdio: 'inherit',
});

// Launcher: resolves symlinks so `ln -s …/bin/alma-server /usr/local/bin/` works,
// runs the newest copy (this one, or one the self-updater downloaded) and
// starts it again after an update. The Go server starts first;
// ALMA_GO_SERVER=0 starts Node alone.
const launcher = path.join(stage, 'bin', 'alma-server');
fs.mkdirSync(path.dirname(launcher), { recursive: true });
fs.copyFileSync(path.join(root, 'electron/headless/alma-server-launcher.sh'), launcher);
fs.chmodSync(launcher, 0o755);

copy(path.join(root, 'electron/headless/README.server.md'), path.join(stage, 'README.md'));
fs.writeFileSync(path.join(stage, 'VERSION'), `${version}\n`);

// Boot the packaged server once (fresh data dir, spare port) and require the
// web UI and a health answer: a missing runtime package only shows up here.
await smokeTest();

if (!skipTarball) {
    const tarball = path.join(outDir, `${name}.tar.gz`);
    fs.rmSync(tarball, { force: true });
    execFileSync('tar', ['-czf', tarball, '-C', outDir, name], { stdio: 'inherit' });
    const size = fs.statSync(tarball).size;
    console.log(`✅ ${path.relative(root, tarball)} (${(size / 1024 / 1024).toFixed(1)} MB)`);
} else {
    console.log(`✅ Staged ${path.relative(root, stage)}`);
}

async function smokeTest() {
    const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-server-smoke-'));
    // A port the system says is free now; if it is taken meanwhile, the
    // server moves to the next one ("Port N is in use, trying M") and the
    // check follows it — polling the first port timed a healthy build out.
    let port = await freePort();
    const child = spawn(launcher, ['--port', String(port), '--data-dir', dataDir], {
        env: { ...process.env, HOME: dataDir, ALMA_PORT: undefined, ALMA_DATA_DIR: undefined },
        stdio: ['ignore', 'pipe', 'pipe'],
    });
    let output = '';
    const follow = (chunk: Buffer) => {
        output += chunk;
        for (const m of output.matchAll(/Port (\d+) is in use, trying (\d+)/g)) {
            if (Number(m[1]) === port) port = Number(m[2]);
        }
    };
    child.stdout.on('data', follow);
    child.stderr.on('data', follow);
    const exited = new Promise<number | null>(resolve => child.on('exit', code => resolve(code)));
    try {
        const deadline = Date.now() + 90_000;
        for (;;) {
            if (child.exitCode !== null) throw new Error(`the server exited with ${child.exitCode}`);
            if (Date.now() > deadline) throw new Error('the server did not answer within 90s');
            try {
                const health = await fetch(`http://127.0.0.1:${port}/api/health`);
                const page = await fetch(`http://127.0.0.1:${port}/`);
                // The web UI is the native app built for browsers (almapack
                // -web-only): a loader page that names one .wasm and asks for
                // it whole or packed. All must be served. Only the name in
                // quotes is looked for (almapack's TestWebPageListsItsFiles
                // holds the page to it): a check for the words around it
                // failed every Linux build at 72d57377b and in 0.4.3108.
                const wasm = health.ok && page.ok ? /"([^"]+\.wasm)"/.exec(await page.text())?.[1] : undefined;
                const served = async (file: string) => (await fetch(new URL(file, `http://127.0.0.1:${port}/`))).ok;
                if (wasm && (await served(wasm)) && (await served(`${wasm}?packed`))) break;
            } catch {
                // Not listening yet.
            }
            await new Promise(resolve => setTimeout(resolve, 500));
        }
        console.log('Smoke test: the packaged server started and served the web UI');
    } catch (error) {
        console.error(`Smoke test failed: ${error instanceof Error ? error.message : String(error)}\n${output}`);
        process.exitCode = 1;
        throw error;
    } finally {
        child.kill('SIGTERM');
        await exited;
        fs.rmSync(dataDir, { recursive: true, force: true });
    }
}

function freePort(): Promise<number> {
    return new Promise((resolve, reject) => {
        const srv = net.createServer();
        srv.once('error', reject);
        srv.listen(0, '127.0.0.1', () => {
            const addr = srv.address();
            const p = typeof addr === 'object' && addr ? addr.port : 0;
            srv.close(() => (p ? resolve(p) : reject(new Error('no free port'))));
        });
    });
}

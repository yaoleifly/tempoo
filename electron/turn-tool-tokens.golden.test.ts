/**
 * G7 step 2 (server-go/PLAN.md "G7"): what each built-in tool adds to
 * toolDefinitionTokens, so the Go server prices a turn's tool definitions
 * without Node. Node prices `JSON.stringify(selectedTools)`, i.e. the AI SDK
 * tool objects (with their schema wrappers), whose bytes Go cannot rebuild;
 * this records, per catalog key (builtin_tools.json, including EditHashline),
 * the entry compactOverheadForWire computes for it — the UTF-16 length of
 * `"name":<JSON>` and its CJK characters — with the catalog digest of the
 * definition it was recorded against
 * (server-go/internal/turntools/builtin_tool_tokens.json).
 * `TOOL_TOKENS_GOLDEN_UPDATE=1` rewrites the file (server-go/scripts/gen-tool-tokens.sh);
 * otherwise Node's live tools must price to it exactly.
 */
import fs from 'fs';
import path from 'path';
import os from 'os';
import { describe, expect, it, vi } from 'vitest';

vi.mock('./headless/electron-shim', () => ({
    app: { getPath: () => os.tmpdir(), getAppPath: () => process.cwd(), isPackaged: false, getVersion: () => '0.0.0', on: () => {} },
    safeStorage: { isEncryptionAvailable: () => false },
    shell: {},
    BrowserWindow: class {},
    ...Object.fromEntries(
        ['keychainSafeStorage', 'ipcMain', 'nativeImage', 'Notification', 'net', 'session', 'dialog', 'clipboard', 'screen', 'systemPreferences', 'desktopCapturer', 'webContents', 'Menu', 'Tray', 'globalShortcut', 'powerMonitor', 'nativeTheme', 'protocol', 'utilityProcess', 'crashReporter', 'contextBridge', 'ipcRenderer'].map(k => [k, undefined])
    ),
}));

import { builtInEditTools, builtInTools } from './tools/builtInTools';
import { normalizeToolSchemas } from './turn-tools-schema';
import { catalogDigest, HASHLINE_EDIT_KEY } from './turn-tools';
import { toolSchemas, compactOverheadForWire } from './go-turn-bridge';
import { createPtcExecutorTool, ptcPrepare } from './tools/ptcExecutorTool';
import { countCjkChars } from './token-counter';

const TABLE = path.join(__dirname, '..', 'server-go', 'internal', 'turntools', 'builtin_tool_tokens.json');

/** The version of a package the lock file gives the app, without its peers. */
function locked(name: string): string | undefined {
    const lock = fs.readFileSync(path.join(__dirname, '..', 'pnpm-lock.yaml'), 'utf8');
    return new RegExp(`^ {6}${name}:\\n {8}specifier: .*\\n {8}version: ([^\\s(]+)`, 'm').exec(lock)?.[1];
}

/** The table: catalog key → {name, digest, units, cjk}, in catalog order. */
async function liveTable(): Promise<Record<string, { name: string; digest: string; units: number; cjk: number }>> {
    const tools: Record<string, any> = { ...builtInTools, Edit: builtInEditTools.strReplace };
    normalizeToolSchemas(tools);
    normalizeToolSchemas({ Edit: builtInEditTools.hashline });
    const entries: Array<[string, string, any]> = Object.entries(tools).map(([name, t]) => [name, name, t]);
    entries.push([HASHLINE_EDIT_KEY, 'Edit', builtInEditTools.hashline]);
    const out: Record<string, { name: string; digest: string; units: number; cjk: number }> = {};
    for (const [key, name, tool] of entries) {
        const [entry] = await toolSchemas({ [name]: tool });
        // The same pricing the wire carries (compactOverheadForWire).
        const priced = compactOverheadForWire({ systemPrompt: '', selectedTools: { [name]: tool } } as any);
        const [, units, cjk] = (priced?.tools as Array<[string, number, number]>)[0];
        out[key] = { name, digest: entry ? catalogDigest(entry) : '', units, cjk };
    }
    return out;
}

/**
 * run_script (tools/ptcExecutorTool.ts) describes the turn's other tools, so
 * its entry is a frame plus its description: what compactOverheadForWire
 * prices less the description's JSON string (its UTF-16 length, its CJK
 * characters), with the digest of the input schema it was recorded against
 * (the prepare wire's, as JSON.stringify writes it).
 */
async function runScriptFrame(siblings: Record<string, unknown>): Promise<{ digest: string; units: number; cjk: number }> {
    const tool = createPtcExecutorTool(siblings) as any;
    const [entry] = await toolSchemas({ run_script: tool });
    const priced = compactOverheadForWire({ systemPrompt: '', selectedTools: { run_script: tool } } as any);
    const [, units, cjk] = (priced?.tools as Array<[string, number, number]>)[0];
    const desc = JSON.stringify(tool.description);
    return { digest: catalogDigest(entry.inputSchema as Record<string, unknown>), units: units - desc.length, cjk: cjk - countCjkChars(desc) };
}

/**
 * G7 (d) step 1: run_script's wire entry, so a Go-composed turn sends it
 * without Node: the input schema as the prepare wire has it, and the
 * description for a sibling list that crosses the 60-name preview and the
 * denylist (Go builds it from the turn's catalog and must match), and
 * the sandbox preamble.
 */
const RUN_SCRIPT_SIBLINGS = [
    'run_script',
    'Task',
    'ToolSearch',
    ...Array.from({ length: 62 }, (_, i) => `tool${i}`),
    '读取文件',
    'q"\\',
];
async function runScriptWire(): Promise<{ inputSchema: unknown; siblings: string[]; description: string; preamble: string }> {
    const tool = createPtcExecutorTool(Object.fromEntries(RUN_SCRIPT_SIBLINGS.map(n => [n, {}]))) as any;
    const [entry] = await toolSchemas({ run_script: tool });
    expect(Object.keys(entry).sort()).toEqual(['description', 'inputSchema', 'name', 'type']);
    expect(entry.type).toBe('function');
    // The sandbox's preamble (ptcPrepare), which the turn's runScript block carries.
    const { preamble } = ptcPrepare({ siblingTools: {}, apiBaseUrl: '', almaBin: '' });
    return { inputSchema: entry.inputSchema, siblings: RUN_SCRIPT_SIBLINGS, description: entry.description as string, preamble };
}

describe('built-in tool token table', () => {
    it('prices run_script as a frame plus its description', async () => {
        const a = await runScriptFrame({});
        expect(await runScriptFrame({ Bash: builtInTools.Bash, 读取文件: builtInTools.Read, 'q"\\\n': {} })).toEqual(a);
    });

    it('matches builtin_tool_tokens.json', async () => {
        // Another version of either writes other schemas: pnpm install --frozen-lockfile first.
        for (const name of ['ai', 'zod'])
            expect(`${name} ${JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'node_modules', name, 'package.json'), 'utf8')).version}`).toBe(`${name} ${locked(name)}`);
        const got = JSON.stringify({ tools: await liveTable(), runScript: await runScriptFrame({}), runScriptWire: await runScriptWire() }, null, 2) + '\n';
        if (process.env.TOOL_TOKENS_GOLDEN_UPDATE === '1') fs.writeFileSync(TABLE, got);
        expect(got).toBe(fs.readFileSync(TABLE, 'utf8'));
    });

    it('records against the definitions builtin_tools.json holds', () => {
        const catalog = JSON.parse(fs.readFileSync(path.join(path.dirname(TABLE), 'builtin_tools.json'), 'utf8'));
        const table = JSON.parse(fs.readFileSync(TABLE, 'utf8')).tools;
        const want = Object.fromEntries([...catalog.tools.map((e: any) => [e.name, catalogDigest(e)]), [HASHLINE_EDIT_KEY, catalogDigest(catalog.hashlineEdit)]]);
        expect(Object.fromEntries(Object.entries(table).map(([k, v]: [string, any]) => [k, v.digest]))).toEqual(want);
    });
});

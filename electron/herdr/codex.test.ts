import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, describe, expect, it } from 'vitest';
import { HERDR_IMAGE_PREFIX, HerdrImageStore, HerdrTranscript, codexTool, findCodexTranscript, type HerdrChatItem } from './transcript';

const PIXEL = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
const dirs: string[] = [];

afterEach(() => {
    for (const d of dirs.splice(0)) fs.rmSync(d, { recursive: true, force: true });
});

function tmp(prefix: string): string {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
    dirs.push(dir);
    return dir;
}

function rollout(...payloads: [string, Record<string, unknown>][]): HerdrTranscript {
    const dir = tmp('herdr-codex-');
    const file = path.join(dir, 'rollout.jsonl');
    const lines = payloads.map(([type, payload], i) => JSON.stringify({ timestamp: `2026-10-29T00:00:0${i}Z`, type, payload }));
    fs.writeFileSync(file, lines.join('\n') + '\n');
    return new HerdrTranscript(file, new HerdrImageStore(path.join(dir, 'img')), false, 'codex');
}

const item = (p: Record<string, unknown>): [string, Record<string, unknown>] => ['response_item', p];

describe('Codex rollouts', () => {
    it('reads on when a page would start between a compaction and its summary', () => {
        const said = (role: string, text: string) => item({ type: 'message', role, content: [{ type: 'output_text', text }] });
        const summary = '## Handoff summary\n\nRenamed.';
        const t = rollout(
            said('user', 'rename the helper'),
            said('assistant', summary),
            ['event_msg', { type: 'token_count', pad: 'x'.repeat(100 << 10) }],
            ['compacted', { message: `Another language model started to solve this problem:\n${summary}` }],
            said('assistant', 'All done.')
        );
        expect(t.readBefore(-1, 1).items.map(i => [i.kind, i.text, i.summary])).toEqual([
            ['user', 'rename the helper', undefined],
            ['notice', 'Context compacted', summary],
            ['assistant', 'All done.', undefined],
        ]);
    });

    it('reads messages, reasoning and tool calls with their outputs', () => {
        const t = rollout(
            ['session_meta', { id: 'abc' }],
            item({ type: 'message', role: 'developer', content: [{ type: 'input_text', text: 'You are Codex' }] }),
            item({ type: 'message', role: 'user', content: [{ type: 'input_text', text: '<environment_context>\n<cwd>/x</cwd>\n</environment_context>' }] }),
            item({ type: 'message', role: 'user', content: [{ type: 'input_text', text: '# AGENTS.md instructions for /x\n\n<INSTRUCTIONS>…' }] }),
            item({
                type: 'message',
                role: 'user',
                content: [{ type: 'input_text', text: 'The following is the Codex agent history whose request action you are assessing.\n…' }],
            }),
            item({
                type: 'message',
                role: 'user',
                content: [{ type: 'input_text', text: 'Host notice: x\n>>> RETAINED USER INSTRUCTIONS START\nRetained source order: 1' }],
            }),
            item({
                type: 'message',
                id: 'u1',
                role: 'user',
                content: [
                    { type: 'input_text', text: 'list the files' },
                    { type: 'input_image', image_url: `data:image/png;base64,${PIXEL}` },
                ],
            }),
            ['event_msg', { type: 'user_message', message: 'list the files' }],
            item({ type: 'reasoning', id: 'r1', summary: [{ type: 'summary_text', text: '**Listing**' }], encrypted_content: 'x' }),
            item({ type: 'function_call', id: 'f1', name: 'exec_command', arguments: '{"cmd":"ls -la","workdir":"/x"}', call_id: 'c1' }),
            item({ type: 'function_call_output', call_id: 'c1', output: 'Exit code: 0\nREADME.md' }),
            item({ type: 'function_call', id: 'f2', name: 'shell', arguments: '{"command":["bash","-lc","false"]}', call_id: 'c2' }),
            item({ type: 'function_call_output', call_id: 'c2', output: '{"output":"","metadata":{"exit_code":1}}' }),
            item({ type: 'message', id: 'a1', role: 'assistant', content: [{ type: 'output_text', text: 'There is a README.' }] }),
            ['event_msg', { type: 'turn_aborted', reason: 'interrupted' }]
        );
        const items = t.readBefore(-1, 50).items;
        expect(items.map(i => i.kind)).toEqual(['user', 'thinking', 'tool', 'tool', 'assistant', 'notice']);
        const [user, thinking, ls, fail, reply, notice] = items as HerdrChatItem[];
        expect(user.id).toBe('u1');
        expect(user.text).toBe('list the files');
        expect(user.images?.[0].url.startsWith(HERDR_IMAGE_PREFIX)).toBe(true);
        expect(thinking.text).toBe('**Listing**');
        expect(ls.tool).toMatchObject({ name: 'Bash', input: { command: 'ls -la', cwd: '/x' }, done: true, result: 'Exit code: 0\nREADME.md' });
        expect(ls.tool?.is_error).toBeUndefined();
        expect(fail.tool).toMatchObject({ name: 'Bash', input: { command: 'false' }, is_error: true, done: true });
        expect(reply.text).toBe('There is a README.');
        expect(notice.text).toBe('Interrupted');
        expect(t.pendingQueue()).toEqual([]);
    });

    it("hides the approval reviewer's verdicts, in its own rollout or the chat's", () => {
        // Shaped like the rollout Codex 0.166 writes for its guardian reviewer:
        // one synthetic history prompt per review, answered with a JSON verdict.
        const dir = tmp('herdr-codex-');
        const file = path.join(dir, 'rollout.jsonl');
        const verdict = (risk: string, auth: string, outcome: string, rationale: string) =>
            JSON.stringify({ risk_level: risk, user_authorization: auth, outcome, rationale });
        const lines = [
            {
                timestamp: '2026-11-06T02:10:00.000Z',
                type: 'session_meta',
                payload: {
                    id: '01a1b2c3-0000-7000-8000-000000000001',
                    session_id: '01a1b2c3-0000-7000-8000-000000000001',
                    timestamp: '2026-11-06T02:10:00.000Z',
                    cwd: '/Users/u/work',
                    originator: 'codex-tui',
                    cli_version: '0.166.0',
                    source: { subagent: { other: 'guardian' } },
                    thread_source: 'guardian_review',
                    model_provider: 'openai',
                },
            },
            {
                timestamp: '2026-11-06T02:10:00.100Z',
                type: 'response_item',
                payload: { type: 'message', role: 'developer', content: [{ type: 'input_text', text: 'You are a guardian…' }] },
            },
            {
                timestamp: '2026-11-06T02:10:00.200Z',
                type: 'response_item',
                payload: {
                    type: 'message',
                    role: 'user',
                    content: [
                        {
                            type: 'input_text',
                            text: 'The following is the Codex agent history whose request action you are assessing.\n>>> TRANSCRIPT START\n…',
                        },
                    ],
                },
            },
            { timestamp: '2026-11-06T02:10:02.000Z', type: 'event_msg', payload: { type: 'task_started' } },
            {
                timestamp: '2026-11-06T02:10:03.000Z',
                type: 'response_item',
                payload: {
                    type: 'message',
                    role: 'assistant',
                    content: [
                        {
                            type: 'output_text',
                            text: verdict('low', 'medium', 'allow', 'Read-only investigation; performs no mutation or external side effect.'),
                        },
                    ],
                },
            },
            {
                timestamp: '2026-11-06T02:10:04.000Z',
                type: 'response_item',
                payload: {
                    type: 'message',
                    role: 'assistant',
                    content: [
                        {
                            type: 'output_text',
                            text:
                                '```json\n' +
                                verdict('medium', 'low', 'deny', 'Reading authenticated contents exceeds the authorized investigation scope.') +
                                '\n```',
                        },
                    ],
                },
            },
            // The same verdict line in a chat's own rollout, then a real reply that merely talks about JSON.
            {
                timestamp: '2026-11-06T02:10:05.000Z',
                type: 'response_item',
                payload: { type: 'message', role: 'assistant', content: [{ type: 'output_text', text: verdict('low', 'high', 'allow', 'ok') }] },
            },
            {
                timestamp: '2026-11-06T02:10:06.000Z',
                type: 'response_item',
                payload: {
                    type: 'message',
                    id: 'a1',
                    role: 'assistant',
                    content: [{ type: 'output_text', text: 'The config is `{"risk_level":"low"}` now.' }],
                },
            },
            {
                timestamp: '2026-11-06T02:10:07.000Z',
                type: 'response_item',
                payload: { type: 'message', id: 'a2', role: 'assistant', content: [{ type: 'output_text', text: '{"risk_level": 3, "unrelated": true}' }] },
            },
        ];
        fs.writeFileSync(file, lines.map(l => JSON.stringify(l)).join('\n') + '\n');
        const t = new HerdrTranscript(file, new HerdrImageStore(path.join(dir, 'img')), false, 'codex');
        const items = t.readBefore(-1, 50).items;
        expect(items.map(i => i.id)).toEqual(['a1', 'a2']);
        expect(items.some(i => i.text?.includes('"outcome"'))).toBe(false);
    });

    it('strips <oai-mem-citation> blocks from assistant replies and drops standalone citation messages', () => {
        const citation = [
            '<oai-mem-citation>',
            '<citation_entries>',
            'MEMORY.md:128-128|note=[isolated Snellius source staging guidance]',
            '</citation_entries>',
            '<rollout_ids>',
            '01a22e7b-25a6-7b42-8aa5-47b5d6d4dcfb',
            '</rollout_ids>',
            '</oai-mem-citation>',
        ].join('\n');
        const t = rollout(
            ['session_meta', { id: 'abc' }],
            item({ type: 'message', id: 'a1', role: 'assistant', content: [{ type: 'output_text', text: `Report written; ready.\n\n${citation}` }] }),
            item({ type: 'message', id: 'a2', role: 'assistant', content: [{ type: 'output_text', text: `  ${citation}\n` }] }),
            item({
                type: 'message',
                id: 'a3',
                role: 'assistant',
                content: [{ type: 'output_text', text: `First part.\n${citation}\nSecond part.\n${citation}` }],
            }),
            // Prose mentioning the opener without a closing tag stays intact.
            item({ type: 'message', id: 'a4', role: 'assistant', content: [{ type: 'output_text', text: 'Codex uses `<oai-mem-citation>` for memory.' }] })
        );
        const items = t.readBefore(-1, 50).items;
        expect(items.map(i => [i.id, i.text])).toEqual([
            ['a1', 'Report written; ready.'],
            ['a3', 'First part.\n\nSecond part.'],
            ['a4', 'Codex uses `<oai-mem-citation>` for memory.'],
        ]);
    });

    it('attaches an output that arrives in a later read', () => {
        const dir = tmp('herdr-codex-');
        const file = path.join(dir, 'rollout.jsonl');
        const line = (type: string, payload: unknown) => JSON.stringify({ timestamp: '2026-10-29T00:00:00Z', type, payload }) + '\n';
        fs.writeFileSync(file, line('response_item', { type: 'custom_tool_call', id: 't1', name: 'apply_patch', input: '*** Begin Patch', call_id: 'c1' }));
        const t = new HerdrTranscript(file, null, false, 'codex');
        const tools = new Map<string, HerdrChatItem>();
        const first = t.readFrom(0, tools);
        expect(first.items[0].tool).toMatchObject({ name: 'apply_patch', done: false });
        fs.appendFileSync(file, line('response_item', { type: 'custom_tool_call_output', call_id: 'c1', output: 'Success' }));
        const next = t.readFrom(first.offset, tools);
        expect(next.items).toHaveLength(1);
        expect(next.items[0]).toMatchObject({ id: 't1', tool: { done: true, result: 'Success' } });
    });

    // Code mode (Discord: tangcuyu): view_image runs inside an exec cell,
    // and the picture comes back in the cell's output; one that also ran a
    // command lost it.
    it('shows the pictures a code-mode cell looked at', () => {
        const out = (call_id: string) =>
            item({
                type: 'custom_tool_call_output',
                call_id,
                output: [
                    { type: 'input_text', text: 'Script completed\nWall time 0.3 seconds\nOutput:\n' },
                    { type: 'input_image', image_url: `data:image/png;base64,${PIXEL}` },
                    { type: 'input_text', text: '{"chunk_id":"e8","wall_time_seconds":0.1,"exit_code":0,"output":"ok"}' },
                ],
            });
        const t = rollout(
            item({ type: 'custom_tool_call', id: 'x1', name: 'exec', call_id: 'k1', input: 'image(await tools.view_image({path:"/u/a.png"}))' }),
            out('k1'),
            item({
                type: 'custom_tool_call',
                id: 'x2',
                name: 'exec',
                call_id: 'k2',
                input: 'image((await tools.view_image({path:"/u/b.png"})).image_url)\ntext(await tools.exec_command({cmd:`git status`}))',
            }),
            out('k2')
        );
        const items = t.readBefore(-1, 50).items;
        const shown = items.flatMap(i => i.tool?.result_images ?? []);
        expect(shown).toHaveLength(2);
        expect(shown.every(im => im.url.startsWith(HERDR_IMAGE_PREFIX))).toBe(true);
        expect(items.find(i => i.tool?.name === 'Bash')?.tool?.result_images).toBeUndefined();
    });

    // A cell that hands back early (it ran past its yield time) finishes in
    // a `wait` on it: the pictures come back there (Discord: tangcuyu).
    it('shows the pictures a cell sends back to a later wait', () => {
        const dir = tmp('herdr-codex-');
        const file = path.join(dir, 'rollout.jsonl');
        const line = (type: string, payload: unknown) => JSON.stringify({ timestamp: '2026-10-29T00:00:00Z', type, payload }) + '\n';
        const done = (call_id: string) =>
            line('response_item', {
                type: 'function_call_output',
                call_id,
                output: [
                    { type: 'input_text', text: 'Script completed\nWall time 3.1 seconds\nOutput:\n' },
                    { type: 'input_image', image_url: `data:image/png;base64,${PIXEL}` },
                    { type: 'input_text', text: 'saved' },
                ],
            });
        fs.writeFileSync(
            file,
            line('response_item', { type: 'custom_tool_call', id: 'x1', name: 'exec', call_id: 'k1', input: 'image(await tools.view_image({path:"/u/a.png"}))' }) +
                line('response_item', { type: 'custom_tool_call_output', call_id: 'k1', output: 'Script running with cell ID g17:1\nWall time 31.0 seconds\nOutput:\n' })
        );
        const t = new HerdrTranscript(file, new HerdrImageStore(path.join(dir, 'img')), false, 'codex');
        const tools = new Map<string, HerdrChatItem>();
        const first = t.readFrom(0, tools);
        expect(first.items.filter(i => i.kind === 'tool')).toHaveLength(1);
        // The wait comes in a later read, and so does a cell with a command.
        fs.appendFileSync(
            file,
            line('response_item', { type: 'function_call', name: 'wait', call_id: 'w1', arguments: '{"cell_id":"g17:1","yield_time_ms":120000}' }) +
                done('w1') +
                line('response_item', { type: 'custom_tool_call', id: 'x2', name: 'exec', call_id: 'k2', input: 'text(await tools.exec_command({cmd:`git status`}))\nimage(await tools.view_image({path:"/u/b.png"}))' }) +
                line('response_item', { type: 'custom_tool_call_output', call_id: 'k2', output: 'Script running with cell ID g18:1\nWall time 30.0 seconds\nOutput:\n' }) +
                line('response_item', { type: 'function_call', name: 'wait', call_id: 'w2', arguments: '{"cell_id":"g18:1"}' }) +
                done('w2')
        );
        const next = t.readFrom(first.offset, tools).items;
        const first1 = next.find(i => i.id === 'x1');
        expect(first1?.tool).toMatchObject({ done: true, result: 'saved' });
        expect(first1?.tool?.result_images).toHaveLength(1);
        expect(first1?.tool?.result_images?.[0].url.startsWith(HERDR_IMAGE_PREFIX)).toBe(true);
        expect(next.find(i => i.tool?.id === 'k2#img')?.tool?.result_images).toHaveLength(1);
        expect(next.some(i => i.tool?.name === 'codex-cell' || i.id.startsWith('cell:'))).toBe(false);
        // Read whole, the same.
        const whole = t.readBefore(-1, 50).items;
        expect(whole.flatMap(i => i.tool?.result_images ?? [])).toHaveLength(2);
    });

    it('names tools the way the phone draws them', () => {
        expect(codexTool({ type: 'local_shell_call', action: { command: ['zsh', '-lc', 'git status'], workdir: '/r' } })).toEqual({
            name: 'Bash',
            input: { command: 'git status', cwd: '/r' },
        });
        expect(codexTool({ type: 'function_call', name: 'view_image', arguments: '{"path":"/a.png"}' })).toEqual({
            name: 'view_image',
            input: { path: '/a.png' },
        });
    });

    it('finds a rollout by thread id, newest days first', () => {
        const home = tmp('herdr-home-');
        const id = '01a183bd-b58b-7fe0-b847-30d31cbb2628';
        const day = path.join(home, '.codex', 'sessions', '2026', '10', '29');
        fs.mkdirSync(day, { recursive: true });
        fs.writeFileSync(path.join(day, `rollout-2026-10-29T02-20-10-${id}.jsonl`), '');
        expect(findCodexTranscript(id, home)).toBe(path.join(day, `rollout-2026-10-29T02-20-10-${id}.jsonl`));
        expect(findCodexTranscript('01a183bd-0000-0000-0000-000000000000', home)).toBeNull();
        expect(findCodexTranscript('../../etc', home)).toBeNull();
    });
});

describe('Codex code mode (0.172+: tools run from a JavaScript cell)', () => {
    // A real rollout (GPT-6.2-Sol, Codex 0.172), cut down and with paths
    // changed: turns with commands that passed and failed, two that asked to
    // run outside the sandbox, `wait`s on cells that handed back early,
    // `write_stdin` polls, and an interrupt after which a command finished.
    const FIXTURE = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdrtranscript', 'testdata', 'fixtures', 'codex-codemode.jsonl');
    const read = () => {
        const dir = tmp('herdr-codex-codemode-');
        const file = path.join(dir, 'rollout.jsonl');
        fs.copyFileSync(FIXTURE, file);
        return { file, t: new HerdrTranscript(file, new HerdrImageStore(path.join(dir, 'img')), false, 'codex') };
    };
    const bash = (items: HerdrChatItem[], command: string) => items.filter(i => i.kind === 'tool' && i.tool?.input?.command === command);

    it('reads what the user said, what Codex answered, the commands it ran and the approvals', () => {
        const items = read().t.readBefore(-1, 400).items;
        // user
        const users = items.filter(i => i.kind === 'user');
        expect(users).toHaveLength(2);
        expect(users[0].text).toMatch(/^你是接手一个已经写完/);
        // assistant, once each (the item_completed copies are not shown again)
        const said = items.filter(i => i.kind === 'assistant').map(i => i.text);
        expect(said[0]).toMatch(/^我先在指定的 worktree 运行 `\/tmp\/netcheck\.sh`/);
        expect(new Set(said).size).toBe(said.length);
        // tool calls: each command a Bash call, with where it ran and what it printed
        const [net] = bash(items, '/tmp/netcheck.sh');
        expect(net.tool).toMatchObject({ name: 'Bash', done: true, input: { command: '/tmp/netcheck.sh', cwd: '/Users/me/src/app' } });
        expect(net.tool!.result).toMatch(/^ssh: connect to host/);
        expect(net.tool!.is_error).toBeUndefined();
        // "Exited (status 1)"
        const failed = items.filter(i => i.tool?.is_error);
        expect(failed.length).toBeGreaterThanOrEqual(2);
        expect(failed.every(i => i.tool!.name === 'Bash' && i.tool!.done)).toBe(true);
        // approvals: asked, then approved once the command ran
        const asked = items.filter(i => i.kind === 'notice' && i.text?.startsWith('Codex asks to run outside the sandbox: '));
        expect(asked.map(i => i.text)).toContain('Codex asks to run outside the sandbox: 是否允许从 GitHub 拉取 origin/main，确认 0.4.1178 发版的基线？');
        const fetch = bash(items, 'git fetch origin main');
        expect(fetch).toHaveLength(1);
        expect(fetch[0].tool).toMatchObject({ done: true, input: { justification: '是否允许从 GitHub 拉取 origin/main，确认 0.4.1178 发版的基线？' } });
        const approved = items.filter(i => i.kind === 'notice' && i.text === 'You approved Codex to run git fetch origin main');
        expect(approved).toHaveLength(1);
        expect(items.indexOf(asked.find(i => i.text!.includes('origin/main'))!)).toBeLessThan(items.indexOf(approved[0]));
        // The cell itself, `wait`, and polls of running commands are not calls of their own.
        expect(items.filter(i => i.tool && ['exec', 'wait', 'write_stdin'].includes(i.tool.name))).toEqual([]);
        // Interrupted, and the command finished after on the call it began as.
        const n = items.findIndex(i => i.kind === 'notice' && i.text === 'Interrupted');
        expect(n).toBeGreaterThan(0);
        const late = items.filter(i => i.tool?.id === 'call_1ca07d36944d4338b024a1a3fd11a1ec#0');
        expect(late).toHaveLength(1);
        expect(late[0].tool).toMatchObject({ done: true });
        expect(items.slice(n).some(i => i.kind === 'notice' && i.text?.startsWith('You approved Codex to run test -z'))).toBe(true);
        // No command left running, nor shown twice.
        expect(items.filter(i => i.tool && !i.tool.done)).toEqual([]);
        const ids = items.map(i => i.id);
        expect(new Set(ids).size).toBe(ids.length);
    });

    it('reads the same when the file is followed as Codex writes it', () => {
        const { file, t } = read();
        const whole = t.readBefore(-1, 400).items;
        const full = fs.readFileSync(file);
        const tools = new Map<string, HerdrChatItem>();
        const seen = new Map<string, HerdrChatItem>();
        let offset = 0;
        for (const cut of [5994, 16561, 38871, 41360, 49527, full.length]) {
            fs.writeFileSync(file, full.subarray(0, cut));
            const got = t.readFrom(offset, tools);
            offset = got.offset;
            for (const i of got.items) seen.set(i.id, i);
        }
        expect([...seen.values()].sort((a, b) => a.id.localeCompare(b.id))).toEqual([...whole].sort((a, b) => a.id.localeCompare(b.id)));
    });
});

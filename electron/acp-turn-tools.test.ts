/**
 * The first turn of an ACP chat without MCP tools: the agent's own tool call
 * is shown as it ran, not as "Model tried to call unavailable tool" (GitHub
 * #5). Runs the real AI SDK and acp-ai-provider against a fake agent process.
 */
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { streamText, type ToolSet } from 'ai';
import { afterEach, beforeEach, expect, it } from 'vitest';
import { loadAcpSdk } from './acp-sdk';
import { acpOwnTools } from './acp-turn-tools';

const FAKE_AGENT = String.raw`
let buf = '';
const send = m => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\n');
const update = u => send({ method: 'session/update', params: { sessionId: 's', update: u } });
process.stdin.on('data', d => {
    buf += d;
    let i;
    while ((i = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, i);
        buf = buf.slice(i + 1);
        if (!line.trim()) continue;
        const m = JSON.parse(line);
        if (m.id === undefined || !m.method) continue;
        let result = {};
        if (m.method === 'initialize') result = { protocolVersion: 1, agentCapabilities: {}, authMethods: [] };
        if (m.method === 'session/new') result = { sessionId: 's' };
        if (m.method === 'session/prompt') {
            update({ sessionUpdate: 'tool_call', toolCallId: 'c1', title: 'Bash', kind: 'execute', status: 'pending', rawInput: { command: 'ls' } });
            update({ sessionUpdate: 'tool_call_update', toolCallId: 'c1', status: 'completed', content: [{ type: 'content', content: { type: 'text', text: 'a.txt' } }] });
            update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'done' } });
            result = { stopReason: 'end_turn' };
        }
        send({ id: m.id, result });
    }
});
`;

let dir: string;

beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'alma-acp-turn-tools-'));
    writeFileSync(join(dir, 'agent.cjs'), FAKE_AGENT);
});

afterEach(() => {
    rmSync(dir, { recursive: true, force: true });
});

it("shows the agent's own tool call on the first turn", async () => {
    const { createACPProvider, ACP_PROVIDER_AGENT_DYNAMIC_TOOL_NAME } = await loadAcpSdk();
    const tools = (await acpOwnTools(false)) as ToolSet;
    const provider = createACPProvider({ command: process.execPath, args: [join(dir, 'agent.cjs')], session: { cwd: dir, mcpServers: [] } });
    const parts: Array<{ type: string; invalid?: boolean }> = [];
    for await (const part of streamText({ model: provider.languageModel(), prompt: 'list the files', tools }).fullStream) parts.push(part);

    expect(parts.filter(p => p.type === 'tool-error' || p.type === 'error' || p.invalid)).toEqual([]);
    expect(parts.find(p => p.type === 'tool-call')).toMatchObject({ toolCallId: 'c1', toolName: ACP_PROVIDER_AGENT_DYNAMIC_TOOL_NAME });
    expect(parts.find(p => p.type === 'tool-result')).toMatchObject({ toolCallId: 'c1' });
});

it('leaves the tool to Go for a turn Go runs', async () => {
    expect(await acpOwnTools(true)).toBeUndefined();
});

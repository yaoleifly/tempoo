import { loadAcpSdk } from './acp-sdk';

/**
 * The tool set of an ACP turn without MCP tools: only the dynamic tool the
 * agent's own calls arrive as, which the AI SDK refuses unless it is in the
 * set. It cannot come from the thread's session: a first turn's is only
 * opened once the tools are chosen (GitHub #5). Go's runner adds the tool to
 * the turns it runs, so those load no ACP SDK here.
 */
export async function acpOwnTools(goRunsAgent: boolean) {
    return goRunsAgent ? undefined : (await loadAcpSdk()).acpTools({});
}

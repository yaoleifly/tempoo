import { generateText } from 'ai';
import { getEffectiveToolModel } from './tool-model';
import { parseModelString } from './model-utils';
import { getAIModelByProviderId } from './ai-model';
import { chromeRelayManager } from './tools/chromeRelayManager';
import { ANALYSIS_INPUT_MAX_CHARS, excerptText } from './analysis-input';
import { goToolAnalysisOn, runToolAnalysisInGo } from './go-tool-analysis';

// Check if running on macOS
const isMacOS = process.platform === 'darwin';

// Tool definitions for analysis prompt
// NOTE: Only core built-in tools remain here. Migrated tools (WebFetch, WebSearch,
// TodoWrite, NotebookEdit, EnterPlanMode, ExitPlanMode, Recall, OperateMemory,
// thread tools, SendVoice, SetReaction) are now bundled skills invoked via Skill tool.
const TOOL_DESCRIPTIONS = {
    // Workspace & Files Tools
    Glob: 'Find files matching glob patterns - useful when user mentions file patterns or asks to find files',
    Grep: 'Search file contents with ripgrep - useful when user asks to search for text in files',
    Read: 'Read file contents - useful when user mentions specific files or asks about file content',
    Edit: 'Modify files using structured patches - useful when user asks to modify or edit code/files',
    Write: 'Create or overwrite files - useful when user asks to create new files',
    PresentationCreate: 'Create a durable editable PowerPoint presentation project with explicit story and design contracts',
    PresentationUpsertSlide: 'Add or replace one validated slide and atomically checkpoint the editable PPTX file',
    PresentationValidate: 'Validate a PowerPoint presentation for layout, overflow, collision, chart, table, and design-contract problems',
    PresentationRender: 'Render the actual PowerPoint file to slide images for authoritative visual review',
    PresentationReview: 'Render the current PowerPoint revision and run strict structured visual QA with the configured vision model',
    PresentationInspectTemplate: 'Inspect a PowerPoint template for slide dimensions, theme colors, fonts, and layouts',
    PresentationListDesigns: 'Find presentation design contracts by topic, audience, and visual tone',

    // Shell & Processes Tools
    Bash: isMacOS
        ? 'Run shell commands - useful when user asks to run commands, scripts, or system operations. On macOS, can also use osascript to interact with system features like emails, notifications, and controlling apps. For reminders, use alma cron CLI (the Reminders app only when the user names it). For calendar events, use alma calendar CLI'
        : 'Run shell commands - useful when user asks to run commands, scripts, or system operations',
    BashOutput: 'Get output from running shell commands - useful for checking command results',
    KillShell: 'Terminate running shell commands - useful when user wants to stop a process',

    // Planning & Delegation Tools
    Task: 'Launch specialized sub-agents for complex tasks. Use for: (1) exploring codebases - finding files by patterns, searching code for keywords, answering questions about codebase structure; (2) researching complex questions requiring multiple search/read operations; (3) planning implementation strategies; (4) answering questions about Alma itself - how to use features, configure settings, etc. Available agents: general-purpose (multi-step research), Explore (fast codebase exploration), Plan (architecture design), alma-guide (Alma documentation and usage help). Do NOT use for simple file reads or specific class lookups - use Read/Glob directly instead.',
    TaskOutput: 'Get output from a running or completed Task - MUST be included whenever Task is selected, as it is required to retrieve task results',
    Skill: 'Invoke saved skills or workflows - the primary way to access extended capabilities like web search, memory, voice, reactions, notebooks, todos, and more',
    SlashCommand: 'Execute custom slash commands - useful when user types slash commands',

    // Browser Interaction Tools (the sidebar browser the user watches) — the
    // default for opening and operating any web page. Chrome Relay is the
    // fallback, for what needs the user's own sign-ins.
    BrowserOpen:
        "Open a web page in Alma's sidebar browser, where the user watches the agent work. The DEFAULT for opening or operating any web page, whether or not Chrome Relay is connected",
    BrowserClick: 'Click an element in the built-in browser by CSS selector',
    BrowserType: 'Type text into input fields in the built-in browser',
    BrowserScreenshot: 'Take a screenshot of the built-in browser window',
    BrowserRead: 'Read built-in browser page content as markdown text',
    BrowserReadDom: 'Read all interactive DOM elements in the built-in browser',
    BrowserBack: 'Go back to the previous page in built-in browser history',
    BrowserForward: 'Go forward to the next page in built-in browser history',
    BrowserReload: 'Reload the current built-in browser page',
    BrowserEval: 'Execute JavaScript in the built-in browser page context',
    BrowserClose: 'Close the built-in browser window when done browsing',

    // Chrome Relay Tools (control user's real Chrome browser with sessions/cookies intact).
    // They work in tabs of their own there, behind the user's; the sidebar browser comes first.
    ChromeRelayListTabs:
        "List all open tabs in the user's real Chrome browser - use when the task is about tabs the user already has open in Chrome, the user explicitly asks for their Chrome, or the sidebar browser cannot do the job (e.g. a login it does not have)",
    ChromeRelayNavigate: "Navigate a tab in the user's Chrome browser to a URL (fallback only - opening pages belongs in the sidebar browser via BrowserOpen)",
    ChromeRelayClick: 'Click an element in a Chrome browser tab by CSS selector',
    ChromeRelayType: 'Type text into input fields in a Chrome browser tab',
    ChromeRelayScreenshot:
        'Take a visual screenshot of a Chrome browser tab. Only use when you need to see the visual layout, images, or UI appearance. For reading text content, prefer ChromeRelayRead instead',
    ChromeRelayRead:
        'Read and extract text content from a Chrome browser tab as clean markdown. This is the preferred tool when the user wants to read, summarize, or understand page content',
    ChromeRelayReadDom: 'Read interactive DOM elements in a Chrome browser tab',
    ChromeRelayEval: 'Execute JavaScript in a Chrome browser tab context',
    ChromeRelayScroll: 'Scroll a Chrome browser tab up or down',
    ChromeRelayBack: 'Go back in a Chrome browser tab history',
    ChromeRelayForward: 'Go forward in a Chrome browser tab history',
    ChromeRelayUpload: 'Upload a file to a file input element in a Chrome tab (for attaching images to tweets, etc.)',
    ChromeRelayCloseTab: "Close a tab in the user's Chrome browser",

    // Tool Discovery
    ToolSearch:
        'Search and discover available tools by name or description - useful when user asks what tools are available, wants to find specific MCP tools, or needs to explore tool capabilities',
} as const;

export type AnalyzableToolKey = keyof typeof TOOL_DESCRIPTIONS;

export const ALL_ANALYZABLE_TOOL_KEYS = Object.keys(TOOL_DESCRIPTIONS) as AnalyzableToolKey[];

export interface ToolAnalysisUsage {
    promptTokens: number;
    completionTokens: number;
    totalTokens: number;
}

export interface ToolAnalysisResult {
    tools: AnalyzableToolKey[];
    mcpTools: string[]; // MCP tool IDs in format serverName__toolName
    reasoning?: string;
    usage?: ToolAnalysisUsage;
    /**
     * Set when the model never produced a usable answer (request failed,
     * response unparsable). Lets callers tell "the model picked nothing"
     * apart from "we never got to ask" — the test endpoint shows this
     * instead of blaming the model's capability.
     */
    error?: string;
}

export interface MCPToolInfo {
    id: string; // serverName__toolName
    name: string;
    description: string;
    serverName: string;
}

export interface ContextMessage {
    role: 'user' | 'assistant';
    text: string;
}

export interface ToolAnalysisProgress {
    stage: 'analyzing' | 'selecting' | 'ready';
    message: string;
    selectedTools?: string[]; // Built-in tool keys + MCP tool IDs (serverName__toolName)
}

interface ParsedToolAnalysisPayload {
    tools: string[];
    reasoning?: string;
}

const BUILT_IN_TOOL_NAME_BY_LOWERCASE = new Map<string, AnalyzableToolKey>(ALL_ANALYZABLE_TOOL_KEYS.map(tool => [tool.toLowerCase(), tool]));

/**
 * Extract complete JSON objects without using a greedy regular expression.
 * Providers sometimes prepend prose or wrap the object in a markdown fence.
 */
function extractJsonObjects(text: string): string[] {
    const objects: string[] = [];
    let start = -1;
    let depth = 0;
    let inString = false;
    let escaped = false;

    for (let index = 0; index < text.length; index += 1) {
        const char = text[index];
        if (inString) {
            if (escaped) escaped = false;
            else if (char === '\\') escaped = true;
            else if (char === '"') inString = false;
            continue;
        }
        if (char === '"') {
            inString = true;
            continue;
        }
        if (char === '{') {
            if (depth === 0) start = index;
            depth += 1;
        } else if (char === '}' && depth > 0) {
            depth -= 1;
            if (depth === 0 && start >= 0) {
                objects.push(text.slice(start, index + 1));
                start = -1;
            }
        }
    }
    return objects;
}

export function parseToolAnalysisPayload(textCandidates: Array<string | undefined>): ParsedToolAnalysisPayload | null {
    for (const raw of textCandidates) {
        const text = raw?.trim();
        if (!text) continue;
        const candidates = [text, ...extractJsonObjects(text)].reverse();
        for (const candidate of candidates) {
            try {
                const parsed = JSON.parse(candidate) as { tools?: unknown; reasoning?: unknown };
                if (!Array.isArray(parsed.tools)) continue;
                return {
                    tools: parsed.tools.filter((tool): tool is string => typeof tool === 'string'),
                    reasoning: typeof parsed.reasoning === 'string' ? parsed.reasoning : undefined,
                };
            } catch {
                // Try the next complete object/candidate.
            }
        }
    }
    return null;
}

function getToolAnalysisTextCandidates(result: {
    text?: string;
    reasoningText?: string;
    content?: Array<{ type?: string; text?: string }>;
}): Array<string | undefined> {
    const contentText = result.content
        ?.filter(part => (part.type === 'text' || part.type === 'reasoning') && typeof part.text === 'string')
        .map(part => part.text)
        .join('\n');
    // Normal text is authoritative. Reasoning/content are compatibility
    // fallbacks for providers that surface the visible JSON outside `text`.
    return [result.text, contentText, result.reasoningText];
}

// macOS-specific guidelines and examples for osascript via Bash
const MACOS_OSASCRIPT_GUIDELINES = isMacOS
    ? `
8. For macOS system interactions (emails, notifications, controlling apps, system settings), include Bash to run osascript commands. For reminders, use alma cron CLI via Bash (the Reminders app only when the user names it). For calendar events, use alma calendar CLI via Bash`
    : '';

const MACOS_OSASCRIPT_EXAMPLES = isMacOS
    ? `
- User asks "Create a reminder for tomorrow at 9am": {"tools": ["Bash"], "reasoning": "Creating a reminder uses alma cron CLI via Bash"}
- User asks "Check my unread emails": {"tools": ["Bash"], "reasoning": "Accessing Mail.app on macOS requires osascript via Bash"}
- User asks "Send an email to John": {"tools": ["Bash"], "reasoning": "Sending emails via Mail.app on macOS requires osascript via Bash"}
- User asks "Add a meeting to my calendar next Monday": {"tools": ["Bash"], "reasoning": "Creating calendar events uses alma calendar CLI via Bash"}
- User asks "Show me a notification": {"tools": ["Bash"], "reasoning": "System notifications on macOS require osascript via Bash"}
- User asks "Open Finder and go to Downloads": {"tools": ["Bash"], "reasoning": "Controlling Finder on macOS requires osascript via Bash"}
- User asks "What's my battery level?": {"tools": ["Bash"], "reasoning": "Getting system info on macOS requires osascript via Bash"}
- User asks "Set the volume to 50%": {"tools": ["Bash"], "reasoning": "Controlling system volume on macOS requires osascript via Bash"}
- User asks "Pause my music": {"tools": ["Bash"], "reasoning": "Controlling Music.app on macOS requires osascript via Bash"}
- User asks "What should I do today?" or "What's on my schedule?": {"tools": ["Bash"], "reasoning": "Checking calendar events uses alma calendar CLI via Bash"}
- User asks "Do I have any tasks?" or "What do I need to do?": {"tools": ["Bash"], "reasoning": "Querying to-do items uses alma CLI via Bash"}
- User asks "What meetings do I have this week?": {"tools": ["Bash"], "reasoning": "Querying calendar events uses alma calendar CLI via Bash"}
- User asks "Am I free tomorrow afternoon?": {"tools": ["Bash"], "reasoning": "Checking calendar availability uses alma calendar CLI via Bash"}`
    : '';

function buildToolAnalysisPrompt(mcpTools?: MCPToolInfo[]): string {
    const chromeRelayConnected = chromeRelayManager.isConnected();

    const toolDescriptions = Object.entries(TOOL_DESCRIPTIONS)
        .map(([name, desc]) => `- ${name}: ${desc}`)
        .join('\n');

    // Add MCP tools section if available
    let mcpToolsSection = '';
    if (mcpTools && mcpTools.length > 0) {
        const mcpDescriptions = mcpTools.map(tool => `- ${tool.id}: [MCP:${tool.serverName}] ${tool.description || tool.name}`).join('\n');
        mcpToolsSection = `

MCP (Model Context Protocol) Tools - External tools from connected servers:
${mcpDescriptions}`;
    }

    return `You are a tool selection assistant. Your task is to analyze the user's message and determine which tools would be helpful for the AI assistant to complete the user's request.

Available built-in tools:
${toolDescriptions}${mcpToolsSection}

Based on the user's message, select the tools that are most likely to be needed. Return your response as a JSON object with:
- "tools": an array of tool names that should be enabled (can include both built-in tools and MCP tool IDs)
- "reasoning": a brief explanation of why these tools were selected (optional)

Guidelines:
1. Only select tools that are clearly relevant to the user's request
2. For simple chat/questions that don't require external actions, return an empty array
3. For code-related tasks, include Read, Edit, Write, Grep, Glob as appropriate
4. IMPORTANT: For ANY web/internet-related tasks (research, current information, URLs, etc.), you MUST include BOTH WebSearch AND WebFetch together - never just one of them
5. For command execution, include Bash
6. IMPORTANT: Always include TodoWrite for: (a) tasks requiring 3+ steps, (b) bug fixes or feature implementations, (c) user requests with multiple items like "fix these issues: 1. ..., 2. ...", (d) refactoring or changes across multiple files, (e) any task involving build/test/fix cycles
7. Be conservative - only include tools that are likely needed
8. For questions about past conversations, user preferences, or stored knowledge, include Recall
9. For explicit requests to remember, forget, or update stored information, include OperateMemory
10. For MCP tools, use the full tool ID (e.g., "serverName__toolName") when selecting them
11. IMPORTANT: When selecting Task, you MUST also include TaskOutput - they always go together
12. For questions about how to use Alma itself (features, settings, configuration), include Task (with alma-guide subagent) and TaskOutput
13. For interactive web tasks and any request to open a page in a browser (filling forms, logging in, clicking buttons, navigating multi-page flows), use the Browser tools: they drive Alma's sidebar browser, where the user watches without leaving Alma. Also select the Browser tools (at least BrowserOpen) whenever the task builds or changes something the user can only review in a browser - a web app on a dev server, an HTML page, a static/docs site, a Storybook, a chart - so the agent can open the result for the user to review (with the sidebar closed it floats as a picture-in-picture the user taps to expand). ChromeRelay tools work in the user's own Chrome, signed in as they are, in tabs of their own behind the user's; select them only for tabs the user already has open in Chrome, an explicit request to use their Chrome, or as a fallback next to the Browser tools when the task likely needs a login the sidebar browser may lack. Do NOT use Browser/ChromeRelay tools for simple web content reading (use WebFetch) or web search (use WebSearch)${MACOS_OSASCRIPT_GUIDELINES}

IMPORTANT - Pasted and attached content: the user message you see may be an excerpt. Long pasted text and text attachments are shortened (marked "[… N characters omitted …]" or "[Attached text …]"), and other attachments appear as "[Attached …]" notes. The assistant receives ALL of that content in full. Never conclude that content the user refers to (text to translate, summarize, proofread, explain) is missing because you only see part of it - judge the tools by the request. Translating, summarizing, rewriting or explaining text that is already in the message needs no tools.

IMPORTANT - Chrome Relay Status: ${chromeRelayConnected ? "CONNECTED - Chrome Relay can reach the user's real Chrome, but it is still the fallback. Browser tools (the sidebar browser) come first for every browsing task. Add ChromeRelay tools only when the request is about the user's existing Chrome tabs, the user asks for their Chrome, or the task needs a login the sidebar browser probably lacks - and then select them alongside the Browser tools so the agent can try the sidebar first." : 'NOT CONNECTED - Chrome Relay is not connected. Use built-in Browser tools (BrowserOpen, BrowserClick, etc.) for interactive web tasks.'}

Example responses:
- User asks "What is the weather today?": {"tools": ["WebSearch", "WebFetch"], "reasoning": "Web tools needed for current information - both WebSearch and WebFetch are required for web tasks"}
- User asks "Read my package.json": {"tools": ["Read"], "reasoning": "File reading required"}
- User asks "Hello, how are you?": {"tools": [], "reasoning": "Simple conversation, no tools needed"}
- User asks "Fix the bug in src/app.ts": {"tools": ["Read", "Edit", "Grep", "TodoWrite"], "reasoning": "Bug fix requires reading, editing code, and tracking progress with TodoWrite"}
- User asks "Summarize this article: https://example.com": {"tools": ["WebSearch", "WebFetch"], "reasoning": "URL provided - both WebSearch and WebFetch are required for web tasks"}
- User asks "What did we discuss about the API design?": {"tools": ["Recall"], "reasoning": "User asking about past conversations requires memory retrieval"}
- User asks "Do you remember my preferences for code style?": {"tools": ["Recall"], "reasoning": "User asking about stored preferences requires memory retrieval"}
- User asks "What was the solution we came up with last time?": {"tools": ["Recall"], "reasoning": "User referencing past discussions requires memory retrieval"}
- User asks "Remember that I prefer TypeScript over JavaScript": {"tools": ["OperateMemory"], "reasoning": "User explicitly asking to store a preference"}
- User asks "Forget my email address": {"tools": ["OperateMemory"], "reasoning": "User explicitly asking to delete stored information"}
- User asks "I no longer work at Google, update that": {"tools": ["OperateMemory"], "reasoning": "User asking to correct/update stored information"}
- User asks "Add dark mode support to the app": {"tools": ["Read", "Edit", "Write", "Grep", "Glob", "TodoWrite"], "reasoning": "Feature implementation requires multiple steps - TodoWrite tracks progress"}
- User asks "Run the tests and fix any failures": {"tools": ["Bash", "Read", "Edit", "TodoWrite"], "reasoning": "Test-fix cycle is multi-step - TodoWrite tracks each fix"}
- User asks "Refactor the authentication module": {"tools": ["Read", "Edit", "Grep", "Glob", "TodoWrite"], "reasoning": "Refactoring involves multiple files and steps - TodoWrite tracks progress"}
- User asks "Fix these issues: 1. typo in readme, 2. broken link, 3. update version": {"tools": ["Read", "Edit", "TodoWrite"], "reasoning": "Multiple items to fix - TodoWrite tracks each task"}
- User asks "What is the codebase structure?": {"tools": ["Task", "TaskOutput"], "reasoning": "Exploring codebase structure requires Task agent with Explore subagent"}
- User asks "Where are errors from the client handled?": {"tools": ["Task", "TaskOutput"], "reasoning": "Finding error handling across codebase requires Task agent to search multiple locations"}
- User asks "How does the authentication system work?": {"tools": ["Task", "TaskOutput"], "reasoning": "Understanding system architecture requires Task agent to explore and analyze codebase"}
- User asks "Find all API endpoints in the project": {"tools": ["Task", "TaskOutput"], "reasoning": "Searching for patterns across codebase requires Task agent with Explore subagent"}
- User asks "How do I configure memory in Alma?": {"tools": ["Task", "TaskOutput"], "reasoning": "Questions about Alma usage require Task agent with alma-guide subagent"}
- User asks "What features does Alma have?": {"tools": ["Task", "TaskOutput"], "reasoning": "Questions about Alma features require Task agent with alma-guide subagent"}
- User asks "How to set up a custom provider in Alma?": {"tools": ["Task", "TaskOutput"], "reasoning": "Questions about Alma configuration require Task agent with alma-guide subagent"}
- User asks "What keyboard shortcuts are available?": {"tools": ["Task", "TaskOutput"], "reasoning": "Questions about Alma shortcuts require Task agent with alma-guide subagent"}${
        chromeRelayConnected
            ? `
- User asks "Log into my Jira and create a ticket": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose", "ChromeRelayListTabs", "ChromeRelayNavigate", "ChromeRelayClick", "ChromeRelayType", "ChromeRelayScreenshot", "ChromeRelayRead", "ChromeRelayReadDom", "ChromeRelayEval", "ChromeRelayScroll", "ChromeRelayBack", "ChromeRelayForward"], "reasoning": "Try the sidebar browser first; Chrome Relay is the fallback if the sidebar browser lacks the Jira login"}
- User asks "Fill out the registration form on example.com": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Form interaction happens in the sidebar browser, where the user can watch; no need to take over their Chrome"}
- User asks "Open google.com and search for something": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Opening a page belongs in the sidebar browser even though Chrome Relay is connected"}
- User asks "Help me navigate this website": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Website navigation uses the sidebar browser"}
- User asks "Use my Chrome to open example.com": {"tools": ["ChromeRelayListTabs", "ChromeRelayNavigate", "ChromeRelayClick", "ChromeRelayType", "ChromeRelayScreenshot", "ChromeRelayRead", "ChromeRelayReadDom", "ChromeRelayEval", "ChromeRelayScroll", "ChromeRelayBack", "ChromeRelayForward"], "reasoning": "The user explicitly asked for their own Chrome"}
- User asks "Read the content of my browser tab": {"tools": ["ChromeRelayListTabs", "ChromeRelayRead"], "reasoning": "The user means a tab already open in their Chrome - only Chrome Relay can read it"}
- User asks "What's on my current browser page?": {"tools": ["ChromeRelayListTabs", "ChromeRelayRead"], "reasoning": "The user means a tab already open in their Chrome - reading it prefers ChromeRelayRead over screenshot"}`
            : `
- User asks "Log into my Jira and create a ticket": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Interactive web form filling requires browser tools"}
- User asks "Fill out the registration form on example.com": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Form interaction requires browser tools"}
- User asks "Open google.com and search for something": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Interactive browsing with visual interaction requires browser tools"}
- User asks "Help me navigate this website": {"tools": ["BrowserOpen", "BrowserClick", "BrowserType", "BrowserScreenshot", "BrowserRead", "BrowserReadDom", "BrowserBack", "BrowserForward", "BrowserReload", "BrowserEval", "BrowserClose"], "reasoning": "Website navigation and interaction requires browser tools"}`
    }${MACOS_OSASCRIPT_EXAMPLES}`;
}

/** Upper bound on the user message the tool model is shown (see excerptText). */
export const TOOL_ANALYSIS_MESSAGE_MAX_CHARS = ANALYSIS_INPUT_MAX_CHARS;

/**
 * The user prompt for the tool-selection request. The message is bounded here
 * too (callers normally pass buildAnalysisInputText output already), so no
 * caller can ship a giant paste to the small tool model.
 */
export function buildToolAnalysisUserPrompt(userMessage: string, contextMessages?: ContextMessage[]): string {
    const message = excerptText(userMessage, TOOL_ANALYSIS_MESSAGE_MAX_CHARS);
    if (contextMessages && contextMessages.length > 0) {
        const contextStr = contextMessages.map(m => `${m.role}: ${m.text}`).join('\n\n');
        return `Previous conversation context:
${contextStr}

Current user message: "${message}"

Analyze the current user message (considering the conversation context) and return the appropriate tools as JSON.`;
    }
    return `User message: "${message}"

Analyze this message and return the appropriate tools as JSON.`;
}

export interface AnalyzeToolsOptions {
    userMessage: string;
    onProgress?: (progress: ToolAnalysisProgress) => void;
    contextMessages?: ContextMessage[];
    mcpTools?: MCPToolInfo[];
    modelOverride?: string; // Optional model override in format "providerId:modelId"
}

export async function analyzeToolsForMessage(
    userMessage: string,
    onProgress?: (progress: ToolAnalysisProgress) => void,
    contextMessages?: ContextMessage[],
    mcpTools?: MCPToolInfo[],
    modelOverride?: string
): Promise<ToolAnalysisResult> {
    // Get the tool model (use override if provided)
    let toolModelString: string | undefined;
    if (modelOverride) {
        toolModelString = modelOverride;
    } else {
        const toolModelResult = await getEffectiveToolModel();
        toolModelString = toolModelResult.model ?? undefined;
    }

    if (!toolModelString) {
        console.warn('No tool model configured, returning empty tools');
        return { tools: [], mcpTools: [], reasoning: 'No tool model configured' };
    }

    const parsedModel = parseModelString(toolModelString);
    if (!parsedModel) {
        console.warn('Invalid tool model format:', toolModelString);
        return { tools: [], mcpTools: [], reasoning: 'Invalid tool model format' };
    }

    const { providerId, modelId } = parsedModel;

    // go-bridge(tool-analysis): Go builds the model and asks it; a plugin
    // provider, or a request Go does not send, comes back here.
    if (goToolAnalysisOn() && !providerId.startsWith('plugin:')) {
        try {
            const viaGo = await runToolAnalysisInGo(
                {
                    message: userMessage,
                    context: contextMessages ?? [],
                    mcpTools: mcpTools ?? [],
                    model: toolModelString,
                    relayConnected: chromeRelayManager.isConnected(),
                },
                onProgress
            );
            if (viaGo) return viaGo;
        } catch (error) {
            console.warn('[GoToolAnalysis] bridge failed, analyzing here:', error);
        }
    }

    // Get AI model (handles both database and plugin providers)
    const aiModel = await getAIModelByProviderId(providerId, modelId, { minimalReasoning: true });
    if (!aiModel) {
        console.warn('Tool model provider not found, disabled, or not authenticated');
        return { tools: [], mcpTools: [], reasoning: 'Tool model provider not available' };
    }

    // Report analyzing stage
    onProgress?.({
        stage: 'analyzing',
        message: 'Analyzing your request...',
    });

    // Build MCP tool ID set for validation
    const mcpToolIdSet = new Set(mcpTools?.map(t => t.id) || []);

    try {
        // Build dynamic system prompt with MCP tools
        const systemPrompt = buildToolAnalysisPrompt(mcpTools);

        const prompt = buildToolAnalysisUserPrompt(userMessage, contextMessages);

        const result = await generateText({
            model: aiModel,
            instructions: systemPrompt,
            prompt,
            // A stalled tool-model endpoint must not hold the turn hostage.
            abortSignal: AbortSignal.timeout(25_000),
        });

        // Report selecting stage
        onProgress?.({
            stage: 'selecting',
            message: 'Selecting tools...',
        });

        const responseCandidates = getToolAnalysisTextCandidates(result);
        const parsed = parseToolAnalysisPayload(responseCandidates);
        if (!parsed) {
            const raw = responseCandidates.filter(Boolean).join('\n');
            console.warn('Failed to parse tool analysis response:', raw);
            return {
                tools: [],
                mcpTools: [],
                reasoning: 'Failed to parse response',
                error: `Could not parse the model response as tool-selection JSON${raw ? `: ${raw.slice(0, 300)}` : ' (empty response)'}`,
            };
        }

        // Validate and filter tools - separate built-in from MCP tools
        const allTools = parsed.tools.map(tool => tool.trim()).filter(Boolean);
        const validBuiltInTools = Array.from(
            new Set(allTools.map(tool => BUILT_IN_TOOL_NAME_BY_LOWERCASE.get(tool.toLowerCase())).filter((tool): tool is AnalyzableToolKey => !!tool))
        );
        const validMcpTools = Array.from(new Set(allTools.filter(tool => mcpToolIdSet.has(tool))));

        // Ensure BashOutput always has Bash (BashOutput needs Bash to start background commands)
        const hasBashOutput = validBuiltInTools.includes('BashOutput');
        const hasBash = validBuiltInTools.includes('Bash');
        if (hasBashOutput && !hasBash) {
            validBuiltInTools.push('Bash');
        }

        // Ensure Task always has TaskOutput (TaskOutput is required to retrieve task results)
        const hasTask = validBuiltInTools.includes('Task');
        const hasTaskOutput = validBuiltInTools.includes('TaskOutput');
        if (hasTask && !hasTaskOutput) {
            validBuiltInTools.push('TaskOutput');
        }

        // When Chrome Relay is connected and Browser tools were selected,
        // also include corresponding ChromeRelay tools as a safety net
        if (chromeRelayManager.isConnected()) {
            const hasBrowserTools = validBuiltInTools.some(t => t.startsWith('Browser'));
            if (hasBrowserTools) {
                const chromeRelayTools: AnalyzableToolKey[] = [
                    'ChromeRelayListTabs',
                    'ChromeRelayNavigate',
                    'ChromeRelayClick',
                    'ChromeRelayType',
                    'ChromeRelayScreenshot',
                    'ChromeRelayRead',
                    'ChromeRelayReadDom',
                    'ChromeRelayEval',
                    'ChromeRelayScroll',
                    'ChromeRelayBack',
                    'ChromeRelayForward',
                    'ChromeRelayCloseTab',
                ];
                for (const tool of chromeRelayTools) {
                    if (!validBuiltInTools.includes(tool)) {
                        validBuiltInTools.push(tool);
                    }
                }
            }
        }

        const totalToolCount = validBuiltInTools.length + validMcpTools.length;

        // Report ready stage with selected tools (both built-in and MCP)
        onProgress?.({
            stage: 'ready',
            message: totalToolCount > 0 ? `Selected ${totalToolCount} tool${totalToolCount > 1 ? 's' : ''}` : 'No tools needed',
            selectedTools: [...validBuiltInTools, ...validMcpTools],
        });

        // Extract usage information
        const usage: ToolAnalysisUsage | undefined = result.usage
            ? {
                  promptTokens: result.usage.inputTokens ?? 0,
                  completionTokens: result.usage.outputTokens ?? 0,
                  totalTokens: (result.usage.inputTokens ?? 0) + (result.usage.outputTokens ?? 0),
              }
            : undefined;

        return {
            tools: validBuiltInTools,
            mcpTools: validMcpTools,
            reasoning: parsed.reasoning,
            usage,
        };
    } catch (error) {
        console.error('Tool analysis failed:', error);
        const message = error instanceof Error ? error.message : String(error);
        return { tools: [], mcpTools: [], reasoning: 'Analysis failed', error: `Tool model request failed: ${message}` };
    }
}

/** What a turn gets when auto-selection could not ask the tool model. */
export const AUTO_TOOL_FALLBACK: AnalyzableToolKey[] = ['Read', 'Edit', 'Write', 'Bash', 'BashOutput', 'KillShell', 'Task', 'TaskOutput', 'Skill'];

const ANALYSIS_NEVER_ASKED = new Set(['No tool model configured', 'Invalid tool model format', 'Tool model provider not available', 'Analysis failed', 'Failed to parse response']);

/**
 * The picks a turn uses. When the analysis never got an answer (no tool
 * model, a failed or timed-out request, an unparsable reply) the turn
 * would otherwise run with no tools and tell the user it lacks permission;
 * it gets the everyday tools instead. "The model picked nothing" stays empty.
 */
export function toolPicksOrFallback(result: ToolAnalysisResult | null): ToolAnalysisResult {
    if (result && !result.error && !(result.reasoning && ANALYSIS_NEVER_ASKED.has(result.reasoning))) return result;
    return { tools: [...AUTO_TOOL_FALLBACK], mcpTools: result?.mcpTools ?? [], reasoning: result?.reasoning ?? 'Analysis unavailable', error: result?.error };
}

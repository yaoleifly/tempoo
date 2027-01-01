# Tool Use

Tools let the AI act: read and edit files, run commands, search the web, drive a browser. Alma keeps a small set of built-in tools. Everything else (todo lists, plan mode, notebooks, memory, scheduling, image generation, and more) is a [skill](/features/skills), which the AI loads through the **Skill** tool when it needs it.

## Built-in Tools

| Group | Tools |
|-------|-------|
| Files | **Read**, **Write**, **Edit**, **Glob**, **Grep** |
| Shell | **Bash**, **BashOutput** (output of a background command), **KillShell** |
| Web | **WebSearch**, **WebFetch** |
| Agents | **Task** / **TaskOutput** (sub-agents), **Skill**, **SlashCommand**, **ToolSearch**, **AskUserQuestion**, **AttemptCompletion** |
| Charts & widgets | **pieChart**, **barChart**, **widgetRenderer**, **widgetReadme** |
| Browser | **BrowserOpen**, **BrowserClick**, **BrowserType**, **BrowserScreenshot**, **BrowserRead**, **BrowserReadDom**, **BrowserEval**, **BrowserBack**, **BrowserForward**, **BrowserReload**, **BrowserClose** |
| Your browser | **ChromeRelayListTabs**, **ChromeRelayNavigate**, **ChromeRelayClick**, **ChromeRelayType**, **ChromeRelayScreenshot**, **ChromeRelayRead**, **ChromeRelayReadDom**, **ChromeRelayEval**, **ChromeRelayScroll**, **ChromeRelayBack**, **ChromeRelayForward**, **ChromeRelayUpload** |
| Presentations | **PresentationCreate**, **PresentationUpsertSlide**, **PresentationRender**, **PresentationReview** and their helpers |

The Browser tools drive a visible browser window that Alma opens. The ChromeRelay tools use your own browser, with your existing sign-ins and in a tab group of their own, through the [browser extension](/features/chrome-relay). Their actions return a receipt (the element they matched, any navigation, new tabs) instead of a bare success flag.

**ToolSearch** lets the AI find and turn on a tool it wasn't given at the start of the reply.

Tools from [MCP servers](/features/mcp) appear as `serverName__toolName`.

## Choosing Tools

Click **Tools** in the message input:

- **Auto**: Alma picks the tools for each message. This is the default.
- Or tick the tools you want, by group (Web & research, Project & files, Shell & processes, Planning & delegation), or use **Select all** and **Clear all**.

New chats start from **Settings** → **Chat** → **Default Tool Selection**: Auto, All Tools (every built-in tool plus your enabled MCP servers) or No Tools. The iOS and Android apps have no tool picker; they use the chat's saved selection, else that default.

### How Auto works

1. Before the reply starts, the [Tool Model](/settings/general#tool-model) reads your message and picks tools. Skills and memories are looked up at the same time.
2. The reply waits **at most 2 seconds** for the picks.
3. If they're late, the reply starts without them, with the everyday tools (**Read**, **Edit**, **Write**, **Bash**, **Task**, **Skill** and their helpers) and the tools the chat already had. **ToolSearch** turns on anything else the AI needs. The late picks are dropped.

The AI always has **ToolSearch**, **AskUserQuestion**, and the chart and widget tools in Auto. With a hand-picked list it gets only what you picked, plus the chart and widget tools and **AskUserQuestion**.

::: tip
If replies start late in Auto, open **Settings** → **General** → **Tool Model** and click **Test Model**. A tool model slower than 2 seconds costs you the full 2 seconds on every message.
:::

## Permissions

Only shell commands ask first. Reading, searching, and editing files run without a prompt.

Before a **Bash** command runs:

- Plain read-only commands run right away.
- Commands that match a danger rule (deleting, overwriting, changing the repository, installing software) ask.
- Anything else goes to the Tool Model, which rates its risk. If there's no tool model or the check fails, Alma asks.

The prompt offers **Allow**, **Always Allow**, **Deny**, and **Deny With Reason**.

Each chat has its own **permission mode**, in the composer: under **+** on the computer, under **More** (⋯) on your phone:

- **Ask every time**: tools ask before they run. Chats do this unless you change the default.
- **Auto mode**: only dangerous commands ask.
- **Full access**: nothing asks in this chat.

A chat in one of the last two shows the mode next to that button; click it to switch back.

For every chat at once, in **Settings** → **General** → **Tool permissions**:

- **Default permission mode** applies to every chat you haven't picked a mode for; it's in the phone's settings too. A chat with its own mode keeps it. With **Full access**, everything runs without asking.
- **Ask only for high-risk commands** skips the prompt when the Tool Model rates a command low or medium risk.

## Web Search Engine

**Settings** → **Web Search** sets the engine WebSearch uses: Google (default), Xiaohongshu, or DeepSeek.

## Troubleshooting

**"Tool not available"**
- In a hand-picked list, make sure the tool is ticked.
- File tools need a workspace.
- MCP tools need their server connected.

**Replies start late**
- Test your Tool Model, as described above.

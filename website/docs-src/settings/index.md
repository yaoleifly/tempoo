# Settings Overview

Alma offers extensive customization through its settings panel.

## Accessing Settings

- Press `Cmd+,` (macOS) or `Ctrl+,` (Windows)
- Click the **gear icon** in the sidebar

## Settings Categories

| Category | What's there |
|----------|--------------|
| [General](/settings/general) | Tool model, language, startup and window behavior |
| [Providers](/settings/providers) | AI providers, API keys and subscription sign-ins (Codex, Cursor) |
| Agents | The specialist crew subagents can hand work to, and their models |
| Channels | Chat with Alma from Telegram, Discord, Feishu/Lark, WeChat or email |
| Git | Commit-message model and language |
| [Chat](/settings/chat) | Response parameters, tools, sound effects |
| Image Generation | The model used to make and edit images |
| [Prompts](/settings/prompts) | Quick prompts |
| [Memory](/settings/memory) | Memory and retrieval |
| [MCP Servers](/settings/mcp) | Model Context Protocol servers |
| [Skills](/settings/skills) | Installed skills |
| Plugins | Installed plugins and the plugin marketplace |
| Hooks | Shell commands that run at agent lifecycle events |
| [Scheduled Tasks](/features/scheduled-tasks) | Recurring and one-off tasks, run history |
| [Speech](/settings/whisper) | Speech-to-text and read-aloud voices |
| [Web Search](/settings/websearch) | Search engine |
| Browser Extension | [Let Alma use your own browser](/features/chrome-relay) |
| [Remote Access](/guide/mobile) | Pair your iPhone or Android phone |
| Team | [Shared agents and threads](/features/team) |
| [User Interface](/settings/ui) | Appearance, fonts, layout |
| [Color Scheme](/settings/themes) | Themes, dark and light mode |
| [Network](/settings/network) | Proxy and connection |
| [Keybindings](/settings/keybindings) | Keyboard shortcuts |
| Secrets | Encrypted tokens the agent uses as environment variables, never shown back |
| Data | Storage location, backups, export and import |
| Permissions | System permissions Alma has on this computer |
| Usage | Token use and cost per model |
| [About](/settings/about) | Version, updates and the mobile app |

## Quick Settings

Some settings are accessible directly from the chat interface:

- **Model Selection**: Click the model name in the chat header
- **Tools**: Click the tools icon in the input area
- **Extended Thinking**: Click the brain icon to toggle extended thinking
- **Workspace**: Click **+** in the input area, then **Select project**

## Settings Sync

Settings are stored locally in:
- macOS: `~/Library/Application Support/alma/`
- Windows: `%APPDATA%/alma/`
- Linux: `~/.config/alma/`

## Backup, Export and Import

**Settings › Data** chooses where Alma keeps its data, turns on automatic backups, and exports or imports settings, providers, chat history, prompt apps, projects, MCP servers, themes and memories. You pick which of these go into the export file.

## Keyboard Shortcuts

Customize keyboard shortcuts in **Settings** → **Keybindings**.

| Action | Default (macOS) | Default (Windows) |
|--------|-----------------|-------------------|
| New Chat | `Cmd+N` | `Ctrl+N` |
| Settings | `Cmd+,` | `Ctrl+,` |
| Toggle Sidebar | `Cmd+B` | `Ctrl+B` |
| Search Threads | `Cmd+F` | `Ctrl+F` |
| Quick Chat | `Cmd+Shift+Space` | `Ctrl+Shift+Space` |
| Toggle Whisper | `Cmd+Shift+V` | `Ctrl+Shift+V` |

---
name: alma-guide
description: How Alma itself looks and works — the desktop app (sidebar, composer, workspace panel, every Settings section, keyboard shortcuts) and the iPhone/Android apps (chat list, herdr, remote screen, settings). MUST USE when the user asks where something is in Alma, how to do something in Alma's interface, what a button/menu/setting does, or how the phone app connects. Read this before answering from alma.now/docs (which can lag behind the app) or searching the app bundle.
allowed-tools:
  - Bash
  - Read
description-zh: "Alma 自己的使用说明：电脑版和手机版的界面、每个设置项、快捷键在哪、怎么用"
description-ja: "Alma 自身の使い方：デスクトップとスマホアプリの画面、各設定、ショートカットの場所と使い方"
---

# Alma Guide — explaining Alma's own interface

Use this map to answer "where is…", "how do I…" and "what does … do" questions
about Alma. Quote labels exactly as written here (they are the English UI; the
app is also in Chinese and Japanese, so describe the place, not only the word).

Order of trust when answering:

1. This skill — it is checked against the app's code every release.
2. `alma --help` / `alma <command> --help` for anything the CLI does, and
   `alma config list` for the exact name and current value of a setting
   (see the self-management skill to change one).
3. alma.now/docs — good for concepts, but it can describe an older layout.
4. Only then search the app's files. Don't guess a menu path: if none of the
   above names it, say you're not sure where it is.

Most of these questions need one or two lookups. When they are answered, stop:
don't go on to read Alma's own program files or change other settings.

## Desktop app

### Window layout

- **Sidebar** (left, Cmd/Ctrl+B hides it). At the top, a switch between
  **Alma** (your chats) and **Herdr** (coding agents running in terminals —
  Claude Code, Codex and others), Cmd/Ctrl+Shift+A flips it. At the foot,
  Settings and, on the Herdr side, **Boards** and **Legion** as icons, and at
  the right the computer the sidebar shows: click it to switch to another or
  add one.
  - Alma side: **Pinned** (up to three threads, pin one from its menu with
    "Pin to sidebar"), **Favorites**, then chats grouped by project. A
    project shows its recent chats; "Show all · N more" expands it.
  - Right-click a thread: Rename, Add to Favorites, Pin to sidebar, Move to
    project, Open in New Window, Find in thread, Export, Archive, Delete
    (deleted threads stay in Recently Deleted for 30 days), Select Mode for
    batch actions (Set Status, Set Labels, Archive Selected, Delete Selected).
  - Threads have a **Status** and **Labels** ("Tagged by Alma" when Alma
    labelled it). Cmd/Ctrl+Shift+S marks the open thread Done and opens the
    next one.
  - Herdr side: agent chats, those that need you first. Hover a chat for
    **Later** (put off until a time) and **Done** (Cmd/Ctrl+Shift+S for
    the open one); both fold away at the bottom of the list. Later ends at its
    time or when the agent asks something; Done ends when there is new work, a
    question or a message to it, or with "Back to list" in its menu.
    The filter icon beside the switch shows one workspace, or Unread only;
    its **Group and sort** has the grouping, the sorting and **Workspace
    style** (Filter icon, Chips, Cards, Deck, Dropdown, Tree).
- **Chat** (middle): the conversation. Cmd/Ctrl+Alt+↑/↓ jumps between your
  prompts; Cmd/Ctrl+Alt+S opens a **Side chat** — a side question with this
  chat's context, in the workspace panel beside it. Several can be open at
  once, one tab each ("+" starts another, the clock lists the closed ones).
  It works beside a Herdr coding agent too (also `/side` in its composer, or
  select words and "Ask in side chat"): the agent is not asked and not
  interrupted, until **Bring back** quotes the side chat in its composer.
  Beside an agent on another paired computer it runs in that computer's own
  Alma, where the session and its files are.
- **Composer** (bottom of the chat). Placeholder "Ask anything — @ for files,
  / for commands".
  - `@` mentions files, `/` lists commands, prompts and skills (prompts are
    made in Settings › Prompts).
  - Buttons: Attach files, the model menu (Cmd/Ctrl+Shift+M; star a model to
    add it to Favorites), reasoning effort (Cmd/Ctrl+Shift+E steps it),
    **Tools & Skills** (per-chat choice; "Auto" lets Alma pick), MCP
    Servers for this chat, Incognito, and the project picker
    (Cmd/Ctrl+Shift+X).
  - While Alma is answering, a new message is queued; **Steer** ("Send now")
    injects it into the running response instead. Stop generation stops it.
  - Cmd/Ctrl+S **stashes** the message being written and brings it back.
  - `/compact` compresses the conversation history to save tokens; `/fast`
    turns Fast on or off for models that have it.
  - The small ring by the composer is **Context Usage**: how full the
    model's window is, when it auto-compacts, "Compact now", and the
    **Images in context** — every attached image and tool screenshot the
    next request carries. Click one to take it out of what the model is sent
    (the chat still shows it; click again to put it back), or "Keep latest"
    1 / 3 / 5; "Put all back" undoes it. Remembered per chat.
  - Voice input: Cmd/Ctrl+Shift+V (set up in Settings › Voice).
- **Workspace panel** (right, Cmd/Ctrl+Alt+B) for chats in a project, with
  tabs **Terminal** (Cmd/Ctrl+J), **Changes** — the git diff
  (Cmd/Ctrl+D), **Files** (Cmd/Ctrl+P finds a file), and **Browser**;
  Cmd/Ctrl+Alt+F lets it fill the window. Cmd/Ctrl+Shift+G switches or
  creates a branch, Cmd/Ctrl+O opens the project in your editor.
- **Command palette**: Cmd/Ctrl+K, or **Search** at the top of the sidebar on
  both the Alma and the Herdr side. One box finds actions, chats (Alma's and
  the agents', by title and by what was said in them) and settings. A setting
  can be changed right there: a switch, a list of options, a model, a theme;
  Cmd/Ctrl+Enter opens its page instead.
- **Quick Chat**: Cmd/Ctrl+Shift+Space from anywhere, a small floating chat.
- **Search threads**: Cmd/Ctrl+F.

### Multi-session orchestration and session-to-session communication

Alma supports persistent, long-lived sessions talking to each other (not only
one-shot in-thread subagents via `Task`):

- **Lead mode** (`/lead`, `alma lead`, bundled `lead` skill) — turns any Alma
  chat or Herdr chat into a coordinator that orchestrates persistent child
  threads (`alma`, `claude`, `codex`, `pi`, `omp`, `amp`, `opencode`, `devin`, `hermes`, `agy`, `grok`, including on other paired
  computers with `--computer`). Right-click the New Chat button › **New lead**,
  or toggle **Lead mode** in a chat's menu. The lead can dynamically `spawn`,
  `attach` existing threads, `send` follow-ups, `read` full transcripts, `wait`,
  and `archive` finished threads; each child keeps its own long-term context,
  appears indented under the lead in the sidebar, and automatically reports back
  when it stops (`<lead-report>`). Use **Hand off…** (or `alma lead handoff`) to
  continue a conversation in another agent or on another computer with a summary
  and link to the full transcript.
- **Direct thread messaging** (`alma thread`, bundled `thread-management`
  skill) — any Alma thread can talk to other Alma threads via `alma thread spawn`,
  `alma thread send <id> "…"`, `alma thread wait <id>...`, `alma thread messages
  <id>`, and `alma thread notify <id> "…"`.
- **Swarm** (`/swarm`, `alma swarm`, bundled `swarm` skill) — for Herdr coding
  agent chats: multiple workers collaborate on a shared message board with
  channels, `@name` wake-ups, dynamic `add` / `kill` / `model` switching, and
  stall monitoring, watched live in Alma's Swarm panel.
- **Boards** (`alma board`, bundled `board` skill) — a kanban board (`To do`,
  `In progress`, `Review`, `Done`) where each card runs in its own Herdr chat.

### Settings (Cmd/Ctrl+,)

Sections, top to bottom, with what each holds:

- **General** — language, startup, window behaviour, app icon, quick chat,
  "Use Herdr" (Alma and Herdr / Alma only / Herdr only), Permission request
  (auto-approve tool requests or ask for high-risk commands), the Tool model
  (a fast model for titles, memory and other background work), Vision
  model, Translate into, Windows shell (Windows only), Logs, Privacy.
- **Providers** — add API keys / base URLs for OpenAI, Anthropic, Google,
  DeepSeek, OpenRouter, Azure, any OpenAI-compatible API, or sign in with a
  subscription; choose which models are enabled. Open a model's options to
  override **Function calling** (native tool calling vs. XML middleware),
  Vision, Reasoning levels, Context window, pricing, custom headers, or extra
  request body fields.
- **Agents** — the specialist roster subagents hand work to, and which
  backend `coder` subagents use (Coding agent).
- **Bots & rooms** — bots with a name, face and model of their own, and rooms
  where several of them talk together.
- **Channels** — connect Alma to Telegram, Discord, Feishu, DingTalk, WeChat, email and
  others so people can talk to her there; bind a channel to a project.
- **Projects** — folders Alma works in (chats in a project get the workspace
  panel, worktrees and git).
- **Git** — commit-message generation and its output language.
- **Chat** — Temperature, Max tokens, turn time and cost limits, Show token
  usage, "Alma card at the top of the sidebar", auto-collapse of reasoning,
  history retention, marking inactive threads Done and auto-archiving.
- **Image generation** — the model the image-gen skill uses.
- **Token savings** — what RTK compression has saved.
- **Prompts** — quick prompts you trigger with `/` in the composer.
- **Memory** — what Alma remembers about you and how.
- **Activity recorder** — on-device record of what you worked on, for
  summaries.
- **Computer use** — let Alma see and operate this computer.
- **Appshots** — screenshots of other apps Alma can attach.
- **MCP servers** — add, edit and turn on Model Context Protocol servers.
- **Skills** — bundled and installed skills; turn each on or off, install
  more.
- **Plugins** — installed plugins, marketplace, and **Create with AI** (or use the bundled `plugin-creator` skill in chat to build custom plugins from natural language).
- **Hooks** — shell commands that run at lifecycle events.
- **Scheduled tasks** — prompts Alma runs on a schedule.
- **Voice** — voice input (engine, model, shortcut) and the voice Alma reads
  replies aloud with.
- **People** — profiles that match one person across Telegram, Discord,
  Feishu and others.
- **Web search** — which search provider the web-search skill uses.
- **Browser extension** — add Alma's extension to Chrome, Edge or another
  Chromium browser, so a chat can use it signed in as the user is, in a tab
  group of its own that leaves their tabs alone. A chat that needs it shows
  the same guide.
- **Remote access** — pair the iPhone/Android app with this computer (scan
  the QR code). The desktop keeps an outbound connection to a relay, so no
  port forwarding is needed; device name, a self-hosted relay (with a link to
  the installation guide and a **Set up with Alma** button backed by the
  bundled `relay-setup` skill) are set here too.
- **Team** — shared projects and threads with teammates.
- **User interface** — font family and size, interface density, Chat width,
  Reply style, Sidebar width.
- **Color scheme** — Light / Dark / System, built-in and custom colour themes,
  and **Create with AI** (or use the bundled `theme-creator` skill in chat to
  design and apply custom themes from natural language; Cmd/Ctrl+Alt+A tries
  themes live; Cmd/Ctrl+Alt+Shift+A cycles Light/Dark/System).
- **Network** — proxy (incl. a separate one for the in-app browser),
  request timeout and retries, AI generation timeouts, custom User-Agent.
- **Keybindings** — every shortcut below can be rebound here.
- **Secrets** — encrypted tokens the agent's shells receive as environment
  variables; write-only, never shown back.
- **Data** — data storage location, automatic backups, Cloud sync
  (experimental), Export data / Import data, reclaiming database space.
- **Personal agent** — the agent that acts for you, and what it may do
  (Allow / Ask first / Never for web, browser, files, sending messages,
  paying).
- **Permissions** — the operating system permissions Alma needs
  (Accessibility, Screen Recording). Tool approval is under General ›
  Permission request.
- **Usage** — tokens and cost (Cmd/Ctrl+U opens it). In Bash,
  `alma usage --since 1d --by model` (or `--by day`) prints the same numbers;
  that one command answers "how much did this use", no need to open the
  database or the app's files.
- **About** — version and updates (Check for updates), and Mobile app: the
  QR codes and links to install Alma for iPhone (TestFlight) and Android
  (APK, also at https://alma.now/android).

The search field at the top of Settings filters sections by name.

### Keyboard shortcuts (defaults; macOS shown, Ctrl on Windows/Linux)

| Action | macOS |
| --- | --- |
| New chat | Cmd+N |
| New chat without project | Cmd+Alt+N |
| New local chat (project's own checkout, not a worktree) | Cmd+Shift+N |
| New window | Cmd+Alt+Shift+N |
| Quick chat | Cmd+Shift+Space |
| Open search | Cmd+F |
| Send message | Enter |
| Open Settings | Cmd+, |
| Toggle sidebar | Cmd+B |
| Switch sidebar (Alma / Herdr) | Cmd+Shift+A |
| Toggle workspace panel | Cmd+Alt+B |
| Fill with workspace panel | Cmd+Alt+F |
| Toggle terminal | Cmd+J |
| Toggle Changes | Cmd+D |
| Toggle Preview | Cmd+Shift+J |
| Find file | Cmd+P |
| Switch branch | Cmd+Shift+G |
| Search in project | Cmd+Shift+F |
| Toggle voice input | Cmd+Shift+V |
| Next thread / Previous thread | Ctrl+Tab / Ctrl+Shift+Tab |
| Back / Forward | Cmd+[ / Cmd+] |
| Stash message | Cmd+S |
| Command palette | Cmd+K |
| Choose model | Cmd+Shift+M |
| Reasoning effort | Cmd+Shift+E |
| Favorite thread | Cmd+Shift+P |
| Choose theme | Cmd+Alt+A |
| Cycle theme | Cmd+Alt+Shift+A |
| Open in editor | Cmd+O |
| Select project | Cmd+Shift+X |
| Open usage | Cmd+U |
| Copy thread reference | Cmd+Alt+C (Alt+Shift+C elsewhere) |
| Copy PR number | Cmd+Shift+K |
| Previous worktree | Cmd+Shift+L |
| Focus input | Cmd+L |
| Regenerate title | Cmd+Alt+R |
| Previous turn / Next turn | Cmd+Alt+↑ / Cmd+Alt+↓ |
| Side chat | Cmd+Alt+S |
| Run action | Cmd+Shift+R |
| Mark done and next | Cmd+Shift+S |
| Archive conversation (again brings a thread back) | Cmd+Shift+Backspace |
| Delete conversation | Cmd+Alt+Backspace |

## iPhone and Android apps

The phone apps are a remote for the computer running Alma — chats, models
and agents all live on the computer.

- **Pairing**: on the computer open Settings › Remote access and scan its QR
  code with the phone. It connects over the local Wi-Fi when it can,
  otherwise through the end-to-end encrypted relay. One computer is shown at
  a time; with several paired, switch from the title of the chat list.
- **Chat list**: chats grouped by project, like the desktop sidebar. A
  project shows its recent chats; expanding it shows them all, and it stays
  expanded when you come back from a chat within a minute. Long-press (iOS)
  or long-press/swipe (Android) a chat for Rename, Mark as Read, Copy
  Reference, Later, Delete. The project menu has New Chat, Reorder
  Projects…, New Project…; "Filter Chats" narrows a project's list.
- **herdr**: the coding agents running on the computer — their terminals,
  replies, files they changed, and a composer to answer them. Swipe a chat
  (or long-press it) for Later and Done. "Open at Launch" in settings can
  make herdr the first page.
- **Control Computer**: the remote screen of the computer, with mouse and
  keyboard modes; the terminal lives here too.
- **Settings** (gear on the chat list):
  - Connection — host, encryption (End-to-end or Transport only), Forget
    This Device; Add a Device to pair another computer.
  - Notifications — needs Remote access turned on on the computer.
  - Open at Launch — Alma or herdr.
  - Appearance — Theme (System / Light / Dark), Text Size, Visual effects.
  - Live translation — translate agent replies.
  - Terminal — Font, Color scheme, Line input (type a whole line and send it
    with Return, for slow connections).
  - Voice — dictation Engine, "Read Alma's replies aloud", "Read with the
    phone's voice".
  - Advanced (collapsed) — Quick Phrases, remote-screen options (Natural
    scrolling, Fit to phone screen, Display size), Connection route
    (Automatic / Skip Tailscale / Relay only).
  - About — Version, Models available, Connection log. On Android, also
    Check for updates (the APK updates itself from alma.now).

## Answering well

- Give the path the way the user will walk it: "Settings › Remote access",
  "right-click the thread › Move to project".
- When a feature differs between desktop and phone, say which you mean.
- If the user describes something you can't find in this map, check
  `alma --help` and alma.now/docs before saying it doesn't exist, and say
  plainly when you couldn't confirm it.

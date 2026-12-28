# Alma Plugin API Reference

Complete reference for all APIs available to Alma plugins.

## PluginContext

The `PluginContext` object is passed to your plugin's `activate` function and provides access to all Alma APIs.

```typescript
interface PluginContext {
    // Plugin info
    readonly id: string;
    readonly extensionPath: string;
    readonly storagePath: string;
    readonly globalStoragePath: string;

    // APIs
    readonly logger: Logger;
    readonly storage: StorageAPIs;
    readonly tools: ToolsAPI;
    readonly commands: CommandsAPI;
    readonly events: EventsAPI;
    readonly ui: UIAPI;
    readonly chat: ChatAPI;
    readonly channels: ChannelsAPI;
    readonly providers: ProvidersAPI;
    readonly workspace: WorkspaceAPI;
    readonly settings: SettingsAPI;
    readonly i18n: I18nAPI;
}
```

### Context Properties

| Property | Type | Description |
|----------|------|-------------|
| `id` | `string` | Unique plugin identifier |
| `extensionPath` | `string` | Absolute path to plugin directory |
| `storagePath` | `string` | Path for plugin-specific local storage |
| `globalStoragePath` | `string` | Path for global plugin storage |

---

## Logger API

Logging utilities for debugging and monitoring.

```typescript
interface Logger {
    info(message: string, ...args: unknown[]): void;
    warn(message: string, ...args: unknown[]): void;
    error(message: string, ...args: unknown[]): void;
    debug(message: string, ...args: unknown[]): void;
}
```

### Usage

```typescript
const { logger } = context;

logger.info('Plugin started');
logger.debug('Processing data:', { key: 'value' });
logger.warn('Deprecated API used');
logger.error('Failed to connect:', error);
```

---

## Storage API

Persistent key-value storage for plugin data.

### Local Storage

```typescript
interface Storage {
    get<T>(key: string): Promise<T | undefined>;
    get<T>(key: string, defaultValue: T): Promise<T>;
    set(key: string, value: unknown): Promise<void>;
    delete(key: string): Promise<void>;
    keys(): Promise<string[]>;
    clear(): Promise<void>;
}
```

### Secret Storage

For sensitive data like API keys:

```typescript
interface SecretStorage {
    get(key: string): Promise<string | undefined>;
    set(key: string, value: string): Promise<void>;
    delete(key: string): Promise<void>;
}
```

### Usage

```typescript
const { storage } = context;

// Local storage
await storage.local.set('lastRun', Date.now());
const lastRun = await storage.local.get<number>('lastRun', 0);

// Workspace storage (per-project)
await storage.workspace.set('projectConfig', { theme: 'dark' });

// Secret storage (encrypted)
await storage.secrets.set('apiKey', 'sk-xxx...');
const apiKey = await storage.secrets.get('apiKey');
```

---

## Tools API

Register tools that the AI assistant can use.

```typescript
interface ToolsAPI {
    register<TParams extends z.ZodType>(
        id: string,
        definition: ToolDefinition<TParams>
    ): Disposable;
    unregister(id: string): void;
}

interface ToolDefinition<TParams extends z.ZodType> {
    description: string;
    parameters: TParams;
    outputSafetyMode?: 'exact' | 'compact' | 'passthrough';
    execute: (params: z.infer<TParams>, context: ToolContext) => Promise<unknown>;
}

interface ToolContext {
    threadId: string;
    messageId: string;
    abortSignal?: AbortSignal;
}
```

### Usage

```typescript
import { z } from 'zod';

const { tools, logger } = context;

const disposable = tools.register('weather', {
    description: 'Get current weather for a location',
    parameters: z.object({
        city: z.string().describe('City name'),
        units: z.enum(['celsius', 'fahrenheit']).default('celsius'),
    }),
    execute: async (params, ctx) => {
        logger.info(`Getting weather for ${params.city}`);

        // Check for cancellation
        if (ctx.abortSignal?.aborted) {
            throw new Error('Request cancelled');
        }

        // Fetch weather data...
        return {
            city: params.city,
            temperature: 22,
            units: params.units,
            condition: 'sunny',
        };
    },
});

// Remember to dispose when plugin deactivates
disposable.dispose();
```

---

## Commands API

Register commands that users can invoke from the command palette.

```typescript
interface CommandsAPI {
    register(
        id: string,
        handler: (...args: unknown[]) => Promise<unknown> | unknown
    ): Disposable;
    execute<T>(id: string, ...args: unknown[]): Promise<T>;
}
```

### Usage

```typescript
const { commands, ui } = context;

// Register a command
const disposable = commands.register('myPlugin.sayHello', async () => {
    ui.showNotification('Hello!');
});

// Execute another command
await commands.execute('alma.openSettings');
```

---

## Events API

Subscribe to lifecycle events and hooks.

```typescript
interface EventsAPI {
    on<T extends HookName>(
        hookName: T,
        handler: HookHandler<T>,
        options?: { priority?: number }
    ): Disposable;
    once<T extends HookName>(
        hookName: T,
        handler: HookHandler<T>
    ): Disposable;
}
```

See [Hooks & Events Guide](./hooks-events.md) for detailed documentation.

---

## UI API

User interface utilities.

```typescript
interface UIAPI {
    showNotification(message: string, options?: NotificationOptions): void;
    showError(message: string): void;
    showWarning(message: string): void;
    showQuickPick<T>(items: QuickPickItem<T>[], options?: QuickPickOptions): Promise<T | undefined>;
    showInputBox(options?: InputBoxOptions): Promise<string | undefined>;
    showConfirmDialog(message: string, options?: ConfirmOptions): Promise<boolean>;
    withProgress<T>(options: ProgressOptions, task: ProgressTask<T>): Promise<T>;
    createStatusBarItem(options: StatusBarItemOptions): StatusBarItem;
    createToolbarButton(options: ToolbarButtonOptions): ToolbarButton;
    createPanel(options: PluginPanelOptions): PluginPanel;
    readonly theme: {
        current: Theme;
        onChange: Event<Theme>;
    };
}
```

See [UI API Guide](./ui-api.md) for detailed documentation.

---

## Chat API

Access chat threads and messages.

```typescript
interface ChatAPI {
    getThread(id: string): Promise<Thread | undefined>;
    getActiveThread(): Promise<Thread | undefined>;
    createThread(options?: { title?: string; model?: string }): Promise<Thread>;
    getMessages(threadId: string): Promise<Message[]>;
}

interface Thread {
    id: string;
    title: string;
    model?: string;
    createdAt: string;
    updatedAt: string;
}

interface Message {
    id: string;
    threadId: string;
    role: 'user' | 'assistant' | 'system';
    content: UIMessage; // The stored message object ({ id, role, parts, metadata })
    createdAt: string;
}
```

`getActiveThread()` returns the thread the user currently has open (the last
one the app activated), or `undefined` before any thread has been opened.

### Usage

```typescript
const { chat, logger } = context;

// Get the current thread
const activeThread = await chat.getActiveThread();
if (activeThread) {
    logger.info(`Current thread: ${activeThread.title}`);

    // Get all messages
    const messages = await chat.getMessages(activeThread.id);
    logger.info(`Thread has ${messages.length} messages`);
}

// Create a new thread
const newThread = await chat.createThread({
    title: 'New Conversation',
    model: 'claude-3-opus',
});
```

### Tool Result Safety

Alma can compact large tool outputs before they are fed back into the model. Plugin tools can opt into a specific behavior with `outputSafetyMode`.

```typescript
type ToolResultSafetyMode = 'exact' | 'compact' | 'passthrough';
```

| Mode | Use For | Behavior |
|------|---------|----------|
| `exact` | Structured results, canonical source text, IDs Alma or the model must use exactly | Output is returned unchanged |
| `compact` | Large observational output such as logs, search results, scraped content, diagnostics | Alma may truncate large text fields to reduce token usage |
| `passthrough` | Binary-heavy payloads such as screenshots or base64 blobs | Alma skips compaction entirely |

Guidance:

- Use `exact` when later tool calls depend on byte-for-byte stability.
- Use `compact` only for lossy-safe output where summaries or truncation are acceptable.
- Use `passthrough` for image or binary payloads that should not be modified.
- If omitted, Alma defaults unknown plugin tools to a safe exact mode.

```typescript
const disposable = tools.register('readRepoFile', {
    description: 'Read repository file contents exactly',
    outputSafetyMode: 'exact',
    parameters: z.object({
        path: z.string(),
    }),
    execute: async ({ path }) => {
        return {
            path,
            content: await fs.readFile(path, 'utf8'),
        };
    },
});
```

```typescript
const disposable = tools.register('tailLogs', {
    description: 'Return recent service logs',
    outputSafetyMode: 'compact',
    parameters: z.object({
        service: z.string(),
    }),
    execute: async ({ service }) => {
        return {
            service,
            stdout: await getRecentLogs(service),
        };
    },
});
```

As a fallback, Alma also understands a description directive:

```typescript
tools.register('readRepoFile', {
    description: 'Read repository file contents exactly [alma-output-safety: exact]',
    parameters: z.object({ path: z.string() }),
    execute: async ({ path }) => ({ path, content: await fs.readFile(path, "utf8") }),
});
```

Prefer the explicit `outputSafetyMode` field for new plugins.

---

## Channels API

Carry the chats of a network Alma doesn't connect itself (QQ, IRC, your company's
messenger…) to the user's bots. Needs the `channels:register` permission.

The plugin moves plain text and files in both directions. Everything else is Alma's
and the user's: which chats may write at all, which bot answers in each, whether a group is
answered only when the bot is mentioned, one conversation per chat and bot, and answering
a message once.

```typescript
interface ChannelsAPI {
    register(definition: ChannelDefinition): PluginChannel;
}

interface ChannelDefinition {
    id: string; // letters, digits, "-" and "_"; unique within the plugin
    name: string; // what the user sees in Settings
    maxLength?: number; // longest text of one message; 2000 by default
    accepts?: Array<'image' | 'file' | 'voice' | 'video'>; // what send() can carry besides text; nothing by default
    maxBytes?: number; // largest file send() takes; 25 MB by default
    send(message: ChannelOutgoing): Promise<void> | void; // throw when it failed
}

interface ChannelOutgoing {
    account?: string;
    chatId: string;
    kind: 'private' | 'group';
    text: string; // plain text, already split to maxLength; '' when a file goes out alone
    attachments?: ChannelOutgoingAttachment[]; // only of the kinds in `accepts`; `text` is their caption
    replyTo?: string; // the message this answers, on the first part only
}

interface ChannelOutgoingAttachment {
    kind: 'image' | 'file' | 'voice' | 'video';
    name: string;
    mime: string;
    size: number;
    path: string; // on this computer, until send() is done
    read(): Promise<Uint8Array>;
}

interface PluginChannel extends Disposable {
    receive(message: ChannelMessage): Promise<'queued' | 'waiting' | 'ignored' | 'duplicate' | 'busy'>;
}

interface ChannelMessage {
    id: string | number; // the network's message id; the same id is answered once
    account?: string | number; // which of your accounts got it, when there are several
    chatId: string | number;
    chatName?: string;
    kind: 'private' | 'group';
    sender: { id: string | number; name?: string };
    text?: string; // may be left out when there are attachments
    attachments?: ChannelAttachment[]; // up to 10, 25 MB each
    mentioned?: boolean; // group messages: does it name the bot (@)?
}

// One of data, read, path and url says where the file is.
interface ChannelAttachment {
    kind: 'image' | 'file' | 'voice' | 'video'; // voice: a voice message; a song is a file
    name?: string;
    mime?: string;
    size?: number;
    data?: Uint8Array | string; // the bytes, or base64
    read?: () => Promise<Uint8Array | string>; // the same, asked for only when needed
    path?: string; // a file on this computer
    url?: string; // a public http(s) address Alma downloads from
}
```

`receive` tells what becomes of a message:

| Result | Meaning |
|--------|---------|
| `queued` | It will be answered through `send` |
| `waiting` | The user hasn't allowed this chat yet; it is listed in Settings |
| `ignored` | A group message that doesn't name the bot |
| `duplicate` | A message with this id was already taken |
| `busy` | Too many messages of this chat wait already |

### Files

Hand over what a message carries in `attachments`, best with `read` or `url`: Alma asks
for a file only once the message is going to be answered, never for a chat the user
hasn't allowed. It keeps its own copy, so nothing has to stay on the plugin's side.

- Pictures go to the bot's model as pictures.
- Files go along with the message. A bot that answers other people has no tools, so
  there it reads pictures, text, PDF and DOCX; of anything else it learns the name.
- Voice messages are turned into words with the speech model set in Alma. Hand them over
  as MP3, WAV, OGG or M4A.
- A file that can't be fetched, or is too large, doesn't hold the message up: the bot is
  told what is missing.

What the bot makes for the chat, such as a picture, comes to `send` in `attachments`, one
file a message, if `accepts` names its kind and it is within `maxBytes`. Otherwise the
chat gets a line that says so. A channel without `accepts` only ever sees text.

### What the user does

A chat is never answered before the user allows it. After its first message it is
listed under **Settings → Channels → Plugins**; there the user allows it, picks its
bot and, for a group, whether the bot answers every message or only those that
mention it. A message that arrived before that is not answered later: send it again.

Bots answer other people without tools and without the user's memory. For their own
private chat the user picks **This is me** instead, and the bot is there what it is in
Alma. `/new` starts a chat's conversation over.

Alma can also write first, to allowed chats only. A scheduled task's **Deliver results
to** lists them beside Telegram and the others, and on the command line a chat goes by
one address, `plugin:<plugin id>:<channel id>/<chat>`:

```bash
alma send chats   # the addresses
alma send text --chat plugin:onebot-qq:qq/10001/42 "Good morning"
alma send photo --chat plugin:onebot-qq:qq/10001/42 /path/to/chart.png "Today's numbers"
alma cron add "Daily report" cron "0 9 * * *" --prompt "…" --deliver-to plugin:onebot-qq:qq/10001/42
```

Disposing the channel, or switching the plugin off, takes the network away; the
allowed chats are kept for the next time.

### Usage: QQ through OneBot

A complete plugin that connects QQ groups through a program that speaks
[OneBot 11](https://github.com/botuniverse/onebot-11), such as NapCat. There, switch on
the forward WebSocket server and set the message format to *array*. It carries pictures,
voice messages, videos and files too; for voice, OneBot programs usually need ffmpeg.
Sending files other than pictures, voice and video isn't in the OneBot 11 standard but
an addition of NapCat and others: take `'file'` out of `accepts` if yours has no such
segment.

`manifest.json`:

```json
{
    "id": "onebot-qq",
    "name": "QQ (OneBot)",
    "version": "1.1.0",
    "description": "Connects QQ chats to Alma's bots through OneBot 11",
    "author": "You",
    "main": "main.js",
    "engines": { "alma": ">=0.4.3129" },
    "type": "integration",
    "permissions": ["channels:register"],
    "activationEvents": ["onStartup"],
    "contributes": {
        "configuration": {
            "title": "QQ (OneBot)",
            "properties": {
                "url": { "type": "string", "default": "ws://127.0.0.1:3001", "description": "OneBot WebSocket address" },
                "token": { "type": "string", "default": "", "description": "Access token" }
            }
        }
    }
}
```

`main.js`:

```javascript
import { readFile } from 'node:fs/promises';

export async function activate({ channels, settings, logger }) {
    let socket;
    let retry;
    let stopped = false;
    let echo = 0;
    const calls = new Map(); // echo → the call that waits for its answer

    const call = (action, params) =>
        new Promise((resolve, reject) => {
            if (socket?.readyState !== WebSocket.OPEN) return reject(new Error('OneBot is not connected'));
            const id = String(++echo);
            const timer = setTimeout(() => finish(new Error(`${action}: no answer`)), 60_000);
            const finish = (error, data) => {
                clearTimeout(timer);
                calls.delete(id);
                error ? reject(error) : resolve(data);
            };
            calls.set(id, finish);
            socket.send(JSON.stringify({ action, params, echo: id }));
        });

    const qq = channels.register({
        id: 'qq',
        name: 'QQ',
        maxLength: 3000,
        accepts: ['image', 'voice', 'video', 'file'],
        async send({ chatId, kind, text, attachments = [], replyTo }) {
            const to = kind === 'group' ? { group_id: chatId } : { user_id: chatId };
            const post = message => call('send_msg', { message_type: kind, ...to, message });
            const message = text ? [{ type: 'text', data: { text } }] : [];
            const alone = []; // QQ takes only pictures in one message with text
            for (const f of attachments) {
                const file = `base64://${Buffer.from(await f.read()).toString('base64')}`;
                const type = f.kind === 'voice' ? 'record' : f.kind;
                (type === 'image' ? message : alone).push({ type, data: { file, name: f.name } });
            }
            if (message.length && replyTo && kind === 'group') message.unshift({ type: 'reply', data: { id: replyTo } });
            if (message.length) await post(message);
            for (const segment of alone) await post([segment]);
        },
    });

    // OneBot answers with the file itself or with where it lies on its computer.
    async function fetchFile(action, params) {
        const got = await call(action, params);
        return got.base64 || readFile(got.file);
    }

    // The picture, voice message, video or file in a segment, if it is one.
    function attachment({ type, data }) {
        const about = { name: data.name || data.file, size: Number(data.file_size) || undefined };
        if (type === 'record') return { kind: 'voice', read: () => fetchFile('get_record', { file: data.file, out_format: 'mp3' }) };
        if (type === 'image' || type === 'video') return { kind: type, ...about, url: data.url };
        if (type === 'file') return { kind: 'file', ...about, read: () => fetchFile('get_file', { file_id: data.file_id }) };
    }

    async function onEvent(e) {
        if (e.post_type !== 'message' || !Array.isArray(e.message) || e.user_id === e.self_id) return;
        const group = e.message_type === 'group';
        const text = e.message.filter(s => s.type === 'text').map(s => s.data.text).join('').trim();
        const attachments = e.message.map(attachment).filter(Boolean);
        if (!text && !attachments.length) return;
        await qq.receive({
            id: e.message_id,
            account: e.self_id,
            chatId: group ? e.group_id : e.user_id,
            chatName: group ? e.group_name : undefined,
            kind: group ? 'group' : 'private',
            sender: { id: e.user_id, name: e.sender?.card || e.sender?.nickname },
            text,
            attachments,
            mentioned: e.message.some(s => s.type === 'at' && String(s.data.qq) === String(e.self_id)),
        });
    }

    function connect() {
        const url = new URL(settings.get('url', 'ws://127.0.0.1:3001'));
        const token = settings.get('token', '');
        if (token) url.searchParams.set('access_token', token);
        socket = new WebSocket(url);
        socket.onmessage = ({ data }) => {
            const m = JSON.parse(data);
            const finish = m.echo && calls.get(m.echo);
            if (finish) finish(m.status === 'failed' ? new Error(m.wording || m.message || `retcode ${m.retcode}`) : null, m.data);
            else onEvent(m).catch(error => logger.warn(`A message was not taken: ${error.message}`));
        };
        socket.onclose = () => {
            for (const finish of [...calls.values()]) finish(new Error('OneBot went away'));
            if (!stopped) retry = setTimeout(connect, 5_000);
        };
        socket.onerror = () => logger.warn('No connection to OneBot');
    }
    connect();

    const watch = settings.onDidChange(() => socket.close()); // onclose connects again
    return {
        dispose() {
            stopped = true;
            clearTimeout(retry);
            watch.dispose();
            socket.close();
            qq.dispose();
        },
    };
}
```

---

## Providers API

Access and register AI providers.

```typescript
interface ProvidersAPI {
    list(): Promise<Provider[]>;
    get(id: string): Promise<Provider | undefined>;
    register(provider: ProviderDefinition): Disposable;
}

interface Provider {
    id: string;
    name: string;
    type: string;
    enabled: boolean;
}

interface ProviderDefinition {
    id: string;
    name: string;
    icon?: string;
    getModels(): Promise<Array<{ id: string; name: string }>>;
    createChatCompletion(request: {
        model: string;
        messages: Message[];
        stream?: boolean;
    }): Promise<ReadableStream | { content: string }>;
}
```

### Usage

```typescript
const { providers, logger } = context;

// List all providers
const allProviders = await providers.list();
for (const provider of allProviders) {
    logger.info(`Provider: ${provider.name} (${provider.enabled ? 'enabled' : 'disabled'})`);
}

// Register a custom provider
const disposable = providers.register({
    id: 'my-provider',
    name: 'My Custom Provider',
    async getModels() {
        return [
            { id: 'model-1', name: 'Model One' },
            { id: 'model-2', name: 'Model Two' },
        ];
    },
    async createChatCompletion(request) {
        // Implement chat completion...
        return { content: 'Response from my provider' };
    },
});
```

---

## Workspace API

File system operations (requires appropriate permissions).

```typescript
interface WorkspaceAPI {
    readonly rootPath: string | undefined;
    readonly workspaceFolders: WorkspaceFolder[];
    readFile(filePath: string): Promise<Uint8Array>;
    writeFile(filePath: string, content: Uint8Array): Promise<void>;
    stat(filePath: string): Promise<FileStat>;
    readDirectory(dirPath: string): Promise<[string, FileType][]>;
    createFileSystemWatcher(pattern: string): FileSystemWatcher;
}

interface WorkspaceFolder {
    id: string;
    path: string;
    name: string;
}

interface FileStat {
    type: 'file' | 'directory' | 'symlink';
    size: number;
    mtime: number;
    ctime: number;
}

type FileType = 'file' | 'directory' | 'symlink' | 'unknown';

interface FileSystemWatcher extends Disposable {
    onDidCreate: Event<string>;
    onDidChange: Event<string>;
    onDidDelete: Event<string>;
}
```

### Usage

```typescript
const { workspace, logger } = context;

// Read a file
const content = await workspace.readFile('/path/to/file.txt');
const text = new TextDecoder().decode(content);

// Write a file
const data = new TextEncoder().encode('Hello, World!');
await workspace.writeFile('/path/to/output.txt', data);

// Watch for file changes
const watcher = workspace.createFileSystemWatcher('**/*.ts');
watcher.onDidChange((path) => {
    logger.info(`File changed: ${path}`);
});
```

---

## Settings API

Read and write plugin settings.

```typescript
interface SettingsAPI {
    get<T>(key: string): T | undefined;
    get<T>(key: string, defaultValue: T): T;
    update(key: string, value: unknown): Promise<void>;
    onDidChange: Event<SettingsChangeEvent>;
}

interface SettingsChangeEvent {
    key: string;
    oldValue: unknown;
    newValue: unknown;
}
```

### Usage

```typescript
const { settings, logger } = context;

// Read a setting with default value
const enabled = settings.get<boolean>('myPlugin.enabled', true);
const threshold = settings.get<number>('myPlugin.threshold', 100);

// Update a setting
await settings.update('myPlugin.lastRun', Date.now());

// React to setting changes
const disposable = settings.onDidChange((event) => {
    if (event.key === 'myPlugin.enabled') {
        logger.info(`Plugin ${event.newValue ? 'enabled' : 'disabled'}`);
    }
});
```

---

## I18n API

Internationalization support.

```typescript
interface I18nAPI {
    t(key: string, params?: Record<string, unknown>): string;
    locale: string;
    onDidChangeLocale: Event<string>;
}
```

### Usage

```typescript
const { i18n, logger } = context;

// Get current locale
logger.info(`Current locale: ${i18n.locale}`);

// Translate a string
const greeting = i18n.t('hello', { name: 'World' });

// React to locale changes
i18n.onDidChangeLocale((newLocale) => {
    logger.info(`Locale changed to: ${newLocale}`);
});
```

---

## Disposable Pattern

Many API methods return a `Disposable` object. Always dispose of resources when your plugin deactivates:

```typescript
interface Disposable {
    dispose(): void;
}
```

### Plugin `dispose()`

The `dispose()` returned from `activate()` runs when the plugin is disabled,
reloaded, updated or uninstalled. It may return a Promise: Alma awaits it (up
to 5 seconds) before unregistering the plugin's hooks and, on update or
uninstall, before removing its files — so pending writes can be flushed here.
A rejected or timed-out `dispose()` is logged and deactivation continues.

```typescript
interface PluginActivation {
    dispose(): void | Promise<void>;
}
```

For flushing on app exit use the `app.willQuit` hook instead — `dispose()` is
not called when Alma quits.

### Best Practice

```typescript
export async function activate(context: PluginContext): Promise<PluginActivation> {
    const disposables: Disposable[] = [];

    // Collect all disposables
    disposables.push(
        context.commands.register('myCommand', () => {}),
        context.events.on('app.ready', () => {}),
        context.settings.onDidChange(() => {})
    );

    return {
        dispose: () => {
            // Dispose all at once
            disposables.forEach(d => d.dispose());
        },
    };
}
```

---

## Type Definitions

Install the type definitions package for full TypeScript support:

```bash
npm install alma-plugin-api
```

Then import types:

```typescript
import type {
    PluginContext,
    PluginActivation,
    Disposable,
    Logger,
    Storage,
    SecretStorage,
    ToolsAPI,
    ToolDefinition,
    ToolContext,
    CommandsAPI,
    EventsAPI,
    HookName,
    HookHandler,
    HookInput,
    HookOutput,
    UIAPI,
    NotificationOptions,
    StatusBarItem,
    ChatAPI,
    Thread,
    Message,
    ProvidersAPI,
    Provider,
    WorkspaceAPI,
    SettingsAPI,
    I18nAPI,
} from 'alma-plugin-api';
```

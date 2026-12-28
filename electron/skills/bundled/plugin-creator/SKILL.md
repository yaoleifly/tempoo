---
name: plugin-creator
description: Guide users step-by-step to design, scaffold, install, reload, test, and debug custom Alma plugins (AI tools, commands, status bar items, lifecycle hooks, themes, or custom model providers) from natural language. Use when the user wants to create, build, modify, or debug an Alma plugin.
allowed-tools:
  - Bash
  - Read
  - Write
  - Edit
  - Glob
  - Grep
description-zh: "用自然语言一步步引导设计、生成、安装、热重载与调试自定义 Alma 插件（AI 工具、命令、状态栏、钩子、主题或自定义模型服务商）"
description-ja: "自然言語からカスタム Alma プラグイン（AI ツール・コマンド・ステータスバー・フック・テーマ・プロバイダー）を対話的に設計・生成・インストール・検証する"
---

# Alma Plugin Creator

Guide the user from a natural-language idea to a working, verified Alma plugin installed and running in their local Alma instance.

## 1. Plugin vs. Skill — Pick the Right Mechanism First

Before writing code, check whether the user actually needs a **Plugin** or a lighter **Skill**:

- **Use a Skill** (`~/.config/alma/skills/<name>/SKILL.md`) when the need is mainly prompt instructions, workflow guidance, or wrapping an existing CLI / script.
- **Use a Plugin** (`~/.config/alma/plugins/<id>/`) when the user wants:
  - **Custom AI tools** (`type: "tool"`) registered directly into every turn (`context.tools.register`)
  - **Status bar items, interactive commands, input boxes, quick picks, notifications** (`type: "ui"`)
  - **Lifecycle hooks** (`type: "transform"` / `"integration"`) intercepting messages, system prompts, model params, tool execution, or thread events (`context.events.on`)
  - **Custom color themes** (`type: "theme"`, declarative via `manifest.json` or via `context.ui.theme.register`)
  - **Custom AI model providers / OAuth bridges** (`type: "provider"`, `context.providers.register`)
  - **Multiple capabilities combined** (`type: "composite"` or an array like `["tool", "ui"]`)

If a Skill is clearly a better fit, say so briefly and offer either path.

## 2. Guided Discovery (Keep It Short)

If the user's goal is still open-ended, ask **2–4 concise, concrete questions** before scaffolding (skip anything they already answered):
1. **What should it do?** (the concrete trigger and visible outcome)
2. **How should it surface?** (AI tool, slash/palette command, status bar widget, automatic lifecycle hook, color theme, or custom model provider)
3. **Any settings or secrets needed?** (API keys → `context.storage.secrets`; user-editable options → `manifest.contributes.configuration` + `context.settings`)
4. **Install scope:** Global (`~/.config/alma/plugins/<id>/`, default — available everywhere) or workspace-local (`<workspace>/.alma/plugins/<id>/`)?

Confirm a short 3–5 line design plan (plugin ID, files, permissions, how we will test it), then build it directly.

## 3. Authoritative Alma Plugin Contract

### Directory & Loading Rules
- **Global plugins directory:** `~/.config/alma/plugins/<plugin-id>/` (overrideable via `ALMA_PLUGINS_DIR`; verify the live path with `curl -sS "http://127.0.0.1:${ALMA_PORT:-23001}/api/plugins-path"`).
- **Workspace-local plugins directory:** `<workspace>/.alma/plugins/<plugin-id>/`.
- **Automatic TypeScript compilation:** Alma compiles `.ts` entry points automatically using its bundled Bun runtime (`bun build --target node --format esm --external electron --external zod`). You do **not** need `tsc` or a build step for single- or multi-file TypeScript plugins. The build cache invalidates automatically when any `.ts`/`.tsx`/`.js`/`.mjs`/`.cjs`/`.json` file inside the plugin directory changes.
- **Zero-dependency tools:** `context.tools.register` accepts **plain JSON Schema** objects directly (as well as Zod schemas). Prefer plain JSON Schema so the plugin needs **zero `npm install`** and no `node_modules`.
- **Entry point export:** Export `export async function activate(context)` (or `export default async function activate(context)`). Return `{ dispose() { ... } }` (sync or async; awaited up to 5 s on disable, reload, update, or uninstall) and dispose every registered tool, command, hook, status bar item, timer, and theme.

### `manifest.json` Schema (Validated with Zod at Load)
Required fields:
- `id`: unique identifier matching `/^[@a-z0-9-_./]+$/i` (use kebab-case, e.g. `"my-plugin"`)
- `name`: human-readable display name
- `version`: semver string (e.g. `"1.0.0"`)
- `description`: short description
- `author`: string or `{ "name": "...", "email": "...", "url": "..." }`
- `main`: entry file (e.g. `"main.ts"` or `"main.js"`)
- `engines`: `{ "alma": ">=0.1.0" }`
- `type`: one of (or array of) `"tool" | "ui" | "theme" | "provider" | "transform" | "integration" | "composite"`

Optional fields:
- `permissions`: array of required permissions:
  - `"tools:register"` (**required** to call `context.tools.register`, otherwise activation throws!)
  - `"channels:register"` (**required** to call `context.channels.register`)
  - `"notifications"`
  - `"network:fetch"`, `"network:localhost"`, `"network:domain:<host>"`
  - `"filesystem:read"`, `"filesystem:write"`, `"filesystem:delete"`, `"filesystem:path:<path>"`
  - `"shell:execute"`, `"process:spawn"`
  - `"clipboard:read"`, `"clipboard:write"`, `"system:openExternal"`
  - `"chat:read"`, `"chat:write"`, `"settings:read"`, `"settings:write"`, `"providers:manage"`, `"ui:webview"`
- `activationEvents`: e.g. `["onStartup"]`
- `contributes`:
  - `tools`: `[{ id, name, description }]`
  - `commands`: `[{ id, title, icon?, category? }]`
  - `themes`: `[{ id, label, type: "dark" | "light", colors: { background, foreground, primary, secondary?, accent?, muted?, border?, error?, ... } }]`
  - `providers`: `[{ id, name, icon?, authType?: "api-key" | "oauth" | "none" }]`
  - `configuration`: `{ title, properties: { "<key>": { type: "string"|"number"|"boolean"|"array"|"object", default?, description?, enum?, minimum?, maximum? } } }`
- Metadata: `icon`, `homepage`, `repository`, `license`, `keywords`

### `PluginContext` APIs
- **Info:** `id`, `extensionPath`, `storagePath`, `globalStoragePath`
- **Logger:** `context.logger.info / warn / error / debug`
- **Storage:**
  - `context.storage.local` / `context.storage.workspace`: `get(key, default?)`, `set(key, val)`, `delete(key)`, `keys()`, `clear()` (all async)
  - `context.storage.secrets`: `get(key)`, `set(key, val)`, `delete(key)` (encrypted, async)
- **Settings** (paired with `manifest.contributes.configuration`):
  - `context.settings.get(key, default?)`, `await context.settings.update(key, value)`, `context.settings.onDidChange(cb)`
- **Tools** (requires `"tools:register"` permission):
  - `context.tools.register(toolId, { description, parameters, outputSafetyMode?, execute(params, ctx) })` → returns `Disposable`
  - Internal ID becomes `${plugin.id}.${toolId}`; exposed to models as `plugin--<pluginId>--<toolId>`.
  - `outputSafetyMode`: optional `'exact' | 'compact' | 'passthrough'`.
- **Commands:**
  - `context.commands.register(cmdId, handler | { handler, title?, description? })` → registered as `${plugin.id}.${cmdId}`.
  - `context.commands.execute(id, ...args)`.
- **UI** (rendered natively in Alma Desktop via `/ws/plugins`):
  - `context.ui.showNotification(message, { type?: 'info' | 'success' | 'warning' | 'error', duration? })`
  - `context.ui.showWarning(message)` / `context.ui.showError(message)`
  - `await context.ui.showInputBox({ title?, prompt?, placeholder?, value?, password? })`
  - `await context.ui.showQuickPick([{ label, description?, detail?, value }], { title?, placeholder?, canSelectMany? })` → the picked `value`, or with `canSelectMany: true` an array of the checked values (`undefined` when cancelled)
  - `await context.ui.showConfirmDialog(message, { title?, confirmLabel?, cancelLabel? })`
  - `await context.ui.withProgress({ title, cancellable? }, async (progress, token) => ...)`
  - `const item = context.ui.createStatusBarItem({ id, alignment: 'left' | 'right', priority? })` → set `item.text`, `item.tooltip`, `item.command = '<pluginId>.<cmdId>'`, call `item.show()`. The item is drawn **in the chat composer's tools row** (under the message box, beside the context gauge), and clicking it runs `item.command`. `item.icon` takes SVG markup, drawn before the text.
  - `context.ui.createToolbarButton({ id, icon, tooltip, onClick?: ({ threadId }) => ..., command?, priority? })` → an icon button in the same row, shown at once in every conversation. `icon` is SVG markup (`currentColor` follows the theme; an emoji or a file path throws). Returns `{ icon, tooltip, show(), hide(), dispose() }`.
  - `context.ui.createPanel({ id, title, icon?, html? })` → the plugin's own page in a tab of the side dock: `{ title, icon, html, show(), hide(), toggle(), postMessage(msg), onMessage(handler), dispose() }`. In the page, `alma.postMessage(msg)` and `alma.onMessage(handler)` are the other end. See template B3.
  - `await context.ui.openExternal(url)`
  - `await context.ui.startOAuthFlow({ authUrl, callbackPort, callbackPath?, timeout?, corsOrigins? })`
  - `context.ui.theme.register({ name, displayName, type: 'dark' | 'light', colors, description? })`
- **Chat (read/create):** `context.chat.listThreads()`, `getThread(id)`, `getActiveThread()`, `createThread({ title?, model? })`, `getMessages(threadId)`
- **Channels** (requires `"channels:register"`): carry the chats of a network Alma doesn't connect itself (QQ through OneBot, IRC, …) to the user's bots: text, pictures, files, voice and video.
  - `const ch = context.channels.register({ id, name, maxLength?, async send({ account?, chatId, kind, text, replyTo? }) {…} })` → `ch.receive({ id, account?, chatId, chatName?, kind: 'private' | 'group', sender: { id, name? }, text, mentioned? })`, which resolves to `'queued' | 'waiting' | 'ignored' | 'duplicate' | 'busy'`, and `ch.dispose()`.
  - Files: pass `attachments: [{ kind: 'image' | 'file' | 'voice' | 'video', name?, mime?, size?, and one of url, read(), data, path }]` to `receive` (`text` may then be left out); prefer `read` or `url`, they are used only when the message will be answered. To let Alma send files, declare `accepts: ['image', …]` and `maxBytes?` in `register`; `send` then gets `attachments: [{ kind, name, mime, size, path, read() }]`, and `text` is `''` for a file alone. Without `accepts` the channel stays text only.
  - Alma may call `send` without a message before it (scheduled tasks, `alma send`), always to a chat the user allowed.
  - Don't build allow lists, sessions, dedupe or bot choice into the plugin: the user allows each chat and picks its bot in Settings → Channels → Plugins. Nobody is answered before that, so tell the user to send a first message and allow the chat there.
  - A complete OneBot 11 (QQ) plugin is in the docs: https://alma.now/docs/plugins/api-reference#channels-api
- **Lifecycle Hooks** (`context.events.on(hookName, (input, output) => ...)`):
  - Chat: `'chat.message.willSend'`, `'chat.message.didReceive'`, `'chat.subagent.didComplete'`, `'chat.system.transform'`, `'chat.params.transform'`
    - `chat.system.transform`, before each reply: `input` is `{ threadId, systemPrompt, model, providerId }`; set `output.systemPrompt`. Append rather than replace, and keep the added text the same from one message to the next: a prompt that changes every time loses the provider's prompt cache.
    - `chat.params.transform`, before each reply: `input.params` holds `maxTokens` (the model's own limit); set `output.params` to any of `{ temperature, topP, topK, maxTokens }`. What you leave out keeps its value. Not called for ACP agents.
    - With several handlers, each one's `input` holds what the one before it left. A handler that throws changes nothing.
  - Tools: `'tool.willExecute'`, `'tool.didExecute'`, `'tool.onError'`
  - Permissions & UI: `'permission.request'`, `'artifact.willRender'`, `'theme.willChange'`
  - App & Threads: `'app.ready'`, `'app.willQuit'`, `'thread.created'`, `'thread.deleted'`, `'thread.activated'`
  - Providers: `'provider.authenticate'`, `'provider.models.transform'`
- **Custom Providers:** `context.providers.register({ id, name, authType, sdkType?, isAuthenticated, authenticate?, logout?, getModels, fetchModels?, getSDKConfig })` (`sdkType`: `'openai' | 'openai-compatible' | 'google' | 'anthropic'`).
- **Workspace:** `context.workspace.rootPath`, `workspaceFolders`, `readFile`, `writeFile`, `stat`, `readDirectory`, `createFileSystemWatcher`.

## 4. Minimal Starter Templates

### A. Zero-Dependency AI Tool Plugin
`manifest.json`:
```json
{
  "id": "my-tool-plugin",
  "name": "My Tool Plugin",
  "version": "1.0.0",
  "description": "Adds a custom AI tool to Alma",
  "author": "You",
  "main": "main.ts",
  "engines": { "alma": ">=0.1.0" },
  "type": "tool",
  "permissions": ["tools:register"],
  "activationEvents": ["onStartup"],
  "contributes": {
    "tools": [
      { "id": "lookup", "name": "Lookup", "description": "Look up a value" }
    ]
  }
}
```
`main.ts`:
```ts
export async function activate(context: any) {
    const tool = context.tools.register('lookup', {
        description: 'Look up a value by key',
        parameters: {
            type: 'object',
            properties: {
                query: { type: 'string', description: 'Query text' },
            },
            required: ['query'],
        },
        execute: async (params: { query: string }) => {
            context.logger.info(`lookup called with: ${params.query}`);
            return { ok: true, query: params.query };
        },
    });

    return {
        dispose() {
            tool.dispose();
        },
    };
}
```

### B. Status Bar + Interactive Command UI Plugin
```ts
export async function activate(context: any) {
    const item = context.ui.createStatusBarItem({ id: 'status', alignment: 'right', priority: 10 });
    item.text = 'Ready';
    item.tooltip = 'Click to run action';
    item.command = `${context.id}.run`;
    item.show();

    const cmd = context.commands.register('run', {
        title: 'Run Action',
        description: 'Prompt for input and update status bar',
        handler: async () => {
            const input = await context.ui.showInputBox({ title: 'Run Action', placeholder: 'Enter text' });
            if (input === undefined) return { cancelled: true };
            item.text = input;
            context.ui.showNotification(`Updated: ${input}`, { type: 'success' });
            return { text: input };
        },
    });

    return {
        dispose() {
            cmd.dispose();
            item.dispose();
        },
    };
}
```

### B2. A Picker in the Composer (accounts, targets, presets)
A plugin **can** put its own picker in the input box, like the model picker: a status bar item in the composer opens a quick pick, the choice is kept in storage and read when a message is sent. Never tell the user this is impossible or must go through a browser.
```ts
export async function activate(context: any) {
    const accounts = [{ label: 'Weibo', value: 'weibo' }, { label: 'X', value: 'x' }];
    const item = context.ui.createStatusBarItem({ id: 'accounts', alignment: 'left', priority: 10 });
    const show = (picked: string[]) => {
        item.text = picked.length ? `Publish: ${picked.length}` : 'Publish: none';
        item.tooltip = picked.join(', ') || 'Pick accounts';
    };
    item.command = `${context.id}.pickAccounts`;
    show(await context.storage.local.get('accounts', []));
    item.show();

    const cmd = context.commands.register('pickAccounts', async () => {
        const picked = await context.ui.showQuickPick(accounts, { title: 'Publish to', canSelectMany: true });
        if (picked === undefined) return;
        await context.storage.local.set('accounts', picked);
        show(picked);
    });
    // The plugin's tools (or a 'chat.message.willSend' hook) read the choice.
    const tool = context.tools.register('publish', {
        description: 'Publish text to the accounts picked in the composer',
        parameters: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
        execute: async ({ text }: any) => ({ accounts: await context.storage.local.get('accounts', []), text }),
    });
    return { dispose() { cmd.dispose(); tool.dispose(); item.dispose(); } };
}
```

### B3. A Toolbar Button That Opens the Plugin's Own Panel
For anything a quick pick can't show (a list to edit, a form, a dashboard), give the plugin a page of its own. No local web server and no browser window is needed.
```ts
const icon = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M4 6h16M4 12h16M4 18h10"/></svg>';
const page = `
<style>li { border-bottom: 1px solid var(--alma-border); padding: 6px 0; }</style>
<input id="text" placeholder="New note">
<ul id="list"></ul>
<script>
    const text = document.getElementById('text');
    text.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter' || !text.value) return;
        alma.postMessage({ type: 'add', text: text.value });
        text.value = '';
    });
    alma.onMessage((notes) => {
        document.getElementById('list').replaceChildren(...notes.map((note) => {
            const li = document.createElement('li');
            li.textContent = note;
            return li;
        }));
    });
    alma.postMessage({ type: 'ready' });
</script>`;

export async function activate(context: any) {
    const panel = context.ui.createPanel({ id: 'notes', title: 'Notes', icon, html: page });
    const sub = panel.onMessage(async (msg: any) => {
        const notes = await context.storage.local.get('notes', []);
        if (msg.type === 'add') {
            notes.push(msg.text);
            await context.storage.local.set('notes', notes);
        }
        panel.postMessage(notes);
    });
    const button = context.ui.createToolbarButton({ id: 'notes', icon, tooltip: 'Notes', onClick: () => panel.toggle() });
    return { dispose() { sub.dispose(); button.dispose(); panel.dispose(); } };
}
```
Rules for the page:
- It asks the plugin for its state when it loads (`ready` above): it may load again, or be open in a second window.
- It has no `localStorage`; the plugin keeps the state in `context.storage`.
- Update it with `postMessage`. Setting `panel.html` loads the page again and loses what was typed. Keep the HTML small (Windows takes about 2 MB at most) and send large data as messages.
- Use the theme's colours: `--alma-background`, `--alma-foreground`, `--alma-card`, `--alma-muted`, `--alma-muted-foreground`, `--alma-primary`, `--alma-primary-foreground`, `--alma-accent`, `--alma-border`, `--alma-destructive`.
- The button and the panel show in a conversation in Alma Desktop, not on the new-chat page or on phones.

### C. Lifecycle Hook Plugin
```ts
export async function activate(context: any) {
    const sub = context.events.on('chat.system.transform', async (input: any, output: any) => {
        const extra = context.settings.get('extraInstruction', '');
        if (extra) {
            output.systemPrompt = `${input.systemPrompt}\n\n${extra}`;
        }
    });
    return { dispose() { sub.dispose(); } };
}
```

### D. Declarative Theme Plugin (No Extra Code Needed)
Set `"type": "theme"`, declare `contributes.themes` in `manifest.json`, and keep a minimal `main.js`:
```js
export async function activate() {
    return { dispose() {} };
}
```
Alma automatically registers every theme in `manifest.contributes.themes` on activation.

## 5. Live Load, Verify & Iterate

After writing `manifest.json` and `main.ts` / `main.js` into `~/.config/alma/plugins/<plugin-id>/` (or `<workspace>/.alma/plugins/<plugin-id>/`), **always load and verify it against the running Alma server** before telling the user it's done:

```bash
BASE="http://127.0.0.1:${ALMA_PORT:-23001}"

# 1. Reload all plugins from disk and activate enabled ones
curl -fsS -X POST "$BASE/api/plugins/refresh" | head -c 500

# 2. Check the new plugin's exact status and confirm no activation error
curl -fsS "$BASE/api/plugins/<plugin-id>"
```

Check that the JSON shows `"status": "enabled"` and `"enabled": true` with no `"error"` field. Then run targeted verification matching the plugin's type:
- **Commands:** `curl -fsS "$BASE/api/plugins/commands"` (verify `<plugin-id>.<cmd>` appears). For non-interactive commands, smoke-test with `curl -fsS -X POST "$BASE/api/plugins/execute-command" -H 'Content-Type: application/json' -d '{"commandId":"<plugin-id>.<cmd>","args":[]}'`.
- **Status bar:** `curl -fsS "$BASE/api/plugins/ui-host"` (verify the item appears in `statusBar.items`).
- **Themes:** `curl -fsS "$BASE/api/plugin-themes"` (verify the theme appears in `themes`).
- **Tools:** Note that plugin tools become available on the next turn (check `status: "enabled"` and verify `"tools:register"` is granted in `permissions`).

If activation fails (`status: "error"`), read the `error` field in `GET /api/plugins/<plugin-id>`, fix the code or manifest, re-run `POST /api/plugins/refresh`, and re-verify until green.

## 6. Handoff to the User

Once verified, give a concise summary:
- Installed directory path and files created
- How to try it immediately (command, tool prompt, status bar item, theme picker, or settings)
- Where to toggle, configure, or uninstall it (`Settings → Plugins`)
- How to share it later (push the plugin folder to a GitHub repo so others can install it via `Settings → Plugins → Install → GitHub URL`)

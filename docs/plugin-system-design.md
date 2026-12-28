# Alma Plugin System Design

## Overview

This document outlines the design for Alma's plugin system. Because Alma is a GUI application, its plugin system is designed to be more powerful and user-friendly than TUI-based alternatives like OpenCode, with support for:

- **UI Extensions**: React components, settings panels, sidebar items, toolbar buttons
- **Tool Extensions**: Custom AI tools with visual feedback
- **Theme Extensions**: Complete theme customization
- **Hook System**: Intercept and modify behavior at multiple points
- **Visual Plugin Management**: Built-in plugin marketplace and manager

## Design Principles

1. **Type Safety**: Full TypeScript support with type inference
2. **Hot Reload**: Plugins can be enabled/disabled without restart
3. **Trust**: Plugins are not sandboxed. They run inside Alma's server process with the user's own access, so install only plugins you trust (see §6)
4. **User-Friendly**: Visual management UI, no command-line required
5. **Progressive Enhancement**: Core features work without plugins

---

## 1. Plugin Architecture

### 1.1 Plugin Types

```typescript
type PluginType =
  | 'tool'        // Adds AI tools
  | 'ui'          // Adds UI components
  | 'theme'       // Adds visual themes
  | 'provider'    // Adds AI providers
  | 'transform'   // Transforms messages/responses
  | 'integration' // External service integrations
  | 'composite'   // Combines multiple types
```

### 1.2 Plugin Sources

| Source | Location | Example |
|--------|----------|---------|
| Local File | `.alma/plugins/*.ts` | Custom user plugins |
| Global | `~/.config/alma/plugins/` | Shared across projects |
| NPM Package | `@alma-plugins/*` | Published packages |
| URL | `https://...` | Remote plugins |
| Marketplace | Built-in | Official & community plugins |

### 1.3 Plugin Directory Structure

```
my-plugin/
├── manifest.json          # Plugin metadata & configuration
├── src/
│   ├── index.ts          # Main entry point
│   ├── tools/            # Custom tools
│   ├── components/       # React components
│   ├── hooks/            # Hook implementations
│   └── settings/         # Settings UI
├── assets/               # Icons, images
├── locales/              # i18n translations
│   ├── en.json
│   └── zh.json
└── package.json          # NPM dependencies
```

---

## 2. Plugin Manifest

### 2.1 manifest.json Schema

```typescript
interface PluginManifest {
  // Required fields
  id: string                    // Unique identifier (e.g., "@yetone/code-runner")
  name: string                  // Display name
  version: string               // Semver version
  description: string           // Short description
  author: string | Author       // Author info
  main: string                  // Entry point file

  // Optional metadata
  icon?: string                 // Icon path or URL
  homepage?: string             // Plugin homepage
  repository?: string           // Git repository
  license?: string              // SPDX license identifier
  keywords?: string[]           // Searchable tags

  // Engine compatibility
  engines: {
    alma: string                // Required Alma version (semver range)
    node?: string               // Node.js version (optional)
  }

  // Plugin capabilities
  type: PluginType | PluginType[]

  // Permissions required
  permissions: PluginPermission[]

  // Extension points
  contributes?: {
    // Tools for AI models
    tools?: ToolContribution[]

    // UI components
    components?: {
      // Sidebar items
      sidebar?: SidebarContribution[]
      // Settings panels
      settingsPanels?: SettingsPanelContribution[]
      // Toolbar buttons
      toolbar?: ToolbarContribution[]
      // Context menu items
      contextMenus?: ContextMenuContribution[]
      // Artifact renderers
      artifactRenderers?: ArtifactRendererContribution[]
      // Status bar items
      statusBar?: StatusBarContribution[]
    }

    // Themes
    themes?: ThemeContribution[]

    // AI providers
    providers?: ProviderContribution[]

    // Keyboard shortcuts
    keybindings?: KeybindingContribution[]

    // Commands (callable actions)
    commands?: CommandContribution[]

    // Configuration schema
    configuration?: ConfigurationSchema

    // Localization
    locales?: string[]
  }

  // Plugin dependencies
  dependencies?: {
    [pluginId: string]: string  // version range
  }

  // Activation events
  activationEvents?: ActivationEvent[]
}
```

### 2.2 Example Manifest

```json
{
  "id": "@alma-plugins/code-runner",
  "name": "Code Runner",
  "version": "1.0.0",
  "description": "Execute code snippets in various languages",
  "author": {
    "name": "Yetone",
    "email": "yetone@example.com"
  },
  "main": "dist/index.js",
  "icon": "assets/icon.svg",
  "engines": {
    "alma": ">=1.0.0"
  },
  "type": ["tool", "ui"],
  "permissions": [
    "filesystem:read",
    "shell:execute",
    "network:localhost"
  ],
  "contributes": {
    "tools": [{
      "id": "runCode",
      "name": "Run Code",
      "description": "Run a code snippet"
    }],
    "components": {
      "toolbar": [{
        "id": "runCodeButton",
        "icon": "play",
        "tooltip": "Run selected code",
        "command": "code-runner.run"
      }],
      "artifactRenderers": [{
        "id": "codeOutput",
        "mimeTypes": ["application/x-code-output"],
        "component": "CodeOutputRenderer"
      }]
    },
    "commands": [{
      "id": "code-runner.run",
      "title": "Run Code"
    }],
    "keybindings": [{
      "command": "code-runner.run",
      "key": "cmd+enter",
      "when": "editorFocus && hasSelection"
    }],
    "configuration": {
      "title": "Code Runner",
      "properties": {
        "codeRunner.defaultLanguage": {
          "type": "string",
          "default": "javascript",
          "enum": ["javascript", "python", "rust", "go"],
          "description": "Default language for code execution"
        },
        "codeRunner.timeout": {
          "type": "number",
          "default": 30000,
          "description": "Execution timeout in milliseconds"
        }
      }
    }
  },
  "activationEvents": [
    "onCommand:code-runner.run",
    "onLanguage:javascript",
    "onLanguage:python"
  ]
}
```

---

## 3. Plugin API

### 3.1 Plugin Entry Point

```typescript
import type { PluginContext, PluginActivation } from '@alma/plugin-api'

// Main export - called when plugin activates
export async function activate(ctx: PluginContext): Promise<PluginActivation> {
  // Initialize plugin
  const disposables: Disposable[] = []

  // Register tools
  disposables.push(
    ctx.tools.register('myTool', {
      description: 'My custom tool',
      parameters: z.object({
        input: z.string()
      }),
      execute: async (params) => {
        return { result: `Processed: ${params.input}` }
      }
    })
  )

  // Register commands
  disposables.push(
    ctx.commands.register('myPlugin.doSomething', async () => {
      ctx.ui.showNotification('Hello from plugin!')
    })
  )

  // Subscribe to events
  disposables.push(
    ctx.events.on('chat.message.created', async (event) => {
      console.log('New message:', event.message)
    })
  )

  return {
    // Cleanup function
    dispose: () => {
      disposables.forEach(d => d.dispose())
    }
  }
}

// Optional - called when plugin deactivates
export async function deactivate(): Promise<void> {
  // Cleanup
}
```

### 3.2 PluginContext API

```typescript
interface PluginContext {
  // Plugin info
  readonly id: string
  readonly extensionPath: string
  readonly storagePath: string
  readonly globalStoragePath: string

  // Logging
  readonly logger: Logger

  // Storage APIs
  readonly storage: {
    local: Storage      // Plugin-specific storage
    workspace: Storage  // Workspace-specific storage
    secrets: SecretStorage // Encrypted secrets
  }

  // Tool registration
  readonly tools: ToolRegistry

  // Command registration
  readonly commands: CommandRegistry

  // Event system
  readonly events: EventEmitter

  // UI APIs
  readonly ui: {
    // Notifications
    showNotification(message: string, options?: NotificationOptions): void
    showError(message: string): void
    showWarning(message: string): void

    // Dialogs
    showQuickPick<T>(items: QuickPickItem<T>[], options?: QuickPickOptions): Promise<T | undefined>
    showInputBox(options?: InputBoxOptions): Promise<string | undefined>
    showConfirmDialog(message: string, options?: ConfirmOptions): Promise<boolean>

    // Progress
    withProgress<T>(options: ProgressOptions, task: ProgressTask<T>): Promise<T>

    // Status bar
    createStatusBarItem(options: StatusBarItemOptions): StatusBarItem

    // Webview panels
    createWebviewPanel(viewType: string, title: string, options?: WebviewOptions): WebviewPanel

    // Sidebar views
    registerTreeDataProvider(viewId: string, provider: TreeDataProvider): Disposable

    // Theme access
    readonly theme: {
      current: Theme
      onChange: Event<Theme>
    }
  }

  // Chat APIs
  readonly chat: {
    // Send messages
    sendMessage(threadId: string, content: string): Promise<Message>

    // Stream responses
    streamResponse(threadId: string, options: StreamOptions): AsyncIterable<ResponseChunk>

    // Thread management
    getThread(id: string): Promise<Thread | undefined>
    getActiveThread(): Promise<Thread | undefined>
    createThread(options?: ThreadOptions): Promise<Thread>

    // Message hooks
    onWillSendMessage: Event<WillSendMessageEvent>
    onDidReceiveResponse: Event<DidReceiveResponseEvent>
  }

  // Provider APIs
  readonly providers: {
    list(): Promise<Provider[]>
    get(id: string): Promise<Provider | undefined>
    register(provider: ProviderDefinition): Disposable
  }

  // Workspace APIs
  readonly workspace: {
    readonly rootPath: string | undefined
    readonly workspaceFolders: WorkspaceFolder[]

    // File system
    readFile(path: string): Promise<Uint8Array>
    writeFile(path: string, content: Uint8Array): Promise<void>
    stat(path: string): Promise<FileStat>
    readDirectory(path: string): Promise<[string, FileType][]>

    // File watching
    createFileSystemWatcher(pattern: string): FileSystemWatcher
  }

  // Settings APIs
  readonly settings: {
    get<T>(key: string): T | undefined
    get<T>(key: string, defaultValue: T): T
    update(key: string, value: any): Promise<void>
    onDidChange: Event<SettingsChangeEvent>
  }

  // Terminal APIs
  readonly terminal: {
    create(options?: TerminalOptions): Terminal
    onDidOpenTerminal: Event<Terminal>
    onDidCloseTerminal: Event<Terminal>
  }

  // Authentication
  readonly auth: {
    getSession(providerId: string, scopes: string[]): Promise<AuthSession | undefined>
    login(providerId: string, scopes: string[]): Promise<AuthSession>
  }

  // i18n
  readonly i18n: {
    t(key: string, params?: Record<string, any>): string
    locale: string
    onDidChangeLocale: Event<string>
  }
}
```

---

## 4. Hook System

### 4.1 Available Hooks

```typescript
interface PluginHooks {
  // ===== Chat Lifecycle Hooks =====

  // Before message is sent to model
  'chat.message.willSend': {
    input: { threadId: string; message: Message; model: string }
    output: { message?: Message; cancel?: boolean }
  }

  // After response is received
  'chat.message.didReceive': {
    input: { threadId: string; message: Message; response: Response }
    output: { response?: Response }
  }

  // Transform system prompt
  'chat.system.transform': {
    input: { threadId: string; systemPrompt: string; model: string }
    output: { systemPrompt?: string }
  }

  // Transform model parameters
  'chat.params.transform': {
    input: { model: string; params: ModelParams }
    output: { params?: ModelParams }
  }

  // ===== Tool Lifecycle Hooks =====

  // Before tool execution
  'tool.willExecute': {
    input: { tool: string; args: any; context: ToolContext }
    output: { args?: any; cancel?: boolean }
  }

  // After tool execution
  'tool.didExecute': {
    input: { tool: string; args: any; result: any; duration: number }
    output: { result?: any }
  }

  // Tool error handling
  'tool.onError': {
    input: { tool: string; args: any; error: Error }
    output: { result?: any; rethrow?: boolean }
  }

  // ===== Permission Hooks =====

  // Permission request
  'permission.request': {
    input: { permission: Permission; context: PermissionContext }
    output: { decision?: 'allow' | 'deny' | 'ask' }
  }

  // ===== UI Hooks =====

  // Before artifact render
  'artifact.willRender': {
    input: { artifact: Artifact; mimeType: string }
    output: { artifact?: Artifact; renderer?: string }
  }

  // Theme change
  'theme.willChange': {
    input: { from: Theme; to: Theme }
    output: { theme?: Theme }
  }

  // ===== Lifecycle Hooks =====

  // App startup
  'app.ready': {
    input: { version: string }
    output: void
  }

  // Before app quit
  'app.willQuit': {
    input: {}
    output: { cancel?: boolean }
  }

  // Thread created
  'thread.created': {
    input: { thread: Thread }
    output: void
  }

  // Thread deleted
  'thread.deleted': {
    input: { threadId: string }
    output: void
  }

  // ===== Provider Hooks =====

  // Provider authentication
  'provider.authenticate': {
    input: { providerId: string; method: AuthMethod }
    output: { credentials?: Credentials }
  }

  // Model list transformation
  'provider.models.transform': {
    input: { providerId: string; models: Model[] }
    output: { models?: Model[] }
  }
}
```

### 4.2 Hook Registration

```typescript
// Single hook
ctx.events.on('chat.message.willSend', async (input, output) => {
  // Modify message before sending
  if (input.message.content.includes('secret')) {
    output.cancel = true
    ctx.ui.showWarning('Message contains sensitive content')
  }
})

// Hook with priority
ctx.events.on('tool.willExecute', async (input, output) => {
  // Log all tool executions
  ctx.logger.info(`Tool ${input.tool} executing with args:`, input.args)
}, { priority: 100 }) // Higher priority runs first

// One-time hook
ctx.events.once('app.ready', async () => {
  // Initialize on first app ready
})
```

---

## 5. UI Extension Points

### 5.1 Sidebar Extensions

```typescript
// Register a sidebar view
ctx.ui.registerTreeDataProvider('myPlugin.explorer', {
  getTreeItem(element: MyItem): TreeItem {
    return {
      label: element.name,
      collapsibleState: element.hasChildren
        ? TreeItemCollapsibleState.Collapsed
        : TreeItemCollapsibleState.None,
      command: {
        command: 'myPlugin.openItem',
        arguments: [element]
      },
      iconPath: element.icon
    }
  },

  getChildren(element?: MyItem): MyItem[] {
    if (!element) {
      return this.getRootItems()
    }
    return element.children
  },

  // Optional refresh event
  onDidChangeTreeData: this.refreshEmitter.event
})
```

### 5.2 Settings Panel Extensions

```typescript
// Manifest contributes
{
  "contributes": {
    "components": {
      "settingsPanels": [{
        "id": "myPlugin.settings",
        "title": "My Plugin",
        "icon": "settings",
        "component": "SettingsPanel",
        "order": 100
      }]
    }
  }
}

// React component export
export function SettingsPanel() {
  const [config, setConfig] = usePluginConfig()

  return (
    <div className="space-y-4">
      <div className="space-y-2">
        <Label>API Key</Label>
        <Input
          type="password"
          value={config.apiKey}
          onChange={(e) => setConfig({ apiKey: e.target.value })}
        />
      </div>
      <div className="flex items-center space-x-2">
        <Switch
          checked={config.enabled}
          onCheckedChange={(checked) => setConfig({ enabled: checked })}
        />
        <Label>Enable feature</Label>
      </div>
    </div>
  )
}
```

### 5.3 Artifact Renderers

```typescript
// Register custom artifact renderer
{
  "contributes": {
    "components": {
      "artifactRenderers": [{
        "id": "myPlugin.mermaidRenderer",
        "mimeTypes": ["text/x-mermaid", "application/vnd.mermaid"],
        "component": "MermaidRenderer",
        "displayName": "Mermaid Diagram"
      }]
    }
  }
}

// React component
export function MermaidRenderer({ content, theme }: ArtifactRendererProps) {
  const svgRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    mermaid.initialize({ theme: theme === 'dark' ? 'dark' : 'default' })
    mermaid.render('mermaid-svg', content).then(({ svg }) => {
      if (svgRef.current) {
        svgRef.current.innerHTML = svg
      }
    })
  }, [content, theme])

  return <div ref={svgRef} className="mermaid-container" />
}
```

### 5.4 Toolbar Extensions

```typescript
{
  "contributes": {
    "components": {
      "toolbar": [{
        "id": "myPlugin.actionButton",
        "icon": "wand-2",
        "tooltip": "Enhance message",
        "command": "myPlugin.enhance",
        "when": "chatInputHasContent"
      }]
    }
  }
}
```

### 5.5 Context Menu Extensions

```typescript
{
  "contributes": {
    "components": {
      "contextMenus": [{
        "id": "myPlugin.copyAsMarkdown",
        "title": "Copy as Markdown",
        "command": "myPlugin.copyMarkdown",
        "when": "messageSelected",
        "group": "clipboard"
      }]
    }
  }
}
```

---

## 6. Permission System

### 6.1 Permission Types

```typescript
type PluginPermission =
  // File system
  | 'filesystem:read'           // Read files
  | 'filesystem:write'          // Write files
  | 'filesystem:delete'         // Delete files
  | `filesystem:path:${string}` // Specific path access

  // Shell/Process
  | 'shell:execute'             // Execute shell commands
  | 'process:spawn'             // Spawn processes

  // Network
  | 'network:fetch'             // HTTP requests
  | 'network:localhost'         // Localhost access
  | `network:domain:${string}`  // Specific domain access

  // System
  | 'clipboard:read'            // Read clipboard
  | 'clipboard:write'           // Write clipboard
  | 'notifications'             // Show notifications
  | 'system:openExternal'       // Open external URLs/apps

  // Alma-specific
  | 'chat:read'                 // Read chat history
  | 'chat:write'                // Send messages
  | 'settings:read'             // Read settings
  | 'settings:write'            // Modify settings
  | 'providers:manage'          // Manage AI providers
  | 'tools:register'            // Register custom tools
  | 'channels:register'         // Carry an outside network's chats to the user's bots
  | 'ui:webview'                // Create webview panels
```

### 6.2 How Permissions Work Today

- The permissions in a plugin's manifest are granted when it is installed. Alma does not ask first.
- A permission the manifest doesn't list is refused.
- `PUT /api/plugins/:id/permissions` grants or denies one, and a denied permission stays denied.
- They gate the plugin API (`context.*`) only. A plugin is ordinary code in Alma's server process: it can reach Node's own `fs`, `child_process` and network without going through that API.

Permissions therefore tell the user what a plugin means to use. They are not a security boundary.

---

## 7. Plugin Manager UI

### 7.1 Plugin List View

```
┌────────────────────────────────────────────────────────────┐
│  Plugins                                    ⚙️  🔍 Search  │
├────────────────────────────────────────────────────────────┤
│  ┌─ Installed ─────────────────────────────────────────┐   │
│  │                                                     │   │
│  │  🔧 Code Runner                          v1.2.0    │   │
│  │     Execute code snippets                [Enabled] │   │
│  │                                                     │   │
│  │  🎨 One Dark Pro Theme                   v2.0.1    │   │
│  │     Popular VS Code theme port           [Enabled] │   │
│  │                                                     │   │
│  │  📊 Token Counter                        v1.0.0    │   │
│  │     Display token usage stats           [Disabled] │   │
│  │                                                     │   │
│  └─────────────────────────────────────────────────────┘   │
│                                                            │
│  ┌─ Marketplace ───────────────────────────────────────┐   │
│  │                                                     │   │
│  │  🚀 Featured                                        │   │
│  │  ┌─────────┐ ┌─────────┐ ┌─────────┐               │   │
│  │  │ MCP     │ │ GitHub  │ │ Diagram │               │   │
│  │  │ Tools   │ │ Copilot │ │ Maker   │               │   │
│  │  │ ⭐ 4.8  │ │ ⭐ 4.9  │ │ ⭐ 4.7  │               │   │
│  │  └─────────┘ └─────────┘ └─────────┘               │   │
│  │                                                     │   │
│  │  Browse all plugins →                               │   │
│  └─────────────────────────────────────────────────────┘   │
└────────────────────────────────────────────────────────────┘
```

### 7.2 Plugin Detail View

```
┌────────────────────────────────────────────────────────────┐
│  ← Back                                                    │
├────────────────────────────────────────────────────────────┤
│                                                            │
│  🔧 Code Runner                                            │
│  ━━━━━━━━━━━━━━                                            │
│  Execute code snippets in various languages                │
│                                                            │
│  by Yetone  •  v1.2.0  •  ⭐ 4.8 (234 ratings)            │
│  📥 12.5k installs  •  Updated 2 days ago                  │
│                                                            │
│  ┌──────────────────────────────────────────────────────┐  │
│  │  [Install]  [Configure]  [Changelog]  [Report]       │  │
│  └──────────────────────────────────────────────────────┘  │
│                                                            │
│  ## Features                                               │
│  - Run JavaScript, Python, Rust, Go                        │
│  - Integrated output display                               │
│  - Environment variable support                            │
│  - Custom runtime configuration                            │
│                                                            │
│  ## Permissions Required                                   │
│  - ⚠️ Shell execution                                      │
│  - 📁 File system read                                     │
│                                                            │
│  ## Screenshots                                            │
│  [Image carousel...]                                       │
│                                                            │
└────────────────────────────────────────────────────────────┘
```

---

## 8. Plugin Development SDK

### 8.1 Create Plugin CLI

```bash
# Create new plugin project
npx create-alma-plugin my-plugin

# Options
npx create-alma-plugin my-plugin --template tool
npx create-alma-plugin my-plugin --template ui
npx create-alma-plugin my-plugin --template theme

# Development
cd my-plugin
pnpm dev          # Start in development mode
pnpm build        # Build for production
pnpm package      # Create distributable
pnpm publish      # Publish to marketplace
```

### 8.2 Plugin Project Template

```
my-plugin/
├── manifest.json
├── package.json
├── tsconfig.json
├── src/
│   ├── index.ts
│   └── components/
│       └── SettingsPanel.tsx
├── assets/
│   └── icon.svg
├── locales/
│   ├── en.json
│   └── zh.json
└── README.md
```

### 8.3 Development Mode Features

- **Hot Reload**: Changes reflected instantly
- **DevTools Integration**: Inspect plugin state
- **Mock APIs**: Test without full Alma instance
- **Type Checking**: Real-time TypeScript errors
- **Test Runner**: Unit and integration tests

---

## 9. Plugin Lifecycle

```
┌─────────────────────────────────────────────────────────────┐
│                     Plugin Lifecycle                        │
├─────────────────────────────────────────────────────────────┤
│                                                             │
│  ┌──────────┐   ┌──────────┐   ┌──────────┐   ┌──────────┐ │
│  │  Discover │──▶│  Install │──▶│ Activate │──▶│  Running │ │
│  └──────────┘   └──────────┘   └──────────┘   └──────────┘ │
│                      │              │              │        │
│                      ▼              ▼              ▼        │
│               ┌──────────┐   ┌──────────┐   ┌──────────┐   │
│               │ Validate │   │ Load Deps│   │ Register │   │
│               └──────────┘   └──────────┘   │  Hooks   │   │
│                                             └──────────┘   │
│                                                             │
│  ┌──────────┐   ┌──────────┐                               │
│  │Deactivate│◀──│  Disable │                               │
│  └──────────┘   └──────────┘                               │
│       │                                                     │
│       ▼                                                     │
│  ┌──────────┐                                              │
│  │ Uninstall│                                              │
│  └──────────┘                                              │
│                                                             │
└─────────────────────────────────────────────────────────────┘
```

### 9.1 Lifecycle Events

```typescript
// Plugin receives these lifecycle events
export interface PluginLifecycle {
  // Called once when plugin is first installed
  onInstall?(): Promise<void>

  // Called when plugin is activated
  activate(ctx: PluginContext): Promise<PluginActivation>

  // Called when plugin is deactivated
  deactivate?(): Promise<void>

  // Called when plugin is being uninstalled
  onUninstall?(): Promise<void>

  // Called when plugin is updated
  onUpdate?(previousVersion: string): Promise<void>
}
```

---

## 10. Database Schema

```sql
-- Plugins table
CREATE TABLE plugins (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  version TEXT NOT NULL,
  description TEXT,
  author TEXT,
  icon TEXT,
  source TEXT NOT NULL,  -- 'local' | 'npm' | 'url' | 'marketplace'
  source_path TEXT,      -- Original path/URL
  manifest TEXT NOT NULL, -- JSON manifest
  enabled INTEGER DEFAULT 1,
  installed_at TEXT DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT DEFAULT CURRENT_TIMESTAMP,
  settings TEXT          -- Plugin-specific settings JSON
);

-- Plugin permissions
CREATE TABLE plugin_permissions (
  plugin_id TEXT NOT NULL,
  permission TEXT NOT NULL,
  granted INTEGER DEFAULT 0,
  granted_at TEXT,
  PRIMARY KEY (plugin_id, permission),
  FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE
);

-- Plugin state (for persistence across sessions)
CREATE TABLE plugin_state (
  plugin_id TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT,
  PRIMARY KEY (plugin_id, key),
  FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE
);
```

---

## 11. API Endpoints

```typescript
// Plugin management endpoints
GET    /api/plugins                    // List all plugins
GET    /api/plugins/:id                // Get plugin details
POST   /api/plugins                    // Install plugin
PUT    /api/plugins/:id                // Update plugin
DELETE /api/plugins/:id                // Uninstall plugin
POST   /api/plugins/:id/enable         // Enable plugin
POST   /api/plugins/:id/disable        // Disable plugin

// Plugin settings
GET    /api/plugins/:id/settings       // Get plugin settings
PUT    /api/plugins/:id/settings       // Update plugin settings

// Plugin permissions
GET    /api/plugins/:id/permissions    // Get permissions
PUT    /api/plugins/:id/permissions    // Update permissions

// Marketplace
GET    /api/marketplace/plugins        // List marketplace plugins
GET    /api/marketplace/plugins/:id    // Get marketplace plugin details
GET    /api/marketplace/search         // Search plugins
GET    /api/marketplace/featured       // Featured plugins
GET    /api/marketplace/categories     // Plugin categories

// WebSocket
/ws/plugins                            // Plugin state sync
```

---

## 12. Comparison with OpenCode

| Feature | OpenCode | Alma |
|---------|----------|------|
| **Plugin Types** | Tools, Hooks | Tools, UI, Themes, Providers, Transforms |
| **UI Extensions** | None (TUI) | Sidebar, Toolbar, Settings, Artifacts, Context Menus |
| **Plugin Discovery** | Manual | Built-in Marketplace |
| **Hot Reload** | Restart required | Live reload |
| **Settings UI** | Config files | Visual configuration panels |
| **Permission UI** | CLI prompts | Not built (see §6.2) |
| **Theme Support** | Limited | Full theme customization |
| **i18n Support** | None | Built-in localization |
| **Development Tools** | Basic | Full SDK with DevTools |
| **Distribution** | NPM/local files | Marketplace + NPM + local |

---

## 13. Implementation Phases

### Phase 1: Core Infrastructure
- [ ] Plugin loader and lifecycle management
- [ ] Manifest validation and parsing
- [ ] Permission system
- [ ] Database schema and API endpoints
- [ ] Basic tool registration

### Phase 2: Hook System
- [ ] Event emitter infrastructure
- [ ] Chat lifecycle hooks
- [ ] Tool execution hooks
- [ ] Permission hooks

### Phase 3: UI Extensions
- [ ] Sidebar extension points
- [ ] Settings panel extensions
- [ ] Toolbar extensions
- [ ] Context menu extensions

### Phase 4: Advanced Features
- [ ] Artifact renderers
- [ ] Theme system
- [ ] Provider extensions
- [ ] Webview panels

### Phase 5: Developer Experience
- [ ] Plugin SDK package
- [ ] CLI scaffolding tool
- [ ] Development mode
- [ ] Documentation

### Phase 6: Marketplace
- [ ] Marketplace backend
- [ ] Plugin discovery UI
- [ ] Rating and reviews
- [ ] Update management

---

## 14. Security Considerations

1. **No sandbox**: a plugin runs in Alma's server process and can do whatever the user's account can. Isolation is not built
2. **Permissions**: they gate Alma's plugin API only (see §6)
3. **Code Signing**: Verify plugin authenticity
4. **Content Security Policy**: Restrict webview capabilities
5. **Rate Limiting**: Prevent resource abuse
6. **Audit Logging**: Track plugin actions
7. **Update Verification**: Validate plugin updates

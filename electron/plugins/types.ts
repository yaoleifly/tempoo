import { z } from 'zod';

// ============================================================================
// Plugin Types
// ============================================================================

export type PluginType = 'tool' | 'ui' | 'theme' | 'provider' | 'transform' | 'integration' | 'composite';

export type PluginSource = 'local' | 'global' | 'npm' | 'url' | 'marketplace';

export type PluginStatus = 'installed' | 'enabled' | 'disabled' | 'error' | 'updating';

// ============================================================================
// Permission Types
// ============================================================================

export type PluginPermission =
    // File system
    | 'filesystem:read'
    | 'filesystem:write'
    | 'filesystem:delete'
    | `filesystem:path:${string}`
    // Shell/Process
    | 'shell:execute'
    | 'process:spawn'
    // Network
    | 'network:fetch'
    | 'network:localhost'
    | `network:domain:${string}`
    // System
    | 'clipboard:read'
    | 'clipboard:write'
    | 'notifications'
    | 'system:openExternal'
    // Alma-specific
    | 'chat:read'
    | 'chat:write'
    | 'settings:read'
    | 'settings:write'
    | 'providers:manage'
    | 'tools:register'
    | 'channels:register'
    | 'ui:webview';

export type PermissionStatus = 'granted' | 'denied' | 'pending';

export interface PluginPermissionRecord {
    pluginId: string;
    permission: PluginPermission;
    status: PermissionStatus;
    grantedAt?: string;
}

// ============================================================================
// Manifest Types
// ============================================================================

export interface PluginAuthor {
    name: string;
    email?: string;
    url?: string;
}

export interface ToolContribution {
    id: string;
    name: string;
    description: string;
}

export interface SidebarContribution {
    id: string;
    title: string;
    icon: string;
    order?: number;
    component: string;
}

export interface SettingsPanelContribution {
    id: string;
    title: string;
    icon?: string;
    order?: number;
    component: string;
}

export interface ToolbarContribution {
    id: string;
    icon: string;
    tooltip: string;
    command: string;
    when?: string;
}

export interface ContextMenuContribution {
    id: string;
    title: string;
    command: string;
    icon?: string;
    when?: string;
    group?: string;
}

export interface ArtifactRendererContribution {
    id: string;
    mimeTypes: string[];
    fileExtensions?: string[];
    component: string;
    displayName: string;
}

export interface StatusBarContribution {
    id: string;
    alignment: 'left' | 'right';
    priority?: number;
    command?: string;
}

export interface ThemeColors {
    background: string;
    foreground: string;
    primary: string;
    secondary?: string;
    accent?: string;
    muted?: string;
    border?: string;
    [key: string]: string | undefined;
}

export interface ThemeContribution {
    id: string;
    label: string;
    type: 'dark' | 'light';
    colors: ThemeColors;
}

export interface ProviderContribution {
    id: string;
    name: string;
    icon?: string;
    authType?: 'api-key' | 'oauth' | 'none';
}

export interface KeybindingContribution {
    command: string;
    key: string;
    when?: string;
}

export interface CommandContribution {
    id: string;
    title: string;
    icon?: string;
    category?: string;
}

export interface ConfigurationProperty {
    type: 'string' | 'number' | 'boolean' | 'array' | 'object';
    default?: unknown;
    description?: string;
    enum?: string[];
    minimum?: number;
    maximum?: number;
}

export interface ConfigurationSchema {
    title: string;
    properties: Record<string, ConfigurationProperty>;
}

export interface PluginContributes {
    tools?: ToolContribution[];
    components?: {
        sidebar?: SidebarContribution[];
        settingsPanels?: SettingsPanelContribution[];
        toolbar?: ToolbarContribution[];
        contextMenus?: ContextMenuContribution[];
        artifactRenderers?: ArtifactRendererContribution[];
        statusBar?: StatusBarContribution[];
    };
    themes?: ThemeContribution[];
    providers?: ProviderContribution[];
    keybindings?: KeybindingContribution[];
    commands?: CommandContribution[];
    configuration?: ConfigurationSchema;
    locales?: string[];
}

export type ActivationEvent = 'onStartup' | `onCommand:${string}` | `onLanguage:${string}` | `onView:${string}` | `onUri:${string}`;

export interface PluginManifest {
    // Required fields
    id: string;
    name: string;
    version: string;
    description: string;
    author: string | PluginAuthor;
    main: string;

    // Optional metadata
    icon?: string;
    homepage?: string;
    repository?: string;
    license?: string;
    keywords?: string[];

    // Engine compatibility
    engines: {
        alma: string;
        node?: string;
    };

    // Plugin capabilities
    type: PluginType | PluginType[];

    // Permissions required
    permissions?: PluginPermission[];

    // Extension points
    contributes?: PluginContributes;

    // Plugin dependencies
    dependencies?: Record<string, string>;

    // Activation events
    activationEvents?: ActivationEvent[];
}

// ============================================================================
// Plugin Instance Types
// ============================================================================

export interface PluginInfo {
    id: string;
    name: string;
    version: string;
    description: string;
    author: string | PluginAuthor;
    icon?: string;
    type: PluginType | PluginType[];
    source: PluginSource;
    sourcePath: string;
    installUrl?: string; // Original install URL for update checks (GitHub URL or marketplace URL)
    manifest: PluginManifest;
    status: PluginStatus;
    enabled: boolean;
    permissions: PluginPermissionRecord[];
    settings: Record<string, unknown>;
    installedAt: string;
    updatedAt: string;
    error?: string;
}

export interface PluginDBRecord {
    id: string;
    name: string;
    version: string;
    description: string;
    author: string;
    icon?: string;
    source: PluginSource;
    sourcePath: string;
    installUrl?: string; // Original install URL for update checks
    manifest: string; // JSON stringified PluginManifest
    enabled: boolean;
    settings: string; // JSON stringified settings
    installedAt: string;
    updatedAt: string;
}

// ============================================================================
// Plugin Update Types
// ============================================================================

export interface PluginUpdateInfo {
    pluginId: string;
    currentVersion: string;
    latestVersion: string;
    updateSource: string; // GitHub URL to download the update from
}

// ============================================================================
// Plugin Lifecycle Types
// ============================================================================

export interface Disposable {
    dispose(): void;
}

export interface PluginActivation {
    /**
     * Called when the plugin is disabled, reloaded, updated or uninstalled.
     * May return a Promise: Alma awaits it (bounded by a short timeout) before
     * tearing down the plugin's hooks and removing its files, so pending
     * writes can be flushed here.
     */
    dispose(): void | Promise<void>;
}

// ============================================================================
// Zod Schemas for Validation
// ============================================================================

export const PluginAuthorSchema = z.union([
    z.string(),
    z.object({
        name: z.string(),
        email: z.string().email().optional(),
        url: z.string().url().optional(),
    }),
]);

export const ToolContributionSchema = z.object({
    id: z.string(),
    name: z.string(),
    description: z.string(),
});

export const SidebarContributionSchema = z.object({
    id: z.string(),
    title: z.string(),
    icon: z.string(),
    order: z.number().optional(),
    component: z.string(),
});

export const SettingsPanelContributionSchema = z.object({
    id: z.string(),
    title: z.string(),
    icon: z.string().optional(),
    order: z.number().optional(),
    component: z.string(),
});

export const ToolbarContributionSchema = z.object({
    id: z.string(),
    icon: z.string(),
    tooltip: z.string(),
    command: z.string(),
    when: z.string().optional(),
});

export const ContextMenuContributionSchema = z.object({
    id: z.string(),
    title: z.string(),
    command: z.string(),
    icon: z.string().optional(),
    when: z.string().optional(),
    group: z.string().optional(),
});

export const ArtifactRendererContributionSchema = z.object({
    id: z.string(),
    mimeTypes: z.array(z.string()),
    fileExtensions: z.array(z.string()).optional(),
    component: z.string(),
    displayName: z.string(),
});

export const StatusBarContributionSchema = z.object({
    id: z.string(),
    alignment: z.enum(['left', 'right']),
    priority: z.number().optional(),
    command: z.string().optional(),
});

export const ThemeContributionSchema = z.object({
    id: z.string(),
    label: z.string(),
    type: z.enum(['dark', 'light']),
    colors: z.record(z.string(), z.string()),
});

export const ProviderContributionSchema = z.object({
    id: z.string(),
    name: z.string(),
    icon: z.string().optional(),
    authType: z.enum(['api-key', 'oauth', 'none']).optional(),
});

export const KeybindingContributionSchema = z.object({
    command: z.string(),
    key: z.string(),
    when: z.string().optional(),
});

export const CommandContributionSchema = z.object({
    id: z.string(),
    title: z.string(),
    icon: z.string().optional(),
    category: z.string().optional(),
});

export const ConfigurationPropertySchema = z.object({
    type: z.enum(['string', 'number', 'boolean', 'array', 'object']),
    default: z.unknown().optional(),
    description: z.string().optional(),
    enum: z.array(z.string()).optional(),
    minimum: z.number().optional(),
    maximum: z.number().optional(),
});

export const ConfigurationSchema = z.object({
    title: z.string(),
    properties: z.record(z.string(), ConfigurationPropertySchema),
});

export const PluginContributesSchema = z
    .object({
        tools: z.array(ToolContributionSchema).optional(),
        components: z
            .object({
                sidebar: z.array(SidebarContributionSchema).optional(),
                settingsPanels: z.array(SettingsPanelContributionSchema).optional(),
                toolbar: z.array(ToolbarContributionSchema).optional(),
                contextMenus: z.array(ContextMenuContributionSchema).optional(),
                artifactRenderers: z.array(ArtifactRendererContributionSchema).optional(),
                statusBar: z.array(StatusBarContributionSchema).optional(),
            })
            .optional(),
        themes: z.array(ThemeContributionSchema).optional(),
        providers: z.array(ProviderContributionSchema).optional(),
        keybindings: z.array(KeybindingContributionSchema).optional(),
        commands: z.array(CommandContributionSchema).optional(),
        configuration: ConfigurationSchema.optional(),
        locales: z.array(z.string()).optional(),
    })
    .optional();

export const PluginManifestSchema = z.object({
    id: z
        .string()
        .min(1)
        .regex(/^[@a-z0-9-_./]+$/i, 'Plugin ID must be alphanumeric with @, -, _, ., /')
        // The id names the plugin's folder.
        .regex(/[^.]/, 'Plugin ID must not be only dots'),
    name: z.string().min(1),
    version: z.string().regex(/^\d+\.\d+\.\d+/, 'Version must be semver format'),
    description: z.string(),
    author: PluginAuthorSchema,
    main: z.string(),

    icon: z.string().optional(),
    homepage: z.string().url().optional(),
    repository: z.string().optional(),
    license: z.string().optional(),
    keywords: z.array(z.string()).optional(),

    engines: z.object({
        alma: z.string(),
        node: z.string().optional(),
    }),

    type: z.union([
        z.enum(['tool', 'ui', 'theme', 'provider', 'transform', 'integration', 'composite']),
        z.array(z.enum(['tool', 'ui', 'theme', 'provider', 'transform', 'integration', 'composite'])),
    ]),

    permissions: z.array(z.string() as z.ZodType<PluginPermission>).optional(),
    contributes: PluginContributesSchema,
    dependencies: z.record(z.string(), z.string()).optional(),
    activationEvents: z.array(z.string() as z.ZodType<ActivationEvent>).optional(),
});

export type ValidatedPluginManifest = z.infer<typeof PluginManifestSchema>;

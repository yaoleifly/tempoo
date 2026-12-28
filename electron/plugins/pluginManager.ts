import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import { app } from '../headless/electron-shim';
import { createHash } from 'crypto';
import { execFile } from 'child_process';
import { promisify } from 'util';
import JSZip from 'jszip';
import {
    type PluginManifest,
    type PluginInfo,
    type PluginSource,
    type PluginPermission,
    type PluginPermissionRecord,
    type PluginActivation,
    type PluginUpdateInfo,
    type Disposable,
    PluginManifestSchema,
} from './types';
import { pluginHooks } from './hooks';
import { closePluginChannels } from './channels';
import { pluginPanelManager } from './panelManager';
import { statusBarManager } from './statusBarManager';
import { resolveBunPath } from '../bunPath';
import { createPluginContext, notifyPluginSettings, setPluginActivating, setPluginManifestThemes, type PluginContext, type Thread, type Message } from './context';
import type { PluginThemeColors } from './themeManager';
import { networkFetch } from '../network';
import { pluginEntryPath } from './entryPath';

const execFileAsync = promisify(execFile);

/**
 * How long `PluginActivation.dispose()` may take before deactivation moves on
 * without it. Long enough to flush pending writes, short enough that a hung
 * plugin can't wedge disable/reload/update.
 */
const PLUGIN_DISPOSE_TIMEOUT_MS = 5000;

// ============================================================================
// Helper: Transform manifest colors to full PluginThemeColors
// ============================================================================

interface ManifestThemeColors {
    background?: string;
    foreground?: string;
    primary?: string;
    secondary?: string;
    accent?: string;
    muted?: string;
    border?: string;
    error?: string;
    warning?: string;
    success?: string;
    info?: string;
    // Allow full PluginThemeColors properties as well
    [key: string]: string | undefined;
}

/**
 * Transform simplified manifest theme colors to full PluginThemeColors.
 * Derives missing colors from provided base colors.
 */
function transformManifestColors(colors: ManifestThemeColors, type: 'dark' | 'light'): PluginThemeColors {
    const bg = colors.background || (type === 'dark' ? '#1e1e2e' : '#ffffff');
    const fg = colors.foreground || (type === 'dark' ? '#cdd6f4' : '#1e1e2e');
    const primary = colors.primary || (type === 'dark' ? '#89b4fa' : '#1e66f5');
    const secondary = colors.secondary || (type === 'dark' ? '#a6e3a1' : '#40a02b');
    const accent = colors.accent || primary;
    const muted = colors.muted || (type === 'dark' ? '#6c7086' : '#9ca0b0');
    const border = colors.border || (type === 'dark' ? '#313244' : '#ccd0da');
    const destructive = colors.error || (type === 'dark' ? '#f38ba8' : '#d20f39');

    // Determine foreground colors (contrast with background)
    const primaryFg = type === 'dark' ? bg : '#ffffff';
    const mutedFg = fg;

    // Create the full theme colors
    const fullColors: PluginThemeColors = {
        // Base colors
        background: bg,
        foreground: fg,
        card: colors.card || bg,
        cardForeground: colors.cardForeground || fg,
        popover: colors.popover || bg,
        popoverForeground: colors.popoverForeground || fg,
        primary: primary,
        primaryForeground: colors.primaryForeground || primaryFg,
        secondary: secondary,
        secondaryForeground: colors.secondaryForeground || fg,
        muted: muted,
        mutedForeground: colors.mutedForeground || mutedFg,
        accent: accent,
        accentForeground: colors.accentForeground || fg,
        destructive: destructive,
        destructiveForeground: colors.destructiveForeground || '#ffffff',
        border: border,
        input: colors.input || border,
        ring: colors.ring || primary,

        // Sidebar colors - derive from base colors
        sidebar: colors.sidebar || bg,
        sidebarForeground: colors.sidebarForeground || fg,
        sidebarPrimary: colors.sidebarPrimary || primary,
        sidebarPrimaryForeground: colors.sidebarPrimaryForeground || primaryFg,
        sidebarAccent: colors.sidebarAccent || accent,
        sidebarAccentForeground: colors.sidebarAccentForeground || fg,
        sidebarBorder: colors.sidebarBorder || border,
        sidebarRing: colors.sidebarRing || primary,
    };

    // Copy optional chart colors if provided
    if (colors.chart1) fullColors.chart1 = colors.chart1;
    if (colors.chart2) fullColors.chart2 = colors.chart2;
    if (colors.chart3) fullColors.chart3 = colors.chart3;
    if (colors.chart4) fullColors.chart4 = colors.chart4;
    if (colors.chart5) fullColors.chart5 = colors.chart5;

    // Copy optional chat colors if provided
    if (colors.chatUserBg) fullColors.chatUserBg = colors.chatUserBg;
    if (colors.chatUserForeground) fullColors.chatUserForeground = colors.chatUserForeground;

    // Copy optional syntax colors if provided
    if (colors.syntaxBg) fullColors.syntaxBg = colors.syntaxBg;
    if (colors.syntaxFg) fullColors.syntaxFg = colors.syntaxFg;
    if (colors.syntaxComment) fullColors.syntaxComment = colors.syntaxComment;
    if (colors.syntaxVariable) fullColors.syntaxVariable = colors.syntaxVariable;
    if (colors.syntaxConstant) fullColors.syntaxConstant = colors.syntaxConstant;
    if (colors.syntaxString) fullColors.syntaxString = colors.syntaxString;
    if (colors.syntaxRegex) fullColors.syntaxRegex = colors.syntaxRegex;
    if (colors.syntaxFunction) fullColors.syntaxFunction = colors.syntaxFunction;
    if (colors.syntaxKeyword) fullColors.syntaxKeyword = colors.syntaxKeyword;
    if (colors.syntaxClass) fullColors.syntaxClass = colors.syntaxClass;
    if (colors.syntaxTag) fullColors.syntaxTag = colors.syntaxTag;
    if (colors.syntaxAttribute) fullColors.syntaxAttribute = colors.syntaxAttribute;
    if (colors.syntaxSelection) fullColors.syntaxSelection = colors.syntaxSelection;

    return fullColors;
}

// ============================================================================
// Plugin Manager Types
// ============================================================================

interface PluginDBState {
    id: string;
    name: string;
    version: string;
    description: string;
    author: string;
    icon?: string;
    source: PluginSource;
    sourcePath: string;
    installUrl?: string;
    manifest: string;
    enabled: boolean;
    settings: string;
    installedAt: string;
    updatedAt: string;
}

interface PluginPermissionDBState {
    pluginId: string;
    permission: string;
    status: 'granted' | 'denied' | 'pending';
    grantedAt?: string;
}

type GetPluginStatesCallback = () => Promise<PluginDBState[]>;
type SavePluginStateCallback = (state: PluginDBState) => Promise<void>;
type DeletePluginStateCallback = (id: string) => Promise<boolean>;
type GetPluginPermissionsCallback = (pluginId: string) => Promise<PluginPermissionDBState[]>;
type SavePluginPermissionCallback = (state: PluginPermissionDBState) => Promise<void>;

// ============================================================================
// Plugin Module Types
// ============================================================================

interface PluginModule {
    activate?: (ctx: PluginContext) => Promise<PluginActivation> | PluginActivation;
    deactivate?: () => Promise<void> | void;
    default?: (ctx: PluginContext) => Promise<PluginActivation> | PluginActivation;
}

// ============================================================================
// Plugin Manager Class
// ============================================================================

class PluginManager {
    private plugins: Map<string, PluginInfo> = new Map();
    private activePlugins: Map<string, PluginActivation> = new Map();
    private pluginContexts: Map<string, PluginContext> = new Map();
    private pluginDisposables: Map<string, Disposable[]> = new Map();

    private localPluginsPath: string;
    private globalPluginsPath: string;
    private npmCachePath: string;
    private initialized = false;

    // Database callbacks
    private getPluginStates: GetPluginStatesCallback | null = null;
    private savePluginState: SavePluginStateCallback | null = null;
    private deletePluginState: DeletePluginStateCallback | null = null;
    private getPluginPermissions: GetPluginPermissionsCallback | null = null;
    private savePluginPermission: SavePluginPermissionCallback | null = null;

    // Chat callbacks
    private listThreadsCallback: (() => Promise<Thread[]>) | null = null;
    private getMessagesCallback: ((threadId: string) => Promise<Message[]>) | null = null;
    private getThreadCallback: ((id: string) => Promise<Thread | undefined>) | null = null;
    /** Last thread the renderer opened (POST /api/threads/:id/activate); backs chat.getActiveThread(). */
    private activeThreadId: string | null = null;

    constructor() {
        // Local plugins: .alma/plugins/ in workspace
        this.localPluginsPath = '.alma/plugins';
        // Global plugins: ~/.config/alma/plugins/ (ALMA_PLUGINS_DIR overrides it so an
        // isolated test instance can load its own plugins without touching the user's).
        this.globalPluginsPath = process.env.ALMA_PLUGINS_DIR || path.join(app.getPath('home'), '.config', 'alma', 'plugins');
        // NPM cache: ~/.cache/alma/plugins/
        this.npmCachePath = path.join(app.getPath('home'), '.cache', 'alma', 'plugins');
    }

    /**
     * Set database callbacks
     */
    setDBCallbacks(
        getStates: GetPluginStatesCallback,
        saveState: SavePluginStateCallback,
        deleteState: DeletePluginStateCallback,
        getPermissions: GetPluginPermissionsCallback,
        savePermission: SavePluginPermissionCallback
    ): void {
        this.getPluginStates = getStates;
        this.savePluginState = saveState;
        this.deletePluginState = deleteState;
        this.getPluginPermissions = getPermissions;
        this.savePluginPermission = savePermission;
    }

    /**
     * Set chat callbacks for plugin context
     */
    setChatCallbacks(
        listThreads: () => Promise<Thread[]>,
        getMessages: (threadId: string) => Promise<Message[]>,
        getThread?: (id: string) => Promise<Thread | undefined>
    ): void {
        this.listThreadsCallback = listThreads;
        this.getMessagesCallback = getMessages;
        this.getThreadCallback = getThread ?? null;
    }

    private activatedListener: ((id: string) => void) | null = null;

    /** Called with a plugin's id each time one is activated. */
    setPluginActivatedListener(fn: ((id: string) => void) | null): void {
        this.activatedListener = fn;
    }

    /** Record the thread the user is currently viewing (null when none / it was deleted). */
    setActiveThreadId(id: string | null): void {
        this.activeThreadId = id;
    }

    getActiveThreadId(): string | null {
        return this.activeThreadId;
    }

    /**
     * Get global plugins directory path
     */
    getGlobalPluginsPath(): string {
        return this.globalPluginsPath;
    }

    /**
     * Get local plugins directory path for a workspace
     */
    getLocalPluginsPath(workspacePath: string): string {
        return path.join(workspacePath, this.localPluginsPath);
    }

    /**
     * Generate unique plugin ID from path
     */
    private generatePluginId(pluginPath: string): string {
        return createHash('sha256').update(pluginPath).digest('hex').substring(0, 16);
    }

    /**
     * Get path to bundled Bun binary
     */
    private getBunPath(): string {
        return resolveBunPath() ?? 'bun';
    }

    /**
     * Newest mtime (ms) among the compilable sources under a plugin directory.
     * Skips node_modules and hidden directories; caps depth defensively.
     */
    private latestSourceMtime(dir: string, depth: number = 0): number {
        let latest = 0;
        if (depth > 4) return latest;
        let entries: fs.Dirent[];
        try {
            entries = fs.readdirSync(dir, { withFileTypes: true });
        } catch {
            return latest;
        }
        for (const entry of entries) {
            if (entry.name === 'node_modules' || entry.name.startsWith('.')) continue;
            const fullPath = path.join(dir, entry.name);
            try {
                if (entry.isDirectory()) {
                    latest = Math.max(latest, this.latestSourceMtime(fullPath, depth + 1));
                } else if (/\.(ts|tsx|js|mjs|cjs|json)$/.test(entry.name)) {
                    latest = Math.max(latest, fs.statSync(fullPath).mtimeMs);
                }
            } catch {
                // Unreadable entry — ignore for cache purposes.
            }
        }
        return latest;
    }

    /**
     * Compile TypeScript file to JavaScript using Bun
     */
    private async compileTypeScript(tsPath: string): Promise<string> {
        const cacheDir = path.join(app.getPath('userData'), 'plugin-cache');
        fs.mkdirSync(cacheDir, { recursive: true });

        // Generate cache key from file path and the newest mtime across the
        // plugin's source tree. Bun bundles local imports (lib/*.ts), so an
        // edit to any of them must invalidate the cache — keying on the entry
        // file's mtime alone serves stale bundles after lib-only changes.
        const cacheKey = createHash('sha256')
            .update(tsPath + this.latestSourceMtime(path.dirname(tsPath)).toString())
            .digest('hex')
            .substring(0, 16);
        const cachedPath = path.join(cacheDir, `${cacheKey}.mjs`);

        // Return cached version if exists
        if (fs.existsSync(cachedPath)) {
            console.log(`[Plugins] Using cached compilation: ${cachedPath}`);
            return cachedPath;
        }

        // Check if source uses __filename or __dirname
        const sourceContent = fs.readFileSync(tsPath, 'utf-8');
        const needsFilenameShim = sourceContent.includes('__filename') || sourceContent.includes('__dirname');

        const bunPath = this.getBunPath();
        console.log(`[Plugins] Using Bun at: ${bunPath}`);

        // Create a temporary wrapper file if we need the ESM shim
        let entryPath = tsPath;
        let tempWrapperPath: string | null = null;

        if (needsFilenameShim) {
            // Create a wrapper that adds the shim
            const shimCode = `
import { fileURLToPath as __esm_fileURLToPath } from 'url';
import { dirname as __esm_dirname } from 'path';
const __filename = __esm_fileURLToPath(import.meta.url);
const __dirname = __esm_dirname(__filename);

export * from '${tsPath.replace(/\\/g, '/')}';
import _default from '${tsPath.replace(/\\/g, '/')}';
export default _default;
`;
            tempWrapperPath = path.join(cacheDir, `${cacheKey}-wrapper.ts`);
            fs.writeFileSync(tempWrapperPath, shimCode);
            entryPath = tempWrapperPath;
        }

        try {
            // Use Bun to build the TypeScript file
            const args = ['build', entryPath, '--outfile', cachedPath, '--target', 'node', '--format', 'esm', '--external', 'electron', '--external', 'zod'];
            console.log(`[Plugins] Running: ${bunPath} ${args.join(' ')}`);

            await execFileAsync(bunPath, args, {
                encoding: 'utf-8',
                timeout: 120_000,
                windowsHide: true,
            });

            console.log(`[Plugins] Compiled TypeScript to: ${cachedPath}`);
            return cachedPath;
        } catch (error) {
            const err = error as { stderr?: string; message?: string };
            throw new Error(`TypeScript compilation failed: ${err.stderr || err.message}`);
        } finally {
            // Clean up temporary wrapper
            if (tempWrapperPath && fs.existsSync(tempWrapperPath)) {
                fs.unlinkSync(tempWrapperPath);
            }
        }
    }

    /**
     * Parse and validate plugin manifest
     */
    private parseManifest(manifestPath: string): PluginManifest | null {
        try {
            const content = fs.readFileSync(manifestPath, 'utf-8');
            const json = JSON.parse(content);
            const result = PluginManifestSchema.safeParse(json);

            if (!result.success) {
                console.error(`[Plugins] Invalid manifest at ${manifestPath}:`, result.error.issues);
                return null;
            }

            return result.data as PluginManifest;
        } catch (error) {
            console.error(`[Plugins] Failed to parse manifest at ${manifestPath}:`, error);
            return null;
        }
    }

    /**
     * Scan a directory for plugins
     */
    private async scanPluginsDirectory(dirPath: string, source: PluginSource): Promise<Array<{ path: string; manifest: PluginManifest }>> {
        void source;
        const plugins: Array<{ path: string; manifest: PluginManifest }> = [];

        if (!fs.existsSync(dirPath)) {
            return plugins;
        }

        try {
            const entries = fs.readdirSync(dirPath, { withFileTypes: true });

            for (const entry of entries) {
                if (!entry.isDirectory()) continue;

                const pluginDir = path.join(dirPath, entry.name);
                const manifestPath = path.join(pluginDir, 'manifest.json');

                if (!fs.existsSync(manifestPath)) {
                    // Try package.json for npm-style plugins
                    const packagePath = path.join(pluginDir, 'package.json');
                    if (fs.existsSync(packagePath)) {
                        // TODO: Parse package.json and convert to manifest format
                        continue;
                    }
                    continue;
                }

                const manifest = this.parseManifest(manifestPath);
                if (manifest) {
                    plugins.push({ path: pluginDir, manifest });
                }
            }
        } catch (error) {
            console.error(`[Plugins] Error scanning directory ${dirPath}:`, error);
        }

        return plugins;
    }

    /**
     * Load all plugins
     */
    async loadPlugins(workspacePath?: string): Promise<PluginInfo[]> {
        console.log('[Plugins] Loading plugins...');

        // Ensure directories exist
        fs.mkdirSync(this.globalPluginsPath, { recursive: true });
        fs.mkdirSync(this.npmCachePath, { recursive: true });

        // Scan global plugins
        const globalPlugins = await this.scanPluginsDirectory(this.globalPluginsPath, 'global');
        console.log(`[Plugins] Found ${globalPlugins.length} global plugins`);

        // Scan local plugins if workspace provided
        let localPlugins: Array<{ path: string; manifest: PluginManifest }> = [];
        if (workspacePath) {
            const localPath = this.getLocalPluginsPath(workspacePath);
            localPlugins = await this.scanPluginsDirectory(localPath, 'local');
            console.log(`[Plugins] Found ${localPlugins.length} local plugins`);
        }

        // Get DB states
        let dbStates: Map<string, PluginDBState> = new Map();
        if (this.getPluginStates) {
            try {
                const states = await this.getPluginStates();
                dbStates = new Map(states.map(s => [s.id, s]));
            } catch (error) {
                console.error('[Plugins] Failed to get DB states:', error);
            }
        }

        // Combine and process plugins
        const allPlugins = [
            ...globalPlugins.map(p => ({ ...p, source: 'global' as PluginSource })),
            ...localPlugins.map(p => ({ ...p, source: 'local' as PluginSource })),
        ];

        const now = new Date().toISOString();

        for (const { path: pluginPath, manifest, source } of allPlugins) {
            const id = manifest.id || this.generatePluginId(pluginPath);
            const dbState = dbStates.get(id);

            // Save plugin to DB first if new (required before saving permissions due to foreign key constraint)
            if (!dbState && this.savePluginState) {
                await this.savePluginState({
                    id,
                    name: manifest.name,
                    version: manifest.version,
                    description: manifest.description,
                    author: typeof manifest.author === 'string' ? manifest.author : manifest.author.name,
                    icon: manifest.icon,
                    source,
                    sourcePath: pluginPath,
                    manifest: JSON.stringify(manifest),
                    enabled: true,
                    settings: '{}',
                    installedAt: now,
                    updatedAt: now,
                });
            }

            // Get permissions from database
            let permissions: PluginPermissionRecord[] = [];
            if (this.getPluginPermissions) {
                try {
                    const perms = await this.getPluginPermissions(id);
                    permissions = perms.map(p => ({
                        pluginId: p.pluginId,
                        permission: p.permission as PluginPermission,
                        status: p.status,
                        grantedAt: p.grantedAt,
                    }));
                } catch (error) {
                    console.error(`[Plugins] Failed to get permissions for ${id}:`, error);
                }
            }

            // Auto-grant manifest permissions that aren't already in the database
            const manifestPermissions = manifest.permissions || [];
            for (const permission of manifestPermissions) {
                const existing = permissions.find(p => p.permission === permission);
                if (!existing) {
                    const record: PluginPermissionRecord = {
                        pluginId: id,
                        permission: permission as PluginPermission,
                        status: 'granted',
                        grantedAt: now,
                    };
                    permissions.push(record);
                    // Save to database
                    if (this.savePluginPermission) {
                        try {
                            await this.savePluginPermission(record);
                        } catch (error) {
                            console.error(`[Plugins] Failed to save permission for ${id}:`, error);
                        }
                    }
                }
            }

            const isEnabled = dbState?.enabled ?? true; // New plugins default to enabled
            const pluginInfo: PluginInfo = {
                id,
                name: manifest.name,
                version: manifest.version,
                description: manifest.description,
                author: manifest.author,
                icon: manifest.icon,
                type: manifest.type,
                source,
                sourcePath: pluginPath,
                installUrl: dbState?.installUrl,
                manifest,
                status: isEnabled ? 'enabled' : 'disabled',
                enabled: isEnabled,
                permissions,
                settings: dbState?.settings ? JSON.parse(dbState.settings) : {},
                installedAt: dbState?.installedAt ?? now,
                updatedAt: dbState?.updatedAt ?? now,
            };

            this.plugins.set(id, pluginInfo);
        }

        this.initialized = true;
        console.log(`[Plugins] Loaded ${this.plugins.size} plugins`);

        return Array.from(this.plugins.values());
    }

    /**
     * Activate a plugin
     */
    async activatePlugin(id: string): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) {
            console.error(`[Plugins] Plugin not found: ${id}`);
            return false;
        }

        if (this.activePlugins.has(id)) {
            console.log(`[Plugins] Plugin already active: ${id}`);
            return true;
        }

        setPluginActivating(id, true); // G46
        try {
            console.log(`[Plugins] Activating plugin: ${plugin.name} (${id})`);

            // Create plugin context
            const context = createPluginContext({
                plugin,
                checkPermission: (permission: PluginPermission) => this.checkPermission(id, permission),
                requestPermission: (permission: PluginPermission) => this.requestPermission(id, permission),
                getSettings: () => plugin.settings,
                saveSettings: async (settings: Record<string, unknown>) => {
                    plugin.settings = settings;
                    if (this.savePluginState) {
                        await this.savePluginState({
                            id: plugin.id,
                            name: plugin.name,
                            version: plugin.version,
                            description: plugin.description,
                            author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                            icon: plugin.icon,
                            source: plugin.source,
                            sourcePath: plugin.sourcePath,
                            manifest: JSON.stringify(plugin.manifest),
                            enabled: plugin.enabled,
                            settings: JSON.stringify(settings),
                            installedAt: plugin.installedAt,
                            updatedAt: new Date().toISOString(),
                        });
                    }
                },
                // Chat callbacks
                listThreads: this.listThreadsCallback ?? undefined,
                getMessages: this.getMessagesCallback ?? undefined,
                getThread: this.getThreadCallback ?? undefined,
                getActiveThread: async () => (this.activeThreadId && this.getThreadCallback ? this.getThreadCallback(this.activeThreadId) : undefined),
            });

            this.pluginContexts.set(id, context);

            // Load and execute plugin module
            const mainFile = plugin.manifest.main || 'main.js';
            let mainPath = path.join(plugin.sourcePath, mainFile);

            // Check for TypeScript file if JS not found
            if (!fs.existsSync(mainPath)) {
                const tsPath = mainPath.replace(/\.js$/, '.ts');
                if (fs.existsSync(tsPath)) {
                    mainPath = tsPath;
                } else {
                    throw new Error(`Plugin entry point not found: ${mainPath}`);
                }
            }

            // Compile TypeScript if needed
            let moduleUrl = `file://${mainPath}`;
            if (mainPath.endsWith('.ts')) {
                console.log(`[Plugins] Compiling TypeScript: ${mainPath}`);
                const compiledPath = await this.compileTypeScript(mainPath);
                moduleUrl = `file://${compiledPath}`;
            }

            // Import the plugin module (cache-bust to pick up updated files)
            const pluginModule: PluginModule = await import(`${moduleUrl}?t=${Date.now()}`);

            // Call activate function
            const activate = pluginModule.activate || pluginModule.default;
            if (typeof activate !== 'function') {
                throw new Error('Plugin does not export an activate function');
            }

            const activation = await activate(context);
            this.activePlugins.set(id, activation);

            // Auto-register themes from manifest.contributes.themes
            const contributedThemes = plugin.manifest.contributes?.themes;
            if (contributedThemes && Array.isArray(contributedThemes)) {
                const disposables = this.pluginDisposables.get(id) || [];
                setPluginManifestThemes(id, true); // G361: Go reads these itself
                try {
                    for (const themeConfig of contributedThemes) {
                        try {
                            // Transform simplified manifest colors to full PluginThemeColors
                            const themeType = (themeConfig.type as 'dark' | 'light') || 'dark';
                            const fullColors = transformManifestColors(themeConfig.colors || {}, themeType);

                            const disposable = context.ui.theme.register({
                                name: themeConfig.id,
                                displayName: themeConfig.label,
                                type: themeType,
                                colors: fullColors,
                                description: plugin.description,
                            });
                            disposables.push(disposable);
                            console.log(`[Plugins] Auto-registered theme: ${themeConfig.id} from ${plugin.name}`);
                        } catch (err) {
                            console.error(`[Plugins] Failed to register theme ${themeConfig.id}:`, err);
                        }
                    }
                } finally {
                    setPluginManifestThemes(id, false);
                }
                this.pluginDisposables.set(id, disposables);
            }

            // Update plugin status
            plugin.status = 'enabled';
            plugin.enabled = true;

            console.log(`[Plugins] Plugin activated: ${plugin.name}`);
            try {
                this.activatedListener?.(id);
            } catch (error) {
                console.error(`[Plugins] Plugin activated listener failed for ${id}:`, error);
            }
            return true;
        } catch (error) {
            console.error(`[Plugins] Failed to activate plugin ${id}:`, error);
            // Nothing answers what it had already put on screen.
            statusBarManager.removePluginItems(id);
            pluginPanelManager.removePluginPanels(id);
            closePluginChannels(id);
            plugin.status = 'error';
            plugin.error = error instanceof Error ? error.message : String(error);
            return false;
        } finally {
            setPluginActivating(id, false);
        }
    }

    /** G46: the plugins activate() returned for, in activation order. */
    getActivePluginIds(): string[] {
        return Array.from(this.activePlugins.keys());
    }

    /**
     * Deactivate a plugin
     */
    async deactivatePlugin(id: string): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) {
            console.error(`[Plugins] Plugin not found: ${id}`);
            return false;
        }

        const activation = this.activePlugins.get(id);
        if (!activation) {
            console.log(`[Plugins] Plugin not active: ${id}`);
            return true;
        }

        try {
            console.log(`[Plugins] Deactivating plugin: ${plugin.name} (${id})`);

            // Call dispose. A returned Promise is awaited (bounded) so plugins can
            // flush pending writes before their hooks are torn down and, on
            // update/uninstall, before their files are removed.
            if (activation.dispose) {
                await this.awaitPluginDispose(plugin.name, () => activation.dispose());
            }

            // Clean up hooks
            pluginHooks.unregisterPlugin(id);

            // Clean up disposables
            const disposables = this.pluginDisposables.get(id) || [];
            for (const disposable of disposables) {
                disposable.dispose();
            }
            this.pluginDisposables.delete(id);

            // What it left on screen: a plugin that didn't dispose its status
            // bar item kept it there, its command gone.
            statusBarManager.removePluginItems(id);
            pluginPanelManager.removePluginPanels(id);
            closePluginChannels(id);

            // Remove from active plugins
            this.activePlugins.delete(id);
            this.pluginContexts.delete(id);

            // Update plugin status
            plugin.status = 'disabled';
            plugin.enabled = false;

            console.log(`[Plugins] Plugin deactivated: ${plugin.name}`);
            return true;
        } catch (error) {
            console.error(`[Plugins] Failed to deactivate plugin ${id}:`, error);
            return false;
        }
    }

    private async awaitPluginDispose(pluginName: string, dispose: () => void | Promise<void>): Promise<void> {
        let timer: NodeJS.Timeout | undefined;
        try {
            const result = dispose();
            if (!result || typeof (result as Promise<void>).then !== 'function') return;
            const timedOut = new Promise<'timeout'>(resolve => {
                timer = setTimeout(() => resolve('timeout'), PLUGIN_DISPOSE_TIMEOUT_MS);
            });
            // Late rejections (after the timeout) must not surface as unhandled.
            const settled = result.then(
                () => 'done' as const,
                error => {
                    console.error(`[Plugins] dispose() of ${pluginName} failed:`, error);
                    return 'done' as const;
                }
            );
            const outcome = await Promise.race([settled, timedOut]);
            if (outcome === 'timeout') {
                console.warn(`[Plugins] dispose() of ${pluginName} did not settle within ${PLUGIN_DISPOSE_TIMEOUT_MS}ms; continuing deactivation`);
            }
        } catch (error) {
            console.error(`[Plugins] dispose() of ${pluginName} failed:`, error);
        } finally {
            if (timer) clearTimeout(timer);
        }
    }

    /**
     * Enable a plugin
     */
    async enablePlugin(id: string): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) return false;

        plugin.enabled = true;
        plugin.updatedAt = new Date().toISOString();

        if (this.savePluginState) {
            await this.savePluginState({
                id: plugin.id,
                name: plugin.name,
                version: plugin.version,
                description: plugin.description,
                author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                icon: plugin.icon,
                source: plugin.source,
                sourcePath: plugin.sourcePath,
                manifest: JSON.stringify(plugin.manifest),
                enabled: true,
                settings: JSON.stringify(plugin.settings),
                installedAt: plugin.installedAt,
                updatedAt: plugin.updatedAt,
            });
        }

        return this.activatePlugin(id);
    }

    /**
     * Disable a plugin
     */
    async disablePlugin(id: string): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) return false;

        await this.deactivatePlugin(id);

        // A plugin that failed to activate was never active, so
        // deactivatePlugin left its 'error' status and message behind; a
        // disabled plugin reads as disabled.
        plugin.enabled = false;
        plugin.status = 'disabled';
        plugin.error = undefined;
        plugin.updatedAt = new Date().toISOString();

        if (this.savePluginState) {
            await this.savePluginState({
                id: plugin.id,
                name: plugin.name,
                version: plugin.version,
                description: plugin.description,
                author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                icon: plugin.icon,
                source: plugin.source,
                sourcePath: plugin.sourcePath,
                manifest: JSON.stringify(plugin.manifest),
                enabled: false,
                settings: JSON.stringify(plugin.settings),
                installedAt: plugin.installedAt,
                updatedAt: plugin.updatedAt,
            });
        }

        return true;
    }

    /**
     * Check if a path is a GitHub URL
     */
    private isGitHubUrl(urlOrPath: string): boolean {
        return urlOrPath.startsWith('https://github.com/') || urlOrPath.startsWith('github.com/');
    }

    /**
     * Parse GitHub URL to extract owner, repo, branch, and path
     * Supports formats:
     * - https://github.com/owner/repo/tree/branch/path/to/plugin
     * - https://github.com/owner/repo (defaults to main branch, root path)
     */
    private parseGitHubUrl(url: string): { owner: string; repo: string; branch: string; path: string } | null {
        try {
            // Remove github.com prefix if present without protocol
            let cleanUrl = url;
            if (cleanUrl.startsWith('github.com/')) {
                cleanUrl = 'https://' + cleanUrl;
            }

            const urlObj = new URL(cleanUrl);
            const pathParts = urlObj.pathname.split('/').filter(Boolean);

            if (pathParts.length < 2) {
                return null;
            }

            const owner = pathParts[0];
            const repo = pathParts[1];

            // Check if URL contains /tree/branch/path format
            if (pathParts.length > 3 && pathParts[2] === 'tree') {
                const branch = pathParts[3];
                const pluginPath = pathParts.slice(4).join('/');
                return { owner, repo, branch, path: pluginPath };
            }

            // Default to main branch, root path
            return { owner, repo, branch: 'main', path: '' };
        } catch {
            return null;
        }
    }

    /**
     * Download a plugin from GitHub to a temporary directory using zipball
     */
    private async downloadFromGitHub(url: string): Promise<string> {
        const parsed = this.parseGitHubUrl(url);
        if (!parsed) {
            throw new Error(`Invalid GitHub URL: ${url}`);
        }

        const { owner, repo, branch, path: pluginPath } = parsed;

        // Create temp directory
        const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-plugin-'));

        try {
            // Download repository zipball (no rate limit issues)
            const zipUrl = `https://github.com/${owner}/${repo}/archive/refs/heads/${branch}.zip`;
            console.log(`[Plugins] Downloading zipball from: ${zipUrl}`);

            const zipResponse = await networkFetch(zipUrl);
            if (!zipResponse.ok) {
                throw new Error(`Failed to download zipball: ${zipResponse.status} ${zipResponse.statusText}`);
            }

            const zipBuffer = await zipResponse.arrayBuffer();
            const zip = await JSZip.loadAsync(zipBuffer);

            // GitHub zipball extracts to {repo}-{branch}/ directory
            const zipRootPrefix = `${repo}-${branch}/`;
            // If pluginPath is specified, we need to extract from that subdirectory
            const extractPrefix = pluginPath ? `${zipRootPrefix}${pluginPath}/` : zipRootPrefix;

            console.log(`[Plugins] Extracting files from: ${extractPrefix}`);

            let hasManifest = false;
            const extractPromises: Promise<void>[] = [];

            zip.forEach((relativePath, zipEntry) => {
                // Skip if not under our target prefix
                if (!relativePath.startsWith(extractPrefix)) {
                    return;
                }

                // Get the path relative to the plugin directory
                const localRelativePath = relativePath.slice(extractPrefix.length);
                if (!localRelativePath) {
                    return; // Skip the directory entry itself
                }

                const localPath = pluginEntryPath(tempDir, localRelativePath);

                if (zipEntry.dir) {
                    // Create directory
                    fs.mkdirSync(localPath, { recursive: true });
                } else {
                    // Extract file
                    if (localRelativePath === 'manifest.json') {
                        hasManifest = true;
                    }

                    const promise = zipEntry.async('nodebuffer').then(content => {
                        fs.mkdirSync(path.dirname(localPath), { recursive: true });
                        fs.writeFileSync(localPath, content);
                    });
                    extractPromises.push(promise);
                }
            });

            await Promise.all(extractPromises);

            if (!hasManifest) {
                throw new Error(`No manifest.json found in ${pluginPath || 'repository root'}`);
            }

            console.log(`[Plugins] Downloaded plugin to: ${tempDir}`);
            return tempDir;
        } catch (error) {
            // Clean up temp directory on failure
            try {
                fs.rmSync(tempDir, { recursive: true, force: true });
            } catch {
                // Ignore cleanup errors
            }
            throw error;
        }
    }

    /**
     * Install a plugin from path or GitHub URL
     */
    async installPlugin(sourcePath: string, source: PluginSource = 'global'): Promise<PluginInfo> {
        let localPath = sourcePath;
        let tempDir: string | null = null;
        let installUrl: string | undefined;

        // Handle GitHub URLs
        if (this.isGitHubUrl(sourcePath)) {
            console.log(`[Plugins] Downloading plugin from GitHub: ${sourcePath}`);
            tempDir = await this.downloadFromGitHub(sourcePath);
            localPath = tempDir;
            source = 'marketplace';
            installUrl = sourcePath; // Store original GitHub URL for update checks
        }

        try {
            const manifestPath = path.join(localPath, 'manifest.json');

            if (!fs.existsSync(manifestPath)) {
                throw new Error(`No manifest.json found at ${sourcePath}`);
            }

            const manifest = this.parseManifest(manifestPath);
            if (!manifest) {
                throw new Error(`Invalid manifest.json at ${sourcePath}`);
            }

            const id = manifest.id || this.generatePluginId(localPath);

            // Check if already installed
            if (this.plugins.has(id)) {
                console.log(`[Plugins] Plugin already installed: ${id}`);
                return this.plugins.get(id)!;
            }

            // Copy to appropriate directory
            let targetDir: string;
            if (source === 'global' || source === 'marketplace') {
                targetDir = path.join(this.globalPluginsPath, manifest.id.replace(/[/@]/g, '-'));
            } else {
                throw new Error('Local plugin installation requires workspace path');
            }

            if (localPath !== targetDir) {
                fs.cpSync(localPath, targetDir, { recursive: true });
            }

            // Load the plugin
            await this.loadPlugins();

            const plugin = this.plugins.get(id);
            if (!plugin) {
                throw new Error(`Failed to load plugin after installation: ${id}`);
            }

            // Update plugin with installUrl if it was from a URL
            if (installUrl && this.savePluginState) {
                plugin.installUrl = installUrl;
                await this.savePluginState({
                    id: plugin.id,
                    name: plugin.name,
                    version: plugin.version,
                    description: plugin.description,
                    author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                    icon: plugin.icon,
                    source: plugin.source,
                    sourcePath: plugin.sourcePath,
                    installUrl,
                    manifest: JSON.stringify(plugin.manifest),
                    enabled: plugin.enabled,
                    settings: JSON.stringify(plugin.settings),
                    installedAt: plugin.installedAt,
                    updatedAt: new Date().toISOString(),
                });
            }

            // Activate the plugin if it's enabled (which is the default for new plugins)
            if (plugin.enabled) {
                await this.activatePlugin(id);
            }

            return plugin;
        } finally {
            // Clean up temp directory
            if (tempDir) {
                try {
                    fs.rmSync(tempDir, { recursive: true, force: true });
                } catch {
                    // Ignore cleanup errors
                }
            }
        }
    }

    /**
     * Uninstall a plugin
     */
    async uninstallPlugin(id: string): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) {
            console.error(`[Plugins] Plugin not found: ${id}`);
            return false;
        }

        // Deactivate first
        await this.deactivatePlugin(id);

        // Remove from filesystem (only for global plugins)
        if (plugin.source === 'global') {
            try {
                fs.rmSync(plugin.sourcePath, { recursive: true, force: true });
            } catch (error) {
                console.error(`[Plugins] Failed to remove plugin files:`, error);
            }
        }

        // Remove from DB
        if (this.deletePluginState) {
            await this.deletePluginState(id);
        }

        // Remove from cache
        this.plugins.delete(id);
        this.knownUpdates = this.knownUpdates.filter(u => u.pluginId !== id);

        console.log(`[Plugins] Plugin uninstalled: ${plugin.name}`);
        return true;
    }

    /**
     * Check if plugin has permission
     */
    checkPermission(pluginId: string, permission: PluginPermission): boolean {
        const plugin = this.plugins.get(pluginId);
        if (!plugin) return false;

        const permissionRecord = plugin.permissions.find(p => p.permission === permission);
        return permissionRecord?.status === 'granted';
    }

    /**
     * Whether a plugin may use `permission`. What its manifest asks for is
     * granted when it is installed, with no dialog; anything else is refused,
     * and so is a permission the user has denied (PUT /api/plugins/:id/permissions).
     */
    async requestPermission(pluginId: string, permission: PluginPermission): Promise<boolean> {
        const plugin = this.plugins.get(pluginId);
        if (!plugin) return false;

        // Check if already granted
        const existing = plugin.permissions.find(p => p.permission === permission);
        if (existing?.status === 'granted') {
            return true;
        }

        if (existing?.status === 'denied') return false;

        const manifestPermissions = plugin.manifest.permissions || [];
        if (manifestPermissions.includes(permission)) {
            const now = new Date().toISOString();
            const record: PluginPermissionRecord = {
                pluginId,
                permission,
                status: 'granted',
                grantedAt: now,
            };

            // Update in-memory
            if (existing) {
                existing.status = 'granted';
                existing.grantedAt = now;
            } else {
                plugin.permissions.push(record);
            }

            // Save to DB
            if (this.savePluginPermission) {
                await this.savePluginPermission({
                    pluginId,
                    permission,
                    status: 'granted',
                    grantedAt: now,
                });
            }

            return true;
        }

        return false;
    }

    /**
     * Grant permission to a plugin
     */
    async grantPermission(pluginId: string, permission: PluginPermission): Promise<boolean> {
        const plugin = this.plugins.get(pluginId);
        if (!plugin) return false;

        const now = new Date().toISOString();
        const existing = plugin.permissions.find(p => p.permission === permission);

        if (existing) {
            existing.status = 'granted';
            existing.grantedAt = now;
        } else {
            plugin.permissions.push({
                pluginId,
                permission,
                status: 'granted',
                grantedAt: now,
            });
        }

        if (this.savePluginPermission) {
            await this.savePluginPermission({
                pluginId,
                permission,
                status: 'granted',
                grantedAt: now,
            });
        }

        return true;
    }

    /**
     * Deny permission to a plugin
     */
    async denyPermission(pluginId: string, permission: PluginPermission): Promise<boolean> {
        const plugin = this.plugins.get(pluginId);
        if (!plugin) return false;

        const existing = plugin.permissions.find(p => p.permission === permission);

        if (existing) {
            existing.status = 'denied';
            existing.grantedAt = undefined;
        } else {
            plugin.permissions.push({
                pluginId,
                permission,
                status: 'denied',
            });
        }

        if (this.savePluginPermission) {
            await this.savePluginPermission({
                pluginId,
                permission,
                status: 'denied',
            });
        }

        return true;
    }

    /**
     * Get all plugins
     */
    getAllPlugins(): PluginInfo[] {
        return Array.from(this.plugins.values());
    }

    /**
     * Get enabled plugins
     */
    getEnabledPlugins(): PluginInfo[] {
        return this.getAllPlugins().filter(p => p.enabled);
    }

    /**
     * Get a plugin by ID
     */
    getPluginById(id: string): PluginInfo | undefined {
        return this.plugins.get(id);
    }

    /**
     * Update plugin settings
     */
    async updatePluginSettings(id: string, settings: Record<string, unknown>): Promise<boolean> {
        const plugin = this.plugins.get(id);
        if (!plugin) return false;

        this.setPluginSettings(plugin, { ...plugin.settings, ...settings });
        plugin.updatedAt = new Date().toISOString();

        if (this.savePluginState) {
            await this.savePluginState({
                id: plugin.id,
                name: plugin.name,
                version: plugin.version,
                description: plugin.description,
                author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                icon: plugin.icon,
                source: plugin.source,
                sourcePath: plugin.sourcePath,
                manifest: JSON.stringify(plugin.manifest),
                enabled: plugin.enabled,
                settings: JSON.stringify(plugin.settings),
                installedAt: plugin.installedAt,
                updatedAt: plugin.updatedAt,
            });
        }

        return true;
    }

    /**
     * New settings from the user: a plugin that is running hears of them.
     */
    setPluginSettings(plugin: PluginInfo, settings: Record<string, unknown>): void {
        const before = plugin.settings ?? {};
        plugin.settings = settings;
        const context = this.pluginContexts.get(plugin.id);
        if (context) notifyPluginSettings(context, before, settings);
    }

    /**
     * Get plugin settings
     */
    getPluginSettings(id: string): Record<string, unknown> | undefined {
        return this.plugins.get(id)?.settings;
    }

    /**
     * Activate all enabled plugins
     */
    async activateEnabledPlugins(): Promise<void> {
        const enabledPlugins = this.getEnabledPlugins();
        console.log(`[Plugins] Activating ${enabledPlugins.length} enabled plugins`);

        for (const plugin of enabledPlugins) {
            await this.activatePlugin(plugin.id);
        }
    }

    /**
     * Deactivate all plugins
     */
    async deactivateAllPlugins(): Promise<void> {
        const activeIds = Array.from(this.activePlugins.keys());
        console.log(`[Plugins] Deactivating ${activeIds.length} plugins`);

        for (const id of activeIds) {
            await this.deactivatePlugin(id);
        }
    }

    /**
     * Refresh plugins from filesystem
     */
    async refresh(workspacePath?: string): Promise<PluginInfo[]> {
        await this.deactivateAllPlugins();
        this.plugins.clear();
        this.initialized = false;
        const plugins = await this.loadPlugins(workspacePath);
        await this.activateEnabledPlugins();
        return plugins;
    }

    /**
     * Check if initialized
     */
    isInitialized(): boolean {
        return this.initialized;
    }

    /**
     * Get plugin context (for internal use)
     */
    getPluginContext(id: string): PluginContext | undefined {
        return this.pluginContexts.get(id);
    }

    // ============================================================================
    // Plugin Update Methods
    // ============================================================================

    /**
     * Marketplace registry URL. Test-only override (server-go contract runs):
     * ALMA_TEST_PLUGIN_REGISTRY_URL, so no test reaches GitHub.
     */
    private readonly MARKETPLACE_REGISTRY_URL =
        process.env.ALMA_TEST_PLUGIN_REGISTRY_URL || 'https://raw.githubusercontent.com/yetone/alma-plugins/main/registry.json';

    /**
     * Last known result of checkForUpdates(). Lets late-connecting windows read
     * the current "updates available" state without triggering network fetches.
     */
    private knownUpdates: PluginUpdateInfo[] = [];

    getKnownUpdates(): PluginUpdateInfo[] {
        return this.knownUpdates;
    }

    /** Go server (B94): the result of an update check Go ran. */
    setKnownUpdates(updates: PluginUpdateInfo[]): void {
        this.knownUpdates = updates;
    }

    /** Go server (B94): uninstallPlugin's last step, once Go removed the files and rows. */
    forgetPlugin(id: string): void {
        this.plugins.delete(id);
        this.knownUpdates = this.knownUpdates.filter(u => u.pluginId !== id);
    }

    /**
     * Fetch the latest version from a GitHub URL by reading the manifest.json
     */
    private async fetchLatestVersionFromGitHub(url: string): Promise<string | null> {
        try {
            const parsed = this.parseGitHubUrl(url);
            if (!parsed) return null;

            const { owner, repo, branch, path: pluginPath } = parsed;
            const manifestUrl = `https://raw.githubusercontent.com/${owner}/${repo}/${branch}/${pluginPath ? pluginPath + '/' : ''}manifest.json`;

            const response = await networkFetch(manifestUrl);
            if (!response.ok) return null;

            const manifest = (await response.json()) as PluginManifest;
            return manifest.version;
        } catch (error) {
            console.error(`[Plugins] Failed to fetch latest version from ${url}:`, error);
            return null;
        }
    }

    /**
     * Fetch marketplace registry
     */
    private async fetchMarketplaceRegistry(): Promise<Map<string, { version: string; url: string }>> {
        const registry = new Map<string, { version: string; url: string }>();

        try {
            console.log(`[Plugins] Fetching marketplace registry from ${this.MARKETPLACE_REGISTRY_URL}`);
            const response = await networkFetch(this.MARKETPLACE_REGISTRY_URL, { cache: 'no-store' });
            if (!response.ok) {
                console.error(`[Plugins] Failed to fetch marketplace registry: ${response.status}`);
                return registry;
            }

            const data = (await response.json()) as {
                plugins: Array<{
                    id: string;
                    version: string;
                    repository: string;
                    path: string;
                }>;
            };

            console.log(`[Plugins] Registry fetched successfully, ${data.plugins?.length || 0} plugins found`);

            for (const plugin of data.plugins) {
                // Build GitHub URL from repository and path
                const url = `${plugin.repository}/tree/main/${plugin.path}`;
                registry.set(plugin.id, { version: plugin.version, url });
            }
        } catch (error) {
            console.error('[Plugins] Failed to fetch marketplace registry:', error);
        }

        return registry;
    }

    /**
     * Compare semver versions
     * Returns: -1 if v1 < v2, 0 if v1 == v2, 1 if v1 > v2
     */
    private compareVersions(v1: string, v2: string): number {
        const parts1 = v1.replace(/^v/, '').split('.').map(Number);
        const parts2 = v2.replace(/^v/, '').split('.').map(Number);

        for (let i = 0; i < Math.max(parts1.length, parts2.length); i++) {
            const p1 = parts1[i] || 0;
            const p2 = parts2[i] || 0;
            if (p1 < p2) return -1;
            if (p1 > p2) return 1;
        }
        return 0;
    }

    /**
     * Check for available updates for all installed plugins
     */
    async checkForUpdates(): Promise<PluginUpdateInfo[]> {
        const updates: PluginUpdateInfo[] = [];
        const marketplaceRegistry = await this.fetchMarketplaceRegistry();

        console.log(`[Plugins] Checking updates. Registry size: ${marketplaceRegistry.size}, Installed plugins: ${this.plugins.size}`);
        console.log(`[Plugins] Registry IDs: ${Array.from(marketplaceRegistry.keys()).join(', ')}`);
        console.log(`[Plugins] Installed plugin IDs: ${Array.from(this.plugins.keys()).join(', ')}`);

        for (const plugin of this.plugins.values()) {
            let latestVersion: string | null = null;
            let updateSource: string | null = null;

            // Check marketplace registry first (for marketplace plugins)
            const marketplaceInfo = marketplaceRegistry.get(plugin.id);
            console.log(
                `[Plugins] Checking ${plugin.id} (v${plugin.version}), found in registry: ${!!marketplaceInfo}, installUrl: ${plugin.installUrl || 'none'}`
            );
            if (marketplaceInfo) {
                latestVersion = marketplaceInfo.version;
                updateSource = marketplaceInfo.url;
                console.log(`[Plugins] ${plugin.id}: registry version ${latestVersion}`);
            }
            // If plugin has an installUrl, check that for updates
            else if (plugin.installUrl && this.isGitHubUrl(plugin.installUrl)) {
                latestVersion = await this.fetchLatestVersionFromGitHub(plugin.installUrl);
                updateSource = plugin.installUrl;
                console.log(`[Plugins] ${plugin.id}: GitHub version ${latestVersion}`);
            } else {
                console.log(`[Plugins] ${plugin.id}: no update source found`);
            }

            // Compare versions
            if (latestVersion && updateSource) {
                const comparison = this.compareVersions(plugin.version, latestVersion);
                console.log(`[Plugins] ${plugin.id}: comparing ${plugin.version} vs ${latestVersion}, result: ${comparison}`);
                if (comparison < 0) {
                    updates.push({
                        pluginId: plugin.id,
                        currentVersion: plugin.version,
                        latestVersion,
                        updateSource,
                    });
                }
            }
        }

        console.log(`[Plugins] Found ${updates.length} updates available`);
        this.knownUpdates = updates;
        return updates;
    }

    /**
     * Update a plugin to the latest version
     */
    async updatePlugin(id: string): Promise<PluginInfo> {
        const plugin = this.plugins.get(id);
        if (!plugin) {
            throw new Error(`Plugin not found: ${id}`);
        }

        // Determine the update source
        let updateSource: string | null = null;

        // Check marketplace registry first
        const marketplaceRegistry = await this.fetchMarketplaceRegistry();
        const marketplaceInfo = marketplaceRegistry.get(id);
        if (marketplaceInfo) {
            updateSource = marketplaceInfo.url;
        } else if (plugin.installUrl && this.isGitHubUrl(plugin.installUrl)) {
            updateSource = plugin.installUrl;
        }

        if (!updateSource) {
            throw new Error(`No update source available for plugin: ${id}`);
        }

        console.log(`[Plugins] Updating plugin ${id} from ${updateSource}`);

        // Backup settings and permissions
        const savedSettings = plugin.settings;
        const savedPermissions = plugin.permissions;
        const savedInstallUrl = plugin.installUrl || updateSource;

        // Deactivate the plugin
        await this.deactivatePlugin(id);

        // Remove old files (but keep database record)
        if (plugin.source === 'global' || plugin.source === 'marketplace') {
            try {
                fs.rmSync(plugin.sourcePath, { recursive: true, force: true });
            } catch (error) {
                console.error(`[Plugins] Failed to remove old plugin files:`, error);
            }
        }

        // Download and install new version
        const tempDir = await this.downloadFromGitHub(updateSource);
        try {
            const manifestPath = path.join(tempDir, 'manifest.json');
            const manifest = this.parseManifest(manifestPath);
            if (!manifest) {
                throw new Error(`Invalid manifest.json in update`);
            }

            // Copy to target directory
            const targetDir = path.join(this.globalPluginsPath, manifest.id.replace(/[/@]/g, '-'));
            fs.cpSync(tempDir, targetDir, { recursive: true });

            // Reload plugins
            await this.loadPlugins();

            const updatedPlugin = this.plugins.get(id);
            if (!updatedPlugin) {
                throw new Error(`Failed to reload plugin after update: ${id}`);
            }

            // Restore settings
            updatedPlugin.settings = savedSettings;
            updatedPlugin.installUrl = savedInstallUrl;

            // Save to database with restored settings and installUrl
            if (this.savePluginState) {
                await this.savePluginState({
                    id: updatedPlugin.id,
                    name: updatedPlugin.name,
                    version: updatedPlugin.version,
                    description: updatedPlugin.description,
                    author: typeof updatedPlugin.author === 'string' ? updatedPlugin.author : updatedPlugin.author.name,
                    icon: updatedPlugin.icon,
                    source: updatedPlugin.source,
                    sourcePath: updatedPlugin.sourcePath,
                    installUrl: savedInstallUrl,
                    manifest: JSON.stringify(updatedPlugin.manifest),
                    enabled: updatedPlugin.enabled,
                    settings: JSON.stringify(savedSettings),
                    installedAt: updatedPlugin.installedAt,
                    updatedAt: new Date().toISOString(),
                });
            }

            // Restore permissions
            if (this.savePluginPermission) {
                for (const perm of savedPermissions) {
                    try {
                        await this.savePluginPermission({
                            pluginId: id,
                            permission: perm.permission,
                            status: perm.status,
                            grantedAt: perm.grantedAt,
                        });
                    } catch (error) {
                        console.error(`[Plugins] Failed to restore permission:`, error);
                    }
                }
            }
            updatedPlugin.permissions = savedPermissions;

            // Reactivate if it was enabled
            if (updatedPlugin.enabled) {
                await this.activatePlugin(id);
            }

            console.log(`[Plugins] Successfully updated plugin ${id} to version ${updatedPlugin.version}`);
            this.knownUpdates = this.knownUpdates.filter(u => u.pluginId !== id);
            return updatedPlugin;
        } finally {
            // Clean up temp directory
            try {
                fs.rmSync(tempDir, { recursive: true, force: true });
            } catch {
                // Ignore cleanup errors
            }
        }
    }
}

// Singleton instance
export const pluginManager = new PluginManager();

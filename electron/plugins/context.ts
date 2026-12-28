import * as fs from 'fs';
import * as path from 'path';
import * as http from 'http';
import { isDeepStrictEqual } from 'util';
import { app, BrowserWindow, ipcMain, keychainSafeStorage, safeStorage as shimSafeStorage, shell } from '../headless/electron-shim';
import type { SafeStorageLike } from '../headless/safe-storage';
import { z } from 'zod';
import type { Disposable, PluginInfo, PluginPermission } from './types';
import type { ToolResultSafetyMode } from '../tools/toolResultCleaner';
import { pluginHooks, type HookName, type HookHandler } from './hooks';
import { themeManager, type PluginTheme, type PluginThemeColors, type PluginThemeInfo } from './themeManager';
import { type PluginPanel, type PluginPanelOptions, pluginPanelManager } from './panelManager';
import { statusBarManager, type ToolbarButton, type ToolbarButtonOptions } from './statusBarManager';
import { registerPluginChannel, type ChannelDefinition, type PluginChannel } from './channels';
import { createFileStorage } from './fileStorage';
import { providerRegistry } from './providerRegistry';
import { isRemoteSignInHost, offerCallback, offerLink } from './remoteSignIn';
import { addPluginUIHelloProvider, sendToPluginUIHost, setPluginUIProgressCanceller, setPluginUIResponder, type PluginUIFrame } from './uiHost';

// ============================================================================
// Plugin UI target window selection
// ============================================================================
//
// Plugin UI (notifications, quick pick, input box, confirm) used to broadcast
// to BrowserWindow.getAllWindows(), so the same modal/toast appeared in every
// open window — main + settings + transient panels like the more-menu. Pick a
// single target instead: prefer the focused primary window, then the main
// window, then any other primary window. Transient panels (more-menu,
// quick-chat, permission-overlay) are excluded so plugin UI never lands there.
function isPrimaryPluginUIWindow(window: BrowserWindow): boolean {
    if (window.isDestroyed()) return false;
    const url = window.webContents.getURL();
    if (!url) return false;
    if (url.includes('settings.html')) return true;
    if (url.includes('index.html')) {
        if (url.includes('#/more-menu')) return false;
        if (url.includes('#/quick-chat')) return false;
        if (url.includes('#/permission-overlay')) return false;
        return true;
    }
    return false;
}

function getPluginUITargetWindow(): BrowserWindow | null {
    const focused = BrowserWindow.getFocusedWindow();
    if (focused && isPrimaryPluginUIWindow(focused)) return focused;

    return BrowserWindow.getAllWindows().find(isPrimaryPluginUIWindow) ?? null;
}

// ============================================================================
// Global Command Registry
// ============================================================================

// Command metadata interface
export interface CommandMetadata {
    id: string;
    pluginId: string;
    title?: string;
    description?: string;
    handler: (...args: unknown[]) => Promise<unknown> | unknown;
}

// Global registry for all plugin commands
const globalCommandRegistry = new Map<string, (...args: unknown[]) => Promise<unknown> | unknown>();

// Global registry for command metadata
const globalCommandMetadata = new Map<string, CommandMetadata>();

// ============================================================================
// G46: plugin liveness (what keeps a plugin's code needed while nothing calls it)
// ============================================================================
//
// The Go server starts this process only on demand. A plugin that just
// registers providers and commands needs it only when one is used, which
// wakes it anyway; one that registers a hook, a tool, a status-bar item or
// a theme, or shows UI while it activates, needs it from launch. Each such
// use is recorded here and reported to Go (server.ts), which then starts
// this process at launch only for a plugin that has one.

const pluginLiveUses = new Map<string, Set<string>>();
const activatingPlugins = new Set<string>();
let pluginRegistryListener: (() => void) | null = null;

/** Called whenever a plugin's liveness or the command registry changes. */
export function setPluginRegistryListener(fn: (() => void) | null): void {
    pluginRegistryListener = fn;
}

function notifyPluginRegistry(): void {
    try {
        pluginRegistryListener?.();
    } catch (error) {
        console.error('[Plugins] registry listener failed:', error);
    }
}

export function markPluginLive(pluginId: string, what: string): void {
    let uses = pluginLiveUses.get(pluginId);
    if (!uses) pluginLiveUses.set(pluginId, (uses = new Set()));
    if (uses.has(what)) return;
    uses.add(what);
    notifyPluginRegistry();
}

export function pluginLiveUsesOf(pluginId: string): string[] {
    return Array.from(pluginLiveUses.get(pluginId) ?? []).sort();
}

/** Brackets a plugin's activate(); UI shown inside it makes the plugin live. */
export function setPluginActivating(pluginId: string, on: boolean): void {
    if (on) {
        activatingPlugins.add(pluginId);
        pluginLiveUses.delete(pluginId); // a fresh activation records afresh
        pluginCodeThemes.delete(pluginId);
    } else {
        activatingPlugins.delete(pluginId);
    }
}

// G361: plugins registering their manifest's themes (pluginManager's
// auto-register). Go reads those from the manifest itself, so they do not
// make a plugin live; a theme its code registers still does.
const manifestThemePlugins = new Set<string>();

export function setPluginManifestThemes(pluginId: string, on: boolean): void {
    if (on) manifestThemePlugins.add(pluginId);
    else manifestThemePlugins.delete(pluginId);
}

// G372: the themes a plugin's code registers while it activates, as plain
// data. Go keeps them with the liveness report and serves them while the
// plugin is dormant, so they do not make it live; a register outside
// activate(), or of anything but strings, still does.
const pluginCodeThemes = new Map<string, ThemeRegistrationOptions[]>();

export function pluginCodeThemesOf(pluginId: string): ThemeRegistrationOptions[] {
    return pluginCodeThemes.get(pluginId) ?? [];
}

function plainThemeOptions(v: unknown): ThemeRegistrationOptions | null {
    if (!v || typeof v !== 'object') return null;
    const o = v as Record<string, unknown>;
    if (typeof o.name !== 'string' || typeof o.displayName !== 'string' || typeof o.type !== 'string') return null;
    if (o.description !== undefined && typeof o.description !== 'string') return null;
    const c = o.colors;
    if (!c || typeof c !== 'object' || Array.isArray(c)) return null;
    const proto = Object.getPrototypeOf(c);
    if (proto !== Object.prototype && proto !== null) return null;
    const colors: Record<string, string> = {};
    for (const [k, x] of Object.entries(c)) {
        if (typeof x !== 'string') return null;
        colors[k] = x;
    }
    return {
        name: o.name,
        displayName: o.displayName,
        type: o.type as ThemeRegistrationOptions['type'],
        colors: colors as unknown as PluginThemeColors,
        description: o.description as string | undefined,
    };
}

export function pluginsActivating(): boolean {
    return activatingPlugins.size > 0;
}

// Provider registrations still initializing (providers.register is async).
const pendingProviderRegistrations = new Set<Promise<unknown>>();

export function providerRegistrationsPending(): boolean {
    return pendingProviderRegistrations.size > 0;
}

export async function providerRegistrationsSettled(): Promise<void> {
    while (pendingProviderRegistrations.size > 0) {
        await Promise.allSettled(Array.from(pendingProviderRegistrations));
    }
}

// The context methods that make a plugin live: always, or when called
// while it activates (UI at launch).
function instrumentLiveness(context: PluginContext, pluginId: string): void {
    const wrap = <T extends object>(target: T, key: string, what: string, always: boolean) => {
        const rec = target as Record<string, unknown>;
        const fn = rec[key];
        if (typeof fn !== 'function') return;
        rec[key] = function (this: unknown, ...args: unknown[]) {
            if ((always || activatingPlugins.has(pluginId)) && !manifestThemePlugins.has(pluginId)) markPluginLive(pluginId, what);
            return (fn as (...a: unknown[]) => unknown).apply(this, args);
        };
    };
    wrap(context.tools, 'register', 'tools.register', true);
    wrap(context.channels, 'register', 'channels.register', true);
    wrap(context.events, 'on', 'events.on', true);
    wrap(context.events, 'once', 'events.once', true);
    const alwaysLiveUI = ['createStatusBarItem', 'createToolbarButton', 'createPanel'];
    for (const key of alwaysLiveUI) wrap(context.ui, key, `ui.${key}`, true);
    const themeApi = context.ui.theme as unknown as Record<string, unknown>;
    const register = themeApi.register;
    if (typeof register === 'function') {
        themeApi.register = function (this: unknown, ...args: unknown[]) {
            const out = (register as (...a: unknown[]) => unknown).apply(this, args);
            if (!manifestThemePlugins.has(pluginId)) {
                const plain = activatingPlugins.has(pluginId) ? plainThemeOptions(args[0]) : null;
                if (plain) {
                    let list = pluginCodeThemes.get(pluginId);
                    if (!list) pluginCodeThemes.set(pluginId, (list = []));
                    list.push(plain);
                    notifyPluginRegistry();
                } else {
                    markPluginLive(pluginId, 'ui.theme.register');
                }
            }
            return out;
        };
    }
    for (const key of Object.keys(context.ui)) {
        if (key === 'theme' || alwaysLiveUI.includes(key)) continue;
        wrap(context.ui, key, `ui.${key}`, false);
    }
}

// ============================================================================
// Global Plugin Tool Registry
// ============================================================================

// Registered plugin tool with metadata
export interface RegisteredPluginTool {
    id: string;
    pluginId: string;
    description: string;
    parameters: z.ZodType;
    outputSafetyMode?: ToolResultSafetyMode;
    execute: (params: unknown, context: ToolContext) => Promise<unknown>;
}

// Global registry for all plugin tools
const globalPluginToolRegistry = new Map<string, RegisteredPluginTool>();

/**
 * Get all registered plugin tools
 */
export function getAllPluginTools(): RegisteredPluginTool[] {
    return Array.from(globalPluginToolRegistry.values());
}

/**
 * Get a plugin tool by ID
 */
export function getPluginTool(toolId: string): RegisteredPluginTool | undefined {
    return globalPluginToolRegistry.get(toolId);
}

/**
 * Check if a plugin tool is registered
 */
export function hasPluginTool(toolId: string): boolean {
    return globalPluginToolRegistry.has(toolId);
}

/**
 * Get all registered commands with their metadata
 */
export function getAllCommands(): CommandMetadata[] {
    return Array.from(globalCommandMetadata.values());
}

/**
 * Get command metadata by ID
 */
export function getCommandMetadata(commandId: string): CommandMetadata | undefined {
    return globalCommandMetadata.get(commandId);
}

/**
 * Execute a command by its full ID (e.g., "toolMonitor.showStats")
 */
export async function executeCommand<T = unknown>(commandId: string, ...args: unknown[]): Promise<T> {
    const handler = globalCommandRegistry.get(commandId);
    if (!handler) {
        throw new Error(`Command not found: ${commandId}`);
    }
    return (await handler(...args)) as T;
}

/**
 * Check if a command is registered
 */
export function hasCommand(commandId: string): boolean {
    return globalCommandRegistry.has(commandId);
}

// ============================================================================
// Plugin Input Box System (IPC-based in-app modal)
// ============================================================================

// Pending input box requests map: requestId -> resolve function
const pendingInputBoxRequests = new Map<string, (value: string | undefined) => void>();

// Broadcast a dismiss event to every window so any modal still showing this
// request (e.g. in a hidden auxiliary window) clears its state. Without this,
// the next time that window becomes visible it will display the stale modal.
function broadcastDismiss(channel: string, requestId: string) {
    for (const win of BrowserWindow.getAllWindows()) {
        if (!win.isDestroyed()) {
            win.webContents.send(channel, requestId);
        }
    }
    pendingHostRequests.delete(requestId);
    sendToPluginUIHost('plugin_ui_dismiss', { requestId });
}

// ============================================================================
// Plugin UI on the native host channel (/ws/plugins, see uiHost.ts)
// ============================================================================

// Requests shown on the host channel, kept so a client that (re)connects
// gets the modal that is still waiting for an answer.
const pendingHostRequests = new Map<string, PluginUIFrame>();

/** Show a request on the native host when no window can; false when none is connected. */
function showOnPluginUIHost(type: string, data: { requestId: string }): boolean {
    if (!sendToPluginUIHost(type, data)) return false;
    pendingHostRequests.set(data.requestId, { type, data });
    return true;
}

/**
 * Settle a pending input box / quick pick / confirm request from the host
 * channel (POST /api/plugins/respond or a plugin_ui_respond frame). `null`
 * is a cancel, as the renderer's respond(null) is.
 */
export function respondPluginUIRequest(requestId: string, value: unknown): boolean {
    let found = false;
    const input = pendingInputBoxRequests.get(requestId);
    if (input) {
        pendingInputBoxRequests.delete(requestId);
        input(value === null || value === undefined ? undefined : String(value));
        found = true;
        broadcastDismiss('plugin-input-box-dismiss', requestId);
    }
    const pick = pendingQuickPickRequests.get(requestId);
    if (pick) {
        pendingQuickPickRequests.delete(requestId);
        pick(value === null ? undefined : value);
        found = true;
        broadcastDismiss('plugin-quick-pick-dismiss', requestId);
    }
    const confirm = pendingConfirmDialogRequests.get(requestId);
    if (confirm) {
        pendingConfirmDialogRequests.delete(requestId);
        confirm(value === true);
        found = true;
        broadcastDismiss('plugin-confirm-dialog-dismiss', requestId);
    }
    return found;
}

setPluginUIResponder(respondPluginUIRequest);
addPluginUIHelloProvider(() => [...pendingHostRequests.values()]);

// withProgress on the host channel. Electron renders no progress UI (the
// task only logs); a native client shows it as a loading toast. Every
// running task is tracked so a client that (re)connects gets it too.
interface HostProgress {
    progressId: string;
    pluginId: string;
    title: string;
    cancellable: boolean;
    message?: string;
    /** Sum of the reported increments, 0–100; unset while indeterminate. */
    percent?: number;
    cancel: () => void;
}

const hostProgress = new Map<string, HostProgress>();

function hostProgressFrame(p: HostProgress): PluginUIFrame {
    return {
        type: 'plugin_progress_show',
        data: { progressId: p.progressId, pluginId: p.pluginId, title: p.title, cancellable: p.cancellable, message: p.message, percent: p.percent },
    };
}

/** Cancel a running withProgress task (POST /api/plugins/progress/cancel or a plugin_progress_cancel frame). */
export function cancelPluginProgress(progressId: string): boolean {
    const p = hostProgress.get(progressId);
    if (!p || !p.cancellable) return false;
    p.cancel();
    return true;
}

setPluginUIProgressCanceller(cancelPluginProgress);
addPluginUIHelloProvider(() => [...hostProgress.values()].map(hostProgressFrame));

// Register IPC handler for input box responses (only once)
let inputBoxHandlerRegistered = false;

function ensureInputBoxHandler() {
    if (inputBoxHandlerRegistered) return;
    inputBoxHandlerRegistered = true;

    if (typeof ipcMain?.handle !== 'function') {
        return;
    }

    ipcMain.handle('plugin-input-box-respond', (_, requestId: string, value: string | null) => {
        const resolve = pendingInputBoxRequests.get(requestId);
        if (resolve) {
            pendingInputBoxRequests.delete(requestId);
            resolve(value === null ? undefined : value);
        }
        broadcastDismiss('plugin-input-box-dismiss', requestId);
    });
}

// ============================================================================
// Plugin Quick Pick System (IPC-based in-app modal)
// ============================================================================

// Pending quick pick requests map: requestId -> resolve function
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const pendingQuickPickRequests = new Map<string, (value: any | undefined) => void>();

// Register IPC handler for quick pick responses (only once)
let quickPickHandlerRegistered = false;

function ensureQuickPickHandler() {
    if (quickPickHandlerRegistered) return;
    quickPickHandlerRegistered = true;

    if (typeof ipcMain?.handle !== 'function') {
        return;
    }

    ipcMain.handle('plugin-quick-pick-respond', (_, requestId: string, value: unknown) => {
        console.log(`[QuickPick] Received response for ${requestId}:`, value);
        const resolve = pendingQuickPickRequests.get(requestId);
        if (resolve) {
            pendingQuickPickRequests.delete(requestId);
            resolve(value === null ? undefined : value);
            console.log(`[QuickPick] Resolved with:`, value === null ? undefined : value);
        } else {
            console.log(`[QuickPick] No pending request found for ${requestId}`);
        }
        broadcastDismiss('plugin-quick-pick-dismiss', requestId);
    });
}

// ============================================================================
// Plugin Confirm Dialog System (IPC-based in-app modal)
// ============================================================================

// Pending confirm dialog requests map: requestId -> resolve function
const pendingConfirmDialogRequests = new Map<string, (value: boolean) => void>();

// Register IPC handler for confirm dialog responses (only once)
let confirmDialogHandlerRegistered = false;

function ensureConfirmDialogHandler() {
    if (confirmDialogHandlerRegistered) return;
    confirmDialogHandlerRegistered = true;

    if (typeof ipcMain?.handle !== 'function') {
        return;
    }

    ipcMain.handle('plugin-confirm-dialog-respond', (_, requestId: string, confirmed: boolean) => {
        const resolve = pendingConfirmDialogRequests.get(requestId);
        if (resolve) {
            pendingConfirmDialogRequests.delete(requestId);
            resolve(confirmed);
        }
        broadcastDismiss('plugin-confirm-dialog-dismiss', requestId);
    });
}

// Tracks in-flight OAuth callback servers by port so a new flow can reclaim a
// port leaked by a prior flow. When a user starts an OAuth flow and abandons
// the browser, that flow's promise stays pending for the full timeout (5 min)
// and its callback server keeps LISTENing — but the server handle is trapped
// in the pending promise's closure, so a re-click can't reach it. Without this
// map, the re-click's server.listen() hits EADDRINUSE, its 'error' handler
// resolves null, and — critically — the listen() success callback that opens
// the browser never runs, leaving the user stuck at "Connecting..." with no
// browser. The map value force-closes the stale server (destroy sockets +
// close) so the port frees up. Keyed by port; module-scoped because each flow
// gets a fresh per-plugin `startOAuthFlow` closure.
const activeOAuthCallbackServers = new Map<number, () => void>();

// Register plugin commands IPC handlers (called once on module load)
let pluginCommandsHandlerRegistered = false;

function ensurePluginCommandsHandler() {
    if (pluginCommandsHandlerRegistered) return;
    pluginCommandsHandlerRegistered = true;

    if (typeof ipcMain?.handle !== 'function') {
        return;
    }

    // IPC handler to get all plugin commands
    ipcMain.handle('plugin-get-commands', () => {
        return getAllCommands().map(cmd => ({
            id: cmd.id,
            pluginId: cmd.pluginId,
            title: cmd.title,
            description: cmd.description,
        }));
    });

    // IPC handler to execute a plugin command
    ipcMain.handle('plugin-execute-command', async (_, commandId: string, ...args: unknown[]) => {
        return executeCommand(commandId, ...args);
    });
}

// Register handlers immediately when module is loaded
ensurePluginCommandsHandler();

// ============================================================================
// Logger Interface
// ============================================================================

export interface Logger {
    info(message: string, ...args: unknown[]): void;
    warn(message: string, ...args: unknown[]): void;
    error(message: string, ...args: unknown[]): void;
    debug(message: string, ...args: unknown[]): void;
}

// ============================================================================
// Storage Interface
// ============================================================================

export interface Storage {
    get<T>(key: string): Promise<T | undefined>;
    get<T>(key: string, defaultValue: T): Promise<T>;
    set(key: string, value: unknown): Promise<void>;
    delete(key: string): Promise<void>;
    keys(): Promise<string[]>;
    clear(): Promise<void>;
}

export interface SecretStorage {
    get(key: string): Promise<string | undefined>;
    set(key: string, value: string): Promise<void>;
    delete(key: string): Promise<void>;
}

// ============================================================================
// Event Types
// ============================================================================

export type EventCallback<T> = (data: T) => void;

export interface Event<T> {
    (listener: EventCallback<T>): Disposable;
}

// ============================================================================
// UI Types
// ============================================================================

export interface NotificationOptions {
    type?: 'info' | 'success' | 'warning' | 'error';
    duration?: number;
    action?: {
        label: string;
        callback: () => void;
    };
}

export interface QuickPickItem<T = string> {
    label: string;
    description?: string;
    detail?: string;
    value: T;
}

export interface QuickPickOptions {
    title?: string;
    placeholder?: string;
    canSelectMany?: boolean;
}

export interface InputBoxOptions {
    title?: string;
    prompt?: string;
    placeholder?: string;
    value?: string;
    password?: boolean;
    validateInput?: (value: string) => string | undefined;
}

export interface ConfirmOptions {
    title?: string;
    confirmLabel?: string;
    cancelLabel?: string;
    type?: 'info' | 'warning' | 'danger';
}

export interface ProgressOptions {
    title: string;
    cancellable?: boolean;
}

export interface ProgressReport {
    increment?: number;
    message?: string;
}

export type ProgressTask<T> = (progress: { report: (value: ProgressReport) => void }, token: { isCancellationRequested: boolean }) => Promise<T>;

export interface StatusBarItem extends Disposable {
    text: string;
    /** SVG markup drawn before the text; `currentColor` follows the theme. */
    icon?: string;
    tooltip?: string;
    command?: string;
    show(): void;
    hide(): void;
}

export interface StatusBarItemOptions {
    id: string;
    alignment: 'left' | 'right';
    priority?: number;
}

export interface Theme {
    id: string;
    name: string;
    type: 'dark' | 'light';
}

export interface ThemeRegistrationOptions {
    name: string;
    displayName: string;
    type: 'dark' | 'light';
    colors: PluginThemeColors;
    description?: string;
}

export { PluginThemeColors, PluginThemeInfo };

// ============================================================================
// Tool Types
// ============================================================================

export interface ToolDefinition<TParams extends z.ZodType = z.ZodType> {
    description: string;
    parameters: TParams;
    outputSafetyMode?: ToolResultSafetyMode;
    execute: (params: z.infer<TParams>, context: ToolContext) => Promise<unknown>;
}

export interface ToolContext {
    threadId: string;
    messageId: string;
    abortSignal?: AbortSignal;
}

// ============================================================================
// Chat Types
// ============================================================================

export interface Message {
    id: string;
    threadId: string;
    role: 'user' | 'assistant' | 'system';
    content: unknown; // Can be string or UIMessage with parts
    createdAt: string;
}

export interface Thread {
    id: string;
    title?: string;
    model?: string;
    createdAt: string;
    updatedAt: string;
}

export interface StreamOptions {
    model: string;
    messages: Message[];
    temperature?: number;
    maxTokens?: number;
}

export interface ResponseChunk {
    type: 'text' | 'tool-call' | 'done';
    content?: string;
    toolCallId?: string;
    toolName?: string;
}

// ============================================================================
// Provider Types
// ============================================================================

export interface Provider {
    id: string;
    name: string;
    type: string;
    enabled: boolean;
}

export interface ProviderModelInfo {
    id: string;
    name: string;
    description?: string;
    contextWindow?: number;
    maxOutputTokens?: number;
    capabilities?: {
        vision?: boolean;
        functionCalling?: boolean;
        streaming?: boolean;
        reasoning?: boolean;
        imageOutput?: boolean;
        /** Thinking levels the model offers (e.g. ['low','medium','high','xhigh','max','ultra']) */
        reasoningLevels?: string[];
        /** Service tiers offered beyond the default (e.g. ['priority'] = Fast mode) */
        serviceTiers?: string[];
        /** The tier used when a chat makes no choice (e.g. the plugin's own Fast setting). */
        defaultServiceTier?: string;
    };
    /** Provider-specific options (e.g., reasoning effort level) */
    providerOptions?: Record<string, unknown>;
}

export interface ProviderChatRequest {
    model: string;
    messages: Array<{
        role: 'user' | 'assistant' | 'system';
        content: string | Array<{ type: string; text?: string; image_url?: { url: string } }>;
    }>;
    stream?: boolean;
    tools?: Array<{
        type: 'function';
        function: {
            name: string;
            description?: string;
            parameters?: Record<string, unknown>;
        };
    }>;
    temperature?: number;
    maxTokens?: number;
    /** Provider-specific options */
    providerOptions?: Record<string, unknown>;
}

export interface ProviderChatResponse {
    content: string;
    usage?: {
        inputTokens: number;
        outputTokens: number;
    };
    finishReason?: 'stop' | 'length' | 'tool_calls' | 'content_filter';
}

export interface ProviderAuthResult {
    success: boolean;
    error?: string;
    /** The user cancelled the sign-in; not an error to report. */
    cancelled?: boolean;
}

/** Per-model quota information */
export interface ProviderAccountModelQuota {
    /** Model name (or limit name, e.g. "primary", "secondary") */
    name: string;
    /** Remaining percentage (0-100) */
    percentage: number;
    /** Reset time in ISO 8601 format */
    resetTime: string;
}

/** Account information for multi-account providers */
export interface ProviderAccountInfo {
    /** Unique identifier for this account */
    id: string;
    /** Account email address */
    email?: string;
    /** Display label for the account */
    label?: string;
    /** Avatar image URL (http(s) or data URI) */
    avatarUrl?: string;
    /** Whether this account is currently rate limited */
    isRateLimited?: boolean;
    /** Timestamp when rate limit expires (ms since epoch) */
    rateLimitResetAt?: number;
    /** Model/limit quota information */
    quota?: {
        models: ProviderAccountModelQuota[];
        lastUpdated?: number;
    };
}

export interface ProviderDefinition {
    /** Unique identifier for this provider */
    id: string;
    /** Display name */
    name: string;
    /** Icon URL or data URI */
    icon?: string;
    /** Description of the provider */
    description?: string;

    // =========================================================================
    // Authentication
    // =========================================================================

    /** Authentication type required by this provider */
    authType: 'none' | 'api-key' | 'oauth';

    /**
     * SDK type to use for this provider.
     * - 'openai': OpenAI SDK (default, uses /responses endpoint)
     * - 'openai-compatible': OpenAI-compatible SDK (more lenient parsing, for custom proxies)
     * - 'google': Google Generative AI SDK (Gemini format)
     * - 'anthropic': Anthropic SDK
     *
     * This determines which AI SDK is used to create the language model.
     * Plugin's custom fetch wrapper will receive requests in the corresponding format.
     */
    sdkType?: 'openai' | 'openai-compatible' | 'google' | 'anthropic';

    /** Check if the provider is currently authenticated */
    isAuthenticated(): Promise<boolean>;

    /**
     * Start the authentication flow.
     * For OAuth: Opens browser, shows input dialog for code, etc.
     * For API key: Shows input dialog for API key.
     */
    authenticate?(): Promise<ProviderAuthResult>;

    /** Clear authentication credentials */
    logout?(): Promise<void>;

    // =========================================================================
    // Multi-Account Support (Optional)
    // =========================================================================

    /** Whether this provider supports multiple accounts */
    supportsMultiAccount?: boolean;

    /**
     * Get list of connected accounts.
     * Only available when supportsMultiAccount is true.
     */
    getAccounts?(): Promise<ProviderAccountInfo[]>;

    /**
     * Remove a specific account by ID.
     * Only available when supportsMultiAccount is true.
     */
    removeAccount?(accountId: string): Promise<void>;

    /**
     * Refresh quota information for all accounts.
     * Only available when supportsMultiAccount is true.
     */
    refreshQuotas?(): Promise<void>;

    // =========================================================================
    // Lifecycle
    // =========================================================================

    /**
     * Called when the provider is registered.
     * Use this to initialize token stores, load cached credentials, etc.
     */
    initialize?(context: ProviderInitContext): Promise<void>;

    /**
     * Called when the provider is unregistered.
     * Use this to clean up resources.
     */
    dispose?(): Promise<void>;

    // =========================================================================
    // Models
    // =========================================================================

    /** Get available models from this provider (may return cached data) */
    getModels(): Promise<ProviderModelInfo[]>;

    /**
     * Fetch fresh models from the provider's backend API.
     * Called when user clicks the "Fetch" button.
     * If not implemented, falls back to getModels().
     */
    fetchModels?(): Promise<ProviderModelInfo[]>;

    // =========================================================================
    // SDK Configuration (like opencode's loader pattern)
    // =========================================================================

    /**
     * Get SDK configuration for this provider.
     * Returns configuration that will be passed to AI SDK's createOpenAI/createAnthropic etc.
     *
     * The custom `fetch` function can intercept requests to:
     * - Add OAuth headers
     * - Transform request/response format
     * - Handle token refresh
     *
     * @example
     * ```typescript
     * async getSDKConfig() {
     *     const accessToken = await this.tokenStore.getValidAccessToken();
     *     return {
     *         apiKey: 'dummy-key',
     *         baseURL: 'https://chatgpt.com/backend-api/codex',
     *         fetch: async (url, init) => {
     *             // Transform request, add headers, etc.
     *             const headers = new Headers(init?.headers);
     *             headers.set('Authorization', `Bearer ${accessToken}`);
     *             return fetch(url, { ...init, headers });
     *         }
     *     };
     * }
     * ```
     */
    getSDKConfig(): Promise<ProviderSDKConfig>;
}

/** SDK configuration returned by plugin providers */
export interface ProviderSDKConfig {
    /** API key (can be a dummy value for OAuth providers) */
    apiKey: string;
    /** Base URL for the API */
    baseURL: string;
    /** Custom fetch function for request interception */
    fetch?: typeof globalThis.fetch;
    /** Additional headers to include in requests */
    headers?: Record<string, string>;
    /**
     * Whether to use OpenAI's Responses API instead of Chat Completions API.
     * Only applies when sdkType is 'openai'.
     * Set to true for providers that require the /responses endpoint (e.g., Codex).
     * @default false
     */
    useResponsesAPI?: boolean;
}

/** Context passed to provider's initialize method */
export interface ProviderInitContext {
    /** Secret storage for tokens and credentials */
    secrets: SecretStorage;
    /** Logger for this provider */
    logger: Logger;
    /** Storage for non-sensitive data */
    storage: Storage;
}

/** Registered provider with metadata */
export interface RegisteredProvider {
    /** The provider definition */
    definition: ProviderDefinition;
    /** ID of the plugin that registered this provider */
    pluginId: string;
    /** When the provider was registered */
    registeredAt: Date;
}

// ============================================================================
// Settings Types
// ============================================================================

export interface SettingsChangeEvent {
    key: string;
    oldValue: unknown;
    newValue: unknown;
}

// ============================================================================
// File Types
// ============================================================================

export interface FileStat {
    type: 'file' | 'directory' | 'symlink';
    size: number;
    mtime: number;
    ctime: number;
}

export type FileType = 'file' | 'directory' | 'symlink' | 'unknown';

export interface WorkspaceFolder {
    id: string;
    path: string;
    name: string;
}

export interface FileSystemWatcher extends Disposable {
    onDidCreate: Event<string>;
    onDidChange: Event<string>;
    onDidDelete: Event<string>;
}

// ============================================================================
// Terminal Types
// ============================================================================

export interface Terminal extends Disposable {
    name: string;
    show(): void;
    hide(): void;
    sendText(text: string): void;
    onDidClose: Event<void>;
}

export interface TerminalOptions {
    name?: string;
    cwd?: string;
    env?: Record<string, string>;
}

// ============================================================================
// Auth Types
// ============================================================================

export interface AuthSession {
    id: string;
    accessToken: string;
    scopes: string[];
    account: {
        id: string;
        label: string;
    };
}

// ============================================================================
// Plugin Context Interface
// ============================================================================

export interface PluginContext {
    // Plugin info
    readonly id: string;
    readonly extensionPath: string;
    readonly storagePath: string;
    readonly globalStoragePath: string;

    // Logging
    readonly logger: Logger;

    // Storage APIs
    readonly storage: {
        local: Storage;
        workspace: Storage;
        secrets: SecretStorage;
    };

    // Tool registration
    readonly tools: {
        register<TParams extends z.ZodType>(id: string, definition: ToolDefinition<TParams>): Disposable;
        unregister(id: string): void;
    };

    // Chats the plugin carries in from another network
    readonly channels: {
        register(definition: ChannelDefinition): PluginChannel;
    };

    // Command registration
    readonly commands: {
        register(
            id: string,
            handlerOrOptions:
                | ((...args: unknown[]) => Promise<unknown> | unknown)
                | {
                      handler: (...args: unknown[]) => Promise<unknown> | unknown;
                      title?: string;
                      description?: string;
                  }
        ): Disposable;
        execute<T>(id: string, ...args: unknown[]): Promise<T>;
    };

    // Event system (hooks)
    readonly events: {
        on<T extends HookName>(hookName: T, handler: HookHandler<T>, options?: { priority?: number }): Disposable;
        once<T extends HookName>(hookName: T, handler: HookHandler<T>): Disposable;
    };

    // UI APIs
    readonly ui: {
        showNotification(message: string, options?: NotificationOptions): void;
        showError(message: string): void;
        showWarning(message: string): void;
        showQuickPick<T>(items: QuickPickItem<T>[], options?: QuickPickOptions): Promise<T | undefined>;
        showInputBox(options?: InputBoxOptions): Promise<string | undefined>;
        showConfirmDialog(message: string, options?: ConfirmOptions): Promise<boolean>;
        withProgress<T>(options: ProgressOptions, task: ProgressTask<T>): Promise<T>;
        createStatusBarItem(options: StatusBarItemOptions): StatusBarItem;
        /** An icon button in the composer's toolbar. */
        createToolbarButton(options: ToolbarButtonOptions): ToolbarButton;
        /** The plugin's own page, in a tab of the side dock. */
        createPanel(options: PluginPanelOptions): PluginPanel;
        openExternal(url: string): Promise<boolean>;
        /**
         * Start an OAuth flow with a local callback server.
         * Opens the browser to authUrl and waits for the callback on the specified port.
         * Returns the authorization code from the callback URL.
         */
        startOAuthFlow(options: {
            authUrl: string;
            callbackPort: number;
            callbackPath?: string; // defaults to '/auth/callback'
            timeout?: number; // defaults to 300000 (5 minutes)
            /**
             * Origins allowed to reach the callback via CORS / Private Network
             * Access preflight. Some IdPs (e.g. xAI's accounts.x.ai) deliver the
             * callback with a fetch from the consent page instead of a plain
             * redirect, which makes Chrome send an OPTIONS preflight to the
             * loopback server first.
             */
            corsOrigins?: string[];
        }): Promise<{ code: string; state?: string } | null>;
        readonly theme: {
            current: Theme;
            onChange: Event<Theme>;
            register(options: ThemeRegistrationOptions): Disposable;
            list(): PluginThemeInfo[];
            getDarkThemes(): PluginThemeInfo[];
            getLightThemes(): PluginThemeInfo[];
        };
    };

    // Chat APIs
    readonly chat: {
        listThreads(): Promise<Thread[]>;
        getThread(id: string): Promise<Thread | undefined>;
        getActiveThread(): Promise<Thread | undefined>;
        createThread(options?: { title?: string; model?: string }): Promise<Thread>;
        getMessages(threadId: string): Promise<Message[]>;
    };

    // Provider APIs
    readonly providers: {
        list(): Promise<Provider[]>;
        get(id: string): Promise<Provider | undefined>;
        register(provider: ProviderDefinition): Disposable;
    };

    // Workspace APIs
    readonly workspace: {
        readonly rootPath: string | undefined;
        readonly workspaceFolders: WorkspaceFolder[];
        readFile(filePath: string): Promise<Uint8Array>;
        writeFile(filePath: string, content: Uint8Array): Promise<void>;
        stat(filePath: string): Promise<FileStat>;
        readDirectory(dirPath: string): Promise<[string, FileType][]>;
        createFileSystemWatcher(pattern: string): FileSystemWatcher;
    };

    // Settings APIs
    readonly settings: {
        get<T>(key: string): T | undefined;
        get<T>(key: string, defaultValue: T): T;
        update(key: string, value: unknown): Promise<void>;
        onDidChange: Event<SettingsChangeEvent>;
    };

    // i18n
    readonly i18n: {
        t(key: string, params?: Record<string, unknown>): string;
        locale: string;
        onDidChangeLocale: Event<string>;
    };
}

// ============================================================================
// Plugin Context Implementation
// ============================================================================

interface PluginContextOptions {
    plugin: PluginInfo;
    checkPermission: (permission: PluginPermission) => boolean;
    requestPermission?: (permission: PluginPermission) => Promise<boolean>;
    getSettings: () => Record<string, unknown>;
    saveSettings: (settings: Record<string, unknown>) => Promise<void>;
    // Callbacks for integration with main app
    showNotification?: (message: string, options?: NotificationOptions) => void;
    listThreads?: () => Promise<Thread[]>;
    getThread?: (id: string) => Promise<Thread | undefined>;
    getActiveThread?: () => Promise<Thread | undefined>;
    getMessages?: (threadId: string) => Promise<Message[]>;
    createThread?: (options?: { title?: string; model?: string }) => Promise<Thread>;
    getProviders?: () => Promise<Provider[]>;
}

// Secret storage encrypted at rest with the key the native app keeps in
// the OS credential store (headless/safe-storage.ts; the shim's own
// safeStorage has no key and seals nothing). Legacy plaintext
// secrets.json files, and those Electron Alma's safeStorage sealed
// ("v10"/"v11", opened when the native app passed Electron's key), are
// adopted and rewritten with the native key on first load, so existing
// logins survive. A file that cannot be read is kept aside
// (secrets.json.unreadable, the first one) before anything is written
// over it, so a sign-in sealed with a key this launch lacks is never
// destroyed.
const SECRETS_FORMAT = 'alma-safestorage-v1';
const NATIVE_SEAL = Buffer.from([0x00, 0x61, 0x6e, 0x31]); // safe-storage.ts MAGIC

export function createPluginSecretStorage(basePath: string, pluginId: string, safeStorage: SafeStorageLike): SecretStorage {
    const secretsFile = path.join(basePath, 'secrets.json');
    let secrets: Record<string, string> = {};
    let unreadable = false;

    const encryptionAvailable = (): boolean => {
        try {
            return safeStorage.isEncryptionAvailable();
        } catch {
            return false;
        }
    };

    const save = () => {
        if (unreadable) {
            unreadable = false;
            const aside = `${secretsFile}.unreadable`;
            try {
                if (!fs.existsSync(aside)) fs.renameSync(secretsFile, aside);
            } catch (error) {
                console.warn(`[Plugins] Could not keep the unreadable secrets of '${pluginId}' aside:`, error);
            }
        }
        let payload: string;
        if (encryptionAvailable()) {
            const data = safeStorage.encryptString(JSON.stringify(secrets)).toString('base64');
            payload = JSON.stringify({ format: SECRETS_FORMAT, data }, null, 2);
        } else {
            // No OS keystore (e.g. headless Linux without libsecret):
            // plaintext is the only option that keeps logins working.
            console.warn(`[Plugins] safeStorage unavailable; writing secrets for '${pluginId}' unencrypted`);
            payload = JSON.stringify(secrets, null, 2);
        }
        fs.writeFileSync(secretsFile, payload, { mode: 0o600 });
        // writeFileSync only applies mode on creation; tighten pre-existing files too.
        try {
            fs.chmodSync(secretsFile, 0o600);
        } catch {
            /* best-effort on non-POSIX filesystems */
        }
    };

    if (fs.existsSync(secretsFile)) {
        try {
            const parsed = JSON.parse(fs.readFileSync(secretsFile, 'utf-8'));
            if (parsed && typeof parsed === 'object' && parsed.format === SECRETS_FORMAT && typeof parsed.data === 'string') {
                const sealed = Buffer.from(parsed.data, 'base64');
                secrets = JSON.parse(safeStorage.decryptString(sealed));
                if (encryptionAvailable() && !sealed.subarray(0, NATIVE_SEAL.length).equals(NATIVE_SEAL)) {
                    // Electron's safeStorage, or the key-less shim's bytes.
                    save();
                    console.log(`[Plugins] Resealed the secrets of '${pluginId}' with the native key`);
                }
            } else if (parsed && typeof parsed === 'object') {
                // Legacy plaintext layout — migrate to encrypted at rest.
                secrets = parsed as Record<string, string>;
                save();
                console.log(`[Plugins] Migrated plaintext secrets for '${pluginId}' to safeStorage encryption`);
            }
        } catch (error) {
            // Unreadable or undecryptable (e.g. OS keychain reset): start
            // fresh — the plugin will ask the user to re-authenticate.
            console.error(`[Plugins] Failed to load secrets for '${pluginId}', resetting:`, error);
            secrets = {};
            unreadable = true;
        }
    }

    return {
        async get(key: string): Promise<string | undefined> {
            return secrets[key];
        },
        async set(key: string, value: string): Promise<void> {
            secrets[key] = value;
            save();
        },
        async delete(key: string): Promise<void> {
            delete secrets[key];
            save();
        },
    };
}

const settingsListeners = new WeakMap<PluginContext, EventCallback<SettingsChangeEvent>[]>();

/** Tells the plugin which of its settings the user changed (settings.onDidChange). */
export function notifyPluginSettings(context: PluginContext, before: Record<string, unknown>, after: Record<string, unknown>): void {
    for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
        if (isDeepStrictEqual(before[key], after[key])) continue;
        for (const listener of [...(settingsListeners.get(context) ?? [])]) {
            try {
                listener({ key, oldValue: before[key], newValue: after[key] });
            } catch (error) {
                console.error('[Plugins] settings.onDidChange:', error);
            }
        }
    }
}

export function createPluginContext(options: PluginContextOptions): PluginContext {
    const { plugin, checkPermission, getSettings, saveSettings } = options;

    const pluginStoragePath = path.join(app.getPath('userData'), 'plugin-storage', plugin.id);
    const globalStoragePath = path.join(app.getPath('userData'), 'plugin-global-storage', plugin.id);

    // Ensure storage directories exist
    fs.mkdirSync(pluginStoragePath, { recursive: true });
    fs.mkdirSync(globalStoragePath, { recursive: true });

    // Create logger
    const logger: Logger = {
        info: (message, ...args) => console.log(`[Plugin:${plugin.id}]`, message, ...args),
        warn: (message, ...args) => console.warn(`[Plugin:${plugin.id}]`, message, ...args),
        error: (message, ...args) => console.error(`[Plugin:${plugin.id}]`, message, ...args),
        debug: (message, ...args) => console.debug(`[Plugin:${plugin.id}]`, message, ...args),
    };

    const safeStorage = keychainSafeStorage.isEncryptionAvailable() ? keychainSafeStorage : shimSafeStorage;
    const createSecretStorage = (basePath: string): SecretStorage => createPluginSecretStorage(basePath, plugin.id, safeStorage);

    // Tool registry
    const registeredTools = new Map<string, ToolDefinition>();

    // Command registry
    const registeredCommands = new Map<string, (...args: unknown[]) => Promise<unknown> | unknown>();

    // Event listeners for cleanup
    const eventListeners: Disposable[] = [];

    // Theme change listeners
    const themeChangeListeners: EventCallback<Theme>[] = [];

    // Settings change listeners
    const settingsChangeListeners: EventCallback<SettingsChangeEvent>[] = [];

    // Locale change listeners
    const localeChangeListeners: EventCallback<string>[] = [];

    const context: PluginContext = {
        id: plugin.id,
        extensionPath: plugin.sourcePath,
        storagePath: pluginStoragePath,
        globalStoragePath,

        logger,

        storage: {
            local: createFileStorage(pluginStoragePath),
            workspace: createFileStorage(path.join(pluginStoragePath, 'workspace')),
            secrets: createSecretStorage(pluginStoragePath),
        },

        tools: {
            register<TParams extends z.ZodType>(id: string, definition: ToolDefinition<TParams>): Disposable {
                if (!checkPermission('tools:register')) {
                    throw new Error(`Plugin ${plugin.id} does not have permission to register tools`);
                }

                const fullId = `${plugin.id}.${id}`;

                // Register to local registry (for backward compatibility)
                registeredTools.set(fullId, definition as unknown as ToolDefinition);

                // Register to global registry (for AI model integration)
                globalPluginToolRegistry.set(fullId, {
                    id: fullId,
                    pluginId: plugin.id,
                    description: definition.description,
                    parameters: definition.parameters,
                    outputSafetyMode: definition.outputSafetyMode,
                    execute: definition.execute as (params: unknown, context: ToolContext) => Promise<unknown>,
                });

                logger.info(`Registered tool: ${fullId}`);

                return {
                    dispose: () => {
                        registeredTools.delete(fullId);
                        globalPluginToolRegistry.delete(fullId);
                        logger.info(`Unregistered tool: ${fullId}`);
                    },
                };
            },
            unregister(id: string): void {
                const fullId = `${plugin.id}.${id}`;
                registeredTools.delete(fullId);
                globalPluginToolRegistry.delete(fullId);
            },
        },

        channels: {
            register(definition: ChannelDefinition): PluginChannel {
                if (!checkPermission('channels:register')) {
                    throw new Error(`Plugin ${plugin.id} does not have permission to register channels`);
                }
                return registerPluginChannel(plugin.id, definition);
            },
        },

        commands: {
            register(
                id: string,
                handlerOrOptions:
                    | ((...args: unknown[]) => Promise<unknown> | unknown)
                    | {
                          handler: (...args: unknown[]) => Promise<unknown> | unknown;
                          title?: string;
                          description?: string;
                      }
            ): Disposable {
                const fullId = `${plugin.id}.${id}`;

                // Support both simple handler and options object
                const isOptions = typeof handlerOrOptions === 'object' && 'handler' in handlerOrOptions;
                const handler = isOptions ? handlerOrOptions.handler : handlerOrOptions;
                const title = isOptions ? handlerOrOptions.title : undefined;
                const description = isOptions ? handlerOrOptions.description : undefined;

                registeredCommands.set(fullId, handler);
                globalCommandRegistry.set(fullId, handler);
                globalCommandMetadata.set(fullId, {
                    id: fullId,
                    pluginId: plugin.id,
                    title,
                    description,
                    handler,
                });
                logger.info(`Registered command: ${fullId}${title ? ` (${title})` : ''}`);
                notifyPluginRegistry();

                return {
                    dispose: () => {
                        registeredCommands.delete(fullId);
                        globalCommandRegistry.delete(fullId);
                        globalCommandMetadata.delete(fullId);
                        logger.info(`Unregistered command: ${fullId}`);
                        notifyPluginRegistry();
                    },
                };
            },
            async execute<T>(id: string, ...args: unknown[]): Promise<T> {
                // Try to find handler in order:
                // 1. Direct lookup with provided id
                // 2. Lookup with plugin prefix (plugin.id + id)
                // 3. Global registry with provided id
                // 4. Global registry with plugin prefix
                const fullId = `${plugin.id}.${id}`;
                const handler =
                    registeredCommands.get(id) || registeredCommands.get(fullId) || globalCommandRegistry.get(id) || globalCommandRegistry.get(fullId);
                if (!handler) {
                    throw new Error(`Command not found: ${id}`);
                }
                return (await handler(...args)) as T;
            },
        },

        events: {
            on<T extends HookName>(hookName: T, handler: HookHandler<T>, opts?: { priority?: number }): Disposable {
                const disposable = pluginHooks.register(plugin.id, hookName, handler, opts);
                eventListeners.push(disposable);
                return disposable;
            },
            once<T extends HookName>(hookName: T, handler: HookHandler<T>): Disposable {
                const wrapper: HookHandler<T> = async (input, output) => {
                    disposable.dispose();
                    return handler(input, output);
                };
                const disposable = pluginHooks.register(plugin.id, hookName, wrapper);
                eventListeners.push(disposable);
                return disposable;
            },
        },

        ui: {
            showNotification(message: string, notificationOptions?: NotificationOptions): void {
                if (!checkPermission('notifications')) {
                    logger.warn('Missing notification permission');
                    return;
                }
                const notification = {
                    message,
                    type: notificationOptions?.type || 'info',
                    duration: notificationOptions?.duration,
                };
                const target = getPluginUITargetWindow();
                if (!target) {
                    sendToPluginUIHost('plugin_notification_show', notification);
                    return;
                }
                target.webContents.send('plugin-notification-show', notification);
            },
            showError(message: string): void {
                this.showNotification(message, { type: 'error' });
            },
            showWarning(message: string): void {
                this.showNotification(message, { type: 'warning' });
            },
            async showQuickPick<T>(items: QuickPickItem<T>[], quickPickOptions?: QuickPickOptions): Promise<T | undefined> {
                logger.info('showQuickPick called with options:', quickPickOptions);

                // Ensure IPC handler is registered
                ensureQuickPickHandler();

                return new Promise(resolve => {
                    const requestId = `quick-pick-${Date.now()}-${Math.random().toString(36).substr(2, 9)}`;
                    logger.info(`showQuickPick requestId: ${requestId}`);

                    // Store resolve function
                    pendingQuickPickRequests.set(requestId, resolve);

                    const request = {
                        requestId,
                        items: items.map(item => ({
                            label: item.label,
                            description: item.description,
                            detail: item.detail,
                            value: item.value,
                        })),
                        title: quickPickOptions?.title,
                        placeholder: quickPickOptions?.placeholder,
                        canSelectMany: quickPickOptions?.canSelectMany,
                    };
                    const target = getPluginUITargetWindow();
                    if (!target) {
                        if (showOnPluginUIHost('plugin_quick_pick_show', request)) return;
                        logger.warn('No window available for showQuickPick');
                        pendingQuickPickRequests.delete(requestId);
                        resolve(undefined);
                        return;
                    }

                    logger.info(`Sending plugin-quick-pick-show to window ${target.id}`);
                    target.webContents.send('plugin-quick-pick-show', request);
                });
            },
            async showInputBox(inputBoxOptions?: InputBoxOptions): Promise<string | undefined> {
                logger.info('showInputBox called with options:', inputBoxOptions);

                // Ensure IPC handler is registered
                ensureInputBoxHandler();

                return new Promise(resolve => {
                    const requestId = `input-box-${Date.now()}-${Math.random().toString(36).substr(2, 9)}`;
                    logger.info(`showInputBox requestId: ${requestId}`);

                    // Store resolve function
                    pendingInputBoxRequests.set(requestId, resolve);

                    const request = {
                        requestId,
                        title: inputBoxOptions?.title,
                        prompt: inputBoxOptions?.prompt,
                        placeholder: inputBoxOptions?.placeholder,
                        value: inputBoxOptions?.value,
                        password: inputBoxOptions?.password,
                    };
                    const target = getPluginUITargetWindow();
                    if (!target) {
                        if (showOnPluginUIHost('plugin_input_box_show', request)) return;
                        logger.warn('No window available for showInputBox');
                        pendingInputBoxRequests.delete(requestId);
                        resolve(undefined);
                        return;
                    }

                    logger.info(`Sending plugin-input-box-show to window ${target.id}`);
                    target.webContents.send('plugin-input-box-show', request);
                });
            },
            async showConfirmDialog(message: string, confirmOptions?: ConfirmOptions): Promise<boolean> {
                logger.info('showConfirmDialog called with message:', message);

                // Ensure IPC handler is registered
                ensureConfirmDialogHandler();

                return new Promise(resolve => {
                    const requestId = `confirm-dialog-${Date.now()}-${Math.random().toString(36).substr(2, 9)}`;
                    logger.info(`showConfirmDialog requestId: ${requestId}`);

                    // Store resolve function
                    pendingConfirmDialogRequests.set(requestId, resolve);

                    const request = {
                        requestId,
                        message,
                        title: confirmOptions?.title,
                        confirmLabel: confirmOptions?.confirmLabel,
                        cancelLabel: confirmOptions?.cancelLabel,
                        type: confirmOptions?.type,
                    };
                    const target = getPluginUITargetWindow();
                    if (!target) {
                        if (showOnPluginUIHost('plugin_confirm_dialog_show', request)) return;
                        logger.warn('No window available for showConfirmDialog');
                        pendingConfirmDialogRequests.delete(requestId);
                        resolve(false);
                        return;
                    }

                    logger.info(`Sending plugin-confirm-dialog-show to window ${target.id}`);
                    target.webContents.send('plugin-confirm-dialog-show', request);
                });
            },
            async withProgress<T>(progressOptions: ProgressOptions, task: ProgressTask<T>): Promise<T> {
                logger.info(`Progress: ${progressOptions.title}`);
                const token = { isCancellationRequested: false };
                const state: HostProgress = {
                    progressId: `progress-${Date.now()}-${Math.random().toString(36).slice(2, 11)}`,
                    pluginId: plugin.id,
                    title: progressOptions?.title || '',
                    cancellable: !!progressOptions?.cancellable,
                    cancel: () => {
                        token.isCancellationRequested = true;
                    },
                };
                hostProgress.set(state.progressId, state);
                const show = hostProgressFrame(state);
                sendToPluginUIHost(show.type, show.data);
                const progress = {
                    report: (value: ProgressReport) => {
                        logger.info(`Progress update: ${value.message || ''} ${value.increment || ''}%`);
                        if (!hostProgress.has(state.progressId)) return;
                        if (typeof value?.message === 'string') state.message = value.message;
                        if (typeof value?.increment === 'number' && Number.isFinite(value.increment)) {
                            state.percent = Math.max(0, Math.min(100, (state.percent ?? 0) + value.increment));
                        }
                        const frame = hostProgressFrame(state);
                        sendToPluginUIHost(frame.type, frame.data);
                    },
                };
                try {
                    return await task(progress, token);
                } finally {
                    hostProgress.delete(state.progressId);
                    sendToPluginUIHost('plugin_progress_end', { progressId: state.progressId });
                }
            },
            createStatusBarItem(statusBarOptions: StatusBarItemOptions): StatusBarItem {
                return statusBarManager.createItem(plugin.id, statusBarOptions);
            },
            createToolbarButton(buttonOptions: ToolbarButtonOptions): ToolbarButton {
                return statusBarManager.createButton(plugin.id, buttonOptions);
            },
            createPanel(panelOptions: PluginPanelOptions): PluginPanel {
                return pluginPanelManager.createPanel(plugin.id, panelOptions);
            },
            async openExternal(url: string): Promise<boolean> {
                logger.info(`openExternal called with URL: ${url}`);
                // No browser here (alma-server): hand a sign-in link to the web UI.
                if (offerLink(plugin.id, url)) return true;
                try {
                    await shell.openExternal(url);
                    logger.info('openExternal succeeded');
                    return true;
                } catch (error) {
                    logger.error('Failed to open external URL:', error);
                    return false;
                }
            },
            async startOAuthFlow(oauthOptions: {
                authUrl: string;
                callbackPort: number;
                callbackPath?: string;
                timeout?: number;
                corsOrigins?: string[];
            }): Promise<{ code: string; state?: string } | null> {
                const { authUrl, callbackPort, callbackPath = '/auth/callback', timeout = 300000, corsOrigins = [] } = oauthOptions;
                logger.info(`Starting OAuth flow on port ${callbackPort}`);

                return new Promise(resolve => {
                    let server: http.Server | null = null;
                    let timeoutId: NodeJS.Timeout | null = null;
                    let isResolved = false;
                    const sockets = new Set<import('net').Socket>();

                    const cleanup = () => {
                        if (timeoutId) {
                            clearTimeout(timeoutId);
                            timeoutId = null;
                        }
                        if (server) {
                            const serverToClose = server;
                            server = null;
                            // Stop tracking this server as reclaimable (only if
                            // we're still the registered owner of the port).
                            if (activeOAuthCallbackServers.get(callbackPort) === forceClose) {
                                activeOAuthCallbackServers.delete(callbackPort);
                            }
                            // Destroy all active connections first
                            for (const socket of sockets) {
                                socket.destroy();
                            }
                            sockets.clear();
                            // Close the server (async but we don't need to wait)
                            serverToClose.close();
                        }
                    };

                    // Force-closes this flow's callback server so a later flow
                    // can reclaim the port even while this promise is still
                    // pending. Registered in activeOAuthCallbackServers below.
                    const forceClose = () => {
                        for (const socket of sockets) {
                            socket.destroy();
                        }
                        sockets.clear();
                        if (server) {
                            try {
                                server.close();
                            } catch {
                                // already closing
                            }
                            server = null;
                        }
                    };

                    let withdrawRemotePrompt: (() => void) | null = null;
                    const safeResolve = (value: { code: string; state?: string } | null) => {
                        if (!isResolved) {
                            isResolved = true;
                            withdrawRemotePrompt?.();
                            cleanup();
                            resolve(value);
                        }
                    };

                    // Set timeout
                    timeoutId = setTimeout(() => {
                        logger.warn('OAuth flow timed out');
                        safeResolve(null);
                    }, timeout);

                    // Create HTTP server for callback
                    server = http.createServer((req, res) => {
                        const url = new URL(req.url || '/', `http://localhost:${callbackPort}`);

                        const origin = req.headers['origin'];
                        if (typeof origin === 'string' && corsOrigins.includes(origin)) {
                            res.setHeader('Access-Control-Allow-Origin', origin);
                            res.setHeader('Access-Control-Allow-Methods', 'GET, OPTIONS');
                            res.setHeader('Access-Control-Allow-Headers', 'Content-Type');
                            // Chrome Private Network Access: a public https page
                            // fetching a loopback address must get this on preflight.
                            res.setHeader('Access-Control-Allow-Private-Network', 'true');
                            res.setHeader('Vary', 'Origin');
                        }

                        if (req.method === 'OPTIONS') {
                            res.writeHead(204);
                            res.end();
                            return;
                        }

                        // Only handle the callback path
                        if (url.pathname !== callbackPath) {
                            res.writeHead(404);
                            res.end('Not Found');
                            return;
                        }

                        const code = url.searchParams.get('code');
                        const state = url.searchParams.get('state');
                        const error = url.searchParams.get('error');

                        if (error) {
                            logger.error(`OAuth error: ${error}`);
                            res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
                            res.end(`
                                <!DOCTYPE html>
                                <html>
                                <head><title>Authorization Failed</title></head>
                                <body style="font-family: system-ui; display: flex; justify-content: center; align-items: center; height: 100vh; margin: 0; background: #1a1a1a; color: #fff;">
                                    <div style="text-align: center;">
                                        <h1 style="color: #ef4444;">Authorization Failed</h1>
                                        <p>Error: ${error}</p>
                                        <p>You can close this window.</p>
                                    </div>
                                </body>
                                </html>
                            `);
                            safeResolve(null);
                            return;
                        }

                        if (!code) {
                            res.writeHead(400);
                            res.end('Missing authorization code');
                            return;
                        }

                        logger.info('OAuth callback received with code');

                        // Send success page
                        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
                        res.end(`
                            <!DOCTYPE html>
                            <html>
                            <head><title>Authorization Successful</title></head>
                            <body style="font-family: system-ui; display: flex; justify-content: center; align-items: center; height: 100vh; margin: 0; background: #1a1a1a; color: #fff;">
                                <div style="text-align: center;">
                                    <h1 style="color: #22c55e;">✓ Authorization Successful</h1>
                                    <p>You can close this window and return to Alma.</p>
                                </div>
                            </body>
                            </html>
                        `);

                        safeResolve({ code, state: state || undefined });
                    });

                    const openBrowser = () => {
                        logger.info(`OAuth callback server listening on port ${callbackPort}`);
                        // No browser here (alma-server): the web UI opens the link on the
                        // user's computer and completes the callback from the pasted address.
                        if (isRemoteSignInHost()) {
                            withdrawRemotePrompt ??= offerCallback(plugin.id, authUrl, `http://localhost:${callbackPort}${callbackPath}`, safeResolve);
                            return;
                        }
                        // Open browser to auth URL
                        shell.openExternal(authUrl).catch(err => {
                            logger.error('Failed to open browser:', err);
                            safeResolve(null);
                        });
                    };

                    // Retry once on EADDRINUSE: a stale server from a prior flow
                    // (see activeOAuthCallbackServers) may still be releasing the
                    // port after we force-closed it below. Any other error, or a
                    // second collision, is terminal.
                    let retriedListen = false;
                    server.on('error', (err: NodeJS.ErrnoException) => {
                        // The stale prior-flow server was already force-closed
                        // before we called listen(); a lingering EADDRINUSE just
                        // means the OS hasn't released the socket yet, so wait a
                        // beat and re-listen on this same server once.
                        if (err.code === 'EADDRINUSE' && !retriedListen && server) {
                            retriedListen = true;
                            const serverToRetry = server;
                            logger.warn(`OAuth port ${callbackPort} busy, retrying listen once`);
                            setTimeout(() => {
                                if (isResolved) return;
                                serverToRetry.listen(callbackPort, '127.0.0.1', openBrowser);
                            }, 250);
                            return;
                        }
                        logger.error('OAuth server error:', err);
                        // A pasted callback address does not need the local port.
                        if (isRemoteSignInHost() && !isResolved) {
                            openBrowser();
                            return;
                        }
                        safeResolve(null);
                    });

                    // Track all connections so we can destroy them on cleanup
                    server.on('connection', socket => {
                        sockets.add(socket);
                        socket.on('close', () => {
                            sockets.delete(socket);
                        });
                    });

                    // Reclaim the port from a leaked prior flow in THIS process
                    // before binding (its promise is still pending, so it never
                    // ran cleanup). Then register ourselves as the owner.
                    activeOAuthCallbackServers.get(callbackPort)?.();
                    activeOAuthCallbackServers.set(callbackPort, forceClose);

                    server.listen(callbackPort, '127.0.0.1', openBrowser);
                });
            },
            theme: {
                current: { id: 'default', name: 'Default', type: 'dark' },
                onChange: (listener: EventCallback<Theme>): Disposable => {
                    themeChangeListeners.push(listener);
                    return {
                        dispose: () => {
                            const idx = themeChangeListeners.indexOf(listener);
                            if (idx !== -1) themeChangeListeners.splice(idx, 1);
                        },
                    };
                },
                register(themeOptions: ThemeRegistrationOptions): Disposable {
                    const themeId = `${plugin.id}:${themeOptions.name}`;
                    const fullTheme: PluginTheme = {
                        id: themeId,
                        pluginId: plugin.id,
                        name: themeOptions.name,
                        displayName: themeOptions.displayName,
                        type: themeOptions.type,
                        colors: themeOptions.colors,
                        description: themeOptions.description,
                        author: typeof plugin.author === 'string' ? plugin.author : plugin.author.name,
                    };
                    themeManager.registerTheme(fullTheme);
                    logger.info(`Registered theme: ${themeOptions.displayName}`);

                    return {
                        dispose: () => {
                            themeManager.unregisterTheme(themeId);
                            logger.info(`Unregistered theme: ${themeOptions.displayName}`);
                        },
                    };
                },
                list(): PluginThemeInfo[] {
                    return themeManager.getThemeInfoList();
                },
                getDarkThemes(): PluginThemeInfo[] {
                    return themeManager.getDarkThemes();
                },
                getLightThemes(): PluginThemeInfo[] {
                    return themeManager.getLightThemes();
                },
            },
        },

        chat: {
            async listThreads(): Promise<Thread[]> {
                if (!checkPermission('chat:read')) {
                    throw new Error('Missing chat:read permission');
                }
                return (await options.listThreads?.()) || [];
            },
            async getThread(id: string): Promise<Thread | undefined> {
                if (!checkPermission('chat:read')) {
                    throw new Error('Missing chat:read permission');
                }
                return options.getThread?.(id);
            },
            async getActiveThread(): Promise<Thread | undefined> {
                if (!checkPermission('chat:read')) {
                    throw new Error('Missing chat:read permission');
                }
                return options.getActiveThread?.();
            },
            async createThread(threadOptions?: { title?: string; model?: string }): Promise<Thread> {
                if (!checkPermission('chat:write')) {
                    throw new Error('Missing chat:write permission');
                }
                const thread = await options.createThread?.(threadOptions);
                if (!thread) {
                    throw new Error('Failed to create thread');
                }
                return thread;
            },
            async getMessages(threadId: string): Promise<Message[]> {
                if (!checkPermission('chat:read')) {
                    throw new Error('Missing chat:read permission');
                }
                return (await options.getMessages?.(threadId)) || [];
            },
        },

        providers: {
            async list(): Promise<Provider[]> {
                return (await options.getProviders?.()) || [];
            },
            async get(id: string): Promise<Provider | undefined> {
                const providers = await this.list();
                return providers.find(p => p.id === id);
            },
            register(provider: ProviderDefinition): Disposable {
                if (!checkPermission('providers:manage')) {
                    throw new Error('Missing providers:manage permission');
                }

                // Create init context for the provider
                const providerStoragePath = path.join(pluginStoragePath, 'providers', provider.id);
                fs.mkdirSync(providerStoragePath, { recursive: true });

                const initContext: ProviderInitContext = {
                    secrets: createSecretStorage(providerStoragePath),
                    logger: {
                        info: (message, ...args) => console.log(`[Provider:${provider.id}]`, message, ...args),
                        warn: (message, ...args) => console.warn(`[Provider:${provider.id}]`, message, ...args),
                        error: (message, ...args) => console.error(`[Provider:${provider.id}]`, message, ...args),
                        debug: (message, ...args) => console.debug(`[Provider:${provider.id}]`, message, ...args),
                    },
                    storage: createFileStorage(providerStoragePath),
                };

                // Register asynchronously but return synchronous Disposable
                let disposeFunc: (() => Promise<void>) | null = null;

                // Start registration (async)
                const registration = providerRegistry
                    .register(plugin.id, provider, initContext)
                    .then(disposable => {
                        disposeFunc = disposable.dispose as () => Promise<void>;
                        logger.info(`Provider '${provider.name}' registered successfully`);
                    })
                    .catch(error => {
                        logger.error(`Failed to register provider '${provider.name}':`, error);
                    })
                    .finally(() => pendingProviderRegistrations.delete(registration));
                pendingProviderRegistrations.add(registration);

                return {
                    dispose: () => {
                        if (disposeFunc) {
                            disposeFunc().catch(error => {
                                logger.error(`Error disposing provider '${provider.id}':`, error);
                            });
                        } else {
                            // If registration hasn't completed yet, unregister by ID
                            const providerId = `plugin:${plugin.id}:${provider.id}`;
                            providerRegistry.unregister(providerId).catch(error => {
                                logger.error(`Error unregistering provider '${provider.id}':`, error);
                            });
                        }
                    },
                };
            },
        },

        workspace: {
            rootPath: undefined,
            workspaceFolders: [],
            async readFile(filePath: string): Promise<Uint8Array> {
                if (!checkPermission('filesystem:read')) {
                    throw new Error('Missing filesystem:read permission');
                }
                return fs.promises.readFile(filePath);
            },
            async writeFile(filePath: string, content: Uint8Array): Promise<void> {
                if (!checkPermission('filesystem:write')) {
                    throw new Error('Missing filesystem:write permission');
                }
                await fs.promises.writeFile(filePath, content);
            },
            async stat(filePath: string): Promise<FileStat> {
                if (!checkPermission('filesystem:read')) {
                    throw new Error('Missing filesystem:read permission');
                }
                const stats = await fs.promises.stat(filePath);
                return {
                    type: stats.isDirectory() ? 'directory' : stats.isSymbolicLink() ? 'symlink' : 'file',
                    size: stats.size,
                    mtime: stats.mtimeMs,
                    ctime: stats.ctimeMs,
                };
            },
            async readDirectory(dirPath: string): Promise<[string, FileType][]> {
                if (!checkPermission('filesystem:read')) {
                    throw new Error('Missing filesystem:read permission');
                }
                const entries = await fs.promises.readdir(dirPath, { withFileTypes: true });
                return entries.map(entry => [entry.name, entry.isDirectory() ? 'directory' : entry.isSymbolicLink() ? 'symlink' : 'file']);
            },
            createFileSystemWatcher(pattern: string): FileSystemWatcher {
                void pattern;
                // TODO: Implement file watcher
                const listeners = {
                    create: [] as EventCallback<string>[],
                    change: [] as EventCallback<string>[],
                    delete: [] as EventCallback<string>[],
                };
                return {
                    onDidCreate: (listener: EventCallback<string>) => {
                        listeners.create.push(listener);
                        return {
                            dispose: () => {
                                const idx = listeners.create.indexOf(listener);
                                if (idx !== -1) listeners.create.splice(idx, 1);
                            },
                        };
                    },
                    onDidChange: (listener: EventCallback<string>) => {
                        listeners.change.push(listener);
                        return {
                            dispose: () => {
                                const idx = listeners.change.indexOf(listener);
                                if (idx !== -1) listeners.change.splice(idx, 1);
                            },
                        };
                    },
                    onDidDelete: (listener: EventCallback<string>) => {
                        listeners.delete.push(listener);
                        return {
                            dispose: () => {
                                const idx = listeners.delete.indexOf(listener);
                                if (idx !== -1) listeners.delete.splice(idx, 1);
                            },
                        };
                    },
                    dispose: () => {
                        listeners.create = [];
                        listeners.change = [];
                        listeners.delete = [];
                    },
                };
            },
        },

        settings: {
            get<T>(key: string, defaultValue?: T): T | undefined {
                // Plugin's own settings don't require permission
                // settings:read permission is only for accessing app-wide settings
                const settings = getSettings();
                const value = settings[key];
                return (value !== undefined ? value : defaultValue) as T;
            },
            async update(key: string, value: unknown): Promise<void> {
                if (!checkPermission('settings:write')) {
                    throw new Error('Missing settings:write permission');
                }
                const settings = getSettings();
                const oldValue = settings[key];
                settings[key] = value;
                await saveSettings(settings);
                // Notify listeners
                settingsChangeListeners.forEach(listener => {
                    listener({ key, oldValue, newValue: value });
                });
            },
            onDidChange: (listener: EventCallback<SettingsChangeEvent>): Disposable => {
                settingsChangeListeners.push(listener);
                return {
                    dispose: () => {
                        const idx = settingsChangeListeners.indexOf(listener);
                        if (idx !== -1) settingsChangeListeners.splice(idx, 1);
                    },
                };
            },
        },

        i18n: {
            t(key: string, params?: Record<string, unknown>): string {
                void params;
                // TODO: Implement i18n
                return key;
            },
            locale: 'en',
            onDidChangeLocale: (listener: EventCallback<string>): Disposable => {
                localeChangeListeners.push(listener);
                return {
                    dispose: () => {
                        const idx = localeChangeListeners.indexOf(listener);
                        if (idx !== -1) localeChangeListeners.splice(idx, 1);
                    },
                };
            },
        },
    };

    settingsListeners.set(context, settingsChangeListeners);
    instrumentLiveness(context, plugin.id);
    return context;
}

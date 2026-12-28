/**
 * Pure policy helpers for the Activity Recorder — no Electron imports so the
 * decisions stay unit-testable on any platform.
 *
 * Background (Linux): on a Wayland session Electron's
 * `desktopCapturer.getSources()` cannot grab the screen silently — every call
 * routes through the xdg-desktop-portal screen-share picker, which pops an
 * interactive "Share screen" dialog. A recorder that snapshots on a timer
 * would spam that dialog every few seconds, so screen capture must be treated
 * as unavailable there.
 */

import * as fs from 'node:fs';
import * as path from 'node:path';

/** Detect a Wayland session from the standard environment variables. */
export function isWaylandSession(env: Record<string, string | undefined> = process.env): boolean {
    const sessionType = (env.XDG_SESSION_TYPE || '').trim().toLowerCase();
    if (sessionType === 'wayland') return true;
    if (sessionType === 'x11') return false;
    return !!env.WAYLAND_DISPLAY;
}

/**
 * True when calling `desktopCapturer.getSources()` would open an interactive
 * system dialog instead of grabbing the screen silently.
 */
export function screenCaptureWouldPrompt(
    platform: NodeJS.Platform = process.platform,
    env: Record<string, string | undefined> = process.env,
    screencopy = false
): boolean {
    // Hyprland, Sway and any compositor that offers wlr-screencopy (niri,
    // river…; `screencopy`, screen-linux.ts probeWaylandScreencopy) grab
    // through grim, which asks nothing (Discord: Alex, lantian_x).
    const wlroots = !!env.WAYLAND_DISPLAY && !!(env.HYPRLAND_INSTANCE_SIGNATURE || env.SWAYSOCK || screencopy);
    return platform === 'linux' && isWaylandSession(env) && !wlroots;
}

/**
 * Whether the recorder should start automatically at app launch.
 *
 * Opt-in everywhere: only an explicit `enabled: true` starts it. It records
 * the screen and analyzes what it saw with the chat model in the background,
 * which nobody should find out about from their proxy log (X: @AnderLu29).
 * Linux was opt-in first: screen grabs there either prompt on every capture
 * (Wayland) or silently record the whole desktop (X11). An install from when
 * macOS/Windows were default-on keeps recording through
 * legacyActivityRecorderOptIn. The headless server never starts it, except
 * under the native desktop app.
 */
export function shouldAutoStartActivityRecorder(
    _platform: NodeJS.Platform,
    arConfig: { enabled?: unknown } | null | undefined,
    env: Record<string, string | undefined> = process.env
): boolean {
    // The headless server has no desktop of its own to record: whatever screen
    // or keyboard it could reach belongs to whoever else is using the machine.
    // The native desktop app's server is headless too, but it runs on the
    // user's own desktop (ALMA_NATIVE_BUNDLE), as computer-use's does.
    if (env.ALMA_HEADLESS === '1' && env.ALMA_NATIVE_BUNDLE !== '1') return false;
    return arConfig?.enabled === true;
}

/**
 * Whether a turn carries the recorder's context: the "Activity Recorder
 * (enabled)" section of the system prompt, and the activity in front of the
 * message. Only the person's own choice counts, read from the settings. It
 * once hung on whether this process had built the recorder's store, which
 * Go starts and stops as it likes: the system prompt gained and lost the
 * section from turn to turn, and each time the provider's prompt cache was
 * thrown away (Discord: xinmm). Go's twin: activityRecorderOn.
 */
export function activityContextOn(settings: unknown): boolean {
    const ar = (settings as { activityRecorder?: { enabled?: unknown } | null } | null | undefined)?.activityRecorder;
    return ar?.enabled === true;
}

/**
 * True when an install from the default-on days should be written down as
 * opted in (`enabled: true`, once): macOS/Windows, no explicit choice stored,
 * and the recorder has recorded something — the user has been using it, so
 * the new opt-in default must not quietly switch it off for them.
 */
export function legacyActivityRecorderOptIn(platform: NodeJS.Platform, arConfig: { enabled?: unknown } | null | undefined, hasRecords: boolean): boolean {
    if (platform === 'linux') return false; // always opt-in there
    if (typeof arConfig?.enabled === 'boolean') return false;
    return hasRecords;
}

/** Whether the activity store holds any session: the recorder has recorded. */
export function hasActivityRecords(sqlite: { prepare(sql: string): { get(): unknown } } | null | undefined): boolean {
    if (!sqlite) return false;
    try {
        return sqlite.prepare('SELECT 1 FROM activity_sessions LIMIT 1').get() !== undefined;
    } catch {
        return false; // no table yet
    }
}

/** Apps whose windows are never captured. Bundle ids as macOS reports them. */
export const DEFAULT_SENSITIVE_APPS: readonly string[] = [
    'com.apple.keychainaccess',
    'com.apple.Passwords',
    'com.1password.1password',
    'com.agilebits.onepassword7',
    'com.bitwarden.desktop',
    'com.lastpass.LastPass',
    'com.dashlane.dashlanephonefinal',
];

/** Default lists shipped before Passwords was added and Bitwarden's id was fixed (server; settings pages). */
const LEGACY_DEFAULT_SENSITIVE_APPS: readonly (readonly string[])[] = [
    [
        'com.apple.keychainaccess',
        'com.1password.1password',
        'com.agilebits.onepassword7',
        'org.bitwarden.desktop',
        'com.lastpass.LastPass',
        'com.dashlane.dashlanephonefinal',
    ],
    ['com.apple.keychainaccess', 'com.1password.1password', 'org.bitwarden.desktop', 'com.lastpass.LastPass'],
];

/**
 * A stored sensitive-apps list, brought up to date: an untouched old default
 * becomes today's default, and Bitwarden's wrong id (`org.bitwarden.desktop`,
 * which no app has — the app is `com.bitwarden.desktop`) is corrected in an
 * edited one. Returns the list itself when nothing changes.
 */
export function upgradeSensitiveApps(list: readonly string[]): readonly string[] {
    const sameSet = (a: readonly string[], b: readonly string[]) => a.length === b.length && b.every(x => a.includes(x));
    if (LEGACY_DEFAULT_SENSITIVE_APPS.some(legacy => sameSet(list, legacy))) return [...DEFAULT_SENSITIVE_APPS];
    if (!list.includes('org.bitwarden.desktop')) return list;
    const out: string[] = [];
    for (const id of list) {
        const fixed = id === 'org.bitwarden.desktop' ? 'com.bitwarden.desktop' : id;
        if (!out.includes(fixed)) out.push(fixed);
    }
    return out;
}

type Settings = Record<string, unknown>;

/**
 * settings.activityRecorder is the recorder's one stored config: the
 * settings pages write it, and PUT /api/activity-recorder/config merges into
 * it. Returns the settings with `partial` merged in and the sensitive-apps
 * list upgraded, or null when that changes nothing.
 */
export function mergeActivityRecorderSettings(settings: Settings, partial: Settings): Settings | null {
    const stored = settings.activityRecorder;
    const current: Settings = stored && typeof stored === 'object' && !Array.isArray(stored) ? (stored as Settings) : {};
    const next: Settings = { ...current, ...partial };
    if (Array.isArray(next.sensitiveApps)) {
        next.sensitiveApps = upgradeSensitiveApps(next.sensitiveApps.filter((x): x is string => typeof x === 'string'));
    }
    if (stored !== undefined && JSON.stringify(next) === JSON.stringify(current)) return null;
    if (stored === undefined && Object.keys(partial).length === 0) return null;
    return { ...settings, activityRecorder: next };
}

/**
 * The packaged helper (resources/activity-helpers, built by server-go's
 * cmd/activity-helpers) when the source it was built from is `source`: a Mac
 * without the Command Line Tools has no swiftc, and there the recorder took
 * screenshots but never read them (Discord: zevin_zh).
 */
export function prebuiltSwiftHelper(resources: string | undefined, name: string, source: string): string | null {
    if (!resources) return null;
    const dir = path.join(resources, 'activity-helpers');
    const bin = path.join(dir, name);
    try {
        if (fs.readFileSync(path.join(dir, `${name}.swift`), 'utf-8') !== source) return null;
        return fs.existsSync(bin) ? bin : null;
    } catch {
        return null;
    }
}

// ── Power and attention pacing ──────────────────────────────────────────────
// The recorder grabbed the screen every 12s and OCR'd every third kept frame
// whatever the Mac was doing: on battery, in Low Power Mode, throttled, or
// with nobody at it for an hour (Discord: Xmegz, ~27% CPU on an M1 Pro).

export interface PowerState {
    onBattery: boolean;
    lowPower: boolean;
    /** The OS is throttling the CPU for heat. */
    hot: boolean;
}

export const NO_POWER_LIMITS: PowerState = { onBattery: false, lowPower: false, hot: false };

/** After this long with no input anywhere, the timed captures stop until input comes back. */
export const DEEP_IDLE_MS = 5 * 60_000;

/** Reads `pmset -g batt`, `pmset -g` and `pmset -g therm` (macOS). */
export function parsePmset(batt: string, settings: string, therm: string): PowerState {
    const onBattery = /drawing from 'Battery Power'/i.test(batt);
    const lowPower = /^\s*(lowpowermode|powermode)\s+1\b/im.test(settings);
    const limit = /CPU_Speed_Limit\s*=\s*(\d+)/i.exec(therm);
    const hot = !!limit && Number(limit[1]) < 100;
    return { onBattery, lowPower, hot };
}

export interface CapturePace {
    /** Run the timed visual-change poll and heartbeat at all. */
    timed: boolean;
    /** Let 1 in this many visual-poll ticks through (before the idle stride). */
    visualStride: number;
    /** Multiplier on ocrEveryN. */
    ocrStride: number;
}

/**
 * How hard the recorder may work. Input-driven captures (a click, a typing
 * pause, an app switch) always stay: they are what the user is doing.
 */
export function capturePace(power: PowerState, deepIdle: boolean): CapturePace {
    if (power.lowPower || power.hot) return { timed: false, visualStride: 1, ocrStride: 3 };
    if (deepIdle) return { timed: false, visualStride: 1, ocrStride: 1 };
    if (power.onBattery) return { timed: true, visualStride: 3, ocrStride: 2 };
    return { timed: true, visualStride: 1, ocrStride: 1 };
}

/** How long an answer of "iPhone Mirroring isn't open" stands. */
const MIRRORING_RECHECK_MS = 60_000;

/**
 * Whether iPhone Mirroring is open. A picture of the Mac's screen then counts
 * as a screenshot on the iPhone too: with the recorder on, WeChat there
 * offered to forward one every few seconds (X: @TTTTTTTcp). It does so with
 * the window behind others as well, so it isn't only an app not to capture in
 * front. `running` is asked once a minute, and at every capture from when the
 * app was seen in front until it quits.
 */
export class IPhoneMirroringWatch {
    private open = false;
    private askedAt = -Infinity;

    constructor(
        private readonly running: () => Promise<boolean>,
        private readonly now: () => number = Date.now
    ) {}

    front(bundleId: string | null | undefined): void {
        if (bundleId === 'com.apple.ScreenContinuity') this.open = true;
    }

    async isOpen(): Promise<boolean> {
        if (!this.open && this.now() - this.askedAt < MIRRORING_RECHECK_MS) return false;
        this.askedAt = this.now();
        this.open = await this.running();
        return this.open;
    }
}

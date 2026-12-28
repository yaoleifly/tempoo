/**
 * Activity Recorder Service
 *
 * Session-based, event-driven recorder. For each "session" (user active window)
 * it collects input events (click/keypress/focus), takes screen snapshots only
 * when something meaningful changes (hash + histogram + pixel dedup), runs
 * Vision OCR on each stored snapshot, and persists everything into SQLite for
 * later AI analysis / semantic search.
 *
 * High level lifecycle:
 *   start()
 *     ├─ compile Swift helpers (background, cached)
 *     ├─ spawn input monitor (click / key / app_focus / lock / unlock)
 *     ├─ open a session on first event
 *     ├─ heartbeat timer  (force snapshot every `heartbeatIntervalMs`)
 *     ├─ idle timer       (close session after `idleThresholdMs`)
 *     ├─ visual change timer (catch video / animation without input)
 *     └─ rotator + OCR + embedder + analyzer all started alongside
 *   stop()
 *     └─ flushes everything, closes any open session
 *
 * Storage layout on disk:
 *   {outputDir}/
 *     snapshots/YYYY-MM-DD/{ts}-{uuid}.jpg
 */

import { execFile, spawn, ChildProcess } from 'child_process';
import { desktopCapturer, nativeImage, powerMonitor, screen as electronScreen } from '../headless/electron-shim';
import { hasNativeHost, nativeScreenShot } from '../window-capture-native-host';
import { probeWaylandScreencopy, waylandScreencopy, wlrootsActiveWindow, wlrootsCompositor, wlrootsScreenShot } from '../screen-linux';
import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import { randomUUID } from 'crypto';

import { ActivityStore, type ActivitySessionRow, type ActivitySnapshotRow, type SnapshotTrigger } from './activityStore';
import {
    capturePace,
    DEEP_IDLE_MS,
    DEFAULT_SENSITIVE_APPS,
    IPhoneMirroringWatch,
    NO_POWER_LIMITS,
    parsePmset,
    prebuiltSwiftHelper,
    screenCaptureWouldPrompt,
    upgradeSensitiveApps,
    type CapturePace,
    type PowerState,
} from './activityRecorderPolicy';
import {
    AppleScriptHelper,
    AppleScriptTimeoutError,
    BROWSER_POLL_TIMEOUT_MS,
    BROWSER_TAB_SWIFT_SOURCE,
    FRONT_WINDOW_TIMEOUT_MS,
    getBrowserAppleScript,
    helperEnv,
    runAppleScript,
} from './browserAppleScript';
import { ActivityRotator, DEFAULT_ROTATOR_CONFIG } from './activityRotator';
import { generateDailySummary } from './activitySummary';
import { redactPII } from './piiRedactor';
import { computerUseManager } from '../tools/computerUseManager';
import { encodeJpeg, shutdownJpegWorker } from '../workers/jpegEncoderClient';

/**
 * Frontmost-process probe for Windows. Shipped to PowerShell as
 * `-EncodedCommand` (base64 UTF-16LE) so no quoting layer ever touches it:
 * the previous inline version wrapped a second `powershell -Command "..."`
 * inside the first and wrote `\"user32.dll\"` for C#, which — because
 * execFile bypasses cmd.exe — reached Add-Type as a literal backslash-quote
 * and failed to compile ("Unrecognized escape sequence") on every tick, so
 * Windows never recorded a single app_focus (Discord #bug-report, 0.4.86).
 */
const WIN_FRONTMOST_LOOP_SCRIPT = [
    'Add-Type \'using System; using System.Runtime.InteropServices; public class W { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); [DllImport("user32.dll")] public static extern int GetWindowThreadProcessId(IntPtr h, out int pid); }\';',
    'while ($null -ne [Console]::In.ReadLine()) {',
    '  $p = 0;',
    '  [W]::GetWindowThreadProcessId([W]::GetForegroundWindow(), [ref]$p) | Out-Null;',
    '  $n = "";',
    '  if ($p -gt 0) { try { $n = (Get-Process -Id $p -ErrorAction Stop).ProcessName } catch {} }',
    '  [Console]::Out.WriteLine($n);',
    '  [Console]::Out.Flush();',
    '}',
].join(' ');
const WIN_FRONTMOST_LOOP_B64 = Buffer.from(WIN_FRONTMOST_LOOP_SCRIPT, 'utf16le').toString('base64');

// ── Config ────────────────────────────────────────────────────────────────

export interface ActivityRecorderConfig {
    enabled: boolean;
    /** Root output directory (snapshots live under here) */
    outputDir: string;
    /** Minimum delay between captures (ms) */
    snapshotDebounceMs: number;
    /** Force capture if no snapshot saved within this window (ms) */
    heartbeatIntervalMs: number;
    /** Close session after N ms of no input events */
    idleThresholdMs: number;
    /** Pause-after-typing capture delay (ms) */
    typingPauseMs: number;
    /** Visual change detection poll interval (ms). 0 disables. */
    visualCheckIntervalMs: number;
    /** Hellinger distance threshold to consider a histogram "changed" */
    histogramChangeThreshold: number;
    /** Pixel diff threshold (0-1) as a fallback dedup layer */
    pixelDiffThreshold: number;
    /** Per-channel tolerance when comparing pixels (0-255) */
    pixelTolerance: number;
    /** Enable Vision-based OCR on stored snapshots */
    enableOcr: boolean;
    /** OCR recognition languages (Vision language codes) */
    ocrLanguages: string[];
    /** Run OCR on 1 in every N snapshots (1 = every; 5 = 1 in 5). */
    ocrEveryN: number;
    /**
     * The user's own redaction rules for OCR text, one regex per entry (a line
     * that isn't a valid regex is literal text). Applied with the built-in
     * PII patterns before the text is stored.
     */
    ocrRedactRules: string[];
    /** Enable global keyboard/mouse monitor (requires Accessibility permission) */
    enableInputMonitor: boolean;
    /** List of app bundle identifiers that suppress captures while frontmost */
    sensitiveApps: string[];
    /** Max retained storage in bytes */
    maxStorageBytes: number;
    /** Capture format: 'jpg' (recommended) or 'png' */
    captureFormat: 'jpg' | 'png';
    /** JPEG quality 1-100 (only when captureFormat === 'jpg') */
    jpegQuality: number;
    /** Poll frontmost browser for URL + tab title. macOS-only (osascript). 0 disables. */
    browserPollIntervalMs: number;
    /**
     * macOS only: capture + encode screenshots in the Computer-Use daemon
     * (ScreenCaptureKit) instead of `desktopCapturer.getSources()` +
     * `nativeImage.toJPEG()` on the Electron main process. Keeps the UI smooth
     * while recording. Falls back to desktopCapturer automatically if the
     * daemon/permission is unavailable.
     */
    nativeCaptureMac: boolean;
}

const DEFAULT_CONFIG: ActivityRecorderConfig = {
    enabled: true,
    outputDir: path.join(os.homedir(), '.alma', 'activity-records'),
    snapshotDebounceMs: 8_000,
    heartbeatIntervalMs: 120_000,
    idleThresholdMs: 30_000,
    typingPauseMs: 1_200,
    visualCheckIntervalMs: 12_000,
    histogramChangeThreshold: 0.05,
    pixelDiffThreshold: 0.02,
    pixelTolerance: 30,
    enableOcr: true,
    ocrLanguages: ['en-US', 'zh-Hans', 'zh-Hant', 'ja'],
    ocrEveryN: 3,
    ocrRedactRules: [],
    enableInputMonitor: true,
    sensitiveApps: [...DEFAULT_SENSITIVE_APPS],
    maxStorageBytes: DEFAULT_ROTATOR_CONFIG.maxTotalBytes,
    captureFormat: 'jpg',
    jpegQuality: 55,
    browserPollIntervalMs: 12_000,
    nativeCaptureMac: true,
};

/** Thumbnail size used for fast pixel / histogram comparison */
const CMP_SIZE = { width: 160, height: 90 };
const FULL_CAPTURE_MAX_LONG_EDGE = 2560;
const HIST_BINS = 32;
const KEY_EVENT_FLUSH_MS = 1_000;
const MAX_KEY_BATCH_SIZE = 40;
const SENSITIVE_EVENT_MIN_INTERVAL_MS = 5_000;
/** Max "skip N-1 of N" stride for the visual-change poll while the user is idle. */
const VISUAL_IDLE_MAX_STRIDE = 5;

// ── Swift helper sources ──────────────────────────────────────────────────

const OCR_SWIFT_SOURCE = `
import Vision
import ImageIO
import Foundation

guard CommandLine.arguments.count > 1 else {
    fputs("Usage: ocr <image_path> [languages]\\n", stderr)
    exit(1)
}

let imagePath = CommandLine.arguments[1]
let languages: [String] = CommandLine.arguments.count > 2
    ? CommandLine.arguments[2].components(separatedBy: ",")
    : ["en-US"]

// ImageIO, not AppKit: NSImage connects to the window server, which on newer
// macOS registers this helper as an Alma app (see the input monitor below).
guard let imageSource = CGImageSourceCreateWithURL(URL(fileURLWithPath: imagePath) as CFURL, nil),
      let cgImage = CGImageSourceCreateImageAtIndex(imageSource, 0, nil) else {
    fputs("Error: Could not load image at \\(imagePath)\\n", stderr)
    exit(1)
}

let request = VNRecognizeTextRequest()
request.recognitionLevel = .accurate
request.recognitionLanguages = languages
request.usesLanguageCorrection = true

let handler = VNImageRequestHandler(cgImage: cgImage, options: [:])
do {
    try handler.perform([request])
} catch {
    fputs("OCR error: \\(error)\\n", stderr)
    exit(1)
}

for observation in request.results ?? [] {
    if let candidate = observation.topCandidates(1).first {
        print(candidate.string)
    }
}
`;

// Input monitor: keystrokes, clicks, app-focus, screen lock.
// Always reports the frontmost app bundle id + name with each event.
const INPUT_MONITOR_SWIFT_SOURCE = `
import Cocoa
import Foundation

setbuf(stdout, nil)

let app = NSApplication.shared
// A background helper: without this the process is a regular app and, since
// it inherits Alma's bundle identity, shows a second Alma icon in the Dock.
// .prohibited, not .accessory: macOS 27 registers this bare executable under
// Alma's bundle id, and a UIElement registration there still produced extra
// Alma icons in the Dock. Global event monitors keep working when prohibited.
app.setActivationPolicy(.prohibited)

func jsonEscape(_ s: String) -> String {
    return s
        .replacingOccurrences(of: "\\\\", with: "\\\\\\\\")
        .replacingOccurrences(of: "\\"", with: "\\\\\\"")
        .replacingOccurrences(of: "\\n", with: "\\\\n")
        .replacingOccurrences(of: "\\r", with: "\\\\r")
        .replacingOccurrences(of: "\\t", with: "\\\\t")
}

func frontmostBundleId() -> String {
    return NSWorkspace.shared.frontmostApplication?.bundleIdentifier ?? ""
}
func frontmostName() -> String {
    return NSWorkspace.shared.frontmostApplication?.localizedName ?? ""
}

func emit(_ payload: String) {
    print(payload)
}

// Clicks
NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { event in
    let loc = NSEvent.mouseLocation
    let ts = Int(Date().timeIntervalSince1970 * 1000)
    let button = event.type == .leftMouseDown ? "left" : "right"
    let bundle = jsonEscape(frontmostBundleId())
    let appName = jsonEscape(frontmostName())
    emit("{\\"type\\":\\"click\\",\\"button\\":\\"\\(button)\\",\\"x\\":\\(Int(loc.x)),\\"y\\":\\(Int(loc.y)),\\"timestamp\\":\\(ts),\\"bundleId\\":\\"\\(bundle)\\",\\"appName\\":\\"\\(appName)\\"}")
}

// Keys
NSEvent.addGlobalMonitorForEvents(matching: [.keyDown]) { event in
    let ts = Int(Date().timeIntervalSince1970 * 1000)
    let modifiers = event.modifierFlags.rawValue
    let bundle = jsonEscape(frontmostBundleId())
    let appName = jsonEscape(frontmostName())
    emit("{\\"type\\":\\"keypress\\",\\"keyCode\\":\\(event.keyCode),\\"modifiers\\":\\(modifiers),\\"timestamp\\":\\(ts),\\"bundleId\\":\\"\\(bundle)\\",\\"appName\\":\\"\\(appName)\\"}")
}

// App focus changes
let nc = NSWorkspace.shared.notificationCenter
nc.addObserver(forName: NSWorkspace.didActivateApplicationNotification, object: nil, queue: nil) { note in
    let ts = Int(Date().timeIntervalSince1970 * 1000)
    guard let nsApp = note.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication else { return }
    let bundle = jsonEscape(nsApp.bundleIdentifier ?? "")
    let appName = jsonEscape(nsApp.localizedName ?? "")
    emit("{\\"type\\":\\"app_focus\\",\\"timestamp\\":\\(ts),\\"bundleId\\":\\"\\(bundle)\\",\\"appName\\":\\"\\(appName)\\"}")
}

// Lock / unlock via distributed notifications
let dnc = DistributedNotificationCenter.default()
dnc.addObserver(forName: NSNotification.Name("com.apple.screenIsLocked"), object: nil, queue: nil) { _ in
    let ts = Int(Date().timeIntervalSince1970 * 1000)
    emit("{\\"type\\":\\"lock\\",\\"timestamp\\":\\(ts)}")
}
dnc.addObserver(forName: NSNotification.Name("com.apple.screenIsUnlocked"), object: nil, queue: nil) { _ in
    let ts = Int(Date().timeIntervalSince1970 * 1000)
    emit("{\\"type\\":\\"unlock\\",\\"timestamp\\":\\(ts)}")
}

app.run()
`;

// ── FNV-64a hash on grayscale thumbnail (fast dedup key) ──────────────────

function fnv1aGrayscaleHash(bitmap: Buffer): string {
    // 32-bit FNV-1a via Math.imul. The previous implementation did a BigInt
    // multiply + xor + mask *per pixel*, which is ~10-50x slower than integer
    // math and ran synchronously on the Electron main process for every capture
    // attempt (including duplicates) — a real source of UI jank. A 32-bit hash
    // is plenty here: it's only an exact-duplicate fast path; the histogram +
    // pixel-diff layers are the real dedup safety net, so the rare 32-bit
    // collision simply falls through to them.
    let hash = 0x811c9dc5; // FNV-1a 32-bit offset basis
    for (let i = 0; i < bitmap.length; i += 4) {
        // luminance-ish: (r*77 + g*150 + b*29) >> 8
        const gray = (bitmap[i] * 77 + bitmap[i + 1] * 150 + bitmap[i + 2] * 29) >>> 8;
        hash ^= gray;
        hash = Math.imul(hash, 0x01000193); // FNV-1a 32-bit prime
    }
    return (hash >>> 0).toString(16).padStart(8, '0');
}

// ── Histogram (32-bin grayscale) ──────────────────────────────────────────

function computeGrayHistogram(bitmap: Buffer): number[] {
    const bins = new Array<number>(HIST_BINS).fill(0);
    let total = 0;
    for (let i = 0; i < bitmap.length; i += 4) {
        const gray = (bitmap[i] * 77 + bitmap[i + 1] * 150 + bitmap[i + 2] * 29) >>> 8;
        const bin = Math.min(HIST_BINS - 1, Math.floor((gray / 256) * HIST_BINS));
        bins[bin]++;
        total++;
    }
    if (total === 0) return bins;
    for (let i = 0; i < HIST_BINS; i++) bins[i] /= total;
    return bins;
}

function hellingerDistance(a: number[], b: number[]): number {
    if (a.length !== b.length) return 1;
    let acc = 0;
    for (let i = 0; i < a.length; i++) {
        const d = Math.sqrt(Math.max(0, a[i])) - Math.sqrt(Math.max(0, b[i]));
        acc += d * d;
    }
    return Math.sqrt(acc) / Math.SQRT2;
}

function pixelDiffFraction(a: Buffer, b: Buffer, tolerance: number): number {
    if (a.length !== b.length) return 1;
    let diff = 0;
    const total = a.length / 4;
    for (let i = 0; i < a.length; i += 4) {
        const dr = Math.abs(a[i] - b[i]);
        const dg = Math.abs(a[i + 1] - b[i + 1]);
        const db = Math.abs(a[i + 2] - b[i + 2]);
        if (dr > tolerance || dg > tolerance || db > tolerance) diff++;
    }
    return diff / total;
}

// ── Capture backoff ───────────────────────────────────────────────────────

class BackoffCounter {
    private failures = 0;
    private nextAllowedAt = 0;
    constructor(
        private readonly base = 500,
        private readonly cap = 30_000
    ) {}
    shouldSkip(): boolean {
        return Date.now() < this.nextAllowedAt;
    }
    recordSuccess(): void {
        this.failures = 0;
        this.nextAllowedAt = 0;
    }
    recordFailure(): void {
        this.failures = Math.min(this.failures + 1, 16);
        const delay = Math.min(this.cap, this.base * Math.pow(2, this.failures - 1));
        this.nextAllowedAt = Date.now() + delay;
    }
}

// ── Service ───────────────────────────────────────────────────────────────

interface FrontmostState {
    bundleId: string | null;
    appName: string | null;
}

interface PendingKeypress {
    firstTimestamp: number;
    lastTimestamp: number;
    count: number;
    lastKeyCode: number | null;
    modifiers: number | null;
    appName: string | null;
}

export class ActivityRecorderService {
    private config: ActivityRecorderConfig;
    private readonly store: ActivityStore;
    private readonly rotator: ActivityRotator;

    private isRunning = false;
    private currentSession: ActivitySessionRow | null = null;

    private idleTimer: NodeJS.Timeout | null = null;
    private heartbeatTimer: NodeJS.Timeout | null = null;
    private visualTimer: NodeJS.Timeout | null = null;
    private typingPauseTimer: NodeJS.Timeout | null = null;
    private dailySummaryTimer: NodeJS.Timeout | null = null;
    private browserPollTimer: NodeJS.Timeout | null = null;
    private lastBrowserVisit: { app: string; url: string; title: string } | null = null;
    /** The last window title read over Accessibility (apps AppleScript can't read). */
    private lastWindowTitle: { app: string; title: string } | null = null;
    /** One osascript at a time: a poll waiting on a consent prompt must not be joined by another. */
    private browserPollInFlight = false;
    /** Browsers that timed out, refused Automation or kept failing: not polled again until restart. */
    private browserPollDisabled = new Set<string>();
    private browserPollFailures = new Map<string, number>();
    /** Runs the browser AppleScript; 'osascript' when the helper could not be built. */
    private browserScriptRunner: AppleScriptHelper | 'osascript' | null = null;
    private inputMonitorProcess: ChildProcess | null = null;
    private inputBuffer = '';

    // Capture state
    private prevThumbnail: Buffer | null = null;
    private prevHistogram: number[] | null = null;
    private prevHashHex: string | null = null;
    private lastCaptureAttemptAt = 0;
    private lastInputAt = 0;
    private visualIdleTicks = 0;
    private visualPowerTicks = 0;
    private power: PowerState = NO_POWER_LIMITS;
    private powerTimer: NodeJS.Timeout | null = null;
    private captureInFlight = false;
    private readonly mirroring = new IPhoneMirroringWatch(
        () => new Promise(resolve => execFile('/usr/bin/pgrep', ['-x', 'iPhone Mirroring'], { timeout: 5_000 }, err => resolve(!err)))
    );
    // Native (ScreenCaptureKit-via-daemon) capture: null = not yet probed,
    // true = in use, false = unavailable this session (fell back to desktopCapturer).
    private useNativeCapture: boolean | null = null;
    private backoff = new BackoffCounter();
    private snapshotsSinceLastOcr = 0;
    private screenLocked = false;
    private frontmost: FrontmostState = { bundleId: null, appName: null };
    private pendingCaptureTimer: NodeJS.Timeout | null = null;
    private pendingCaptureTrigger: SnapshotTrigger | null = null;
    private keypressFlushTimer: NodeJS.Timeout | null = null;
    private pendingKeypress: PendingKeypress | null = null;
    private lastSensitiveEventAt = 0;

    // Compile cache
    private ocrBinaryPath: string | null = null;
    private inputMonitorBinaryPath: string | null = null;
    private readonly cacheDir: string;

    // Hooks for external consumers (analyzer / embedder) injected on start
    private onSessionClosed: ((session: ActivitySessionRow) => void) | null = null;
    private onSnapshotStored: ((snap: ActivitySnapshotRow, ocrText: string | null) => void) | null = null;

    constructor(store: ActivityStore, config?: Partial<ActivityRecorderConfig>) {
        this.store = store;
        this.config = normalizeConfig({ ...DEFAULT_CONFIG, ...config });
        this.cacheDir = path.join(os.homedir(), '.alma', 'cache', 'activity-recorder');
        this.rotator = new ActivityRotator(
            this.store,
            {
                ...DEFAULT_ROTATOR_CONFIG,
                maxTotalBytes: this.config.maxStorageBytes,
            },
            undefined,
            // Event pruning and vacuum wait until no input for 5 minutes.
            () => !this.isUserActive(5 * 60_000)
        );
    }

    // ── Public API ─────────────────────────────────────────────────────

    getConfig(): ActivityRecorderConfig {
        return { ...this.config };
    }

    /** Merge `partial` in; a running recorder restarts only when the config actually changed. */
    updateConfig(partial: Partial<ActivityRecorderConfig>): void {
        const next = normalizeConfig({ ...this.config, ...partial });
        if (JSON.stringify(next) === JSON.stringify(this.config)) return;
        const wasRunning = this.isRunning;
        if (wasRunning) this.stop();
        this.config = next;
        if (wasRunning && this.config.enabled) this.start();
    }

    isActive(): boolean {
        return this.isRunning;
    }

    /**
     * True if the user produced input (click/keypress/focus) within `withinMs`.
     * Background workers (embedder, analyzer) use this to yield while the user
     * is actively interacting, so their periodic CPU/model work never makes the
     * UI feel laggy mid-use. macOS only (driven by the input monitor); on other
     * platforms there's no input signal, so this returns false (never defers).
     */
    isUserActive(withinMs = 6_000): boolean {
        if (!this.lastInputAt) return false;
        return Date.now() - this.lastInputAt < withinMs;
    }

    getStatus(): {
        running: boolean;
        currentSessionId: string | null;
        screenLocked: boolean;
        frontmost: FrontmostState;
        config: ActivityRecorderConfig;
        outputDir: string;
        totalBytes: number;
        sessionCount: number;
    } {
        return {
            running: this.isRunning,
            currentSessionId: this.currentSession?.id ?? null,
            screenLocked: this.screenLocked,
            frontmost: { ...this.frontmost },
            config: this.getConfig(),
            outputDir: this.config.outputDir,
            totalBytes: this.store.totalStorageBytes(),
            sessionCount: this.store.countSessions(),
        };
    }

    /**
     * go-bridge(activity, B87a): the day-rollover summary's generator. It
     * resolves false when the Go server handed it back.
     */
    private remoteDailySummary: ((dateKey: string) => Promise<boolean>) | null = null;

    setRemoteDailySummary(fn: ((dateKey: string) => Promise<boolean>) | null): void {
        this.remoteDailySummary = fn;
    }

    setCallbacks(callbacks: {
        onSessionClosed?: (session: ActivitySessionRow) => void;
        onSnapshotStored?: (snap: ActivitySnapshotRow, ocrText: string | null) => void;
    }): void {
        this.onSessionClosed = callbacks.onSessionClosed ?? null;
        this.onSnapshotStored = callbacks.onSnapshotStored ?? null;
    }

    start(): void {
        if (this.isRunning) return;
        // G24: the Go server runs the recorder; a second one here would
        // record every session twice.
        if (process.env.ALMA_GO_ACTIVITY_RECORDER === '1') return;
        if (process.platform !== 'darwin' && process.platform !== 'win32' && process.platform !== 'linux') {
            console.warn(`[ActivityRecorder] Unsupported platform: ${process.platform}`);
            return;
        }
        // Linux/Wayland: desktopCapturer.getSources() cannot grab silently —
        // every capture opens the xdg-desktop-portal "Share screen" picker.
        // A timer-driven recorder would spam that dialog, so refuse to run.
        // Ask the compositor whether grim can grab here before deciding.
        if (process.platform === 'linux' && process.env.WAYLAND_DISPLAY && waylandScreencopy() === null) {
            void probeWaylandScreencopy().then(() => this.start());
            return;
        }
        if (screenCaptureWouldPrompt(process.platform, process.env, waylandScreencopy() === true)) {
            console.warn('[ActivityRecorder] Not starting: Wayland session detected — screen capture requires an interactive portal dialog per grab.');
            return;
        }

        console.log(`[ActivityRecorder] Starting on ${process.platform}…`);
        this.isRunning = true;

        fs.mkdirSync(this.snapshotsDir(), { recursive: true });
        // Native-capture scratch dir; clear any leftovers from a previous run.
        this.useNativeCapture = null;
        try {
            fs.rmSync(this.captureTmpDir(), { recursive: true, force: true });
        } catch {
            /* ignore */
        }
        fs.mkdirSync(this.captureTmpDir(), { recursive: true });

        // macOS gets the rich Swift-based input monitor (click / key / app_focus / lock).
        // Other platforms use powerMonitor for lock/unlock + PowerShell/xdotool polling for
        // active window (see startFocusPoller). Heartbeat + visual-change capture still work.
        if (process.platform === 'darwin') {
            this.ensureSwiftBinaries().catch(err => console.error('[ActivityRecorder] Failed to compile Swift helpers:', err));
            if (this.config.enableInputMonitor) {
                this.startInputMonitor();
            }
        } else {
            this.startFocusPoller();
        }

        // Cross-platform: powerMonitor lock/unlock/suspend/resume
        this.startPowerMonitorHooks();

        // Heartbeat: capture on a timer even if no input happened
        // Battery, Low Power Mode and thermal throttling slow or pause the
        // timed captures (capturePace); probed once a minute.
        this.probePower();
        this.powerTimer = setInterval(() => this.probePower(), 60_000);

        this.heartbeatTimer = setInterval(() => {
            if (!this.pace().timed) return;
            this.maybeCapture('heartbeat').catch(err => console.error('[ActivityRecorder] heartbeat capture error:', err));
        }, this.config.heartbeatIntervalMs);

        // Visual change detector: low-frequency check so videos/animations still
        // get captured. Skipped when screen locked or no session yet.
        //
        // A `desktopCapturer.getSources()` call grabs the *entire* screen (the
        // small thumbnailSize only shrinks the returned bitmap, not the grab),
        // so each tick contends with the GPU/compositor. To keep the UI smooth:
        //   • Skip the poll when an input-driven capture already happened within
        //     this window — the screen state is fresh, the grab would be redundant.
        //   • Back off geometrically while the user is idle/AFK (no input), so a
        //     static screen isn't grabbed every 12s forever. The poll still fires
        //     periodically (capped at VISUAL_IDLE_MAX_INTERVAL) to catch video.
        if (this.config.visualCheckIntervalMs > 0) {
            const baseMs = this.config.visualCheckIntervalMs;
            // Idle backoff relies on `lastInputAt`, which is only populated by the
            // macOS input monitor. On other platforms the visual poll is one of the
            // few capture triggers, so we keep it at the fixed interval there.
            const inputTracked = process.platform === 'darwin' && this.config.enableInputMonitor;
            this.visualTimer = setInterval(() => {
                const now = Date.now();
                // Redundant with a just-taken input capture → skip.
                if (now - this.lastCaptureAttemptAt < baseMs) {
                    this.visualIdleTicks = 0;
                    return;
                }
                const pace = this.pace(now);
                if (!pace.timed) return;
                if (pace.visualStride > 1 && ++this.visualPowerTicks % pace.visualStride !== 0) return;
                // Idle backoff: once there's been no input for a while, only let
                // 1 in N ticks through (N grows with idle time, capped).
                if (inputTracked) {
                    const idleMs = now - this.lastInputAt;
                    if (idleMs > this.config.idleThresholdMs) {
                        this.visualIdleTicks++;
                        const stride = Math.min(VISUAL_IDLE_MAX_STRIDE, 1 + Math.floor(idleMs / (baseMs * 4)));
                        if (this.visualIdleTicks % stride !== 0) return;
                    } else {
                        this.visualIdleTicks = 0;
                    }
                }
                this.maybeCapture('visual_change', { dedupOnly: true }).catch(err => console.error('[ActivityRecorder] visual change error:', err));
            }, baseMs);
        }

        // Rotator
        this.rotator.start();

        // Browser URL + tab-title poller (macOS only). Adds `browser_visit` and
        // `window_title` events into the current session so the analyzer has
        // structured context (URLs, tab titles) instead of hoping OCR caught them.
        if (process.platform === 'darwin' && this.config.browserPollIntervalMs > 0) {
            this.prepareBrowserScriptRunner();
            this.browserPollTimer = setInterval(() => {
                this.pollBrowserVisit().catch(err => console.error('[ActivityRecorder] browser poll error:', err));
            }, this.config.browserPollIntervalMs);
        }

        // Daily summary scheduler — every 15min, ensure yesterday's daily summary has
        // been generated (with narrative). Idempotent: the upsert just no-ops if the
        // row already exists and isn't partial.
        this.dailySummaryTimer = setInterval(
            () => {
                this.maybeGenerateYesterdaysSummary().catch(err => console.error('[ActivityRecorder] daily summary error:', err));
            },
            15 * 60 * 1000
        );
        // Kick once 2 minutes after startup
        setTimeout(() => {
            this.maybeGenerateYesterdaysSummary().catch(() => {});
        }, 120_000);

        // Resume any leftover open session as closed (clean shutdown recovery)
        for (const s of this.store.listOpenSessions()) {
            this.store.closeSession(s.id, Date.now());
        }

        console.log(
            `[ActivityRecorder] Running — debounce ${this.config.snapshotDebounceMs}ms, heartbeat ${this.config.heartbeatIntervalMs}ms, ` +
                `output ${this.config.outputDir}`
        );
    }

    stop(): void {
        if (!this.isRunning) return;
        console.log('[ActivityRecorder] Stopping…');
        this.isRunning = false;

        this.flushPendingKeypresses();
        this.clearAllTimers();
        this.stopInputMonitor();
        this.stopFocusPoller();
        this.stopPowerMonitorHooks();
        this.rotator.stop();
        this.closeCurrentSession('shutdown');

        this.prevThumbnail = null;
        this.prevHistogram = null;
        this.prevHashHex = null;
        this.lastCaptureAttemptAt = 0;
        shutdownJpegWorker();
    }

    // ── Session lifecycle ─────────────────────────────────────────────

    private ensureSession(trigger: 'idle' | 'manual' = 'idle'): ActivitySessionRow {
        if (this.currentSession) return this.currentSession;
        this.currentSession = this.store.createSession({ triggerKind: trigger });
        this.resetIdleTimer();
        return this.currentSession;
    }

    private resetIdleTimer(): void {
        if (this.idleTimer) clearTimeout(this.idleTimer);
        this.idleTimer = setTimeout(() => {
            this.closeCurrentSession('idle');
        }, this.config.idleThresholdMs);
    }

    private closeCurrentSession(reason: 'idle' | 'shutdown'): void {
        if (!this.currentSession) return;
        this.flushPendingKeypresses();
        const session = this.currentSession;
        this.currentSession = null;
        if (this.idleTimer) {
            clearTimeout(this.idleTimer);
            this.idleTimer = null;
        }
        try {
            this.store.closeSession(session.id);
            const final = this.store.getSession(session.id) ?? session;
            console.log(
                `[ActivityRecorder] session closed (${reason}): ${final.id} events=${final.eventCount} snapshots=${final.snapshotCount} duration=${final.durationMs}ms`
            );
            if (this.onSessionClosed) this.onSessionClosed(final);
        } catch (err) {
            console.error('[ActivityRecorder] closeSession error:', err);
        }
    }

    // ── Input event handling ──────────────────────────────────────────

    private startInputMonitor(): void {
        this.ensureSwiftBinaries()
            .then(() => {
                if (!this.inputMonitorBinaryPath || !this.isRunning) return;
                console.log('[ActivityRecorder] Starting input monitor…');
                const proc = spawn(this.inputMonitorBinaryPath, [], { stdio: ['ignore', 'pipe', 'pipe'], env: helperEnv() });

                proc.stdout?.on('data', (chunk: Buffer) => {
                    this.inputBuffer += chunk.toString('utf-8');
                    const lines = this.inputBuffer.split('\n');
                    this.inputBuffer = lines.pop() ?? '';
                    for (const line of lines) {
                        const trimmed = line.trim();
                        if (!trimmed) continue;
                        try {
                            this.handleInputLine(JSON.parse(trimmed));
                        } catch {
                            /* malformed — ignore */
                        }
                    }
                });
                proc.stderr?.on('data', (chunk: Buffer) => {
                    const msg = chunk.toString('utf-8').trim();
                    if (msg) console.error('[ActivityRecorder] input monitor stderr:', msg);
                });
                proc.on('exit', code => {
                    console.log(`[ActivityRecorder] input monitor exited (${code})`);
                    this.inputMonitorProcess = null;
                    if (code !== 0 && this.isRunning) {
                        console.warn(
                            '[ActivityRecorder] input monitor died — grant Accessibility permission in ' +
                                'System Settings > Privacy & Security > Accessibility'
                        );
                    }
                });
                this.inputMonitorProcess = proc;
            })
            .catch(err => console.error('[ActivityRecorder] failed to start input monitor:', err));
    }

    private stopInputMonitor(): void {
        if (this.inputMonitorProcess) {
            try {
                this.inputMonitorProcess.kill('SIGTERM');
            } catch {
                /* ignore */
            }
            this.inputMonitorProcess = null;
        }
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private handleInputLine(payload: any): void {
        if (!payload || typeof payload.type !== 'string') return;

        const kind = payload.type as string;
        const ts = typeof payload.timestamp === 'number' ? payload.timestamp : Date.now();

        if (kind === 'lock') {
            this.flushPendingKeypresses();
            this.screenLocked = true;
            this.ensureSession();
            this.store.insertEvent(this.currentSession!.id, {
                timestamp: ts,
                kind: 'lock',
                appName: this.frontmost.appName,
                data: {},
            });
            this.closeCurrentSession('idle');
            return;
        }
        if (kind === 'unlock') {
            this.screenLocked = false;
            // Force fresh comparison baseline on unlock
            this.prevThumbnail = null;
            this.prevHistogram = null;
            this.prevHashHex = null;
            this.ensureSession();
            this.store.insertEvent(this.currentSession!.id, {
                timestamp: ts,
                kind: 'unlock',
                appName: this.frontmost.appName,
                data: {},
            });
            return;
        }

        if (payload.bundleId || payload.appName) {
            this.frontmost = {
                bundleId: payload.bundleId || this.frontmost.bundleId,
                appName: payload.appName || this.frontmost.appName,
            };
            this.mirroring.front(this.frontmost.bundleId);
        }

        if (this.screenLocked) return;
        if (this.isSensitiveAppFocused()) {
            // Still keep a sparse activity marker, but never capture screen or
            // write one SQLite row per keypress while a sensitive app is focused.
            if (ts - this.lastSensitiveEventAt >= SENSITIVE_EVENT_MIN_INTERVAL_MS) {
                this.flushPendingKeypresses();
                this.ensureSession();
                this.store.insertEvent(this.currentSession!.id, {
                    timestamp: ts,
                    kind: 'system',
                    appName: this.frontmost.appName,
                    data: { suppressed: true, reason: 'sensitive_app' },
                });
                this.lastSensitiveEventAt = ts;
            }
            return;
        }

        const session = this.ensureSession();
        this.resetIdleTimer();
        this.lastInputAt = ts;

        if (kind === 'click') {
            this.flushPendingKeypresses();
            this.store.insertEvent(session.id, {
                timestamp: ts,
                kind: 'click',
                appName: this.frontmost.appName,
                data: { x: payload.x, y: payload.y, button: payload.button },
            });
            this.scheduleCapture('click');
            return;
        }
        if (kind === 'keypress') {
            this.bufferKeypress(ts, payload);
            this.scheduleTypingPauseCapture();
            return;
        }
        if (kind === 'app_focus') {
            this.flushPendingKeypresses();
            // Reset dedup baseline on focus change so the first frame of the
            // new app always gets captured.
            this.prevThumbnail = null;
            this.prevHistogram = null;
            this.prevHashHex = null;
            this.store.insertEvent(session.id, {
                timestamp: ts,
                kind: 'app_focus',
                appName: this.frontmost.appName,
                data: { bundleId: this.frontmost.bundleId },
            });
            this.scheduleCapture('app_focus');
            return;
        }
    }

    private scheduleCapture(trigger: SnapshotTrigger): void {
        const sinceLast = Date.now() - this.lastCaptureAttemptAt;
        if (sinceLast >= this.config.snapshotDebounceMs) {
            this.maybeCapture(trigger).catch(err => console.error('[ActivityRecorder] capture error:', err));
            return;
        }
        const wait = this.config.snapshotDebounceMs - sinceLast;
        this.pendingCaptureTrigger = coalesceCaptureTrigger(this.pendingCaptureTrigger, trigger);
        if (this.pendingCaptureTimer) return;
        this.pendingCaptureTimer = setTimeout(() => {
            const pending = this.pendingCaptureTrigger ?? trigger;
            this.pendingCaptureTimer = null;
            this.pendingCaptureTrigger = null;
            this.maybeCapture(pending).catch(err => console.error('[ActivityRecorder] delayed capture error:', err));
        }, wait);
    }

    private scheduleTypingPauseCapture(): void {
        if (this.typingPauseTimer) clearTimeout(this.typingPauseTimer);
        this.typingPauseTimer = setTimeout(() => {
            this.maybeCapture('typing_pause').catch(err => console.error('[ActivityRecorder] typing pause capture error:', err));
        }, this.config.typingPauseMs);
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private bufferKeypress(ts: number, payload: any): void {
        const keyCode = typeof payload.keyCode === 'number' ? payload.keyCode : null;
        const modifiers = typeof payload.modifiers === 'number' ? payload.modifiers : null;
        if (!this.pendingKeypress) {
            this.pendingKeypress = {
                firstTimestamp: ts,
                lastTimestamp: ts,
                count: 1,
                lastKeyCode: keyCode,
                modifiers,
                appName: this.frontmost.appName,
            };
        } else {
            this.pendingKeypress.lastTimestamp = ts;
            this.pendingKeypress.count += 1;
            this.pendingKeypress.lastKeyCode = keyCode;
            this.pendingKeypress.modifiers = modifiers;
            this.pendingKeypress.appName = this.frontmost.appName;
        }

        if (this.pendingKeypress.count >= MAX_KEY_BATCH_SIZE) {
            this.flushPendingKeypresses();
            return;
        }

        if (!this.keypressFlushTimer) {
            this.keypressFlushTimer = setTimeout(() => {
                this.keypressFlushTimer = null;
                this.flushPendingKeypresses();
            }, KEY_EVENT_FLUSH_MS);
        }
    }

    private flushPendingKeypresses(): void {
        if (this.keypressFlushTimer) {
            clearTimeout(this.keypressFlushTimer);
            this.keypressFlushTimer = null;
        }
        const pending = this.pendingKeypress;
        const session = this.currentSession;
        this.pendingKeypress = null;
        if (!pending || !session) return;
        this.store.insertEvent(session.id, {
            timestamp: pending.lastTimestamp,
            kind: 'keypress',
            appName: pending.appName,
            data: {
                count: pending.count,
                firstTimestamp: pending.firstTimestamp,
                lastKeyCode: pending.lastKeyCode,
                modifiers: pending.modifiers,
            },
        });
    }

    private isSensitiveAppFocused(): boolean {
        if (!this.frontmost.bundleId) return false;
        return this.config.sensitiveApps.some(id => this.frontmost.bundleId === id);
    }

    // ── Capture pipeline ─────────────────────────────────────────────

    private async maybeCapture(trigger: SnapshotTrigger, opts: { dedupOnly?: boolean } = {}): Promise<void> {
        if (!this.isRunning) return;
        if (this.screenLocked) return;
        if (this.isSensitiveAppFocused()) return;
        if (this.captureInFlight) return;
        if (this.backoff.shouldSkip()) return;
        if (Date.now() - this.lastCaptureAttemptAt < this.config.snapshotDebounceMs) return;

        this.captureInFlight = true;
        const ts = Date.now();
        this.lastCaptureAttemptAt = ts;

        // Track any pre-encoded native JPEG so we can move it into place (or
        // delete it if the frame turns out to be a duplicate we discard).
        let pendingJpegPath: string | null = null;
        const dropPendingJpeg = () => {
            if (pendingJpegPath) {
                fs.promises.unlink(pendingJpegPath).catch(() => {});
                pendingJpegPath = null;
            }
        };

        try {
            if (process.platform === 'darwin' && (await this.mirroring.isOpen())) return;
            // Capture the primary display. On macOS this prefers the
            // ScreenCaptureKit daemon (capture + encode off the main process),
            // otherwise Electron's cross-platform desktopCapturer.
            //
            // Look first, then take the picture: every trigger but the
            // heartbeat grabs a small compare frame and takes the full-size
            // one only when the screen changed. Each full display grab costs
            // WindowServer a frame at full resolution, and clicks and typing
            // pauses fired one every few seconds whether anything had moved
            // or not, which showed as WindowServer CPU (X: lamjackziff). The
            // desktopCapturer path grabs the whole screen even for a compare
            // frame, so there a cheap look doesn't exist and input triggers
            // keep going straight to the full grab.
            const compareFirst = !!opts.dedupOnly || (trigger !== 'heartbeat' && this.shouldTryNativeCapture());
            let img: Electron.NativeImage;
            try {
                const cap = await this.captureScreenImage({ compareOnly: compareFirst });
                img = cap.image;
                pendingJpegPath = cap.jpegPath;
            } catch (err) {
                this.backoff.recordFailure();
                throw err;
            }
            if (!img || img.isEmpty()) {
                this.backoff.recordFailure();
                dropPendingJpeg();
                return;
            }
            this.backoff.recordSuccess();

            // Always normalize to exactly CMP_SIZE so dedup buffers (compare
            // frames vs full-capture baselines, desktopCapturer vs native) are
            // pixel-for-pixel comparable. resize() on an already-tiny image is
            // negligible.
            const thumbnail = img.resize(CMP_SIZE).toBitmap();
            const hashHex = fnv1aGrayscaleHash(thumbnail);
            const histogram = computeGrayHistogram(thumbnail);

            let diffPct: number | null = null;
            const isDuplicate = this.isDuplicate(hashHex, histogram, thumbnail);
            if (isDuplicate !== null) diffPct = isDuplicate.diffPct;

            // A compare frame of an unchanged screen: skip without touching anything.
            if (compareFirst && isDuplicate && isDuplicate.isDup) {
                dropPendingJpeg();
                return;
            }
            // Even for non-dedupOnly triggers (click/keypress/etc.), if the
            // screen didn't change meaningfully, skip capture — unless it's a
            // heartbeat (which forces capture periodically for continuity).
            if (isDuplicate && isDuplicate.isDup && trigger !== 'heartbeat') {
                dropPendingJpeg();
                return;
            }

            if (compareFirst) {
                const cap = await this.captureScreenImage();
                img = cap.image;
                pendingJpegPath = cap.jpegPath;
                if (!img || img.isEmpty()) {
                    this.backoff.recordFailure();
                    dropPendingJpeg();
                    return;
                }
                this.backoff.recordSuccess();
            }

            // Ensure session exists (e.g., heartbeat can arrive before any
            // input — but we still want to record *something* if the screen
            // is clearly in use).
            const session = this.ensureSession();

            const { width, height } = img.getSize();
            const { filePath, sizeBytes, finalWidth, finalHeight } = await this.persistSnapshot(img, pendingJpegPath);
            pendingJpegPath = null; // ownership transferred to persistSnapshot

            const snap = this.store.insertSnapshot({
                sessionId: session.id,
                timestamp: ts,
                filePath,
                width: finalWidth ?? width,
                height: finalHeight ?? height,
                sizeBytes,
                trigger,
                appName: this.frontmost.appName,
                // The one title we have without an extra AX call: the
                // frontmost app's, from the last browser / window poll.
                windowTitle:
                    (this.lastBrowserVisit?.app === this.frontmost.bundleId ? this.lastBrowserVisit.title : '') ||
                    (this.lastWindowTitle?.app === this.frontmost.bundleId ? this.lastWindowTitle.title : '') ||
                    null,
                hashHex,
                histogram,
                diffPct,
            });

            this.prevThumbnail = thumbnail;
            this.prevHistogram = histogram;
            this.prevHashHex = hashHex;
            // Run OCR synchronously (Swift helper is fast, 200-400ms typical).
            // Sampling: only OCR 1 in every N snapshots when ocrEveryN > 1.
            let ocrText: string | null = null;
            const ocrN = Math.max(1, this.config.ocrEveryN || 1) * this.pace().ocrStride;
            this.snapshotsSinceLastOcr++;
            // A heartbeat of an unchanged screen reads the same text again: skip it.
            const sameAsLast = !!isDuplicate?.isDup;
            const shouldOcr =
                this.config.enableOcr && !!this.ocrBinaryPath && !sameAsLast && (ocrN === 1 || this.snapshotsSinceLastOcr >= ocrN);
            if (shouldOcr) {
                this.snapshotsSinceLastOcr = 0;
                try {
                    ocrText = await this.runOcr(filePath);
                    if (ocrText && ocrText.trim()) {
                        // Strip API keys / JWTs / cards / etc. BEFORE persistence
                        // so secrets never touch disk, embeddings, or analyzer prompts.
                        const { redacted } = redactPII(ocrText.trim(), { customRules: this.config.ocrRedactRules });
                        this.store.insertOcrFrame({
                            snapshotId: snap.id,
                            sessionId: session.id,
                            text: redacted,
                        });
                        ocrText = redacted;
                    }
                } catch (err) {
                    console.error('[ActivityRecorder] OCR error:', err);
                }
            }

            if (this.onSnapshotStored) this.onSnapshotStored(snap, ocrText);
        } finally {
            // Safety net: if we bailed (threw) after a native capture but before
            // persisting, don't leak the temp JPEG.
            dropPendingJpeg();
            this.captureInFlight = false;
        }
    }

    /** How hard the timed captures may work now (power state + whether anyone is at the computer). */
    private pace(now = Date.now()): CapturePace {
        return capturePace(this.power, this.deepIdle(now));
    }

    /**
     * Nobody has touched the computer for DEEP_IDLE_MS (the display has
     * usually slept by then). Needs the system's idle time: with none
     * reported (0) it never counts as away.
     */
    private deepIdle(now: number): boolean {
        const sysMs = (powerMonitor.getSystemIdleTime?.() ?? 0) * 1000;
        if (sysMs < DEEP_IDLE_MS) return false;
        return !(this.lastInputAt > 0 && now - this.lastInputAt < DEEP_IDLE_MS);
    }

    private probePower(): void {
        const apply = (next: PowerState) => {
            const p = this.power;
            if (p.onBattery !== next.onBattery || p.lowPower !== next.lowPower || p.hot !== next.hot) {
                console.log(`[ActivityRecorder] power: battery=${next.onBattery} lowPower=${next.lowPower} throttled=${next.hot}`);
            }
            this.power = next;
        };
        if (process.platform === 'darwin') {
            const run = (args: string[]) =>
                new Promise<string>(resolve => execFile('/usr/bin/pmset', args, { timeout: 5_000 }, (_err, out) => resolve(String(out ?? ''))));
            Promise.all([run(['-g', 'batt']), run(['-g']), run(['-g', 'therm'])])
                .then(([batt, settings, therm]) => apply(parsePmset(batt, settings, therm)))
                .catch(() => {});
        } else if (process.platform === 'linux') {
            const dir = '/sys/class/power_supply';
            const read = (f: string) => {
                try {
                    return fs.readFileSync(path.join(dir, f), 'utf8').trim();
                } catch {
                    return '';
                }
            };
            let mains = false;
            let online = false;
            try {
                for (const name of fs.readdirSync(dir)) {
                    if (read(`${name}/type`) !== 'Mains') continue;
                    mains = true;
                    if (read(`${name}/online`) === '1') online = true;
                }
            } catch {
                /* no power_supply class */
            }
            apply({ ...NO_POWER_LIMITS, onBattery: mains && !online });
        }
    }

    private isDuplicate(hashHex: string, histogram: number[], thumbnail: Buffer): { isDup: boolean; diffPct: number } | null {
        if (!this.prevThumbnail || !this.prevHistogram) return null;
        // Layer 1: exact hash match → definitely duplicate
        if (this.prevHashHex && this.prevHashHex === hashHex) {
            return { isDup: true, diffPct: 0 };
        }
        // Layer 2: histogram Hellinger distance
        const hDist = hellingerDistance(histogram, this.prevHistogram);
        if (hDist < this.config.histogramChangeThreshold) {
            // Still run pixel diff to be more confident
            const pixDiff = pixelDiffFraction(thumbnail, this.prevThumbnail, this.config.pixelTolerance);
            const dup = pixDiff < this.config.pixelDiffThreshold;
            return { isDup: dup, diffPct: pixDiff };
        }
        // Definitely changed
        return { isDup: false, diffPct: hDist };
    }

    private async persistSnapshot(
        img: Electron.NativeImage,
        preEncodedJpegPath: string | null = null
    ): Promise<{ filePath: string; sizeBytes: number; finalWidth?: number; finalHeight?: number }> {
        const dayStr = yyyyMmDd(new Date());
        const dayDir = path.join(this.snapshotsDir(), dayStr);
        fs.mkdirSync(dayDir, { recursive: true });

        const basename = `${new Date().toISOString().replace(/[:.]/g, '-')}-${randomUUID().slice(0, 8)}`;
        if (this.config.captureFormat === 'jpg') {
            const filePath = path.join(dayDir, `${basename}.jpg`);
            // Native path: the daemon already encoded the JPEG off the main
            // process — just move it into place (no re-encode on the main thread).
            if (preEncodedJpegPath) {
                try {
                    await fs.promises.rename(preEncodedJpegPath, filePath);
                } catch {
                    // Cross-device or race → copy then unlink.
                    await fs.promises.copyFile(preEncodedJpegPath, filePath);
                    await fs.promises.unlink(preEncodedJpegPath).catch(() => {});
                }
                const sizeBytes = (await fs.promises.stat(filePath)).size;
                return { filePath, sizeBytes };
            }
            // desktopCapturer fallback path: encode JPEG in a worker thread so
            // the (synchronous, 20-60ms) encode doesn't block the main process.
            // Fall back to the synchronous encode if the worker is unavailable.
            let jpegBuf: Buffer;
            try {
                const { width, height } = img.getSize();
                jpegBuf = await encodeJpeg(img.toBitmap(), width, height, this.config.jpegQuality);
            } catch {
                jpegBuf = img.toJPEG(this.config.jpegQuality);
            }
            await fs.promises.writeFile(filePath, jpegBuf);
            return { filePath, sizeBytes: jpegBuf.length };
        }
        // PNG path
        const filePath = path.join(dayDir, `${basename}.png`);
        const pngBuf = img.toPNG();
        await fs.promises.writeFile(filePath, pngBuf);
        return { filePath, sizeBytes: pngBuf.length };
    }

    // ── OCR via macOS Vision ─────────────────────────────────────────

    private runOcr(imagePath: string): Promise<string> {
        return new Promise((resolve, reject) => {
            if (!this.ocrBinaryPath) return reject(new Error('OCR binary not compiled'));
            const langs = this.config.ocrLanguages.join(',');
            execFile(this.ocrBinaryPath, [imagePath, langs], { timeout: 30_000, env: helperEnv() }, (err, stdout, stderr) => {
                if (err) {
                    if (stderr) console.error('[ActivityRecorder] OCR stderr:', stderr);
                    return reject(err);
                }
                resolve(stdout || '');
            });
        });
    }

    // ── Swift binary compilation ─────────────────────────────────────

    private prepareBrowserScriptRunner(): void {
        if (this.browserScriptRunner) return;
        fs.mkdirSync(this.cacheDir, { recursive: true });
        this.compileSwift('alma-browser-tab', BROWSER_TAB_SWIFT_SOURCE)
            .then(binary => {
                if (this.isRunning && !this.browserScriptRunner) this.browserScriptRunner = new AppleScriptHelper(binary);
            })
            .catch(err => {
                console.warn('[ActivityRecorder] browser tab helper unavailable, using osascript:', err);
                if (this.isRunning && !this.browserScriptRunner) this.browserScriptRunner = 'osascript';
            });
    }

    private async ensureSwiftBinaries(): Promise<void> {
        fs.mkdirSync(this.cacheDir, { recursive: true });
        if (!this.ocrBinaryPath || !fs.existsSync(this.ocrBinaryPath)) {
            this.ocrBinaryPath = await this.compileSwift('alma-ocr', OCR_SWIFT_SOURCE);
        }
        if (!this.inputMonitorBinaryPath || !fs.existsSync(this.inputMonitorBinaryPath)) {
            this.inputMonitorBinaryPath = await this.compileSwift('alma-input-monitor', INPUT_MONITOR_SWIFT_SOURCE);
        }
    }

    private compileSwift(name: string, source: string): Promise<string> {
        const prebuilt = prebuiltSwiftHelper(process.env.ALMA_RESOURCES_PATH, name, source);
        if (prebuilt) return Promise.resolve(prebuilt);
        return new Promise((resolve, reject) => {
            const srcFile = path.join(this.cacheDir, `${name}.swift`);
            const binFile = path.join(this.cacheDir, name);
            if (fs.existsSync(binFile) && fs.existsSync(srcFile)) {
                const existing = fs.readFileSync(srcFile, 'utf-8');
                if (existing === source) return resolve(binFile);
            }
            fs.writeFileSync(srcFile, source, 'utf-8');
            console.log(`[ActivityRecorder] Compiling ${name}…`);
            execFile(
                '/usr/bin/swiftc',
                ['-O', '-o', binFile, srcFile, '-framework', 'Cocoa', '-framework', 'Vision'],
                { timeout: 120_000 },
                (err, _stdout, stderr) => {
                    if (err) {
                        if (stderr) console.error(`[ActivityRecorder] compile ${name} stderr:`, stderr);
                        return reject(err);
                    }
                    console.log(`[ActivityRecorder] Compiled ${name} → ${binFile}`);
                    resolve(binFile);
                }
            );
        });
    }

    // ── Cross-platform screen capture ────────────────────────────────

    /**
     * Capture the primary display.
     *
     * On macOS with `nativeCaptureMac` enabled and the Computer-Use daemon
     * available, the screen grab AND the JPEG encode happen *inside the daemon
     * process* — the Electron main process only reads back a file and decodes a
     * small thumbnail. This avoids `desktopCapturer.getSources()` (which
     * contends with the GPU/compositor) and the synchronous `nativeImage.toJPEG`
     * on the main thread, both of which caused UI jank while recording.
     *
     * Returns the decoded image plus, for non-compare captures via the native
     * path, the on-disk JPEG so the caller can move it into place instead of
     * re-encoding. `jpegPath` is null for the desktopCapturer path and for
     * compare-only grabs (their temp file is deleted here).
     */
    private async captureScreenImage(opts: { compareOnly?: boolean } = {}): Promise<{ image: Electron.NativeImage; jpegPath: string | null }> {
        if (this.shouldTryNativeCapture()) {
            try {
                return await this.captureViaNativeDaemon(opts);
            } catch (err) {
                // One failure (helper missing, screen-recording not granted for
                // the CU daemon, timeout, …) → fall back for the rest of the
                // session instead of paying the retry/respawn cost every frame.
                this.useNativeCapture = false;
                console.warn('[ActivityRecorder] native capture unavailable, falling back to desktopCapturer:', err instanceof Error ? err.message : err);
            }
        }
        if (process.platform === 'linux' && wlrootsCompositor()) {
            return this.captureViaGrim(opts);
        }
        if ((process.platform === 'win32' || process.platform === 'linux') && this.config.captureFormat === 'jpg' && hasNativeHost()) {
            return this.captureViaNativeHost(opts);
        }
        return { image: await this.captureViaDesktopCapturer(opts), jpegPath: null };
    }

    /** The native desktop app's JPEG of the primary display (its capture
     *  host's /screen/shot): the headless server lists no screen of its own
     *  on Windows and Linux (Discord: bennyshi2020). */
    private async captureViaNativeHost(opts: { compareOnly?: boolean }): Promise<{ image: Electron.NativeImage; jpegPath: string | null }> {
        const maxWidth = opts.compareOnly ? Math.max(CMP_SIZE.width, CMP_SIZE.height) : FULL_CAPTURE_MAX_LONG_EDGE;
        const quality = opts.compareOnly ? 0.4 : Math.max(0.1, Math.min(1, this.config.jpegQuality / 100));
        const shot = await nativeScreenShot({ maxWidth, quality, cursor: false });
        const buf = Buffer.from(shot.data, 'base64');
        const image = nativeImage.createFromBuffer(buf);
        if (image.isEmpty()) throw new Error("no screen source available (the Alma app's picture did not decode)");
        if (!this.hostCaptureLogged) {
            this.hostCaptureLogged = true;
            console.log('[ActivityRecorder] capturing through the Alma app');
        }
        if (opts.compareOnly) return { image, jpegPath: null };
        const dir = this.captureTmpDir();
        await fs.promises.mkdir(dir, { recursive: true });
        const outPath = path.join(dir, `cap-${randomUUID().slice(0, 8)}.jpg`);
        await fs.promises.writeFile(outPath, buf);
        return { image, jpegPath: outPath };
    }

    private hostCaptureLogged = false;

    /** Hyprland/Sway: grim's JPEG of the focused monitor. The X11 grab the
     *  native app does elsewhere on Linux sees no Wayland window, and
     *  desktopCapturer would open the portal's picker for every frame
     *  (Discord: Alex). */
    private async captureViaGrim(opts: { compareOnly?: boolean }): Promise<{ image: Electron.NativeImage; jpegPath: string | null }> {
        const maxLongEdge = opts.compareOnly ? Math.max(CMP_SIZE.width, CMP_SIZE.height) : FULL_CAPTURE_MAX_LONG_EDGE;
        const quality = opts.compareOnly ? 0.4 : Math.max(0.1, Math.min(1, this.config.jpegQuality / 100));
        const buf = await wlrootsScreenShot({ maxLongEdge, quality });
        // The monitor is asleep: an empty frame, which the caller skips.
        if (!buf) return { image: nativeImage.createEmpty(), jpegPath: null };
        const image = nativeImage.createFromBuffer(buf);
        if (image.isEmpty()) throw new Error('grim gave a picture that did not decode');
        if (!this.grimCaptureLogged) {
            this.grimCaptureLogged = true;
            console.log('[ActivityRecorder] capturing through grim');
        }
        // PNG snapshots re-encode from the image; only JPEG keeps grim's bytes.
        if (opts.compareOnly || this.config.captureFormat !== 'jpg') return { image, jpegPath: null };
        const dir = this.captureTmpDir();
        await fs.promises.mkdir(dir, { recursive: true });
        const outPath = path.join(dir, `cap-${randomUUID().slice(0, 8)}.jpg`);
        await fs.promises.writeFile(outPath, buf);
        return { image, jpegPath: outPath };
    }

    private grimCaptureLogged = false;

    private shouldTryNativeCapture(): boolean {
        if (this.useNativeCapture === false) return false;
        if (process.platform !== 'darwin') return false;
        if (!this.config.nativeCaptureMac) return false;
        // The daemon emits JPEG; PNG snapshots need the NativeImage encode path.
        if (this.config.captureFormat !== 'jpg') return false;
        if (!computerUseManager.isAvailable()) return false;
        return true;
    }

    private async captureViaNativeDaemon(opts: { compareOnly?: boolean }): Promise<{ image: Electron.NativeImage; jpegPath: string | null }> {
        const maxWidth = opts.compareOnly ? Math.max(CMP_SIZE.width, CMP_SIZE.height) : FULL_CAPTURE_MAX_LONG_EDGE;
        // Compare frames are thrown away after dedup → encode them cheaply.
        const quality = opts.compareOnly ? 0.4 : Math.max(0.1, Math.min(1, this.config.jpegQuality / 100));
        const outPath = path.join(this.captureTmpDir(), `cap-${randomUUID().slice(0, 8)}.jpg`);
        // one_shot: a WindowServer copy, not a ScreenCaptureKit stream set up
        // and torn down for every picture, which kept WindowServer at 60–300%
        // CPU on an idle Mac (email report, 0.4.956 / macOS 27.2).
        const res = await computerUseManager.shotDisplay({ out: outPath, max_width: maxWidth, quality, one_shot: true });
        const image = nativeImage.createFromPath(res.path);
        if (this.useNativeCapture !== true) {
            this.useNativeCapture = true;
            console.log('[ActivityRecorder] using native ScreenCaptureKit daemon for capture');
        }
        if (opts.compareOnly) {
            // Not persisted — drop the temp file now.
            fs.promises.unlink(res.path).catch(() => {});
            return { image, jpegPath: null };
        }
        return { image, jpegPath: res.path };
    }

    private async captureViaDesktopCapturer(opts: { compareOnly?: boolean }): Promise<Electron.NativeImage> {
        const primary = electronScreen.getPrimaryDisplay();
        const { width, height } = primary.size;
        const scale = primary.scaleFactor || 1;
        const nativeWidth = Math.round(width * scale);
        const nativeHeight = Math.round(height * scale);
        const maxLongEdge = opts.compareOnly ? Math.max(CMP_SIZE.width, CMP_SIZE.height) : FULL_CAPTURE_MAX_LONG_EDGE;
        const downscale = Math.min(1, maxLongEdge / Math.max(nativeWidth, nativeHeight));
        const thumbnailSize = opts.compareOnly
            ? CMP_SIZE
            : {
                  width: Math.max(1, Math.round(nativeWidth * downscale)),
                  height: Math.max(1, Math.round(nativeHeight * downscale)),
              };
        const sources = await desktopCapturer.getSources({
            types: ['screen'],
            thumbnailSize,
        });
        if (sources.length === 0) throw new Error('no screen source available');
        // Primary display first — desktopCapturer orders roughly by display index on macOS.
        // We scan for a source whose display_id matches the primary display when possible.
        const primaryIdStr = String(primary.id);
        const picked = sources.find(s => s.display_id === primaryIdStr) ?? sources[0];
        return picked.thumbnail;
    }

    // ── powerMonitor hooks (cross-platform lock/unlock/suspend/resume) ─

    private powerHooksInstalled = false;
    private powerHooks: Array<[string, () => void]> = [];

    private startPowerMonitorHooks(): void {
        if (this.powerHooksInstalled) return;
        const pm = powerMonitor as unknown as { on: (ev: string, fn: () => void) => void };
        const attach = (ev: 'lock-screen' | 'unlock-screen' | 'suspend' | 'resume', fn: () => void) => {
            pm.on(ev, fn);
            this.powerHooks.push([ev, fn]);
        };
        attach('lock-screen', () => this.onExternalLock());
        attach('unlock-screen', () => this.onExternalUnlock());
        attach('suspend', () => this.onExternalLock());
        attach('resume', () => this.onExternalUnlock());
        this.powerHooksInstalled = true;
    }

    private stopPowerMonitorHooks(): void {
        if (!this.powerHooksInstalled) return;
        for (const [ev, fn] of this.powerHooks) {
            try {
                (powerMonitor as unknown as { removeListener: (e: string, fn: () => void) => void }).removeListener(ev, fn);
            } catch {
                /* ignore */
            }
        }
        this.powerHooks = [];
        this.powerHooksInstalled = false;
    }

    private onExternalLock(): void {
        if (!this.isRunning) return;
        this.screenLocked = true;
        if (this.currentSession) {
            this.store.insertEvent(this.currentSession.id, {
                timestamp: Date.now(),
                kind: 'lock',
                appName: this.frontmost.appName,
                data: { via: 'powerMonitor' },
            });
            this.closeCurrentSession('idle');
        }
    }

    private onExternalUnlock(): void {
        if (!this.isRunning) return;
        this.screenLocked = false;
        this.prevThumbnail = null;
        this.prevHistogram = null;
        this.prevHashHex = null;
    }

    // ── Non-macOS focus poller (PowerShell on win32, xdotool on linux) ─

    private focusPollTimer: NodeJS.Timeout | null = null;

    private startFocusPoller(): void {
        if (this.focusPollTimer) return;
        const intervalMs = 3000;
        const tick = () => {
            this.pollFrontmostWindow().catch(() => {
                /* non-fatal */
            });
        };
        this.focusPollTimer = setInterval(tick, intervalMs);
        setTimeout(tick, 500);
    }

    private winFocusProc: ChildProcess | null = null;
    private winFocusBuf = '';
    private winFocusWaiter: ((line: string | null) => void) | null = null;

    private stopWinFocusProc(): void {
        if (this.winFocusWaiter) {
            const w = this.winFocusWaiter;
            this.winFocusWaiter = null;
            w(null);
        }
        if (this.winFocusProc) {
            try {
                this.winFocusProc.kill();
            } catch {}
            this.winFocusProc = null;
        }
        this.winFocusBuf = '';
    }

    private ensureWinFocusProc(): ChildProcess | null {
        if (this.winFocusProc && !this.winFocusProc.killed && this.winFocusProc.exitCode === null) {
            return this.winFocusProc;
        }
        this.stopWinFocusProc();
        try {
            const proc = spawn(
                'powershell.exe',
                ['-NoProfile', '-NonInteractive', '-EncodedCommand', WIN_FRONTMOST_LOOP_B64],
                { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true }
            );
            this.winFocusProc = proc;
            this.winFocusBuf = '';
            proc.stdout?.on('data', (chunk: Buffer) => {
                this.winFocusBuf += chunk.toString('utf8');
                const nl = this.winFocusBuf.indexOf('\n');
                if (nl >= 0) {
                    const line = this.winFocusBuf.slice(0, nl).trim();
                    this.winFocusBuf = this.winFocusBuf.slice(nl + 1);
                    const w = this.winFocusWaiter;
                    this.winFocusWaiter = null;
                    w?.(line);
                }
            });
            proc.stderr?.on('data', (chunk: Buffer) => {
                if (!this.focusPollWarned) {
                    const se = chunk.toString('utf8').trim();
                    if (se && !se.startsWith('#< CLIXML')) {
                        this.focusPollWarned = true;
                        console.warn('[ActivityRecorder] Windows frontmost-window poll stderr:', se.slice(0, 400));
                    }
                }
            });
            proc.on('exit', () => {
                if (this.winFocusProc === proc) {
                    this.winFocusProc = null;
                }
                const w = this.winFocusWaiter;
                this.winFocusWaiter = null;
                w?.(null);
            });
            proc.on('error', err => {
                if (!this.focusPollWarned) {
                    this.focusPollWarned = true;
                    console.warn('[ActivityRecorder] Windows frontmost-window poll failed:', err.message.slice(0, 400));
                }
                if (this.winFocusProc === proc) {
                    this.winFocusProc = null;
                }
                const w = this.winFocusWaiter;
                this.winFocusWaiter = null;
                w?.(null);
            });
            return proc;
        } catch (err) {
            if (!this.focusPollWarned) {
                this.focusPollWarned = true;
                console.warn('[ActivityRecorder] Windows frontmost-window spawn failed:', (err as Error).message.slice(0, 400));
            }
            return null;
        }
    }

    private stopFocusPoller(): void {
        if (this.focusPollTimer) {
            clearInterval(this.focusPollTimer);
            this.focusPollTimer = null;
        }
        this.stopWinFocusProc();
    }

    /** Set once the Windows poller has logged a failure, so a broken
     *  PowerShell never floods the log at 3s intervals. */
    private focusPollWarned = false;

    private pollFrontmostWindow(): Promise<void> {
        if (process.platform === 'win32') {
            return new Promise(resolve => {
                const proc = this.ensureWinFocusProc();
                if (!proc || !proc.stdin || !proc.stdin.writable || this.winFocusWaiter) {
                    resolve();
                    return;
                }
                const timer = setTimeout(() => {
                    if (this.winFocusWaiter) {
                        this.winFocusWaiter = null;
                        if (!this.focusPollWarned) {
                            this.focusPollWarned = true;
                            console.warn('[ActivityRecorder] Windows frontmost-window poll failed: no answer within 2.5s');
                        }
                        this.stopWinFocusProc();
                        resolve();
                    }
                }, 2500);
                this.winFocusWaiter = line => {
                    clearTimeout(timer);
                    if (line && line !== this.frontmost.appName) {
                        this.onFrontmostChanged({ appName: line, bundleId: line });
                    }
                    resolve();
                };
                try {
                    proc.stdin.write('\n');
                } catch {
                    clearTimeout(timer);
                    this.winFocusWaiter = null;
                    this.stopWinFocusProc();
                    resolve();
                }
            });
        }
        if (process.platform === 'linux' && wlrootsCompositor()) {
            // xdotool sees only XWayland windows here.
            return wlrootsActiveWindow().then(w => {
                if (!w) return;
                if (w.appName !== this.frontmost.appName) {
                    this.onFrontmostChanged({ appName: w.appName, bundleId: w.appName });
                }
                // The compositor names the title too: the analyzer's title
                // stream, as the macOS window poll gives it.
                const prev = this.lastWindowTitle;
                if (!w.title || !this.currentSession || (prev && prev.app === w.appName && prev.title === w.title)) return;
                this.store.insertEvent(this.currentSession.id, {
                    timestamp: Date.now(),
                    kind: 'window_title',
                    appName: w.appName,
                    data: { title: w.title, bundleId: w.appName, source: 'window' },
                });
                this.lastWindowTitle = { app: w.appName, title: w.title };
            });
        }
        if (process.platform === 'linux') {
            return new Promise(resolve => {
                execFile('xdotool', ['getactivewindow', 'getwindowname'], { timeout: 2500 }, (err, stdout) => {
                    if (!err && stdout) {
                        const name = stdout.trim();
                        if (name && name !== this.frontmost.appName) {
                            this.onFrontmostChanged({ appName: name, bundleId: name });
                        }
                    }
                    resolve();
                });
            });
        }
        return Promise.resolve();
    }

    private onFrontmostChanged(next: FrontmostState): void {
        this.frontmost = next;
        this.prevThumbnail = null;
        this.prevHistogram = null;
        this.prevHashHex = null;
        if (!this.currentSession && this.isRunning) {
            this.ensureSession();
        }
        if (this.currentSession) {
            this.store.insertEvent(this.currentSession.id, {
                timestamp: Date.now(),
                kind: 'app_focus',
                appName: next.appName,
                data: { bundleId: next.bundleId, via: 'poll' },
            });
            this.resetIdleTimer();
            this.scheduleCapture('app_focus');
        }
    }

    // ── Helpers ──────────────────────────────────────────────────────

    private snapshotsDir(): string {
        return path.join(this.config.outputDir, 'snapshots');
    }

    /** Scratch dir for native-capture JPEGs, on the same filesystem as snapshots
     *  so a kept frame can be `rename`d into place without re-encoding. */
    private captureTmpDir(): string {
        return path.join(this.config.outputDir, '.capture-tmp');
    }

    private clearAllTimers(): void {
        if (this.idleTimer) {
            clearTimeout(this.idleTimer);
            this.idleTimer = null;
        }
        if (this.heartbeatTimer) {
            clearInterval(this.heartbeatTimer);
            this.heartbeatTimer = null;
        }
        if (this.powerTimer) {
            clearInterval(this.powerTimer);
            this.powerTimer = null;
        }
        if (this.visualTimer) {
            clearInterval(this.visualTimer);
            this.visualTimer = null;
        }
        if (this.typingPauseTimer) {
            clearTimeout(this.typingPauseTimer);
            this.typingPauseTimer = null;
        }
        if (this.pendingCaptureTimer) {
            clearTimeout(this.pendingCaptureTimer);
            this.pendingCaptureTimer = null;
            this.pendingCaptureTrigger = null;
        }
        if (this.keypressFlushTimer) {
            clearTimeout(this.keypressFlushTimer);
            this.keypressFlushTimer = null;
        }
        this.pendingKeypress = null;
        if (this.dailySummaryTimer) {
            clearInterval(this.dailySummaryTimer);
            this.dailySummaryTimer = null;
        }
        if (this.browserPollTimer) {
            clearInterval(this.browserPollTimer);
            this.browserPollTimer = null;
        }
        if (this.browserScriptRunner instanceof AppleScriptHelper) this.browserScriptRunner.stop();
        this.browserScriptRunner = null;
        this.lastBrowserVisit = null;
        this.lastWindowTitle = null;
    }

    /**
     * Ask the frontmost browser (macOS) for its current URL + tab title, and
     * emit browser_visit / window_title events when they change: over
     * AppleScript for the browsers that script (Chromium family, Safari), over
     * Accessibility for the rest (Kaze and other Electron browsers, Firefox,
     * Zen, or a browser whose Automation was refused). Any other app's window
     * title is read over Accessibility too. Gracefully no-ops without the
     * permissions, or when no session is open yet.
     */
    private async pollBrowserVisit(): Promise<void> {
        if (!this.isRunning || this.screenLocked) return;
        if (this.isSensitiveAppFocused()) return;
        if (!this.currentSession) return;
        const bundleId = this.frontmost.bundleId ?? '';
        if (!bundleId) return;
        if (this.browserPollInFlight) return;
        // Still compiling the helper: wait rather than fall back to osascript.
        const runner = this.browserScriptRunner;
        if (!runner) return;
        const script = this.browserPollDisabled.has(bundleId) ? null : getBrowserAppleScript(bundleId);
        if (!script && runner === 'osascript') return;

        this.browserPollInFlight = true;
        try {
            if (script) await this.pollBrowserScript(runner, script, bundleId);
            else if (runner !== 'osascript') await this.pollFrontWindow(runner, bundleId);
        } finally {
            this.browserPollInFlight = false;
        }
    }

    private async pollBrowserScript(runner: AppleScriptHelper | 'osascript', script: string, bundleId: string): Promise<void> {
        try {
            const output = runner === 'osascript' ? await runAppleScript(script, BROWSER_POLL_TIMEOUT_MS) : await runner.run(script, BROWSER_POLL_TIMEOUT_MS);
            this.browserPollFailures.delete(bundleId);
            if (!output) return;
            // Our scripts emit "<url>\t<title>"; treat missing tab/window as empty.
            const tab = output.split('\n')[0] ?? '';
            const sep = tab.indexOf('\t');
            const url = sep >= 0 ? tab.slice(0, sep).trim() : tab.trim();
            const title = sep >= 0 ? tab.slice(sep + 1).trim() : '';
            if (!url || !/^https?:\/\//.test(url)) return;
            this.recordBrowserVisit(bundleId, url, title);
        } catch (err) {
            // A timeout means osascript sat on UI (an unanswered consent
            // prompt); -1743 means Automation was refused. Retrying either
            // every interval is what flashed an osascript icon in the Dock, so
            // stop asking that browser (Accessibility reads it from then on).
            // Other failures (browser busy) get a few more tries.
            const message = err instanceof Error ? err.message : String(err);
            const failures = (this.browserPollFailures.get(bundleId) ?? 0) + 1;
            this.browserPollFailures.set(bundleId, failures);
            if (err instanceof AppleScriptTimeoutError || message.includes('-1743') || failures >= 3) {
                this.browserPollDisabled.add(bundleId);
                console.warn(`[ActivityRecorder] browser URL polling stopped for ${bundleId}: ${message}`);
            }
        }
    }

    private async pollFrontWindow(runner: AppleScriptHelper, bundleId: string): Promise<void> {
        let win;
        try {
            win = await runner.frontWindow(bundleId, FRONT_WINDOW_TIMEOUT_MS);
        } catch (err) {
            // A busy app: the helper is restarted after a timeout; try next poll.
            console.warn(`[ActivityRecorder] front window read failed for ${bundleId}:`, err instanceof Error ? err.message : err);
            return;
        }
        // Focus moved on, or no Accessibility permission.
        if (!win || !this.currentSession) return;
        if (win.browser && win.url) {
            this.recordBrowserVisit(bundleId, win.url, win.title || win.windowTitle);
            return;
        }
        const title = win.windowTitle;
        if (!title) return;
        const prev = this.lastWindowTitle;
        if (prev && prev.app === bundleId && prev.title === title) return;
        this.store.insertEvent(this.currentSession.id, {
            timestamp: Date.now(),
            kind: 'window_title',
            appName: this.frontmost.appName ?? bundleId,
            data: { title, bundleId, source: 'window' },
        });
        this.lastWindowTitle = { app: bundleId, title };
    }

    private recordBrowserVisit(bundleId: string, url: string, title: string): void {
        if (!this.currentSession) return;
        const prev = this.lastBrowserVisit;
        if (prev && prev.app === bundleId && prev.url === url && prev.title === title) return;

        const appName = this.frontmost.appName ?? bundleId;
        const ts = Date.now();
        this.store.insertEvent(this.currentSession.id, {
            timestamp: ts,
            kind: 'browser_visit',
            appName,
            data: { url, title, bundleId },
        });
        // Also record the browser title as a window_title event so the
        // analyzer's title stream stays coherent across apps.
        if (title) {
            this.store.insertEvent(this.currentSession.id, {
                timestamp: ts,
                kind: 'window_title',
                appName,
                data: { title, bundleId, source: 'browser' },
            });
        }
        this.lastBrowserVisit = { app: bundleId, url, title };
    }

    private async maybeGenerateYesterdaysSummary(): Promise<void> {
        // Pick "yesterday" in local time
        const y = new Date();
        y.setDate(y.getDate() - 1);
        const key = yyyyMmDd(y);
        // If there's already a non-partial summary for yesterday, skip.
        const existing = this.store.getSummary('daily', key);
        if (existing && !existing.isPartial && existing.summary) {
            return;
        }
        try {
            if (!(this.remoteDailySummary && (await this.remoteDailySummary(key)))) {
                await generateDailySummary(this.store, key, { withNarrative: true });
            }
            console.log(`[ActivityRecorder] Generated daily summary for ${key}`);
        } catch (err) {
            console.error(`[ActivityRecorder] Failed to generate summary for ${key}:`, err);
        }
    }
}

function yyyyMmDd(d: Date): string {
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

function normalizeConfig(config: ActivityRecorderConfig): ActivityRecorderConfig {
    const minOrZero = (value: number, min: number): number => {
        if (!Number.isFinite(value) || value <= 0) return 0;
        return Math.max(min, value);
    };

    return {
        ...config,
        snapshotDebounceMs: Math.max(3_000, config.snapshotDebounceMs || DEFAULT_CONFIG.snapshotDebounceMs),
        heartbeatIntervalMs: Math.max(60_000, config.heartbeatIntervalMs || DEFAULT_CONFIG.heartbeatIntervalMs),
        typingPauseMs: Math.max(800, config.typingPauseMs || DEFAULT_CONFIG.typingPauseMs),
        visualCheckIntervalMs: minOrZero(config.visualCheckIntervalMs, 10_000),
        browserPollIntervalMs: minOrZero(config.browserPollIntervalMs, 10_000),
        ocrEveryN: Math.max(1, Math.round(config.ocrEveryN || DEFAULT_CONFIG.ocrEveryN)),
        jpegQuality: Math.max(30, Math.min(95, Math.round(config.jpegQuality || DEFAULT_CONFIG.jpegQuality))),
        sensitiveApps: Array.isArray(config.sensitiveApps) ? [...upgradeSensitiveApps(config.sensitiveApps)] : [...DEFAULT_SENSITIVE_APPS],
        ocrRedactRules: Array.isArray(config.ocrRedactRules) ? config.ocrRedactRules.filter((x): x is string => typeof x === 'string') : [],
    };
}

function coalesceCaptureTrigger(current: SnapshotTrigger | null, next: SnapshotTrigger): SnapshotTrigger {
    if (!current) return next;
    if (current === 'app_focus' || next === 'app_focus') return 'app_focus';
    if (current === 'click' || next === 'click') return 'click';
    if (current === 'typing_pause' || next === 'typing_pause') return 'typing_pause';
    return next;
}

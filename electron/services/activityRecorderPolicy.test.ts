import * as fs from 'node:fs';
import { createRequire } from 'node:module';
import * as os from 'node:os';
import * as path from 'node:path';

import { describe, expect, it } from 'vitest';

import {
    activityContextOn,
    DEFAULT_SENSITIVE_APPS,
    hasActivityRecords,
    IPhoneMirroringWatch,
    isWaylandSession,
    legacyActivityRecorderOptIn,
    mergeActivityRecorderSettings,
    prebuiltSwiftHelper,
    screenCaptureWouldPrompt,
    shouldAutoStartActivityRecorder,
    upgradeSensitiveApps,
    capturePace,
    DEEP_IDLE_MS,
    NO_POWER_LIMITS,
    parsePmset,
} from './activityRecorderPolicy';

describe('isWaylandSession', () => {
    it('detects wayland via XDG_SESSION_TYPE', () => {
        expect(isWaylandSession({ XDG_SESSION_TYPE: 'wayland' })).toBe(true);
        expect(isWaylandSession({ XDG_SESSION_TYPE: 'Wayland ' })).toBe(true);
    });

    it('trusts an explicit x11 session type even when WAYLAND_DISPLAY leaks through', () => {
        // XWayland-less X11 sessions can still have WAYLAND_DISPLAY exported
        // by a login manager; the session type is the authoritative signal.
        expect(isWaylandSession({ XDG_SESSION_TYPE: 'x11', WAYLAND_DISPLAY: 'wayland-0' })).toBe(false);
    });

    it('falls back to WAYLAND_DISPLAY when session type is missing', () => {
        expect(isWaylandSession({ WAYLAND_DISPLAY: 'wayland-0' })).toBe(true);
        expect(isWaylandSession({})).toBe(false);
    });
});

describe('screenCaptureWouldPrompt', () => {
    it('only prompts on linux wayland', () => {
        expect(screenCaptureWouldPrompt('linux', { XDG_SESSION_TYPE: 'wayland' })).toBe(true);
        expect(screenCaptureWouldPrompt('linux', { XDG_SESSION_TYPE: 'x11' })).toBe(false);
        expect(screenCaptureWouldPrompt('darwin', { XDG_SESSION_TYPE: 'wayland' })).toBe(false);
        expect(screenCaptureWouldPrompt('win32', {})).toBe(false);
    });

    it('grabs silently on Hyprland and Sway (grim), not on GNOME or KDE', () => {
        const wl = { XDG_SESSION_TYPE: 'wayland', WAYLAND_DISPLAY: 'wayland-1' };
        expect(screenCaptureWouldPrompt('linux', { ...wl, HYPRLAND_INSTANCE_SIGNATURE: 'abc' })).toBe(false);
        expect(screenCaptureWouldPrompt('linux', { ...wl, SWAYSOCK: '/run/user/1000/sway.sock' })).toBe(false);
        expect(screenCaptureWouldPrompt('linux', { ...wl, XDG_CURRENT_DESKTOP: 'GNOME' })).toBe(true);
        // A leftover signature without a Wayland display is not Hyprland's session.
        expect(screenCaptureWouldPrompt('linux', { XDG_SESSION_TYPE: 'wayland', HYPRLAND_INSTANCE_SIGNATURE: 'abc' })).toBe(true);
    });

    it('grabs silently on any compositor that offers wlr-screencopy (niri, river; Discord: lantian_x)', () => {
        const wl = { XDG_SESSION_TYPE: 'wayland', WAYLAND_DISPLAY: 'wayland-1' };
        expect(screenCaptureWouldPrompt('linux', { ...wl, NIRI_SOCKET: '/run/user/1000/niri.sock' }, true)).toBe(false);
        expect(screenCaptureWouldPrompt('linux', wl, true)).toBe(false);
        expect(screenCaptureWouldPrompt('linux', { ...wl, NIRI_SOCKET: '/run/user/1000/niri.sock' }, false)).toBe(true);
    });
});

describe('shouldAutoStartActivityRecorder', () => {
    // X: @AnderLu29 — it recorded the screen and called the chat model in
    // the background without ever being turned on.
    it('is opt-in on macOS and Windows too', () => {
        expect(shouldAutoStartActivityRecorder('darwin', undefined)).toBe(false);
        expect(shouldAutoStartActivityRecorder('darwin', {})).toBe(false);
        expect(shouldAutoStartActivityRecorder('darwin', { enabled: true })).toBe(true);
        expect(shouldAutoStartActivityRecorder('darwin', { enabled: false })).toBe(false);
        expect(shouldAutoStartActivityRecorder('win32', undefined)).toBe(false);
        expect(shouldAutoStartActivityRecorder('win32', { enabled: true })).toBe(true);
        expect(shouldAutoStartActivityRecorder('win32', { enabled: false })).toBe(false);
    });

    it('requires an explicit opt-in on linux', () => {
        expect(shouldAutoStartActivityRecorder('linux', undefined)).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', {})).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', { enabled: false })).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', { enabled: 'yes' })).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', { enabled: true })).toBe(true);
    });

    it('never starts in the headless server, even when enabled', () => {
        const headless = { ALMA_HEADLESS: '1' };
        expect(shouldAutoStartActivityRecorder('darwin', undefined, headless)).toBe(false);
        expect(shouldAutoStartActivityRecorder('darwin', { enabled: true }, headless)).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', { enabled: true }, headless)).toBe(false);
    });

    it('starts under the native desktop app, whose server is headless (alma-releases#434)', () => {
        const native = { ALMA_HEADLESS: '1', ALMA_NATIVE_BUNDLE: '1' };
        expect(shouldAutoStartActivityRecorder('darwin', undefined, native)).toBe(false);
        expect(shouldAutoStartActivityRecorder('darwin', { enabled: true }, native)).toBe(true);
        expect(shouldAutoStartActivityRecorder('darwin', { enabled: false }, native)).toBe(false);
        expect(shouldAutoStartActivityRecorder('linux', undefined, native)).toBe(false);
    });
});

describe('activityContextOn', () => {
    // Discord: xinmm — the section came and went with the recorder's store,
    // and the prompt cache with it. Go's twin: TestActivityRecorderOn.
    it('is the switch and nothing else', () => {
        expect(activityContextOn({ activityRecorder: { enabled: true } })).toBe(true);
        for (const settings of [
            undefined,
            null,
            {},
            [],
            { activityRecorder: null },
            { activityRecorder: 'on' },
            { activityRecorder: {} },
            { activityRecorder: { enableOcr: true } },
            { activityRecorder: { enabled: false } },
            { activityRecorder: { enabled: 'yes' } },
        ])
            expect(activityContextOn(settings)).toBe(false);
    });
});

describe('legacyActivityRecorderOptIn', () => {
    it('keeps a default-on install that has been recording on', () => {
        expect(legacyActivityRecorderOptIn('darwin', undefined, true)).toBe(true);
        expect(legacyActivityRecorderOptIn('darwin', { jpegQuality: 80 } as { enabled?: unknown }, true)).toBe(true);
        expect(legacyActivityRecorderOptIn('win32', {}, true)).toBe(true);
    });

    it('reads whether the store holds a session', () => {
        const { DatabaseSync } = createRequire(import.meta.url)('node:sqlite') as { DatabaseSync: new (path: string) => any };
        const db = new DatabaseSync(':memory:');
        expect(hasActivityRecords(db)).toBe(false); // no table
        db.exec('CREATE TABLE activity_sessions (id TEXT PRIMARY KEY)');
        expect(hasActivityRecords(db)).toBe(false);
        db.exec("INSERT INTO activity_sessions (id) VALUES ('s1')");
        expect(hasActivityRecords(db)).toBe(true);
        expect(hasActivityRecords(null)).toBe(false);
    });

    it('leaves a new install, an explicit choice, and Linux alone', () => {
        expect(legacyActivityRecorderOptIn('darwin', undefined, false)).toBe(false);
        expect(legacyActivityRecorderOptIn('darwin', { enabled: false }, true)).toBe(false);
        expect(legacyActivityRecorderOptIn('darwin', { enabled: true }, true)).toBe(false);
        expect(legacyActivityRecorderOptIn('linux', undefined, true)).toBe(false);
    });
});

describe('sensitive apps', () => {
    it('lists Bitwarden under its real bundle id and the Passwords app', () => {
        expect(DEFAULT_SENSITIVE_APPS).toContain('com.bitwarden.desktop');
        expect(DEFAULT_SENSITIVE_APPS).toContain('com.apple.Passwords');
        expect(DEFAULT_SENSITIVE_APPS).not.toContain('org.bitwarden.desktop');
    });

    it('upgrades an untouched old default to the current one', () => {
        expect(upgradeSensitiveApps(['com.apple.keychainaccess', 'com.1password.1password', 'org.bitwarden.desktop', 'com.lastpass.LastPass'])).toEqual(
            DEFAULT_SENSITIVE_APPS
        );
    });

    it("fixes Bitwarden's id in an edited list and keeps the rest", () => {
        expect(upgradeSensitiveApps(['org.bitwarden.desktop', 'com.example.vault'])).toEqual(['com.bitwarden.desktop', 'com.example.vault']);
        expect(upgradeSensitiveApps(['org.bitwarden.desktop', 'com.bitwarden.desktop'])).toEqual(['com.bitwarden.desktop']);
        const custom = ['com.example.vault'];
        expect(upgradeSensitiveApps(custom)).toBe(custom);
    });
});

describe('mergeActivityRecorderSettings', () => {
    it('persists an API config change into settings.activityRecorder, keeping the other settings', () => {
        const settings = { theme: 'dark', activityRecorder: { enabled: true, jpegQuality: 55 } };
        expect(mergeActivityRecorderSettings(settings, { jpegQuality: 80 })).toEqual({
            theme: 'dark',
            activityRecorder: { enabled: true, jpegQuality: 80 },
        });
    });

    it('creates the section when there is none', () => {
        expect(mergeActivityRecorderSettings({}, { enabled: false })).toEqual({ activityRecorder: { enabled: false } });
    });

    it('returns null when nothing changes', () => {
        expect(mergeActivityRecorderSettings({ activityRecorder: { enabled: true } }, { enabled: true })).toBeNull();
        expect(mergeActivityRecorderSettings({}, {})).toBeNull();
    });

    it('upgrades a stored sensitive-apps list', () => {
        const out = mergeActivityRecorderSettings({ activityRecorder: { sensitiveApps: ['org.bitwarden.desktop'] } }, {});
        expect(out).toEqual({ activityRecorder: { sensitiveApps: ['com.bitwarden.desktop'] } });
    });
});

describe('prebuiltSwiftHelper', () => {
    // Discord: zevin_zh — a Mac without swiftc never read its screenshots.
    it('uses a packaged helper only beside the source it was built from', () => {
        const res = fs.mkdtempSync(path.join(os.tmpdir(), 'ah-'));
        const dir = path.join(res, 'activity-helpers');
        fs.mkdirSync(dir);
        const bin = path.join(dir, 'alma-ocr');
        expect(prebuiltSwiftHelper(res, 'alma-ocr', 'SRC')).toBeNull();
        fs.writeFileSync(bin, 'bin');
        expect(prebuiltSwiftHelper(res, 'alma-ocr', 'SRC')).toBeNull();
        fs.writeFileSync(`${bin}.swift`, 'OLD');
        expect(prebuiltSwiftHelper(res, 'alma-ocr', 'SRC')).toBeNull();
        fs.writeFileSync(`${bin}.swift`, 'SRC');
        expect(prebuiltSwiftHelper(res, 'alma-ocr', 'SRC')).toBe(bin);
        expect(prebuiltSwiftHelper(undefined, 'alma-ocr', 'SRC')).toBeNull();
        fs.rmSync(res, { recursive: true, force: true });
    });
});

describe('power pacing (Discord: Xmegz)', () => {
    it('reads pmset', () => {
        const batt = "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1234)\t81%; discharging;";
        const ac = "Now drawing from 'AC Power'\n -InternalBattery-0 (id=1234)\t100%; charged;";
        expect(parsePmset(batt, ' sleep 1\n lowpowermode         0\n', 'Note: No thermal warning level has been recorded')).toEqual({
            onBattery: true,
            lowPower: false,
            hot: false,
        });
        expect(parsePmset(ac, ' lowpowermode         1\n', '')).toMatchObject({ onBattery: false, lowPower: true });
        expect(parsePmset(ac, ' powermode            1\n', '').lowPower).toBe(true);
        expect(parsePmset(ac, '', 'CPU Power notify\n\tCPU_Scheduler_Limit \t= 100\n\tCPU_Available_CPUs \t= 10\n\tCPU_Speed_Limit \t= 70').hot).toBe(true);
        expect(parsePmset(ac, '', '\tCPU_Speed_Limit \t= 100').hot).toBe(false);
    });

    it('slows on battery, pauses timed captures in Low Power Mode, when throttled or nobody is there', () => {
        expect(capturePace(NO_POWER_LIMITS, false)).toEqual({ timed: true, visualStride: 1, ocrStride: 1 });
        expect(capturePace({ ...NO_POWER_LIMITS, onBattery: true }, false)).toEqual({ timed: true, visualStride: 3, ocrStride: 2 });
        expect(capturePace({ ...NO_POWER_LIMITS, lowPower: true }, false).timed).toBe(false);
        expect(capturePace({ ...NO_POWER_LIMITS, hot: true }, false).timed).toBe(false);
        expect(capturePace(NO_POWER_LIMITS, true).timed).toBe(false);
        expect(DEEP_IDLE_MS).toBe(300_000);
    });
});

describe('iPhone Mirroring (X: @TTTTTTTcp)', () => {
    it('is asked for once a minute, and at every capture while it is open', async () => {
        let running = false;
        let asked = 0;
        let now = 0;
        const w = new IPhoneMirroringWatch(
            async () => (asked++, running),
            () => now
        );
        expect(await w.isOpen()).toBe(false);
        now = 30_000;
        expect(await w.isOpen()).toBe(false);
        expect(asked).toBe(1);

        // Seen in front: known at once, and still with another app in front.
        running = true;
        w.front('com.apple.ScreenContinuity');
        expect(await w.isOpen()).toBe(true);
        w.front('com.apple.Safari');
        now = 38_000;
        expect(await w.isOpen()).toBe(true);
        expect(asked).toBe(3);

        // It quit: the next capture goes ahead.
        running = false;
        now = 46_000;
        expect(await w.isOpen()).toBe(false);
        now = 54_000;
        expect(await w.isOpen()).toBe(false);
        expect(asked).toBe(4);

        // Opened without the input monitor seeing it: found within a minute.
        running = true;
        now = 106_001;
        expect(await w.isOpen()).toBe(true);
    });
});

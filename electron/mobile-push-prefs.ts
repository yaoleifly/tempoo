// How much a phone wants to be told (X: @Orz_C: "被通知轰炸了一整天").
//
// The phone sends these with its push registration (`notify` in POST
// /api/mobile/push-devices) and the desktop applies them before anything is
// sent: the phone's own settings decide, not each Mac's. The Go server reads
// and applies the same JSON (server-go/internal/mobilepush/prefs.go).

export type MobilePushLevel = 'all' | 'needs' | 'off';
export type MobilePushLang = 'en' | 'zh' | 'ja' | 'ko';

export interface MobilePushPrefs {
    /** all: everything; needs: only what waits on the user; off: nothing. */
    level: MobilePushLevel;
    /** False: delivered silently (no sound, no banner on iOS). */
    sound: boolean;
    /** Minutes: 0 sends at once; otherwise what doesn't wait on the user comes as one summary per window. */
    batch: 0 | 5 | 15 | 60;
    /**
     * Herdr Core ids of the computers the phone is itself paired with. A
     * terminal living on one of them is pushed by that computer, so a Mac
     * whose core is meshed with it (`hc machine add`) leaves it alone.
     */
    mirrors: string[];
    /** The phone's language, for the summary's title. */
    lang: MobilePushLang;
}

export const DEFAULT_PUSH_PREFS: MobilePushPrefs = { level: 'all', sound: true, batch: 0, mirrors: [], lang: 'en' };

const BATCHES = [0, 5, 15, 60] as const;
const MIRRORS_MAX = 32;

/** The `notify` a phone sent, every field defaulted; null when it sent none (keep what is stored). */
export function parsePushPrefs(raw: unknown): MobilePushPrefs | null {
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
    const r = raw as Record<string, unknown>;
    const level: MobilePushLevel = r.level === 'needs' || r.level === 'off' ? r.level : 'all';
    const sound = r.sound !== false;
    const batch = (BATCHES as readonly unknown[]).includes(r.batch) ? (r.batch as MobilePushPrefs['batch']) : 0;
    const mirrors = Array.isArray(r.mirrors)
        ? [...new Set(r.mirrors.filter((m): m is string => typeof m === 'string' && m.length > 0 && m.length <= 128))].slice(0, MIRRORS_MAX)
        : [];
    const lang: MobilePushLang = r.lang === 'zh' || r.lang === 'ja' || r.lang === 'ko' ? r.lang : 'en';
    return { level, sound, batch, mirrors, lang };
}

/** The stored column (JSON text, null on rows from before it). */
export function readPushPrefs(stored: string | null | undefined): MobilePushPrefs {
    if (!stored) return DEFAULT_PUSH_PREFS;
    try {
        return parsePushPrefs(JSON.parse(stored)) ?? DEFAULT_PUSH_PREFS;
    } catch {
        return DEFAULT_PUSH_PREFS;
    }
}

/** The column's text: the same key order the Go server writes. */
export function writePushPrefs(prefs: MobilePushPrefs | null | undefined): string | null {
    if (!prefs) return null;
    return JSON.stringify({ level: prefs.level, sound: prefs.sound, batch: prefs.batch, mirrors: prefs.mirrors, lang: prefs.lang });
}

/** A summary's title: how many things it stands for. */
export function digestTitle(count: number, lang: MobilePushLang): string {
    if (lang === 'zh') return `${count} 条更新`;
    if (lang === 'ja') return `${count} 件の更新`;
    if (lang === 'ko') return `업데이트 ${count}개`;
    return `${count} updates`;
}

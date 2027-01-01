import { createHash } from 'node:crypto';
import type { Application, Request, Response } from 'express';
import type Database from 'better-sqlite3';

/**
 * Live translation of agent output (Alma Chat and Herdr Chat, desktop and
 * phones).
 *
 * Clients cut a reply into finished markdown blocks (paragraphs, headings,
 * list items, quotes; never code fences) with the same rules on every
 * platform, and send only the blocks they have not seen. This route answers
 * each block from the `live_translations` table when it can and asks the
 * translation model for the rest in one batch, so:
 * - a block is paid for once, whichever device asked first;
 * - reopening a thread (or restarting the app) costs no tokens;
 * - two devices asking for the same block at once share one model call.
 *
 * Failures answer `null` for the block: the client keeps showing the original
 * and never shows an error.
 */

export interface LiveTranslateSettings {
    mode?: 'original' | 'translation' | 'bilingual';
    /** 'auto' (default) or a language code: only blocks in it are translated. */
    source?: string;
    target?: string;
    model?: string;
}

export interface LiveTranslateDeps {
    sqlite: () => Database.Database | null;
    settings: () => LiveTranslateSettings;
    /** One model call; `model` is providerId:modelId, or null for the tool model. */
    generate: (model: string | null, system: string, prompt: string, signal: AbortSignal) => Promise<{ text: string | null; model: string | null }>;
    log?: (line: string) => void;
}

/** The model translations go to, and why: Live translation's own, the tool model, or the tool model picked for you. */
export interface LiveTranslateModelInfo {
    model: string | null;
    from: 'liveTranslation' | 'toolModel' | 'toolModelAuto' | null;
}

const TARGETS: Record<string, string> = {
    'zh-Hans': 'Simplified Chinese (简体中文)',
    'zh-Hant': 'Traditional Chinese (繁體中文)',
    ja: 'Japanese',
    ko: 'Korean',
    en: 'English',
    es: 'Spanish',
    fr: 'French',
    de: 'German',
};

export function liveTargetName(code: string | undefined): string {
    return TARGETS[code || 'zh-Hans'] ?? TARGETS['zh-Hans'];
}

/**
 * The language of one block, by counting characters per Unicode script: no
 * model call. Inline code, URLs, paths, link targets and code identifiers
 * are left out of the count first, so a Chinese sentence about `fooBar()`
 * is Chinese and a list item of only `src/lib/x.ts` is 'none'.
 *
 * 'zh' is Chinese with nothing that tells Simplified from Traditional;
 * 'none' is a block with nothing to translate (code, a command, a URL, an
 * identifier, an error line). Latin text is English unless Spanish, French
 * or German function words outnumber English ones.
 */
export type LiveLang = 'zh' | 'zh-Hans' | 'zh-Hant' | 'ja' | 'ko' | 'en' | 'es' | 'fr' | 'de' | 'none';

export const SOURCES = ['auto', 'en', 'zh-Hans', 'zh-Hant', 'ja', 'ko', 'es', 'fr', 'de'] as const;

// Simplified / Traditional pairs of common characters that differ.
const ZH_PAIRS =
    '这這个個们們说說时時为為会會来來对對发發后後过過还還问問题題应應该該实實现現点點开開关關经經样樣么麼进進种種动動让讓没沒从從两兩话話认認东東长長车車门門马馬书書见見专專业業务務网網络絡页頁设設计計机機电電脑腦请請输輸选選择擇项項错錯误誤显顯执執码碼线線将將层層数數据據库庫测測试試档檔处處运運环環变變载載写寫读讀删刪复複制製盘盤储儲连連断斷缓緩图圖标標签簽帮幫难難简簡体體万萬与與产產级級节節结結构構组組里裡闪閃烁爍广廣爱愛无無听聽观觀华華国國学學气氣汉漢语語记記备備统統调調报報战戰钟鐘旧舊买買卖賣钱錢银銀闭閉间間闻聞际際视視览覽历歷压壓达達远遠适適递遞边邊链鏈键鍵锁鎖频頻颜顏风風飞飛验驗区區单單头頭导導尽盡属屬币幣师師带帶废廢张張归歸当當录錄态態总總扩擴扫掃护護换換损損权權杂雜条條极極检檢欢歡毕畢汇匯浏瀏灵靈热熱状狀独獨画畫监監础礎确確离離积積称稱稳穩类類紧緊红紅纪紀约約纯純纸紙练練细細终終绑綁给給绝絕继繼续續维維编編缩縮职職联聯胜勝艺藝获獲营營虑慮虽雖补補装裝规規觉覺订訂训訓议議讲講许許论論访訪证證评評识識词詞译譯详詳课課谁誰谈談谢謝负負质質购購费費资資转轉轮輪软軟轻輕较較辑輯违違释釋钮鈕销銷阅閱队隊阶階险險随隨隐隱静靜顶頂顺順须須预預领領馈饋驱驅';
const ZH_HANS = new Set<string>();
const ZH_HANT = new Set<string>();
for (let i = 0; i + 1 < ZH_PAIRS.length; i += 2) {
    ZH_HANS.add(ZH_PAIRS[i]);
    ZH_HANT.add(ZH_PAIRS[i + 1]);
}

const STOPWORDS: Record<'en' | 'es' | 'fr' | 'de', Set<string>> = {
    en: new Set(
        'the a an and or of to in is are was were be it this that for with on as at by from not but if you we i can will so do does have has'.split(' ')
    ),
    es: new Set('el la los las y o de del que en es son un una por para con no se lo su al como más pero'.split(' ')),
    fr: new Set('le la les et ou de des du que en est sont un une pour avec ne pas se ce qui dans au aux sur mais'.split(' ')),
    de: new Set('der die das und oder zu ist sind ein eine nicht mit von den dem des auf für auch sich es im aber wenn'.split(' ')),
};

const COMMAND =
    /^\$?\s*(?:sudo\s+)?(?:pnpm|npm|npx|yarn|bun|bunx|git|go|cargo|rustc|make|cd|ls|cat|rm|mv|cp|mkdir|curl|wget|python3?|pip3?|node|deno|brew|docker|kubectl|ssh|scp|xcodebuild|xcrun|swift|gradle|\.\/gradlew|\.\/\S+)\s/;
// A sentence ends in one of these; a command line does not (its dots are in paths).
const SENTENCE_END = /[.!?](?:\s|$)|[。！？]/;
const ERROR_LINE = /^(?:[A-Z]\w*(?:Error|Exception)|Error|panic|fatal|FATAL|ERROR|WARN(?:ING)?|Traceback|E\d{3,}|npm ERR!)(?::|\s\(|\s*$)/;

/** The block with what is never translated taken out: code, URLs, paths, identifiers, markdown marks. */
export function proseOf(block: string): string {
    return block
        .replace(/```[\s\S]*?(?:```|$)/g, ' ')
        .replace(/`[^`\n]*`?/g, ' ')
        .replace(/<[^>\n]+>/g, ' ')
        .replace(/\]\([^)\s]*\)/g, ' ')
        .replace(/\b[a-z][a-z0-9+.-]*:\/\/\S+/gi, ' ')
        .replace(/\bwww\.\S+/gi, ' ')
        .replace(/\S+@\S+\.\w+/g, ' ')
        .replace(/(?:~|\.{1,2})?\/?(?:[\w.@-]+\/)+[\w.@-]*/g, ' ') // paths: a/b, ./x, ~/y/z
        .replace(/\b[\w-]+\.(?:ts|tsx|js|mjs|jsx|go|swift|kt|kts|py|rs|json|ya?ml|toml|md|sh|css|html|sql|txt|log|lock|plist|xml|gradle)\b/gi, ' ')
        .replace(/\b[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+(?:\(\))?/g, ' ') // a.b.c, obj.method()
        .replace(/\b[A-Za-z_$][\w$]*\(\)/g, ' ') // fn()
        .replace(/\b\w*_\w+\b/g, ' ') // snake_case, SCREAMING_CASE
        .replace(/\b[a-z]+[A-Z][A-Za-z0-9]*\b/g, ' ') // camelCase
        .replace(/\b[A-Z][a-z0-9]+(?:[A-Z]+[a-z0-9]*)+\b/g, ' ') // PascalCase words, MenuUITests
        .replace(/(?:^|\s)--?[\w-]+/g, ' ') // flags
        .replace(/\bv?\d+(?:\.\d+)+\b/g, ' ') // versions
        .replace(/^\s*(?:#{1,6}|>+|[-*+]|\d+[.)])\s+/gm, ' ')
        .replace(/[*_~|]/g, ' ');
}

export function detectLiveLang(block: string): LiveLang {
    const text = block.trim();
    if (!text || /^```/.test(text)) return 'none';
    const firstLine = text.split('\n')[0].replace(/^\s*(?:[-*+]|\d+[.)])\s+/, '');
    if (!text.includes('\n') && ((COMMAND.test(firstLine) && !SENTENCE_END.test(firstLine)) || ERROR_LINE.test(firstLine))) return 'none';

    const prose = proseOf(text);
    let han = 0,
        kana = 0,
        hangul = 0,
        latin = 0,
        hans = 0,
        hant = 0;
    for (const ch of prose) {
        if (/\p{Script=Han}/u.test(ch)) {
            han++;
            if (ZH_HANS.has(ch)) hans++;
            else if (ZH_HANT.has(ch)) hant++;
        } else if (/[\p{Script=Hiragana}\p{Script=Katakana}]/u.test(ch) && ch !== 'ー' && ch !== '・') kana++;
        else if (/\p{Script=Hangul}/u.test(ch)) hangul++;
        else if (/\p{Script=Latin}/u.test(ch)) latin++;
    }
    const cjk = han + kana + hangul;
    const words = (prose.toLowerCase().match(/\p{Script=Latin}{2,}|\bi\b|\ba\b/gu) ?? []) as string[];
    if (cjk === 0 && words.length === 0) return 'none';

    // About three Latin letters weigh as one CJK character (an English word
    // is ~5 letters, a Chinese one 1–2 characters).
    if (cjk > 0 && cjk / (cjk + latin / 3) >= 0.5) {
        if (hangul >= cjk / 2) return 'ko';
        if (kana >= 2 && kana >= (han + kana) * 0.1) return 'ja';
        if (hans > hant) return 'zh-Hans';
        if (hant > hans) return 'zh-Hant';
        return kana > 0 ? 'ja' : 'zh';
    }
    const score = { en: 0, es: 0, fr: 0, de: 0 };
    for (const w of words) for (const k of ['en', 'es', 'fr', 'de'] as const) if (STOPWORDS[k].has(w)) score[k]++;
    let best: 'en' | 'es' | 'fr' | 'de' = 'en';
    for (const k of ['es', 'fr', 'de'] as const) if (score[k] > score[best]) best = k;
    if (/[äöüß]/i.test(prose) && best !== 'de' && score.de >= score[best] - 1) best = 'de';
    return best;
}

/** lang is (in) the language code: plain 'zh' is both Chinese scripts. */
export function liveLangIs(lang: LiveLang, code: string): boolean {
    return lang === code || (lang === 'zh' && code.startsWith('zh'));
}

/** Two codes of one language for the purpose of "already in the target": both Chinese scripts count as one. */
function sameFamily(a: string, b: string): boolean {
    return a === b || (a.startsWith('zh') && b.startsWith('zh'));
}

/**
 * Whether a block is sent to the model: never with nothing to translate or
 * source = target; with source 'auto', a block not already in the target;
 * with a source, only a block in it.
 */
export function shouldTranslate(block: string, source: string, target: string): boolean {
    if (source !== 'auto' && source === target) return false;
    const lang = detectLiveLang(block);
    if (lang === 'none') return false;
    if (source === 'auto') return !sameFamily(lang === 'zh' ? 'zh-Hans' : lang, target);
    return liveLangIs(lang, source) && lang !== target;
}

export const MAX_SEGMENTS = 40;
export const MAX_CHARS = 16000;
const TIMEOUT_MS = 25000;

export function cacheKey(target: string, segment: string): string {
    return createHash('sha256').update(`${target}\u0000${segment.trim()}`).digest('hex').slice(0, 40);
}

export function liveTranslateSystem(target: string): string {
    return [
        `You translate chunks of an AI coding agent's reply into ${target} for a reader who follows along while it is written.`,
        'Input: a JSON array of strings; each is one markdown block (a paragraph, a heading, a list item or a quote), in order.',
        'Output: ONLY a JSON array of strings with the SAME length and order, each the translation of the input at that index.',
        'Keep the markdown of each block: heading hashes, list markers and numbers, quote markers, **bold**, *italics* and links.',
        'Never translate anything inside `backticks`, file paths, URLs, command lines, flags, code identifiers, version numbers, error messages or log lines: copy them exactly.',
        'Translate naturally, the way a senior engineer writes; keep technical terms that are usually left in English (API, commit, PR, token…).',
        `If a block is already in ${target} (rare: such blocks are filtered out before you see them), return it unchanged. Never add notes, never merge or split blocks, no code fences around the output.`,
    ].join(' ');
}

/** Parse the model's JSON array strictly (same count) or give up. */
export function parseTranslations(raw: string | null, count: number): (string | null)[] | null {
    if (!raw) return null;
    const cleaned = raw
        .replace(/^```(?:json)?\s*/i, '')
        .replace(/```\s*$/, '')
        .trim();
    let parsed: unknown;
    try {
        parsed = JSON.parse(cleaned);
    } catch {
        const start = cleaned.indexOf('[');
        const end = cleaned.lastIndexOf(']');
        if (start === -1 || end <= start) return count === 1 && cleaned ? [cleaned] : null;
        try {
            parsed = JSON.parse(cleaned.slice(start, end + 1));
        } catch {
            return null;
        }
    }
    if (!Array.isArray(parsed) || parsed.length !== count) return null;
    return parsed.map(t => (typeof t === 'string' && t.trim() ? t : null));
}

export function ensureLiveTranslationsTable(db: Database.Database): void {
    db.exec(`
        CREATE TABLE IF NOT EXISTS live_translations (
            key TEXT PRIMARY KEY,
            target TEXT NOT NULL,
            source TEXT NOT NULL,
            translation TEXT NOT NULL,
            model TEXT,
            created_at INTEGER NOT NULL,
            used_at INTEGER NOT NULL
        )
    `);
    db.exec('CREATE INDEX IF NOT EXISTS idx_live_translations_used ON live_translations(used_at)');
}

/** Rows kept; the oldest-used are dropped past this (a row is ~1 KB). */
const KEEP_ROWS = 50000;

export function createLiveTranslator(deps: LiveTranslateDeps) {
    const inflight = new Map<string, Promise<string | null>>();
    let ready: Database.Database | null = null;
    let writes = 0;
    const log = deps.log ?? ((line: string) => console.log(line));

    const db = (): Database.Database | null => {
        const d = deps.sqlite();
        if (d && d !== ready) {
            try {
                ensureLiveTranslationsTable(d);
                ready = d;
            } catch (err) {
                console.warn('[LiveTranslate] cache table unavailable:', err instanceof Error ? err.message : err);
                return null;
            }
        }
        return d;
    };

    const lookup = (keys: string[]): Map<string, string> => {
        const out = new Map<string, string>();
        const d = db();
        if (!d || !keys.length) return out;
        try {
            const sel = d.prepare(`SELECT key, translation FROM live_translations WHERE key IN (${keys.map(() => '?').join(',')})`);
            for (const row of sel.all(...keys) as { key: string; translation: string }[]) out.set(row.key, row.translation);
            if (out.size) {
                d.prepare(`UPDATE live_translations SET used_at = ? WHERE key IN (${[...out.keys()].map(() => '?').join(',')})`).run(Date.now(), ...out.keys());
            }
        } catch (err) {
            console.warn('[LiveTranslate] cache read failed:', err instanceof Error ? err.message : err);
        }
        return out;
    };

    const store = (rows: { key: string; target: string; source: string; translation: string; model: string | null }[]) => {
        const d = db();
        if (!d || !rows.length) return;
        try {
            const ins = d.prepare(
                'INSERT OR REPLACE INTO live_translations (key, target, source, translation, model, created_at, used_at) VALUES (?, ?, ?, ?, ?, ?, ?)'
            );
            const now = Date.now();
            d.transaction(() => {
                for (const r of rows) ins.run(r.key, r.target, r.source, r.translation, r.model, now, now);
            }).immediate();
            writes += rows.length;
            if (writes > 500) {
                writes = 0;
                d.prepare('DELETE FROM live_translations WHERE key IN (SELECT key FROM live_translations ORDER BY used_at DESC LIMIT -1 OFFSET ?)').run(
                    KEEP_ROWS
                );
            }
        } catch (err) {
            console.warn('[LiveTranslate] cache write failed:', err instanceof Error ? err.message : err);
        }
    };

    /**
     * Translate `segments` into the configured target. Returns one entry per
     * segment: the translation, or null when it could not be had.
     */
    async function translate(
        segments: string[],
        opts: { target?: string; source?: string } = {}
    ): Promise<{ translations: (string | null)[]; skipped: boolean[]; hits: number; model: string | null }> {
        const settings = deps.settings();
        const targetCode = opts.target || settings.target || 'zh-Hans';
        const sourceCode = opts.source || settings.source || 'auto';
        const target = liveTargetName(targetCode);
        const started = Date.now();
        // Blocks not to translate (already in the target, not in the source,
        // or nothing but code) are answered here: no cache, no model.
        const skipped = segments.map(s => !shouldTranslate(s, sourceCode, targetCode));
        const nSkipped = skipped.filter(Boolean).length;
        const keys = segments.map(s => cacheKey(targetCode, s));
        const cached = lookup([...new Set(keys.filter((_, i) => !skipped[i]))]);
        const out: (string | null)[] = keys.map((k, i) => (skipped[i] ? null : (cached.get(k) ?? null)));
        const hits = out.filter(t => t !== null).length;

        // Misses: share a call already running for the same block, ask for the rest.
        const waits: Promise<void>[] = [];
        const ask: { key: string; source: string; at: number[] }[] = [];
        const askIdx = new Map<string, number>();
        keys.forEach((k, i) => {
            if (out[i] !== null || skipped[i]) return;
            const running = inflight.get(k);
            if (running) {
                waits.push(running.then(t => void (out[i] = t)));
                return;
            }
            const j = askIdx.get(k);
            if (j !== undefined) ask[j].at.push(i);
            else {
                askIdx.set(k, ask.length);
                ask.push({ key: k, source: segments[i].trim(), at: [i] });
            }
        });

        const used = { model: null as string | null };
        if (ask.length) {
            const call = (async (): Promise<(string | null)[]> => {
                try {
                    const res = await deps.generate(
                        settings.model || null,
                        liveTranslateSystem(target),
                        JSON.stringify(ask.map(a => a.source)),
                        AbortSignal.timeout(TIMEOUT_MS)
                    );
                    used.model = res.model;
                    return parseTranslations(res.text, ask.length) ?? ask.map(() => null);
                } catch (err) {
                    console.warn('[LiveTranslate] model call failed:', err instanceof Error ? err.message : err);
                    return ask.map(() => null);
                }
            })();
            ask.forEach((a, n) => {
                const p = call.then(r => r[n]);
                inflight.set(a.key, p);
                void p.finally(() => inflight.delete(a.key));
            });
            const got = await call;
            const rows: Parameters<typeof store>[0] = [];
            ask.forEach((a, n) => {
                const t = got[n];
                for (const i of a.at) out[i] = t;
                if (t) rows.push({ key: a.key, target: targetCode, source: a.source, translation: t, model: used.model });
            });
            store(rows);
        }
        await Promise.all(waits);

        const failed = out.filter((t, i) => t === null && !skipped[i]).length;
        log(
            `[LiveTranslate] ${segments.length} block(s) ${sourceCode} → ${targetCode}: ${nSkipped} not to translate, ${hits} cache hit(s), ${ask.length} translated${
                used.model ? ` by ${used.model}` : ''
            }, ${waits.length} shared, ${failed} failed, ${Date.now() - started}ms`
        );
        return { translations: out, skipped, hits, model: used.model };
    }

    return { translate };
}

export function registerLiveTranslateRoutes(
    app: Application,
    deps: LiveTranslateDeps & { modelInfo: () => Promise<LiveTranslateModelInfo & { label?: string | null }> }
) {
    const translator = createLiveTranslator(deps);
    // Which model translations go to, for Settings to say.
    app.get('/api/translate/live/model', async (_req: Request, res: Response) => {
        try {
            return res.json(await deps.modelInfo());
        } catch (err) {
            return res.status(500).json({ error: err instanceof Error ? err.message : String(err) });
        }
    });
    app.post('/api/translate/live', async (req: Request, res: Response) => {
        const body = (req.body ?? {}) as { segments?: unknown; target?: unknown; source?: unknown };
        // Answers line up with the segments by index, so none may be dropped.
        const segments = Array.isArray(body.segments) ? body.segments : [];
        if (!segments.length || !segments.every((s): s is string => typeof s === 'string' && s.trim() !== '')) {
            return res.status(400).json({ error: 'segments must be non-empty strings' });
        }
        if (segments.length > MAX_SEGMENTS || segments.reduce((n, s) => n + s.length, 0) > MAX_CHARS) {
            return res.status(413).json({ error: 'too much text in one request' });
        }
        const target = typeof body.target === 'string' && body.target.trim() ? body.target.trim().slice(0, 16) : undefined;
        const source = typeof body.source === 'string' && body.source.trim() ? body.source.trim().slice(0, 16) : undefined;
        try {
            const result = await translator.translate(segments, { target, source });
            return res.json(result);
        } catch (err) {
            return res.status(500).json({ error: err instanceof Error ? err.message : String(err) });
        }
    });
    return translator;
}

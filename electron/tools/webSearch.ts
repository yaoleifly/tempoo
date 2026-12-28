import { tool, zodSchema } from 'ai';
import { BrowserWindow, net, screen, session, type Session, type WebContents } from '../headless/electron-shim';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { z } from 'zod';
import { databaseService } from '../database-sqlite';
import { tagNativeTool } from './nativeTool';
import { applyProxyToSession, setupProxyAuth, TOOL_BROWSER_PARTITION, TOOL_BROWSER_USER_AGENT } from '../network';
import { toolCookieJar } from '../toolCookieJar';
import { toolHooksContext } from './toolHooks';
import { iabNativeHost } from '../iab-native-host';
import { usesNativeIabBrowser } from './nativeIabBrowser';
import { deepSeekSearch, deepSeekWebConfig, type DeepSeekWebConfig } from './deepseekWeb';
import { mcpWebSearch, mcpWebServer } from './mcpWeb';
import { webToolFetch } from './webGuard';

type SearchEngine = 'google' | 'xiaohongshu' | 'deepseek' | 'mcp';

const _require = createRequire(import.meta.url);
const TurndownService: typeof import('turndown') = _require('turndown');
const turndown = new TurndownService({
    codeBlockStyle: 'fenced',
    headingStyle: 'atx',
});
const { gfm } = _require('turndown-plugin-gfm') as {
    gfm: Parameters<(typeof turndown)['use']>[0];
};
turndown.use(gfm);

const SELECTORS_TO_REMOVE: readonly string[] = ['script,noscript,style,link,svg,img,video,iframe,canvas', '.reflist'];
const DEFAULT_SKIPPED_DOMAINS = ['reddit.com', 'x.com', 'twitter.com', 'youtube.com'];
const MAX_VISIT_TIMEOUT_MS = 30_000;
const MAX_SERP_TIMEOUT_MS = 60_000; // 60 seconds to allow user to solve CAPTCHA
const MAX_SERP_SELECTOR_TIMEOUT_MS = 60_000; // Wait up to 60 seconds for search results

/**
 * What "the results have rendered" looks like, for the wait.
 *
 * MjjYud is one of Google's generated class names. It is real — verified
 * present in a live SERP — but it is theirs to rotate, and the extractor never
 * depended on it alone: it already falls back to div.g and then to bare h3.
 * The WAIT did depend on it alone, so a page the extractor could have read
 * perfectly still burned the full 60s timeout first. That is the minute users
 * see before a search comes back empty.
 *
 * So the gate is now every shape the extractor can actually use. If Google
 * rotates the class again, the fallbacks engage immediately instead of after a
 * minute of waiting for a name that is never coming.
 */
const GOOGLE_RESULT_WAIT_SELECTOR = '#search .MjjYud, #search h3, #rso h3, div.g h3';
const MAX_MARKDOWN_CHARS = 6_000;
const MAX_MARKDOWN_CHARS_FOR_MODEL = 1_500;
// Clean desktop-Chrome UA (no "Electron/…") whose major version tracks the bundled Chromium —
// a hardcoded version goes stale across Electron upgrades and trips version-gating sites (e.g.
// stdaily.com serves a "your browser is too old" page to Chrome 124). Shared via network.ts so
// WebFetch/WebSearch/BrowserManager all spoof the same, engine-accurate UA.
const USER_AGENT = TOOL_BROWSER_USER_AGENT;

type BaseResult = {
    title: string;
    url: string;
    snippet?: string;
};

type EnrichedResult = BaseResult & {
    markdown?: string;
    summary?: string;
    fetchedAt?: string;
    truncated?: boolean;
    wordCount?: number;
    error?: string;
};

const webSearchInputSchema = z.object({
    query: z.string().min(2),
    allowed_domains: z.array(z.string()).optional(),
    blocked_domains: z.array(z.string()).optional(),
    max_results: z.number().int().positive().max(10).optional().default(5),
    include_markdown: z.boolean().optional().default(false),
});

const searchResultSchema = z.object({
    citationIndex: z.number().int().positive(),
    title: z.string(),
    url: z.string(),
    snippet: z.string().optional(),
    markdown: z.string().optional(),
    summary: z.string().optional(),
    fetchedAt: z.string().optional(),
    truncated: z.boolean().optional(),
    wordCount: z.number().int().nonnegative().optional(),
    error: z.string().optional(),
});

const webSearchOutputSchema = z.object({
    query: z.string(),
    results: z.array(searchResultSchema),
});

const normalizeDomain = (input: string): string => {
    try {
        const url = input.includes('://') ? new URL(input) : new URL(`https://${input}`);
        const hostname = url.hostname.toLowerCase();
        return hostname.startsWith('www.') ? hostname.slice(4) : hostname;
    } catch {
        const sanitized =
            input
                .toLowerCase()
                .replace(/^https?:\/\//, '')
                .split('/')[0] ?? '';
        return sanitized.startsWith('www.') ? sanitized.slice(4) : sanitized;
    }
};

const normalizeTimeSensitiveQuery = (query: string): string => {
    const trimmed = query.trim();
    if (!trimmed) return trimmed;

    const currentYear = String(new Date().getFullYear());
    const yearRegex = /\b(?:19|20)\d{2}\b/g;
    const years: string[] = trimmed.match(yearRegex) ?? [];

    const hasRelativeTimeHint = /\b(today|latest|this year|current year|now|recent|breaking)\b|今天|最新|今年|当前年份|最近|近日/i.test(trimmed);
    const hasFreshnessIntent = /\b(news|headlines|updates?)\b|新闻|资讯|快讯|动态/i.test(trimmed);
    const hasHistoricalIntent = /\b(history|historical|archive|from|since|during|between|retrospective)\b|历史|回顾|档案|过去|往年/i.test(trimmed);

    if (!(hasRelativeTimeHint || hasFreshnessIntent) || hasHistoricalIntent) {
        return trimmed;
    }

    if (years.length === 0) {
        return `${trimmed} ${currentYear}`;
    }

    if (years.includes(currentYear)) {
        return trimmed;
    }

    return trimmed.replace(yearRegex, currentYear);
};

const domainMatches = (domain: string, patterns: Set<string>): boolean => {
    for (const pattern of patterns) {
        if (!pattern) continue;
        if (domain === pattern) return true;
        if (domain.endsWith(`.${pattern}`)) return true;
    }
    return false;
};

const collapseWhitespace = (value: string): string => value.replace(/\s+/g, ' ').trim();

const stripHtml = (html: string): string => html.replace(/<[^>]*>/g, ' ');

const decodeDuckDuckGoRedirect = (input: string): string => {
    if (!input) return input;
    try {
        const parsed = new URL(input);
        const isDuckDuckGoHost = parsed.hostname.toLowerCase().endsWith('duckduckgo.com');
        if (!isDuckDuckGoHost) {
            return input;
        }
        const targetParam = parsed.searchParams.get('uddg') ?? parsed.searchParams.get('u');
        if (targetParam && parsed.pathname.startsWith('/l')) {
            try {
                return decodeURIComponent(targetParam);
            } catch {
                return targetParam;
            }
        }
        return input;
    } catch {
        return input;
    }
};

/** Bing's `/ck/a?...&u=a1<base64url>` click-tracking links -> the target URL. */
const decodeBingRedirect = (input: string): string => {
    try {
        const parsed = new URL(input);
        if (!parsed.hostname.toLowerCase().endsWith('bing.com') || parsed.pathname !== '/ck/a') return input;
        const u = parsed.searchParams.get('u');
        if (!u || !u.startsWith('a1')) return input;
        const decoded = Buffer.from(u.slice(2), 'base64url').toString('utf8');
        return /^https?:\/\//i.test(decoded) ? decoded : input;
    } catch {
        return input;
    }
};

const htmlToMarkdown = (html: string): string => {
    const markdown = turndown.turndown(html);
    return markdown
        .split('\n')
        .map(line => line.trimEnd())
        .join('\n')
        .replace(/\n{3,}/g, '\n\n')
        .trim();
};

// Anti-bot / "upgrade your browser" / captcha interstitials that some sites serve to scrapers.
// Only flag SHORT pages — a real article is long even if it happens to mention these phrases.
const BLOCKED_PATTERNS: RegExp[] = [
    /浏览器版本过低|浏览器兼容模式|请升级(您的)?浏览器|升级您的浏览器/,
    /请(开启|打开)\s*JavaScript|enable JavaScript|JavaScript is (required|disabled)/i,
    /人机验证|验证码|滑动验证|captcha|are you a (human|robot)|verify you are human/i,
    /访问(被)?拒绝|access denied|\b403\b|forbidden|您的访问出现异常/i,
    /unusual traffic|检测到异常|安全验证/i,
];
const looksLikeBlockedContent = (text: string | undefined): boolean => {
    if (!text) return false;
    if (text.length > 1500) return false; // real articles are long; an interstitial is short
    // The interstitial message sits at the very top — checking only the head avoids
    // false-positives on real articles that mention "captcha"/"浏览器" deeper in the body.
    return BLOCKED_PATTERNS.some(re => re.test(text.slice(0, 500)));
};

const buildSummary = (markdown?: string): string | undefined => {
    if (!markdown) return undefined;
    const sentences = markdown
        .replace(/\n+/g, ' ')
        .split(/(?<=[.!?])\s+/)
        .filter(Boolean);
    const summary = sentences.slice(0, 2).join(' ');
    if (!summary) return undefined;
    return summary.length > 400 ? `${summary.slice(0, 397)}…` : summary;
};

const buildSnippet = (fallback?: string, markdown?: string): string | undefined => {
    if (fallback && fallback.trim().length > 0) {
        const cleaned = collapseWhitespace(stripHtml(fallback));
        if (cleaned) {
            return cleaned.length > 280 ? `${cleaned.slice(0, 277)}…` : cleaned;
        }
    }
    if (!markdown) return undefined;
    const snippetSource = markdown.replace(/\[([^\]]+)\]\([^)]+\)/g, '$1');
    const cleaned = collapseWhitespace(snippetSource);
    if (!cleaned) return undefined;
    return cleaned.length > 280 ? `${cleaned.slice(0, 277)}…` : cleaned;
};

let readabilityBundle: string | null = null;
const getReadabilityBundle = (): string => {
    if (readabilityBundle) {
        return readabilityBundle;
    }
    const readabilityPath = _require.resolve('@mozilla/readability/Readability.js');
    const source = readFileSync(readabilityPath, 'utf8');
    readabilityBundle = `
        (() => {
            const module = { exports: {} };
            const exports = module.exports;
            ${source}
            window.Readability = module.exports || exports;
        })();
    `;
    return readabilityBundle;
};

/**
 * Anti-detection script to hide automation fingerprints
 * Injected before page loads to avoid Google detecting Electron/automation
 */
const ANTI_DETECTION_SCRIPT = `
    // Hide webdriver property
    Object.defineProperty(navigator, 'webdriver', {
        get: () => undefined,
        configurable: true
    });

    // Add chrome object if missing
    if (!window.chrome) {
        window.chrome = {
            runtime: {},
            loadTimes: function() {},
            csi: function() {},
            app: {}
        };
    }

    // Override permissions query to return granted for notifications
    const originalQuery = window.navigator.permissions?.query?.bind(window.navigator.permissions);
    if (originalQuery) {
        window.navigator.permissions.query = (parameters) => {
            if (parameters.name === 'notifications') {
                return Promise.resolve({ state: Notification.permission });
            }
            return originalQuery(parameters);
        };
    }

    // Hide automation-related properties
    delete navigator.__proto__.webdriver;
`;

/**
 * Create an Electron BrowserWindow for web searching
 * Uses a dedicated session partition to avoid blocking the main app's network requests
 * Uses session-level User-Agent spoofing like deepchat
 */
const createSearchWindow = async (show: boolean = true): Promise<BrowserWindow> => {
    // Shared tool partition — inherits the sidebar browser's imported Chrome
    // logins and keeps search traffic off the main app's defaultSession.
    const searchSession = session.fromPartition(TOOL_BROWSER_PARTITION);

    const searchWindow = new BrowserWindow({
        width: 1280,
        height: 800,
        // Position far off-screen and make transparent so it doesn't disturb the user
        // Window is still "shown" for Google anti-bot detection but not visible
        x: -99999,
        y: -99999,
        opacity: 0,
        show: false,
        title: 'Web Search',
        webPreferences: {
            nodeIntegration: false,
            contextIsolation: true,
            session: searchSession,
            // This window is deliberately never visible, and Chromium throttles
            // timers and animation frames in windows it considers hidden. Google
            // renders its results with JavaScript — a static fetch of the same
            // URL returns a 92KB shell with no headings at all — so throttling
            // the very work that produces the results is the last thing we want
            // here. Hardening, not a proven fix for any one report.
            backgroundThrottling: false,
            // Note: don't set webSecurity - follow deepchat's approach
        },
    });

    // Apply proxy settings
    await applyProxyToSession(searchSession);

    // Set up proxy authentication for this window
    setupProxyAuth(searchWindow.webContents);

    // Per-webContents UA spoof — scoped to this window, so it never leaks onto
    // the shared partition's user-facing sidebar browser.
    searchWindow.webContents.setUserAgent(TOOL_BROWSER_USER_AGENT);

    // Inject anti-detection script before page loads
    searchWindow.webContents.on('did-start-navigation', () => {
        if (searchWindow.isDestroyed()) return;
        searchWindow.webContents.executeJavaScript(ANTI_DETECTION_SCRIPT).catch(() => {
            // Ignore errors - script might fail on some pages
        });
    });

    // Mute audio for all search windows
    searchWindow.webContents.setAudioMuted(true);

    // Ignore mouse events so users can't accidentally click on the invisible window
    searchWindow.setIgnoreMouseEvents(true);

    if (show) {
        // Show window off-screen without stealing focus
        searchWindow.showInactive();
    }

    return searchWindow;
};

const buildGoogleSearchUrl = (query: string) => {
    // Simple URL like deepchat - no extra parameters that trigger bot detection
    const searchParams = new URLSearchParams({
        q: query,
    });
    return `https://www.google.com/search?${searchParams.toString()}`;
};

const buildXiaohongshuSearchUrl = (query: string) => {
    const searchParams = new URLSearchParams({
        keyword: query,
        source: 'web_search_result_notes',
    });
    return `https://www.xiaohongshu.com/search_result?${searchParams.toString()}`;
};

export const getSearchEngineFromSettings = (): SearchEngine => {
    try {
        const settings = databaseService.getSettings();
        if (settings?.settingsData) {
            const parsed = JSON.parse(settings.settingsData);
            return parsed?.webSearch?.engine || 'google';
        }
    } catch (error) {
        console.log('[WebSearch] Failed to get search engine from settings:', error);
    }
    return 'google';
};

function googleSerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const results: BaseResult[] = [];
    const seen = new Set<string>();

    function isGoogleInternalUrl(url: string): boolean {
        try {
            const parsed = new URL(url);
            const host = parsed.hostname.toLowerCase();
            return host.includes('google.com') || host.includes('google.co.') || host.includes('gstatic.com');
        } catch {
            return false;
        }
    }

    // A result's outbound link. Google now wraps results in its own redirects:
    // `/url?q=<target>` names the target, `/goto?url=<token>` is opaque and is
    // kept for main to resolve (see resolveGoogleRedirects). Any other Google
    // link (maps, images, "more results") is not a result.
    function resultUrl(href: string): string | null {
        if (!href) return null;
        if (!isGoogleInternalUrl(href)) return href;
        try {
            const parsed = new URL(href);
            if (parsed.pathname === '/url') {
                const target = parsed.searchParams.get('q') || parsed.searchParams.get('url') || '';
                return /^https?:/i.test(target) && !isGoogleInternalUrl(target) ? target : null;
            }
            if (parsed.pathname === '/goto' && parsed.searchParams.get('url')) return href;
        } catch {
            // not a URL
        }
        return null;
    }

    // Method 1: Use deepchat's proven selector - #search .MjjYud
    document.querySelectorAll('#search .MjjYud').forEach(item => {
        const titleEl = item.querySelector('h3');
        const linkEl = item.querySelector('a');
        const descEl = item.querySelector('.VwiC3b');

        if (titleEl && linkEl) {
            const title = collapse(titleEl.textContent);
            const url = resultUrl((linkEl as HTMLAnchorElement).href);

            if (!title || !url) return;
            if (seen.has(url)) return;

            seen.add(url);
            results.push({
                title,
                url,
                snippet: descEl ? collapse(descEl.textContent) : undefined,
            });
        }
    });

    // Method 2: Standard div.g containers as fallback
    if (results.length === 0) {
        document.querySelectorAll('div.g').forEach(result => {
            if (result.closest('[data-text-ad]') || result.closest('.commercial-unit-desktop-top')) return;

            const titleEl = result.querySelector('h3');
            if (!titleEl) return;

            let anchor = titleEl.closest('a') as HTMLAnchorElement | null;
            if (!anchor) {
                anchor = result.querySelector('a[href^="http"]') as HTMLAnchorElement | null;
            }
            if (!anchor) return;

            const title = collapse(titleEl.textContent);
            const url = resultUrl(anchor.href);

            if (!title || !url) return;
            if (seen.has(url)) return;

            seen.add(url);

            const descEl = result.querySelector('.VwiC3b, [data-sncf], [data-content-feature]');
            results.push({
                title,
                url,
                snippet: descEl ? collapse(descEl.textContent) : undefined,
            });
        });
    }

    // Method 3: Find all h3 elements and work backwards
    if (results.length === 0) {
        document.querySelectorAll('h3').forEach(h3 => {
            const container = h3.closest('div[class]') || h3.parentElement;
            if (!container) return;

            let anchor = h3.closest('a') as HTMLAnchorElement | null;
            if (!anchor) {
                anchor = container.querySelector('a[href^="http"]') as HTMLAnchorElement | null;
            }
            if (!anchor) return;

            const title = collapse(h3.textContent);
            const url = resultUrl(anchor.href);

            if (!title || !url) return;
            if (seen.has(url)) return;

            seen.add(url);
            results.push({ title, url });
        });
    }

    return results;
}

function duckDuckGoSerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const snippetSelectors = [
        '[data-testid="result-snippet"]',
        '[data-testid="result-extras"]',
        '[data-testid="result-description"]',
        '.result__snippet',
        '.result__body',
        '.result__summary',
        '.result__description',
    ];

    function isAdContainer(element: Element | null): boolean {
        if (!element) return false;
        return Boolean(element.closest('#ads, #ads_wrapper, .results--ads, .result--ad'));
    }

    function isSponsored(element: Element | null): boolean {
        if (!element) return false;
        const attributesToCheck = [
            element.getAttribute('data-testid'),
            element.getAttribute('data-layout'),
            element.closest('[data-testid]')?.getAttribute('data-testid') ?? null,
            element.closest('[data-layout]')?.getAttribute('data-layout') ?? null,
        ]
            .filter((value): value is string => Boolean(value))
            .map(value => value.toLowerCase());
        if (attributesToCheck.some(value => value.includes('sponsored') || value === 'ad' || value.includes('ads'))) {
            return true;
        }
        return isAdContainer(element);
    }

    function extractSnippet(scope: Element | null): string | undefined {
        if (!scope) return undefined;
        for (const selector of snippetSelectors) {
            const snippetText = collapse(scope.querySelector(selector)?.textContent);
            if (snippetText) {
                return snippetText;
            }
        }
        return undefined;
    }

    const results: BaseResult[] = [];
    const seen = new Set<string>();

    function pushResult(anchor: HTMLAnchorElement | null, providedScope?: Element | null): void {
        if (!anchor) return;
        const title = collapse(anchor.textContent);
        const url = anchor.href;
        if (!title || !url) return;
        if (seen.has(url)) return;
        const scope = providedScope ?? anchor.closest('[data-testid="result"], article[data-nrn="result"], .result, li') ?? anchor;
        if (isAdContainer(scope)) return;
        if (isSponsored(scope)) return;
        seen.add(url);
        const snippet = extractSnippet(scope) ?? extractSnippet(anchor.parentElement);
        results.push({
            title,
            url,
            snippet: snippet || undefined,
        });
    }

    function scopedPush(containerSelector: string, anchorSelector: string): void {
        document.querySelectorAll(containerSelector).forEach(function (container) {
            const anchor = container.querySelector<HTMLAnchorElement>(anchorSelector);
            pushResult(anchor, container);
        });
    }

    scopedPush('[data-testid="result"]', 'a[data-testid="result-title-a"], a[data-testid="result-title"], a[href]');
    scopedPush('article[data-nrn="result"]', 'a[data-testid="result-title-a"], a[data-testid="result-title"], a.result__a');
    scopedPush('.result', 'a.result__a');

    if (results.length === 0) {
        document.querySelectorAll('a.result__a').forEach(function (anchor) {
            pushResult(anchor as HTMLAnchorElement);
        });
    }

    if (results.length === 0) {
        document.querySelectorAll('#links article a[href]').forEach(function (anchor) {
            const htmlAnchor = anchor as HTMLAnchorElement;
            if (htmlAnchor.closest('#ads, #ads_wrapper, .results--ads')) return;
            pushResult(htmlAnchor);
        });
    }

    return results;
}

function braveSerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const snippetSelectors = ['.generic-snippet .content', '.result-content'];
    const results: BaseResult[] = [];
    const seen = new Set<string>();

    document.querySelectorAll('div.snippet[data-type="web"]').forEach(result => {
        const anchor = result.querySelector<HTMLAnchorElement>('a[href]');
        const title = collapse(anchor?.textContent);
        const url = anchor?.href ?? '';
        if (!title || !url) return;
        if (seen.has(url)) return;
        seen.add(url);

        let snippet: string | undefined;
        for (const selector of snippetSelectors) {
            const text = collapse(result.querySelector(selector)?.textContent);
            if (text) {
                snippet = text.length > 280 ? `${text.slice(0, 277)}…` : text;
                break;
            }
        }

        results.push({
            title,
            url,
            snippet: snippet || undefined,
        });
    });

    return results;
}

function bingSerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const results: BaseResult[] = [];
    const seen = new Set<string>();
    const snippetSelectors = ['.b_caption p', '.b_snippet', '.b_lineclamp2', '.b_paractl'];

    document.querySelectorAll('li.b_algo').forEach(result => {
        const anchor = result.querySelector<HTMLAnchorElement>('h2 > a, a[data-bm]');
        const title = collapse(anchor?.textContent);
        const url = anchor?.href ?? '';
        if (!title || !url) return;
        if (seen.has(url)) return;
        seen.add(url);

        let snippet: string | undefined;
        for (const selector of snippetSelectors) {
            const text = collapse(result.querySelector(selector)?.textContent);
            if (text) {
                snippet = text.length > 280 ? `${text.slice(0, 277)}…` : text;
                break;
            }
        }

        results.push({
            title,
            url,
            snippet: snippet || undefined,
        });
    });

    return results;
}

/** 360 Search (so.com): organic results only (li.res-list); its own onebox cards (h3.g-title) are skipped. */
function so360SerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const results: BaseResult[] = [];
    const seen = new Set<string>();

    document.querySelectorAll('li.res-list').forEach(result => {
        const anchor = result.querySelector<HTMLAnchorElement>('h3.res-title a');
        const title = collapse(anchor?.textContent);
        // href is an opaque so.com/link redirect; data-mdurl carries the target.
        const url = anchor?.getAttribute('data-mdurl') || anchor?.href || '';
        if (!title || !url) return;
        if (seen.has(url)) return;
        seen.add(url);

        let text = '';
        for (const selector of ['[data-result-summary]', '.res-desc', '.res-rich']) {
            text = collapse(result.querySelector(selector)?.textContent);
            if (text) break;
        }
        results.push({
            title,
            url,
            snippet: text ? (text.length > 280 ? `${text.slice(0, 277)}…` : text) : undefined,
        });
    });

    return results;
}

function xiaohongshuSerpExtractor(): BaseResult[] {
    function collapse(value?: string | null): string {
        return (value ?? '').replace(/\s+/g, ' ').trim();
    }

    const results: BaseResult[] = [];
    const seen = new Set<string>();

    // Xiaohongshu search results - note cards
    // Try multiple selectors for different page layouts
    const noteSelectors = [
        'section.note-item',
        '[data-v-a264b01a].note-item',
        '.feeds-container .note-item',
        'a.cover[href*="/explore/"]',
        'a.cover[href*="/search_result/"]',
    ];

    for (const selector of noteSelectors) {
        if (results.length > 0) break;

        document.querySelectorAll(selector).forEach(item => {
            // Find the link - it might be the item itself or a child
            let anchor: HTMLAnchorElement | null = null;
            if (item.tagName === 'A') {
                anchor = item as HTMLAnchorElement;
            } else {
                anchor = item.querySelector<HTMLAnchorElement>('a.cover, a[href*="/explore/"], a[href*="/search_result/"]');
            }

            if (!anchor) return;

            const url = anchor.href;
            if (!url || seen.has(url)) return;

            // Get title from various possible elements
            const titleEl = item.querySelector('.title, .note-title, span.title, .footer .title');
            let title = collapse(titleEl?.textContent);

            // Fallback: try to get title from image alt or other attributes
            if (!title) {
                const img = item.querySelector('img');
                title = collapse(img?.alt);
            }

            // Skip if no meaningful title
            if (!title) {
                title = 'Xiaohongshu Note';
            }

            seen.add(url);

            // Get snippet/description if available
            const descEl = item.querySelector('.desc, .note-desc, .content');
            const snippet = collapse(descEl?.textContent);

            // Get author info if available
            const authorEl = item.querySelector('.author-wrapper .name, .nickname, .author');
            const author = collapse(authorEl?.textContent);

            results.push({
                title: author ? `${title} - ${author}` : title,
                url,
                snippet: snippet || undefined,
            });
        });
    }

    // Fallback: try to find any links that look like note URLs
    if (results.length === 0) {
        document.querySelectorAll('a[href*="/explore/"], a[href*="/discovery/item/"]').forEach(anchor => {
            const a = anchor as HTMLAnchorElement;
            const url = a.href;
            if (!url || seen.has(url)) return;
            if (url.includes('/search_result')) return; // Skip search result page links

            seen.add(url);

            // Try to find title in parent container
            const container = a.closest('.note-item, section, article') || a.parentElement;
            const titleEl = container?.querySelector('.title, span, h3');
            const title = collapse(titleEl?.textContent) || 'Xiaohongshu Note';

            results.push({
                title,
                url,
                snippet: undefined,
            });
        });
    }

    return results;
}

const sanitizeSerpResults = (rawResults: BaseResult[]): BaseResult[] => {
    const sanitized: BaseResult[] = [];
    const seen = new Set<string>();
    for (const result of rawResults) {
        const decodedUrl = decodeBingRedirect(decodeDuckDuckGoRedirect(result.url));
        if (!decodedUrl) continue;
        if (!/^https?:/i.test(decodedUrl)) continue;
        let normalizedUrl = decodedUrl;
        try {
            normalizedUrl = new URL(decodedUrl).toString();
        } catch {
            continue;
        }
        if (seen.has(normalizedUrl)) continue;
        seen.add(normalizedUrl);
        sanitized.push({
            ...result,
            url: normalizedUrl,
        });
    }
    return sanitized;
};

const GOOGLE_SERP_EXTRACTOR_SOURCE = googleSerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');
const BING_SERP_EXTRACTOR_SOURCE = bingSerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');
const BRAVE_SERP_EXTRACTOR_SOURCE = braveSerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');
const DUCK_SERP_EXTRACTOR_SOURCE = duckDuckGoSerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');
const SO360_SERP_EXTRACTOR_SOURCE = so360SerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');
const XIAOHONGSHU_SERP_EXTRACTOR_SOURCE = xiaohongshuSerpExtractor.toString().replace(/__name\d*\([^)]*\);?/g, '');

/**
 * Extract search results using Electron's executeJavaScript
 */
const extractSerpResults = async (wc: WebContents, extractorSource: string): Promise<BaseResult[]> => {
    const rawResults = await wc.executeJavaScript(`
        (function() {
            const factory = new Function('return (' + ${JSON.stringify(extractorSource)} + ');');
            const extractor = factory();
            if (typeof extractor !== 'function') {
                return [];
            }
            return extractor();
        })()
    `);
    return sanitizeSerpResults(rawResults);
};

const isGoogleGotoUrl = (url: string): boolean => {
    try {
        const parsed = new URL(url);
        return /(^|\.)google\.[a-z.]+$/i.test(parsed.hostname) && parsed.pathname === '/goto';
    } catch {
        return false;
    }
};

/** Where a redirect link points, without following it; null if it does not redirect in time. */
const redirectTarget = (url: string, ses: Session, timeoutMs = 5000): Promise<string | null> =>
    new Promise(resolve => {
        let settled = false;
        const finish = (target: string | null) => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            try {
                req.abort();
            } catch {
                // already finished
            }
            resolve(target);
        };
        const req = net.request({ url, session: ses, redirect: 'manual' });
        const timer = setTimeout(() => finish(null), timeoutMs);
        req.on('redirect', (_status, _method, redirectUrl) => finish(redirectUrl));
        req.on('response', () => finish(null));
        req.on('error', () => finish(null));
        req.end();
    });

/**
 * Google result links are now opaque `/goto?url=<token>` redirects; the page
 * carries no readable target. Ask Google where each one points (one request
 * each, in parallel, not followed) and drop the ones that do not resolve —
 * a result the agent cannot open is worse than none.
 */
const resolveGoogleRedirects = async (results: BaseResult[], ses: Session): Promise<BaseResult[]> => {
    if (!results.some(r => isGoogleGotoUrl(r.url))) return results;
    const resolved = await Promise.all(
        results.map(async r => {
            if (!isGoogleGotoUrl(r.url)) return r;
            const target = await redirectTarget(r.url, ses);
            return target && /^https?:/i.test(target) && !isGoogleGotoUrl(target) ? { ...r, url: target } : null;
        })
    );
    const kept = resolved.filter((r): r is BaseResult => r !== null);
    console.log(`[WebSearch] Resolved ${kept.length}/${resolved.length} Google result links`);
    return sanitizeSerpResults(kept);
};

const filterSerpResults = (candidates: BaseResult[], allowed: Set<string>, blocked: Set<string>): BaseResult[] => {
    const seen = new Set<string>();
    const results: BaseResult[] = [];
    for (const candidate of candidates) {
        if (!candidate.url || !candidate.title) continue;
        if (seen.has(candidate.url)) continue;
        seen.add(candidate.url);
        const domain = normalizeDomain(candidate.url);
        if (!domain) continue;
        if (domainMatches(domain, blocked)) continue;
        if (allowed.size > 0 && !domainMatches(domain, allowed)) continue;
        results.push({
            title: candidate.title,
            url: candidate.url,
            snippet: candidate.snippet ? collapseWhitespace(candidate.snippet) : undefined,
        });
    }
    return results;
};

/** A visited page's markdown -> the result the model sees (truncated, summarized). */
const enrichFromMarkdown = (result: BaseResult, query: string, markdown: string, pageTitle?: string): EnrichedResult => {
    // If the page is just an anti-bot / "upgrade your browser" / captcha interstitial, don't
    // store that junk as the content. Keep the title + URL + the (real) SERP-provided
    // snippet so the citation still points somewhere useful instead of showing the error.
    if (looksLikeBlockedContent(markdown)) {
        return {
            title: pageTitle?.trim() || result.title,
            url: result.url,
            snippet: result.snippet,
            fetchedAt: new Date().toISOString(),
            error: 'Blocked/compatibility interstitial — no article content extracted',
        };
    }

    const truncated = markdown.length > MAX_MARKDOWN_CHARS;
    const limitedMarkdown = truncated ? `${markdown.slice(0, MAX_MARKDOWN_CHARS)}\n…` : markdown;
    const summaryInput =
        limitedMarkdown.length > MAX_MARKDOWN_CHARS_FOR_MODEL ? `${limitedMarkdown.slice(0, MAX_MARKDOWN_CHARS_FOR_MODEL)}\n…` : limitedMarkdown;
    const snippet = buildSnippet(result.snippet, summaryInput);

    return {
        title: pageTitle?.trim() || result.title,
        url: result.url,
        markdown: limitedMarkdown,
        summary: buildExcerpt(limitedMarkdown, query) ?? buildSummary(summaryInput),
        snippet,
        fetchedAt: new Date().toISOString(),
        truncated,
        wordCount: limitedMarkdown ? limitedMarkdown.split(/\s+/).filter(Boolean).length : undefined,
    };
};

// ---------------------------------------------------------------------------
// HTTP search (headless server, including the native desktop app's sidecar).
// There is no BrowserWindow there, so the SERP comes from search pages that
// render without JavaScript (DuckDuckGo's HTML endpoint, then Bing), parsed
// with domino — the DOM turndown already ships with — by the same extractors
// the Electron path runs in the page. Result pages are fetched like headless
// WebFetch (plain HTTP plus the tool cookie jar).
// ---------------------------------------------------------------------------

/** WebSearch has no browser engine in this process: search over plain HTTP. */
const searchesOverHttp = (): boolean => process.env.ALMA_HEADLESS === '1';

type DominoModule = { createWindow(html: string, address?: string): { document: Document } };
let domino: DominoModule | null = null;
const parseHtml = (html: string, url: string): Document => {
    domino ??= _require('@mixmark-io/domino') as DominoModule; // turndown's own DOM, shipped with it
    return domino.createWindow(html, url).document;
};

/**
 * domino's querySelectorAll can answer a live array-like with no forEach (its
 * class-selector fast path), and the extractors call .forEach on it. Its
 * prototypes are frozen, so hand the extractors a view whose
 * querySelectorAll returns a real array.
 */
const withArrayQueries = (doc: Document): Document =>
    new Proxy(doc, {
        get(target, prop) {
            if (prop === 'querySelectorAll') return (selector: string) => Array.from(target.querySelectorAll(selector));
            const value = Reflect.get(target, prop, target);
            return typeof value === 'function' ? value.bind(target) : value;
        },
    });

/** Run an in-page extractor (serialized source) against a parsed document. */
const runExtractorOn = (doc: Document, extractorSource: string): BaseResult[] => {
    const extractor = new Function('document', `return (${extractorSource})();`) as (d: Document) => unknown;
    const raw = extractor(withArrayQueries(doc));
    return Array.isArray(raw) ? (raw as BaseResult[]) : [];
};

const CJK_RE = /[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uac00-\ud7af]/;

type HttpSerpEngine = { name: string; host: string; url: (q: string) => string; extractor: string; cjkOnly?: boolean };

const HTTP_SERP_ENGINES: ReadonlyArray<HttpSerpEngine> = [
    {
        name: 'DuckDuckGo',
        host: 'duckduckgo.com',
        url: q => `https://html.duckduckgo.com/html/?q=${encodeURIComponent(q)}`,
        extractor: DUCK_SERP_EXTRACTOR_SOURCE,
    },
    // Reachable where DuckDuckGo is not (mainland China), and good at Chinese queries.
    { name: '360 Search', host: 'so.com', url: q => `https://www.so.com/s?q=${encodeURIComponent(q)}`, extractor: SO360_SERP_EXTRACTOR_SOURCE, cjkOnly: true },
    { name: 'Bing', host: 'bing.com', url: q => `https://www.bing.com/search?q=${encodeURIComponent(q)}`, extractor: BING_SERP_EXTRACTOR_SOURCE },
];

const QUERY_STOPWORDS = new Set(
    'a an and are as at be by did do does for from how in is it of on or the to was were what when where which who whom why will with'.split(' ')
);

/** Terms a relevant result should share with the query: latin/digit words, and CJK character bigrams. */
const queryTerms = (query: string): string[] => {
    const terms = new Set<string>();
    const lower = query.toLowerCase();
    for (const word of lower.match(/[a-z0-9][a-z0-9.+#-]*/g) ?? []) {
        if (word.length >= 2 && !QUERY_STOPWORDS.has(word)) terms.add(word);
    }
    for (const run of lower.match(new RegExp(`${CJK_RE.source}+`, 'g')) ?? []) {
        if (run.length === 1) terms.add(run);
        for (let i = 0; i + 1 < run.length; i++) terms.add(run.slice(i, i + 2));
    }
    return [...terms];
};

const EXCERPT_MAX_CHARS = 1_200;
const EXCERPT_MIN_PASSAGE_CHARS = 30;

/**
 * The page's passages that share the most terms with the query, in page order,
 * up to EXCERPT_MAX_CHARS. The opening sentences (buildSummary) are usually a
 * site's menu or a preamble; what answers the question sits further down, and
 * the model never saw it unless it fetched the page again (Discord: jym).
 */
const buildExcerpt = (markdown: string, query: string): string | undefined => {
    const terms = queryTerms(query);
    if (terms.length === 0) return undefined;
    const scored = markdown
        .split(/\n+/)
        .map(line => collapseWhitespace(line.replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')))
        .map((text, index) => {
            const lower = text.toLowerCase();
            return { text, index, score: terms.filter(t => lower.includes(t)).length };
        })
        .filter(p => p.score > 0 && p.text.length >= EXCERPT_MIN_PASSAGE_CHARS)
        .sort((a, b) => b.score - a.score || a.index - b.index);
    const picked: Array<{ text: string; index: number }> = [];
    let used = 0;
    for (const p of scored) {
        const room = EXCERPT_MAX_CHARS - used;
        if (room < 80) break;
        const text = p.text.length > room ? `${p.text.slice(0, room - 1)}…` : p.text;
        picked.push({ text, index: p.index });
        used += text.length + 1;
    }
    if (picked.length === 0) return undefined;
    return picked
        .sort((a, b) => a.index - b.index)
        .map(p => p.text)
        .join('\n');
};

/**
 * Whether a result page reads as an answer to the query. Bing, fetched without a
 * browser, answers a scraper with a page of unrelated results (a solitaire site,
 * whatever is trending) instead of an error; handing those to the model sends it
 * off browsing betting sites and writing scrapers. A result page where hardly any
 * result shares a term with the query is treated as a failed engine.
 */
const serpLooksRelevant = (query: string, results: BaseResult[]): boolean => {
    const terms = queryTerms(query);
    if (terms.length === 0 || results.length === 0) return true;
    const matching = results.filter(r => {
        const text = `${r.title} ${r.snippet ?? ''}`.toLowerCase();
        return terms.some(t => text.includes(t));
    }).length;
    return matching > 0 && matching * 3 >= results.length;
};

const httpGet = async (url: string, timeoutMs: number, abortSignal?: AbortSignal): Promise<{ html: string; contentType: string; finalUrl: string }> => {
    const timeout = AbortSignal.timeout(timeoutMs);
    const cookie = toolCookieJar.headerFor(url);
    const response = await webToolFetch(url, {
        headers: {
            'User-Agent': USER_AGENT,
            Accept: 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
            'Accept-Language': 'en-US,en;q=0.9',
            ...(cookie ? { Cookie: cookie } : {}),
        },
        redirect: 'follow',
        signal: abortSignal ? AbortSignal.any([abortSignal, timeout]) : timeout,
    });
    if (!response.ok) {
        throw new Error(`HTTP ${response.status} ${response.statusText}`.trim());
    }
    const buffer = await response.arrayBuffer();
    const limited = buffer.byteLength > 2_000_000 ? buffer.slice(0, 2_000_000) : buffer;
    return { html: new TextDecoder('utf8').decode(limited), contentType: response.headers.get('content-type') ?? '', finalUrl: response.url || url };
};

// Google for the native desktop app's headless server: Google answers plain
// HTTP with a page that needs JavaScript, so the app reads the result page in
// a hidden web view of its own (the "scrape" host op, desktop-native
// br_iab_scrape.go), as Electron does in its off-screen window. Mirrored by
// server-go native_websearch_google.go.
// A captcha (/sorry), or the EU's consent page: neither has results, and waiting would only end in the timeout.
const GOOGLE_BLOCKED_JS = `location.hostname.indexOf('consent.') === 0 || location.pathname.indexOf('/sorry') === 0 || !!document.querySelector('form#captcha-form, iframe[src*="recaptcha"]')`;
const GOOGLE_SCRAPE_TIMEOUT_MS = 20_000;

const googleScrapeRequest = (query: string) => ({
    url: buildGoogleSearchUrl(query),
    // The whole page is parsed: the results arrive in its HTML, and the first one can be in the DOM before the rest.
    ready: `document.readyState !== 'loading' && !!document.querySelector(${JSON.stringify(GOOGLE_RESULT_WAIT_SELECTOR)})`,
    blocked: GOOGLE_BLOCKED_JS,
    extract: `(${GOOGLE_SERP_EXTRACTOR_SOURCE})()`,
    timeoutMs: GOOGLE_SCRAPE_TIMEOUT_MS,
});

const isGoogleHost = (url: string): boolean => {
    try {
        const host = new URL(url).hostname.toLowerCase();
        return host.includes('google.com') || host.includes('google.co.') || host.includes('gstatic.com');
    } catch {
        return true;
    }
};

/** Where a Google /goto link points: Google answers a request from its own pages (a Referer) with a redirect. */
const googleRedirectTargetHttp = async (url: string, abortSignal?: AbortSignal): Promise<string | null> => {
    const timeout = AbortSignal.timeout(5000);
    try {
        const response = await webToolFetch(url, {
            headers: { 'User-Agent': USER_AGENT, Referer: 'https://www.google.com/' },
            redirect: 'manual',
            signal: abortSignal ? AbortSignal.any([abortSignal, timeout]) : timeout,
        });
        await response.body?.cancel().catch(() => undefined);
        if (response.status < 300 || response.status >= 400) return null;
        const location = response.headers.get('location');
        return location ? new URL(location, url).toString() : null;
    } catch {
        return null;
    }
};

type GoogleHost = { isConnected(): boolean; request(op: string, body: unknown): Promise<{ status: number; body: unknown }> };

/** Google's results through the app's web view; [] when there are none to give (the caller then searches over HTTP). */
const collectGoogleViaNativeHost = async (
    query: string,
    host: GoogleHost,
    abortSignal?: AbortSignal,
    resolveRedirect: (url: string, abortSignal?: AbortSignal) => Promise<string | null> = googleRedirectTargetHttp
): Promise<BaseResult[]> => {
    if (!host.isConnected()) return [];
    const { status, body } = await host.request('scrape', googleScrapeRequest(query));
    const reply = (body && typeof body === 'object' ? body : {}) as { success?: unknown; value?: unknown; error?: unknown };
    if (status !== 200 || reply.success !== true || !Array.isArray(reply.value)) {
        console.warn(`[WebSearch] Google (app web view) gave no results (${status}): ${typeof reply.error === 'string' ? reply.error : ''}`);
        return [];
    }
    const raw = (reply.value as unknown[]).flatMap(item => {
        const o = (item && typeof item === 'object' ? item : {}) as Record<string, unknown>;
        if (typeof o.title !== 'string' || typeof o.url !== 'string') return [];
        return [{ title: o.title, url: o.url, ...(typeof o.snippet === 'string' && o.snippet ? { snippet: o.snippet } : {}) }];
    });
    // Google lets a few /goto links resolve in a row and answers the rest with a
    // "Verifying your request" page; such a result keeps its /goto link (a click
    // in a browser still gets there) for its title and snippet.
    let unresolved = 0;
    const resolved = await Promise.all(
        sanitizeSerpResults(raw).map(async r => {
            if (!isGoogleGotoUrl(r.url)) return r;
            const target = await resolveRedirect(r.url, abortSignal);
            if (target && /^https?:/i.test(target) && !isGoogleGotoUrl(target)) return { ...r, url: target };
            unresolved++;
            return r;
        })
    );
    const results = sanitizeSerpResults(resolved).filter(r => isGoogleGotoUrl(r.url) || !isGoogleHost(r.url));
    console.log(`[WebSearch] Google (app web view) returned ${results.length} results (${unresolved} links left as Google's)`);
    if (results.length > 0 && !serpLooksRelevant(query, results)) {
        console.warn('[WebSearch] Google (app web view) results look unrelated; searching over HTTP');
        return [];
    }
    return results;
};

/** The first engine that returns organic results wins; errors only surface when every engine failed. */
const collectSerpResultsHttp = async (query: string, abortSignal?: AbortSignal): Promise<BaseResult[]> => {
    const errors: string[] = [];
    const cjk = CJK_RE.test(query);
    for (const engine of HTTP_SERP_ENGINES) {
        if (abortSignal?.aborted) break;
        if (engine.cjkOnly && !cjk) continue;
        const url = engine.url(query);
        try {
            const { html, finalUrl } = await httpGet(url, MAX_VISIT_TIMEOUT_MS, abortSignal);
            const results = sanitizeSerpResults(runExtractorOn(parseHtml(html, finalUrl), engine.extractor)).filter(r => {
                // Ads and unresolved tracking links point back at the engine itself.
                try {
                    return !new URL(r.url).hostname.toLowerCase().endsWith(engine.host);
                } catch {
                    return false;
                }
            });
            console.log(`[WebSearch] ${engine.name} (HTTP) returned ${results.length} results`);
            if (results.length > 0 && !serpLooksRelevant(query, results)) {
                console.warn(`[WebSearch] ${engine.name} (HTTP) results are unrelated to the query; trying the next engine`);
                errors.push(`${engine.name}: results unrelated to the query (a bot-check page)`);
                continue;
            }
            if (results.length > 0) return results;
            errors.push(`${engine.name}: no results`);
        } catch (error) {
            if (abortSignal?.aborted) throw error;
            const message = error instanceof Error ? error.message : String(error);
            console.warn(`[WebSearch] ${engine.name} (HTTP) failed: ${message}`);
            errors.push(`${engine.name}: ${message}`);
        }
    }
    if (errors.length > 0 && errors.every(e => !e.endsWith('no results'))) {
        throw new Error(`Web search failed (${errors.join('; ')}).`);
    }
    return [];
};

const visitAndExtractHttp = async (result: BaseResult, query: string, abortSignal?: AbortSignal): Promise<EnrichedResult> => {
    try {
        const { html, contentType, finalUrl } = await httpGet(result.url, MAX_VISIT_TIMEOUT_MS, abortSignal);
        if (contentType && !contentType.toLowerCase().includes('html')) {
            return enrichFromMarkdown(result, query, html.trim());
        }
        const doc = parseHtml(html, finalUrl);
        for (const selector of [...SELECTORS_TO_REMOVE, 'nav,header,footer,aside,form']) {
            Array.from(doc.querySelectorAll(selector)).forEach(el => el.remove());
        }
        const main = doc.querySelector('article, main, [role="main"]');
        const root = main && (main.textContent ?? '').trim().length > 200 ? main : doc.body;
        return enrichFromMarkdown(result, query, htmlToMarkdown(root?.innerHTML ?? ''), doc.title);
    } catch (error) {
        return {
            ...result,
            error: error instanceof Error ? error.message : 'Failed to load page',
        };
    }
};

/**
 * Visit a URL and extract content using Electron BrowserWindow
 * Uses hidden window since no user interaction is needed
 */
const visitAndExtract = async (result: BaseResult, query: string): Promise<EnrichedResult> => {
    const window = await createSearchWindow(false); // Hidden window for content extraction

    try {
        // Load the URL with timeout
        const loadPromise = window.loadURL(result.url);
        // Suppress unhandled rejection if timeout wins the race and window is destroyed
        loadPromise.catch(() => {});
        const timeoutPromise = new Promise<void>((_, reject) => {
            setTimeout(() => reject(new Error('Load timeout')), MAX_VISIT_TIMEOUT_MS);
        });

        try {
            await Promise.race([loadPromise, timeoutPromise]);
        } catch (error) {
            return {
                ...result,
                error: error instanceof Error ? error.message : 'Failed to load page',
            };
        }

        // Wait a bit for dynamic content
        await new Promise(resolve => setTimeout(resolve, 1000));

        // Remove unwanted elements
        await window.webContents.executeJavaScript(`
            (function() {
                const selectors = ${JSON.stringify(SELECTORS_TO_REMOVE)};
                selectors.forEach(selector => {
                    document.querySelectorAll(selector).forEach(el => el.remove());
                });
            })()
        `);

        // Inject Readability and extract article
        await window.webContents.executeJavaScript(getReadabilityBundle());

        const article = await window.webContents.executeJavaScript(`
            (function() {
                const Readability = window.Readability;
                if (typeof Readability !== 'function') return null;
                const reader = new Readability(document);
                const parsed = reader.parse();
                if (!parsed) return null;
                return {
                    title: parsed.title,
                    content: parsed.content,
                    textContent: parsed.textContent,
                };
            })()
        `);

        const htmlContent = article?.content ?? (await window.webContents.executeJavaScript('document.body.innerHTML'));
        return enrichFromMarkdown(result, query, htmlToMarkdown(htmlContent), article?.title);
    } catch (error) {
        return {
            ...result,
            error: error instanceof Error ? error.message : 'Failed to load page',
        };
    } finally {
        window.destroy();
    }
};

/**
 * Simulate page scrolling to trigger lazy-loaded content (like deepchat does)
 */
const simulatePageScrolling = async (wc: WebContents): Promise<void> => {
    try {
        const viewportHeight = await wc.executeJavaScript('window.innerHeight');
        const scrollIterations = 3;
        const scrollDistance = viewportHeight * 0.8;

        for (let i = 0; i < scrollIterations; i++) {
            await wc.executeJavaScript(`
                new Promise((resolve) => {
                    const currentScroll = window.scrollY || document.documentElement.scrollTop;
                    const targetScroll = currentScroll + ${scrollDistance};
                    window.scrollTo({
                        top: targetScroll,
                        behavior: 'smooth'
                    });
                    setTimeout(resolve, 300);
                })
            `);

            // Wait for lazy-loaded content
            await new Promise(resolve => setTimeout(resolve, 500));
        }

        // Final wait for page to settle
        await new Promise(resolve => setTimeout(resolve, 500));
    } catch (error) {
        console.log('[WebSearch] Scroll simulation failed, continuing anyway');
    }
};

/**
 * Detect if the page shows a CAPTCHA or verification challenge
 */
const detectCaptcha = async (wc: WebContents): Promise<boolean> => {
    try {
        return await wc.executeJavaScript(`
            (function() {
                // Google reCAPTCHA indicators
                if (document.querySelector('iframe[src*="recaptcha"]')) return true;
                if (document.querySelector('iframe[src*="google.com/recaptcha"]')) return true;
                if (document.querySelector('.g-recaptcha')) return true;
                if (document.querySelector('#recaptcha')) return true;

                // Google verification page indicators
                if (document.title.includes('unusual traffic')) return true;
                if (document.body?.innerText?.includes('unusual traffic from your computer')) return true;
                if (document.body?.innerText?.includes('我们的系统检测到您的计算机网络中存在异常流量')) return true;
                if (document.body?.innerText?.includes('automated queries')) return true;

                // Generic CAPTCHA indicators
                if (document.querySelector('[id*="captcha"]')) return true;
                if (document.querySelector('[class*="captcha"]')) return true;
                if (document.querySelector('img[alt*="CAPTCHA"]')) return true;

                // Cloudflare challenge
                if (document.querySelector('#challenge-form')) return true;
                if (document.title.includes('Just a moment')) return true;

                return false;
            })()
        `);
    } catch {
        return false;
    }
};

/**
 * Put a search window where the user can actually solve the puzzle.
 *
 * This used to copy the bounds of "some other window":
 *
 *     const mainWindow = BrowserWindow.getAllWindows().find(w => w !== window);
 *
 * Search windows live at x: -99999 so they never disturb anyone, and three
 * concurrent searches means three of them. So the first "other window" this
 * found was usually another offscreen search window, and the CAPTCHA inherited
 * coordinates far off the display — reported as three popups whose only visible
 * part was a sliver of white at the screen edge, each needing to be dragged
 * into view and sometimes resized before the puzzle could even be seen.
 *
 * Nothing is copied now. The window is placed in the work area of the display
 * the user is actually looking at, at a size a reCAPTCHA image challenge fits
 * in, and it can be moved and resized. Focus is taken deliberately here — a
 * CAPTCHA cannot be solved by anyone else, and this is the one moment the
 * window is meant to be in the way.
 */
function revealForCaptcha(window: BrowserWindow): void {
    try {
        const cursor = screen.getCursorScreenPoint();
        const { workArea } = screen.getDisplayNearestPoint(cursor);

        // Tall enough for the image grid plus Google's explanatory text, and
        // never larger than the screen it has to fit on.
        const width = Math.min(620, Math.max(420, workArea.width - 120));
        const height = Math.min(780, Math.max(520, workArea.height - 120));

        window.setResizable(true);
        window.setMinimumSize(400, 480);
        window.setBounds({
            x: Math.round(workArea.x + (workArea.width - width) / 2),
            y: Math.round(workArea.y + (workArea.height - height) / 2),
            width,
            height,
        });
    } catch (err) {
        // Never let placement stop the user from getting a window at all.
        console.warn('[WebSearch] could not place the CAPTCHA window, centering instead:', err);
        try {
            window.center();
        } catch {
            /* nothing left to try */
        }
    }
    window.show();
    window.moveTop();
    window.focus();
}

/**
 * Wait for a selector to appear in the page
 * If CAPTCHA is detected, brings window to front and waits indefinitely until user solves it.
 * `onCaptcha` fires once on first detection so callers can extend their own deadlines
 * (the tool-level hard timeout would otherwise kill the window mid-solve).
 */
const waitForSelector = (
    window: BrowserWindow,
    selector: string,
    timeout: number = MAX_SERP_SELECTOR_TIMEOUT_MS,
    onCaptcha?: () => void
): Promise<{ found: boolean; captchaDetected: boolean }> => {
    return new Promise(resolve => {
        let captchaDetected = false;
        const finish = (found: boolean) => resolve({ found, captchaDetected });

        let timeoutId: NodeJS.Timeout | null = setTimeout(() => {
            console.log(`[WebSearch] Timeout waiting for selector: ${selector}`);
            finish(false);
        }, timeout);

        const checkInterval = setInterval(async () => {
            // Check if window is destroyed before accessing it
            if (window.isDestroyed()) {
                clearInterval(checkInterval);
                if (timeoutId) clearTimeout(timeoutId);
                finish(false);
                return;
            }

            try {
                // Check if results are found
                const found = await window.webContents.executeJavaScript(`!!document.querySelector('${selector}')`);
                if (found) {
                    clearInterval(checkInterval);
                    if (timeoutId) clearTimeout(timeoutId);
                    console.log(`[WebSearch] Found selector: ${selector}`);
                    finish(true);
                    return;
                }

                // Check for CAPTCHA - if found, bring window to front and disable timeout
                if (!captchaDetected && !window.isDestroyed()) {
                    const hasCaptcha = await detectCaptcha(window.webContents);
                    if (hasCaptcha && !window.isDestroyed()) {
                        captchaDetected = true;
                        if (timeoutId) {
                            clearTimeout(timeoutId);
                            timeoutId = null;
                        }
                        try {
                            onCaptcha?.();
                        } catch {
                            // never let a callback break the poll loop
                        }
                        console.log('[WebSearch] CAPTCHA detected, bringing window to front...');
                        // Make window visible, interactive, and move to visible area for user to solve CAPTCHA
                        window.setOpacity(1);
                        window.setIgnoreMouseEvents(false);
                        revealForCaptcha(window);
                    }
                }
            } catch {
                // Window might be destroyed, stop checking
                clearInterval(checkInterval);
                if (timeoutId) clearTimeout(timeoutId);
                finish(false);
            }
        }, 1000); // Check every second

        // Handle window close event
        window.once('closed', () => {
            clearInterval(checkInterval);
            if (timeoutId) clearTimeout(timeoutId);
            finish(false);
        });
    });
};

/**
 * Simulate typing in Google search box and clicking search
 * This avoids 403 errors from direct URL access
 */
const simulateGoogleSearch = async (window: BrowserWindow, query: string): Promise<boolean> => {
    try {
        // Wait for the search input to be ready
        const inputReady = await window.webContents.executeJavaScript(`
            new Promise((resolve) => {
                const checkInput = () => {
                    const input = document.querySelector('textarea[name="q"], input[name="q"]');
                    if (input) {
                        resolve(true);
                    } else {
                        setTimeout(checkInput, 100);
                    }
                };
                checkInput();
                // Timeout after 5 seconds
                setTimeout(() => resolve(false), 5000);
            })
        `);

        if (!inputReady) {
            console.log('[WebSearch] Search input not found');
            return false;
        }

        // Type the query into the search box and submit
        const searchSuccess = await window.webContents.executeJavaScript(`
            new Promise((resolve) => {
                const input = document.querySelector('textarea[name="q"], input[name="q"]');
                if (!input) {
                    resolve(false);
                    return;
                }

                // Focus and set value
                input.focus();
                input.value = ${JSON.stringify(query)};

                // Trigger input event to simulate typing
                input.dispatchEvent(new Event('input', { bubbles: true }));

                // Small delay then submit
                setTimeout(() => {
                    // Try to find and click the search button, or submit the form
                    const form = input.closest('form');
                    if (form) {
                        form.submit();
                        resolve(true);
                    } else {
                        // Fallback: press Enter
                        input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true }));
                        resolve(true);
                    }
                }, 300);
            })
        `);

        return searchSuccess;
    } catch (error) {
        console.error('[WebSearch] Failed to simulate search:', error);
        return false;
    }
};

/**
 * Collect search results from a search engine using Electron BrowserWindow
 * For Google: simulate typing in search box to avoid 403
 */
const collectSerpResults = async (
    url: string,
    extractorSource: string,
    waitSelector?: string,
    abortSignal?: AbortSignal,
    onCaptcha?: () => void
): Promise<BaseResult[]> => {
    const searchWindow = await createSearchWindow(true); // Visible window for search (may need CAPTCHA solving)

    // If already aborted before we even start, clean up and bail out
    if (abortSignal?.aborted) {
        if (!searchWindow.isDestroyed()) searchWindow.destroy();
        return [];
    }

    // Listen for abort to immediately destroy the window and unblock pending awaits
    const onAbort = () => {
        console.log('[WebSearch] Aborted — destroying search window');
        if (!searchWindow.isDestroyed()) searchWindow.destroy();
    };
    abortSignal?.addEventListener('abort', onAbort, { once: true });

    // Use deepchat's timeout pattern: setTimeout + stop() instead of Promise.race
    const loadTimeout = setTimeout(() => {
        if (!searchWindow.isDestroyed()) {
            searchWindow.webContents.stop();
        }
    }, MAX_SERP_TIMEOUT_MS);

    try {
        // For Google: load homepage and simulate search to avoid 403
        if (url.includes('google.com/search')) {
            console.log('[WebSearch] Loading Google homepage...');
            try {
                await searchWindow.loadURL('https://www.google.com/');
                console.log('[WebSearch] Google homepage loaded');

                // Wait for page to be ready
                await new Promise(resolve => setTimeout(resolve, 1000));

                // Extract query from URL
                const urlObj = new URL(url);
                const query = urlObj.searchParams.get('q') || '';

                if (query) {
                    console.log(`[WebSearch] Simulating search for: ${query}`);
                    const success = await simulateGoogleSearch(searchWindow, query);

                    if (success) {
                        console.log('[WebSearch] Search submitted, waiting for results...');
                        // Wait for navigation to complete
                        await new Promise(resolve => setTimeout(resolve, 2000));
                    } else {
                        console.log('[WebSearch] Simulation failed, falling back to direct URL');
                        try {
                            await searchWindow.loadURL(url);
                        } catch (fallbackError) {
                            console.log('[WebSearch] Fallback direct loadURL failed:', fallbackError);
                        }
                    }
                }
            } catch (error) {
                console.log('[WebSearch] Failed to load Google homepage:', error);
                // Fallback to direct URL
                try {
                    await searchWindow.loadURL(url);
                } catch (fallbackError) {
                    console.log('[WebSearch] Fallback loadURL also failed:', fallbackError);
                }
            }
        } else {
            // Non-Google: load URL directly
            try {
                await searchWindow.loadURL(url);
                console.log('[WebSearch] URL loaded successfully');
            } catch (error) {
                console.error('[WebSearch] Failed to load URL:', error);
            }
        }

        clearTimeout(loadTimeout);

        // Wait for search results to appear (long timeout to allow CAPTCHA solving)
        const { captchaDetected } = await waitForSelector(searchWindow, waitSelector ?? 'h3', MAX_SERP_SELECTOR_TIMEOUT_MS, onCaptcha);

        // The window can die while we waited: the tool-level hard timeout (or a user
        // stop) aborts and destroys it, or the user closes a CAPTCHA window by hand.
        // Every step below touches searchWindow.webContents, which would then throw a
        // raw Electron "Object has been destroyed" — surface what actually happened
        // instead.
        if (abortSignal?.aborted || searchWindow.isDestroyed()) {
            throw new Error(
                captchaDetected
                    ? 'Search aborted: the engine showed a CAPTCHA that was not solved in time. Retry and solve the CAPTCHA in the popup window, or switch the search engine in Settings.'
                    : 'Search aborted: timed out before results loaded.'
            );
        }

        // Simulate scrolling to load lazy content (like deepchat)
        await simulatePageScrolling(searchWindow.webContents);

        // Debug: log page title and URL
        const pageTitle = await searchWindow.webContents.executeJavaScript('document.title');
        const pageUrl = searchWindow.webContents.getURL();
        console.log(`[WebSearch] Page loaded: "${pageTitle}" (${pageUrl})`);

        // Extract results
        const results = await resolveGoogleRedirects(await extractSerpResults(searchWindow.webContents, extractorSource), searchWindow.webContents.session);

        // If no results, log a snippet of the page content for debugging
        if (results.length === 0) {
            // A prose preview of the page cannot answer the question that
            // matters when a search comes back empty: did the results not
            // render, or did they render into markup we do not recognise?
            // Reported as "the selector must have changed" — the class was in
            // fact still there, so the guess cost a round trip. These counts
            // separate the two cases in one line of the user's log.
            const diag = await searchWindow.webContents.executeJavaScript(`(() => {
                const q = sel => { try { return document.querySelectorAll(sel).length; } catch { return -1; } };
                return {
                    search: q('#search'), rso: q('#rso'), mjjyud: q('#search .MjjYud'),
                    divg: q('div.g'), h3: q('h3'), anchors: q('#search a[href]'),
                    chars: (document.body?.innerText || '').length,
                    preview: (document.body?.innerText || '').slice(0, 160).replace(/\\s+/g, ' '),
                };
            })()`);
            console.log(
                `[WebSearch] No results. containers=${diag.search}/${diag.rso} mjjYud=${diag.mjjyud} div.g=${diag.divg} ` +
                    `h3=${diag.h3} links=${diag.anchors} bodyChars=${diag.chars}`
            );
            console.log(
                diag.h3 === 0 && diag.chars > 0
                    ? '[WebSearch] The page rendered but has no result headings — results never came in, not a selector change.'
                    : '[WebSearch] Result headings exist but nothing was extracted — the markup shape changed.'
            );
            console.log(`[WebSearch] Page preview: ${diag.preview}`);
        }

        return results;
    } finally {
        // Clean up
        clearTimeout(loadTimeout);
        abortSignal?.removeEventListener('abort', onAbort);
        if (!searchWindow.isDestroyed()) {
            searchWindow.destroy();
        }
    }
};

/** WebSearch through DeepSeek's Search API: its results come with a summary (and the page when asked), so nothing is visited. */
const searchWithDeepSeek = async (
    cfg: DeepSeekWebConfig,
    query: string,
    allowed: Set<string>,
    blocked: Set<string>,
    maxResults: number,
    includeMarkdown: boolean,
    abortSignal?: AbortSignal
): Promise<EnrichedResult[]> => {
    // One allowed domain goes into the query (the API reads site:); more are filtered from a longer list.
    const only = allowed.size === 1 ? [...allowed][0] : '';
    const q = only ? `site:${only} ${query}` : query;
    const count = allowed.size > 1 ? 50 : Math.min(50, Math.max(10, maxResults * 3));
    const found = await deepSeekSearch(cfg, q, count, includeMarkdown, abortSignal);
    const byUrl = new Map(found.map(r => [r.url, r]));
    const kept = filterSerpResults(found, allowed, blocked).slice(0, maxResults);
    console.log(`[WebSearch] DeepSeek returned ${found.length} results, ${kept.length} kept`);
    const fetchedAt = new Date().toISOString();
    return kept.map(r => {
        const ds = byUrl.get(r.url);
        if (includeMarkdown && ds?.content) {
            const enriched = enrichFromMarkdown(r, query, ds.content, ds.title);
            return { ...enriched, summary: ds.summary ?? enriched.summary };
        }
        return { title: r.title, url: r.url, snippet: r.snippet, summary: ds?.summary ?? r.snippet, fetchedAt };
    });
};

const performSearch = async (
    { query, allowed_domains, blocked_domains, max_results, include_markdown }: z.infer<typeof webSearchInputSchema>,
    abortSignal?: AbortSignal,
    onCaptcha?: () => void
): Promise<EnrichedResult[]> => {
    // Read-only: the SERP always loads in a hidden window. Only the Browser*
    // tools (pages the agent operates) go through the visible sidebar browser.
    const runSerp = (url: string, extractorSource: string, selector: string): Promise<BaseResult[]> =>
        collectSerpResults(url, extractorSource, selector, abortSignal, onCaptcha);

    const normalizedAllowed = new Set((allowed_domains ?? []).map(normalizeDomain).filter(Boolean));
    const normalizedBlocked = new Set([...DEFAULT_SKIPPED_DOMAINS, ...(blocked_domains ?? [])].map(normalizeDomain).filter(Boolean));
    const maxResults = max_results ?? 5;

    // Settings → Web Search → MCP server: the server's own search tool answers (Discord: xinmm).
    const mcpServer = mcpWebServer();
    if (mcpServer) {
        try {
            const found = await mcpWebSearch(mcpServer, query, maxResults, abortSignal);
            if (found) {
                const linked = found.filter(r => r.url);
                const byUrl = new Map(linked.map(r => [r.url, r]));
                let kept = found;
                if (linked.length > 0) {
                    kept = filterSerpResults(linked, normalizedAllowed, normalizedBlocked)
                        .slice(0, maxResults)
                        .map(r => byUrl.get(r.url) ?? r);
                    // The words written from the pages go along with them.
                    if (kept.length > 0) kept = [...kept, ...found.filter(r => !r.url)];
                }
                console.log(`[WebSearch] MCP server ${mcpServer} returned ${linked.length} pages, ${kept.length} results kept`);
                if (found.length > 0 && linked.length === 0) {
                    console.warn(`[WebSearch] MCP server ${mcpServer} answered with no list of pages: its text goes to the model, with no sources to show`);
                }
                const fetchedAt = new Date().toISOString();
                return kept.map(r => ({ ...r, summary: r.snippet, fetchedAt }));
            }
            console.warn(`[WebSearch] MCP server ${mcpServer} has no search tool; using the default search`);
        } catch (error) {
            if (abortSignal?.aborted) throw error;
            console.warn(`[WebSearch] MCP server ${mcpServer} failed (${error instanceof Error ? error.message : String(error)}); using the default search`);
        }
    }

    if (getSearchEngineFromSettings() === 'deepseek') {
        const cfg = deepSeekWebConfig();
        if (cfg) {
            console.log(`[WebSearch] Using search engine: DeepSeek Search API (${cfg.base})`);
            return searchWithDeepSeek(cfg, query, normalizedAllowed, normalizedBlocked, maxResults, include_markdown === true, abortSignal);
        }
        // No DeepSeek provider with a key: search as before.
        console.warn('[WebSearch] DeepSeek is the engine but no enabled DeepSeek provider has a key; using the default search');
    }

    // Get search engine from settings
    const http = searchesOverHttp();
    // Xiaohongshu needs a browser engine (JS-rendered, signed-in); over HTTP the general web search runs instead.
    const setting = getSearchEngineFromSettings();
    const searchEngine: SearchEngine = http || setting === 'deepseek' || setting === 'mcp' ? 'google' : setting;
    console.log(`[WebSearch] Using search engine: ${http ? 'Google (app web view), then HTTP (DuckDuckGo, Bing)' : searchEngine}`);

    let serpResults: BaseResult[];

    if (http) {
        // The native app reads Google in its own web view when Google is the engine (an app without that, or a captcha, falls through).
        serpResults =
            usesNativeIabBrowser() && (setting === 'google' || setting === 'deepseek')
                ? await collectGoogleViaNativeHost(query, iabNativeHost, abortSignal)
                : [];
        if (serpResults.length === 0 && !abortSignal?.aborted) serpResults = await collectSerpResultsHttp(query, abortSignal);
    } else if (searchEngine === 'xiaohongshu') {
        const xiaohongshuUrl = buildXiaohongshuSearchUrl(query);
        console.log(`[WebSearch] Search URL: ${xiaohongshuUrl}`);
        console.log(`[WebSearch] User-Agent: ${USER_AGENT}`);

        // Xiaohongshu uses different selectors
        serpResults = await runSerp(xiaohongshuUrl, XIAOHONGSHU_SERP_EXTRACTOR_SOURCE, '.note-item, section.note-item, a.cover');
        console.log(`[WebSearch] Xiaohongshu returned ${serpResults.length} results`);
    } else {
        // Use Google search - simple URL like deepchat to avoid bot detection
        const googleUrl = buildGoogleSearchUrl(query);
        console.log(`[WebSearch] Search URL: ${googleUrl}`);
        console.log(`[WebSearch] User-Agent: ${USER_AGENT}`);

        serpResults = await runSerp(googleUrl, GOOGLE_SERP_EXTRACTOR_SOURCE, GOOGLE_RESULT_WAIT_SELECTOR);
        console.log(`[WebSearch] Google returned ${serpResults.length} results`);
    }

    const filtered = filterSerpResults(serpResults, normalizedAllowed, normalizedBlocked).slice(0, maxResults);

    // For Xiaohongshu, skip content extraction - just return basic info
    // Content extraction causes errors on XHS pages and isn't needed
    if (searchEngine === 'xiaohongshu') {
        return filtered.map(result => ({
            title: result.title,
            url: result.url,
            snippet: result.snippet,
        }));
    }

    // For other search engines, extract full content
    // A Google /goto link that did not resolve is not visited: it would only spend
    // another redirect and read Google's "Verifying your request" page.
    const enriched = await Promise.all(
        filtered.map(candidate =>
            http && isGoogleGotoUrl(candidate.url) ? candidate : http ? visitAndExtractHttp(candidate, query, abortSignal) : visitAndExtract(candidate, query)
        )
    );

    if (include_markdown) {
        return enriched;
    }

    // Default: return lightweight results to avoid context bloat.
    return enriched.map(result => ({
        title: result.title,
        url: result.url,
        snippet: result.snippet,
        summary: result.summary,
        fetchedAt: result.fetchedAt,
        truncated: result.truncated,
        wordCount: result.wordCount,
        error: result.error,
    }));
};

export const __webSearchTestUtils = {
    decodeBingRedirect,
    googleSerpExtractor,
    bingSerpExtractor,
    braveSerpExtractor,
    duckDuckGoSerpExtractor,
    xiaohongshuSerpExtractor,
    so360SerpExtractor,
    serpLooksRelevant,
    sanitizeSerpResults,
    decodeDuckDuckGoRedirect,
    normalizeTimeSensitiveQuery,
};

export const __webSearchInternal = {
    performSearch,
    collectGoogleViaNativeHost,
    googleScrapeRequest,
    __googleExtractorSource: GOOGLE_SERP_EXTRACTOR_SOURCE,
    __bingExtractorSource: BING_SERP_EXTRACTOR_SOURCE,
    __braveExtractorSource: BRAVE_SERP_EXTRACTOR_SOURCE,
    __duckExtractorSource: DUCK_SERP_EXTRACTOR_SOURCE,
    __xiaohongshuExtractorSource: XIAOHONGSHU_SERP_EXTRACTOR_SOURCE,
};

/**
 * Count total WebSearch results from previous messages in the conversation.
 * This allows us to continue citation numbering across multiple WebSearch calls.
 */
// Running citation count per assistant turn (keyed by the generated message id). committed
// history only reflects PRIOR turns, so multiple searches in the SAME turn would all restart
// at 1 without this. The grab-and-increment below is synchronous, so it stays correct whether
// the searches run sequentially or in parallel (no gaps, no collisions).
const turnCitationCounts = new Map<string, number>();
const MAX_TURN_KEYS = 500;

/** Reserve a contiguous citationIndex block for `count` results in the current turn. */
const reserveCitationBlock = (historyCount: number, count: number): number => {
    const turnKey = toolHooksContext.getContext()?.messageId;
    if (!turnKey) return historyCount + 1; // no turn context — fall back to history only
    // Seed from committed history on the first search of the turn; afterwards the running
    // counter already includes that baseline, so use it (avoids double-counting if the SDK
    // later folds prior tool results into `messages`).
    const base = turnCitationCounts.get(turnKey) ?? historyCount;
    turnCitationCounts.set(turnKey, base + count);
    if (turnCitationCounts.size > MAX_TURN_KEYS) {
        turnCitationCounts.delete(turnCitationCounts.keys().next().value as string);
    }
    return base + 1;
};

const countPreviousWebSearchResults = (messages: Array<{ role: string; content: unknown }>): number => {
    let count = 0;
    for (const message of messages) {
        if (message.role === 'tool' && Array.isArray(message.content)) {
            for (const part of message.content) {
                if (part && typeof part === 'object' && 'type' in part && part.type === 'tool-result') {
                    const toolResult = part as { toolName?: string; output?: { type?: string; value?: { results?: unknown[] } } };
                    // Check if this is a WebSearch tool result
                    if (toolResult.toolName === 'WebSearch' && toolResult.output?.type === 'json' && Array.isArray(toolResult.output.value?.results)) {
                        count += toolResult.output.value.results.length;
                    }
                }
            }
        }
    }
    return count;
};

export const webSearchTool = tool({
    description: `Search the web and return cleaned content from top results. Each result is numbered [1], [2], etc. When citing information from search results in your response, use these numbers as inline citations like [1], [2], or [1,2] for multiple sources. This helps users identify the source of information.`,
    inputSchema: zodSchema(webSearchInputSchema),
    outputSchema: zodSchema(webSearchOutputSchema),
    execute: async ({ query, allowed_domains, blocked_domains, max_results = 5, include_markdown = false }, options) => {
        // Headless (including the native desktop app's server) searches over HTTP: see searchesOverHttp.
        if (!query.trim()) {
            throw new Error('Search query cannot be empty.');
        }
        const normalizedQuery = normalizeTimeSensitiveQuery(query);
        if (normalizedQuery !== query) {
            console.log(`[WebSearch] Normalized query for freshness intent: "${query}" -> "${normalizedQuery}"`);
        }

        // Count results from PRIOR turns (committed history). The per-turn running offset for
        // earlier searches in THIS turn is added after the search, once the count is known.
        // options.messages only exists when the AI SDK drives the call — invocations through
        // /api/tools/invoke (run_script sandbox, subagent bridges, CLI) pass no messages, and
        // iterating undefined crashed the whole tool ("e is not iterable").
        const optionMessages = (options as { messages?: unknown }).messages;
        const previousCount = countPreviousWebSearchResults(Array.isArray(optionMessages) ? (optionMessages as Array<{ role: string; content: unknown }>) : []);

        // Hard timeout to prevent hanging when BrowserWindow is unavailable (e.g. screen locked).
        // We use an AbortController so that when the timeout fires (or the parent generation is
        // stopped), performSearch/collectSerpResults can immediately destroy the BrowserWindow
        // and stop all pending work instead of continuing in the background.
        const HARD_TIMEOUT_MS = 90_000;
        // When a CAPTCHA pops up, the 90s budget is nowhere near enough for a human
        // to notice the window and solve it — the timeout used to fire mid-solve,
        // destroy the window, and fail the tool with a raw "Object has been
        // destroyed". Give the user a bounded-but-generous solving window instead.
        const CAPTCHA_SOLVE_TIMEOUT_MS = 300_000;
        const searchAbort = new AbortController();

        // Forward the parent abort signal (e.g. user stops generation)
        const parentAbort = options.abortSignal as AbortSignal | undefined;
        const onParentAbort = () => searchAbort.abort();
        if (parentAbort?.aborted) {
            searchAbort.abort();
        } else {
            parentAbort?.addEventListener('abort', onParentAbort, { once: true });
        }

        let captchaSeen = false;
        let hardTimer = setTimeout(() => {
            console.log(`[WebSearch] Hard timeout (${HARD_TIMEOUT_MS / 1000}s) — aborting search`);
            searchAbort.abort();
        }, HARD_TIMEOUT_MS);
        const onCaptcha = () => {
            if (captchaSeen) return;
            captchaSeen = true;
            clearTimeout(hardTimer);
            console.log(`[WebSearch] CAPTCHA detected — extending timeout to ${CAPTCHA_SOLVE_TIMEOUT_MS / 1000}s for the user to solve it`);
            hardTimer = setTimeout(() => {
                console.log(`[WebSearch] CAPTCHA not solved within ${CAPTCHA_SOLVE_TIMEOUT_MS / 1000}s — aborting search`);
                searchAbort.abort();
            }, CAPTCHA_SOLVE_TIMEOUT_MS);
        };

        let results: EnrichedResult[];
        try {
            results = await performSearch(
                { query: normalizedQuery, allowed_domains, blocked_domains, max_results, include_markdown },
                searchAbort.signal,
                onCaptcha
            );
        } catch (error) {
            // After an abort, pending work can reject with Electron internals like
            // "Object has been destroyed" (the abort handler tears the window down).
            // Report the cause, not the wreckage.
            if (searchAbort.signal.aborted && !parentAbort?.aborted) {
                throw new Error(
                    captchaSeen
                        ? `Search timed out: a CAPTCHA appeared and was not solved within ${CAPTCHA_SOLVE_TIMEOUT_MS / 60000} minutes. Retry and solve it in the popup window, or switch the search engine in Settings.`
                        : `Search timed out after ${HARD_TIMEOUT_MS / 1000}s.`
                );
            }
            throw error;
        } finally {
            clearTimeout(hardTimer);
            parentAbort?.removeEventListener('abort', onParentAbort);
        }

        // Reserve a contiguous citationIndex block for this search within the turn (history +
        // any earlier searches this turn), then number the results — global, gap-free indices.
        const citationStartIndex = reserveCitationBlock(previousCount, results.length);
        console.log(
            `[WebSearch] ${results.length} results, citationIndex ${citationStartIndex}-${citationStartIndex + Math.max(0, results.length - 1)} (prior turns: ${previousCount})`
        );
        const numberedResults = results.map((result, index) => ({
            ...result,
            citationIndex: citationStartIndex + index,
        }));

        return {
            query: normalizedQuery,
            results: numberedResults,
        };
    },
});

tagNativeTool(webSearchTool, 'WebSearch'); // go-bridge(turns): native_websearch.go (headless)

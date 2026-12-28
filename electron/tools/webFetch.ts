import { tool, zodSchema } from 'ai';
import { BrowserWindow, session, type WebContents } from '../headless/electron-shim';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { z } from 'zod';
import { DEFAULT_MAX_BYTES } from './utils';
import { toolCookieJar } from '../toolCookieJar';
import { tagNativeTool } from './nativeTool';
import { deepSeekFetch, deepSeekWebConfig, webEngineIsDeepSeek } from './deepseekWeb';
import { mcpWebFetch, mcpWebServer } from './mcpWeb';
import { applyProxyToSession, setupProxyAuth, TOOL_BROWSER_PARTITION, TOOL_BROWSER_USER_AGENT } from '../network';
import { webToolFetch } from './webGuard';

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

const MAX_MARKDOWN_CHARS = 60_000;
const SELECTORS_TO_REMOVE: readonly string[] = ['script,noscript,style,link,svg,img,video,iframe,canvas', '.reflist'];
const MAX_VISIT_TIMEOUT_MS = 20_000;

const webFetchInputSchema = z.object({
    url: z.string().url(),
    prompt: z.string().min(1),
    max_bytes: z.number().int().positive().max(2_000_000).optional().default(DEFAULT_MAX_BYTES),
});

const webFetchOutputSchema = z.object({
    url: z.string(),
    contentType: z.string().nullable(),
    markdown: z.string(),
    truncated: z.boolean(),
    summary: z.string().optional(),
    highlights: z.array(z.string()).optional(),
    retrievedAt: z.string(),
});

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
 * Create a BrowserWindow for fetching web content.
 *
 * Runs off-screen and transparent so it never disturbs the user, but stays
 * "shown" to avoid anti-bot heuristics. Uses the shared TOOL_BROWSER_PARTITION
 * so it inherits the sidebar browser's imported Chrome logins — and, crucially,
 * keeps its traffic off the main app's defaultSession. UA spoofing is applied
 * per-webContents (setUserAgent), never as a session-level header handler,
 * which would clobber the sidebar's single allowed handler.
 */
const createFetchWindow = async (): Promise<BrowserWindow> => {
    const fetchSession = session.fromPartition(TOOL_BROWSER_PARTITION);

    const fetchWindow = new BrowserWindow({
        width: 1280,
        height: 800,
        // Position far off-screen and make transparent so it doesn't disturb the user
        // Window is still "shown" to avoid anti-bot detection
        x: -99999,
        y: -99999,
        // macOS pulls a titled window back until 40px of it is on the display,
        // so the "off-screen" window sat at (-1240, 30): an invisible window
        // that Stage Manager and Mission Control arranged like any other,
        // leaving a hole between the user's windows (Discord: 小石堆).
        // Frameless + enableLargerThanScreen keeps it at -99999.
        frame: false,
        enableLargerThanScreen: true,
        focusable: false,
        skipTaskbar: true,
        hasShadow: false,
        opacity: 0,
        show: false,
        title: 'WebFetch',
        webPreferences: {
            nodeIntegration: false,
            contextIsolation: true,
            session: fetchSession,
        },
    });

    // Apply proxy settings
    await applyProxyToSession(fetchSession);

    // Set up proxy authentication for this window
    setupProxyAuth(fetchWindow.webContents);

    // Per-webContents UA spoof — scoped to this window only, so the shared
    // partition's user-facing sidebar browser keeps its own UA.
    fetchWindow.webContents.setUserAgent(TOOL_BROWSER_USER_AGENT);

    // Mute audio
    fetchWindow.webContents.setAudioMuted(true);

    // Ignore mouse events so users can't accidentally click on the invisible window
    fetchWindow.setIgnoreMouseEvents(true);

    // Show window off-screen without stealing focus
    fetchWindow.showInactive();

    return fetchWindow;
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

/**
 * Wait for page to be fully loaded by tracking:
 * 1. Network requests via webContents events (avoids session-level handler conflicts)
 * 2. DOM stability (no changes for a period)
 * 3. Minimum wait time to allow JS frameworks to initialize
 */
const waitForPageLoad = async (wc: WebContents, maxWaitMs: number = 20000): Promise<void> => {
    return new Promise(resolve => {
        const startTime = Date.now();
        const networkIdleThreshold = 2000; // No network activity for 2 seconds
        const domStableThreshold = 1500; // DOM must be stable for 1.5 seconds
        const minWaitMs = 2000; // Minimum wait time to let JS frameworks boot
        const checkInterval = 300;

        let pendingRequests = 0;
        let lastNetworkActivity = Date.now();
        let lastDomSize = 0;
        let domStableSince = 0;

        // Track network requests via webContents events (per-window, no session conflict)
        const onDidStartNavigation = () => {
            pendingRequests++;
            lastNetworkActivity = Date.now();
        };
        const onDidFinishLoad = () => {
            lastNetworkActivity = Date.now();
        };

        wc.on('did-start-navigation', onDidStartNavigation);
        wc.on('did-finish-load', onDidFinishLoad);

        const cleanup = () => {
            wc.off('did-start-navigation', onDidStartNavigation);
            wc.off('did-finish-load', onDidFinishLoad);
        };

        const checkStability = async () => {
            // Timeout check
            if (Date.now() - startTime >= maxWaitMs) {
                console.log('[WebFetch] Max wait time reached, proceeding anyway');
                cleanup();
                resolve();
                return;
            }

            try {
                // Check pending network requests and DOM size via JS
                const pageState = await wc.executeJavaScript(`
                    (function() {
                        const pending = window.performance.getEntriesByType('resource')
                            .filter(r => r.responseEnd === 0).length;
                        return {
                            domSize: document.body ? document.body.innerHTML.length : 0,
                            pendingResources: pending,
                        };
                    })()
                `);

                const now = Date.now();
                const elapsed = now - startTime;

                // Update pending requests from in-page resource tracking
                if (pageState.pendingResources > 0) {
                    pendingRequests = pageState.pendingResources;
                    lastNetworkActivity = now;
                } else if (pendingRequests > 0) {
                    // Resources finished, reset
                    pendingRequests = 0;
                    lastNetworkActivity = now;
                }

                const networkIdle = pendingRequests === 0 && now - lastNetworkActivity >= networkIdleThreshold;

                // Check DOM stability
                if (pageState.domSize === lastDomSize) {
                    if (domStableSince === 0) {
                        domStableSince = now;
                    }
                } else {
                    domStableSince = 0;
                    lastDomSize = pageState.domSize;
                }

                const domStable = domStableSince > 0 && now - domStableSince >= domStableThreshold;

                // Must wait at least minWaitMs AND both network idle and DOM stable
                if (elapsed >= minWaitMs && networkIdle && domStable) {
                    console.log(`[WebFetch] Page loaded and stable (DOM size: ${pageState.domSize}, waited: ${elapsed}ms)`);
                    cleanup();
                    resolve();
                    return;
                }
            } catch {
                // Page might be navigating, continue waiting
            }

            setTimeout(checkStability, checkInterval);
        };

        // Start checking after initial delay to let page start loading
        setTimeout(checkStability, 500);
    });
};

/** Fetch + extract a page in a hidden off-screen window. */
const fetchWithElectron = async (url: string): Promise<{ html: string; contentType: string | null }> => {
    const ownWindow = await createFetchWindow();
    const wc = ownWindow.webContents;

    try {
        // Load URL with timeout
        const loadTimeout = setTimeout(() => {
            if (!wc.isDestroyed()) {
                wc.stop();
            }
        }, MAX_VISIT_TIMEOUT_MS);

        try {
            await wc.loadURL(url);
        } catch (error) {
            console.error('[WebFetch] Failed to load URL:', error);
            throw error;
        } finally {
            clearTimeout(loadTimeout);
        }

        // Wait for page to be fully loaded (dynamic content, network idle, DOM stable)
        await waitForPageLoad(wc);

        // Debug: log page info
        const pageInfo = await wc.executeJavaScript(`
            (function() {
                return {
                    url: window.location.href,
                    title: document.title,
                    bodyLength: document.body ? document.body.innerHTML.length : 0,
                    textLength: document.body ? document.body.innerText.length : 0,
                };
            })()
        `);
        console.log('[WebFetch] Page info:', pageInfo);

        let html: string;

        // Try site-specific extraction FIRST (before removing elements)
        const currentUrl = pageInfo.url as string;

        if (currentUrl.includes('xiaohongshu.com')) {
            console.log('[WebFetch] Detected Xiaohongshu, using site-specific extraction');

            const xhsContent = await wc.executeJavaScript(`
                (function() {
                    const noteContainer = document.querySelector('.note-content');
                    const detailTitle = document.querySelector('#detail-title');
                    const detailDesc = document.querySelector('#detail-desc');
                    const noteText = document.querySelector('.note-text');

                    // Return debug info along with content
                    const debug = {
                        hasNoteContainer: !!noteContainer,
                        hasDetailTitle: !!detailTitle,
                        hasDetailDesc: !!detailDesc,
                        hasNoteText: !!noteText,
                        noteContainerText: noteContainer ? noteContainer.innerText.substring(0, 100) : null,
                        detailTitleText: detailTitle ? detailTitle.innerText : null,
                        noteTextContent: noteText ? noteText.innerText.substring(0, 100) : null,
                    };

                    let content = '';

                    // Title
                    if (detailTitle && detailTitle.innerText.trim()) {
                        content += '# ' + detailTitle.innerText.trim() + '\\n\\n';
                    }

                    // Main text content
                    if (noteText && noteText.innerText.trim()) {
                        content += noteText.innerText.trim();
                    } else if (detailDesc && detailDesc.innerText.trim()) {
                        content += detailDesc.innerText.trim();
                    } else if (noteContainer && noteContainer.innerText.trim()) {
                        content += noteContainer.innerText.trim();
                    }

                    return { debug, content };
                })()
            `);

            console.log('[WebFetch] XHS debug info:', xhsContent.debug);
            console.log('[WebFetch] XHS content length:', xhsContent.content?.length || 0);

            if (xhsContent.content && xhsContent.content.length > 50) {
                html = xhsContent.content;
                console.log('[WebFetch] Using Xiaohongshu extraction');
            } else {
                // Fallback to body text for XHS
                html = await wc.executeJavaScript('document.body ? document.body.innerText : ""');
                console.log('[WebFetch] XHS fallback to body.innerText, length:', html.length);
            }
        } else {
            // For other sites, use Readability

            // Remove unwanted elements
            await wc.executeJavaScript(`
                (function() {
                    const selectors = ${JSON.stringify(SELECTORS_TO_REMOVE)};
                    selectors.forEach(selector => {
                        document.querySelectorAll(selector).forEach(el => el.remove());
                    });
                })()
            `);

            // Inject Readability and extract article
            await wc.executeJavaScript(getReadabilityBundle());

            const article = await wc.executeJavaScript(`
                (function() {
                    const Readability = window.Readability;
                    if (typeof Readability !== 'function') return null;
                    const reader = new Readability(document.cloneNode(true));
                    const parsed = reader.parse();
                    if (!parsed) return null;
                    return {
                        title: parsed.title,
                        content: parsed.content,
                        textContent: parsed.textContent,
                        contentLength: parsed.content ? parsed.content.length : 0,
                    };
                })()
            `);

            console.log('[WebFetch] Readability result:', article ? { title: article.title, contentLength: article.contentLength } : 'null');

            if (article?.content) {
                html = article.content;
            } else {
                // Fallback to body
                html = await wc.executeJavaScript(`
                    (function() {
                        const selectors = ['main', 'article', '[role="main"]', '.content', '#content', '.post', '.article'];
                        for (const sel of selectors) {
                            const el = document.querySelector(sel);
                            if (el && el.innerHTML.length > 500) {
                                return el.innerHTML;
                            }
                        }
                        return document.body ? document.body.innerHTML : '';
                    })()
                `);
                console.log('[WebFetch] Fallback content length:', html.length);
            }
        }

        const contentType = 'text/html';

        return { html, contentType };
    } finally {
        // Only tear down a window we created — never the user's sidebar guest.
        if (ownWindow && !ownWindow.isDestroyed()) {
            ownWindow.destroy();
        }
    }
};

const buildSummary = (markdown: string): string => {
    const lines = markdown.split('\n').filter(Boolean);
    return lines.slice(0, 5).join(' ');
};

const extractHighlights = (markdown: string, prompt: string): string[] => {
    const keywords = Array.from(new Set(prompt.split(/[^a-zA-Z0-9]+/).filter(token => token.length >= 4))).slice(0, 5);
    if (keywords.length === 0) return [];
    const lowerLines = markdown
        .split('\n')
        .map(line => line.trim())
        .filter(Boolean);
    const highlights: string[] = [];
    for (const keyword of keywords) {
        const lowerKeyword = keyword.toLowerCase();
        const line = lowerLines.find(candidate => candidate.toLowerCase().includes(lowerKeyword));
        if (line) {
            highlights.push(`(${keyword}) ${line}`);
        }
        if (highlights.length >= 5) break;
    }
    return highlights;
};

export const webFetchTool = tool({
    description: 'Fetch a URL using hidden browser window to capture JS-rendered content, convert HTML to markdown, and return prompt-aligned highlights.',
    inputSchema: zodSchema(webFetchInputSchema),
    outputSchema: zodSchema(webFetchOutputSchema),
    execute: async ({ url, prompt, max_bytes }, options) => {
        // Settings → Web Search → MCP server: its fetch tool reads the page (Discord: xinmm),
        // unless Alma holds sign-in cookies for the site; when it cannot, the page is fetched here.
        const mcpServer = /^https?:\/\//i.test(url) && !toolCookieJar.headerFor(url) ? mcpWebServer() : null;
        if (mcpServer) {
            const signal = (options as { abortSignal?: AbortSignal } | undefined)?.abortSignal;
            try {
                const text = await mcpWebFetch(mcpServer, url, signal);
                if (text !== null) return webFetchOutput(url, 'text/markdown', text, prompt);
            } catch (error) {
                if (signal?.aborted) throw error;
                console.warn(`[WebFetch] MCP server ${mcpServer} failed (${error instanceof Error ? error.message : String(error)}); fetching it directly`);
            }
        }
        // Settings → Web Search → DeepSeek: the page comes from DeepSeek's Fetch API,
        // unless Alma holds sign-in cookies for the site (only a local fetch sends them).
        // When DeepSeek cannot fetch it, the page is fetched here as before.
        let deepSeekError = '';
        if (/^https?:\/\//i.test(url) && webEngineIsDeepSeek() && !toolCookieJar.headerFor(url)) {
            const cfg = deepSeekWebConfig();
            if (cfg) {
                try {
                    const page = await deepSeekFetch(cfg, url, (options as { abortSignal?: AbortSignal } | undefined)?.abortSignal);
                    console.log(`[WebFetch] DeepSeek Fetch API returned ${page.content.length} chars`);
                    const titled = page.title && !page.content.trimStart().startsWith('#') ? `# ${page.title}\n\n${page.content}` : page.content;
                    return webFetchOutput(url, 'text/markdown', titled, prompt);
                } catch (error) {
                    if ((options as { abortSignal?: AbortSignal } | undefined)?.abortSignal?.aborted) throw error;
                    deepSeekError = error instanceof Error ? error.message : String(error);
                    console.warn(`[WebFetch] ${deepSeekError} Fetching it directly instead.`);
                }
            }
        }
        try {
            return await fetchPage(url, prompt, max_bytes);
        } catch (error) {
            if (!deepSeekError) throw error;
            throw new Error(`${deepSeekError} Fetching it directly failed too: ${error instanceof Error ? error.message : String(error)}`);
        }
    },
});

const fetchPage = async (url: string, prompt: string, max_bytes: number) => {
    let html: string;
    let contentType: string | null;

    if (process.env.ALMA_HEADLESS === '1') {
        // Headless mode: skip Electron BrowserWindow, use HTTP fetch directly.
        // The tool cookie jar stands in for the persist:alma-browser
        // partition (the native app pushes its sign-in cookies to it).
        const cookie = toolCookieJar.headerFor(url);
        const response = await webToolFetch(url, cookie ? { headers: { Cookie: cookie } } : undefined);
        if (!response.ok) {
            throw new Error(`Failed to fetch ${url}: ${response.status} ${response.statusText}`);
        }
        const buffer = await response.arrayBuffer();
        const truncatedBuffer = buffer.byteLength > max_bytes;
        const limited = truncatedBuffer ? buffer.slice(0, max_bytes) : buffer;
        html = new TextDecoder('utf8').decode(limited);
        contentType = response.headers.get('content-type');
    } else {
        // Read-only: always a hidden window. Only the Browser* tools (pages
        // the agent operates) go through the visible sidebar browser.
        try {
            const result = await fetchWithElectron(url);
            html = result.html;
            contentType = result.contentType;
        } catch (electronError) {
            console.error('[WebFetch] Electron fetch failed, falling back to network fetch:', electronError);
            // Fallback to simple fetch if Electron fails
            const response = await webToolFetch(url);
            if (!response.ok) {
                throw new Error(`Failed to fetch ${url}: ${response.status} ${response.statusText}`);
            }
            const buffer = await response.arrayBuffer();
            const truncatedBuffer = buffer.byteLength > max_bytes;
            const limited = truncatedBuffer ? buffer.slice(0, max_bytes) : buffer;
            html = new TextDecoder('utf8').decode(limited);
            contentType = response.headers.get('content-type');
        }
    }

    const markdown = contentType?.toLowerCase().includes('html') ? htmlToMarkdown(html) : html;
    return webFetchOutput(url, contentType, markdown, prompt);
};

const webFetchOutput = (url: string, contentType: string | null, extracted: string, prompt: string) => {
    let markdown = extracted;

    // Detect empty/useless content (e.g., SPA shell with only script tags)
    const strippedContent = markdown.replace(/\s+/g, '').trim();
    if (strippedContent.length < 50) {
        console.warn(`[WebFetch] Extracted content is too short (${strippedContent.length} chars), page may require JavaScript rendering`);
        markdown = `[Warning: This page appears to require JavaScript rendering. The extracted content may be incomplete.]\n\n${markdown}`;
    }

    const truncated = markdown.length > MAX_MARKDOWN_CHARS;
    const slicedMarkdown = truncated ? `${markdown.slice(0, MAX_MARKDOWN_CHARS)}\n…` : markdown;
    const highlights = extractHighlights(slicedMarkdown, prompt);
    return {
        url,
        contentType,
        markdown: slicedMarkdown,
        truncated,
        summary: buildSummary(slicedMarkdown),
        highlights,
        retrievedAt: new Date().toISOString(),
    };
};

tagNativeTool(webFetchTool, 'WebFetch'); // go-bridge(turns): native_webfetch.go (headless)

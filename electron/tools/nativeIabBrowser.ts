/**
 * The Browser* tools in the native desktop app's server (ALMA_NATIVE_BUNDLE).
 *
 * That server runs headless: there is no Electron BrowserWindow to load
 * pages in. The native app draws its own in-app browser and registers it on
 * /ws/iab-host (iab-native-host.ts) — the host `alma iab` already drives.
 * BrowserManager hands every call to this adapter there, so the agent's
 * page opens as its own tab in the app's browser, as in Electron's sidebar.
 *
 * Kept free of electron/database imports so it can be tested on its own:
 * the host and the thread's workspace come in as dependencies.
 */
import type { IabNativeTarget } from '../iab-native-host';

export type IabHostResponse = { status: number; body: unknown };

export interface NativeIabHost {
    isConnected(): boolean;
    listTargets(): IabNativeTarget[];
    request(op: string, body: unknown): Promise<IabHostResponse>;
}

export interface NativeIabContext {
    /** The workspace whose browser this thread's tab belongs in. */
    workspaceId?: string;
    threadId?: string;
}

/** Where to go when there is no browser, so the agent can still finish the task. */
export const NATIVE_BROWSER_FALLBACK_HINT = 'To read a page without the browser, use WebFetch; to search, use WebSearch.';

/**
 * True where BrowserManager has a browser outside this process: the desktop
 * app's, in the server that app starts, or the one the Go front runs itself on
 * a server without the app (it sets ALMA_SERVER_BROWSER=1).
 */
export const usesNativeIabBrowser = (env: Record<string, string | undefined> = process.env): boolean =>
    env.ALMA_HEADLESS === '1' && (env.ALMA_NATIVE_BUNDLE === '1' || env.ALMA_SERVER_BROWSER === '1');

type Json = Record<string, unknown>;

const asObject = (v: unknown): Json => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Json) : {});
const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const errorOf = (v: unknown): string | undefined => {
    const e = asObject(v).error;
    return typeof e === 'string' && e ? e : undefined;
};

// BrowserRead's and BrowserReadDom's page scripts, shared with Electron's
// BrowserManager. The Go turn has a copy (server-go/internal/turns/browser_scripts.json,
// pinned by nativeIabBrowser.go.test.ts).
/** The page's main content as HTML (BrowserRead without a Readability article). An expression. */
export const MAIN_CONTENT_HTML_SCRIPT = `
    (function() {
        const selectors = ['main', 'article', '[role="main"]', '.content', '#content', '.post', '.article'];
        for (const sel of selectors) {
            const el = document.querySelector(sel);
            if (el && el.innerHTML.length > 500) return el.innerHTML;
        }
        return document.body ? document.body.innerHTML : '';
    })()
`;

/** BrowserReadDom's interactive-element listing (a JSON string). An expression. */
export const READ_DOM_SCRIPT = `
    (function() {
        const results = [];
        const interactiveSelectors = 'a, button, input, textarea, select, [role="button"], [role="link"], [role="tab"], [role="menuitem"], [onclick], [contenteditable="true"]';
        const els = document.querySelectorAll(interactiveSelectors);
        els.forEach((el, i) => {
            if (i >= 200) return; // limit to 200 elements
            const rect = el.getBoundingClientRect();
            // Skip invisible elements
            if (rect.width === 0 && rect.height === 0) return;
            if (window.getComputedStyle(el).display === 'none') return;
            if (window.getComputedStyle(el).visibility === 'hidden') return;

            const tag = el.tagName.toLowerCase();
            const entry = { tag };

            if (el.id) entry.id = el.id;
            if (el.name) entry.name = el.name;
            if (el.type) entry.type = el.type;
            if (el.className && typeof el.className === 'string') {
                const cls = el.className.trim();
                if (cls) entry.class = cls.length > 80 ? cls.slice(0, 80) + '...' : cls;
            }
            if (el.href) entry.href = el.href;
            if (el.placeholder) entry.placeholder = el.placeholder;
            if (el.getAttribute('aria-label')) entry.ariaLabel = el.getAttribute('aria-label');
            if (el.getAttribute('role')) entry.role = el.getAttribute('role');

            const text = (el.textContent || '').trim();
            if (text && text.length <= 80) entry.text = text;
            else if (text) entry.text = text.slice(0, 80) + '...';

            if (el.value !== undefined && el.value !== '') entry.value = String(el.value).slice(0, 80);
            if (el.checked !== undefined) entry.checked = el.checked;
            if (el.disabled) entry.disabled = true;

            // Build a unique selector hint
            if (el.id) {
                entry.selector = '#' + el.id;
            } else if (el.name) {
                entry.selector = tag + '[name="' + el.name + '"]';
            } else if (el.getAttribute('aria-label')) {
                entry.selector = tag + '[aria-label="' + el.getAttribute('aria-label') + '"]';
            }

            results.push(entry);
        });
        return JSON.stringify(results, null, 2);
    })()
`;

/** Time for a back/forward/reload to start loading before the page is read. */
const SETTLE_MS = 800;

export class NativeIabBrowser {
    constructor(
        private readonly host: NativeIabHost,
        private readonly context: () => NativeIabContext,
        private readonly settleMs = SETTLE_MS
    ) {}

    /** One /api/iab/<op> call, with the same thread -> workspace rule as server.ts's route. */
    private async call(op: string, body: Json = {}): Promise<Json> {
        if (!this.host.isConnected()) {
            throw new Error(`Browser tools use the Alma app's in-app browser, which is not connected right now. ${NATIVE_BROWSER_FALLBACK_HINT}`);
        }
        const { workspaceId, threadId } = this.context();
        const payload: Json = { ...body };
        // navigate opens the thread's tab; every other op only names a workspace whose tab is bound.
        if (workspaceId && (op === 'navigate' || this.host.listTargets().some(t => t.workspaceId === workspaceId))) {
            payload.workspace = workspaceId;
        }
        if (threadId) payload.thread = threadId;
        const r = await this.host.request(op, payload);
        if (r.status >= 400) {
            throw new Error(`${errorOf(r.body) ?? `In-app browser ${op} failed (HTTP ${r.status}).`} ${NATIVE_BROWSER_FALLBACK_HINT}`);
        }
        return asObject(r.body);
    }

    private async info(): Promise<{ url: string; title: string }> {
        const i = await this.call('info');
        return { url: str(i.url), title: str(i.title) };
    }

    /** Evaluate an expression in the page; the host wraps it as `return (<code>)` in an async function. */
    private async evalInPage(code: string): Promise<unknown> {
        const r = await this.call('eval', { code });
        if (r.success === false) throw new Error(errorOf(r) ?? 'Script failed in the page.');
        return r.value;
    }

    private settle(): Promise<void> {
        return new Promise(r => setTimeout(r, this.settleMs));
    }

    async navigate(url: string): Promise<{ url: string; title: string }> {
        const r = await this.call('navigate', { url });
        return { url: str(r.url) || url, title: str(r.title) };
    }

    async click(selector: string): Promise<{ success: boolean; error?: string }> {
        try {
            const r = await this.call('click', { selector });
            return r.success === false ? { success: false, error: errorOf(r) ?? `Could not click ${selector}` } : { success: true };
        } catch (e) {
            return { success: false, error: e instanceof Error ? e.message : String(e) };
        }
    }

    async type(selector: string, text: string, pressEnter = false): Promise<{ success: boolean; error?: string }> {
        try {
            const r = await this.call('type', { selector, text, pressEnter });
            return r.success === false ? { success: false, error: errorOf(r) ?? `Could not type into ${selector}` } : { success: true };
        } catch (e) {
            return { success: false, error: e instanceof Error ? e.message : String(e) };
        }
    }

    async screenshot(): Promise<{ success: boolean; image_base64?: string; width?: number; height?: number; url?: string; title?: string; error?: string }> {
        try {
            const r = await this.call('screenshot');
            const image = str(r.image_base64);
            if (!image) return { success: false, error: errorOf(r) ?? 'The in-app browser returned no screenshot.' };
            return {
                success: true,
                image_base64: image,
                width: typeof r.width === 'number' ? r.width : undefined,
                height: typeof r.height === 'number' ? r.height : undefined,
                url: str(r.url),
                title: str(r.title),
            };
        } catch (e) {
            return { success: false, error: e instanceof Error ? e.message : String(e) };
        }
    }

    /** The page's URL, title and main-content HTML (`mainContentScript`); the caller converts it to markdown. */
    async readHtml(mainContentScript: string): Promise<{ url: string; title: string; html: string }> {
        const v = asObject(await this.evalInPage(`({ url: location.href, title: document.title, html: ${mainContentScript.trim()} })`));
        return { url: str(v.url), title: str(v.title), html: str(v.html) };
    }

    async readDom(readDomScript: string): Promise<{ url: string; title: string; elements: string }> {
        const v = await this.evalInPage(readDomScript.trim());
        const elements = typeof v === 'string' ? v : JSON.stringify(v ?? [], null, 2);
        return { ...(await this.info()), elements };
    }

    private async history(op: 'back' | 'forward'): Promise<{ success: boolean; url: string; title: string }> {
        const r = await this.call(op);
        if (r.success === false) return { success: false, ...(await this.info()) };
        await this.settle();
        return { success: true, ...(await this.info()) };
    }

    goBack(): Promise<{ success: boolean; url: string; title: string }> {
        return this.history('back');
    }

    goForward(): Promise<{ success: boolean; url: string; title: string }> {
        return this.history('forward');
    }

    async reload(): Promise<{ url: string; title: string }> {
        await this.call('reload');
        await this.settle();
        return this.info();
    }

    async evaluate(code: string): Promise<{ result: string; error?: string }> {
        try {
            // The host evaluates an expression: a trailing `;` would end it early.
            const value = await this.evalInPage(code.trim().replace(/;+$/, ''));
            return { result: typeof value === 'string' ? value : (JSON.stringify(value, null, 2) ?? '') };
        } catch (e) {
            return { result: '', error: e instanceof Error ? e.message : String(e) };
        }
    }
}

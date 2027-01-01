import { describe, expect, it, vi } from 'vitest';

import { NativeIabBrowser, usesNativeIabBrowser, type IabHostResponse, type NativeIabHost } from './nativeIabBrowser';
import type { IabNativeTarget } from '../iab-native-host';

/** A fake /ws/iab-host: records each request and answers from `answer`. */
const fakeHost = (answer: (op: string, body: Record<string, unknown>) => IabHostResponse, opts: { connected?: boolean; targets?: IabNativeTarget[] } = {}) => {
    const calls: Array<{ op: string; body: Record<string, unknown> }> = [];
    const host: NativeIabHost = {
        isConnected: () => opts.connected ?? true,
        listTargets: () => opts.targets ?? [],
        request: vi.fn(async (op: string, body: unknown) => {
            calls.push({ op, body: body as Record<string, unknown> });
            return answer(op, body as Record<string, unknown>);
        }),
    };
    return { host, calls };
};

const ok = (body: unknown): IabHostResponse => ({ status: 200, body });

describe('usesNativeIabBrowser', () => {
    it('is the native desktop bundle, or a server with a browser of its own', () => {
        expect(usesNativeIabBrowser({ ALMA_HEADLESS: '1', ALMA_SERVER_BROWSER: '1' })).toBe(true);
        expect(usesNativeIabBrowser({ ALMA_HEADLESS: '1', ALMA_SERVER_BROWSER: '0' })).toBe(false);
        expect(usesNativeIabBrowser({ ALMA_SERVER_BROWSER: '1' })).toBe(false);
        expect(usesNativeIabBrowser({ ALMA_HEADLESS: '1', ALMA_NATIVE_BUNDLE: '1' })).toBe(true);
        expect(usesNativeIabBrowser({ ALMA_HEADLESS: '1' })).toBe(false);
        expect(usesNativeIabBrowser({ ALMA_NATIVE_BUNDLE: '1' })).toBe(false);
        expect(usesNativeIabBrowser({})).toBe(false);
    });
});

describe('NativeIabBrowser', () => {
    it('navigate opens the thread workspace tab through the host', async () => {
        const { host, calls } = fakeHost(() => ok({ url: 'https://example.com/', title: 'Example' }));
        const browser = new NativeIabBrowser(host, () => ({ workspaceId: 'ws1', threadId: 't1' }), 0);

        await expect(browser.navigate('https://example.com')).resolves.toEqual({ url: 'https://example.com/', title: 'Example' });
        expect(calls).toEqual([{ op: 'navigate', body: { url: 'https://example.com', workspace: 'ws1', thread: 't1' } }]);
    });

    it('other ops name the workspace only when its tab is bound', async () => {
        const answer = () => ok({ success: true });
        const unbound = fakeHost(answer);
        await new NativeIabBrowser(unbound.host, () => ({ workspaceId: 'ws1' }), 0).click('#go');
        expect(unbound.calls[0]).toEqual({ op: 'click', body: { selector: '#go' } });

        const bound = fakeHost(answer, { targets: [{ workspaceId: 'ws1', url: 'https://a' }] });
        await new NativeIabBrowser(bound.host, () => ({ workspaceId: 'ws1' }), 0).type('#q', 'hello', true);
        expect(bound.calls[0]).toEqual({ op: 'type', body: { selector: '#q', text: 'hello', pressEnter: true, workspace: 'ws1' } });
    });

    it('fails with a path forward when the app browser is not connected', async () => {
        const { host } = fakeHost(() => ok({}), { connected: false });
        const browser = new NativeIabBrowser(host, () => ({}), 0);

        await expect(browser.navigate('https://example.com')).rejects.toThrow(/not connected.*WebFetch/);
        await expect(browser.click('#x')).resolves.toMatchObject({ success: false, error: expect.stringMatching(/WebFetch/) });
    });

    it('surfaces the host error (e.g. no web view on this system) with the fallback hint', async () => {
        const { host } = fakeHost(() => ({ status: 500, body: { error: 'This app cannot show web pages (no web view available).' } }));
        const browser = new NativeIabBrowser(host, () => ({}), 0);

        await expect(browser.navigate('https://example.com')).rejects.toThrow(/no web view available\)\. To read a page without the browser, use WebFetch/);
    });

    it('click reports the host failure as success=false', async () => {
        const { host } = fakeHost(() => ok({ success: false, error: 'Element not found: #missing' }));
        await expect(new NativeIabBrowser(host, () => ({}), 0).click('#missing')).resolves.toEqual({ success: false, error: 'Element not found: #missing' });
    });

    it('readHtml and readDom evaluate the given page scripts', async () => {
        const { host, calls } = fakeHost(op => {
            if (op === 'eval') return ok({ success: true, value: calls.length === 1 ? { url: 'https://a/', title: 'A', html: '<p>hi</p>' } : '[{"tag":"a"}]' });
            if (op === 'info') return ok({ url: 'https://a/', title: 'A' });
            return ok({});
        });
        const browser = new NativeIabBrowser(host, () => ({}), 0);

        await expect(browser.readHtml('(function(){ return document.body.innerHTML; })()')).resolves.toEqual({
            url: 'https://a/',
            title: 'A',
            html: '<p>hi</p>',
        });
        expect(calls[0].body.code).toBe('({ url: location.href, title: document.title, html: (function(){ return document.body.innerHTML; })() })');

        await expect(browser.readDom('  (function(){ return "[]"; })()  ')).resolves.toEqual({ url: 'https://a/', title: 'A', elements: '[{"tag":"a"}]' });
        expect(calls[1]).toEqual({ op: 'eval', body: { code: '(function(){ return "[]"; })()' } });
    });

    it('evaluate stringifies values, strips a trailing semicolon, and returns script errors', async () => {
        const { host, calls } = fakeHost((_op, body) =>
            body.code === 'boom()' ? ok({ success: false, error: 'ReferenceError: boom is not defined' }) : ok({ success: true, value: { n: 1 } })
        );
        const browser = new NativeIabBrowser(host, () => ({}), 0);

        await expect(browser.evaluate('({ n: 1 });')).resolves.toEqual({ result: JSON.stringify({ n: 1 }, null, 2) });
        expect(calls[0].body.code).toBe('({ n: 1 })');
        await expect(browser.evaluate('boom()')).resolves.toEqual({ result: '', error: 'ReferenceError: boom is not defined' });
    });

    it('back reports success=false without history, and the page after a step', async () => {
        let canGoBack = false;
        const { host } = fakeHost(op => {
            if (op === 'back') return ok({ success: canGoBack });
            if (op === 'info') return ok({ url: canGoBack ? 'https://prev/' : 'https://cur/', title: 'T' });
            return ok({});
        });
        const browser = new NativeIabBrowser(host, () => ({}), 0);

        await expect(browser.goBack()).resolves.toEqual({ success: false, url: 'https://cur/', title: 'T' });
        canGoBack = true;
        await expect(browser.goBack()).resolves.toEqual({ success: true, url: 'https://prev/', title: 'T' });
    });

    it('screenshot passes the host image through', async () => {
        const { host } = fakeHost(() => ok({ image_base64: 'iVBORw0KGgo=', width: 800, height: 600, url: 'https://a/', title: 'A', bounded: false }));
        await expect(new NativeIabBrowser(host, () => ({}), 0).screenshot()).resolves.toEqual({
            success: true,
            image_base64: 'iVBORw0KGgo=',
            width: 800,
            height: 600,
            url: 'https://a/',
            title: 'A',
        });
    });
});

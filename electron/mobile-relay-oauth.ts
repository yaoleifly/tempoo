// Anti-forgery state manager for the desktop "Sign in with Google" relay flow.
//
// The desktop opens the community web app in the system browser; after sign-in
// the browser is navigated back to a loopback callback on this desktop with the
// minted relay token. Because that callback is a bare GET that a malicious page
// could also trigger, every flow carries an unguessable single-use `state` that
// must have been issued by begin() on THIS desktop and not yet consumed/expired.

import { randomBytes } from 'crypto';

const STATE_TTL_MS = 10 * 60 * 1000;

export class MobileRelayOAuthFlow {
    /** state → expiry epoch ms */
    private states = new Map<string, number>();

    constructor(
        private readonly communityUrl: string,
        private readonly now: () => number = () => Date.now()
    ) {}

    /** Start a flow: issue a state and the community URL to open in the browser. */
    begin(loopbackPort: number): { state: string; url: string } {
        this.sweep();
        const state = randomBytes(16).toString('base64url');
        this.states.set(state, this.now() + STATE_TTL_MS);
        const url = `${this.communityUrl.replace(/\/+$/, '')}/connect-desktop?redirect_port=${loopbackPort}&state=${state}`;
        return { state, url };
    }

    /** Validate + consume a state (single-use). Returns false if unknown/expired. */
    consume(state: string): boolean {
        this.sweep();
        const expiry = this.states.get(state);
        if (expiry === undefined) return false;
        this.states.delete(state);
        return expiry >= this.now();
    }

    private sweep(): void {
        const t = this.now();
        for (const [state, expiry] of this.states) {
            if (expiry < t) this.states.delete(state);
        }
    }
}

/** A relay token is a JWT — reject anything that isn't three dot-separated parts. */
export function looksLikeRelayToken(token: unknown): token is string {
    return typeof token === 'string' && token.split('.').length === 3 && token.length > 20;
}

export function escapeHtml(text: string): string {
    return text.replace(/[&<>"']/g, ch => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch] as string);
}

/**
 * The page the browser lands on after the loopback callback ran. It is the
 * last thing the person sees in the sign-in flow, so it speaks in the
 * alma.now voice (same fonts, palette and mascot as the community site)
 * instead of a bare system-font notice. Fonts and the mascot are fetched
 * from the community site with plain fallbacks, so the page still reads
 * fine offline.
 */
export function renderRelayCallbackPage(input: { ok: boolean; title: string; message: string; communityUrl: string }): string {
    const base = input.communityUrl.replace(/\/+$/, '');
    const title = escapeHtml(input.title);
    const message = escapeHtml(input.message);
    return (
        `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
        `<title>${title} — Alma</title><link rel="icon" href="${base}/alma.png">` +
        `<style>` +
        `@font-face{font-family:Classico;src:url(${base}/fonts/classico-regular.otf) format("opentype");font-display:swap}` +
        `@font-face{font-family:"Slabo 27px";src:url(${base}/fonts/Slabo27px-Regular.ttf) format("truetype");font-display:swap}` +
        `:root{--bg:#fff;--fg:#1a1a1a;--muted:#64748b;--border:#e2e8f0}` +
        `@media(prefers-color-scheme:dark){:root{--bg:#282c34;--fg:#dcdfe4;--muted:#9aa3b2;--border:#3e4451}}` +
        `html,body{height:100%}body{margin:0;display:flex;align-items:center;justify-content:center;background:var(--bg);color:var(--fg);` +
        `font:17px/1.6 "Slabo 27px",Georgia,"Times New Roman",serif;-webkit-font-smoothing:antialiased}` +
        `main{text-align:center;max-width:26rem;padding:0 1.5rem 4rem}` +
        `img{width:72px;height:72px;border-radius:18px;border:1px solid var(--border);display:block;margin:0 auto 1.75rem}` +
        `h1{margin:0 0 .5rem;font:normal 2rem/1.2 Classico,Georgia,serif;letter-spacing:.02em}` +
        `p{margin:0;color:var(--muted)}` +
        `.hint{margin-top:2rem;font-size:.9rem}` +
        `</style></head><body><main>` +
        `<img src="${base}/alma.png" alt="">` +
        `<h1>${title}</h1><p>${message}</p>` +
        (input.ok ? `<p class="hint">You can close this tab.</p>` : '') +
        `</main></body></html>`
    );
}

/**
 * 团队主机 member listener — a SEPARATE HTTP/WS server from the loopback API.
 *
 * The loopback server on 127.0.0.1 assumes every caller is the local user
 * and exposes everything. This listener binds 0.0.0.0 and exposes only the
 * handful of member routes below, every one of them behind a member token.
 * Keeping the two on different sockets means "reachable from the LAN" can
 * never be widened to the full API by a routing mistake.
 */
import express, { type Request, type Response, type NextFunction } from 'express';
import { createServer, type Server } from 'http';
import { timingSafeEqual } from 'crypto';
import querystring from 'querystring';
import { WebSocketServer, WebSocket } from 'ws';
import type { TeamCore, TeamSubmitFile } from './core';
import { MAX_TEAM_FILES, MAX_TEAM_FILE_BYTES } from './core';
import * as svc from './service';

interface MemberRequest extends Request {
    member?: svc.TeamMember;
}

function bearer(req: Request): string | null {
    const h = req.headers.authorization;
    if (typeof h === 'string' && h.startsWith('Bearer ')) return h.slice(7).trim();
    return null;
}

/** A Gravatar hash is 64 hex chars; anything else is dropped rather than stored. */
function cleanAvatar(v: unknown): string | null {
    return typeof v === 'string' && /^[a-f0-9]{64}$/.test(v) ? v : null;
}

function escapeHtml(v: string): string {
    return v.replace(/[&<>"']/g, ch => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch] ?? ch);
}

/**
 * What a person sees when they open an invite link in a browser. The page
 * hands the link (code and all — it lives in the fragment and never reached
 * this server) to desktop Alma through `alma://team/join?link=…`, and keeps a
 * copy button for the case where Alma is not installed yet. Plain HTML, no
 * assets.
 */
function invitePage(teamName: string): string {
    const team = escapeHtml(teamName || 'a team');
    return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Join ${team} on Alma</title>
<style>
  :root { color-scheme: light dark; --fg: #1a1a1a; --muted: #737373; --line: #e5e5e5; --bg: #fff; --btn: #1a1a1a; --btn-fg: #fff; }
  @media (prefers-color-scheme: dark) { :root { --fg: #ececec; --muted: #8a8a8a; --line: #2a2a2a; --bg: #111; --btn: #ececec; --btn-fg: #111; } }
  * { box-sizing: border-box; }
  body { margin: 0; background: var(--bg); color: var(--fg); font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif; }
  main { max-width: 440px; margin: 0 auto; padding: 96px 24px 64px; }
  h1 { font-size: 22px; font-weight: 600; margin: 0 0 8px; letter-spacing: -0.01em; }
  p { margin: 0 0 20px; color: var(--muted); }
  code { display: block; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; font: 12px/1.6 ui-monospace, SFMono-Regular, Menlo, monospace; word-break: break-all; color: var(--fg); }
  .actions { display: flex; align-items: center; gap: 14px; margin-top: 14px; }
  .open { display: inline-block; padding: 9px 14px; border-radius: 8px; background: var(--btn); color: var(--btn-fg); font-weight: 500; text-decoration: none; }
  button { padding: 0; border: 0; background: none; color: var(--muted); font: inherit; cursor: pointer; text-decoration: underline; text-underline-offset: 3px; }
  button:hover { color: var(--fg); }
  button:disabled { opacity: .6; cursor: default; text-decoration: none; }
  ol { margin: 28px 0 0; padding-left: 20px; color: var(--muted); }
  li { margin: 4px 0; }
  a { color: var(--fg); }
  .missing { display: none; }
</style>
</head>
<body>
<main>
  <h1>You’re invited to ${team}</h1>
  <p>This is an invite to an Alma team. Open it in Alma and you are in.</p>
  <code id="link"></code>
  <div class="actions" id="actions">
    <a class="open" id="open" href="#">Open in Alma</a>
    <button id="copy" type="button">Copy invite link</button>
  </div>
  <p class="missing" id="missing">This link has no invite code — ask the organizer for a fresh one.</p>
  <ol>
    <li>Don’t have Alma? <a href="https://alma.now" rel="noopener">Get it at alma.now</a>, then open this page again.</li>
    <li>If nothing opens, copy the link and paste it under <strong>Team → Join a team</strong> in Alma.</li>
  </ol>
</main>
<script>
  (function () {
    var link = location.href;
    var code = location.hash.slice(1);
    var el = document.getElementById('link');
    var btn = document.getElementById('copy');
    if (!code) {
      el.style.display = 'none';
      document.getElementById('actions').style.display = 'none';
      document.getElementById('missing').style.display = 'block';
      return;
    }
    el.textContent = link;
    document.getElementById('open').href = 'alma://team/join?link=' + encodeURIComponent(link);
    btn.addEventListener('click', function () {
      var done = function () { btn.textContent = 'Copied'; btn.disabled = true; setTimeout(function () { btn.textContent = 'Copy invite link'; btn.disabled = false; }, 1600); };
      if (navigator.clipboard) navigator.clipboard.writeText(link).then(done, function () { selectLink(); });
      else selectLink();
    });
    function selectLink() { var r = document.createRange(); r.selectNodeContents(el); var s = getSelection(); s.removeAllRanges(); s.addRange(r); }
  })();
</script>
</body>
</html>`;
}

function sendError(res: Response, err: unknown): void {
    const e = err as { message?: string; status?: number };
    res.status(typeof e.status === 'number' ? e.status : 500).json({ error: e.message ?? String(err) });
}

/** What TeamCore drives: this listener, or the Go server's (go-bridge(team-host), B18). */
export interface TeamHostLike {
    readonly port: number;
    start(): Promise<void>;
    stop(): Promise<void>;
    connectedMemberIds(): string[];
    disconnectMember(memberId: string): void;
    broadcast(raw: string): void;
}

export interface TeamHostListenerOptions {
    /**
     * go-bridge(team-host, B18): serve as the Go listener's backend — bind
     * 127.0.0.1 on a free port, answer only requests carrying this secret
     * (anything else has its socket destroyed) and take no WebSocket: the
     * Go server holds the member sockets and the public port.
     */
    goSecret?: string;
}

export class TeamHostListener implements TeamHostLike {
    private server: Server | null = null;
    private wss: WebSocketServer | null = null;
    private sockets = new Map<WebSocket, svc.TeamMember>();

    constructor(
        private core: TeamCore,
        readonly port: number,
        private opts: TeamHostListenerOptions = {}
    ) {}

    /** host:port the server listens on (the backend's address for Go). */
    address(): string | null {
        const a = this.server?.address();
        return a && typeof a === 'object' ? `${a.address}:${a.port}` : null;
    }

    connectedMemberIds(): string[] {
        return Array.from(new Set(Array.from(this.sockets.values()).map(m => m.id)));
    }

    /** Drop every live socket of `memberId` (revocation takes effect now, not at the next broadcast). */
    disconnectMember(memberId: string): void {
        for (const [ws, member] of this.sockets) {
            if (member.id !== memberId) continue;
            try {
                ws.close(4001, 'revoked');
            } catch {
                /* closing */
            }
        }
    }

    broadcast(raw: string): void {
        for (const [ws, member] of this.sockets) {
            if (ws.readyState !== WebSocket.OPEN) continue;
            // A member revoked mid-session loses the stream immediately.
            if (!svc.getMember(member.id) || svc.getMember(member.id)?.status !== 'active') {
                ws.close(4001, 'revoked');
                continue;
            }
            try {
                ws.send(raw);
            } catch {
                /* closing */
            }
        }
    }

    start(): Promise<void> {
        const app = express();
        app.disable('x-powered-by');
        const goSecret = this.opts.goSecret;
        if (goSecret !== undefined) {
            const want = Buffer.from(goSecret);
            app.use((req, _res, next) => {
                const got = Buffer.from(String(req.headers['x-alma-go-secret'] ?? ''));
                if (!goSecret || got.length !== want.length || !timingSafeEqual(got, want)) {
                    req.socket.destroy();
                    return;
                }
                delete req.headers['x-alma-go-secret'];
                next();
            });
        }
        // Submissions carry images inline (base64); everything else is small.
        const smallJson = express.json({ limit: '256kb' });
        const submitJson = express.json({ limit: `${Math.ceil((MAX_TEAM_FILES * MAX_TEAM_FILE_BYTES * 1.4) / 1024 / 1024)}mb` });
        app.use((req, res, next) => (req.method === 'POST' && /\/submit$/.test(req.path) ? submitJson(req, res, next) : smallJson(req, res, next)));

        // Renderer on a member machine never calls this directly (it goes
        // through its own loopback server), but a browser-based client may.
        app.use((_req, res, next) => {
            res.setHeader('Access-Control-Allow-Origin', '*');
            res.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type');
            res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS');
            if (_req.method === 'OPTIONS') return res.sendStatus(204);
            next();
        });

        // The invite link opened in a browser lands here (the relay forwards `/`).
        app.get(['/', '/invite'], (_req, res) => {
            res.setHeader('Cache-Control', 'no-store');
            res.type('html').send(invitePage(this.core.teamName()));
        });

        app.get('/api/team/ping', (_req, res) => {
            res.json({ ok: true, team: this.core.teamName(), version: 1 });
        });

        app.post('/api/team/join', (req, res) => {
            try {
                const { code, name, avatar } = (req.body ?? {}) as { code?: string; name?: string; avatar?: string | null };
                if (typeof code !== 'string' || !code) return res.status(400).json({ error: 'code required' });
                const { token, member } = svc.redeemInvite(code, typeof name === 'string' ? name : '', cleanAvatar(avatar));
                res.json({ token, member, teamName: this.core.teamName() });
            } catch (err) {
                sendError(res, err);
            }
        });

        const auth = (req: MemberRequest, res: Response, next: NextFunction) => {
            const member = svc.authenticateToken(bearer(req));
            if (!member) return res.status(401).json({ error: 'Unauthorized' });
            req.member = member;
            svc.touchMember(member.id);
            next();
        };

        app.get('/api/team/me', auth, (req: MemberRequest, res) => {
            res.json({ member: req.member, teamName: this.core.teamName() });
        });

        // A member's name and avatar are theirs to change; nothing else on the row is.
        app.post('/api/team/me', auth, (req: MemberRequest, res) => {
            try {
                const { name, avatar } = (req.body ?? {}) as { name?: string; avatar?: string | null };
                const patch: { name?: string; avatar?: string | null } = {};
                if (typeof name === 'string' && name.trim()) patch.name = name.trim().slice(0, 64);
                if (avatar !== undefined) patch.avatar = cleanAvatar(avatar);
                const member = svc.updateMemberProfile(req.member!.id, patch);
                svc.audit(req.member!.id, 'member.profile', patch);
                this.core.membersChanged();
                res.json({ member, teamName: this.core.teamName() });
            } catch (err) {
                sendError(res, err);
            }
        });

        app.get('/api/team/members', auth, (_req, res) => {
            res.json(this.core.membersView());
        });

        app.get('/api/team/search', auth, (req, res) => {
            try {
                const q = typeof req.query.q === 'string' ? req.query.q : '';
                res.json({ results: this.core.search(q) });
            } catch (err) {
                sendError(res, err);
            }
        });

        // Images posted to a channel. Only files some channel message refers
        // to are served — the organizer's private images share the directory.
        app.get('/api/team/files/:name', auth, (req, res) => {
            const file = this.core.teamFilePath(req.params.name);
            if (!file) return res.status(404).json({ error: 'Not found' });
            res.setHeader('Cache-Control', 'private, max-age=86400');
            res.sendFile(file, { dotfiles: 'allow' }, err => {
                if (err && !res.headersSent) res.status(404).json({ error: 'Not found' });
            });
        });

        app.get('/api/team/channels', auth, (_req, res) => {
            res.json({ channels: this.core.channelsView() });
        });

        // Read-only for members: their composer shows the mode and offers the
        // topics as @ candidates. Changing it is a loopback-only organizer route.
        app.get('/api/team/policy', auth, (_req, res) => {
            res.json({ policy: this.core.policy() });
        });

        app.get('/api/team/channels/:id/messages', auth, (req, res) => {
            try {
                res.json({ messages: this.core.messagesView(req.params.id) });
            } catch (err) {
                sendError(res, err);
            }
        });

        app.post('/api/team/channels/:id/submit', auth, async (req: MemberRequest, res) => {
            try {
                const m = req.member!;
                res.json(await submitAsMember(this.core, req.params.id, { memberId: m.id, name: m.name, avatar: m.avatar }, req.body));
            } catch (err) {
                sendError(res, err);
            }
        });

        app.use((_req, res) => res.status(404).json({ error: 'Not found' }));

        return new Promise<void>((resolve, reject) => {
            const server = createServer(app);
            server.once('error', reject);
            const backend = goSecret !== undefined;
            server.listen(backend ? 0 : this.port, backend ? '127.0.0.1' : '0.0.0.0', () => {
                server.off('error', reject);
                this.server = server;
                if (backend) {
                    server.on('upgrade', (_req, socket) => socket.destroy());
                    resolve();
                    return;
                }
                this.wss = new WebSocketServer({ noServer: true });
                server.on('upgrade', (req, socket, head) => {
                    const url = new URL(req.url || '', 'http://team');
                    if (url.pathname !== '/ws/team') {
                        socket.destroy();
                        return;
                    }
                    const member = svc.authenticateToken(url.searchParams.get('token'));
                    if (!member) {
                        socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
                        socket.destroy();
                        return;
                    }
                    this.wss!.handleUpgrade(req, socket, head, ws => {
                        this.sockets.set(ws, member);
                        svc.touchMember(member.id);
                        ws.on('close', () => {
                            this.sockets.delete(ws);
                            this.core.membersChanged();
                        });
                        this.core.membersChanged();
                        try {
                            ws.send(JSON.stringify({ type: 'team_hello', data: { member, teamName: this.core.teamName() }, team: true }));
                        } catch {
                            /* closing */
                        }
                    });
                });
                resolve();
            });
        });
    }

    stop(): Promise<void> {
        for (const ws of this.sockets.keys()) {
            try {
                ws.close(1001, 'host stopping');
            } catch {
                /* already gone */
            }
        }
        this.sockets.clear();
        this.wss?.close();
        this.wss = null;
        return new Promise(resolve => {
            if (!this.server) return resolve();
            const s = this.server;
            this.server = null;
            s.close(() => resolve());
            // Keep-alive connections would otherwise hold close() open.
            s.closeAllConnections?.();
        });
    }
}

/** The listener's submit route after auth (and go-bridge op `submit`, where Go authenticated the member and ran the checks). */
function submitAsMember(core: TeamCore, threadId: string, author: svc.TeamAuthor, body: unknown) {
    const { text, replyToSlotId, quote, askTeamAlma, files, timeZone } = (body ?? {}) as {
        text?: string;
        replyToSlotId?: string;
        quote?: string | null;
        askTeamAlma?: boolean;
        files?: TeamSubmitFile[];
        timeZone?: string | null;
    };
    // Over the wire only inline images are accepted — a member's
    // gallery URL points at the member's machine, not this one.
    if (Array.isArray(files) && files.some(f => typeof f?.url === 'string' && !f.url.startsWith('data:'))) {
        throw Object.assign(new Error('Images must be sent inline'), { status: 400 });
    }
    return core.submit(threadId, author, {
        text: text ?? '',
        replyToSlotId: replyToSlotId ?? null,
        quote: quote ?? null,
        askTeamAlma: askTeamAlma === true,
        files,
        timeZone,
    });
}

/**
 * go-bridge(team-host): POST /api/team/channels/:id/submit once Go has read
 * the body, authenticated the member and answered every refusal
 * (ALMA_NODE_TEAM_HOST_SUBMIT unset). The verdict, its audit rows, the
 * images, the row with its broadcast and Team Alma's turn stay here.
 */
export async function submitTeamListenerForGo(core: TeamCore, body: Record<string, unknown>): Promise<Record<string, unknown>> {
    const author = (body.author ?? {}) as svc.TeamAuthor;
    try {
        return { value: await submitAsMember(core, String(body.threadId), author, body.body) };
    } catch (err) {
        const e = err as { message?: unknown; status?: unknown };
        return { error: { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) } };
    }
}

/**
 * go-bridge(team-host, B18): what the Go member listener asks before it
 * answers a request itself. `auth` is the /ws/team upgrade's token check;
 * `view` is one read route behind the same `auth` middleware as above
 * (authenticate, touch, read). B38: `join` redeems an invite and `me`
 * changes the caller's profile (auth, touch, write); Go read the body and
 * built the name, and this process stays the writer of the team tables.
 * An answer with `defer: true` — or an error
 * from a route that has no try/catch — sends the request on to this
 * listener's backend, which produces Express's own answer.
 */
export function readTeamListenerForGo(core: TeamCore, body: Record<string, unknown>): Record<string, unknown> {
    if (body.op === 'auth') {
        const query = typeof body.query === 'string' ? body.query : '';
        const member = svc.authenticateToken(new URL(`http://team/?${query}`).searchParams.get('token'));
        if (member) svc.touchMember(member.id);
        return { member: member ?? null };
    }
    if (body.op === 'join') {
        // B38: POST /api/team/join, after Go's `code required`.
        try {
            const { token, member } = svc.redeemInvite(String(body.code), typeof body.name === 'string' ? body.name : '', cleanAvatar(body.avatar));
            return { value: { token, member, teamName: core.teamName() } };
        } catch (err) {
            const e = err as { message?: unknown; status?: unknown };
            return { error: { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) } };
        }
    }
    if (body.op === 'me') {
        // B38: POST /api/team/me behind `auth`; Go read the body.
        const h = body.authorization;
        const member = svc.authenticateToken(typeof h === 'string' && h.startsWith('Bearer ') ? h.slice(7).trim() : null);
        if (!member) return { member: null };
        svc.touchMember(member.id);
        try {
            const patch: { name?: string; avatar?: string | null } = {};
            if (typeof body.name === 'string') patch.name = body.name;
            if ('avatar' in body) patch.avatar = cleanAvatar(body.avatar);
            const updated = svc.updateMemberProfile(member.id, patch);
            svc.audit(member.id, 'member.profile', patch);
            core.membersChanged();
            return { member, value: { member: updated, teamName: core.teamName() } };
        } catch (err) {
            const e = err as { message?: unknown; status?: unknown };
            return { member, error: { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) } };
        }
    }
    if (body.op !== 'view') throw new Error('unknown op');
    const what = body.what;
    if (what === 'name') return { teamName: core.teamName() };
    const h = body.authorization;
    const member = svc.authenticateToken(typeof h === 'string' && h.startsWith('Bearer ') ? h.slice(7).trim() : null);
    if (!member) return { member: null };
    svc.touchMember(member.id);
    const param = (v: unknown): string | null => {
        try {
            return typeof v === 'string' ? decodeURIComponent(v) : null;
        } catch {
            return null; // Express answers 400 itself
        }
    };
    const caught = (read: () => unknown): Record<string, unknown> => {
        try {
            return { member, value: read() };
        } catch (err) {
            const e = err as { message?: unknown; status?: unknown };
            return { member, error: { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) } };
        }
    };
    switch (what) {
        case 'me':
            return { member, teamName: core.teamName() };
        case 'members':
            return { member, value: core.membersView() };
        case 'channels':
            return { member, value: core.channelsView() };
        case 'policy':
            return { member, value: core.policy() };
        case 'search': {
            const q = querystring.parse(typeof body.query === 'string' ? body.query : '').q;
            return caught(() => core.search(typeof q === 'string' ? q : ''));
        }
        case 'messages': {
            const id = param(body.id);
            if (id === null) return { defer: true };
            return caught(() => core.messagesView(id));
        }
        case 'file': {
            const name = param(body.name);
            if (name === null) return { defer: true };
            return { member, value: core.teamFilePath(name) };
        }
    }
    throw new Error('unknown view');
}

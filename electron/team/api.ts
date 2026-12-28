/**
 * Loopback `/api/team/*` — what the renderer and `alma team` talk to.
 *
 * The routes are scope-agnostic: on a hosting instance they read the local
 * ledger (the organizer is a member too, no network hop); on a joined
 * instance they relay to the host through TeamClient. The UI never has to
 * know which it is.
 */
import os from 'os';
import { Readable } from 'stream';
import type { Application, Request, Response } from 'express';
import type { TeamCore, TeamSubmitFile } from './core';
import type { TeamClient } from './client';
import * as svc from './service';
import { buildInviteLink, parseInviteLink } from '../../shared/lib/teamInvite';

export interface TeamHostSettings {
    enabled: boolean;
    port: number;
    name: string;
    /** The team's display name shown to members; empty = the organizer's `name`. */
    teamName: string;
    /** Organizer's email — stays on this machine; only its Gravatar hash is shown to members. */
    email: string;
    /** Derived: Gravatar hash of `email` (or the relay account's email), null when neither is set. */
    avatar: string | null;
    /** Publish the host through the Alma relay so members outside the LAN can join (default on). */
    relay: boolean;
    /** Relay connect code; the public base becomes `<relay>/c/<relayCode>`. Generated on first use. */
    relayCode: string;
}

/** Live view of the relay tunnel in front of the team host. */
export interface TeamRelayStatus {
    enabled: boolean;
    signedIn: boolean;
    accountEmail: string | null;
    /** Public base URL members can join through; null until the tunnel is up. */
    url: string | null;
    state: 'stopped' | 'connecting' | 'connected' | 'error' | 'replaced';
    lastError: string | null;
}

export const DEFAULT_TEAM_PORT = 23111;

function localTimeZone(): string | null {
    try {
        return Intl.DateTimeFormat().resolvedOptions().timeZone || null;
    } catch {
        return null;
    }
}

export interface TeamApiDeps {
    core: TeamCore;
    client: TeamClient;
    readHostSettings: () => TeamHostSettings;
    writeHostSettings: (patch: Partial<TeamHostSettings>) => Promise<TeamHostSettings>;
    relayStatus: () => TeamRelayStatus;
    /** Start the browser sign-in that mints the relay token (community account). */
    beginRelaySignIn: () => { url: string; state: string };
    /** `http://localhost:<port>/api/gallery/cache/<name>` → `<name>`, else null. */
    galleryFileName: (url: string) => string | null;
    galleryFilePath: (name: string) => string;
    /** A member's own gallery image, inlined so it can cross to the host. */
    readGalleryFileAsDataUrl: (name: string) => Promise<string>;
}

/** Why the invite link does not go through the relay (so only works on the LAN) — each maps to one action in the UI. */
export type TeamInviteReason = 'relay_off' | 'sign_in' | 'connecting' | 'error';

function fail(res: Response, err: unknown): void {
    const e = err as { message?: string; status?: number };
    res.status(typeof e.status === 'number' ? e.status : 500).json({ error: e.message ?? String(err) });
}

/** IPv4 addresses of this machine, home/office subnets first, link-local dropped. */
function lanAddresses(): string[] {
    const out: string[] = [];
    for (const list of Object.values(os.networkInterfaces())) {
        for (const iface of list ?? []) {
            if (iface.family === 'IPv4' && !iface.internal && !iface.address.startsWith('169.254.')) out.push(iface.address);
        }
    }
    const rank = (ip: string) => (ip.startsWith('192.168.') ? 0 : ip.startsWith('10.') ? 1 : 2);
    return out.sort((a, b) => rank(a) - rank(b));
}

/**
 * go-bridge(team): the Go server answers the loopback GET routes below from
 * the team state this process keeps (TeamCore, TeamClient, the team tables)
 * — POST /__alma_go/team-read in electron/server.ts. Every answer carries the
 * scope at the moment of the read (`hosting`, `member`); the hosting-only
 * views are filled in only while hosting, so the Go side can tell a 409
 * (no team) from a member relay, which it leaves to the routes here. A
 * thrown view (404 for an unknown channel) comes back as `error`, in the
 * shape `fail` would send it.
 */
export function readTeamForGo(deps: TeamApiDeps, body: { what?: unknown; id?: unknown; name?: unknown; q?: unknown }): Record<string, unknown> {
    const { core, client } = deps;
    const membership = svc.getMembership();
    const hosting = core.isHosting;
    const out: Record<string, unknown> = { hosting, member: !!membership };
    try {
        switch (body.what) {
            case 'status':
                out.hostSettings = deps.readHostSettings();
                out.hostStatus = core.hostStatus();
                out.lanAddresses = lanAddresses();
                out.relay = deps.relayStatus();
                out.client = client.status();
                out.hostName = core.hostName();
                out.membership = membership
                    ? { memberId: membership.memberId, name: membership.name, email: membership.email, avatar: membership.avatar }
                    : null;
                break;
            case 'channels':
                if (hosting) out.value = core.channelsView();
                break;
            case 'messages':
                if (hosting) out.value = core.messagesView(String(body.id));
                break;
            case 'file':
                if (hosting) out.value = core.teamFilePath(String(body.name));
                break;
            case 'search':
                if (hosting) out.value = core.search(String(body.q));
                break;
            case 'drafts':
                out.value = core.currentDraft();
                break;
            case 'policy':
                if (hosting) out.value = core.policy();
                break;
            case 'members':
                if (hosting) out.value = core.membersView();
                break;
            case 'host-invites':
                out.value = svc.listInvites();
                break;
            case 'host-members':
                out.value = svc.listMembers();
                out.connected = core.hostStatus().connectedMembers;
                break;
            default:
                throw Object.assign(new Error(`unknown read ${String(body.what)}`), { status: 400, bridge: true });
        }
    } catch (err) {
        if ((err as { bridge?: boolean }).bridge) throw err;
        const e = err as { message?: string; status?: number };
        out.error = { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) };
    }
    return out;
}

/**
 * go-bridge(team, B38): the Go server answers the loopback team write routes.
 * It reads the body, runs the checks that come before any state (a missing
 * `name`, a bad `enabled`, the policy's field types) and builds the answer;
 * this process stays the only writer of everything the routes change
 * (TeamCore, TeamClient, the team tables, settings.team.host, the threads a
 * channel lives in) — POST /__alma_go/team-write in electron/server.ts. Each
 * op runs what the route does after Go's part, in the route's order: a
 * scope check, then the 4xx Go found (`invalid`), then the write. The
 * answer is `{value}` or a thrown error as `{error:{status,message}}`, the
 * shape `fail` sends; the composite answers come back as their parts.
 */
export async function writeTeamForGo(deps: TeamApiDeps, body: Record<string, unknown>): Promise<Record<string, unknown>> {
    const { core, client } = deps;
    const invalid = (): void => {
        const v = body.invalid as { status?: unknown; message?: unknown } | undefined;
        if (v && typeof v === 'object') throw Object.assign(new Error(String(v.message)), { status: Number(v.status) });
    };
    const hostParts = (relay: boolean): Record<string, unknown> => ({
        hostSettings: deps.readHostSettings(),
        hostStatus: core.hostStatus(),
        ...(relay ? { lanAddresses: lanAddresses(), relay: deps.relayStatus() } : {}),
    });
    const id = typeof body.id === 'string' ? body.id : '';
    try {
        switch (body.op) {
            case 'me': {
                const patch = (body.patch ?? {}) as { name?: string; email?: string };
                if (core.isHosting || !svc.getMembership()) {
                    await deps.writeHostSettings(patch);
                    if (core.isHosting) core.membersChanged();
                    const h = deps.readHostSettings();
                    return { value: { id: svc.ORGANIZER_ID, name: h.name, email: h.email, avatar: h.avatar } };
                }
                const st = await client.updateProfile(patch);
                return { value: { id: st.memberId, name: st.name, email: st.email, avatar: st.avatar } };
            }
            case 'submit': {
                const b = (body.body ?? {}) as Record<string, any>;
                const { text, replyToSlotId, quote, askTeamAlma, files } = b as {
                    text?: string;
                    replyToSlotId?: string | null;
                    quote?: string | null;
                    askTeamAlma?: boolean;
                    files?: TeamSubmitFile[];
                };
                const timeZone = typeof b?.timeZone === 'string' && b.timeZone ? b.timeZone : localTimeZone();
                if (core.isHosting) {
                    return {
                        value: await core.submit(
                            id,
                            { memberId: svc.ORGANIZER_ID, name: core.hostName(), avatar: deps.readHostSettings().avatar },
                            { text: text ?? '', replyToSlotId: replyToSlotId ?? null, quote: quote ?? null, askTeamAlma: askTeamAlma === true, files, timeZone }
                        ),
                    };
                }
                const inline = Array.isArray(files)
                    ? await Promise.all(
                          files.map(async f => {
                              const name = f && typeof f.url === 'string' ? deps.galleryFileName(f.url) : null;
                              return name ? { ...f, url: await deps.readGalleryFileAsDataUrl(name) } : f;
                          })
                      )
                    : undefined;
                return {
                    value: await client.request('POST', `/api/team/channels/${encodeURIComponent(id)}/submit`, {
                        text,
                        replyToSlotId,
                        quote,
                        askTeamAlma,
                        files: inline,
                        timeZone,
                    }),
                };
            }
            case 'draft': {
                const threadId = String(body.threadId);
                if (core.isHosting) {
                    core.assertChannel(threadId);
                } else {
                    const r = (await client.request('GET', '/api/team/channels')) as { channels?: Array<{ threadId: string }> };
                    if (!r.channels?.some(c => c.threadId === threadId)) throw Object.assign(new Error('Not a team channel'), { status: 404 });
                }
                const { text, replyToSlotId } = body as { text?: string; replyToSlotId?: string | null };
                return { value: core.proposeDraft({ threadId, text: text ?? '', replyToSlotId: replyToSlotId ?? null }) };
            }
            case 'draft-clear':
                core.clearDraft();
                return { value: null };
            case 'policy':
                if (!core.isHosting) throw Object.assign(new Error('Only the organizer sets the policy'), { status: 409 });
                invalid();
                return { value: core.setPolicy((body.patch ?? {}) as Partial<Pick<svc.TeamPolicy, 'mode' | 'topics' | 'rate'>>) };
            case 'join': {
                if (core.isHosting) throw Object.assign(new Error('This instance is hosting a team; disable hosting to join another'), { status: 409 });
                invalid();
                const name = typeof body.name === 'string' ? body.name : os.userInfo().username;
                return {
                    value: await client.join(
                        String(body.hostUrl),
                        String(body.code),
                        name.trim(),
                        typeof body.email === 'string' ? body.email : '',
                        Array.isArray(body.lan) ? (body.lan as string[]) : []
                    ),
                };
            }
            case 'leave':
                client.leave();
                return { value: client.status() };
            case 'enable':
                if (svc.getMembership()) throw Object.assign(new Error('This instance is a member of another team; leave it first'), { status: 409 });
                await deps.writeHostSettings((body.patch ?? {}) as Partial<TeamHostSettings>);
                return { value: hostParts(true) };
            case 'disable':
                await deps.writeHostSettings({ enabled: false });
                return { value: hostParts(false) };
            case 'relay':
                await deps.writeHostSettings({ relay: body.enabled === true });
                return { value: hostParts(true) };
            case 'team-name':
                await deps.writeHostSettings({ teamName: typeof body.teamName === 'string' ? body.teamName : '' });
                if (core.isHosting) core.membersChanged();
                return { value: hostParts(false) };
            case 'invite': {
                if (!core.isHosting) throw Object.assign(new Error('Enable hosting first'), { status: 409 });
                const invite = svc.createInvite(typeof body.name === 'string' ? body.name : undefined);
                return { value: { invite, port: core.hostStatus().port, relay: deps.relayStatus(), lanAddresses: lanAddresses() } };
            }
            case 'sign-in':
                return { value: deps.beginRelaySignIn() };
            case 'invite-revoke':
                if (!svc.revokeInvite(id)) throw Object.assign(new Error('No such open invite'), { status: 404 });
                return { value: true };
            case 'revoke': {
                const member = core.revokeMember(id);
                if (!member) throw Object.assign(new Error('No such member'), { status: 404 });
                return { value: member };
            }
            case 'channel':
                return { value: core.createChannel(String(body.name), typeof body.workspaceId === 'string' ? body.workspaceId : undefined) };
            case 'share':
                return { value: core.shareThread(String(body.threadId)) };
            case 'archive':
                if (!core.isHosting) throw Object.assign(new Error('Enable hosting first'), { status: 409 });
                invalid();
                return { value: core.setChannelArchived(id, body.archived === true) };
            case 'unshare':
                core.unshareThread(id);
                return { value: true };
        }
    } catch (err) {
        const e = err as { message?: string; status?: number };
        return { error: { status: typeof e.status === 'number' ? e.status : 500, message: e.message ?? String(err) } };
    }
    throw Object.assign(new Error(`unknown op ${String(body.op)}`), { bridge: true });
}

export function registerTeamRoutes(app: Application, deps: TeamApiDeps): void {
    const { core, client } = deps;
    const mode = (): 'host' | 'member' | 'none' => (core.isHosting ? 'host' : svc.getMembership() ? 'member' : 'none');

    app.get('/api/team/status', (_req: Request, res: Response) => {
        const m = mode();
        const hostSettings = deps.readHostSettings();
        const hostStatus = core.hostStatus();
        res.json({
            mode: m,
            host: { ...hostSettings, ...hostStatus, port: hostStatus.port ?? hostSettings.port, lanAddresses: lanAddresses(), relay: deps.relayStatus() },
            client: client.status(),
            me:
                m === 'host'
                    ? { id: svc.ORGANIZER_ID, name: core.hostName(), email: hostSettings.email, avatar: hostSettings.avatar }
                    : m === 'member'
                      ? {
                            id: svc.getMembership()!.memberId,
                            name: svc.getMembership()!.name,
                            email: svc.getMembership()!.email,
                            avatar: svc.getMembership()!.avatar,
                        }
                      : null,
        });
    });

    // How I appear to the team. Email never leaves this machine in either scope.
    app.put('/api/team/me', async (req, res) => {
        try {
            const { name, email } = (req.body ?? {}) as { name?: string; email?: string };
            const patch: { name?: string; email?: string } = {};
            if (typeof name === 'string' && name.trim()) patch.name = name.trim().slice(0, 64);
            if (typeof email === 'string') patch.email = email.trim().slice(0, 254);
            if (core.isHosting || !svc.getMembership()) {
                await deps.writeHostSettings(patch);
                if (core.isHosting) core.membersChanged();
                const h = deps.readHostSettings();
                return res.json({ id: svc.ORGANIZER_ID, name: h.name, email: h.email, avatar: h.avatar });
            }
            const st = await client.updateProfile(patch);
            res.json({ id: st.memberId, name: st.name, email: st.email, avatar: st.avatar });
        } catch (err) {
            fail(res, err);
        }
    });

    // ------------------------------------------------------------ member-facing (either scope)

    app.get('/api/team/channels', async (_req, res) => {
        try {
            if (core.isHosting) return res.json({ channels: core.channelsView() });
            res.json(await client.request('GET', '/api/team/channels'));
        } catch (err) {
            fail(res, err);
        }
    });

    app.get('/api/team/channels/:id/messages', async (req, res) => {
        try {
            if (core.isHosting) return res.json({ messages: core.messagesView(req.params.id) });
            res.json(await client.request('GET', `/api/team/channels/${encodeURIComponent(req.params.id)}/messages`));
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/channels/:id/submit', async (req, res) => {
        try {
            const { text, replyToSlotId, quote, askTeamAlma, files } = (req.body ?? {}) as {
                text?: string;
                replyToSlotId?: string | null;
                quote?: string | null;
                askTeamAlma?: boolean;
                files?: TeamSubmitFile[];
            };
            // The post is stamped with where it was written (the machine's zone
            // unless the caller says otherwise), so "明天" resolves the same day
            // for everyone who reads it.
            const timeZone = typeof req.body?.timeZone === 'string' && req.body.timeZone ? req.body.timeZone : localTimeZone();
            if (core.isHosting) {
                const result = await core.submit(
                    req.params.id,
                    { memberId: svc.ORGANIZER_ID, name: core.hostName(), avatar: deps.readHostSettings().avatar },
                    { text: text ?? '', replyToSlotId: replyToSlotId ?? null, quote: quote ?? null, askTeamAlma: askTeamAlma === true, files, timeZone }
                );
                return res.json(result);
            }
            // The renderer uploaded to ITS gallery; the host cannot reach that
            // URL, so the bytes go over the wire inline.
            const inline = Array.isArray(files)
                ? await Promise.all(
                      files.map(async f => {
                          const name = f && typeof f.url === 'string' ? deps.galleryFileName(f.url) : null;
                          return name ? { ...f, url: await deps.readGalleryFileAsDataUrl(name) } : f;
                      })
                  )
                : undefined;
            res.json(
                await client.request('POST', `/api/team/channels/${encodeURIComponent(req.params.id)}/submit`, {
                    text,
                    replyToSlotId,
                    quote,
                    askTeamAlma,
                    files: inline,
                    timeZone,
                })
            );
        } catch (err) {
            fail(res, err);
        }
    });

    // Channel images. Every view names them by this one relative route; the
    // host serves its cache directly, a member proxies with its token.
    app.get('/api/team/files/:name', async (req, res) => {
        try {
            if (core.isHosting) {
                const file = core.teamFilePath(req.params.name);
                if (!file) return res.status(404).json({ error: 'Not found' });
                res.setHeader('Cache-Control', 'private, max-age=86400');
                return res.sendFile(file, { dotfiles: 'allow' }, err => {
                    if (err && !res.headersSent) res.status(404).json({ error: 'Not found' });
                });
            }
            const upstream = await client.fetchRaw(`/api/team/files/${encodeURIComponent(req.params.name)}`);
            const type = upstream.headers.get('content-type');
            if (type) res.setHeader('Content-Type', type);
            res.setHeader('Cache-Control', 'private, max-age=86400');
            if (!upstream.body) return res.end();
            Readable.fromWeb(upstream.body as never).pipe(res);
        } catch (err) {
            fail(res, err);
        }
    });

    app.get('/api/team/search', async (req, res) => {
        try {
            const q = typeof req.query.q === 'string' ? req.query.q : '';
            if (core.isHosting) return res.json({ results: core.search(q) });
            res.json(await client.request('GET', `/api/team/search?q=${encodeURIComponent(q)}`));
        } catch (err) {
            fail(res, err);
        }
    });

    // A draft is how the LOCAL Alma (a tool call under ALMA_TOOL_CALL_ID)
    // gets a submission in front of the person: it lands in the Team page
    // composer, and the person posts it — or not. Loopback only; nothing
    // here talks to the host.
    app.post('/api/team/drafts', async (req, res) => {
        try {
            const { threadId, text, replyToSlotId } = (req.body ?? {}) as { threadId?: string; text?: string; replyToSlotId?: string | null };
            if (typeof threadId !== 'string' || !threadId) throw Object.assign(new Error('threadId required'), { status: 400 });
            if (core.isHosting) {
                core.assertChannel(threadId);
            } else {
                const r = (await client.request('GET', '/api/team/channels')) as { channels?: Array<{ threadId: string }> };
                if (!r.channels?.some(c => c.threadId === threadId)) throw Object.assign(new Error('Not a team channel'), { status: 404 });
            }
            res.json({ draft: core.proposeDraft({ threadId, text: text ?? '', replyToSlotId: replyToSlotId ?? null }) });
        } catch (err) {
            fail(res, err);
        }
    });

    app.get('/api/team/drafts', (_req, res) => {
        res.json({ draft: core.currentDraft() });
    });

    app.delete('/api/team/drafts', (_req, res) => {
        core.clearDraft();
        res.json({ draft: null });
    });

    app.get('/api/team/policy', async (_req, res) => {
        try {
            if (core.isHosting) return res.json({ policy: core.policy() });
            res.json(await client.request('GET', '/api/team/policy'));
        } catch (err) {
            fail(res, err);
        }
    });

    app.put('/api/team/policy', (req, res) => {
        try {
            if (!core.isHosting) throw Object.assign(new Error('Only the organizer sets the policy'), { status: 409 });
            const { mode, topics, rate } = (req.body ?? {}) as { mode?: unknown; topics?: unknown; rate?: unknown };
            const patch: Partial<Pick<svc.TeamPolicy, 'mode' | 'topics' | 'rate'>> = {};
            if (mode !== undefined) {
                if (!svc.TEAM_ALMA_MODES.includes(mode as svc.TeamAlmaMode)) {
                    throw Object.assign(new Error(`mode must be one of ${svc.TEAM_ALMA_MODES.join(', ')}`), { status: 400 });
                }
                patch.mode = mode as svc.TeamAlmaMode;
            }
            if (topics !== undefined) {
                if (!Array.isArray(topics)) throw Object.assign(new Error('topics must be an array of strings'), { status: 400 });
                patch.topics = topics.filter((t): t is string => typeof t === 'string');
            }
            if (rate !== undefined) {
                if (!rate || typeof rate !== 'object') throw Object.assign(new Error('rate must be an object'), { status: 400 });
                patch.rate = rate as svc.TeamPolicy['rate'];
            }
            res.json({ policy: core.setPolicy(patch) });
        } catch (err) {
            fail(res, err);
        }
    });

    app.get('/api/team/members', async (_req, res) => {
        try {
            if (core.isHosting) return res.json(core.membersView());
            res.json(await client.request('GET', '/api/team/members'));
        } catch (err) {
            fail(res, err);
        }
    });

    // ------------------------------------------------------------ joining a host

    app.post('/api/team/join', async (req, res) => {
        try {
            if (core.isHosting) throw Object.assign(new Error('This instance is hosting a team; disable hosting to join another'), { status: 409 });
            const body = (req.body ?? {}) as { hostUrl?: string; code?: string; name?: string; email?: string; invite?: string };
            // Either an invite link (one string) or hostUrl + code.
            const parsed =
                typeof body.invite === 'string'
                    ? parseInviteLink(body.invite)
                    : typeof body.hostUrl === 'string' && !body.code
                      ? parseInviteLink(body.hostUrl)
                      : null;
            const hostUrl = parsed?.hostUrl ?? body.hostUrl;
            const code = parsed?.code ?? body.code;
            if (typeof hostUrl !== 'string' || typeof code !== 'string' || !code.trim())
                throw Object.assign(new Error(typeof body.invite === 'string' ? 'Invite link not recognized' : 'hostUrl and code required'), { status: 400 });
            const status = await client.join(
                hostUrl,
                code.trim(),
                (body.name ?? os.userInfo().username).trim(),
                typeof body.email === 'string' ? body.email : '',
                parsed?.lan ?? []
            );
            res.json(status);
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/leave', (_req, res) => {
        client.leave();
        res.json(client.status());
    });

    // ------------------------------------------------------------ organizer

    app.post('/api/team/host/enable', async (req, res) => {
        try {
            if (svc.getMembership()) throw Object.assign(new Error('This instance is a member of another team; leave it first'), { status: 409 });
            const { port, name, teamName, email, relay } = (req.body ?? {}) as { port?: number; name?: string; teamName?: string; email?: string; relay?: boolean };
            const patch: Partial<TeamHostSettings> = { enabled: true };
            if (typeof port === 'number' && port > 0 && port < 65536) patch.port = Math.floor(port);
            if (typeof name === 'string' && name.trim()) patch.name = name.trim().slice(0, 64);
            if (typeof teamName === 'string') patch.teamName = teamName.trim().slice(0, 64);
            if (typeof email === 'string') patch.email = email.trim().slice(0, 254);
            if (typeof relay === 'boolean') patch.relay = relay;
            await deps.writeHostSettings(patch);
            res.json({ ...deps.readHostSettings(), ...core.hostStatus(), lanAddresses: lanAddresses(), relay: deps.relayStatus() });
        } catch (err) {
            fail(res, err);
        }
    });

    // The team's display name; an empty one falls back to the organizer's name.
    app.put('/api/team/host/team-name', async (req, res) => {
        try {
            const { teamName } = (req.body ?? {}) as { teamName?: unknown };
            if (typeof teamName !== 'string') return res.status(400).json({ error: 'teamName must be a string' });
            await deps.writeHostSettings({ teamName: teamName.trim().slice(0, 64) });
            if (core.isHosting) core.membersChanged();
            res.json({ ...deps.readHostSettings(), ...core.hostStatus() });
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/host/disable', async (_req, res) => {
        try {
            await deps.writeHostSettings({ enabled: false });
            res.json({ ...deps.readHostSettings(), ...core.hostStatus() });
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/host/invites', (req, res) => {
        try {
            if (!core.isHosting) throw Object.assign(new Error('Enable hosting first'), { status: 409 });
            const { name } = (req.body ?? {}) as { name?: string };
            const invite = svc.createInvite(typeof name === 'string' ? name.trim().slice(0, 64) : undefined);
            const port = core.hostStatus().port;
            // The link people are handed leads through the relay — a LAN
            // address on its own is unreachable from anywhere else. The LAN
            // addresses ride behind the code as a fallback for a member who
            // sits on this network but can't reach the relay from there.
            const relay = deps.relayStatus();
            const lanUrls = lanAddresses().map(ip => `http://${ip}:${port}`);
            const hostUrls = [...(relay.url ? [relay.url] : []), ...lanUrls];
            const reason: TeamInviteReason | null = relay.url
                ? null
                : !relay.enabled
                  ? 'relay_off'
                  : !relay.signedIn
                    ? 'sign_in'
                    : relay.state === 'error'
                      ? 'error'
                      : 'connecting';
            // There is always one string to hand out: without the relay it
            // leads to the first LAN address and only works on this network.
            res.json({ ...invite, hostUrls, link: buildInviteLink(hostUrls, invite.code), viaRelay: !!relay.url, reason, relayError: relay.lastError });
        } catch (err) {
            fail(res, err);
        }
    });

    // Relay: publish the host through relay.alma.now so nobody has to open a
    // port. Needs the organizer's community sign-in (same token as Remote Access).
    app.put('/api/team/host/relay', async (req, res) => {
        try {
            const { enabled } = (req.body ?? {}) as { enabled?: boolean };
            if (typeof enabled !== 'boolean') throw Object.assign(new Error('enabled must be a boolean'), { status: 400 });
            await deps.writeHostSettings({ relay: enabled });
            res.json({ ...deps.readHostSettings(), ...core.hostStatus(), lanAddresses: lanAddresses(), relay: deps.relayStatus() });
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/host/relay/sign-in', (_req, res) => {
        res.json(deps.beginRelaySignIn());
    });

    app.get('/api/team/host/invites', (_req, res) => {
        res.json({ invites: svc.listInvites() });
    });

    // Take back an open invite: its link stops working (Discord: Lifesign).
    app.delete('/api/team/host/invites/:id', (req, res) => {
        try {
            if (!svc.revokeInvite(req.params.id)) throw Object.assign(new Error('No such open invite'), { status: 404 });
            res.json({ ok: true });
        } catch (err) {
            fail(res, err);
        }
    });

    app.get('/api/team/host/members', (_req, res) => {
        const online = new Set(core.hostStatus().connectedMembers);
        res.json({ members: svc.listMembers().map(m => ({ ...m, online: online.has(m.id) })) });
    });

    app.post('/api/team/host/members/:id/revoke', (req, res) => {
        try {
            const member = core.revokeMember(req.params.id);
            if (!member) throw Object.assign(new Error('No such member'), { status: 404 });
            res.json({ member });
        } catch (err) {
            fail(res, err);
        }
    });

    app.post('/api/team/host/channels', (req, res) => {
        try {
            const { name, workspaceId } = (req.body ?? {}) as { name?: string; workspaceId?: string };
            if (typeof name !== 'string' || !name.trim()) throw Object.assign(new Error('name required'), { status: 400 });
            res.json({ channel: core.createChannel(name, typeof workspaceId === 'string' ? workspaceId : undefined) });
        } catch (err) {
            fail(res, err);
        }
    });

    // Share one of the organizer's own threads with the team / take it back.
    app.post('/api/team/host/channels/share', (req, res) => {
        try {
            const { threadId } = (req.body ?? {}) as { threadId?: string };
            if (typeof threadId !== 'string' || !threadId.trim()) throw Object.assign(new Error('threadId required'), { status: 400 });
            res.json({ channel: core.shareThread(threadId.trim()) });
        } catch (err) {
            fail(res, err);
        }
    });

    // Close a discussion without deleting it (or reopen one).
    app.put('/api/team/host/channels/:id/archived', (req, res) => {
        try {
            if (!core.isHosting) throw Object.assign(new Error('Enable hosting first'), { status: 409 });
            const { archived } = (req.body ?? {}) as { archived?: boolean };
            if (typeof archived !== 'boolean') throw Object.assign(new Error('archived required'), { status: 400 });
            res.json({ channel: core.setChannelArchived(req.params.id, archived) });
        } catch (err) {
            fail(res, err);
        }
    });

    app.delete('/api/team/host/channels/:id', (req, res) => {
        try {
            core.unshareThread(req.params.id);
            res.json({ ok: true });
        } catch (err) {
            fail(res, err);
        }
    });
}

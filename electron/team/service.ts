/**
 * 团队主机 (team host) — the host-side ledger.
 *
 * One Alma instance is the venue; other people's Almas connect to it. This
 * module owns the tables that make that possible and nothing else:
 *
 *   team_members   who may talk to the member listener (token = sha256 only)
 *   team_invites   one-shot invite codes minted by the organizer
 *   team_channels  which chat_threads are team channels — the ONLY threads
 *                  the member listener can ever see. A thread not listed here
 *                  does not exist as far as members are concerned, which is
 *                  what keeps the organizer's private chats out of a team API
 *                  even if a route has a bug. `kind` says how a row got here:
 *                  a 'channel' was created for the team; a 'thread' is one of
 *                  the organizer's own chats shared with it (and taken back
 *                  by unregistering).
 *   team_membership the member-side record when THIS instance joined someone
 *                  else's host (single row).
 *   team_audit     append-only log of member actions.
 *
 * See docs/team-workspace-design.md.
 */
import crypto from 'crypto';
import type Database from 'better-sqlite3';
import { databaseService } from '../database-sqlite';

export type TeamRole = 'organizer' | 'member';

export interface TeamMember {
    id: string;
    name: string;
    /** Gravatar identity: sha256 of the lowercased email, computed on the member's machine. Never the email itself. */
    avatar: string | null;
    role: TeamRole;
    status: 'active' | 'revoked';
    invitedAt: string;
    joinedAt: string | null;
    revokedAt: string | null;
    lastSeenAt: string | null;
}

export type TeamChannelKind = 'channel' | 'thread';

export interface TeamChannel {
    threadId: string;
    name: string;
    kind: TeamChannelKind;
    createdAt: string;
    /** Set while the channel is archived: it stays readable, nobody can post, and it sits out of the main list. */
    archivedAt: string | null;
}

export interface TeamMembership {
    hostUrl: string;
    token: string;
    memberId: string;
    name: string;
    /** Kept locally so the person can see which address their avatar comes from; only its hash leaves the machine. */
    email: string;
    avatar: string | null;
    teamName: string;
    joinedAt: string;
}

export interface TeamAuthor {
    memberId: string;
    name: string;
    avatar?: string | null;
}

/** Gravatar's identity for an email: sha256 of the trimmed, lowercased address. Null for no email. */
export function gravatarHash(email: string | null | undefined): string | null {
    const e = (email ?? '').trim().toLowerCase();
    return e ? crypto.createHash('sha256').update(e).digest('hex') : null;
}

export const ORGANIZER_ID = 'organizer';

interface MemberRow {
    id: string;
    name: string;
    avatar: string | null;
    role: TeamRole;
    status: 'active' | 'revoked';
    token_hash: string | null;
    invited_at: string;
    joined_at: string | null;
    revoked_at: string | null;
    last_seen_at: string | null;
}

function db(): Database.Database {
    const sqlite = databaseService.getSqlite();
    if (!sqlite) throw new Error('Database not initialized');
    return sqlite;
}

export function ensureTeamTables(): void {
    const s = db();
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_members (
            id TEXT PRIMARY KEY,
            name TEXT NOT NULL,
            avatar TEXT,
            role TEXT NOT NULL DEFAULT 'member',
            status TEXT NOT NULL DEFAULT 'active',
            token_hash TEXT,
            invited_at TEXT NOT NULL,
            joined_at TEXT,
            revoked_at TEXT,
            last_seen_at TEXT
        )
    `);
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_invites (
            code_hash TEXT PRIMARY KEY,
            name TEXT,
            created_at TEXT NOT NULL,
            expires_at TEXT NOT NULL,
            used_by TEXT,
            used_at TEXT
        )
    `);
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_channels (
            thread_id TEXT PRIMARY KEY,
            name TEXT NOT NULL,
            created_at TEXT NOT NULL
        )
    `);
    // Migration: shared threads (see TeamChannel.kind)
    try {
        s.exec(`ALTER TABLE team_channels ADD COLUMN kind TEXT NOT NULL DEFAULT 'channel'`);
    } catch {
        // column already there
    }
    // Migration: archived channels (see TeamChannel.archivedAt)
    try {
        s.exec(`ALTER TABLE team_channels ADD COLUMN archived_at TEXT`);
    } catch {
        // column already there
    }
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_membership (
            id INTEGER PRIMARY KEY CHECK (id = 1),
            host_url TEXT NOT NULL,
            token TEXT NOT NULL,
            member_id TEXT NOT NULL,
            name TEXT NOT NULL,
            email TEXT NOT NULL DEFAULT '',
            avatar TEXT,
            team_name TEXT NOT NULL DEFAULT '',
            joined_at TEXT NOT NULL
        )
    `);
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_policy (
            id INTEGER PRIMARY KEY CHECK (id = 1),
            data TEXT NOT NULL,
            updated_at TEXT NOT NULL
        )
    `);
    // Migrations — additive columns on tables that shipped before them.
    for (const sql of [
        'ALTER TABLE team_members ADD COLUMN avatar TEXT',
        "ALTER TABLE team_membership ADD COLUMN email TEXT NOT NULL DEFAULT ''",
        'ALTER TABLE team_membership ADD COLUMN avatar TEXT',
    ]) {
        try {
            s.exec(sql);
        } catch {
            /* already there */
        }
    }
    s.exec(`
        CREATE TABLE IF NOT EXISTS team_audit (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            ts TEXT NOT NULL,
            actor TEXT NOT NULL,
            action TEXT NOT NULL,
            detail TEXT
        )
    `);
}

const sha256 = (s: string) => crypto.createHash('sha256').update(s).digest('hex');
const now = () => new Date().toISOString();

function rowToMember(r: MemberRow): TeamMember {
    return {
        id: r.id,
        name: r.name,
        avatar: r.avatar ?? null,
        role: r.role,
        status: r.status,
        invitedAt: r.invited_at,
        joinedAt: r.joined_at,
        revokedAt: r.revoked_at,
        lastSeenAt: r.last_seen_at,
    };
}

export function audit(actor: string, action: string, detail?: Record<string, unknown>): void {
    try {
        db()
            .prepare('INSERT INTO team_audit (ts, actor, action, detail) VALUES (?, ?, ?, ?)')
            .run(now(), actor, action, detail ? JSON.stringify(detail) : null);
    } catch (err) {
        console.warn('[Team] audit write failed:', err);
    }
}

// ---------------------------------------------------------------- invites

/** Mint a one-shot invite code. The code itself is returned exactly once. */
/**
 * Mint a one-shot invite code. The code itself is returned exactly once; `id`
 * is its hash, which names the invite for listing and revoking without
 * handing the code out again.
 */
export function createInvite(name?: string, ttlMs = 7 * 24 * 3600_000): { id: string; code: string; expiresAt: string } {
    const code = crypto.randomBytes(9).toString('base64url'); // 12 chars, easy to paste
    const expiresAt = new Date(Date.now() + ttlMs).toISOString();
    const id = sha256(code);
    db().prepare('INSERT INTO team_invites (code_hash, name, created_at, expires_at) VALUES (?, ?, ?, ?)').run(id, name ?? null, now(), expiresAt);
    audit(ORGANIZER_ID, 'invite.create', { name: name ?? null, expiresAt });
    return { id, code, expiresAt };
}

export function listInvites(): Array<{ id: string; name: string | null; createdAt: string; expiresAt: string; usedBy: string | null; usedAt: string | null }> {
    const rows = db().prepare('SELECT code_hash, name, created_at, expires_at, used_by, used_at FROM team_invites ORDER BY created_at DESC').all() as Array<{
        code_hash: string;
        name: string | null;
        created_at: string;
        expires_at: string;
        used_by: string | null;
        used_at: string | null;
    }>;
    return rows.map(r => ({ id: r.code_hash, name: r.name, createdAt: r.created_at, expiresAt: r.expires_at, usedBy: r.used_by, usedAt: r.used_at }));
}

/**
 * Take back an invite nobody has used yet: its link stops working at once
 * (redeeming answers "Invalid invite code"). A used invite is left alone;
 * that person is revoked as a member instead. False when there was no such
 * open invite.
 */
export function revokeInvite(id: string): boolean {
    const r = db().prepare('DELETE FROM team_invites WHERE code_hash = ? AND used_by IS NULL').run(id);
    if (r.changes > 0) audit(ORGANIZER_ID, 'invite.revoke', { id: id.slice(0, 12) });
    return r.changes > 0;
}

/**
 * Turn an invite code into a member + bearer token. The token is returned
 * exactly once; only its hash is stored.
 */
export function redeemInvite(code: string, requestedName: string, avatar: string | null = null): { token: string; member: TeamMember } {
    const s = db();
    const row = s.prepare('SELECT * FROM team_invites WHERE code_hash = ?').get(sha256(code)) as
        | { code_hash: string; name: string | null; expires_at: string; used_by: string | null }
        | undefined;
    if (!row) throw Object.assign(new Error('Invalid invite code'), { status: 403 });
    if (row.used_by) throw Object.assign(new Error('Invite code already used'), { status: 403 });
    if (row.expires_at < now()) throw Object.assign(new Error('Invite code expired'), { status: 403 });

    const name = (requestedName || row.name || '').trim().slice(0, 64) || 'member';
    const id = `m_${crypto.randomBytes(6).toString('hex')}`;
    const token = `alma_tm_${crypto.randomBytes(24).toString('hex')}`;
    const ts = now();
    const tx = s.transaction(() => {
        s.prepare('INSERT INTO team_members (id, name, avatar, role, status, token_hash, invited_at, joined_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)').run(
            id,
            name,
            avatar,
            'member',
            'active',
            sha256(token),
            ts,
            ts
        );
        s.prepare('UPDATE team_invites SET used_by = ?, used_at = ? WHERE code_hash = ?').run(id, ts, row.code_hash);
    });
    tx.immediate();
    audit(id, 'member.join', { name });
    const member = s.prepare('SELECT * FROM team_members WHERE id = ?').get(id) as MemberRow;
    return { token, member: rowToMember(member) };
}

// ---------------------------------------------------------------- members

export function authenticateToken(token: string | undefined | null): TeamMember | null {
    if (!token || !token.startsWith('alma_tm_')) return null;
    const row = db().prepare("SELECT * FROM team_members WHERE token_hash = ? AND status = 'active'").get(sha256(token)) as MemberRow | undefined;
    return row ? rowToMember(row) : null;
}

export function touchMember(id: string): void {
    try {
        db().prepare('UPDATE team_members SET last_seen_at = ? WHERE id = ?').run(now(), id);
    } catch {
        /* cosmetic */
    }
}

export function listMembers(): TeamMember[] {
    const rows = db().prepare('SELECT * FROM team_members ORDER BY invited_at ASC').all() as MemberRow[];
    return rows.map(rowToMember);
}

export function getMember(id: string): TeamMember | null {
    const row = db().prepare('SELECT * FROM team_members WHERE id = ?').get(id) as MemberRow | undefined;
    return row ? rowToMember(row) : null;
}

/** A member changed their name or avatar on their own machine. */
export function updateMemberProfile(id: string, patch: { name?: string; avatar?: string | null }): TeamMember | null {
    const s = db();
    if (patch.name !== undefined) s.prepare('UPDATE team_members SET name = ? WHERE id = ?').run(patch.name, id);
    if (patch.avatar !== undefined) s.prepare('UPDATE team_members SET avatar = ? WHERE id = ?').run(patch.avatar, id);
    return getMember(id);
}

export function revokeMember(id: string): TeamMember | null {
    const s = db();
    s.prepare("UPDATE team_members SET status = 'revoked', revoked_at = ?, token_hash = NULL WHERE id = ? AND status = 'active'").run(now(), id);
    audit(ORGANIZER_ID, 'member.revoke', { id });
    return getMember(id);
}

// ---------------------------------------------------------------- channels

interface ChannelRow {
    thread_id: string;
    name: string;
    kind: string;
    created_at: string;
    archived_at: string | null;
}

function toChannel(r: ChannelRow): TeamChannel {
    return {
        threadId: r.thread_id,
        name: r.name,
        kind: r.kind === 'thread' ? 'thread' : 'channel',
        createdAt: r.created_at,
        archivedAt: r.archived_at ?? null,
    };
}

export function listChannels(): TeamChannel[] {
    const rows = db().prepare('SELECT thread_id, name, kind, created_at, archived_at FROM team_channels ORDER BY created_at ASC').all() as ChannelRow[];
    return rows.map(toChannel);
}

export function getChannel(threadId: string): TeamChannel | null {
    const r = db().prepare('SELECT thread_id, name, kind, created_at, archived_at FROM team_channels WHERE thread_id = ?').get(threadId) as
        | ChannelRow
        | undefined;
    return r ? toChannel(r) : null;
}

/** Archive (or reopen) a channel. The history stays; posting stops until it is reopened. */
export function setChannelArchived(threadId: string, archived: boolean): TeamChannel | null {
    db()
        .prepare('UPDATE team_channels SET archived_at = ? WHERE thread_id = ?')
        .run(archived ? now() : null, threadId);
    audit(ORGANIZER_ID, archived ? 'channel.archive' : 'channel.unarchive', { threadId });
    return getChannel(threadId);
}

export function isTeamChannel(threadId: string): boolean {
    return !!db().prepare('SELECT 1 FROM team_channels WHERE thread_id = ?').get(threadId);
}

/** Register an existing thread as a team channel. Creating the thread is the caller's job. */
export function registerChannel(threadId: string, name: string, kind: TeamChannelKind = 'channel'): TeamChannel {
    db().prepare('INSERT OR REPLACE INTO team_channels (thread_id, name, kind, created_at) VALUES (?, ?, ?, ?)').run(threadId, name, kind, now());
    audit(ORGANIZER_ID, kind === 'thread' ? 'thread.share' : 'channel.create', { threadId, name });
    return getChannel(threadId)!;
}

/**
 * Whether a gallery-cache file is part of a team channel's history — the
 * only files the member listener will ever hand out. `name` is a bare
 * basename; the caller has already rejected anything with a path in it.
 */
const teamFileMemo = new Set<string>();
export function isTeamFile(name: string): boolean {
    if (teamFileMemo.has(name)) return true;
    const hit = db()
        .prepare(
            `SELECT 1 FROM chat_messages
             WHERE thread_id IN (SELECT thread_id FROM team_channels)
               AND instr(message, ?) > 0
             LIMIT 1`
        )
        .get(`/api/gallery/cache/${name}`);
    if (hit) {
        if (teamFileMemo.size > 2000) teamFileMemo.clear();
        teamFileMemo.add(name);
        return true;
    }
    return false;
}

export function unregisterChannel(threadId: string, kind: TeamChannelKind = 'channel'): void {
    db().prepare('DELETE FROM team_channels WHERE thread_id = ?').run(threadId);
    audit(ORGANIZER_ID, kind === 'thread' ? 'thread.unshare' : 'channel.remove', { threadId });
}

// ---------------------------------------------------------------- membership (member side)

export function getMembership(): TeamMembership | null {
    const r = db().prepare('SELECT * FROM team_membership WHERE id = 1').get() as
        | {
              host_url: string;
              token: string;
              member_id: string;
              name: string;
              email: string | null;
              avatar: string | null;
              team_name: string;
              joined_at: string;
          }
        | undefined;
    if (!r) return null;
    return {
        hostUrl: r.host_url,
        token: r.token,
        memberId: r.member_id,
        name: r.name,
        email: r.email ?? '',
        avatar: r.avatar ?? null,
        teamName: r.team_name,
        joinedAt: r.joined_at,
    };
}

export function setMembership(m: TeamMembership | null): void {
    const s = db();
    if (!m) {
        s.prepare('DELETE FROM team_membership WHERE id = 1').run();
        return;
    }
    s.prepare(
        'INSERT OR REPLACE INTO team_membership (id, host_url, token, member_id, name, email, avatar, team_name, joined_at) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)'
    ).run(m.hostUrl, m.token, m.memberId, m.name, m.email, m.avatar, m.teamName, m.joinedAt);
}

// ---------------------------------------------------------------- policy

/**
 * 团队 Alma 参与策略 (docs/team-workspace-design.md). One row, organizer-owned;
 * members can read it (their composer shows the mode and the topics).
 *
 *   silent      never answers a member — not even @alma. The organizer can
 *               still call it from the host (it is their model).
 *   on_mention  answers when addressed: @alma in the text, or ask_team_alma. (default)
 *   topics      on_mention, plus any submission that names one of `topics`.
 *
 * `rate` caps how often it answers MEMBERS (per member / per channel, per
 * hour); the organizer is never rate-limited. Missing = unlimited.
 */
export type TeamAlmaMode = 'silent' | 'on_mention' | 'topics';

export interface TeamPolicy {
    mode: TeamAlmaMode;
    /** `alma://…` refs or plain keywords; offered to members as @ candidates. */
    topics: string[];
    rate: { perMember: number | null; perChannel: number | null };
    updatedAt: string | null;
}

export const TEAM_ALMA_MODES: readonly TeamAlmaMode[] = ['silent', 'on_mention', 'topics'];
const MAX_TOPICS = 50;
const MAX_TOPIC_CHARS = 200;

export const DEFAULT_TEAM_POLICY: TeamPolicy = { mode: 'on_mention', topics: [], rate: { perMember: null, perChannel: null }, updatedAt: null };

function normalizeRate(v: unknown): number | null {
    if (v === null || v === undefined || v === '') return null;
    const n = typeof v === 'number' ? v : Number(v);
    if (!Number.isFinite(n) || n <= 0) return null;
    return Math.min(10_000, Math.floor(n));
}

function normalizePolicy(raw: unknown): TeamPolicy {
    const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
    const mode = TEAM_ALMA_MODES.includes(r.mode as TeamAlmaMode) ? (r.mode as TeamAlmaMode) : DEFAULT_TEAM_POLICY.mode;
    const seen = new Set<string>();
    const topics: string[] = [];
    for (const t of Array.isArray(r.topics) ? r.topics : []) {
        if (typeof t !== 'string') continue;
        const v = t.trim().slice(0, MAX_TOPIC_CHARS);
        if (!v || seen.has(v.toLowerCase())) continue;
        seen.add(v.toLowerCase());
        topics.push(v);
        if (topics.length >= MAX_TOPICS) break;
    }
    const rate = (r.rate && typeof r.rate === 'object' ? r.rate : {}) as Record<string, unknown>;
    return {
        mode,
        topics,
        rate: { perMember: normalizeRate(rate.perMember), perChannel: normalizeRate(rate.perChannel) },
        updatedAt: typeof r.updatedAt === 'string' ? r.updatedAt : null,
    };
}

export function getPolicy(): TeamPolicy {
    const row = db().prepare('SELECT data, updated_at FROM team_policy WHERE id = 1').get() as { data: string; updated_at: string } | undefined;
    if (!row) return DEFAULT_TEAM_POLICY;
    try {
        return normalizePolicy({ ...JSON.parse(row.data), updatedAt: row.updated_at });
    } catch {
        return DEFAULT_TEAM_POLICY;
    }
}

/** Merge `patch` over the stored policy; unknown modes / bad numbers fall back rather than throw. */
export function setPolicy(patch: Partial<Pick<TeamPolicy, 'mode' | 'topics' | 'rate'>>): TeamPolicy {
    const current = getPolicy();
    const merged = normalizePolicy({
        mode: patch.mode ?? current.mode,
        topics: patch.topics ?? current.topics,
        rate: { ...current.rate, ...(patch.rate ?? {}) },
    });
    const ts = now();
    db()
        .prepare(
            `INSERT INTO team_policy (id, data, updated_at) VALUES (1, ?, ?)
             ON CONFLICT(id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`
        )
        .run(JSON.stringify({ mode: merged.mode, topics: merged.topics, rate: merged.rate }), ts);
    audit(ORGANIZER_ID, 'policy.update', { mode: merged.mode, topics: merged.topics.length, rate: merged.rate });
    return { ...merged, updatedAt: ts };
}

/** `@alma` anywhere a mention can start (line start, whitespace, punctuation). */
export function mentionsTeamAlma(text: string): boolean {
    return /(^|[\s(（,，:：])@alma\b/i.test(text);
}

/** A topic hits when the submission contains it verbatim (case-insensitive) — an `alma://` ref inside `@[…](alma://…)` included. */
export function matchedTopic(text: string, topics: string[]): string | null {
    const hay = text.toLowerCase();
    for (const t of topics) if (t && hay.includes(t.toLowerCase())) return t;
    return null;
}

export type TeamAlmaVerdict =
    | { answer: true; reason: 'asked' | 'mention' | 'topic' }
    | { answer: false; reason: 'not_addressed' | 'silent' | 'rate_member' | 'rate_channel' };

/** Answers the team's Alma gave MEMBERS in the trailing hour (`alma.answer` audit rows; the organizer's own don't count). */
function answersInLastHour(where: { memberId?: string; threadId?: string }): number {
    const since = new Date(Date.now() - 3600_000).toISOString();
    if (where.memberId) {
        const r = db()
            .prepare(`SELECT COUNT(*) AS n FROM team_audit WHERE action = 'alma.answer' AND ts > ? AND json_extract(detail, '$.memberId') = ?`)
            .get(since, where.memberId) as { n: number };
        return r.n;
    }
    const r = db()
        .prepare(
            `SELECT COUNT(*) AS n FROM team_audit
             WHERE action = 'alma.answer' AND ts > ? AND json_extract(detail, '$.threadId') = ? AND json_extract(detail, '$.memberId') != ?`
        )
        .get(since, where.threadId, ORGANIZER_ID) as { n: number };
    return r.n;
}

/**
 * Whether the team's Alma answers this submission. Decided on the host, once,
 * from the stored policy — the same for a member over the network and the
 * organizer on loopback, except that the organizer is never silenced or
 * rate-limited (it is their machine and their key).
 */
export function decideTeamAlma(
    input: { text: string; askTeamAlma: boolean; author: TeamAuthor; threadId: string },
    policy: TeamPolicy = getPolicy()
): TeamAlmaVerdict {
    const organizer = input.author.memberId === ORGANIZER_ID;
    const addressed: TeamAlmaVerdict['reason'] | null = input.askTeamAlma ? 'asked' : mentionsTeamAlma(input.text) ? 'mention' : null;
    const topic = policy.mode === 'topics' && matchedTopic(input.text, policy.topics) ? 'topic' : null;
    const reason = addressed ?? topic;
    if (!reason) return { answer: false, reason: 'not_addressed' };
    if (organizer) return { answer: true, reason };
    if (policy.mode === 'silent') return { answer: false, reason: 'silent' };
    if (policy.rate.perMember !== null && answersInLastHour({ memberId: input.author.memberId }) >= policy.rate.perMember) {
        return { answer: false, reason: 'rate_member' };
    }
    if (policy.rate.perChannel !== null && answersInLastHour({ threadId: input.threadId }) >= policy.rate.perChannel) {
        return { answer: false, reason: 'rate_channel' };
    }
    return { answer: true, reason };
}

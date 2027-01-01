// share.alma.now — Cloudflare Worker for Alma shareable HTML artifact cards.
//
// Security model:
// - Public viewer shell (/s/:slug) renders minimal UI chrome + OG meta tags +
//   <iframe src="/raw/:slug" sandbox="allow-scripts allow-forms allow-popups
//   allow-popups-to-escape-sandbox allow-downloads"> (NO allow-same-origin).
// - /raw/:slug enforces HTTP Content-Security-Policy: sandbox ... (without
//   allow-same-origin), so even direct navigation isolates untrusted HTML in a
//   unique opaque `null` origin.
// - /a/:slug/:asset serves immutable static media from R2 with CORS * and
//   nosniff; SVG assets additionally carry CSP sandbox; default-src 'none'.
// - Passcode-protected shares (visibility === 'passcode') gate /s/:slug,
//   /raw/:slug, and /a/:slug/* behind an HMAC-signed HttpOnly cookie
//   (`alma_pass_<slug>`) and store only salted PBKDF2-HMAC-SHA256 hashes in D1.
// - Ownership is enforced via verified Alma Account HS256 JWT (via
//   RELAY_TOKEN_SECRET or same-account COMMUNITY_API RPC Service Binding)
//   and/or per-share 256-bit ownerToken stored as SHA-256 in D1.

const SCHEMA_VERSION = 2;
const MAX_HTML_BYTES = 2 * 1024 * 1024;
const MAX_BUNDLE_BYTES = 15 * 1024 * 1024;
const MAX_ASSETS = 32;
const MAX_ACTIVE_PER_ACCOUNT = 200;
const MAX_STORAGE_BYTES_PER_ACCOUNT = 500 * 1024 * 1024;
const PUBLISH_RATE_LIMIT_PER_MIN = 20;
const REPORT_RATE_LIMIT_PER_MIN = 10;
const UNLOCK_RATE_LIMIT_PER_MIN = 20;
const RATE_WINDOW_SEC = 60;
const PASSCODE_PBKDF2_ITERATIONS = 100000;
const PASSCODE_COOKIE_MAX_AGE = 86400;
const PASSCODE_ASSET_TOKEN_MAX_AGE = 3600;
const MAX_PASSCODE_LENGTH = 128;
const FALLBACK_OG_IMAGE = 'https://alma.now/assets/og-alma.png';
const RELAY_AUDIENCE = 'alma-relay';

const ALLOWED_ASSET_MIME = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  svg: 'image/svg+xml',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  m4a: 'audio/mp4',
  mp4: 'video/mp4',
  webm: 'video/webm',
  json: 'application/json',
  csv: 'text/csv; charset=utf-8',
  woff2: 'font/woff2',
  woff: 'font/woff',
  ttf: 'font/ttf',
};

const SLUG_ALPHABET = 'abcdefghijkmnopqrstuvwxyz23456789';
const enc = new TextEncoder();

function json(data, status = 200, extraHeaders = {}) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'no-store',
      ...extraHeaders,
    },
  });
}

function htmlResp(body, status = 200, extraHeaders = {}) {
  return new Response(body, {
    status,
    headers: {
      'content-type': 'text/html; charset=utf-8',
      'x-content-type-options': 'nosniff',
      'referrer-policy': 'no-referrer',
      'x-robots-tag': 'noindex, nofollow',
      ...extraHeaders,
    },
  });
}

function escapeHtml(s) {
  return String(s || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeJsonForScript(v) {
  return JSON.stringify(v)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026');
}

function escapeRegExp(s) {
  return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function bytesToHex(bytes) {
  return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
}

function b64urlEncode(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function b64urlDecode(str) {
  const pad = str.length % 4 === 0 ? '' : '='.repeat(4 - (str.length % 4));
  const bin = atob(str.replace(/-/g, '+').replace(/_/g, '/') + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

async function sha256Hex(input) {
  const bytes = typeof input === 'string' ? enc.encode(input) : input;
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  return bytesToHex(new Uint8Array(digest));
}

function safeEqual(a, b) {
  const sa = String(a || '');
  const sb = String(b || '');
  if (sa.length !== sb.length || sa.length === 0) return false;
  let diff = 0;
  for (let i = 0; i < sa.length; i++) diff |= sa.charCodeAt(i) ^ sb.charCodeAt(i);
  return diff === 0;
}

function randomHex(byteLen = 32) {
  const bytes = new Uint8Array(byteLen);
  crypto.getRandomValues(bytes);
  return bytesToHex(bytes);
}

function randomSlug(len = 9) {
  const bytes = new Uint8Array(len);
  crypto.getRandomValues(bytes);
  let out = '';
  for (let i = 0; i < len; i++) out += SLUG_ALPHABET[bytes[i] % SLUG_ALPHABET.length];
  return out;
}

function randomToken() {
  return randomHex(32);
}

function validSlug(s) {
  return /^[a-zA-Z0-9_-]{4,32}$/.test(String(s || ''));
}

function validAssetName(name) {
  if (!name || name.length > 160 || name.includes('..') || name.includes('/') || name.includes('\\')) return false;
  return /^[a-zA-Z0-9._-]+$/.test(name);
}

function assetMime(name) {
  const dot = name.lastIndexOf('.');
  if (dot < 0) return null;
  const ext = name.slice(dot + 1).toLowerCase();
  return ALLOWED_ASSET_MIME[ext] || null;
}

function clientIp(req) {
  const cfIp = String(req.headers.get('cf-connecting-ip') || '').trim();
  if (cfIp) return cfIp.slice(0, 64);
  const xff = String(req.headers.get('x-forwarded-for') || '').split(',')[0].trim();
  if (xff) return xff.slice(0, 64);
  return 'unknown';
}

function parseCookies(req) {
  const map = new Map();
  const header = String(req.headers.get('cookie') || '');
  if (!header) return map;
  for (const part of header.split(';')) {
    const idx = part.indexOf('=');
    if (idx <= 0) continue;
    const k = part.slice(0, idx).trim();
    const v = part.slice(idx + 1).trim();
    if (k) map.set(k, v);
  }
  return map;
}

function passcodeCookieName(slug) {
  return `alma_pass_${slug}`;
}

async function derivePasscodeHex(passcode, salt, iterations) {
  const keyMaterial = await crypto.subtle.importKey('raw', enc.encode(passcode), 'PBKDF2', false, ['deriveBits']);
  const bits = await crypto.subtle.deriveBits(
    {
      name: 'PBKDF2',
      salt: enc.encode(salt),
      iterations,
      hash: 'SHA-256',
    },
    keyMaterial,
    256
  );
  return bytesToHex(new Uint8Array(bits));
}

export async function hashPasscode(passcode) {
  const salt = randomHex(16);
  const derived = await derivePasscodeHex(passcode, salt, PASSCODE_PBKDF2_ITERATIONS);
  return {
    visibility: 'passcode',
    passcode_hash: `pbkdf2_sha256:${PASSCODE_PBKDF2_ITERATIONS}:${derived}`,
    passcode_salt: salt,
  };
}

export async function verifyPasscode(passcode, row) {
  if (!row || row.visibility !== 'passcode' || !row.passcode_hash || !row.passcode_salt) return false;
  if (typeof passcode !== 'string' || passcode.length === 0 || passcode.length > MAX_PASSCODE_LENGTH) return false;
  const parts = String(row.passcode_hash).split(':');
  if (parts.length !== 3 || parts[0] !== 'pbkdf2_sha256') return false;
  const iterations = Number(parts[1]);
  const expectedHex = parts[2];
  if (!Number.isInteger(iterations) || iterations < 1 || iterations > PASSCODE_PBKDF2_ITERATIONS || !expectedHex) {
    return false;
  }
  try {
    const derived = await derivePasscodeHex(passcode, row.passcode_salt, iterations);
    return safeEqual(derived, expectedHex);
  } catch {
    return false;
  }
}

function cookieSecretForRow(env, row) {
  const serverSecret = String(env.COOKIE_SIGNING_SECRET || env.RELAY_TOKEN_SECRET || env.SELF_HOST_API_KEY || '');
  return `${serverSecret}|${row.owner_token_hash || ''}|${row.passcode_salt || ''}|${row.passcode_hash || ''}`;
}

async function signPasscodeToken(env, row, scope = 'cookie', ttlSec = PASSCODE_COOKIE_MAX_AGE, nowMs = Date.now()) {
  const exp = Math.floor(nowMs / 1000) + ttlSec;
  const payload = `v1:${scope}:${row.slug}:${exp}`;
  const key = await crypto.subtle.importKey(
    'raw',
    enc.encode(cookieSecretForRow(env, row)),
    { name: 'HMAC', hash: 'SHA-256' },
    false,
    ['sign']
  );
  const sig = new Uint8Array(await crypto.subtle.sign('HMAC', key, enc.encode(payload)));
  return `${exp}.${b64urlEncode(sig)}`;
}

async function verifyPasscodeToken(token, env, row, scope = 'cookie', nowMs = Date.now()) {
  try {
    const raw = String(token || '').trim();
    const dot = raw.indexOf('.');
    if (dot <= 0 || dot >= raw.length - 1) return false;
    const expStr = raw.slice(0, dot);
    const sigStr = raw.slice(dot + 1);
    if (!/^\d+$/.test(expStr)) return false;
    const exp = Number(expStr);
    if (!Number.isFinite(exp) || exp <= Math.floor(nowMs / 1000)) return false;
    const payload = `v1:${scope}:${row.slug}:${expStr}`;
    const key = await crypto.subtle.importKey(
      'raw',
      enc.encode(cookieSecretForRow(env, row)),
      { name: 'HMAC', hash: 'SHA-256' },
      false,
      ['verify']
    );
    return await crypto.subtle.verify('HMAC', key, b64urlDecode(sigStr), enc.encode(payload));
  } catch {
    return false;
  }
}

async function hasValidPasscodeCookie(req, env, row, nowMs = Date.now()) {
  const val = parseCookies(req).get(passcodeCookieName(row.slug));
  if (!val) return false;
  return verifyPasscodeToken(val, env, row, 'cookie', nowMs);
}

function rowVisibility(row) {
  return row && row.visibility === 'passcode' ? 'passcode' : 'unlisted';
}

export async function verifyRelayToken(token, secret) {
  try {
    const parts = String(token || '').split('.');
    if (parts.length !== 3) return null;
    const key = await crypto.subtle.importKey('raw', enc.encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['verify']);
    const ok = await crypto.subtle.verify('HMAC', key, b64urlDecode(parts[2]), enc.encode(`${parts[0]}.${parts[1]}`));
    if (!ok) return null;
    const header = JSON.parse(new TextDecoder().decode(b64urlDecode(parts[0])));
    if (header.alg !== 'HS256') return null;
    const claims = JSON.parse(new TextDecoder().decode(b64urlDecode(parts[1])));
    if (claims.aud !== RELAY_AUDIENCE) return null;
    if (typeof claims.exp === 'number' && claims.exp < Math.floor(Date.now() / 1000)) return null;
    if (!claims.sub) return null;
    return claims;
  } catch {
    return null;
  }
}

const schemaInitByDb = new WeakMap();

async function runSchemaMigrations(db) {
  await db.prepare(`
    CREATE TABLE IF NOT EXISTS _schema_migrations (
      id INTEGER PRIMARY KEY,
      name TEXT NOT NULL,
      applied_at TEXT NOT NULL
    )
  `).run();

  const existingRes = await db.prepare('SELECT id FROM _schema_migrations').all();
  const applied = new Set((existingRes?.results || []).map((r) => Number(r.id)));
  const nowIso = new Date().toISOString();

  if (!applied.has(1)) {
    await db.prepare(`
      CREATE TABLE IF NOT EXISTS shares (
        slug TEXT PRIMARY KEY,
        owner_sub TEXT NOT NULL DEFAULT '',
        owner_token_hash TEXT NOT NULL,
        title TEXT NOT NULL DEFAULT '',
        description TEXT NOT NULL DEFAULT '',
        cover_asset TEXT NOT NULL DEFAULT '',
        content_hash TEXT NOT NULL DEFAULT '',
        asset_manifest TEXT NOT NULL DEFAULT '[]',
        total_bytes INTEGER NOT NULL DEFAULT 0,
        view_count INTEGER NOT NULL DEFAULT 0,
        expires_at TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revoked_at TEXT NOT NULL DEFAULT ''
      )
    `).run();
    await db.prepare('CREATE INDEX IF NOT EXISTS idx_shares_owner ON shares(owner_sub)').run();
    await db.prepare('CREATE INDEX IF NOT EXISTS idx_shares_expires ON shares(expires_at)').run();
    await db.prepare('INSERT OR IGNORE INTO _schema_migrations (id, name, applied_at) VALUES (?, ?, ?)')
      .bind(1, '0001_init', nowIso)
      .run();
  }

  if (!applied.has(2)) {
    const infoRes = await db.prepare('PRAGMA table_info(shares)').all();
    const cols = new Set((infoRes?.results || []).map((c) => String(c.name || '')));
    const alterCols = [
      ['visibility', "ALTER TABLE shares ADD COLUMN visibility TEXT NOT NULL DEFAULT 'unlisted'"],
      ['passcode_hash', "ALTER TABLE shares ADD COLUMN passcode_hash TEXT NOT NULL DEFAULT ''"],
      ['passcode_salt', "ALTER TABLE shares ADD COLUMN passcode_salt TEXT NOT NULL DEFAULT ''"],
    ];
    for (const [colName, ddl] of alterCols) {
      if (!cols.has(colName)) {
        try {
          await db.prepare(ddl).run();
        } catch (err) {
          const msg = String(err?.message || err || '').toLowerCase();
          if (!msg.includes('duplicate column')) throw err;
        }
      }
    }
    await db.prepare(`
      CREATE TABLE IF NOT EXISTS rate_limits (
        bucket_key TEXT PRIMARY KEY,
        count INTEGER NOT NULL DEFAULT 0,
        window_start INTEGER NOT NULL
      )
    `).run();
    await db.prepare('CREATE INDEX IF NOT EXISTS idx_rate_limits_window ON rate_limits(window_start)').run();
    await db.prepare(`
      CREATE TABLE IF NOT EXISTS abuse_reports (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        slug TEXT NOT NULL,
        reason TEXT NOT NULL,
        details TEXT NOT NULL DEFAULT '',
        reporter_ip_hash TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL
      )
    `).run();
    await db.prepare('CREATE INDEX IF NOT EXISTS idx_abuse_reports_slug ON abuse_reports(slug)').run();
    await db.prepare('CREATE INDEX IF NOT EXISTS idx_abuse_reports_created ON abuse_reports(created_at)').run();
    await db.prepare('INSERT OR IGNORE INTO _schema_migrations (id, name, applied_at) VALUES (?, ?, ?)')
      .bind(2, '0002_hardening', nowIso)
      .run();
  }
}

export async function ensureSchema(db) {
  if (!db) return;
  let pending = schemaInitByDb.get(db);
  if (!pending) {
    pending = runSchemaMigrations(db).catch((err) => {
      schemaInitByDb.delete(db);
      throw err;
    });
    schemaInitByDb.set(db, pending);
  }
  await pending;
}

function hasAccountVerifier(env) {
  return Boolean(
    env.RELAY_TOKEN_SECRET ||
    (env.COMMUNITY_API && typeof env.COMMUNITY_API.verify === 'function')
  );
}

export async function verifyAccountToken(token, env) {
  if (!token) return null;
  if (env.RELAY_TOKEN_SECRET) {
    return verifyRelayToken(token, env.RELAY_TOKEN_SECRET);
  }
  if (env.COMMUNITY_API && typeof env.COMMUNITY_API.verify === 'function') {
    try {
      const claims = await env.COMMUNITY_API.verify(token);
      if (claims && typeof claims.sub === 'string' && claims.sub) {
        return claims;
      }
    } catch {
      return null;
    }
  }
  return null;
}

function bearerOf(req) {
  return String(req.headers.get('authorization') || '').replace(/^Bearer\s+/i, '').trim();
}

async function authorizePublish(req, env) {
  const bearer = bearerOf(req);
  if (env.SELF_HOST_API_KEY) {
    if (!safeEqual(bearer, env.SELF_HOST_API_KEY)) {
      return { ok: false, status: 401, error: 'Invalid API key' };
    }
    return { ok: true, ownerSub: 'self-host' };
  }
  const verifierReady = hasAccountVerifier(env);
  if (verifierReady && bearer) {
    const claims = await verifyAccountToken(bearer, env);
    if (claims) return { ok: true, ownerSub: String(claims.sub) };
    if (env.REQUIRE_ACCOUNT_AUTH === '1') {
      return { ok: false, status: 401, error: 'Valid Alma account token required' };
    }
  } else if (env.REQUIRE_ACCOUNT_AUTH === '1') {
    if (!verifierReady) {
      return { ok: false, status: 503, error: 'Account authentication is required but not configured' };
    }
    return { ok: false, status: 401, error: 'Sign in with your Alma account to share web pages' };
  }
  return { ok: true, ownerSub: '' };
}

async function authorizeOwner(req, env, row) {
  const ownerToken = String(req.headers.get('x-alma-owner-token') || '').trim();
  if (ownerToken && row.owner_token_hash) {
    const hash = await sha256Hex(ownerToken);
    if (safeEqual(hash, row.owner_token_hash)) return true;
  }
  const bearer = bearerOf(req);
  if (env.SELF_HOST_API_KEY && safeEqual(bearer, env.SELF_HOST_API_KEY)) return true;
  if (hasAccountVerifier(env) && bearer && row.owner_sub) {
    const claims = await verifyAccountToken(bearer, env);
    if (claims && String(claims.sub) === row.owner_sub) return true;
  }
  return false;
}

async function checkRateLimit(env, bucketKey, limit, windowSec = RATE_WINDOW_SEC, nowMs = Date.now()) {
  const windowStart = Math.floor(nowMs / (windowSec * 1000)) * windowSec;
  const row = await env.SHARES_DB.prepare(`
    INSERT INTO rate_limits (bucket_key, count, window_start)
    VALUES (?, 1, ?)
    ON CONFLICT(bucket_key) DO UPDATE SET
      count = CASE WHEN rate_limits.window_start = excluded.window_start THEN rate_limits.count + 1 ELSE 1 END,
      window_start = excluded.window_start
    RETURNING count
  `).bind(bucketKey, windowStart).first();
  const count = Number(row?.count || 1);
  const retryAfter = Math.max(1, windowStart + windowSec - Math.floor(nowMs / 1000));
  return { allowed: count <= limit, count, limit, retryAfter };
}

async function enforcePublishRateLimit(req, env, ownerSub) {
  const ip = clientIp(req);
  const ipRes = await checkRateLimit(env, `pub:ip:${ip}`, PUBLISH_RATE_LIMIT_PER_MIN, RATE_WINDOW_SEC);
  if (!ipRes.allowed) {
    return json(
      { error: `Rate limit exceeded (max ${PUBLISH_RATE_LIMIT_PER_MIN} publishes/min)` },
      429,
      { 'retry-after': String(ipRes.retryAfter) }
    );
  }
  if (ownerSub) {
    const subRes = await checkRateLimit(env, `pub:sub:${ownerSub}`, PUBLISH_RATE_LIMIT_PER_MIN, RATE_WINDOW_SEC);
    if (!subRes.allowed) {
      return json(
        { error: `Account rate limit exceeded (max ${PUBLISH_RATE_LIMIT_PER_MIN} publishes/min)` },
        429,
        { 'retry-after': String(subRes.retryAfter) }
      );
    }
  }
  return null;
}

async function checkAccountQuota(env, ownerSub, incomingBytes, excludeSlug = '') {
  if (!ownerSub) return null;
  const nowIso = new Date().toISOString();
  let quotaRow;
  if (excludeSlug) {
    quotaRow = await env.SHARES_DB.prepare(
      "SELECT COUNT(*) AS cnt, COALESCE(SUM(total_bytes), 0) AS used_bytes FROM shares WHERE owner_sub = ? AND revoked_at = '' AND slug != ? AND (expires_at = '' OR expires_at > ?)"
    ).bind(ownerSub, excludeSlug, nowIso).first();
  } else {
    quotaRow = await env.SHARES_DB.prepare(
      "SELECT COUNT(*) AS cnt, COALESCE(SUM(total_bytes), 0) AS used_bytes FROM shares WHERE owner_sub = ? AND revoked_at = '' AND (expires_at = '' OR expires_at > ?)"
    ).bind(ownerSub, nowIso).first();
  }
  if (!excludeSlug && quotaRow && Number(quotaRow.cnt) >= MAX_ACTIVE_PER_ACCOUNT) {
    return json({ error: `Share limit reached (max ${MAX_ACTIVE_PER_ACCOUNT} active pages)` }, 429);
  }
  const usedBytes = Number(quotaRow?.used_bytes || 0);
  if (usedBytes + incomingBytes > MAX_STORAGE_BYTES_PER_ACCOUNT) {
    return json({ error: 'Storage quota exceeded (max 500 MB per account)' }, 413);
  }
  return null;
}

function isExpired(row, now = Date.now()) {
  if (!row || !row.expires_at) return false;
  const ts = Date.parse(row.expires_at);
  return Number.isFinite(ts) && ts <= now;
}

function computeExpiresAt(days, now = Date.now()) {
  const n = Number(days || 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  const capped = Math.min(365, Math.max(1, Math.floor(n)));
  return new Date(now + capped * 86400 * 1000).toISOString();
}

function publicOrigin(req, env) {
  if (env.PUBLIC_ORIGIN) return String(env.PUBLIC_ORIGIN).replace(/\/+$/, '');
  const u = new URL(req.url);
  return `${u.protocol}//${u.host}`;
}

function rewriteRelativeAssets(html, slug, origin) {
  const base = `${origin}/a/${encodeURIComponent(slug)}`;
  return html.replace(/\.\/assets\/([a-zA-Z0-9._-]+)/g, (m, name) => {
    if (!validAssetName(name)) return m;
    return `${base}/${encodeURIComponent(name)}`;
  });
}

function injectAssetToken(html, slug, origin, token) {
  const encodedSlug = encodeURIComponent(slug);
  const encodedTok = encodeURIComponent(token);
  const re = new RegExp(
    `((?:${escapeRegExp(origin)})?/a/${escapeRegExp(encodedSlug)}/[a-zA-Z0-9._%-]+)(\\?[^"'\\s<>)]*)?`,
    'g'
  );
  return html.replace(re, (m, base, qs) => {
    if (qs && /(?:^\?|&)pt=/.test(qs)) return m;
    return qs ? `${base}${qs}&pt=${encodedTok}` : `${base}?pt=${encodedTok}`;
  });
}

async function parseMultipartBundle(req) {
  let form;
  try {
    form = await req.formData();
  } catch {
    return { error: 'Expected multipart/form-data' };
  }
  let meta = {};
  const metaRaw = form.get('meta');
  if (typeof metaRaw === 'string' && metaRaw.trim()) {
    try {
      meta = JSON.parse(metaRaw);
    } catch {
      return { error: 'Invalid meta JSON' };
    }
  }
  let passcode;
  if (Object.prototype.hasOwnProperty.call(meta, 'passcode') && meta.passcode !== undefined) {
    if (meta.passcode === null) {
      passcode = '';
    } else if (typeof meta.passcode !== 'string') {
      return { error: 'Invalid passcode' };
    } else if (meta.passcode.length > MAX_PASSCODE_LENGTH) {
      return { error: `Passcode too long (max ${MAX_PASSCODE_LENGTH} characters)` };
    } else {
      passcode = meta.passcode;
    }
  }

  const htmlField = form.get('html');
  if (!htmlField) return { error: 'html part is required' };
  const htmlBytes = typeof htmlField === 'string' ? enc.encode(htmlField) : new Uint8Array(await htmlField.arrayBuffer());
  if (htmlBytes.byteLength === 0) return { error: 'html is empty' };
  if (htmlBytes.byteLength > MAX_HTML_BYTES) return { error: 'html exceeds 2 MB limit' };
  const html = new TextDecoder().decode(htmlBytes);

  const rawAssets = form.getAll('asset');
  if (rawAssets.length > MAX_ASSETS) return { error: `Too many assets (max ${MAX_ASSETS})` };

  let totalBytes = htmlBytes.byteLength;
  const assets = [];
  const seen = new Set();
  for (const item of rawAssets) {
    if (typeof item === 'string') continue;
    const name = String(item.name || '').trim();
    if (!validAssetName(name)) return { error: `Invalid asset filename: ${name}` };
    const mime = assetMime(name);
    if (!mime) return { error: `Unsupported asset type: ${name}` };
    if (seen.has(name)) continue;
    seen.add(name);
    const data = new Uint8Array(await item.arrayBuffer());
    totalBytes += data.byteLength;
    if (totalBytes > MAX_BUNDLE_BYTES) return { error: 'Card bundle exceeds 15 MB limit' };
    assets.push({ name, mime, data, size: data.byteLength });
  }

  let coverAsset = typeof meta.coverAsset === 'string' && seen.has(meta.coverAsset) ? meta.coverAsset : '';
  if (!coverAsset) {
    const firstImg = assets.find((a) => /^image\/(png|jpeg|webp|gif)$/.test(a.mime));
    if (firstImg) coverAsset = firstImg.name;
  }

  return {
    title: String(meta.title || 'Alma Card').slice(0, 200),
    description: String(meta.description || '').slice(0, 500),
    contentHash: String(meta.contentHash || '').slice(0, 128),
    expiresInDays: Number(meta.expiresInDays || 0),
    passcode,
    coverAsset,
    html,
    assets,
    totalBytes,
  };
}

async function deleteShareObjects(env, slug, manifestJson) {
  const keys = [`shares/${slug}/index.html`];
  try {
    const list = JSON.parse(manifestJson || '[]');
    if (Array.isArray(list)) {
      for (const a of list) {
        if (a && typeof a.name === 'string' && validAssetName(a.name)) {
          keys.push(`shares/${slug}/assets/${a.name}`);
        }
      }
    }
  } catch {
    // ignore malformed manifest
  }
  await Promise.all(keys.map((k) => env.SHARES_BUCKET.delete(k).catch(() => {})));
}

function buildRawCSP(origin) {
  return [
    'sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads',
    "default-src 'none'",
    "script-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://esm.sh",
    "style-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://fonts.googleapis.com",
    'img-src https: data: blob:',
    'font-src https: data:',
    'media-src https: data: blob:',
    `connect-src ${origin} https://cdn.jsdelivr.net https://esm.sh`,
  ].join('; ');
}

function renderShellPage(row, origin) {
  const title = row.title || 'Alma Card';
  const desc = row.description || 'Shared interactive card created with Alma';
  const shareUrl = `${origin}/s/${encodeURIComponent(row.slug)}`;
  const rawUrl = `${origin}/raw/${encodeURIComponent(row.slug)}`;
  const isPasscode = rowVisibility(row) === 'passcode';
  const ogImage = isPasscode
    ? ''
    : row.cover_asset
      ? `${origin}/a/${encodeURIComponent(row.slug)}/${encodeURIComponent(row.cover_asset)}`
      : FALLBACK_OG_IMAGE;
  const twitterCard = ogImage ? 'summary_large_image' : 'summary';

  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${escapeHtml(title)} — Alma</title>
<meta name="description" content="${escapeHtml(desc)}">
<meta property="og:type" content="website">
<meta property="og:site_name" content="Alma">
<meta property="og:title" content="${escapeHtml(title)}">
<meta property="og:description" content="${escapeHtml(desc)}">
<meta property="og:url" content="${escapeHtml(shareUrl)}">
${ogImage ? `<meta property="og:image" content="${escapeHtml(ogImage)}">` : ''}
<meta name="twitter:card" content="${twitterCard}">
<meta name="twitter:title" content="${escapeHtml(title)}">
<meta name="twitter:description" content="${escapeHtml(desc)}">
${ogImage ? `<meta name="twitter:image" content="${escapeHtml(ogImage)}">` : ''}
<link rel="icon" href="https://alma.now/favicon.ico">
<style>
:root {
  --bg: #ffffff;
  --bar: #f8fafc;
  --fg: #18181b;
  --muted: #64748b;
  --border: #e2e8f0;
  --hover: #eef2f6;
  --accent: #18181b;
  --accent-fg: #ffffff;
  --danger: #dc2626;
  --ok: #15803d;
  --backdrop: rgba(15, 23, 42, 0.48);
}
html[data-theme="dark"] {
  --bg: #1e2128;
  --bar: #232730;
  --fg: #e5e7eb;
  --muted: #9ca3af;
  --border: #343a46;
  --hover: #2f3542;
  --accent: #e5e7eb;
  --accent-fg: #18181b;
  --danger: #f87171;
  --ok: #4ade80;
  --backdrop: rgba(0, 0, 0, 0.64);
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  height: 100%;
  background: var(--bg);
  color: var(--fg);
  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
body {
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
header {
  height: 48px;
  flex: 0 0 48px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 0 16px;
  background: var(--bar);
  border-bottom: 1px solid var(--border);
}
.left {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.brand {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  text-decoration: none;
  color: var(--muted);
  font-size: 13px;
  font-weight: 600;
  flex-shrink: 0;
}
.brand:hover { color: var(--fg); }
.sep { color: var(--border); flex-shrink: 0; }
.title {
  font-size: 14px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}
.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 30px;
  padding: 0 10px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg);
  color: var(--fg);
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  text-decoration: none;
  transition: background 120ms ease;
}
.btn:hover { background: var(--hover); }
.btn.icon { width: 30px; padding: 0; }
.btn.primary {
  background: var(--accent);
  color: var(--accent-fg);
  border-color: transparent;
}
.btn.primary:hover { opacity: 0.9; background: var(--accent); }
iframe {
  flex: 1 1 auto;
  width: 100%;
  border: 0;
  background: var(--bg);
}
footer {
  height: 34px;
  flex: 0 0 34px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 0 16px;
  background: var(--bar);
  border-top: 1px solid var(--border);
  font-size: 12px;
  color: var(--muted);
}
.foot-link {
  color: var(--muted);
  text-decoration: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
}
.foot-link:hover { color: var(--fg); }
.foot-btn {
  border: 0;
  background: transparent;
  color: var(--muted);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
  padding: 2px 6px;
  border-radius: 6px;
}
.foot-btn:hover { color: var(--fg); background: var(--hover); }
.modal-backdrop {
  position: fixed;
  inset: 0;
  background: var(--backdrop);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  z-index: 50;
}
.modal-backdrop[hidden] { display: none; }
.modal {
  width: 100%;
  max-width: 400px;
  background: var(--bg);
  color: var(--fg);
  border: 1px solid var(--border);
  border-radius: 14px;
  padding: 20px;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.25);
}
.modal h2 {
  margin: 0 0 6px;
  font-size: 16px;
  font-weight: 600;
}
.modal p {
  margin: 0 0 14px;
  font-size: 13px;
  color: var(--muted);
  line-height: 1.45;
}
.field { margin-bottom: 12px; }
.field label {
  display: block;
  font-size: 12px;
  font-weight: 600;
  margin-bottom: 6px;
}
.field select, .field textarea {
  width: 100%;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bar);
  color: var(--fg);
  font: inherit;
  font-size: 13px;
  padding: 8px 10px;
}
.field textarea { resize: vertical; min-height: 74px; }
.modal-status {
  font-size: 12px;
  min-height: 18px;
  margin-bottom: 10px;
}
.modal-status.err { color: var(--danger); }
.modal-status.ok { color: var(--ok); }
.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
@media (max-width: 640px) {
  .brand span { display: none; }
  .btn .lbl { display: none; }
  .btn { padding: 0 8px; }
}
</style>
</head>
<body>
<header>
  <div class="left">
    <a class="brand" href="https://alma.now" target="_blank" rel="noopener noreferrer" title="Made with Alma">
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M8.5 14.5 12 7.5l3.5 7"/><path d="M9.7 12.5h4.6"/></svg>
      <span>Alma</span>
    </a>
    <span class="sep">/</span>
    <span class="title">${escapeHtml(title)}</span>
  </div>
  <div class="actions">
    <button class="btn icon" id="themeBtn" type="button" title="Toggle theme" aria-label="Toggle theme">◐</button>
    <button class="btn" id="copyBtn" type="button" title="Copy link"><span class="lbl">Copy link</span></button>
    <a class="btn" href="${escapeHtml(rawUrl)}" target="_blank" rel="noopener noreferrer" title="Open standalone">↗<span class="lbl"> Open</span></a>
  </div>
</header>
<iframe id="cardFrame" src="${escapeHtml(rawUrl)}" sandbox="allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads" referrerpolicy="no-referrer"></iframe>
<footer>
  <a class="foot-link" href="https://alma.now" target="_blank" rel="noopener noreferrer">Made with Alma</a>
  <button class="foot-btn" id="reportBtn" type="button">Report abuse</button>
</footer>
<div class="modal-backdrop" id="reportModal" hidden>
  <div class="modal" role="dialog" aria-modal="true" aria-labelledby="reportHeading">
    <h2 id="reportHeading">Report abuse</h2>
    <p>Help keep shared Alma pages safe. Let us know why this page should be reviewed.</p>
    <form id="reportForm">
      <div class="field">
        <label for="reportReason">Reason</label>
        <select id="reportReason" name="reason" required>
          <option value="spam">Spam or misleading content</option>
          <option value="phishing">Phishing or credential harvesting</option>
          <option value="malware">Malware or harmful script</option>
          <option value="harassment">Harassment or hate</option>
          <option value="copyright">Copyright infringement</option>
          <option value="other">Other</option>
        </select>
      </div>
      <div class="field">
        <label for="reportDetails">Details (optional)</label>
        <textarea id="reportDetails" name="details" maxlength="1000" placeholder="Add any helpful context..."></textarea>
      </div>
      <div class="modal-status" id="reportStatus" role="status"></div>
      <div class="modal-actions">
        <button class="btn" id="reportCancel" type="button">Cancel</button>
        <button class="btn primary" id="reportSubmit" type="submit">Submit report</button>
      </div>
    </form>
  </div>
</div>
<script>
(function() {
  var frame = document.getElementById('cardFrame');
  var prefersDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  var theme = prefersDark ? 'dark' : 'light';
  function apply(t) {
    theme = t;
    document.documentElement.setAttribute('data-theme', t);
    try { frame.contentWindow && frame.contentWindow.postMessage({ type: 'alma-set-theme', theme: t }, '*'); } catch (e) {}
  }
  apply(theme);
  frame.addEventListener('load', function() { apply(theme); });
  document.getElementById('themeBtn').addEventListener('click', function() {
    apply(theme === 'dark' ? 'light' : 'dark');
  });
  var copyBtn = document.getElementById('copyBtn');
  copyBtn.addEventListener('click', function() {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(${safeJsonForScript(shareUrl)}).then(function() {
        copyBtn.textContent = 'Copied ✓';
        setTimeout(function() { copyBtn.innerHTML = '<span class="lbl">Copy link</span>'; }, 1600);
      });
    }
  });

  var slug = ${safeJsonForScript(row.slug)};
  var modal = document.getElementById('reportModal');
  var reportBtn = document.getElementById('reportBtn');
  var cancelBtn = document.getElementById('reportCancel');
  var submitBtn = document.getElementById('reportSubmit');
  var form = document.getElementById('reportForm');
  var statusEl = document.getElementById('reportStatus');
  var reasonEl = document.getElementById('reportReason');
  var detailsEl = document.getElementById('reportDetails');

  function openModal() {
    statusEl.textContent = '';
    statusEl.className = 'modal-status';
    submitBtn.disabled = false;
    modal.hidden = false;
    reasonEl.focus();
  }
  function closeModal() {
    modal.hidden = true;
  }
  reportBtn.addEventListener('click', openModal);
  cancelBtn.addEventListener('click', closeModal);
  modal.addEventListener('click', function(e) { if (e.target === modal) closeModal(); });
  document.addEventListener('keydown', function(e) { if (e.key === 'Escape' && !modal.hidden) closeModal(); });
  form.addEventListener('submit', function(e) {
    e.preventDefault();
    submitBtn.disabled = true;
    statusEl.textContent = 'Submitting...';
    statusEl.className = 'modal-status';
    fetch('/api/v1/report', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ slug: slug, reason: reasonEl.value, details: detailsEl.value.trim() })
    }).then(function(res) {
      return res.json().catch(function() { return {}; }).then(function(data) {
        if (!res.ok) throw new Error(data.error || 'Could not submit report');
        statusEl.textContent = 'Thank you. Your report has been received.';
        statusEl.className = 'modal-status ok';
        detailsEl.value = '';
        setTimeout(closeModal, 1200);
      });
    }).catch(function(err) {
      statusEl.textContent = err && err.message ? err.message : 'Could not submit report';
      statusEl.className = 'modal-status err';
      submitBtn.disabled = false;
    });
  });
})();
</script>
</body>
</html>`;
}

function renderPasscodePage(slug, errorMsg = '') {
  const actionUrl = `/s/${encodeURIComponent(slug)}/unlock`;
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Protected Card — Alma</title>
<meta name="description" content="This shared card is protected with a passcode.">
<meta property="og:type" content="website">
<meta property="og:site_name" content="Alma">
<meta property="og:title" content="Protected Card">
<meta property="og:description" content="This shared card is protected with a passcode.">
<meta name="twitter:card" content="summary">
<meta name="twitter:title" content="Protected Card">
<meta name="twitter:description" content="This shared card is protected with a passcode.">
<link rel="icon" href="https://alma.now/favicon.ico">
<style>
:root {
  --bg: #f8fafc;
  --card: #ffffff;
  --fg: #18181b;
  --muted: #64748b;
  --border: #e2e8f0;
  --input-bg: #f8fafc;
  --accent: #18181b;
  --accent-fg: #ffffff;
  --err-bg: #fef2f2;
  --err-border: #fecaca;
  --err-fg: #b91c1c;
}
html[data-theme="dark"] {
  --bg: #181b22;
  --card: #222630;
  --fg: #e5e7eb;
  --muted: #9ca3af;
  --border: #343a46;
  --input-bg: #1b1f27;
  --accent: #e5e7eb;
  --accent-fg: #18181b;
  --err-bg: rgba(239, 68, 68, 0.14);
  --err-border: rgba(248, 113, 113, 0.35);
  --err-fg: #fca5a5;
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  height: 100%;
  background: var(--bg);
  color: var(--fg);
  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
body {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 24px;
}
.theme-toggle {
  position: fixed;
  top: 16px;
  right: 16px;
  width: 34px;
  height: 34px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--card);
  color: var(--fg);
  cursor: pointer;
  font-size: 14px;
}
.card {
  width: 100%;
  max-width: 380px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 16px;
  padding: 28px 24px 24px;
  box-shadow: 0 12px 36px rgba(15, 23, 42, 0.08);
}
.lock-badge {
  width: 44px;
  height: 44px;
  border-radius: 12px;
  border: 1px solid var(--border);
  background: var(--bg);
  display: flex;
  align-items: center;
  justify-content: center;
  margin-bottom: 16px;
  color: var(--fg);
}
h1 {
  margin: 0 0 6px;
  font-size: 19px;
  font-weight: 600;
  letter-spacing: -0.01em;
}
p {
  margin: 0 0 18px;
  font-size: 13.5px;
  color: var(--muted);
  line-height: 1.5;
}
.err {
  margin: 0 0 14px;
  padding: 9px 12px;
  border-radius: 10px;
  border: 1px solid var(--err-border);
  background: var(--err-bg);
  color: var(--err-fg);
  font-size: 13px;
}
label {
  display: block;
  font-size: 12px;
  font-weight: 600;
  color: var(--muted);
  margin-bottom: 6px;
}
input[type="password"] {
  width: 100%;
  height: 40px;
  padding: 0 12px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--input-bg);
  color: var(--fg);
  font: inherit;
  font-size: 14px;
  margin-bottom: 14px;
  outline: none;
}
input[type="password"]:focus {
  border-color: var(--fg);
}
button[type="submit"] {
  width: 100%;
  height: 40px;
  border: 0;
  border-radius: 10px;
  background: var(--accent);
  color: var(--accent-fg);
  font: inherit;
  font-size: 14px;
  font-weight: 600;
  cursor: pointer;
}
button[type="submit"]:hover { opacity: 0.92; }
.foot {
  margin-top: 18px;
  font-size: 12px;
  color: var(--muted);
}
.foot a {
  color: inherit;
  text-decoration: none;
}
.foot a:hover { color: var(--fg); }
</style>
</head>
<body>
<button class="theme-toggle" id="themeBtn" type="button" title="Toggle theme" aria-label="Toggle theme">◐</button>
<main class="card">
  <div class="lock-badge" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/></svg>
  </div>
  <h1>Passcode required</h1>
  <p>This shared Alma card is protected. Enter the passcode to unlock and view it.</p>
  ${errorMsg ? `<div class="err" role="alert">${escapeHtml(errorMsg)}</div>` : ''}
  <form method="POST" action="${escapeHtml(actionUrl)}">
    <label for="passcode">Passcode</label>
    <input id="passcode" name="passcode" type="password" autocomplete="current-password" placeholder="Enter passcode" required autofocus>
    <button type="submit">Unlock card</button>
  </form>
</main>
<div class="foot"><a href="https://alma.now" target="_blank" rel="noopener noreferrer">Made with Alma</a></div>
<script>
(function() {
  var dark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  var theme = dark ? 'dark' : 'light';
  function apply(t) { theme = t; document.documentElement.setAttribute('data-theme', t); }
  apply(theme);
  document.getElementById('themeBtn').addEventListener('click', function() {
    apply(theme === 'dark' ? 'light' : 'dark');
  });
})();
</script>
</body>
</html>`;
}

function renderNotFoundPage(status, heading, body, extraHeaders = {}) {
  return htmlResp(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>${escapeHtml(heading)} — Alma</title>
<style>
:root{--bg:#fff;--fg:#18181b;--muted:#64748b;--border:#e2e8f0}
@media(prefers-color-scheme:dark){:root{--bg:#1e2128;--fg:#e5e7eb;--muted:#9ca3af;--border:#343a46}}
html,body{height:100%;margin:0;background:var(--bg);color:var(--fg);font:15px/1.6 system-ui,-apple-system,sans-serif;display:flex;align-items:center;justify-content:center}
main{max-width:400px;padding:24px;text-align:center}
h1{margin:0 0 8px;font-size:20px}
p{margin:0 0 20px;color:var(--muted)}
a{color:inherit;text-decoration:none;border:1px solid var(--border);padding:8px 16px;border-radius:8px;font-size:13px}
</style></head><body><main><h1>${escapeHtml(heading)}</h1><p>${escapeHtml(body)}</p><a href="https://alma.now">alma.now</a></main></body></html>`, status, extraHeaders);
}

async function parseUnlockPasscode(req) {
  const ct = String(req.headers.get('content-type') || '').toLowerCase();
  try {
    if (ct.includes('application/json')) {
      const body = await req.json();
      return typeof body?.passcode === 'string' ? body.passcode : '';
    }
    if (ct.includes('multipart/form-data')) {
      const form = await req.formData();
      const val = form.get('passcode');
      return typeof val === 'string' ? val : '';
    }
    const text = await req.text();
    const params = new URLSearchParams(text);
    return params.get('passcode') || '';
  } catch {
    return '';
  }
}

export async function handleRequest(req, env, ctx) {
  const url = new URL(req.url);
  const path = url.pathname.replace(/\/+$/, '') || '/';
  const origin = publicOrigin(req, env);

  if (req.method === 'GET' && path === '/') {
    return Response.redirect('https://alma.now', 302);
  }

  await ensureSchema(env.SHARES_DB);

  if ((req.method === 'GET' || req.method === 'HEAD') && path === '/health') {
    const authRequired = env.REQUIRE_ACCOUNT_AUTH === '1';
    const accountAuthConfigured = hasAccountVerifier(env);
    return new Response(
      req.method === 'HEAD'
        ? null
        : JSON.stringify({
            ok: true,
            service: 'alma-share',
            schemaVersion: SCHEMA_VERSION,
            authRequired,
            accountAuthConfigured,
          }),
      {
        status: 200,
        headers: {
          'content-type': 'application/json; charset=utf-8',
          'cache-control': 'no-store',
        },
      }
    );
  }

  // POST /api/v1/report — viewer abuse report (rate-limited per IP)
  if (req.method === 'POST' && path === '/api/v1/report') {
    const ip = clientIp(req);
    const rl = await checkRateLimit(env, `report:ip:${ip}`, REPORT_RATE_LIMIT_PER_MIN, RATE_WINDOW_SEC);
    if (!rl.allowed) {
      return json(
        { error: 'Too many reports. Please try again later.' },
        429,
        { 'retry-after': String(rl.retryAfter) }
      );
    }

    let body = {};
    try {
      body = await req.json();
    } catch {
      return json({ error: 'Invalid JSON' }, 400);
    }
    const slug = String(body.slug || '').trim();
    const reason = String(body.reason || '').trim().slice(0, 100);
    const details = String(body.details || '').trim().slice(0, 2000);
    if (!validSlug(slug)) return json({ error: 'Invalid slug' }, 400);
    if (!reason) return json({ error: 'reason is required' }, 400);

    const row = await env.SHARES_DB.prepare('SELECT slug, revoked_at FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return json({ error: 'Share not found' }, 404);

    const ipHash = await sha256Hex(ip);
    const nowIso = new Date().toISOString();
    await env.SHARES_DB.prepare(
      'INSERT INTO abuse_reports (slug, reason, details, reporter_ip_hash, created_at) VALUES (?, ?, ?, ?, ?)'
    ).bind(slug, reason, details, ipHash, nowIso).run();

    return json({ ok: true });
  }

  // POST /api/v1/shares — create new share
  if (req.method === 'POST' && path === '/api/v1/shares') {
    const auth = await authorizePublish(req, env);
    if (!auth.ok) return json({ error: auth.error }, auth.status);

    const rlErr = await enforcePublishRateLimit(req, env, auth.ownerSub);
    if (rlErr) return rlErr;

    const parsed = await parseMultipartBundle(req);
    if (parsed.error) return json({ error: parsed.error }, 400);

    const quotaErr = await checkAccountQuota(env, auth.ownerSub, parsed.totalBytes);
    if (quotaErr) return quotaErr;

    let visibility = 'unlisted';
    let passcodeHash = '';
    let passcodeSalt = '';
    if (parsed.passcode) {
      const hashed = await hashPasscode(parsed.passcode);
      visibility = hashed.visibility;
      passcodeHash = hashed.passcode_hash;
      passcodeSalt = hashed.passcode_salt;
    }

    const slug = randomSlug(9);
    const ownerToken = randomToken();
    const ownerTokenHash = await sha256Hex(ownerToken);
    const nowIso = new Date().toISOString();
    const expiresAt = computeExpiresAt(parsed.expiresInDays);
    const rewrittenHTML = rewriteRelativeAssets(parsed.html, slug, origin);

    await env.SHARES_BUCKET.put(`shares/${slug}/index.html`, rewrittenHTML, {
      httpMetadata: { contentType: 'text/html; charset=utf-8' },
    });
    for (const a of parsed.assets) {
      await env.SHARES_BUCKET.put(`shares/${slug}/assets/${a.name}`, a.data, {
        httpMetadata: { contentType: a.mime },
      });
    }

    const manifest = JSON.stringify(parsed.assets.map((a) => ({ name: a.name, mime: a.mime, size: a.size })));
    await env.SHARES_DB.prepare(`
      INSERT INTO shares (
        slug, owner_sub, owner_token_hash, title, description, cover_asset,
        content_hash, asset_manifest, total_bytes, view_count,
        visibility, passcode_hash, passcode_salt,
        expires_at, created_at, updated_at, revoked_at
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, '')
    `).bind(
      slug, auth.ownerSub, ownerTokenHash, parsed.title, parsed.description, parsed.coverAsset,
      parsed.contentHash, manifest, parsed.totalBytes,
      visibility, passcodeHash, passcodeSalt,
      expiresAt, nowIso, nowIso
    ).run();

    return json({
      slug,
      url: `${origin}/s/${slug}`,
      rawUrl: `${origin}/raw/${slug}`,
      ownerToken,
      visibility,
      viewCount: 0,
      expiresAt,
      createdAt: nowIso,
      updatedAt: nowIso,
    }, 201);
  }

  // GET /api/v1/shares — list authenticated account's active shares
  if (req.method === 'GET' && path === '/api/v1/shares') {
    const auth = await authorizePublish(req, env);
    if (!auth.ok || !auth.ownerSub) return json({ error: 'Account authentication required' }, 401);
    const res = await env.SHARES_DB.prepare(
      "SELECT slug, title, description, cover_asset, visibility, total_bytes, view_count, expires_at, created_at, updated_at FROM shares WHERE owner_sub = ? AND revoked_at = '' ORDER BY updated_at DESC LIMIT 200"
    ).bind(auth.ownerSub).all();
    const shares = (res.results || []).filter((r) => !isExpired(r)).map((r) => ({
      slug: r.slug,
      url: `${origin}/s/${r.slug}`,
      title: r.title,
      description: r.description,
      coverAsset: r.cover_asset,
      visibility: rowVisibility(r),
      totalBytes: Number(r.total_bytes || 0),
      viewCount: Number(r.view_count || 0),
      expiresAt: r.expires_at,
      createdAt: r.created_at,
      updatedAt: r.updated_at,
    }));
    return json({ shares });
  }

  // /api/v1/shares/:slug (GET metadata, PUT update, PATCH expiry/passcode, DELETE revoke)
  const apiSlugMatch = path.match(/^\/api\/v1\/shares\/([^/]+)$/);
  if (apiSlugMatch) {
    const slug = decodeURIComponent(apiSlugMatch[1]);
    if (!validSlug(slug)) return json({ error: 'Invalid slug' }, 400);
    const row = await env.SHARES_DB.prepare('SELECT * FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return json({ error: 'Share not found' }, 404);
    if (isExpired(row)) return json({ error: 'Share has expired' }, 410);
    if (!(await authorizeOwner(req, env, row))) return json({ error: 'Forbidden' }, 403);

    if (req.method === 'GET') {
      return json({
        slug: row.slug,
        url: `${origin}/s/${row.slug}`,
        title: row.title,
        description: row.description,
        visibility: rowVisibility(row),
        viewCount: Number(row.view_count || 0),
        expiresAt: row.expires_at,
        createdAt: row.created_at,
        updatedAt: row.updated_at,
      });
    }

    if (req.method === 'PUT') {
      const rlErr = await enforcePublishRateLimit(req, env, row.owner_sub);
      if (rlErr) return rlErr;

      const parsed = await parseMultipartBundle(req);
      if (parsed.error) return json({ error: parsed.error }, 400);

      const quotaErr = await checkAccountQuota(env, row.owner_sub, parsed.totalBytes, slug);
      if (quotaErr) return quotaErr;

      let visibility = rowVisibility(row);
      let passcodeHash = row.passcode_hash || '';
      let passcodeSalt = row.passcode_salt || '';
      if (parsed.passcode !== undefined) {
        if (parsed.passcode === '') {
          visibility = 'unlisted';
          passcodeHash = '';
          passcodeSalt = '';
        } else {
          const hashed = await hashPasscode(parsed.passcode);
          visibility = hashed.visibility;
          passcodeHash = hashed.passcode_hash;
          passcodeSalt = hashed.passcode_salt;
        }
      }

      // Remove stale assets replaced by the new version.
      await deleteShareObjects(env, slug, row.asset_manifest);

      const nowIso = new Date().toISOString();
      const expiresAt = parsed.expiresInDays > 0 ? computeExpiresAt(parsed.expiresInDays) : row.expires_at;
      const rewrittenHTML = rewriteRelativeAssets(parsed.html, slug, origin);
      await env.SHARES_BUCKET.put(`shares/${slug}/index.html`, rewrittenHTML, {
        httpMetadata: { contentType: 'text/html; charset=utf-8' },
      });
      for (const a of parsed.assets) {
        await env.SHARES_BUCKET.put(`shares/${slug}/assets/${a.name}`, a.data, {
          httpMetadata: { contentType: a.mime },
        });
      }
      const manifest = JSON.stringify(parsed.assets.map((a) => ({ name: a.name, mime: a.mime, size: a.size })));
      await env.SHARES_DB.prepare(`
        UPDATE shares
        SET title = ?, description = ?, cover_asset = ?, content_hash = ?, asset_manifest = ?, total_bytes = ?,
            visibility = ?, passcode_hash = ?, passcode_salt = ?,
            expires_at = ?, updated_at = ?
        WHERE slug = ?
      `).bind(
        parsed.title, parsed.description, parsed.coverAsset, parsed.contentHash, manifest, parsed.totalBytes,
        visibility, passcodeHash, passcodeSalt,
        expiresAt, nowIso, slug
      ).run();

      return json({
        slug,
        url: `${origin}/s/${slug}`,
        rawUrl: `${origin}/raw/${slug}`,
        visibility,
        viewCount: Number(row.view_count || 0),
        expiresAt,
        createdAt: row.created_at,
        updatedAt: nowIso,
      });
    }

    if (req.method === 'PATCH') {
      let body = {};
      try {
        body = await req.json();
      } catch {
        return json({ error: 'Invalid JSON' }, 400);
      }

      let expiresAt = row.expires_at;
      if (Object.prototype.hasOwnProperty.call(body, 'expiresInDays') && body.expiresInDays !== undefined) {
        const n = Number(body.expiresInDays);
        if (!Number.isFinite(n) || n < 0) return json({ error: 'Invalid expiresInDays' }, 400);
        expiresAt = n === 0 ? '' : computeExpiresAt(n);
      }

      let visibility = rowVisibility(row);
      let passcodeHash = row.passcode_hash || '';
      let passcodeSalt = row.passcode_salt || '';
      if (Object.prototype.hasOwnProperty.call(body, 'passcode') && body.passcode !== undefined) {
        if (body.passcode === null || body.passcode === '') {
          visibility = 'unlisted';
          passcodeHash = '';
          passcodeSalt = '';
        } else if (typeof body.passcode !== 'string') {
          return json({ error: 'Invalid passcode' }, 400);
        } else if (body.passcode.length > MAX_PASSCODE_LENGTH) {
          return json({ error: `Passcode too long (max ${MAX_PASSCODE_LENGTH} characters)` }, 400);
        } else {
          const hashed = await hashPasscode(body.passcode);
          visibility = hashed.visibility;
          passcodeHash = hashed.passcode_hash;
          passcodeSalt = hashed.passcode_salt;
        }
      }

      const nowIso = new Date().toISOString();
      await env.SHARES_DB.prepare(
        'UPDATE shares SET expires_at = ?, visibility = ?, passcode_hash = ?, passcode_salt = ?, updated_at = ? WHERE slug = ?'
      ).bind(expiresAt, visibility, passcodeHash, passcodeSalt, nowIso, slug).run();

      return json({
        slug,
        url: `${origin}/s/${slug}`,
        visibility,
        viewCount: Number(row.view_count || 0),
        expiresAt,
        updatedAt: nowIso,
      });
    }

    if (req.method === 'DELETE') {
      const nowIso = new Date().toISOString();
      await env.SHARES_DB.prepare('UPDATE shares SET revoked_at = ?, updated_at = ? WHERE slug = ?')
        .bind(nowIso, nowIso, slug)
        .run();
      await deleteShareObjects(env, slug, row.asset_manifest);
      return json({ ok: true });
    }

    return json({ error: 'Method not allowed' }, 405);
  }

  // POST /s/:slug/unlock — verify passcode and set HMAC-signed HttpOnly cookie
  const unlockMatch = path.match(/^\/s\/([^/]+)\/unlock$/);
  if (req.method === 'POST' && unlockMatch) {
    const slug = decodeURIComponent(unlockMatch[1]);
    if (!validSlug(slug)) return renderNotFoundPage(404, 'Card not found', 'This shared link is not valid.');
    const row = await env.SHARES_DB.prepare('SELECT * FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return renderNotFoundPage(404, 'Card not found', 'This shared page does not exist or sharing was stopped by its owner.');
    if (isExpired(row)) return renderNotFoundPage(410, 'Link expired', 'This shared page has expired.');

    if (rowVisibility(row) !== 'passcode') {
      return new Response(null, {
        status: 303,
        headers: {
          location: `/s/${encodeURIComponent(slug)}`,
          'cache-control': 'no-store',
        },
      });
    }

    const ip = clientIp(req);
    const rl = await checkRateLimit(env, `unlock:ip:${ip}:${slug}`, UNLOCK_RATE_LIMIT_PER_MIN, RATE_WINDOW_SEC);
    if (!rl.allowed) {
      return htmlResp(renderPasscodePage(slug, 'Too many attempts. Please wait a moment and try again.'), 429, {
        'cache-control': 'private, no-store',
        'retry-after': String(rl.retryAfter),
      });
    }

    const passcode = await parseUnlockPasscode(req);
    const ok = await verifyPasscode(passcode, row);
    if (!ok) {
      return htmlResp(renderPasscodePage(slug, 'Incorrect passcode. Please try again.'), 401, {
        'cache-control': 'private, no-store',
        vary: 'Cookie',
      });
    }

    const cookieVal = await signPasscodeToken(env, row, 'cookie', PASSCODE_COOKIE_MAX_AGE);
    const setCookie = `${passcodeCookieName(slug)}=${cookieVal}; HttpOnly; SameSite=Lax; Secure; Path=/; Max-Age=${PASSCODE_COOKIE_MAX_AGE}`;
    return new Response(null, {
      status: 303,
      headers: {
        location: `/s/${encodeURIComponent(slug)}`,
        'set-cookie': setCookie,
        'cache-control': 'no-store',
      },
    });
  }

  // GET /s/:slug — public viewer shell (or passcode unlock gate)
  const shellMatch = path.match(/^\/s\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && shellMatch) {
    const slug = decodeURIComponent(shellMatch[1]);
    if (!validSlug(slug)) return renderNotFoundPage(404, 'Card not found', 'This shared link is not valid.');
    const row = await env.SHARES_DB.prepare('SELECT * FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return renderNotFoundPage(404, 'Card not found', 'This shared page does not exist or sharing was stopped by its owner.');
    if (isExpired(row)) return renderNotFoundPage(410, 'Link expired', 'This shared page has expired.');

    const isPasscode = rowVisibility(row) === 'passcode';
    if (isPasscode && !(await hasValidPasscodeCookie(req, env, row))) {
      return htmlResp(req.method === 'HEAD' ? null : renderPasscodePage(slug), 200, {
        'cache-control': 'private, no-store',
        vary: 'Cookie',
      });
    }

    if (req.method === 'GET') {
      const incPromise = env.SHARES_DB.prepare('UPDATE shares SET view_count = view_count + 1 WHERE slug = ?')
        .bind(slug)
        .run()
        .catch(() => {});
      if (ctx && typeof ctx.waitUntil === 'function') {
        ctx.waitUntil(incPromise);
      } else {
        await incPromise;
      }
    }
    const headers = isPasscode
      ? { 'cache-control': 'private, no-store', vary: 'Cookie' }
      : { 'cache-control': 'private, max-age=60' };
    return htmlResp(req.method === 'HEAD' ? null : renderShellPage(row, origin), 200, headers);
  }

  // GET /raw/:slug — sandboxed isolated HTML document
  const rawMatch = path.match(/^\/raw\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && rawMatch) {
    const slug = decodeURIComponent(rawMatch[1]);
    if (!validSlug(slug)) return renderNotFoundPage(404, 'Card not found', 'Invalid link.');
    const row = await env.SHARES_DB.prepare(
      'SELECT slug, revoked_at, expires_at, visibility, passcode_hash, passcode_salt, owner_token_hash FROM shares WHERE slug = ?'
    ).bind(slug).first();
    if (!row || row.revoked_at) return renderNotFoundPage(404, 'Card not found', 'This shared page is no longer available.');
    if (isExpired(row)) return renderNotFoundPage(410, 'Link expired', 'This shared page has expired.');

    const isPasscode = rowVisibility(row) === 'passcode';
    if (isPasscode && !(await hasValidPasscodeCookie(req, env, row))) {
      return renderNotFoundPage(401, 'Passcode required', 'Unlock this card on its share page to view its content.', {
        'cache-control': 'private, no-store',
        vary: 'Cookie',
      });
    }

    const obj = await env.SHARES_BUCKET.get(`shares/${slug}/index.html`);
    if (!obj) return renderNotFoundPage(404, 'Card not found', 'Content missing.');

    let body = req.method === 'HEAD' ? null : obj.body;
    if (isPasscode && req.method !== 'HEAD') {
      const rawHtml = await new Response(obj.body).text();
      const assetTok = await signPasscodeToken(env, row, 'asset', PASSCODE_ASSET_TOKEN_MAX_AGE);
      body = injectAssetToken(rawHtml, slug, origin, assetTok);
    }

    const headers = {
      'content-type': 'text/html; charset=utf-8',
      'content-security-policy': buildRawCSP(origin),
      'x-content-type-options': 'nosniff',
      'referrer-policy': 'no-referrer',
      'x-robots-tag': 'noindex, nofollow',
      'cache-control': isPasscode ? 'private, no-store' : 'private, max-age=60',
    };
    if (isPasscode) headers.vary = 'Cookie';
    return new Response(body, { status: 200, headers });
  }

  // GET /a/:slug/:asset — static asset from R2
  const assetMatch = path.match(/^\/a\/([^/]+)\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && assetMatch) {
    const slug = decodeURIComponent(assetMatch[1]);
    const name = decodeURIComponent(assetMatch[2]);
    if (!validSlug(slug) || !validAssetName(name)) return new Response('Not found', { status: 404 });
    const row = await env.SHARES_DB.prepare(
      'SELECT slug, revoked_at, expires_at, visibility, passcode_hash, passcode_salt, owner_token_hash FROM shares WHERE slug = ?'
    ).bind(slug).first();
    if (!row || row.revoked_at || isExpired(row)) return new Response('Not found', { status: 404 });

    const isPasscode = rowVisibility(row) === 'passcode';
    if (isPasscode) {
      const cookieOk = await hasValidPasscodeCookie(req, env, row);
      const tokenOk = cookieOk || (await verifyPasscodeToken(url.searchParams.get('pt'), env, row, 'asset'));
      if (!tokenOk) {
        return new Response('Passcode required', {
          status: 401,
          headers: {
            'cache-control': 'private, no-store',
            vary: 'Cookie',
          },
        });
      }
    }

    const obj = await env.SHARES_BUCKET.get(`shares/${slug}/assets/${name}`);
    if (!obj) return new Response('Not found', { status: 404 });

    const mime = assetMime(name) || obj.httpMetadata?.contentType || 'application/octet-stream';
    const headers = {
      'content-type': mime,
      'cache-control': isPasscode ? 'private, no-store' : 'public, max-age=31536000, immutable',
      'x-content-type-options': 'nosniff',
      'access-control-allow-origin': '*',
      'x-robots-tag': 'noindex, nofollow',
    };
    if (isPasscode) headers.vary = 'Cookie';
    if (name.toLowerCase().endsWith('.svg')) {
      headers['content-security-policy'] = "sandbox; default-src 'none'";
    }
    return new Response(req.method === 'HEAD' ? null : obj.body, { status: 200, headers });
  }

  return json({ error: 'Not found' }, 404);
}

export async function sweepExpired(env) {
  await ensureSchema(env.SHARES_DB);
  const nowIso = new Date().toISOString();
  const res = await env.SHARES_DB.prepare(
    "SELECT slug, asset_manifest FROM shares WHERE revoked_at = '' AND expires_at != '' AND expires_at <= ? LIMIT 100"
  ).bind(nowIso).all();
  const rows = res.results || [];
  for (const row of rows) {
    await deleteShareObjects(env, row.slug, row.asset_manifest);
    await env.SHARES_DB.prepare('UPDATE shares SET revoked_at = ?, updated_at = ? WHERE slug = ?')
      .bind(nowIso, nowIso, row.slug)
      .run();
  }
  const cutoffWindow = Math.floor(Date.now() / 1000) - 3600;
  await env.SHARES_DB.prepare('DELETE FROM rate_limits WHERE window_start < ?').bind(cutoffWindow).run().catch(() => {});
  return rows.length;
}

export default {
  async fetch(req, env, ctx) {
    return handleRequest(req, env, ctx);
  },
  async scheduled(_controller, env, ctx) {
    ctx.waitUntil(sweepExpired(env));
  },
};

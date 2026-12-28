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
// - Ownership is enforced via verified Alma Account HS256 JWT (when
//   RELAY_TOKEN_SECRET is configured) and/or per-share 256-bit ownerToken
//   stored as SHA-256 in D1.

const MAX_HTML_BYTES = 2 * 1024 * 1024;
const MAX_BUNDLE_BYTES = 15 * 1024 * 1024;
const MAX_ASSETS = 32;
const MAX_ACTIVE_PER_ACCOUNT = 200;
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
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

function safeEqual(a, b) {
  const sa = String(a || '');
  const sb = String(b || '');
  if (sa.length !== sb.length || sa.length === 0) return false;
  let diff = 0;
  for (let i = 0; i < sa.length; i++) diff |= sa.charCodeAt(i) ^ sb.charCodeAt(i);
  return diff === 0;
}

function randomSlug(len = 9) {
  const bytes = new Uint8Array(len);
  crypto.getRandomValues(bytes);
  let out = '';
  for (let i = 0; i < len; i++) out += SLUG_ALPHABET[bytes[i] % SLUG_ALPHABET.length];
  return out;
}

function randomToken() {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
}

function validSlug(s) {
  return /^[a-zA-Z0-9_-]{4,32}$/.test(String(s || ''));
}

function validAssetName(name) {
  if (!name || name.length > 160 || name.includes('..') || name.includes('/') || name.includes('\\')) return false;
  return /^[a-zA-Z0-9._-]+$/.test(name);
}

function assetMime(name, fallback) {
  const dot = name.lastIndexOf('.');
  if (dot < 0) return null;
  const ext = name.slice(dot + 1).toLowerCase();
  return ALLOWED_ASSET_MIME[ext] || null;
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
  if (env.RELAY_TOKEN_SECRET && bearer) {
    const claims = await verifyRelayToken(bearer, env.RELAY_TOKEN_SECRET);
    if (claims) return { ok: true, ownerSub: String(claims.sub) };
    if (env.REQUIRE_ACCOUNT_AUTH === '1') {
      return { ok: false, status: 401, error: 'Valid Alma account token required' };
    }
  } else if (env.REQUIRE_ACCOUNT_AUTH === '1' && env.RELAY_TOKEN_SECRET) {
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
  if (env.RELAY_TOKEN_SECRET && bearer && row.owner_sub) {
    const claims = await verifyRelayToken(bearer, env.RELAY_TOKEN_SECRET);
    if (claims && String(claims.sub) === row.owner_sub) return true;
  }
  return false;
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
    const mime = assetMime(name, item.type);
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
  const ogImage = row.cover_asset ? `${origin}/a/${encodeURIComponent(row.slug)}/${encodeURIComponent(row.cover_asset)}` : '';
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
}
html[data-theme="dark"] {
  --bg: #1e2128;
  --bar: #232730;
  --fg: #e5e7eb;
  --muted: #9ca3af;
  --border: #343a46;
  --hover: #2f3542;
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
iframe {
  flex: 1 1 auto;
  width: 100%;
  border: 0;
  background: var(--bg);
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
      navigator.clipboard.writeText(${JSON.stringify(shareUrl)}).then(function() {
        copyBtn.textContent = 'Copied ✓';
        setTimeout(function() { copyBtn.innerHTML = '<span class="lbl">Copy link</span>'; }, 1600);
      });
    }
  });
})();
</script>
</body>
</html>`;
}

function renderNotFoundPage(status, heading, body) {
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
</style></head><body><main><h1>${escapeHtml(heading)}</h1><p>${escapeHtml(body)}</p><a href="https://alma.now">alma.now</a></main></body></html>`, status);
}

export async function handleRequest(req, env, ctx) {
  const url = new URL(req.url);
  const path = url.pathname.replace(/\/+$/, '') || '/';
  const origin = publicOrigin(req, env);

  if (req.method === 'GET' && path === '/health') {
    return json({ ok: true, service: 'alma-share' });
  }

  if (req.method === 'GET' && path === '/') {
    return Response.redirect('https://alma.now', 302);
  }

  // POST /api/v1/shares — create new share
  if (req.method === 'POST' && path === '/api/v1/shares') {
    const auth = await authorizePublish(req, env);
    if (!auth.ok) return json({ error: auth.error }, auth.status);

    const parsed = await parseMultipartBundle(req);
    if (parsed.error) return json({ error: parsed.error }, 400);

    if (auth.ownerSub) {
      const countRow = await env.SHARES_DB.prepare(
        "SELECT COUNT(*) AS cnt FROM shares WHERE owner_sub = ? AND revoked_at = ''"
      ).bind(auth.ownerSub).first();
      if (countRow && Number(countRow.cnt) >= MAX_ACTIVE_PER_ACCOUNT) {
        return json({ error: `Share limit reached (max ${MAX_ACTIVE_PER_ACCOUNT} active pages)` }, 429);
      }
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
        content_hash, asset_manifest, total_bytes, view_count, expires_at, created_at, updated_at, revoked_at
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, '')
    `).bind(
      slug, auth.ownerSub, ownerTokenHash, parsed.title, parsed.description, parsed.coverAsset,
      parsed.contentHash, manifest, parsed.totalBytes, expiresAt, nowIso, nowIso
    ).run();

    return json({
      slug,
      url: `${origin}/s/${slug}`,
      rawUrl: `${origin}/raw/${slug}`,
      ownerToken,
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
      "SELECT slug, title, description, cover_asset, total_bytes, view_count, expires_at, created_at, updated_at FROM shares WHERE owner_sub = ? AND revoked_at = '' ORDER BY updated_at DESC LIMIT 200"
    ).bind(auth.ownerSub).all();
    const shares = (res.results || []).filter((r) => !isExpired(r)).map((r) => ({
      slug: r.slug,
      url: `${origin}/s/${r.slug}`,
      title: r.title,
      description: r.description,
      coverAsset: r.cover_asset,
      totalBytes: r.total_bytes,
      viewCount: r.view_count,
      expiresAt: r.expires_at,
      createdAt: r.created_at,
      updatedAt: r.updated_at,
    }));
    return json({ shares });
  }

  // /api/v1/shares/:slug (PUT update, PATCH expiry, DELETE revoke)
  const apiSlugMatch = path.match(/^\/api\/v1\/shares\/([^/]+)$/);
  if (apiSlugMatch) {
    const slug = decodeURIComponent(apiSlugMatch[1]);
    if (!validSlug(slug)) return json({ error: 'Invalid slug' }, 400);
    const row = await env.SHARES_DB.prepare('SELECT * FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return json({ error: 'Share not found' }, 404);
    if (isExpired(row)) return json({ error: 'Share has expired' }, 410);
    if (!(await authorizeOwner(req, env, row))) return json({ error: 'Forbidden' }, 403);

    if (req.method === 'PUT') {
      const parsed = await parseMultipartBundle(req);
      if (parsed.error) return json({ error: parsed.error }, 400);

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
        SET title = ?, description = ?, cover_asset = ?, content_hash = ?, asset_manifest = ?, total_bytes = ?, expires_at = ?, updated_at = ?
        WHERE slug = ?
      `).bind(parsed.title, parsed.description, parsed.coverAsset, parsed.contentHash, manifest, parsed.totalBytes, expiresAt, nowIso, slug).run();

      return json({
        slug,
        url: `${origin}/s/${slug}`,
        rawUrl: `${origin}/raw/${slug}`,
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
      const expiresAt = computeExpiresAt(body.expiresInDays);
      const nowIso = new Date().toISOString();
      await env.SHARES_DB.prepare('UPDATE shares SET expires_at = ?, updated_at = ? WHERE slug = ?')
        .bind(expiresAt, nowIso, slug)
        .run();
      return json({
        slug,
        url: `${origin}/s/${slug}`,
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

  // GET /s/:slug — public viewer shell
  const shellMatch = path.match(/^\/s\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && shellMatch) {
    const slug = decodeURIComponent(shellMatch[1]);
    if (!validSlug(slug)) return renderNotFoundPage(404, 'Card not found', 'This shared link is not valid.');
    const row = await env.SHARES_DB.prepare('SELECT * FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return renderNotFoundPage(404, 'Card not found', 'This shared page does not exist or sharing was stopped by its owner.');
    if (isExpired(row)) return renderNotFoundPage(410, 'Link expired', 'This shared page has expired.');

    if (req.method === 'GET' && ctx && typeof ctx.waitUntil === 'function') {
      ctx.waitUntil(
        env.SHARES_DB.prepare('UPDATE shares SET view_count = view_count + 1 WHERE slug = ?').bind(slug).run().catch(() => {})
      );
    }
    return htmlResp(renderShellPage(row, origin), 200, {
      'cache-control': 'private, max-age=60',
    });
  }

  // GET /raw/:slug — sandboxed isolated HTML document
  const rawMatch = path.match(/^\/raw\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && rawMatch) {
    const slug = decodeURIComponent(rawMatch[1]);
    if (!validSlug(slug)) return renderNotFoundPage(404, 'Card not found', 'Invalid link.');
    const row = await env.SHARES_DB.prepare('SELECT slug, revoked_at, expires_at FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at) return renderNotFoundPage(404, 'Card not found', 'This shared page is no longer available.');
    if (isExpired(row)) return renderNotFoundPage(410, 'Link expired', 'This shared page has expired.');

    const obj = await env.SHARES_BUCKET.get(`shares/${slug}/index.html`);
    if (!obj) return renderNotFoundPage(404, 'Card not found', 'Content missing.');
    return new Response(req.method === 'HEAD' ? null : obj.body, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'content-security-policy': buildRawCSP(origin),
        'x-content-type-options': 'nosniff',
        'referrer-policy': 'no-referrer',
        'x-robots-tag': 'noindex, nofollow',
        'cache-control': 'private, max-age=60',
      },
    });
  }

  // GET /a/:slug/:asset — immutable static asset from R2
  const assetMatch = path.match(/^\/a\/([^/]+)\/([^/]+)$/);
  if ((req.method === 'GET' || req.method === 'HEAD') && assetMatch) {
    const slug = decodeURIComponent(assetMatch[1]);
    const name = decodeURIComponent(assetMatch[2]);
    if (!validSlug(slug) || !validAssetName(name)) return new Response('Not found', { status: 404 });
    const row = await env.SHARES_DB.prepare('SELECT slug, revoked_at, expires_at FROM shares WHERE slug = ?').bind(slug).first();
    if (!row || row.revoked_at || isExpired(row)) return new Response('Not found', { status: 404 });

    const obj = await env.SHARES_BUCKET.get(`shares/${slug}/assets/${name}`);
    if (!obj) return new Response('Not found', { status: 404 });

    const mime = assetMime(name) || obj.httpMetadata?.contentType || 'application/octet-stream';
    const headers = {
      'content-type': mime,
      'cache-control': 'public, max-age=31536000, immutable',
      'x-content-type-options': 'nosniff',
      'access-control-allow-origin': '*',
      'x-robots-tag': 'noindex, nofollow',
    };
    if (name.toLowerCase().endsWith('.svg')) {
      headers['content-security-policy'] = "sandbox; default-src 'none'";
    }
    return new Response(req.method === 'HEAD' ? null : obj.body, { status: 200, headers });
  }

  return json({ error: 'Not found' }, 404);
}

export async function sweepExpired(env) {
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

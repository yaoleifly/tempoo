import test from 'node:test';
import assert from 'node:assert/strict';
import { ensureSchema, handleRequest, sweepExpired } from '../src/worker.mjs';

function makeEnv(extra = {}) {
  const objects = new Map();
  const rows = new Map();
  const rateLimits = new Map();
  const abuseReports = [];
  const migrations = new Map();
  const shareColumns = new Set(['slug', 'owner_sub', 'owner_token_hash', 'title', 'description', 'cover_asset', 'content_hash', 'asset_manifest', 'total_bytes', 'view_count', 'expires_at', 'created_at', 'updated_at', 'revoked_at']);
  const executedSql = [];

  const SHARES_BUCKET = {
    async put(key, val, opts) {
      const data = typeof val === 'string' ? new TextEncoder().encode(val) : new Uint8Array(val);
      objects.set(key, { data, httpMetadata: opts?.httpMetadata || {} });
    },
    async get(key) {
      const o = objects.get(key);
      if (!o) return null;
      return { body: o.data, httpMetadata: o.httpMetadata };
    },
    async delete(key) {
      objects.delete(key);
    },
    _objects: objects,
  };

  const SHARES_DB = {
    prepare(sql) {
      const runWithArgs = (args = []) => ({
        async first() {
          executedSql.push(sql.trim());
          if (sql.includes('INSERT INTO rate_limits')) {
            const [bucketKey, windowStart] = args;
            const prev = rateLimits.get(bucketKey);
            let count = 1;
            if (prev && prev.window_start === windowStart) {
              count = prev.count + 1;
            }
            rateLimits.set(bucketKey, { count, window_start: windowStart });
            return { count };
          }
          if (sql.includes('SUM(total_bytes)')) {
            const sub = args[0];
            const hasExclude = sql.includes('slug != ?');
            const excludeSlug = hasExclude ? args[1] : '';
            const nowIso = hasExclude ? args[2] : args[1];
            let cnt = 0;
            let used_bytes = 0;
            for (const r of rows.values()) {
              if (r.owner_sub !== sub || r.revoked_at) continue;
              if (excludeSlug && r.slug === excludeSlug) continue;
              if (r.expires_at && r.expires_at <= nowIso) continue;
              cnt++;
              used_bytes += Number(r.total_bytes || 0);
            }
            return { cnt, used_bytes };
          }
          if (sql.includes('WHERE slug = ?')) {
            return rows.get(args[0]) || null;
          }
          return null;
        },
        async all() {
          executedSql.push(sql.trim());
          if (sql.includes('FROM _schema_migrations')) {
            return { results: [...migrations.values()] };
          }
          if (sql.includes('PRAGMA table_info(shares)')) {
            return { results: [...shareColumns].map((name) => ({ name })) };
          }
          if (sql.includes('WHERE owner_sub = ?')) {
            const sub = args[0];
            return { results: [...rows.values()].filter((r) => r.owner_sub === sub && !r.revoked_at) };
          }
          if (sql.includes('expires_at <= ?')) {
            const nowIso = args[0];
            return { results: [...rows.values()].filter((r) => !r.revoked_at && r.expires_at && r.expires_at <= nowIso) };
          }
          return { results: [] };
        },
        async run() {
          executedSql.push(sql.trim());
          if (sql.includes('INSERT OR IGNORE INTO _schema_migrations')) {
            const [id, name, applied_at] = args;
            if (!migrations.has(id)) migrations.set(id, { id, name, applied_at });
          } else if (sql.includes('ALTER TABLE shares ADD COLUMN')) {
            const m = sql.match(/ADD COLUMN\s+([a-zA-Z0-9_]+)/);
            if (m) {
              if (shareColumns.has(m[1])) throw new Error(`duplicate column name: ${m[1]}`);
              shareColumns.add(m[1]);
            }
          } else if (sql.includes('INSERT INTO shares')) {
            const [
              slug, owner_sub, owner_token_hash, title, description, cover_asset,
              content_hash, asset_manifest, total_bytes,
              visibility, passcode_hash, passcode_salt,
              expires_at, created_at, updated_at,
            ] = args;
            rows.set(slug, {
              slug, owner_sub, owner_token_hash, title, description, cover_asset,
              content_hash, asset_manifest, total_bytes, view_count: 0,
              visibility, passcode_hash, passcode_salt,
              expires_at, created_at, updated_at, revoked_at: '',
            });
          } else if (sql.includes('INSERT INTO abuse_reports')) {
            const [slug, reason, details, reporter_ip_hash, created_at] = args;
            abuseReports.push({ id: abuseReports.length + 1, slug, reason, details, reporter_ip_hash, created_at });
          } else if (sql.includes('SET title = ?')) {
            const [
              title, description, cover_asset, content_hash, asset_manifest, total_bytes,
              visibility, passcode_hash, passcode_salt,
              expires_at, updated_at, slug,
            ] = args;
            const r = rows.get(slug);
            Object.assign(r, {
              title, description, cover_asset, content_hash, asset_manifest, total_bytes,
              visibility, passcode_hash, passcode_salt,
              expires_at, updated_at,
            });
          } else if (sql.includes('SET expires_at = ?, visibility = ?')) {
            const [expires_at, visibility, passcode_hash, passcode_salt, updated_at, slug] = args;
            Object.assign(rows.get(slug), { expires_at, visibility, passcode_hash, passcode_salt, updated_at });
          } else if (sql.includes('SET revoked_at = ?')) {
            const [revoked_at, updated_at, slug] = args;
            Object.assign(rows.get(slug), { revoked_at, updated_at });
          } else if (sql.includes('view_count = view_count + 1')) {
            const r = rows.get(args[0]);
            if (r) r.view_count++;
          } else if (sql.includes('DELETE FROM rate_limits WHERE window_start < ?')) {
            const cutoff = args[0];
            for (const [k, v] of rateLimits.entries()) {
              if (v.window_start < cutoff) rateLimits.delete(k);
            }
          }
          return { success: true };
        },
      });
      return {
        ...runWithArgs([]),
        bind(...args) {
          return runWithArgs(args);
        },
      };
    },
    _rows: rows,
    _rateLimits: rateLimits,
    _abuseReports: abuseReports,
    _migrations: migrations,
    _shareColumns: shareColumns,
    _executedSql: executedSql,
  };

  return {
    SHARES_BUCKET,
    SHARES_DB,
    PUBLIC_ORIGIN: 'https://share.alma.now',
    COOKIE_SIGNING_SECRET: 'test-cookie-signing-secret',
    ...extra,
  };
}

async function signJWT(payload, secret) {
  const b64 = (s) => Buffer.from(s).toString('base64url');
  const head = b64(JSON.stringify({ alg: 'HS256', typ: 'JWT' }));
  const body = b64(JSON.stringify(payload));
  const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sig = Buffer.from(await crypto.subtle.sign('HMAC', key, new TextEncoder().encode(`${head}.${body}`))).toString('base64url');
  return `${head}.${body}.${sig}`;
}

function makeBundleForm(meta, html = '<p>hello</p>', assets = []) {
  const fd = new FormData();
  fd.set('meta', JSON.stringify(meta));
  fd.set('html', new Blob([html], { type: 'text/html' }), 'index.html');
  for (const a of assets) {
    fd.append('asset', new Blob([a.data], { type: a.type }), a.name);
  }
  return fd;
}

test('full share lifecycle, OG tags, fallback OG, viewCount, sandbox CSP, and revocation', async () => {
  const env = makeEnv();
  const fd = makeBundleForm(
    { title: '场景 1 · 新饼干地面纹理', description: 'Sugar Frost', coverAsset: 'a1-scene.png' },
    '<div><img src="./assets/a1-scene.png"><svg></svg></div>',
    [
      { name: 'a1-scene.png', type: 'image/png', data: new Uint8Array([0x89, 0x50, 0x4e, 0x47]) },
      { name: 'icon.svg', type: 'image/svg+xml', data: '<svg xmlns="http://www.w3.org/2000/svg"></svg>' },
    ]
  );

  const createRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: fd }), env);
  assert.equal(createRes.status, 201);
  const created = await createRes.json();
  assert.ok(created.slug);
  assert.ok(created.ownerToken);
  assert.equal(created.visibility, 'unlisted');
  assert.equal(created.viewCount, 0);
  assert.equal(created.url, `https://share.alma.now/s/${created.slug}`);

  // Shell page has OG image, footer polish, report modal, and sandboxed iframe without allow-same-origin
  const shellRes = await handleRequest(new Request(created.url), env);
  assert.equal(shellRes.status, 200);
  const shellHtml = await shellRes.text();
  assert.match(shellHtml, /og:image" content="https:\/\/share\.alma\.now\/a\/[^"]+\/a1-scene\.png"/);
  assert.match(shellHtml, /twitter:card" content="summary_large_image"/);
  assert.ok(shellHtml.includes('Made with Alma'));
  assert.ok(shellHtml.includes('Report abuse'));
  assert.ok(shellHtml.includes('/api/v1/report'));
  assert.ok(!shellHtml.includes('allow-same-origin'));

  // GET /api/v1/shares/:slug requires owner auth and reports incremented viewCount
  const unauthGet = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`), env);
  assert.equal(unauthGet.status, 403);
  const metaRes = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    headers: { 'x-alma-owner-token': created.ownerToken },
  }), env);
  assert.equal(metaRes.status, 200);
  const meta = await metaRes.json();
  assert.equal(meta.slug, created.slug);
  assert.equal(meta.visibility, 'unlisted');
  assert.equal(meta.viewCount, 1);
  assert.equal(meta.title, '场景 1 · 新饼干地面纹理');
  assert.equal(meta.description, 'Sugar Frost');

  // Raw page enforces opaque-origin sandbox CSP and rewritten asset URL
  const rawRes = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`), env);
  assert.equal(rawRes.status, 200);
  const csp = rawRes.headers.get('content-security-policy');
  assert.ok(csp.includes('sandbox allow-scripts'));
  assert.ok(!csp.includes('allow-same-origin'));
  const rawText = await rawRes.text();
  assert.ok(rawText.includes(`https://share.alma.now/a/${created.slug}/a1-scene.png`));

  // Asset serves with CORS * and SVG carries sandbox CSP
  const pngRes = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/a1-scene.png`), env);
  assert.equal(pngRes.status, 200);
  assert.equal(pngRes.headers.get('access-control-allow-origin'), '*');
  assert.equal(pngRes.headers.get('cache-control'), 'public, max-age=31536000, immutable');
  const svgRes = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/icon.svg`), env);
  assert.equal(svgRes.status, 200);
  assert.equal(svgRes.headers.get('content-security-policy'), "sandbox; default-src 'none'");

  // Unauthorized PUT is rejected with 403
  const badUpdate = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, { method: 'PUT', body: new FormData() }), env);
  assert.equal(badUpdate.status, 403);

  // Authorized PUT with X-Alma-Owner-Token updates in place and returns visibility + viewCount
  const fd2 = makeBundleForm({ title: 'Sugar Frost v2' }, '<p>v2</p>');
  const updRes = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PUT',
    headers: { 'x-alma-owner-token': created.ownerToken },
    body: fd2,
  }), env);
  assert.equal(updRes.status, 200);
  const updated = await updRes.json();
  assert.equal(updated.visibility, 'unlisted');
  assert.equal(updated.viewCount, 1);
  assert.equal(env.SHARES_BUCKET._objects.has(`shares/${created.slug}/assets/a1-scene.png`), false);

  // Without cover asset, shell falls back to https://alma.now/assets/og-alma.png
  const fallbackShell = await handleRequest(new Request(created.url), env);
  assert.equal(fallbackShell.status, 200);
  const fallbackHtml = await fallbackShell.text();
  assert.match(fallbackHtml, /og:image" content="https:\/\/alma\.now\/assets\/og-alma\.png"/);

  // Revoke deletes R2 objects and shell returns 404
  const delRes = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'DELETE',
    headers: { 'x-alma-owner-token': created.ownerToken },
  }), env);
  assert.equal(delRes.status, 200);
  const afterDel = await handleRequest(new Request(created.url), env);
  assert.equal(afterDel.status, 404);
});

test('passcode protection: lock, unlock cookie, asset gating, PUT/PATCH preserve & clear', async () => {
  const env = makeEnv();
  const fd = makeBundleForm(
    { title: 'Top Secret Roadmap', description: 'Internal Q4 Metrics', coverAsset: 'chart.png', passcode: 's3cr3t!' },
    '<main><img src="./assets/chart.png"></main>',
    [{ name: 'chart.png', type: 'image/png', data: new Uint8Array([0x89, 0x50, 0x4e, 0x47]) }]
  );

  const createRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: fd }), env);
  assert.equal(createRes.status, 201);
  const created = await createRes.json();
  assert.equal(created.visibility, 'passcode');
  assert.equal(created.viewCount, 0);

  // Verify passcode stored as salted PBKDF2 hash, never plaintext
  const stored = env.SHARES_DB._rows.get(created.slug);
  assert.ok(stored.passcode_hash.startsWith('pbkdf2_sha256:100000:'));
  assert.ok(!stored.passcode_hash.includes('s3cr3t!'));
  assert.ok(stored.passcode_salt.length >= 32);

  // Locked shell hides title, description, and og:image; does not increment viewCount
  const lockedShell = await handleRequest(new Request(created.url), env);
  assert.equal(lockedShell.status, 200);
  assert.equal(lockedShell.headers.get('cache-control'), 'private, no-store');
  const lockedHtml = await lockedShell.text();
  assert.ok(lockedHtml.includes(`/s/${created.slug}/unlock`));
  assert.ok(!lockedHtml.includes('Top Secret Roadmap'));
  assert.ok(!lockedHtml.includes('Internal Q4 Metrics'));
  assert.ok(!lockedHtml.includes('og:image'));
  assert.ok(!lockedHtml.includes('chart.png'));
  assert.equal(env.SHARES_DB._rows.get(created.slug).view_count, 0);

  // Locked /raw/:slug and /a/:slug/* reject unauthenticated & forged cookies
  const lockedRaw = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`), env);
  assert.equal(lockedRaw.status, 401);
  const lockedAsset = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/chart.png`), env);
  assert.equal(lockedAsset.status, 401);
  const forgedCookie = `alma_pass_${created.slug}=9999999999.Zm9yZ2Vk`;
  const forgedRaw = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`, {
    headers: { cookie: forgedCookie },
  }), env);
  assert.equal(forgedRaw.status, 401);

  // Wrong passcode returns 401 without setting cookie
  const badUnlock = await handleRequest(new Request(`https://share.alma.now/s/${created.slug}/unlock`, {
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded' },
    body: 'passcode=wrongpass',
  }), env);
  assert.equal(badUnlock.status, 401);
  assert.equal(badUnlock.headers.get('set-cookie'), null);

  // Correct passcode sets HttpOnly HMAC cookie and redirects 303 /s/:slug
  const okUnlock = await handleRequest(new Request(`https://share.alma.now/s/${created.slug}/unlock`, {
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded' },
    body: 'passcode=s3cr3t%21',
  }), env);
  assert.equal(okUnlock.status, 303);
  assert.equal(okUnlock.headers.get('location'), `/s/${created.slug}`);
  const setCookie = okUnlock.headers.get('set-cookie') || '';
  assert.ok(setCookie.startsWith(`alma_pass_${created.slug}=`));
  assert.ok(setCookie.includes('HttpOnly'));
  assert.ok(setCookie.includes('SameSite=Lax'));
  assert.ok(setCookie.includes('Secure'));
  assert.ok(setCookie.includes('Path=/'));
  assert.ok(setCookie.includes('Max-Age=86400'));
  const cookiePair = setCookie.split(';')[0];

  // Unlocked shell renders real title, sandboxed iframe, and increments viewCount
  const unlockedShell = await handleRequest(new Request(created.url, { headers: { cookie: cookiePair } }), env);
  assert.equal(unlockedShell.status, 200);
  assert.equal(unlockedShell.headers.get('cache-control'), 'private, no-store');
  const unlockedHtml = await unlockedShell.text();
  assert.ok(unlockedHtml.includes('Top Secret Roadmap'));
  assert.ok(!unlockedHtml.includes('allow-same-origin'));
  assert.equal(env.SHARES_DB._rows.get(created.slug).view_count, 1);

  // Unlocked /raw/:slug serves sandboxed HTML with signed ?pt= token on asset URLs
  const unlockedRaw = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`, {
    headers: { cookie: cookiePair },
  }), env);
  assert.equal(unlockedRaw.status, 200);
  assert.equal(unlockedRaw.headers.get('cache-control'), 'private, no-store');
  const rawCsp = unlockedRaw.headers.get('content-security-policy');
  assert.ok(rawCsp.includes('sandbox allow-scripts'));
  assert.ok(!rawCsp.includes('allow-same-origin'));
  const rawBody = await unlockedRaw.text();
  const ptMatch = rawBody.match(/\/a\/[^/]+\/chart\.png\?pt=([^"'\s]+)/);
  assert.ok(ptMatch, 'expected ?pt= asset token in passcode-protected raw HTML');

  // Asset works with HttpOnly cookie AND with ?pt= token (for opaque-origin iframe), never publicly cached
  const cookieAsset = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/chart.png`, {
    headers: { cookie: cookiePair },
  }), env);
  assert.equal(cookieAsset.status, 200);
  assert.equal(cookieAsset.headers.get('cache-control'), 'private, no-store');

  const tokenAsset = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/chart.png?pt=${ptMatch[1]}`), env);
  assert.equal(tokenAsset.status, 200);
  assert.equal(tokenAsset.headers.get('cache-control'), 'private, no-store');

  // PUT without meta.passcode preserves existing passcode & cookie validity
  const putPreserve = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PUT',
    headers: { 'x-alma-owner-token': created.ownerToken },
    body: makeBundleForm({ title: 'Top Secret Roadmap v2' }, '<p>v2</p>'),
  }), env);
  assert.equal(putPreserve.status, 200);
  const putPreserveBody = await putPreserve.json();
  assert.equal(putPreserveBody.visibility, 'passcode');
  const stillUnlocked = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`, {
    headers: { cookie: cookiePair },
  }), env);
  assert.equal(stillUnlocked.status, 200);

  // PATCH with only expiresInDays preserves passcode
  const patchExpiry = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PATCH',
    headers: { 'x-alma-owner-token': created.ownerToken, 'content-type': 'application/json' },
    body: JSON.stringify({ expiresInDays: 7 }),
  }), env);
  assert.equal(patchExpiry.status, 200);
  const patched1 = await patchExpiry.json();
  assert.equal(patched1.visibility, 'passcode');
  assert.ok(patched1.expiresAt);

  // PATCH with new passcode preserves expiresAt and invalidates previous cookie
  const patchRotate = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PATCH',
    headers: { 'x-alma-owner-token': created.ownerToken, 'content-type': 'application/json' },
    body: JSON.stringify({ passcode: 'rotated-pass' }),
  }), env);
  assert.equal(patchRotate.status, 200);
  const patched2 = await patchRotate.json();
  assert.equal(patched2.visibility, 'passcode');
  assert.equal(patched2.expiresAt, patched1.expiresAt);
  const oldCookieNowInvalid = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`, {
    headers: { cookie: cookiePair },
  }), env);
  assert.equal(oldCookieNowInvalid.status, 401);

  // PATCH with passcode:"" and expiresInDays:0 clears both passcode and expiry
  const patchClear = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PATCH',
    headers: { 'x-alma-owner-token': created.ownerToken, 'content-type': 'application/json' },
    body: JSON.stringify({ passcode: '', expiresInDays: 0 }),
  }), env);
  assert.equal(patchClear.status, 200);
  const patched3 = await patchClear.json();
  assert.equal(patched3.visibility, 'unlisted');
  assert.equal(patched3.expiresAt, '');

  // Now raw page is accessible without cookie
  const publicRaw = await handleRequest(new Request(`https://share.alma.now/raw/${created.slug}`), env);
  assert.equal(publicRaw.status, 200);

  // PUT with passcode sets it again, and PUT with passcode:"" clears it
  const putLock = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PUT',
    headers: { 'x-alma-owner-token': created.ownerToken },
    body: makeBundleForm({ title: 'Relocked', passcode: 'again!' }, '<p>v3</p>'),
  }), env);
  assert.equal((await putLock.json()).visibility, 'passcode');
  const putClear = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PUT',
    headers: { 'x-alma-owner-token': created.ownerToken },
    body: makeBundleForm({ title: 'Unlocked Again', passcode: '' }, '<p>v4</p>'),
  }), env);
  assert.equal((await putClear.json()).visibility, 'unlisted');
});

test('JWT account ownership, list fields, fail-closed auth config, and expired sweep', async () => {
  const misconfEnv = makeEnv({ REQUIRE_ACCOUNT_AUTH: '1' });
  const failClosed = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: new FormData() }), misconfEnv);
  assert.equal(failClosed.status, 503);

  const secret = 'test-relay-secret-123';
  const env = makeEnv({ RELAY_TOKEN_SECRET: secret, REQUIRE_ACCOUNT_AUTH: '1' });

  // Unauthenticated rejected when REQUIRE_ACCOUNT_AUTH=1
  const noAuth = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: new FormData() }), env);
  assert.equal(noAuth.status, 401);

  const jwt = await signJWT({ sub: 'user_42', aud: 'alma-relay', exp: Math.floor(Date.now() / 1000) + 3600 }, secret);
  const otherJwt = await signJWT({ sub: 'user_99', aud: 'alma-relay', exp: Math.floor(Date.now() / 1000) + 3600 }, secret);
  const fd = makeBundleForm({ title: 'Account Card', expiresInDays: 1, passcode: 'team-pin' }, '<p>hello</p>');
  const okRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: `Bearer ${jwt}` },
    body: fd,
  }), env);
  assert.equal(okRes.status, 201);
  const created = await okRes.json();
  assert.equal(created.visibility, 'passcode');

  // Account can list its shares with visibility and viewCount
  const listRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    headers: { authorization: `Bearer ${jwt}` },
  }), env);
  assert.equal(listRes.status, 200);
  const listed = await listRes.json();
  assert.equal(listed.shares.length, 1);
  assert.equal(listed.shares[0].visibility, 'passcode');
  assert.equal(listed.shares[0].viewCount, 0);

  // Owner JWT can inspect metadata via GET /api/v1/shares/:slug; other JWT gets 403
  const ownMeta = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    headers: { authorization: `Bearer ${jwt}` },
  }), env);
  assert.equal(ownMeta.status, 200);
  const otherMeta = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    headers: { authorization: `Bearer ${otherJwt}` },
  }), env);
  assert.equal(otherMeta.status, 403);

  // Force expiry + stale rate limit entry and verify sweep cleans both
  env.SHARES_DB._rows.get(created.slug).expires_at = '2020-01-01T00:00:00.000Z';
  env.SHARES_DB._rateLimits.set('pub:ip:1.2.3.4', { count: 5, window_start: 100 });
  const expiredRes = await handleRequest(new Request(created.url), env);
  assert.equal(expiredRes.status, 410);
  const swept = await sweepExpired(env);
  assert.equal(swept, 1);
  assert.equal(env.SHARES_BUCKET._objects.size, 0);
  assert.equal(env.SHARES_DB._rateLimits.has('pub:ip:1.2.3.4'), false);
});

test('per-IP and per-account publish rate limit (20/min -> 429)', async () => {
  const secret = 'rl-secret';
  const env = makeEnv({ RELAY_TOKEN_SECRET: secret });
  const jwt = await signJWT({ sub: 'user_rl', aud: 'alma-relay', exp: Math.floor(Date.now() / 1000) + 3600 }, secret);

  // 20 publishes from one IP succeed; 21st returns 429 with Retry-After
  for (let i = 0; i < 20; i++) {
    const res = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
      method: 'POST',
      headers: { 'cf-connecting-ip': '203.0.113.10' },
      body: makeBundleForm({ title: `Card ${i}` }),
    }), env);
    assert.equal(res.status, 201, `expected 201 on publish ${i + 1}`);
  }
  const ipBlocked = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '203.0.113.10' },
    body: makeBundleForm({ title: 'Card 21' }),
  }), env);
  assert.equal(ipBlocked.status, 429);
  assert.ok(Number(ipBlocked.headers.get('retry-after')) >= 1);

  // Per-account limit across distinct IPs
  for (let i = 0; i < 20; i++) {
    const res = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
      method: 'POST',
      headers: {
        'cf-connecting-ip': `198.51.100.${i + 1}`,
        authorization: `Bearer ${jwt}`,
      },
      body: makeBundleForm({ title: `Acct ${i}` }),
    }), env);
    assert.equal(res.status, 201);
  }
  const acctBlocked = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: {
      'cf-connecting-ip': '198.51.100.99',
      authorization: `Bearer ${jwt}`,
    },
    body: makeBundleForm({ title: 'Acct 21' }),
  }), env);
  assert.equal(acctBlocked.status, 429);
  assert.ok(Number(acctBlocked.headers.get('retry-after')) >= 1);
});

test('per-account 500 MB storage quota enforced on POST and PUT', async () => {
  const secret = 'quota-secret';
  const env = makeEnv({ RELAY_TOKEN_SECRET: secret });
  const jwt = await signJWT({ sub: 'user_quota', aud: 'alma-relay', exp: Math.floor(Date.now() / 1000) + 3600 }, secret);
  const MB = 1024 * 1024;

  // Seed an existing 499.5 MB active share for user_quota
  env.SHARES_DB._rows.set('existing1', {
    slug: 'existing1',
    owner_sub: 'user_quota',
    owner_token_hash: 'h',
    title: 'Big',
    description: '',
    cover_asset: '',
    content_hash: '',
    asset_manifest: '[]',
    total_bytes: Math.floor(499.5 * MB),
    view_count: 0,
    visibility: 'unlisted',
    passcode_hash: '',
    passcode_salt: '',
    expires_at: '',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    revoked_at: '',
  });
  await env.SHARES_BUCKET.put('shares/existing1/index.html', '<p>keep me</p>');

  // A 1 MB publish exceeds 500 MB -> 413
  const bigHtml = 'x'.repeat(1 * MB);
  const overRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: `Bearer ${jwt}`, 'cf-connecting-ip': '192.0.2.1' },
    body: makeBundleForm({ title: 'Over Quota' }, bigHtml),
  }), env);
  assert.equal(overRes.status, 413);
  assert.match((await overRes.json()).error, /500 MB/i);

  // A small publish within remaining 0.5 MB succeeds
  const smallRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: `Bearer ${jwt}`, 'cf-connecting-ip': '192.0.2.2' },
    body: makeBundleForm({ title: 'Fits' }, '<p>tiny</p>'),
  }), env);
  assert.equal(smallRes.status, 201);
  const smallCreated = await smallRes.json();

  // Updating small share to 1 MB exceeds 500 MB -> 413 and preserves existing R2 HTML
  const overPut = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${smallCreated.slug}`, {
    method: 'PUT',
    headers: { authorization: `Bearer ${jwt}`, 'cf-connecting-ip': '192.0.2.3' },
    body: makeBundleForm({ title: 'Too Big Update' }, bigHtml),
  }), env);
  assert.equal(overPut.status, 413);
  assert.ok(env.SHARES_BUCKET._objects.has(`shares/${smallCreated.slug}/index.html`));
});

test('abuse reporting validation, storage, and per-IP rate limiting', async () => {
  const env = makeEnv();
  const createRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    body: makeBundleForm({ title: 'Reported Card' }),
  }), env);
  const created = await createRes.json();

  // Invalid slug / missing reason / unknown slug
  const badSlug = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.5' },
    body: JSON.stringify({ slug: '../bad', reason: 'spam' }),
  }), env);
  assert.equal(badSlug.status, 400);

  const noReason = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.6' },
    body: JSON.stringify({ slug: created.slug, reason: '' }),
  }), env);
  assert.equal(noReason.status, 400);

  const missingSlug = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.7' },
    body: JSON.stringify({ slug: 'notfound99', reason: 'spam' }),
  }), env);
  assert.equal(missingSlug.status, 404);

  // Valid report stored with hashed IP
  const okRes = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.8' },
    body: JSON.stringify({ slug: created.slug, reason: 'phishing', details: 'Fake login form' }),
  }), env);
  assert.equal(okRes.status, 200);
  assert.deepEqual(await okRes.json(), { ok: true });
  assert.equal(env.SHARES_DB._abuseReports.length, 1);
  assert.equal(env.SHARES_DB._abuseReports[0].slug, created.slug);
  assert.equal(env.SHARES_DB._abuseReports[0].reason, 'phishing');
  assert.equal(env.SHARES_DB._abuseReports[0].details, 'Fake login form');
  assert.ok(env.SHARES_DB._abuseReports[0].reporter_ip_hash.length === 64);
  assert.notEqual(env.SHARES_DB._abuseReports[0].reporter_ip_hash, '198.51.100.8');

  // Rate limit per IP after 10 reports/min
  for (let i = 0; i < 9; i++) {
    const r = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.8' },
      body: JSON.stringify({ slug: created.slug, reason: 'spam' }),
    }), env);
    assert.equal(r.status, 200);
  }
  const rlRes = await handleRequest(new Request('https://share.alma.now/api/v1/report', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '198.51.100.8' },
    body: JSON.stringify({ slug: created.slug, reason: 'spam' }),
  }), env);
  assert.equal(rlRes.status, 429);
  assert.ok(Number(rlRes.headers.get('retry-after')) >= 1);
});

test('passcode cookie cross-slug isolation, unlock rate limit, self-host key, and health HEAD', async () => {
  const env = makeEnv({ SELF_HOST_API_KEY: 'self-secret-key' });

  // Health GET & HEAD
  const hGet = await handleRequest(new Request('https://share.alma.now/health'), env);
  assert.equal(hGet.status, 200);
  assert.deepEqual(await hGet.json(), {
    ok: true,
    service: 'alma-share',
    schemaVersion: 2,
    authRequired: false,
    accountAuthConfigured: false,
  });
  const hHead = await handleRequest(new Request('https://share.alma.now/health', { method: 'HEAD' }), env);
  assert.equal(hHead.status, 200);

  // Create two passcode-protected shares with the same passcode using SELF_HOST_API_KEY
  const mk = async (title) => {
    const res = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
      method: 'POST',
      headers: { authorization: 'Bearer self-secret-key', 'cf-connecting-ip': '203.0.113.50' },
      body: makeBundleForm({ title, passcode: 'same-pass' }),
    }), env);
    assert.equal(res.status, 201);
    return res.json();
  };
  const s1 = await mk('Card One');
  const s2 = await mk('Card Two');

  // SELF_HOST_API_KEY authorizes GET /api/v1/shares/:slug
  const selfMeta = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${s1.slug}`, {
    headers: { authorization: 'Bearer self-secret-key' },
  }), env);
  assert.equal(selfMeta.status, 200);

  // Unlock s1 and attempt to reuse cookie value against s2 -> rejected
  const u1 = await handleRequest(new Request(`https://share.alma.now/s/${s1.slug}/unlock`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'cf-connecting-ip': '203.0.113.51' },
    body: JSON.stringify({ passcode: 'same-pass' }),
  }), env);
  assert.equal(u1.status, 303);
  const s1Val = (u1.headers.get('set-cookie') || '').split(';')[0].split('=')[1];
  const crossRaw = await handleRequest(new Request(`https://share.alma.now/raw/${s2.slug}`, {
    headers: { cookie: `alma_pass_${s2.slug}=${s1Val}` },
  }), env);
  assert.equal(crossRaw.status, 401);

  // Unlock brute-force rate limit (20/min -> 429 on 21st)
  for (let i = 0; i < 20; i++) {
    const r = await handleRequest(new Request(`https://share.alma.now/s/${s2.slug}/unlock`, {
      method: 'POST',
      headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': '203.0.113.52' },
      body: 'passcode=nope',
    }), env);
    assert.equal(r.status, 401);
  }
  const lockedOut = await handleRequest(new Request(`https://share.alma.now/s/${s2.slug}/unlock`, {
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': '203.0.113.52' },
    body: 'passcode=same-pass',
  }), env);
  assert.equal(lockedOut.status, 429);
  assert.ok(Number(lockedOut.headers.get('retry-after')) >= 1);
});

test('COMMUNITY_API RPC service binding enforces mandatory account auth and ownership', async () => {
  const validTokens = new Map([
    ['tok-alice', { sub: 'acct_alice', email: 'alice@example.com' }],
    ['tok-bob', { sub: 'acct_bob', email: 'bob@example.com' }],
  ]);
  const calls = [];
  const env = makeEnv({
    REQUIRE_ACCOUNT_AUTH: '1',
    COMMUNITY_API: {
      async verify(token) {
        calls.push(token);
        return validTokens.get(token) || null;
      },
    },
  });

  // /health reports authRequired=true and accountAuthConfigured=true
  const healthRes = await handleRequest(new Request('https://share.alma.now/health'), env);
  assert.equal(healthRes.status, 200);
  assert.deepEqual(await healthRes.json(), {
    ok: true,
    service: 'alma-share',
    schemaVersion: 2,
    authRequired: true,
    accountAuthConfigured: true,
  });

  // Missing token -> 401
  const unauthRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    body: makeBundleForm({ title: 'No Auth' }),
  }), env);
  assert.equal(unauthRes.status, 401);
  assert.match((await unauthRes.json()).error, /Sign in with your Alma account/i);

  // Invalid / banned token -> 401
  const badRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: 'Bearer tok-banned' },
    body: makeBundleForm({ title: 'Bad Auth' }),
  }), env);
  assert.equal(badRes.status, 401);
  assert.match((await badRes.json()).error, /Valid Alma account token required/i);

  // Valid token -> 201 and bound to acct_alice
  const okRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: 'Bearer tok-alice' },
    body: makeBundleForm({ title: 'Alice RPC Card' }, '<p>via rpc</p>'),
  }), env);
  assert.equal(okRes.status, 201);
  const created = await okRes.json();

  // List shares returns Alice's card; Bob sees empty list
  const aliceList = await (await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    headers: { authorization: 'Bearer tok-alice' },
  }), env)).json();
  assert.equal(aliceList.shares.length, 1);
  assert.equal(aliceList.shares[0].slug, created.slug);

  const bobList = await (await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    headers: { authorization: 'Bearer tok-bob' },
  }), env)).json();
  assert.equal(bobList.shares.length, 0);

  // Bob cannot delete Alice's share; Alice can delete using only her account token
  const bobDel = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'DELETE',
    headers: { authorization: 'Bearer tok-bob' },
  }), env);
  assert.equal(bobDel.status, 403);

  const aliceDel = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'DELETE',
    headers: { authorization: 'Bearer tok-alice' },
  }), env);
  assert.equal(aliceDel.status, 200);
  assert.ok(calls.includes('tok-alice'));
  assert.ok(calls.includes('tok-bob'));
  assert.ok(calls.includes('tok-banned'));
});

test('in-worker ensureSchema is idempotent and caches per DB instance', async () => {
  const env = makeEnv();
  await ensureSchema(env.SHARES_DB);
  assert.equal(env.SHARES_DB._migrations.has(1), true);
  assert.equal(env.SHARES_DB._migrations.has(2), true);
  assert.equal(env.SHARES_DB._shareColumns.has('visibility'), true);
  assert.equal(env.SHARES_DB._shareColumns.has('passcode_hash'), true);
  assert.equal(env.SHARES_DB._shareColumns.has('passcode_salt'), true);

  const sqlCountAfterFirst = env.SHARES_DB._executedSql.length;
  await ensureSchema(env.SHARES_DB);
  assert.equal(env.SHARES_DB._executedSql.length, sqlCountAfterFirst, 'second ensureSchema call should be cached');
});

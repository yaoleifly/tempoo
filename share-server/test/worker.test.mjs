import test from 'node:test';
import assert from 'node:assert/strict';
import { handleRequest, sweepExpired } from '../src/worker.mjs';

function makeEnv(extra = {}) {
  const objects = new Map();
  const rows = new Map();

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
      return {
        bind(...args) {
          return {
            async first() {
              if (sql.includes('COUNT(*)')) {
                const sub = args[0];
                let cnt = 0;
                for (const r of rows.values()) if (r.owner_sub === sub && !r.revoked_at) cnt++;
                return { cnt };
              }
              if (sql.includes('WHERE slug = ?')) {
                return rows.get(args[0]) || null;
              }
              return null;
            },
            async all() {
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
              if (sql.startsWith('\n      INSERT INTO shares') || sql.includes('INSERT INTO shares')) {
                const [slug, owner_sub, owner_token_hash, title, description, cover_asset, content_hash, asset_manifest, total_bytes, expires_at, created_at, updated_at] = args;
                rows.set(slug, { slug, owner_sub, owner_token_hash, title, description, cover_asset, content_hash, asset_manifest, total_bytes, view_count: 0, expires_at, created_at, updated_at, revoked_at: '' });
              } else if (sql.includes('SET title = ?')) {
                const [title, description, cover_asset, content_hash, asset_manifest, total_bytes, expires_at, updated_at, slug] = args;
                const r = rows.get(slug);
                Object.assign(r, { title, description, cover_asset, content_hash, asset_manifest, total_bytes, expires_at, updated_at });
              } else if (sql.includes('SET expires_at = ?')) {
                const [expires_at, updated_at, slug] = args;
                Object.assign(rows.get(slug), { expires_at, updated_at });
              } else if (sql.includes('SET revoked_at = ?')) {
                const [revoked_at, updated_at, slug] = args;
                Object.assign(rows.get(slug), { revoked_at, updated_at });
              } else if (sql.includes('view_count = view_count + 1')) {
                const r = rows.get(args[0]);
                if (r) r.view_count++;
              }
              return { success: true };
            },
          };
        },
      };
    },
    _rows: rows,
  };

  return { SHARES_BUCKET, SHARES_DB, PUBLIC_ORIGIN: 'https://share.alma.now', ...extra };
}

async function signJWT(payload, secret) {
  const b64 = (s) => Buffer.from(s).toString('base64url');
  const head = b64(JSON.stringify({ alg: 'HS256', typ: 'JWT' }));
  const body = b64(JSON.stringify(payload));
  const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sig = Buffer.from(await crypto.subtle.sign('HMAC', key, new TextEncoder().encode(`${head}.${body}`))).toString('base64url');
  return `${head}.${body}.${sig}`;
}

test('full share lifecycle, OG tags, sandbox CSP, and revocation', async () => {
  const env = makeEnv();
  const fd = new FormData();
  fd.set('meta', JSON.stringify({ title: '场景 1 · 新饼干地面纹理', description: 'Sugar Frost', coverAsset: 'a1-scene.png' }));
  fd.set('html', new Blob(['<div><img src="./assets/a1-scene.png"><svg></svg></div>'], { type: 'text/html' }), 'index.html');
  fd.append('asset', new Blob([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], { type: 'image/png' }), 'a1-scene.png');
  fd.append('asset', new Blob(['<svg xmlns="http://www.w3.org/2000/svg"></svg>'], { type: 'image/svg+xml' }), 'icon.svg');

  const createRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: fd }), env);
  assert.equal(createRes.status, 201);
  const created = await createRes.json();
  assert.ok(created.slug);
  assert.ok(created.ownerToken);
  assert.equal(created.url, `https://share.alma.now/s/${created.slug}`);

  // Shell page has OG image + sandboxed iframe without allow-same-origin
  const shellRes = await handleRequest(new Request(created.url), env);
  assert.equal(shellRes.status, 200);
  const shellHtml = await shellRes.text();
  assert.match(shellHtml, /og:image" content="https:\/\/share\.alma\.now\/a\/[^"]+\/a1-scene\.png"/);
  assert.match(shellHtml, /twitter:card" content="summary_large_image"/);
  assert.ok(!shellHtml.includes('allow-same-origin'));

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
  const svgRes = await handleRequest(new Request(`https://share.alma.now/a/${created.slug}/icon.svg`), env);
  assert.equal(svgRes.status, 200);
  assert.equal(svgRes.headers.get('content-security-policy'), "sandbox; default-src 'none'");

  // Unauthorized PUT is rejected with 403
  const badUpdate = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, { method: 'PUT', body: new FormData() }), env);
  assert.equal(badUpdate.status, 403);

  // Authorized PUT with X-Alma-Owner-Token updates in place
  const fd2 = new FormData();
  fd2.set('meta', JSON.stringify({ title: 'Sugar Frost v2' }));
  fd2.set('html', new Blob(['<p>v2</p>'], { type: 'text/html' }), 'index.html');
  const updRes = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'PUT',
    headers: { 'x-alma-owner-token': created.ownerToken },
    body: fd2,
  }), env);
  assert.equal(updRes.status, 200);
  assert.equal(env.SHARES_BUCKET._objects.has(`shares/${created.slug}/assets/a1-scene.png`), false);

  // Revoke deletes R2 objects and shell returns 404
  const delRes = await handleRequest(new Request(`https://share.alma.now/api/v1/shares/${created.slug}`, {
    method: 'DELETE',
    headers: { 'x-alma-owner-token': created.ownerToken },
  }), env);
  assert.equal(delRes.status, 200);
  const afterDel = await handleRequest(new Request(created.url), env);
  assert.equal(afterDel.status, 404);
});

test('JWT account ownership and expired sweep', async () => {
  const secret = 'test-relay-secret-123';
  const env = makeEnv({ RELAY_TOKEN_SECRET: secret, REQUIRE_ACCOUNT_AUTH: '1' });

  // Unauthenticated rejected when REQUIRE_ACCOUNT_AUTH=1
  const noAuth = await handleRequest(new Request('https://share.alma.now/api/v1/shares', { method: 'POST', body: new FormData() }), env);
  assert.equal(noAuth.status, 401);

  const jwt = await signJWT({ sub: 'user_42', aud: 'alma-relay', exp: Math.floor(Date.now() / 1000) + 3600 }, secret);
  const fd = new FormData();
  fd.set('meta', JSON.stringify({ title: 'Account Card', expiresInDays: 1 }));
  fd.set('html', new Blob(['<p>hello</p>'], { type: 'text/html' }), 'index.html');
  const okRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    method: 'POST',
    headers: { authorization: `Bearer ${jwt}` },
    body: fd,
  }), env);
  assert.equal(okRes.status, 201);
  const created = await okRes.json();

  // Account can list its shares
  const listRes = await handleRequest(new Request('https://share.alma.now/api/v1/shares', {
    headers: { authorization: `Bearer ${jwt}` },
  }), env);
  assert.equal(listRes.status, 200);
  const listed = await listRes.json();
  assert.equal(listed.shares.length, 1);

  // Force expiry and verify sweep cleans up
  env.SHARES_DB._rows.get(created.slug).expires_at = '2020-01-01T00:00:00.000Z';
  const expiredRes = await handleRequest(new Request(created.url), env);
  assert.equal(expiredRes.status, 410);
  const swept = await sweepExpired(env);
  assert.equal(swept, 1);
  assert.equal(env.SHARES_BUCKET._objects.size, 0);
});

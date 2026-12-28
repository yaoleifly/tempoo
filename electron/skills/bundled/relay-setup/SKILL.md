---
name: relay-setup
description: Guide users step-by-step to deploy, secure, verify, and connect their own self-hosted Alma Relay server (Cloudflare Workers, Docker Compose with automatic HTTPS on a VPS, or Docker/Node behind an existing reverse proxy) and wire this desktop Alma to it automatically. Use when the user wants to install, host, migrate, upgrade, or troubleshoot a self-hosted Alma Relay server.
allowed-tools:
  - Bash
  - Read
  - Write
  - Edit
description-zh: "一步步引导部署、配置、验证并接入自建 Alma Relay 中继服务器（Cloudflare Workers、VPS Docker 自动 HTTPS 或反向代理部署），并自动为当前桌面端 Alma 完成配置"
description-ja: "セルフホストの Alma Relay サーバー（Cloudflare Workers、VPS の Docker 自動 HTTPS、既存リバースプロキシ経由）の導入・設定・検証・デスクトップ Alma への接続を順を追って案内する"
---

# Alma Relay Self-Hosting Setup

Help the user deploy their own open-source **[alma-relay](https://github.com/yetone/alma-relay)** server, verify `/healthz`, wire this desktop Alma to it automatically, and re-pair their phone.

## 1. Guided Discovery (Keep It Short)

Before deploying anything, check what the user has already told you and ask **only** the missing questions (2–3 short bullets):

1. **Which deployment option do you want?**
   - **Option A — Cloudflare Workers (recommended if you don't have a VPS):** Free tier, no server to maintain, automatic HTTPS (`*.workers.dev` or custom domain). Needs a Cloudflare account (`wrangler`).
   - **Option B — VPS with Docker Compose + automatic HTTPS (best for low latency near you or TURN):** Needs a Linux VPS with Docker, ports `80`/`443` open, a domain/subdomain pointing at it, and SSH access (or I can give you copy-paste commands to run on the server).
   - **Option C — Behind your own reverse proxy (nginx / Caddy):** Run the Docker container or Node (≥ 20) locally on `127.0.0.1:8787` and proxy HTTPS + WebSockets to it.
2. **Access control (optional, recommended for public URLs):** Should we set a `RELAY_REGISTRATION_KEY` so only your desktops can register tunnels on your relay? (I can generate a strong random key for you.)
3. **Optional extras:** Do you also need **TURN** for the phone's live remote browser view (`coturn` in Docker or Cloudflare managed TURN)?

Also briefly note up front if relevant:
- End-to-end encryption stays on by default, so even your own relay only forwards ciphertext.
- Self-hosted relays cannot send APNs/FCM push notifications to the official App Store / Play Store Alma apps (Apple and Google only accept pushes from the app-signing team's key); everything else works identically.

## 2. Deployment Playbooks

### Option A: Cloudflare Workers (Free, No Server)

1. Check local prerequisites:
   ```bash
   node -v
   npx wrangler --version
   npx wrangler whoami
   ```
   If not signed in, run `npx wrangler login` (opens the browser to authorize Cloudflare) and wait for the user to finish sign-in.
2. Clone and install in a clean folder (confirm folder if needed, e.g. `~/alma-relay`):
   ```bash
   git clone https://github.com/yetone/alma-relay ~/alma-relay
   cd ~/alma-relay
   npm install
   ```
3. Optional — protect registration with a shared key:
   ```bash
   KEY=$(openssl rand -hex 24)
   printf '%s' "$KEY" | npx wrangler secret put RELAY_REGISTRATION_KEY
   ```
   Keep `$KEY` handy for Step 4 (`relayToken`).
4. Optional — custom domain: uncomment and configure `routes` in `wrangler.jsonc`.
5. Optional — Cloudflare managed TURN (for live browser view): create a TURN key in the Cloudflare dashboard (**Calls → TURN keys**), then set `TURN_PROVIDER=cloudflare`, `TURN_KEY_ID`, and `TURN_KEY_API_TOKEN` as Worker secrets/vars.
6. Deploy:
   ```bash
   npx wrangler deploy
   ```
   Capture the printed `https://alma-relay.<account>.workers.dev` (or custom domain) URL.

### Option B: Docker Compose + Automatic HTTPS (Any VPS)

Requires a VPS with Docker & Docker Compose, ports `80` and `443` open, and DNS `A`/`AAAA` for `<RELAY_DOMAIN>` pointing at the server.

If the user provides an SSH target (e.g. `ssh user@host`), run the steps over SSH after confirming; otherwise provide the exact commands for them to run:

```bash
git clone https://github.com/yetone/alma-relay ~/alma-relay
cd ~/alma-relay
cp .env.example .env
```

Edit `.env`:
- Set `RELAY_DOMAIN=relay.example.com` (required — Caddy automatically issues and renews the Let's Encrypt certificate).
- Recommended: set `RELAY_REGISTRATION_KEY=<random-hex>` (generate with `openssl rand -hex 24`).
- Optional TURN (for live browser view): set `TURN_SECRET=<random-hex>` and `TURN_URLS=stun:<domain>:3478,turn:<domain>:3478?transport=udp,turn:<domain>:3478?transport=tcp`, open UDP/TCP `3478` and UDP `49160-49200` in the firewall, and start with `--profile turn`.

Start the stack:
```bash
docker compose up -d
# or with TURN:
docker compose --profile turn up -d
```

### Option C: Behind an Existing Reverse Proxy (Docker or Node ≥ 20)

Run the relay bound to loopback:
```bash
# Docker:
docker run -d --name alma-relay --restart unless-stopped \
  -p 127.0.0.1:8787:8787 \
  -e RELAY_REGISTRATION_KEY="<optional-key>" \
  ghcr.io/yetone/alma-relay

# Or without Docker (Node >= 20):
RELAY_REGISTRATION_KEY="<optional-key>" npx github:yetone/alma-relay
```

Proxy your HTTPS domain to `127.0.0.1:8787` with WebSocket upgrade enabled and response buffering disabled:

- **nginx:**
  ```nginx
  location / {
      # Request paths carry the pairing's routing token: keep them out of the log.
      access_log off;
      proxy_pass http://127.0.0.1:8787;
      proxy_http_version 1.1;
      proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection "upgrade";
      proxy_set_header Host $host;
      proxy_buffering off;
      proxy_read_timeout 1h;
      client_max_body_size 128m;
  }
  ```
- **Caddy:**
  ```caddy
  relay.example.com {
      reverse_proxy 127.0.0.1:8787 {
          flush_interval -1
      }
  }
  ```

## 3. Verify the Deployed Relay

Always verify HTTPS reachability before switching Alma:

```bash
curl -fsS "https://<your-relay-host>/healthz"
```

Confirm HTTP 200 (and a recent version, ideally ≥ 1.5 so phones survive brief desktop network blips). If HTTPS fails on a fresh VPS, check DNS propagation, ports 80/443, and `docker compose logs caddy`.

## 4. Connect This Desktop Alma Automatically

Once `/healthz` returns 200, inspect current status and configure this desktop Alma via its local API (`ALMA_PORT` defaults to `23001`):

```bash
PORT="${ALMA_PORT:-23001}"
curl -sS "http://127.0.0.1:${PORT}/api/mobile-relay/status"
```

Switch Alma to the self-hosted relay (keep `e2eEncryption: true`).
- If you configured `RELAY_REGISTRATION_KEY`, pass it as `relayToken`.
- If you did **not** set a registration key, pass `"relayToken": ""` so any previous official-relay account token is cleared and not sent to your self-hosted server.

```bash
curl -fsS -X POST "http://127.0.0.1:${PORT}/api/mobile-relay/enable" \
  -H "Content-Type: application/json" \
  -d '{"serverUrl":"https://<your-relay-host>","relayToken":"<key-or-empty>","e2eEncryption":true}'
```

Wait 2 seconds, then verify the tunnel connected and run the connection probe:

```bash
sleep 2
curl -sS "http://127.0.0.1:${PORT}/api/mobile-relay/status"
curl -sS -X POST "http://127.0.0.1:${PORT}/api/mobile-relay/probe"
```

Confirm:
- `status.state` is `"connected"` and `status.serverUrl` matches the new relay URL.
- `probe.relay.ok` is `true` and `probe.tunnel.state` is `"connected"`.

## 5. Wrap Up for the User

Report:
1. The live relay URL (`https://...`), deployment method, and probe latency/version.
2. Remind the user to **re-pair their phone** by opening **Settings → Remote Access** and scanning the updated QR code (phones follow the relay URL embedded in the pairing code, so previously paired phones must scan again).
3. How to switch back anytime: **Settings → Remote Access → Advanced → Relay connection → Switch back to the Alma relay** (or `POST /api/mobile-relay/enable` with `https://relay.alma.now`).
4. Official reference repo: `https://github.com/yetone/alma-relay` (Chinese guide: `https://github.com/yetone/alma-relay/blob/main/README.zh-CN.md`).

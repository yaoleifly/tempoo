---
description: Run Alma without a desktop on a Linux server or in Docker, and use it from your phone, a browser or a terminal.
---

# Alma Server

Alma Server is Alma without the desktop window: the same backend, running on a Linux machine you control. Threads, skills, MCP servers, scheduled tasks and tools all run on the server, and you use it from the [phone apps](/guide/mobile), from a browser, or from a terminal. It is the way to keep Alma running in the cloud or on a home server.

## Install

Download `alma-server-<version>-linux-x64.tar.gz` (or `-arm64`) from the [latest release](https://github.com/yetone/alma-releases/releases/latest):

```bash
tar -xzf alma-server-<version>-linux-<arch>.tar.gz
sudo mv alma-server-<version>-linux-<arch> /opt/alma-server
sudo ln -sf /opt/alma-server/bin/alma-server /usr/local/bin/alma-server
alma-server --version
```

Node.js, the native modules, bun and uv are included; there is nothing else to install.

### With Homebrew

On Linux, x64 or arm64, with [Homebrew](https://brew.sh):

```bash
brew tap yetone/alma https://github.com/yetone/alma-releases
brew install yetone/alma/alma-server
brew services start alma-server
```

The last line runs it in the background and starts it again when you log in. On a server nobody stays logged in to, also run `sudo loginctl enable-linger "$USER"`. The server [updates itself](#updates), so `brew upgrade` is optional; after one, run `brew services restart alma-server`.

### With Docker

```bash
curl -fsSLO https://raw.githubusercontent.com/yetone/alma-releases/main/docker/compose.yaml
docker compose up -d
```

The image is `ghcr.io/yetone/alma-server` (amd64 and arm64). Everything it keeps lives in the `alma` volume. It uses the host's network, so a phone on the same Wi-Fi, Tailscale or other virtual network (EasyTier, ZeroTier, WireGuard) can reach it directly.

## Run

```bash
alma-server
```

Data lives in `~/.local/share/alma` (`--data-dir` or `ALMA_DATA_DIR` to change it). The server listens on `127.0.0.1:23001` only (`--port` or `ALMA_PORT`).

To keep it running, use a systemd service that runs as your own user:

```ini
[Unit]
Description=Alma server
After=network-online.target
Wants=network-online.target

[Service]
User=alma
ExecStart=/usr/local/bin/alma-server
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

Point `ExecStart` at the copy you installed (or a link to it), not at a path under `server/versions/` in the data directory: that is where the server keeps the updates it downloads, and it clears old ones. `status=203/EXEC` in the journal means systemd can't find or run the file `ExecStart` names, so check that path first.

If you run it as a **user service** (`systemctl --user`, `~/.config/systemd/user/alma-server.service`), enable lingering so logging out of SSH does not stop the service:

```bash
sudo loginctl enable-linger "$USER"
```

## Add providers: the web UI

Forward the port from your own computer and open it in a browser:

```bash
ssh -N -L 23001:127.0.0.1:23001 you@your-server
# then open http://127.0.0.1:23001
```

It is the full Alma interface: add providers and models in Settings, then chat.

Subscription providers (Codex, Cursor) sign in through a browser. On a server, **Connect** shows the sign-in link to open on your computer. Codex then redirects to `localhost:1455`, which fails to load: paste that page's address back into the dialog, or forward that port too (`-L 1455:127.0.0.1:1455`).

## Use it from your phone

1. Copy a relay token from [community.alma.now](https://community.alma.now/connect-desktop).
2. On the server: `alma-server pair --token <token>` (with Docker: `docker exec -it alma alma-server pair --token <token>`).
3. Scan the QR code it prints with the Alma app.

| Command | What it does |
|---------|--------------|
| `alma-server pair` | Print the pairing code again |
| `alma-server pair --new-code` | New code; every paired phone is signed out |
| `alma-server unpair` | Turn the relay off |
| `alma-server status` | Show what is connected |
| `alma-server chat` | Chat in the terminal |

## A browser on the server

Agents open and use web pages in Chrome or Chromium on the server itself, without a window. Install one of them. On Debian:

```bash
sudo apt install chromium
```

On Ubuntu, where `chromium` is a snap, use [Google Chrome's package](https://www.google.com/chrome/), or the browser of Playwright, which also comes for arm64:

```bash
npx playwright install --with-deps chromium
```

Ubuntu 23.10 and later don't let Playwright's browser set up its sandbox; it then needs `ALMA_BROWSER_NO_SANDBOX=1`, which weakens the protection against hostile pages. Chrome's package doesn't.

Nothing else to set up: it starts when an agent first needs it, and cookies and sign-ins stay in the server's data folder. While the Alma desktop app is connected to the server, agents use the app's browser instead.

| Variable | Effect |
|----------|--------|
| `ALMA_BROWSER_PATH` | the browser to run, when it isn't in a usual place |
| `ALMA_BROWSER_NO_SANDBOX=1` | run it without its own sandbox, for a system that doesn't allow one |
| `ALMA_SERVER_BROWSER=0` | no browser on this server |

The Docker image has no browser. To add one, build on top of it:

```dockerfile
FROM ghcr.io/yetone/alma-server
USER root
RUN apt-get update && apt-get install -y --no-install-recommends chromium fonts-noto-cjk
USER alma
```

## Updates

The server updates itself. Every 30 minutes it checks for a release, downloads and verifies it, and restarts into it once no reply is being written, no scheduled task is due and no herdr agent is working. If a new version fails to start, the previous one keeps running. The phone app's Settings shows the server's version and can install an update right away.

To update right away, run `alma-server update` on the server: it downloads the latest release, restarts into it and waits until it is up. `alma-server update --check` only says whether a newer version is out.

Set `ALMA_AUTO_UPDATE=download` to download only and install when you ask, or `ALMA_AUTO_UPDATE=0` to turn background checks off.

## Tool approval

`ALMA_TOOL_APPROVAL` decides what happens when a tool needs approval:

- `auto` (default): run it
- `ask`: ask the open web UI or the paired phone; refuse when neither is connected
- `deny`: refuse it

::: danger Security
Anyone who can reach the port controls the server, including running shell commands as its user. Keep it on `127.0.0.1` (the default) and use SSH forwarding or the relay. Don't put it behind a public reverse proxy without authentication.
:::

Web pages can't use the API: a request or WebSocket whose `Origin` or `Host` isn't the server's own address gets a 403. Programs such as `curl` and scripts aren't affected. If you do run it behind an authenticated reverse proxy, or have a page of your own that calls the API, list the address:

```sh
ALMA_ALLOWED_ORIGINS=https://alma.example.com alma-server
```

Separate several with commas. Every page listed can do anything the server can.

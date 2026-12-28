# Alma server

Alma without a desktop: run it on a Linux server and chat with it from the
Alma iOS app, from a browser on your own computer, or from a terminal.
Threads, skills, MCP servers, scheduled tasks and tools all run on the server.

## Install

```sh
tar -xzf alma-server-<version>-linux-<arch>.tar.gz
sudo mv alma-server-<version>-linux-<arch> /opt/alma-server
sudo ln -sf /opt/alma-server/bin/alma-server /usr/local/bin/alma-server
alma-server --version
```

Node.js, the native modules, bun and uv are included; nothing else to install.

Or with Homebrew on Linux:

```sh
brew tap yetone/alma https://github.com/yetone/alma-releases
brew install yetone/alma/alma-server
brew services start alma-server
```

## Run

```sh
alma-server            # foreground; Ctrl-C stops it
```

Data (threads, settings, provider keys) lives in `~/.local/share/alma`
(`--data-dir` or `ALMA_DATA_DIR` to change it). The server listens on
`127.0.0.1:23001` only (`--port` or `ALMA_PORT` to change it).

### As a systemd service

`/etc/systemd/system/alma.service`, run as your own user (not root):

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
Environment=ALMA_TOOL_APPROVAL=auto

[Install]
WantedBy=multi-user.target
```

If you use a user service (`systemctl --user`), also run
`sudo loginctl enable-linger "$USER"` so closing SSH does not stop the service.

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now alma
journalctl -u alma -f
```

### With Docker

```sh
curl -fsSLO https://raw.githubusercontent.com/yetone/alma-releases/main/docker/compose.yaml
docker compose up -d
docker exec -it alma alma-server pair --token <token>   # see "Chat from your phone"
```

The image is `ghcr.io/yetone/alma-server` (`latest` or a version, amd64 and
arm64). Everything it keeps is in the `alma` volume (`/home/alma`). It uses
the host's network, so the server stays on the host's `127.0.0.1` like a plain
install, and a phone on the same Wi-Fi or Tailscale tailnet connects to it
directly. Without Compose:

```sh
docker run -d --name alma --network host --restart unless-stopped \
  -v alma:/home/alma ghcr.io/yetone/alma-server
```

## Updating

The server updates itself. Every 30 minutes it looks for a new release,
downloads this machine's tarball, checks it against the release's size and
sha256, and unpacks it into `<data dir>/server/versions/<version>/`
(`~/.local/share/alma/server/versions/` by default). Once no reply is being
written, no scheduled task is due within two minutes and no herdr agent is
working, it restarts into the new version. `bin/alma-server` always starts
the newest copy it finds: its own or a downloaded one. If a new version
fails to start, it is marked bad and the previous one runs.

The phone app's Settings shows the server's version. You can check for an
update and install it from there.

Set `ALMA_AUTO_UPDATE` to change this:

- `download`: download only, and install it when you ask from the phone,
  or at the next start;
- `0`: no background checks at all. Checking from the phone still works.

Under systemd, add `Environment=ALMA_AUTO_UPDATE=0`. With Docker, pass
`-e ALMA_AUTO_UPDATE=0`.

With Docker, downloaded versions are kept in the `alma` volume, so they
survive a container restart. Pulling a newer image still works: whichever
is newer, the image or a download, is the one that runs.

## Set up providers: the web UI

From your own computer, forward the port over SSH and open it in a browser:

```sh
ssh -N -L 23001:127.0.0.1:23001 you@your-server
# then open http://127.0.0.1:23001
```

It is the full Alma interface: add providers and models in Settings, then chat.
Files the agent produces download to your computer when you open them.

Subscription providers (Codex, Cursor) sign in through a browser. On a server,
Connect opens a dialog with the sign-in link to open on your computer (the link
is also printed in the server log). Codex then sends your browser to
`localhost:1455`, which fails to load; paste that page's address into the
dialog to finish. Forwarding the port as well (`-L 1455:127.0.0.1:1455`) makes
that redirect complete on its own.

## Chat from your phone

The phone reaches the server through the Alma relay, end-to-end encrypted.

1. Open https://community.alma.now/connect-desktop, sign in and copy a relay token.
2. On the server: `alma-server pair --token <token>`
3. Scan the QR code it prints with the Alma iOS app.

`alma-server pair` prints the code again later; `alma-server pair --new-code`
revokes every paired phone; `alma-server unpair` turns the relay off;
`alma-server status` shows what is connected. The web UI's Settings → Remote
Access does the same.

## Chat in a terminal

```sh
alma-server chat
```

## Tool approval

`ALMA_TOOL_APPROVAL` decides what happens when a tool needs approval:

- `auto` (default): run it.
- `ask`: ask the open web UI or the paired phone; refuse when neither is connected.
- `deny`: refuse it.

## Security

Anyone who can reach the port controls the server, including running shell
commands as its user. Keep it on 127.0.0.1 (the default) and use SSH port
forwarding or the relay; do not put it behind a public reverse proxy without
authentication, and do not run it on a host shared with people you do not trust.

Web pages cannot use the API: a request or WebSocket whose `Origin` or `Host` is
not the server's own address gets a 403. Programs (`curl`, scripts) are not
affected. For an authenticated reverse proxy, or a page of your own that calls
the API, list the address in `ALMA_ALLOWED_ORIGINS`
(`https://alma.example.com`, several separated by commas).

## Not available on a server

Features that need a desktop: computer use, screen and window capture, the
activity recorder, the visible browser panel, speech input, local embedding
models, and desktop notifications.

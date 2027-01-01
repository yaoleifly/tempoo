---
description: 不用桌面，在 Linux 服务器或 Docker 里运行 Alma，并从手机、浏览器或终端使用它。
---

# Alma Server

Alma Server 就是去掉桌面窗口的 Alma：同一套后端，跑在你自己的 Linux 机器上。对话、技能、MCP 服务器、定时任务和工具都在服务器上运行，你可以用 [手机 App](/zh/guide/mobile)、浏览器或终端来使用它。想让 Alma 常驻云端或家里的服务器，就用它。

## 安装

从 [最新发布](https://github.com/yetone/alma-releases/releases/latest) 下载 `alma-server-<版本>-linux-x64.tar.gz`（或 `-arm64`）：

```bash
tar -xzf alma-server-<version>-linux-<arch>.tar.gz
sudo mv alma-server-<version>-linux-<arch> /opt/alma-server
sudo ln -sf /opt/alma-server/bin/alma-server /usr/local/bin/alma-server
alma-server --version
```

Node.js、原生模块、bun 和 uv 都已内置，不需要再装别的。

### 用 Homebrew

在装了 [Homebrew](https://brew.sh) 的 Linux（x64 或 arm64）上：

```bash
brew tap yetone/alma https://github.com/yetone/alma-releases
brew install yetone/alma/alma-server
brew services start alma-server
```

最后一行让它在后台运行，并在登录时自动启动。如果服务器上平时没有人登录，再运行 `sudo loginctl enable-linger "$USER"`。服务器会[自己更新](#更新)，`brew upgrade` 可用可不用；用了之后，再运行 `brew services restart alma-server`。

### 用 Docker

```bash
curl -fsSLO https://raw.githubusercontent.com/yetone/alma-releases/main/docker/compose.yaml
docker compose up -d
```

镜像是 `ghcr.io/yetone/alma-server`（amd64 和 arm64），所有数据都在 `alma` 卷里。容器使用主机网络，同一 Wi-Fi、Tailscale 或其他虚拟局域网（EasyTier、ZeroTier、WireGuard）里的手机可以直连。

## 运行

```bash
alma-server
```

数据在 `~/.local/share/alma`（用 `--data-dir` 或 `ALMA_DATA_DIR` 修改）。服务只监听 `127.0.0.1:23001`（用 `--port` 或 `ALMA_PORT` 修改）。

想让它常驻，用 systemd 以你自己的用户运行：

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

`ExecStart` 写你自己放好的那一份（或指向它的链接），不要写数据目录里 `server/versions/` 下的路径：那里放的是服务器自己下载的更新，会随更新清理。日志里的 `status=203/EXEC` 表示 systemd 找不到或执行不了 `ExecStart` 写的文件，先看这个路径还在不在。

如果配置为用户级服务（`systemctl --user`，`~/.config/systemd/user/alma-server.service`），请同时开启 linger，避免 SSH 断开后被 `systemd --user` 自动停止：

```bash
sudo loginctl enable-linger "$USER"
```

## 添加服务商：网页界面

在你自己的电脑上转发端口，然后用浏览器打开：

```bash
ssh -N -L 23001:127.0.0.1:23001 you@your-server
# 然后打开 http://127.0.0.1:23001
```

这就是完整的 Alma 界面：在设置里添加服务商和模型，然后开始聊天。

订阅类服务商（Codex、Cursor）要通过浏览器登录。在服务器上点 **连接** 会显示登录链接，在你的电脑上打开。Codex 登录后会跳到打不开的 `localhost:1455`，把那个页面的地址粘回对话框即可，或者把这个端口也转发过来（`-L 1455:127.0.0.1:1455`）。

## 用手机连接

1. 在 [community.alma.now](https://community.alma.now/connect-desktop) 复制一个中继 token。
2. 在服务器上运行 `alma-server pair --token <token>`（Docker：`docker exec -it alma alma-server pair --token <token>`）。
3. 用 Alma App 扫描打印出来的二维码。

| 命令 | 作用 |
|------|------|
| `alma-server pair` | 再次显示配对码 |
| `alma-server pair --new-code` | 生成新配对码，所有已配对手机失效 |
| `alma-server unpair` | 关闭中继 |
| `alma-server status` | 查看连接状态 |
| `alma-server chat` | 在终端里聊天 |

## 服务器上的浏览器

智能体用服务器自己的 Chrome 或 Chromium 打开和操作网页，不需要窗口。装一个就行。Debian：

```bash
sudo apt install chromium
```

Ubuntu 的 `chromium` 是 snap 包，请改用 [Google Chrome 的安装包](https://www.google.com/chrome/)，或者 Playwright 的浏览器（也有 arm64 版）：

```bash
npx playwright install --with-deps chromium
```

Ubuntu 23.10 及以后的版本不让 Playwright 的浏览器建立沙箱，要设置 `ALMA_BROWSER_NO_SANDBOX=1` 才能运行，这会削弱对恶意网页的防护。Chrome 的安装包没有这个问题。

不用再做别的设置：智能体第一次用到时它才启动，Cookie 和登录状态保存在服务器的数据目录里。Alma 桌面应用连着这台服务器时，智能体改用桌面应用里的浏览器。

| 变量 | 作用 |
|------|------|
| `ALMA_BROWSER_PATH` | 指定要运行的浏览器（不在常见位置时） |
| `ALMA_BROWSER_NO_SANDBOX=1` | 不用浏览器自己的沙箱（系统不允许时） |
| `ALMA_SERVER_BROWSER=0` | 这台服务器不用浏览器 |

Docker 镜像里没有浏览器。需要时在它上面再加一层：

```dockerfile
FROM ghcr.io/yetone/alma-server
USER root
RUN apt-get update && apt-get install -y --no-install-recommends chromium fonts-noto-cjk
USER alma
```

## 更新

服务器会自动更新：每 30 分钟检查一次新版本，下载并校验后，在没有回复正在生成、没有即将运行的定时任务、也没有 herdr 代理在工作时重启到新版本。新版本启动失败会自动回到上一个版本。手机 App 的设置里能看到服务器版本，也可以立即安装更新。

想马上更新，在服务器上运行 `alma-server update`：下载最新版本、重启到新版本，等它起来再返回。`alma-server update --check` 只查有没有新版本。

设置 `ALMA_AUTO_UPDATE=download` 只下载、等你确认再安装；设置 `ALMA_AUTO_UPDATE=0` 关闭后台检查。

## 工具审批

`ALMA_TOOL_APPROVAL` 决定工具需要审批时怎么处理：

- `auto`（默认）：直接运行
- `ask`：询问打开着的网页界面或已配对的手机；都不在线时拒绝
- `deny`：拒绝

::: danger 安全
能访问这个端口的人就能控制服务器，包括以它的用户身份执行 shell 命令。保持默认的 `127.0.0.1`，通过 SSH 转发或中继访问；不要在没有认证的情况下把它放到公网反向代理后面。
:::

网页不能调用这个 API：请求或 WebSocket 的 `Origin`、`Host` 不是服务器自己的地址时，返回 403。`curl`、脚本等程序不受影响。如果放在带认证的反向代理后面，或者你自己的网页要调用 API，把地址列出来：

```sh
ALMA_ALLOWED_ORIGINS=https://alma.example.com alma-server
```

多个地址用逗号分隔。列出的网页能做服务器能做的任何事。

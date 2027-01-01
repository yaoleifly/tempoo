# 774: The OpenCode the terminal ran was not the one Alma asked

2026-12-29 · X: @elespitter · herdr, OpenCode on Linux

## What happened

Kubuntu 24.04、AppImage 版 Alma。用户说在 herdr 里用不了 OpenCode：直接打开后，聊天里选不了模型；在终端里手动启动的 OpenCode，切到聊天就认不出来，只能在 TUI 里用。上一周还是好的。

用户那台机器我们看不到。下面几条是在 Ubuntu 24.04 上装 OpenCode 2.6.7、2.5.1 和 1.19.6 逐个复现出来的，每一条都会造成上面的某个现象。

## Cause

1. **同时装了两个 OpenCode，Alma 问错了那一个。** npm 的 `latest` 仍是 1.x，官方安装脚本装的是 2.x，并且只在 `~/.bashrc` 里把 `~/.opencode/bin` 放到 PATH 最前面。终端里跑的是 2.x，Alma 的服务用自己的 PATH，跑到了 1.x。1.x 打不开 2.x 的数据库，于是模型列表是空的，也不能切模型。
2. **TUI 里打开的是别的文件夹的会话。** `opencode -s`、`/open` 和会话列表都能打开它们，而 Alma 只在这个窗格所在文件夹的会话里找，所以认不出来。
3. **OpenCode 自己起不来服务时，只说"没有列出模型"。** OpenCode 2 的后台服务用固定端口，端口被占就会失败。它说了原因，Alma 没有转述。
4. 查的过程中又发现一个：探测命令时启动的交互式登录 shell 和服务在同一个进程组里。从终端在后台启动 Alma 时，这个 shell 会让整组进程停住（SIGTTIN），服务也跟着停。
5. AppImage 会设置 `ARGV0`、`APPDIR` 等变量，它们被带进了 Core 开的终端；没有 `XDG_RUNTIME_DIR` 时，Core 把 socket 放在 `/run/user/<uid>`，Alma 没去那里找。这两条没有造成本次的现象，一起修了。

## Fix

- 运行 `opencode` 时，登录 shell 的 PATH 放在最前面：终端里跑哪个，Alma 就问哪个。
- 按标题认会话时，先找本文件夹的，没有再找其他文件夹的；其他文件夹里有几个同名又分不出来时，宁可不认，也不认错。
- 模型列表为空时，带上 OpenCode 自己的第一句错误。
- 所有登录 shell 的探测都在自己的会话里跑，超时连同子进程一起结束。
- Core 的环境去掉 AppImage 的四个变量；socket 的候选路径加上 `/run/user/<uid>`。

Go 和 Node 两边一致。

## Checks

- 新测试：别的文件夹的会话（Go、Node 各一份）、两个 OpenCode 时用终端的那个、错误原话、AppImage 变量、socket 路径、探测命令有自己的进程组。
- Ubuntu 24.04 上用真的 OpenCode、真的 Core 和一次性的数据目录跑了八种情形：正常启动、带模型启动、手动启动、两个版本都装、只在 `.bashrc` 里有 PATH、端口被占、1.x、`-s` 打开别的文件夹的会话。最后一种还切了模型，发消息后模型没有变回去。

## Lesson

- 用户在终端里能跑的命令，Alma 要跑同一个。"找得到这个名字"不等于"是同一个程序"。
- 启动交互式 shell 必须给它自己的会话，否则它能让调用它的进程停住。
- 子程序失败时，把它自己说的话交给用户，不要换成一句笼统的话。

## Not covered

- 用户机器上到底是哪一条，要等用户更新后确认。
- TUI 的标题只有 `OpenCode`（首页或还没有标题的会话），而它又开在别的文件夹里时，没有可以用来辨认的东西，仍然不认。
- 端口被别的程序占用时 OpenCode 2 自己起不来，Alma 只能把原因显示出来。

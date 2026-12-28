---
title: herdr 图形客户端
description: Alma 是 macOS、Windows、Linux、iPhone 和 Android 上的 herdr 图形客户端。每个 Claude Code、Codex 和 pi Agent 都显示为干净的对话，等你回应的排在最前。
---

# herdr 图形客户端

[herdr](https://herdr.dev) 是编程 Agent 运行的地方：Claude Code、Codex、pi 等在它的面板里运行，按工作区和标签页组织，关掉终端也不会停。Alma 是它的图形客户端，支持 **macOS、Windows、Linux、iPhone 和 Android**。

Agent 照常在 herdr 里运行。Alma 连接你电脑上的 herdr 服务，把每个面板变成能读、能回复的界面。

## 开始使用

1. 安装并启动 herdr（[herdr.dev](https://herdr.dev)）。
2. [安装 Alma](/zh/guide/installation) 并打开。
3. 用顶部的切换按钮把侧边栏切到 Agent（Mac 上是 ⌘⇧A）。

不需要任何配置。Alma 按照 herdr 自己的方式查找它的 socket：

| 位置 | 何时使用 |
| --- | --- |
| `HERDR_SOCKET_PATH` 或 `HERDR_SOCKET` | 在 Alma 的环境或登录 Shell 中设置了它 |
| `<config>/herdr/sessions/<名称>/herdr.sock` | `HERDR_SESSION` 指定了会话 |
| `<config>/herdr/herdr.sock` | 默认会话 |

`<config>` 依次为 `XDG_CONFIG_HOME`（若已设置）、Windows 上的 `%APPDATA%`、其他情况下的 `~/.config`。Windows 上 herdr 监听命名管道，Alma 会连接它。

Alma 还会读取登录 Shell 的环境变量，所以即使 Alma 是从程序坞或开始菜单打开的，也能找到在终端里启动的 herdr。

## 每个 Agent 都是一段对话

在侧边栏选一个面板，Alma 会把 Agent 的会话显示为对话，而不是终端：

- 直接读取 **Claude Code**、**Codex**、**pi**、**omp**、**Antigravity**（agy）、**OpenCode** 和 **Grok Build** 的会话记录，工具调用、子 Agent 和文件改动按顺序排好。其他 Agent 显示为实时终端。
- 在输入框里输入即可回复。发送的内容会进入该面板里的 Agent，就像你在那里直接输入一样。
- 在输入框下方选择 Agent 的模型和推理强度，适用于 Claude Code、Codex、OpenCode 2 和其他支持切换的 Agent。
- 随时切到**屏幕**视图查看真实终端。

## 谁在等你

侧边栏按状态给 Agent 分组：

- **需要输入**：Agent 问了你问题，正在等待。
- **工作中**：Agent 正在进行一轮操作。
- **已完成**：Agent 做完了，未读的轮次会标出来。

Agent 需要你或完成时，Alma 会发送桌面通知。不想被打扰的工作区或标签页，可以在它的菜单里静音。

Agent 工作时，Alma 不让电脑因为闲置而睡眠，你走开后长任务不会中断。屏幕照常熄灭，笔记本合上盖子也照常睡眠。开关在 **设置 › 通用 › 智能体工作时保持电脑唤醒**。

## 额度还剩多少

侧边栏底部写着各个账户的剩余额度，不用再逐个打开去查。每家显示额度最紧的那个窗口；同一家有几个账户时，显示剩得最多的那个。点一下会列出所有账户，每个窗口还剩多少、什么时候重置都在里面，还可以把想一直看着的账户固定到侧边栏。

- **Claude Code**、**Codex** 和 **Antigravity** 不用设置，Alma 读的是它们在这台电脑上的用量记录。Agent 有一阵没运行时，旁边会写明数字截至什么时候。
- 用 **Magpie** 作为提供商时，它管理的账户也会列出来，包括只有余额的。

不需要的话，在 **设置 › 通用 › 显示哪些功能** 里关掉**剩余额度**。

## 同一个 Agent，几个账号

Claude Code 和 Codex 可以在这台电脑上同时用几个账号登录。在 **设置 › 通用 › 智能体账号** 里添加一个，起个名字；之后新建对话时，输入框下方会多出账号选择，手机上在输入框旁的**更多**菜单里。

- 第一次用新账号启动时，Agent 会在它自己的终端里让你登录。登录完成前，你写的消息留在输入框里，不会发出去。
- 每个账号有自己的文件夹，登录信息、设置和对话记录都在里面，互不影响。你自己建过的 `~/.claude-*`、`~/.codex-*` 文件夹会列在添加窗口里，可以直接选用。
- 对话一直留在开始时的账号上：重启、唤醒、从归档里重新打开，用的都是它。
- 移除账号只是从 Alma 里去掉，文件夹还在原处。

账号由 Agent 自己登录，不需要 API Key。目前需要 Herdr Core，用于本机的工作区。

## 工作区与标签页

herdr 有的，Alma 都有：

- **新标签页**：在当前工作区启动一个 Agent。
- **新工作区**：选择一个文件夹（会列出最近使用的）以及要在里面启动什么。
- 在菜单里重命名、排序、静音和关闭工作区与标签页。关闭标签页会退出其中的 Agent，会话仍保留在电脑上。
- 侧边栏可按 herdr 原顺序、按状态或按名称排序。
- 工作区菜单里的 **Worktree…** 让每个新对话都有自己的一份代码和自己的分支。如果文件夹本身不是仓库，而是并排放着几个仓库（比如 `api` 和 `web`），一个对话会给每个仓库各开一个 Worktree，用同一个新分支名，`AGENTS.md` 这类文件也会一起复制过去。

## Herdr Core 和 herdr TUI

Alma 用 Herdr Core 运行 Agent。如果你在 herdr TUI 里已经有对话，列表上方会提示可以把它们移过来。

- 全部移动之前，Alma 会先问你。对话会离开 herdr TUI，带着记录在 Herdr Core 里重新打开；在终端里运行 `hc` 就能接上它们。
- 想搬回去，在列表的**更多**菜单里选**全部移到 herdr TUI…**，电脑和手机上都有，herdr TUI 要开着。只搬一个的话，在电脑上右键那个对话。
- 正在工作的对话先留在原处，等它忙完，点**移动剩下的**就会跟过去。用了额外智能体账号的对话会留在 Herdr Core。
- **设置 › 通用 › 新工作区打开在** 决定新工作区开在哪边。

## 其他电脑

一个 Alma 可以操控多台电脑上的 Agent。在**添加电脑…**中，粘贴另一台电脑上 Alma 的 **设置 › 远程访问** 里的配对链接即可。能直连时 Alma 走局域网，否则通过端到端加密的 Alma 中继连接。

没装 Alma 的电脑也可以，只要能用 `ssh` 登录：在同一个对话框里输入 `user@host`（或 `~/.ssh/config` 里的名称）。如果那台电脑要密码，对话框会问你一次，用它把这台电脑的 SSH 密钥放过去；Alma 不保存密码。如果那台电脑还没有 Herdr Core，Alma 可以帮你装上。之后在**新建工作区**里就能选这台电脑、它上面的文件夹和已安装的 Agent；你自己的电脑休眠后，那边的 Agent 会继续运行。这需要 Alma 所在的电脑装有 Herdr Core，另一端支持 macOS 和 Linux。目前还不能在那边新建工作树或选择模型。

想按电脑来看，在桌面端列表的**更多**菜单里选**按工作区分组**：每台通过 SSH 连接的电脑各有一个标题，下面是它的工作区，点标题上的 **+** 就能在那台电脑上新建工作区。

## 在 iPhone 和 Android 上

iPhone 版（公测中，通过 [TestFlight](https://testflight.apple.com/join/rSzrhtBH) 安装）和 [Android 版](https://alma.now/zh/#download)与电脑上的 Alma 配对后，同样的 Agent 都会跟过来：

- 阅读并回复每个 Agent，也能启动新的。
- Agent 需要你时收到推送通知。需要你批准时，通知会写明要运行的命令和用途，并带有「允许」和「拒绝」。
- **远程屏幕**：在手机上查看并操控电脑的屏幕，macOS、Windows、Linux 都支持。Mac 需要为 Alma 开启屏幕录制和辅助功能权限；GNOME 和 KDE 的 Wayland 桌面会在电脑上询问一次是否共享屏幕，请同时打开「允许远程交互」。
- **模拟器**：查看并操作那台电脑上运行的 iOS 模拟器或 Android 模拟器。

## 常见问题

**“herdr 没有运行”**：在那台电脑上启动 herdr。如果它使用命名会话或自定义 socket，请确认登录 Shell 中设置了 `HERDR_SESSION` 或 `HERDR_SOCKET_PATH`，然后点击**重新连接**。

**“请更新那台电脑上的 Alma”**：那台电脑上的 Alma 比这台旧，去那边更新即可。

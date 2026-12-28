# 674 · 在 WSL 的工作区里新建标签页，开出来的是 PowerShell

- **日期**：2026-12-27
- **平台**：桌面端（Windows 电脑）和连着它的手机，服务端 server-go
- **反馈**：-。-（Discord）

## 现象

Windows 上，工作区在 WSL 里。在这个工作区新建标签页，打开的是 Windows 自己的 PowerShell，不是发行版里的 shell，
智能体和终端都起不来。手机上弹出：

```
cannot start "C:\\Program Files\\PowerShell\\7\\pwsh.exe": 目录名称无效。 (os error 267)
```

桌面上直接新建也一样。

## 根因

Herdr Core 把一个 WSL 发行版当成另一台机器，里面的文件夹按 Linux 的写法报上来：`/home/u/app`。Alma 则把它算作
这台电脑，列表里不标机器，客户端新建标签页时就把 `/home/u/app` 原样发回来。

服务端开 shell 前会看文件夹在不在 WSL 里，但只认 `\\wsl.localhost\<发行版>\…` 这一种写法。`/home/u/app` 不是，
于是走了本机的 shell，拿 Windows 的 PowerShell 去进一个 Windows 上不存在的目录，报 267。

同一个原因还影响另外三处：

- 新建工作区时，文件夹是 `/home/…`；
- 从 WSL 工作区「新建 worktree」：git 也用了 Windows 自带的那一份去找这个目录；
- 工作区最后一个标签页关掉、工作区还留着时：没有终端了，更看不出它原来在哪个发行版。

## 修复

在 Windows 上，收到以 `/` 开头的文件夹，先换成 `\\wsl.localhost\<发行版>\…` 再往下走。发行版这样定：

1. 工作区里正停在这个文件夹的那个终端，它在哪个发行版就用哪个；
2. 没有，就用第一个在 WSL 里的终端；
3. 一个终端都不剩，用关掉最后一个标签页时记下来的那个；
4. 新建工作区和 worktree 时，还找不到就用 Herdr Core 认识的第一个发行版。

别的电脑（SSH）上的工作区、Windows 的文件夹，以及 macOS 和 Linux 上，都和原来一样。

## 验证

- 新测试覆盖新建标签页（11 种情况：WSL 的文件夹、两个发行版、空文件夹、Windows 文件夹、别的机器等）、关光标签页后再开、
  新建工作区、从 WSL 工作区新建 worktree。标签页的测试在旧代码上按预期失败，改后通过；新建工作区和 worktree 的测试没有在
  旧代码上跑过。
- Linux 上跑了整个 `internal/herdr` 包：失败的项和 main 完全一样，没有新增。和 Node 逐条对照的测试在完整的源码树上通过。
- Windows 11 上跑了 WSL、标签页、工作区和 worktree 相关的测试，通过。
- `go build ./...` 在 macOS、Linux、Windows 三个目标上都通过。
- **没有做的**：这些测试用的是假的 Herdr Core 和假的 `wsl.exe` 调用，没有在装了真 WSL 和 Herdr Core 的 Windows 上从头点一遍。

## 教训

- 一个文件夹在两边有两种写法时，**认它的地方要两种都认**。给一处加上转换（以前只在显示时转）不够，凡是把路径收回来
  用的地方都要过同一个转换。
- 不带机器名的 Linux 路径，在 Windows 上一定是某个 WSL 发行版里的，不能当成本机路径去试。

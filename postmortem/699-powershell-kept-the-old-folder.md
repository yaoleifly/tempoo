# 699 · 在 PowerShell 里换了文件夹再开 Codex，聊天页一直是空的

- **日期**：2026-12-27
- **平台**：Windows 桌面版（手机连着这台电脑时也一样）；`codex -C 目录` 那一条三个系统都有
- **反馈**：suhan（Discord，2026-12-27），Codex 在终端里正常对话，切到聊天页却说「No Codex session in this folder has started since this pane opened.」；zSaber（Discord，2026-12-27）的 Android 上也是同一句。两位用的是什么系统还没有回话，所以不能说他们遇到的一定就是下面这个原因。

## 现象

终端里的 Codex 一直在干活，聊天页是空的，写着「这个文件夹里没有新开的 Codex 会话」。

## 根因

Codex 不告诉别人它在写哪个会话。Alma 是按「窗格所在的文件夹 + 开始时间」去 `~/.codex/sessions` 里认的，文件夹错了就一个也认不出来。

文件夹是向终端核心要的，它给的是前台进程的当前目录。Windows 上没有前台进程组，终端核心一律把终端里的 shell 当作前台进程；而 PowerShell 的 `cd` 只改它自己的位置，不改进程的当前目录。在 Windows 机器上试过：

| shell | `cd ..\proj` 之后屏幕上的提示符 | 终端核心报的文件夹 |
| --- | --- | --- |
| powershell.exe | `…\proj` | `…\home`（开窗格时的） |
| cmd.exe | `…\proj` | `…\proj` |

于是在 PowerShell 里先 `cd` 再敲 `codex`，会话记在新文件夹下，Alma 去旧文件夹找。

顺带查出两处同样会认不出来的：

- `codex -C 目录`（`--cd`）：会话记在那个目录下，窗格还在原来的目录。这一条和系统无关。
- 文件夹写法不同：Windows 上 `C:\Work\App`、`c:\work\app\`、`\\?\C:\Work\App` 是同一个，原来按字符串逐字比较。

## 修复

- `server-go/internal/herdr/procfolder*.go`：Windows 上，shell 底下认出了智能体的，窗格的文件夹改用智能体进程自己的当前目录（从它的 PEB 里读；读不到就保持原样）。Codex 启动时继承 shell 的位置，所以它自己的目录是对的。
- `server-go/internal/herdrtranscript/folder.go`：`CodexFolder` 认 `-C`、`--cd`、`--cd=`；`sameFolder` 比较文件夹时，Windows 写法的路径不分大小写、斜杠方向、结尾斜杠和 `\\?\` 前缀。按路径本身的样子判断，不按本机系统，因为窗格可能在另一台机器上。
- 没有智能体的 PowerShell 窗格，显示的还是开窗格时的文件夹，这次没动。
- Node 那份（`electron/herdr/core-source.ts`）没有改，它没有读别的进程目录的办法，发布的服务端用的是 Go。

## 验证

- `TestCodexIsFoundInItsOwnFolder`：整条路走一遍，终端报旧文件夹，进程在新文件夹，会话以 `\\?\` 开头的写法记着。去掉修复就失败，加上就认得出来。Linux 和 Windows 都跑过。
- `TestProcessFolder`：在 Windows 真机上起一个进程，读出它的目录；读不了的系统进程返回空。
- `TestSameFolder`、`TestCodexFolder`：两个系统都通过。
- `internal/herdr`、`internal/herdrtranscript` 其余失败的测试在主线上同样失败。
- 没有试过：Windows 上装好的 Alma 里用真的 Codex 走一遍；suhan 和 zSaber 自己的环境。

## 教训

- 「终端现在在哪个文件夹」和「终端里那个程序在哪个文件夹」是两个问题。要找程序写的东西，就问程序自己。
- 路径在两边由不同的程序写出来，就不能逐字比较。

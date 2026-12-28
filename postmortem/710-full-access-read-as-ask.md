# 710 · 明明是完全授权，界面却写着「每次确认」

- **日期**：2026-12-27
- **平台**：服务端（桌面端和手机都看它给的结果）
- **反馈**：尉迟恭（Discord，2026-12-27，macOS，agy 和 Codex）；alma-releases#1114（Windows 11，Codex）

## 现象

- 把正在跑的会话切到「完全授权」，再重启 Alma，底部变回「每次确认」。进程其实还带着 `--dangerously-skip-permissions`。
- 完全授权的会话休眠后唤醒，马上变回「每次确认」。
- Windows 上把 Codex 切到「完全授权」，Codex 带着新参数起来了，底部还是「每次确认」。

写成「每次确认」最危险：用户以为删文件前会问一句，其实不会。

## 根因

三条路，毛病一样：不知道的时候，当成了「每次确认」。

1. **旧版 herdr 的会话**：切换后的权限只记在内存里（`permHints`）。Alma 一重启就没了，也没有别的地方可读，于是落到默认值。herdr-core 的会话会读命令行，旧版的没有读。
2. **唤醒**：权限存在休眠记录里。会话起来后记录被删掉，没有人把它交出来。
3. **Windows**：hc 报的前台程序永远是 shell，agent 要到进程列表里找。
   - 列表里还没有 agent 时，代码拿 shell 自己的命令行去判断。`pwsh.exe -NoLogo` 里当然没有授权参数，结果就是「每次确认」。
   - 列表是切换之前读的，里面还是旧的 Codex，旧命令行盖过了刚切换的结果。

## 修复

- `permission_argv.go`：旧版 herdr 的会话，用 `pane.process_info` 读 agent 自己的命令行。后台读，一分钟内不重复读；换了会话或换了 agent 就重读；前台是别的工具或读不到时，保留上次的结果。
- 唤醒时，先把带着起来的权限交给界面（`SleepCalls.Woken`），再删休眠记录。
- shell 的命令行不再当作 agent 的（`ownArgv`）。
- 记下进程列表是什么时候要的。比切换还早的列表不算数，重新要一份，这段时间显示刚切换的权限。

## 验证

- `TestOldHerdrPanePermissionAfterRestart`、`TestWakeKeepsPermissionMode`、`TestWindowsPermissionAfterSwitch`。后两个在关掉对应修复后失败。
- `internal/herdr` 全部测试在 Linux 上跑过，失败的只有 main 上原本就红的几项；权限相关的测试在 Windows 上也跑过。

没有验证的：

- 没有在真的旧版 herdr 上重启 Alma 看过，也没有在 Windows 上用真的 Codex 切换过。#1114 的原因是从代码里读出来的。
- 刚启动的头一两秒，命令行还没读到，仍会先显示默认值。

## 教训

- 「不知道」和「每次确认」是两回事。关系到安全的状态，不能拿默认值顶替。
- 异步读来的数据要记下是什么时候读的，才知道它和刚才那次操作谁先谁后。

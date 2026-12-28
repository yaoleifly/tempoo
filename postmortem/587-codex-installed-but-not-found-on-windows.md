# 587：Windows 上 Codex 装好了，Alma 却说终端里找不到

- 日期：2026-12-26
- 平台：桌面端（Windows），0.4.3076
- 反馈：alma-releases #1086（Hubery0228）

## 现象

在 Alma 里点「安装 Codex」，安装脚本跑完，最后却报 “Codex was installed, but a terminal on this computer can't find it yet”。重启 Alma 后才正常。

## 根因

Codex 的 Windows 安装脚本把程序放进 `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin`，再把这个目录写进**注册表里的用户 PATH**。注册表的改动只影响之后从资源管理器启动的程序；已经在运行的 Alma 一直用启动时拿到的那份 PATH。

Alma 装完后用自己的 PATH 查找，再加上几个固定目录（`~/.local/bin` 等，Claude Code 正好装在那里，所以没事），里面没有 Codex 的目录。macOS、Linux 上还会问一次登录 shell，Windows 上没有这一步。

Herdr Core 早就处理了同样的问题（每开一个终端都重新向 Windows 要一份环境变量），所以 Herdr 的终端其实能找到 Codex，只有 Alma 自己不知道。

## 修复

新增 `server-go/internal/winpath`：

- `Now()` 用 `CreateEnvironmentBlock` 取现在的 PATH（系统 + 用户，由 Windows 自己读注册表并展开），其他系统返回空。
- `Widen(cur, now)` 把新增的目录接在原 PATH **后面**，已有的顺序不变，大小写、末尾斜杠不同视为同一个目录。

用它的地方：查找已安装的编程智能体、启动 ACP 智能体、更新智能体时的环境、读取模型列表、Alma 自带终端。安装完马上就能找到，不用重启 Alma。

在真的 Windows 上还没跑过（测试机连不上）；合并规则、查找流程有单元测试，Windows 版通过编译和 vet。

## 教训

- Windows 上「装完」和「正在运行的程序看得见」是两件事。检查安装结果时，要用新的 PATH，不能用自己启动时的 PATH。
- 一个已经在某处解决过的问题（Core 的终端），要顺手看看同一条路上的其他地方。

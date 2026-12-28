# Postmortem: WSL 工作区代理模型与路径处理修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-596 |
| **严重级别** | P1 - 高（核心功能不可用 / WSL 工作流受阻） |
| **影响范围** | 所有使用 WSL 工作区的用户；在 Windows 上添加 WSL 共享路径的用户；在 WSL 工作区中启动 Agent 并需要选择模型的桌面端、iOS、Android 用户 |
| **发生时间** | 2026-12-26 |
| **持续时间** | 修复提交时间跨度约 1 秒；实际功能缺陷在修复版本发布前持续存在 |
| **修复 Commits** | 2 个 |

## 事故描述

当用户使用 WSL 工作区时，Alma 在 Windows 主机侧请求 Agent 的模型列表，而没有在 WSL 发行版内部执行模型探测命令。由于 Agent 本体通常只安装在发行版内，例如 `omp`、`agy`、`claude` 等命令在 Windows 主机上可能不存在、超时、返回空列表或因版本不匹配而失败。结果是用户打开模型选择面板时只能看到空的模型列表，无法选择模型，也无法判断具体失败原因。

在同一个修复批次中，还修复了 WSL 工作区路径处理问题：Windows 在读取 `\wsl.localhost\Ubuntu\...` 这样的路径时，如果缺少一个前导反斜杠，会将其误判为当前驱动器下的本地路径 `C:\wsl.localhost\...`，导致添加 WSL 工作区失败。

该事故同时影响 WSL 工作区的创建、模型列表获取与模型选择面板的用户体验，尤其在发行版冷启动或命令执行较慢时更加明显。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 15:45:41 | 修复 WSL 文件夹丢失前导反斜杠导致无法作为工作区打开的问题 | `3b3a1d6a6` |
| 2026-12-26 15:45:42 | 修复 WSL 工作区中 Agent 模型列表在 Windows 侧读取的问题，并让空列表显示原因 | `c1492937c` |

## 根因分析

### 问题 1：Agent 模型列表在 Windows 侧查询，而非 WSL 发行版内部

**文件**: `server-go/internal/herdr/agent_models.go`, `server-go/internal/herdr/agent_models_wsl.go`, `server-go/internal/herdr/claude_listed.go`, `server-go/internal/herdr/opencode_model.go`

**问题**：当工作区位于 WSL 发行版中时，模型列表探测命令仍然在 Windows 主机上执行。WSL 工作区和 Agent 实际运行环境在发行版内，但模型查询没有根据工作区类型路由到正确的执行环境。命令可能不存在、超时、返回空列表或因版本不匹配失败。

```go
// 问题代码模式：所有 agent 模型列表请求都假设在本地主机执行
// 未区分 Windows 主机与 WSL 发行版，导致命令在错误环境运行
```

**修复**：在 `server-go/internal/herdr/agent_models_wsl.go` 中新增 WSL 内的模型读取逻辑，通过发行版自己的登录 shell 执行模型列出命令，而不是在 Windows 主机上直接执行。客户端同时增加轮询，以应对发行版冷启动时首次请求可能较慢的情况。

### 问题 2：客户端对 `loading` 状态的模型列表只请求一次，WSL 冷启动时不够

**文件**: `desktop-native/internal/app/hdc_picker.go`, `desktop-native/internal/app/hds_launch.go`

**问题**：原实现只在 `opts.Loading == true` 时再请求一次完整模型列表。但 WSL 发行版首次启动可能超过单次 30 秒超时，导致模型列表一直停留在加载状态或最终为空。

```go
// 问题代码
if ok && opts.Loading {
    ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
    fullOpts, ok2 := b.AgentLaunchOf(ctx2, agent, cwd)
    cancel2()
    if ok2 {
        a.update(func() {
            a.hdsLaunchPut(hostID, agent, cwd, fullOpts)
            if k.askFor == key {
                k.opts = fullOpts
            }
        })
    }
}
```

**修复**：引入 `hdsLaunchAsks`，最多轮询 3 次，每次最多等待 30 秒，直到拿到非 `loading` 的模型列表。

```go
// 修复代码
const hdsLaunchAsks = 3

for n := 0; ok && opts.Loading && n < hdsLaunchAsks; n++ {
    ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
    full, ok2 := b.AgentLaunchOf(ctx2, agent, cwd)
    cancel2()
    if ok2 {
        a.update(func() {
            a.hdsLaunchPut(hostID, agent, cwd, full)
            if k.askFor == key {
                k.opts = full
            }
        })
    }
    opts, ok = full, ok2
}
```

### 问题 3：空模型列表没有展示具体原因，用户无法定位问题

**文件**: `android-native/app/src/main/java/me/yetone/alma/agents/AgentLaunch.kt`, `AgentLaunchPicker.kt`, `desktop-native/internal/app/hds_launch.go`, `hds_picker.go`, `lg_barracks.go`

**问题**：当模型列表为空时，Android、iOS 和桌面端只显示“No results”或“No models found”等通用文案，用户无法知道是 Agent 未安装、超时、没有模型还是命令执行失败。

```kotlin
// 问题代码：空列表只显示通用文案
if (sections.isEmpty() && typedID == null) {
    item("empty") {
        T("No results", IosFont.subheadline, Theme.Text.secondary, Modifier.fillMaxWidth().padding(24.dp), align = TextAlign.Center)
    }
}
```

**修复**：新增 `AgentLaunchProblem` 数据类，解码服务端返回的 `problem` 信息，并映射为本地化原因文案。

```kotlin
// 修复代码
data class AgentLaunchProblem(val code: String, val command: String, val detail: String = "") {
    val text: String
        get() = when (code) {
            "missing" -> L10n.tr("“${command.substringBefore(' ')}” isn't installed there")
            "timeout" -> L10n.tr("“$command” took too long")
            "empty" -> L10n.tr("“$command” listed no models")
            else -> L10n.tr("“$command” failed") + if (detail.isEmpty()) "" else ": $detail"
        }
    ...
}
```

在模型选择面板中，优先展示问题原因；没有问题时才回退到通用空状态。

```kotlin
val why = catalog.problem
if (why != null) {
    item("problem") {
        T(why.text, IosFont.footnote, Theme.Text.secondary, Modifier.fillMaxWidth().padding(horizontal = 22.dp, vertical = 12.dp))
    }
} else if (sections.isEmpty() && typedID == null) {
    item("empty") {
        T("No results", IosFont.subheadline, Theme.Text.secondary, Modifier.fillMaxWidth().padding(24.dp), align = TextAlign.Center)
    }
}
```

桌面端同样新增 `hdsLaunchProblem`，将 `AgentLaunch.Problem` 映射为本地化文案，并在 `hds_picker` 和 `lg_barracks` 的 Legion 模型行中展示。

### 问题 4：WSL 共享路径丢失前导反斜杠后，被 Windows 误判为本地路径

**文件**: `server-go/internal/workspaces/workspaces.go`, `server-go/internal/workspaces/wsl_path.go`

**问题**：Windows 会把 `\wsl.localhost\Ubuntu\...` 读取为 `C:\wsl.localhost\Ubuntu\...`。当 WSL 路径因为 JSON 转义或脚本处理丢失一个前导反斜杠时，服务端没有将其恢复为 UNC 形式 `\\wsl.localhost\...`，导致添加工作区失败。

```go
// 问题代码：workspaces.go 中创建 workpace 前没有归一化 WSL 共享路径
// p = ... 直接使用传入路径
```

**修复**：新增 `wholeWslShare`，当路径以单个 `/` 或 `\` 后接 `wsl.localhost` 或 `wsl$` 开头时，恢复缺失的反斜杠，并将正斜杠统一替换为反斜杠。

```go
// 修复代码：workspaces.go
if runtime.GOOS == "windows" && hostID == "" {
    p = wholeWslShare(p)
}
```

```go
// 修复代码：wsl_path.go
var (
    ...
    wslCutRe = lazyre.New(`(?i)^[\\/](wsl\.localhost|wsl\$)[\\/]`)
)

func wholeWslShare(p string) string {
    if !wslCutRe.MatchString(p) {
        return p
    }
    return `\\` + strings.ReplaceAll(p[1:], "/", `\`)
}
```

测试覆盖了以下典型输入：

```go
`\wsl.localhost\Ubuntu\home\u\app`  => `\\wsl.localhost\Ubuntu\home\u\app`
`/wsl.localhost/Ubuntu/home/u/app`  => `\\wsl.localhost\Ubuntu\home\u\app`
`\WSL$\Ubuntu\home`                 => `\\WSL$\Ubuntu\home`
`\\wsl.localhost\Ubuntu\home\u\app` => 保持不变
`//wsl.localhost/Ubuntu/home`       => 保持不变
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `3b3a1d6a6` | fix(server): a WSL folder that lost a leading backslash still opens as a workspace。新增 `wholeWslShare`，在 Windows 上创建工作区前恢复 WSL 共享路径的前导反斜杠。 |
| `c1492937c` | fix(server): an agent's models are read inside WSL for a WSL workspace, and an empty list says why。WSL 工作区的 Agent 模型列表改在发行版内读取；客户端对加载中的列表进行最多 3 次轮询；空列表显示具体失败原因；补齐 Android、iOS、桌面端及多语言资源。 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **功能不可用** | 高 | WSL 工作区添加失败，路径缺少前导反斜杠时被识别为 `C:\wsl.localhost\...` |
| **模型选择失败** | 高 | WSL 工作区中 Agent 模型列表为空，用户无法选择或启动模型 |
| **诊断信息不足** | 中 | 空列表仅显示“No models found”，用户无法判断是未安装、超时、空列表还是命令失败 |
| **冷启动体验差** | 中 | 发行版首次启动时，模型列表可能因单次 30 秒超时而加载失败 |
| **多端不一致** | 低 | Android、iOS、桌面端对空模型列表的处理和提示不统一 |

## 经验教训

### 1. 跨执行环境的命令必须在目标环境内执行

当工作区位于 WSL、容器或远程主机时，所有与 Agent 相关的探测命令都必须路由到该工作区所在的执行环境。不能默认使用本地主机环境。

**行动项**: 审查所有 Agent 相关命令，确保根据工作区类型选择正确的执行上下文；抽象统一的执行上下文路由层。

### 2. 空状态必须有原因，而不是只显示通用文案

空模型列表可能由多种原因导致：命令未安装、执行超时、返回空列表、执行失败。客户端必须解析并展示详细原因，帮助用户定位问题。

**行动项**: 制定空状态错误码规范，覆盖缺失、超时、空列表、失败等场景，并补齐所有客户端。

### 3. 平台路径归一化必须显式、有测试支撑

Windows 的 UNC 路径、WSL 路径、驱动器路径在 JSON、脚本、UI 中可能发生转义丢失或格式变化。路径处理必须有明确的归一化函数和测试覆盖，不能信任输入端。

**行动项**: 为路径处理库增加跨平台归一化测试，覆盖 `\wsl.localhost`、`\\wsl.localhost`、`//wsl.localhost`、普通 UNC 路径和本地驱动器路径。

### 4. 单次异步请求假设不可靠，慢路径需要有限重试

模型列表加载最初假设一次额外请求足以完成。但 WSL 发行版冷启动可能超过 30 秒，单次超时会导致功能失败。有限重试或轮询是慢路径的必需设计。

**行动项**: 对进入 WSL、容器等可能冷启动的路径，增加可配置的重试/轮询策略。

## 预防措施

### 短期

- [ ] 添加 WSL 工作区创建的集成测试，覆盖单反斜杠和双反斜杠路径形式
- [ ] 添加 Agent 模型列表空状态页面的截图测试和单元测试
- [ ] 审查所有 Agent 命令是否按照工作区执行环境路由
- [ ] 为桌面端、Android、iOS 补齐空列表原因文案的本地化资源

### 长期

- [ ] 抽象统一的执行环境上下文，将 WSL、本地 Windows、远程主机均纳入同一路由模型
- [ ] 建立跨平台路径归一化测试矩阵，覆盖 WSL、UNC、驱动器、POSIX 路径
- [ ] 建立慢路径重试策略规范，统一处理冷启动、网络抖动和超时
- [ ] 为 WSL 工作区搭建 CI 集成测试环境，覆盖不同发行版冷启动场景

## 相关文档

- `server-go/internal/herdr/agent_models_wsl.go` - WSL 内部 Agent 模型列表读取
- `server-go/internal/herdr/agent_models.go` - Agent 模型列表主逻辑
- `server-go/internal/herdr/agent_current.go` - 当前 Agent 上下文处理
- `server-go/internal/herdr/claude_listed.go` - Claude 模型列表处理
- `server-go/internal/herdr/opencode_model.go` - OpenCode 模型处理
- `server-go/internal/workspaces/workspaces.go` - 工作区创建入口，调用 `wholeWslShare`
- `server-go/internal/workspaces/wsl_path.go` - WSL 路径归一化逻辑
- `server-go/internal/workspaces/wsl_path_test.go` - WSL 路径归一化测试
- `desktop-native/internal/app/hdc_picker.go` - 桌面端模型列表轮询
- `desktop-native/internal/app/hds_picker.go` - 桌面端模型选择面板空状态原因展示
- `desktop-native/internal/app/hds_launch.go` - 桌面端启动选项加载与问题文案映射
- `desktop-native/internal/app/lg_barracks.go` - Legion 模型行问题提示
- `android-native/app/src/main/java/me/yetone/alma/agents/AgentLaunch.kt` - Android 模型列表 Problem 数据类与解码
- `android-native/app/src/main/java/me/yetone/alma/agents/AgentLaunchPicker.kt` - Android 模型选择面板空状态原因展示
- `ios-native/Alma/Agents/AgentLaunch.swift` - iOS 模型列表 Problem 数据类
- `ios-native/Alma/Agents/AgentPickerMenu.swift` - iOS 模型选择面板空状态原因展示
- `shared/locales/*.json`, `desktop-native/internal/i18n/locales/*.json`, 各端 `l10n` 资源 - 多语言原因文案
- `postmortem/594-model-list-empty-without-a-word.md` - 相关历史问题记录
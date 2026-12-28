# Postmortem: 编码代理消息路由问题

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-638 |
| **严重级别** | P1 - 高 (消息丢失/对话分叉/错误路由) |
| **影响范围** | 所有通过 Alma 使用编码代理 Codex/herdr core 的用户；桌面端在 agent 工作期间按 Enter 的用户；iOS/Android 上遇到 `open_elsewhere` 错误码的用户 |
| **发生时间** | 2026-12-27 01:13:51 ~ 2026-12-27 02:02:20 (+0800) |
| **持续时间** | 约 49 分钟 |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含两个独立但同属“编码代理消息路由”的缺陷：

1. **Codex 只读终端被当作普通输入框写入**  
   当同一个对话同时被另一个应用（如 ChatGPT 桌面端）打开时，Codex 会进入只读提示屏：  
   `This conversation is open in another app … r to retry / Close it there and press R to continue here.`  
   该屏幕没有普通输入框，按键 `r`、`f`、`q` 分别代表重试、分叉对话、退出 Codex。此前 Alma 在没有检测终端状态的情况下直接粘贴消息。用户消息中只要包含 `f` 或 `q`，Codex 就可能分叉对话或直接退出。由于服务端没有返回错误，Alma 客户端仍会误报“已发送”。

2. **桌面端 Enter 在编码代理工作中错误打断并丢失消息**  
   桌面端此前把普通 Alma 聊天中的 Follow-up/Steer 设置同时用于编码代理聊天。当用户开启 Steer 后，在 agent 工作时按 Enter 会先发送 Esc 停止当前 turn，再固定等待 300 ms 后发送新消息。但 agent 停止时间可能超过 300 ms，新消息会被注入一个尚未结束的 turn，导致 turn 和消息一并丢失。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 01:13:51 | 修复桌面端 Enter 在编码代理工作中错误打断，并改为等待 stop 真正结束后再发送 | `bc4eeea47` |
| 2026-12-27 02:02:20 | 修复 Codex 对话在其他应用打开时，消息被键入只读命令屏导致分叉/退出 | `c767be5d8` |

## 根因分析

### 问题 1: 服务端在 Codex 只读命令屏上直接发送消息，且错误被吞掉

**文件**: `server-go/internal/herdr/callroute.go`、`server-go/internal/herdr/heldelsewhere.go`

**问题**：  
`closeGoalPrompt` 原本只负责关闭旧 herdr 的 `Resume paused goal?` 弹窗，返回值为 `void`，不返回任何错误。`agent.prompt` 发送前调用它后，直接继续发送消息，完全不知道 Codex 终端是否处于 `open_elsewhere` 只读状态。该状态下终端没有输入框，文本会被解释为命令。

```go
// 问题代码 — server-go/internal/herdr/callroute.go
        if text, ok := p.Val("text").(string); ok {
            p.Set("text", PlainPrompt(text))
        }
        r.closeGoalPrompt(p, timeout)
    }
    out, err := r.Old(method, p, timeout)
```

```go
func (r *CallRouter) closeGoalPrompt(p *jsonx.Object, timeout time.Duration) {
    target, _ := strAt(p, "target")
    codex := strings.HasPrefix(target, "codex-")
    if !codex {
        return
    }
    res, err := r.Old("agent.read", obj("target", target, "source", "visible", "format", "text"), timeout)
    if err != nil {
        return
    }
    // ...
}
```

**修复**：  
`closeGoalPrompt` 改为返回 `error`，并在发送 `agent.prompt` 前检查错误。新增 `heldelsewhere.go` 检测 Codex 底部只读提示；若发现对话被其他应用占用，先按 `r` 并等待输入框出现，再发送消息。如果只读提示仍然存在，则返回 `open_elsewhere` 错误码，消息不会进入终端。

```go
// 修复代码 — server-go/internal/herdr/callroute.go
        if err := r.closeGoalPrompt(p, timeout); err != nil {
            return nil, err
        }
    }
    out, err := r.Old(method, p, timeout)
```

```go
func (r *CallRouter) closeGoalPrompt(p *jsonx.Object, timeout time.Duration) error {
    // ...
    if !codex {
        return nil
    }
    // heldelsewhere.go 中新增检测：只读提示存在则按 r，
    // 等待输入框返回；仍失败则返回 open_elsewhere。
    // ...
}
```

---

### 问题 2: 客户端未映射 `open_elsewhere` 错误码，服务端英文文案直接暴露给用户

**文件**:  
`desktop-native/internal/herdr/chat_backend.go`、`android-native/app/src/main/java/me/yetone/alma/agents/AgentsModel.kt`、`ios-native/Alma/Agents/AgentsModel.swift`

**问题**：  
`ChatAgentError.Error()` 原先直接返回服务端的 `Msg`。服务端新增的 `open_elsewhere` 文案是英文，如果客户端不处理，中文、日文、俄文用户会看到未本地化的英文错误信息。

```go
// 问题代码 — desktop-native/internal/herdr/chat_backend.go
type ChatAgentError struct{ Msg, Code string }

func (e *ChatAgentError) Error() string { return e.Msg }
```

```kotlin
// 问题代码 — android-native/.../AgentsModel.kt
class AgentError(override val message: String, val code: String? = null) : Exception(message) {
```

```swift
// 问题代码 — ios-native/.../AgentsModel.swift
var errorDescription: String? { message }
```

**修复**：  
桌面端、Android、iOS 均根据错误码 `open_elsewhere` 映射本地化文案。其他错误码继续返回服务端原始消息。

```go
// 修复代码 — desktop-native/internal/herdr/chat_backend.go
func (e *ChatAgentError) Error() string {
    if e.Code == "open_elsewhere" { // the server's words are English (X: @elespitter)
        return i18n.T("herdr.composer.openElsewhere", "This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.")
    }
    return e.Msg
}
```

```kotlin
// 修复代码 — android-native/.../AgentsModel.kt
class AgentError(message: String, val code: String? = null) : Exception(message) {
    override val message: String =
        if (code == "open_elsewhere") L10n.tr("This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.") else message
```

```swift
// 修复代码 — ios-native/.../AgentsModel.swift
var errorDescription: String? {
    // The server's words are English (X: @elespitter).
    code == "open_elsewhere" ? String(localized: "This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.") : message
}
```

---

### 问题 3: 桌面端复用 Follow-up 设置语义，固定 300 ms 等待导致消息进入未结束的 turn

**文件**:  
`desktop-native/internal/app/hdc_composer.go`、`desktop-native/internal/app/settings_chat.go`、`desktop-native/internal/app/followup_behavior_test.go`

**问题**：  
编码代理聊天中的 Enter 行为错误地复用了普通 Alma 聊天的 `chat.followUpBehavior` 设置。普通聊天的 Steer 表示“用这条消息继续当前回复”；而编码代理聊天的 Enter 却因此被解释为“先 Esc 停止当前 turn，再发送”。原实现固定等待 300 ms，如果 agent 停止时间超过该值，`agent.prompt` 会被发送到一个尚未结束的 turn，导致 turn 和新消息一起丢失。

```go
// 问题代码 — desktop-native/internal/app/hdc_composer.go
func (a *App) hdcInterrupts(cmdEnter, working bool) bool {
    return working && cmdEnter != a.followUpSteerDefault()
}
```

```go
if interrupt {
    // The Stop button's Esc, and a moment for the turn to end.
    _ = b.SendKeys(ctx, pane, "esc")
    if !hdcSleep(ctx, 300*time.Millisecond) {
        err := ctx.Err()
```

**修复**：  
新增独立的 `chat.agentFollowUpBehavior` 设置，默认值为 `agent`：Enter 仅将消息交给 agent，不打断当前 turn；`stop` 才表示 Enter 先停止再发送。`StopForSend` 不再使用固定 300 ms，而是等待 agent 状态变为 idle 且 Codex 提示符重新出现后，再发送新消息。

```go
// 修复代码 — desktop-native/internal/app/hdc_composer.go
func (a *App) hdcInterrupts(cmdEnter, working bool) bool {
    return working && cmdEnter != a.hdcStopDefault()
}

// hdcStopDefault is whether Enter stops a working agent before it sends.
func (a *App) hdcStopDefault() bool {
    v, _ := a.settingAt("chat.agentFollowUpBehavior").(string)
    return v == "stop"
}
```

```go
if interrupt {
    // The Stop button's Esc, and the message once the turn has ended.
    if err := b.StopForSend(ctx, pane); err != nil {
```

```go
// 设置默认值
+        "chat.agentFollowUpBehavior":          "agent",
```

```go
// 设置页新增高级选项
+    // Enter in a coding agent's chat while it works (hdcInterrupts).
+    chatSelectRow(c, p, s, "chat.agentFollowUpBehavior", "settings.chat.agentFollowUpBehavior", "agent", "stop")
```

测试中也验证了“必须等 stop 真正结束”的约束：

```go
// desktop-native/internal/app/e2e_hdc_interrupt_test.go
+    const winds = 1200 * time.Millisecond
...
+    if waited < winds {
+        t.Fatalf("the prompt went %v after Esc, into the turn that was still ending", waited)
+    }
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `c767be5d8` | fix(herdr): 修复 Codex 对话在其他应用打开时被下一条消息接管；检测只读屏，失败时返回 `open_elsewhere` 并保留 composer 文本；桌面/iOS/Android 本地化错误提示 |
| `bc4eeea47` | fix(desktop): 修复 Enter 在编码代理工作中错误打断；新增独立 `agentFollowUpBehavior` 设置；`StopForSend` 等待 stop 结束后再发送 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **对话分叉/退出** | 高 | 消息文本包含 `f` 或 `q` 等命令键时，Codex 可能 fork 对话或直接退出 |
| **假性发送成功** | 高 | 服务端没有返回错误，客户端误报消息已发送，用户不会重试 |
| **消息丢失** | 高 | 桌面端在 agent 工作期间按 Enter，可能将消息注入未结束的 turn，导致消息和 turn 一并丢失 |
| **英文错误暴露** | 中 | 中文、日文、俄文用户直接看到服务端英文错误文案 |
| **设置语义混淆** | 中 | 用户开启普通聊天 Steer 后，编码代理聊天的 Enter 行为发生意外变化 |
| **重复操作/困惑** | 中 | 用户在 `open_elsewhere` 失败后需要手动关闭另一个应用并重新发送 |

## 经验教训

### 1. 终端屏幕上的文本并不一定是文本输入框

Codex 的只读提示屏虽然看起来像文本，但按键是命令：`r` 重试、`f` 分叉对话、`q` 退出。任何自动化键入操作都必须先确认目标输入框存在且处于可编辑状态，不能假设“终端里看到的文本都能被写入”。

**行动项**：为所有终端自动键入入口增加前置状态机检查，明确区分 `idle`、`working`、`open_elsewhere`、`goal_prompt`、`input_ready` 等状态，禁止绕过状态机直接 `send_keys`。

---

### 2. 预处理错误必须显式返回并传播到 UI，不能静默吞掉

`closeGoalPrompt` 原先返回 `void`，所有错误只被记录或忽略。因此即使终端处于只读状态，上层仍继续发送消息，最终导致客户端误报成功。低级错误必须结构化传播，并带上可识别的错误码。

**行动项**：审查所有 `agent.prompt` 前的预处理旁路调用，将所有 `closeXxxPrompt`/`prepareXxx` 改为返回 `error`；客户端 `AgentError` 统一按错误码映射本地化文案。

---

### 3. 不同语义的配置项不能复用

`chat.followUpBehavior` 在 Alma 普通聊天中表示“AI 是否继续使用这条消息回答”，而在编码代理聊天中被错误地解释为“是否打断当前 turn”。同一个设置承载两种相反语义，导致用户无法预测行为，也使得一个功能的默认值影响另一个功能。

**行动项**：新增独立的 `chat.agentFollowUpBehavior` 设置，并纳入默认值、重置、搜索和单测；以后任何跨功能复用配置键前，必须确认语义完全一致，否则必须拆分。

---

## 预防措施

### 短期

- [ ] 将 `TestHeldElsewhere`、`TestAgentPromptTakesOver`、`TestOldHerdrTakesOver`、`TestAgentFollowUpBehavior`、`TestE2EHdcInterruptSend` 纳入 CI 回归测试。
- [ ] 在真实 Codex 0.180 环境验证：对话被其他程序占用时发送失败、关闭占用后下一条消息可接管并收到回复。
- [ ] 在桌面端、iOS、Android 验证 `open_elsewhere` 错误码的本地化提示，并确认 composer 文本保留。
- [ ] 审查所有错误码，确保客户端未知错误码时不会显示英文内部文案。

### 长期

- [ ] 抽象 Codex 终端屏幕状态机，使所有输入操作都基于状态迁移，而非固定延迟或盲目键入。
- [ ] 增加跨应用同会话争用测试，覆盖 ChatGPT 桌面端、Codex CLI、Alma 多端同时打开同一个 conversation 的场景。
- [ ] 建立终端自动化键入的可观测性：记录发送前屏幕快照、识别到的按键语义、状态机迁移路径，用于事后诊断。
- [ ] 统一错误码和客户端本地化框架，所有服务端新增错误码都必须包含客户端映射和本地化测试。
- [ ] 对“停止并发送”类交互引入显式状态收敛机制，避免任何固定 `sleep` 假设 agent 停止耗时。

## 相关文档

- `server-go/internal/herdr/heldelsewhere.go` - 检测 Codex 只读提示屏并接管/返回错误
- `server-go/internal/herdr/heldelsewhere_test.go` - 只读屏检测测试
- `server-go/internal/herdr/callroute.go` - 发送前关闭 goal prompt / 接管只读对话，并传播错误
- `server-go/internal/herdr/corecall2.go` - 服务端编码代理核心调用路由
- `desktop-native/internal/herdr/chat_backend.go` - 桌面端聊天后端错误映射
- `desktop-native/internal/i18n/locales/en.json` - 英文错误提示文案
- `desktop-native/internal/i18n/locales/ja.json` - 日文错误提示文案
- `desktop-native/internal/i18n/locales/ru.json` - 俄文错误提示文案
- `desktop-native/internal/i18n/locales/zh.json` - 中文错误提示文案
- `android-native/app/src/main/java/me/yetone/alma/agents/AgentsModel.kt` - Android AgentError 错误码本地化
- `android-native/app/src/test/java/me/yetone/alma/agents/AgentErrorTest.kt` - Android 错误码映射测试
- `ios-native/Alma/Agents/AgentsModel.swift` - iOS AgentError 错误码本地化
- `ios-native/Alma/Resources/zh-Hans.lproj/Localizable.strings` - iOS 中文本地化
- `desktop-native/internal/app/hdc_composer.go` - 桌面端编码代理 composer 的 Enter/⌘Enter 逻辑
- `desktop-native/internal/app/a2_anchor.go` - 设置锚点映射
- `desktop-native/internal/app/settings_chat.go` - 新增高级设置 “Enter while an agent works”
- `desktop-native/internal/app/settings_reset.go` - 设置重置覆盖
- `desktop-native/internal/app/settings_reset_test.go` - 设置迁移/搜索测试
- `desktop-native/internal/app/e2e_hdc_interrupt_test.go` - e2e 验证停止后等待再发送
- `desktop-native/internal/app/followup_behavior_test.go` - 拆分设置单元测试
- `desktop-native/internal/herdr/resend.go` - 发送/重发流程
- `postmortem/635-a-codex-chat-open-in-chatgpt-took-nothing.md` - 上游相关事故记录
- `shared/locales/en.json` - 共享英文文案
- `shared/locales/ja.json` - 共享日文文案
- `shared/locales/ru.json` - 共享俄文文案
- `shared/locales/zh.json` - 共享中文文案
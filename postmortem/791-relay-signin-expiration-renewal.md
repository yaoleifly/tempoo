# Postmortem: 远程访问中继登录过期与自动续期问题

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-791 |
| **严重级别** | P1 - 严重 (远程访问不可用) |
| **影响范围** | 所有通过 `relay.alma.now` 使用 Remote Access 的桌面端及 Android/iOS 用户；自建中继密钥被拒的用户同样受影响 |
| **发生时间** | 2026-12-29（发现并修复；根因自每个用户登录后约 60 天触发） |
| **持续时间** | 约 1 个工作日（4 个修复 Commit 均为同日合入）；单用户受影响最长约 60 天 |
| **修复 Commits** | 4 个 |

## 事故描述

当用户离开家庭网络后，手机尝试通过中继连接电脑时，会出现“加密中继连接超时”或“电脑不在线”等错误提示。但真实原因不是用户网络故障，而是电脑在中继服务上的登录凭证已经过期。

根因在于电脑登录 `relay.alma.now` 时获得的是一个 **60 天有效期的令牌**，该令牌只在用户登录 Alma 账号那一刻签发一次，系统中没有任何自动续期机制。令牌到期后，中继会拒绝这台电脑的注册请求，导致手机在外网无法建立远程连接。由于在家时手机走局域网直连，完全绕过中继，因此问题被长期掩盖，直到用户出门才暴露。

事故影响包括：Android/iOS 手机在外网无法连接电脑；桌面端主窗口没有任何提示，用户只能在“设置 → 远程访问”深处看到错误；中继日志每 75 秒左右出现一次登录拒绝，持续刷屏；用户普遍误以为是自己的网络问题。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-29 20:11:17 | fix(android): 手机在离开家庭网络时，明确提示电脑中继登录已过期，而不是误报网络问题；在家时提前警告即将过期 | `d73a75761` |
| 2026-12-29 20:11:17 | fix(ios): 手机在离开家庭网络时，明确提示电脑中继登录已过期，而不是误报网络问题；在家时提前警告即将过期 | `bcda6dac4` |
| 2026-12-29 20:11:17 | fix(desktop): 电脑主窗口在登录过期时显示横幅，一键重新登录，并发送一次系统通知 | `61e830842` |
| 2026-12-29 20:11:17 | fix(relay): 电脑自动续期自己的中继登录令牌——原为 60 天令牌无人续期，导致手机远程访问静默失效 | `7fa9bb076` |

## 根因分析

### 问题 1: 60 天账号令牌没有续期机制（核心根因）

**文件**: `server-go/internal/mobilerelay/client.go`, `server-go/internal/mobilerelay/renew.go`, `server-go/internal/mobilerelay/tokeninfo.go`

**问题**：电脑登录 `relay.alma.now` 后获得一个 60 天有效的 JWT 令牌。该令牌只在用户登录 Alma 账号时签发一次，没有任何后台任务或客户端逻辑负责在到期前续期。旧代码在收到中继的 `relayCloseBadToken` 关闭码后，只会判断令牌是否已过期并放慢重试，但从不尝试换取新令牌。因此，60 天一到，中继必然拒绝这台电脑，直到用户手动重新登录。

```go
// 问题代码
case code == relayCloseBadToken:
    said := fmt.Sprintf("Relay connection closed (%d: %s)", code, reason)
    if c.rejected != "" {
        said = c.rejected
    }
    now := time.Now()
    if exp, ok := relayTokenExpiry(c.cfg.RegistrationKey); ok && c.cfg.RegistrationKey != "" && !exp.After(now) {
        // 只是放慢重试，没有任何续期动作
        c.reconnectDelay = max(c.reconnectDelay, c.t.reconnectMax*10)
    }
    c.onDisconnectLocked(ptr(tokenRejection(c.cfg.RegistrationKey, said, now)))
```

**修复**：新增 `mobilerelay.Renewer`。它在启动时、每小时、以及被中继拒绝时检查令牌剩余有效期；如果少于 30 天，就调用账号服务的 `POST /relay/refresh` 换取新令牌。新令牌通过 `SetRegistrationKey` 生效，配对码和已配对的手机保持不变，正在使用的连接也不会断开。

```go
// 修复代码
func (c *Client) SetRegistrationKey(key string) {
    c.mu.Lock()
    defer c.mu.Unlock()
    if c.cfg.RegistrationKey == key {
        return
    }
    c.cfg.RegistrationKey = key
    c.refusals = 0
    if c.stopped || c.state == "connected" || c.state == "replaced" {
        return
    }
    c.reconnectLocked()
}
```

同时客户端新增 `OnRefused` 回调。当中继拒绝令牌时，`Renewer` 会立即尝试续期：

```go
if c.cfg.OnRefused != nil {
    go c.cfg.OnRefused()
}
```

### 问题 2: 中继拒绝原因不透明，手机把凭证过期误报成网络故障

**文件**: `ios-native/Alma/Pairing/PairingPresence.swift`, `android-native/app/src/main/java/me/yetone/alma/pairing/PairingPresence.kt`

**问题**：手机在离线时只能通过中继探测电脑是否在线。但中继对“没带令牌、令牌是假的、令牌过期”都返回同一个 `4401`，对手机只说“电脑不在线”。手机无法区分是电脑关机、网络不通，还是电脑的登录已过期。旧探测方法只返回 `presence` 和可选的 `identity`，没有登录状态信息。

```swift
// 问题代码
static func probeWithIdentity(_ link: PairingLink) async -> (presence: PairingPresence?, identity: MacIdentity?) {
    guard let url = url(for: link) else { return (nil, nil) }
    ...
}
```

**修复**：中继 1.10.0 在给手机的 `502` 响应中增加 `x-alma-desktop-sign-in: expired` 头，仅当中继确认电脑的令牌是自己签发的、且已过期时返回。手机端新增 `signInExpired` 解析，并把该信息包含在探测结果中：

```swift
// 修复代码
static func signInExpired(_ http: HTTPURLResponse?) -> Bool {
    guard let http, http.statusCode == 502 else { return false }
    return http.value(forHTTPHeaderField: signInHeader) == "expired"
}

static func probeWithIdentity(_ link: PairingLink) async -> (presence: PairingPresence?, identity: MacIdentity?, signInExpired: Bool) {
    guard let url = url(for: link) else { return (nil, nil, false) }
    ...
}
```

这样手机就能明确提示：“电脑的远程中继登录已过期，不是你的网络问题。”

### 问题 3: 看门狗把退避等待误判为拨号卡死

**文件**: `server-go/internal/mobilerelay/client.go`

**问题**：旧代码在令牌被拒后试图设置更长的重连延迟，但 `dialStartedAt` 没有清除。看门狗逻辑认为连接“卡住了”，每 75 秒强制重拨一次。这导致预先设好的退避等待从未真正生效，中继日志每 75 秒左右多一行登录被拒绝，持续刷屏长达两天。

```go
// 问题代码：设置了更长 delay，但看门狗仍会打断
if exp, ok := relayTokenExpiry(c.cfg.RegistrationKey); ok && c.cfg.RegistrationKey != "" && !exp.After(now) {
    c.reconnectDelay = max(c.reconnectDelay, c.t.reconnectMax*10)
}
c.onDisconnectLocked(ptr(tokenRejection(c.cfg.RegistrationKey, said, now)))
```

**修复**：新的 `onRefusedLocked` 中显式清除 `dialStartedAt`，让看门狗知道当前不是卡死而是主动退避。同时重试间隔从 30 秒开始，逐渐以 4 倍增长，最大 1 小时：

```go
// 修复代码
func (c *Client) onRefusedLocked(said string) {
    c.refusals++
    c.onDisconnectLocked(&said)
    if c.stopped || c.reconnectTimer == nil {
        return
    }
    c.reconnectTimer.Stop()
    delay := c.t.refusedMin
    for i := 1; i < c.refusals && delay < c.t.refusedMax; i++ {
        delay *= 4
    }
    c.reconnectAfterLocked(min(delay, c.t.refusedMax))

    // 关键：告诉看门狗这不是一次卡死的拨号，避免每 75 秒强制重拨
    c.dialStartedAt = nil
    c.reconnectDelay = c.t.reconnectMin
    if c.cfg.OnRefused != nil {
        go c.cfg.OnRefused()
    }
}
```

### 问题 4: 桌面端没有主动告知登录过期

**文件**: `desktop-native/internal/app/relay_signin.go`, `desktop-native/internal/app/mainpane.go`, `desktop-native/internal/api/settings_mobilerelay.go`

**问题**：改造前，登录过期错误的唯一可见位置在“设置 → 远程访问”深处。用户没有理由主动打开该页面，因此电脑端对用户完全是“沉默”的。只有当手机在外网连不上时，用户才可能发现，但即使发现也缺乏明确指引。

**修复**：新增 `relay_signin.go`，在主窗口顶部加入横幅。横幅会根据状态显示“远程访问登录已过期”“中继拒绝了访问密钥”等标题，并提供“重新登录”按钮或“打开设置”按钮。横幅还带关闭能力，且同一个状态关闭后不会重复出现，直到状态改变。

```go
func (a *App) relaySignInBanner(c *ui.Context, p *theme.Palette) {
    s := &a.relayIn
    if a.rc.parent != nil || a.qwQuickChat() || !s.in.NeedsSignIn || s.hidden || !a.connected {
        return
    }
    ...
}
```

系统通知也只发送一次：

```go
a.qwNtNotify(qwNtNotification{
    Title: title, Message: body, CTA: i18n.T("chat.openSettings", "Open Settings"),
    OnClick: func() { a.openSettingsTab("mobileRelay", "") },
})
```

### 问题 5: 手机端没有中继登录状态模型

**文件**: `ios-native/Alma/App/AppModel.swift`, `android-native/app/src/main/java/me/yetone/alma/app/AppModel.kt`, 对应 `RootView`

**问题**：手机端此前只有通用的连接状态和桌面更新状态，没有专门管理“电脑的中继登录状态”。它不会在每次连接或重连时向电脑询问 `/api/mobile-relay/sign-in`，也不会在离线时探测中继是否因登录过期而拒绝。设置页的提醒点只检查桌面更新，不检查中继登录。

**修复**：两个平台都新增了 `relaySignIn` 状态、`refreshRelaySignIn()`、`checkRelaySignIn()` 和 `takeRelayAnswer()`。

Android：

```kotlin
var relaySignIn by mutableStateOf<RelaySignIn?>(null); private set
val relaySignInBlocks get() = signInBlocks && !status.isOnline
val settingsNeedsAttention
    get() = relaySignIn?.needsSignIn == true || (desktopUpdate?.needsAttention == true && desktopRestarting == null)
```

iOS：

```swift
private(set) var relaySignIn: RelaySignIn?
var relaySignInBlocks: Bool { signInBlocks && status != .online }
```

此外，桌面端通过 `relay_sign_in` 事件主动推送状态变化，手机端接收到后立即更新：

```swift
case "relay_sign_in":
    if pairing?.link.e2e != false, let s = RelaySignIn(e.data) { relaySignIn = s }
```

## 复现步骤

1. 电脑使用 Alma 账号登录 `relay.alma.now`，获得 60 天有效期的中继令牌。
2. 等待 60 天后令牌过期（测试环境可缩短过期时间）。
3. 手机与电脑已完成配对。
4. 手机先在同一局域网内正常连接，随后切换到蜂窝网络或外部 Wi-Fi。
5. 打开手机 App 尝试连接电脑。
6. 观察：
   - 手机端持续显示“加密中继连接超时”或“电脑不在线”。
   - 电脑主窗口没有提示，只有打开“设置 → 远程访问”才看到错误。
   - 中继日志每 75 秒左右出现一次登录被拒绝的记录。

## 引起事故的 Commits

| 问题 | 根因 |
|------|------|
| 初始架构设计 | 60 天中继令牌没有续期机制；中继拒绝错误码无法区分“过期、缺失、伪造” |
| 中继客户端重连逻辑 | 看门狗误判主动退避为拨号卡死，每 75 秒强制重试 |
| 手机端状态模型 | 只有通用连接状态，没有中继登录状态；离线时无法区分网络问题和凭证过期 |
| 桌面端 UI | 登录过期信息只存在于设置深处，主窗口和系统通知均无提示 |

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `d73a75761` | fix(android): 离开家庭网络时指出电脑中继登录过期，在家时提前警告；版本 11.21 |
| `bcda6dac4` | fix(ios): 同 Android，手机端识别并展示中继登录到期/拒绝状态 |
| `61e830842` | fix(desktop): 主窗口展示登录过期横幅、一键重新登录、一次系统通知 |
| `7fa9bb076` | fix(relay): 电脑自动续期中继登录令牌；客户端退避修复；中继 1.10.0 返回过期标记 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **远程访问不可用** | 严重 | 离开家庭网络后，Android/iOS 手机无法连接电脑 |
| **错误归因** | 严重 | 用户看到“连接超时”，误以为是自己的网络、防火墙或设备问题 |
| **告警缺失** | 高 | 桌面端主窗口、系统通知均未提示登录过期 |
| **日志刷屏** | 高 | 中继日志每 75 秒左右出现一次拒绝，持续两天 |
| **用户困惑** | 中 | 在家正常、出门失败，问题难以复现和定位 |
| **自建中继用户** | 中 | 密钥被拒后同样无法远程访问，但错误提示过去不区分原因 |

## 经验教训

### 1. 会到期的凭证，发出去的那天就要有续期的路

这是一个典型的“定时故障”：令牌在登录时签发一次，没有任何续期路径。到了 60 天，所有使用官方中继的用户都会按顺序跌入同一个坑。修复的关键不是“提醒用户重新登录”，而是让系统自动续期。

**行动项**: 审查所有会过期的凭证、令牌和密钥，确认每个都有明确的续期或轮换机制。

### 2. 平时走另一条路径的功能，必须能主动暴露自己的故障

远程访问在家里走局域网直连，所以中继登录过期在家时完全无感。直到用户出门才暴露。功能不能等到被依赖的那一刻才报告错误，必须在事件发生时立即通知。

**行动项**: 对局域网直连/中继双路径功能增加中继健康检查，并在桌面端主窗口和系统通知中主动上报。

### 3. 错误信息必须说清楚是谁的问题

中继对不同的拒绝原因返回同一错误码，手机只能显示“电脑不在线”。用户会先怪自己的网络、怪路由器、怪运营商。修复方案通过 `x-alma-desktop-sign-in` 头明确区分“凭证过期”，让系统能直接说：**不是你的网络问题**。

**行动项**: 审查面向用户的网络错误提示，确保它们能区分“用户网络问题”“服务端问题”“凭证问题”。

### 4. 看门狗必须能区分“等待”和“卡死”

看门狗原本是为了打破卡死的连接，但它把“主动退避等待”也当成卡死，每 75 秒强制重拨，导致退避失效、日志刷屏。看门狗需要明确知道连接处于哪种状态。

**行动项**: 将重连状态机形式化，明确区分 `waiting-for-retry` 和 `dial-stuck`，并补充对应的单元测试。

## 预防措施

### 短期

- [ ] 审查所有存在过期时间的令牌/凭证，确认续期或轮换路径。
- [ ] 增加中继拒绝率监控告警：当拒绝率异常上升时主动告警。
- [ ] 补充 `mobilerelay.Renewer`、桌面端横幅、手机端状态合并等集成测试。
- [ ] 对中继日志中的拒绝事件做去重和聚合，避免重复刷屏。

### 长期

- [ ] 建立统一的凭证生命周期管理框架，覆盖续期、过期、刷新失败、显式拒绝等状态。
- [ ] 为所有需要区分原因的远程连接错误建立结构化的错误码和用户提示。
- [ ] 将手机端的连接状态、中继状态、桌面更新状态统一为一个可扩展的状态模型。
- [ ] 实现完整的 E2E 测试，覆盖手机离开家庭网络后中继登录过期、自动续期、手动重新登录等场景。

## 架构建议

凭证续期和状态推送应遵循“**自动续期为优先，人工登录为兜底，用户可见告警为最后保障**”的分层模型：

```
账号服务 /relay/refresh
        │
        ▼
桌面端 Renewer ──► 新令牌 ──► SetRegistrationKey
        │
        ├─ GET /api/mobile-relay/sign-in
        │        └─ 手机每次连接时拉取
        ├─ relay_sign_in 事件
        │        └─ 桌面端主动推送状态变化
        ├─ 主窗口横幅 + 系统通知（仅一次）
        └─ relay 探测响应
                  └─ x-alma-desktop-sign-in: expired
```

该模型确保：

- 令牌到期前能自动续期，用户无感。
- 自动续期失败时，桌面端能主动告知用户。
- 手机离线连接失败时，能明确区分网络问题和凭证问题。
- 看门狗不再打断主动退避，避免日志刷屏。

## 相关文档

- `server-go/internal/mobilerelay/renew.go` - 中继令牌自动续期实现
- `server-go/internal/mobilerelay/client.go` - 中继客户端重连、退避和看门狗修复
- `server-go/internal/mobilerelay/tokeninfo.go` - 令牌到期信息解析
- `server-go/internal/mobilerelay/renew_test.go` - 续期逻辑测试
- `desktop-native/internal/app/relay_signin.go` - 桌面端横幅与通知
- `desktop-native/internal/app/relay_signin_test.go` - 桌面端提示测试
- `desktop-native/internal/api/settings_mobilerelay.go` - 桌面端中继登录状态 API
- `ios-native/Alma/App/AppModel.swift` - iOS 中继登录状态管理
- `ios-native/Alma/Pairing/PairingPresence.swift` - iOS 中继探测与过期标记解析
- `ios-native/Alma/App/RootView.swift` - iOS 连接状态提示 UI
- `android-native/app/src/main/java/me/yetone/alma/app/AppModel.kt` - Android 中继登录状态管理
- `android-native/app/src/main/java/me/yetone/alma/settings/RelaySignIn.kt` - Android 中继登录模型
- `android-native/app/src/main/java/me/yetone/alma/pairing/PairingPresence.kt` - Android 中继探测
- `postmortem/790-the-relay-sign-in-ran-out.md` - 相关事故后记记录
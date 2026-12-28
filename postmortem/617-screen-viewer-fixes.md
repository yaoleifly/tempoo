# Postmortem: 屏幕功能修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-617 |
| **严重级别** | P1 - 高（远程屏幕功能缺陷，含隐私屏失效） |
| **影响范围** | 使用远程屏幕的手机/桌面端用户：iOS、Android 的触控与隐私屏设置；桌面端远控 HD/Native 画质；Windows 端隐私屏 |
| **发生时间** | 2026-12-08 ~ 2026-12-26 |
| **持续时间** | Windows 隐私屏问题约 18 天；本次修复窗口约 2 分钟 |
| **修复 Commits** | 3 个 |

## 事故描述

本次对远程屏幕（Screen Viewer）相关三组独立缺陷进行集中修复：

1. **Windows 隐私屏从未生效**：Windows 客户端创建隐私屏遮罩窗口时，`SetWindowDisplayAffinity` 调用早于 `SetLayeredWindowAttributes`。分层窗口在获得分层属性前没有合成表面，导致该调用每次都失败并返回 `ERROR_NOT_ENOUGH_MEMORY`。该缺陷自 2026-12-08 上线后持续出现，用户在 Windows 上多次尝试打开隐私屏均失败。

2. **手机端失败状态不可见、不可关闭**：手机端把电脑返回的 `unsupported` 直接当作“没有此功能”，隐私屏设置行从界面中消失。用户选择开启后，既看不到失败原因，也无法关闭开关，只能重新进入设置页的第一秒瞥见该行。

3. **桌面端 HD / Native 画质被自动降档**：桌面端远控画质预设未携带 `Hold` 标识，链路拥塞时对端不知道需要保持高画质，HD 和 Native 被自动降档，画面变模糊。

4. **手机端双指手势误判**：在屏幕画面已放大的情况下，双指并排滑动按旧逻辑仍会被当作缩放或单指画面拖拽处理，用户无法用双指并排滑动正常滚动页面。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 20:55:58 | 修复 Windows 隐私屏从未升起：调整分层窗口属性与显示亲和性的设置顺序；并让失败状态可见、可关 | `4eaf734b1` |
| 2026-12-26 20:57:37 | 修复桌面端 HD / Native 画质未携带 Hold 属性导致忙时被降档 | `83309458c` |
| 2026-12-26 20:57:38 | 修复手机端双指并排滑动在放大画面中误触发缩放/画面移动 | `99a11088f` |

## 根因分析

### 问题 1: Windows 隐私屏从未升起——分层窗口未获得表面前就调用 `SetWindowDisplayAffinity`

**文件**: `desktop-native/internal/app/sl_privacy_windows.go`

**问题**：  
`slpWin.create()` 在创建带 `WS_EX_LAYERED` 样式的窗口后，先调用 `SetWindowDisplayAffinity`，最后才调用 `SetLayeredWindowAttributes`。但分层窗口在第一次 `SetLayeredWindowAttributes`（或 `UpdateLayeredWindow`）之前没有合成表面，DWM 找不到表面，`SetWindowDisplayAffinity` 每次都返回错误码 `ERROR_NOT_ENOUGH_MEMORY`。错误码字面意思是“内存不足”，实际与内存无关，是对象尚未完整初始化。

```go
// 问题代码
// 创建窗口后
slpSetWindowDisplayAffinity.Call(hwnd, c.affinity)  // 早于分层属性设置
...
slpSetLayeredWindowAttrs.Call(hwnd, 0, 255, slpLWAAlpha)
slpSetWindowPos.Call(hwnd, ...)
```

**修复**：  
调整调用顺序：创建窗口 → 设置分层属性 → 设置显示亲和性 → 设置窗口位置。代码注释明确记录了该顺序不可变更。新增 `TestSlpWindowsAttributesBeforeAffinity` 在任何系统上静态检查该顺序。

```go
// 修复代码
c.hwnds = append(c.hwnds, hwnd)
c.ids = append(c.ids, uint64(hwnd))
// A layered window has no surface until it gets its attributes, and
// SetWindowDisplayAffinity fails on one without
// (ERROR_NOT_ENOUGH_MEMORY): the attributes first, always.
slpSetLayeredWindowAttrs.Call(hwnd, 0, 255, slpLWAAlpha)
if ok, _, err := slpSetWindowDisplayAffinity.Call(hwnd, c.affinity); ok == 0 {
    return fmt.Errorf("can't keep the privacy screen out of screen captures: %v", err)
}
...
slpSetWindowPos.Call(hwnd, slpHWNDTopmost, ...)
```

### 问题 2: 手机端把 `unsupported` 当成“无此功能”，隐私屏失败状态被隐藏

**文件**:  
- `android-native/app/src/main/java/me/yetone/alma/artifacts/ScreenPrivacy.kt`
- `ios-native/Alma/Artifacts/ScreenLiveModel.swift`
- `android-native/app/src/main/java/me/yetone/alma/artifacts/ScreenSessionSheet.kt`
- `ios-native/Alma/Artifacts/ScreenSessionSheet.swift`

**问题**：  
手机端用于判断是否显示隐私屏开关的方法将 `unsupported` 状态排除。当用户已在手机上开启隐私屏、而电脑返回“不支持”时，整行设置会消失，用户既不知道失败，也无法关闭开关。

```kotlin
// 问题代码：Android ScreenPrivacy.kt
fun offered(state: String?): Boolean = state != null && state != UNSUPPORTED
```

```swift
// 问题代码：iOS ScreenLiveModel.swift
var offered: Bool { state != nil && state != .unsupported }
```

**修复**：  
只要电脑上报过状态，就显示隐私屏设置行。新增 `failed` 判断：当用户选择开启且电脑状态为 `unsupported` 时，在开关下方显示“这台电脑没能打开隐私屏”。这样失败原因可见，用户也能主动关闭，避免“选择开着但永远看不见/关不掉”的恶性状态。

```kotlin
// 修复代码：Android ScreenPrivacy.kt
fun offered(state: String?): Boolean = state != null

fun failed(choice: Boolean, state: String?): Boolean = choice && state == UNSUPPORTED
```

```swift
// 修复代码：iOS ScreenLiveModel.swift
var offered: Bool { state != nil }

func failed(choice: Bool) -> Bool { choice && state == .unsupported }
```

对应的 UI 层在 `failed` 为真时展示失败提示：

```kotlin
if (ScreenPrivacy.failed(ScreenPrivacyScreen.on, privacy)) {
    T("This computer couldn’t turn on the privacy screen", IosFont.footnote, SecondaryInk, Modifier.padding(bottom = 4.dp))
}
```

### 问题 3: 桌面端 HD / Native 画质未携带 `Hold` 属性，链路拥塞时被自动降档

**文件**:  
- `desktop-native/internal/app/hdt_remote_menu.go`
- `desktop-native/internal/herdr/screen_live.go`

**问题**：  
手机端的画质预设中 HD 和 Native 带 `Hold` 语义，即链路变忙时优先保持清晰度，宁可掉帧也不降档。但桌面端远控菜单中的 `ScreenQuality` 结构缺少 `Hold` 字段，`msg()` 也不会发送 `hold` 字段。结果桌面端请求 HD/Native 时，对端不知道需要保持画质，忙时链路便自动调低画质，导致模糊。

```go
// 问题代码：screen_live.go
type ScreenQuality struct {
    MaxShort, FPS, Kbps int
}

func (q ScreenQuality) msg() map[string]any {
    return map[string]any{"maxShort": q.MaxShort, "fps": q.FPS, "kbps": q.Kbps}
}
```

```go
// 问题代码：hdt_remote_menu.go
{"hd", "qHD", "HD", herdr.ScreenQuality{MaxShort: 1440, FPS: 60, Kbps: 16000}},
{"native", "qNative", "Native", herdr.ScreenQuality{MaxShort: 0, FPS: 60, Kbps: 30000}},
```

**修复**：  
为 `ScreenQuality` 增加 `Hold bool` 字段；`msg()` 在 `Hold` 为真时输出 `hold: true`。桌面端 HD、Native 两个预设像手机端一样设置 `Hold: true`。

```go
// 修复代码：screen_live.go
type ScreenQuality struct {
    MaxShort, FPS, Kbps int
    Hold                bool
}

func (q ScreenQuality) msg() map[string]any {
    m := map[string]any{"maxShort": q.MaxShort, "fps": q.FPS, "kbps": q.Kbps}
    if q.Hold {
        m["hold"] = true
    }
    return m
}
```

```go
// 修复代码：hdt_remote_menu.go
{"hd", "qHD", "HD", herdr.ScreenQuality{MaxShort: 1440, FPS: 60, Kbps: 16000, Hold: true}},
{"native", "qNative", "Native", herdr.ScreenQuality{MaxShort: 0, FPS: 60, Kbps: 30000, Hold: true}},
```

### 问题 4: 手机双指手势在“缩放”与“滚动”之间没有判定，双指并排滑动被误判

**文件**:  
- `android-native/app/src/main/java/me/yetone/alma/artifacts/LiveSurfaces.kt`
- `ios-native/Alma/Artifacts/LiveSurfaces.swift`
- `ios-native/Alma/Artifacts/ScreenPointer.swift`

**问题**：  
旧逻辑中，只要第二根手指落下，就立即进入 `pinching` 缩放状态。后续双指移动始终按缩放处理：根据双指距离与初始距离的比例调整缩放。双指并排滑动时，即使用户本意是滚动页面，只要手指距离有轻微变化，就会被当作缩放；拖动它也不会直接滚动页面。

```kotlin
// 问题代码：LiveSurfaces.kt
if (!pinching) {
    pinching = true
    pinched = true
    pinchStartScale = z.scale
    pinchStartDist = dist
    pinchAnchor = Offset((mid.x - z.offset.x) / z.scale, (mid.y - z.offset.y) / z.scale)
    pinchLeftover = Offset.Zero
} else {
    // 继续按缩放处理
}
```

**修复**：  
引入 `TwoFinger` 状态机：`Undecided`、`Zoom`、`Scroll`。双指按下后不立即判定，直到出现明确信号：

- 双指距离相对初始距离变化超过 8%：判定为缩放；
- 双指中点相对起点移动超过 10dp：判定为页面滚动。

判定为滚动后直接通过 `scroll()` 将双指中点位移转换为页面滚动事件，不再走缩放逻辑。并提取 `glideOn()` 支持双指滚动松手后的惯性滑动。

```kotlin
// 修复代码：LiveSurfaces.kt
var two = TwoFinger.Undecided
var twoStart = Offset.Zero
var twoLast = Offset.Zero

if (!pinching) {
    pinching = true
    pinched = true
    two = TwoFinger.Undecided
    twoStart = mid
    pinchStartDist = dist
    velocity.resetTracking()
} else if (two == TwoFinger.Undecided) {
    if (abs(dist / pinchStartDist - 1f) > 0.08f) {
        two = TwoFinger.Zoom
        pinchStartScale = z.scale
        pinchStartDist = dist
        pinchAnchor = Offset((mid.x - z.offset.x) / z.scale, (mid.y - z.offset.y) / z.scale)
        pinchLeftover = Offset.Zero
    } else if ((mid - twoStart).getDistance() > 10f) {
        two = TwoFinger.Scroll
        scroll(mid - twoLast, mid)
    }
} else if (two == TwoFinger.Scroll) {
    scroll(mid - twoLast, mid)
} else {
    // 缩放处理
}
```

```kotlin
// 新增双指滚动惯性
private enum class TwoFinger { Undecided, Zoom, Scroll }
```

iOS 侧同样取消了双指平移仅限触控板的限制，并让单指 pan 在双指平移进行中不抢占事件：

```swift
// 修复代码：LiveSurfaces.swift
-            twoPanRecognizer?.isEnabled = trackpad
```

```swift
// 修复代码：LiveSurfaces.swift
-                guard !pinching else { lastPan = t; return }
+                guard !pinching, !twoPanning else { lastPan = t; return }
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `4eaf734b1` | fix(screen): the privacy screen goes up on Windows, and a failed one says so |
| `83309458c` | fix(screen): High quality and Native stay sharp in the desktop viewer; it never asked the other computer to hold them, so a busy link turned them down |
| `99a11088f` | fix(screen): on phones two fingers side by side scroll the page, zoomed in too; one finger moves the picture |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **隐私安全** | 严重 | Windows 用户无法升起隐私屏，屏幕内容可能被截取/看到 |
| **设置可见性** | 严重 | 手机端隐私屏开启后失败时，设置行消失，用户无法看到失败原因，也无法关闭 |
| **画质体验** | 高 | 桌面端 HD / Native 在链路忙时被降档，画面模糊 |
| **触控交互** | 中 | 手机端页面放大后双指并排滑动无法稳定滚动页面，误触发缩放或拖拽画面 |
| **用户困惑** | 中 | 失败信息缺失，用户不知道隐私屏失败原因，误以为功能正常或设置丢失 |

## 经验教训

### 1. Win32 分层窗口的初始化顺序必须正确

分层窗口在设置 `SetLayeredWindowAttributes` 之前没有合成表面，任何依赖表面的显示相关 API 都会失败。错误码 `ERROR_NOT_ENOUGH_MEMORY` 与实际原因不符，排查时容易误判。

**行动项**:  
- 排查所有使用 `WS_EX_LAYERED` 的窗口创建路径，确保先设置分层属性，再设置显示亲和性、区域或位置。
- 将关键初始化顺序写入测试，防止后续重构中回退。

### 2. 功能失败时不能把用户的控制入口一起藏掉

当电脑上报 `unsupported` 时，手机端隐藏隐私屏开关，用户也就失去了唯一能看见失败原因和关闭开关的入口。失败状态必须可见、可关闭、可重试，否则错误会被埋没，并可能产生无法恢复的状态。

**行动项**:  
- 规定“功能失败/不支持”状态的 UI 设计规范：保留入口，显示失败原因，允许用户关闭或重试。
- 审查其他功能设置页是否也存在“失败即隐藏”的模式。

### 3. 跨端协议字段必须一致，尤其是有语义差异的质量策略

手机端 HD / Native 已有 `Hold` 语义，但桌面端远控未发送该字段，导致两端画质策略不一致，用户从桌面端发起时体验劣化。属于协议/配置不一致导致的隐性功能缺失。

**行动项**:  
- 建立跨端协议字段的 schema 或单一事实来源，自动生成各端结构体/映射。
- 为质量预设、权限等跨端语义增加一致性测试。

### 4. 歧义手势需要先判定，再行动

双指手势同时承载缩放和滚动语义时，不能立刻默认缩放。应设置明确阈值，先观察双指距离变化和整体位移，再决定具体行为。否则轻微的传感器噪声就会导致错误操作。

**行动项**:  
- 将手势状态机的“观望/判定/执行”模式推广到其他多指手势。
- 为触控手势增加分类阈值相关的单元测试和 UI 测试。

## 预防措施

### 短期

- [ ] 在真实 Windows 环境回归隐私屏，确认遮罩可升起、可关闭，并记录 `SetWindowDisplayAffinity` 调用结果
- [ ] 为 Android/iOS 双指并排滑动、双指缩放、单指拖拽画面补充分类测试
- [ ] 检查所有 `ScreenQuality` 预设的 `Hold` 字段是否与手机端预设一致
- [ ] 审查其他 `unsupported`/失败状态是否会隐藏用户可操作入口

### 长期

- [ ] 建立远程屏幕会话中屏幕质量、隐私屏、手势等跨端协议字段的单一 schema 与一致性测试
- [ ] 统一 Android/iOS 的触控手势状态机实现，降低两端行为漂移风险
- [ ] 编纂 Win32 窗口创建与初始化顺序开发规范
- [ ] 增加远程屏幕隐私屏、画质 Hold、双指滚动的端到端测试矩阵

## 相关文档

- `desktop-native/internal/app/sl_privacy_windows.go` - Windows 隐私屏窗口创建顺序修复
- `desktop-native/internal/app/sl_privacy_test.go` - 静态顺序回归测试
- `android-native/app/src/main/java/me/yetone/alma/artifacts/ScreenPrivacy.kt` - Android 隐私屏状态判断
- `android-native/app/src/main/java/me/yetone/alma/artifacts/ScreenSessionSheet.kt` - Android 隐私屏失败提示
- `ios-native/Alma/Artifacts/ScreenLiveModel.swift` - iOS 隐私屏状态判断
- `ios-native/Alma/Artifacts/ScreenSessionSheet.swift` - iOS 隐私屏失败提示
- `desktop-native/internal/app/hdt_remote_menu.go` - 桌面端 HD/Native 画质 Hold 属性
- `desktop-native/internal/herdr/screen_live.go` - ScreenQuality 协议序列化
- `desktop-native/internal/herdr/screen_quality_test.go` - 画质协议测试
- `android-native/app/src/main/java/me/yetone/alma/artifacts/LiveSurfaces.kt` - Android 双指手势状态机
- `ios-native/Alma/Artifacts/LiveSurfaces.swift` - iOS 双指手势判定与 pan 保护
- `android-native/app/src/androidTest/java/me/yetone/alma/artifacts/ScreenAnchorDragTest.kt` - Android 双指滚动测试
- `ios-native/AlmaTests/TwoFingerScrollTests.swift` - iOS 双指滚动测试
- `postmortem/615-the-windows-curtain-never-went-up.md` - Windows 隐私屏缺陷的独立复盘记录
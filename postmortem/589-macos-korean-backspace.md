# Postmortem: 修复 macOS 韩文输入法退格键处理问题

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-589 |
| **严重级别** | P2 - 中等 (输入法兼容性 / 功能缺陷) |
| **影响范围** | macOS 桌面端使用系统自带韩文两套式（2-Set）输入法的用户；终端与消息输入框中的退格键行为异常 |
| **发生时间** | 2026-12-26 |
| **持续时间** | 约 43 分钟（UTC：05:33 至 06:16） |
| **修复 Commits** | 2 个 |

## 事故描述

macOS 桌面端在使用系统自带的韩文两套式（2-Set）输入法时，退格键（Backspace）在不同场景下表现出严重异常：

1. **终端中需要按两次退格**：当用户正在组字时，例如输入单个韩文字母「ㄱ」后按退格，第一下并没有删除它，而是把该字母先上屏到终端输入行；用户必须再按一次退格，才会真正删除。
2. **消息输入框中一次删除整个音节**：在消息输入框里，当光标前有完整音节如「한」时，按退格本应只退回一个 jamo，变成「하」；实际却把「한」整个删除，有时连前一个音节也被一起删除。

两种表现源于 macOS 韩文输入法在不同控件中采用不同的组字策略：终端中使用 marked text 进行组合，而消息输入框不使用 marked text，而是直接替换光标前的音节。MyGo 的视图层在 `keyDown:` 中依据 pressed 之前是否存在 marked text 来决定是否把按键直接交给内容，导致两种情况都路由错误。

该问题被报告为 PR #257，由 kars（GitHub: kargnas）反馈并提交初版修复，随后由 Alma 维护者补充了 Ctrl 组合键兼容性与更广泛的输入法测试。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 05:33 UTC | 首个修复：Backspace 逐 jamo 回退，并将按键交给 `doCommandBySelector:` 转发 | `01305cb23` |
| 2026-12-26 06:16 UTC | 补充修复：放行 Ctrl+Backspace 到内容，新增拼音、日文、韩文及 AppKit 真实按键测试 | `750a3ffcf` |

## 根因分析

### 核心问题：使用 `hasMarkedText()` 静态状态决定按键路由，忽略了输入法的真实应答

在 macOS AppKit 文本输入协议中，输入法通过 `insertText:`、`setMarkedText:` 和 `doCommandBySelector:` 等方法回应按键。MyGo 原来的 `keyDown:` 逻辑只根据 `hasMarkedText()` 判断按键是否会被输入法消费，这是一种不准确的静态判断。

---

### 问题 1: `keyDown:` 在无 marked text 时过早将 Backspace 直接交给内容

**文件**: `desktop-native/third_party/mygo/internal/darwin/surface.go`

**问题**：

原逻辑认为：如果没有 marked text，按键就应该立即发送给内容。但韩文输入法在文本框中组字时，不使用 marked text，而是直接替换光标前的音节。此时按退格，MyGo 先把退格事件发给了内容，内容删除了整个音节；随后输入法再尝试回退一个 jamo，但光标处已经找不到要回退的内容。

```go
// 问题代码
if !ime || !s.hasMarkedText() {
    s.send(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: eventKey(ev), PhysicalKey: physicalKey(ev), Mods: mods, Repeat: sendBool(ev, "isARepeat")})
}
```

**修复**：

构造统一的按键事件，并将“有 marked text”或“是 Backspace”作为需要扣留（withhold）的条件，先交给输入法，只有输入法不需要时才直接发送给内容。最终版本中还加入了 Ctrl 修饰键的排除条件。

```go
// 修复代码（最终版本，包含后续 Ctrl 修正）
key := platform.SurfaceEvent{Kind: platform.KeyPressed, Key: eventKey(ev), PhysicalKey: physicalKey(ev), Mods: mods, Repeat: sendBool(ev, "isARepeat")}
withheld := ime && (s.hasMarkedText() || key.Key == platform.KeyBackspace && mods&platform.ModCtrl == 0)
if !withheld {
    s.send(key)
}
```

---

### 问题 2: `doCommandBySelector:` 被空实现，输入法交还的按键被直接丢弃

**文件**: `desktop-native/third_party/mygo/internal/darwin/surface.go`

**问题**：

在终端场景中，韩文输入法使用 marked text 组字。当按下退格时，输入法会先把已经输入的 jamo 固定（commit）下来，然后通过 `doCommandBySelector:` 把退格命令交还给视图，让内容执行 `deleteBackward:`。但 MyGo 的 `doCommandBySelector:` 是一个空实现，输入法交还的按键被直接吞掉，导致第一下退格无效。

```go
// 问题代码
method("doCommandBySelector:", func(self id, _ objc.SEL, cmd objc.SEL) {}),
```

**修复**：

实现 `doCommandBySelector:`：如果当前 surface 有一个被扣留的按键（`withheld != nil`），且输入法已经结束组字（`hasMarkedText()` 为 false），则把该按键转发给内容。这样输入法交还的 Backspace、Return、方向键等命令可以到达内容层。同时新增 `withheld *platform.SurfaceEvent` 字段记录被扣留的按键。

```go
// 修复代码
method("doCommandBySelector:", func(self id, _ objc.SEL, cmd objc.SEL) {
    s := b().surfaceOf(self)
    if s == nil || s.withheld == nil || s.hasMarkedText() {
        return
    }
    key := *s.withheld
    s.withheld = nil
    s.send(key)
}),
```

---

### 问题 3: 初版修复在 Alma 的 Ctrl 组合键策略下过度拦截 Ctrl+Backspace

**文件**: `desktop-native/third_party/mygo/internal/darwin/surface.go`

**问题**：

初版修复采用了上游 MyGo 的条件：

```go
// 问题代码（初版修复）
withheld := ime && (s.hasMarkedText() || key.Key == platform.KeyBackspace)
```

该条件会把所有 Backspace 都扣留，包括 Ctrl+Backspace。但 Alma 与上游不同：为了支持 Rime 输入法热键，Alma 会把 Ctrl 组合键也交给输入法。如果没有输入法绑定该组合键，Ctrl+Backspace 就会被扣留后丢失，无法执行常见的“删除前一个词”等快捷键操作。

**修复**：

在扣留条件中排除带 Ctrl 的 Backspace，使其像其他 Ctrl 组合键一样直接到达内容。

```go
// 修复代码
withheld := ime && (s.hasMarkedText() || key.Key == platform.KeyBackspace && mods&platform.ModCtrl == 0)
```

---

### 问题 4: `interpretKeyEvents:` 被硬编码调用，导致输入法应答无法在测试中替换

**文件**: `desktop-native/third_party/mygo/internal/darwin/surface_input.go`

**问题**：

原代码在 `keyDown:` 中直接发送 `interpretKeyEvents:` 给视图，测试无法插入一个假的输入法应答。

```go
// 问题代码
send(self, "interpretKeyEvents:", uintptr(nsArray(ev)))
```

**修复**：

将调用抽取为包级变量 `interpretKeys`，测试可以替换该变量来模拟不同输入法对 `interpretKeyEvents:` 的回应。

```go
// 修复代码
var interpretKeys = func(view, ev id) {
    send(view, "interpretKeyEvents:", uintptr(nsArray(ev)))
}
```

这使新增的 `TestKoreanBackspace`、`TestInputMethodKeys` 等测试能够针对韩文、拼音、日文输入法进行确定的单元测试。

---

### 问题 5: 缺少多输入法与真实 AppKit 按键绑定回归测试

**文件**: `desktop-native/third_party/mygo/internal/darwin/bk_real_test.go`、`surface_input_test.go`

初版修复只添加了韩文输入法的模拟测试，覆盖不足。补充提交添加了两类测试：

1. **`TestInputMethodKeys`**：覆盖拼音、日文、韩文输入法对退格、回车、Esc 的应答。
2. **`TestRealBackspace`**（`-tags bkreal`）：在真实 AppKit 环境下，验证普通键盘布局中 Backspace 配合 Shift、Option、Ctrl 等修饰键都恰好送达一次。

这是必要的回归保障。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `01305cb23` | fix(desktop-native): Backspace takes back one jamo with macOS's Korean input method |
| `750a3ffcf` | fix(desktop-native): Ctrl+Backspace still reaches the content at once, and Backspace is tested with other input methods |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **文本输入错误** | 高 | 消息输入框中一次退格删除整个音节，用户需要重新输入被误删的内容 |
| **终端操作异常** | 高 | 终端中退格需要按两次，且第一下会把 jamo 上屏到终端，可能造成意外命令输入 |
| **快捷键失效** | 中 | 初版修复后 Ctrl+Backspace 被扣留，无法执行删除前一个词/行等快捷键 |
| **输入法兼容性风险** | 中 | 韩文输入法确认修复，但拼音、日文及真实 AppKit 环境在初版修复后未立即覆盖 |
| **用户困惑** | 中 | 不同输入场景下退格行为不一致，造成认知负担 |

## 经验教训

### 1. 不要用“组字中是否有 marked text”代替输入法真实应答

`hasMarkedText()` 只反映了 marked text 状态，并不意味着输入法是否会消费当前按键。韩文输入法在文本框中不使用 marked text，却仍然消费 Backspace 来删除一个 jamo。

正确策略是：在输入法可能消费按键的情况下，先扣留按键并交给 `interpretKeyEvents:`，以 `doCommandBySelector:` 的回应作为是否转发给内容的依据。

**行动项**：审查所有 IME 按键路由逻辑，将静态状态判断改为基于输入法应答的转发机制。

### 2. 从上游移植修复时，必须逐条核对本地/分支特有策略

Alma 与上游 MyGo 有一个关键差异：Alma 会把 Ctrl 组合键也交给输入法，以支持 Rime 热键。直接照搬上游“扣留所有 Backspace”的修复，导致 Ctrl+Backspace 被吞掉。

**行动项**：建立上游补丁移植检查清单，明确记录本地分支与上游的差异，并为每个差异添加专门回归测试。

### 3. 输入法行为必须通过可替换测试替身与多场景验证

输入法依赖 macOS AppKit 的真实交互，单元测试难以覆盖。本次通过抽取 `interpretKeys` 变量，在测试中模拟输入法回应；同时增加 `-tags bkreal` 的真实 AppKit 测试，确保按键在真实按键绑定下行为正确。

**行动项**：将输入法交互测试分为“模拟应答单元测试”和“真实 AppKit 回归测试”两层，并纳入 CI 可执行范围。

## 预防措施

### 短期

- [ ] 在 macOS 韩文 2-Set 输入法上手动验证终端与消息框退格行为，确认「한 → 하」与单个 jamo 删除正确
- [ ] 在有图形会话的 CI runner 上启用 `-tags bkreal`，运行 `TestRealBackspace` 真实 AppKit 按键绑定测试
- [ ] 审查 `NSTextInputClient` 相关回调实现，确认 `doCommandBySelector:`、`insertText:`、`setMarkedText:` 均符合 AppKit 输入协议

### 长期

- [ ] 将 `interpretKeys` 等可替换路径扩展为显式接口，降低对包级全局变量的依赖
- [ ] 建立 macOS 输入法兼容性回归矩阵：韩文、日文、中文、Rime 热键、Ctrl 组合键和普通键盘布局都需要覆盖
- [ ] 持续跟踪上游 egoist/mygo 的输入法相关 issue，定期同步修复并记录本地差异

## 相关文档

- `desktop-native/third_party/mygo/internal/darwin/surface.go` - 核心修复：按键扣留、`doCommandBySelector:` 转发、Ctrl 组合键条件
- `desktop-native/third_party/mygo/internal/darwin/surface_input.go` - 可测试的 `interpretKeys` 变量
- `desktop-native/third_party/mygo/internal/darwin/surface_input_test.go` - `TestKoreanBackspace` 与 `TestInputMethodKeys` 测试
- `desktop-native/third_party/mygo/internal/darwin/bk_real_test.go` - 真实 AppKit 按键绑定测试 `TestRealBackspace`
- `postmortem/586-korean-backspace-two-presses-or-whole-syllable.md` - 本次修复附带的简要事故记录
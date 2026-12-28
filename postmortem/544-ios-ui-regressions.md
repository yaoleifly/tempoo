# Postmortem: iOS 界面缺陷修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-544 |
| **严重级别** | P2 - 一般（界面可用性缺陷，无数据安全风险） |
| **影响范围** | iOS / iPadOS Alma 用户：<br>• iOS 26 上内置浏览器关闭/更多按钮命中区域异常<br>• iPad 分栏侧边栏选中对话标题低对比度、不可读<br>• 多处左滑删除按钮颜色错误，可读性/易用性下降 |
| **发生时间** | 2026-12-26（报告并修复）；其中 iPad 选色与删除按钮问题自 2026-12-01 换配色后引入 |
| **持续时间** | 修复提交间隔约 5 分钟；配色回归被发现前已存在约 25 天 |
| **修复 Commits** | 2 个 |

## 事故描述

本次 iOS 界面缺陷包含三个相互独立但同批发现的问题。

**问题一：iOS 26 内置浏览器关闭按钮点击无效。** 用户在 iOS 26 上打开 Alma 内置浏览器后，点击右上角圆形关闭按钮的玻璃区域时，按钮无响应；点击还会穿透到网页本身。更危险的是，某些页面在相同位置有“Open in the app”按钮，用户本想关闭浏览器，却可能误触该按钮。该问题仅在 iOS 26 上出现，iOS 27 模拟器上同一构建表现正常，因此一度难以复现。

**问题二：iPad 分栏侧边栏中选中的对话标题不可读。** 在 iPad 普通分栏模式下，系统默认用 App 强调色填充选中行。由于此前强调色已从蓝色改为石墨灰 / 银色，选中行底色与 Alma 自绘的正文标题颜色几乎一致，浅色外观下呈深灰底深灰字，深色外观下呈银白底白字，用户很难看清当前选中的对话。

**问题三：左滑删除按钮不是红色。** 受外层 `.tint(Theme.accent)` 影响，多处 `role: .destructive` 的左滑删除按钮没有恢复系统默认红色，而是使用强调色。强调色改为石墨灰 / 银色后，删除按钮在浅色外观下几乎为灰色，在深色外观下则是银底白字，视觉上不明确且可读性差。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 03:25 | 修复 iPad 侧边栏选中行可读性，并将 11 处左滑删除按钮补为红色 | `16fe24180` |
| 2026-12-26 03:30 | 修复 iOS 26 内置浏览器 × 点击命中区域与点击穿透问题，并新增回归 UI 测试 | `513543531` |

## 根因分析

### 问题 1: iOS 26 内置浏览器关闭按钮的交互玻璃位于 Button label 内

**文件**: `ios-native/Alma/Markdown/WebBrowserView.swift`

**问题**：
`WebBrowserView` 的圆形按钮将交互玻璃 `floatingChrome(Circle())` 放在 `Button` 的 label 内。在 iOS 26 上，位于 label 内的交互玻璃不参与按钮的命中区域计算，最终只有字形本身的笔画是有效的可点击区域，约 14×14 pt。点击圆形玻璃的其他区域时，触摸事件直接穿透到网页页面。

```swift
// 问题代码
private func circle(_ symbol: String, _ label: LocalizedStringKey, id: String,
                    action: @escaping () -> Void) -> some View {
    Button(action: action) {
        Image(systemName: symbol)
            .font(.body.weight(.semibold))
            .foregroundStyle(Theme.Text.primary)
            .frame(width: 44, height: 44)
            .floatingChrome(Circle())   // 交互玻璃位于 label 内
    }
    .buttonStyle(.plain)
    .accessibilityLabel(label)
    .accessibilityIdentifier(id)
}
```

同样的模式还出现在“更多”按钮中，玻璃也在 label 内。

**修复**：
将玻璃从 label 中移出，改为按钮样式 `.glassButton(.circle)`；label 内只保留字形及其自身尺寸。按钮样式要求比视觉圆形多 5 pt 的布局空间，因此外部再显式固定为 44×44，避免按钮位置内移。对于仍保留 `floatingChrome` 的“更多”按钮，新增 `.contentShape(Circle())` 扩大命中区域。

```swift
// 修复代码
private func circle(_ symbol: String, _ label: LocalizedStringKey, id: String,
                    action: @escaping () -> Void) -> some View {
    // The glass is the button's style, not part of its label: glass in
    // a label let the tap through to the page on iOS 26 (Discord: Cccc).
    Button(action: action) {
        Image(systemName: symbol)
            .font(.body.weight(.semibold))
            .foregroundStyle(Theme.Text.primary)
            .frame(width: 44 - 2 * GlassButton.inset,
                   height: 44 - 2 * GlassButton.inset)
    }
    .glassButton(.circle)
    // The style asks for more room across than the circle it draws.
    .frame(width: 44, height: 44)
    .accessibilityLabel(label)
    .accessibilityIdentifier(id)
}
```

同时新增 `InAppBrowserTapUITests.swift`，在按钮中心的五个不同位置、有无视觉特效、手指滚动 / 长按 / 翻页 / 滚动后等场景下测试点击命中，验证点击不会穿透到页面。

---

### 问题 2: iPad 普通侧边栏选中行由系统用强调色填充，而强调色已接近正文颜色

**文件**: `ios-native/Alma/Threads/ThreadsView.swift`

**问题**：
在 iPad 普通分栏模式下，`rowBackground` 对非卡片、非 Duo 侧边栏且 `split == true` 的情况直接返回 `nil`，把选中行底色交给系统绘制。系统使用 App 强调色填充选中行。自 2026-12-01 配色变更 `1cc445377f` 后，强调色从蓝色改为石墨灰 `#45474E`（浅色外观）和银色 `#C6C8CE`（深色外观），而标题使用的是 Alma 自己的正文颜色，不会自动反白。结果选中行底色与标题颜色几乎相同，用户无法辨认当前选中对话。

```swift
// 问题代码
private func rowBackground(...) -> ThreadListRowBackground? {
    // 普通 iPad 侧边栏直接交给系统绘制，包括选中行
    if !inCard && !duoSidebar(inCard) && split {
        return nil
    }
    let picked = picked ?? (path.first == id)
    return ThreadListRowBackground(
        inCard: inCard,
        cardPicked: highlightCardWhenPicked && picked,
        duoSidebar: duoSidebar(inCard),
        duoPicked: picked
    )
}
```

**修复**：
普通 iPad 侧边栏的非选中行仍交给系统绘制，但选中行改为由 Alma 自己绘制。将原本仅用于 Duo 侧边栏和 Agents 列表的安静底色 `Theme.Surface.composer` 扩展到普通 iPad 选中行，并使用 10 pt 圆角，与 Duo 侧边栏行为保持一致。

```swift
// 修复代码
let picked = picked ?? (path.first == id)
// 普通 iPad 侧边栏非选中行仍交给系统；选中行由我们绘制
if !inCard && !duoSidebar(inCard) && split && !picked {
    return nil
}
return ThreadListRowBackground(
    inCard: inCard,
    cardPicked: highlightCardWhenPicked && picked,
    sidebar: split && !inCard,
    sidebarPicked: picked
)
```

对应地，`ThreadListRowBackground` 的字段从 `duoSidebar / duoPicked` 重构为通用的 `sidebar / sidebarPicked`：

```swift
// 修复后
private struct ThreadListRowBackground: View {
    let inCard: Bool
    let cardPicked: Bool
    let sidebar: Bool
    let sidebarPicked: Bool

    var body: some View {
        if inCard {
            cardPicked ? Theme.Palette.pillHover : Theme.Surface.card
        } else if sidebar {
            if sidebarPicked {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(Theme.Surface.composer)
            } else {
                Color.clear
            }
        } else {
            Color.clear
        }
    }
}
```

---

### 问题 3: 外层 `.tint(Theme.accent)` 覆盖了 `role: .destructive` 的默认红色

**文件**：
- `ios-native/Alma/Threads/ThreadsView.swift`
- `ios-native/Alma/Agents/AgentDockSheet.swift`
- `ios-native/Alma/Artifacts/BrowserLiveView.swift`
- `ios-native/Alma/Boards/BoardsView.swift`
- `ios-native/Alma/Personal/BotsViews.swift`
- `ios-native/Alma/Personal/MemoryView.swift`
- `ios-native/Alma/Settings/ProvidersSettings.swift`
- `ios-native/Alma/Settings/SettingsView.swift`
- `ios-native/Alma/Threads/BackgroundSessionsView.swift`

**问题**：
列表外层存在 `.tint(Theme.accent)`，SwiftUI 中 `role: .destructive` 的左滑按钮在未显式指定颜色时会继承外层 tint，而不会自动恢复系统默认红色。强调色改为石墨灰 / 银色后，删除按钮变成灰色或银底白字，视觉上不再明确表示“破坏性操作”。

```swift
// 问题代码
Button("Delete", systemImage: "trash", role: .destructive) { deleting = card }
// 没有 .tint(...)，实际颜色受外层 .tint(Theme.accent) 影响
```

**修复**：
为所有破坏性左滑按钮和上下文菜单显式指定 `.tint(Theme.Swipe.destructive)`，确保删除 / 移除 / 遗忘 / 丢弃等操作恢复为红色。

```swift
// 修复代码
Button("Delete", systemImage: "trash", role: .destructive) { deleting = card }
    .tint(Theme.Swipe.destructive)
```

修复涉及 11 处遗漏：
- 对话列表左滑删除
- 后台会话删除
- Bot 删除
- Bot 房间删除
- 记忆“Forget”
- 已配对电脑“Forget”
- 供应商删除
- 手动添加的模型删除
- 看板卡片删除
- 浏览记录移除
- 未暂存的改动“Discard”

---

## 复现步骤

### 内置浏览器 × 点击穿透

1. 在 iOS 26 模拟器或真机中打开 Alma，并打开一个包含底部“Open in the app”按钮的网页。
2. 点击内置浏览器右上角 × 按钮的圆形区域，但避开字形本身笔画。
3. 观察：
   - × 没有关闭浏览器；
   - 页面底部的“Open in the app”按钮被点击到，`aria-label` 从 `under` 变为 `pressed`。

### iPad 选中的对话不可读

1. 在 iPad 分栏模式下打开 Alma。
2. 浅色外观下选中一个对话。
3. 观察：选中行整行变成深灰 / 近黑色块，标题颜色与底色几乎相同。
4. 切换到深色外观：选中行变成银白色块，白色标题难以辨认。

### 左滑删除按钮颜色错误

1. 在 iPhone 或 iPad 上左滑对话列表中的任意对话。
2. 观察：删除按钮不是红底白字，而是石墨灰或银底白字。
3. 在浅色与深色外观下均可复现。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `16fe24180` | 修复 iPad 侧边栏选中对话标题可读性，重构选中行背景绘制；为 11 处破坏性左滑按钮显式补充 `.tint(Theme.Swipe.destructive)` |
| `513543531` | 修复 iOS 26 内置浏览器 × 点击穿透：将玻璃从 Button label 移入按钮样式，新增 `contentShape`；新增 `InAppBrowserTapUITests` 和 Viewer 页面点击测试 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **可操作性** | 中 | iOS 26 用户点击内置浏览器关闭按钮时可能完全无响应，或误触网页内容 |
| **可读性** | 中 | iPad 分栏用户无法清楚识别当前选中的对话，深色外观下尤其严重 |
| **视觉可用性** | 中 | 左滑删除按钮不是红色，破坏性操作不够明确，增加误操作风险 |
| **功能误解** | 低 | “× 无效”可能让用户认为浏览器卡死，反复尝试或误点页面按钮 |
| **数据风险** | 无 | 本次问题为界面层缺陷，不影响消息、权限或后端状态 |

## 经验教训

### 1. 不要将可交互装饰 / 玻璃放在 Button label 内

按钮的可见风格应通过 `ButtonStyle` 或显式 `contentShape` 实现。`floatingChrome` 位于 label 内时，iOS 26 下命中区域会缩小到字形本身，按钮看起来是 44×44 的圆，实际可点击区域却远小于此。更危险的是点击会穿透到下层网页。

**行动项**:
- 在代码规范中明确禁止 `floatingChrome` 作为 `Button` label。
- 审查全部 `floatingChrome` 调用，确认按钮类控件使用 `glassButton(…)` 或补充 `contentShape`。
- 将 `InAppBrowserTapUITests` 纳入 iOS 26 模拟器的 CI 测试。

### 2. 修改强调色前，必须审计所有由系统填充强调色的控件

系统在 iPad 侧边栏选中行、`.borderedProminent` 按钮、分段控件、滑动按钮等处会使用 App 强调色填充或着色。强调色从蓝色改为石墨灰 / 银色后，这些控件与正文颜色趋同，导致可读性严重下降。

**行动项**:
- 建立强调色变更清单，包括：iPad 侧边栏选中行、`.borderedProminent` 按钮、分段控件、破坏性左滑按钮。
- 修改强调色后，必须补充 iPad 分栏浅色 / 深色外观下的选中态截图和真机验证。

### 3. `role: .destructive` 不等于系统自动红色，外层 `.tint` 会覆盖它

在 SwiftUI 中，如果外层有 `.tint(Theme.accent)`，左滑破坏性按钮会继承该颜色。单纯依赖 `role: .destructive` 不能保证按钮显示为红色。此次修复前已有 4 处补了红色，但仍有 11 处遗漏。

**行动项**:
- 全库搜索 `role: .destructive`，确认所有破坏性按钮显式指定 `.tint(Theme.Swipe.destructive)`。
- 建立统一的 `SwipeActionButton` 或 `.destructiveSwipeAction()` 组件，避免依赖开发者手动记忆。
- 在代码评审中，将“破坏性按钮是否显式着色”作为检查项。

### 4. UI 测试应验证真实命中区域，而不是仅验证元素存在

“按钮存在”不意味着按钮可以点击。此次新增的 UI 测试在按钮中点的五个不同位置、不同陀螺仪 / 滚动 / 手指位移场景下点击，能有效捕获命中区域问题。

**行动项**:
- 对关键浮动按钮增加多点命中测试。
- 测试矩阵中覆盖视觉特效开启和关闭两种状态。
- 对用户报告的系统版本差异问题，优先在最低受支持系统版本上复现。

## 预防措施

### 短期
- [ ] 全库搜索 `floatingChrome` 出现在 `Button` label 内的情况，并进行修复或改写为 `glassButton`。
- [ ] 全库搜索 `role: .destructive` 的 `swipeActions`，确认均已显式设置 `.tint(Theme.Swipe.destructive)`。
- [ ] 将 `InAppBrowserTapUITests` 和 `ViewerPagesUITests` 加入 iOS 26 与 iOS 27 模拟器 CI。
- [ ] 更新配色回归截图清单：增加 iPad 分栏选中行、左滑删除按钮、浅色与深色外观。

### 长期
- [ ] 建立 App 强调色变更审批与截图审查流程，包含系统绘制控件清单。
- [ ] 开发统一的破坏性滑动操作组件，从源头避免漏写 `.tint`。
- [ ] 考虑引入静态检查或 SwiftLint 自定义规则，禁止交互玻璃出现在按钮 label 中。
- [ ] 构建覆盖最旧与最新 iOS 模拟器的 UI 测试矩阵，尤其是用户报告的平台差异问题。

## 相关文档

- `ios-native/Alma/Markdown/WebBrowserView.swift` - 内置浏览器按钮结构修复，玻璃移出 label。
- `ios-native/AlmaUITests/InAppBrowserTapUITests.swift` - 新增内置浏览器 ×、· 多点和手势命中测试。
- `ios-native/AlmaUITests/ViewerPagesUITests.swift` - 新版 Viewer 页面 × 按钮命中测试。
- `ios-native/Alma/Threads/ThreadsView.swift` - iPad 侧边栏选中行背景重构与左滑删除按钮着色。
- `ios-native/Alma/Agents/AgentDockSheet.swift` - 未暂存改动 Discard 滑动按钮着色。
- `ios-native/Alma/Artifacts/BrowserLiveView.swift` - 浏览记录移除按钮着色。
- `ios-native/Alma/Boards/BoardsView.swift` - 看板卡片删除 / 移动滑动按钮着色。
- `ios-native/Alma/Personal/BotsViews.swift` - Bot 与 Bot 房间删除滑动按钮着色。
- `ios-native/Alma/Personal/MemoryView.swift` - 记忆 Forget 按钮着色。
- `ios-native/Alma/Settings/ProvidersSettings.swift` - 供应商与手动模型删除按钮着色。
- `ios-native/Alma/Settings/SettingsView.swift` - 已配对电脑 Forget 按钮着色。
- `ios-native/Alma/Threads/BackgroundSessionsView.swift` - 后台会话删除按钮着色。
- `postmortem/542-the-picked-chat-could-not-be-read-on-an-ipad.md` - iPad 选中行可读性与左滑按钮颜色的专项记录。
- `postmortem/543-the-browsers-close-let-the-tap-through.md` - iOS 26 内置浏览器 × 点击穿透的专项记录。
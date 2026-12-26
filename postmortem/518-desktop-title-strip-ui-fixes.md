# Postmortem: 桌面端标题栏与POI主题按钮样式修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-518 |
| **严重级别** | P3 - 低 (界面样式与布局问题) |
| **影响范围** | 使用 POI 主题或 retro 主题（macOS）的桌面端用户；标题栏星标、图钉及消息计数显示 |
| **发生时间** | 2026-12-25 ~ 2026-12-25 |
| **持续时间** | 约 0 分钟（同一批次两个修复提交） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故为桌面端原生界面的样式与布局缺陷，涉及 POI 主题按钮样式继承错误、macOS 上 retro 主题标题栏工具被窗口按钮遮挡，以及标题栏星标、图钉与消息计数之间的尺寸和间距问题。用户在使用 POI 主题时，发现“发送”“停止”“回到底部”等按钮仍然保留 Win98 风格的立体斜面（bevel）、阴影和圆角，与 POI 主题设计的扁平化、1px 描边、强调色填充规范严重不符。在 macOS 上使用 retro 主题时，自绘窗口按钮（关闭、最小化、最大化）位于右上角，会覆盖标题栏最右侧工具，导致视觉遮挡和可能的点击失效。此外，标题栏中的星标（收藏）和图钉（固定到侧边栏）按钮尺寸明显小于旁边的工具按钮，消息计数与它们之间几乎没有间隔，界面显得拥挤且不协调。这些都是用户直接可见的界面质量问题，虽然不影响核心功能逻辑，但损害了桌面端整体的视觉一致性和可用性。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-25 17:45 | 修复 POI 主题按钮扁平化样式，以及 macOS 上 retro 主题标题栏工具被窗口按钮遮挡 | `5a969203f` |
| 2026-12-25 17:45 | 修复标题栏星标、图钉尺寸与消息计数间距 | `5b1d8f961` |

## 根因分析

### 问题 1: POI 主题按钮未实现独立的扁平样式，继承了通用 Win98 斜面

**文件**: `desktop-native/internal/app/w3_retro.go`, `desktop-native/internal/app/fa7_retro.go`, `desktop-native/internal/app/chatview_list.go`

**问题**：`w3Button` 是所有 retro 主题按钮的统一绘制函数，但没有针对 POI 主题做特殊分支。POI 主题的设计规范要求按钮扁平、方形、1px 边框、悬停/按下时使用主题强调色填充。由于缺少分支，POI 主题下的按钮继续走 Win98 分支，产生立体斜面（bevel）和阴影，违反了设计规范。同样的缺陷也出现在 `fa7RetroSubmit`（提交按钮）和 `cvScrollButtonInner`（回到底部按钮）中。

**原始代码（节选）**：

```go
// w3_retro.go - w3Button 函数开始部分
sk, t := w3Cur.sk, w3Cur.t
b.NoShadow()
z6rControl(b) // z6: radius 3 under XP and Longhorn
if w3Cur.name == "win98" {
    b.Background(t.surface).Border(0, ui.Transparent)
    gwmRaised(b, t, down)
    ...
}

// fa7_retro.go - fa7RetroSubmit 函数中
ink := w3Button(b, btnOutline, hovered, b.Pressed() && !disabled, fg)
bg = ui.Transparent
if w3Cur.name == "win98" {
    bg = w3Cur.t.surface
}

// chatview_list.go - cvScrollButtonInner 函数中
b.Background(bg).Border(1, border).Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25))
```

**修复**：在 `poi_theme.go` 中新增 `poiChrome.button(hovered, down)` 方法，集中定义 POI 按钮的背景和前景色；在 `w3Button` 入口处增加 POI 分支，直接应用扁平样式；同时在 `fa7RetroSubmit` 和 `cvScrollButtonInner` 中为 POI 主题使用该分支，避免样式泄漏。

**修复代码（节选）**：

```go
// poi_theme.go - 新增方法
// button is a POI button's ground and ink: flat and square inside one 1px
// line, the accent filling it under the pointer (Discord: pseudoyu).
func (o *poiChrome) button(hovered, down bool) (bg, ink ui.Color) {
	switch {
	case down:
		return o.sel.Mix(o.ink, 0.18), o.selFg
	case hovered:
		return o.sel, o.selFg
	}
	return o.t.surface, o.ink
}

// w3_retro.go - w3Button 新增分支
if o := w3Cur.poi; o != nil {
    bg, ink := o.button(hovered, down)
    b.Background(bg).Border(1, t.frame).ForceRadius(0)
    return ink
}

// fa7_retro.go - fa7RetroSubmit 新增分支
if w3Cur.poi != nil {
    // POI's button says its state with the accent, the stop glyph too.
    bg, ink = w3Cur.poi.button(hovered && !disabled, b.Pressed() && !disabled)
    if !disabled {
        fg = ink
    }
    return bg, fg
}

// chatview_list.go - cvScrollButtonInner 改为条件分支
if o := w3Cur.poi; o != nil { // flat and square, the accent on hover
    bg, fg = o.button(hovered, b.Pressed())
    b.Background(bg).Border(1, o.t.frame).ForceRadius(0)
    sc = 1
} else {
    b.Background(bg).Border(1, border).Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25))
}
```

---

### 问题 2: macOS 上 retro 主题窗口按钮遮挡标题栏最右侧工具

**文件**: `desktop-native/internal/app/chatview_crew.go`

**问题**：`titleCornerRight` 函数负责计算标题栏右侧可用的安全空间。当 `gwmBareCorner()` 为真（即 macOS 使用系统原生窗口按钮区域，自绘窗口按钮），且使用 retro 主题时，原代码直接返回 `bare`，未考虑 retro 主题在原窗口按钮位置绘制的按钮簇宽度。这导致标题栏工具被绘制到窗口按钮下方，造成视觉遮挡和点击困难。

**原始代码**：

```go
func (a *App) titleCornerRight(bare float32) float32 {
	if gwmBareCorner() {
		return bare
	}
	return max(bare, 116-a.pc.rightNow)
}
```

**修复**：在 `gwmBareCorner()` 为真时，增加 retro 主题检测。如果当前主题是 retro（通过 `gwmRetroName` 判断），则使用 `max(bare, gwmRetroControlsRoom+4-a.pc.rightNow)` 为右侧预留自绘窗口按钮簇的空间。

**修复代码**：

```go
func (a *App) titleCornerRight(bare float32) float32 {
	if gwmBareCorner() {
		if a.gwmRetroName(gwmDarkNow(a)) == "" {
			return bare
		}
		// A retro theme's cluster is there on macOS too: it lay over the
		// strip's last tools.
		return max(bare, gwmRetroControlsRoom+4-a.pc.rightNow)
	}
	return max(bare, 116-a.pc.rightNow)
}
```

---

### 问题 3: 标题栏星标和图钉未使用工具盒样式，消息计数缺少间距

**文件**: `desktop-native/internal/app/sb_marks.go`, `desktop-native/internal/app/chatview_title.go`

**问题**：标题栏中的星标和图钉按钮直接调用 `sbMarkButton`，该函数是为侧边栏标记设计的，使用较小的图标和尺寸（如 11px），没有应用标题栏工具的盒尺寸（`tbToolW`）、悬停背景和过渡效果。这导致它们与相邻工具（如文件夹按钮）高度不一致，显得不协调。同时，消息计数文本与前面的标记之间没有间隔，因为 `cvMetaCountW` 计算宽度时没有包含左侧的 padding（`cvMetaCountPad`），且文本本身没有设置 margin。

**原始代码（节选）**：

```go
// sb_marks.go - cvMarks 直接调用 sbMarkButton
if _, clicked := sbMarkButton(c, "cv-star", icon, 11, ink, hot, tip); clicked {
    a.sbToggleFavorite(id)
}
...
if _, clicked := sbMarkButton(c, "cv-pin", icon, 11, ink, hot, tip); clicked {
    if pinned {
        a.sbSetPin(id, 0)
    } else {
        ...
    }
}

// chatview_title.go - cvMetaCountW 原返回
return w + d + 2*3 + 2*tbToolGap

// chatview_title.go - cvMeta 中计数文本无 margin
ui.Text(c, cvMetaCountText(n)).FontSize(l.fs).LineHeight(l.lh).
    TextColor(p.MutedForeground).Shrink(0)
```

**修复**：新增 `cvMark` 函数，在标题栏模式下使用 `l.box(b, p, false)` 给按钮应用工具盒样式；提取 `l.box` 方法统一处理悬停背景、尺寸和过渡；增加常量 `cvMetaCountPad = 3`，更新宽度计算，并为计数文本添加左边距。

**修复代码（节选）**：

```go
// chatview_title.go - 新增 box 方法和 cvMetaCountPad 常量
func (l cvMetaLook) box(b ui.Element, p *theme.Palette, words bool) {
	b.Height(tbToolW).Radius(radiusMd).Justify(ui.Center)
	if words {
		b.Padding(0, 6)
	} else {
		b.Width(tbToolW)
	}
	if b.Hovered() {
		b.Background(p.Muted.Alpha(0.7))
	}
	b.Transition(colorFade(hoverDuration))
}

const cvMetaCountPad = 3

// chatview_title.go - cvMetaCountW 更新
return cvMetaCountPad + w + d + 2*3 + 2*tbToolGap

// chatview_title.go - cvMeta 中计数文本增加 margin
count := ui.Text(c, cvMetaCountText(n)).FontSize(l.fs).LineHeight(l.lh).
    TextColor(p.MutedForeground).Shrink(0)
if l.strip {
    count.Margin(0, 0, 0, cvMetaCountPad)
}

// sb_marks.go - 新增 cvMark 函数，cvMarks 改用 a.cvMark
func (a *App) cvMark(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, ink, hot ui.Color, tip string) bool {
	l := a.cvMetaLook()
	if !l.strip {
		_, clicked := sbMarkButton(c, key, icon, 11, ink, hot, tip)
		return clicked
	}
	b := ui.ButtonBase(c.Key(key)).AlignItems(ui.Center).Shrink(0).Label(tip).Tooltip(tip)
	l.box(b, p, false)
	if b.Hovered() {
		ink = hot
	}
	ink = fadeColor(b, fgKey{}, ink, hoverDuration)
	b.Children(func() {
		ui.Icon(c, icon).Size(l.icon, l.icon).TextColor(ink)
	})
	return b.Clicked()
}

// cvMarks 中替换为
if a.cvMark(c, p, "cv-star", icon, ink, hot, tip) {
    a.sbToggleFavorite(id)
}
...
if a.cvMark(c, p, "cv-pin", icon, ink, hot, tip) {
    ...
}
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `5a969203f` | POI 主题按钮扁平化、1px 边框、悬停/按下强调色；macOS retro 主题标题栏工具避开窗口按钮 |
| `5b1d8f961` | 标题栏星标、图钉与工具等大，消息计数与标记间隔清晰 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **界面不一致** | 低 | POI 主题下按钮保持 Win98 斜面样式，与设计规范冲突 |
| **视觉遮挡** | 中 | macOS retro 主题标题栏最右侧工具被窗口按钮叠住，可能无法点击 |
| **可点击区域差异** | 低 | 星标和图钉尺寸小于相邻工具，不易点击 |
| **布局拥挤** | 低 | 消息计数与图标距离过近，影响可读性 |

## 经验教训

### 1. 主题系统需要为每个主题提供完整的控件样式分支

POI 主题作为新的扁平化主题，复用了 retro 主题的通用按钮绘制逻辑，但未在关键入口（`w3Button`、`fa7RetroSubmit`、滚动按钮）添加 POI 分支，导致样式泄漏。应该在主题系统中为每个主题定义完整的样式接口，并在通用绘制函数中统一路由，缺失时回退到安全的默认样式而非继承不匹配的主题。

**行动项**: 审查所有 `w3Cur` 相关分支，确保每个主题都有显式处理，缺失时回退到合理的默认样式而非直接沿用其他主题。

### 2. 平台特定布局需要覆盖所有主题组合

`titleCornerRight` 对 `gwmBareCorner()` 的处理遗漏了 retro 主题的自绘窗口按钮，只考虑了非 retro 的固定宽度 116。macOS 下 retro 主题的窗口按钮是自绘的，其位置与主题相关。平台特定逻辑必须考虑所有主题变量，避免在不同主题组合下出现布局冲突。

**行动项**: 对 macOS 下所有主题组合进行截图对比测试，确保标题栏右侧工具不被系统或自绘窗口按钮遮挡。

### 3. 可复用组件应使用统一的布局辅助函数

星标和图钉直接使用 `sbMarkButton` 绘制，而该函数是侧边栏标记专用，尺寸和悬停效果与标题栏工具不一致。应该为标题栏工具抽象出统一的 `box` 辅助函数，并让所有标题栏按钮（包括标记）复用，避免不同场景的绘制逻辑混用。

**行动项**: 将 `l.box` 推广到所有标题栏内按钮，禁止直接使用侧边栏或其他场景的按钮绘制函数。

## 预防措施

### 短期
- [ ] 添加 POI 主题下所有按钮类型的视觉回归测试（已在 `poi_theme_test.go` 中添加部分测试）
- [ ] 在 macOS 上手动验证所有 retro 主题的标题栏工具与窗口按钮无重叠
- [ ] 增加标题栏星标、图钉与消息计数的 E2E 测试

### 长期
- [ ] 重构主题系统，将按钮、输入框等控件样式定义为每个主题必须实现的接口，从根上避免样式泄漏
- [ ] 建立跨平台/跨主题的自动截图对比流水线，检测布局遮挡和样式不一致
- [ ] 将标题栏布局逻辑集中到独立的布局管理器，统一处理不同平台和主题的右侧预留宽度

## 相关文档

- `desktop-native/internal/app/chatview_crew.go` - 标题栏右侧角计算，macOS retro 主题遮挡修复
- `desktop-native/internal/app/chatview_list.go` - 滚动按钮样式，POI 主题扁平化
- `desktop-native/internal/app/fa7_retro.go` - 提交按钮，POI 主题扁平化分支
- `desktop-native/internal/app/poi_theme.go` - 新增 POI 按钮状态样式方法 `button`
- `desktop-native/internal/app/poi_theme_test.go` - POI 按钮扁平化测试
- `desktop-native/internal/app/w3_retro.go` - 主题按钮统一入口，POI 分支
- `desktop-native/internal/app/chatview_title.go` - 标题栏 meta 布局辅助函数、计数间距
- `desktop-native/internal/app/sb_marks.go` - 标题栏星标/图钉绘制统一
- `desktop-native/internal/app/sb_marks_test.go` - 星标/图钉尺寸与间距测试
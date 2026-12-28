# Postmortem: Legion 功能修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-618 |
| **严重级别** | P1 - 高（Legion 多智能体编排核心流程中断，多端交互失效） |
| **影响范围** | 所有使用 Legion 计划编排、冲突决策、成员提问功能的桌面端、Android、iOS 与 CLI 用户 |
| **发生时间** | 2026-12-26 20:12 ~ 2026-12-26 20:57（+0800） |
| **持续时间** | 约 45 分钟 |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含两个相互独立但都被用户报告为“Legion 卡住”的核心问题：

1. **计划变更后二次 Go 死锁**：用户点击 Go 后操作进入 `battle`，成员已开始工作。当指挥官再次提交计划时，服务端仍然返回 `wait: true`，而 CLI 将 `wait` 解释为“等待用户 Go，期间不要启动任何成员”。但此时阶段仍为 `battle`，桌面端、移动端只会在 `briefing` 阶段渲染 Go 按钮，`Confirm()` 在 `battle` 阶段也不生效。最终指挥官等待用户，用户等待指挥官，操作停滞。同一调用还暴露了数据覆盖问题：重新提交计划会覆盖已有轮次、丢失已完成轮次的时间戳和用户的冲突决策；`go --plan` 按轮次索引查找 briefs，错误地使用了新计划中同一位置而非对应标题的任务简报。

2. **Legion 提问流程失效**：桌面上某些自动关闭的问题仍被计入未决；没有预设选项的问题无法回答；用户在对话中已经回答后，对应提问仍保持打开状态；移动端提问卡片显示在地图下方，用户难以发现。所有这些问题都让用户在面对“Something needs you”时无法继续。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 20:12 | fix(legion): a question that waits for you is on top, can be answered in words, and closes once answered (X: @GoodMan_Lee) | `8a01317cb` |
| 2026-12-26 20:57 | fix(legion): a plan changed after the go carries on instead of waiting for a second one (X: @Gordo_Cheung) | `72508537d` |

## 根因分析

### 问题 1: 重新提交计划后错误要求二次 Go，且阶段状态与等待语义不一致

**文件**: `server-go/internal/legion/core.go`, `server-go/internal/legion/battle.go`, `bin/alma`

**问题**：`Plan()` 只要启用 `ConfirmBrief` 就无条件返回 `wait: true`，没有区分操作是尚未开始、正在等待首次确认，还是已经进入 `battle`。CLI 在收到 `wait` 后直接提示等待用户 Go 并 `return`，但后端阶段仍为 `battle`，所有客户端只在 `briefing` 阶段绘制 Go 按钮，因此用户永远看不到可点击的 Go。

```js
// bin/alma（问题代码）
if (v.wait) {
  console.log('The user is reviewing the briefing. Wait for their go (it comes as a message), then run `alma legion go` again; start nobody meanwhile.');
  return;
}
console.log(v.wait ? 'The user is reviewing the briefing. Wait for their go...' : 'Start round 1: `alma legion round`.');
```

**修复**：引入 `changed` 语义。已开始轮次继续保留，重新提交的计划只改变“接下来做什么”，不再要求二次 Go。CLI 对 `changed` 分支输出下一轮和未决冲突，而不是直接退出。

```js
// bin/alma（修复代码）
if (v.wait) {
  console.log('The user is reviewing the briefing. Wait for their go (it comes as a message), then run `alma legion go` again; start nobody meanwhile.');
  return;
}
if (v.changed) {
  const said = replanned(v, true);
  if (said) console.log(said);
  if (!v.next) process.exit(1);
}
```

服务端新增 `replanned`，用新计划中的同名/同任务匹配已开始轮次，保留其时间戳：

```go
// server-go/internal/legion/battle.go（修复代码）
func replanned(old []*Round, started int, plan []*Round) []*Round {
    started = min(started, len(old))
    out := slices.Clone(old[:started])
    for i := 0; i < started && len(plan) > 0; i++ {
        if !sameRound(out[i], plan[0]) {
            continue
        }
        r := *plan[0]
        r.StartedAt, r.EndedAt = out[i].StartedAt, out[i].EndedAt
        out[i] = &r
        plan = plan[1:]
    }
    return append(out, plan...)
}
```

同时简报文案明确“Go 只请求一次”：

```go
// server-go/internal/legion/core.go（修复后文案）
plan += " ... That go is asked for once: when the plan changes later, file it again and carry on without waiting."
```

---

### 问题 2: `go --plan` 按轮次索引查找成员简报，计划重提后取错轮次

**文件**: `bin/alma`

**问题**：`alma legion go --plan` 按 `o.round - 1` 作为下标从新计划取任务，而不是匹配当前实际启动的轮次。重提计划后，新计划轮次位置可能与已开始轮次不一致，导致成员拿到错误轮次的 `brief`。

```js
// bin/alma（问题代码）
const briefs = new Map();
for (const t of plan?.rounds?.[o.round - 1]?.tasks ?? []) {
  if (t && typeof t.brief === 'string' && t.brief.trim()) {
    briefs.set(String(t.callsign).toLowerCase(), t.brief.trim());
  }
}
```

**修复**：改为按标题查找当前轮次，避免新计划中位置变化导致错配。

```js
// bin/alma（修复代码）
const filed = plan?.rounds?.find(x => String(x?.title ?? '').trim() === o.title);
for (const t of filed?.tasks ?? []) {
  if (t && typeof t.brief === 'string' && t.brief.trim()) {
    briefs.set(String(t.callsign).toLowerCase(), t.brief.trim());
  }
}
```

---

### 问题 3: 冲突选择仅以冲突 ID 为键，重提计划后 ID 重排导致选择丢失或误用

**文件**: `desktop-native/internal/app/lg_battle.go`

**问题**：桌面端把用户对冲突文件的所有权选择存储在以 `cf.ID` 为键的 map 中。计划重提后冲突会被重新编号，同一路径的冲突获得新 ID，旧的键不再匹配；或者不同文件的冲突复用同一 ID，导致选择被错误复用。

```go
// desktop-native/internal/app/lg_battle.go（问题代码）
func lgConflictPick(u *lgOpUI, cf api.LegionConflict) string {
    if ch, ok := u.choices[cf.ID]; ok {
        return ch
    }
    ...
}
```

**修复**：使用 `ID + " " + Path` 作为稳定键，将选择与文件绑定；并在使用前校验选择中的 callsign 是否仍然参与该冲突。

```go
// desktop-native/internal/app/lg_battle.go（修复代码）
func lgConflictKey(cf api.LegionConflict) string { return cf.ID + " " + cf.Path }

func lgConflictPick(u *lgOpUI, cf api.LegionConflict) string {
    if ch, ok := u.choices[lgConflictKey(cf)]; ok {
        if _, who, _ := strings.Cut(ch, ":"); ch == "ignore" || slices.Contains(cf.Callsigns, who) {
            return ch
        }
    }
    ...
}
```

服务端也新增 `keepChoices`，在新计划中为相同路径的冲突保留用户既有选择：

```go
// server-go/internal/legion/battle.go（修复代码）
func keepChoices(old, plan []*Conflict) []*Conflict {
    for _, c := range plan {
        for _, o := range old {
            if o.Path == c.Path && o.Choice != "" && isConflictChoice(o.Choice, c) {
                c.Choice = o.Choice
            }
        }
    }
    return plan
}
```

---

### 问题 4: 移动端阶段模型缺少“待确认”状态，已提交计划无法渲染 Go 入口

**文件**: `android-native/app/src/main/java/me/yetone/alma/legion/LegionModels.kt`

**问题**：Android 的 `LegionSummary.Stage` 只有 `Briefing`、`Round`、`Paused`。当计划已提交、等待用户 Go 时，后端仍处于 `briefing` 阶段但轮次非空；旧逻辑将这种情况显示为 “Briefing”，相关入口未按待确认状态展示，用户缺少明确的 Go 操作。

```kotlin
// LegionModels.kt（问题代码）
enum class Stage { Briefing, Round, Paused }
...
op.briefing -> LegionSummary.Stage.Briefing
...
fun stage(s: LegionSummary): String = when (s.stage) {
    LegionSummary.Stage.Paused -> LegionL.paused
    LegionSummary.Stage.Briefing -> LegionL.briefing
    LegionSummary.Stage.Round -> LegionL.round(s.round)
}
```

**修复**：新增 `ToConfirm` 阶段，当 `rounds` 非空且处于 `briefing` 时识别为“待确认”。

```kotlin
// LegionModels.kt（修复代码）
enum class Stage { Briefing, ToConfirm, Round, Paused }
...
op.briefing -> if (op.rounds.isEmpty()) LegionSummary.Stage.Briefing else LegionSummary.Stage.ToConfirm
...
fun stage(s: LegionSummary): String = when (s.stage) {
    LegionSummary.Stage.Paused -> LegionL.paused
    LegionSummary.Stage.ToConfirm -> LegionL.toConfirm
    LegionSummary.Stage.Briefing -> LegionL.briefing
    LegionSummary.Stage.Round -> LegionL.round(s.round)
}
```

---

### 问题 5: 开放问题未置顶、无自由文本回答入口，且回答后不关闭

**文件**: `android-native/app/src/main/java/me/yetone/alma/legion/LegionModels.kt`, `android-native/app/src/main/java/me/yetone/alma/legion/LegionViews.kt`, `server-go/internal/legion/ops.go`, `server-go/internal/legion/routes.go`

**问题**：Legion 中的提问（asks）生命周期不完整：桌面端会把已自动关闭的问题继续计入未决；没有预设选项的问题没有可供输入的回答路径；用户虽然在对话中口头回答了，但对应的 ask 仍保持 open；移动端提问卡片位于地图之后，用户很难发现。

**修复**：统一多端将开放问题置顶为卡片，提供自由文本输入、发送与关闭按钮；服务端新增回答/关闭入口；CLI 支持 `alma legion answered <id> "<answer>"`。Android 模型区分“谁在问”和“是否可用自由文本回答”：

```kotlin
// LegionModels.kt（修复代码）
fun asker(v: LegionView, ask: LegionAsk): String =
    v.op.members.firstOrNull { it.callsign == ask.from }?.let { titleCase(it.callsign) } ?: LegionL.commander

fun inWords(ask: LegionAsk): Boolean = !ask.auto && (ask.kind.isNullOrEmpty() || ask.kind == "stall")
```

Android 测试覆盖了问题置顶、自由文本回答、关闭以及跳转到对应会话：

```kotlin
// Android 测试中的关键交互（修复代码片段）
assertTrue(top("Run go test ./...?") < top(LegionL.role("rev")))  // 提问在成员列表前显示

rule.onNodeWithTag("legionAskOwn").performTextInput("SQLite, one file")
rule.onNodeWithTag("legionAskSend").performClick()

rule.onNodeWithTag("legionAskClose").performClick()
```

同时增加本地化文案：

```kotlin
// LegionModels.kt（修复代码）
val toConfirm get() = p("To confirm", "待确认", "確認待ち")
val ownWords get() = p("Answer in your own words…", "用你自己的话回答…", "自分の言葉で答える…")
val other get() = p("Other…", "其他…", "その他…")
val answeredInChat get() = p("Already answered in the chat", "已在对话里回答过", "チャットで回答済み")
val send get() = p("Send", "发送", "送信")
```

---

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `8a01317cb` | fix(legion): a question that waits for you is on top, can be answered in words, and closes once answered (X: @GoodMan_Lee) |
| `72508537d` | fix(legion): a plan changed after the go carries on instead of waiting for a second one (X: @Gordo_Cheung) |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **工作流死锁** | 严重 | 用户在 Go 后再次提交计划，指挥官等待二次 Go，但所有客户端都无法提供 Go 按钮 |
| **任务执行错误** | 高 | `go --plan` 按索引匹配轮次，成员可能读取到错误轮次的 brief |
| **决策丢失/误用** | 高 | 冲突选择仅以 ID 为键，重提计划后选择可能丢失或被用于错误文件 |
| **提问无法回答** | 高 | 无预设选项的提问没有自由文本回答入口，操作可能卡住 |
| **已关闭问题仍计未决** | 高 | 自动关闭的问题仍在桌面端计数，误导用户和指挥官 |
| **回答后状态不同步** | 中 | 用户在对话中回答后，对应提问仍显示为 open |
| **移动端可发现性差** | 中 | 提问卡片位于地图下方，Android/iOS 用户难以找到 |
| **阶段显示不准确** | 中 | 移动端缺少 ToConfirm 状态，已提交计划显示为 Briefing，缺少明确下一步 |

## 经验教训

### 1. “等待用户” 必须与用户可执行的入口严格同步

`wait: true` 是一个产品承诺：用户必须能看到并操作被等待的东西。本次事故中，服务端回答了 `wait`，但阶段仍为 `battle`，客户端只在 `briefing` 绘制 Go 按钮。状态机的语义和 UI 入口脱节，导致了互相等待。

**行动项**: 对每个返回 `wait: true` 的响应增加测试，验证客户端存在对应的可操作入口，且阶段、按钮、文案三者一致。

### 2. 可重复提交的数据应使用稳定业务键，合并历史状态而不是覆盖

计划重提时，轮次和冲突被重新编号。代码中依赖轮次数组下标或冲突 ID 作为查找键，导致简报错位和决策丢失。稳定键应该是业务语义（轮次标题/任务内容、文件路径），而不是易变的序列号。

**行动项**: 在 Legion 领域模型中，为轮次、冲突、提问等实体定义稳定键，并增加“重提后保留历史状态”的测试。

### 3. 异步提问需要全生命周期管理

Legion 中的提问不是 UI 提示，而是多智能体工作流的一部分。它需要具备创建、置顶可见、自由文本回答、关闭、与对话回答同步等完整能力。此前只实现了部分 UI，导致“Something needs you”环节用户无路可走。

**行动项**: 为提问增加从服务端到所有客户端的关闭同步，并在文档中明确 `alma legion answered` 命令的使用时机。

## 预防措施

### 短期

- [ ] 为 `Plan()` 在 `battle` 阶段重复提交、`go --plan` 轮次匹配、冲突选择保留增加服务端和 CLI 回归测试
- [ ] 在 Android/iOS/桌面端增加开放问题置顶、回答、关闭的 UI 自动化测试
- [ ] 审查所有 `wait: true` 分支，确保客户端有对应可执行入口
- [ ] 更新 SKILL.md 和用户文档，明确计划变更后不需要二次 Go，以及 `alma legion answered` 用法

### 长期

- [ ] 将 Legion 操作状态机重构为显式阶段/事件模型，避免 `phase` 与 `wait` 语义不一致
- [ ] 统一移动端和桌面端 Legion 卡片/待确认/提问组件，减少三端实现差异
- [ ] 建立跨端 E2E 测试管道，覆盖“提交计划 → Go → 成员工作 → 重提计划 → 继续执行”和“提问 → 回答 → 关闭”完整链路

## 相关文档

- `server-go/internal/legion/battle.go` - 重提计划合并、冲突选择保留、解析计划逻辑
- `server-go/internal/legion/core.go` - 指挥官简报文案，明确 Go 只请求一次
- `server-go/internal/legion/ops.go` / `routes.go` / `watch.go` - 提问回答/关闭接口与监听
- `server-go/internal/legion/legion_test.go` / `watch_test.go` - 服务端测试
- `bin/alma` - CLI `legion go`/`plan`/`answered` 处理，轮次按标题匹配
- `desktop-native/internal/app/lg_battle.go` - 桌面冲突选择稳定键
- `desktop-native/internal/app/lg_battle_test.go` - 冲突选择跟随文件测试
- `desktop-native/internal/api/legion.go` - 桌面端 Legion API 类型
- `desktop-native/internal/i18n/locales/*.json` - 桌面端多语言文案
- `android-native/app/src/main/java/me/yetone/alma/legion/LegionModels.kt` - Android 阶段模型与提问逻辑
- `android-native/app/src/main/java/me/yetone/alma/legion/LegionViews.kt` - Android 提问卡片与输入 UI
- `android-native/app/src/main/java/me/yetone/alma/networking/LegionApi.kt` - Android Legion API
- `android-native/app/src/androidTest/java/me/yetone/alma/legion/LegionAskShotTest.kt` - Android 提问 UI 测试
- `ios-native/Alma/Legion/LegionModel.swift` / `LegionViews.swift` / `Networking/LegionAPI.swift` - iOS 对应实现
- `ios-native/AlmaTests/LegionTests.swift` / `AlmaUITests/LegionAskUITests.swift` - iOS 测试
- `electron/legion/skill.ts` / `electron/skills/bundled/legion/SKILL.md` - Legion 技能文档
- `website/docs-src/features/legion.md` / `website/docs-src/zh/features/legion.md` - 用户文档
- `postmortem/612-a-question-that-could-not-be-found.md` - 提问问题的详细事故记录
- `postmortem/616-a-second-go-nobody-could-give.md` - 二次 Go 死锁的详细事故记录
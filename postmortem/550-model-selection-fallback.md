# Postmortem: 模型选择与回退修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-550 |
| **严重级别** | P2 - 中等（功能可用性与用户配置同步问题） |
| **影响范围** | 1) 使用记忆提取工具模型且该模型持续失败的用户；2) 在 Bot 设置页修改模型或推理力度（effort）但已存在聊天线程的用户 |
| **发生时间** | 2026-12-26（两个修复 commit 当天） |
| **持续时间** | 约 8 分钟（05:02:02 ~ 05:10:15 +0800，从首个修复到末个修复） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故由两个相互独立但同批修复的问题组成。

第一个问题与**记忆提取模型失败后的静默降级**有关。用户可以在设置中为记忆提取指定一个工具模型；当该模型持续拒绝请求（例如返回 403 无访问权限）时，旧的服务端逻辑只是把错误写入日志，随后仍然把这一轮标记为“已提取”。结果就是：记忆功能看起来是开启的，但新的聊天内容永远不会被提取成记忆。更糟的是，桌面端没有任何失败提示，设置页也不会显示“记忆提取失败”的原因。用户可能连续多天都在依赖一个实际已经停摆的记忆系统。

修复后，服务端会先尝试用当前聊天的模型兜底提取一次；如果仍然没有模型读取成功，就保持回合的“未提取”状态，同时通过 `memory_extraction` 事件向客户端推送失败原因、连续失败次数和兜底模型。桌面端在收到事件后只弹出一个一次性 toast，并在 Settings → Memory 的 Memory Tool Model 选择器下方持续显示红色失败面板，直到用户更换模型或下一次提取成功。

第二个问题与 **Bot 模型配置没有同步到已有聊天线程**有关。Bot 的聊天线程在创建时会记录当时的模型和推理力度；此后即使有人在 Bot 设置页把模型从 A 改成 B，聊天线程仍然使用创建时的旧模型。于是 Bot 表面上拥有了新配置，但实际回复仍使用旧模型。修复通过 `OnBotEdited` 回调，在 Bot 模型或 reasoning effort 真正发生变更时，把变更同步到该 Bot 的 DM 线程；而用户在聊天内手动选择的模型仍然优先于 Bot 设置。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-26 05:02:02 | 修复记忆提取模型失败静默问题：失败时回退到聊天模型，未读取成功则保持未提取；桌面端显示 toast 和设置面板提示 | `adaa254b3` |
| 2026-12-26 05:10:15 | 修复 Bot 设置页修改模型/effort 后已有聊天线程未同步的问题；通过 `OnBotEdited` 将变更写入 DM 线程 | `3d75ee334` |

## 根因分析

### 问题 1: 记忆提取失败被服务端当作成功处理，且客户端无失败事件

**文件**: `server-go/internal/memories/extract.go`, `server-go/internal/memories/extracthealth.go`, `desktop-native/internal/app/events.go`

**问题**：记忆提取是一个异步后台任务。旧的服务端提取管线在调用记忆工具模型失败时，错误只进入日志文件，业务层没有把它和“没有可提取的记忆”区分开。也就是说，“提取成功但结果为 0 条记忆”和“模型拒绝请求导致提取失败”在状态上都被标记为已提取。这造成用户无法发现失败，服务端也不会发起用户可见的通知。

同时，桌面端完全没有处理 `memory_extraction` 事件。`events.go` 中的事件分发链里没有对应的入口，`MemoryStats` API 类型中也没有携带失败原因的字段。

**修复**：服务端新增失败健康状态追踪（`extracthealth.go`），当模型连续失败时发送 `memory_extraction` 事件；客户端增加事件分发和 API 类型：

```go
// desktop-native/internal/app/events.go
a.y2OnEvent(ev)   // y2_origin.go: generating_snapshot compacting, typing-indicator state
a.extOnEvent(ev)  // ext_live.go: a bot chat new to the list, with Show External Chats on
a.bdOnEvent(ev)   // bd_api.go: board_changed
a.memExtractOnEvent(ev)
a.lgOnEvent(ev)   // lg_page.go: legion_changed
```

```go
// desktop-native/internal/api/settings_memory.go
type MemoryStats struct {
	// ...
	Activity float64 `json:"activity"`

	// Extraction is there while the model memories are extracted with fails.
	Extraction *MemoryExtraction `json:"extraction"`
}

type MemoryExtraction struct {
	Model   string `json:"model"` // providerId:modelId
	Error   string `json:"error"`
	At      string `json:"at"`
	InARow  int    `json:"inARow"`
	StoodIn string `json:"stoodIn"` // the chat's model, when it did it instead
}
```

### 问题 2: 桌面端没有上下文相关的记忆提取失败 UI

**文件**: `desktop-native/internal/app/memory_notice.go`, `desktop-native/internal/app/settings_memory.go`

**问题**：即便服务端已经上报失败，桌面端的 Memory 设置页也没有展示失败信息。旧 UI 只在 Memory Tool Model 卡片中放了一个模型选择器，下面没有任何错误面板。用户即使在测试或排查时打开设置页，也看不到“当前记忆工具模型连续失败”的信息。

**修复**：在设置页的 Memory Tool Model 选择器下方插入 `a.memExtractPanel(c, p)`，并在 `memFetchStats` 中把服务端下发的 `Extraction` 同步到 `a.memExtract`：

```go
// desktop-native/internal/app/settings_memory.go
a.update(func() {
	if err == nil {
		st.stats = s
		a.memExtract = s.Extraction
		if s.Activity == 0 && st.from != "" {
			a.memSetFrom(st, "")
		}
	}
})
```

```go
// desktop-native/internal/app/memory_notice.go
func (a *App) memExtractPanel(c *ui.Context, p *theme.Palette) {
	e := a.memExtract
	if e == nil {
		return
	}
	if picked := a.sw.str("memory.toolModel"); picked != "" && picked != e.Model {
		return
	}
	title, detail := memExtractText(e)
	memFailPanel(c, p, title, detail, nil)
}
```

面板只有在“当前选择的 memory tool model 正好是失败的那个模型”时才显示；如果用户改选其他模型，面板自动消失。

### 问题 3: Bot 配置变更未同步到已存在的聊天线程

**文件**: `server-go/internal/bots/routes.go`, `server-go/internal/server/botmodel.go`, `server-go/internal/threadshttp/succeed.go`

**问题**：Bot Profile 和 Bot 聊天线程是两份独立数据。聊天线程在创建时会把当时的模型和 reasoning effort 写入 `chat_threads.model` / `chat_threads.reasoning_effort`。之后更新 Bot Profile 只会修改 Bot 记录本身，不会回写已经存在的聊天线程。因此用户在 Bot 设置页修改模型后，Bot 聊天仍继续使用旧的线程模型。

**修复前**：`PUT /api/bots/:id` 只更新 Bot Profile，完全没有通知聊天线程或相关服务：

```go
// server-go/internal/bots/routes.go
patch := parseUpdateBot(m)
bot, err := bots.UpdateBot(r.Context(), router.Param(r, "id"), patch)
if err != nil {
	return writeErr(w, r, err)
}
httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
```

**修复后**：路由先读取 `before`，更新后再触发 `OnBotEdited` 回调：

```go
// server-go/internal/bots/routes.go
patch := parseUpdateBot(m)
before, _ := bots.GetBot(r.Context(), router.Param(r, "id"))
bot, err := bots.UpdateBot(r.Context(), router.Param(r, "id"), patch)
if err != nil {
	return writeErr(w, r, err)
}
if before != nil && bot != nil && deps.OnBotEdited != nil {
	deps.OnBotEdited(r.Context(), before, bot)
}
httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
```

新增的 `botModelToChat` 只同步发生变化的字段：

```go
// server-go/internal/server/botmodel.go
model := modelOf(after)
if model == modelOf(before) {
	model = ""
}
effort := str(after.ReasoningEffort)
if effort == str(before.ReasoningEffort) {
	effort = ""
}
if err := s.botThreads.SetModel(ctx, chat, model, effort); err != nil {
	log.Printf("[bots] %s: its chat stays on its model: %v", after.Slug, err)
}
```

`SetModel` 只更新非空字段，空字符串表示“保持不变”，并像普通 composer 更新模型一样广播 `thread_updated`：

```go
// server-go/internal/threadshttp/succeed.go
func (s *Service) SetModel(ctx context.Context, threadID, model, effort string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	set := jsonx.NewObject()
	if model != "" {
		set.Set("model", model)
	}
	if effort != "" {
		set.Set("reasoningEffort", effort)
	}
	if len(set.Keys()) == 0 {
		return nil
	}
	var row *jsonx.Object
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		row, err = updateRow(tx, threadID, set, true)
		return err
	})
	if err == nil && row != nil && s.ThreadSync != nil {
		s.broadcast(ctx, "thread_updated", row)
	}
	return err
}
```

这个设计明确了一个优先级：用户在聊天内手动选择的模型保持优先；只有当用户在 Bot 设置页修改了模型或 effort，且恰好与聊天线程当前值不同，才会回写线程。

## 复现步骤

### 记忆提取失败静默问题

1. 打开 Settings → Memory，将 Memory Tool Model 设置为一个无权限或会返回 403 的模型。
2. 触发一次需要记忆提取的聊天。
3. 旧行为：聊天照常结束，Memory 设置页没有任何提示，Memory 列表也不会新增记忆；只有服务端日志中有错误。
4. 新行为：桌面端弹出一次 toast，标题为“Memories could not be extracted”，下方显示具体模型和错误；Settings → Memory 的 Memory Tool Model 下持续显示红色失败面板。

### Bot 模型修改不同步问题

1. 创建一个 Bot，设置模型为 A，并与该 Bot 开始 DM 聊天。
2. 打开 Bot 设置页，将模型改为 B，或将 reasoning effort 改为 high。
3. 返回 DM 聊天并发送消息。
4. 旧行为：Bot 仍使用模型 A 回复，用户在聊天内看到的行为与设置页不一致。
5. 新行为：Bot 使用模型 B 回复，并发送 `thread_updated` 事件；如果用户在聊天内手动选择了模型 C，则 C 保持优先。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `adaa254b3` | fix(memory): when the memory model fails, the chat's model extracts, and the app says why (Discord: Freedom) |
| `3d75ee334` | fix(bots): a model chosen on a bot's page is the one its chat goes on with (Discord: aike888) |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **功能静默失效** | 高 | 记忆提取模型持续失败时，记忆功能看似正常，实际不会新增记忆 |
| **用户误导** | 高 | 设置页显示已选模型，但没有任何失败提示，用户无法察觉记忆功能已停摆 |
| **配置不生效** | 高 | Bot 修改模型或 reasoning effort 后，已有 DM 聊天继续使用创建时的旧模型 |
| **用户困惑/信任下降** | 中 | Bot 行为与 Settings 显示不一致，用户可能误判模型能力或认为配置未保存 |
| **排查成本增加** | 中 | 错误只存在于服务端日志中，没有连续失败计数或 UI 提示，问题难以定位 |

## 经验教训

### 1. 异步后台任务必须区分“成功但无结果”和“失败”

**教训**：记忆提取失败被日志记录，但业务状态被标记为已提取。这种静默失败模式可能长期存在而不被发现。

**行动项**: 为所有关键后台任务增加失败状态与连续失败计数，失败时通过事件或可观测性系统暴露给客户端和运维。

### 2. 配置变更必须同步关联资源

**教训**：Bot Profile 和聊天线程是两份独立数据。修改 Bot 设置后，没有同步到已有聊天线程，导致配置和实际行为不一致。这是典型的“配置变更只改了源头，没有同步派生状态/缓存”问题。

**行动项**: 对每条配置项建立“影响哪些下游对象”的清单，并通过回调、事件或统一存储来保证改动即时生效。

### 3. 上下文失败提示能显著降低用户困惑

**教训**：如果只是全局 toast，用户在设置页可能仍然看不到失败原因。将失败面板嵌入到具体的模型选择器下方，并在用户更换模型后自动消失，能帮助用户准确理解问题所在。

**行动项**: 对配置相关的失败状态，在不同 UI 层级提供一致且上下文的展示方式。

## 预防措施

### 短期

- [ ] 为记忆提取失败路径添加集成测试，覆盖 `memory_extraction` 事件、`failing` 状态和 fallback 模型
- [ ] 为 Bot 模型/effort 修改后的聊天线程回写添加回归测试，覆盖已有线程、无线程、用户在聊天内选择模型等场景
- [ ] 审查记忆提取服务端日志，增加连续失败次数指标
- [ ] 手动验证桌面端 toast 和设置面板在失败、恢复、更换模型时的交互
- [ ] 检查其他 Bot 设置项（如 system prompt）是否也需要同步到聊天线程

### 长期

- [ ] 将 Bot Profile 与聊天线程的模型配置统一为单一数据源，避免双写和不同步
- [ ] 建立统一的后台任务“健康状态”上报机制，失败、连续失败、回退信息通过事件推送
- [ ] 添加 E2E 测试覆盖“设置页修改 → 聊天线程生效”和“记忆提取失败 → UI 提示”
- [ ] 为所有设置项变更建立影响分析文档和自动回归测试

## 相关文档

- `server-go/internal/memories/extract.go` - 记忆提取服务端逻辑，增加失败/回退处理
- `server-go/internal/memories/extracthealth.go` - 记忆提取失败健康状态与连续失败追踪
- `server-go/internal/memories/extracthealth_test.go` - 提取失败健康状态测试
- `server-go/internal/memories/memories.go` - 记忆管理
- `server-go/internal/server/server.go` - 服务端发送 `memory_extraction` 事件相关
- `desktop-native/internal/api/settings_memory.go` - `MemoryStats` / `MemoryExtraction` API 类型
- `desktop-native/internal/app/app.go` - App 增加 `memExtract` 状态
- `desktop-native/internal/app/events.go` - 事件分发增加 `a.memExtractOnEvent(ev)`
- `desktop-native/internal/app/memory_notice.go` - 记忆提取失败提示、文本和面板逻辑
- `desktop-native/internal/app/settings_memory.go` - Memory 设置页展示失败面板
- `desktop-native/internal/app/memory_extract_test.go` - 记忆提取失败 Toast 和 Panel 测试
- `desktop-native/internal/i18n/locales/en.json` - 英文文案
- `desktop-native/internal/i18n/locales/ja.json` - 日文文案
- `desktop-native/internal/i18n/locales/ru.json` - 俄文文案
- `desktop-native/internal/i18n/locales/zh.json` - 中文文案
- `shared/locales/en.json` - 共享英文文案
- `shared/locales/ja.json` - 共享日文文案
- `shared/locales/ru.json` - 共享俄文文案
- `shared/locales/zh.json` - 共享中文文案
- `server-go/internal/bots/routes.go` - Bot 更新路由，新增 `OnBotEdited` 回调
- `server-go/internal/bots/memory_routes_test.go` - Bot 路由测试，验证编辑回调
- `server-go/internal/server/botmodel.go` - Bot 模型/effort 同步到聊天线程
- `server-go/internal/server/botmodel_test.go` - Bot 模型同步测试
- `server-go/internal/server/bots.go` - `initBots` 挂载 `OnBotEdited: s.botModelToChat`
- `server-go/internal/threadshttp/succeed.go` - 新增 `SetModel`，更新聊天线程模型/effort
- `postmortem/549-memory-failed-where-nobody-looked.md` - 相关记忆提取失败事故复盘
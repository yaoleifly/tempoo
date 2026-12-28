# Postmortem: 聊天响应路由到正确模型或机器人

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-724 |
| **严重级别** | P2 - 中等（影响功能正确性与用户体验，未造成数据丢失或安全风险） |
| **影响范围** | 1) 主对话忙碌时发送需要工具或追问的用户；2) Bot 房间中使用 @提及指定慢速本地模型 Bot 的用户 |
| **发生时间** | 2026-12-27 ~ 2026-12-28 |
| **持续时间** | 约 1 天 |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含两个相互关联的响应路由缺陷，均导致用户请求未能正确送达能够处理该请求的模型或机器人。

**第一部分：主对话忙碌时的快速回答滞留请求。** 当用户在主对话生成期间发送新消息，系统会先由不带工具的“快速回答”模型生成一句回应，并判断该消息属于 `CHAT`（闲聊）、`WORK`（要做事）还是 `SAME`（与当前正在做的事相同）。原提示词未向该模型说明“你没有工具，但主模型有”，导致它如实回答“我打不开网页”“我没有搜索”等，并要求用户自行提供本可由主模型查找的信息。更严重的是，当用户追问“你自己查啊”时，模型将其判定为 `CHAT`，消息因此不会传递给正在进行的主模型，用户请求被彻底滞留。

**第二部分：Bot 房间中的提及路由与慢速机器人饿死。** 在包含多个 Bot 的房间中，用户通过 `@Bot名` 指定某个 Bot 回答。原逻辑仍将这一明确提及交给工具模型判断意图（超时 8 秒），当本地工具模型响应慢或超时，回退策略是唤醒所有 Bot，导致快速在线模型抢答，而用户指定的慢速本地模型 Bot 尚未开始就被打断。此外，每条用户消息都会先取消所有正在工作的 Bot，再唤醒目标 Bot，导致慢速 Bot 每次被用户新消息打断重新开始，永远无法完成回答（#701）。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-28 00:03 | 修复 Bot 房间 @提及路由、选择性打断与静默判断 | `266a82bdf` |
| 2026-12-28 00:18 | 修复主对话快速回答工具认知与消息滞留 | `e59618638` |

## 根因分析

### 问题 1: 快速回答模型不知晓主模型具备工具，并将追问误判为闲聊

**文件**: `server-go/internal/personal/texts.go`、`electron/personal/policy.ts`

**问题**：快速回答模型被设计为不带工具，仅生成即时回应并分类。但提示词没有明确告知它“只有这句快速回答没有工具，你（Alma）本身在正在进行的回合中是拥有搜索、打开页面、读文件、执行命令等工具的”。因此当用户要求“你自己查”时，模型认为产品整体没有这些能力，如实表达无法完成，并要求用户提供链接等本可自行获取的信息。同时，分类规则将这类追问视为 `CHAT`，因为其表面像是对话，导致消息不进入正在进行的回合，请求被丢弃。此外，旧输出格式仅说明 `WORK` 对应第二个场景、`SAME` 对应第三和第四个场景，并未强调“拿不准时选 WORK”，使得边界案例容易判成 CHAT。

```text
// 问题代码（旧提示词片段）
- If it asks you to do something that needs tools or time (look something up, check, change, send, build, fix anything), react to what they actually said, the way a friend would, and say what you'll check — about this thing, in your own words. ... Do not pretend to have done it or guess the answer.
- Output format: the first line is exactly CHAT, WORK or SAME (WORK only for the second case, SAME only for the third and fourth). Then, from the next line, your reply text as you would send it. Nothing else.
```

**修复**：新增两条明确规则并修改输出格式说明：

```text
// 修复代码（新提示词新增片段）
- Only this quick answer is made without tools. You yourself have them: in the turn in progress you search, open pages, read files and run commands. So never say you can't look something up, open or do something, and never ask the user to send what you could find yourself (a link, a file, a version). When the honest answer would be "I can't do that here", it is work for that turn: WORK. Write no tool call here, only the two parts below.
- If they push back on an answer or tell you to do it yourself ("你自己查啊", "that's not what I asked"), they still want the thing done: WORK, never CHAT. A message judged CHAT is never seen by the turn in progress, so when it could be either, it is WORK.
- Output format: the first line is exactly CHAT, WORK or SAME (CHAT only when the user wants nothing but an answer you already have; SAME only when it is about what you are already doing; WORK for everything else). Then, from the next line, your reply text as you would send it. Nothing else.
```

新提示词明确了“没有工具的只是这句快速回答”，并禁止模型说“我查不了”，同时将用户追问和自我行动要求强制归为 `WORK`。边界案例默认 `WORK`，确保消息能够传递给主模型。

---

### 问题 2: 用户消息先取消所有 Bot 再路由，导致慢速 Bot 饿死

**文件**: `server-go/internal/bots/orchestrator.go`

**问题**：`OnUserMessage` 处理用户在 Bot 房间的消息时，原逻辑先无条件调用 `cancelRoomLanes` 取消所有正在思考的 Bot，并重置整个房间状态，然后再进行路由判断。这意味着每当用户发送一条新消息，所有正在工作的 Bot（包括正在为前一条消息生成回答的 Bot）都会被停止。对于慢速本地模型 Bot，用户以每分钟一条的频率发消息，每次都会让它从头开始，导致它永远无法完成一个回答。

```go
// 问题代码（orchestrator.go 旧版本片段）
if stopped := o.cancelRoomLanes(threadID); stopped > 0 {
    log.Printf("[Room] owner spoke in %s: stopped %d thinking bot(s)", threadID, stopped)
}
if host.IsGenerating(threadID) {
    host.StopGeneration(threadID)
}
o.mu.Lock()
st := o.roomStateLocked(threadID)
st.botTurns = 0
st.spoke = nil
st.humanAt = time.Now()
for _, r := range st.runners {
    r.held = 0
}
o.mu.Unlock()
```

**修复**：先完成路由判断，再根据目标 Bot、消息是否为停止指令、以及每个 Bot 的当前状态，由 `ownerSpokeLocked` 逐个决定哪些 Bot 重新开始、哪些继续完成、哪些停止。这样避免了对所有 Bot 的无差别打断。

```go
// 修复代码（orchestrator.go 新版本片段）
rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), roomRouteTimeout+2*time.Second)
defer cancel()
msg := roomHumanLine(host.RoomLog(rctx, threadID, 8), messageID, text)
only := o.routeRoomMessage(rctx, host, room, members, text, msg)
stop := roomStopRE.MatchString(roomNoMentions(text, members))
o.mu.Lock()
st := o.roomStateLocked(threadID)
st.botTurns = 0
st.spoke = nil
st.humanAt = time.Now()
stopped, kept := o.ownerSpokeLocked(threadID, members, only, stop)
// ... directed 记录 ...
o.mu.Unlock()
o.wakeRoomBots(rctx, room, "", only)
```

---

### 问题 3: `@Bot名` 明确提及仍被路由模型判断，超时回退唤醒全体

**文件**: `server-go/internal/bots/orchestrator.go`（路由逻辑）、`server-go/internal/bots/room_routing_test.go`

**问题**：`routeRoomMessage` 在收到以 `@Bot名` 开头的消息时，仍会调用工具模型判断该消息是否真的只针对该 Bot，超时 8 秒。当本地工具模型响应慢或超时，回退策略是“不确定就唤醒所有人”，于是 `@4` 的消息导致整个房间五个 Bot 全部被唤醒，快速的在线模型 Bot 3 和 Bot 5 抢先回答，而被点名的慢速本地模型 Bot 4 尚未开始便被后续用户消息打断，最终从未回答。实测中本地工具模型超时是常态，使得“不确定唤醒所有人”的回退成为正常路径。

**修复**：以名字开头的消息不再询问工具模型，直接视为点名该 Bot。只有语义可能涉及全体的表述（如 `@4 你们看下`）或名字出现在句中时才继续路由判断。路由超时或无法解析时，回退为唤醒被点名的 Bot，而不是所有人。

```go
// 修复后的路由回退行为（依据 commit 描述及 room_routing_test.go 变更）
// 名字开头的消息直接路由到被点名 Bot；
// 路由结果无法解析时，唤醒被点名 Bot（only 非 nil），而不是全体。
// 测试中相应更新：无法解析路由不再缩小 @all 或“大家看下 @developer 的方案”。
```

---

### 问题 4: Bot 运行状态管理缺失，无法区分“欠用户回答”和“仅与队友交谈”

**文件**: `server-go/internal/bots/room_lanes.go`

**问题**：`roomRunner` 原本没有记录该 Bot 是否欠用户一个回答（`owed`）、当前任务开始时间（`ranAt`）以及因用户新消息而挂起的次数（`ownerHeld`）。因此用户连续发送 `@a` 再 `@b` 时，`a` 被无条件停止，其回答丢失；慢速 Bot 被反复重启。系统缺少针对单个 Bot 运行生命周期的精细控制。

**修复**：新增字段和 `ownerSpokeLocked` 方法，根据以下规则逐 Bot 决定行为：
- 如果该 Bot 还欠用户一个回答，且本次消息并非针对它，则让它继续完成，不再打断。
- 如果本次消息针对它且它刚开始工作（15 秒内），则重新开始并读取新旧两条消息。
- 如果本次消息针对它且已经工作较长时间（超过 15 秒），则让它完成当前回答，之后再读取新消息。
- 明确说“停”或类似指令时，无论工作多久都立即停止。
- “(no output)” 后跟解释文字的回复也被视为静默。

```go
// roomRunner 新增字段（room_lanes.go）
owed, owedNext time.Time   // 欠用户回答的时间，及更新的针对它的消息
ranAt     time.Time        // 当前运行开始时间
ownerHeld int              // 对用户新消息挂起的次数
```

```go
// ownerSpokeLocked 核心逻辑（节选）
for id, r := range st.runners {
    r.held = 0
    forIt, owes := mine(id), !r.owed.IsZero()
    if !forIt && owes {
        // 继续工作
    } else if forIt && time.Since(r.ranAt) < roomRestartWithin {
        // 重新开始
    } else if forIt && time.Since(r.ranAt) >= roomRestartWithin {
        // 完成当前回答
    } else if stop {
        // 立即停止
    }
}
```

---

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `e59618638` | fix(server): a request sent while the main chat is busy goes on to the main model, and the quick answer no longer says it can't (Discord: kars) |
| `266a82bdf` | fix(bots): "@name" in a room wakes that Bot alone, and a slow one gets to answer (X: @starballl) |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **功能失效** | 高 | 用户在主对话忙碌时要求执行工具操作，快速回答错误告知无法执行并要求用户自行提供信息，请求被滞留 |
| **错误分类** | 高 | 用户追问“你自己查”被判定为 CHAT，主模型永远看不到请求，导致多轮重复对话 |
| **错误唤醒** | 中 | Bot 房间中 @提及特定慢速 Bot 时，快速在线 Bot 抢答，点名的 Bot 被饿死 |
| **工作丢失** | 中 | 用户连续向不同 Bot 发消息时，前一个 Bot 的回答被取消且不再唤醒，造成回答丢失 |
| **静默判断误判** | 低 | 以“(no output)”开头并附解释的回复被当作非静默，产生不应有的输出 |

## 经验教训

### 1. 无工具子模型必须明确“自身能力边界”与“产品整体能力”的区别

快速回答模型只承担无工具的轻量回应，但它是产品对外的“嘴”。提示词若未显式区分“你现在没有工具”和“产品本身有工具”，模型会以自身能力代表整个产品，对用户说出“我做不到”，造成功能误解。更严重的是，分类为 `CHAT` 会阻断消息向主模型的传递，因此“拿不准”必须默认流向有能力的 `WORK`。

**行动项**: 对所有仅负责部分能力的子模型提示词进行审查，确保它们明确了解产品整体能力，并设置默认升级路径。

### 2. 回退策略必须与明确信号一致，不能因罕见而选择危险默认

Bot 房间路由中，“不确定就唤醒所有人”在快速路由下是安全的，但在慢速本地模型下成为常态。然而消息以 `@Bot名` 开头已经明确指出了目标，回退策略却违背了文本信号。回退行为应该与文本明确性一致：名字明确则回退到点名对象，而不是扩大范围。

**行动项**: 对所有路由/分发逻辑，检查回退策略是否与输入的明确信号一致，避免“不确定即全部”的模式。

### 3. 取消操作必须精确到实际需要重新开始的个体

原逻辑在用户每次发言时取消所有 Bot，再唤醒指定目标，导致未被提及但正在回答的 Bot 丢失工作。取消是破坏性操作，必须仅作用于那些被要求重新开始的 Bot。系统应该记录每个 Bot 的状态（是否欠用户回答、已运行时长），并基于状态决定继续、重启或停止。

**行动项**: 建立 Bot 运行状态机，在取消或打断前评估每个工作单元的状态，禁止全局无差别取消。

## 预防措施

### 短期

- [ ] 对 `sideReplyPrompt` 和 Bot 路由提示词增加回归测试，覆盖“用户追问要工具”“@提及慢速 Bot”“连续发消息”等场景。
- [ ] 在 `ownerSpokeLocked` 中增加日志，记录每个 Bot 的决策原因（继续/重启/停止），便于观察真实房间行为。
- [ ] 添加对路由回退策略的单元测试，确保路由失败时只唤醒被点名 Bot 或 @all。

### 长期

- [ ] 设计统一的“响应路由”抽象，将主对话快速回答、Bot 房间提及路由统一为同一套基于意图与能力的路由框架，避免各自维护提示词和回退逻辑。
- [ ] 为 Bot 房间引入更细粒度的任务状态管理，支持暂停、恢复、合并用户消息，避免慢速 Bot 被饿死。
- [ ] 对本地工具模型的超时行为进行监控和告警，避免因性能退化导致回退路径成为常态。

## 相关文档

- `server-go/internal/personal/texts.go` - 主对话快速回答提示词（Go 端）
- `electron/personal/policy.ts` - 主对话快速回答提示词（Electron 端）
- `server-go/internal/personal/texts_sidereply_test.go` - 快速回答提示词回归测试
- `server-go/internal/bots/orchestrator.go` - Bot 房间用户消息入口与路由流程
- `server-go/internal/bots/room_lanes.go` - Bot 运行状态管理与 `ownerSpokeLocked` 逻辑
- `server-go/internal/bots/room_group_test.go` - 房间群组测试，含快速时序调整
- `server-go/internal/bots/room_routing_test.go` - 房间路由测试，覆盖回退与 @提及场景
- `server-go/internal/personal/policy.go` - 个人策略（静默判断等）
- `postmortem/718-the-others-answered-first.md` - 关联事故 718 记录
- `postmortem/721-the-quick-answer-kept-the-request-to-itself.md` - 关联事故 721 记录
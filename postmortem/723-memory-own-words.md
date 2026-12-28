# Postmortem: 个人记忆提取与召回使用用户原话

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-723 |
| **严重级别** | P2 - 中等（记忆数据质量与召回准确性问题） |
| **影响范围** | 使用 Alma 个人记忆功能的桌面端与自部署 alma-server 用户；启用「系统通知先进入主对话」的用户；从通知、邮件、Webhook、群聊转线程的用户；使用短消息触发记忆召回的用户 |
| **发生时间** | 2026-12-27 至 2026-12-28（反馈与修复） |
| **持续时间** | 修复跨度约 9 分钟（2026-12-28 00:18:47 ~ 00:28:02）；实际影响时间更长 |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故由两个相互关联的缺陷组成，核心都是系统没有正确识别「用户原话」的边界。

第一个问题发生在 **记忆提取**阶段。当系统通知、邮件、Telegram 或 Webhook 消息被 Alma 自动转成一个独立线程时，这些消息会以 `user` 角色行存储在对话里，例如：

```
[Incoming notification from WeChat — Ski club]

Bo: I moved to Oslo
```

这条消息在对话结构里确实是本轮模型要回答的 `user` 行，但它并不是用户本人说的。然而每轮结束后的记忆提取步骤只认识 `user:` 和 `assistant:` 两种行，看到 `user:` 就认为是用户本人在陈述事实。结果，繁忙 WeChat 群聊里别人的发言被提炼成关于用户本人的记忆，例如系统可能记住「用户搬到了奥斯陆」，而实际上搬家的是群友 Bo。邮件、Telegram 消息和 Webhook 触发的对话也存在同样问题。

第二个问题发生在 **记忆召回**阶段。每轮对话开始前，Alma 会用用户刚发的话去记忆中检索相关内容。`buildAnalysisInputText` 从消息 parts 中拼出「用户说了什么」，但它没有过滤 Alma 主动加给主模型的说明段，例如：

```
[Message sent-at: 2026-12-27 23:37:05 Sun (Asia/Shanghai, UTC+08:00) (= 2026-12-27T15:37:05.000Z); message time is not event/due/completion time.]
```

用户的话越短，这行很长的英文时间说明占比就越大。Discord 用户 T_KMO 反馈，一个简短中文问题的目标记忆检索排名因此从第 2 位掉到第 22 位。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 | Discord 用户 T_KMO 反馈记忆检索文本中混入 `[Message sent-at: …]` 时间行 | - |
| 2026-12-28 00:18 | 修复记忆召回：只用用户原话检索，过滤系统注记 | `17d392b7b` |
| 2026-12-28 00:28 | 修复记忆提取：他人消息不再被记为用户原话 | `3e2f526b1` |

## 根因分析

### 核心问题：系统没有统一的「用户原话」边界

Alma 有两条路径会消费聊天消息：

1. **记忆提取路径**：每轮结束后，读取最近消息，提炼关于用户的事实。
2. **记忆召回与工具分析路径**：每轮开始前，读取用户刚发的消息，检索相关记忆、分析工具调用。

两条路径都错误地把「消息结构中的某些行」直接当成了「用户自己说的话」。

- 在提取路径中，系统用 `role === 'user'` 判断是否用户原话，但 `role` 的语义是「模型本轮要回答谁」，不是「谁写的」。
- 在召回路径中，系统把发给主模型的 `UIMessage.parts` 全部文本段都当成用户输入，而其中混入了 Alma 自己插入的模型说明段。

### 问题 1: 记忆提取把 `user` 角色的他人消息当成用户原话

**文件**: `electron/server.ts`, `server-go/internal/memories/extract.go`, `electron/personal/othersWords.ts`（新增）, Go 端对应 `server-go/internal/threadshttp/memmsgs.go`

**问题**：Alma 会把值得处理的通知、邮件、Webhook 消息放进一个独立线程，并作为该轮的 `user` 行。元数据里其实已经标记了这些消息的来源（`personalRunId`、`webhook`、`personal.kind`），但记忆提取步骤从没读取这些标记。提取时只按 `m.role === 'user'` 过滤，于是把别人的话当成用户原话交给小模型提炼记忆。

**Node 端问题代码**：

```typescript
// electron/server.ts - 修复前
const said = messages
    .slice(-4)
    .filter(m => m.role === 'user')
    .map(m => this.extractTextFromUIMessage(m));

// emit prompt 时
const conversationText = recentMessages
    .map(m => {
        const text = this.extractTextFromUIMessage(m);
        return `${m.role}: ${text}`;
    })
    .join('\n\n');
```

**Go 端问题代码**：

```go
// server-go/internal/memories/extract.go - 修复前
lines := make([]string, len(recent))
for i, m := range recent {
    lines[i] = m.Role + ": " + recentTexts[i]
}

// 用户词收集
if m.Role != "user" {
    continue
}
```

**修复代码**：

新增统一的「他人消息」判定规则：

```typescript
// electron/personal/othersWords.ts
export function isOthersWords(row: OthersRow): boolean {
    const meta = (row.metadata ?? {}) as { personal?: { kind?: unknown } | null; webhook?: unknown; personalRunId?: unknown };
    if (row.message?.role !== 'user') return meta.personal?.kind === 'inbound';
    if (meta.webhook) return true;
    // 用户本人下发的任务也有 personalRunId，需要从文本前缀区分
    return !!meta.personalRunId && firstText(row).startsWith('[Incoming ');
}
```

在记忆提取前先检查本轮回答的是不是他人消息：

```typescript
// electron/server.ts - 修复后
const threadRows = databaseService.getMessagesByThreadId(threadId);
if (answersOthers(threadRows)) {
    console.log("[Memory] Skipping - the turn answered somebody else's message, not the user's");
    return emptyResult;
}
const othersIds = othersMessageIds(threadRows);
```

在提取用户原话时过滤他人消息：

```typescript
const said = messages
    .slice(-4)
    .filter(m => m.role === 'user' && !othersIds.has(m.id))
    .map(m => this.extractTextFromUIMessage(m));
```

构建设置模型提示时，他人消息被标记为 `others:`，并附加强规则，避免被记成用户事实：

```typescript
const conversationText = recentMessages
    .map(m => {
        const text = this.extractTextFromUIMessage(m);
        return `${othersIds.has(m.id) ? 'others' : m.role}: ${text}`;
    })
    .join('\n\n');
const othersHint = recentMessages.some(m => othersIds.has(m.id)) ? OTHERS_HINT : '';
```

Go 端同样修改：

```go
// server-go/internal/memories/extract.go - 修复后
for i := len(messages) - 1; i >= 0; i-- {
    if messages[i].Role != "user" {
        continue
    }
    if messages[i].Others {
        log.Print("[Memory] Skipping - the turn answered somebody else's message, not the user's")
        return nil, nil, nil
    }
    break
}

lines := make([]string, len(recent))
others := false
for i, m := range recent {
    role := m.Role
    if m.Others {
        role, others = "others", true
    }
    lines[i] = role + ": " + recentTexts[i]
}
```

**修复说明**：当某轮回答的是通知、邮件或 Webhook 转来的他人消息时，直接跳过记忆提取；当用户本人在该线程中继续发言时，用户本人说的话仍然正常提取，但线程中的其他行会标记为 `others:`，模型被明确告知这些不是用户的话，不得据其创建或删除记忆。

### 问题 2: 记忆召回检索文本被系统注记污染

**文件**: `electron/analysis-input.ts`, `electron/image-prompt.ts`, `server-go/internal/turnprep/analysisinput.go`

**问题**：发给主模型的消息中，Alma 会在用户原话前加一段独立 text part，写发送时间；如果用户在主对话忙碌时发消息，还会加一段忙时说明。这些是给主模型看的上下文，不属于用户原话。但 `analysis-input.ts` 和 Go 端 `analysisinput.go` 在构建记忆检索输入时，把所有 `text` part 都拼接起来，导致时间行抢占短消息的语义权重。`image-prompt.ts` 原本已有 `MODEL_NOTE` 正则来过滤这些注记，但分析输入路径没有复用这一规则。

**Node 端问题代码**：

```typescript
// electron/analysis-input.ts - 修复前
if (part.type === 'text' && typeof part.text === 'string') {
    texts.push(part.text);
    continue;
}
```

**Go 端问题代码**：

```go
// server-go/internal/turnprep/analysisinput.go - 修复前
if t, isStr := part.Val("text").(string); typ == "text" && isStr {
    texts = append(texts, t)
    continue
}
```

**修复代码**：

Node 端抽出共享的 `isModelNote`，供 `analysis-input.ts` 和 `image-prompt.ts` 使用：

```typescript
// electron/image-prompt.ts
const MODEL_NOTE = /^\[(?:Message sent-at:|This message arrived while you were busy)/;

export function isModelNote(text: string): boolean {
    return MODEL_NOTE.test(text.trimStart());
}
```

```typescript
// electron/analysis-input.ts - 修复后
if (part.type === 'text' && typeof part.text === 'string') {
    if (!isModelNote(part.text)) texts.push(part.text);
    continue;
}
```

Go 端实现相同规则：

```go
// server-go/internal/turnprep/analysisinput.go - 修复后
func isModelNote(text string) bool {
    t := strings.TrimLeftFunc(text, jsonx.IsJSSpace)
    return strings.HasPrefix(t, "[Message sent-at:") || strings.HasPrefix(t, "[This message arrived while you were busy")
}

if t, isStr := part.Val("text").(string); typ == "text" && isStr {
    if !isModelNote(t) {
        texts = append(texts, t)
    }
    continue
}
```

**修复说明**：按 part 逐个判断，只跳过 Alma 主动插入的模型说明段。用户自己写的日期、时间范围，包括写在句首的，都会原样保留。主模型看到的内容不变，发送时间仍存在，只是不再进入记忆召回和分析路由文本。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `17d392b7b` | fix(server): 记忆召回只用用户原话，不再包含 Alma 添加的发送时间行和忙时说明（Discord: T_KMO） |
| `3e2f526b1` | fix(memory): 他人发送的消息不再被记为用户自己的话（X: @0x0000001b） |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **记忆污染** | 高 | 群聊、通知、邮件、Webhook 中他人消息被提取成用户个人事实 |
| **隐私风险** | 中 | 他人的说话内容可能被写入用户长期记忆，形成错误画像 |
| **记忆召回质量下降** | 中 | 短查询的检索文本被长系统时间行稀释，目标记忆从第 2 位跌至第 22 位 |
| **个人化回答偏差** | 中 | 后续模型可能基于错误记忆回答，例如把群友的经历当成用户经历 |
| **用户困惑** | 低 | 用户发现记忆中出现了自己从未说过的事实 |

## 经验教训

### 1. `role` 表示模型该回答谁，不是谁写的

`user` 角色是对话结构概念，不是作者身份。通知、邮件、Webhook、群聊转发都可能以 `user` 行进入线程。任何从聊天内容中学习用户个人特征的代码，都必须显式询问消息作者。

**行动项**: 审查所有 `m.role === 'user'` / `role != "user"` 过滤逻辑，确认是否用于个人记忆或画像提取；如用于此类场景，必须叠加 `Others` / `author` 判断。

### 2. 给模型看的注记必须和用户原话分离

系统注记（如发送时间、忙时说明）是给主模型的上下文，不应进入下游检索、分析、记忆提取等需要「用户原话」的路径。把两类文本放在同一条消息里，增加了所有消费者的误读风险。

**行动项**: 建立单一 `isModelNote` 认识机制，新增任何模型注记时必须同步更新 Node 与 Go 两端并扩展测试；禁止在构建分析输入或用户原话时直接拼接全部 text parts。

### 3. Node 与 Go 实现必须共享语义规则和 fixture

本次两个问题都涉及 Node 和 Go 两套实现。过去 `image-prompt.ts` 有 `MODEL_NOTE` 规则，但 `analysis-input.ts` 没有复用；Go 端记忆提取也缺少 Node 端新增的 `Others` 标记。两套逻辑容易漂移。

**行动项**: 对「用户原话」「模型注记」「他人消息」等关键语义规则，使用共享 JSON fixture 或生成测试，确保 Node 与 Go 输出一致。

## 预防措施

### 短期

- [ ] 审查所有个人记忆和画像路径中的 `role === 'user'` 过滤，确认是否需要叠加 `othersIds` / `Others` 判断
- [ ] 为 `isModelNote` 和 `othersWords` 添加 Node/Go 平行测试，复用 `analysis_input_fixture.json`
- [ ] 为通知、邮件、Webhook 转线程场景添加记忆提取集成测试，确保不生成他人记忆
- [ ] 添加真实记忆库召回排序对比测试，而不只校验检索文本本身

### 长期

- [ ] 在消息模型中引入显式 `author` / `source` 字段，替代从 `role + metadata` 的反向推断
- [ ] 建立统一的「用户原话」语义层，所有记忆提取、记忆召回、工具分析都从该层取数
- [ ] 对系统插桩文本建立注册表，所有 Node/Go 消费者自动过滤，而不是各自维护正则
- [ ] 为记忆相关流水线增加端到端测试，覆盖短期问题从反馈到召回的全链路

## 相关文档

- `electron/personal/othersWords.ts` - Node 端他人消息识别规则与 `OTHERS_HINT`
- `electron/personal/othersWords.test.ts` - Node 端规则测试
- `electron/server.ts` - 桌面端记忆提取逻辑，跳过他人轮并标记 `others:`
- `server-go/internal/memories/extract.go` - Go 端记忆提取、跳过与 `others:` 标记
- `server-go/internal/threadshttp/memmsgs.go` - Go 端他人消息判定与传输
- `server-go/internal/threadshttp/b49.go`, `server-gos/internal/server/server.go` - 记忆提取调用链中的 `Others` 传递
- `electron/analysis-input.ts` - 过滤模型注记，构建用户原话
- `electron/analysis-input.test.ts` - 构建输入测试
- `electron/image-prompt.ts` - `isModelNote` 共享实现
- `server-go/internal/turnprep/analysisinput.go` - Go 端分析输入过滤
- `server-go/internal/turnprep/testdata/analysis_input_fixture.gen.ts` / `.json` - Node/Go 共享 fixture
- `postmortem/722-the-group-chat-spoke-as-the-owner.md` - 问题 1 的补充事后记录
- `postmortem/720-memory-recall-searched-with-the-time-line.md` - 问题 2 的补充事后记录
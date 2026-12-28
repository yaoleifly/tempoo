# Postmortem: 代理错误处理与日志

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-639 |
| **严重级别** | P3 - 一般（敏感信息泄漏风险 / 本地化缺陷） |
| **影响范围** | 所有启用 ACP agent 且产生错误日志的服务端；通过 iOS 通知回复失败的用户 |
| **发生时间** | 2026-12-27 02:21:44 ~ 2026-12-27 02:31:11 +0800 |
| **持续时间** | 约 10 分钟（同一批次修复窗口） |
| **修复 Commits** | 2 个 |

## 事故描述

本次修复涉及两个独立但同批处理的缺陷：

1. **ACP 服务端日志泄漏**：当第三方 agent 的 JSON-RPC 消息解析失败、请求/通知处理失败或认证方法配置不完整时，服务端日志会完整打印原始消息对象、原始文本行或完整认证方法列表。这些内容可能包含用户提示词、文件内容、命令输出、报告文本以及认证方法描述，甚至非 JSON 行中的 `TOKEN=SECRET` 等敏感信息。用户在遇到问题并向开发者提交 bug report 时，往往会原样附带这些日志，导致敏感数据外泄。

2. **iOS 通知回复错误未本地化**：当用户从通知中回复 agent 失败时，代码优先读取自定义 `AgentError` 的 `message` 字段，而不是系统 Foundation 提供的 `localizedDescription`。这导致用户看到英文或未经本地化的后台错误文案，而不是符合手机当前语言的失败原因。

两个缺陷均不属于在线崩溃或服务不可用，但分别涉及隐私/数据最小化和多语言用户体验，因此合并记录为 PM-639。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 02:21 | 修复服务端 ACP 日志：错误日志不再记录 agent 消息正文，只记录消息类型、大小和错误码 | `fd8682bf4` |
| 2026-12-27 02:21 | 修复 iOS 通知回复失败错误信息未本地化 | `c1ca14393` |
| 2026-12-27 02:31 | 两个修复提交入仓库 | — |

## 根因分析

两个问题性质不同，分别属于服务端日志过度记录敏感数据，以及客户端错误文案绕过本地化通道。

### 问题 1: JSON-RPC 错误路径完整记录 agent 消息正文

**文件**: `server-go/ai/acp/jsonrpc.go`

**问题**：`Connection.receive` 在解析失败时直接打印 `trimmed`；`Connection.process` 在请求或通知处理失败时，使用 `jsjson.MarshalString(msg)` 和 `jsjson.MarshalString(err.Object())` 打印完整消息和错误对象。`msg` 中的 `params` 可能包含 prompt、命令、报告、文件内容等用户敏感数据。

```go
// 问题代码
func (c *Connection) receive(r io.Reader) {
    ...
    v, perr := jsjson.DecodeString(trimmed)
    if perr != nil {
        logf("Failed to parse JSON message: %s %v", trimmed, perr)
        continue
    }
    ...
    c.process(msg)
}

func (c *Connection) process(msg *jsjson.Object) {
    ...
    if err != nil {
        logf("Error handling request %s %s", jsjson.MarshalString(msg), jsjson.MarshalString(err.Object()))
        ...
    }
    ...
    if err := c.callNotification(m, params); err != nil {
        logf("Error handling notification %s %s", jsjson.MarshalString(msg), jsjson.MarshalString(err.Object()))
    }
    ...
    default:
        logf("Invalid message %s", jsjson.MarshalString(msg))
}
```

**修复**：将日志改为只记录消息字节数和受限类型信息。`process` 增加 `size` 参数，日志记录截断后的 method 字符串、字节数和错误码，不再记录消息正文和错误对象全文。

```go
// 修复代码
logf("Failed to parse a line from the agent as JSON (%d bytes)", len(trimmed))
...
logf("Invalid message from the agent (%d bytes)", len(trimmed))
...
c.process(msg, len(trimmed))

// process handles one message of size bytes. The log gets what kind of
// message went wrong and how, never what it says: an agent's messages carry
// prompts, commands and reports, and people send their log with a bug report.
func (c *Connection) process(msg *jsjson.Object, size int) {
    ...
    if err != nil {
        logf("Error handling request %.80q (%d bytes): %d", m, size, err.Code)
        ...
    }
    ...
    if err := c.callNotification(m, params); err != nil {
        logf("Error handling notification %.80q (%d bytes): %d", m, size, err.Code)
    }
    ...
    default:
        logf("Invalid message from the agent (%d bytes)", size)
}
```

### 问题 2: Model 派发与认证方法日志打印完整对象

**文件**: `server-go/ai/acp/model.go`

**问题**：`Model.dispatch` 在 `m.stream.handle` 返回错误时，完整打印 `notification` 对象；`connectClient` 未配置 `authMethodId` 时，通过 `prettyJSON(methods)` 打印完整认证方法对象，可能包含第三方 agent 的描述文本。

```go
// 问题代码
if err := m.stream.handle(em, notification); err != nil {
    logf("Error handling notification %s %v", jsjson.MarshalString(notification), err)
}
...
logf("[acp-ai-provider] Warning: No authMethodId specified in config, skipping authentication step. If this is not desired, please set one of the authMethodId in the ACPProviderSettings. %s", prettyJSON(methods))

func prettyJSON(v any) string {
    b, err := jsjson.Marshal(v)
    if err != nil {
        return ""
    }
    var out bytes.Buffer
    if json.Indent(&out, b, "", "  ") != nil {
        return string(b)
    }
    return out.String()
}
```

**修复**：通知处理失败时只记录 `sessionUpdate` 的 kind，并使用 `%.80q` 截断；认证方法警告改为记录 `id` 列表，不再打印完整对象。

```go
// 修复代码
kind := ""
if update, _ := mustGet(notification, "update").(*jsjson.Object); update != nil {
    kind = update.GetString("sessionUpdate")
}
logf("Error handling session update %.80q: %v", kind, err)
...
logf("[acp-ai-provider] Warning: No authMethodId specified in config, skipping authentication step. If this is not desired, please set one of the authMethodId in the ACPProviderSettings. %s", strings.Join(authMethodIDs(methods), ", "))

func authMethodIDs(methods []any) []string {
    ids := make([]string, 0, len(methods))
    for _, v := range methods {
        if o, _ := v.(*jsjson.Object); o != nil {
            ids = append(ids, o.GetString("id"))
        }
    }
    return ids
}
```

### 问题 3: iOS 通知回复失败时优先使用未本地化错误 message

**文件**: `ios-native/Alma/Agents/AgentNotificationActions.swift`

**问题**：`catch` 分支在错误类型为 `AgentError` 时直接返回 `message` 属性，未经 Foundation 本地化，可能显示英文或后台内部文案，不符合用户手机语言。

```swift
// 问题代码
} catch {
    if attempt == 0 { try? await Task.sleep(for: .seconds(1)); continue }
    return Self.couldNotAnswer(info, (error as? AgentError)?.message ?? error.localizedDescription)
}
```

**修复**：统一使用 `error.localizedDescription`，让系统根据当前语言和本地化表生成用户可读的失败原因。

```swift
// 修复代码
} catch {
    if attempt == 0 { try? await Task.sleep(for: .seconds(1)); continue }
    return Self.couldNotAnswer(info, error.localizedDescription)
}
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `fd8682bf4` | 服务端 ACP 日志脱敏：日志只记录消息类型/方法、字节数和错误码；认证方法只记录 ID；新增日志泄漏回归测试 |
| `c1ca14393` | iOS 通知回复失败统一使用 `localizedDescription`，错误原因按手机语言显示 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **敏感信息泄漏** | 中 | bug report 中附加的日志可能包含 prompt、文件内容、命令输出、报告文本或 token |
| **隐私/合规风险** | 中 | 第三方 agent 消息正文进入日志，违反数据最小化原则 |
| **本地化体验缺陷** | 低 | iOS 通知回复失败时显示英文或后台文案，而非系统语言 |
| **日志可读性差** | 低 | 完整 JSON 日志噪音大，难以快速定位失败消息类型和错误码 |
| **排障效率低** | 低 | 无法仅从日志快速提取 method/kind、大小和错误码 |

## 经验教训

### 1. 日志即接口，必须以可能被用户外传为前提

日志会随 bug report 离开用户设备或服务器。错误处理路径中直接 `MarshalString(msg)` 看似方便，但 agent 消息可能包含任意用户内容，导致二次泄漏。日志应视为可被外部访问的接口，只保留可供排障的元数据。

**行动项**: 审查所有 `logf` 调用，禁止直接序列化完整消息体、通知对象、错误对象或第三方输入。

### 2. 第三方输入默认不可信且敏感

ACP agent 消息即使符合 JSON-RPC 结构，其 `params` 内的文本仍可能包含敏感内容。对于来自外部的输入，日志、错误回复、UI 展示都应执行白名单字段控制，而非全量输出。

**行动项**: 在 ACP 边界建立消息日志字段白名单（如 method、size、error code、sessionUpdate kind），并补充回归测试。

### 3. 客户端用户可读错误文案必须经过本地化通道

自定义错误类型可能携带服务端或开发者内部英文文案，不应直接展示给终端用户。`localizedDescription` 或 `LocalizedError` 才是面向用户的正确出口。

**行动项**: 检查所有 catch/错误提示路径，统一使用 `error.localizedDescription` 或显式本地化资源；评审自定义 `Error` 的 `message` 使用场景。

## 预防措施

### 短期

- [ ] 审查 `server-go/ai/acp` 中所有 `logf`，确认不存在完整消息体、通知对象或错误对象输出
- [ ] 保留并扩展 `TestLogKeepsNoMessageText`，覆盖 JSON 解析失败、请求/通知失败、非 JSON 行、认证方法列表等场景
- [ ] 检查 iOS 通知回复及类似错误处理路径，确保最终用户看到的错误信息均来自本地化描述

### 长期

- [ ] 引入结构化日志与日志脱敏框架，统一记录 `kind/method/size/error_code/duration` 等元数据
- [ ] 将 ACP agent 输入标记为不可信输入，进入日志、通知和 UI 前必须显式脱敏或本地化
- [ ] 增加多语言错误提示的自动化测试与本地化 lint 规则

## 相关文档

- `server-go/ai/acp/jsonrpc.go` - 修改 JSON-RPC 接收与处理错误日志，移除完整 JSON 与错误对象输出
- `server-go/ai/acp/model.go` - 修改 Model 派发与认证方法日志，使用 `authMethodIDs` 替代 `prettyJSON`
- `server-go/ai/acp/log_test.go` - 新增日志泄漏回归测试，验证日志不含消息正文
- `ios-native/Alma/Agents/AgentNotificationActions.swift` - 修复通知回复失败错误信息本地化
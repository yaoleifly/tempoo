# 772: Codex 一轮用了 4000 万，用量页只记了 196 万

2026-12-29 · X: @Karmiator · 用量统计（ACP 智能体）

## What happened

通过 ACP 用 Codex 时，一轮里调了很多次工具，用量页记的输入和缓存比 Codex 自己日志里的少得多：1.96M 对 40.22M。输出是对的。

## Cause

ACP 的一轮对话在 Alma 里只有一步，智能体在 `PromptResponse.usage` 里给的是整轮所有请求的总和。上下文指示器要的却是最后一次请求的大小，所以 `withContextUsed` 会把输入按 `usage_update.used` 等比缩小（最早是为了 agy 显示 199% 的问题）。

缩小后的数是这一步唯一的数，用量记录也拿它去写。工具调得越多，差得越远。413 已经写过"上下文多大和花了多少是两个数"，当时改的是 Alma 自己跑的多步对话，ACP 这一路没有查到。

## Fix

- `ai/acp/stream.go`：缩小时把原来的总和放进 `provider.Usage.Spent`。它不进 JSON，步骤、追踪和前端看到的数不变。
- `ai.Usage.Spent()`：有整轮总和就给总和，没有就是它自己。`turnSpend.addSpend` 从这里取数，停止、报错的回合也一样。
- Node 里跑的 ACP 子智能体：总和放在 `raw.acpSpent`，`agentExecutor` 写子智能体用量时用 `acpSpentUsage` 读回来。

## Checks

- Codex（codex-acp 2.18.0）和 Claude Code（claude-agent-acp 0.120.1）的适配器源码：`usage` 都是这一轮的总和，不是整个会话累计的，不会重复计。
- 假智能体发两次 `usage_update` 再给总和：步骤仍是 174,000，`Spent()` 是 2,086,358，步骤的 JSON 里看不到总和。
- `TestTurnSpend` 加了一条 ACP 的回合；Node 侧用真的 `streamText` 跑了一遍。

## Lesson

- 为了显示去改一个数之前，先看还有谁在读它。改动应该加一个字段，不是把原来的数盖掉。
- 同一类问题修过一次，要把所有写同一张表的入口都查一遍，ACP 和子智能体是两个容易漏的。

## Not covered

- 以前的记录补不回来，当时没有存整轮的总和。
- 只报 `usage_update`、不在回复里给 `usage` 的智能体，仍然只能按最后一次请求计。
- 用量按对话、按 MCP 或技能拆开看，现在没有。

# Postmortem: 新 chat 的首条消息多行时，短暂出现两条一模一样的

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-580 |
| **严重级别** | P2（反复出现；看起来像消息被发了两次，最多 20 秒后自己恢复） |
| **影响范围** | iOS / Android herdr 代理聊天：Claude Code 的多行首条消息，或只有图片的首条消息。Desktop 只有“只发图片”这一种 |
| **发现时间** | 2026-12-26（截图：同一条带 6 个 PR 链接的消息上下各一条，“工作中… 0:06”） |

## 现象

在手机上新建一个 Claude Code chat，发一条多行消息。chat 打开后同一条消息出现两次，过一会儿下面那条消失，
看起来像是“有了回复就好了”。

## 排查

会话 JSONL 里这条消息只有一行，所以第二条是手机自己画的“已发送”气泡（`AgentChatModel.sending`），和
[PM-367](./367-herdr-first-message-shown-twice.md) 是同一个东西。但这一行的文字和发出去的不一样：

```
<pasted_content id="cb24">
（原文）
</pasted_content id="cb24">
```

## 根因

Alma 用 bracketed paste 发送，Claude Code 会改写它记下来的文字：

| 发出去的 | 记下来的 |
|---|---|
| 多行或较长的文字 | 外面包一层 `<pasted_content id="…">` |
| 只有图片（上传路径） | 每个路径换成 `[Image #n]` |
| 图片 + 文字 | 路径原样保留 |

撤掉气泡有两条路。流式（`arrived`）配不上时会撤最早的一个，所以没事；整页（`unmatched` /
`herdrUnmatchedSends`）只认文字完全相同，而它比的是带标签的原文。新 chat 的首条消息正好走整页，于是永远
配不上，只能等 20 秒的兜底计时器。界面显示时会去掉标签，所以两条看上去一模一样。

Desktop 的 `chatSendKey` 本来就去掉标签，只是不认 `[Image #n]`。

## 修复

三端用同一种比对方式（iOS `AgentChatModel.normalized`、Android `herdrSendKey`、Desktop `chatSendKey`），
两条路都用它：

- 去掉 `<pasted_content>` 标签；
- 上传路径和 `[Image #n]` 都当成同一个 `[Image]`，张数和位置仍然要对得上，只发图片的消息也不会变成空文字；
- 其他文件路径不动。

Desktop 的整页比对改成和手机一样：只在发送时最后一行之后找，每条用户消息只抵一个气泡。不然图片都写成
`[Image]` 之后，更早的一条纯图片消息会把刚发的那条提前撤掉。

没有给整页比对加“配不上就撤最早的”：还在加载的老 chat 当时也是空的，一条旧消息就会撤掉刚发的。

## 测试

- iOS `AgentChatSendingTests`、Android `HerdrUnmatchedSendsTest`：带标签的首条消息、`[Image #n]`、一张图不等于
  两张图、不同文件不算同一条。
- Desktop `TestChatSendingFirstMessageReworded`、`TestChatSendingSameWordsAsBefore`。

## 教训

- 显示时做的清理，比对时也要做。两边不一致，就会出现“看着一样、代码认为不一样”的重复。
- 拿 agent 记下来的文字和发出去的文字比较时，不能假设它原样记录；先看真实的 transcript。

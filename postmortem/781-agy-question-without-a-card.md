# 781: agy asked a question and no card came up

2026-12-29 · X: @Karmiator · ACP providers (Antigravity), question cards

## What happened

- 在 Alma 里用 Antigravity 对话，agy 调用 `ask_question` 时，界面上没有选项卡，回合一直停在那里。
- 有的版本会出现一张只有「允许 / 拒绝」的卡片，看不到选项。

## Cause

两个原因，叠在一起：

- Alma 声明自己支持提问表单时写的是 `elicitation: {"form": true}`。协议里 `form` 是一个对象（可以是空对象）。社区适配器 `agy-acp` 按对象来判断，`true` 不算，于是退回普通的授权请求，选项就丢了。
- 适配器给「自己填写」单独发一个文本字段，键名是 `q1`、`q2` 这样的编号。Alma 只认带选项的字段，没有选项的问题会被丢掉。
- 另外，agy 自己在 1.6.4 之前也有同样的现象：同一步里既要授权又要提问时，提问会卡住。这一半只能靠升级 agy（`agy update`）。

## Fix

- Go 和 Node 两边都改为 `elicitation: {"form": {}}`。
- 键名是 `q` 加数字的文本字段，按「没有选项、可以自己填」的问题显示。
- 标题和问题文字相同时，只显示一次。

## Checks

- Go：`TestParseElicitationAgyAcp`、`spawn_test.go` 里对声明内容的检查。
- Node：`acp-ask-user-question.test.ts` 新增一组 agy 的用例。
- 用例里的表单按 `agy-acp` 0.5.2 源码里生成的形状写。

## Lesson

- ACP 的能力声明是对象，不是布尔值。对方判断的是「有没有这个对象」，写 `true` 不会报错，只会悄悄走退路。
- 退路看起来能用（有一张授权卡），所以没有人发现真正的表单从来没走到。

## Not covered

- 没有用真实的 agy 登录跑过完整的一轮，只用了适配器源码的形状和单元测试。
- agy 1.6.4 之前自己的卡住问题，Alma 这边没法修。

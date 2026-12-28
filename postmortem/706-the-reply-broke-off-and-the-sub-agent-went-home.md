# 706 · 回复断在半路，子 agent 就收工了

- **日期**：2026-12-27
- **平台**：服务端（所有客户端）
- **反馈**：xiaoyumuxi（Discord，2026-12-27）：「今天基本所有 alma 模式的子 agent 都会出现这种情况」

## 现象

子 agent 读了文件、改了代码，然后没有结论就结束。主 agent 拿到的是：

> The subagent finished without writing a final answer. It ran 10 tool call(s) over 5 step(s)… Finish reason: other. Treat this as an INCOMPLETE result…

主 agent 只好自己检查一遍，或者重新派一个，前面的 token 白花。

## 根因

「other」是 Alma 自己填的默认值：模型的流关掉了，但一直没有给出结束原因。常见情形是上游或中转在模型还在思考的时候断开，连接却是正常关闭的，所以不算读取错误。

- 这一步只有思考，没有文字，也没有工具调用。
- 一个字都没有的流会报 `No output generated`；有过思考的流不会，因为思考也算「有输出」。
- 主对话有自动续跑（`shouldAutoContinue`），子 agent 从来没有，拿到什么就当结论交出去。
- 主对话的续跑也没有认这一种：跑过工具之后断在思考里，这一轮会安静地结束，看上去像是做完了。

## 修复

- `stepBrokeOff`：最后一步的结束原因是「other」、上游没有给原因、没有文字、没有工具调用，就算断在半路。
- 子 agent：用同一份消息把这一步再问一次（前缀没变，缓存照样命中），一次运行最多 3 次。
- 主对话：跑过工具之后断在半路，走已有的自动续跑，一轮最多 3 次。还没做任何事就断的，照旧由 `LLM_EMPTY_STREAM` 整轮重试。
- 有文字但没有结束原因的回复不动：有些中转从来不发结束原因，它们的回复是完整的。

## 验证

- `TestSubagentAsksACutReplyAgain`：断一次后接着跑完，第二次的请求和第一次逐字节相同，工具卡片只有一张；一直断，问 3 次后停；没有结束原因的完整回复只问一次。
- `TestRunAsksABrokenOffReplyAgain`：主对话跑过工具后断开，会接着跑。
- 两个测试在关掉修复后都失败。
- `internal/turns` 全部测试在 Linux 上跑过，只有 `TestPtcMasksSecrets` 失败（那台机器没有 `rg`，与此无关）。

没有验证的：

- 反馈者那边的流为什么会断，还不知道。这里修的是断了以后怎么办，不是断的原因。
- 没有用真实的模型账号试过。

## 教训

- 「没有结束原因」本身就是信号，不要填一个默认值就当作正常结束。
- 主对话有的兜底，子 agent 也要有。给一边加续跑时，看一眼另一边。

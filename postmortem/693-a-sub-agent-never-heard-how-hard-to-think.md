# 693 · 子智能体没听见要想多深

- **日期**：2026-12-27
- **平台**：Alma Server / 桌面端自带的服务端（全部系统）
- **反馈**：watsonldac（Discord，2026-12-27），Task 里写了 `reasoning_effort: "xhigh"`，Antigravity 的子智能体还是 High

## 现象

模型是 ACP 智能体的（Antigravity、Claude Code、Codex 等）。主对话选了 xhigh，日志里有 `[ACP] Session effort: applied "xhigh"`；同一个对话派出去的子智能体，不管是 Task 调用里写了 `reasoning_effort`，还是智能体自己设了思考深度，都按那边的默认深度跑，日志和任务卡片上也看不出来。

## 根因

子智能体有两条路。内置模型的那条会把深度换成厂商参数；ACP 的那条（`agentExecutor.ts` 的 `executeWithACPProvider`）只把模型名交给了 `languageModel(id)`，深度从头到尾没用过，也没有任何提示。

顺带两个同源的问题：

- 模型名交给 `languageModel(id)`，换会话时会走 `session/set_model`，只认配置项的智能体会拒绝。主对话早就不这么做了，这里没跟上。
- 把显示名裁成 id 的那段，主对话给 agy、dsh、pi 留了例外，这里是另抄的一份，没有例外。

## 修复

- `acp-session-model.ts` 新增 `syncAcpSubagentSession`：先设模型，再设深度，和主对话同一套办法；之后因为挂工具而新开的会话也会重新设上。没设成不中断任务，原因写进任务记录和日志。
- `acp-launch.ts` 新增 `acpAgentModelId`，主对话和子智能体共用，删掉抄的那份。
- 任务卡片现在写出 ACP 子智能体的模型和真正生效的深度。
- 智能体自己设的深度跟着它自己的模型走；调用里写明的始终算数。

## 验证

- 新增 5 条单元测试：先模型后深度、挂工具换会话后仍在、没要求就不动、对方不支持或拒绝时有说明且继续、会话还没开时先记着。
- `electron/tools` 等目录整组跑过，10 条失败在没有这次改动的代码上同样失败；类型检查错误数没变。
- 没做：真的用 Antigravity 派一个子智能体来跑。

## 教训

「主对话」和「子智能体」各写一份设置步骤，改了一份就会漏另一份。这类步骤放进一个函数，两边都调它。

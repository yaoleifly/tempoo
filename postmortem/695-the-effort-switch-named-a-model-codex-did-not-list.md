# 695 · 换思考深度，报的却是 Codex 不认识的模型名

- **日期**：2026-12-27
- **平台**：桌面端、iPhone / iPad（安卓端本来就是对的）
- **反馈**：尉迟恭（Discord，2026-12-27），Herdr 里的 Codex 用网关的模型时，换思考深度不生效

## 现象

Codex 配了网关，模型列表里的名字带前缀（例如 `gate-one/gpt-6.3-astra`）。对话跑起来以后，在输入框旁边换思考深度，Codex 那边没有变化。直接换模型是好的。

## 根因

Codex 换深度要连模型一起说：`/model <名字> --reasoning=<深度>`，名字必须是列表里的那个。可对话记录里写的模型名没有网关前缀，桌面端和 iPhone 就拿这个短名字去发命令，Codex 不认识。勾选哪一项时早就会把短名字对到列表里的那一项，发命令的地方没有用上它。

## 修复

- 桌面端 `hdc_picker.go`：可选的深度和发出去的命令都用列表里勾中的那一项；几项都对得上时，先取配置里正在用的那个。
- iPhone `AgentPickerState.listedName`：换深度前同样先对到列表里的名字，对不上才用原名。

## 验证

- 桌面端新增 `hdc_codex_effort_test.go`，在旧代码上失败，改后通过；相关的 `TestHdc(Codex|Model|Picker|Usage)` 等通过。
- iPhone 新增 `testCodexEffortKeepsTheGatewayPrefix`，所在的一组 7 条通过。
- 没做：用真的网关模型在真的 Codex 里换一次。

## 教训

同一个模型有两个名字（记录里的和列表里的）时，显示用哪个都行，发命令只能用列表里的。先对名字，再发。

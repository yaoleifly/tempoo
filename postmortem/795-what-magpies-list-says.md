# 795: What Magpie's list says, and when Alma reads it

2026-12-30 · X: @fuer9981, @T_t__biu · 供应商（Magpie 网关）

## What happened

- 接 Magpie 时，路由组里的 GPT（`auto/gpt-…`）和用网关密钥连的 GPT 走 chat completions，不走 Responses。
- 刚接上 Magpie 的一段时间里，GPT 没有 Fast 按钮，过十来分钟自己又有了。

## Cause

- 模型用哪个接口，只看列表里的 `native_endpoints`。路由组不带这个字段；给密钥调用方的列表是精简过的，也不带。没有就当 chat。
- 列表里的 `service_tiers`、接口、上下文等，只在启动 20 秒后和之后每 10 分钟读一次。新加的供应商要等下一轮。

## Fix

- 供应商是 Magpie、列表没说接口、模型是 OpenAI 自己的名字（不含 `gpt-oss`、不含图像模型）时，用 Responses。Magpie 的 Responses 接口接所有模型。
- Magpie 供应商新建或被改写后 1 秒读它的列表；连着写几次只读一次。别的供应商照旧等下一轮。
- Go 和 Node 两份一起改（`providers/{hints,gatewaylimits,service}.go`、`gateway-model-hints.ts`、`gateway-limits-refresh.ts`）。

## Checks

- 两边的单元测试：各种列表写法对应的接口；写入 Magpie 后立即读、别的供应商不读。

## Lesson

- 「列表没说」和「列表说没有」是两回事，缺字段时要看是谁的列表。
- 定时读的东西，在它的来源刚变时也要读一次。

## Not covered

- Magpie 给密钥调用方的列表不带 `service_tiers`，那时 Alma 仍不显示 Fast，不按名字猜。

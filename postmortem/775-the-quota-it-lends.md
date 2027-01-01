# 775: the quota it lends

2026-12-29 · X: @Gordo_Cheung · desktop, sidebar foot

## What happened

侧边栏底部的 Antigravity 写着 34%，点开看，Gemini 每周只剩 16%，34% 是它附带的 Claude / GPT 额度。用 Gemini 的人看着 34% 干活，快用完了也不知道。有人想看 5 小时的，有人只关心每周的，也没有地方选。

## Cause

`quotaLeft` 对分组的额度取「剩得最多的那组」：理由是活可以换到那组模型上继续。对 Antigravity 不成立：Gemini 是它自己的，Claude / GPT 是附带的，附带的一旦剩得多，就把自己的盖住了。至于显示哪个窗口，只有「最紧的那个」一条规则，没给人选。

## Fix

- Antigravity 看 Gemini 那组；没有 Gemini 组时照旧。
- 面板里每个窗口整行可点，点了就固定到侧边栏，可以选几个；再点一次取消。选了 A 家的窗口，其他家照旧显示。
- 位置不够时，先让出 Alma 自动选的，再让出人选的。原来是从尾巴上砍，自己选的反而会被挤掉。
- 选过的窗口后来不再上报（换了套餐），回到自动。

## Checks

`TestQuotaLeft`（照截图的数字）、`TestQuotaWindowsChosen`、`TestQuotaFit`、`TestQuotaChosen`、`TestQuotaGlance`（真的点面板里的行，看底部），mac 上看了截图。没有拿真实的 Antigravity 账号试。

## Lesson

把几个数压成一个数时，「哪个最好看」和「哪个是他在用的」是两回事。压缩规则要么跟着人在用的走，要么让人能选。

## Not covered

手机的额度页列出全部窗口，没有压成一个数，不用改。

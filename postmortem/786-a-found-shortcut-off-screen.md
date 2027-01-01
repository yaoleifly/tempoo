# 786: 设置里搜到的快捷键，点了看不到

2026-12-29 · X: @OipsAnthony · 桌面端设置

## What happened

- 在设置里搜索一个快捷键，点结果后只打开「快捷键」页，停在顶部，要自己往下找。别的设置项会滚过去并加焦点框。

## Cause

- 别的搜索结果都带着位置（`anchor`），快捷键的结果没有带，那一行也没有登记位置。

## Fix

- 快捷键的结果带上位置，「快捷键」页的每一行用 `a2Mark` 登记（`kbSAnchor`）。

## Checks

- `TestSettingsSearchJumpsToShortcut`：窗口很矮时搜最后一个快捷键，点了之后那一行在可见范围内。
- `TestSettingsSearchShortcutsHaveRows`：能搜到的快捷键，页面上都有对应的行。

## Lesson

- 新加一类搜索结果时，测试要用排在页面最下面的那一项，排在上面的不滚动也能看到。

## Not covered

- 没有。

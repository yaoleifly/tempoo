# 784: 拖进来的 SVG 发不出去

2026-12-29 · X: @JcPu121734 · 桌面端输入框

## What happened

- Windows 上把 `.svg` 拖进输入框，附件失败。

## Cause

- 文件类型只问系统。Windows 的答案来自注册表，装过的软件会改它，同一个后缀在不同电脑上可能不一样。
- 类型是图片时，输入框一定要把它解码成位图。SVG 不是位图，解码失败，整个附件就失败了。
- 在我们的 Windows 测试机上 `.svg` 的类型是对的，所以没有复现出用户那台电脑上的原样情况。上面两点是从代码里确认的。

## Fix

- 常见图片后缀（svg、jpg、png、gif、webp、bmp）由 Alma 自己认，不再问系统（`cmpMediaType`）。
- SVG 不走位图。画不出来的图片，只要有路径，就当普通文件发送，不再报失败。

## Checks

- `TestCmpBitmapLeavesSVGAsDocument`、`TestUndrawablePictureGoesAsDocument`，在 macOS 和 Windows 上都跑过。

## Lesson

- 系统给的文件类型是别人能改的数据，常见类型自己认。
- 「预览不出来」不等于「发不出去」。

## Not covered

- SVG 在输入框里没有缩略图，显示成文件。

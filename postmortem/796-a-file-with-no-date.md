# 796: A finished download that started over

2026-12-30 · X: @Hikamous_desu · 手机下载、文件接口

## What happened

手机上聊天里的文件下载完，再点一次又整个重下。iPhone 和安卓都一样。

## Cause

- 手机只有在能确认本地那份仍然有效时才直接打开，确认靠 `ETag` / `Last-Modified`（792）。
- Herdr 发来的文件走的接口带这两项；Alma 自己聊天里的文件走 `/api/files-abs-binary`，一项都不带。
- 792 只在带校验信息的接口上测了「再点一次」。

## Fix

- 电脑端按文件的大小和修改时间给出 `ETag` 和 `Last-Modified`，认 `If-None-Match`、`If-Modified-Since`（没变就回 304）和 `If-Range`（变了就从头发）。Go 和 Node 两份一致。
- 从远程工作区临时拷来的文件不带：那份拷贝的时间不是文件的时间。

## Checks

- 两边的单元测试：304、变了以后重发、断点续传在文件变了时从头来、远程拷贝不带校验信息。

## Lesson

客户端依赖服务端的某个头时，要在每一个会给它数据的接口上测，不只在写功能时用的那一个。

## Not covered

- 通过 SSH 加进来的电脑上的文件仍会重下。
- 没有在真手机上点过。

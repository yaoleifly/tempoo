# 548: Linux 服务端检查更新只问 GitHub，共用地址时报 403

日期：2026-12-26 · 平台：服务端（Linux） · 反馈：Zhu_Low_Key（Discord）

## 现象

没有界面的 Linux 服务端，设置里检查更新报 `Update check failed: HTTP 403`，隔一会儿又好。

## 根因

`selfupdate` 每 30 分钟问一次 `api.github.com` 的“最新发布”。GitHub 对匿名请求按出口地址计数，一小时 60 次。机房、公司或代理后面很多人共用一个地址，别人用完了额度，我们就拿到 403。桌面端没有这个问题，因为它读的是 `updates.alma.now` 上的 yml。

安装包本来就同时传到 `updates.alma.now`，只是没有一份告诉服务端“最新是哪个版本”的文件。

## 修复

- 发版流程（alma-releases 的 `publish-platform.yml`）：Linux 包传完并核对大小以后，写一份 `latest-server.json`。格式和 GitHub 的发布对象一样，带大小和 sha256，下载地址指向 `updates.alma.now`。已有更新的版本时不覆盖。回滚流程也会把它一起退回去。
- 服务端（Go 和 Node）：先读这份，最多等 10 秒；读不到、不是 JSON 或没有，再问 GitHub。设了 `ALMA_SERVER_UPDATE_URL` 的只问那个地址，和以前一样。
- GitHub 因为次数用完拒绝时，提示写明原因和多久以后再试。

## 教训

- 定时去问的地址，要先看它对匿名请求的次数限制，而且要按“很多人共用一个地址”来算。

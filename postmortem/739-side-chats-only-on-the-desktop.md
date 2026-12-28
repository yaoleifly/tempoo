# 739 · 手机上没有旁聊

- **日期**：2026-12-28
- **平台**：iOS、Android、桌面、服务端
- **反馈**：「为什么 side chat 功能在手机端没有」

## 现象

旁聊（在主聊天或智能体会话旁边随口问一句，不打断它）只有桌面有。iPhone 和 Android 上没有入口。桌面开过的旁聊
在手机上要么像一条普通聊天，带着整段复制过来的历史；要么（旁边是智能体会话的）根本看不到。

## 根因

- 做旁聊时只做了桌面，没有同时排手机，也没有记下「手机还缺」。
- 一条聊天是谁的旁聊、前面多少条是复制来的、能不能执行命令，这三样只存在那台桌面本地的文件里。手机就算有
  页面，也认不出哪条是旁聊。

## 修复

- 记录放到服务端：`metadata.side = {parent, base, run}`，`GET /api/side-chats?parent=…` 列出来（Go
  `internal/sidechat`、`internal/threadshttp/sidechats.go`；Node 的分支接口写同样的标记）。
- 桌面读写同一份（`ux34_side_sync.go`）。以前开过的旁聊，连上服务端后补写一次。
- iOS（`Chat/SideChat.swift`、`SideChatPage.swift`）和 Android（`chat/SideChat.kt`、`SideChatPage.kt`）：
  `/side`、`/btw`、菜单、选中一段文字提问、带回主聊天、「允许执行命令」开关。
- 服务端是旧版时没有这个接口（404），手机当作还没有旁聊，照样能新开。

## 验证

- 契约测试 `ct_side_chat_test.go` 照手机的顺序把真的服务端走一遍：开分支、列出来、限制工具提问、拨开关。
- iOS `SideChatTests`、`SideChatUITests`（浅色英文、深色中文各一遍）；Android `SideChatTest`、
  `SideChatFlowTest`；桌面 `ux34_side_sync_test.go`；服务端 `sidechat_test.go`。

## 没有做完的

- 旁边是**第二台**电脑上的智能体时，手机和桌面给那台电脑的编号可能不同，两边开的旁聊互相看不到。

## 教训

- 桌面加了功能，当轮就要写清手机做不做；不做也要留下记录。
- 只要一份状态别的客户端也用得上，就放在服务端，不放在某一台的本地文件里。
- 手写的假服务端会把字段放错位置（这次两处：`activePath`、`optimisticId`），界面测试照样能过。接口的形状要用
  真的服务端测一遍。

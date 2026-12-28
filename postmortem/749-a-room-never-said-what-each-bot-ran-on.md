# 749: Room 里看不出每个 bot 跑在哪个 harness 上

日期：2026-12-28 · 平台：桌面端、iOS、Android、Go 服务端 · 反馈：X @ycyc0421、@Tom75921632

## 现象

Room 里的气泡只写 bot 的名字。一个 bot 可能跑在 Claude Code 上，另一个跑在 Alma 自己的循环上，工具、权限、说话方式都不一样，但看回复分不出来。成员条、bot 列表、设置页同样只写模型名，不写 harness。

截图时还发现一处：没设头像的 bot，在桌面端 Room 的成员条上是一张脸，在气泡旁是另一张脸。

## 根因

- 服务端存回复时，`botAuthor` 里只有是谁说的，没有用什么写的。客户端想显示也没有数据；拿 bot 当前的设置去猜，换过模型后旧回复就全标错了。
- 几何头像由种子算出来。成员条用 slug 做种子，气泡用的是 bot 的 id。

## 修复

- 服务端在写回复的那一刻把 `model`、`modelName`、`harness` 记进 `botAuthor`（`server-go/internal/server/botran.go`）。旧回复没有这些字段，就不显示，不去猜。
- 三端同一条规则：写成 "harness · 模型"，例如 "Claude Code · Opus 5.6"。harness 与 bot 同名时只写模型；没有模型名时只写 harness；模型已经不在列表里时只写它的名字。
- 气泡标的是"这条回复实际用的"，成员条、bot 列表、设置页标的是"下一轮会用的"：bot 自己的模型，其次是它所在对话的，最后是默认的。
- 桌面端气泡的头像改用 slug 做种子。

## 验证

- 服务端 `botran_test.go`、`room_quiet_test.go`；桌面端 `bots_ran_test.go`、`bots_routines_test.go`；iOS `BotIMStreamTests`、`BotRoomModelsTests`；Android `BotIMChatTest`、`BotRoomModelsTest`、`BotIMActionsShotTest`。
- 三端浅色、深色截图都看过，长名字会截断，不会把名字挤掉。

## 教训

- 一条记录"当时是怎样"的信息，要在当时写下来。事后从当前设置反推，设置一改就错。
- 同一个 bot 的脸只能有一个种子，新加画头像的地方要用 slug。

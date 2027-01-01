# 773: 群里按了停止，还有一个 Bot 照样开始说话

2026-12-29 · CI（新加的 Go server 任务第一次跑就红了）· 群聊

## What happened

`TestRoomContextPointsToTheWholeHistoryForWhenItIsNeeded` 收尾时报 "room bots still running after the test"。日志里 alma 和 designer 都停了，developer 却在停止之后才打出 "thinking"。

## Cause

成员被唤醒时先等一个很短的定时器，到点再开始。停止的时候调用 `timer.Stop()`，把 `r.timer` 清空。但 `Stop` 拦不住已经触发、正在等 `o.mu` 的回调：停止一放锁，它就接着往下跑，而且拿的是全新的 context，没有人再去取消它。

还有第二个空档：`runRunner` 先设 `busy`，放锁，再加锁存 `cancel`。停止落在中间，看到的 `cancel` 是空的，什么都没停。

两个窗口都很小，平时几乎碰不到，机器一忙就会出现。限流后推迟的重试（`r.retry`）写法一样，也有这个问题。

## Fix

- 回调先看 `r.timer`（重试看 `r.retry`）还在不在，不在就说明这次唤醒已经被收走，直接返回。
- 从决定运行到存好 `cancel`，全程不放锁。
- 移出成员时也把两个定时器清空，免得重试把刚移走的成员又建回来。

## Checks

- `TestRoomStopTakesAFiredWakeAway`：先唤醒，再停止，然后替定时器调一次回调，Bot 不能运行；没人停过的唤醒照常运行。
- bots 包全过；原来失败的测试在 1 核和 2 核下各重复 60 次，没有再失败。

## Lesson

- `time.AfterFunc` 的 `Stop` 返回 false 时回调已经在路上了。回调里要能认出自己是不是已经作废。
- 偶发的红测试先当成真问题看。这次"测试没收干净"就是用户按停止时会遇到的事。

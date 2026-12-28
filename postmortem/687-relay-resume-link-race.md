# Postmortem: Relay 休眠恢复链接竞态问题

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-687 |
| **严重级别** | P1 - 高（核心连接恢复路径不可靠，用户可见延迟严重） |
| **影响范围** | 所有在手机休眠后回到应用、并通过 Relay 中继连接的 Android/iOS 用户。网络切换、代理应用、弱网等中继链路不稳定的场景尤其明显 |
| **发生时间** | 2026-12-27 |
| **持续时间** | 约 17 分钟（修复窗口：14:45:07 ~ 15:01:57 +0800；缺陷本身可能在恢复路径引入后长期存在） |
| **修复 Commits** | 2 个 |

## 事故描述

当用户让手机休眠后再次回到应用时，Relay 隧道需要判断旧的 WebSocket 链路是否仍然可用。旧实现按顺序执行多个超时等待：先等待中继响应最多 5 秒；若中继有响应，还要等待 Mac 响应最多 6 秒；只有旧链路被确认失败后，才开始拨打新链路，而新链路建立最多再花 20 秒。

因此，用户回到应用后可能出现一个非常明显的“假恢复”：界面已经回到前台，但隧道实际不可用，最长需要等待 `5s + 6s + 20s`，约 31 秒。更严重的是，手机休眠前已经到达但尚未被处理的帧，会在唤醒后被读取并更新 `lastProgress`，使旧逻辑错误地认为链路仍然活跃。于是已经死亡的 Relay 链路会被继续保留，消息完全不通，用户可能需要手动点击重试，甚至重启应用才能恢复。

本次修复将“旧链路检查”和“新链路拨号”改为并行竞态执行：中继与 Mac 被同时询问，不再串行等待；已经开始、但尚未完成的拨号会转交给下一次 `connect()` 复用；同时将中继拨号尝试从 2 次增加到 3 次。两次提交覆盖 Android 与 iOS，并补充了单元测试和集成测试。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 14:45:07 | 主要修复：恢复检查与新链路拨号并行执行，进行中的恢复拨号可被下一次 connect 复用，中继拨号尝试从 2 次增加到 3 次；Android/iOS 同步修改 | `64c99d641` |
| 2026-12-27 15:01:57 | 补充修复：休眠前残留帧不再被当作链路存活证据，新增 `stillBusy` 与 `macAnswers`，并增加 Android 集成测试 `ResumeTunnelTest` | `98f10a662` |

## 根因分析

### 核心问题：恢复路径串行等待，多个超时叠加

旧 `checkAlive` 的恢复流程是顺序的：先确认旧链路是否死亡，再开始新链路拨号。手机休眠后的网络套接字往往不会给出明确的关闭信号，而是“无声死亡”。旧实现因此把一个可能已经死亡的链路，当成必须等待到超时结束的对象。

#### 问题 1：恢复检查与新链路拨号串行执行

**文件**: `android-native/app/src/main/java/me/yetone/alma/relay/RelayTunnel.kt`、`ios-native/Alma/Relay/RelayTunnel.swift`

**问题**：旧 `checkAlive` 按顺序执行以下逻辑：

1. `ping(ws, 5_000)` 等待中继 pong，最多 5 秒。
2. 如果中继响应，再 `reachesMac(6_000)` 等待 Mac 响应，最多 6 秒。
3. 只有明确失败后才通过下一次 `connect()` 触发 `dial()`，新链路建立最多再 20 秒。

这意味着最坏情况下，用户在旧链路已死时回到应用，要等 5 秒 + 6 秒 + 20 秒，约 31 秒才能恢复连接。

旧逻辑可以简化为：

```kotlin
// 旧逻辑：恢复时先检查旧链路，再拨号
val alive = ping(ws, if (direct) DIRECT_RESUME_PING_TIMEOUT else 5_000)
if (!alive && !isBusy(pinged)) {
    fail("Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, "no pong ...")
}
if (!direct && !uploading && !reachesMac(6_000)) {
    fail("The computer stopped answering through the relay", LinkDropCause.ResumeCheck, "the relay answered, the Mac did not in 6s after resume")
}
// 只有 fail -> teardown -> 下一次 connect 才会 dial()
```

**修复**：对中继恢复路径改用 `ResumeRace.run()`，让“证明旧链路存活”和“拨打新链路”并行执行。新链路先就绪就直接安装新链路，不再被旧链路超时阻塞。

```kotlin
private suspend fun checkRelayAlive(ws: TunnelLink, url: URI, myEpoch: Int, pinged: Long) {
    dropResumeDial()
    val away = AppPresence.lastAway
    var mine: Deferred<Link>? = null
    val outcome = try {
        ResumeRace.run(
            headStartMs = ResumeRace.headStart(away),
            prove = { silenceAfterResume(ws, pinged) },
            dial = {
                Log.relay.info("resume: back after ${away / 1000}s, the relay link has not answered yet; dialing a new one beside it")
                startDial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null).also {
                    mine = it
                    if (epoch == myEpoch) resumeDial = it else it.cancel()
                }
            },
        )
    } catch (e: CancellationException) {
        if (epoch == myEpoch && resumeDial === mine) dropResumeDial()
        throw e
    }
    if (epoch != myEpoch) return
    when (outcome) {
        ResumeOutcome.Alive -> {
            dropResumeDial()
            aliveAfterResume()
        }
        is ResumeOutcome.Dead -> fail("Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, outcome.why)
        is ResumeOutcome.Fresh -> {
            if (resumeDial !== mine) return
            if (stillBusy(pinged)) {
                dropResumeDial()
                return aliveAfterResume()
            }
            Log.relay.info("resume: a new relay link was ready in ${now() - pinged}ms, before the old one answered")
            resumeDial = null
            routeSwitch.mark(ROUTE_SWITCH_WINDOW)
            teardown(ROUTE_SWITCH_REASON, LinkDropCause.ResumeCheck, "no answer in ${now() - pinged}ms after resume, and a new relay link was ready")
            install(outcome.link)
        }
    }
}
```

同时，`silenceAfterResume` 在同一个 `coroutineScope` 中同时发起中继 ping 和 Mac 健康检查，而不是先等中继再等 Mac：

```kotlin
private suspend fun silenceAfterResume(ws: TunnelLink, pinged: Long): String? {
    if (ws.closed) return "the socket was closed on resume"
    return coroutineScope {
        val mac = async { uploading || macAnswers(6_000) }
        if (!ping(ws, 5_000) && !stillBusy(pinged)) {
            mac.cancel()
            "no pong in ${now() - pinged}ms after resume"
        } else if (mac.await() || uploading || stillBusy(pinged)) {
            null
        } else {
            "the relay answered, the Mac did not in 6s after resume"
        }
    }
}
```

#### 问题 2：进行中的恢复拨号未跨连接复用

**文件**: `android-native/app/src/main/java/me/yetone/alma/relay/RelayTunnel.kt`

**问题**：恢复竞态中启动的新拨号是一个异步任务。旧实现中没有保存这个任务。即使新拨号已经接近完成，旧链路一旦失败，下一次 `connect()` 仍会重新开始一个 `dial()`，已经消耗的握手等待时间完全浪费。

旧 `connectRelay` 拨号路径直接调用 `dial(...)`：

```kotlin
return dial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null).also {
    Log.relay.info("route: relay ${url.host}${if (url.port > 0) ":${url.port}" else ""} in ${now() - started}ms (rtt ${it.rttMs}ms)")
}
```

旧 `fail` 路径也没有复用逻辑：

```kotlin
teardown(reason, cause, detail)
```

**修复**：将 `dial()` 拆成 `startDial()` 和 `awaitDial()`，并引入 `resumeDial` 字段保存恢复期间已经开始但尚未结束的拨号。下一次 `connect()` 优先 `awaitDial()` 这个已存在的任务，避免重复等待。

```kotlin
val begun = resumeDial?.takeIf { it.isActive || ResumeRace.up(it) != null }
resumeDial = null
val link = if (begun != null) awaitDial(begun) else dial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null)
return link.also {
    Log.relay.info("route: relay ${url.host}${if (url.port > 0) ":${url.port}" else ""} in ${now() - started}ms (rtt ${it.rttMs}ms)")
}
```

旧链路失败时，如果已有恢复拨号正在进行，则把它转交给新的 `connect()`：

```kotlin
val begun = resumeDial.takeIf { state == TunnelState.Ready }
if (begun != null) resumeDial = null
teardown(reason, cause, detail)
if (begun != null) {
    resumeDial = begun
    scope.launch { runCatching { connect() } }
}
```

`dial()` 的重构使拨号任务可以被外部保存和等待：

```kotlin
private suspend fun dial(url: URI, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?): Link =
    awaitDial(startDial(url, route, timeoutMs, net))

private fun startDial(url: URI, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?): Deferred<Link> {
    val attempts = if (route == TunnelRoute.Relay) RELAY_DIAL_ATTEMPTS else 1
    return scope.async(Dispatchers.IO) {
        try {
            HedgedDial.run(
                attempts = attempts,
                staggerMs = RELAY_HEDGE_DELAY,
                deadlineMs = timeoutMs + DIAL_DEADLINE_SLACK,
                discard = { it.ws.cancel() },
                onLaunch = { n -> if (n > 0) Log.relay.info("${route.name.lowercase()} handshake slow; trying another connection alongside") },
            ) { handshake(url, route, timeoutMs, net) }
        } catch (e: HedgedDial.Timeout) {
            throw DialError.Failed(if (route == TunnelRoute.Relay) "Encrypted relay connection timed out" else "Direct connection timed out")
        }
    }
}

private suspend fun awaitDial(attempt: Deferred<Link>): Link {
    dialing.add(attempt)
    try {
        return attempt.await()
    } finally {
        dialing.remove(attempt)
    }
}
```

#### 问题 3：休眠前缓冲帧被误判为当前链路存活的证据

**文件**: `android-native/app/src/main/java/me/yetone/alma/relay/RelayTunnel.kt`

**问题**：应用唤醒时，套接字缓冲区里可能存在休眠前已到达、尚未被处理的帧。这些帧被读出后会更新 `lastProgress`，旧 `isBusy(pinged)` 只检查 `lastProgress` 的新旧程度，不区分这些帧的真实到达时间，因而会把休眠前遗留帧当成链路仍然存活的证据。

同样地，旧 `reachesMac(6_000)` 接受任意到达帧作为 Mac 还活着的证据，无法区分“历史帧”和“对本次健康检查的响应”。

旧代码：

```kotlin
if (!alive && !isBusy(pinged)) {
    fail("Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, "no pong ...")
}
...
if (!direct && !uploading && !reachesMac(6_000)) {
    fail("The computer stopped answering through the relay", LinkDropCause.ResumeCheck, "the relay answered, the Mac did not in 6s after resume")
}
```

**修复**：引入 `stillBusy()`，只有在最近 `STILL_COMING`（1 秒）内仍有真正的新进展时才认为链路繁忙；同时用 `macAnswers()` 主动发起健康检查，并等待针对该请求的实际响应，而不是被动接受任意帧。

```kotlin
if (!alive && !stillBusy(pinged)) {
    fail("Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, "no pong ...")
}
...
if (!direct && !uploading && !macAnswers(6_000)) {
    fail("The computer stopped answering through the relay", LinkDropCause.ResumeCheck, "the relay answered, the Mac did not in 6s after resume")
}
```

```kotlin
/** [isBusy] after a sleep. What the phone took in before it slept is read
 *  on waking, just after the ping: that says nothing about the link now,
 *  so frames must still be coming. */
private fun stillBusy(pinged: Long): Boolean =
    uploading || (isBusy(pinged) && now() - lastProgress < STILL_COMING)
```

```kotlin
/** Does the Mac answer this very question? After a sleep any frame will not
 *  do, as it does for [reachesMac]: see [stillBusy]. */
private suspend fun macAnswers(timeoutMs: Long): Boolean {
    var answered = false
    scope.launch {
        runCatching {
            val body = requestInternal("GET", "/api/health", emptyMap(), null).second
            answered = true
            body.readAll()
        }
    }
    var awake = 0L
    while (!answered && awake < timeoutMs) {
        val t0 = now()
        delay(100)
        awake += awakeTime(100, now() - t0)
    }
    return answered
}
```

#### 问题 4：缺少休眠时长度量，无法为恢复竞态提供合理起步延迟

**文件**: `android-native/app/src/main/java/me/yetone/alma/relay/LinkDropJournal.kt`、`ios-native/Alma/Relay/LinkDropJournal.swift`

**问题**：新的 `ResumeRace` 需要根据应用离开时长计算“旧链路证明存活”的 head start，但旧 `AppPresence` 只记录应用是否处于后台，不记录离开和休眠时长。

旧代码：

```kotlin
private var count = 0
private var bg = false

fun becameActive() {
    synchronized(lock) { bg = false }
}
```

**修复**：记录进入后台的时间 `leftAt`，并在回到前台时通过系统当前时间计算离开时长 `away`。由于 `System.currentTimeMillis()` 使用挂钟时间，即使手机休眠也能反映实际离开时长。

```kotlin
private var leftAt = 0L
private var away = 0L

val lastAway: Long get() = synchronized(lock) { away }

fun becameBackground() {
    synchronized(lock) {
        if (!bg) {
            bg = true
            count += 1
            leftAt = System.currentTimeMillis()
        }
    }
}

fun becameActive() {
    synchronized(lock) {
        // The wall clock: the others stop while the phone sleeps.
        if (bg) away = (System.currentTimeMillis() - leftAt).coerceAtLeast(0)
        bg = false
    }
}
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `64c99d641` | fix(phones): back in the app on the relay, a new link is dialed while the old one is still being checked (X: @ZhiLinBu) |
| `98f10a662` | fix(ios,android): a frame left over from before the sleep no longer keeps a dead relay link (X: @ZhiLinBu) |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **连接恢复延迟** | 严重 | 用户回到应用后，最坏需等待约 31 秒才能恢复连接；修复后检查与拨号并行，等待时间不再叠加 |
| **死链路误判** | 严重 | 休眠前残留帧可能让已死亡的 Relay 链路被判定为存活，用户看到界面恢复但消息完全不通 |
| **重复握手等待** | 中 | 进行中的恢复拨号在旧链路失败时被丢弃，下一次连接重新开始握手，进一步拖慢恢复 |
| **用户手动重试** | 中 | 自动恢复失败后用户只能依赖“Tap to retry”或重启应用，体验受损 |
| **跨平台一致性** | 低 | Android 与 iOS 均受相同缺陷影响，但行为细节可能不一致，增加用户困惑 |

## 经验教训

### 1. 恢复路径必须并发竞争，而不是顺序超时

恢复流程中多个超时串行叠加是典型反模式。旧代码先等待中继 pong，再等待 Mac 健康检查，最后才开始拨号。用户回到应用时最需要的是“尽快得到一条可用链路”，而不是必须证明旧链路死亡。

**行动项**: 对所有恢复类路径进行审查，识别串行等待；采用 `ResumeRace` 这类竞争模型，让旧链路检查与新链路拨号并行执行。

### 2. 活性检测必须针对当前请求，不能依赖缓冲的历史流量

应用唤醒后读取到休眠前缓冲的帧，不能作为链路当前存活的证据。旧 `isBusy` / `reachesMac` 无法区分历史帧和当前响应，导致死链路被保留。

**行动项**: 对关键健康检查必须主动发送新请求并等待对应响应；抽象 `stillBusy` 判定逻辑并覆盖休眠前残留帧测试。

### 3. 长生命周期异步任务需要显式所有权与转交语义

进行中的拨号任务如果完全没有所有权管理，就会在故障路径中被浪费。本次修复通过 `resumeDial` 将进行中的拨号显式保存、复用和取消，避免重复等待。

**行动项**: 对进行中的异步连接任务建立明确的生命周期语义：谁创建、谁等待、谁取消、故障时如何转交。

## 预防措施

### 短期

- [ ] 将 `ResumeTunnelTest`、`ResumeRaceTests` 纳入 CI，覆盖静默链路、存活链路、忙碌链路、残留帧、慢速新链路转交等场景
- [ ] 审查所有 `isBusy` / `reachesMac` 调用点，确认是否仍可能被休眠前缓冲流量污染
- [ ] 增加恢复路径结构化日志，记录 `lastAway`、旧链路检查结果、新拨号启动时间与结果
- [ ] 保持 Android 与 iOS 测试场景一致，避免平台回归

### 长期

- [ ] 抽象跨平台 `ResumeRace` 并发原语，统一 Android/iOS 行为，减少平台差异
- [ ] 为隧道状态机建立基于属性的测试，自动遍历休眠、网络切换、超时、拨号竞态等状态组合
- [ ] 设计带时间戳或请求 ID 的活性信号，从根本上区分历史帧与当前响应
- [ ] 监控真实设备上的中继恢复耗时和失败率，设置阈值告警

## 相关文档

- `android-native/app/src/main/java/me/yetone/alma/relay/RelayTunnel.kt` - Android 
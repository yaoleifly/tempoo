# 684: Coming back to the app waited for the old link, and only then dialed

2026-12-27 · X: @ZhiLinBu · Android and iOS, relay connection

## What happened

On an Android phone that reaches the computer through the relay, every return to the agents list or to a chat showed "Reconnecting…" for 8 to 30 seconds.

## Cause

A phone that sleeps loses its relay socket without a word: no close, no error. So on every return the app checks the link. The steps ran one after another:

1. ping the relay, wait up to 5 s for the answer;
2. ask the computer, wait up to 6 s;
3. only when both had stayed silent, close the link and dial a new one, up to 20 s, with a second attempt after 2 s and no third.

A dead link therefore always cost the full silence plus the full dial, and a first dial over a network that had just woken up is the slow one. Nothing was wrong with any single step; their sum was the wait. iOS had the same code.

## Fix

- The check and a new dial now run side by side (`ResumeRace.kt`, `ResumeRace.swift`). The old link gets a head start of 1.5 s. After more than 30 s away it gets none, because it is then more likely dead than not. Whichever is ready first is the tunnel.
- The relay and the computer are asked at the same time, not in turn.
- When the old link is given up while the new dial is still on its way, the next connect goes on with that dial and does not start over.
- A link that is busy (an upload, frames still coming in) is not replaced.
- A relay dial has three staggered attempts (0, 2 and 4 s), not two.

## The first version kept dead links

The first version of this fix counted any frame that arrived after the check began as a sign of life. A phone reads the frames it took in before it slept just after waking, so one leftover frame was enough: the new link, ready after 1.5 s, was thrown away and the dead one kept. The next request then took 18 s to find out. It was found before any release, by the first test that ran Android's real tunnel.

After a sleep a link now counts as alive only when it answers the ping, when the computer answers this very question, when frames are still coming in (the last one less than 1 s ago), or while a large upload is going out.

## Checks

- Both phones have the same unit tests for the race: a living link is kept and nothing is dialed, a silent one doesn't hold the new one up, a failed dial leaves the verdict to the old link, a dial that is still running outlives the check.
- On iOS the real tunnel runs against a small relay with a computer behind it that goes silent without closing. The new link is in place after 1.5 s; before, the silence alone took 5 s. With a handshake that takes 5 s it is ready after 6.6 s; one after the other that is 10 s.
- Android's real tunnel runs in an emulator against the same kind of relay (`ResumeTunnelTest.kt`): the new link is in place after 1.5 s.
- One leftover frame, then silence: with the first version this test fails on both phones, with the fix it passes on both. A link that keeps delivering without answering the ping is kept.
- Android: 100 relay unit tests and 5 tunnel tests pass. iOS: 33 relay tests pass.

## Lesson

A frame that arrives after a question is not an answer to it. A unit test of the race alone could not show this; the real tunnel against a silent peer did.

Two waits that don't depend on each other should overlap. A timeout that is reasonable on its own becomes a bad one when the next step only starts after it.

## Not covered

No real phone was timed over a real relay after sleeping. The numbers above come from a simulator and an emulator with the relay on the same machine. When the network itself needs long to come back, the app still waits for it.

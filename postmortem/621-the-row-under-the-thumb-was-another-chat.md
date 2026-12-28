# 621: The row under the thumb was another chat

2026-12-26 · X: @typebymarco · iOS, Android

## What happened

Both homes on the phone, the chats and the agents, are sorted by what the
chats are doing: a reply that starts or ends moves its row. With a few agents
at work that happens every few seconds. A row could move in the moment between
aiming at it and touching it, so the tap opened another chat. It also happened
while the list was being scrolled: rows changed places under the finger, and
the one being looked for went by twice or not at all.

## Cause

The order was worked out again on every change, whoever was using the list at
that moment. Nothing told the list that a finger was on it. The agents lists
could already hold still, but only while a chat's page covered them (PM-382),
to save work; a finger was not a reason.

## Fix

The order holds still while a finger is down on the list or the list is still
moving, and for 0.8 s after that. What changed meanwhile is worked out once,
when the hold ends. A plain tap lets go at once: the choice is made, and the
list may move on behind it.

- iOS: `ListHold` (`Design/ListHold.swift`). A gesture recognizer that never
  recognizes anything watches the touches, so scrolling, taps, swipes and the
  row's menu work as before. The memo that keeps the worked-out list answers
  with the last one while the hold is on, and asks again when it ends.
- Android: `ListHand` (`design/ListHand.kt`) watches the pointer in the initial
  pass and consumes nothing. `ListPace` waits for it before it works the list
  out again, and the agents list counts it as a reason to hold.

In the agents lists a row's state waits together with its place, because both
come from the same snapshot of the computer. What the reader does to the list
themselves (folding a group, searching, putting chats in order) is drawn at
once.

## Checks

- Unit tests on both phones: held under a finger, held while gliding, let go
  after the beat, a tap lets go at once, nothing missed.
- A real touch on both simulators, with the list told to change every second:
  touch, drag, hold for three seconds, lift. The list was not worked out once
  while the finger was down or the list was gliding, and caught up within a
  second of letting go.

## Lesson

A list sorted by live data needs to know about the hand on it. "Who may move
this row, and when" belongs with the sort order from the first day, not with
the bug report.

A finger test has to check where it ended up. The first run of the iOS one
tapped a chat open by accident and did its last three steps on another page;
its log looked fine. The screenshot at the end showed it.

## Not covered

- The desktop's sidebar: a pointer hovers before it clicks, and its order was
  left as it is.
- Real phones: both checks ran on simulators.

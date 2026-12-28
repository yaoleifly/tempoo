# 619: two things iOS 17 would not do

2026-12-26 · WeChat: yuyu, iPhone on iOS 17.6 · iOS app

## What happened

Opening a Markdown file closed the app. And a conversation would not
scroll: at rest at its end, no drag moved it. Alma's own conversation did
scroll. Neither happens on iOS 27.0, and until now we had no simulator older
than iOS 26 to see it on.

## Cause

**The conversation.** The message rail reads its touches through a
recognizer on the window (`TurnRailGrip`), and knows where it is from a
UIKit view as large as the page, `TurnRailAnchor`, laid over the list. That
view has `isUserInteractionEnabled = false`, and on newer systems that is
enough. SwiftUI puts a host view of its own around every UIKit view, though,
and iOS 17's host answers the hit test itself when its content does not. So
a finger anywhere on the page landed on the anchor's host, which is no part
of the list, and the list's pan never saw it. Asked on an iOS 17.5
simulator, `hitTest` at the middle of the page gave

```
PlatformViewHost<PlatformViewRepresentableAdaptor<TurnRailAnchor>>  {{0, 101}, {390, 611}}
```

It has been so since 2026-12-07 (`3a043f8350`), in every chat with two sent
messages or more, agents' chats among them. Alma's own conversation has no
rail.

**The Markdown file.** `PlainProseLayout` walks its rows and reads each
one's views by index. iOS 17 at times calls `updateCache` with fewer views
than the rows have; `subviews[at]` past the end traps. The crash report from
the phone and the one from the simulator have the same stack
(`updateCache` → `makeCache` → SwiftUI). In since 2026-12-24
(`7f63dca08e`).

## Fix

- The rail's overlay has `.allowsHitTesting(false)`: SwiftUI then turns the
  host off as well. Nothing in it took touches before.
- `PlainProseLayout` lays nothing out unless all its views are there, and
  reads them again when they are.

## Checks

`OldSystemUITests` opens and scrolls a long Markdown file, drags four kinds
of chat (with and without the water), and types into the composer. Before
the fix the file test ended with the app gone and the chats moved 0 points
on iOS 17.5; now they pass there and on iOS 27.0.

A scan of the home, a chat, an agent's chat and the agents list on iOS 17.5
(`hitTest` every 14 by 18 points) found no other host over something it does
not belong to. The ones left (`SwipeReplyAnchor`, `HistorySwipe`,
`HoldToTalkPanelAnchor`, `HorizontalScrollLock`) are backgrounds inside the
list, the composer or the scroll view whose touches they pass on.

## Lessons

- A UIKit view that only marks a place needs `.allowsHitTesting(false)` on
  the SwiftUI side when it lies over anything. `isUserInteractionEnabled =
  false` covers only the view, not the host around it.
- A custom `Layout` must not assume its views match its data. Compare the
  counts before indexing.
- The app runs on iOS 17, so a change to touches or layout is tried there
  too, on an iOS 17.5 simulator (`OldSystemUITests`).

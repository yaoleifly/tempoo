# 622: a bot's chat had no flight

2026-12-26 · iOS and Android apps

## What happened

In a chat with a bot, sending a message looked rough: the words did not turn
into the bubble. They hung near the composer for about half a second and
vanished, while the bubble was already up in the list. On Android the bubble
then also slid under the top bar, was gone for some eight frames, and snapped
back into place.

## Cause

**No bubble to fly to.** In an ordinary chat the sent words fly from the
composer into their bubble (`SendFlight`): the row marks itself as the
target, hides while they are on their way, and shows as they land. A bot's
chat draws its rows with a stream of its own (`BotIMRow` on iOS, `IMBubble`
on Android), and that one never marked anything. The flight started all the
same, found no target, and gave up at its 450 ms limit.

**Android: the list ran for the wrong place.** A send scrolls the new bubble
to the top, over an empty room as tall as the page (`holdHeight`). That room
is sized from the laid-out rows, a frame or two *after* the scroll had
started. With no room yet, the scroll was aimed at the end of the list; then
the room grew under it, and the end was a page further down. The list ran
there, and a second scroll brought the bubble back. Traced offsets of the
bubble, in pixels from its resting place:

| | before | after |
| --- | --- | --- |
| bot chat | 929 → −128 → 0 | 929 → 0 |
| ordinary chat | 929 → −267 → 0 | 929 → 0 |

So ordinary chats had it as well. iOS sizes its room before it scrolls and
never did this.

## Fix

- The bot's bubble is the flight's target on both phones, and the flight
  draws that bubble's own padding, corners and colour. Under a quote only the
  words are the target; the bubble shows at once.
- A bot's bubble is set in 14 pt, the composer in 17. The words are set in
  the bubble's type from the start and drawn larger, down to their own size
  as they land, so no letter changes place at the end.
- iOS: a new row starts from the last column width measured. It used to lay
  out once across the whole column and then again at the bubble's width, and
  the flying words wrapped anew with it.
- Android: a send waits for its room to be sized, four frames at most
  (`ChatListMath.awaitsHold`), and scrolls once.

## Two mistakes on the way, both caught before release

- On iOS the words' width was divided by the scale they were drawn at. The
  box narrowed faster than the letters, so a line that just fitted its bubble
  dropped its last word to a second line for the last 150 ms. The UI tests
  passed: they check where the box is, not how the words wrap in it.
- On Android a wide bubble reached the edge of the screen on the way, being
  drawn up to 21% larger from its left edge. Holding it back with a limit made
  it leave the screen on the *left* in its first frame. The right edge now
  swings over smoothly instead of the left.

## Lessons

- A second way to draw a row has to take on everything the first one does
  for the page around it, not only its looks. Flight target, jump flash,
  rail: look for the row's modifiers, not for its bubble.
- Look at the frames of an animation. Positions in a trace were right in both
  mistakes above.
- Before a scroll is aimed at a place, that place has to be laid out.

## Tests

- `SendFlightTest`, `ChatFlatListTest` (Android), `SendFlightClockTests`
  (iOS): lines kept, right edge kept, no jump at either end, the short wait.
- `SendFlightUITests`: `testBotChat`, `…TwoLines`, `…FirstMessage`,
  `…Reply`, `testBotRoom`.

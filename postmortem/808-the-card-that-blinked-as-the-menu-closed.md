# 808: The card that blinked as the menu closed

2026-12-31 · X: @LockUrLep, GitHub #1486 · desktop, mygo popovers

## What happened

In the composer, a click on + opens a menu, and a click on one of its rows
opens a card (keep this chat working, the project, the permission mode). The
card appeared, went away for a moment and came back.

## Cause

Every popover, menu and tooltip of a window is a child of one overlay layer.
A control without a key of its own is known by its place among its siblings,
so the panels in that layer were known by the order in which they were open.

The menu was the first panel and the card the second. When the menu had faded
out it left the layer, the card became the first panel, and it took over what
the toolkit had kept for the menu: its opacity, which had just reached 0. The
card then faded in a second time.

The two also crossed: the menu faded out while the card, in the same spot,
faded in, so for a few frames the page showed through both.

## Fix

- `popover()` gives each panel an identity that does not depend on its place:
  the caller's key when there is one, else the control it hangs on and which
  of that control's panels it is (`popoverKey`).
- A card that opens from the menu stands in the menu's place at once, with no
  fade of its own (`presence.inPlace`).

## Checks

- `TestPopoverKeepsItsStateAsAnotherCloses`: two popovers, the first closes,
  the second's animated values stay where they were. It fails without the key.
- `TestComposerMenuCardDoesNotFlicker` opens a card from the menu and reads
  the card's pixels in every frame until all is still.

## Lesson

State kept by position is only safe where siblings come and go at the end.
The overlay layer is shared by the whole window, so any panel can be the one
that leaves first: whatever goes into it needs a key.

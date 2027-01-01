# 806: A queued message off the line

2026-12-31 · reported by a user · desktop

## What happened

「这些元素没有水平对齐，我感觉好难受啊。」 In the queue over the composer the
message stood high, Steer lower, and the bin high again and small.

## Cause

`cmpQueueRow` lined its children up by their tops (`AlignItems(ui.Start)`),
and no two of them were the same height: grip 13, picture 22.75, text one
line, Steer 26 to 31.2 with the density, bin 17.9. From the text's middle:

| | compact | comfortable | spacious |
| --- | --- | --- | --- |
| Steer | 4.3 low | 5.9 low | 6.9 low |
| Picture | 2.6 low | 2.6 low | 2.6 low |
| Bin beside two lines | 8.6 high | 8.6 high | 8.6 high |

The bin also stood 4 px to the side of the header's `↑`, and every row grew
by 8 px or more when a turn started and Steer came in.

The tops were lined up for the sake of a message of two lines, before Steer
was there. Nothing measured the row, so the button that came later was never
held against the text.

## Fix

- The row centres its children. The bin is the header's button (26 round,
  same icon size), so it stands right under `↑`.
- The grip is as wide as the header's clock and as tall as Steer at the
  density (`polDenSmH`), so the text starts under the count, and a row is the
  same height with Steer, without it and while it is edited.

## Checks

- `composer_queue_align_test.go` measures the row in five themes, at three
  densities, with and without Steer, with a picture and while editing, and
  the glyphs as drawn. It fails on the old code with the numbers above.
- The head of an agent chat's queue (`hdcQueuedStack`) is measured there too
  and was right. On the phones `QueuedStrip` and `AgentQueuedStack` centre
  their rows (`HStack`, `CenterVertically`) and needed nothing.

## Lesson

A row with a button in it is centred, and its height comes from the tallest
thing that can be in it, there or not. Lining up tops works only for things
of one height.

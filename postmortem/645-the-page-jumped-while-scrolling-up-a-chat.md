# 645: The page jumped down while scrolling up an agent's chat (iOS)

2026-12-27 · seen in a screen recording from an unfolded iPhone Duo · agent chats and Alma's own chats

## What happened

Scrolling up from the end of a chat, the page now and then jumped down by most
of a screen, under the finger. Close to the end it was thrown past it: blank
for a few frames, then the end sprang back. Scrolling up again did it again.

## Cause

Rows of the next screen are built ahead and wait in a room beside the list
(`RowsAhead`). Since PM-439 a row that comes in slices is laid out there as
high as the page, and measured by a later step.

The list also makes cells ahead by itself. Such a row is moved out of its cell
into the room, and the cell keeps pointing at it. When the list then asked the
cell how high it is, `BuiltRowView.systemLayoutSizeFitting` answered with the
bounds the row had in the room, measured or not: 874 pt for a row of 67. The
list keeps what is below a row in place when its height changes, so it moved
the offset by the difference. The row then took its real height, and the
offset was left where it was.

A row that had moved on to another cell had the same fault: its bounds there
are what the list guessed (240 pt), until it is laid out.

## Fix

The bounds are the answer only for a row that waits in the room and has been
measured there. Any other row is measured when the list asks.

## Checks

Real drags in the simulator, up from the end of a chat of 260 short rows, with
every layout pass logged; only the height rule differs. Counted are moves of
600 pt or more between two passes:

| | before | after |
| --- | --- | --- |
| iPhone 18 Pro | 8 | 0 |
| iPhone Duo | 2 | 0 |

- `testACellAskedWhileItsRowWaitsUnmeasuredIsAsHighAsTheRow`: 700 before, 40
  now.

## Lesson

A frame is not a measurement. When a view is given a height only to get it
drawn, whoever reads its bounds has to know that. And scroll with a finger: a
test that set the offset itself went through seven kinds of scrolling and never
once had the list ask such a row.

## Not covered

- The blank frames past the end, as in the recording, did not come up in the
  simulator. The jump that leads to them did.
- In the recording the last row played its text in again after the jump. Its
  cell had been made anew; that was not looked at separately.

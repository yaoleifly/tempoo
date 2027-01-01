# 801: The handle that wanted a click

2026-12-31 · reported by the maintainer, twice · desktop

## What happened

The small bar at the right edge of the agents list opens a grid of times and
projects to jump by. On the desktop it opened only while the mouse button was
held down, and letting go jumped. A plain click flashed the grid and moved
the list to whatever row was level with the handle.

This had been reported before. That time the marked bar was taken for the
list's scrollbar: a click beside the scrollbar's thumb was made to jump
there, and the handle stayed as it was.

## Cause

- The handle was ported from the phones as it was. A finger has no hover, so
  there the hold is what shows the cell; a mouse can point without pressing.
- The two bars are a few points apart and look alike. The first report was
  matched to a name ("scrollbar") instead of to the pixels in the picture.

## Fix

- A click opens the grid and it stays, as a menu does. The cell under the
  pointer is lit, a click on it goes there.
- A click elsewhere, on the handle again, or Escape closes it and goes
  nowhere.
- Pressing the handle and dragging to a cell still picks it, as in a menu,
  but only once the pointer is on the grid.
- A pick that leaves too few chats for a handle no longer cuts the grid's
  exit short, and a sidebar folded with the grid open comes back without it.
- The phones keep the hold.

## Checks

- `TestScrubClickOpensAndStays`, `TestScrubCloses`, `TestScrubPressAndDrag`
- `TestE2EHdsLong` clicks through it, light and dark, with pictures.

## Lesson

When a report marks a place in a screenshot, find the code that draws those
pixels first, and say in the answer which control was changed.

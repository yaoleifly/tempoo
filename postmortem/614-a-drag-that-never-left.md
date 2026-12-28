# 614: A drag that never left

2026-12-26 · X: @ycyc0421 (#266) · desktop on Linux (GTK)

## What happened

On Linux, after something had been dragged over the window, moving the pointer
near the top or bottom edge of a list scrolled it, with no button held. Clicks,
Esc and switching windows did not stop it; only a restart did. The window also
kept drawing, which cost most of a core.

## Cause

While something is dragged over a window, lists scroll when the pointer is
within 32 px of their edge. The window counts as dragged over from the first
motion until it is told the drag left.

GTK signals `drag-leave` only while the widget took the last motion. Over a
part that takes nothing, the window had noted the drag and then heard nothing
more of it. Four ways a drop can end early (refused, no data, failed,
cancelled) told it nothing either.

## Fix

- GTK: the surface last told of a drag is remembered. GDK's own leave and drop
  events, which come whatever the widget answered, end the drag for it, and so
  does every way a drop can end.
- The engine, on every system: a plain move or press of the pointer ends a drag
  from outside that is still noted. During a drag the system keeps the
  pointer's moves to itself, so one of them means the drag is over. A drag the
  window started itself is left alone.

## Lesson

A state that another program's event is to end needs a second way out that does
not depend on that event.

## Not covered

The engine's part is tested (`TestDragFromOutsideEndsWithoutALeave`). The GTK
part was compiled and vetted for Linux and not run on a Linux desktop: the test
machine could not be reached that day.

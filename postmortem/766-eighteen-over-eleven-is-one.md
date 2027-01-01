# 766: Eighteen over eleven is one

2026-12-29 · X: @T_t__biu · Desktop, tool cards and diffs

## What happened

A file an agent had written was opened in its tool card. The file had more than 400 lines and some of them were too long for the card. Where a long line wrapped, its second line was drawn over the next line of the file, and neither could be read. It was reported on Windows; every system had it.

## Cause

A diff row is 18 px high and its text is 11 px, so the text was given a line height of `w6DiffRow / textXs`. Both are untyped whole-number constants, and Go divides those as whole numbers: the result is 1, not 1.64. A wrapped line was laid out at 11 px per line while the rows were counted at 18.

- A diff over 400 lines places its rows by measuring them. Two lines measured 22 px, which was rounded to one row of 18, so the next row started inside the wrapped text.
- A shorter diff is laid out by the toolkit. Nothing overlapped, but the lines sat too tight.

The line was right when it was written. `textXs` was 11.375 then. When the type sizes became whole numbers, the meaning of the division changed with it, and nothing in that edit pointed here.

## Fix

- The diff's line height is one constant, `w6DiffLH`, divided as a float32. The drawing, the measuring and the row count all use it.
- The same division was in the plain tool diff, both message menus, the notification card, the computer rows of the agents sidebar and the origin of a notification's scale animation. All are corrected.

## Checks

- `TestDiffWrappedLinesDoNotOverlap` draws a diff of 12 and of 420 lines with long English and Chinese lines, and checks that rows are 18 px apart and that no line's words are taller than its rows. With the old constant both fail.
- `TestConstantDivisionKeepsItsFraction` type-checks the package and refuses a constant division that drops its remainder wherever a ratio is expected (line height, opacity, scale, transform origin, alpha).
- Both ran on Linux and on Windows.

## Lesson

In Go, `a / b` between two named sizes means one thing while either has a fraction and another when both are whole. Changing 11.375 to 11 looks like a change of size only. A ratio of constants has to say it is a float: `float32(a) / b`, or `18.0 / b`.

## Not covered

Divisions meant for whole pixels, such as `39/2` for a centre, are left as they are: at most half a pixel is lost.

# 805: Sidebar headers off the line

2026-12-31 · reported by a user · desktop, iOS

## What happened

「这里都没有靠左对齐呀，也太糙了吧。」 In the Smart categories sidebar the
arrows of Bots and Rooms stood 5 px right of the arrows of the categories
under them. The names started on two lines, and Manage ended 8 px before the
counts.

## Cause

Every group header of the sidebar brought its own numbers: padding, height,
corner, arrow and icon slot, type size, right inset. From the row's left edge:

| Header | Arrow's middle | Name | Right end | Height |
| --- | --- | --- | --- | --- |
| Bots, Rooms | 8.9 (box 7.5 further in) | 25 | 14 | 30 |
| Smart category, Uncategorized | 11.9 | 42 | 6.5 | 26 |
| Pinned | none | 8 | nothing there | 22 |
| Project, GTD | after the name, only when shut | 32.5 | 8 | 30 |
| Working | 15.9 | 28.3 | 9.8 | 26 |

Each was fine alone. No two of them were ever compared: the tests measured
one header against its own rows.

On iOS the category's mark had no width of its own. SF Symbols are 13 to 18
points wide at one size, so the names after them started in up to five
different places. On the Agents tab the arrow before the mark was 9 points
wide shut and 11 open, so folding a category moved its name.

## Fix

- `sidebar_head.go` holds the one grid: arrow column (middle at 10.5), icon
  column at 24, name at 47, everything that ends a header or a row 8 from the
  right edge, 30 high, one corner. Bots, Rooms, Pinned, Working, Smart,
  Project, GTD, chat groups and Herdr's smart, merged, folder and computer
  headers are built from its pieces, in retro themes too.
- The rows under a header stand on the same columns: rule at 10, content at
  24, a title after a mark at 47.
- iOS: `GlyphColumn` (`SectionFold.swift`) is the mark's column, and a smart
  category on the Agents tab is the `FoldHeader` every other section has.
- Android draws its symbols in a fixed box (`Sym.kt`, `SYM_BOX`) and needed
  nothing. Neither phone has a Bots or Rooms header.

## Checks

- `sb_head_grid_test.go` measures the drawn arrows, names, right ends and
  heights in all modes, light and dark, at every density, in retro themes
  and in Herdr's looks. It fails on the old code with the numbers above.
- `SmartHeaderAlignTests` does the same on what iOS draws.

## Lesson

Two headers in one list are one component. A new one is built from
`sidebar_head.go` and sets no padding of its own. A mark before a name needs
a column of a fixed width, whatever the icon's own width is.

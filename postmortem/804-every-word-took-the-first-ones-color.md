# 804: Every word took the first one's color

2026-12-31 · found while comparing chat pages · desktop 0.4.3208–0.4.3211

## What happened

A code block in a chat was one color from top to bottom: the keyword's. Any
text whose parts differ in color alone was painted wrong in the same way, so
highlighted code lost its colors wherever it is drawn as rich text.

## Cause

`950ad78b49` stopped a streaming reply's word fade from laying its paragraph
out again on every frame. Neighbouring spans that differ only in paint are
now laid out as one run, so `spanCache.styles` holds fewer entries than there
are spans.

The painter still found a glyph's span by searching `styles`, and used the
index it got to read the span's color. With one run for the whole block, that
index was always 0: the first word's color.

Nothing crashed, because the shorter list never indexes past the longer one.
The tests that came with the change checked the layout key and the number of
runs, not what was painted.

## Fix

- `spanCache.ends` holds the rune each span ends at, one for every span, and
  `spanPaint` searches that. `styles` is for layout only.
- `spanCache.holds` tells whether the cache was made for the same split: two
  texts can now share a key and still be split in different places.
- The fade still lays out nothing again.

## Checks

- `TestRichTextSpansOfOneShapePaintTheirColors` reads the colors of the
  painted glyphs.
- `TestRichTextSharedStateSplitsApart`, `TestSpanPaintInIsAt`
- Herdr chat and Alma chat rendered with a Go block, light and dark.

## Lesson

When two lists stop being the same length, look for everyone who uses an
index of one to read the other. A change to how text is painted needs a test
that looks at the paint.

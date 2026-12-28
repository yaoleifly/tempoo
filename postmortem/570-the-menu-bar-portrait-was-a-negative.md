# 570: on a dark menu bar the portrait was a negative

2026-12-26 · X: @hyou_yhb · desktop, menu bar icon (macOS, and Windows with the monochrome style)

## What happened

On a dark menu bar Alma's icon showed white hair around a black face, with
soft edges. On a light one it was right.

## Cause

Two things:

- A template image is alpha only: the system paints its ink black on a light
  bar and white on a dark one. The portrait was drawn for a light bar, with
  the face as a hole. Painted white, the hole is what stays dark. One drawing
  of a face can't be right on both; a symbol without light and shade can.
  PM-160 went from a filled head to line art and back to a filled head
  looking for one that was.
- The image was 32 pixels tall and the menu bar shows it at 18 points, which
  is 36 on a Retina display. Every pixel was smeared over its neighbours.

## Fix

- Two templates, both 36 pixels tall: for a light bar dark hair and eyes with
  a clear face, for a dark bar a lit head with its eyes and lines cut out.
- The icon follows the bar, not the app's theme: `Tray.Dark` and
  `OnAppearanceChange`, which also cover a wallpaper that makes the bar dark.
- Both are drawn from the app icon by `desktop-native/scripts/tray_glyph.py`,
  so they can be made again.
- A test reads the pixels of hair, face and eyes in both.

## Lesson

- Look at a template on both bars, at its real size.
- Make an image in the pixels it is shown in.

## Not covered

- With two displays whose bars differ, the icon is right on the one with the
  active menu bar.
- On a display that isn't Retina the image is halved to 18 pixels: readable,
  but not drawn for it.

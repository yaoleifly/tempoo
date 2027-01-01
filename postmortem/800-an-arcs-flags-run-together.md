# 800: An arc's flags run together

2026-12-30 · Android

## What happened

On Android the marks of Grok and Hermes were drawn as another shape: lines
crossing where there should be a curve. They had been like that since they
came in. Nobody reported it; it showed when CodeBuddy's new mark was looked
at on an emulator and came out looking like a bird.

## Cause

An SVG arc has seven numbers, two of them flags that are 0 or 1. SVG lets the
flags be written without a space before what follows, and the tools that
shrink SVG files do that: `a5 5 0 00-3 2`. The parser that draws Android's
vector drawables in Compose reads `00` as one number, so every number after it
moves up by one place, and the arc goes somewhere else. The build accepts the file and
nothing is logged.

The marks were copied from SVG files that draw well on the desktop and on
iOS, and no test looks at a picture.

## Fix

The arcs in the five marks that had them are written with every number apart.

## Checks

- `VectorArcsTest` reads every drawable and fails on an arc whose flags are
  not two separate numbers.
- CodeBuddy's mark was looked at on an emulator before and after.

## Lesson

A picture that builds is not a picture that is right. Look at a new mark on
each platform it is added to.

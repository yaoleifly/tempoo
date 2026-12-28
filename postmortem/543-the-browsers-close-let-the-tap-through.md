# 543 — The in-app browser's × did nothing, and the page got the tap

**Date**: 2026-12-26
**Reported by**: Cccc on Discord: "open a page in Alma, tap ×: nothing happens,
and the tap goes through to the icon under it"
**Affected**: iOS 26 only. On iOS 27 the same build closes.

## What happened

The × of `WebBrowserView` drew its circle inside the button's label:

```swift
Button(action: action) {
    Image(systemName: symbol)
        .frame(width: 44, height: 44)
        .floatingChrome(Circle())   // interactive glass, inside the label
}
.buttonStyle(.plain)
```

On iOS 26 interactive glass inside a label takes no part in the button's hit
area. Only the glyph's own strokes were left (a 14 × 14 frame), and a tap
beside them reached the web page behind the bar.

`FloatingChrome` already says "never as a Button's label". Nothing checked it.

## Fix

The glass is the button's style (`.glassButton(.circle)`), the label is only
the glyph with its room. The style asks for 5 pt more on each side than the
circle it draws, so the button is held to 44 × 44 from outside, or it moves
in from the edge. The menu beside it keeps its glass and got a
`contentShape`.

## Why it took a while

Three causes were ruled out on the iOS 27 simulator, where nothing was wrong.
The bug showed at once on 26.3.

## Rules

1. A tap bug from a user: try it on the oldest system we have a simulator for
   as well as on the newest, before looking for a cause.
2. Glass on a button is `glassButton(…)`, never `floatingChrome` in its label.
3. `InAppBrowserTapUITests` taps five places on each button, with effects on
   and off, over a page that says when it was pressed. "The button exists" is
   not a check that it takes a tap.

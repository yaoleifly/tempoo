# 643: The rail's "…" opened nothing

2026-12-26 · reported by the user, on an iPhone Duo

## What happened

On an opened iPhone Duo, Alma's home stands its buttons down the right edge:
Chat, Today, Routines, Bots & Rooms, "…". A tap on the "…" did nothing. No
menu, no error. Running tasks and About you could not be reached at all.

## Cause

The home puts six buttons on the rail and the rail had room for four. iOS
folds the rest into a "…" of its own, and that menu leaves out every button
whose label is only a picture. An `accessibilityLabel` is not a title there.
Both folded buttons, Running tasks and About you, were bare pictures, so the
menu had nothing in it, and an empty menu does not open.

This is the third time: 446 (the terminal switch on an agent's rail) and 490
(the Agents button on the iPad list). Both wrote the rule down. Neither
looked for the other bars that broke it, and nothing checked it.

## Fix

- The home's six rail buttons are each a `Label` with a title. On the rail
  they look the same; in the "…" they have a name and work. The chat's own
  Workspace button, folded there too, had been missing the same way.
- So is every other top-bar button that was a bare picture: 29 more in 11
  files, among them a file's page (up to six on one bar), a chat's Subagents
  and Workspace, the chat list's Settings and Control Computer, and a
  computer's folder page. Marks drawn over a glyph (an update's dot, the
  changes dot) go on the icon inside the label.
- `BarButtonTitleTests` reads the sources and fails on a top-bar button whose
  label is a bare picture.
- `DuoRailHomeMoreUITests` opens the home on a Duo, taps the "…" and looks for
  whatever the rail left out by name, then opens About you from there. On the
  old code it fails on both buttons.

## Lessons

- A rule that has been broken twice needs a check, not a third paragraph.
- When a bug is one instance of a pattern, look for the rest of the pattern
  in the same round.
- The source check does not see a button made in a helper outside the toolbar
  block (`railButton`, `PersonalRunsButton`): the UI test covers the home's.

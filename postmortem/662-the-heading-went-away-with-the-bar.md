# 662 – herdr's heading went away with the list's bar

**Date:** 2026-12-27
**Area:** iOS, iPhone Duo opened out on its side (`ThreadsView.listRaised`, `AgentsHomeView.raised`)
**Reported:** three photos of TestFlight 1.69 (202612270344)

## What was seen

- The first line of the list, the faces or herdr's heading, stood 11pt under the screen's edge: "有点紧张、有点挤".
- herdr's list scrolled down had nothing at its top, so there was no way to another workspace without scrolling back up.

## Cause

`3037b5bda3` hid the list's navigation bar to give its strip to the rows. herdr's heading is the header of the list's first section and scrolls away with it; it was the *bar* that showed a small copy of the title, with the workspaces' menu, once the heading was gone (`routeTitle(headingGone:)`). With the bar hidden that copy was hidden too. The tests only looked at the list at rest.

## Fix

- `RaisedHeading`: with no bar, the heading and More are a band above the list, which starts at its lower edge. A first version laid the band over the list as a safe area inset: it looked right, but the rows went on behind it, and accessibility found those instead of the heading (the UI test's `isHittable`). The list's first header only measures where the heading belongs across the column.
- `RaisedList.air` (13pt) over both lists, which puts their first line level with the buttons over the page. It is part of the held band, so the titles keep it when the rows scroll.

## Lessons

- Before hiding a bar, list what it shows in *every* state (scrolled, reordering, reconnecting), not only at rest.
- A layout test for a list scrolls it: `DuoRaisedListTests` and `testOnItsSideHerdrsHeadingStaysAsTheListScrolls` do now.
- A UI test that picks a workspace leaves it picked for the next one on that simulator: `DevBoardSurface` clears it at launch, as `DevHerdrSurface` did.

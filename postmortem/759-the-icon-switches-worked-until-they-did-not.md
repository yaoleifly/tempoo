# 759: The icon switches worked until they did not

2026-12-28 · X: @zyh6036 · Settings, macOS

## What happened

On the General page the switches "Hide Dock icon", "Show Dock icon while a window is open" and "Hide menu bar icon" were flipped back and forth. After a while a switch said one thing and the Dock or the menu bar showed another. Flipping it again did not help. Quitting Alma and opening it again did.

## Cause

Two readers of the same setting looked at different copies.

A switch on the settings page writes to the window's own copy first, and the app's tree follows when the save comes back from the server. The click handler set the icon from the new value and then called `dockWindowsChanged`, which read the app's tree: still the old value. So the first call showed the icon and the second hid it again a moment later. When the save arrived, nothing asked again, because the click had "already been handled".

Quick flips made it worse. macOS changes an app's kind in the background and says nothing when it is done. Turned again meanwhile, the icon can stay away.

## Fix

- What the three switches say is read in one place into one value (`iconWish`), and the icons are set from that value alone. A click takes it from the settings page's copy, anything else from the app's tree.
- While the settings page has changes that are not saved yet, a sync from the app's tree leaves the icons alone.
- One change of the Dock icon is let settle for a second before the next. After it the newest wish is applied, whatever was asked in between.

## Checks

- `dock_follow_test.go`: one flip and the save that follows it, quick flips back and forth, an older save that lands between two clicks, a change made elsewhere, and the menu bar icon, which stays when the Dock icon is hidden. Three of the four tests are red with the old handler put back.
- Not checked: the Dock itself on a Mac with a real mouse. The tests count what the toolkit is told.

## Lesson

A click handler must not call code that reads the saved settings: the save has not happened yet. Hand the new value on.

# 799: Alma kept her own face

2026-12-30 · X: @LockUrLep, GitHub: #387 · desktop, iOS, Android

## What happened

In Settings → Bots & rooms, every bot can have a picture as its avatar, Alma
herself included. Hers was sent, saved and shown in the editor, but the top
of the sidebar and the home pages of both phones went on drawing her line
art, so it looked as if the picture had not been kept.

## Cause

A bot's avatar is drawn by one view on each client, and pictures were added
to that view. Alma's face in the sidebar and on the phones' home page is not
drawn by it: she is animated there (`sbMascot`, `MascotBadge`), and those
never looked at the default bot's avatar. She was in the list of bots the
editor offers, so the editor accepted something that nothing else read.

## Fix

- Where Alma stands, the picture of the default bot is drawn when it has
  one: `sbMascotPicture` on the desktop, `BotsModel.defaultPicture` with
  `BotPictureCircle` on the phones.
- While the picture comes there is a quiet disc, not her face for a blink.
  When it can't be had, her face stands there as before.
- A still picture can't show that she is at work. On the desktop the ring
  around her does; the phones put the same dot on the rim that every other
  bot's picture has.
- Faces and emoji chosen for her still leave her line art in place: only a
  picture replaces it.

## Checks

- Desktop: `TestSidebarPersonalPicture` reads the pixels in the middle of the
  card with a picture, without one, and with one the server no longer has.
- iOS: `BotPictureTests.testAlmasOwnPicture`. Android:
  `BotPictureTest.almasOwn` (emulator) and
  `BotsLoadTest.almasOwnPictureIsKnown`.

## Lesson

When a setting is offered for one more thing, look for every place that
draws the thing, not for every caller of the view that already knows the
setting.

## Not covered

A face or an emoji picked for Alma changes her avatar in lists and rooms, but
not the figure at the top of the sidebar.

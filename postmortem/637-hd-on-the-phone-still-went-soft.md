# 637: HD and Native on the phone still went soft on a slow link

2026-12-27 · X: @eddieInCodding · the computer's screen on iOS and Android

## What happened

Somebody watched their computer from the phone, chose Native, and the picture
stayed blurred.

## Cause

The computer adapts to the link: when it is slow, it sends a softer picture, so
that it keeps moving. Whoever picks HD or Native wants the opposite, a sharp
picture that moves less often. For that the viewer sends `hold` with its
quality.

The phones kept `hold` as a setting of its own, and only one of the four places
where a quality can be picked wrote it: the Picture row in the session panel.
The gauge's menu, the menu over the laptop keyboard and the settings page
changed the size and the rate and left `hold` off. The desktop viewer had the
same fault until 0.4.3098.

## Fix

`hold` is no longer a setting. HD and Native carry it
(`ScreenQuality.json`), so every place that picks one asks for it. The stored
value is ignored, so a phone that already has Native chosen gets it at once.

The computer already understands it: only the phone has to be updated.

## Checks

- `testHDAndNativeAreHeld` (iOS) and `hdAndNativeAreHeld` (Android): what goes
  to the computer for each quality.

## Lesson

When one choice means two values, derive the second from the first. A second
stored value is right only where somebody remembered to write it. And a fault
fixed in one client is looked for in the others the same day.

## Not covered

- On a link that cannot carry a sharp picture, HD and Native now drop frames
  instead. How a particular person's network does was not measured.

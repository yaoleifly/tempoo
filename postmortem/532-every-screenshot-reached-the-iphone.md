# 532: Every screenshot reached the iPhone

2026-12-26 · X: @TTTTTTTcp · Activity Recorder

## What happened

With iPhone Mirroring open on the Mac, WeChat on the iPhone kept offering to
forward the screenshot that had just been taken. The person hadn't taken any.

## Cause

Alma's Activity Recorder takes a picture of the main screen when it changes,
at most every 8 seconds, and every two minutes when it doesn't. The report is
that iOS counts such a picture as a screenshot of the mirrored iPhone, and
apps there get the usual screenshot notice.

The recorder has a list of apps never to capture, but it only looks at the app
in front. With another window in front, the mirrored iPhone was captured all
the same.

## Fix

While iPhone Mirroring runs, the recorder takes no pictures. `IPhoneMirroringWatch`
(`activityRecorderPolicy.ts`) asks `pgrep` once a minute, and before every
capture from when the app was seen in front until it quits.

## Lesson

A screenshot is not a silent read: other apps, and here another device, are
told about it. What is on the screen counts, not only what is in front.

## Not covered

- Tried with the app open on a Mac without a paired iPhone; the notice in
  WeChat itself was not reproduced here.
- When iPhone Mirroring is opened without ever coming to the front, up to a
  minute can pass before the recorder notices.

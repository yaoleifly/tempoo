# 807: Letters for five minutes

2026-12-31 · reported by a user · desktop, iOS, Android

## What happened

「为什么侧边栏里的 Workspace icon 渲染不出来？」 Every row in the herdr
sidebar, and the chat's header, showed its project's letter in place of its
logo. The screenshot was taken three and a half minutes after the other
computer's Alma had restarted for an update. That computer had the logos and
answered with all of them when asked by hand.

## Cause

The clients ask `/api/herdr/workspace-icons` every five minutes, and at once
for a folder not asked about yet. Three faults, found by reading the code;
each has a test that fails on the old desktop code. Which of them the
reporter's computer met is not known.

- **A failed ask counted as an answer.** The time was written down before the
  answer came, so an error or a 502, which is what a computer gives while its
  Alma restarts, stood for five minutes like a good one.
- **An answer to an empty list took the logos away.** After a restart the
  server says herdr is online before it has a first snapshot. A client asking
  then got `{"icons":{}}` with a 200, and put that in place of what it showed.
- **Desktop: some failures switched the poll off until Alma was opened
  again.** An older Alma answers a route it doesn't have with a 404 or its web
  app's page, and the check for that was "404, or a 200 that isn't JSON". The
  tunnel's own 404 (`unknown_host`) and an answer cut off on the way match it
  too. The polls for PRs, landed work, goals and swarms had the same check,
  and the recap had its 404 half.

## Fix

- After a failure the logos are asked for again in 2, 4, 8 … up to 60
  seconds; what was shown stays. On the desktop a timer redraws then, since an
  idle window draws nothing by itself.
- An empty list isn't asked about.
- `hdsNoRoute` is the one check for an older Alma on the desktop: a 404 that
  isn't the tunnel's, or a page (`<` first). All six polls use it. The phones
  have `iconAsk` / `IconAsk.of` for the logos.

## Checks

- `hds_wsicons_retry_test.go`: six ways to fail, the slowing down, what stays
  shown, an older Alma. On the old code the first three tests fail.
- `HerdrWorkspaceIconTests` (iOS) and `IconAskTest` (Android): how an answer
  is read, and the poll itself against a computer that fails the first time.

## Lesson

A poll with a long interval needs a second, short one for failures. "Asked"
and "answered" are two times; only the second may start the long wait. And
"never ask again" needs proof that the other side is old, not just an answer
that can't be read.

# 626: the failed send's card touched the bubble

2026-12-26 · Android app

## What happened

In a chat with a bot, a message that could not be sent had its "Not connected
to your computer." card right against it, with no room between. Both are the
same light grey, so the two read as one odd shape. An ordinary chat keeps
18 dp there.

## Cause

A messenger bubble carries its own room above it (4 dp inside a run, 16 dp
between runs), so in those chats the list adds none between rows
(`8ca947d195`). The cards under the last message are not bubbles and carry no
room of their own: they had relied on the list's. All three were affected,
the failed send, the "had not reached the model" line and the browser guide.

It showed in the frames recorded for postmortem 622 and was not noticed there:
those were read for the motion only.

iOS was not affected. Its list keeps the 18 pt between rows in every chat.

## Fix

The list's row gap and the footer's own gap come from one place
(`ChatListMath.rowGap`, `footerGap`) and always add up to `messageGap`.

## Lessons

- When a list stops adding room between its rows, look at every kind of row
  in it, not only the one the change was made for.
- Look at a recorded frame as a page too, not only for what it was recorded
  to show.

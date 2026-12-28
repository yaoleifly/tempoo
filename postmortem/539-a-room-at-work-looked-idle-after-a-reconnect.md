# 539: A room at work looked idle after a reconnect

2026-12-26 · Discord: LagunAPaTa · bot rooms · desktop, iOS, Android

## What happened

In a room, the line under the messages that says who is thinking, and for how
long, was sometimes gone while the title kept shimmering. Talking to another
bot and coming back brought it out again.

## Cause

The clients show that line only while the thread is generating. They learn it
from `thread_generating`, and on every connection from `generating_snapshot`,
which takes the place of all they knew.

A room's members think in threads of their own, so the room itself has no turn
in the server's registry, and the registry was all the snapshot was built from.
After any reconnect the room was idle for the client until the next
`thread_generating`, which comes only when another member takes the lead or the
round ends. The title reads `thinkingBotIds` instead, so it went on.

Second, a member without a model sent `thread_generating: false` for the whole
room along with its error. The room's own state still said it was at work, so
nobody told the clients otherwise while the other members went on thinking.

This was found by reading the code and shown by tests that fail on the old
code. The report itself was not reproduced on the reporter's machine.

## Fix

- The snapshot names the rooms whose members are at work, both when Go builds
  it alone and when Node is awake.
- A member without a model sends only its error. The room's state is said in
  one place, `syncRoomGenerating`.
- The desktop shows the line in a room for as long as a member thinks, also
  when the server left the room out, and counts from now when it never saw the
  start.

## Lesson

A snapshot that replaces what the client knows has to name everything the live
events name. Whoever adds a new source of `thread_generating` adds it to
`generating_snapshot` in the same change.

# 582: a plugin's skill typed by its short name was shown twice

2026-12-26 · X: @JingDi21 · Claude Code chats on desktop, iOS and Android

## What happened

`/hello Ann`, a skill that comes with a plugin, ran as it should. The desktop
chat added "Shown on the terminal" under it, as if it had left no trace. On the
phones the message stood twice for some twenty seconds.

## Cause

Claude Code records such a skill under its full name, `/demo:hello Ann`,
whichever name was typed.

- The desktop counts the recorded runs of a command to know whether it showed
  up, and compared the whole name: "hello" was not "demo:hello".
- The phones take a sent message's bubble away when the conversation holds a
  *user message* of the same words. A command is recorded as a notice, so no
  command's bubble ever matched, and each stood until its time ran out.

## Fix

- `CommandCount` lets a name without a plugin stand for the same name with
  one. A name typed in full has to match in full.
- The phones let a recorded command stand for the one that was sent, by the
  same rule and with the same arguments, and take away only that bubble.

## Lesson

What an agent records is its own wording, not what was typed. Compare the two
with a record made by the real program: a fixture written by hand held the
short name and passed.

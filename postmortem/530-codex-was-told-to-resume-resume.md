# 530: Codex was told to resume "resume"

2026-12-26 · X: @Xiao_mig · herdr, sleep, Codex

## What happened

A message sent from the phone to a sleeping Codex chat opened an empty
terminal, "Tab 2", in place of the chat. In it: `No saved session found with
ID resume`.

## Cause

To wake a chat, Alma starts its agent again with the flags it had, less the
session. `keptFlags` reads those flags from the old command line by a table
per agent. A flag that isn't in the table is taken to have a value when a word
follows it.

Alma starts Codex with `--no-daemon`, and that flag was never in Codex's
table. The first wake ran `codex --no-daemon resume <id>`, which is right. The
second read that line, kept `--no-daemon resume` as a flag and its value, and
ran `codex --no-daemon resume resume <id>`. So every Codex chat broke at its
second wake, restart or reopening from the archive.

Other switches of newer Codex versions were missing too (`--approve-for-me`,
`--strict-config` …), and `--add-dir`, `--enable` and `--disable` were read as
taking any number of values, when Codex takes one.

## Fix

- The table has Codex 0.180's flags.
- No flag takes the word that opens a session (`resume`, `fork`) as its value,
  unless it is known to have one. A switch Codex adds tomorrow can't do this
  again.
- Flags saved by an earlier Alma, for chats asleep or archived, are read once
  more before use. Those chats open after the update.

Both servers: `server-go/internal/herdr/restart.go`, `electron/herdr/restart.ts`.

## Lesson

A flag we add ourselves belongs in the table that reads it back. The test now
goes round three times: what a wake starts must be what the next wake can
read.

## Not covered

When an agent fails right after it starts, the chat's place in the list is
still replaced by the bare terminal. The conversation is in "Past chats".

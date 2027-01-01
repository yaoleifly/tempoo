# 768: The connection that forgot its foreign keys

2026-12-29 · X: @AHkyQJpDsSME0iw · server (chats, agents, database) · fixed in the version after 0.4.3177

## What happened

A video used Alma's source as an example of what to avoid, and someone asked us on X to check it. We went through its 28 claims against the code, one by one. Some were wrong, some had been fixed since, others were a matter of taste. These were right, and people could meet them:

- A chat, a room or a bot was deleted, and some of its rows stayed in the database: messages, runs, pictures in the gallery.
- A background task cut off by a restart was listed as completed.
- An agent stopped on Windows could leave the programs it had started running.
- A chat answered in Telegram or another channel sometimes showed Alma's own Markdown links as raw text.
- An SSH project's agent got its environment on the command line of `ssh`.
- Under load a save could fail with "database is locked" at once, without waiting.
- A database last opened before 0.0.78 lost the values of a few later columns of its providers on the first start.

## Cause

**The rows left behind.** SQLite takes a chat's messages along when the chat is deleted, but only on a connection where `foreign_keys` is on. Six places in the Go server switched it off, deleted, and switched it on again. The server has a pool of connections, and each of those three statements could land on a different one. So a delete that needed the rule ran without it now and then, and one connection stayed without it for good.

**The task.** At start the server looks for tasks that were running when it stopped. It marked them `completed`, because nothing else was going to finish them.

**Windows.** The agent's own process was ended first and its tree after that. By then the tree could no longer be found from its root.

**The links.** The text that teaches a model Alma's links was given to every chat, also to one whose answers leave through a channel that shows plain text.

**SSH.** The remote command was written with `export NAME='value'` in it, and a command line can be read by the other programs of the computer.

**The lock.** A Node transaction that reads first and writes later asks for the write lock in the middle. SQLite answers that with an error at once if another process wrote in between; waiting would not help it.

**The old providers.** The table was rebuilt with a fixed list of columns after newer columns had been added.

## Fix

- `foreign_keys` is on in the connection string (`store.go` `DSN`), so every connection has it, and no code switches it off. A delete that relied on the switch now removes the rows in the right order in one transaction (`DeleteThreadForGood`).
- A task cut off by a restart ends as `failed`, in Go and in Node.
- On Windows the process tree is ended first, then the agent.
- A chat that answers in a channel isn't taught the links (`ChannelChat`).
- The environment goes to the remote agent as the first line of its stdin, ahead of the protocol. Alma's log of the launch names the variables and not their values.
- Every write transaction in Node starts with the write lock (`.immediate()`).
- The providers table is rebuilt before the newer columns are added.
- An unused package (`@anthropic-ai/sandbox-runtime`) is gone, and so is a paragraph of the English docs about running code blocks, which Alma doesn't do.
- The Go server is built, vetted and tested on every push. Until now only the Node side and the apps were.

## Checks

- With the old code back, the new tests for the rows, the links, the lock and the old providers fail.
- `foreignkeys_test.go` asks every connection of the pool. `database-sqlite.immediate.etest.ts` also reads the source and refuses a write transaction without the lock.
- The remote start was run through a real shell and the real SDK on one computer. It was not run against a second computer over SSH.
- The end of a process tree on Windows is covered by a test of the order, not by a real agent there.

## Lesson

A setting of a connection is not a setting of the database. With a pool, anything set by a statement holds for whichever connection took it. It belongs in the connection string.

Criticism is worth checking claim by claim. About half of this list was right, and none of it had reached us as a bug report.

## Not covered

- Rows that stayed behind before this version stay. A picture left in the gallery can be deleted there.
- A room's lane that was replaced by a new one takes its usage along, so a room's usage can read too low.

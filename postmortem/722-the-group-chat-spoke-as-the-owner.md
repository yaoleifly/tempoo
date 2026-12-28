# 722: The group chat spoke as the owner

2026-12-28 · X: @0x0000001b · server, memory

## What happened

With "system notifications go to the main chat first" on, Alma reads the
computer's notifications and gives the ones that need work a thread of their
own. For somebody in busy WeChat groups, what the groups said then turned up
in Alma's memory, as facts about them.

## Cause

A message that is worth work is put in a thread as the turn's **user** row:
"[Incoming notification from WeChat — …]" and the text. That is right for the
model that answers it. But after every turn the memory step reads the last
messages and asks a small model for facts about the user, and it knows only
two kinds of line, `user:` and `assistant:`. A stranger's words under `user:`
are the user's words to it.

Emails and Telegram messages routed the same way had it too, and so did a
webhook's turn. Each such row says in its metadata what it is
(`personalRunId`, `webhook`), but the memory step was never given it.

## Fix

- The rows are told apart where they are read (`othersWords`): a routed
  message, a webhook's turn, and a notice about one. A task the owner handed
  out has a `personalRunId` too and stays the owner's.
- A turn that answered such a message is not read for memories at all, and no
  model is asked.
- When the owner writes in that thread, their words are read as before. The
  other lines are still sent, since the owner's may lean on them, but as
  `others:`, with a rule that they are never facts about the user. They no
  longer choose the language a memory is written in or whose it is.
- Node's own memory step, used when Go's cannot run, does the same.

## Checks

- Go: the rows as they are stored (routed, webhook, notice, a task, one that
  was compacted), and the whole step against a mock model: the turn a
  notification started asks nothing and stores nothing, the owner's next word
  in that thread is remembered. Both tests fail without the fix.
- vitest: the same rule in Node, and that both sides send the same text.

## Lesson

A row's role says who the model should answer, not who wrote it. Code that
learns about a person from a chat has to ask for the writer.

## Not covered

- Memories already made from such messages stay. They can be deleted in
  Settings → Memory.
- A summary made by a compaction mixes everybody's words. It is only skipped
  when the message just answered was somebody else's.
- The activity recorder (off by default) reads the screen, and so also a chat
  window that is open on it. Its memories are kept apart, and an app can be
  left out of it.
- Not run with a real WeChat.

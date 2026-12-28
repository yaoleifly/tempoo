# 658: Codex packed the old chats, and Alma stopped finding what was said in them

2026-12-27 · found while checking another report · agents, past Codex chats

## What happened

A Codex chat nothing was written to for about twelve days was still in the
list of past chats, and still resumed. But looking into it without resuming
said there was no transcript, and the search in what was said never found it.
On a computer with separate agent accounts, resuming such a chat of the
second account started it under the default login, which doesn't have it.
Nothing said why.

## Cause

Codex packs old rollouts: `rollout-….jsonl` becomes `rollout-….jsonl.zst` in
the same folder. Its own database goes on naming the `.jsonl`, so the list,
which comes from there, looked complete. Everything in Alma that wants the
file looks for a name that ends in `.jsonl`.

On a computer where Codex is used every day most of the chats of the last 60
days (the ones Alma lists) were packed.

Resuming was fine for a reason that isn't ours: with Codex 0.180.0 and a
made-up provider, `codex resume` unpacked the file in place about five
seconds after it began, before any message was sent.

## Fix

- `FindCodexRecord` gives a packed rollout when the session has no plain one.
  `FindCodexTranscript`, which the live chats use, still gives only the plain
  file.
- The search unpacks as it reads and writes nothing to disk.
- Looking into a chat needs a file that can be read from its end, so the
  rollout is unpacked into the user's own cache folder. When the next one is
  unpacked, copies past the sixth or not asked for in a day are removed.
  Codex's files are never changed.
- An account's folder holds a session whether it is packed or not.
- Codex packs and unpacks in place, and the listing of an old day's folder is
  looked at again only every 30 seconds. The other name is now tried when the
  listed one is gone, so a chat just resumed is found at once.

## Checks

- Tests: found when plain, packed, resumed, and both; the search, the page of
  the chat and the account with a packed rollout; the copies tidied; a file
  that isn't zstd; very long lines.
- The whole herdr and transcript packages; server builds for macOS, Windows
  and Linux.
- 120 packed rollouts written by Codex itself (521 MB), picked at random: all
  read to the end, 0.8 s in all. Only counts were looked at.

## Lesson

The list and the files are two sources, and the list went on being right
after the files had changed. A list that comes from an agent's database
should be checked against its files, in the shape the agent leaves them in
after weeks and not only on the day they were written.

## Not covered

- Past Codex chats of another computer: its packed rollouts aren't read.
- A packed chat of more than 2 GB can't be looked into; it says so. The
  search reads the first 1 GB of it.

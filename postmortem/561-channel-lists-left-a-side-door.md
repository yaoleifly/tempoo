# 561: the channel lists left a side door open

2026-12-26 · a private security report · Telegram and Discord bots · fixed in 0.4.3077

## What happened

With **Allowed User IDs** set, the Telegram bot refused direct messages from
anybody else, but answered in every group it was in. Anybody can add a bot to
a group of their own, so a stranger who knew the bot's name could reach the
agent from there. Tool calls of a channel run without approval (nobody sits at
the computer to answer), so this was worse than reading somebody's chat.

Discord had a smaller version: with **Allowed Server IDs** or channels set, a
direct message was always answered, and a message from a server the bot had not
loaded yet was taken for a direct message.

We know of nobody who used either.

## Cause

"Who may talk to the bot in a group is decided by who adds it" was written
into the code as a comment and never checked. Whoever adds a bot is not
necessarily its owner. On Discord "is this a server message" came from the
cache instead of the message's own `guild_id`.

## Fix

- Telegram, with a list of users set: a group is served only once the owner or
  a listed user has let the bot in there, by inviting it, @mentioning it or
  replying to it. Until then nothing of the group is answered, kept or shown
  to a model. After that everybody in the group can talk to it. A new invite
  decides it again. Buttons and reactions follow the same rule
  (`telegrambridge/groupgate.go`, `~/.config/alma/groups/allowed.json`).
- Groups the bot was in before the update stay open if the owner or a listed
  user is a member; Alma asks Telegram once.
- Discord, with servers or channels listed: a direct message is answered only
  for the owner and the members of those servers (`discordbridge/dmgate.go`).
  No answer from Discord means no.
- With no list set, nothing changes.
- The bots in Node (kill switches only) have the same checks.

## Lesson

- A list of who may talk has to be asked on every way in: direct messages,
  groups, buttons, reactions, invites.
- A question about permission that gets no answer is a no.
- Take a message's origin from the message, not from a cache that may lag.

## Not covered

- Everybody in an open group still reaches the agent, and its tool calls run
  without approval. Letting the bot in to a group means trusting that group.
- A group where the owner writes as an anonymous admin does not open by a
  mention: Telegram does not say who wrote it.
- Checked with fake Telegram and Discord servers, not with the real ones.

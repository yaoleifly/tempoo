# 688: The chat knew its bot, the conversation did not

2026-12-27 · X: @ycyc0421 · Plugin channels

## What happened

The owner allowed their own private QQ chat in Settings → Channels → Plugins and
picked a bot of theirs to answer there. The answers came from the bot's model, but
with the default bot's persona, memory and workspace. `alma` commands the agent ran
there also acted as the default bot.

## Cause

The bot a chat was given to is kept in the settings row of that chat. The turn
carried its id (`botId` in the generate frame), and the model was chosen by it.

Everything else asks a different question: *whose conversation is this thread?*
`resolveTurnBot` reads the thread's metadata (`botDm`, `botRoutine`, `botChat`,
`personalRun`) and falls back to the default bot. The base prompt, the memory
folder, the workspace and the environment of shell commands all go that way, and
the thread that plugin channels made for a chat had none of these marks. A guest's
chat never showed it: its persona is written into the turn's own context.

## Fix

- The owner's own chat with a plugin channel marks its conversation with the bot
  (`metadata.botChat`), the mark that chats started from a bot's page already have.
  A conversation made before the fix gets it from its next turn.
- A chat given to another bot goes on in that bot's own conversation, so one bot
  never answers out of another's history; given back, the first one goes on. `/new`
  ends only the conversation with the bot that answers there now.
- Guests' chats stay as they were: isolated, with no owner.
- Settings → Bots & Rooms lists the allowed chats of plugin channels on the page of
  the bot that answers in them, and can take one over or give it back. It edits the
  same settings row as the Plugins tab.

## Checks

- A contract test sends three messages through a plugin to a server with two bots
  and looks at what the model was sent: the right name each time, no text of the
  other bot's conversation, and the first one's history once the chat is given back.
  With the mark left out it fails.
- Unit tests for the mark, for adopting an old conversation, for `/new`, and for a
  guest's chat, which stays one conversation whichever bot answers.

## Lesson

The first version's test read the frame of the turn and found the right `botId`
in it. What the user gets is the prompt: a test of "which bot answers" has to look
at the request the model receives.

## Not covered

Tried with a test plugin only, not with a real QQ account. The phones do not show
the chats of plugin channels.

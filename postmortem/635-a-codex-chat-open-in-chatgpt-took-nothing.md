# 635: A Codex chat open in ChatGPT took nothing, and quit or forked when written to

2026-12-27 · X: @elespitter · chats with coding agents

## What happened

A conversation can be open in the ChatGPT desktop app and in a Codex terminal
at once. The person went on with it in ChatGPT, closed ChatGPT, and could not
pick the conversation up again: neither Alma's chat nor its terminal took a
message.

## Cause

- Since 0.180 Codex lets one program at a time write a conversation. A second
  one shows it read-only: "This conversation is open in another app … r to
  retry / Close it there and press R to continue here." It never looks again by
  itself. After the other app has gone, the terminal stays read-only until
  somebody presses r.
- That screen has no input box, and its letters are commands: r tries again,
  f forks the conversation, q quits Codex. Alma pasted the message into it all
  the same. A message with an f or a q in it forked the conversation or closed
  Codex, and Alma reported it as sent.

Alma's chat view does follow what is being written in ChatGPT: it reads the
conversation's own record, not the terminal. That part was checked and needed
no change.

## Fix

Before it types into a Codex terminal, the server looks at the foot of the
screen (`internal/herdr/heldelsewhere.go`). With the note there and no input box
under it, it presses r and waits for the box. Then the message goes in. If the
note comes back, nothing is typed: the send fails with the code
`open_elsewhere`, the text stays in the composer, and desktop, iOS and Android
say in the person's language that the conversation is open in another app.

The same step runs for terminals in the herdr TUI (`callroute.go`), next to the
one that closes "Resume paused goal?".

## Checks

- Real Codex 0.180 in a private Herdr Core, with a second program holding the
  conversation the way the desktop app does: a message sent while it is held is
  refused and nothing reaches the terminal; after the other program closes, the
  next message takes the conversation over and is answered. The same with a
  conversation picked in Codex's own list: 20 rounds, and the message went
  through in every one.
- `TestHeldElsewhere`, `TestAgentPromptTakesOver`, `TestOldHerdrTakesOver`.

## Lesson

A terminal program can put up a screen where text is not text. Before typing a
message, check that the box it is meant for is on the screen.

## Not covered

- The ChatGPT app itself was not run; a stand-in used Codex's app-server, which
  is what the app uses.
- Somebody typing in the terminal by hand still has to press r there.
- Codex's other read-only screens (an archived conversation, a sub-agent's) are
  not taken over.
- In 2 of the first 10 rounds Alma's chat view did not learn which
  conversation had been picked in the list, so it did not show it. The cause is
  not found: the next 10 rounds, with the matching logged, all went right.

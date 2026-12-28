# 636: Stop-and-send did not wait for the stop

2026-12-27 · X: @denia37x · desktop, chats with coding agents · yetone/alma#393

## What happened

With Settings → Chat → Follow-up messages on Steer, every Enter in a chat with
a coding agent at work pressed Esc in its terminal, waited 300 ms and sent the
message. The agent's turn was thrown away each time. An agent in the middle of
a command needs longer than 300 ms to stop: the message then landed in the turn
that was being cancelled, and was cancelled with it.

## Cause

- One setting stood for two different things. In Alma's own chats Steer hands
  the message to the reply that is running, and nothing is lost. In an agent's
  chat it was read as "stop, then send". Claude Code, Codex and Antigravity all
  take in a message while they work, so the Esc kept them from doing what the
  setting's name promises.
- The wait was a fixed time. Nothing looked at whether the agent had stopped.

## Fix

- Enter hands the message to the agent. ⌘Enter / Ctrl+Enter stops it first.
  Settings → Chat → Advanced → "Enter while an agent works" swaps the two.
  Follow-up messages is about Alma's own chats only.
- Stopping first now waits for the stop (`StopForSend`): it reads the agent's
  screen every 250 ms and sends once the screen has not shown it at work twice
  running, or once the host says it is idle. An Esc that went to a menu is
  pressed again after 2.5 s. After 10 s the message goes anyway.

## Checks

- `TestStopForSendWaitsForTheTurnToEnd`: an agent that takes long to stop, one
  that needs a second Esc, one that never stops.
- `TestE2EHdcInterruptSend`: with a real server, the message arrives after the
  turn has ended.
- The real Antigravity CLI was not run for this: a stand-in was slow to stop.

## Lesson

- Before one setting is used in a second place, check that it means the same
  thing there.
- A fixed pause is a guess about somebody else's program. Wait for what it
  shows, with a limit.

## Not covered

- On herdr TUI, Claude Code puts a prompt back into its box when it is stopped
  right after it started. That text stays there, as before.

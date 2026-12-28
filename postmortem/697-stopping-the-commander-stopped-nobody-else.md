# 697: stopping the commander stopped nobody else

2026-12-27 · X: @GoodMan_Lee · Legion

## What happened

A user wanted a Legion operation to stop and pressed Stop in the
commander's chat. The members went on working. The user had to look for
each member still at work and stop it by hand. After Alma was closed and
opened again, work they had stopped started by itself.

## Cause

Four things, each sensible alone:

- Stop ended one turn, the commander's. Members are chats and agents of
  their own, and nothing connected the Stop of the one to the others.
- A member that finished reported to its commander. A report is a message,
  and a message starts a turn: the stopped commander was woken, read the
  report and sent out the next round.
- The operation still counted as active. The stall watch saw nobody at work
  and told the commander to carry on, three minutes later or after the next
  start.
- Reports not yet delivered are kept on disk and sent again at the next
  start.

"Pause all" was no way out either. It asks everybody to finish their step
first, and it still delivered the reports.

## Fix

- An operation can be stopped: `Paused` with the reason `stop`, on disk.
  The turns of the commander and of every member are ended, and looked at
  again a few times, for a member that was just starting.
- The commander's lead record is held while it is stopped. Members' reports
  are kept, not delivered; reminders and the stall watch leave it alone; no
  new member can be spawned.
- Stop in the commander's chat does this, for an Alma chat and, on the
  desktop, for a coding agent in the agents list. A stop that only makes way
  for the next message (send now, regenerate) says so with `goesOn` and
  stops nobody else.
- The battle panel has "Stop all"; the CLI has `alma legion stop` and
  `alma legion resume`.
- Resume tells the commander that everybody was stopped in the middle, and
  who. Go on the briefing of a stopped operation resumes it too.

## Checks

- Unit tests for the stop from all three places, a member that starts while
  the others are being stopped, held reports before and after a restart, and
  Resume; a UI test of the panel in English, Chinese and Russian at 360 pt.
- Contract test against a real server and a mock model: Stop in the
  commander's chat ends both turns' requests, no turn starts afterwards, a
  spawn is refused, Resume sends the commander on. It also found 698.
- Not run: the same against real coding agents.

## Lesson

Stop is about the work, not about one turn. Whatever can start a turn by
itself (reports, reminders, watchers, recovery at start) has to ask first
whether the user stopped this, and the answer has to survive a restart.

## Not covered

- `/lead` without Legion: Stop ends the lead's own turn, as before.
- On the phones, Stop in the chat of a commander that is a coding agent in
  the agents list still ends only its own turn. Stop in a commander's Alma
  chat stops everybody there too, and Resume is in the battle page.

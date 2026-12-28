# 717: Alma could not tell which pi session a pane was running

2026-12-27 · X: @shenggxhz · agents list, agent chats (server, desktop)

## What happened

A pi started by another agent worked in the terminal, but its chat in Alma
said "Alma can't tell which pi session this pane is yet" and never changed
its mind. The reporter guessed at the options pi was started with. That was
right.

## Cause

Twenty ways of starting pi were run against a real pi and a real Herdr Core.
Eight that save a conversation were not recognised, for two reasons:

1. **Only pi's usual folder was looked in.** pi keeps its sessions elsewhere
   with `--session-dir`, `--agent-dir`, `PI_CODING_AGENT_DIR`,
   `PI_CODING_AGENT_SESSION_DIR` or `sessionDir` in its settings. Agents that
   start other agents use these a lot. The extension reports the session, but
   it isn't loaded with `-ne` or from another agent folder.
2. **A pi run by a script was taken for one that had left.** In
   `sh -c 'cd x && pi …'` the terminal's own process is a shell, and "an agent
   is reported, but the shell is in front" was the sign of an agent that had
   quit back to its shell. That is only true of a shell somebody types into.

And `pi --no-session` keeps nothing on disk, so there is no session to find.
The chat still said "yet", as if waiting would help.

## Fix

- `PiFolder` is where one pi keeps its sessions. It is worked out per pane from
  the command the terminal was started with (pi blanks its own arguments, the
  terminal keeps them), the environment of the pi process, and pi's settings,
  in pi's own order. Every lookup for that pane goes through it.
- A shell that runs a script (`-c`, or a file) isn't one that an agent goes
  back to, so an agent in it stays.
- The pane's transcript answers `session_not_saved` for a pi that saves
  nothing, and the desktop says so. The phones and older desktops show their
  general "this agent has no chat, use the screen view" for it.
- The extension reports a relative `--session-dir ./x` as a full path. It
  reported no file, which is also what `--no-session` looks like.

## Checks

- The same ways and three more after the fix, with and without the extension:
  16 are read, the ones started with `--no-session` are named as such, and two
  had written nothing yet. What is left is the first point below.
- The first version passed its unit tests, and the real run showed no
  `session_not_saved` at all. This time the run was wrong (it asked for panes
  by a field that terminals don't have), not the code. It was still the only
  way to know.

## Lesson

When something is recognised by where it usually is, list the ways it can be
elsewhere and run them all for real. A guess from the reporter's one picture
would have fixed one of the five ways to give pi another folder.

"Not yet" and "never" need different words.

## Not covered

- `pi -ne --session-dir …` typed by hand into a shell: pi blanks the arguments,
  and nothing else names the folder. The same goes for `--no-session` typed by
  hand without the extension: the chat still says "yet".
- A folder given through a shell variable or `$(…)` inside a script, when the
  extension isn't loaded.
- On Windows the environment of another process isn't read, so a wrapper script
  that sets `PI_CODING_AGENT_DIR` isn't followed there.
- pis on other computers are still looked up in the usual folder only.

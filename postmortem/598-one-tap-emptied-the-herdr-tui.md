# 598: One tap emptied the herdr TUI, and nothing moved it back

2026-12-26 · X: @darkodeve · herdr: moving chats between the herdr TUI and Herdr Core

## What happened

The note at the top of the agents list offered "Move to Herdr Core". One tap
moved every chat, at once and without a question. In the terminal the herdr
TUI was then empty. Nothing was lost, but it looked like it.

The way back was a right-click on each chat, one at a time, on the desktop
only. And it was missing exactly when it was needed: it showed only while the
herdr TUI had a workspace, which it no longer had.

## Cause

- The note said what is better about Herdr Core, not that the chats leave
  the TUI. For somebody who works in the TUI that is the main effect.
- A move of everything was treated like opening a page: the button did it.
- "The herdr TUI runs" was read from its workspaces. A running TUI without
  any counted as closed.

## Fix

- Moving everything asks first, in a dialog that says how many chats leave
  the TUI and how to reach them afterwards (`hc`). "Move the rest" of a move
  already agreed to doesn't ask again.
- Everything goes back the same way: from the note after a move, or at any
  time from the list's More menu. On the desktop, iPhone and Android.
- `POST /api/herdr/move-to-tui {"all": true}` starts it and `/ws/herdr`
  reports progress (`back`), as for the other direction. `on_core` says how
  many chats can go back; it doesn't depend on the TUI's workspaces.
- After moving back, Alma remembers that this computer stays on the TUI and
  no longer offers the move, nor makes it by itself. The menu still can.
- Checked with a real herdr TUI and a real Herdr Core under a home of their
  own: two agents and two shells went over and came back, each agent with
  the session it had.

## Lesson

An action on everything the user has open needs a question that names the
effect, and a way back as short as the way in. Check the way back from the
state the action leaves behind, not from the one it started in.

## Not covered

- A chat at work stays where it is until it is idle; "Move the rest" takes
  it later.
- A chat on an extra agent account stays on Herdr Core: the herdr TUI starts
  agents without an account's folder.
- Chats on other computers reached through Herdr Core stay there.
- A split's panes come back as separate tabs, and a plain shell is a new
  shell in the same folder.

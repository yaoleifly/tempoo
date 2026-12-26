# 520: "Keep the computer awake while agents work" ignored the agents in herdr

2026-12-25 · X: @wfg77177 · desktop (macOS, Windows, Linux)

## What happened

- Settings › General has a switch, on by default: "Keep the computer awake while agents work".
- With Claude Code or Codex at work in herdr and nobody at the keyboard, the computer went to sleep all the same, and the turn stopped until someone woke it.
- We made it worse on X. Asked whether the switch covers sessions in herdr, we answered yes from the words of the setting, without reading the code behind it.

## Cause

`ux22AwakeSync` takes the hold on idle sleep while `a.generating` has a reply or a subagent runs. Both are Alma's own. The switch came (2026-11-17) when that was all Alma ran; the panes of herdr joined the same window later, are called agents everywhere in it, and were never added to the hold.

## Fix

- `ux22WatchAgents` follows this computer's herdr store and takes the hold while any pane has an agent that is `working`: not one waiting for the user, not one Alma put to sleep, not a plain shell.
- The hold outlasts the last working agent by 45 seconds. Between two tool calls an agent can read as done for a moment, and the link to the server can drop and come back.
- Only a change of the answer is posted to the UI thread, and it doesn't redraw the window.
- Off with the same switch, and with Use Herdr off. Another computer's agents run on that computer, and its own Alma holds it.
- Close ends the watch before it lets go, so nothing posted late takes the hold back.

Checked with a real build on macOS, an agent reported to an isolated herdr, and `pmset -g assertions`: no hold while the agent is idle, `PreventUserIdleSystemSleep` named "Alma's agents are working" within 5 seconds of the turn's start, gone 45 seconds after its end.

## Lesson

- A setting that says "agents" covers every kind of agent the app shows. When a new kind arrives, search for the settings that already speak of it.
- Answer "does it cover X?" from the code, not from the label.

## Not covered

- A laptop with its lid closed still sleeps; macOS makes an exception only with power and an external display attached.
- The hold on Windows and Linux uses the same call as Alma's own replies and was not measured there again.
- An agent herdr keeps reading as working, though it has hung, holds the computer awake until its pane is closed.

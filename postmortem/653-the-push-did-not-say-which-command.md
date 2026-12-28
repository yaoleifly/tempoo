# 653: The push did not say which command

2026-12-27 · X: @keyse_as · herdr agents: pushes, notification Allow and Deny

## What happened

"The bar for me: one notification that says what decision is blocked and what happens if I say yes." An agent that waited for approval reached the phone as "Do you want to proceed?", with Allow and Deny under it. Which command, and why, was only on the screen inside the app.

Looking at it turned up three more:

- Codex's approvals, and Claude Code's on a narrow pane, had no Allow and Deny at all, although the app itself could answer them.
- Allow and Deny on a notification checked that the agent still asked the same question with the same choices. Claude Code asks "Do you want to proceed?" of every command, so an answer to an older notification could go to the next command.
- The Go server read a choice that wraps onto a second row as two things. Long choices, and most Chinese ones, came out cut or not at all.

## Cause

The push took the row right above the choices as the question. In Claude Code and Codex that row is the same for every command; what it is about is in the panel above.

The buttons came from a check written for Claude Code's wide panel only. The phone's own check compared the question and its choices, and left out what they were about, although the app's card has compared that since it could answer.

The prompt parser exists five times: the shared TypeScript, the server's Go, the desktop's Go, Swift and Kotlin. Wrapped choices were added to four of them on 12-13. The server's Go copy was missed, and no test held it to the others.

## Fix

- The push says it in one line: `Run: rm -rf build && pnpm build:server (Rebuild from a clean folder)`, `Edit: a.go, b.go and 2 more`, or the question with its choices. A command the pane shows only the end of starts with `…`. Keys and passwords in it are masked, since it shows on a lock screen. Android's own notifications, made while the app is connected, say the same.
- Codex's approvals and narrow panels get Allow and Deny.
- Allow and Deny send nothing unless the command or change above the choices is still the one the notification showed. The notification then says that the question changed.
- The server's Go parser reads wrapped choices.

## Checks

- One table, `server-go/internal/herdr/testdata/alertask-screens.json`, says what each of 30 or so real panes reads as. The TypeScript, Go and Kotlin tests all run over it.
- Codex 0.180's own approval panels for a command, a script, a long command and an edit, wide and narrow, were captured from the real program and are among them. Deny's keys were sent to it in one write: nothing ran, and no file changed.
- iOS and Android: the same command passes, another command with the same question does not, nor does another change to the same file.

## Lesson

A yes needs its object. Wherever an answer can be given away from the screen, the thing it answers has to be shown there, and compared again before the keys go out.

A parser that is copied five times needs one table of real screens that all five run over.

## Not covered

- Antigravity's approvals say what they ask, but have no Allow and Deny on the notification yet.
- The desktop's own notification still says "Needs your input".

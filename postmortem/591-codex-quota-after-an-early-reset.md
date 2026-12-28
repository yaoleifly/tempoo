# 591: Codex's remaining quota stayed at the old figure after an early reset

2026-12-26 · X: @Coffee12s · GitHub: #245 · server: quotas

## What happened

OpenAI can reset a Codex limit before its time. Alma went on showing the
figures from before the reset, and pressing Refresh changed nothing, until
the next message was sent in Codex.

## Cause

Alma read Codex's limits only from the session records Codex writes: each
answer notes the limits it came with. With no new answer there is no new
note. `Refresh` read the same files again. A window past its own reset time
was already shown as whole, so only an early reset stayed hidden.

A second fault made it worse: the record touched last was taken as the
newest. Opening an old session touches its file without new limits, so
yesterday's figures could stand in front of today's, without their date.

## Fix

- `codex app-server` answers `account/rateLimits/read` in about 0.3 s, with
  Codex's own login. Alma reads no token
  (`acproutes/codexlimits.go`).
- The records stay the first source: while Codex is in use they are current
  and cost nothing. Codex is asked when they are more than 10 minutes old, at
  most every 10 minutes, and only if it was used in the last 7 days. Refresh
  asks at once.
- The time written beside the limits decides which figures are newer, not the
  file's own time.
- If Codex can't answer (offline, signed out, a version without the method),
  the records are shown as before, with their date.

## Lesson

A figure that somebody else can change needs a way to ask them. A Refresh
button that reads the same file again is not a refresh.

## Not covered

- Claude's figures come from Claude Code's own notes in the same way; Refresh
  already asks Anthropic, but an early reset shows by itself only after Claude
  Code is used again.
- Codex installed only inside the ChatGPT app, with no `codex` command: the
  records are the only source there.

# 590: a folded run of steps kept showing its last steps, and OpenCode had no model picker

2026-12-26 · X: @elespitter · Agent chats (herdr) on desktop, iOS and Android

## What happened

Three things, reported together with a screen recording of the iPhone app:

1. While an agent works, its current run of steps shows a line ("Ran 2
   commands") and the last four steps under it. A tap on the line turned the
   chevron and left the steps where they were.
2. An OpenCode chat had no way to choose a model.
3. The setting for how tool calls start was on the User Interface page, under
   Editor, named "Tool Card Default Expand"; the one for thinking was on the
   Chat page. The reporter looked for both and found neither. The phones had
   neither.

## Cause

- The run kept one bool, open or not, for three things it can show: only its
  line, its last steps, all of it. "Not open" meant the last steps while live,
  so a folded live run and an untouched one were the same. The tap was stored
  and could not be seen.
- On desktop the first drawing also *stored* the default as if the reader had
  chosen it, so the two could not be told apart later either.
- OpenCode has no `/model` command that takes a name, and its 2.x window has no
  `--model` flag, so Alma's two ways to choose an agent's model both missed it.
- The desktop's chip for a running chat took "the agent has no `/model` in its
  list of commands" for "the agent is busy". Grok's list has none, so its chip
  could never be clicked. Nothing failed there either.

## Fix

- What a run shows is one of line, last steps, all. Until the reader taps, the
  setting decides and nothing is stored. A tap folds whatever shows to the
  line, and a tap on the line opens all of it. The choice stays when the run
  settles.
- OpenCode 2 keeps its sessions in a background service. The server switches a
  running chat's session there, and starts a new chat on a session made with
  the chosen model. The clients offer it only when the server says it can
  (`switch` in `/api/herdr/models`), so an older server shows no dead chip.
- OpenCode's service answers with an empty list, and no default model, the
  first time it is asked about a folder, then loads it. The server asks again
  for up to about three seconds before it believes there are none.
- A chip is clickable by the state of the pane, not by a list of commands.
- "Tool calls" (Auto, Expanded, Folded) and "Fold thinking" are next to each
  other, on desktop under Settings → Chat → Responses, and on both phones.

## Lessons

- When a control can show three things, two values can't hold them. Look for
  the pair that looks the same and is not.
- Don't store a default as if someone chose it.
- Run new code against the real program before shipping it. The unit tests
  were green with answers recorded from a folder that was already loaded; the
  first real start was refused with "OpenCode didn't list its models".
- `GET /api/model` of OpenCode carries API keys in `settings`. Only the id, the
  name, the provider and the levels are read from it, and nothing of it is
  logged.

## Not covered

- OpenCode on another machine of Herdr Core: a new chat takes a model there, a
  running one can't be switched and says so. The same for an OpenCode started
  with `--standalone` or `--server`.
- OpenCode 1: a new chat takes a model; a running one is switched in its own
  window.

# 522: pi warned of a skill collision at every start

2026-12-25 · Discord: cheng · Alma's skills for coding agents (server)

## What happened

- After Alma ran once, pi 1.11.0 opened with `[Skill warnings] "alma-computer-use" collision`, and the same for each of Alma's other skills.
- Codex didn't warn, but listed the same skills twice, so every Codex session paid for the text twice.

## Cause

Alma wrote its built-in skills into the skills folder of each installed agent, `~/.agents/skills` among them. That folder isn't one agent's own: pi (since 0.54), omp and Codex read it beside their own. They found each skill in two places. omp hid it, because it drops an identical copy silently.

## Fix

- `~/.agents/skills` is written first. While a skill is there, pi, omp and Codex get no copy in their own folder, and the copy Alma wrote there before goes at the next start.
- Claude Code has its own copy as before. So has every agent when there is no `~/.agents`, or when it can't be written.
- `alma-swarm` still goes to each agent's own folder. It stays out of `~/.agents/skills`, because agy reads that folder and has a `/swarm` of its own.
- A copy without Alma's marker is the user's and is never touched. Nor is one that is another agent's copy through a linked folder.

## Lesson

- Before writing a file for several programs, list what each of them reads, not only where each keeps its own.
- "Installed for all agents" was tested by counting files. The check that finds this is starting the agent and reading its first screen: with the old folders pi 1.11.0 warns, with the new ones it doesn't.

## Not covered

- An older pi (before 0.54) or Codex that doesn't read `~/.agents/skills` has only what is in its own folder, so it goes without Alma's skills until it is updated. Which Codex version began to read it was not looked up; 0.180.0 does.

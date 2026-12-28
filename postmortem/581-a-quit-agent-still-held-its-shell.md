# 581: an agent that had just been quit still held its shell

2026-12-26 · X: @JingDi21 · GitHub: #242 by qianxi-00 · Restarting an agent, and its flags on Windows

## What happened

Restarting an agent from its chat failed with "pane … is not an available
shell: agy is running", for an agent the restart itself had quit a moment
before. On Windows, an Antigravity agent that slept and was woken came back
without `--dangerously-skip-permissions`, and asked about every step again.

## Cause

Two separate ones.

- **The last status outlives the agent.** Herdr Core keeps the status a program
  reported until another replaces it. After Ctrl-C, and after a SIGKILL, it
  still said "claude-code, idle" six seconds later, while the terminal's
  foreground was the shell again. The list of terminals went through
  `DropLeftStatus`, which knows this. Reading *one* terminal did not, and that
  is what a restart does: it waited for its shell for five seconds, tried, and
  was refused.
- **A Windows path has no `/`.** `keptFlags` found the agent's own program in
  its command line by the part after the last `/`. `C:\…\agy.exe` has none, so
  no program was found and *every* flag was dropped, for every agent, on
  restart, sleep and archive.

## Fix

- `shellNow` is the one way to read a terminal before something is started,
  slept or handed over in it. It drops a status left at a bare shell. On
  Windows, where the foreground is the shell even while an agent runs, it looks
  at the processes under the shell first.
- Starting an agent also waits for the *new* agent's status, not the old one's.
- `programAt` finds the program by either kind of path, without its `.exe`,
  `.cmd` or `.js`, or by the npm package it runs from.

## Lesson

When one reader of a source has to correct what it says, every reader has to.
Put the correction where the value is read, not in the one list that showed the
problem.

## Checked

Against a real Herdr Core of its own on macOS: an agent started, refused while
it runs, quit with Ctrl-C, and started again at once. The Windows rules are
covered by unit tests with Windows process lists and paths; they were not run
on a Windows machine.

## Not covered

Flags already lost from a sleeping agent's record can't be brought back: that
agent has to be started with them once more.

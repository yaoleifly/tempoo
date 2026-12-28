# 531: Legion took the only squad there was

2026-12-26 · X: @0x0000001b · legion

## What happened

With a squad set up for project A, a task given in project B went to A's
squad. Its soldiers worked in A's folder on B's task.

## Cause

Two places chose a squad without looking at the project:

- `alma legion deploy` sends the folder it runs in. When no squad was set up
  there and only one existed on the computer, the server took that one.
- The Legion page opened on the squad last looked at, also when it was opened
  from another project. The deploy dialog didn't say which folder it was for.

## Fix

- A folder finds only the squad set up in it, in a folder above it that is the
  same project, or in the same git repository (a worktree counts). With none
  there, the command fails, names the squads there are and says how to set one
  up. `--squad` still reaches any squad by name.
- The skill tells an agent to deploy in the folder of the task's project, and
  to use another project's squad only when asked.
- The Legion page opens at the project in view: the shown agent's folder, the
  open chat's project, or the project the list is kept to. The deploy dialog
  shows the squad's folder.

Both servers: `server-go/internal/legion/place.go`, `electron/legion/place.ts`.

## Lesson

"There is only one, so it must be that one" is a guess. It is right until the
second project.

## Not covered

Phones list every squad with its folder's name; the person picks one there.

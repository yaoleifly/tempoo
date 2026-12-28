# 648: the board only knew the workspace's name

2026-12-27 · X: @Gordo_Cheung · boards, Legion, desktop + server + phones

## What happened

Somebody made a workspace on the coding agents' side, tied to a folder, and
then wanted a Legion and a board for it. The Legion could not pick it: the
workspace is no Alma project, and the page fell back to another project. The
board could be tied to it, but later failed to read it, and then showed and
started work in a different project. Their way out was an order nobody could
know: the project in Alma first, the workspace second, Legion and board last.

## Cause

1. A board (and a card) kept only the workspace's **name**. Once that
   workspace was closed or renamed, the name was looked up again: another
   workspace of the same name got the chat, and failing that the only one
   whose name *contained* it ("site" went to "site-old").
2. The place was put together from two halves. A card with its own workspace
   and no folder took the board's folder, so the chat ran in one project's
   workspace and another project's folder.
3. "Sync from agents" put **every** agent chat of the computer on the board,
   whatever the board's project was.
4. The Legion page listed Alma's projects only. Opened from an agent whose
   folder is no project, it silently took the first project of the list.
5. A squad with a folder and no project started its Alma members in the
   default workspace.

## Fix

- A board and a card keep the workspace's folder beside its name
  (`workspaceFolder`). The folder says which workspace is meant. When it is
  closed, a new one is opened in that folder. Two open ones of one name and no
  folder known: the card says so and asks to pick, instead of guessing. A name
  is never matched in part.
- A card's place is taken whole: its own, or the board's.
- Sync takes the chats of the board's place: its workspace, its folder, or a
  worktree of its repository. A board without a place still takes them all.
- The place pickers (desktop, iOS, Android) show the folder when two
  workspaces have the same name.
- Legion's project menu lists the folders of the agents' workspaces too, and
  "Add Project". Assembling for such a folder adds it as a project first.
  Opened from an agent's chat, the page is for that chat's folder.
- A squad without a project runs its Alma members in its folder's project.

## Checks

- `server-go/internal/board/place_test.go`, `electron/board/place.test.ts`:
  same names, a closed workspace, a renamed one, a card's own place, sync.
- `desktop-native/internal/app/bd_place_test.go`, `lg_places_test.go`: the
  pickers, and assembling for a folder that is no project, or one the server
  knows and the list doesn't.
- `TestAlmaMembersInTheFoldersProject` (server), `testPlacesOfOneName` (iOS),
  `placesOfOneName` (Android).

## Lesson

A name shown to people is not an id. Where a thing is found again later by a
name, two things can have it, and the thing can be gone; keep what makes it
that one (here: its folder) next to the name, and say so when it is not
found. Taking the nearest match turns "not found" into work done in the wrong
project, which is worse than an error.

## Not covered

- Boards made before this have a name and no folder. The folder is learned
  the next time one open workspace has that name; until then two of the same
  name ask to be told apart.
- Work already started in the wrong project is not moved.

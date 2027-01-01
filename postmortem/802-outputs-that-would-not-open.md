# 802: Outputs that would not open

2026-12-31 · reported by the maintainer · desktop

## What happened

The Outputs panel of an agent chat listed three files. None of them could be
opened or previewed: a click only marked the row, a double click did
nothing, and nothing said why.

## Cause

- The agent had worked in git worktrees and removed them when it was done.
  The list is read from the chat, so it kept naming files that were no
  longer on the disk.
- For a file that is not on the disk, the preview, the editor and the
  double click each returned early, in silence.
- The same early return covered every file of a chat on another computer.
  Some of those paths were also looked up on this computer's disk, where the
  same path can hold a different file.

## Fix

- One click, or Enter, opens a file.
- A file that is gone opens as the chat last left it: the whole text when
  the chat wrote it whole, with later edits applied, else its changes one by
  one. A quiet line on top says the file is no longer there.
- The server sends at most 4000 characters of each text a tool was given. A
  text cut that way is never shown as the whole file.
- A file of a chat on another computer is read from that computer, never
  from the same path here.
- A file that is gone and that the chat has no text for is left out.
- Attach and the editor button show on the row under the pointer.

## Checks

- `TestOutWhole`, `TestOutPatchMade`: when a text counts as the whole file.
- `TestOutGoneFilesOpen`, `TestOutFileRemovedWhileOpen`, `TestOutFarFiles`,
  `TestOutRowOpensOnce`
- `TestE2EOutPanel` opens a file whose folder was removed, light and dark,
  with pictures.

## Lesson

A row that can be pressed must do something, or say why it can't. When a
list is built from a record and its rows open things on the disk, test it
with the things gone.

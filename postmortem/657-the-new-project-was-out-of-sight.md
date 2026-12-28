# 657: the new project was added where nobody was looking

2026-12-27 · X: @Gordo_Cheung · desktop sidebar

## What happened

Somebody added a project from a folder and saw nothing change in the list. They
took it for a failure and added it again, several times.

## Cause

The project was there. Projects stand in the list by name, so a new one lands
anywhere in it, and the list did not move. Three things could also hide it: a
project without chats may be inside the fold of empty projects, a filter may be
set, and another workspace may be picked. A folder that was a project already
gave no answer at all: the server returned the old one, and the list stayed as
it was.

A folder dropped on the sidebar had a fault of its own: it never joined the
picked workspace, as one added from the button does.

## Fix

Both ways of adding go through `sbProjectAdded` (`sb_reveal.go`). It opens the
fold, clears a filter that hides the project, switches to its workspace,
scrolls to its heading and lights it for 1.8 seconds. A folder that was a
project already is shown the same way.

## Checks

`TestProjectAddedIsShown`, light and dark: a new project, one that was there,
one in the fold, one behind a filter, one in another workspace.

## Lesson

An action that puts something in a sorted list has to show where it went. "The
data is right" is not an answer the user can see.

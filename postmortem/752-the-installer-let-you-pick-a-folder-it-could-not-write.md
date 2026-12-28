# 752: The Windows installer let people pick a folder it could not write

2026-12-28 · X: @CY_Chase_X · desktop, Windows installer

## What happened

Someone chose `C:\Program Files\Alma` on the installer's folder page and pressed Install. The first file failed:

    Error opening file for writing:
    C:\Program Files\Alma\THIRD_PARTY_NOTICES.md
    Abort / Retry / Ignore

None of the three buttons gets Alma installed, and nothing says why.

## Cause

Alma installs for one user and never asks for administrator rights (`RequestExecutionLevel user`), so that updates can run without a prompt. `Program Files` needs those rights. The folder page still accepted any folder, and NSIS only finds out at the first file it writes.

## Fix

`nsis.go`: leaving the folder page now tries the folder first (`CheckInstallDir`). It makes the folder and one small file in it, and removes the file again. If that fails, one message says that Alma can't write there, that it installs for this user only, and which folder works. That folder is already filled in when the message closes, so the next click on Install goes through.

A silent run (`/S`, every update) has no folder page and is unchanged.

`AllowSkipFiles off`, which would take the Ignore button away, was not used: silent updates rely on how that box answers while the old Alma is still closing.

## Checks

- `TestInstallerFolderPage` builds a real installer on Windows and drives its window: a folder whose permissions deny writing, without the check (the box above appears) and with it (the message, the new folder, then a complete install). It also runs the installer with `/S`.
- `TestInstallerChecksTheFolder` keeps the check in the script on every system.

## Lesson

A page that lets people choose should test the choice while they are still on it. An error from the middle of the work can only offer to abort.

## Not covered

- The message is in English, as is the rest of the installer.
- An installer that offers to install for everybody, with administrator rights.

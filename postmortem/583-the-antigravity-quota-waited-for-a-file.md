# 583: the Antigravity quota waited for a file most computers don't have

2026-12-26 · X: @Coffee12s · Quota left at the foot of the desktop sidebar

## What happened

The foot of the sidebar showed what is left on Codex and nothing of
Antigravity, for someone who uses both.

## Cause

Before running `agy usage`, Alma looked for
`~/.gemini/antigravity-cli/antigravity-oauth-token` and took a missing file for
"signed out". agy keeps its login in the system's keyring. It writes that file
only where it can't reach one: over SSH, or in its background daemon. The
computer the feature was built on had been used both ways and had the file, so
it worked there.

The check was there so that nobody would be shown a login page they hadn't
asked for. Nobody had looked whether that happens. It doesn't: signed out, agy
1.6.4 prints "Please sign in to view account usage" and ends in about a second.

## Fix

Alma asks agy whenever it has been used on this computer, and takes that
sentence for "signed out". Any other failure keeps the numbers known, as
before.

## Lesson

Another program's files are its own business. Ask the program where it can
answer, and check a guard against the thing it guards from: this one guarded
from nothing and hid the feature.

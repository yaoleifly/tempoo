# 540: A chat waited on an OK it never asked for

- **Reported**: 2026-12-26, fan (Discord): the phone's live notification and the chat list both say
  "waiting for approval", but opening the chat shows nothing to approve, and it stays there
- **Affected**: Android up to 10.27 and iOS 1.69 up to 202612260048
- **Severity**: high: the turn cannot go on from the phone at all

## What happened

The server asks for an OK in three places: a command (`turns/bash_gate.go`), a script the model runs
(`turns/native_runscript.go`, source `ptc`) and an ACP agent's own tool (`acpsession/updates.go`,
source `acp`). All three go out as the same request, and the phones list all three: that is where
"waiting for approval" in the chat list and in the notification comes from.

The card with the buttons had a narrower idea of what a request is. It was drawn inside the message
row, under the step it belongs to, so it needed a step with the same call id, on a row on screen. The
card over the composer, made for the personal chat, only took requests of its background runs, and only
those with a command. Nothing showed the rest:

- the personal chat draws no steps, so a request of its own turn had no row to sit in;
- a subagent's step is on the subagent's page, not in the chat that is waiting;
- a request from an ACP agent or a script has no command, and its step may not be there yet.

So one list said "waiting", another list decided what to draw, and where they differed the person saw a
chat that thinks for ever.

Found by reading the code. The report's picture is the personal chat, and the first two cases fail in a
test on the old code; the reporter's own phone was not looked at.

## Fix

- One card, over the composer, in every chat, for every request that counts as waiting there
  (`composerApprovals`, `ComposerApprovals.kt` / `.swift`). It is drawn from the same list the status
  comes from. The row keeps its card only on a subagent's own page, which has no composer.
- A request without a command shows its message instead of an empty card.
- Android: Deny and Allow sit on the ringing notification and on the live one (`ApprovalActions.kt`), so
  it can be answered without opening the app. Allow asks for the phone to be unlocked first, and an
  answer that cannot be delivered says so.

## Rules

- What says "waiting for you" and what offers the answer read the same list. A state with no way out of
  it on screen is a dead end.
- Never hang a request on the step it came from: a step can be folded, on another page, or not there yet.
- A new source of requests has no `command`: draw it from its title and message.

Tests: `ApprovalOverComposerTest`, `ComposerApprovalsTest`, `ApprovalActionsTest` (Android),
`ComposerApprovalsTests` (iOS). On the old code two of the three in the first fail.

# 616: a second go nobody could give

2026-12-26 · X: @Gordo_Cheung · Legion

## What happened

A Legion operation stopped in the middle. The user had clicked Go, the
squad was at work, the user wrote the commander a note, and the commander
filed the plan again. After that it said it was waiting for the user's go,
and the panel had no Go button to click.

## Cause

`Plan()` answered `wait: true` whenever the squad confirms its briefings,
whatever the operation was doing. The command line turned that into "Wait
for their go; start nobody meanwhile". The phase stayed `battle`, though,
and all three clients draw Go only in `briefing`. `Confirm()` does nothing
in `battle` either. The commander waited for the user, the user for the
commander.

The same call hid three more faults:

- It replaced the rounds and kept the round number. A plan with only what
  was left made the next round skip work, or end the operation as "the last
  round".
- The times of finished rounds and the user's conflict choices were lost.
- `alma legion go --plan` looked up its members' pieces by the round's place
  in the filed plan, so they could come from the wrong round.

## Fix

- The go is asked for once. A plan filed after it changes what comes next
  and waits for nobody.
- Started rounds stay, with their times. A new plan may name them again (by
  title or by the same work) or leave them out.
- A conflict keeps the user's choice while its file and its members are in
  the new plan.
- The command line says which round comes next, and lists conflicts nobody
  has decided. When the plan has no new round it says so.
- The desktop keeps a pick with its files instead of the conflict's number,
  which a new plan hands out again.

The fix is in the server, so it also works with older phones.

## Lesson

"Wait for the user" is a promise that the user can see what is waited for.
Whatever answers `wait` must also set the state that draws the button, and a
test should walk through both.

## Not covered

- The Node copy in `electron/legion/legion.ts` still answers the old way. The
  shipped server answers these calls in Go.
- An operation that is stuck already is not released by the update itself:
  the stall watch reminds its commander, or the user tells it to carry on.

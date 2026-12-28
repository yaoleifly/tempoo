# 609: The squad stood still and nobody was told

2026-12-26 · X: @GoodMan_Lee · Legion (server)

## What happened

On long tasks a Legion squad often stopped and had to be woken by hand, and the rules given with the task were forgotten after a while. The same instructions and models kept going in other agents.

## Cause

There was no single fault. Reading the whole path of an operation showed several ways to stop for good, and two ways to lose the instructions.

Stopping:

1. **Nobody watched the commander.** A commander whose turn ended (an answer without a next step, a provider error, a restart) was only started again by a member's report. With no member at work there was no report, so nothing ever happened again.
2. **Messages lived in memory.** What the server still had to tell a busy commander, and a member's stop not yet reported, were lost with a restart. The commander then waited for a member that was long done.
3. **One failed try dropped a report.** When the commander's turn did not start (provider down for a moment), the report counted as told.
4. **The budget.** The default was $5, which a squad of several agents spends early in a long task, and the operation paused. "Raise" made it 1.5 times the old budget, which could still be under what was already spent, so it paused again 30 seconds later. A higher budget set in the standing orders did not lift the pause. The commander was told "paused by the user".
5. An answer to a member's question was marked as answered before it was sent. When sending failed, the question was gone and the member kept waiting.

Losing the instructions:

1. The standing orders were said once, in the commander's first message. A long conversation is cut down to a summary, and the orders went with it. Members never got them at all.
2. Members got only the piece the commander wrote for them, not the user's own task. A task was cut at 4,000 characters, a planned piece at 400, and the full text of a piece in the plan was dropped when the user confirmed the briefing first.

## Fix

- The server looks at the commander's state while an operation is active. Nobody at work and nothing happening for 3 minutes: the commander is told where the operation stands and what comes next, up to three times. After that the user gets a question and a notification. A commander the user stopped by hand is not started again; the user is asked.
- A member that was asked to start and has not after 5 minutes, or works for 30 minutes (or twice the estimate) without a word, is reported to the commander once.
- Messages to the commander and unreported stops are kept in the files and told after a restart. A turn that does not start is tried again for 10 minutes.
- The default budget of new squads is $20. "Raise" starts from what was spent. A budget that covers the cost lifts the pause, and the commander is told the real reason.
- An answer counts only once the member has it.
- The standing orders and the task are in the commander's context at every turn, in every report to a coding agent that commands, and in every member's brief. A change to the orders is told at once.

## Lesson

- An operation that depends on messages needs somebody who notices that no message comes. "Waiting for the next event" is only safe when something is sure to raise one.
- A rule said once at the start of a long conversation is not a rule. Say it where it is used.
- A queue that matters belongs in the file next to the state it describes.

## Not covered

- The reporter's own operation was not seen; the causes come from reading the code and were reproduced in tests with a fake commander, not in a long real operation.
- A commander on another computer is not watched, as its state cannot be read from here.
- A turn that hangs without ending still counts as "at work".
- The old Node twin (`ALMA_NODE_LEGION=1`) is unchanged.

# 760: Everybody was faster than the slow bot

2026-12-28 · X: @Fghvayxs · Bots, rooms

## What happened

In a room, the owner sent several commands one after the other without naming anybody. Some of the Bots never spoke. Their turns ran, sometimes for minutes, and then nothing came, or the room showed them as timed out.

## Cause

Four rules, each made to keep a room from talking in circles, also hit a Bot that had not said anything yet.

1. **HELD without end.** A draft written before a newer message is held, and the Bot thinks again. An owner who keeps writing was allowed one hold. A teammate's post was not counted that way, and a new message from the owner set the count back. A Bot that needs 40 seconds in a room where something is posted every 12 was held every time.
2. **Dropped past the ceiling.** After six holds the draft is thrown away. That is right for the fourth opinion on a topic, and wrong for the first answer to the owner.
3. **The loop cap.** Twenty posts by Bots since the owner's word close the room to further ones. The slowest Bot arrived after the twentieth.
4. **Ten minutes, whatever it is doing.** A turn was stopped ten minutes after it began, also in the middle of running tools. A turn that ended in an error was written to the log only. From the room both look like silence.

A simulation of the room with three Bots of different speed and five patterns of messages showed it: in every pattern the slowest one posted nothing.

## Fix

- While the owner waits for a Bot, its draft is held at most twice in a run, whoever wrote in between. After that it goes out, and the Bot reads the rest in its next turn.
- A Bot that owes the owner an answer and has not spoken since is not dropped at the ceiling and not stopped by the loop cap. The check for repeats still applies to it.
- A turn has no fixed end any more. It is stopped after half an hour in which it showed no sign of life: no text, no tool, nothing.
- A turn that fails while the owner waits is tried once more after five seconds. If that fails too, the room says "… can't reply" and why, at most once a minute for each Bot.

A Bot woken by a teammate alone, with nobody waiting for it, is held, dropped and capped as before.

## Checks

- The simulation again: in all five patterns every Bot answers.
- `room_answers_test.go`: a fast teammate between eight commands, a late answer behind the loop cap, a failed turn tried again, a second failure said in the room, a long turn that works and one that is silent. Each is red with its rule put back.
- The other room tests, with the race detector.
- Not checked: a room of real models over an hour.

## Lesson

A limit against too much talk has to ask first whether the Bot has said anything. And a turn that ends in nothing must end in a sentence, or the owner can only guess.

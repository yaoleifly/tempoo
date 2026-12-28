# 613: The same clues in every message

2026-12-26 · X: @ycyc0421 (#317) · chat turns (server)

## What happened

Every new message of the user reached the model with "TODAY'S TIME-CLUE
REFERENCES" and the whole list of the day's dated notes under it, although the
list was word for word the one sent with the message before. In a long chat
the same few thousand characters were in the history once per message.

## Cause

What a turn adds beside the user's text comes in two kinds: the dynamic
context, sent with each message, and "once" blocks, sent when they are new or
changed and left out while the last one sent still holds. The clues were taken
out of the system prompt so that a new date would not break its cache, and went
into the dynamic context, the kind that is always repeated. They change only
when a date is written somewhere.

## Fix

The clues are a once block, `<time_clues>`, in Go (`turnprep.ComposeHead`) and
in Node's twin (`prepareTurnRequest`). It comes after the picked skills and
before the references. Turns of ACP providers get it the same way.

`TestTurnGuide` sends a third message and fails when the conversation it sends
has the same clues twice.

## Lesson

A part that moves out of the system prompt for the sake of the cache needs a
second question: how often does it change? Whatever changes less often than
the user writes is a once block.

## Not covered

An ACP agent that starts over after a long rest gets the history cut to a
budget. If the message that carried the clues is cut off, it does not have them
until they change; picked skills behave the same.

# 642: Bots in a room did not see what a reply replied to

2026-12-26 · yetone · bot rooms

## What happened

In a room of eight bots the owner replied "what?" to a message of Designer's.
Every bot asked what was meant. Asked whether they could not see which message
it was, they said no: they get the sender and the text, nothing else.

## Cause

The clients save a reply in the row's metadata (`replyTo`, and `cites` for
several passages). A chat with one bot turns that into a note for the model. A
room hands its messages to the members another way: `RoomLog` reads the rows
into `RoomLine`s, and `RoomLine` had an author and a text and no field for a
reply. So it was lost for all that reads the room's log: the members, the reply
that is held back, the question whether to think at all, and the router that
decides whom the owner's message wakes. `alma room history` left it out too.

## Fix

`RoomLine` has `Quotes`, with the author of each quoted message looked up by
its id, in the lines just read or in the older ones. A member reads

    [Owner (User), replying to Designer (@designer) — you]:
    > the quoted passage
    what?

A reply that names nobody goes to the router as addressed to the bot whose
message it quotes: "what?" wakes Designer, "can't you all see it?" wakes
everyone. `alma room history` shows whose message a line replies to.

## Lesson

A second way of building the model's input starts without all that the first
one learned. When metadata changes what a message means, look for every reader
of the row, not only the one the feature was written for.

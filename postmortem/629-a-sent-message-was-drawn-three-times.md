# 629: A sent message was drawn three times

2026-12-26 and 27 · Desktop, iOS, Android

## What happened

Sending a message to an agent looked rough. The bubble appeared, went, came
back as another one, and the chat above it jumped a few times on the way. With
an agent at work it was worse: the bubble vanished, a chip came up over the
composer, the chip vanished, and a new bubble was there in the transcript. For
a moment the same words could be on screen twice, or not at all.

## Cause

One message had three drawings, and nothing said they were the same message:

1. the bubble shown from the press of Send on, with an id of ours;
2. the agent's queue, with an id made from the queue file;
3. the transcript's row, with the id the agent gave it.

Each change took one drawing away and put another in, with its own entrance or
none. On top of that:

- The server says what came into the transcript first and what is still queued
  second, as two messages. Between them both had the words.
- The footer of the turn before ("Worked for 20s") was hidden while the agent
  worked, though the work was on the new message. It went and came back, and
  the chat jumped by its height twice.
- A chat read at its end was put at its new end from one frame to the next, so
  every change of height below was a jump of everything above.

## Fix

A message is one thing from the press on. The store remembers what each id was
shown as before (`ChatState.SentAs`), and the view keys its rows by that, so a
bubble that lands in the transcript stays the element it was.

- Bubble to queue and queue to transcript is one bubble that moves once and
  changes its look on the way (`hdc_sendmotion.go`).
- What the transcript has already is not drawn in the queue as well.
- A message sent while others wait stands last among them from the start. It
  comes in once they have made room for it.
- The turn before keeps its footer when the message was sent to a resting
  agent.
- A chat read at its end glides to its new end (`ScrollState.FollowTail`).

On the phones the same, and what only showed when each frame was looked at:

- The queue lets a message go before the transcript has it: Claude Code writes
  the one line before the other. The chip waits up to 0.6 s for its row instead
  of leaving an empty place.
- The composer's words fly to the bubble, the bubble to the chip and the chip
  to the row as one bubble drawn over the page (`BubbleHandover`, both phones).
  A place that waits for it is hidden in the same pass that puts the bubble
  there; hidden a pass later or earlier, there was one frame with both or none.
- What leaves gets its words by value. A queue on its way out went on reading
  the model, and its last chip took the next message's words.
- One change of height has one spring. On Android the page, the band over the
  composer and the queue each had their own, so the page went up and came down
  again; now all three read one `PageWay`. On iOS the queue is anchored at its
  foot (`FootAnchored`), since its top jumps when a chip goes.
- Reply chips and Ship belong to the turn before: they don't come back under a
  message on its way.
- The bar over the composer counts from the message on its way. The agent is at
  work before the transcript has it, and for that moment the bar showed the age
  of the message before (all three clients).
- iOS: the button that puts the keyboard away isn't drawn over the message just
  sent.
- With motion reduced the message stands in its new place at once. The queue
  still floated up, and a chip faded next to the row it had become.

Which message is which is told by the words, and only among what came after the
send. Words the agent changed (a paste, a path) go to the oldest one still on
its way, unless they are the words of a message that is queued.

### The first message had none of it

A new chat's first message is sent from a page of its own (`WorktreeCreatingView`
on iOS, `AgentPendingTab` on Android), which shows the steps until the agent
runs and then gives its place to the agent's chat. That page was never given the
flight: the message stood there in one frame at 60 % opacity, the model and level
left the composer, and when the agent was up the whole screen was swapped in one
frame, keyboard, title, composer and all. The tests played their messages in a
chat that was open already.

On iOS now:

- The words fly from the composer to their bubble as in a running chat. The
  hint fades out and the steps come in under the bubble once it is nearly there.
- The bubble and the composer stand in the same place on both pages, so the swap
  is drawn as a cross-fade of 0.22 s (`ChatHandOver`) in which only the title and
  the steps change.
- The keyboard is handed on (`ComposerFocus`): the new composer takes it as it
  comes on screen, before the old one goes.
- The model and level stay where they are while the chat is made, dimmed.

On Android the same (`NavPath.handOver`: the page that leaves stays drawn, just
under the one that comes, for 0.22 s). `NewChatFramesTest` plays a first message
on the device and reads every frame: the words are drawn once, neither they nor
the composer leap, the keyboard never goes down. It found three things that had
looked right in the code:

- For one frame the page was empty. The stack's layers read its state and move
  before the next composition runs, and `slide()` puts a page that has left the
  stack off screen.
- The keyboard went down and came up. The chat's page takes the focus for the
  hardware keys as it opens, a moment before its composer asked for it.
- A chat made within the flight (no worktree) had the words in their place while
  they still flew. Both phones wait for them to be down before the page changes
  (`SendFlight.down`).

On the desktop the bubble did rise, and then the page jumped under it:

- The new chat's page and the chat's page set their columns apart. A chat's own
  width is only known from its second frame on (`Element.LayoutBounds` is the
  frame before's, 0 on the first), so its first frame stood somewhere else and the
  message hopped sideways and back. The width measured last is kept for it
  (`paneHdcColWidths`), and both pages ask for theirs in the same place.
- A chat shorter than its window bobbed. A scroll container's `contentH` is never
  less than the container, so when the bar over the composer opened, `followEnd`
  took the smaller window for a shorter content and glided rows that hadn't moved.
  It follows the rows' own height now (`contentTall`).
- The composer lost the focus with the page, and what was typed while the chat was
  being made was cut off in the middle. The draft goes over with its caret, and
  the field that takes it has the focus from its first frame.
- The card with the steps was gone from one frame to the next. It fades out over
  the chat (`hdcHandedCard`).

`TestE2EHdFirstMessage` plays it in a folder, in a worktree and with an agent that
starts late, typing all the way, and reads every frame.

### A message that couldn't be sent had none of it on the phones

The bubble or chip was gone in one frame, and its words stood in the composer in
the next. It goes back the way it came now (`BubbleHandover.leave`): the words
leave the bubble, its fill goes, and they come down into the field, which has them
from the start and shows them once they are there. What can't be put back as it was
(a picture, a quote, a command) fades where it is. With motion reduced both ends
only fade.

The motion itself was simple. What was around it wasn't:

- The composer was drawn once between the message leaving and its words being
  back, empty: the reply chips and Ship came up for that moment, and the page
  moved for them. On iOS that took three tries. The words are off the list of
  what is coming back the moment they are taken, but in the field only an update
  later. Now the composer notes which message it has in its field
  (`AgentUnsent.last`) in the same update as the words, and goes by that.
- On iOS the field narrows for the ✨ button as soon as it has words, and grows by
  the lines it needs. Both were animated, so the words were aimed at a place that was
  still changing and broke differently from frame to frame. The field stands as it
  will be from the first frame, and only the card grows round it.
- The first chip of the queue comes up from 96 % of its size. The words on their
  way to it were set as wide as it was drawn and broke into a second line. They
  are set as wide as it is laid out.
- On Android the composer's card settled by a spring of its own inside the band
  that settles by another, which chased it past its end and back. The band leaves
  out what the card is doing itself (`SettledPart`).

## Checks

`TestE2EHdcSendMotion*` plays each case and reads every frame: sent to a
resting agent, queued and taken in, two queued with one or both taken, one that
joins others, two sent at once, one that fails. In each frame the message shows
exactly once and nothing jumps by more than the spring's fastest step.

Android: `SendMotionFramesTest` does the same on a device, once more with motion
reduced, and `SendMotionTest` checks the model. iOS: `SendMotionTests` checks
the model and the list, `HerdrSendMotionUITests` sends real messages against
`ALMA_DEV_HERDR_ECHO=queue`; its frames were read by eye. `FirstMessageMotionTests`
sends the first message of a new chat from its real page and asks that it flies
and that the keyboard is handed on; `testNewChat*` plays it to the end. Android's
`NewChatFramesTest` does so frame by frame: in a worktree and without, of several
lines, failed and tried again, with motion reduced.

A failed send: `notSent*` in `SendMotionFramesTest` (one line, several, with a
picture, from the queue, at once, with motion reduced) and `testNotSent*` in
`HerdrSendMotionUITests`, staged by `ALMA_DEV_HERDR_ECHO_FAIL`.

## Lesson

When the same thing is drawn by several parts of the view in turn, the joint is
where it looks broken, and each part's own test passes. Give it one identity
first, then animate; and test the whole way from the press to the end, frame by
frame. Things that move for the same reason read the same spring.

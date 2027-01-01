# 803: The old reply that waited to be replaced

2026-12-31 · reported by the maintainer, many times · desktop, iOS, Android, server

## What happened

After Retry (or Regenerate, or sending an edited message to an agent) the
messages below stayed on screen, and changed all at once when the new reply
was nearly through. It read as if the press had done nothing.

It had been reported and fixed several times, each time for one place.

## Cause

Nothing owned "this turn is being redone". Each view kept its own guess, or
none:

- **Desktop, own chats.** One `retrying` state was shared by the main chat,
  the split panes and the side chat. With two of them on screen each frame
  belonged to the other one, and reset it (fixed for the panes in 0.4.3208).
  It was also lost by going to another chat and back, by a second press while
  the reply was being written, and it wasn't given up when the send failed.
- **Desktop, agent chats.** The agent has to go back in its own session
  first, which takes up to two minutes when it must be stopped and opened
  again. The view showed the transcript, and the transcript still had the old
  turn all that time.
- **iPhone and Android.** Neither took anything away. They waited for the
  server to delete or replace the row.
- **Other windows and devices** were told only that the chat is generating,
  not that a reply is being replaced.

The row itself can't be deleted at the press: the server replaces it in one
transaction when the new one begins (PM-155), and a failed retry has to leave
the old reply where it was. So "gone from the screen" and "gone from the
chat" are two things, and only the second had an owner.

## Fix

One rule, in one place per client, below every view:

- The press records what is being redone, per chat: the message, and what was
  there at that moment. What the views draw is worked out from the message
  list and that record. The list itself, and its ledger, aren't touched.
- Only what was there at the press is hidden, so whatever arrives after it
  shows.
- The end of the turn drops the record. If the send is refused, or the turn
  fails before a new reply, the old reply is back, with the error.
- Copy, share, the timeline, read aloud and the like read the same drawn
  list, so they agree with the screen.
- The server says it to everyone: `thread_generating` carries
  `replacesMessageId`, and `generating_snapshot` carries `replacing`, so a
  second window, a phone, or a chat opened half way hides it too. A client
  that doesn't know the field works as before.
- Agent chats: the store hides the message and what follows, and shows the
  message as sent, from the press on. When the computer has gone back it
  hides just the old turn until the transcript no longer has it, for 30
  seconds at most.

| | the rule |
| --- | --- |
| desktop, own chats | `internal/app/y2_retry.go` |
| desktop, agent chats | `internal/herdr/chat_redo.go` |
| iOS | `Chat/Redo.swift`, `Agents/AgentRedo.swift` |
| Android | `chat/Redo.kt`, `agents/AgentRedo.kt` |
| server | `internal/threads/replaces.go` |

Known limit on the phones: Stop and then Retry, before the stopped turn's end
has arrived, can show the old reply for a moment, until the server's word on
the new turn hides it.

## Checks

- Desktop: `y2_retry_test.go`, `y2_retry_side_test.go`,
  `herdr/chat_redo_test.go`, and `TestE2EHdcResend`, whose computer now holds
  the rewind back, so the test looks at the screen between the press and the
  answer. Before, its transcript never changed after a rewind, and the test
  passed on a screen that was wrong.
- Phones: `RedoTests` and `AgentRedoTests` on iOS; `RedoTest`,
  `AgentRedoTest` and `RedoFlowTest` on Android, the same cases.
- Server: `replaces_test.go`.

## Lesson

- When the same report comes back from another place, the missing thing is an
  owner for the state, not one more fix in a view.
- Test the time between the press and the answer. Every earlier test looked
  at the screen after the new reply had come, when it was right.
- Never take the row away to hide it: hide by a record that a failure can
  drop.

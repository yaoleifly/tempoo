# 764: The row that opens a field

2026-12-28 · X: @EonLeehhhh · Coding agents, Antigravity CLI (agy)

## What happened

agy asked a question with a few answers and, as the last row, `Write-in...`. On Alma's card that row was an ordinary answer: a click pressed Enter on it, the card was done, and there was no field to type in. The same on the desktop, on both phones and through `alma herdr answer --text`.

## Cause

Alma knew one row for the user's own words by name: Claude Code's "Type something". agy's row has another name, so it was not recognised.

Adding the name alone would have been worse than the bug. Claude Code's row takes letters as soon as the cursor is on it. agy's does not: Enter opens an input field, the words go in there, and a second Enter sends them. With the field shut agy drops letters, and a digit is a shortcut to the answer with that number. "teal 2" would have answered "Blue".

## Fix

- The row is known by its label, `Write-in...`, or `Write-in reply...` once its field is open.
- The answer is sent in steps: move to the row, Enter, wait until the screen shows the open field (looked at every 150 ms, for about two seconds), then the words, then Enter. When the field is open already, only the words and Enter are sent.
- When the field never opens, nothing is typed. The client says so; the server's answer call returns an error.
- The five readers of this screen changed together: desktop, Go server, Node server, iOS, Android.

## Checks

- Golden cases shared by the Go and Node servers: field closed, open, cursor not seen, several answers allowed, no words given, an ordinary answer.
- Desktop and Go server: a simulated agent that opens its field after a few reads, and one that never does. The second one gets no words.
- iOS and Android: the parser tests on agy's recorded screens.

## Lesson

A key press that changes what the next key means needs a look at the screen in between. Sending the whole sequence at once is a guess about the other program's state, and a wrong guess here is an answer the user did not give.

## Not covered

- Not tried against a live agy session. The screens are recorded ones and the order of keys was read from agy 1.6.4.
- A question that was already answered in own words and is opened again: the row then shows the old answer, not `Write-in...`, and is treated as an ordinary row.

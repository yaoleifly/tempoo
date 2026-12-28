# 682: a sent PDF had no card, because the phones read the command and not what it printed

2026-12-27 · iOS, Android, server (Go + Node transcript reader)

## What happened

"Send me the PDF", asked of a coding agent from the phone. The agent ran
`alma send file`, was told it was sent, and said so. The chat on the phone
showed no card, and the dock's Artifacts tab said there were no files.

## Cause

In a herdr pane `alma send` prints one line and the clients draw a card from
the call. Which call sent a file was worked out from its **command line**: a
word `alma`, then `send`, then a kind, then an absolute path. The agent had run

```sh
A=$(command -v alma || echo ~/.local/bin/alma); "$A" send file "/…/deck.pdf" "…"; echo "exit $?"
```

`"$A"` isn't the word `alma`, so nothing was sent as far as the phones knew.
`"$F"`, `$(pwd)/x.pdf` and a script that sends have the same end.

The desktop had met this on 12-09 (#936) and has since read the line the CLI
prints, with the command line second. The fix went into the desktop only. The
phones and `GET /api/herdr/sent`, which decides what a phone may fetch, went on
reading the command line, so a card on the phone would have been answered 404.

A second hole, on every client: a call's result is cut at 6000 characters. A
file sent at the end of a long build log had its line cut off.

## Fix

- The server serves a path that a line printed by `alma send` names, or one a
  finished, successful command line names. Claude Code's lines are read as they
  are written, before any cut.
- iOS and Android read the printed lines first and the command line second, as
  the desktop does, once per call.
- The transcript readers (Go and Node) keep the "✅ Sent …" lines past the cut.
- On the phones a widget is drawn only if the call's own command has
  `send widget` in it. A widget's page runs and can write to the agent, so a line
  in a file the agent merely read must not draw one: it stays a card.

## Lessons

- What a program printed says what it did. Its command line says what somebody
  meant to run, in a language with variables.
- The same reading exists four times (server, desktop, iOS, Android). A fix to
  one is a bug report for the other three: grep for the rule's name in all four
  before closing it. `HerdrSentTests`, `HerdrSentTest` and `sent_test.go` now
  hold the same cases.
- A cut that is harmless for reading can drop the one line something else
  depends on.

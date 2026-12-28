# 698: Stop left the model writing

2026-12-27 · found while testing 697 · server (Node), every client

## What happened

Stop in a chat ended the answer on the screen, but not at the provider. The
request stayed open and the model wrote its answer to the end, with nobody
reading. The tokens were billed.

It hit the turns Alma's Node side runs. Turns the Go side runs closed their
request at once. Which side runs a turn depends on the chat, so nobody could
tell from the outside.

## Cause

`networkFetchOnce` in `electron/network.ts` gives `fetch` a signal of its
own, which fires for the header timeout or when the caller aborts. Its
`finally` took the listener off the caller's signal as soon as `fetch`
returned. `fetch` returns at the response headers. For a streamed answer that
is the beginning: from there on the caller's abort reached nothing.

A Stop before the first header worked, and so did every test that stopped
early.

## Fix

The listener stays for as long as the caller can still read the body. It
comes off when the body is collected (`FinalizationRegistry`, as undici does
for its own), so a signal that lives for months doesn't gather listeners, and
no step is added to each streamed chunk.

## Checks

- `electron/network-stop.test.ts`: a server that keeps its answer open sees
  the request end; twenty finished requests leave no listeners behind. The
  first two cases fail without the fix.
- A stop in the middle of an answer against a model server that counts the
  closed requests, with four kinds of provider: before, three of four stayed
  open for the 8 s it waited; after, all closed within 40 ms.
- `TestLegionStopInTheCommandersChat` waits for both requests to end.
- Not run: a real provider's bill before and after.

## Lesson

`fetch` resolves at the headers. Cleaning up in its `finally` is right for a
timer that guards the headers and wrong for anything that guards the answer.
And "stopped" has to be checked at the far end: the log and the screen both
said the turn had ended.

## Not covered

Node's summary call for a compaction isn't stopped by a Stop; Go's is.

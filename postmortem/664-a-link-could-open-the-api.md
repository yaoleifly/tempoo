# 664: A link on another site could open an address of the local API

2026-12-27 · private report · server, phone relay, iOS preview, remote hosts, Windows links

Found by reading the code after a private report. Nobody reported it being used.

## What happened

Postmortem 448 closed the local API to web pages. A few doors next to it were still open:

1. A link or a new tab from another site was let through to every address, because signing in comes back that way. Under `/api` some addresses do something or show a file on a plain GET.
2. An answer of the API could be shown as a page of Alma's own address when a file it returned was HTML or SVG.
3. A request through the phone's tunnel was joined to the server's address as text. A path that didn't start with `/` could name another host.
4. The page shown after signing in put the provider's error text into its HTML without escaping it (Node only).
5. The iOS preview of a project's page let a frame from another site read the project's files. Android already didn't.
6. A remote computer's address that starts with `-` was read by `ssh` as an option.
7. On Windows an `alma://open` link with a path on another computer made Alma look at that computer.

## Cause

Each check was written for the case at hand: "links are harmless", "the path comes from our own phone app", "the address is typed by the user". None of these holds for text that a web page, a provider or an agent can write.

## Fix

- `originguard` (Go) and `origin-guard.ts` (Node): from another site only the app's pages and the relay's sign-in callback open. Paths are cleaned first (capitals, `//`, `..`, percent-encoding). Both read the same 59 cases.
- Every `/api` answer says `nosniff` and carries a policy that runs nothing. The sign-in callback, which is a page, doesn't.
- The tunnel takes only paths that start with `/`, for requests and sockets, in the client and the responder, Go and Node.
- The error text is escaped.
- The iOS preview no longer sends `Access-Control-Allow-Origin`. The page still reads its own files.
- An ssh address that starts with `-` is refused when it is added and again before `ssh` runs.
- A link opens only paths on this computer. WSL's folders count as here. Files opened from Explorer or the command line are not affected.

## Checks

- Unit tests for each part. The iOS test fails when the old header is put back.
- Two throwaway servers (Go in front of Node, and Node alone) and a real Chromium: a link from another site to `/api/threads` gets the refusal, the sign-in callback opens, a typed address works.
- The Windows path table ran on Windows.

## Lesson

When a door stays open for one use, name that use. "Links may pass" should have been "the sign-in callback may pass".

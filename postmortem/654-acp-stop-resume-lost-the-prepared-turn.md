# 654: ACP stop/resume could lose a prepared turn after reconnect

2026-12-26 · Reported by later0day on GitHub.

Two existing ACP conversations appeared to run forever after Stop followed by a
new message. The original failure was followed by context compaction. During
preparation, the internal Go/Node WebSocket disconnected and was replaced. The
callback that delivered `turn_run` still captured the original socket and
silently returned when it was closed. Preparation completed, but no Go stream
started and the generation remained registered.

Prepared-turn delivery now reuses the existing current-bridge lookup and checks
that the turn still owns its generation. If no bridge can accept the turn, the
normal bridge error finalizer settles it visibly. A send with uncertain delivery
is not replayed. Stopped or superseded preparations cannot start another turn.

Compaction exposed two more lifecycle gaps. Its isolated ACP summary session
could ignore HTTP timeout headers and outlive the chat that requested it.
Summary creation, stream initialization and reads now share the generation's
cancellation signal and a real five-minute deadline. Cleanup also handles a
model that finishes initializing after cancellation. Cancelled compaction does
not persist its result or apply fallback truncation. Each summary keeps its own
agent session while resolving workspace host and per-chat configuration from
the original conversation, including when remote projects share a path.

The Go ACP session manager also reused a cancelled prompt that was still
draining, or a transport whose connection had already closed. It now replaces
those sessions, retains executable/environment overrides, and prevents late
settlement or cancellation of a retired session from overwriting the new
session's turn-state file. A retired session cannot start another prompt.

There was a related JSON-RPC registration race: the receive loop could cancel
its context and detach pending requests before closing `Done`. A request
registered in that interval would never receive a response. Registration now
checks the cancelled connection context under the pending-map mutex.

Regression coverage includes bridge replacement and failure, summary aborts at
different initialization/stream stages, adapters that ignore deadlines, stopped
versus softly steered sessions, closed-transport recovery, stale completion and
cleanup callbacks, preserved executable overrides, and the JSON-RPC disconnect
interval. The latter uses `testing/synctest` instead of a timing-dependent race.

Related upstream investigations: PRs #291 and #293 by Hankinyu. They were not
merged at diagnosis; this local change also covers the observed bridge handoff
and summary lifetime rather than treating session replacement alone as proof.

Validation must include the original local and SSH conversations in the native
UI, Stop during a real generation, a subsequent reply, repeated continuation,
and comparison against an online SQLite backup. Unit tests alone do not prove
that compaction eventually hands its prepared turn to the live Go runner.

Validation of the recovery patch in Alma Preview 0.4.3071 passed 246 TypeScript regression tests and three shuffled Go
race-detector runs for ACP transport, session management and host integration.
Both backend builds succeeded. The typecheck reported the same 382 pre-existing
diagnostics as the base revision, with none added by this change.

The two original conversations, one local and one over SSH, each completed three
native-UI reply rounds. Both received an actual ACP session/cancel and accepted
the next message within seconds; the SSH conversation recreated its cancelled
session and returned the next two replies. Cancelling pre-send compaction also
released the generation; a later compaction completed and handed off normally.
The original 118 message payloads and all original threads were retained, and
SQLite integrity checks passed on both the online backup and the live database.

Rebased on upstream 0.4.3098 (`7e6403836`), the PR branch passed 287 targeted
TypeScript tests including the thread-state ledger, three shuffled ACP Go
race-detector runs, and the same 382/382 typecheck comparison with no additions.
The native-UI runs above were performed on Preview 0.4.3071; they are not
presented as a separate UI run of the rebased application.

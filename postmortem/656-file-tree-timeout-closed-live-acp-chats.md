# 656: a remote file-tree timeout closed live ACP chats

2026-12-26 · Reported by later0day on GitHub.

A remote workspace conversation repeatedly ended in the middle of a tool call. At
22:21:47, 22:28:54 and 22:31:00 the same sequence appeared in the native log:
the workspace tree RPC timed out, Alma reset the host's SSH ControlMaster,
and the ACP stream immediately reported `ACP connection closed`.

The filesystem helper and ACP shared the host's multiplexed SSH connection.
Both the Node and Go helper clients treated any slow RPC as proof that the
master was dead. Startup retry also reset it. A directory listing could
therefore close an unrelated conversation. Node additionally cleared the child
slot before its close handler ran, leaving peer requests and timers behind;
those timers could later kill a replacement helper.

Filesystem helpers now share the signed-in connection and never reset it, so a
host that needs a password or a security key asks once. Preparation, upload
and runtime provisioning do the same. Only the second try at starting a helper
signs in on its own (ControlMaster and ControlPath off), for a master that
really is dead. Automatic timeout and startup recovery retire only the affected
helper. Pending calls are settled together, and old process events/timers
cannot affect a replacement. File writes and prompts are not automatically
replayed. Explicitly disconnecting a host still resets the shared master.

The remote sidebar walk also lacked the local tree's limits. It now walks
breadth-first with a 20,000-entry cap, a 15-second scan budget and at most 13
levels. Internal snapshot directories are excluded and per-file stat is
optional. These bounds affect browsing, not the agent's file operations.

Live checks exposed a second contributor: one bounded remote workspace tree still
serialized to about 3.3 MB and took about 82 seconds to cross the SSH stdio
connection. A scan deadline alone cannot bound transmission time. Tree RPCs
now negotiate a gzip/base64 response using the standard Node/Go libraries.
Old clients still receive arrays; new clients accept old plain responses.
Decompression is capped at 32 MiB and malformed payloads fail the request
without closing chat transports. No dependency or stored configuration changed.

An interrupted partial reply already persisted `turnEndReason: error`, but its
transient error card could be absent after navigation. The native MyGo message
row now derives a localized interruption notice from that saved metadata.
It preserves the answer, works after navigation/restart and does not label
intentional stops as errors. No message reconciliation rules or schema changed.

Regression coverage includes concurrent timeout cleanup, stale process events,
replacement ownership, startup retries, cancellation, host isolation, tree
bounds, compression compatibility/corruption/expansion limits, preserved
partial ACP output and localized notices. The new lifetime tests fail against
the previous Node/Go implementations. Existing stop/resume, bridge handoff,
compaction and ledger tests remain part of validation.

The live fault test is explicitly opt-in (`ALMA_LIVE_SSH_*`). It uses a temporary
host database and the real production Go transport, pauses only its own helper
SSH process, waits for the real 60-second timeout and verifies replacement.
It must never reset the app's master, kill an ACP adapter or replay a business
command to simulate a filesystem failure. UI verification separately exercises
the original conversations. The live results below distinguish the app's Node filesystem route from
the separate Go transport integration test.

## Live validation

These measurements ran on macOS with the native Preview v0.4.3071, carrying
local equivalents of the separate #312 and #366 fixes, with helpers that signed in on
their own connections. Sharing the signed-in one came at the merge and has not
been through these live runs.

| Path | Repeated fault | Result |
| --- | --- | --- |
| Actual Node backend, native UI conversation over SSH | Two 60 s file-helper pauses: 60.0085 s / 60.0083 s | ACP PID unchanged and chat still running at timeout; file helper restarted successfully |
| Production Go Daemons, temporary host DB, real SSH to the same workspace | Two 60 s file-helper pauses: 60.0013 s / 60.0013 s | Timed-out helpers replaced; subsequent hello succeeded |
| Remote native UI conversation | Four exact test replies, including Stop after the second filesystem timeout then a new prompt | Passed |
| Local native UI conversation | Stop during a wait command, then three exact test replies | Passed |
| Compressed full tree over real Go SSH transport | Same ~3.3 MB decoded tree, two normal reads | 7.52 s / 9.32 s, compared with ~82 s uncompressed |

The actual app filesystem route used Node while Go ran the ACP conversation.
The Go filesystem tests called the production transport separately, using a
throwaway host database and no changes to app routing. Only helper-owned SSH
processes were paused; the business commands were not replayed. Test tools ran
only printf/sleep. Existing messages, settings, providers, workspaces, memory
and analytics/telemetry preferences were checked against online backups.
Raw chat content, host names, credentials, private logs and database backups
are excluded from this report.

The default 20,000-entry / 13-level / 15 s limits can return a partial browser
tree for large workspaces. They do not restrict the adapter's direct file tools.
Live adapter coverage was the existing Claude ACP configuration; other adapters
and operating systems are not claimed as newly verified.

## Rebased automated validation

Against main `5e4266c2a` (v0.4.3100), 301 selected TypeScript regressions pass,
including the file-helper, compressed tree and shared message-ledger tests.
The local v0.4.3071 run passed 316 tests; 15 tests from the separate local
stop/resume patch are not present on upstream and are not counted here.

Three shuffled race-detector runs pass for remotehosts, acpsession, acphost
and ai/acp; ACP/stop/steer/captured-error turn regressions also pass three runs.
Native interruption/retry/message-recovery tests, ledger/i18n tests, and the
Node, Go server and native desktop builds pass. The typecheck has 382
pre-existing diagnostics on both base and head with no added diagnostics;
this is a baseline comparison, not a claim of a clean repository typecheck.

Related: postmortem/288 (bounded/shared tree builds), postmortem/469 (stop during
compaction), and [PR #366](https://github.com/yetone/alma/pull/366) (prepared-turn
recovery and stopped ACP sessions).

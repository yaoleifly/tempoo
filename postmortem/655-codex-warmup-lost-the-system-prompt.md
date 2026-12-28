# 655: Codex warmup lost the system prompt and the user's title source

2026-12-26 · Reported by later0day on GitHub.

Issue: https://github.com/yetone/alma/issues/308

The native model picker initialized an ACP session before the first chat turn.
Its `session/new` had no Alma system prompt. Sending the first turn then tried
to append it through `session/resume`. Codex ACP 2.18.0 refused this because the
unused session did not yet have a persisted rollout. The compatibility path
sent the instructions as `System:` user text instead of developer instructions.
The adapter's title generator took the first 4,000 characters of that text,
which did not contain the user's actual question.

Tests that supplied the system prompt during the original `session/new` missed
the real UI's earlier model-picker warmup. Mock agents also accepted a resume
that the installed adapter rejected.

The Go and Node clients now replace only a locally created, unused Codex
warmup session when its first system prompt becomes available. The new session
receives the system prompt at creation, along with explicit configuration
choices, folders and MCP settings. Model and permission mode are restored and
the normal model/effort/speed pin runs for the new session. The unused session
is closed when the agent advertises that operation.

Codex also reports deprecated model IDs such as `model[high]` beside its
base-ID model config option. Restoring the base ID through legacy `set_model`
is invalid. The replacement uses the config option's current ID, and tests
include an adapter exposing only decorated IDs in its legacy model list.

Creation or permission-mode restoration failure stops the turn and keeps the
original unused session and its choices for retry. Sessions with conversation
history, resumed sessions and other agents keep their existing behavior.

Regression checks cover the warmup-before-send order, instructions longer than
the title input limit, three-turn reuse, mode/configuration preservation,
creation failure, and a failed mode restore followed by a successful retry.
Actual native UI requests must also be inspected: the Alma block belongs in
developer instructions, and the title request must include the user's question.

When a fast initialization path runs before full context exists, test that
ordering against the real adapter. Accepting a feature in isolation does not
prove that an already-open session can accept it later.

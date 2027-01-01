# 769: The key that signed Codex out

2026-12-29 · X: @fuer9981 · Codex in Alma (ACP provider with a linked API provider) · fixed in the version after 0.4.3177

## What happened

Someone opened Alma, sent one message to Codex, and their own Codex was signed out of ChatGPT. They signed in again, sent another message, and lost the login again.

It happened with a Codex provider in Alma that has an API provider linked to it (Settings → Providers → Codex → API provider).

## Cause

Codex runs in Alma through an adapter, `codex-acp`. To use the linked provider's key, Alma asked the adapter to sign in with an API key. The adapter does that the way `codex login --with-api-key` does: it writes the key to `~/.codex/auth.json`, the one file where the user's own Codex keeps its login. The ChatGPT tokens in it were gone.

So a setting meant for one agent in Alma changed the login of a program outside Alma, on every start of that agent.

Two more things came out while we reproduced it:

- The address of the linked provider went along in `OPENAI_BASE_URL`. Today's Codex doesn't read that variable any more, so the requests never reached the linked provider.
- "Test" on a Codex provider without a linked one looked for a key in `~/.codex/auth.json` and signed in with it. Older logins keep a key and the ChatGPT tokens side by side in that file, and the sign-in dropped the tokens.

## Fix

Alma no longer signs Codex in with a key when a login could be lost. The linked provider goes along with that one launch as a model provider of its own (`MODEL_PROVIDER` and `CODEX_CONFIG`, or `-c` for the old adapter by Zed), and nothing in `~/.codex` is written.

- `CodexKeyLaunch` (Go, `acpsession/codexkey.go`) and `codexKeyLaunch` (Node, `acp-launch.ts`) hold the one rule. Turns, the provider test, model discovery, subagents and the slash command list all go through it.
- A `CODEX_CONFIG` the user set themselves is kept, with Alma's provider added.
- A key the user chose without a linked provider still signs in when Codex has no ChatGPT login on this computer.
- An SSH project's Codex gets the linked provider's own address. The local proxy can't be reached from there.

A login that is already gone doesn't come back by itself: run `codex login` once more.

## Checks

- With a throwaway `CODEX_HOME`, a made-up login and a local stand-in for the provider: before the fix the login was replaced; after it both adapters answered from the linked provider and `auth.json` and `config.toml` were unchanged. The same with no `auth.json` at all.
- The same cases with the same JSON in Go (`codexkey_test.go`) and Node (`acp-launch-codex.test.ts`).

## Lesson

A program's own login belongs to its user. When Alma starts somebody else's agent with other settings, the settings go with that launch, in the environment or on the command line. A call named `authenticate` may write to the user's files, so read what it does first.

## Not covered

- An SSH project's Codex with a linked provider wasn't run against a real remote computer.
- A linked provider that doesn't speak the Responses API works on this computer (Alma's proxy translates) but not in an SSH project.

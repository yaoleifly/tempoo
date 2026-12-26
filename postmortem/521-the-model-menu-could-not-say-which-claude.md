# 521: the model menu listed Claude Code's aliases, not the models they run

2026-12-25 · X: @liukaybee · herdr chats (server, desktop, iOS, Android)

## What happened

- Claude Code's own `/model` listed Opus 5.5, Opus 5.6, Sonnet 5.5, Sonnet 5.6 and more. Alma's menu for the same session listed Opus, Sonnet, Haiku, Fable, and nothing said which version each was.
- Sonnet 5.6 could not be chosen, and with the session on Sonnet 5.5 the row "Sonnet" carried the check mark, though choosing it might run another version.

## Cause

The list was seven aliases written into Alma (`claudeModels`), plus what the user's settings name. What an alias runs is up to the installed Claude Code, the account and the provider, so a fixed list can't say it. The clients then matched a session's model to an alias by family: any `claude-sonnet-…` was "Sonnet".

## Fix

- The server asks the installed Claude Code: `claude -p` in stream-json mode, given one `initialize` request and nothing else, answers with the rows of its own `/model` and what each resolves to. No prompt is sent and no session file is written. It takes 1 to 4 seconds, so the answer is kept for 30 minutes and over a restart, shown while it is asked again, and asked for ahead of the first menu.
- An alias is named by the version it runs ("Sonnet 5.6"); versions the account has besides are rows of their own. An alias or model from the user's settings is labelled as before.
- The check mark goes by version on all three clients: a session on Sonnet 5.5 is never shown as "Sonnet 5.6". If the list doesn't have the version, the session's own model is the checked row.
- A Claude Code that can't answer (too old, not installed) gives the aliases, as before, and isn't asked again for five minutes.

## Lesson

- A list another program owns is asked of that program. A copy of it is wrong from its next release on.
- Asking must not run what the user attached to it. With only `disableAllHooks`, the handshake still ran the user's `apiKeyHelper`, and on Bedrock and Vertex the scripts that refresh a login; all are emptied for this one call.
- A display name isn't an identity. On Bedrock the row called "Sonnet" is the full id of 5.5, while the alias `sonnet` runs 4.5. Rows keep their ids, and only rows whose value is an alias are named as one.

## Not covered

- The rows for the 1M context ("Opus (1M context)") say no version unless Claude Code lists them itself.
- The older Node server (`electron/herdr/agent-models.ts`) keeps the fixed list. It answers only when the Go server hands the request on.
- Checked against Claude Code 2.1.332 and 2.1.356 with no account signed in. Bedrock and Vertex lists were read with a made-up key.
